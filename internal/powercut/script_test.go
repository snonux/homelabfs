package powercut

import (
	"os"
	"path/filepath"
	"testing"
)

func modelAfter(seed uint64, n int) map[string][]byte {
	s := NewScript(seed)
	for range n {
		s.Next()
	}
	return s.Model()
}

// TestFindState: a state is accepted between the logged count and the window
// behind it; an earlier one is a loss, any other one is wrong.
func TestFindState(t *testing.T) {
	const seed, count = 7, 300
	for _, tc := range []struct {
		name    string
		state   int
		outcome string
	}{{"all logged", count, OutcomeOK}, {"the window's end", count + Window, OutcomeOK}, {"an old state", count - 40, OutcomeLost}, {"empty", 0, OutcomeLost}, {"too new", count + Window + 40, OutcomeWrong}} {
		got := modelAfter(seed, tc.state)
		at, outcome, why := FindState(NewScript(seed), count, got)
		if outcome != tc.outcome || outcome == OutcomeOK && at != tc.state && diff(got, modelAfter(seed, at)) != "" {
			t.Errorf("%s: %s at %d (%s), want %s", tc.name, outcome, at, why, tc.outcome)
		}
		if outcome != OutcomeOK && why == "" {
			t.Errorf("%s: no reason", tc.name)
		}
	}
	got := modelAfter(seed, count)
	for name, b := range got {
		if len(b) > 0 {
			b[len(b)/2] ^= 1
			got[name] = b
			break
		}
	}
	if at, outcome, why := FindState(NewScript(seed), count, got); outcome != OutcomeWrong || at != -1 || why == "" {
		t.Errorf("one flipped bit: %s at %d (%s)", outcome, at, why)
	}
}

// TestReadStream: what follows the whole frames is named: nothing, a beginning
// of the next frame, or bytes nobody wrote.
func TestReadStream(t *testing.T) {
	const size = 66000
	var whole []byte
	for n := 1; n <= 3; n++ {
		whole = append(whole, Frame(5, 2, n, size)...)
	}
	next := Frame(5, 2, 4, size)
	hole := append(make([]byte, 4096), next[4096:]...)
	flipped := append([]byte{}, whole...)
	flipped[size+9] ^= 1
	for _, tc := range []struct {
		name        string
		data        []byte
		frames      int
		torn, holed bool
	}{
		{"whole", whole, 3, false, false},
		{"empty", nil, 0, false, false},
		{"half", append(append([]byte{}, whole...), next[:65536]...), 3, true, false},
		{"hole", append(append([]byte{}, whole...), hole...), 3, false, true},
		{"zeros", append(append([]byte{}, whole...), make([]byte, 512)...), 3, false, true},
		{"a bad frame ends it", flipped, 1, false, true},
	} {
		p := filepath.Join(t.TempDir(), "s")
		if err := os.WriteFile(p, tc.data, 0o600); err != nil {
			t.Fatal(err)
		}
		s, err := ReadStream(p, 5, 2, size)
		if err != nil || s.Whole != tc.frames || s.Torn() != tc.torn || s.Holed() != tc.holed {
			t.Errorf("%s: %+v, %v", tc.name, s, err)
		}
	}
	if s, err := ReadStream(filepath.Join(t.TempDir(), "none"), 5, 2, size); err != nil || s.Whole != 0 || s.Rest != 0 {
		t.Errorf("a file that the cut removed holds no frame: %+v, %v", s, err)
	}
}
