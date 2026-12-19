package storage

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/index"
)

// tornFixture commits three floored records over x (100 bytes: the
// commits' byte at 0, then "A"s, all with sums), builds the redo op w
// (op), and reopens after plant changed x's payload file (a
// killed run's torn state). It returns the reopened store and w.
func tornFixture(t *testing.T, op func(*fixture) Operation, plant func(path string)) (*fixture, *Store, Operation) {
	t.Helper()
	f := reuseOSFixture(t)
	f.config.Trim, f.store.config.Trim = true, true
	x := objectID(20)
	f.apply(f.create("a", fsapi.Regular, x))
	f.apply(f.write(x, 0, bytes.Repeat([]byte("A"), 100)))
	for k := uint64(1); k <= 3; k++ {
		commitAt(t, f, 10*k, 10*k+5, k+2)
	}
	w := op(f)
	if err := f.store.Abandon(); err != nil {
		t.Fatal(err)
	}
	plant(filepath.Join(f.dataDir, objectPath(x), "payload"))
	s, rec, err := Reopen(t.Context(), f.data, f.journal, f.config, f.position())
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	if MarkSequence(rec.Floor) == 0 {
		t.Fatal("kept record names no floor")
	}
	return f, s, w
}

// writeAt writes data at off into the file at path (a killed run's pwrite
// with no sum after it).
func writeAt(t *testing.T, path string, off int64, data []byte) {
	t.Helper()
	fh, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = fh.Close() }()
	if _, err = fh.WriteAt(data, off); err != nil {
		t.Fatal(err)
	}
}

// TestRedoMergeRule (S6b commit 7, plan section 1 "Merge rule"): a block
// that fails its sums in a floored redo is accepted only when every kept
// byte is below L0, Lpass and this pass's cut (clause T) or a later
// applied op discards it (clause D); the gap merges as zeros; each
// acceptance is a record with the running count, in the sums' Update.
// The cut rows (E3) redo a Truncate the killed run cut short between
// f.Truncate and its sums: the file at the new size, the old sum.
func TestRedoMergeRule(t *testing.T) {
	x := objectID(20)
	const at = 36
	torn := func(path string) { writeAt(t, path, 50, bytes.Repeat([]byte("B"), 10)) }
	cases := []struct {
		name   string
		off    int64
		plant  func(string)
		object PlanObject
		cut    int64 // this pass's cut of x before the op (0: none)
		cutTo  int64 // the op is a Truncate to this size (0: the write)
		want   string
		clause byte
		read   []byte // x after the write (nil: not checked)
	}{
		{name: "E1 torn write, T", off: 50, plant: torn, object: PlanObject{Create: -1, Reclaim: -1}, clause: ClauseT,
			read: append(append([]byte{35}, bytes.Repeat([]byte("A"), 49)...), append(bytes.Repeat([]byte("B"), 10), bytes.Repeat([]byte("A"), 40)...)...)},
		{name: "D1 cut before pass 1", off: 50, plant: func(p string) { torn(p); _ = os.Truncate(p, 30) },
			object: PlanObject{Create: -1, Reclaim: -1}, want: "not below L0"},
		{name: "D by a later Truncate", off: 50, plant: func(p string) { torn(p); _ = os.Truncate(p, 30) },
			object: PlanObject{Create: -1, Reclaim: -1, Truncates: []PlanTruncate{{Op: at + 1, Size: 30}}}, clause: ClauseD},
		{name: "D by an earlier Truncate refused", off: 50, plant: func(p string) { torn(p); _ = os.Truncate(p, 30) },
			object: PlanObject{Create: -1, Reclaim: -1, Truncates: []PlanTruncate{{Op: at - 1, Size: 30}}}, want: "not below L0"},
		{name: "D by a later Reclaim", off: 50, plant: func(p string) { torn(p); _ = os.Truncate(p, 30) },
			object: PlanObject{Create: -1, Reclaim: at + 2}, clause: ClauseD},
		{name: "T3 this pass's cut", off: 50, plant: torn, object: PlanObject{Create: -1, Reclaim: -1}, cut: 40, want: "not below L0"},
		{name: "R5 gap as zeros", off: 150, plant: func(p string) { writeAt(t, p, 100, bytes.Repeat([]byte("Z"), 50)) },
			object: PlanObject{Create: -1, Reclaim: -1}, clause: ClauseT,
			read: append(append(append([]byte{35}, bytes.Repeat([]byte("A"), 99)...), make([]byte, 50)...), bytes.Repeat([]byte("B"), 10)...)},
		{name: "E3 cut with the old sum, T", cutTo: 30, plant: func(p string) { _ = os.Truncate(p, 30) },
			object: PlanObject{Create: -1, Reclaim: -1}, clause: ClauseT, read: append([]byte{35}, bytes.Repeat([]byte("A"), 29)...)},
		{name: "E3 cut above this pass's cut", cutTo: 30, plant: func(p string) { _ = os.Truncate(p, 30) },
			object: PlanObject{Create: -1, Reclaim: -1}, cut: 20, want: "not below L0"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			op := func(f *fixture) Operation { return f.write(x, c.off, bytes.Repeat([]byte("B"), 10)) }
			if c.cutTo != 0 {
				op = func(f *fixture) Operation { return f.truncate(x, c.cutTo) }
			}
			f, s, w := tornFixture(t, op, c.plant)
			o := c.object
			plan := RedoPlan{Frames: 3, End: RedoEnd{Sequence: at + 2}, Objects: map[fsapi.ObjectID]*PlanObject{x: &o}}
			if err := s.BeginRedo(t.Context(), plan); err != nil {
				t.Fatalf("begin redo: %v", err)
			}
			if c.cut != 0 {
				s.rd.cut = map[[16]byte]int64{x.Allocation: c.cut}
			}
			err := s.ApplyAt(t.Context(), w, journalMark(f, at, 5))
			if c.want != "" {
				if !errors.Is(err, ErrIntegrity) || !strings.Contains(err.Error(), c.want) {
					t.Fatalf("got %v, want a refusal %q", err, c.want)
				}
				if n := redoRecords(t, s); n != 0 {
					t.Fatalf("a refused merge left %d acceptance records", n)
				}
				return
			}
			if err != nil {
				t.Fatalf("redo write: %v", err)
			}
			var clause byte
			var count []byte
			err = s.idx.View(func(r index.Reader) error {
				v, _, e := r.Get(index.Redo, acceptKey(x, 0))
				if len(v) > 0 {
					clause = v[0]
				}
				if e == nil {
					count, _, e = r.Get(index.Redo, redoCountKey)
				}
				return e
			})
			if err != nil || clause != c.clause || !bytes.Equal(count, epochValue(1)) || redoRecords(t, s) != 1 {
				t.Fatalf("acceptance record: clause %q, count %x, %d records, %v (want %q)", clause, count, redoRecords(t, s), err, c.clause)
			}
			if u := s.RedoUnverified(); u.Total != 1 || len(u.Records) != 1 {
				t.Fatalf("report %+v", u)
			}
			if c.read != nil {
				got := make([]byte, len(c.read)+1)
				n, err := s.Read(t.Context(), x, got, 0)
				if err != nil && !errors.Is(err, io.EOF) || !bytes.Equal(got[:n], c.read) {
					t.Fatalf("read %q, %v", got[:n], err)
				}
			}
		})
	}
}

// redoRecords counts the acceptance records in the redo bucket.
func redoRecords(t *testing.T, s *Store) int {
	t.Helper()
	n := 0
	err := s.idx.View(func(r index.Reader) error {
		return r.Scan(index.Redo, []byte{1}, nil, maxInt, func(_, _ []byte) error { n++; return nil })
	})
	if err != nil {
		t.Fatal(err)
	}
	return n
}
