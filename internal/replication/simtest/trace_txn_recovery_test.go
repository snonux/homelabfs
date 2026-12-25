package simtest

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/recovery/selection"
	"git.buetow.org/homelabfs/internal/recovery/transition"
	"git.buetow.org/homelabfs/internal/sim"
)

// SN24: an R10-style crash simulation with a cross-volume transaction in
// flight (Simulation.md, "Transaction closure takeover (SN24)"). One carrier
// world runs an SN23 transaction T through origin D until the bus holds it in
// one of txnClasses, then the R10 workload, then A crashes. The real RC09
// controller runs a SEQUENCER or COLD attempt and crashes at each of its
// failpoints. D1/D5 call transition.Discover and L2 calls selection.Select
// and selection.SelectTransactions over the transaction chain.
//
// Glue, beyond the R10 and SN23 glue:
//
//   - the carrier's one-volume closure and the two-volume transaction closure
//     are separate authorities on the same machines, so one attempt recovers
//     both: D1 discovers each (the carrier's must equal the header, the
//     transaction's must be exactly its installed closure) and L2 resolves
//     each chain. One authority that holds both chains needs W7;
//   - A's phase-grant ledger (the grants only) is read as A's sealed durable
//     ledger; origintxn keeps it in RAM. Selections, acceptances and A's
//     logical view are lost with A. Origins report their durable journals;
//   - no successor engine exists that writes the term-2 DECISION, the
//     remaining INSTALLs, COMPLETE and TxnResult (origintxn cannot resume a
//     chain; W7). The successor's view is the baseline plus the redo of the
//     prepares a selected COMMIT names, and a retry is answered from the
//     verdict: from the selected TxnResult when there is one, else from the
//     verdict digest that L2's COMPLETE evidence binds.

// txnClass is where the bus holds T before the crash, and what recovery
// must select.
type txnClass struct {
	name   string
	label  string // the held message label
	nth    int    // which message with that label
	action selection.TxnAction
	commit bool
}

var txnClasses = []txnClass{
	{"bound", "txn:grant/begin", 1, selection.TxnAbort, false},
	{"prepared-one", "txn:origin-result/prepared", 1, selection.TxnAbort, false},
	{"prepared", "txn:origin-result/prepared", 2, selection.TxnAbort, false},
	{"decision-staged", "txn:grant/decision", 1, selection.TxnAbort, false},
	{"decision-chosen", "txn:choice/decision", 1, selection.TxnResume, true},
	{"install-one", "txn:origin-result/install", 1, selection.TxnResume, true},
	{"barrier", "txn:domain", 1, selection.TxnResume, true},
	{"complete", "txn:reply", 1, selection.TxnKeep, true},
}

// txnRecovery is one transaction world and one transition world on a carrier.
type txnRecovery struct {
	t     *testing.T
	x     *TxnWorld
	tw    *TransitionWorld
	class txnClass
	call  *TxnCall
	// bug breaks the successor: "reverse" ignores a selected COMMIT,
	// "half" applies one participant's redo only.
	bug string
}

// newTxnRecovery stages T in class, seeds the R10 workload in ordinary and
// crashes A.
func newTxnRecovery(t *testing.T, seed uint64, class txnClass, ordinary string, trigger transition.Trigger) *txnRecovery {
	t.Helper()
	w := New(t, seed)
	r := &txnRecovery{t: t, x: NewTxnWorldOn(w, NodeD, origintxn.BugNone), class: class}
	seen := 0
	w.Bus.Fault(holding(func(m *Message) bool {
		if m.Label != class.label {
			return false
		}
		seen++
		return seen == class.nth
	}))
	r.call = r.x.Execute("rename", NodeD, 1, "rename", "d/f", "g")
	r.x.Run()
	if len(w.Bus.Held()) == 0 || r.x.Reply(r.call) != nil || r.x.Seq.Err() != nil {
		t.Fatalf("class %s not staged: held %d reply %+v err %v", class.name, len(w.Bus.Held()), r.x.Reply(r.call), r.x.Seq.Err())
	}
	r.tw = NewTransition(w, ordinary, trigger) // crashes A
	r.x.logs[NodeA].volatile = nil
	r.x.mem[NodeA].Lose()
	return r
}

// survey builds the verified survey of the transaction chain and selects it.
func (r *txnRecovery) survey() (selection.Decision, selection.TxnDecision, []selection.TxnPhase) {
	in := selection.Input{Frontier: selection.Frontier{Basis: selection.FrontierSealedLedger}, Admitted: r.tw.Authority.Admitted}
	_, frames, err := r.x.Seq.Graph()
	if err != nil {
		r.t.Fatalf("ledger: %v", err)
	}
	var phases []selection.TxnPhase
	through := map[record.OriginStream]record.NormalRef{}
	cover := func(ref record.NormalRef) {
		if ref.Sequence > through[ref.Stream].Sequence {
			through[ref.Stream] = ref
		}
	}
	in.Disks = append(in.Disks, sealedDisk(r.x.launches[NodeA], r.x.Seq.Issued()))
	for _, ref := range r.x.Seq.Issued() {
		rec, err := record.DecodeNormal(frames[ref])
		if err != nil {
			r.t.Fatalf("ledger frame: %v", err)
		}
		g, p, ok := selection.PhaseOf(ref, rec)
		if !ok {
			r.t.Fatalf("ledger frame of kind %d is no phase grant", ref.Kind)
		}
		in.Grants, phases = append(in.Grants, g), append(phases, p)
		in.Frontier.Through = max(in.Frontier.Through, g.Serial)
		cover(ref)
	}
	for n := NodeB; n < nodeCount; n++ {
		r.surveyOrigin(&in, n, cover)
	}
	for stream, last := range through {
		in.Sources = append(in.Sources, record.SourceCoverage{Stream: stream, Holder: last.Creator, Through: last.Sequence, Last: last})
	}
	d := selection.Select(in)
	if !d.Ready() {
		return d, selection.TxnDecision{}, phases
	}
	return d, selection.SelectTransactions(selection.TxnInput{Cut: d.Cut, Phases: phases}), phases
}

// surveyOrigin adds one origin's durable choices and results and its sealed
// close report (COMPLETE when it chose anything; issued through its last
// grant).
func (r *txnRecovery) surveyOrigin(in *selection.Input, n Node, cover func(record.NormalRef)) {
	l := r.x.launches[n]
	state := uint8(2)
	var refs []record.NormalRef
	for _, raw := range r.x.logs[n].durable {
		rec, err := record.DecodeNormal(raw)
		if err != nil {
			r.t.Fatalf("journal of %s: %v", n, err)
		}
		ref, err := record.NormalReference(raw)
		if err != nil {
			r.t.Fatalf("journal of %s: %v", n, err)
		}
		cover(ref)
		refs = append(refs, ref)
		switch p := rec.Payload.(type) {
		case record.OriginChoice:
			in.Choices, state = append(in.Choices, selection.ChoiceOf(ref, p)), 3
		case record.NormalResult:
			in.Results = append(in.Results, selection.ResultOf(ref, p))
		}
	}
	in.Disks = append(in.Disks, sealedDisk(l, refs))
	var issued uint64
	for _, g := range in.Grants {
		if g.Origin == l {
			issued = max(issued, g.Serial)
		}
	}
	if issued != 0 {
		in.Origins = append(in.Origins, l)
		in.Reports = append(in.Reports, selection.CloseReport{OriginCloseReport: record.OriginCloseReport{Origin: l, Reporter: l, State: state, IssuedThrough: issued}})
	}
}

// verdict is T's recovery selection; it fails the test when blocked.
func (r *txnRecovery) verdict() (selection.TxnVerdict, []selection.TxnPhase) {
	d, td, phases := r.survey()
	if !d.Ready() || !td.Ready() || len(td.Transactions) != 1 {
		r.t.Fatalf("selection blocked: %+v %+v", d.Blocks, td.Blocks)
	}
	return td.Transactions[0], phases
}

// discover is D1/D5 for both closures. The carrier's volume has no
// transaction dependency; the transaction closure grows from the anchor to
// exactly its installed members.
func (r *txnRecovery) discover(header []record.UUID) transition.Outcome {
	_, _, phases := r.survey()
	var payloads []any
	for _, p := range phases {
		payloads = append(payloads, p.Payload)
	}
	deps := transition.TransactionDependencies(payloads)
	txn := transition.Discover(transition.Discovery{Seed: []record.UUID{r.x.session.Anchor}, Dependencies: deps})
	if txn.Hold != transition.Running {
		return txn
	}
	if !slices.Equal(txn.Members, r.x.Volumes[:]) {
		return transition.Outcome{Superseded: true}
	}
	out := transition.Discover(transition.Discovery{Seed: header, Dependencies: deps})
	if out.Hold == transition.Running {
		var b []byte
		for _, v := range txn.Members {
			b = append(b, v[:]...)
		}
		out.Evidence = []transition.Evidence{{Class: transition.ClassAuthority, Digest: sha256.Sum256(append(b, "txn-closure"...))}}
	}
	return out
}

// extra is the transaction part of a central step: nothing for other steps.
func (r *txnRecovery) extra(req transition.Request) (transition.Outcome, bool) {
	switch req.Step.ID {
	case "D1", "D5":
		return r.discover(req.Header.Members), true
	case "L2":
		d, td, _ := r.survey()
		switch {
		case d.Quarantined() || td.Quarantined():
			return transition.Outcome{Hold: transition.Quarantined, Reason: "contradiction"}, true
		case !d.Ready() || !td.Ready():
			return transition.Outcome{Hold: transition.Waiting, Reason: "select:transaction"}, true
		}
		var b []byte
		for _, v := range td.Transactions {
			b = append(b, v.Canonical()...)
		}
		return transition.Outcome{Evidence: []transition.Evidence{item(transition.ClassAcknowledge, b, 1, nil)}}, true
	}
	return transition.Outcome{}, false
}

// txnDriver adds the transaction closure to the R10 driver's D1, D5 and L2.
type txnDriver struct {
	transitionDriver
	r *txnRecovery
}

func (d txnDriver) Perform(ctx context.Context, req transition.Request) (transition.Outcome, error) {
	out, err := d.transitionDriver.Perform(ctx, req)
	if err != nil || out.Hold != transition.Running || out.Superseded {
		return out, err
	}
	more, ok := d.r.extra(req)
	if !ok {
		return out, nil
	}
	if more.Hold != transition.Running || more.Superseded {
		return more, nil
	}
	if more.Members != nil {
		out.Members = more.Members
	}
	out.Evidence = append(out.Evidence, more.Evidence...)
	return out, nil
}

func (d txnDriver) Verify(ctx context.Context, req transition.Request, ev []transition.Evidence) (bool, error) {
	more, ok := d.r.extra(req)
	if !ok {
		return d.transitionDriver.Verify(ctx, req, ev)
	}
	if more.Hold != transition.Running || more.Superseded || len(more.Evidence) != 1 {
		return false, nil
	}
	i := slices.IndexFunc(ev, func(e transition.Evidence) bool { return sameEvidence(e, more.Evidence[0]) })
	if i < 0 {
		return false, nil // the recorded selection no longer verifies
	}
	return d.transitionDriver.Verify(ctx, req, slices.Delete(slices.Clone(ev), i, i+1))
}

// rewire replaces the controller with one whose D and L actions include the
// transaction closure.
func (r *txnRecovery) rewire() error {
	cfg := r.tw.config(r.tw.log)
	d := txnDriver{transitionDriver{r.tw}, r}
	cfg.Discoverer, cfg.Selector = d, d
	var err error
	r.tw.Ctrl, err = transition.New(cfg)
	return err
}

// drive runs the attempt, restarting the controller after each injected
// crash.
func (r *txnRecovery) drive(maxRuns int) (transition.Status, error) {
	r.tw.Begin()
	if err := r.rewire(); err != nil {
		return transition.Status{}, err
	}
	for range maxRuns {
		s, err := r.tw.Ctrl.Run(r.tw.Ctx)
		if !errors.Is(err, errControllerCrash) {
			return s, err
		}
		if err := r.tw.restart(); err != nil {
			return transition.Status{State: "BLOCKED", WaitReason: "controller-log"}, err
		}
		if err := r.rewire(); err != nil {
			return transition.Status{}, err
		}
	}
	return r.tw.Ctrl.Status(), fmt.Errorf("simtest: no end after %d runs", maxRuns)
}

// successorView is the transaction closure as the successor serves it: the
// baseline, plus the redo of every prepare a selected COMMIT names.
func (r *txnRecovery) successorView(v selection.TxnVerdict, phases []selection.TxnPhase) sim.ConcurrentView {
	state := newTxnStore(r.x).committed
	var cut []sim.ConcurrentIdentity
	if v.Outcome == record.TxnCommit && r.bug != "reverse" {
		prepares := v.Prepares
		if r.bug == "half" {
			prepares = prepares[:1]
		}
		for _, e := range prepares {
			i := slices.IndexFunc(phases, func(p selection.TxnPhase) bool { return p.Ref == e.Prepared })
			state.apply(phases[i].Payload.(record.TxnPrepared).Redo)
		}
		cut = []sim.ConcurrentIdentity{r.x.identity(1)}
	}
	return state.view(r.x, cut)
}

// readSuccessor records one whole-closure read at the successor B.
func (r *txnRecovery) readSuccessor(id string) sim.ConcurrentView {
	v, phases := r.verdict()
	view := r.successorView(v, phases)
	at := r.x.next()
	r.x.Trace.Reads = append(r.x.Trace.Reads, sim.ConcurrentRead{ID: "read:" + id, Origin: r.x.Origin(NodeB), Invoked: at, Returned: r.x.next(), View: view})
	return view
}

// retry sends T's bytes again through node n after recovery and records the
// successor's answer from the verdict.
func (r *txnRecovery) retry(attempt string, n Node) *sim.ConcurrentResult {
	v, _ := r.verdict()
	old := r.x.Trace.Calls[r.call.index]
	c := r.x.call(attempt, n, old.Identity, old.Intent)
	reply := &sim.ConcurrentResult{Origin: r.x.Origin(NodeD), Status: "aborted", Code: "authority_unavailable"}
	if v.Outcome == record.TxnCommit && r.bug != "reverse" {
		reply.Status, reply.Code = "committed", "ok"
		reply.Object = txnObject(newTxnStore(r.x).committed.view(r.x, nil), r.x.Volumes[0], "d/f").ID
	}
	digest := sha256.Sum256(v.Canonical())
	reply.StableResult = append([]byte("recovery-select:"), digest[:]...)
	if v.Result != nil {
		reply.StableResult, _ = record.EncodeNormalRef(*v.Result)
	}
	r.x.Trace.Calls[c.index].Reply, r.x.Trace.Calls[c.index].Returned = reply, r.x.next()
	return reply
}

// recovered checks one finished attempt: the ordinary R10 oracle parts, the
// selected verdict, atomic visibility at the successor, and one immutable
// result over two retries through different origins.
func (r *txnRecovery) recovered(s transition.Status, err error, before selection.TxnVerdict, restarts int) {
	t := r.t
	t.Helper()
	served(t, r.tw, s, err, restarts)
	v, _ := r.verdict()
	if v.Action != r.class.action || (v.Outcome == record.TxnCommit) != r.class.commit || !bytes.Equal(v.Canonical(), before.Canonical()) {
		t.Fatalf("%s: verdict %+v (before recovery %+v)", r.class.name, v, before)
	}
	if v.Action == selection.TxnAbort && v.Term != 2 {
		t.Fatalf("abort term %d, want 2", v.Term)
	}
	view := r.readSuccessor("successor")
	renamed, kept := txnHas(view, r.x.Volumes[1], "g"), txnHas(view, r.x.Volumes[0], "d/f")
	if renamed == kept || renamed != r.class.commit {
		t.Fatalf("%s: rename visible %v, source kept %v", r.class.name, renamed, kept)
	}
	first, second := r.retry("retry-c", NodeC), r.retry("retry-e", NodeE)
	wantStatus := map[bool]string{true: "committed", false: "aborted"}[r.class.commit]
	if first.Status != wantStatus || !bytes.Equal(first.StableResult, second.StableResult) || first.Status != second.Status || first.Origin != second.Origin {
		t.Fatalf("%s: retries %+v / %+v", r.class.name, first, second)
	}
	r.readSuccessor("after-retry")
	if rep := r.x.Check(); rep.Verdict != sim.ConcurrentPass {
		t.Fatalf("transaction oracle %s: %s\ncalls %+v", rep.Verdict, rep.Reason, r.x.Trace.Calls)
	}
}

// TestTxnRecoveryClassesServe recovers every class without a controller
// crash: over the eight seeds for SEQUENCER, and once per class for COLD.
func TestTxnRecoveryClassesServe(t *testing.T) {
	t.Parallel()
	for i, class := range txnClasses {
		for j, seed := range seeds {
			trigger := transition.TriggerSequencer
			if j == i%len(seeds) {
				trigger = transition.TriggerCold
			}
			t.Run(fmt.Sprintf("%s/seed%d/%d", class.name, seed, trigger), func(t *testing.T) {
				r := newTxnRecovery(t, seed, class, SeedClasses[(i+j)%len(SeedClasses)], trigger)
				before, _ := r.verdict()
				s, err := r.drive(2)
				r.recovered(s, err, before, 0)
			})
		}
	}
}

// TestTxnRecoveryCrashControllerAtEveryFailpoint crashes the controller at
// each of the 104 controller failpoints of SEQUENCER, and at every fourth of
// COLD (the same steps; R10 itself covers all of COLD), while T is in
// flight. The class, the ordinary boundary class and the seed rotate with
// the failpoint. The resumed attempt serves, T is visible as a whole or not
// at all, and its result is the same before and after the crash.
func TestTxnRecoveryCrashControllerAtEveryFailpoint(t *testing.T) {
	t.Parallel()
	for _, trigger := range []transition.Trigger{transition.TriggerSequencer, transition.TriggerCold} {
		points := transition.ControllerPointsFor(trigger)
		if len(points) != 104 {
			t.Fatalf("trigger %d: %d controller failpoints, want 104", trigger, len(points))
		}
		for i, p := range points {
			if trigger == transition.TriggerCold && i%4 != 0 {
				continue
			}
			class := txnClasses[i%len(txnClasses)]
			t.Run(fmt.Sprintf("%d/%s/%s", trigger, p, class.name), func(t *testing.T) {
				t.Parallel() // failpoints are independent worlds (task 365)
				r := newTxnRecovery(t, seeds[i%len(seeds)], class, SeedClasses[i%len(SeedClasses)], trigger)
				before, _ := r.verdict()
				r.tw.CrashAt = p
				s, err := r.drive(3)
				if r.tw.CrashAt != "" || r.tw.Restarts != 1 {
					t.Fatalf("failpoint %s not reached: restarts %d", p, r.tw.Restarts)
				}
				r.recovered(s, err, before, 1)
			})
		}
	}
}

// TestTxnRecoveryEveryClassAtSelection: each class crashes at every L2
// failpoint, where the transaction verdict is written and re-verified, so no
// class depends on the rotation above for it.
func TestTxnRecoveryEveryClassAtSelection(t *testing.T) {
	t.Parallel()
	var points []string
	for _, p := range transition.ControllerPointsFor(transition.TriggerSequencer) {
		if strings.HasPrefix(p, "L2.") {
			points = append(points, p)
		}
	}
	if len(points) == 0 {
		t.Fatal("no L2 failpoints")
	}
	for i, class := range txnClasses {
		for j, p := range points {
			t.Run(class.name+"/"+p, func(t *testing.T) {
				r := newTxnRecovery(t, seeds[(i+j)%len(seeds)], class, SeedClasses[j%len(SeedClasses)], transition.TriggerSequencer)
				before, _ := r.verdict()
				r.tw.CrashAt = p
				s, err := r.drive(3)
				r.recovered(s, err, before, 1)
			})
		}
	}
}

// Negative: a successor that reverses a COMMIT A had already published
// (class complete: a pre-crash read shows the rename) is refuted by the
// history oracle, and so is one that applies only one participant's redo.
func TestTxnRecoveryNegativeSuccessors(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ bug, class string }{{"reverse", "complete"}, {"half", "decision-chosen"}, {"half", "complete"}} {
		t.Run(c.bug+"/"+c.class, func(t *testing.T) {
			class := txnClasses[slices.IndexFunc(txnClasses, func(x txnClass) bool { return x.name == c.class })]
			r := newTxnRecovery(t, 13, class, "replied", transition.TriggerSequencer)
			if s, err := r.drive(2); err != nil || s.State != "SERVING" {
				t.Fatalf("attempt: %v %+v", err, s)
			}
			r.bug = c.bug
			r.readSuccessor("successor")
			r.retry("retry-c", NodeC)
			if rep := r.x.Check(); rep.Verdict != sim.ConcurrentFail {
				t.Fatalf("oracle did not refute %s: %s %s", c.bug, rep.Verdict, rep.Reason)
			}
		})
	}
}

// Negative: recorded L2 evidence that no longer matches the survey does not
// verify after a restart: the attempt is held, and nothing is served.
func TestTxnRecoveryChangedSelectionFailsClosed(t *testing.T) {
	t.Parallel()
	class := txnClasses[slices.IndexFunc(txnClasses, func(x txnClass) bool { return x.name == "decision-chosen" })]
	r := newTxnRecovery(t, 5, class, "replied", transition.TriggerSequencer)
	r.tw.CrashAt = "M1.before-intent"
	r.tw.Begin()
	if err := r.rewire(); err != nil {
		t.Fatal(err)
	}
	if _, err := r.tw.Ctrl.Run(r.tw.Ctx); !errors.Is(err, errControllerCrash) {
		t.Fatalf("no crash at M1: %v", err)
	}
	// D's durable decision choice disappears (a rolled-back disk).
	log := r.x.logs[NodeD]
	log.durable = log.durable[:len(log.durable)-2]
	if err := r.tw.restart(); err != nil {
		t.Fatal(err)
	}
	if err := r.rewire(); err != nil {
		t.Fatal(err)
	}
	s, err := r.tw.Ctrl.Run(r.tw.Ctx)
	if s.State == "SERVING" || r.tw.Servings != 0 || r.tw.Activates != 0 {
		t.Fatalf("served on changed evidence: %+v %v", s, err)
	}
}
