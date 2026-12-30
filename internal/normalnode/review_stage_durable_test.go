package normalnode

import (
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// C told A, on its session, that a frame of the open write is durable. C's disk does not
// have it any more. Takeover part 2, stage-then-DECLINE, condition 5 (T2): the report ends
// below a statement of A, so A does not seal it as a write that never came to the disk.
func TestReviewStageBelowAStatement(t *testing.T) {
	for _, what := range []string{"the fragment", "the COMMIT, whose frame is still under way"} {
		t.Run(what, func(t *testing.T) {
			// DURABLE goes on the control socket and may overtake its frame, so A can hear
			// it for a COMMIT that it does not have.
			o := unsaved(t)
			raw, held := o.lostFragment()
			if !held {
				t.Fatal("no fragment at A")
			}
			w, ok := record.OpenWriteOf([][]byte{raw})
			if !ok {
				t.Fatal("no write")
			}
			last, err := record.NormalReference(raw)
			if err != nil {
				t.Fatal(err)
			}
			if what != "the fragment" {
				if last, err = record.NormalReference(o.choice(w, 1, last.Sequence+1, o.x.old)); err != nil {
					t.Fatal(err)
				}
			}
			header := record.ControlHeader{Sender: o.x.old, Session: id(77)}
			if err := o.a.durable(t.Context(), header, record.Durable{Stream: last.Stream, Through: last.Sequence, Last: last}); err != nil {
				t.Fatalf("A refuses the word: %v", err)
			}
			o.a.early.drop(header.Session) // the session ends
			if !o.seal(o.tail) {
				return
			}
			t.Errorf("A sealed a report through %d after it had been told of %d", o.s.Reports[0].Payload.VerifiedThrough, last.Sequence)
			at := o.ticket.report.Sequence + 1
			f := o.stage(o.ticket.Unstaged(), at, o.x.successor)
			if err := o.activateWith(f.Fragment, o.choice(f, 2, at+1, o.x.successor)); err == nil {
				t.Errorf("and it took the DECLINE: slots %q", o.c.slots())
			}
		})
	}
}

// A word of the earlier launch that arrives after the seal changes nothing: neither its
// fragment nor its COMMIT comes back.
func TestReviewStageLateWords(t *testing.T) {
	o := unsaved(t)
	raw, _ := o.lostFragment()
	old, ok := record.OpenWriteOf([][]byte{raw})
	if !ok {
		t.Fatal("no write")
	}
	ref, _ := record.NormalReference(raw)
	commit := o.choice(old, 1, ref.Sequence+1, o.x.old)
	if !o.seal(o.tail) {
		t.Fatal("no seal")
	}
	at := o.ticket.report.Sequence + 1
	f := o.stage(o.ticket.Unstaged(), at, o.x.successor)
	if err := o.activateWith(f.Fragment, o.choice(f, 2, at+1, o.x.successor)); err != nil {
		t.Fatal(err)
	}
	before := len(o.a.frames.Refs())
	header := record.ControlHeader{Sender: o.x.old, Session: id(77)}
	for _, frame := range [][]byte{raw, commit} {
		r, _ := record.NormalReference(frame)
		_ = o.a.data(t.Context(), header, r, frame)
		_ = o.a.durable(t.Context(), header, record.Durable{Stream: r.Stream, Through: r.Sequence, Last: r})
	}
	t.Logf("frames at A before %d, after %d", before, len(o.a.frames.Refs()))
	res := o.result(f, o.choice(f, 2, at+1, o.x.successor), at+2, o.x.successor)
	if err := o.ticket.finish(t.Context(), res); err != nil {
		t.Fatal(err)
	}
	if got := o.c.slots(); len(got) != 2 || got[1] != "" || !o.c.quiescent() {
		t.Fatalf("slots %q", got)
	}
}

// C's disk reaches as far as C said, but has another frame there.
func TestReviewStageOtherFrameThanStated(t *testing.T) {
	o := openSealWith(t, 0, 0)
	last := *o.s.Reports[0].Payload.Last
	o.a.stated = statedDurable{}
	last.SHA256[0] ^= 1
	if err := o.a.stated.note(record.Durable{Stream: last.Stream, Through: last.Sequence, Last: last}); err != nil {
		t.Fatal(err)
	}
	if err := o.a.stated.note(record.Durable{Stream: last.Stream, Through: last.Sequence, Last: *o.s.Reports[0].Payload.Last}); err == nil {
		t.Error("A takes two frames at one position")
	}
	if o.seal(o.tail) {
		t.Fatal("A sealed another frame than the one that C had called durable")
	}
}
