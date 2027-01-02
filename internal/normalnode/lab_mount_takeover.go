package normalnode

// The lab mount over a takeover (ClientOptions.LabTakeover, task ad5; docs/design/Lab-mount.md, "Over a takeover"). Without it the end
// of the session with A ends the mount. With it the calls at C wait:
//
//   - a call that had no effect gets Unavailable, and the client asks again;
//   - a change in doubt has no answer until somebody knows it: A on the next session, or, once a takeover is done, the view that it left;
//   - a sync is asked for again until it is done. The front end calls it behind a change within one RPC, and that RPC must not be
//     repeated as if nothing had happened.
//
// Only a failed sync of this node's own disk ends the mount, or that this node is the sequencer: such a node takes no client.

import (
	"context"
	"errors"
	"slices"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/nextview"
	"git.buetow.org/homelabfs/internal/recovery/survey"
	"git.buetow.org/homelabfs/internal/replication/origin"
)

// doubtPause is between two looks at a change in doubt, and between two tries of a sync.
const doubtPause = 100 * time.Millisecond

// doubt is what a call leaves for its caller: the change of which nobody knows here whether it was done, or that a sync failed for good.
type doubt struct {
	operation record.UUID // zero: nothing is in doubt
	sent      record.UUID // the last request of the call
	done      bool        // it was done, but this node could not say so under that authority any more (finishGated)
	object    fsapi.ObjectID
	hash      record.Hash // of the authority that it was sent under
	origin    *origin.Origin
	answer    *nextview.Answer // what the first takeover behind it said: a later one may not have it any more
	lost      bool             // of a sync: this node's disk, or its room for one, failed
}

// itself is what this node made of the change, if it was that far: the origin has its result on the disk.
func (d *doubt) itself() (a nextview.Answer, ok bool) {
	value, noEffect, ok := d.origin.OwnResult(d.operation)
	return nextview.Answer{Operation: d.operation, NoEffect: noEffect, Value: value}, ok
}

// sends notes what a call sends, for the case that it ends in doubt.
func (d *doubt) sends(operation record.UUID, object fsapi.ObjectID, hash record.Hash, o *origin.Origin) {
	if d != nil {
		*d = doubt{sent: operation, object: object, hash: hash, origin: o}
	}
}

// doubts notes that the call is in doubt. Until settled gives it back the origin forgets nothing that is over.
func (c *Client) doubts(call clientCall, done bool) {
	if d := call.doubt; d != nil && d.sent.Valid() && !d.operation.Valid() {
		d.operation, d.done = d.sent, done
		c.open.Add(1)
	}
}

// syncLost says whether err of a sync is one that no other try can cure.
func syncLost(err error) bool {
	return errors.Is(err, origin.ErrUncertain) || errors.Is(err, origin.ErrFull) || errors.Is(err, origin.ErrRefused)
}

// mountsHere is nil on a node that takes clients under the authority a: C, and behind a takeover the partner. With
// ClientOptions.LabPartner the partner is always one. A node that is admitted without a copy is one under each authority, in the launch that has the
// right (successor_fourth.go). A node that only
// keeps copies may be that one later. Under the first authority a launch that is not the node's first serves nobody, also if the
// others never saw an earlier one: the authority names no launch of C, so nothing else is sure to stop it.
func (c *Client) mountsHere(a record.NormalAuthority, hash record.Hash) error {
	local, over := c.repl.local, c.survives && record.TakenOver(a)
	switch {
	case c.survives && c.again && !over:
		return fsapi.Unavailable
	case local == a.Sequencer, !over && !c.partner && local == a.OwnerPartner:
		return fsapi.Unsupported
	case over && slices.Contains(survey.NoCopy(a), local.Node):
		return c.NoRight()
	case over && (local != a.OwnerPartner || c.repl.roles.succeeds(hash) == nil):
		return fsapi.Unavailable
	}
	return nil
}

// leads says whether this node became the sequencer.
func (m *LabMount) leads() bool {
	a, _, err := m.client.repl.clientAuthority()
	return err == nil && a.Sequencer == m.client.repl.local
}

// Away says that there is no session with a sequencer now, so every call waits.
func (m *LabMount) Away() bool {
	if !m.client.survives || m.Failed() {
		return false
	}
	a, _, err := m.client.repl.clientAuthority()
	if err == nil {
		_, _, err = m.client.session(a)
	}
	return err != nil || m.client.repl.Ready() != nil
}

// Quit gives the calls that wait their answer, IO. The front end waits for each call before it closes.
func (m *LabMount) Quit() { m.quits() }

// over is run for a call that may meet a takeover.
func (m *LabMount) over(ctx context.Context, cred fsapi.Cred, q fsapi.Command) fsapi.Result {
	before, _ := m.client.repl.installedHash()
	var d doubt
	r := m.once(ctx, cred, q, &d)
	if d.operation.Valid() {
		defer m.client.open.Add(-1)
		return m.settled(ctx, cred, q, &d)
	}
	// A change that leaves gave up may have ended on this node's disk since, and badly. Nobody else ends the mount then.
	if m.client.partner && r.Code == fsapi.Unavailable && d.origin != nil && errors.Is(d.origin.Blocked(), origin.ErrUncertain) {
		m.Lost()
		return failed(fsapi.IO)
	}
	// A refusal that met the change of the authority may be about that alone. It had no effect either way.
	// So may one of a node that leads now: it takes no client, but its export passes their calls on soon.
	if after, ok := m.client.repl.installedHash(); r.Code != fsapi.OK && r.Code != fsapi.IO && (!ok || after != before || m.Leads()) {
		return failed(fsapi.Unavailable)
	}
	return r
}

// settled waits until the change of d is known.
func (m *LabMount) settled(ctx context.Context, cred fsapi.Cred, q fsapi.Command, d *doubt) fsapi.Result {
	for {
		if r, known := m.becameOf(cred, q, d); known {
			return r
		}
		if m.leaves(ctx) || !m.pauses() {
			return failed(fsapi.IO)
		}
	}
}

// pauses waits for the next look. False: nobody will know any more.
func (m *LabMount) pauses() bool {
	select {
	case <-m.quit.Done():
		return false
	case <-m.client.ctx.Done():
		return false
	case <-time.After(doubtPause):
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return !m.failed
}

func (m *LabMount) becameOf(cred fsapi.Cred, q fsapi.Command, d *doubt) (r fsapi.Result, known bool) {
	c := m.client
	hash, ok := c.repl.installedHash()
	switch {
	case !ok:
		return r, false
	case hash == d.hash && !c.repl.etcdGate.opened(hash):
		return r, false // nobody is told anything under it, and if the gate ended nobody will be
	case hash == d.hash: // A sends the outcome on its next session with this node, if there is one
		st, there := d.origin.Status(d.operation)
		if !there || st.State == origin.Uncertain {
			return failed(fsapi.IO), true
		}
		r = c.settle(q, d.object, d.operation, d.origin, nil, nil)
		_, known = d.origin.Outcome(d.operation)
		return r, known || r.Code != fsapi.IO
	}
	a, found, err := m.earlier(hash, d)
	if errors.Is(err, errBeforeRollback) {
		err = nil // this launch sent it, and each launch began behind the rollback that its disk came of, so the answers would have it
	}
	if errors.Is(err, errNotTold) {
		return failed(fsapi.IO), true
	}
	if err != nil {
		return r, false
	}
	if d.done && (!found || a.NoEffect || a.Value.Code != 0) {
		return failed(fsapi.IO), true // what was done is part of every later authority: this one has another history
	}
	if r, known = toldBy(q, a, found); known {
		return r, true
	}
	d.answer = &a
	now := m.once(c.ctx, fsapi.Cred{}, fsapi.Command{Operation: fsapi.Getattr, Mount: q.Mount, Object: d.object}, nil)
	switch {
	case now.Code == fsapi.NotFound || now.Code == fsapi.Stale:
		if after, ok := c.repl.installedHash(); !ok || after != hash {
			return r, false
		}
		return failed(fsapi.Stale), true // another client removed it since
	case now.Code != fsapi.OK || now.Attr == nil:
		return r, false
	}
	return fsapi.Result{Count: int64(a.Value.AcceptedBytes), Attr: now.Attr}, true //nolint:gosec // the length of q.Data
}

var errNotTold = errors.New("normalnode: a takeover that this mount did not hear of came between, and what this one began from may lack the call")

// earlier is what became of d's change under the authorities before hash.
func (m *LabMount) earlier(hash record.Hash, d *doubt) (a nextview.Answer, found bool, err error) {
	if d.answer != nil {
		return *d.answer, true, nil
	}
	if a, found, err = m.client.repl.earlierAnswer(m.client.ctx, d.operation); err != nil || found {
		return a, found, err
	}
	k := m.client.repl.roles.succeeds(hash)
	if k == nil {
		return a, false, ErrNotReady // the authority changed since hash was read: the next look decides
	}
	if k.runs == nil {
		return a, false, nil
	}
	// The history begins at a start, and none has a slot of this node below it whose result is not on this disk.
	if a, found = d.itself(); !found && (len(k.before) == 0 || k.before[0] != d.hash) {
		err = errNotTold
	}
	return a, found, err
}

// toldBy is what the caller of q is told, from the answer that the lost sequencer gave or would have given. Not known: q was done, and
// its result needs the attributes of the object too.
func toldBy(q fsapi.Command, a nextview.Answer, found bool) (r fsapi.Result, known bool) {
	switch {
	case !found: // no slot of the old authority has it, and none ever will
		return failed(fsapi.Unavailable), true
	case a.NoEffect || a.Value.Code != 0:
		return fsapi.Result{Code: errnoOf(a.Value.Code)}, true
	case q.Operation == fsapi.Write && a.Value.AcceptedBytes != uint64(len(q.Data)):
		return failed(fsapi.IO), true
	case finds(q.Operation):
		return fsapi.Result{}, true // only names changed
	}
	return r, false
}

// syncs is a barrier that is asked for until it is done.
func (m *LabMount) syncs(ctx context.Context, cred fsapi.Cred, q fsapi.Command) fsapi.Result {
	for {
		before, _ := m.client.repl.installedHash()
		var d doubt
		r := m.once(ctx, cred, q, &d)
		after, ok := m.client.repl.installedHash()
		switch same := ok && after == before; {
		case r.Code == fsapi.OK, same && (r.Code == fsapi.NotFound || r.Code == fsapi.Stale || r.Code == fsapi.Invalid):
			return r
		case d.lost:
			m.Lost() // also if nobody waits for the answer
			return failed(fsapi.IO)
		}
		if m.leaves(ctx) || !m.pauses() {
			return failed(fsapi.IO)
		}
	}
}
