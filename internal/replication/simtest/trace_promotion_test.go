package simtest

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/promotion"
	"git.buetow.org/homelabfs/internal/recovery/selection"
	"git.buetow.org/homelabfs/internal/recovery/transition"
	"git.buetow.org/homelabfs/internal/replication/delivery"
	"git.buetow.org/homelabfs/internal/replication/origin"
	"git.buetow.org/homelabfs/internal/sim"
	"git.buetow.org/homelabfs/internal/vfs"
)

// RC14 scenarios R01, R04 and R06 (Simulation.md, "Promotion scenarios R01,
// R04, R06 (RC14)"). They drive internal/recovery/promotion against the R09
// world and the RC13 transition harness, and check every trace with
// sim.CheckConcurrentHistory. Real parts: promotion.Choose, PlanTail,
// TailPersisted, PlanFetch (over delivery.Derive), Serve, PartnerGate and
// Assess; RC11 selection.Select over A's durable ledger and the origins'
// durable frames; B's memory recipient (its RAM acceptances are the tail);
// and, for the crash path, the RC13 controller run. Glue, because nothing is
// wired yet (W1):
//
//   - the survey reads A's synced ledger (its intact disk, read by a
//     recovery-only reporter on A's node) and each live origin's durable
//     frames directly, as RC13 does; A's own sealed report names a
//     recovery-only launch of A's node as reporter;
//   - M2/M3 and the R04/partner catch-up write the planned frames to a
//     per-node crashable vfs.Simulator copy store; a receipt is read back
//     after a crash of that store, so an unsynced copy is never durable; an
//     origin's own stream counts from its origin disk;
//   - the successor's view is the baseline with the cut's committed writes
//     applied (the write-only workload), served only once Serve opens;
//   - the simtest memory recipients follow one chain of slots from the
//     baseline each (memory.checkOrder): B only sees owner slots and A only
//     W slots, so one world runs owner slots or W slots, never both;
//   - after a partner install the simtest owner glue still binds M to
//     machine B, so owner-origin service with B' RAM is not modelled; the
//     gate opening is.
//
// Every helper here is prefixed "promo" so that the parallel RC15/RC16
// branches merge without clashes.

// promoOwnerClasses are R01's owner-origin crash points: A crashes after its
// durable COMMIT with B's CHOICE acceptance only in B's RAM, after B's
// RESULT acceptance is only in B's RAM, or after A replied.
var promoOwnerClasses = []string{"commit-accept", "result-accept", "replied"}

// promoSurvey is the verified survey of a world whose A crashed (or is the
// continuous A of a partner profile), with every surveyed frame's bytes.
type promoSurvey struct {
	in     selection.Input
	frames map[record.NormalRef][]byte
}

func promoSurveyOf(w *World) promoSurvey {
	w.T.Helper()
	sv := promoSurvey{in: selection.Input{Frontier: selection.Frontier{Basis: selection.FrontierSurvey}, Admitted: w.Authority.Admitted}, frames: map[record.NormalRef][]byte{}}
	a := w.Launch(NodeA)
	sv.in.Disks = []selection.Disk{w.ledgerDisk(a), sealedDisk(w.Launch(NodeB), nil)}
	var issued uint64
	var chose bool
	var last record.NormalRef
	for _, raw := range w.A.Ledger.Frames()[:w.A.Ledger.Durable()] {
		r, err := record.DecodeNormal(raw)
		if err != nil {
			w.fatal("ledger frame: %v", err)
		}
		ref, _ := record.NormalReference(raw)
		sv.frames[ref], last = raw, ref
		switch p := r.Payload.(type) {
		case record.NormalGrant:
			g := selection.GrantOf(ref, p)
			sv.in.Grants = append(sv.in.Grants, g)
			sv.in.Frontier.Through = max(sv.in.Frontier.Through, g.Serial)
			if g.Origin == a {
				issued = max(issued, g.Serial)
			}
		case record.OriginChoice: // only A's owner-origin choices are in A's stream
			sv.in.Choices, chose = append(sv.in.Choices, selection.ChoiceOf(ref, p)), true
		case record.NormalResult:
			sv.in.Results = append(sv.in.Results, selection.ResultOf(ref, p))
		}
	}
	if last.Sequence > 0 {
		sv.in.Sources = append(sv.in.Sources, record.SourceCoverage{Stream: last.Stream, Holder: a, Through: last.Sequence, Last: last})
	}
	if issued > 0 {
		state := map[bool]uint8{false: 2, true: 3}[chose]
		reporter := record.Launch{Node: a.Node, Incarnation: w.uuid("recovery-only/A")}
		sv.in.Origins = append(sv.in.Origins, a)
		sv.in.Reports = append(sv.in.Reports, selection.CloseReport{OriginCloseReport: record.OriginCloseReport{Origin: a, Reporter: reporter, State: state, IssuedThrough: issued}})
	}
	for _, n := range []Node{NodeC, NodeD, NodeE} {
		if !w.machines[n].down {
			sv.origin(w, n)
		}
	}
	return sv
}

// origin adds one origin's durable choices, results, coverage and sealed
// report (COMPLETE when it chose anything; issued through its last grant).
func (sv *promoSurvey) origin(w *World, n Node) {
	raws, refs := promoFrames(w, n)
	l := w.Launch(n)
	sv.in.Disks = append(sv.in.Disks, sealedDisk(l, refs))
	state := uint8(2)
	for i, raw := range raws {
		sv.frames[refs[i]] = raw
		r, _ := record.DecodeNormal(raw)
		switch p := r.Payload.(type) {
		case record.OriginChoice:
			sv.in.Choices, state = append(sv.in.Choices, selection.ChoiceOf(refs[i], p)), 3
		case record.NormalResult:
			sv.in.Results = append(sv.in.Results, selection.ResultOf(refs[i], p))
		}
	}
	var issued uint64
	for _, g := range sv.in.Grants {
		if g.Origin == l {
			issued = max(issued, g.Serial)
		}
	}
	if issued == 0 {
		return
	}
	sv.in.Origins = append(sv.in.Origins, l)
	sv.in.Reports = append(sv.in.Reports, selection.CloseReport{OriginCloseReport: record.OriginCloseReport{Origin: l, Reporter: l, State: state, IssuedThrough: issued}})
	if len(refs) > 0 {
		last := refs[len(refs)-1]
		sv.in.Sources = append(sv.in.Sources, record.SourceCoverage{Stream: last.Stream, Holder: l, Through: last.Sequence, Last: last})
	}
}

// graph is the complete graph to materialize: every surveyed frame.
func (sv promoSurvey) graph() []record.NormalRef {
	out := make([]record.NormalRef, 0, len(sv.frames))
	for r := range sv.frames {
		out = append(out, r)
	}
	return promoUnion(out)
}

// delivery is the durable delivery evidence of the surveyed frames for R.
func (sv promoSurvey) delivery(w *World, replicas ...record.Launch) delivery.Input {
	in := delivery.Input{Volume: w.volume, Replicas: replicas}
	for _, r := range sv.graph() {
		in.Frames = append(in.Frames, delivery.Frame{Ref: r, Bytes: int64(len(sv.frames[r]))})
	}
	return in
}

// promoUnion is the sorted set union of ref lists.
func promoUnion(lists ...[]record.NormalRef) []record.NormalRef {
	set := map[record.NormalRef]bool{}
	for _, l := range lists {
		for _, r := range l {
			set[r] = true
		}
	}
	out := make([]record.NormalRef, 0, len(set))
	for r := range set {
		out = append(out, r)
	}
	slices.SortFunc(out, promoCmp)
	return out
}

func promoCmp(x, y record.NormalRef) int {
	if c := slices.Compare(x.Stream.Origin[:], y.Stream.Origin[:]); c != 0 {
		return c
	}
	return int(x.Sequence) - int(y.Sequence)
}

// promoFrames returns an origin's durable frames with their refs.
func promoFrames(w *World, n Node) ([][]byte, []record.NormalRef) {
	cursor, err := w.O[n].Source.Cursor(w.Ctx, nil)
	if err != nil {
		w.fatal("cursor %s: %v", n, err)
	}
	var raws [][]byte
	var refs []record.NormalRef
	for {
		raw, _, err := cursor.Next(w.Ctx)
		if errors.Is(err, io.EOF) {
			return raws, refs
		}
		if err != nil {
			w.fatal("frames %s: %v", n, err)
		}
		ref, err := record.NormalReference(raw)
		if err != nil {
			w.fatal("ref %s: %v", n, err)
		}
		raws, refs = append(raws, slices.Clone(raw)), append(refs, ref)
	}
}

// promoCall maps a grant to its workload call.
func promoCall(w *World, grant record.NormalRef) *Call {
	op, ok := w.A.grants[grant]
	if !ok {
		return nil
	}
	for _, c := range w.History.calls {
		if c.ID == op {
			return c
		}
	}
	return nil
}

// promoView is the successor's view: the baseline with every committed slot
// of the cut applied in serial order.
func promoView(w *World, d selection.Decision) sim.ConcurrentView {
	v := cloneView(w.baselineView())
	for _, s := range d.Cut {
		if s.Outcome != selection.OutcomeCommit {
			continue
		}
		c := promoCall(w, s.Grant)
		if c == nil {
			w.fatal("simtest: cut slot %d names no call", s.Serial)
			return v
		}
		applyWrite(&v, w.File(), c.Intent)
		v.Cut = append(v.Cut, identity(c.ID))
	}
	return v
}

// promoCommitted is the seeded truth for the no-lost-history check: an
// owner slot is committed when A holds its durable COMMIT, a W slot when
// its origin does.
func promoCommitted(w *World, c *Call) bool {
	if c.Node == NodeA {
		o := w.A.owner
		return o != nil && o.call == c && o.choice.Kind != 0
	}
	st := w.Status(c)
	return st.State >= origin.Committed && st.State != origin.Declined && !st.NoEffect
}

// promoLost lists cut slots that disagree with the seeded truth and granted
// calls that are not in the cut exactly once.
func promoLost(w *World, d selection.Decision) []string {
	var out []string
	seen := map[record.UUID]int{}
	for _, s := range d.Cut {
		c := promoCall(w, s.Grant)
		if c == nil {
			out = append(out, fmt.Sprintf("slot %d names no call", s.Serial))
			continue
		}
		seen[c.ID]++
		if promoCommitted(w, c) != (s.Outcome == selection.OutcomeCommit) {
			out = append(out, fmt.Sprintf("%s resolved as %d", c.Attempt, s.Outcome))
		}
	}
	for g, op := range w.A.grants {
		if w.A.Ledger.installed(g) && seen[op] != 1 {
			out = append(out, fmt.Sprintf("granted op %x in the cut %d times", op[:4], seen[op]))
		}
	}
	return out
}

func promoRecord(w *World, n Node, id string, v sim.ConcurrentView) {
	h := w.History
	at := h.next()
	h.Trace.Reads = append(h.Trace.Reads, sim.ConcurrentRead{ID: "read:" + id, Origin: h.origin(n), Invoked: at, Returned: h.next(), View: v})
}

func promoUnavailable(w *World, n Node, id, reason string) {
	h := w.History
	at := h.next()
	h.Trace.Reads = append(h.Trace.Reads, sim.ConcurrentRead{ID: "read:" + id, Origin: h.origin(n), Invoked: at, Returned: h.next(), Unavailable: true, Reason: reason})
}

// promoCandidates is every live node's status answer for the pair choice.
// A down node does not answer. RAMIntact is B in the authority's launch.
func promoCandidates(w *World, coverage map[Node]uint64) []promotion.Candidate {
	var out []promotion.Candidate
	for n := range nodeCount {
		m := w.machines[n]
		if m.down {
			continue
		}
		out = append(out, promotion.Candidate{Launch: w.Launch(n), Admitted: slices.Contains(w.Authority.Admitted, m.id),
			Alive: true, Ready: true, Verified: true, Lineage: true, Reserved: true,
			RAMIntact: n == NodeB && w.Launch(n) == w.Authority.OwnerPartner, Coverage: map[record.UUID]uint64{w.volume: coverage[n]}})
	}
	return out
}

func promoMembers(w *World) []promotion.Member {
	return []promotion.Member{{Volume: w.volume, Replicas: w.Authority.Volumes[0].Replicas}}
}

// promoCrashPair is the A-crash pair input with an optional preference.
func promoCrashPair(w *World, coverage map[Node]uint64, preferred *record.UUID) promotion.PairInput {
	a, b := w.machines[NodeA].id, w.machines[NodeB].id
	return promotion.PairInput{Members: promoMembers(w), Candidates: promoCandidates(w, coverage), Replaced: a, FormerA: a, FormerB: b, Preferred: preferred}
}

// promoCopy is one node's durable copy store on its own crashable disk.
type promoCopy struct {
	w     *World
	n     Node
	disk  *vfs.Simulator
	names []string
}

func newPromoCopy(w *World, n Node) *promoCopy {
	d, err := vfs.NewSimulator(vfs.Config{Seed: w.Seed ^ uint64(n+1)<<8})
	if err != nil {
		w.fatal("copy disk: %v", err)
	}
	if err := errors.Join(d.Mkdir(w.Ctx, "copy", 0o700), d.SyncDir(w.Ctx, ".")); err != nil {
		w.fatal("copy dir: %v", err)
	}
	return &promoCopy{w: w, n: n, disk: d}
}

func promoName(ref record.NormalRef) string { return fmt.Sprintf("copy/%x", ref.SHA256[:]) }

// write stores frames; unsynced models a copy the node never synced.
func (c *promoCopy) write(raws [][]byte, synced bool) {
	ctx := c.w.Ctx
	for _, raw := range raws {
		ref, _ := record.NormalReference(raw)
		name := promoName(ref)
		f, err := c.disk.Open(ctx, name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if errors.Is(err, fs.ErrExist) {
			continue // a resent write is answered from the stored copy
		}
		if err != nil {
			c.w.fatal("copy open: %v", err)
		}
		_, err = f.WriteAt(ctx, raw, 0)
		if err == nil && synced {
			err = f.Sync(ctx)
		}
		if err := errors.Join(err, f.Close()); err != nil {
			c.w.fatal("copy write: %v", err)
		}
		if !slices.Contains(c.names, name) {
			c.names = append(c.names, name)
		}
	}
	if synced {
		if err := c.disk.SyncDir(ctx, "copy"); err != nil {
			c.w.fatal("copy sync: %v", err)
		}
	}
}

// receipt crashes the store (power loss: unsynced bytes lost) and reads
// every copy back; Durable lists exactly the frames whose bytes verify,
// plus the node's own origin stream from its origin disk.
func (c *promoCopy) receipt() transition.Receipt {
	c.disk.Crash()
	rc := transition.Receipt{Holder: c.w.Launch(c.n)}
	for _, name := range c.names {
		if raw, ok := c.read(name); ok {
			if ref, err := record.NormalReference(raw); err == nil && promoName(ref) == name {
				rc.Durable = append(rc.Durable, ref)
			}
		}
	}
	if _, ok := c.w.O[c.n]; ok {
		_, own := promoFrames(c.w, c.n)
		rc.Durable = append(rc.Durable, own...)
	}
	return rc
}

func (c *promoCopy) read(name string) ([]byte, bool) {
	info, err := c.disk.Stat(c.w.Ctx, name)
	if err != nil || info.Size == 0 {
		return nil, false
	}
	f, err := c.disk.Open(c.w.Ctx, name, os.O_RDONLY, 0)
	if err != nil {
		return nil, false
	}
	defer func() { _ = f.Close() }()
	b := make([]byte, info.Size)
	if n, _ := f.ReadAt(c.w.Ctx, b, 0); int64(n) != info.Size {
		return nil, false
	}
	return b, true
}

// fetch copies every planned range from the surveyed holder bytes, synced.
func (c *promoCopy) fetch(sv promoSurvey, plan promotion.FetchPlan) {
	var raws [][]byte
	for _, f := range plan.Fetches {
		for _, r := range sv.graph() {
			if r.Stream == f.Stream && r.Sequence >= f.From && r.Sequence <= f.Through {
				raws = append(raws, sv.frames[r])
			}
		}
	}
	c.write(raws, true)
}

func (c *promoCopy) rawsOf(sv promoSurvey, refs []record.NormalRef, extra map[record.NormalRef][]byte) [][]byte {
	var out [][]byte
	for _, r := range refs {
		raw, ok := sv.frames[r]
		if !ok {
			raw, ok = extra[r]
		}
		if !ok {
			c.w.fatal("simtest: no bytes for %v/%d", r.Kind, r.Sequence)
		}
		out = append(out, raw)
	}
	return out
}

// promoTail reads B's sealed RAM tail: the A-stream frames its acceptances
// name and the acceptances themselves, for every grant A issued.
func promoTail(w *World) ([]record.NormalRef, []record.NormalRef, map[record.NormalRef][]byte) {
	var tail, acc []record.NormalRef
	raws := map[record.NormalRef][]byte{}
	a := w.Launch(NodeA)
	for g := range w.A.grants {
		h, ok := w.B.Memory.Holding(g)
		if !ok {
			continue
		}
		for _, x := range h.Accepted {
			acc, raws[x.Ref] = append(acc, x.Ref), x.Frame
			r, _ := record.DecodeNormal(x.Frame)
			m, _ := r.Payload.(record.MemoryAcceptance)
			for _, dep := range append([]record.NormalRef{m.Target}, m.Dependencies...) {
				if dep.Creator == a {
					tail = append(tail, dep)
				}
			}
		}
	}
	return tail, acc, raws
}

// promoOwnerWorld runs an owner write left in class, reads at A and
// crashes A. It is the only slot: B's simtest memory recipient follows only
// a chain of owner slots from the baseline and A's only W slots
// (memory.checkOrder), so W and owner slots cannot share one world.
func promoOwnerWorld(t *testing.T, seed uint64, rot Rotation, class string) (*World, *Call) {
	w := NewRotated(t, seed, rot)
	own := w.SubmitOwner("own", write("f", 2, "QQ"))
	w.A.pump()
	w.OwnerStage()
	switch class {
	case "commit-accept":
		w.Bus.Fault(hold(func(m *Message) bool { return m.Label == "COMMIT_ACCEPT" && m.From == NodeB }))
	case "result-accept":
		w.Bus.Fault(hold(func(m *Message) bool { return m.Label == "RESULT_ACCEPT" && m.From == NodeB }))
	}
	w.Run()
	w.Bus.ClearFaults()
	o := w.A.owner
	if o.choice.Kind == 0 || o.replied != (class == "replied") || (o.result.Kind != 0) != (class != "commit-accept") {
		t.Fatalf("class %s seeded as choice %v result %v replied %v (errors %v failed %v)", class, o.choice.Kind, o.result.Kind, o.replied, w.A.Errors, w.Bus.Failed)
	}
	w.History.Read("before-crash")
	w.Crash(NodeA)
	return w, own
}

// TestPromotionR01OwnerOriginTail: A crashes after its durable owner-origin
// COMMIT with B's acceptances only in B's RAM. The former B with intact RAM
// is A', C is B'; A's intact disk and B's sealed RAM tail are both sources;
// B's tail is persisted durably at A' and B' before MATERIALIZING completes
// (a crash of the B' copy before its sync is not persistence); the successor
// serves only then and keeps the owner write.
//
// Every class runs in every rotation of A, B and C over the three replica
// machines (SN02), so each machine is the crashed A, the A' with intact RAM
// and the B' once.
func TestPromotionR01OwnerOriginTail(t *testing.T) {
	t.Parallel()
	for _, class := range promoOwnerClasses {
		t.Run(class, func(t *testing.T) {
			eachRotation(t, func(t *testing.T, seed uint64, rot Rotation) {
				w, own := promoOwnerWorld(t, seed, rot, class)
				promoUnavailable(w, NodeB, "recovering", "RECOVERING")
				pair, sv, d, plan, accRaw := promoOwnerPlan(t, w)
				promoOwnerMaterialize(t, w, pair, sv, d, plan, accRaw)
				promoRecord(w, NodeB, "successor", promoView(w, d))
				if got := promoLost(w, d); len(got) != 0 {
					t.Fatalf("lost history: %q", got)
				}
				if got := content(promoView(w, d), w.File()); got != "abQQ" {
					t.Fatalf("successor content %q", got)
				}
				linearizable(t, w)
				if class == "replied" {
					caught(t, w, "acknowledged owner write lost", func(tr *sim.ConcurrentTrace) {
						last := len(tr.Reads) - 1
						setContent(tr, last, w.File(), BaselineData)
						tr.Reads[last].View.Cut = slices.DeleteFunc(tr.Reads[last].View.Cut, func(i sim.ConcurrentIdentity) bool { return i == identity(own.ID) })
					})
				}
			})
		})
	}
}

// promoOwnerPlan chooses the pair (the former B with intact RAM over C,
// whose coverage is longer), selects the cut and plans B's tail.
func promoOwnerPlan(t *testing.T, w *World) (promotion.Pair, promoSurvey, selection.Decision, promotion.TailPlan, map[record.NormalRef][]byte) {
	t.Helper()
	pair := promotion.Choose(promoCrashPair(w, map[Node]uint64{NodeC: 1, NodeD: 5}, nil))
	if !pair.Ready() || pair.A != w.Launch(NodeB) || pair.B != w.Launch(NodeC) {
		t.Fatalf("pair %+v", pair)
	}
	sv := promoSurveyOf(w)
	d := selection.Select(sv.in)
	if !d.Ready() {
		t.Fatalf("select: %+v", d.Blocks)
	}
	tail, acc, accRaw := promoTail(w)
	var disk []record.NormalRef
	for r := range sv.frames {
		if r.Creator == w.Launch(NodeA) {
			disk = append(disk, r)
		}
	}
	plan := promotion.PlanTail(promotion.TailInput{Owner: w.Launch(NodeA), Partner: w.Launch(NodeB), Sealed: true, Continuous: true, Disk: disk, Tail: tail, Acceptances: acc})
	if plan.Hold != transition.Running || !plan.TailUsed || len(acc) == 0 {
		t.Fatalf("tail plan %+v (acceptances %d)", plan, len(acc))
	}
	return pair, sv, d, plan, accRaw
}

// promoOwnerMaterialize writes the graph with B's tail at A' and B'. The
// first copy at B' crashes before its sync: neither the tail nor the gate may
// count it, and a read at B stays unavailable. The M3 resend completes.
func promoOwnerMaterialize(t *testing.T, w *World, pair promotion.Pair, sv promoSurvey, d selection.Decision, plan promotion.TailPlan, accRaw map[record.NormalRef][]byte) {
	t.Helper()
	graph := promoUnion(sv.graph(), plan.Refs)
	atA, atB := newPromoCopy(w, NodeB), newPromoCopy(w, NodeC)
	atA.write(atA.rawsOf(sv, graph, accRaw), true)
	atB.write(atB.rawsOf(sv, graph, accRaw), false)
	ra, rb := atA.receipt(), atB.receipt()
	last := d.Cut[len(d.Cut)-1].Serial
	serve := promotion.ServeInput{Pair: pair, Graph: graph, A: ra, B: rb, BReady: true, Applied: last, Selected: last}
	if promotion.TailPersisted(plan, pair, ra, rb) {
		t.Fatal("unsynced tail at B' counted as persisted")
	}
	if ok, why := promotion.Serve(serve); ok || why != promotion.GateFetchB {
		t.Fatalf("served before B' persisted: %v %s", ok, why)
	}
	promoUnavailable(w, NodeB, "materializing", "RECOVERING")
	atB.write(atB.rawsOf(sv, graph, accRaw), true)
	serve.B = atB.receipt()
	if !promotion.TailPersisted(plan, pair, ra, serve.B) {
		t.Fatal("tail not persisted after the resend")
	}
	if ok, why := promotion.Serve(serve); !ok {
		t.Fatalf("gate: %s", why)
	}
}

// TestPromotionR01RemoteOriginSource: the W variant. A crashes while W's
// slot is in A's RAM view (classes pending and result of RC13). B holds no
// frame of W's operation, so its tail adds nothing and W's disk is the
// source; the pair is the former B and C, and the real controller serves.
func TestPromotionR01RemoteOriginSource(t *testing.T) {
	t.Parallel()
	for _, class := range []string{"pending", "result"} {
		t.Run(class, func(t *testing.T) {
			eachRotation(t, func(t *testing.T, seed uint64, rot Rotation) {
				tw := NewTransition(NewRotated(t, seed, rot), class, transition.TriggerSequencer)
				w := tw.World
				if tail, acc, _ := promoTail(w); len(tail) != 0 || len(acc) != 0 {
					t.Fatalf("B holds W frames: tail %d acceptances %d", len(tail), len(acc))
				}
				pair := promotion.Choose(promoCrashPair(w, map[Node]uint64{NodeC: 9}, nil))
				if !pair.Ready() || pair.A != w.Launch(NodeB) || pair.B != w.Launch(NodeC) {
					t.Fatalf("pair %+v", pair)
				}
				tw.Begin()
				s, err := tw.Drive(4)
				served(t, tw, s, err, 0)
			})
		})
	}
}

// TestPromotionR04LaggingReplicaAsA: C is chosen as A' by preference. Every
// workload read at C stays unavailable until the complete graph is fetched
// from the survey sources (lag from delivery.Derive), durable on C and on a
// distinct ready B', and C applied it. A lagging C serving its own state is
// caught by the oracle; an outside-R or replaced preferred node is refused.
// Every class runs in every rotation of A, B and C (SN02).
func TestPromotionR04LaggingReplicaAsA(t *testing.T) {
	t.Parallel()
	for _, class := range SeedClasses {
		t.Run(class, func(t *testing.T) {
			eachRotation(t, func(t *testing.T, seed uint64, rot Rotation) {
				tw := NewTransition(NewRotated(t, seed, rot), class, transition.TriggerSequencer)
				w := tw.World
				for _, bad := range []Node{NodeD, NodeA} {
					id := w.machines[bad].id
					if p := promotion.Choose(promoCrashPair(w, nil, &id)); p.Ready() || p.Reason != promotion.ReasonPreference {
						t.Fatalf("preferred %s: %+v", bad, p)
					}
				}
				prefC := w.machines[NodeC].id
				pair := promotion.Choose(promoCrashPair(w, nil, &prefC))
				if !pair.Ready() || pair.A != w.Launch(NodeC) || pair.B != w.Launch(NodeB) {
					t.Fatalf("pair %+v", pair)
				}
				promoLagging(t, tw, pair)
			})
		})
	}
}

func promoLagging(t *testing.T, tw *TransitionWorld, pair promotion.Pair) {
	w := tw.World
	sv := promoSurveyOf(w)
	d := selection.Select(sv.in)
	ref, _ := tw.Select()
	if !d.Ready() || len(d.Cut) != len(ref.Cut) {
		t.Fatalf("select: %+v (RC13 cut %d)", d.Blocks, len(ref.Cut))
	}
	graph, last := sv.graph(), d.Cut[len(d.Cut)-1].Serial
	del := sv.delivery(w, pair.A, pair.B)
	atC, atB := newPromoCopy(w, NodeC), newPromoCopy(w, NodeB)
	serve := promotion.ServeInput{Pair: pair, Graph: graph, A: atC.receipt(), B: atB.receipt(), BReady: true, Selected: last}
	gated := func(id, want string) {
		t.Helper()
		if ok, why := promotion.Serve(serve); ok || why != want {
			t.Fatalf("%s: served %v (%s), want %s", id, ok, why, want)
		}
		promoUnavailable(w, NodeC, id, "RECOVERING")
	}
	gated("lagging", promotion.GateFetchA)
	planC := promotion.PlanFetch(promotion.FetchInput{Target: pair.A, Graph: graph, Sources: sv.in.Sources, Delivery: del})
	if planC.Hold != transition.Running || len(planC.Fetches) == 0 || slices.ContainsFunc(planC.Fetches, func(f promotion.Fetch) bool { return f.Stream.Origin == pair.A.Node }) {
		t.Fatalf("C's fetch plan %+v", planC)
	}
	atC.fetch(sv, promotion.FetchPlan{Fetches: planC.Fetches[:1]})
	serve.A = atC.receipt()
	gated("partial-fetch", promotion.GateFetchA)
	atC.fetch(sv, planC)
	serve.A = atC.receipt()
	gated("no-partner", promotion.GateFetchB)
	planB := promotion.PlanFetch(promotion.FetchInput{Target: pair.B, Graph: graph, Sources: sv.in.Sources, Delivery: del})
	atB.fetch(sv, planB)
	serve.B = atB.receipt()
	gated("unapplied", promotion.GateApply)
	serve.Applied = last
	if ok, why := promotion.Serve(serve); !ok {
		t.Fatalf("gate: %s", why)
	}
	promoLaggingServes(t, tw, d)
}

// promoLaggingServes records C's successor read and checks the oracle; a
// lagging C serving only its own committed writes must be caught.
func promoLaggingServes(t *testing.T, tw *TransitionWorld, d selection.Decision) {
	t.Helper()
	w := tw.World
	promoRecord(w, NodeC, "successor", promoView(w, d))
	if got := promoLost(w, d); len(got) != 0 {
		t.Fatalf("lost history: %q", got)
	}
	linearizable(t, w)
	caught(t, w, "lagging A' serves its own state", func(tr *sim.ConcurrentTrace) {
		lag := cloneView(w.baselineView())
		for _, c := range tw.Calls {
			if c.Node == NodeC && promoCommitted(w, c) {
				applyWrite(&lag, w.File(), c.Intent)
				lag.Cut = append(lag.Cut, identity(c.ID))
			}
		}
		i := len(tr.Reads) - 1
		tr.Reads[i].View = lag
	})
}

// TestPromotionR06OneVMThreeClosures: one world hosts three closures on the
// same five machines, shared sim.Nodes, disks and bus (SN02). Closure k runs
// rotation k, so the three closures have three different A, and the lost VM
// is A of one closure, the replica C of another and B of the third. Assess
// over the closures' installed roles gives one path per closure; one crash
// of the VM hits all three: the crash closure's transition serves, the
// replica closure keeps only delivery obligations and stalls nothing, and the
// partner closure gates owner-origin work only (or, behind an unretained
// owner head, every grant) until a B' that caught up is installed. Every
// closure's history passes CheckConcurrentHistory. Each replica machine is
// the lost VM once.
func TestPromotionR06OneVMThreeClosures(t *testing.T) {
	t.Parallel()
	for vm := range Rotations {
		for _, unretained := range []bool{false, true} {
			head := map[bool]string{false: "head-none", true: "head-owner"}[unretained]
			for _, seed := range seeds {
				t.Run(fmt.Sprintf("vm%d/%s/seed%d", vm, head, seed), func(t *testing.T) {
					promoOneWorld(t, seed, vm, unretained)
				})
			}
		}
	}
}

// promoOneWorld runs R06 in one world whose machine vm is lost.
func promoOneWorld(t *testing.T, seed uint64, vm int, unretained bool) {
	h := NewHost(t, seed)
	var ws [Rotations]*World
	for k := range Rotations {
		ws[k] = h.Closure(Rotate(k))
	}
	byPath := promoAssess(t, ws, h.Launch(vm).Node)
	crashW, replicaW, partnerW := byPath[promotion.PathCrash], byPath[promotion.PathDelivery], byPath[promotion.PathPartner]
	rep := promoReplicaBefore(replicaW)
	part := promoPartnerBefore(partnerW, unretained)
	// The one VM fault: the crash closure's transition crashes its A, the
	// shared machine vm, which is also C and B of the other two closures.
	tw := NewTransition(crashW, "result", transition.TriggerSequencer)
	for w, role := range map[*World]Node{crashW: NodeA, replicaW: NodeC, partnerW: NodeB} {
		if !w.machines[role].down || w.Rotation[role] != vm {
			t.Fatalf("closure %x: role %s on machine %d not lost with VM %d", w.Authority.Closure[:4], role, w.Rotation[role], vm)
		}
	}
	promoCrashClosure(t, tw)
	promoReplicaAfter(t, replicaW, rep)
	promoPartnerAfter(t, partnerW, part)
	for _, w := range ws {
		linearizable(t, w)
	}
}

// promoAssess maps each path to the closure that takes it, from the
// closures' installed roles; it requires one closure per path.
func promoAssess(t *testing.T, ws [Rotations]*World, lost record.UUID) map[promotion.Path]*World {
	t.Helper()
	cs := make([]promotion.Closure, len(ws))
	for i, w := range ws {
		cs[i] = promotion.Closure{ID: w.Authority.Closure, A: w.Launch(NodeA), B: w.Launch(NodeB), Replicas: w.Authority.Volumes[0].Replicas}
	}
	out := map[promotion.Path]*World{}
	for i, im := range promotion.Assess(cs, lost) {
		if im.Closure != cs[i].ID || out[im.Path] != nil {
			t.Fatalf("closure %d: %+v", i, im)
		}
		out[im.Path] = ws[i]
	}
	for _, p := range []promotion.Path{promotion.PathCrash, promotion.PathDelivery, promotion.PathPartner} {
		if out[p] == nil {
			t.Fatalf("no closure takes path %v: %+v", p, cs)
		}
	}
	if len(slices.Compact([]record.UUID{cs[0].A.Node, cs[1].A.Node, cs[2].A.Node})) != 3 {
		t.Fatalf("closures share an A: %+v", cs)
	}
	return out
}

// promoCrashClosure: the closure whose A was on the VM runs the crash
// transition to A' = B, B' = C.
func promoCrashClosure(t *testing.T, tw *TransitionWorld) {
	t.Helper()
	if p := promotion.Choose(promoCrashPair(tw.World, nil, nil)); !p.Ready() || p.A != tw.Launch(NodeB) || p.B != tw.Launch(NodeC) {
		t.Fatalf("crash closure pair %+v", p)
	}
	tw.Begin()
	s, err := tw.Drive(4)
	served(t, tw, s, err, 0)
}

// promoReplica is the replica closure's state at the VM fault.
type promoReplica struct {
	c1    *Call
	lostC record.Launch
}

// promoReplicaBefore runs one W write of the replica C before the VM
// fault. No owner slot runs here: see promoOwnerWorld for why slots of A and
// of W cannot share one closure.
func promoReplicaBefore(w *World) promoReplica {
	c1 := w.Submit(NodeC, "c1", write("f", 0, "CC"))
	w.Run()
	return promoReplica{c1: c1, lostC: w.Launch(NodeC)}
}

// promoReplicaAfter: the closure where the VM is only the replica C. No
// transition; W writes of D and E keep completing after C's loss; C's
// delivery obligations stay owed (no CURRENT entry for the lost C).
func promoReplicaAfter(t *testing.T, w *World, r promoReplica) {
	t.Helper()
	calls := []*Call{r.c1, w.Submit(NodeD, "d1", write("f", 2, "DD"))}
	w.Run()
	calls = append(calls, w.Submit(NodeE, "e1", write("f", 4, "EE")))
	w.Run()
	for _, c := range calls {
		if w.History.Reply(c) == nil {
			t.Fatalf("%s stalled after the replica loss (errors %v failed %v rejected %v held %d)", c.Attempt, w.A.Errors, w.Bus.Failed, w.Bus.Rejected, len(w.Bus.Held()))
		}
	}
	if got := content(w.History.Read("after"), w.File()); got != "CCDDEE" {
		t.Fatalf("after replica loss %q", got)
	}
	sv := promoSurveyOf(w)
	d := delivery.Derive(sv.delivery(w, r.lostC))
	owed := 0
	for _, o := range d.Obligations {
		if o.Replica == r.lostC {
			owed++
		}
	}
	if owed == 0 || slices.ContainsFunc(d.Lag, func(l delivery.Lag) bool { return l.Replica == r.lostC && l.State == delivery.StateCurrent }) {
		t.Fatalf("lost replica's obligations: %d owed, lag %+v", owed, d.Lag)
	}
}

// promoHead reads A's head-slot facts from the owner glue.
func promoHead(w *World) promotion.HeadFacts {
	o := w.A.owner
	if o == nil {
		return promotion.HeadFacts{}
	}
	f := promotion.HeadFacts{Granted: o.grant.Kind != 0, Published: o.replied, OwnerOrigin: true, ChoiceAccepted: o.result.Kind != 0, ResultAccepted: o.replied}
	if o.choice.Kind != 0 {
		f.Choice = promotion.ChoiceCommit
	}
	return f
}

// promoPartner is the partner closure's state at the VM fault.
type promoPartner struct {
	unretained bool
	wc         *Call
	oldB       record.Launch
}

// promoPartnerBefore seeds the closure whose B is on the VM. Without an
// unretained head the last slot is a published W slot; behind an unretained
// owner head B's RESULT acceptance is held, so it is lost with B.
func promoPartnerBefore(w *World, unretained bool) promoPartner {
	p := promoPartner{unretained: unretained}
	if unretained {
		w.SubmitOwner("own", write("f", 0, "QQ"))
		w.A.pump()
		w.OwnerStage()
		w.Bus.Fault(hold(func(m *Message) bool { return m.Label == "RESULT_ACCEPT" && m.From == NodeB }))
		w.Run()
		w.Bus.ClearFaults()
	} else {
		p.wc = w.Submit(NodeC, "w1", write("f", 0, "WW"))
		w.Run()
	}
	p.oldB = w.Launch(NodeB)
	return p
}

// promoPartnerAfter: A stays continuous after its B was lost. Without an
// unretained head, owner-origin requests queue while W slots keep
// completing; behind an unretained owner head every grant queues. B' = C is
// chosen without A and the revoked launch, catches up from the survey
// sources and is installed; only then does the gate open.
func promoPartnerAfter(t *testing.T, w *World, p promoPartner) {
	t.Helper()
	head := promotion.ClassifyHead(promoHead(w))
	gate := promotion.LoseB(p.oldB, head)
	if want := map[bool]promotion.Head{false: promotion.HeadNone, true: promotion.HeadOwnerResult}[p.unretained]; head != want || gate.Scope() != head.Scope() {
		t.Fatalf("head %v, want %v", head, want)
	}
	if gate.Admit(true) {
		t.Fatal("owner-origin grant admitted after B loss")
	}
	w.History.invoke("own2", w.uuid("op/own2"), NodeA, write("f", 4, "RR")) // QUEUED at A's frontend
	var later []*Call
	for i, n := range []Node{NodeD, NodeE} {
		attempt := fmt.Sprintf("w%d", i+2)
		if !gate.Admit(false) {
			w.History.invoke(attempt, w.uuid("op/"+attempt), n, write("f", 6, "XX")) // QUEUED: every grant stopped
			continue
		}
		later = append(later, w.Submit(n, attempt, write("f", int64(2+2*i), "XY")))
		w.Run()
	}
	if p.unretained == (len(later) != 0) || p.wc != nil && w.History.Reply(p.wc) == nil {
		t.Fatalf("W service after B loss: %d completed (unretained %v)", len(later), p.unretained)
	}
	for _, c := range later {
		if w.History.Reply(c) == nil {
			t.Fatalf("%s stalled behind an owner-only gate", c.Attempt)
		}
	}
	w.History.Read("during")
	promoReplace(t, w, gate, p.oldB)
	w.History.Read("installed")
}

// promoReplace chooses B', fetches the boundary graph to it and installs it.
func promoReplace(t *testing.T, w *World, gate *promotion.PartnerGate, oldB record.Launch) {
	a := w.Launch(NodeA)
	pair := promotion.Choose(promotion.PairInput{Members: promoMembers(w), Candidates: promoCandidates(w, nil), Sequencer: &a, Revoked: []record.Launch{oldB},
		Replaced: oldB.Node, FormerA: a.Node, FormerB: oldB.Node})
	if !pair.Ready() || pair.A != a || pair.B != w.Launch(NodeC) {
		t.Fatalf("partner pair %+v", pair)
	}
	sv := promoSurveyOf(w)
	graph := sv.graph()
	plan := promotion.PlanFetch(promotion.FetchInput{Target: pair.B, Graph: graph, Sources: sv.in.Sources, Delivery: sv.delivery(w, pair.B)})
	if plan.Hold != transition.Running {
		t.Fatalf("catch-up plan %+v", plan)
	}
	if err := gate.Install(oldB, true); !errors.Is(err, promotion.ErrRevoked) {
		t.Fatalf("old B reinstalled: %v", err)
	}
	if gate.Head() == promotion.HeadOwnerResult {
		if err := gate.Install(pair.B, false); !errors.Is(err, promotion.ErrHeadUnretained) || gate.Admit(false) {
			t.Fatalf("install without the head: %v", err)
		}
	}
	at := newPromoCopy(w, NodeC)
	at.fetch(sv, plan)
	rc := at.receipt()
	retains := rc.Holder == pair.B && slices.ContainsFunc(graph, func(r record.NormalRef) bool { return r.Creator == a }) &&
		!slices.ContainsFunc(graph, func(r record.NormalRef) bool { return !slices.Contains(rc.Durable, r) })
	if !retains {
		t.Fatal("B' did not catch up")
	}
	if err := gate.Install(pair.B, retains); err != nil || !gate.Admit(true) || !gate.Admit(false) || gate.Accepts(oldB) {
		t.Fatalf("install: %v", err)
	}
}
