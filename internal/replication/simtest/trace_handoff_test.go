package simtest

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/placement/handoff"
	"git.buetow.org/homelabfs/internal/placement/policy"
	"git.buetow.org/homelabfs/internal/recovery/fence"
	"git.buetow.org/homelabfs/internal/replication/origin"
	"git.buetow.org/homelabfs/internal/sim"
	"git.buetow.org/homelabfs/internal/vfs"
)

// SN17 harness: the five-phase cooperative handoff A -> C (Preferred-owner.md
// "One resumable cooperative transition per closure") in the fence-armed
// simtest world, with the outside-R origin W = D writing throughout.
//
// Real parts: the SN15 decision policy proposes C over three confirming
// rounds (W is hotter but outside R, so it is only reported); the RC10
// closure reservation and activation on the coord memory backend
// (handoff.ReserveClosure, handoff.ActivateClosure); the handoff controller
// on a crashable control root (handoff.Store, handoff.Controller); the RC08
// close machine closing every old domain cooperatively with a verifier that
// refuses every fence attestation (handoff.CooperativeClose, NoFence); and
// old A's real sequencer export at the close (sequencer.ExportTransfer), which
// refuses BUSY unless admission was stopped first.
//
// Glue the harness supplies, because the pieces are not wired (W1):
//
//   - the gate is harness admission: while gated, a W call is invoked in the
//     history but not sent to A; it is served by A' after reopen;
//   - participants persist one answer per (attempt, phase) in memory that a
//     controller crash does not touch; resends are answered from it;
//   - A' = C's import is a recorded copy of the export (the E6 image, the
//     kind-20/21 codecs and A''s own sequencer are not exercised here; SN16's
//     own tests cover ImportTransfer), and the kind-21 acceptance is a digest;
//   - A' serves through the harness view, like FenceWorld.SuccessorWrite: the
//     view at K, the carried claim resolved with its original O and result,
//     then the gated and later calls in order;
//   - the cut slot's same-ID retry is answered from the transferred result.
//
// The in-flight slot is the D10 case: W's durable COMMIT that A has not
// selected (COMMIT_ACCEPT and selected held at W), carried as a claim and
// resolved by A' before any new grant.

const handoffW = NodeD

var errHandoffCrash = errors.New("simtest: handoff controller crashed at a failpoint")

// handoffWorld is one fence-armed world with the handoff controller.
type handoffWorld struct {
	*FenceWorld
	Attempt  record.UUID
	header   handoff.Header
	coord    *countingCoord
	ctlRoot  *vfs.Simulator
	store    *handoff.Store
	Ctrl     *handoff.Controller
	launches int
	registry string

	inflight, first *Call
	pending         []*Call
	answers         map[handoff.Phase][][]byte
	submitted       map[string]bool
	gated, closed   bool
	export          *exported
	accepted        bool
	released        bool
	serving         bool
	succView        sim.ConcurrentView

	// CrashAt is the next controller failpoint to crash at. LoseTransfer
	// loses the first transfer chunk to C and old A's RAM with it.
	CrashAt      string
	LoseTransfer bool
	lost         string

	Restarts, Servings int
	reads              int
	Problems           []string
}

// exported is old A's export and the image digest C recorded.
type exported struct {
	manifest []byte
	claims   int
}

// countingCoord counts the coordination writes.
type countingCoord struct {
	*coord.MemoryClient
	reserves, activates int
}

func (c *countingCoord) Reserve(ctx context.Context, r coord.ReserveRequest) (coord.AttemptRecord, error) {
	c.reserves++
	return c.MemoryClient.Reserve(ctx, r)
}

func (c *countingCoord) Activate(ctx context.Context, r coord.ActivateRequest) (coord.ActivatedClosure, error) {
	c.activates++
	return c.MemoryClient.Activate(ctx, r)
}

func newHandoff(t *testing.T, seed uint64) *handoffWorld {
	t.Helper()
	fw := NewFence(New(t, seed))
	h := &handoffWorld{FenceWorld: fw, Attempt: fw.uuid("attempt/sn17"), coord: &countingCoord{MemoryClient: fw.ctl},
		answers: map[handoff.Phase][][]byte{}, submitted: map[string]bool{}}
	h.registry = fmt.Sprintf("%+v", fw.policy.Registry)
	h.seed()
	h.ctlRoot = fw.disk("handoff-root")
	h.begin()
	return h
}

// seed runs W's replied write, another origin's replied write, then W's
// in-flight write: durable COMMIT at W, not selected by A.
func (h *handoffWorld) seed() {
	h.first = h.Submit(handoffW, "w1", write("f", 0, "W1"))
	h.Run()
	h.Submit(NodeE, "e1", write("f", 4, "E1"))
	h.Run()
	for _, l := range []string{"COMMIT_ACCEPT", "selected"} {
		h.Bus.Fault(holding(func(m *Message) bool { return m.Label == l && m.To == handoffW }))
	}
	h.inflight = h.Submit(handoffW, "w2", write("f", 2, "W2"))
	h.Run()
	if st := h.Status(h.inflight).State; st != origin.Committed || h.Status(h.first).State != origin.Replied {
		h.fatal("simtest: in-flight write seeded as %v", st)
	}
	h.History.Read("before")
}

// rounds runs the SN15 policy over three rounds of demand: W (outside R)
// is the hottest and only reported; C is the hottest R host and proposed.
func (h *handoffWorld) rounds() []handoff.Round {
	counts := map[Node]uint64{NodeA: 10, NodeB: 5, NodeC: 200, NodeD: 300, NodeE: 0}
	var st policy.State
	in := policy.Input{Now: time.Hour, Closure: policy.Closure{Authority: h.hash, Owner: h.machines[NodeA].id},
		Placement: []record.UUID{h.machines[NodeA].id, h.machines[NodeB].id, h.machines[NodeC].id}, Targets: map[record.UUID]policy.Eligibility{}}
	for _, n := range []Node{NodeB, NodeC} {
		in.Targets[h.machines[n].id] = policy.Eligibility{InEveryR: true, AdmittedNormal: true, SourceReady: true, Barriers: true, Compatible: true, Reserve: true, Partner: true}
	}
	var d policy.Decision
	for i := range uint64(3) {
		in.Round = policy.Round{Round: 1 + i, Last: 100 + i, Complete: true}
		for n := range nodeCount {
			in.Round.Counts = append(in.Round.Counts, policy.HostCount{Node: h.machines[n].id, Requests: counts[n]})
		}
		slices.SortFunc(in.Round.Counts, func(a, b policy.HostCount) int { return bytes.Compare(a.Node[:], b.Node[:]) })
		var err error
		if d, st, err = policy.Decide(policy.Defaults(), st, in); err != nil {
			h.fatal("policy: %v", err)
		}
		in.Now += time.Minute
	}
	if d.Action != policy.Propose || d.Target != h.machines[NodeC].id || len(d.Constrained) != 1 || d.Constrained[0].Node != h.machines[handoffW].id {
		h.fatal("simtest: policy decision %+v", d)
	}
	return h.headerRounds(d)
}

func (h *handoffWorld) headerRounds(d policy.Decision) []handoff.Round {
	var out []handoff.Round
	for _, r := range d.Rounds {
		hr := handoff.Round{Round: r.Round, Last: r.Last, Winner: d.Target}
		for _, c := range r.Counts {
			hr.Counts = append(hr.Counts, handoff.HostCount{Node: c.Node, Requests: c.Requests})
			hr.Summaries = append(hr.Summaries, sha256.Sum256(fmt.Appendf(nil, "summary %d %x", r.Round, c.Node)))
		}
		slices.SortFunc(hr.Summaries, func(a, b record.Hash) int { return bytes.Compare(a[:], b[:]) })
		out = append(out, hr)
	}
	return out
}

// begin reserves the closure (RC10) under the attempt ID and writes the
// ATTEMPT record binding the exact reservation.
func (h *handoffWorld) begin() {
	req := handoff.ReserveRequest(h.Attempt, h.controllerLaunch(), []coord.MemberRevision{{Volume: h.volume}}, h.hash, nil, h.policyRevision)
	rec, err := handoff.ReserveClosure(h.Ctx, h.coord, req)
	if err != nil {
		h.fatal("reserve: %v", err)
	}
	rh, err := handoff.ReservationHash(rec.Attempt)
	if err != nil {
		h.fatal("reservation hash: %v", err)
	}
	hist := rec.Attempt.Reserved[0].History
	h.header = handoff.Header{Rounds: h.rounds(), Predecessor: h.hash, Members: []record.UUID{h.volume},
		Source: h.Launch(NodeA), Partner: h.Launch(NodeB), Target: h.Launch(NodeC), TargetPartner: h.Launch(NodeB),
		Reservation: rh, ReservationRevision: uint64(rec.Revision), Epoch: hist.Epoch, Term: hist.CoordinatorTerm,
		ReserveBytes: 1 << 20, ReserveRecords: 64, PartnerBytes: 1 << 20}
	if h.store, err = handoff.NewStore(h.ctlRoot, h.Authority.Cluster); err != nil {
		h.fatal("store: %v", err)
	}
	log, err := h.store.Create(h.Ctx, h.Attempt, h.Authority.Closure, h.controllerLaunch(), h.header)
	if err != nil {
		h.fatal("create: %v", err)
	}
	if h.Ctrl, err = handoff.New(h.config(log)); err != nil {
		h.fatal("controller: %v", err)
	}
}

// controllerLaunch is the controller on old A's node; every restart is a
// new incarnation.
func (h *handoffWorld) controllerLaunch() record.Launch {
	return record.Launch{Node: h.machines[NodeA].id, Incarnation: h.uuid(fmt.Sprintf("handoff-controller/%d", h.launches))}
}

func (h *handoffWorld) config(log *handoff.Log) handoff.Config {
	d := handoffDriver{h}
	return handoff.Config{Log: log, Reserver: d, Closer: d, Transferer: d, Installer: d, Reopener: d, Reconciler: d,
		// skipClock only advances the zero TransitionWorld's virtual time.
		Clock: skipClock{&TransitionWorld{}}, Backoff: handoff.Backoff(TransitionBackoff),
		Failpoint: func(p string) error {
			if p == h.CrashAt {
				h.CrashAt = ""
				return errHandoffCrash
			}
			return nil
		}}
}

// restart crashes the controller's control root (unsynced bytes lost) and
// loads the attempt under a new controller launch.
func (h *handoffWorld) restart() error {
	h.ctlRoot.Crash()
	h.Restarts++
	h.launches++
	h.gatedRead(fmt.Sprintf("restart-%d", h.Restarts))
	var err error
	if h.store, err = handoff.NewStore(h.ctlRoot, h.Authority.Cluster); err != nil {
		return err
	}
	log, err := h.store.Load(h.Ctx, h.Attempt, h.Authority.Closure, h.controllerLaunch())
	if err != nil {
		return err
	}
	h.Ctrl, err = handoff.New(h.config(log))
	return err
}

// Drive runs the attempt, restarting the controller after each injected
// crash, for at most maxRuns runs.
func (h *handoffWorld) Drive(maxRuns int) (handoff.Status, error) {
	for range maxRuns {
		s, err := h.Ctrl.Run(h.Ctx)
		if !errors.Is(err, errHandoffCrash) {
			return s, err
		}
		if err := h.restart(); err != nil {
			return handoff.Status{State: "BLOCKED"}, err
		}
	}
	return h.Ctrl.Status(), fmt.Errorf("simtest: no end after %d runs", maxRuns)
}

func (h *handoffWorld) problem(format string, args ...any) {
	h.Problems = append(h.Problems, fmt.Sprintf(format, args...))
}

// wWrites is W writing throughout: one call per label, gated while the
// handoff holds admission, served by A before the gate and by A' after.
func (h *handoffWorld) wWrites(label string) {
	if h.submitted[label] {
		return
	}
	h.submitted[label] = true
	in := write("f", int64(6+2*len(h.submitted)), fmt.Sprintf("%c%d", 'a'+rune(len(h.submitted)), len(h.submitted)%10))
	switch {
	case h.serving:
		h.successorWrite(handoffW, label, in)
	case h.gated:
		h.pending = append(h.pending, h.History.invoke(label, h.uuid("op/"+label), handoffW, in))
	default:
		h.Submit(handoffW, label, in)
		h.Run()
	}
}

// gatedRead records an unavailable read at C while no successor serves.
func (h *handoffWorld) gatedRead(id string) {
	if !h.serving {
		h.reads++
		h.unavailable(NodeC, fmt.Sprintf("%s#%d", id, h.reads), "HANDOFF")
	}
}

// successorRead records a read at A' = C of the successor's view.
func (h *handoffWorld) successorRead(id string) sim.ConcurrentView {
	if !h.serving {
		h.gatedRead(id)
		return sim.ConcurrentView{}
	}
	return h.record(NodeC, id, cloneView(h.succView))
}

// successorWrite is a call from origin n served and committed by A' = C.
func (h *handoffWorld) successorWrite(n Node, label string, in Intent) *Call {
	c := h.History.invoke(label, h.uuid("op/"+label), n, in)
	h.serve(c)
	return c
}

// serve commits one call at A' and records its reply.
func (h *handoffWorld) serve(c *Call) {
	applyWrite(&h.succView, h.File(), c.Intent)
	h.succView.Cut = append(h.succView.Cut, identity(c.ID))
	tc := &h.History.Trace.Calls[c.index]
	tc.Reply = &sim.ConcurrentResult{Status: "committed", Code: "ok", Origin: tc.Origin, Object: h.File(), Offset: c.Intent.Offset, Count: int64(len(c.Intent.Data))}
	tc.Returned = h.History.next()
}

// retryInflight is W's same-ID retry of the carried slot after reopen: it
// attaches to the transferred result and changes nothing.
func (h *handoffWorld) retryInflight() *Call {
	c := h.History.invoke("w2-retry", h.inflight.ID, handoffW, h.inflight.Intent)
	tc, orig := &h.History.Trace.Calls[c.index], h.History.Reply(h.inflight)
	if orig == nil {
		h.fatal("simtest: carried slot has no reply")
		return c
	}
	r := *orig
	tc.Reply, tc.Returned = &r, h.History.next()
	return c
}

// handoffDriver implements every phase action. A phase's effect is applied
// once; a resend after a crash answers the persisted bodies.
type handoffDriver struct{ h *handoffWorld }

func (d handoffDriver) Perform(ctx context.Context, r handoff.Request) (handoff.Outcome, error) {
	h := d.h
	if r.Attempt != h.Attempt {
		h.problem("request under attempt %v", r.Attempt)
	}
	h.gatedRead("during-" + r.Phase.String())
	// W writes after each phase's effect: from the gate on, its calls wait
	// for A' (a call queued at A behind the carried slot would keep the
	// export BUSY, as it must).
	defer h.wWrites("during-" + r.Phase.String())
	if bodies, ok := h.answers[r.Phase]; ok {
		return handoff.Outcome{Evidence: bodies}, nil
	}
	var out handoff.Outcome
	var err error
	switch r.Phase {
	case handoff.Reserve:
		out, err = h.reserveAndGate(ctx)
	case handoff.Close:
		out, err = h.closeAndSurvey(ctx)
	case handoff.Transfer:
		out, err = h.transfer(ctx)
	case handoff.Install:
		out, err = h.install(ctx)
	default:
		out, err = h.reopen()
	}
	if err == nil && out.Evidence != nil {
		h.answers[r.Phase] = out.Evidence
	}
	return out, err
}

// Verify checks the bodies (in SHA-256 order) against the persisted answer
// and re-derives the phase's key fact from current state.
func (d handoffDriver) Verify(ctx context.Context, r handoff.Request, ev [][]byte) (bool, error) {
	h := d.h
	want, ok := h.answers[r.Phase]
	if !ok || !sameBodies(want, ev) {
		return false, nil
	}
	has := func(b []byte) bool { return slices.ContainsFunc(ev, func(e []byte) bool { return bytes.Equal(e, b) }) }
	switch r.Phase {
	case handoff.Reserve:
		b, err := h.reservationBody(ctx)
		return err == nil && h.gated && has(b), err
	case handoff.Close:
		return h.closed && has(h.ledgerDigest()), nil
	case handoff.Transfer:
		m, err := h.manifest(ctx)
		if err != nil {
			return false, err
		}
		return h.accepted && has(m), nil
	case handoff.Install:
		a, err := h.coord.GetActivation(ctx, h.volume)
		return err == nil && a.Activation.Attempt == h.Attempt && a.Activation.Sequencer.Node == h.machines[NodeC].id, nil
	}
	return h.serving, nil
}

// Reconcile: before the close nothing changed rights; the gate reopens.
func (d handoffDriver) Reconcile(context.Context, handoff.Request) (bool, error) {
	if d.h.closed {
		return false, nil
	}
	d.h.gated = false
	return true, nil
}

// sameBodies compares two body sets regardless of order.
func sameBodies(a, b [][]byte) bool {
	x, y := slices.Clone(a), slices.Clone(b)
	slices.SortFunc(x, bytes.Compare)
	slices.SortFunc(y, bytes.Compare)
	return slices.EqualFunc(x, y, bytes.Equal)
}

// reservationBody re-reads the etcd attempt under the attempt ID (a resend,
// never a second reservation) and binds its exact value.
func (h *handoffWorld) reservationBody(ctx context.Context) ([]byte, error) {
	req := handoff.ReserveRequest(h.Attempt, record.Launch{Node: h.machines[NodeA].id, Incarnation: h.uuid("handoff-controller/0")},
		[]coord.MemberRevision{{Volume: h.volume}}, h.hash, nil, h.policyRevision)
	rec, err := handoff.ReserveClosure(ctx, h.coord, req)
	if err != nil {
		return nil, err
	}
	rh, err := handoff.ReservationHash(rec.Attempt)
	if err != nil || rh != h.header.Reservation {
		return nil, fmt.Errorf("simtest: reservation changed: %v", err)
	}
	return fmt.Appendf(nil, "reservation %x at %d", rh, rec.Revision), nil
}

// reserveAndGate is phase 1: revalidate the reservation, then close new
// admission. W's call before the gate is served by A.
func (h *handoffWorld) reserveAndGate(ctx context.Context) (handoff.Outcome, error) {
	b, err := h.reservationBody(ctx)
	if err != nil {
		return handoff.Outcome{Hold: handoff.NeedsOperator, Reason: "reservation"}, nil
	}
	h.gated = true
	return handoff.Outcome{Evidence: [][]byte{b, fmt.Appendf(nil, "gate %x", h.Attempt)}}, nil
}

// closeAndSurvey is phase 2: every old domain closes cooperatively under
// the attempt's promise, and A's ledger is surveyed. No VM is stopped.
func (h *handoffWorld) closeAndSurvey(ctx context.Context) (handoff.Outcome, error) {
	if !h.gated {
		h.problem("close before the gate")
	}
	p := h.promise(h.hash, h.header.Epoch, h.header.Term)
	p.Transition = h.Attempt
	raw, err := record.EncodeTransitionPromise(p)
	if err != nil {
		return handoff.Outcome{}, err
	}
	inv := h.handoffInventory()
	c, err := fence.NewCloser(fence.CloserConfig{Promises: []record.TransitionPromise{p}, Inventory: inv, Log: &completionLog{}, Verifier: handoff.NoFence{}})
	if err != nil {
		return handoff.Outcome{}, err
	}
	for _, dom := range inv {
		if err := c.Reply(ctx, fence.Reply{Domain: dom.Key, Answer: fence.AnswerClosed, Promise: raw}); err != nil {
			return handoff.Outcome{}, err
		}
	}
	ev, err := handoff.CooperativeClose(c)
	if err != nil {
		return handoff.Outcome{Hold: handoff.Waiting, Reason: "exclusion"}, nil
	}
	h.closed = true
	return handoff.Outcome{Evidence: [][]byte{ev, h.ledgerDigest()}}, nil
}

// handoffInventory is the old authority's domains: A's grant gate, B's
// memory right, the choice rights of C, D and E and the views of B..E. A's
// mounted view is left out: a mounted domain cannot close cooperatively
// before G-08, so this world has no client cache at A.
func (h *handoffWorld) handoffInventory() []fence.Domain {
	key := func(k fence.Kind, n Node, view record.UUID) fence.Domain {
		return fence.Domain{Key: fence.Key{Kind: k, Launch: h.Launch(n), View: view, Predecessor: h.hash}}
	}
	inv := []fence.Domain{key(fence.SequencerGate, NodeA, record.UUID{}), key(fence.PartnerMemory, NodeB, record.UUID{})}
	for _, n := range []Node{NodeC, NodeD, NodeE} {
		inv = append(inv, key(fence.OriginChoice, n, record.UUID{}))
	}
	for _, n := range []Node{NodeB, NodeC, NodeD, NodeE} {
		inv = append(inv, key(fence.View, n, h.viewID(n)))
	}
	return inv
}

// ledgerDigest binds A's durable ledger frames.
func (h *handoffWorld) ledgerDigest() []byte {
	d := sha256.New()
	for _, raw := range h.A.Ledger.Frames()[:h.A.Ledger.Durable()] {
		d.Write(raw)
	}
	return d.Sum(nil)
}

// manifest is old A's real export at K, frozen by the close: every resend
// and re-verification exports the same bytes.
func (h *handoffWorld) manifest(ctx context.Context) ([]byte, error) {
	t, err := h.A.Machine.ExportTransfer(ctx)
	if err != nil {
		return nil, err
	}
	if len(t.Claims) != 1 || t.Claims[0].Operation != h.inflight.ID || t.Claims[0].Origin != h.Launch(handoffW) {
		h.problem("export claims %+v, want W's in-flight slot", t.Claims)
	}
	// Render without pointers so a re-export is byte-equal.
	b := fmt.Appendf(nil, "%x %+v %+v %d %+v %+v", t.Authority, t.Source, t.Cut, t.IssuedThrough, t.Results, t.Holders)
	for _, c := range t.Claims {
		b = fmt.Appendf(b, " claim %x %+v %+v", c.Operation, c.Origin, c.Grant)
		if c.Choice != nil {
			b = fmt.Appendf(b, " choice %+v", *c.Choice)
		}
	}
	return b, nil
}

// transfer is phase 3: old A exports, C records the transfer, and C and B
// append their owned acceptances. LoseTransfer loses the chunk to C and old
// A's RAM: continuity is gone and the attempt falls through.
func (h *handoffWorld) transfer(ctx context.Context) (handoff.Outcome, error) {
	if !h.closed {
		h.problem("transfer before the close")
	}
	if h.LoseTransfer {
		h.LoseTransfer, h.lost = false, "transfer-interrupted"
		h.Crash(NodeA)
	}
	if h.lost != "" {
		// The loss is a durable fact: a resend answers it again.
		return handoff.Outcome{Lost: h.lost}, nil
	}
	m, err := h.manifest(ctx)
	if err != nil {
		return handoff.Outcome{}, err
	}
	image := sha256.Sum256(fmt.Appendf(nil, "%+v", h.A.view(h.History.names)))
	h.export, h.accepted = &exported{manifest: m, claims: 1}, true
	return handoff.Outcome{Evidence: [][]byte{m, image[:], fmt.Appendf(nil, "kind21 %x C", h.Attempt), fmt.Appendf(nil, "kind21 %x B", h.Attempt)}}, nil
}

// successorAuthority is the installed authority with A' = C, B' = B at the
// reserved epoch.
func (h *handoffWorld) successorAuthority(ctx context.Context) (record.Hash, error) {
	rec, err := h.coord.GetAttempt(ctx, h.Attempt)
	if err != nil {
		return record.Hash{}, err
	}
	a := h.Authority
	a.Sequencer, a.OwnerPartner = h.Launch(NodeC), h.Launch(NodeB)
	a.Volumes = slices.Clone(a.Volumes)
	a.Volumes[0].Epoch, a.Volumes[0].Configuration = rec.Attempt.Reserved[0].History.Epoch, rec.Attempt.Reserved[0].History.Configuration
	return record.NormalAuthorityHash(a)
}

// install is phase 4: the RC10 activation of A' = C, B' = B, read first.
func (h *handoffWorld) install(ctx context.Context) (handoff.Outcome, error) {
	if !h.closed || h.export == nil {
		h.problem("install before the transfer")
	}
	ah, err := h.successorAuthority(ctx)
	if err != nil {
		return handoff.Outcome{}, err
	}
	mh := sha256.Sum256(h.export.manifest)
	c, b := h.Launch(NodeC), h.Launch(NodeB)
	req := coord.ActivateRequest{Attempt: h.Attempt, Authority: handoff.HexHash(ah), Manifest: handoff.HexHash(mh),
		Sequencer: coord.Launch{Node: c.Node, Incarnation: c.Incarnation}, Partner: coord.Launch{Node: b.Node, Incarnation: b.Incarnation}}
	acts, err := handoff.ActivateClosure(ctx, h.coord, []record.UUID{h.volume}, req)
	if err != nil {
		return handoff.Outcome{}, err
	}
	return handoff.Outcome{Evidence: [][]byte{fmt.Appendf(nil, "%+v", acts), ah[:]}}, nil
}

// reopen is phase 5: A' = C opens on positive acknowledgements. It resolves
// the carried claim first (original O and result), then serves the gated
// calls in order; old A becomes an ordinary origin, and its transferred RAM
// is released only after the owned acceptance.
func (h *handoffWorld) reopen() (handoff.Outcome, error) {
	if a, err := h.coord.GetActivation(h.Ctx, h.volume); err != nil || a.Activation.Attempt != h.Attempt {
		h.problem("reopen without this attempt's activation: %v", err)
	}
	if !h.accepted {
		h.problem("old A released RAM before the owned acceptance")
	}
	h.released = true
	h.succView = cloneView(h.A.view(h.History.names))
	h.serve(h.inflight)
	h.serving = true
	h.Servings++
	for _, c := range h.pending {
		h.serve(c)
	}
	h.pending = nil
	h.successorWrite(NodeA, "a-origin", write("f", 30, "A1"))
	var acks [][]byte
	for n := range nodeCount {
		acks = append(acks, fmt.Appendf(nil, "view-generation ack %s %x", n, h.Attempt))
	}
	return handoff.Outcome{Evidence: acks}, nil
}

// eachHandoff runs fn once per seed in a fresh handoff world.
func eachHandoff(t *testing.T, fn func(*testing.T, *handoffWorld)) {
	for _, seed := range seeds {
		t.Run(fmt.Sprintf("seed%d", seed), func(t *testing.T) { fn(t, newHandoff(t, seed)) })
	}
}

// afterReopen is W writing on after the reopen, its same-ID retry of the
// carried slot, and reads at A'.
func (h *handoffWorld) afterReopen() {
	h.successorRead("after-reopen")
	h.wWrites("after-1")
	h.retryInflight()
	h.wWrites("after-2")
	h.successorRead("final")
}

// handedOff requires the attempt to finish OPEN with every oracle part:
// one reservation, one activation, one reopening, no VM stop, an unchanged
// replica set, every call answered, no harness problem, at most maxRestarts
// controller restarts, and a passing concurrent history.
func handedOff(t *testing.T, h *handoffWorld, s handoff.Status, err error, maxRestarts int) {
	t.Helper()
	if err != nil || s.State != "OPEN" || h.Ctrl.Result() != handoff.Finished {
		t.Fatalf("attempt: %v %+v", err, s)
	}
	h.afterReopen()
	if h.coord.reserves != 1 || h.coord.activates != 1 || h.Servings != 1 || len(h.Broker) != 0 || !h.released {
		t.Fatalf("reserves %d activates %d servings %d broker %v released %v", h.coord.reserves, h.coord.activates, h.Servings, h.Broker, h.released)
	}
	p, perr := h.coord.GetPolicy(h.Ctx)
	if perr != nil || fmt.Sprintf("%+v", p.Policy.Registry) != h.registry {
		t.Fatalf("replica set or admission changed: %v", perr)
	}
	for i, c := range h.History.Trace.Calls {
		if c.Reply == nil {
			t.Fatalf("call %d (%s) unanswered", i, c.Attempt)
		}
	}
	if len(h.Problems) != 0 {
		t.Fatalf("problems: %q", h.Problems)
	}
	if h.Restarts > maxRestarts {
		t.Fatalf("restarts %d", h.Restarts)
	}
	if r := h.History.Check(); r.Verdict != sim.ConcurrentPass {
		t.Fatalf("oracle %s: %s\ncalls %+v\nreads %+v", r.Verdict, r.Reason, h.History.Trace.Calls, h.History.Trace.Reads)
	}
}

// TestHandoffServesWithWWritingThroughout is the SN17 A -> C handoff over
// the eight seeds without a crash.
func TestHandoffServesWithWWritingThroughout(t *testing.T) {
	t.Parallel()
	eachHandoff(t, func(t *testing.T, h *handoffWorld) {
		s, err := h.Drive(1)
		handedOff(t, h, s, err, 0)
		if !reflect.DeepEqual(h.Header().Target, h.Launch(NodeC)) {
			t.Fatal("target is not C")
		}
	})
}

// Header returns the attempt's recorded header.
func (h *handoffWorld) Header() handoff.Header { return h.header }

// TestHandoffCrashAtEveryFailpoint crashes the controller's control root at
// each of the 20 controller failpoints, for every seed, and resumes the same
// attempt to OPEN with exactly one restart.
func TestHandoffCrashAtEveryFailpoint(t *testing.T) {
	t.Parallel()
	points := handoff.Points()
	if len(points) != 20 {
		t.Fatalf("%d failpoints, want 20", len(points))
	}
	for _, p := range points {
		t.Run(p, func(t *testing.T) {
			eachHandoff(t, func(t *testing.T, h *handoffWorld) {
				h.CrashAt = p
				s, err := h.Drive(3)
				if h.CrashAt != "" || h.Restarts != 1 {
					t.Fatalf("failpoint %s not reached: restarts %d", p, h.Restarts)
				}
				handedOff(t, h, s, err, 1)
			})
		})
	}
}

// interrupted runs an attempt whose transfer is lost with old A's RAM,
// optionally crashing the controller right after.
func interrupted(t *testing.T, h *handoffWorld, crash bool) {
	t.Helper()
	h.LoseTransfer = true
	if crash {
		h.CrashAt = "transfer.after-effect"
		h.LoseTransfer = true
	}
	s, err := h.Drive(3)
	if err != nil || s.State != "FALLTHROUGH" || s.WaitReason != "crash-recovery:transfer-interrupted" {
		t.Fatalf("attempt: %v %+v", err, s)
	}
}

// TestHandoffInterruptedTransferNeverReopens is the crash rule: a lost
// transfer blocks reopening for good, across a restart; nothing activates,
// the gated calls stay unanswered, reads stay unavailable, and the attempt
// ends only SUPERSEDED by the crash-recovery transition.
func TestHandoffInterruptedTransferNeverReopens(t *testing.T) {
	t.Parallel()
	for _, crash := range []bool{false, true} {
		t.Run(fmt.Sprintf("crash=%v", crash), func(t *testing.T) {
			eachHandoff(t, func(t *testing.T, h *handoffWorld) {
				interrupted(t, h, crash)
				if err := h.restart(); err != nil {
					t.Fatal(err)
				}
				if s, err := h.Drive(1); err != nil || s.State != "FALLTHROUGH" {
					t.Fatalf("after restart: %v %+v", err, s)
				}
				if err := h.Ctrl.ReopenAllowed(); !errors.Is(err, handoff.ErrFallThrough) {
					t.Fatalf("reopen guard: %v", err)
				}
				if err := h.Ctrl.Cancel(h.Ctx); !errors.Is(err, handoff.ErrClosed) {
					t.Fatalf("rollback after close: %v", err)
				}
				h.gatedRead("after-loss")
				if h.coord.activates != 0 || h.Servings != 0 || h.serving || len(h.Broker) != 0 || len(h.pending) == 0 {
					t.Fatalf("activates %d servings %d pending %d", h.coord.activates, h.Servings, len(h.pending))
				}
				for _, c := range h.pending {
					if h.History.Reply(c) != nil {
						t.Fatalf("gated call %s answered", c.Attempt)
					}
				}
				if r := h.History.Check(); r.Verdict != sim.ConcurrentPass {
					t.Fatalf("oracle %s: %s", r.Verdict, r.Reason)
				}
				successor := sha256.Sum256([]byte("crash-recovery transition ordinal 1"))
				if err := h.Ctrl.Supersede(h.Ctx, successor); err != nil || h.Ctrl.Result() != handoff.Superseded {
					t.Fatalf("supersede: %v", err)
				}
			})
		})
	}
}

// TestHandoffNegativesRefuted maps the PreferredOwner negative profiles onto
// histories the oracle must refute:
//
//   - stale frontier (PreferredOwnerNegativeFrontier): A' takes the frontier
//     at K and drops the carried slot, so every read after reopen lacks W's
//     committed in-flight write while its committed reply stands;
//   - interrupted reopen (PreferredOwnerNegativeContinuity): after the lost
//     transfer, A' reopens anyway from its own backing at genesis and serves
//     a view without the replied writes.
//
// The controller refuses the second structurally (ReopenAllowed answers
// ErrFallThrough, TestHandoffInterruptedTransferNeverReopens); these show
// the oracle catches either history if a defect produced it.
func TestHandoffNegativesRefuted(t *testing.T) {
	t.Parallel()
	eachHandoff(t, func(t *testing.T, h *handoffWorld) {
		s, err := h.Drive(1)
		handedOff(t, h, s, err, 0)
		before := h.History.Trace.Reads[0].View
		caught(t, h.World, "stale-frontier", func(tr *sim.ConcurrentTrace) {
			lost, changed := identity(h.inflight.ID), 0
			defer func() {
				if changed == 0 {
					t.Fatal("no read after reopen carries the in-flight slot")
				}
			}()
			for i := range tr.Reads {
				v := &tr.Reads[i].View
				if !slices.Contains(v.Cut, lost) {
					continue
				}
				v.Cut = slices.DeleteFunc(slices.Clone(v.Cut), func(c sim.ConcurrentIdentity) bool { return c == lost })
				data := []byte(content(*v, h.File()))
				copy(data[2:4], content(before, h.File())[2:4])
				setContent(tr, i, h.File(), string(data))
				changed++
			}
		})
	})
	eachHandoff(t, func(t *testing.T, h *handoffWorld) {
		interrupted(t, h, false)
		caught(t, h.World, "interrupted-reopen", func(tr *sim.ConcurrentTrace) {
			at := h.History.tick + 1
			tr.Reads = append(tr.Reads, sim.ConcurrentRead{ID: "read:reopened-anyway", Origin: h.History.origin(NodeC), Invoked: at, Returned: at + 1,
				View: cloneView(h.baselineView())})
		})
	})
}
