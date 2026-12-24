package origin

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
)

var ctx = context.Background()

// staged submits op and delivers A's grant, returning the grant ref and the
// origin's own fragment ref.
func (w *world) staged(op byte, serial uint64) (record.NormalRef, record.NormalRef) {
	w.t.Helper()
	if _, err := w.o.Submit(ctx, w.request(op)); err != nil {
		w.t.Fatal(err)
	}
	frame, grant := w.grant(op, serial, nil)
	if err := w.o.HandleGrant(ctx, frame); err != nil {
		w.t.Fatal(err)
	}
	r, fragment := w.source.last(w.t)
	if _, ok := r.Payload.(record.OriginFragment); !ok {
		w.t.Fatalf("staged frame %T, want OriginFragment", r.Payload)
	}
	return grant, fragment
}

// complete drives one op through every phase to REPLIED.
func (w *world) complete(op byte, serial uint64) Status {
	w.t.Helper()
	grant, _ := w.staged(op, serial)
	prepared, _ := w.accept(op, serial, grant, 1, grant, 0)
	if err := w.o.HandleAcceptance(ctx, prepared); err != nil {
		w.t.Fatal(err)
	}
	_, choice := w.source.last(w.t)
	accepted, acceptedRef := w.accept(op, serial, grant, 2, choice, choice.Sequence)
	if err := w.o.HandleAcceptance(ctx, accepted); err != nil {
		w.t.Fatal(err)
	}
	sel, selRef := w.selection(op, serial, grant, choice, acceptedRef, 1)
	if err := w.o.HandleSelection(ctx, sel); err != nil {
		w.t.Fatal(err)
	}
	_, result := w.source.last(w.t)
	selected := record.SelectedRef{Slot: w.slot(serial), Certificate: selRef}
	pub := w.published(grant, result, selected)
	if err := w.o.HandlePublished(ctx, pub); err != nil {
		w.t.Fatal(err)
	}
	if st, _ := w.o.Status(uid(op)); st.State == Replied {
		w.t.Fatal("replied before RESULT_ACCEPT evidence")
	}
	resultAccept, _ := w.accept(op, serial, grant, 3, result, result.Sequence)
	if err := w.o.HandleAcceptance(ctx, resultAccept); err != nil {
		w.t.Fatal(err)
	}
	st, err := w.o.Wait(ctx, uid(op))
	if err != nil {
		w.t.Fatal(err)
	}
	w.previous = &selected
	return st
}

func TestHappyPathCommitsOnlyAfterPreparedAndRepliesAfterPublished(t *testing.T) {
	w := newWorld(t)
	st := w.complete(0xad, 1)
	if st.State != Replied || st.Result == nil || st.Result.AcceptedBytes != 3 || st.NoEffect {
		t.Fatalf("status %+v", st)
	}
	kinds := w.source.kinds(t)
	if len(kinds) != 3 {
		t.Fatalf("durable frames %d, want fragment, COMMIT, result", len(kinds))
	}
	if _, ok := kinds[0].(record.OriginFragment); !ok {
		t.Fatalf("frame 1 %T", kinds[0])
	}
	if c, ok := kinds[1].(record.OriginChoice); !ok || c.Choice != 1 || c.Prepared == nil {
		t.Fatalf("frame 2 %+v", kinds[1])
	}
	if r, ok := kinds[2].(record.NormalResult); !ok || r.Value.AcceptedBytes != 3 {
		t.Fatalf("frame 3 %+v", kinds[2])
	}
	// REQUEST to A, then fragment DATA + DURABLE, COMMIT DATA + DURABLE and
	// result DATA + DURABLE to M=A.
	var data, durable int
	for _, s := range w.peer.sent {
		if s.to != w.authority.Sequencer {
			t.Fatalf("sent to %v, want M=A", s.to)
		}
		if s.frame != nil {
			data++
		} else if d, ok := s.control.Payload.(record.Durable); ok {
			durable++
			if d.Stream != w.origin || d.Last.Sequence != d.Through {
				t.Fatalf("durable %+v", d)
			}
		}
	}
	if data != 3 || durable != 3 {
		t.Fatalf("data=%d durable=%d", data, durable)
	}
}

func TestLostPreparedAcceptNeverCommitsOrTimesOut(t *testing.T) {
	w := newWorld(t)
	grant, _ := w.staged(0xad, 1)
	wait, cancel := context.WithTimeout(ctx, 20*time.Millisecond)
	defer cancel()
	if _, err := w.o.Wait(wait, uid(0xad)); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("wait err %v", err)
	}
	if st, _ := w.o.Status(uid(0xad)); st.State != Staged {
		t.Fatalf("state after lost PREPARED_ACCEPT %v, want Staged", st.State)
	}
	if n := len(w.source.kinds(t)); n != 1 {
		t.Fatalf("durable frames %d: a timeout chose COMMIT or DECLINE", n)
	}
	// A selection without the origin's COMMIT is refused.
	_, fakeChoice := w.accept(0xad, 1, grant, 1, grant, 0)
	sel, _ := w.selection(0xad, 1, grant, record.NormalRef{Stream: w.origin, Sequence: 2, Creator: w.launch, Kind: record.NormalChoiceKind}, fakeChoice, 1)
	if err := w.o.HandleSelection(ctx, sel); !errors.Is(err, ErrRefused) {
		t.Fatalf("selection before COMMIT err %v", err)
	}
	// The redelivered acceptance then permits COMMIT.
	prepared, preparedRef := w.accept(0xad, 1, grant, 1, grant, 0)
	if err := w.o.HandleAcceptance(ctx, prepared); err != nil {
		t.Fatal(err)
	}
	r, _ := w.source.last(t)
	if c, ok := r.Payload.(record.OriginChoice); !ok || c.Choice != 1 || *c.Prepared != preparedRef {
		t.Fatalf("COMMIT %+v", r.Payload)
	}
}

func TestPreparedAcceptMustMatchOwnGrant(t *testing.T) {
	w := newWorld(t)
	grant, _ := w.staged(0xad, 1)
	for name, frame := range map[string][]byte{
		"other grant": func() []byte {
			other := grant
			other.SHA256[0] ^= 1
			b, _ := w.accept(0xad, 1, other, 1, other, 0)
			return b
		}(),
		"other slot": func() []byte { b, _ := w.accept(0xad, 2, grant, 1, grant, 0); return b }(),
	} {
		if err := w.o.HandleAcceptance(ctx, frame); err == nil {
			t.Fatalf("%s accepted", name)
		}
	}
	if n := len(w.source.kinds(t)); n != 1 {
		t.Fatalf("mismatched acceptance caused %d frames", n)
	}
}

func TestSyncErrorOnCommitIsUncertainAndBlocksWithoutRetry(t *testing.T) {
	w := newWorld(t)
	grant, _ := w.staged(0xad, 1)
	w.source.fail = func(r record.NormalRecord) bool { _, ok := r.Payload.(record.OriginChoice); return ok }
	prepared, _ := w.accept(0xad, 1, grant, 1, grant, 0)
	if err := w.o.HandleAcceptance(ctx, prepared); !errors.Is(err, ErrUncertain) {
		t.Fatalf("commit sync error %v, want ErrUncertain", err)
	}
	calls := w.source.calls
	if st, _ := w.o.Status(uid(0xad)); st.State != Uncertain {
		t.Fatalf("state %v, want Uncertain", st.State)
	}
	// No retry of the uncertain COMMIT, and no DECLINE that could contradict it.
	if err := w.o.HandleAcceptance(ctx, prepared); !errors.Is(err, ErrBlocked) {
		t.Fatalf("redelivered PREPARED err %v", err)
	}
	if _, err := w.o.Cancel(ctx, uid(0xad)); !errors.Is(err, ErrUncertain) {
		t.Fatalf("cancel of uncertain COMMIT err %v", err)
	}
	if _, err := w.o.Submit(ctx, w.request(0xae)); !errors.Is(err, ErrBlocked) {
		t.Fatalf("new submission while blocked err %v", err)
	}
	if st, err := w.o.Submit(ctx, w.request(0xad)); err != nil || st.State != Uncertain {
		t.Fatalf("same-claim retry %+v %v, want Uncertain status", st, err)
	}
	if w.source.calls != calls {
		t.Fatalf("source appended %d more times after uncertain sync", w.source.calls-calls)
	}
}

func TestSyncErrorOnFragmentIsUncertain(t *testing.T) {
	w := newWorld(t)
	w.source.fail = func(record.NormalRecord) bool { return true }
	if _, err := w.o.Submit(ctx, w.request(0xad)); err != nil {
		t.Fatal(err)
	}
	frame, _ := w.grant(0xad, 1, nil)
	if err := w.o.HandleGrant(ctx, frame); !errors.Is(err, ErrUncertain) {
		t.Fatalf("fragment sync error %v", err)
	}
	for _, s := range w.peer.sent {
		if s.control != nil {
			if _, ok := s.control.Payload.(record.Durable); ok {
				t.Fatal("DURABLE asserted after a failed sync")
			}
		}
	}
	if st, _ := w.o.Status(uid(0xad)); st.State != Uncertain {
		t.Fatalf("state %v", st.State)
	}
}

func TestDelayedGrantAfterCancelIsDeclinedNeverCommitted(t *testing.T) {
	w := newWorld(t)
	if _, err := w.o.Submit(ctx, w.request(0xad)); err != nil {
		t.Fatal(err)
	}
	if st, err := w.o.Cancel(ctx, uid(0xad)); err != nil || st.State != Cancelled {
		t.Fatalf("cancel %+v %v", st, err)
	}
	last := w.peer.sent[len(w.peer.sent)-1]
	if c, ok := last.control.Payload.(record.Cancel); !ok || c.Operation != uid(0xad) {
		t.Fatalf("cancel not sent to A: %+v", last)
	}
	frame, grant := w.grant(0xad, 1, nil)
	if err := w.o.HandleGrant(ctx, frame); err != nil {
		t.Fatal(err)
	}
	r, decline := w.source.last(t)
	if c, ok := r.Payload.(record.OriginChoice); !ok || c.Choice != 2 || c.Prepared != nil {
		t.Fatalf("delayed grant produced %+v, want DECLINE", r.Payload)
	}
	// A late PREPARED_ACCEPT cannot turn the durable DECLINE into COMMIT.
	prepared, _ := w.accept(0xad, 1, grant, 1, grant, 0)
	if err := w.o.HandleAcceptance(ctx, prepared); err != nil {
		t.Fatal(err)
	}
	if _, ref := w.source.last(t); ref != decline {
		t.Fatal("frame appended after DECLINE")
	}
	// A COMMIT selection against the DECLINE is refused; NO_EFFECT completes.
	accepted, acceptedRef := w.accept(0xad, 1, grant, 2, decline, decline.Sequence)
	if err := w.o.HandleAcceptance(ctx, accepted); err != nil {
		t.Fatal(err)
	}
	bad, _ := w.selection(0xad, 1, grant, decline, acceptedRef, 1)
	if err := w.o.HandleSelection(ctx, bad); !errors.Is(err, ErrRefused) {
		t.Fatalf("COMMIT selection of DECLINE err %v", err)
	}
	sel, selRef := w.selection(0xad, 1, grant, decline, acceptedRef, 2)
	if err := w.o.HandleSelection(ctx, sel); err != nil {
		t.Fatal(err)
	}
	r, result := w.source.last(t)
	if v := r.Payload.(record.NormalResult).Value; v.Code != 1 {
		t.Fatalf("NO_EFFECT result %+v", v)
	}
	resultAccept, _ := w.accept(0xad, 1, grant, 3, result, result.Sequence)
	if err := w.o.HandleAcceptance(ctx, resultAccept); err != nil {
		t.Fatal(err)
	}
	if err := w.o.HandlePublished(ctx, w.published(grant, result, record.SelectedRef{Slot: w.slot(1), Certificate: selRef})); err != nil {
		t.Fatal(err)
	}
	st, _ := w.o.Status(uid(0xad))
	if st.State != Replied || !st.NoEffect || st.Result.Code != 1 {
		t.Fatalf("status %+v", st)
	}
}

func TestCancelAfterStageDeclinesAndSecondGrantIsRefused(t *testing.T) {
	w := newWorld(t)
	w.staged(0xad, 1)
	if st, err := w.o.Cancel(ctx, uid(0xad)); err != nil || st.State != Declined {
		t.Fatalf("cancel %+v %v", st, err)
	}
	other, _ := w.grant(0xad, 1, func(g *record.NormalGrant) { g.Baseline[0] ^= 1 })
	if err := w.o.HandleGrant(ctx, other); !errors.Is(err, ErrRefused) {
		t.Fatalf("second grant err %v", err)
	}
	if n := len(w.source.kinds(t)); n != 2 {
		t.Fatalf("frames %d, want fragment + DECLINE", n)
	}
}

func TestCancelAfterCommitChangesNothing(t *testing.T) {
	w := newWorld(t)
	grant, _ := w.staged(0xad, 1)
	prepared, _ := w.accept(0xad, 1, grant, 1, grant, 0)
	if err := w.o.HandleAcceptance(ctx, prepared); err != nil {
		t.Fatal(err)
	}
	if st, err := w.o.Cancel(ctx, uid(0xad)); !errors.Is(err, ErrCommitted) || st.State != Committed {
		t.Fatalf("cancel after COMMIT %+v %v", st, err)
	}
	if n := len(w.source.kinds(t)); n != 2 {
		t.Fatalf("frames %d", n)
	}
}

func TestSameClaimRetryReturnsOriginalResult(t *testing.T) {
	w := newWorld(t)
	first := w.complete(0xad, 1)
	sentBefore, calls := w.peer.count(), w.source.calls
	again, err := w.o.Submit(ctx, w.request(0xad))
	if err != nil || again.State != Replied || !reflect.DeepEqual(again.Result, first.Result) || *again.Grant != *first.Grant {
		t.Fatalf("retry %+v %v, want %+v", again, err, first)
	}
	if w.peer.count() != sentBefore || w.source.calls != calls {
		t.Fatal("same-claim retry sent or appended again")
	}
	changed := w.request(0xad)
	changed.Credentials.UID = 0
	if _, err := w.o.Submit(ctx, changed); !errors.Is(err, ErrIDConflict) {
		t.Fatalf("changed claim err %v", err)
	}
}

func TestSameClaimRetryBeforeGrantDoesNotResubmit(t *testing.T) {
	w := newWorld(t)
	if _, err := w.o.Submit(ctx, w.request(0xad)); err != nil {
		t.Fatal(err)
	}
	n := w.peer.count()
	if st, err := w.o.Submit(ctx, w.request(0xad)); err != nil || st.State != Submitted {
		t.Fatalf("retry %+v %v", st, err)
	}
	if w.peer.count() != n {
		t.Fatal("retry sent a second REQUEST")
	}
}

func TestGrantCheckedAgainstOwnRequestPayloadAndAuthority(t *testing.T) {
	cases := map[string]func(*record.NormalGrant){
		"credentials": func(g *record.NormalGrant) {
			g.Credentials.UID = 0
			for i := range g.Mutation.Authorizations {
				g.Mutation.Authorizations[i].Credentials.UID = 0
			}
		},
		"document": func(g *record.NormalGrant) { g.Document = grantDocument(0xee) },
		"payload": func(g *record.NormalGrant) {
			g.Mutation.Intent.Arguments = record.Write{Object: object(), Offset: 2, Data: []byte{9}}
			internal := *g.Document.Internal
			internal.Intent = g.Mutation.Intent
			g.Document.Internal = &internal
		},
		"journal": func(g *record.NormalGrant) { g.Origin.Journal = uid(0xbb) },
		"launch":  func(g *record.NormalGrant) { g.OriginLaunch.Incarnation = uid(0xbb) },
		"authority": func(g *record.NormalGrant) {
			g.Authority.RegistryRevision = 2
			h, _ := record.NormalAuthorityHash(g.Authority)
			g.Slot.Authority = h
		},
	}
	for name, edit := range cases {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			if _, err := w.o.Submit(ctx, w.request(0xad)); err != nil {
				t.Fatal(err)
			}
			frame, _ := w.grant(0xad, 1, edit)
			if err := w.o.HandleGrant(ctx, frame); !errors.Is(err, ErrRefused) {
				t.Fatalf("err %v, want ErrRefused", err)
			}
			if w.source.calls != 0 {
				t.Fatal("refused grant was staged")
			}
			if st, _ := w.o.Status(uid(0xad)); st.State != Submitted {
				t.Fatalf("state %v", st.State)
			}
		})
	}
	t.Run("unknown operation", func(t *testing.T) {
		w := newWorld(t)
		frame, _ := w.grant(0xad, 1, nil)
		if err := w.o.HandleGrant(ctx, frame); !errors.Is(err, ErrRefused) {
			t.Fatalf("err %v", err)
		}
	})
}

func TestDuplicateGrantIsIdempotent(t *testing.T) {
	w := newWorld(t)
	if _, err := w.o.Submit(ctx, w.request(0xad)); err != nil {
		t.Fatal(err)
	}
	frame, _ := w.grant(0xad, 1, nil)
	for range 2 {
		if err := w.o.HandleGrant(ctx, frame); err != nil {
			t.Fatal(err)
		}
	}
	if w.source.calls != 1 {
		t.Fatalf("appends %d", w.source.calls)
	}
}

func TestPublishedNeedsMatchingResultAndCurrentAuthority(t *testing.T) {
	w := newWorld(t)
	grant, _ := w.staged(0xad, 1)
	prepared, _ := w.accept(0xad, 1, grant, 1, grant, 0)
	if err := w.o.HandleAcceptance(ctx, prepared); err != nil {
		t.Fatal(err)
	}
	_, choice := w.source.last(t)
	accepted, acceptedRef := w.accept(0xad, 1, grant, 2, choice, choice.Sequence)
	if err := w.o.HandleAcceptance(ctx, accepted); err != nil {
		t.Fatal(err)
	}
	sel, selRef := w.selection(0xad, 1, grant, choice, acceptedRef, 1)
	if err := w.o.HandleSelection(ctx, sel); err != nil {
		t.Fatal(err)
	}
	_, result := w.source.last(t)
	resultAccept, _ := w.accept(0xad, 1, grant, 3, result, result.Sequence)
	if err := w.o.HandleAcceptance(ctx, resultAccept); err != nil {
		t.Fatal(err)
	}
	selected := record.SelectedRef{Slot: w.slot(1), Certificate: selRef}
	wrong := w.published(grant, choice, selected)
	if err := w.o.HandlePublished(ctx, wrong); !errors.Is(err, ErrRefused) {
		t.Fatalf("mismatched PUBLISHED err %v", err)
	}
	forged := w.published(grant, result, selected)
	forged.Header.Sender = w.authority.OwnerPartner
	if err := w.o.HandlePublished(ctx, forged); !errors.Is(err, ErrRefused) {
		t.Fatalf("non-sequencer PUBLISHED err %v", err)
	}
	w.o.Revoke(errors.New("authority revoked"))
	if err := w.o.HandlePublished(ctx, w.published(grant, result, selected)); !errors.Is(err, ErrBlocked) {
		t.Fatalf("PUBLISHED after revocation err %v", err)
	}
	if st, _ := w.o.Status(uid(0xad)); st.State != Resulted {
		t.Fatalf("state %v, want Resulted (no reply)", st.State)
	}
}

// An outcome exists from Replied on and never before: a client is told of a
// mutation only by it.
func TestOutcomeOnlyWhenReplied(t *testing.T) {
	w := newWorld(t)
	none := func(when string, op byte) {
		t.Helper()
		if out, ok := w.o.Outcome(uid(op)); ok {
			t.Fatalf("%s: outcome %+v", when, out)
		}
	}
	none("unknown", 9)
	grant, _ := w.staged(1, 1)
	none("granted", 1)
	prepared, _ := w.accept(1, 1, grant, 1, grant, 0)
	if err := w.o.HandleAcceptance(ctx, prepared); err != nil {
		t.Fatal(err)
	}
	none("chosen and durable", 1)

	w = newWorld(t)
	st := w.complete(1, 1)
	out, ok := w.o.Outcome(uid(1))
	if !ok || out.NoEffect || out.Cut.Slot != w.slot(1) || len(out.After) != 1 || out.After[0].Object != object() {
		t.Fatalf("outcome %+v, %v of %+v", out, ok, st)
	}
}
