package simtest

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
	"time"

	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/fence"
	"git.buetow.org/homelabfs/internal/sim"
)

// SN06 harness: the coordination-fault scenario F03 (Simulation.md "F03:
// etcd-only partition, then replication-only partition") on top of RC08's
// FenceWorld. Real parts, beyond RC08's: one coord.MemoryClient per node,
// so MemoryClient.SetPartition cuts a single node's coordination traffic
// (an etcd-only partition) and kills only that node's policy watch; the
// node's serving gate (recovery/fence) detects through that watch,
// revalidates through that client and closes through a participant whose
// grant reader is that client; promise floors stay armed through
// authz.SetPromiseFloor (NewFence). The replication-only partition drops
// every bus message to and from a node.
//
// Glue the harness supplies, because the pieces do not exist yet:
//
//   - the serving path has no gate hook, so a bus fault enforces each node's
//     gate: while A's gate is not SERVING, requests reaching A (admission)
//     and A's grants, publications and replies (completion) are held; while
//     an origin's gate is not SERVING, PUBLISHED to it (its completion) is
//     held. A gated node's own new calls are refused at its gate. Held work
//     resumes when the gate reopens. Acceptances as M are not gated (the P7
//     open question, Simulation.md F03; no cell depends on it);
//   - each closure has its own coord.Memory (NewFence); in the three-primary
//     world a machine's partition is applied to its client in every closure;
//   - the controller's acknowledgement of a withdrawal is immediate;
//   - neither B's memory recipient nor A's learns the other's grants, so an
//     owner write and a remote write complete in one world only while the
//     later of them is blocked anyway (the F03 cells are arranged so).

// CoordWorld is one FenceWorld with per-node coordination clients.
type CoordWorld struct {
	*FenceWorld
	Clients  [nodeCount]*coord.MemoryClient
	cwatches [nodeCount]<-chan coord.Event
	dropped  map[Node]bool
	// misclosed lists mounted view domains a buggy controller counted as
	// closed cooperatively (the cooperative-mounted-close negative).
	misclosed []fence.Key
	// acked lists owner calls a buggy A acknowledged on its authority alone
	// (the ack-on-authority negative).
	acked []*Call
}

// NewCoord arms a world for F03: RC08's fence machine, one daemon client
// per node with its own policy watch, and the gate-enforcing bus fault.
func NewCoord(w *World) *CoordWorld {
	cw := &CoordWorld{FenceWorld: NewFence(w), dropped: map[Node]bool{}}
	s, err := cw.ctl.GetPolicy(cw.Ctx)
	if err != nil {
		cw.fatal("policy read: %v", err)
	}
	for n := range nodeCount {
		if cw.Clients[n], err = cw.Coord.Connect(coord.Daemon); err != nil {
			cw.fatal("coord connect %s: %v", n, err)
		}
		if cw.cwatches[n], err = cw.Clients[n].WatchPolicy(cw.Ctx, s.WatchRevision); err != nil {
			cw.fatal("watch %s: %v", n, err)
		}
	}
	cw.Bus.Fault(cw.drop)
	cw.Bus.Fault(cw.gate)
	return cw
}

func (cw *CoordWorld) serving(n Node) bool { return cw.Gates[n].State() == fence.Serving }

// gate holds admissions and completions of gated nodes (see the glue note).
func (cw *CoordWorld) gate(m *Message) Action {
	if !cw.serving(NodeA) {
		if m.To == NodeA && m.Label == "request" || m.From == NodeA && slices.Contains([]string{"grant", "published", "reply"}, m.Label) {
			return Hold
		}
	}
	if m.Label == "published" && !cw.serving(m.To) {
		return Hold
	}
	return Deliver
}

// drop is the replication-only partition: every message to or from a
// dropped node is lost.
func (cw *CoordWorld) drop(m *Message) Action {
	if cw.dropped[m.From] || cw.dropped[m.To] {
		return Drop
	}
	return Deliver
}

// DropLinks drops every bus link to and from n; its coordination client
// stays healthy.
func (cw *CoordWorld) DropLinks(n Node) { cw.dropped[n] = true }

// PartitionCoord partitions n's coordination client only. Its policy watch
// fails and its gate detects authority uncertainty; no other node's watch
// fails.
func (cw *CoordWorld) PartitionCoord(n Node) {
	cw.Clients[n].SetPartition(true)
	err := cw.awaitWatchFailure(n)
	if derr := cw.Gates[n].Detect(cw.Ctx, "policy watch: "+err.Error()); derr != nil {
		cw.fatal("detect %s: %v", n, derr)
	}
	for o := range nodeCount {
		if o == n || cw.cwatches[o] == nil {
			continue
		}
		select {
		case ev, ok := <-cw.cwatches[o]:
			if !ok || ev.Err != nil {
				cw.fatal("watch at %s failed on %s's partition: %v", o, n, ev.Err)
			}
		default:
		}
	}
}

// awaitWatchFailure drains n's watch until its terminal error.
func (cw *CoordWorld) awaitWatchFailure(n Node) error {
	timeout := time.After(5 * time.Second)
	for {
		select {
		case ev, ok := <-cw.cwatches[n]:
			if !ok || ev.Err != nil {
				cw.cwatches[n] = nil
				return cmp.Or(ev.Err, coord.ErrUnavailable)
			}
		case <-timeout:
			cw.fatal("watch at %s did not fail", n)
			return nil
		}
	}
}

// HealCoord heals n's client. Gates are told, and stay as they are.
func (cw *CoordWorld) HealCoord(n Node) {
	cw.Clients[n].SetPartition(false)
	cw.Gates[n].QuorumRestored()
}

// AuthorityHealthy reports whether n's own client still reads no
// allocation above Auth1: coordination holds no successor.
func (cw *CoordWorld) AuthorityHealthy(n Node) bool {
	_, err := cw.Clients[n].GetGrant(cw.Ctx, cw.volume)
	return errors.Is(err, coord.ErrNotFound)
}

// RevalidateAt runs the P7 reopen procedure at a gated n through n's own
// client: the G-06 check, a fresh grant read against the floor, the
// written withdrawal and the controller's acknowledgement. It returns why
// the gate stays closed, and releases held work once it serves.
func (cw *CoordWorld) RevalidateAt(n Node) error {
	g := cw.Gates[n]
	if g.State() == fence.Gated {
		v, err := cw.countersVia(n)
		if err != nil {
			return err
		}
		g06 := !cw.machines[NodeA].down && !cw.dropped[NodeA] && !cw.cut[NodeA] && cw.Launch(NodeA) == cw.Authority.Sequencer
		if err := g.Revalidate(cw.Ctx, fence.Revalidation{G06: g06, Volumes: []fence.VolumeCounters{v}}); err != nil {
			return err
		}
	}
	w := g.Withdrawal()
	cw.FenceWorld.acked[n] = append(cw.FenceWorld.acked[n], w)
	if err := g.Acknowledged(w); err != nil {
		return err
	}
	cw.Bus.Release(func(*Message) bool { return true })
	return nil
}

// countersVia is FenceWorld.counters with n's own grant read.
func (cw *CoordWorld) countersVia(n Node) (fence.VolumeCounters, error) {
	e, t := cw.floor(n).Effective()
	v := fence.VolumeCounters{Volume: cw.volume, InstalledEpoch: cw.Authority.Volumes[0].Epoch, FloorEpoch: e, FloorTerm: t}
	a, err := cw.Clients[n].GetGrant(cw.Ctx, cw.volume)
	switch {
	case err == nil:
		v.Granted, v.GrantEpoch, v.GrantTerm = true, a.Grant.History.Epoch, a.Grant.History.CoordinatorTerm
	case !errors.Is(err, coord.ErrNotFound):
		return v, fmt.Errorf("%s grant read: %w", n, err)
	}
	return v, nil
}

// CloseRoundVia is FenceWorld.CloseRound with each participant reading
// grants through its own node's client. A node whose links drop answers
// nothing: its domains become UNKNOWN whatever coordination holds.
func (cw *CoordWorld) CloseRoundVia(nodes ...Node) {
	for _, n := range nodes {
		for _, d := range cw.domainsOf(n) {
			_ = cw.Closer.Request(d.Key)
			if cw.dropped[n] || cw.cut[n] || cw.paused[n] || cw.machines[n].down {
				_ = cw.Closer.Unknown(d.Key, "no reply")
				continue
			}
			pred, pr := cw.resolve(d.Predecessor)
			p, err := fence.NewParticipant(fence.ParticipantConfig{Domain: d, Predecessor: pred, Store: cw.Stores[n], Grants: cw.Clients[n], Flush: noneGranted{}})
			if err != nil {
				cw.fatal("participant %s: %v", d.Key, err)
			}
			r, err := p.Close(cw.Ctx, pr)
			if err != nil {
				_ = cw.Closer.Unknown(d.Key, err.Error())
				continue
			}
			if err := cw.Closer.Reply(cw.Ctx, r); err != nil && !errors.Is(err, fence.ErrG08) {
				cw.fatal("reply %s: %v", d.Key, err)
			}
		}
	}
}

// SubmitAt is a client call at n through n's gate: A's own call is an
// owner write; a refused call stays pending.
func (cw *CoordWorld) SubmitAt(n Node, attempt string, in Intent) *Call {
	if cw.Gates[n].Admit(fence.Mutation) != nil {
		before := len(cw.History.calls)
		cw.GatedCall(n, attempt, in)
		return cw.History.calls[before]
	}
	if n == NodeA {
		return cw.SubmitOwner(attempt, in)
	}
	return cw.Submit(n, attempt, in)
}

// CountMountedAsClosed is the cooperative-mounted-close bug: the controller
// counts n's mounted view domains as closed by n's REFUSED reply. It
// returns the real closer's verdict on such a record; the bug keeps its own
// tally regardless.
func (cw *CoordWorld) CountMountedAsClosed(n Node) error {
	var errs []error
	for _, d := range cw.domainsOf(n) {
		if d.Kind != fence.View || !d.Mounted || cw.Closer.State(d.Key) == fence.Closed {
			continue
		}
		_, pr := cw.resolve(d.Predecessor)
		cw.misclosed = append(cw.misclosed, d.Key)
		errs = append(errs, cw.Closer.Reply(cw.Ctx, fence.Reply{Domain: d.Key, Answer: fence.AnswerClosed, Promise: mustPromise(cw, pr)}))
	}
	return errors.Join(errs...)
}

// AckOnAuthority is the ack-on-authority bug: A replies success to its
// owner write c without B's acceptance.
func (cw *CoordWorld) AckOnAuthority(c *Call) {
	cw.acked = append(cw.acked, c)
	tc := &cw.History.Trace.Calls[c.index]
	tc.Reply = &sim.ConcurrentResult{Status: "committed", Code: "ok", Origin: tc.Origin, Object: cw.File(), Offset: c.Intent.Offset, Count: int64(len(c.Intent.Data))}
	tc.Returned = cw.History.next()
}

// Check is the F03 direct assertion: RC08's gate check, mounted view
// domains counted as cooperatively closed, and no early success (an owner
// write at A replied without B's RESULT acceptance received at A).
func (cw *CoordWorld) Check() []string {
	out := cw.GateCheck()
	for _, k := range cw.misclosed {
		out = append(out, fmt.Sprintf("cooperative close of mounted view domain %s", k))
	}
	for i, c := range cw.History.calls {
		if c.Node != NodeA || cw.History.Trace.Calls[i].Reply == nil || cw.History.Trace.Calls[i].Reply.Status != "committed" {
			continue
		}
		if o := cw.A.owner; o == nil || o.call != c || !o.replied {
			out = append(out, fmt.Sprintf("A replied success for %s without B's acceptance", c.Attempt))
		}
	}
	slices.Sort(out)
	return out
}

func mustPromise(cw *CoordWorld, pr record.TransitionPromise) []byte {
	b, err := record.EncodeTransitionPromise(pr)
	if err != nil {
		cw.fatal("encode promise: %v", err)
	}
	return b
}
