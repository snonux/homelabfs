package receiver

import (
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
)

// Second look at 6c5b, conditions 4 and 5: the cures, and what the proposal "How a loss ends"
// would rest on. The proposal is not built. The tests about it show what Ingest does today with
// a frame that a third node forwards (way 2).

// send gives r one frame from a node that is not its origin.
func (l *lab) send(from record.UUID, frame []byte) Reply {
	l.t.Helper()
	rep, err := l.rcv.Ingest(l.t.Context(), from, frame)
	if err != nil {
		l.t.Fatal(err)
	}
	return rep
}

// Way 2: a third node has another frame 4, and the right frame 5. The confirmed hash is that of
// frame 5. Frames do not name the one before them, so it proves nothing about frame 4. This
// states the limit: it is red once the frames in between are proven too.
func TestReview2R45ConfirmedHashProvesOneFrame(t *testing.T) {
	l, f := lostLab(t, 5, 3, 0)
	if rep := l.send(origins[2], swapped(f, 4)); rep.Action != Appended {
		t.Fatalf("another frame 4: %+v", rep)
	}
	if rep := l.send(origins[2], f.frames[4]); rep.Action != Appended {
		t.Fatalf("frame 5: %+v", rep)
	}
	if st := l.rcv.Status(f.stream); st.State != StateOK || len(l.rcv.Refused()) != 0 {
		t.Fatalf("it is noticed now; correct the review: %+v", st)
	}
	l.flush()
	l.relaunch(62, append(l.rcv.cfg.Earlier, l.own)...)
	if st := l.rcv.Status(f.stream); st.State != StateOK {
		t.Fatalf("the next start notices it; correct the review: %+v", st)
	}
	if err := l.rcv.Holds(t.Context(), f.ref(4)); err == nil {
		t.Fatal("frame 4 counts, and another one is there")
	}
}

// Way 2: one wrong or old answer of a third node, then the right frame from the origin. The
// wrong one closes the copy, also for the origin and after a restart. States the limit too.
func TestReview2R45WrongAnswerClosesTheCopy(t *testing.T) {
	for name, cut := range map[string]int{"the frame is gone": 0, "a cut frame waits": 200} {
		t.Run(name, func(t *testing.T) {
			l, f := lostLab(t, 4, 3, cut)
			if rep := l.send(origins[2], swapped(f, 4)); rep.Action != Conflict {
				t.Fatalf("the wrong answer: %+v", rep)
			}
			if rep := l.send(f.stream.Origin, f.frames[3]); rep.Action != Conflict {
				t.Fatalf("the origin's own frame is taken now; correct the review: %+v", rep)
			}
			l.relaunch(62, append(l.rcv.cfg.Earlier, l.own)...)
			if rep := l.send(f.stream.Origin, f.frames[3]); rep.Action != Conflict {
				t.Fatalf("a restart ends it; correct the review: %+v", rep)
			}
		})
	}
}

// F1's cure beside a real loss: the read of the confirmed frame of one copy failed, another
// copy really lost its frame. Many flushes later the first is good and the second is not.
func TestReview2R45FailedReadBesideARealLoss(t *testing.T) {
	l, f := cutLab(t, 5, segment.OriginLimits{})
	g := newForeign(t, origins[1])
	for range 4 {
		l.send(origins[1], g.next())
	}
	l.flush()
	if err := l.sim.Unlink(t.Context(), copyFile(g.stream, 4)); err != nil {
		t.Fatal(err)
	}
	l.relaunch(61, l.own)
	l.lostByOneRead(f, 5)
	for range 4 {
		l.flush()
	}
	if st := l.rcv.Status(f.stream); st.State != StateOK {
		t.Fatalf("the whole copy: %+v", st)
	}
	lost := l.rcv.Lost()
	if len(lost) != 1 || lost[0].Stream != g.stream || lost[0].Through != 3 || lost[0].Confirmed != 4 {
		t.Fatalf("the lost copy: %+v", lost)
	}
	if err := l.rcv.Holds(t.Context(), g.ref(1)); err == nil {
		t.Fatal("somebody may rest on the lost copy")
	}
	l.send(origins[1], g.frames[3])
	l.whole(g, 4)
}
