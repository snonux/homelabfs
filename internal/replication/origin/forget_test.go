package origin

import (
	"errors"
	"fmt"
	"reflect"
	"runtime"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// Task 9d5, slice 6c7: what an origin forgets, what it keeps, and what becomes of a message
// that comes too late.

// talk is every message by which A answered one operation.
type talk struct {
	grant, prepared, chosen, selected, resulted []byte
	published                                   record.NormalControl
	ref, choice, accepted, result               record.NormalRef
	cut                                         record.SelectedRef
}

// talked drives op through slot serial to Replied.
func (w *world) talked(op byte, serial uint64) (m talk) {
	w.t.Helper()
	must := func(err error) {
		w.t.Helper()
		if err != nil {
			w.t.Fatal(err)
		}
	}
	_, err := w.o.Submit(ctx, w.request(op))
	must(err)
	m.grant, m.ref = w.grant(op, serial, nil)
	must(w.o.HandleGrant(ctx, m.grant))
	m.prepared, _ = w.accept(op, serial, m.ref, 1, m.ref, 0)
	must(w.o.HandleAcceptance(ctx, m.prepared))
	_, m.choice = w.source.last(w.t)
	m.chosen, m.accepted = w.accept(op, serial, m.ref, 2, m.choice, m.choice.Sequence)
	must(w.o.HandleAcceptance(ctx, m.chosen))
	m.cut.Slot = w.slot(serial)
	m.selected, m.cut.Certificate = w.selection(op, serial, m.ref, m.choice, m.accepted, 1)
	must(w.o.HandleSelection(ctx, m.selected))
	_, m.result = w.source.last(w.t)
	m.published = w.published(m.ref, m.result, m.cut)
	must(w.o.HandlePublished(ctx, m.published))
	m.resulted, _ = w.accept(op, serial, m.ref, 3, m.result, m.result.Sequence)
	must(w.o.HandleAcceptance(ctx, m.resulted))
	if st, _ := w.o.Status(uid(op)); st.State != Replied {
		w.t.Fatalf("op %d: %+v", op, st)
	}
	w.previous = &m.cut
	return m
}

// comes delivers every message of m to the origin and returns what it said to each.
func (w *world) comes(m talk) map[string]error {
	return map[string]error{
		"grant":            w.o.HandleGrant(ctx, m.grant),
		"PREPARED_ACCEPT":  w.o.HandleAcceptance(ctx, m.prepared),
		"COMMIT_ACCEPT":    w.o.HandleAcceptance(ctx, m.chosen),
		"selection":        w.o.HandleSelection(ctx, m.selected),
		"RESULT_ACCEPT":    w.o.HandleAcceptance(ctx, m.resulted),
		"PUBLISHED":        w.o.HandlePublished(ctx, m.published),
		"grant once more":  w.o.HandleGrant(ctx, m.grant),
		"another PREPARED": w.o.HandleAcceptance(ctx, m.prepared),
	}
}

// TestOriginForgetsReplied: an answered operation goes whole, and so does a denied one. The
// newest cut stays for Return. The heap does not grow with the number of operations.
func TestOriginForgetsReplied(t *testing.T) {
	w := newWorld(t)
	first := w.talked(1, 1)
	second := w.talked(2, 2)
	if _, err := w.o.Submit(ctx, w.request(3)); err != nil {
		t.Fatal(err)
	}
	w.deny(3, replyDenied, uid(0xc0))
	if len(w.o.ops) != 3 || len(w.o.grants) != 2 {
		t.Fatal("something was forgotten before anybody said so")
	}
	for range 2 { // the second time there is nothing to forget, and the cut stays
		w.o.ForgetAnswered()
		if len(w.o.ops) != 0 || len(w.o.grants) != 0 {
			t.Fatalf("%d operations and %d grants stay", len(w.o.ops), len(w.o.grants))
		}
		if cut := w.cut(); cut == nil || *cut != second.cut {
			t.Fatalf("the newest cut is %+v", cut)
		}
	}
	_, known := w.o.Status(uid(2))
	_, done := w.o.Outcome(uid(2))
	if _, err := w.o.Wait(ctx, uid(2)); known || done || !errors.Is(err, ErrUnknown) {
		t.Fatalf("a forgotten operation: %v, %v, %v", known, done, err)
	}
	w.o.Away(uid(0xc0))
	if err := w.o.Return(nextSession, &second.cut); err != nil {
		t.Fatalf("with an M that has the newest cut: %v", err)
	}
	w.o.Away(nextSession)
	if err := w.o.Return(uid(0xc2), &first.cut); !errors.Is(err, ErrBlocked) || errors.Is(err, ErrAway) {
		t.Fatalf("an M that lost a forgotten slot: %v", err)
	}
}

// TestOriginMemoryIsFlat measures the heap over a long run, with ForgetAnswered and without.
// The numbers are in docs/design/Core-client-release.md, "O's memory".
func TestOriginMemoryIsFlat(t *testing.T) {
	heap := func() int64 {
		runtime.GC()
		runtime.GC()
		var m runtime.MemStats
		runtime.ReadMemStats(&m)
		return int64(m.HeapAlloc)
	}
	// run finishes n operations under the IDs 1 to 200 and drops what the test itself records.
	run := func(w *world, from, n uint64, forget bool) {
		for serial := from; serial < from+n; serial++ {
			w.talked(byte(1+serial%200), serial)
			if forget {
				w.o.ForgetAnswered()
			}
			w.source.frames, w.peer.sent = nil, nil
		}
	}
	keeps := newWorld(t)
	before := heap()
	run(keeps, 1, 200, false)
	each := (heap() - before) / 200
	if len(keeps.o.ops) != 200 || each < 1000 {
		t.Fatalf("%d operations of %d bytes: this measures nothing", len(keeps.o.ops), each)
	}
	const long = 1000
	w := newWorld(t)
	run(w, 1, 200, true)
	for part := range uint64(2) {
		before = heap()
		run(w, 201+part*long, long, true)
		grown := heap() - before
		t.Logf("%d bytes for each operation that stays; with ForgetAnswered the heap grew by %d bytes over %d operations", each, grown, long)
		if len(w.o.ops) != 0 || len(w.o.grants) != 0 || grown > 20*each {
			t.Fatalf("%d operations and %d grants stay, %d bytes more", len(w.o.ops), len(w.o.grants), grown)
		}
	}
	runtime.KeepAlive(keeps)
}

// inDoubtAt leaves op in the named state at slot serial. Every one of them is in doubt, apart
// from "withdrawn", whose grant may still come.
func (w *world) inDoubtAt(state string, op byte, serial uint64) {
	w.t.Helper()
	must := func(err error) {
		w.t.Helper()
		if err != nil {
			w.t.Fatal(err)
		}
	}
	cancel := func() { _, err := w.o.Cancel(ctx, uid(op)); must(err) }
	switch state {
	case "submitted", "cancelled", "withdrawn":
		_, err := w.o.Submit(ctx, w.request(op))
		must(err)
		if state != "submitted" {
			cancel()
		}
		if state == "withdrawn" {
			must(w.cancelReply(op, cancelUnknown, uid(0xc0)))
		}
		return
	case "uncertain":
		_, err := w.o.Submit(ctx, w.request(op))
		must(err)
		w.source.fail = func(record.NormalRecord) bool { return true }
		frame, _ := w.grant(op, serial, nil)
		if err := w.o.HandleGrant(ctx, frame); !errors.Is(err, ErrUncertain) {
			w.t.Fatal(err)
		}
		return
	}
	grant, _ := w.staged(op, serial)
	if state == "staged" {
		return
	}
	if state == "declined" {
		cancel()
		return
	}
	prepared, _ := w.accept(op, serial, grant, 1, grant, 0)
	must(w.o.HandleAcceptance(ctx, prepared))
	if state == "committed" {
		return
	}
	_, choice := w.source.last(w.t)
	_, accepted := w.accept(op, serial, grant, 2, choice, choice.Sequence)
	sel, _ := w.selection(op, serial, grant, choice, accepted, 1)
	must(w.o.HandleSelection(ctx, sel))
}

var doubts = []string{"submitted", "cancelled", "withdrawn", "staged", "declined", "committed", "resulted"}

// TestOriginLateMessageAfterForget: whatever A sends again about a forgotten slot is dropped
// without an error, which would end the session. It writes and sends nothing and leaves the
// operation that is open now as it was, in every state, also one with the same ID.
func TestOriginLateMessageAfterForget(t *testing.T) {
	for _, state := range append(doubts, "none") {
		t.Run(state, func(t *testing.T) {
			w := resumeWorld(t)
			old := []talk{w.talked(1, 1), w.talked(2, 2)}
			w.o.ForgetAnswered()
			var op *operation
			var was operation
			if state != "none" {
				w.inDoubtAt(state, 1, 3) // the ID of the first one
				op = w.o.ops[uid(1)]
				was = *op
			}
			frames, sent := len(w.source.kinds(t)), w.peer.count()
			for i, m := range old {
				for what, err := range w.comes(m) {
					if err != nil {
						t.Errorf("%s of slot %d: %v", what, i+1, err)
					}
				}
			}
			if op != nil && (w.o.ops[uid(1)] != op || !reflect.DeepEqual(*op, was)) {
				t.Errorf("the open operation changed:\n%+v\n%+v", was, *op)
			}
			if len(w.source.kinds(t)) != frames || w.peer.count() != sent || w.o.Blocked() != nil {
				t.Errorf("a late message had an effect: %d frames, %d messages, %v", len(w.source.kinds(t))-frames, w.peer.count()-sent, w.o.Blocked())
			}
		})
	}
}

// TestOriginStillRefusesAfterForget: only what is late is dropped. What contradicts, comes from
// elsewhere or is new is refused as ever.
func TestOriginStillRefusesAfterForget(t *testing.T) {
	w := newWorld(t)
	first, second := w.talked(1, 1), w.talked(2, 2)
	other := func(serial uint64) record.OrderedSlot {
		s := w.slot(serial)
		s.Authority[0] ^= 1
		return s
	}
	foreign := func(serial uint64) record.OrderedSlot {
		s := w.slot(serial)
		s.Sequencer.Incarnation = uid(0x5f)
		return s
	}
	accept := func(slot record.OrderedSlot, grant record.NormalRef, origin record.OriginStream) error {
		f, _ := w.aFrame(uid(1), record.MemoryAcceptance{Grant: grant, Slot: slot, Origin: origin, Recipient: w.authority.Sequencer, Phase: 1, Target: grant, Dependencies: []record.NormalRef{grant}})
		return w.o.HandleAcceptance(ctx, f)
	}
	published := func(grant record.NormalRef, cut record.SelectedRef) error {
		return w.o.HandlePublished(ctx, w.published(grant, first.result, cut))
	}
	unknown := func() record.NormalRef { _, ref := w.grant(9, 1, nil); return ref }()
	if err := accept(w.slot(1), unknown, w.origin); !errors.Is(err, ErrRefused) {
		t.Fatalf("nothing was forgotten yet: %v", err)
	}
	w.o.ForgetAnswered()
	grant, _ := w.staged(3, 3)
	elsewhere := w.origin
	elsewhere.Origin = uid(0x88)
	w.previous = &first.cut
	before, moved := second.cut, second.cut
	before.Slot.Serial = 3
	moved.Certificate = first.cut.Certificate
	for what, err := range map[string]error{
		"an acceptance of a newer slot":         accept(w.slot(4), unknown, w.origin),
		"an acceptance for another origin":      accept(w.slot(1), first.ref, elsewhere),
		"the open grant under a forgotten slot": accept(w.slot(1), grant, w.origin),
		"a forgotten grant under the open slot": accept(w.slot(3), first.ref, w.origin),
		"another selection of the newest slot": func() error {
			f, _ := w.selection(2, 2, second.ref, second.choice, second.accepted, 1)
			return w.o.HandleSelection(ctx, f)
		}(),
		"PUBLISHED with another certificate": published(second.ref, moved),
		"PUBLISHED of a newer slot":          published(unknown, record.SelectedRef{Slot: w.slot(4), Certificate: first.cut.Certificate}),
		"PUBLISHED under another authority":  published(first.ref, record.SelectedRef{Slot: other(1), Certificate: first.cut.Certificate}),
		"PUBLISHED of another sequencer":     published(first.ref, record.SelectedRef{Slot: foreign(1), Certificate: first.cut.Certificate}),
		"a grant of a newer slot": func() error {
			f, _ := w.grant(9, 4, func(g *record.NormalGrant) { g.Predecessor = &before })
			return w.o.HandleGrant(ctx, f)
		}(),
		"a late grant for another launch": func() error {
			f, _ := w.grant(9, 1, func(g *record.NormalGrant) { g.OriginLaunch.Incarnation = uid(0x5f) })
			return w.o.HandleGrant(ctx, f)
		}(),
	} {
		if !errors.Is(err, ErrRefused) {
			t.Errorf("%s: %v", what, err)
		}
	}
	if st, _ := w.o.Status(uid(3)); st.State != Staged {
		t.Fatalf("the open operation: %+v", st)
	}
}

// TestOriginKeepsWhatIsInDoubt: an operation that is not over stays whole, also behind a newer
// one that is forgotten. Its own messages still count, and Resume and Drain still know it.
func TestOriginKeepsWhatIsInDoubt(t *testing.T) {
	for _, state := range doubts {
		t.Run(state, func(t *testing.T) {
			sends := func(forget bool) []string {
				w := resumeWorld(t)
				w.inDoubtAt(state, 1, 1)
				op := w.o.ops[uid(1)]
				_, ref := w.grant(9, 1, nil)
				ref.Kind = record.NormalSelectionKind
				w.previous = &record.SelectedRef{Slot: w.slot(1), Certificate: ref}
				w.talked(2, 2)
				if forget {
					w.o.ForgetAnswered()
					if w.o.ops[uid(1)] != op || len(w.o.ops) != 1 || op.grantFrame != nil && w.o.grants[op.grantRef] != op || len(w.o.grants) > 1 {
						t.Fatalf("%d operations and %d grants stay", len(w.o.ops), len(w.o.grants))
					}
				}
				return names(w.back()...)
			}
			if with, without := sends(true), sends(false); !slices.Equal(with, without) {
				t.Fatalf("Resume sends %v, without forgetting %v", with, without)
			}
		})
	}
	t.Run("uncertain", func(t *testing.T) {
		w := newWorld(t)
		w.talked(2, 1)
		w.inDoubtAt("uncertain", 1, 2)
		w.o.ForgetAnswered()
		if st, known := w.o.Status(uid(1)); !known || st.State != Uncertain || !errors.Is(w.o.Blocked(), ErrUncertain) {
			t.Fatalf("%v, %+v, %v", known, st, w.o.Blocked())
		}
	})
	t.Run("finished behind a newer one", func(t *testing.T) {
		w := resumeWorld(t)
		grant, selected := w.resulted()
		_, result := w.source.last(t)
		w.previous = &selected
		newer := w.talked(2, 2)
		w.o.ForgetAnswered()
		second, _ := w.grant(0xad, 1, nil) // its slot is not newer than the forgotten one
		if err := w.o.HandleGrant(ctx, second); !errors.Is(err, ErrRefused) {
			t.Fatalf("a second grant for an operation in doubt: %v", err)
		}
		accepted, _ := w.accept(0xad, 1, grant, 3, result, result.Sequence)
		if err := errors.Join(w.o.HandlePublished(ctx, w.published(grant, result, selected)), w.o.HandleAcceptance(ctx, accepted)); err != nil {
			t.Fatal(err)
		}
		if out, ok := w.o.Outcome(uid(0xad)); !ok || out.Cut != selected {
			t.Fatalf("%v, %+v", ok, out)
		}
		w.o.ForgetAnswered()
		if cut := w.cut(); len(w.o.ops) != 0 || cut == nil || *cut != newer.cut {
			t.Fatalf("%d operations, the newest cut is %+v", len(w.o.ops), cut)
		}
	})
	t.Run("the grant of a withdrawn one", func(t *testing.T) {
		w := resumeWorld(t)
		w.inDoubtAt("withdrawn", 1, 0)
		w.talked(2, 1)
		w.o.ForgetAnswered()
		frame, _ := w.grant(1, 2, nil)
		if err := w.o.HandleGrant(ctx, frame); err != nil {
			t.Fatal(err)
		}
		if r, _ := w.source.last(t); fmt.Sprintf("%T", r.Payload) != "record.OriginChoice" || r.Payload.(record.OriginChoice).Choice != choiceDecline {
			t.Fatalf("the last frame is %T", r.Payload)
		}
	})
}

// A barrier is forgotten once A attested or refused it. One that has no answer stays, since A
// may hold its cut, and one that is blocked stays until A ends it.
func TestForgetBarriers(t *testing.T) {
	w := newWorld(t)
	done, refused, open := uid(0xb1), uid(0xb2), uid(0xb3)
	_, ref := w.syncedBarrier(done)
	if n := w.o.ForgetBarriers(); n != 1 {
		t.Fatalf("%d barriers, want the one without an answer", n)
	}
	if err := w.o.HandleBarrierDone(ctx, done, &ref, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := w.o.SubmitBarrier(ctx, refused, FileSync); err != nil {
		t.Fatal(err)
	}
	if err := w.o.HandleBarrierDone(ctx, refused, nil, fsapi.Busy); err != nil {
		t.Fatal(err)
	}
	if _, err := w.o.SubmitBarrier(ctx, open, FileSync); err != nil {
		t.Fatal(err)
	}
	n := w.o.ForgetBarriers()
	if _, known := w.o.BarrierStatus(open); !known || n != 1 {
		t.Fatalf("%d barriers, the open one known: %t", n, known)
	}
	w.o.Away(w.o.cfg.Session)
	w.o.ForgetBarriers()
	if st, known := w.o.BarrierStatus(open); !known || st.State != BarrierBlocked {
		t.Fatalf("after the session: %+v, known %t", st, known)
	}
}
