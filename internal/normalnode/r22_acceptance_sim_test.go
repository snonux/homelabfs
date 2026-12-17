package normalnode

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery"
	"git.buetow.org/homelabfs/internal/replication/origin"
	"git.buetow.org/homelabfs/internal/sim"
	"git.buetow.org/homelabfs/internal/vfs"
)

// R22 (task 8z4): readiness gating and the 7r3 acceptance through the real
// node wiring (Takeover.md, R17 addendum; Replication-protocol.md,
// "Readiness gating (R22)").
//
// Three nodes run the R11 role wiring (A's real Machine, committed view,
// memory recipient and read server; real origins on B and C) on the
// in-process bus, each with a ReadinessGate attached and its own frontend
// behind a LocalGate (origin Submit and HandleGrant, reads to A). Each
// restart reports the R17 phases of its path (recovery.ScopeOf) to the
// restarting node's gate through RunRecovery, and at every phase the test
// probes every admission path. In order, per seed (a rotation moves the
// roles over the machines):
//
//   - fresh start: nothing is admitted on any node until its closure is
//     SERVING, although the sessions are READY;
//   - O restart (C, an origin-only restart under a continuous A): the new
//     incarnation is refused by A until INSTALLING (A installs the
//     successor, as R19 does), admits nothing before SERVING while a
//     concurrent reader keeps trying, and B's writes and reads continue
//     throughout; after SERVING C writes and reads again;
//   - B restart: B goes to WAITING(partner-transition); A refuses its new
//     incarnation (fr3 is not implemented), owner-origin completions are
//     gated at A (OwnerOriginReady), and remote O+A work (C) continues;
//   - A restart: the new A goes to WAITING(sequencer-transition) and the
//     old sessions are gone, so no node admits a read or a write;
//   - new authority (standing in for er3's install): every node forgets its
//     closure status, so with sessions READY under the new authority
//     nothing is admitted until each node reports SERVING again; then B
//     and C write and read through the new A.
//
// The replica-only restart with catch-up is TestR22ReplicaRestartCatchesUp
// WithoutGatingServing. Restarts are modeled at the node wiring: the R19
// restart machine itself (exclusion, reconciliation, seals) is covered by
// internal/recovery's TestRestartBetweenEveryPhase; here its statuses are
// the R17 phase order, and the restarted origin continues its journal on
// the same disk with nothing in flight.
func TestR22ReadinessAcceptance(t *testing.T) {
	for seed := uint64(1); seed <= 6; seed++ {
		t.Run(fmt.Sprint(seed), func(t *testing.T) { runR22(t, seed) })
	}
}

func runR22(t *testing.T, seed uint64) {
	x := newR22(t, seed)
	x.freshStart()
	x.originRestart()
	x.partnerRestart()
	x.sequencerRestart()
	x.transitionInstall()
}

// r22 is one run: the role world, each role's gate, local gate and role
// configuration, and a counter for fresh names.
type r22 struct {
	w       *simWorld
	b       *roleBus
	gates   [roles]*ReadinessGate
	local   [roles]*LocalGate
	cfgs    [roles]RoleConfig
	closure record.UUID
	n       int
}

func newR22(t *testing.T, seed uint64) *r22 {
	x := &r22{}
	x.w, x.b = newRoleWorldWith(t, seed, func(i int, c *RoleConfig) { x.cfgs[i] = *c })
	x.closure = x.w.authority.Closure
	for i := range roles {
		x.attach(i)
	}
	x.b.submit = func(o int, claim record.Request) error {
		_, err := x.local[o].Submit(x.w.t.Context(), claim)
		return err
	}
	return x
}

// attach gives role i's current Replication a fresh gate and local gate.
func (x *r22) attach(i int) {
	x.gates[i] = NewReadinessGate()
	if err := x.w.nodes[i].r.AttachReadiness(x.gates[i]); err != nil {
		x.w.t.Fatal(err)
	}
	if err := x.w.nodes[i].r.AttachReadiness(x.gates[i]); err == nil {
		x.w.t.Fatal("readiness gate attached twice")
	}
	var err error
	if x.local[i], err = NewLocalGate(x.w.nodes[i].r, readsToA{x}); err != nil {
		x.w.t.Fatal(err)
	}
}

// readsToA carries a READ_REQUEST to the current A's gated read server.
type readsToA struct{ x *r22 }

func (r readsToA) Serve(ctx context.Context, q record.NormalControl) (record.NormalControl, error) {
	return r.x.w.nodes[roleA].r.Reads().Serve(ctx, q)
}

// steps returns the statuses of role i's path: the R17 phases to SERVING
// for a first start (how a first start reaches SERVING is W1's; here it
// walks the same phases) or an origin- or replica-only restart, or, for a
// restart of A or B, to the WAITING hold that ScopeOf imposes once
// DISCOVERING classifies the closure.
func (x *r22) steps(i int, restart bool) []recovery.Status {
	all := append([]recovery.Status{{Closure: x.closure, Phase: recovery.Starting}}, restartSteps(x.closure)...)
	if !restart {
		return all
	}
	switch recovery.ScopeOf(x.w.authority, x.w.nodes[i].launch.Node).Path {
	case recovery.SequencerTransition:
		return append(all[:3], recovery.Status{Closure: x.closure, Phase: recovery.Discovering, Hold: recovery.Waiting, Reason: recovery.ReasonSequencer, RecoveryReady: true})
	case recovery.PartnerTransition:
		return append(all[:3], recovery.Status{Closure: x.closure, Phase: recovery.Discovering, Hold: recovery.Waiting, Reason: recovery.ReasonPartner, RecoveryReady: true})
	}
	return all
}

// walk runs role i's path through RunRecovery, calling at before every
// step with the status the gate shows then. It returns the end status.
func (x *r22) walk(i int, restart bool, at func(shown recovery.Status)) recovery.Status {
	m := &probingStepper{scripted: &scripted{steps: x.steps(i, restart), errAt: -1}, gate: x.gates[i], closure: x.closure, at: at}
	s, err := RunRecovery(x.w.t.Context(), x.gates[i].Report, x.w.hash(), m)
	if err != nil {
		x.w.t.Fatal(err)
	}
	return s
}

// probingStepper calls at with the gate's current status before each step.
type probingStepper struct {
	*scripted
	gate    *ReadinessGate
	closure record.UUID
	at      func(recovery.Status)
}

func (p *probingStepper) Step(ctx context.Context) (recovery.Status, error) {
	shown, _ := p.gate.Status(p.closure)
	p.at(shown)
	return p.scripted.Step(ctx)
}

func (x *r22) name(prefix string) string {
	x.n++
	return fmt.Sprintf("%s-%d", prefix, x.n)
}

// write is O's create of a fresh name through the real Machine and origin:
// O's REQUEST to A (G-09 glue), A's grant reaches O, whose LocalGate submits
// the bound claim. It returns the name once O's origin replied.
func (x *r22) write(o int) string {
	w := x.w
	name := x.name(fmt.Sprintf("w%d", o))
	q, p := x.b.claim(o, name)
	x.b.enqueue(func() error {
		_, err := w.nodes[roleA].r.Request(w.t.Context(), record.NormalControl{Header: x.b.header(o, roleA), Payload: q}, p)
		return err
	})
	if err := x.b.drain(); err != nil {
		w.t.Fatalf("seed %d: write from role %d: %v", w.seed, o, err)
	}
	org, err := w.nodes[o].r.Origin()
	if err != nil {
		w.t.Fatal(err)
	}
	if st, _ := org.Status(q.Operation); st.State != origin.Replied {
		w.t.Fatalf("seed %d: write from role %d: %+v", w.seed, o, st)
	}
	return name
}

// lookup is role from's READ_REQUEST LOOKUP of name on its session with A.
func (x *r22) lookup(from int, name string) record.NormalControl {
	w := x.w
	v := w.authority.Volumes[0].Volume
	q := record.ReadRequest{Kind: 1, Read: sim.UUID(w.seed, x.name("read/"+name)), Volume: v, View: w.view, Object: record.ObjectID{Home: v, Allocation: sim.UUID(1, "root")}, Name: &name,
		Credentials: record.Credentials{UID: roleOwner.UID, GID: roleOwner.GID}}
	return record.NormalControl{Header: x.b.header(from, roleA), Payload: q}
}

// read reads name through role from's LocalGate and wants it found.
func (x *r22) read(from int, name string) {
	reply, err := x.local[from].Serve(x.w.t.Context(), x.lookup(from, name))
	if err != nil {
		x.w.t.Fatalf("seed %d: read of %s from role %d: %v", x.w.seed, name, from, err)
	}
	if r := reply.Payload.(record.ReadReply); r.Code != 0 || r.Object == nil {
		x.w.t.Fatalf("seed %d: read of %s from role %d: %+v", x.w.seed, name, from, r)
	}
}

// refused wants every admission path of role i refused ErrNotReady: Ready,
// its local origin (Submit and HandleGrant), its local reads, and, on A,
// a READY peer's read at A's gated read server. Nothing reaches the origin.
func (x *r22) refused(i int, stage string) {
	w, ctx := x.w, x.w.t.Context()
	fail := func(what string, err error) {
		if !errors.Is(err, ErrNotReady) {
			w.t.Fatalf("seed %d %s: role %d %s admitted: %v", w.seed, stage, i, what, err)
		}
	}
	fail("Ready", w.nodes[i].r.Ready())
	q, _ := x.b.claim(i, x.name("refused"))
	_, err := x.local[i].Submit(ctx, q)
	fail("Submit", err)
	fail("HandleGrant", x.local[i].HandleGrant(ctx, nil))
	_, err = x.local[i].Serve(ctx, x.lookup(i, "absent"))
	fail("read", err)
	if i == roleA {
		_, err = w.nodes[roleA].r.Reads().Serve(ctx, x.lookup(roleC, "absent"))
		fail("peer read at A", err)
	}
}

// freshStart: every node starts unknown to its gate. With the authority
// installed and every session READY, nothing is admitted on any node until
// its own closure is SERVING; then B and C write and read.
func (x *r22) freshStart() {
	x.w.install()
	x.b.connectAll()
	for _, i := range x.w.rng.Perm(roles) {
		x.walk(i, false, func(shown recovery.Status) {
			if !shown.Readiness().ServingReady {
				x.refused(i, "fresh "+shown.Readiness().WaitReason)
			}
		})
	}
	for i := range roles {
		if !x.gates[i].ServingReady(x.closure, x.w.hash()) {
			x.w.t.Fatalf("seed %d: role %d not SERVING after its walk", x.w.seed, i)
		}
	}
	for _, o := range []int{roleB, roleC} {
		x.read(o, x.write(o))
	}
}

// replace closes role i's sessions and Replication and installs a new
// incarnation of the same node with cfg as its role state and a fresh
// gate. A and B do not expect it yet.
func (x *r22) replace(i int, cfg RoleConfig) {
	w := x.w
	for pair, id := range x.b.sessions {
		if pair[0] == i || pair[1] == i {
			w.nodes[pair[0]].r.CloseSession(id)
			w.nodes[pair[1]].r.CloseSession(id)
			delete(x.b.sessions, pair)
		}
	}
	_ = w.nodes[i].r.Close() // A's released closure may stay held (fsapi.Busy); it is unreachable
	old := w.nodes[i]
	x.n++
	launch := record.Launch{Node: old.launch.Node, Incarnation: sim.UUID(w.seed, fmt.Sprintf("incarnation/%d/%d", i, x.n))}
	r, err := NewReplication(launch, nil)
	if err != nil {
		w.t.Fatal(err)
	}
	if err := r.AttachRoles(cfg); err != nil {
		w.t.Fatal(err)
	}
	w.nodes[i] = &simNode{launch: launch, cluster: old.cluster, r: r}
	x.attach(i)
	if err := r.Install(w.authority); err != nil {
		w.t.Fatal(err)
	}
}

// tryConnect negotiates a session between roles x and y; it reports the
// first refusal instead of failing.
func (x *r22) tryConnect(a, b int) error {
	w := x.w
	w.sessions++
	id := sim.UUID(w.seed, fmt.Sprintf("session/%d", w.sessions))
	na, nb := w.nodes[a], w.nodes[b]
	for _, p := range [][2]*simNode{{na, nb}, {nb, na}} {
		descriptor, err := p[1].r.Authorizer().Advertise()
		if err != nil {
			return err
		}
		if err := p[0].r.Open(p[1].identity(), id, descriptor); err != nil {
			return err
		}
	}
	return nil
}

// connect opens a READY session between a and b and records it for the bus.
func (x *r22) connect(a, b int) {
	id, errs := x.w.connect(a, b)
	if errs[0] != nil || errs[1] != nil {
		x.w.t.Fatalf("seed %d: connect %d-%d: %v", x.w.seed, a, b, errs)
	}
	x.b.sessions[[2]int{min(a, b), max(a, b)}] = id
}

// originRestart restarts C, an origin and replica under a continuous A.
func (x *r22) originRestart() {
	w := x.w
	old := w.nodes[roleC].launch
	x.replace(roleC, x.cfgs[roleC]) // the same journal disk: the stream continues
	stop, admittedEarly, admitted := x.concurrentReader(roleC)
	x.walk(roleC, true, func(shown recovery.Status) {
		if shown.Phase == recovery.Installing { // R19 installs the successor at A, then registers it
			x.expect(w.nodes[roleC].launch)
			x.connect(roleA, roleC)
		}
		if shown.Readiness().ServingReady {
			return
		}
		if shown.Phase < recovery.Installing && x.tryConnect(roleA, roleC) == nil {
			w.t.Fatalf("seed %d: A negotiated with C's successor before INSTALLING", w.seed)
		}
		x.refused(roleC, "O restart "+shown.Readiness().WaitReason)
		x.read(roleB, x.write(roleB)) // remote O+A continue
	})
	x.waitAdmitted(admitted) // the reader is live: it is admitted once C serves
	stop()
	if n := admittedEarly.Load(); n != 0 {
		w.t.Fatalf("seed %d: %d reads admitted on C before SERVING", w.seed, n)
	}
	if w.nodes[roleA].r.Authorizer().Permitted(old) != 0 {
		w.t.Fatalf("seed %d: C's old lifetime still permitted at A", w.seed)
	}
	x.read(roleC, x.write(roleC))
}

// waitAdmitted waits until the concurrent reader was admitted at least
// once, so a reader that never ran cannot pass.
func (x *r22) waitAdmitted(admitted *atomic.Int64) {
	deadline := time.Now().Add(10 * time.Second)
	for admitted.Load() == 0 {
		if time.Now().After(deadline) {
			x.w.t.Fatalf("seed %d: the concurrent reader was never admitted after SERVING", x.w.seed)
		}
		time.Sleep(time.Millisecond)
	}
}

// expect installs l as the expected incarnation at A and B.
func (x *r22) expect(l record.Launch) {
	for _, i := range []int{roleA, roleB} {
		if err := x.w.nodes[i].r.ExpectIncarnation(l); err != nil {
			x.w.t.Fatal(err)
		}
	}
}

// concurrentReader keeps reading through a LocalGate of role i's
// Replication until stop. Its reads go to a counter, not to A, so a call
// that reaches it was admitted by the gate; it counts every admission while
// the gate showed no SERVING both before and after the call (the gate only
// moves towards SERVING here, so such a read was admitted before
// ServingReady), and every admission in all.
func (x *r22) concurrentReader(i int) (stop func(), early, admitted *atomic.Int64) {
	early, admitted = new(atomic.Int64), new(atomic.Int64)
	reached := new(atomic.Int64)
	local, err := NewLocalGate(x.w.nodes[i].r, countingReadsTo{reached})
	if err != nil {
		x.w.t.Fatal(err)
	}
	done, quit := make(chan struct{}), make(chan struct{})
	gate := x.gates[i]
	go func() {
		defer close(done)
		for {
			select {
			case <-quit:
				return
			default:
			}
			serving, before := gate.ServingReady(x.closure, x.w.hash()), reached.Load()
			_, _ = local.Serve(context.Background(), record.NormalControl{})
			if reached.Load() != before {
				admitted.Add(1)
				if !serving && !gate.ServingReady(x.closure, x.w.hash()) {
					early.Add(1)
				}
			}
		}
	}()
	var once sync.Once
	return func() { once.Do(func() { close(quit); <-done }) }, early, admitted
}

// countingReadsTo counts the reads a LocalGate let through.
type countingReadsTo struct{ n *atomic.Int64 }

func (c countingReadsTo) Serve(context.Context, record.NormalControl) (record.NormalControl, error) {
	c.n.Add(1)
	return record.NormalControl{}, nil
}

// partnerRestart restarts B: it waits for fr3, A refuses its successor,
// owner-origin work is gated at A, and C's remote O+A work continues.
func (x *r22) partnerRestart() {
	w := x.w
	x.replace(roleB, x.cfgs[roleB])
	end := x.walk(roleB, true, func(shown recovery.Status) { x.refused(roleB, "B restart "+shown.Readiness().WaitReason) })
	if end.Hold != recovery.Waiting || end.Reason != recovery.ReasonPartner {
		w.t.Fatalf("seed %d: B's restart ended %+v", w.seed, end)
	}
	x.refused(roleB, "B waiting")
	if x.tryConnect(roleA, roleB) == nil {
		w.t.Fatalf("seed %d: A negotiated with B's successor without fr3", w.seed)
	}
	if err := w.nodes[roleA].r.Ready(); err != nil {
		w.t.Fatalf("seed %d: A not ready without B: %v", w.seed, err)
	}
	if err := w.nodes[roleA].r.OwnerOriginReady(); !errors.Is(err, ErrNotReady) {
		w.t.Fatalf("seed %d: owner-origin completions admitted without B: %v", w.seed, err)
	}
	x.read(roleC, x.write(roleC))
	r, err := (&Node{repl: w.nodes[roleA].r, readiness: x.gates[roleA]}).AdminReadiness(w.t.Context())
	if row := r.Closures[0]; err != nil || r.State != "SERVING" || !row.ServingAdmitted || row.OwnerOriginReady {
		w.t.Fatalf("seed %d: A's readiness without B: %+v %v", w.seed, r, err)
	}
	r, _ = (&Node{repl: w.nodes[roleB].r, readiness: x.gates[roleB]}).AdminReadiness(w.t.Context())
	if row := r.Closures[0]; r.State != "RECOVERING" || row.Hold != "WAITING" || row.WaitReason != recovery.ReasonPartner || row.ServingReady || !row.RecoveryReady {
		w.t.Fatalf("seed %d: B's readiness while waiting: %+v", w.seed, r)
	}
}

// sequencerRestart restarts A: the new A waits for er3, C and B lost their
// sessions with A and C cannot negotiate with the new incarnation, so no
// node admits anything.
func (x *r22) sequencerRestart() {
	w := x.w
	disk, err := vfs.NewSimulator(vfs.Config{})
	if err != nil {
		w.t.Fatal(err)
	}
	cfg := x.cfgs[roleA]
	cfg.Committed = StoreBaseline{Store: roleStore(w.t, w.authority), Exclusive: new(sync.Mutex), Limits: storeLimits, MaxBytes: 1 << 20}
	cfg.Journals, cfg.Budget = SegmentJournals{Backend: disk}, viewBudget(w.t)
	x.replace(roleA, cfg)
	end := x.walk(roleA, true, func(shown recovery.Status) { x.refused(roleA, "A restart "+shown.Readiness().WaitReason) })
	if end.Hold != recovery.Waiting || end.Reason != recovery.ReasonSequencer {
		w.t.Fatalf("seed %d: A's restart ended %+v", w.seed, end)
	}
	if x.tryConnect(roleA, roleC) == nil {
		w.t.Fatalf("seed %d: C negotiated with A's successor without er3", w.seed)
	}
	for i := range roles {
		x.refused(i, "A waiting")
	}
	r, _ := (&Node{repl: w.nodes[roleC].r, readiness: x.gates[roleC]}).AdminReadiness(w.t.Context())
	if row := r.Closures[0]; !row.ServingReady || row.ServingAdmitted {
		w.t.Fatalf("seed %d: C's readiness without A: %+v", w.seed, r)
	}
}

// transitionInstall installs a new authority naming the new A and B, as
// er3 would at its end (er3 itself is not implemented; the new A's
// committed view starts at an empty baseline, so only new names are read).
// No status survives the install (8z4 review round 1, B1).
func (x *r22) transitionInstall() {
	w := x.w
	w.authority.Sequencer, w.authority.OwnerPartner = w.nodes[roleA].launch, w.nodes[roleB].launch
	w.authority.RecoveryGeneration = sim.UUID(w.seed, "recovery/after-er3")
	w.install()
	clear(x.b.sessions)
	x.b.connectAll()
	for i := range roles {
		if s, known := x.gates[i].Status(x.closure); known {
			w.t.Fatalf("seed %d: role %d kept %+v across the new authority", w.seed, i, s)
		}
		x.refused(i, "new authority")
	}
	for _, i := range w.rng.Perm(roles) {
		x.walk(i, false, func(shown recovery.Status) {
			if !shown.Readiness().ServingReady {
				x.refused(i, "after er3 "+shown.Readiness().WaitReason)
			}
		})
	}
	for _, o := range []int{roleB, roleC} {
		x.read(o, x.write(o))
	}
}

// Without a readiness gate (the default), the R11 rule is unchanged: A is
// not READY without a READY session with B, even with C connected, and
// nothing is gated on a closure status.
func TestWithoutReadinessGateANeedsB(t *testing.T) {
	w := newSimWorld(t, 3)
	w.install()
	if _, errs := w.connect(roleA, roleC); errs[0] != nil || errs[1] != nil {
		t.Fatal(errs)
	}
	if err := w.nodes[roleA].r.Ready(); !errors.Is(err, ErrNotReady) || errors.Is(err, ErrNotServingReady) {
		t.Fatalf("A ready without B: %v", err)
	}
	if err := w.nodes[roleC].r.Ready(); err != nil {
		t.Fatalf("C gated without a readiness gate: %v", err)
	}
	if _, errs := w.connect(roleA, roleB); errs[0] != nil || errs[1] != nil {
		t.Fatal(errs)
	}
	if err := w.nodes[roleA].r.Ready(); err != nil {
		t.Fatalf("A not ready with B: %v", err)
	}
}
