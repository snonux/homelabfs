package powercut

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/nfsfront/nfsdev"
)

// TestLongFramesLieOnRecordBorders: only a frame of several whole records that begins at
// a record border can be cut by a full ZFS dataset. Nearly every long frame has to be
// one, also after a new start and over the borders of the segments. If a frame of the
// journal changes its size, this fails and pad.go has to follow.
func TestLongFramesLieOnRecordBorders(t *testing.T) {
	j := Job{Name: "v", Case: CaseFull, Kind: KindVolume, Dir: filepath.Join(t.TempDir(), "v"), Seed: 7, Fill: true, Pads: true}
	if err := nfsdev.Init(t.Context(), j.Dir, 0o700); err != nil {
		t.Fatal(err)
	}
	s := j.script()
	const commands = 161
	for range 2 {
		c, err := openVolume(t.Context(), j, nfsdev.GateOptions{})
		if err != nil {
			t.Fatal(err)
		}
		for range commands {
			if err := c.runAligned(j.Dir, s.Next()); err != nil {
				t.Fatal(err)
			}
		}
		if err := c.v.Close(); err != nil {
			t.Fatal(err)
		}
	}
	files, err := journalFiles(j.Dir)
	if err != nil {
		t.Fatal(err)
	}
	long, aligned := 0, 0
	for _, p := range files {
		raw, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		var at int64
		wholeFrames(raw, func(r record.Record) {
			size := int64(0)
			if m, ok := r.Payload.(record.Mutation); ok {
				if w, ok := m.Intent.Arguments.(record.Write); ok {
					size = int64(len(w.Data)) + writeFrame
				}
			}
			if size == 64<<10 {
				long++
				if at%padBorder == 0 {
					aligned++
				}
			}
			at = wholeFramesEnd(raw, at)
		})
	}
	t.Logf("%d of %d long frames in %d segments lie on record borders", aligned, long, len(files))
	if long < commands-3 || aligned*10 < long*9 {
		t.Errorf("%d of %d long frames lie on record borders", aligned, long)
	}
	if r := verifyVolume(t.Context(), j, 2*commands); r.Outcome != OutcomeOK || r.At != 2*commands {
		t.Errorf("the state after the pads: %+v", r)
	}
}

// TestOnlyTheLastAttemptsHavePads (review T10): attempts 1 to 3 of full write what a
// client writes, 64 KiB at a time, and nothing beside it.
func TestOnlyTheLastAttemptsHavePads(t *testing.T) {
	for k := 1; k <= 5; k++ {
		j := FullJob("/x/v", "r", k)
		s := j.script()
		pads, sizes := 0, map[int]int{}
		for range 60 {
			o := s.Next()
			if o.Pad {
				pads++
			}
			if o.Kind == "write" && o.Name == "full" {
				sizes[len(o.Data)]++
			}
		}
		size, padded := 64<<10, k >= 4
		if padded {
			size = longWrite
		}
		if (pads > 20) != padded || len(sizes) != 1 || sizes[size] < 25 {
			t.Errorf("attempt %d: %d pads, long writes %v", k, pads, sizes)
		}
	}
	if undo := PlanRound("r", "/x", 1, 0, Options{Undo: true}); !slices.ContainsFunc(undo.Jobs, func(j Job) bool { return j.Case == CaseUndo && j.Pads }) {
		t.Error("the undo job has no pads")
	}
}

// wholeFramesEnd is the end of the frame at at.
func wholeFramesEnd(raw []byte, at int64) int64 {
	b := raw[at+20:]
	return at + int64(b[0])<<24 + int64(b[1])<<16 + int64(b[2])<<8 + int64(b[3])
}

// TestAPadOfAnyLengthGivesOneState: the length follows the size of the journal, which
// nobody knows after a cut, so the state may not depend on it.
func TestAPadOfAnyLengthGivesOneState(t *testing.T) {
	pads := 0
	for size := range int64(padBorder) {
		if n := padLength(size); n < padNumber || n > int64(len(padData(1))) || (size+2*openFrame+writeFrame+afterWrite+n)%padBorder != 0 {
			t.Fatalf("a journal of %d bytes: a pad of %d", size, n)
		}
	}
	s := NewFill(7, true)
	for range 40 {
		before := map[string][]byte{"pad": append([]byte(nil), s.Model()["pad"]...)}
		if o := s.Next(); o.Pad {
			pads++
			o.Data = o.Data[:padNumber]
			o.applyTo(before)
			if diff(before, map[string][]byte{"pad": s.Model()["pad"]}) != "" {
				t.Error("a short pad leaves another state")
			}
		}
	}
	if pads < 15 {
		t.Errorf("%d pads in 40 commands", pads)
	}
}
