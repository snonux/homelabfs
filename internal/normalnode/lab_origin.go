package normalnode

// One uncached NFSv3 client uses both lab endpoints. C admits every
// operation. A forwards before admission and always remains the sequencer
// and memory recipient. Neither adapter can submit through A's own origin.

import (
	"context"
	"reflect"
	"slices"
	"sync"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// LabStep identifies one fsapi command inside an NFS RPC. Local commands
// leave From zero. A forwarded command names the exact A to C session.
// The lab driver uses increasing nonzero XIDs across both endpoints.
type LabStep struct {
	From      record.ControlHeader
	XID, Step uint32
	ID        fsapi.UUID
}

// LabOrigin holds an RPC until the frontend positively observes the
// answer. Run its methods outside the carrier worker and client queue.
// A lost acknowledgement cannot release an earlier observation.
type LabOrigin struct {
	client          *Client
	mu              sync.Mutex
	header          record.ControlHeader
	session         fsapi.SessionID
	number          uint64
	failed          bool
	last            LabStep
	cred            fsapi.Cred
	ids             [8]fsapi.UUID
	active, mutated bool
	need            fsapi.Command
}

// LabOrigin binds the single adapter to C's first READY session with A.
// Reopening never resets its history. B can stop under the same binding.
func (c *Client) LabOrigin() (*LabOrigin, error) {
	if c == nil || c.lab == nil {
		return nil, fsapi.Unsupported
	}
	l := c.lab
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.session.Valid() {
		if err := l.bind(); err != nil {
			return nil, err
		}
	}
	if !l.current() {
		return nil, fsapi.Stale
	}
	return l, nil
}

func (l *LabOrigin) bind() error {
	h, err := l.client.labHeader()
	if err != nil {
		return err
	}
	id, err := l.client.MutationSession()
	if err != nil {
		return err
	}
	l.header, l.session = h, id
	return nil
}

// labHeader returns the header, A to C, of the READY session between them.
// It fails on every node but C.
func (c *Client) labHeader() (record.ControlHeader, error) {
	a, _, err := c.repl.clientAuthority()
	if err != nil || len(a.Admitted) != 3 || !slices.Equal(a.Admitted, a.Volumes[0].Replicas) ||
		!slices.Contains(a.Admitted, c.repl.local.Node) ||
		c.repl.local.Node == a.Sequencer.Node || c.repl.local.Node == a.OwnerPartner.Node {
		return record.ControlHeader{}, ErrNotReady
	}
	h, _, err := c.session(a)
	return reversed(h), err
}

// labLive reports whether the session of h, which labHeader gave, still stands.
func (c *Client) labLive(h record.ControlHeader) bool {
	return c.repl.Admit(h) == nil && c.repl.auth.Ready(h.Session) && c.repl.auth.Permitted(h.Sender) != 0
}

func (l *LabOrigin) current() bool {
	if l.failed || l.client.checkMutationSession(l.session) != nil || !l.client.labLive(l.header) {
		l.failed = true
		return false
	}
	return true
}

// ended reports that the gate has closed for good.
func (l *LabOrigin) ended() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return !l.current()
}

// close ends the gate for good and returns the session it was bound to.
func (l *LabOrigin) close() record.UUID {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.failed = true
	return l.header.Session
}

// Call never abandons an admitted command, even after disconnection.
// Only Observe can finish the RPC and admit the next one.
func (l *LabOrigin) Call(ctx context.Context, at LabStep, cred fsapi.Cred, q fsapi.Command) fsapi.Result {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.current() {
		return failed(fsapi.IO)
	}
	if !l.accept(at, cred, q) {
		return failed(fsapi.Invalid)
	}
	out := l.run(ctx, cred, q)
	if !l.current() || out.Code == fsapi.IO || q.Operation == fsapi.Sync && out.Code != fsapi.OK {
		l.failed = true
		return failed(fsapi.IO)
	}
	if out.Code == fsapi.OK {
		l.record(q)
	}
	return out
}

func (l *LabOrigin) accept(at LabStep, cred fsapi.Cred, q fsapi.Command) bool {
	if at.Step == 0 || at.Step > uint32(len(l.ids)) || !at.ID.Valid() || at.XID == 0 ||
		at.From != (record.ControlHeader{}) && at.From != l.header ||
		len(cred.Groups) > 16 || q.Mount != l.session.Anchor || !l.allowed(q) {
		return false
	}
	if l.active {
		if at.From != l.last.From || at.XID != l.last.XID || at.Step != l.last.Step+1 ||
			!reflect.DeepEqual(cred, l.cred) || slices.Contains(l.ids[:at.Step-1], at.ID) {
			return false
		}
	} else {
		if at.Step != 1 || at.XID <= l.last.XID {
			return false
		}
		l.cred = cred.Clone()
		l.active = true
	}
	l.ids[at.Step-1], l.last = at.ID, at
	return true
}

func (l *LabOrigin) allowed(q fsapi.Command) bool {
	if l.need.Operation == fsapi.Sync {
		return reflect.DeepEqual(q, l.need)
	}
	switch q.Operation {
	case fsapi.Create, fsapi.Write:
		return !l.mutated && (q.Operation != fsapi.Write || len(q.Data) > 0)
	case fsapi.Read, fsapi.Getattr, fsapi.Lookup, fsapi.Sync:
		return true
	}
	return false
}

// A successful mutation requires the exact matching barrier before the
// frontend may acknowledge the RPC. COMMIT also uses the Sync path.
func (l *LabOrigin) record(q fsapi.Command) {
	switch q.Operation {
	case fsapi.Create:
		l.need = fsapi.Command{Operation: fsapi.Sync, Mount: q.Mount, Object: q.Parent, Durability: fsapi.DirectoryDurability}
	case fsapi.Write:
		l.need = fsapi.Command{Operation: fsapi.Sync, Mount: q.Mount, Object: q.Object, Durability: fsapi.FileDurability}
	case fsapi.Sync:
		l.need = fsapi.Command{}
	}
}

func (l *LabOrigin) run(ctx context.Context, cred fsapi.Cred, q fsapi.Command) fsapi.Result {
	r := fsapi.NewRequest(cred)
	var id record.RequestID
	if q.Operation == fsapi.Create || q.Operation == fsapi.Write {
		l.mutated = true
		id = record.RequestID{Session: l.session, Number: l.number + 1}
	}
	if err := l.client.dispatch(ctx, r, q, id); err != nil {
		return failed(err)
	}
	if id.Valid() {
		l.number++
	}
	out, err := r.Completion().Wait(context.WithoutCancel(ctx))
	if err != nil {
		return failed(fsapi.IO)
	}
	return out
}

// Observe consumes only the last step. The endpoint must first verify
// positive delivery of the whole NFS answer, including post-op attributes.
func (l *LabOrigin) Observe(at LabStep) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.current() || !l.active || l.last != at || l.need.Operation == fsapi.Sync {
		return fsapi.Stale
	}
	l.active, l.mutated = false, false
	return nil
}
