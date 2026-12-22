package storage

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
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
	x := commitObject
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
	x := commitObject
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
			// The redo commit's Meta value agrees with the live count.
			raw, err := s.lastRedoValue(99)
			if err != nil {
				t.Fatal(err)
			}
			if l, ok := decodeLastRedo(raw); !ok || l.Total != 1 {
				t.Fatalf("last redo value %+v, want total 1", l)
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
		return r.Scan(index.Redo, []byte{1}, nil, maxInt, func(k, _ []byte) error {
			if len(k) == acceptKeyLen {
				n++
			}
			return nil
		})
	})
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// TestLastRedoCountsAcceptancesOnly (m65 review 2, B1): the redo commit's
// Meta value totals and hashes the acceptance records and no other record of
// the bucket, whatever byte an L0 entry's allocation starts with (0 to 3 are
// the first bytes of the bucket's other keys), as loadRedo reads them.
func TestLastRedoCountsAcceptancesOnly(t *testing.T) {
	for b := byte(0); b <= 4; b++ {
		for _, accepted := range []int{0, 1, 2} {
			t.Run(fmt.Sprintf("first byte %d, %d accepted", b, accepted), func(t *testing.T) {
				x, y := objectID(20), objectID(firstByte(b, 21))
				f := newRedoFixture()
				f.entries = map[[16]byte]L0Entry{x.Allocation: {Present: true, Length: 8192}, y.Allocation: {Present: true, Length: 4096}}
				f.accepts = map[string]acceptance{}
				h := sha256.New()
				// In key order: x's allocation is below y's.
				for _, k := range [][]byte{acceptKey(x, 1), acceptKey(y, 0)}[:accepted] {
					a := acceptance{ClauseT, 1, 7}
					f.accepts[string(k)] = a
					h.Write(k)
					h.Write(encodeAccept(a))
				}
				f.count = uint64(accepted)
				m := f.write(t, nil)
				s := &Store{idx: m}
				s.rd.epoch = 7
				raw, err := s.lastRedoValue(8)
				if err != nil {
					t.Fatal(err)
				}
				l, ok := decodeLastRedo(raw)
				if !ok || l.Epoch != 8 || l.From != 7 {
					t.Fatalf("value %x", raw)
				}
				if l.Total != uint64(accepted) {
					t.Errorf("Total %d, want %d", l.Total, accepted)
				}
				if !bytes.Equal(l.Digest[:], h.Sum(nil)) {
					t.Errorf("Digest %x, want %x", l.Digest, h.Sum(nil))
				}
				var st redoState
				if err = m.View(func(r index.Reader) (e error) { st, e = loadRedo(r); return }); err != nil {
					t.Fatal(err)
				}
				if len(st.entries) != 2 || len(st.accepts) != accepted {
					t.Errorf("loadRedo: %d entries, %d acceptances", len(st.entries), len(st.accepts))
				}
			})
		}
	}
}

// TestRedoRefusesMismatchAboveThisPassCut is T4 (plan section 4): within
// one pass, a Truncate cuts x to 40 (cut_i = 40), a write extends it, and
// a mismatch then shows at 45, at or above this pass's cut: no kill
// explains it (this pass dropped those sums), so a later write's merge
// refuses although the byte is below L0 and Lpass. The afterWrite hook
// plants it mid-pass.
func TestRedoRefusesMismatchAboveThisPassCut(t *testing.T) {
	x := commitObject
	const at = 36
	f, s, cut := tornFixture(t, func(f *fixture) Operation { return f.truncate(x, 40) }, func(string) {})
	o := PlanObject{Create: -1, Reclaim: -1, Truncates: []PlanTruncate{{Op: at, Size: 40}}}
	plan := RedoPlan{Frames: 3, End: RedoEnd{Sequence: at + 2}, Objects: map[fsapi.ObjectID]*PlanObject{x: &o}}
	if err := s.BeginRedo(t.Context(), plan); err != nil {
		t.Fatalf("begin redo: %v", err)
	}
	path := filepath.Join(f.dataDir, objectPath(x), "payload")
	s.hooks.afterWrite = func(fsapi.ObjectID) {
		s.hooks.afterWrite = nil
		writeAt(t, path, 45, []byte{0xff})
	}
	// Each later op is built on the reopened store's state.
	f.store = s
	for k, build := range []func() Operation{
		func() Operation { return cut },
		func() Operation { return f.write(x, 50, bytes.Repeat([]byte("B"), 10)) },
	} {
		if err := s.ApplyAt(t.Context(), build(), journalMark(f, at+uint64(k), 5)); err != nil {
			t.Fatalf("redo op %d: %v", k, err)
		}
	}
	err := s.ApplyAt(t.Context(), f.write(x, 0, bytes.Repeat([]byte("C"), 5)), journalMark(f, at+2, 5))
	if !errors.Is(err, ErrIntegrity) || !strings.Contains(err.Error(), "this pass's cut (40)") {
		t.Fatalf("got %v, want a refusal at this pass's cut", err)
	}
	if n := redoRecords(t, s); n != 0 {
		t.Fatalf("a refused merge left %d acceptance records", n)
	}
}

// TestRedoMergeLemma3Plants are the plants of Lemma 3 (ii) and (iii): a
// durable sum ahead of the payload bytes (the killed run's sums landed,
// its pwrite did not), and a half-written block inside the op's range
// (the pwrite landed in part). Both open: the merge accepts the block by
// T and writes it whole from the kept bytes and the op's data.
func TestRedoMergeLemma3Plants(t *testing.T) {
	x := commitObject
	const at = 36
	want := append(append([]byte{35}, bytes.Repeat([]byte("A"), 49)...), append(bytes.Repeat([]byte("B"), 10), bytes.Repeat([]byte("A"), 40)...)...)
	plants := map[string]struct {
		ahead bool
		plant func(path string)
	}{
		"ii sum ahead of the payload": {ahead: true, plant: func(p string) { writeAt(t, p, 50, bytes.Repeat([]byte("A"), 10)) }},
		"iii half-written block":      {plant: func(p string) { writeAt(t, p, 50, bytes.Repeat([]byte("B"), 5)) }},
	}
	for name, c := range plants {
		t.Run(name, func(t *testing.T) {
			f, s, w := tornFixture(t, func(f *fixture) Operation {
				w := f.write(x, 50, bytes.Repeat([]byte("B"), 10))
				if c.ahead {
					// The killed run applied w: its sums are in the
					// index (written straight, K18); the plant then
					// puts the payload's old bytes back.
					if err := f.store.ApplyAt(f.t.Context(), w, journalMark(f, at, 5)); err != nil {
						f.t.Fatal(err)
					}
				}
				return w
			}, c.plant)
			o := PlanObject{Create: -1, Reclaim: -1}
			plan := RedoPlan{Frames: 3, End: RedoEnd{Sequence: at + 2}, Objects: map[fsapi.ObjectID]*PlanObject{x: &o}}
			if err := s.BeginRedo(t.Context(), plan); err != nil {
				t.Fatalf("begin redo: %v", err)
			}
			if err := s.ApplyAt(t.Context(), w, journalMark(f, at, 5)); err != nil {
				t.Fatalf("redo write: %v", err)
			}
			if u := s.RedoUnverified(); u.Total != 1 {
				t.Fatalf("report %+v, want one acceptance", u)
			}
			got := make([]byte, len(want)+1)
			n, err := s.Read(t.Context(), x, got, 0)
			if err != nil && !errors.Is(err, io.EOF) || !bytes.Equal(got[:n], want) {
				t.Fatalf("read %q, %v", got[:n], err)
			}
		})
	}
}

// TestRedoUsesTheDurableL0 is Lemma 2 (R3, mutant M-a; plan section 5,
// CutExtendedKilledRedo): x has 2 blocks at P and its payload is cut to 4106
// bytes outside the store. Pass 1 redoes a write at the old end, which grows
// the file over the loss and keeps no byte, and is killed. Pass 2 then has
// Lpass 8202 over the bucket's L0 of 4106, and its write into block 1 keeps
// lost bytes: below Lpass, not below the durable L0, so it is refused.
// Taking L0 again at pass 2 would accept them.
func TestRedoUsesTheDurableL0(t *testing.T) {
	const at = 46
	x := commitObject
	f, s, grow := tornFixture(t, func(f *fixture) Operation {
		f.apply(f.write(x, 0, bytes.Repeat([]byte("A"), 2*BlockSize)))
		commitAt(t, f, 40, 45, 7)
		return f.write(x, 2*BlockSize, bytes.Repeat([]byte("E"), 10))
	}, func(p string) {
		if err := os.Truncate(p, BlockSize+10); err != nil {
			t.Fatal(err)
		}
	})
	s2 := secondPass(t, f, s, grow, at, 7, func(string) {})
	err := s2.ApplyAt(t.Context(), f.write(x, 2*BlockSize-10, bytes.Repeat([]byte("C"), 5)), journalMark(f, at+1, 7))
	if !errors.Is(err, ErrIntegrity) || !strings.Contains(err.Error(), "not below L0, Lpass and this pass's cut (4106)") {
		t.Fatalf("got %v, want a refusal at the durable L0", err)
	}
}

// TestRedoGapWriteRepairsItsGap (task db5): a byte damaged between two
// passes in the gap below a redone write past the end is not kept: the redo
// resets the gap to the journal's zeros. (Before, a later write into its
// block met it and was refused.)
func TestRedoGapWriteRepairsItsGap(t *testing.T) {
	const at = 36
	x := commitObject
	f, s, grow := tornFixture(t, func(f *fixture) Operation { return f.write(x, BlockSize, bytes.Repeat([]byte("E"), 10)) }, func(string) {})
	s2 := secondPass(t, f, s, grow, at, 5, func(p string) { writeAt(t, p, 150, []byte{0xff}) })
	if err := s2.ApplyAt(t.Context(), f.write(x, 0, bytes.Repeat([]byte("C"), 5)), journalMark(f, at+1, 5)); err != nil {
		t.Fatal(err)
	}
	want := make([]byte, BlockSize+10)
	copy(want, bytes.Repeat([]byte("A"), 100))
	copy(want, "CCCCC")
	copy(want[BlockSize:], "EEEEEEEEEE")
	got := make([]byte, len(want)+1)
	n, err := s2.Read(t.Context(), x, got, 0)
	if err != nil && !errors.Is(err, io.EOF) || !bytes.Equal(got[:n], want) {
		t.Fatalf("read %d bytes, want %d of the journal's state: %v", n, len(want), err)
	}
}

// secondPass redoes op in s as pass 1, kills it there, plants, and redoes op
// again in pass 2. The suffix has three frames from at on and no Truncate.
// f builds later ops on the returned store.
func secondPass(t *testing.T, f *fixture, s *Store, op Operation, at, slots uint64, plant func(path string)) *Store {
	t.Helper()
	x := commitObject
	o := PlanObject{Create: -1, Reclaim: -1}
	plan := RedoPlan{Frames: 3, End: RedoEnd{Sequence: at + 2}, Objects: map[fsapi.ObjectID]*PlanObject{x: &o}}
	pass := func(n int, s *Store) {
		if err := s.BeginRedo(t.Context(), plan); err != nil {
			t.Fatalf("pass %d: %v", n, err)
		}
		if err := s.ApplyAt(t.Context(), op, journalMark(f, at, slots)); err != nil {
			t.Fatalf("pass %d write: %v", n, err)
		}
	}
	pass(1, s)
	if err := s.Abandon(); err != nil { // the kill after pass 1's write
		t.Fatal(err)
	}
	plant(filepath.Join(f.dataDir, objectPath(x), "payload"))
	s2, _, err := Reopen(t.Context(), f.data, f.journal, f.config, f.position())
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	t.Cleanup(func() { _ = s2.Close() })
	pass(2, s2)
	f.store = s2
	return s2
}

// TestRedoMergeDropsBytesAboveTheSize is rule 3 for a write that leaves no
// gap (mutant M-c; a write past the end resets its gap before the merge,
// task db5): the torn block also holds a later op's bytes at 200, above x's
// 100. The merge takes them as zeros, not from the file.
func TestRedoMergeDropsBytesAboveTheSize(t *testing.T) {
	const at = 36
	x := commitObject
	f, s, w := tornFixture(t, func(f *fixture) Operation { return f.write(x, 50, bytes.Repeat([]byte("B"), 10)) }, func(p string) {
		writeAt(t, p, 200, bytes.Repeat([]byte("Z"), 10))
	})
	o := PlanObject{Create: -1, Reclaim: -1}
	plan := RedoPlan{Frames: 1, End: RedoEnd{Sequence: at}, Objects: map[fsapi.ObjectID]*PlanObject{x: &o}}
	if err := s.BeginRedo(t.Context(), plan); err != nil {
		t.Fatal(err)
	}
	if err := s.ApplyAt(t.Context(), w, journalMark(f, at, 5)); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(f.dataDir, objectPath(x), "payload"))
	if err != nil || len(raw) != 210 || !bytes.Equal(raw[100:], make([]byte, 110)) {
		t.Fatalf("payload of %d bytes keeps bytes above the size: %q, %v", len(raw), raw[min(100, len(raw)):], err)
	}
}
