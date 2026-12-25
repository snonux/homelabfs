package daemoncli

import (
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/tornwitness"
)

// The check of step 1 after the sixth review (REVIEW-cl5-6.md, part 2). B's journal ends in half of frame 6.

// rcl6Counts asks node 2 for its witness, and B for a plan with it. The plan must follow the witness.
func rcl6Counts(t *testing.T, w *cl5RowWorld) (counts bool, said string) {
	t.Helper()
	out, err := w.s.command(2, "journal-witness", w.s.ask(w.stream, 6)...)
	if err != nil {
		return false, err.Error()
	}
	got, err := tornwitness.DecodeWitness([]byte(out))
	cl5Must(t, err)
	planned, said := w.s.cl5Repair(1, w.stream, 6, false)
	if planned != (got.Disk.Unproved() == "") {
		t.Fatalf("planned %v, trace %q", planned, got.Disk.Trace)
	}
	return planned, said
}

// Whatever is in the place of the trace, the disk does not count, the text asks for the empty directory, and the
// mark refuses with the same words and changes nothing.
func TestRcl6bWhatElseIsInThePlaceOfTheTrace(t *testing.T) {
	s, stream := rcl5Torn(t)
	w := &cl5RowWorld{t: t, s: s, stream: stream}
	lost := filepath.Join(w.root(2), "replica-lost-v3")
	if counts, said := rcl6Counts(t, w); !counts {
		t.Fatal("the clean disk:", said)
	}
	own := s.own(2)
	whole, err := os.ReadFile(s.framePath(2, "origin-v3", own, 1))
	cl5Must(t, err)
	for name, put := range map[string]func() error{
		"a fifo":                     func() error { return syscall.Mkfifo(lost, 0o600) },
		"a file without rights":      func() error { return os.WriteFile(lost, []byte("x"), 0) },
		"a whole frame of a journal": func() error { return os.WriteFile(lost, whole, 0o600) },
		"a link to a real trace": func() error {
			return errors.Join(os.Mkdir(lost+"-elsewhere", 0o700), os.Symlink("replica-lost-v3-elsewhere", lost))
		},
		"a link to the origin's own tree": func() error { return os.Symlink("origin-v3", lost) },
		"a socket": func() error {
			t.Chdir(filepath.Dir(lost)) // the name of a socket is short
			l, err := net.Listen("unix", "replica-lost-v3")
			if err == nil {
				l.(*net.UnixListener).SetUnlinkOnClose(false)
				err = l.Close()
			}
			return err
		},
	} {
		cl5Must(t, put())
		counts, said := rcl6Counts(t, w)
		if counts || !strings.Contains(said, "make an empty directory replica-lost-v3 in its place") {
			t.Errorf("%s: counts %v: %s", name, counts, said)
		}
		before := s.journalFilesOrLinks(2)
		out, err := s.command(2, "journal-repair-tail", "--mark-lost", own.Journal.String(), "--ends-at", "1", "--no-longer-a-witness")
		if err == nil || !strings.Contains(err.Error(), "make an empty directory replica-lost-v3 in its place") || before != s.journalFilesOrLinks(2) {
			t.Errorf("%s: the mark: %v\n%s", name, err, out)
		}
		cl5Must(t, os.Remove(lost), os.RemoveAll(lost+"-elsewhere"))
	}
}

func (s *catchUpCluster) journalFilesOrLinks(m int) (names string) {
	s.t.Helper()
	root := filepath.Join(s.configs[m].ControlDir, "normal-journal")
	cl5Must(s.t, filepath.WalkDir(root, func(name string, _ os.DirEntry, err error) error { names += name + "\n"; return err }))
	return names
}

// A person does to the letter what the refusal of rows 5 to 7 says, starts the daemons again, and asks again. The disk
// must not count at any step.
func TestRcl6bTheAdviceIsFollowed(t *testing.T) {
	s, stream := rcl5Torn(t)
	w := &cl5RowWorld{t: t, s: s, stream: stream}
	rows := cl5RealRows(s.own(2), s.own(0))
	for _, r := range rows {
		if r.unread == "" {
			continue
		}
		lost := filepath.Join(w.root(2), "replica-lost-v3")
		r.put(t, lost, func(j record.OriginStream) string { return filepath.Dir(s.framePath(2, "replica-lost-v3", j, 1)) })
		counts, said := rcl6Counts(t, w)
		if counts {
			t.Errorf("row %d, %s: it counts", r.row, r.name)
		}
		if r.row == 7 {
			cl5Must(t, os.Rename(lost, filepath.Join(t.TempDir(), "kept")), os.Mkdir(lost, 0o700), os.RemoveAll(lost+"-elsewhere")) // the target of the link was made by the row
		} else { // the file that the refusal names
			_, name, _ := strings.Cut(said, "as a whole: ")
			name, _, _ = strings.Cut(name, ": ")
			cl5Must(t, os.Rename(filepath.Join(w.root(2), name), filepath.Join(t.TempDir(), "kept")))
		}
		if counts, said = rcl6Counts(t, w); counts || !strings.Contains(said, "once noted a loss, a doubt or a mark") {
			t.Errorf("row %d, %s: after the advice: counts %v: %s", r.row, r.name, counts, said)
		}
		if r.name == "the tree is an empty file" {
			s.restart(retentionServeOptions)
			s.stop()
			if counts, said = rcl6Counts(t, w); counts {
				t.Errorf("row 7 after the advice and a start: %s", said)
			}
		}
		cl5Must(t, os.RemoveAll(lost), os.RemoveAll(lost+"-elsewhere"))
	}
}

// Finding R1 (low): a link beside a real trace, whose name only begins with the trace's, is reported as the trace
// itself, "this is no directory", and the advice then takes the notes away. The disk stays out of every repair.
func TestRcl6bR1_ALinkWithALikeName(t *testing.T) {
	s, stream := rcl5Torn(t)
	w := &cl5RowWorld{t: t, s: s, stream: stream}
	lost := filepath.Join(w.root(2), "replica-lost-v3")
	cl5Must(t, os.Mkdir(lost, 0o700), os.Symlink("nowhere", lost+"-old"))
	counts, said := rcl6Counts(t, w)
	if counts {
		t.Fatal("it counts")
	}
	// Cured on cl5-traces: the entry whose look failed is named. The reviewer's form again.
	if strings.Contains(said, "as a whole: replica-lost-v3: this is no directory") {
		t.Errorf("the trace is a directory, and the link replica-lost-v3-old is in the way: %s", said)
	}
	if !strings.Contains(said, "as a whole: replica-lost-v3-old: ") || !strings.Contains(said, "move replica-lost-v3-old out of the journal root") || strings.Contains(said, "empty directory") {
		t.Errorf("the refusal does not name the link, or asks for more than to move it: %s", said)
	}
}
