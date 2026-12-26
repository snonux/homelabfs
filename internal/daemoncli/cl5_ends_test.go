package daemoncli

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/vfs"
)

// The note of the ends (docs/spec/Checkpoints-W3-noted-disks.md, "The note of the ends"; S1 of
// REVIEW-cl5-7.md, the owner's decision of 2026-12-26). A clean stop notes in the control
// directory where every journal and copy ends; a start or the tool that finds one shorter
// makes the trace.

// cl5EndsDisk makes a control directory with an own journal that ends with frame 7 and a copy that ends with frame 6.
func cl5EndsDisk(t *testing.T) (control, own, copied string) {
	t.Helper()
	control = t.TempDir()
	own = filepath.Join(control, "normal-journal", "origin-v3", "c", "n", "j")
	copied = filepath.Join(control, "normal-journal", "replica-v3", "c", "o", "j")
	cl5Must(t, os.MkdirAll(own, 0o700), os.MkdirAll(copied, 0o700))
	stream := cl5EndsStream
	for n := uint64(5); n <= 7; n++ {
		cl5Must(t, os.WriteFile(cl5EndsFile(own, n), nextFrame(t, stream, n), 0o600))
		if n < 7 {
			cl5Must(t, os.WriteFile(cl5EndsFile(copied, n), nextFrame(t, stream, n), 0o600))
		}
	}
	return control, own, copied
}

var cl5EndsStream = record.OriginStream{Cluster: uuidN(1), Volume: uuidN(7), Generation: uuidN(14), Configuration: uuidN(15), Epoch: 1, Origin: uuidN(2), Journal: uuidN(3)}

func cl5EndsFile(dir string, n uint64) string {
	return filepath.Join(dir, "s"+strings.Repeat("0", 19)+string(rune('0'+n))+".hfsn")
}

// killed says that the last end of these daemons (all, if none is named) was a kill and no stop: their control
// directories have no note of the ends. Tests that take frames away by hand behind a stop call it when the loss
// stands for one that came while the node ran; a build before the note leaves a disk like that too.
func (s *catchUpCluster) killed(nodes ...int) {
	s.t.Helper()
	for m, c := range s.configs {
		if len(nodes) != 0 && !slices.Contains(nodes, m) {
			continue
		}
		if err := os.Remove(filepath.Join(c.ControlDir, endsFile)); err != nil && !errors.Is(err, os.ErrNotExist) {
			s.t.Fatal(err)
		}
	}
}

// cl5EndsLook is the look of a start: what it says, whether the disk has the trace, and its error.
func cl5EndsLook(t *testing.T, control string, start bool) (trace bool, err error) {
	t.Helper()
	root, err := vfs.NewOS(t.Context(), filepath.Join(control, "normal-journal"))
	cl5Must(t, err)
	defer func() { _ = root.Close() }()
	err = checkEnds(t.Context(), control, root, start)
	_, missing := os.Stat(filepath.Join(control, "normal-journal", "replica-lost-v3"))
	return missing == nil, err
}

func TestCl5TheEndsOfAllJournalsAreNotedAndCompared(t *testing.T) {
	for name, c := range map[string]struct {
		change func(t *testing.T, control, own, copied string)
		trace  bool
	}{
		"nothing changed": {func(*testing.T, string, string, string) {}, false},
		"a journal has a frame more": {func(t *testing.T, _, own, _ string) {
			cl5Must(t, os.WriteFile(cl5EndsFile(own, 8), nextFrame(t, cl5EndsStream, 8), 0o600))
		}, false},
		"a half frame behind the end, and it is set aside": {func(t *testing.T, _, own, _ string) {
			cl5Must(t, os.WriteFile(cl5EndsFile(own, 8), nextFrame(t, cl5EndsStream, 8)[:150], 0o600), os.Remove(cl5EndsFile(own, 8)))
		}, false},
		"there is no note: the node was killed": {func(t *testing.T, control, own, _ string) {
			cl5Must(t, os.Remove(filepath.Join(control, endsFile)), os.Remove(cl5EndsFile(own, 7)))
		}, false},
		"the last frame of an own journal is gone": {func(t *testing.T, _, own, _ string) { cl5Must(t, os.Remove(cl5EndsFile(own, 7))) }, true},
		"the last frame of a copy is gone":         {func(t *testing.T, _, _, copied string) { cl5Must(t, os.Remove(cl5EndsFile(copied, 6))) }, true},
		"the last frame is half": {func(t *testing.T, _, own, _ string) {
			cl5Must(t, os.Truncate(cl5EndsFile(own, 7), 150))
		}, true},
		"a copy is gone with its directory": {func(t *testing.T, _, _, copied string) { cl5Must(t, os.RemoveAll(copied)) }, true},
		"the journal root is empty": {func(t *testing.T, control, _, _ string) {
			cl5Must(t, os.RemoveAll(filepath.Join(control, "normal-journal", "origin-v3")))
		}, true},
		"the note has a changed byte": {func(t *testing.T, control, _, _ string) {
			raw, err := os.ReadFile(filepath.Join(control, endsFile))
			cl5Must(t, err)
			raw[len(raw)/2] ^= 1
			cl5Must(t, os.WriteFile(filepath.Join(control, endsFile), raw, 0o600))
		}, true},
	} {
		for _, start := range []bool{true, false} {
			control, own, copied := cl5EndsDisk(t)
			cl5Must(t, noteEnds(control))
			c.change(t, control, own, copied)
			trace, err := cl5EndsLook(t, control, start)
			if trace != c.trace || c.trace != errors.Is(err, errShorter) || !c.trace && err != nil {
				t.Errorf("%s, a start %v: trace %v, want %v: %v", name, start, trace, c.trace, err)
			}
			// A start takes the note away, since it says nothing about a node that runs; the tool leaves it.
			if _, err := os.Stat(filepath.Join(control, endsFile)); start != errors.Is(err, os.ErrNotExist) && name != "there is no note: the node was killed" {
				t.Errorf("%s, a start %v: the note: %v", name, start, err)
			}
		}
	}
}

// An error that is not the disk's makes no trace, and the start or the tool refuses.
func TestCl5TheEndsAndAnErrorThatIsNotTheDisks(t *testing.T) {
	control, _, _ := cl5EndsDisk(t)
	cl5Must(t, noteEnds(control))
	readEndsFile = func(string) ([]byte, error) {
		return nil, &os.PathError{Op: "open", Path: endsFile, Err: syscall.EMFILE}
	}
	defer func() { readEndsFile = os.ReadFile }()
	if trace, err := cl5EndsLook(t, control, true); trace || err == nil || errors.Is(err, errShorter) {
		t.Fatalf("trace %v: %v", trace, err)
	}
	if _, err := os.Stat(filepath.Join(control, endsFile)); err != nil {
		t.Fatalf("the note went with a look that could not read it: %v", err)
	}
}

// The note is whole or not there: a second note takes the place of the first, and no file is left beside it.
func TestCl5TheNoteOfTheEndsIsOneFile(t *testing.T) {
	control, own, _ := cl5EndsDisk(t)
	cl5Must(t, noteEnds(control))
	cl5Must(t, os.WriteFile(cl5EndsFile(own, 8), nextFrame(t, cl5EndsStream, 8), 0o600))
	cl5Must(t, noteEnds(control))
	cl5Must(t, os.Remove(cl5EndsFile(own, 8)))
	if trace, err := cl5EndsLook(t, control, false); !trace || !errors.Is(err, errShorter) {
		t.Fatalf("the second note does not count: trace %v, %v", trace, err)
	}
	entries, err := os.ReadDir(control)
	cl5Must(t, err)
	for _, e := range entries {
		if e.Name() != endsFile && e.Name() != "normal-journal" {
			t.Errorf("left in the control directory: %s", e.Name())
		}
	}
	// A control directory without journals gets no note.
	empty := t.TempDir()
	cl5Must(t, noteEnds(empty))
	if _, err := os.Stat(filepath.Join(empty, endsFile)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a note without a journal root: %v", err)
	}
}
