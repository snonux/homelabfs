package origintxn

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// committedKinds is the phase order of one committed two-volume transaction
// after the session and the two affinity copies.
var committedKinds = []uint16{record.TxnClaimKind, record.TxnBindKind, record.TxnBeginKind, record.TxnBeginKind, record.TxnPreparedKind, record.TxnPreparedKind,
	record.TxnDecisionKind, record.TxnInstallKind, record.TxnInstallKind, record.TxnViewBarrierKind, record.TxnCompleteKind, record.TxnResultKind}

func TestCommitProtectsEveryPhaseBeforeItPublishesOnce(t *testing.T) {
	for _, origin := range []string{"outside", "replica", "owner"} {
		t.Run(origin, func(t *testing.T) {
			r := newRig(t, BugNone)
			o := map[string]record.Launch{"outside": r.lw, "replica": r.lc, "owner": r.la}[origin]
			r.setup(o)
			rid := r.execute(o, 1, "b")
			r.run()
			r.clean()
			if got := r.kinds()[3:]; !slices.Equal(got, committedKinds) {
				t.Fatalf("phase kinds %v, want %v", got, committedKinds)
			}
			if err := r.seq.Verify(); err != nil {
				t.Fatalf("VerifyTxnGraph: %v", err)
			}
			if got := strings.Join(r.planner.events, ""); got != "iip" {
				t.Fatalf("planner events %q, want both installs staged before one publication", got)
			}
			reply := r.reply(rid)
			if reply == nil || reply.State != Committed || reply.Origin != o || reply.Outcome.Generation != 13 || r.seq.Generation() != 13 { // the serial of its view barrier
				t.Fatalf("reply %+v generation %d", reply, r.seq.Generation())
			}
			if n := len(r.logs[o].volatile); n != 0 {
				t.Fatalf("origin left %d unsynced frames", n)
			}
			evidence, err := Survey(r.logs[o].durable)
			if err != nil || !evidence[rid].Committed() || len(evidence[rid].Redo) != 2 {
				t.Fatalf("survey of O's durable log: %+v %v", evidence[rid], err)
			}
		})
	}
}

func TestOneReservationEnclosesTheTransaction(t *testing.T) {
	for _, first := range []string{"txn", "ordinary"} {
		t.Run(first, func(t *testing.T) {
			r := newRig(t, BugNone)
			r.setup(r.lw)
			var done []string
			ordinary := func() {
				op := r.op()
				r.org[r.lc].Own(op)
				// Kind 40 stands in for a kind 3 grant here: any single slot of
				// another operation must stay outside the reservation.
				r.seq.SubmitOrdinary(Ordinary{Origin: r.lc, Volume: r.v[0], Operation: op, Build: func(h record.TxnSlot) (any, error) {
					s := fsapi.SessionID{Principal: r.session.Principal, Anchor: r.v[0], Nonce: id(0x5f)}
					return record.TxnSession{Header: h, Principal: s.Principal, Anchor: s.Anchor, Nonce: s.Nonce, State: record.TxnSessionOpen}, nil
				}, Done: func(committed bool, _ record.SelectedRef) {
					if committed {
						done = append(done, "u")
					}
				}})
			}
			if first == "ordinary" {
				ordinary()
			}
			r.execute(r.lw, 1, "b")
			if first == "txn" {
				ordinary()
			}
			r.run()
			r.clean()
			kinds := r.kinds()[3:]
			at := slices.Index(kinds, record.TxnSessionKind)
			if want := map[string]int{"txn": len(committedKinds), "ordinary": 0}[first]; at != want || len(done) != 1 {
				t.Fatalf("ordinary slot at %d of %v, want %d (done %v)", at, kinds, want, done)
			}
			if err := r.seq.Verify(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestBarrierHoldsTheReservationOutsideATransaction(t *testing.T) {
	r := newRig(t, BugNone)
	r.setup(r.lw)
	var cut uint64
	r.seq.SubmitBarrier(Barrier{Operation: r.op(), Captured: func(_ *record.SelectedRef, generation uint64) { cut = generation + 100 }})
	rid := r.execute(r.lw, 1, "b")
	r.run()
	if cut != 100 || len(r.kinds()) != 3 {
		t.Fatalf("barrier cut %d, issued %v: the transaction must wait for the barrier", cut, r.kinds())
	}
	r.seq.CompleteBarrier(r.seq.Barriers()[0])
	r.run()
	r.clean()
	if reply := r.reply(rid); reply == nil || reply.State != Committed {
		t.Fatalf("reply %+v", reply)
	}
}

func TestCancelAbortsOnlyBeforeTheDecision(t *testing.T) {
	r := newRig(t, BugNone)
	r.setup(r.lw)
	// Stop after the first prepare is issued, cancel, then continue.
	r.hold = func(m Message) bool { return m.Kind == MsgGrant && m.Grant.Kind == record.TxnPreparedKind }
	rid := r.execute(r.lw, 1, "b")
	r.run()
	if !r.seq.Cancel(rid) {
		t.Fatal("cancel before the decision refused")
	}
	r.release()
	r.run()
	r.clean()
	reply := r.reply(rid)
	if reply == nil || reply.State != Aborted || reply.Outcome.Code != uint16(fsapi.AbortRequested) {
		t.Fatalf("reply %+v", reply)
	}
	if len(r.planner.published) != 0 || r.planner.discarded != 1 || len(r.planner.installed) != 0 {
		t.Fatalf("abort published %v discarded %d installed %v", r.planner.published, r.planner.discarded, r.planner.installed)
	}
	if err := r.seq.Verify(); err != nil {
		t.Fatal(err)
	}
	// A second transaction: cancel after its decision was issued is refused.
	r.hold = func(m Message) bool { return m.Kind == MsgGrant && m.Grant.Kind == record.TxnDecisionKind }
	second := r.execute(r.lw, 2, "c")
	r.run()
	if r.seq.Cancel(second) {
		t.Fatal("cancel after the COMMIT proposal must wait for the outcome")
	}
	r.release()
	r.run()
	r.clean()
	if reply := r.reply(second); reply == nil || reply.State != Committed {
		t.Fatalf("reply %+v", reply)
	}
}

func TestPreflightRejectionIsProtectedWithoutABind(t *testing.T) {
	r := newRig(t, BugNone)
	r.setup(r.lw)
	r.planner.code = fsapi.AccessDenied
	rid := r.execute(r.lw, 1, "b")
	r.run()
	r.clean()
	if got, want := r.kinds()[3:], []uint16{record.TxnClaimKind, record.TxnResultKind}; !slices.Equal(got, want) {
		t.Fatalf("kinds %v, want %v", got, want)
	}
	reply := r.reply(rid)
	if reply == nil || reply.State != Rejected || reply.Outcome.Code != uint16(fsapi.AccessDenied) || len(r.planner.events) != 0 {
		t.Fatalf("reply %+v events %v", reply, r.planner.events)
	}
	if err := r.seq.Verify(); err != nil {
		t.Fatal(err)
	}
}

func TestRetryThroughAnotherOriginKeepsOneEffect(t *testing.T) {
	r := newRig(t, BugNone)
	r.setup(r.lw)
	r.hold = func(m Message) bool { return m.Kind == MsgGrant && m.Grant.Kind == record.TxnDecisionKind }
	rid := r.execute(r.lw, 1, "b")
	r.run()
	retry, _ := r.request(1, "b")
	retry.Origin = r.lc
	r.seq.Execute(retry)
	changed, _ := r.request(1, "other")
	changed.Origin = r.lc
	r.seq.Execute(changed)
	r.run()
	if len(r.replies) != 2 || r.replies[0].Reply.State != Pending || r.replies[1].Reply.State != Conflict || r.replies[1].Reply.Origin != r.lw {
		t.Fatalf("in-flight retry replies %+v", r.replies)
	}
	r.release()
	r.run()
	first := r.reply(rid)
	r.seq.Execute(retry)
	r.run()
	r.clean()
	again := r.replies[len(r.replies)-1]
	if again.To != r.lc || again.Reply.State != Committed || again.Reply.Origin != r.lw || again.Reply.Result != first.Result {
		t.Fatalf("retry reply %+v, original %+v", again.Reply, first)
	}
	if r.planner.plans != 1 || len(r.planner.published) != 1 {
		t.Fatalf("retry resolved paths again: plans %d published %v", r.planner.plans, r.planner.published)
	}
}

func TestViewBarrierNeedsEveryDomain(t *testing.T) {
	r := newRig(t, BugNone)
	r.setup(r.lw)
	r.autoAck = false
	rid := r.execute(r.lw, 1, "b")
	r.run()
	if slices.Contains(r.kinds(), record.TxnViewBarrierKind) || len(r.planner.published) != 0 {
		t.Fatalf("barrier issued without acknowledgements: %v", r.kinds())
	}
	if err := r.seq.AckDomain(rid, r.domains[0].ID, record.Hash{1}); err != nil {
		t.Fatal(err)
	}
	r.run()
	if slices.Contains(r.kinds(), record.TxnViewBarrierKind) {
		t.Fatal("barrier issued with one of two domains")
	}
	if err := r.seq.AckDomain(rid, id(0xdd), record.Hash{1}); err == nil {
		t.Fatal("unknown domain accepted")
	}
	if err := r.seq.AckDomain(rid, r.domains[1].ID, record.Hash{2}); err != nil {
		t.Fatal(err)
	}
	r.run()
	r.clean()
	if reply := r.reply(rid); reply == nil || reply.State != Committed {
		t.Fatalf("reply %+v", reply)
	}
}

func TestOriginDeclineHasNoEffectAndThePhaseIsReissued(t *testing.T) {
	r := newRig(t, BugNone)
	r.setup(r.lw)
	r.org[r.lw].Decline = 1
	rid := r.execute(r.lw, 1, "b")
	r.run()
	r.clean()
	kinds := r.kinds()[3:]
	if kinds[0] != record.TxnClaimKind || kinds[1] != record.TxnClaimKind || len(kinds) != len(committedKinds)+1 {
		t.Fatalf("kinds %v, want the declined claim issued again", kinds)
	}
	if reply := r.reply(rid); reply == nil || reply.State != Committed {
		t.Fatalf("reply %+v", reply)
	}
	if err := r.seq.Verify(); err != nil {
		t.Fatal(err)
	}
}

func TestKnownMemoryLossGatesCompletion(t *testing.T) {
	r := newRig(t, BugNone)
	r.setup(r.lw)
	r.hold = func(m Message) bool { return m.Kind == MsgChoice && m.Grant.Kind == record.TxnDecisionKind }
	rid := r.execute(r.lw, 1, "b")
	r.run()
	r.mem[r.la].Lose()
	r.release()
	r.run()
	if len(r.failed) != 1 || !errors.Is(r.failed[0], ErrLost) {
		t.Fatalf("failed %v, want the lost memory to refuse the choice", r.failed)
	}
	if r.reply(rid) != nil || len(r.planner.published) != 0 {
		t.Fatal("completion after a known memory loss")
	}
	// O's COMMIT of the decision is durable while its selection is unknown:
	// the survey reports the transaction unresolved, never aborted.
	evidence, err := Survey(r.logs[r.lw].durable)
	if err != nil || evidence[rid].Committed() || evidence[rid].Stage != record.TxnPreparedKind || !evidence[rid].Chosen[record.TxnDecisionKind] {
		t.Fatalf("survey %+v %v", evidence[rid], err)
	}
}

func TestMessagesAreIdempotentAndBound(t *testing.T) {
	r := newRig(t, BugNone)
	r.setup(r.lw)
	var seen []Message
	r.hold = func(m Message) bool { seen = append(seen, m); return false }
	rid := r.execute(r.lw, 1, "b")
	r.run()
	r.clean()
	// Every delivered protocol message again: nothing changes, nothing fails.
	issued, published := len(r.kinds()), len(r.planner.published)
	for _, m := range seen {
		if m.Kind != MsgDomain && m.Kind != MsgReply {
			r.deliver(m)
		}
	}
	r.run()
	r.clean()
	if len(r.kinds()) != issued || len(r.planner.published) != published || r.reply(rid).State != Committed {
		t.Fatal("a duplicate message changed the outcome")
	}
	// A choice acceptance for a grant A never issued is refused.
	forged := seen[len(seen)-1]
	for _, m := range seen {
		if m.Kind == MsgChoiceAccept {
			forged = m
		}
	}
	forged.Grant.Sequence += 1000
	if err := r.seq.Handle(forged); err == nil {
		t.Fatal("acceptance for an unknown grant accepted")
	}
}

func TestUnknownSessionIsRefusedBeforeAnyClaim(t *testing.T) {
	r := newRig(t, BugNone)
	rid := r.execute(r.lw, 1, "b")
	r.run()
	if reply := r.reply(rid); reply == nil || reply.State != Unknown || len(r.kinds()) != 0 {
		t.Fatalf("reply %+v kinds %v", reply, r.kinds())
	}
}
