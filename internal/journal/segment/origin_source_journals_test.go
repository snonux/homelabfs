package segment

import (
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// boundedFixture is a stream with one peer and so many of its journals known.
func boundedFixture(t *testing.T, frames, instances, journals int) (*anchorFixture, *OriginSource) {
	t.Helper()
	f := newAnchorFixture(t)
	f.limit = OriginLimits{Instance: Limits{Segments: frames, Bytes: 1 << 20}, Instances: instances}
	s := f.mustOpen(t)
	if err := s.ReserveRelease(f.ctx, []record.UUID{id(41)}); err != nil {
		t.Fatal(err)
	}
	s.ExpectCopies(peerJournals(journals))
	return f, s
}

func peerJournals(n int) (out []record.OriginStream) {
	for j := range n {
		out = append(out, journalOf(id(41), byte(6+j)))
	}
	return out
}

// StreamsLeft counts down to the stream that no longer fits, one by one, and
// new work goes on until then. While the peers are unknown nothing fits.
func TestStreamsLeftCountsDown(t *testing.T) {
	for _, c := range []struct{ frames, instances int }{{24, 4}, {8, 9}, {33, 3}} {
		_, s := boundedFixture(t, c.frames, c.instances, 1)
		left := s.Reserve().StreamsLeft
		if left < 1 {
			t.Fatalf("%+v: %d streams left at the start", c, left)
		}
		for n := range left + 1 {
			s.ExpectCopies(peerJournals(1 + n))
			if st := s.Reserve(); st.StreamsLeft != left-n || st.NoCheckpoints || st.Full {
				t.Fatalf("%+v, %d more: %+v", c, n, st)
			}
		}
		s.ExpectCopies(peerJournals(left + 2))
		if st := s.Reserve(); st.StreamsLeft != 0 || !st.NoCheckpoints || !st.TooManyJournals || !st.Full {
			t.Fatalf("%+v, one too many: %+v", c, st)
		}
		s.ExpectPeers(nil)
		if st := s.Reserve(); st.StreamsLeft != 0 || !st.PeersUnknown {
			t.Fatalf("%+v, no peers: %+v", c, st)
		}
	}
}

// With large limits the streams that a closure checkpoint can list are fewer.
func TestStreamsLeftOfClosureCheckpoint(t *testing.T) {
	_, s := boundedFixture(t, 4096, 1024, 3)
	if st := s.Reserve(); st.StreamsLeft != maxStreams-1-3 {
		t.Fatalf("%+v", st)
	}
}

// A stream that begins while this one is full waits for a room of its own. It
// counts at once, so new work stops by name when the limits cannot hold it, and
// a checkpoint of a waiting stream is not counted as another stream.
func TestWaitingStreamsCount(t *testing.T) {
	f, s := boundedFixture(t, 24, 3, 4)
	if st := s.Reserve(); st.StreamsLeft != 2 || st.Earlier != 3 {
		t.Fatalf("%+v", st)
	}
	f.fill(t, s)
	for n := 1; n <= 3; n++ {
		if err := f.checkpointOf(t, s, journalOf(id(41), byte(100+n))); err != nil {
			t.Fatal(err)
		}
		if st := s.Reserve(); st.StreamsLeft != max(0, 2-n) || st.Earlier != 3+n || st.NoCheckpoints != (n == 3) || st.TooManyJournals != (n == 3) {
			t.Fatalf("%d waiting: %+v", n, st)
		}
	}
	if s.holds(slotFrame{about: journalOf(id(41), 103)}, 0) != s.holds(slotFrame{}, 0) {
		t.Fatal("a waiting stream counts twice")
	}
	if err := s.ReserveRelease(f.ctx, []record.UUID{id(41)}); err != nil {
		t.Fatal(err)
	}
	if st := s.Reserve(); !st.NoCheckpoints || st.Earlier != 6 {
		t.Fatalf("after a restart: %+v", st)
	}
}

// Where the limits do not hold all streams, each still gets as many checkpoints
// as its room would be, while one more and the last release fit.
func TestCheckpointsGoOnWithTooManyJournals(t *testing.T) {
	f, s := boundedFixture(t, 24, 4, 1)
	s.ExpectCopies(peerJournals(1 + s.Reserve().StreamsLeft + 1))
	if st := s.Reserve(); !st.NoCheckpoints {
		t.Fatalf("%+v", st)
	}
	if _, err := s.Append(f.ctx, originFrame(t, 1)); err != nil {
		t.Fatalf("the first frame: %v", err)
	}
	if n := f.fill(t, s); n != 2 {
		t.Fatalf("new work through %d", n-1)
	}
	for j := range byte(6) { // more than the spare room of the peer
		for k := range checkpointRoomFrames + 1 {
			if err := f.checkpointOf(t, s, journalOf(id(41), 100+j)); (err != nil) != (k == checkpointRoomFrames) {
				t.Fatalf("stream %d, checkpoint %d: %v", j, k, err)
			}
		}
	}
	for j := byte(0); f.checkpointOf(t, s, journalOf(id(41), 150+j)) == nil; j++ {
	}
	if st := s.Reserve(); !st.Spent || st.Short {
		t.Fatalf("the last release has no room: %+v", st)
	}
}
