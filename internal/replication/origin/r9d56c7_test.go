package origin

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// Independent review of task 9d5, slice 6c7. See REVIEW-9d5-6c7.md.

// r9Twin runs one seeded life of an origin: writes that finish, are denied, withdrawn or
// declined, sessions lost between any two messages, answers that come slots later, and every
// message that A ever sent again at any time. With forget it drops what is over at random
// moments, also between two messages of an open operation. The lines are what it sent, wrote
// and was in, and do not say whether it forgets.
type r9Twin struct {
	*world
	rng     *rand.Rand
	forget  bool
	lines   []string
	old     []func() error
	waiting []func() // the last two answers of slots that A has ended
}

func (w *r9Twin) say(format string, args ...any) {
	w.lines = append(w.lines, fmt.Sprintf(format, args...))
}

// between is what may happen between any two messages.
func (w *r9Twin) between(op byte) {
	w.t.Helper()
	forgets := w.rng.IntN(3) == 0
	if forgets && w.forget {
		w.o.ForgetAnswered()
	}
	for range w.rng.IntN(4) {
		if len(w.old) == 0 {
			break
		}
		n := w.rng.IntN(len(w.old))
		frames, sent := len(w.source.frames), w.peer.count()
		before, known := w.o.Status(uid(op))
		if err := w.old[n](); err != nil {
			w.t.Fatalf("forget %v: old message %d of %d again: %v", w.forget, n, len(w.old), err)
		}
		after, still := w.o.Status(uid(op))
		if len(w.source.frames) != frames || w.peer.count() != sent || known != still || before.State != after.State {
			w.t.Fatalf("forget %v: old message %d of %d had an effect: %+v, then %+v", w.forget, n, len(w.old), before, after)
		}
	}
	if w.rng.IntN(6) == 0 {
		again := names(w.back()...)
		slices.Sort(again) // two operations in doubt go in the order of a map
		w.say("back: %v", again)
	}
}

func (w *r9Twin) deliver(what string, message func() error) {
	w.t.Helper()
	if err := message(); err != nil {
		w.t.Fatalf("forget %v: %s: %v", w.forget, what, err)
	}
	w.old = append(w.old, message)
	w.say("%s: %d frames, %d sent", what, len(w.source.frames), w.peer.count())
}

// write runs one operation and reports whether it took slot serial.
func (w *r9Twin) write(op byte, serial uint64) bool {
	w.t.Helper()
	if _, err := w.o.Submit(ctx, w.request(op)); err != nil {
		w.t.Fatal(err)
	}
	if w.rng.IntN(6) == 0 {
		w.deny(op, replyDenied, w.o.cfg.Session)
		w.say("%d denied", op)
		w.between(op)
		return false
	}
	w.between(op)
	if st, _ := w.o.Status(uid(op)); st.State == Cancelled && w.rng.IntN(2) == 0 {
		if err := w.cancelReply(op, cancelUnknown, w.o.cfg.Session); err != nil {
			w.t.Fatal(err)
		}
		w.say("%d withdrawn", op)
		return false
	}
	grantFrame, grant := w.grant(op, serial, nil)
	w.deliver("grant", func() error { return w.o.HandleGrant(ctx, grantFrame) })
	w.between(op)
	prepared, _ := w.accept(op, serial, grant, 1, grant, 0)
	w.deliver("PREPARED_ACCEPT", func() error { return w.o.HandleAcceptance(ctx, prepared) })
	r, choice := w.source.last(w.t)
	outcome := r.Payload.(record.OriginChoice).Choice
	w.between(op)
	chosen, accepted := w.accept(op, serial, grant, 2, choice, choice.Sequence)
	w.deliver("CHOICE_ACCEPT", func() error { return w.o.HandleAcceptance(ctx, chosen) })
	w.between(op)
	selection, certificate := w.selection(op, serial, grant, choice, accepted, outcome)
	w.deliver("selection", func() error { return w.o.HandleSelection(ctx, selection) })
	_, result := w.source.last(w.t)
	cut := record.SelectedRef{Slot: w.slot(serial), Certificate: certificate}
	w.previous = &cut
	resulted, _ := w.accept(op, serial, grant, 3, result, result.Sequence)
	w.waiting = append(w.waiting, func() {
		w.deliver("PUBLISHED", func() error {
			p := w.published(grant, result, cut)
			p.Header.Session = w.o.cfg.Session // A builds it anew on each session
			return w.o.HandlePublished(ctx, p)
		})
		w.between(op)
		w.deliver("RESULT_ACCEPT", func() error { return w.o.HandleAcceptance(ctx, resulted) })
		// The question of the call, before anybody may forget: an operation in doubt that a
		// newer forgotten slot has overtaken still ends as what it was.
		if out, ok := w.o.Outcome(uid(op)); !ok || out.Cut != cut || out.NoEffect != (outcome == choiceDecline) {
			w.t.Fatalf("forget %v: slot %d is over, and the outcome is %v, %+v", w.forget, serial, ok, out)
		}
	})
	return true
}

func r9Life(t *testing.T, seed uint64, forget bool) (lines []string, overtaken int) {
	w := &r9Twin{world: resumeWorld(t), rng: rand.New(rand.NewPCG(seed, 67)), forget: forget}
	serial := uint64(1)
	for op := byte(1); op <= 24; op++ {
		if w.write(op, serial) {
			serial++
		}
		for len(w.waiting) > 0 && w.rng.IntN(3) > 0 {
			n := w.rng.IntN(len(w.waiting)) // also a newer slot before an older one
			if n > 0 {
				overtaken++
			}
			answer := w.waiting[n]
			w.waiting = slices.Delete(w.waiting, n, n+1)
			answer()
		}
		w.say("%d open, expects %d grants, newest %+v", w.o.open(), w.o.expected, w.cut())
	}
	for _, answer := range w.waiting {
		answer()
	}
	if forget {
		w.o.ForgetAnswered()
		for id, op := range w.o.ops {
			if !op.withdrawn || op.grantFrame != nil {
				t.Errorf("%v stays in state %v", id, op.state)
			}
		}
		if len(w.o.grants) != 0 {
			t.Errorf("%d grants stay", len(w.o.grants))
		}
	}
	return w.lines, overtaken
}

func TestR9d56c7Twins(t *testing.T) {
	const seeds = 40 // the review ran 300
	overtaken := 0
	for seed := range uint64(seeds) {
		keeps, _ := r9Life(t, seed, false)
		forgets, n := r9Life(t, seed, true)
		overtaken += n
		if !slices.Equal(keeps, forgets) {
			for i := range min(len(keeps), len(forgets)) {
				if keeps[i] != forgets[i] {
					t.Fatalf("seed %d, line %d: %q, and with forgetting %q", seed, i, keeps[i], forgets[i])
				}
			}
			t.Fatalf("seed %d: %d lines, and with forgetting %d", seed, len(keeps), len(forgets))
		}
	}
	if overtaken < seeds {
		t.Errorf("only %d slots were overtaken by a newer one", overtaken)
	}
}
