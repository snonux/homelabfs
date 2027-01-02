package origin

import (
	"errors"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// coveredWorld has an origin whose COMMIT waits for a second disk, which reaches through.
func coveredWorld(t *testing.T) (w *world, through *uint64) {
	w, through = newWorld(t), new(uint64)
	w.o.cfg.Resume = true
	w.o.cfg.Covered = func(ref record.NormalRef) bool { return ref.Stream == w.origin && ref.Sequence <= *through }
	return w, through
}

// committed drives op up to its durable COMMIT, and gives what was sent after the PREPARED.
func (w *world) committed(op byte, serial uint64) (choice record.NormalRef, sent []string) {
	w.t.Helper()
	grant, _ := w.staged(op, serial)
	prepared, _ := w.accept(op, serial, grant, 1, grant, 0)
	from := w.peer.count()
	if err := w.o.HandleAcceptance(ctx, prepared); err != nil {
		w.t.Fatal(err)
	}
	r, choice := w.source.last(w.t)
	if c, ok := r.Payload.(record.OriginChoice); !ok || c.Choice != choiceCommit {
		w.t.Fatalf("the last frame is %T", r.Payload)
	}
	return choice, w.sentFrom(from)
}

func (w *world) sentFrom(from int) (out []string) {
	w.t.Helper()
	for _, s := range w.peer.sent[from:] {
		if s.control != nil {
			out = append(out, names(s.control.Payload)...)
			continue
		}
		r, err := record.DecodeNormal(s.frame)
		if err != nil {
			w.t.Fatal(err)
		}
		out = append(out, names(r.Payload)...)
	}
	return out
}

func (w *world) secondDisk() []string {
	w.t.Helper()
	from := w.peer.count()
	if err := w.o.SecondDisk(ctx); err != nil {
		w.t.Fatal(err)
	}
	return w.sentFrom(from)
}

var choiceSent = names(record.OriginChoice{}, record.Durable{})

func TestACommitWaitsForASecondDisk(t *testing.T) {
	w, through := coveredWorld(t)
	choice, sent := w.committed(1, 1)
	if len(sent) != 0 {
		t.Fatalf("sent %v before a second disk had the COMMIT", sent)
	}
	*through = choice.Sequence - 1 // the fragment alone is not enough
	if sent := w.secondDisk(); len(sent) != 0 {
		t.Fatalf("sent %v", sent)
	}
	*through = choice.Sequence
	if sent := w.secondDisk(); !slices.Equal(sent, choiceSent) {
		t.Fatalf("sent %v", sent)
	}
	if sent := w.secondDisk(); len(sent) != 0 {
		t.Fatalf("sent %v twice", sent)
	}
}

// One that is there already waits for nothing, and a write goes through as without the rule.
func TestACommitOnASecondDiskGoesAtOnce(t *testing.T) {
	w, through := coveredWorld(t)
	*through = 1 << 20
	if st := w.complete(1, 1); st.State != Replied {
		t.Fatalf("%+v", st)
	}
	if _, sent := w.committed(2, 2); !slices.Equal(sent, choiceSent) {
		t.Fatalf("sent %v", sent)
	}
}

// A DECLINE waits as a COMMIT does, also that of a grant which came behind the cancel.
func TestADeclineWaitsForASecondDisk(t *testing.T) {
	for _, late := range []bool{false, true} {
		w, through := coveredWorld(t)
		cancel := func() {
			if _, err := w.o.Cancel(ctx, uid(1)); err != nil {
				t.Fatal(err)
			}
		}
		if late {
			if _, err := w.o.Submit(ctx, w.request(1)); err != nil {
				t.Fatal(err)
			}
			cancel()
			frame, _ := w.grant(1, 1, nil)
			if err := w.o.HandleGrant(ctx, frame); err != nil {
				t.Fatal(err)
			}
		} else {
			w.staged(1, 1)
			cancel()
		}
		_, choice := w.source.last(t)
		if choice.Kind != record.NormalChoiceKind || slices.Contains(w.sentFrom(0), choiceSent[0]) {
			t.Fatalf("late %v: the last frame is of kind %d, sent was %v", late, choice.Kind, w.sentFrom(0))
		}
		*through = choice.Sequence
		if sent := w.secondDisk(); !slices.Equal(sent, choiceSent) {
			t.Fatalf("late %v: sent %v", late, sent)
		}
	}
}

// The session with A ends while the COMMIT waits. The next one gets the fragment, and the
// COMMIT only from a second disk, also if that is there before the session is READY.
func TestACommitWaitsAlsoOnTheNextSession(t *testing.T) {
	for _, early := range []bool{false, true} {
		w, through := coveredWorld(t)
		choice, _ := w.committed(1, 1)
		w.o.Away(w.o.cfg.Session)
		*through = choice.Sequence
		if sent := w.secondDisk(); len(sent) != 0 {
			t.Fatalf("a gated origin sent %v", sent)
		}
		if err := w.o.Return(nextSession, w.cut()); err != nil {
			t.Fatal(err)
		}
		if sent := w.secondDisk(); len(sent) != 0 {
			t.Fatalf("sent %v before the session was READY", sent)
		}
		if !early {
			*through = 0
		}
		from := w.peer.count()
		if err := w.o.Resume(ctx); err != nil {
			t.Fatal(err)
		}
		want := names(record.OriginFragment{}, record.Durable{})
		if early {
			want = names(record.OriginFragment{}, record.OriginChoice{}, record.Durable{})
		}
		if sent := w.sentFrom(from); !slices.Equal(sent, want) {
			t.Fatalf("early %v: sent %v", early, sent)
		}
		*through = choice.Sequence
		want = choiceSent
		if early {
			want = nil
		}
		if sent := w.secondDisk(); !slices.Equal(sent, want) {
			t.Fatalf("early %v: then sent %v", early, sent)
		}
	}
}

// The right to choose is stopped while the COMMIT waits: A never hears of it.
func TestAStoppedOriginTellsNoCommit(t *testing.T) {
	w, through := coveredWorld(t)
	choice, _ := w.committed(1, 1)
	w.o.Stop(errors.New("a takeover"))
	*through = choice.Sequence
	if sent := w.secondDisk(); len(sent) != 0 {
		t.Fatalf("sent %v", sent)
	}
}

// A send that fails is given to the caller, who ends the session.
func TestTheLateCommitThatCannotBeSent(t *testing.T) {
	w, through := coveredWorld(t)
	choice, _ := w.committed(1, 1)
	*through = choice.Sequence
	gone := errors.New("gone")
	w.peer.fail = gone
	if err := w.o.SecondDisk(ctx); !errors.Is(err, gone) {
		t.Fatal(err)
	}
}

// A choice that still waits for an operation that is answered and forgotten is not sent, and ends nothing. An honest A answers none that it does not have.
func TestAWaitingChoiceOfAForgottenOperation(t *testing.T) {
	w, through := coveredWorld(t)
	choice, _ := w.committed(1, 1)
	for id := range w.o.waiting {
		delete(w.o.ops, id)
	}
	*through = choice.Sequence
	if sent := w.secondDisk(); len(sent) != 0 || len(w.o.waiting) != 0 {
		t.Fatalf("sent %v, and %d wait", sent, len(w.o.waiting))
	}
}
