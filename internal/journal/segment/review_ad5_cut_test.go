package segment

import "testing"

// Each beginning of a frame passes, and never the whole frame, nor one of the full length with another end (task ad5, T15).
func TestReviewT15EachBeginningOfAFrame(t *testing.T) {
	frame := originFrame(t, 4)
	look := func(b []byte) (*OwnCutEnd, error) {
		sim := keepAll(t)
		return FindOwnCutEnd(t.Context(), sim, ownDisk(t, sim, 3, originName(4), b), rollLimit(2))
	}
	for n := range frame {
		if end, err := look(frame[:n]); err != nil || end == nil || end.Sequence != 4 || end.Length != uint64(n) {
			t.Fatalf("%d bytes: %+v %v", n, end, err)
		}
		if n%7 != 0 {
			continue
		}
		for name, b := range map[string][]byte{"zeros behind": append(append([]byte(nil), frame[:n]...), make([]byte, len(frame)-n)...), "longer": append(append([]byte(nil), frame...), frame[:n+1]...)} {
			if end, err := look(b); err == nil {
				t.Fatalf("%d bytes and %s: %+v", n, name, end)
			}
		}
	}
	if end, err := look(frame); err != nil || end != nil {
		t.Fatal(end, err)
	}
}
