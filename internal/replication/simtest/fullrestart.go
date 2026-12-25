package simtest

import (
	"fmt"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/fullrestart"
	"git.buetow.org/homelabfs/internal/recovery/selection"
	"git.buetow.org/homelabfs/internal/recovery/transition"
	"git.buetow.org/homelabfs/internal/replication/origin"
	"git.buetow.org/homelabfs/internal/sim"
)

// RC16 harness: R09, all nodes reboot (Takeover.md "R08 and R09 simulation
// step lists"; Simulation.md "Full-cluster restart scenario R09 (RC16)").
// It reuses the RC13 world and workload: interleaved origins C, D, E with
// the last slot left in one of the six boundary classes. Then every node
// crashes at once (RAM lost, disks intact) and the sim host reboots, which
// changes the sim broker's host boot ID. The survey is the real RC16
// fullrestart.Coordinator over RC11 selection, with the sim broker's launch
// guard as the only exclusion evidence.
//
// Mapping onto the spec world (decided 2026-12-12 under the owner's
// delegation; the owner may override): N0 = A, N1 = B, N2 = C form R; W = D
// is the outside origin, and E is a second outside origin, so S has five
// members and every one of the 5! = 120 restart orders runs (a superset of
// the spec's 24). The world has one closure; the two-closure case (A = N0
// and A = N1) runs on fullrestart's pure fixtures. One boundary class is
// seeded per world; the 48 worlds cover all six.
//
// Glue the harness supplies, because the pieces are not wired yet (W1):
//
//   - a node's contribution depends only on its own intact disk, so each
//     world restarts its nodes once, in an order that rotates across the
//     worlds, reads every disk, and replays the boots in all 120 orders
//     into fresh coordinators;
//   - sealed close reports are built from the durable frames as in the RC13
//     survey (COMPLETE when the origin chose anything; issued through its
//     last grant on A's durable ledger); A and B, which issued nothing as
//     origins, report SEALED_EMPTY;
//   - the successor's view is the baseline plus the selected cut, applied
//     by the harness (the write-only workload); MATERIALIZING and
//     INSTALLING belong to the RC13 driver and are not rerun here.

// SimBroker is the sim-only fence broker: it enrolls every sim node and
// keeps a durable launch guard with the sim host boot ID of every launch.
type SimBroker struct {
	seed       uint64
	boot       int
	continuous bool
	launches   []fullrestart.GuardLaunch
}

func (b *SimBroker) bootID() record.UUID {
	return sim.UUID(b.seed, fmt.Sprintf("host-boot/%d", b.boot))
}

// Launch records a guarded launch under the current host boot ID.
func (b *SimBroker) Launch(l record.Launch) {
	b.launches = append(b.launches, fullrestart.GuardLaunch{Launch: l, HostBoot: b.bootID()})
}

// HostReboot ends every guest of the current host boot.
func (b *SimBroker) HostReboot() { b.boot++ }

// RestoreOlderCopy replaces the guard registry by an older copy: it is no
// longer continuous, so it proves nothing.
func (b *SimBroker) RestoreOlderCopy() { b.continuous = false }

// Guard is the broker's current view.
func (b *SimBroker) Guard() fullrestart.Guard {
	return fullrestart.Guard{Continuous: b.continuous, OnlyPath: true, CurrentBoot: b.bootID(), Launches: append([]fullrestart.GuardLaunch(nil), b.launches...)}
}

// RestartWorld is one RC13 world after an all-node crash and host reboot.
type RestartWorld struct {
	*TransitionWorld
	Old, New   [nodeCount]record.Launch
	Broker     *SimBroker
	RC13Digest record.Hash // the RC13 survey's cut of the same disks, before the all-node crash
	committed  map[record.UUID]bool
	contrib    [nodeCount]fullrestart.Contribution
}

// NewRestart seeds class, crashes all five nodes, reboots the sim host and
// restarts every node once in the rotate-th order, reading its disk.
func NewRestart(w *World, class string, rotate int) *RestartWorld {
	tw := NewTransition(w, class, transition.TriggerCold)
	rw := &RestartWorld{TransitionWorld: tw, Broker: &SimBroker{seed: w.Seed, continuous: true}, committed: map[record.UUID]bool{}}
	for _, n := range allNodes() {
		rw.Old[n] = w.Launch(n)
		rw.Broker.Launch(rw.Old[n])
	}
	digest := tw.cutDigest()
	if digest == nil {
		tw.fatal("simtest: RC13 survey selects no cut")
	}
	rw.RC13Digest = record.Hash(digest)
	for _, c := range tw.Calls {
		st := tw.Status(c)
		rw.committed[c.ID] = st.State >= origin.Committed && st.State != origin.Declined && !st.NoEffect
	}
	for _, n := range []Node{NodeB, NodeC, NodeD, NodeE} {
		w.Crash(n)
	}
	rw.Broker.HostReboot()
	orders := restartOrders()
	for _, n := range orders[rotate%len(orders)] {
		w.Restart(n)
		rw.New[n] = w.Launch(n)
		rw.Broker.Launch(rw.New[n])
		rw.contrib[n] = rw.contribution(n)
	}
	return rw
}

// contribution reads n's intact disk: A's durable ledger, or an origin's
// durable frames.
func (rw *RestartWorld) contribution(n Node) fullrestart.Contribution {
	var c fullrestart.Contribution
	ledger := rw.ledgerGrants()
	disk := sealedDisk(rw.Old[n], nil)
	c.Disk = &disk
	if n == NodeA {
		disk = rw.ledgerDisk(rw.Old[n])
		c.Grants = ledger
		c.Ledger, c.Frontier = rw.Old[NodeA], &selection.Frontier{Basis: selection.FrontierSurvey}
		frames := rw.A.Ledger.Frames()[:rw.A.Ledger.Durable()]
		if len(frames) > 0 {
			last, err := record.NormalReference(frames[len(frames)-1])
			if err != nil {
				rw.fatal("ledger: %v", err)
			}
			c.Sources = append(c.Sources, record.SourceCoverage{Stream: last.Stream, Holder: rw.Old[n], Through: last.Sequence, Last: last})
		}
		for _, g := range ledger {
			c.Frontier.Through = max(c.Frontier.Through, g.Serial)
		}
	}
	state := uint8(2)
	if n != NodeA && n != NodeB {
		state = rw.originFrames(n, &c)
	}
	var issued uint64
	for _, g := range ledger {
		if g.Origin == rw.Old[n] {
			issued = max(issued, g.Serial)
		}
	}
	c.Reports = append(c.Reports, selection.CloseReport{OriginCloseReport: record.OriginCloseReport{Origin: rw.Old[n], Reporter: rw.Old[n], State: state, IssuedThrough: issued}})
	return c
}

// ledgerGrants decodes the grants on A's durable ledger.
func (rw *RestartWorld) ledgerGrants() []selection.Grant {
	var out []selection.Grant
	for _, raw := range rw.A.Ledger.Frames()[:rw.A.Ledger.Durable()] {
		r, err := record.DecodeNormal(raw)
		if err != nil {
			rw.fatal("ledger: %v", err)
		}
		ref, err := record.NormalReference(raw)
		if err != nil {
			rw.fatal("ledger: %v", err)
		}
		if g, ok := r.Payload.(record.NormalGrant); ok {
			out = append(out, selection.GrantOf(ref, g))
		}
	}
	return out
}

// originFrames adds an origin's durable choices, results and coverage and
// returns its report state (COMPLETE when it chose anything).
func (rw *RestartWorld) originFrames(n Node, c *fullrestart.Contribution) uint8 {
	raws, refs, err := rw.rawFrames(n)
	if err != nil {
		rw.fatal("frames %s: %v", n, err)
	}
	*c.Disk = sealedDisk(rw.Old[n], refs)
	state := uint8(2)
	for i, raw := range raws {
		r, err := record.DecodeNormal(raw)
		if err != nil {
			rw.fatal("decode %s: %v", n, err)
		}
		switch p := r.Payload.(type) {
		case record.OriginChoice:
			c.Choices, state = append(c.Choices, selection.ChoiceOf(refs[i], p)), 3
		case record.NormalResult:
			c.Results = append(c.Results, selection.ResultOf(refs[i], p))
		}
	}
	if len(refs) > 0 {
		last := refs[len(refs)-1]
		c.Sources = append(c.Sources, record.SourceCoverage{Stream: last.Stream, Holder: rw.Old[n], Through: last.Sequence, Last: last})
	}
	return state
}

// Survey starts a fresh coordinator over the installed authority, with the
// sim broker enrolling every node.
func (rw *RestartWorld) Survey() *fullrestart.Coordinator {
	cfg := fullrestart.Config{Observer: rw.New[NodeB], Predecessors: []fullrestart.Predecessor{{Authority: rw.Authority, Launches: rw.Old[:]}}}
	for _, m := range rw.machines {
		cfg.Enrolled = append(cfg.Enrolled, m.id)
	}
	c, err := fullrestart.New(cfg)
	if err != nil {
		rw.fatal("survey: %v", err)
	}
	c.SetGuard(rw.Broker.Guard())
	return c
}

// Boot hands n's cold boot and disk contribution to the survey.
func (rw *RestartWorld) Boot(c *fullrestart.Coordinator, n Node) {
	if err := c.Boot(rw.New[n]); err != nil {
		rw.fatal("boot %s: %v", n, err)
	}
	if err := c.Contribute(rw.New[n], rw.contrib[n]); err != nil {
		rw.fatal("contribute %s: %v", n, err)
	}
}

// Phases is every node's survey phase.
func (rw *RestartWorld) Phases(c *fullrestart.Coordinator) map[Node]fullrestart.Phase {
	out := map[Node]fullrestart.Phase{}
	for _, n := range allNodes() {
		out[n] = c.Phase(rw.machines[n].id)
	}
	return out
}

// Observed is the reports' diagnostic observation time.
func (rw *RestartWorld) Observed() time.Time { return time.Unix(1_700_000_000, 0).UTC() }

// OutsideOnlyFragment reports whether D holds a durable COMMIT that no
// other disk holds: the only durable fragment of a committed slot.
func (rw *RestartWorld) OutsideOnlyFragment() bool {
	for _, ch := range rw.contrib[NodeD].Choices {
		if !ch.Commit {
			continue
		}
		elsewhere := false
		for _, n := range allNodes() {
			for _, o := range rw.contrib[n].Choices {
				elsewhere = elsewhere || n != NodeD && o.Grant == ch.Grant
			}
		}
		if !elsewhere {
			return true
		}
	}
	return false
}

// Serve records B's first read as the successor: the baseline with the
// selected cut's committed writes applied in serial order.
func (rw *RestartWorld) Serve(s fullrestart.Status) {
	v := cloneView(rw.baselineView())
	for _, slot := range s.Decision.Cut {
		c := rw.callOf(slot.Grant)
		if c == nil {
			rw.fatal("simtest: cut slot %d names no call", slot.Serial)
		}
		if slot.Outcome == selection.OutcomeCommit {
			applyWrite(&v, rw.File(), c.Intent)
			v.Cut = append(v.Cut, identity(c.ID))
		}
	}
	rw.record(NodeB, "after-restart", v)
}

// Preserved checks the cut against the pre-crash state: every call is in
// the cut once, committed exactly when its origin had durably committed
// it (so every acknowledged operation is kept).
func (rw *RestartWorld) Preserved(s fullrestart.Status) []string {
	var out []string
	seen := map[record.UUID]int{}
	for _, slot := range s.Decision.Cut {
		c := rw.callOf(slot.Grant)
		if c == nil {
			out = append(out, fmt.Sprintf("slot %d names no call", slot.Serial))
			continue
		}
		seen[c.ID]++
		if rw.committed[c.ID] != (slot.Outcome == selection.OutcomeCommit) {
			out = append(out, fmt.Sprintf("%s resolved as %d", c.Attempt, slot.Outcome))
		}
	}
	for _, c := range rw.Calls {
		if seen[c.ID] != 1 {
			out = append(out, fmt.Sprintf("%s in the cut %d times", c.Attempt, seen[c.ID]))
		}
	}
	return out
}

func allNodes() []Node { return []Node{NodeA, NodeB, NodeC, NodeD, NodeE} }

// restartOrders is every order of the five nodes.
func restartOrders() [][]Node {
	out := [][]Node{{}}
	for _, n := range allNodes() {
		var next [][]Node
		for _, p := range out {
			for i := 0; i <= len(p); i++ {
				q := append(append(append([]Node{}, p[:i]...), n), p[i:]...)
				next = append(next, q)
			}
		}
		out = next
	}
	return out
}
