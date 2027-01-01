package origin

import (
	"errors"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// No frame, DURABLE, barrier or acceptance of D names a choice that waits, whatever else the origin does.
func TestReviewNothingNamesAWaitingChoice(t *testing.T) {
	w, through := coveredWorld(t)
	choice, _ := w.committed(1, 1)
	check := func(when string) {
		t.Helper()
		for _, s := range w.peer.sent {
			if s.control != nil {
				if d, ok := s.control.Payload.(record.Durable); ok && d.Through >= choice.Sequence {
					t.Fatalf("%s: a DURABLE through %d, the choice is %d", when, d.Through, choice.Sequence)
				}
				continue
			}
			if ref, err := record.NormalReference(s.frame); err != nil || ref == choice {
				t.Fatalf("%s: the choice went out (%v)", when, err)
			}
		}
	}
	grant, _ := w.grant(1, 1, nil)
	_ = w.o.HandleGrant(ctx, grant)
	check("the grant again")
	if _, err := w.o.Cancel(ctx, uid(1)); !errors.Is(err, ErrCommitted) {
		t.Fatal(err)
	}
	if n, err := w.o.Drain(ctx); n != 1 || err != nil {
		t.Fatal(n, err)
	}
	check("cancel and drain")
	if _, err := w.o.SubmitBarrier(ctx, uid(0xb1), FileSync); err != nil {
		t.Fatal(err)
	}
	check("a barrier asked for")
	w.o.Away(w.o.cfg.Session)
	if err := w.o.Return(nextSession, w.cut()); err != nil {
		t.Fatal(err)
	}
	if err := w.o.Resume(ctx); err != nil {
		t.Fatal(err)
	}
	if err := w.o.Resume(ctx); err != nil {
		t.Fatal(err)
	}
	check("another session")
	*through = choice.Sequence
	if sent := w.secondDisk(); !slices.Equal(sent, choiceSent) {
		t.Fatalf("then sent %v", sent)
	}
}

// A send that fails on the way takes the choice out of what waits. Only the next session sends it again.
func TestReviewAFailedLateSendIsSentOnTheNextSession(t *testing.T) {
	w, through := coveredWorld(t)
	choice, _ := w.committed(1, 1)
	*through = choice.Sequence
	w.peer.fail = errors.New("gone")
	if err := w.o.SecondDisk(ctx); err == nil {
		t.Fatal("no error")
	}
	w.peer.fail = nil
	if sent := w.secondDisk(); len(sent) != 0 {
		t.Fatalf("sent %v on the old session", sent)
	}
	w.o.Away(w.o.cfg.Session)
	if err := w.o.Return(nextSession, w.cut()); err != nil {
		t.Fatal(err)
	}
	from := w.peer.count()
	if err := w.o.Resume(ctx); err != nil {
		t.Fatal(err)
	}
	if sent := w.sentFrom(from); !slices.Contains(sent, choiceSent[0]) {
		t.Fatalf("sent %v", sent)
	}
}
