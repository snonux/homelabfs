package daemoncli

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/tornwitness"
)

// The rows of docs/spec/Checkpoints-W3-noted-disks.md on a real journal root, asked with the
// real commands (REVIEW-cl5-6.md, Q4: row 7 was in the table and in no test, and the product
// took it for a healthy disk). TestCl5AllRows asks the scan on a simulated disk; this one asks
// what the product gives: the witness of a node whose root holds the row, the plan that asks
// that node, and the plan of a node that holds the row itself.

// cl5RealRow is one row of the table. put makes it below lost, the path of replica-lost-v3 in
// a journal root that has none; note is where the note of journal s belongs.
type cl5RealRow struct {
	name   string
	row    int
	put    func(t *testing.T, lost string, note func(s record.OriginStream) string)
	unread string // the disk cannot be read, and the refusal says this; else the witness has the trace
	counts bool   // row 1 alone
}

func cl5Must(t *testing.T, errs ...error) {
	t.Helper()
	if err := errors.Join(errs...); err != nil {
		t.Fatal(err)
	}
}

// cl5RealRows gives the rows. own is a journal of the node that holds the row, other one of another node.
func cl5RealRows(own, other record.OriginStream) []cl5RealRow {
	whole := func(t *testing.T, note func(record.OriginStream) string, s record.OriginStream) {
		cl5Must(t, os.MkdirAll(note(s), 0o700), os.WriteFile(filepath.Join(note(s), "lost"), []byte("why\n"), 0o600))
	}
	mark := func(t *testing.T) []byte {
		raw, err := tornwitness.ShortMark{Journal: tornwitness.StreamText(own), EndsAt: 1, Made: "2026-12-25T00:00:00Z", Starts: "1-" + strings.Repeat("0", 64), Why: "a test"}.Encode()
		cl5Must(t, err)
		return raw
	}
	const moveMark, emptyDir = "move that file out of the journal root", "make an empty directory replica-lost-v3 in its place"
	return []cl5RealRow{
		{name: "nothing", row: 1, counts: true, put: func(*testing.T, string, func(record.OriginStream) string) {}},
		{name: "the empty directory", row: 2, put: func(t *testing.T, lost string, _ func(record.OriginStream) string) { cl5Must(t, os.Mkdir(lost, 0o700)) }},
		{name: "a whole note of a copy", row: 3, put: func(t *testing.T, _ string, note func(record.OriginStream) string) { whole(t, note, other) }},
		{name: "a whole note of an own journal", row: 3, put: func(t *testing.T, _ string, note func(record.OriginStream) string) { whole(t, note, own) }},
		{name: "a note as a temporary file only", row: 3, put: func(t *testing.T, _ string, note func(record.OriginStream) string) {
			cl5Must(t, os.MkdirAll(note(other), 0o700), os.WriteFile(filepath.Join(note(other), "tmp-1"), nil, 0o600))
		}},
		{name: "a note as an empty directory", row: 3, put: func(t *testing.T, _ string, note func(record.OriginStream) string) {
			cl5Must(t, os.MkdirAll(note(own), 0o700))
		}},
		{name: "directories that lead to no note", row: 2, put: func(t *testing.T, lost string, _ func(record.OriginStream) string) {
			cl5Must(t, os.MkdirAll(filepath.Join(lost, "40000000-0000-0000-0000-000000000001"), 0o700))
		}},
		{name: "notes and a whole mark", row: 4, put: func(t *testing.T, _ string, note func(record.OriginStream) string) {
			whole(t, note, own)
			whole(t, note, other)
			cl5Must(t, os.WriteFile(filepath.Join(note(own), "short"), mark(t), 0o600))
		}},
		{name: "half a mark", row: 5, unread: moveMark, put: func(t *testing.T, _ string, note func(record.OriginStream) string) {
			whole(t, note, own)
			cl5Must(t, os.WriteFile(filepath.Join(note(own), "short"), mark(t)[:40], 0o600))
		}},
		{name: "a file where a note's directory belongs", row: 6, unread: "replica-lost-v3", put: func(t *testing.T, _ string, note func(record.OriginStream) string) {
			cl5Must(t, os.MkdirAll(filepath.Dir(note(other)), 0o700), os.WriteFile(note(other), nil, 0o600))
		}},
		{name: "a file that is no note", row: 6, unread: "replica-lost-v3", put: func(t *testing.T, lost string, _ func(record.OriginStream) string) {
			cl5Must(t, os.Mkdir(lost, 0o700), os.WriteFile(filepath.Join(lost, "noted-own"), []byte("x"), 0o600))
		}},
		{name: "the tree is an empty file", row: 7, unread: emptyDir, put: func(t *testing.T, lost string, _ func(record.OriginStream) string) {
			cl5Must(t, os.WriteFile(lost, nil, 0o600))
		}},
		{name: "the tree is a file with bytes", row: 7, unread: emptyDir, put: func(t *testing.T, lost string, _ func(record.OriginStream) string) {
			cl5Must(t, os.WriteFile(lost, []byte("in the way\n"), 0o600))
		}},
		{name: "the tree is a link to an empty directory", row: 7, unread: emptyDir, put: func(t *testing.T, lost string, _ func(record.OriginStream) string) {
			cl5Must(t, os.Mkdir(lost+"-elsewhere", 0o700), os.Symlink(lost+"-elsewhere", lost))
		}},
		{name: "the tree is a link to nothing", row: 7, unread: emptyDir, put: func(t *testing.T, lost string, _ func(record.OriginStream) string) {
			cl5Must(t, os.Symlink(lost+"-nowhere", lost))
		}},
	}
}

// cl5RowWorld is the cluster of the rows: B's journal ends in half of frame 6, and no disk
// ever noted anything.
type cl5RowWorld struct {
	t      *testing.T
	s      *catchUpCluster
	stream record.OriginStream
}

func (w *cl5RowWorld) root(m int) string {
	return filepath.Join(w.s.configs[m].ControlDir, "normal-journal")
}

// with puts the row into node m's root, asks, and takes it away again.
func (w *cl5RowWorld) with(m int, r cl5RealRow, ask func()) {
	w.t.Helper()
	lost := filepath.Join(w.root(m), "replica-lost-v3")
	if _, err := os.Lstat(lost); !errors.Is(err, os.ErrNotExist) {
		w.t.Fatalf("the root of node %d has a trace before the row is put: %v", m, err)
	}
	note := func(s record.OriginStream) string {
		return filepath.Dir(w.s.framePath(m, "replica-lost-v3", s, 1))
	}
	r.put(w.t, lost, note)
	ask()
	cl5Must(w.t, os.RemoveAll(lost), os.RemoveAll(lost+"-elsewhere"))
}

// asWitness: node 2 holds the row. Its witness, and the plan of B that asks it.
func (w *cl5RowWorld) asWitness(r cl5RealRow) {
	t, s := w.t, w.s
	out, err := s.command(2, "journal-witness", s.ask(w.stream, 6)...)
	if r.unread != "" {
		if err == nil || !strings.Contains(err.Error(), "cannot be read") || !strings.Contains(err.Error(), r.unread) {
			t.Errorf("row %d, %s: the witness of a disk that cannot be read: %v\n%s", r.row, r.name, err, out)
		}
		of0, _ := s.witness(0, w.stream, 6)
		if out, err := s.command(1, "journal-repair-tail", "--journal", w.stream.Journal.String(), "--witness", of0); err == nil {
			t.Errorf("row %d, %s: a plan without the word of that node:\n%s", r.row, r.name, out)
		}
		return
	}
	if err != nil {
		t.Errorf("row %d, %s: no witness: %v", r.row, r.name, err)
		return
	}
	got, err := tornwitness.DecodeWitness([]byte(out))
	cl5Must(t, err)
	if (got.Disk.Trace == "") != r.counts || (got.Disk.Unproved() == "") != r.counts || (len(got.Disk.Marked) > 0) != (r.row == 4) {
		t.Errorf("row %d, %s: the witness says trace %q, marked %d", r.row, r.name, got.Disk.Trace, len(got.Disk.Marked))
	}
	planned, said := s.cl5Repair(1, w.stream, 6, false)
	if planned != r.counts {
		t.Errorf("row %d, %s on a witness: planned %v:\n%s", r.row, r.name, planned, said)
	}
	if !planned && (!strings.Contains(said, "once noted a loss, a doubt or a mark") || !strings.Contains(said, "What to do")) {
		t.Errorf("row %d, %s on a witness: the refusal:\n%s", r.row, r.name, said)
	}
}

// asOrigin: B itself holds the row, and the others are clean.
func (w *cl5RowWorld) asOrigin(r cl5RealRow) {
	t, s := w.t, w.s
	args := []string{"--journal", w.stream.Journal.String()}
	for _, m := range []int{0, 2} {
		file, _ := s.witness(m, w.stream, 6)
		args = append(args, "--witness", file)
	}
	out, err := s.command(1, "journal-repair-tail", args...)
	if (err == nil) != r.counts {
		t.Errorf("row %d, %s on the origin: %v\n%s", r.row, r.name, err, out)
	}
	if want := r.unread; err != nil && want != "" && !strings.Contains(err.Error(), want) {
		t.Errorf("row %d, %s on the origin: the refusal does not say %q: %v", r.row, r.name, want, err)
	}
	if err != nil && r.unread == "" && !strings.Contains(err.Error(), "once noted a loss, a doubt or a mark") {
		t.Errorf("row %d, %s on the origin: the refusal: %v", r.row, r.name, err)
	}
}

func TestCl5EachRowOnARealDirectory(t *testing.T) {
	s, stream := rcl5Torn(t)
	w := &cl5RowWorld{t: t, s: s, stream: stream}
	rows := map[int]bool{}
	for _, r := range cl5RealRows(s.own(2), s.own(0)) {
		rows[r.row] = true
		w.with(2, r, func() { w.asWitness(r) })
	}
	for _, r := range cl5RealRows(s.own(1), s.own(0)) {
		w.with(1, r, func() { w.asOrigin(r) })
	}
	for row := 1; row <= 7; row++ {
		if !rows[row] {
			t.Errorf("row %d of the table is not made", row)
		}
	}
	if _, err := os.Stat(s.framePath(1, "origin-v3", stream, 6)); err != nil {
		t.Fatal("the cut frame is gone:", err)
	}
}
