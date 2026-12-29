package segment

import (
	"context"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// lookedAt reads all that a look gives, and gives its last frame. The look and the reads change nothing.
func lookedAt(t *testing.T, b Backend, stream record.OriginStream) (last uint64, end *OwnCutEnd, err error) {
	t.Helper()
	var log []string
	s, end, err := LookAtOriginSource(t.Context(), recordingBackend{b, &log}, stream, rollLimit(2))
	if err == nil {
		var first uint64
		if first, err = s.EachBack(t.Context(), func([]byte, record.NormalRef) (bool, error) { return true, nil }); err != nil || first != 1 {
			t.Fatal(first, err)
		}
		last = s.Next() - 1
		if _, err := s.Append(t.Context(), originFrame(t, s.Next())); err == nil {
			t.Fatal("a source of a look takes a frame")
		}
	}
	if len(log) != 0 {
		t.Fatalf("the look wrote: %q", log)
	}
	return last, end, err
}

// A look reads what an open would, and says of a cut frame and of a cut seal at each byte what is there.
// Damage within is an error. So is the end of its time, which is told from damage.
func TestLookAtOriginSource(t *testing.T) {
	for _, c := range []struct {
		name  string
		whole uint64
		bytes []byte
	}{{"", 5, []byte{0}}, {originName(1), 0, originFrame(t, 1)}, {originName(4), 3, originFrame(t, 4)}, {originSealName(1), 4, secondSeal(t)}} {
		for n := range c.bytes {
			sim := keepAll(t)
			stream := ownDisk(t, sim, c.whole, c.name, c.bytes[:n])
			last, end, err := lookedAt(t, sim, stream)
			if err != nil || last != c.whole || (end != nil) != (c.name != "") || end != nil && (end.Name != c.name || end.Sequence != c.whole+1) {
				t.Fatalf("%q cut at %d: to frame %d, %+v, %v", c.name, n, last, end, err)
			}
		}
	}
	sim := keepAll(t)
	stream := ownDisk(t, sim, 5, "", nil)
	over, cancel := context.WithCancel(t.Context())
	cancel()
	if _, _, err := LookAtOriginSource(over, sim, stream, rollLimit(2)); err != context.Canceled {
		t.Fatal(err)
	}
	writeRaw(t, sim, OriginDirectory(stream)+"/"+originName(2), []byte("damaged"))
	if _, _, err := lookedAt(t, sim, stream); err == nil {
		t.Fatal("damage within passes")
	}
}
