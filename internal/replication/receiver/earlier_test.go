package receiver

import (
	"context"
	"fmt"
	"slices"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
)

// relaunch opens the lab as the next launch, which writes own stream n and
// reads those of the earlier ones.
func (l *lab) relaunch(n byte, earlier ...*segment.OriginSource) {
	l.t.Helper()
	l.relaunchAs(n, id(n), earlier...)
}

func (l *lab) relaunchAs(n byte, incarnation record.UUID, earlier ...*segment.OriginSource) {
	l.t.Helper()
	ctx, stream := context.Background(), ownStream()
	stream.Journal, l.self.Incarnation = id(n), incarnation
	mkdirs(l.t, l.sim, segment.OriginDirectory(stream))
	own, err := segment.OpenRollingOriginSource(ctx, l.sim, stream, l.limit)
	if err != nil {
		l.t.Fatal(err)
	}
	l.own = own
	l.rcv, err = Open(ctx, Config{Backend: l.sim, Self: l.self, Authority: authority(), Volume: id(2),
		Own: own, OwnStream: stream, OwnLimits: l.limit, Earlier: earlier, Interval: time.Second, Now: l.now})
	if err != nil {
		l.t.Fatal(err)
	}
}

// A copy that lost frames which an earlier launch confirmed opens as LOST,
// whatever the order of the earlier streams, and again in every launch until it
// has them back. It takes them back.
func TestEarlierCheckpointShowsLostCopy(t *testing.T) {
	for _, reversed := range []bool{false, true} {
		t.Run(fmt.Sprint(reversed), func(t *testing.T) {
			l := newLab(t, segment.OriginLimits{})
			f := newForeign(t, origins[0])
			for range 3 {
				l.ingest(f.next())
			}
			l.flush()
			first := l.own
			if err := l.sim.Unlink(t.Context(), "replica-v3"+segment.OriginDirectory(f.stream)[len("origin-v3"):]+"/s00000000000000000003.hfsn"); err != nil {
				t.Fatal(err)
			}
			want := []LostCopy{{Stream: f.stream, Through: 2, Confirmed: 3}}
			l.relaunch(61, first)
			if got := l.rcv.Lost(); !slices.Equal(got, want) {
				t.Fatalf("lost: %+v", got)
			}
			l.flush() // this launch confirms 2
			if got := l.rcv.Lost(); !slices.Equal(got, want) || l.rcv.Status(f.stream).CheckpointThrough != 2 {
				t.Fatalf("after the new, lower checkpoint: %+v, %+v", got, l.rcv.Status(f.stream))
			}
			earlier := []*segment.OriginSource{first, l.own}
			if reversed {
				slices.Reverse(earlier)
			}
			l.relaunch(62, earlier...)
			if got := l.rcv.Lost(); !slices.Equal(got, want) {
				t.Fatalf("lost in the launch after: %+v", got)
			}
			l.flush()
			if rep := l.ingest(f.frames[2]); rep.Action != Appended || rep.Through != 3 {
				t.Fatalf("the frame again: %+v", rep)
			}
			l.flush()
			if st := l.rcv.Status(f.stream); st.State != StateOK || st.CheckpointThrough != 3 {
				t.Fatalf("status: %+v", st)
			}
			l.relaunch(63, append(earlier, l.own)...)
			if got := l.rcv.Lost(); len(got) != 0 {
				t.Fatalf("lost although whole: %+v", got)
			}
		})
	}
}

// A checkpoint in an earlier own stream is not one of this lifetime, even when
// the launch is the same: a new one goes to the present stream.
func TestEarlierCheckpointIsWrittenAgain(t *testing.T) {
	l := newLab(t, segment.OriginLimits{})
	f := newForeign(t, origins[0])
	l.ingest(f.next())
	l.flush()
	self := l.self.Incarnation
	first := l.own
	l.relaunchAs(61, self, first)
	if got, err := l.rcv.Checkpoints(); err != nil || len(got) != 0 {
		t.Fatalf("checkpoints before the first flush: %+v %v", got, err)
	}
	l.flush()
	if got, err := l.rcv.Checkpoints(); err != nil || len(got) != 1 || got[0].Ref.Stream.Journal != id(61) {
		t.Fatalf("checkpoints: %+v %v", got, err)
	}
}

// relaunchKept is relaunch without the nodes in left in S, with an own stream
// that is trimmed when trims is set.
func (l *lab) relaunchKept(b segment.Backend, n byte, trims bool, left []record.UUID, earlier ...*segment.OriginSource) {
	l.t.Helper()
	ctx, stream := context.Background(), ownStream()
	stream.Journal, l.self.Incarnation = id(n), id(n)
	mkdirs(l.t, l.sim, segment.OriginDirectory(stream))
	own, err := segment.OpenRollingOriginSource(ctx, b, stream, l.limit)
	if err != nil {
		l.t.Fatal(err)
	}
	if trims {
		if err := own.ReserveRelease(ctx, []record.UUID{}); err != nil {
			l.t.Fatal(err)
		}
	}
	a := authority()
	a.Admitted = slices.DeleteFunc(a.Admitted, func(n record.UUID) bool { return slices.Contains(left, n) })
	l.own = own
	l.rcv, err = Open(ctx, Config{Backend: b, Self: l.self, Authority: a, Volume: id(2),
		Own: own, OwnStream: stream, OwnLimits: l.limit, Earlier: earlier, Interval: time.Second, Now: l.now})
	if err != nil {
		l.t.Fatal(err)
	}
}

// The checkpoint of an origin that left S moves from an earlier own stream to
// the present one, once, when that is trimmed and the copy still holds what it
// claims. Else it stays where it is, and the loss is known when the origin is
// back.
func TestDepartedCheckpointMovesToThePresentStream(t *testing.T) {
	for _, c := range []struct {
		name          string
		trims, intact bool
		moves         bool
	}{{"no trims", false, true, false}, {"intact", true, true, true}, {"shorter", true, false, false}} {
		t.Run(c.name, func(t *testing.T) {
			l := newLab(t, segment.OriginLimits{})
			f := newForeign(t, origins[0])
			l.ingest(f.next())
			l.ingest(f.next())
			l.flush()
			first := l.own
			name := replicaDirectory(f.stream) + "/s00000000000000000002.hfsn"
			lose := func() {
				if err := l.sim.Unlink(t.Context(), name); err != nil {
					t.Fatal(err)
				}
			}
			if !c.intact {
				lose()
			}
			l.relaunchKept(l.sim, 61, c.trims, origins[:1], first)
			for range 3 {
				l.flush()
			}
			got := l.checkpointsOf(f.stream)
			if c.moves != (len(got) == 1) || len(got) > 1 {
				t.Fatalf("checkpoints in the present stream at %v", got)
			}
			if st := l.rcv.Status(f.stream); c.trims && !c.intact && (st.State != StateLost || !st.Blocked) {
				t.Fatalf("a shorter copy: %+v", st)
			}
			earlier := []*segment.OriginSource{first}
			if c.moves {
				l.sim.Crash()
				earlier = []*segment.OriginSource{l.own} // the first one was trimmed
			}
			if c.intact {
				lose()
			}
			l.relaunchKept(l.sim, 62, true, nil, earlier...)
			if got, want := l.rcv.Lost(), []LostCopy{{Stream: f.stream, Through: 1, Confirmed: 2}}; !slices.Equal(got, want) {
				t.Fatalf("back in S with a lost frame: %+v", got)
			}
		})
	}
}

// Whichever step of moving it fails, the earlier stream still has it, and the
// next lifetime moves it.
func TestDepartedCheckpointFailedMove(t *testing.T) {
	failed := 0
	for at, done := 1, false; !done; at++ {
		for _, crash := range []bool{false, true} {
			l := newLab(t, segment.OriginLimits{})
			f := newForeign(t, origins[0])
			l.ingest(f.next())
			l.flush()
			first := l.own
			disk := &failDisk{Simulator: l.sim, at: at}
			l.relaunchKept(disk, 61, true, origins[:1], first)
			disk.armed = true
			err := l.rcv.Flush(t.Context())
			disk.armed = false
			if err == nil && len(l.checkpointsOf(f.stream)) == 1 {
				done = true
				continue
			}
			failed++ // the look at the copy, or the append
			if crash {
				l.sim.Crash()
			}
			l.relaunchKept(l.sim, 62, true, origins[:1], first)
			l.flush()
			if got := l.checkpointsOf(f.stream); len(got) != 1 {
				t.Fatalf("step %d, crash %v: checkpoints at %v", at, crash, got)
			}
		}
	}
	if failed < 6 {
		t.Fatalf("only %d failures", failed)
	}
}
