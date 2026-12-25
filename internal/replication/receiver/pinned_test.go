package receiver

import (
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
)

// A copy that Config.Pinned refuses takes no new frame: the frame is Blocked, nothing is
// written, and the copy is not capped, so the same frame is next once the pin has room.
// The question names the stream, gives the copy as it is, and the size of the frame; a
// frame that the copy has, and a copy of another stream, are not held up by it.
func TestAPinnedCopyTakesNoNewFrame(t *testing.T) {
	l := newLab(t, segment.OriginLimits{})
	f, other := newForeign(t, origins[0]), newForeign(t, origins[1])
	full := false
	var asked []int
	var next uint64 // of the copy, as the last question saw it
	l.pinned = func(s record.OriginStream, src *segment.OriginSource, size int) bool {
		if s != f.stream {
			return false
		}
		if src == nil {
			t.Errorf("the question for a frame of %d bytes has no copy", size)
			return false
		}
		asked, next = append(asked, size), src.Next()
		return full
	}
	l.open()
	one, two := f.next(), f.next()
	l.ingest(one)
	full = true
	for range 2 {
		if rep := l.ingest(two); rep.Action != Blocked || rep.Through != 1 {
			t.Fatalf("at a full pin: %+v", rep)
		}
		asked = asked[:0]
	}
	if src, err := l.rcv.Copy(f.stream); err != nil || src.Next() != 2 {
		t.Fatalf("a refused frame was written: %v", err)
	}
	if rep := l.ingest(one); rep.Action != Duplicate {
		t.Errorf("a frame that is there: %+v", rep)
	}
	if rep := l.ingest(other.next()); rep.Action != Appended {
		t.Errorf("a copy of another stream: %+v", rep)
	}
	if st := l.rcv.Status(f.stream); st.State != StateOK || st.Through != 1 {
		t.Errorf("%+v", st)
	}
	full = false
	if rep := l.ingest(two); rep.Action != Appended || len(asked) != 1 || asked[0] != len(two) || next != 2 {
		t.Errorf("with room in the pin: %+v, asked %v", rep, asked)
	}
}
