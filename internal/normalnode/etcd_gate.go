package normalnode

// The etcd gate of a node that serves (task ad5, T13; docs/spec/Takeover/08-rc01-close-and-notes.md, "Detected
// versus fence-completed records"). It is no right of the node: a right that stopped never comes back
// (stopped_gates.go), and this gate opens again. When it opens is not known here (internal/recovery/etcdgate).
//
// Closed, this node takes no call, no request of another node and no read as A, and ends no call with
// what is only true while the authority is. What was taken before goes on, M's acceptances too: nobody hears of it
// before the gate is open.

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/promise"
	"git.buetow.org/homelabfs/internal/replication/sequencer"
)

// ErrEtcdGate reports that the etcd gate is closed.
var ErrEtcdGate = errors.New("normalnode: the etcd gate is closed")

// EtcdGate is closed at first. It is open for one authority. A nil one is always open.
type EtcdGate struct {
	node *Node
	saw  atomic.Uint64 // see Saw

	mu      sync.RWMutex // held for reading while a call is ended
	open    record.Hash  // zero while closed
	ended   record.Hash  // the authority that it never opens for again
	changed chan struct{}
}

// startEtcdGate makes the gate before anything is installed.
func (n *Node) startEtcdGate(c ReplicationConfig) error {
	if !c.EtcdGate {
		return nil
	}
	if n.promises == nil || n.takeover == nil || c.Client == nil {
		return errors.New("normalnode: the etcd gate needs the promise floor, the takeover start and the client path")
	}
	n.repl.etcdGate = &EtcdGate{node: n, changed: make(chan struct{})}
	return nil
}

// EtcdGate is the gate, or nil without ReplicationConfig.EtcdGate.
func (n *Node) EtcdGate() *EtcdGate { return n.repl.etcdGate }

// Close closes the gate. Once it returns no call ends with a success. It waits for no disk and no node.
func (g *EtcdGate) Close() { g.set(record.Hash{}, record.Hash{}) }

// End closes it for good under authority. The calls that wait end in doubt, as nothing will tell more.
func (g *EtcdGate) End(authority record.Hash) { g.set(record.Hash{}, authority) }

// Open opens it for authority. It opens nothing for another one that is installed meanwhile.
func (g *EtcdGate) Open(authority record.Hash) { g.set(authority, record.Hash{}) }

func (g *EtcdGate) set(open, ended record.Hash) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if ended != (record.Hash{}) {
		g.ended = ended
	}
	if open == g.ended {
		open = record.Hash{}
	}
	g.open = open
	close(g.changed)
	g.changed = make(chan struct{})
}

// opened says whether the gate is open for authority.
func (g *EtcdGate) opened(authority record.Hash) bool {
	if g == nil {
		return true
	}
	g.mu.RLock()
	defer g.mu.RUnlock()
	return authority != (record.Hash{}) && g.open == authority
}

// end runs fn, which ends a call, if the gate is open for authority; the gate cannot close meanwhile. Else it gives what
// to wait for, or says that there is nothing to wait for.
func (g *EtcdGate) end(authority record.Hash, fn func()) (changed <-chan struct{}, ended bool) {
	g.mu.RLock()
	defer g.mu.RUnlock()
	if authority != (record.Hash{}) && g.open == authority {
		fn()
		return nil, false
	}
	return g.changed, authority != (record.Hash{}) && authority == g.ended
}

// hashNow is the authority that is installed, or zero.
func (r *Replication) hashNow() record.Hash {
	hash, _ := r.installedHash()
	return hash
}

// gated is admits behind the gate. A call that it lets through just before the gate closes is one that was taken before.
func (c *Client) gated(command fsapi.Command) (read bool, err error) {
	if a, hash, _, ok := c.repl.installedAt(); c.repl.onlyCopies(c.repl.hashNow()) {
		if ok && c.repl.leavesJournal(a, hash) {
			return false, ErrNotFirstLaunch
		}
		return false, ErrKeepsCopies
	}
	read, err = c.admits(command)
	if err == nil && c.repl.etcdGate != nil && !c.repl.etcdGate.opened(c.repl.hashNow()) {
		err = fmt.Errorf("%w: %w", ErrEtcdGate, fsapi.Unavailable)
	}
	return read, err
}

// finishGated ends a call once the gate is open. What says nothing about the volume passes at once. A read waits as
// long as a read may take and is Unavailable then; a mutation waits as long as this node runs and is in doubt then, as
// a success may have been selected and nobody was told.
func (c *Client) finishGated(call clientCall, result fsapi.Result, read bool) {
	g := c.repl.etcdGate
	if g == nil || result.Code == fsapi.Unavailable || result.Code == fsapi.IO || result.Code == fsapi.Busy {
		finish(call.request, result)
		return
	}
	untold := fsapi.Unavailable
	if result.Code == fsapi.OK && !read {
		untold = fsapi.IO
	}
	var late <-chan time.Time
	if read {
		timer := time.NewTimer(c.timeout)
		defer timer.Stop()
		late = timer.C
	}
	for {
		changed, ended := g.end(c.repl.hashNow(), func() { finish(call.request, result) })
		if changed == nil {
			return
		}
		if !ended {
			select {
			case <-changed:
				continue
			case <-late:
			case <-c.halted.Done():
			}
		}
		if untold == fsapi.IO {
			c.doubts(call, true)
		}
		finish(call.request, fsapi.Result{Code: untold})
		return
	}
}

// refuseGated denies a new request at an A whose gate is closed. One that A has already may have a grant, and goes on.
func (r *Replication) refuseGated(ctx context.Context, cl *closure, q sequencer.Request) (sequencer.Event, bool, error) {
	if r.etcdGate.opened(cl.hash) || cl.machine.InUse(q.Wire.Operation) {
		return sequencer.Event{}, false, nil
	}
	return cl.unavailable(ctx, q)
}

// readsGated refuses a read at such an A. The node that asks gets no answer, as from an A that is not READY.
func (r *Replication) readsGated() error {
	if r.etcdGate != nil && !r.etcdGate.opened(r.hashNow()) {
		return ErrEtcdGate
	}
	return nil
}

// Installed is the installed authority, or ok is false.
func (g *EtcdGate) Installed() (a record.NormalAuthority, hash record.Hash, ok bool) {
	r := g.node.repl
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.authority == nil || r.closed {
		return a, hash, false
	}
	return *r.authority, r.hash, true
}

// Saw notes the ID of the etcd that the last look saw, 0 if it failed, for what this node says of itself (ownFacts).
func (g *EtcdGate) Saw(store uint64) { g.saw.Store(store) }

// Local is this launch.
func (g *EtcdGate) Local() record.Launch { return g.node.repl.local }

// Holds is nil if this node itself has nothing against serving under hash: the authority is installed, no promise and
// no takeover step closed it here, and the launch of A that it names is this one or has a READY session with it. A session
// is between two launches and dies with either, so A has gone on since.
func (g *EtcdGate) Holds(hash record.Hash) error {
	a, installed, ok := g.Installed()
	if !ok || installed != hash {
		return fmt.Errorf("%w: the authority is not installed", ErrNotReady)
	}
	if err := g.node.promises.Closed(a); err != nil {
		return err
	}
	rights, err := g.node.rightsUnder(a, hash)
	if err != nil {
		return err
	}
	for _, right := range rights {
		select {
		case <-right.Stopped():
			return ErrGateStopped
		default:
		}
	}
	r := g.node.repl
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.local != a.Sequencer && !r.readyWithLocked(a.Sequencer) {
		return fmt.Errorf("%w: no READY session with the launch of A", ErrNotReady)
	}
	return nil
}

// Floor is the effective floor of volume.
func (g *EtcdGate) Floor(volume record.UUID) (epoch, term uint64, err error) {
	l, err := g.lineage(volume)
	if err != nil {
		return 0, 0, err
	}
	f, err := g.node.promises.Floor(l)
	if err != nil {
		return 0, 0, err
	}
	epoch, term = f.Effective()
	return epoch, term, nil
}

// Raise writes the floor of a grant that etcd has (P1c), as the start of this node would. It waits for no other write.
func (g *EtcdGate) Raise(ctx context.Context, volume record.UUID, grant coord.Allocation) error {
	l, err := g.lineage(volume)
	if err != nil {
		return err
	}
	_, err = g.node.promises.TryStartup(ctx, l, nil, readGrant(grant))
	return err
}

func (g *EtcdGate) lineage(volume record.UUID) (promise.Lineage, error) {
	a, _, ok := g.Installed()
	if !ok {
		return promise.Lineage{}, ErrNotReady
	}
	return promise.Lineage{Cluster: a.Cluster, Generation: a.RecoveryGeneration, Volume: volume}, nil
}

// readGrant is a grant that was read already.
type readGrant coord.Allocation

func (o readGrant) GetGrant(context.Context, fsapi.UUID) (coord.Allocation, error) {
	return coord.Allocation(o), nil
}
