package storagecrash

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	bolt "go.etcd.io/bbolt"

	"git.buetow.org/homelabfs/internal/failpoint"
	"git.buetow.org/homelabfs/internal/index"
	"git.buetow.org/homelabfs/internal/storage"
)

// tornCase is the torn entry of the damage plants: killed after the pwrite
// of command 19 (write f006 @1735 +5557 over 2613 bytes), its sums not
// updated, so block 0 keeps the bytes [0, 1735) and fails its sum. In
// lockstep, so the kept record names a floor by then (task db5).
var tornCase = crashCase{Hook: failpoint.StoragePayloadWritten, Nth: 4, Arm: armLive, Seed: 3, Ops: 140, Reuse: true, Trim: true, Lockstep: true}

// torn is a volume killed at tornCase: the model with the in-flight write
// applied (its frame is durable), the write, and its payload path.
type torn struct {
	v     volume
	model map[string][]byte
	w     op
	path  string
}

func tornVolume(t *testing.T) torn {
	t.Helper()
	v := format(t, t.TempDir())
	v.Reuse, v.Trim = true, true
	rep, err := crash(t, v, tornCase)
	if err != nil || !rep.killed || rep.inFlight < 0 {
		t.Fatalf("torn entry: killed %v, in flight %d, %v", rep.killed, rep.inFlight, err)
	}
	ops := tornCase.script()
	model, _, err := ackedModel(ops, rep)
	if err != nil {
		t.Fatal(err)
	}
	w := ops[rep.inFlight]
	if w.Kind != "write" || w.Off%storage.BlockSize == 0 {
		t.Fatalf("the torn entry's command is %v, want a write into a kept block", w)
	}
	w.applyTo(model)
	return torn{v: v, model: model, w: w, path: payloadHolding(t, v, w.Off, w.Data)}
}

// payloadHolding is the payload file of the latest workspace that holds
// data at off.
func payloadHolding(t *testing.T, v volume, off int64, data []byte) string {
	t.Helper()
	root := filepath.Join(workspaceDir(v.Base, latestWorkspace(v.Base)), "data", "objects")
	found := ""
	err := filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.Name() != "payload" {
			return err
		}
		raw, err := os.ReadFile(p)
		if err == nil && int64(len(raw)) >= off+int64(len(data)) && bytes.Equal(raw[off:off+int64(len(data))], data) {
			found = p
		}
		return err
	})
	if err != nil || found == "" {
		t.Fatalf("no payload holds the torn write: %v", err)
	}
	return found
}

// wantResidual is the D5 verdict: the volume opens, counts at least one
// acceptance, and reads back the model except in [lo, hi) of name, where
// at least one byte differs (the planted damage, merged unverified).
func wantResidual(t *testing.T, v volume, model map[string][]byte, name string, lo, hi int64) {
	t.Helper()
	n, err := reopenReuse(t, v, false)
	if err != nil {
		t.Fatalf("the residual did not open: %v", err)
	}
	defer n.close()
	if st := n.service.Reuse(); st.RedoUnverified < 1 {
		t.Fatalf("the residual was not counted: %+v", st)
	}
	got, err := n.snapshot()
	if err != nil {
		t.Fatal(err)
	}
	want := clone(model)
	g, w := got[name], want[name]
	delete(got, name)
	delete(want, name)
	if d := diff(got, want); d != "" {
		t.Fatalf("outside the planted file: %s", d)
	}
	if len(g) != len(w) {
		t.Fatalf("%s: %d bytes, want %d", name, len(g), len(w))
	}
	differs := false
	for o := range g {
		if g[o] != w[o] {
			if int64(o) < lo || int64(o) >= hi {
				t.Fatalf("%s differs at %d, outside the planted [%d, %d)", name, o, lo, hi)
			}
			differs = true
		}
	}
	if !differs {
		t.Fatalf("%s reads the model: the plant did not land", name)
	}
}

// TestS6bDamagePlants are the D rows of plan section 4 on a real killed
// volume: damage the merge rule must refuse with every file kept
// (wantRefused, D1, D3), and the residual it accepts and counts
// (wantResidual, D2's removed-then-extended and D5).
func TestS6bDamagePlants(t *testing.T) {
	// D1: the payload cut before pass 1; the redo write extends it again,
	// so its kept bytes lie at or above L0.
	t.Run("plant/cut-then-extended", func(t *testing.T) {
		t.Parallel()
		tv := tornVolume(t)
		if err := os.Truncate(tv.path, 1); err != nil {
			t.Fatal(err)
		}
		startRefusedKept(t, tv.v, "not below L0", tv.path)
	})
	// D3: the cut comes between passes: pass 1 wrote the bucket (L0),
	// then the file is cut below it; pass 2's Lpass is 1.
	t.Run("plant/cut-between-passes", func(t *testing.T) {
		t.Parallel()
		tv := tornVolume(t)
		if _, err := startOn(t, tv.v, nil, failAt(t, failpoint.RecoverL0Committed)); err == nil {
			t.Fatal("pass 1 was not cut")
		}
		if err := os.Truncate(tv.path, 1); err != nil {
			t.Fatal(err)
		}
		startRefusedKept(t, tv.v, "not below L0", tv.path)
	})
	// D5: bit rot inside the torn block's kept bytes, inside every length:
	// the rule cannot tell it from the torn write (Lemma 3 iv).
	t.Run("plant/bitrot-inside", func(t *testing.T) {
		t.Parallel()
		tv := tornVolume(t)
		raw, err := os.ReadFile(tv.path)
		if err != nil {
			t.Fatal(err)
		}
		writeAtPath(t, tv.path, 100, []byte{raw[100] ^ 0xff})
		wantResidual(t, tv.v, tv.model, tv.w.Name, 100, 101)
	})
	// D5: an outside cut and extend before pass 1 back to the same
	// length: the kept bytes from the cut on read as zeros; the bytes the
	// write covers come back from its frame.
	t.Run("plant/outside-cut-and-extend", func(t *testing.T) {
		t.Parallel()
		tv := tornVolume(t)
		info, err := os.Stat(tv.path)
		if err != nil {
			t.Fatal(err)
		}
		if err = os.Truncate(tv.path, 1000); err == nil {
			err = os.Truncate(tv.path, info.Size())
		}
		if err != nil {
			t.Fatal(err)
		}
		wantResidual(t, tv.v, tv.model, tv.w.Name, 1000, tv.w.Off)
	})
	// D2's removed-then-extended: the payload removed and recreated from
	// outside at its length, all zeros; inside every length, so by the
	// rule it is the D5 residual (the plan's table lists it as refused;
	// Lemma 3 iv decides: accepted and counted). The bytes the write
	// covers come back from its frame. A recreation shorter than the
	// kept bytes is refused (TestS6bRecreatePlants).
	t.Run("plant/removed-then-extended", func(t *testing.T) {
		t.Parallel()
		tv := tornVolume(t)
		info, err := os.Stat(tv.path)
		if err != nil {
			t.Fatal(err)
		}
		if err = os.Remove(tv.path); err == nil {
			err = os.WriteFile(tv.path, make([]byte, info.Size()), 0o600)
		}
		if err != nil {
			t.Fatal(err)
		}
		wantResidual(t, tv.v, tv.model, tv.w.Name, 0, tv.w.Off)
	})
}

// writeAtPath writes data at off into the file at path.
func writeAtPath(t *testing.T, path string, off int64, data []byte) {
	t.Helper()
	fh, err := os.OpenFile(path, os.O_RDWR, 0)
	if err == nil {
		_, err = fh.WriteAt(data, off)
		if e := fh.Close(); err == nil {
			err = e
		}
	}
	if err != nil {
		t.Fatal(err)
	}
}

// Offsets in the redo header (storage redo_l0.go encodeHeader).
const (
	hdrEpoch   = 4
	hdrEnd     = 44
	hdrCount   = 116
	hdrEntries = 124
)

// l0Volume is the torn volume after pass 1 was cut at its L0 commit: a
// complete bucket with the header, the L0 entries and the count.
func l0Volume(t *testing.T) torn {
	t.Helper()
	tv := tornVolume(t)
	if _, err := startOn(t, tv.v, nil, failAt(t, failpoint.RecoverL0Committed)); err == nil {
		t.Fatal("pass 1 was not cut")
	}
	return tv
}

// rewriteEntries applies fn to the bucket's L0 entries and puts them back
// with a header whose count and digest match (so the start meets the
// entries' damage, not a stale digest).
func rewriteEntries(t *testing.T, v volume, fn func(map[string][]byte)) {
	t.Helper()
	editIndex(t, v, func(w index.Writer) error {
		entries := map[string][]byte{}
		var header []byte
		err := w.Scan(index.Redo, nil, nil, 1<<30, func(k, val []byte) error {
			switch {
			case len(k) == 16:
				entries[string(k)] = append([]byte(nil), val...)
			case string(k) == "\x00header":
				header = append([]byte(nil), val...)
			}
			return nil
		})
		if err != nil || header == nil {
			return fmt.Errorf("bucket: header %x, %v", header, err)
		}
		before := map[string]bool{}
		for k := range entries {
			before[k] = true
		}
		fn(entries)
		keys := make([]string, 0, len(entries))
		for k := range entries {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		h := sha256.New()
		for _, k := range keys {
			h.Write([]byte(k))
			h.Write(entries[k])
			if err = w.Put(index.Redo, []byte(k), entries[k]); err != nil {
				return err
			}
		}
		for k := range before {
			if entries[k] == nil {
				if err = w.Delete(index.Redo, []byte(k)); err != nil {
					return err
				}
			}
		}
		binary.BigEndian.PutUint64(header[hdrCount:], uint64(len(entries)))
		copy(header[hdrEntries:], h.Sum(nil))
		return w.Put(index.Redo, []byte("\x00header"), header)
	})
}

// editHeader changes the header (resealed by the index).
func editHeader(t *testing.T, v volume, fn func([]byte)) {
	t.Helper()
	editIndex(t, v, func(w index.Writer) error {
		h, ok, err := w.Get(index.Redo, []byte("\x00header"))
		if err != nil || !ok {
			return fmt.Errorf("header %v: %v", ok, err)
		}
		h = append([]byte(nil), h...)
		fn(h)
		return w.Put(index.Redo, []byte("\x00header"), h)
	})
}

// TestS6bL0Plants are D4 on a real volume: the bucket corrupt, stale, for
// another suffix, incomplete, with an absent entry the plan neither
// creates nor reclaims, with a foreign acceptance record, or present
// without a floor. Each start refuses and keeps every file (index.db is
// the planted file); without a floor nothing was trimmed, so the refused
// reuse falls back to a rebuild in a new workspace. storage.TestRedoL0Reader covers the same rows on the
// codec.
func TestS6bL0Plants(t *testing.T) {
	plants := []struct {
		name, want string
		plant      func(t *testing.T, v volume)
	}{
		{"l0-crc", "corrupt", func(t *testing.T, v volume) {
			db, err := bolt.Open(indexPath(v, 0), 0o600, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = db.Close() }()
			err = db.Update(func(tx *bolt.Tx) error {
				b := tx.Bucket([]byte(index.Redo))
				if b == nil {
					return errors.New("no redo bucket")
				}
				cur := b.Cursor()
				k, val := cur.First()
				for ; k != nil && len(k) != 16; k, val = cur.Next() {
				}
				if k == nil {
					return errors.New("no L0 entry")
				}
				bad := append([]byte(nil), val...)
				bad[len(bad)-1] ^= 0xff // the CRC32C the index seals with
				return b.Put(append([]byte(nil), k...), bad)
			})
			if err != nil {
				t.Fatal(err)
			}
		}},
		{"l0-stale-epoch", "stale", func(t *testing.T, v volume) {
			editHeader(t, v, func(h []byte) { binary.BigEndian.PutUint64(h[hdrEpoch:], binary.BigEndian.Uint64(h[hdrEpoch:])-1) })
		}},
		{"l0-suffix-end", "suffix changed between attempts", func(t *testing.T, v volume) {
			editHeader(t, v, func(h []byte) { binary.BigEndian.PutUint64(h[hdrEnd:], binary.BigEndian.Uint64(h[hdrEnd:])-1) })
		}},
		{"l0-missing-entry", "incomplete", func(t *testing.T, v volume) {
			rewriteEntries(t, v, func(e map[string][]byte) {
				for k := range e {
					delete(e, k)
					return
				}
			})
		}},
		{"l0-extra-entry", "incomplete", func(t *testing.T, v volume) {
			rewriteEntries(t, v, func(e map[string][]byte) { e[strings.Repeat("\xee", 16)] = append([]byte{1}, make([]byte, 8)...) })
		}},
		{"l0-absent-uncreated", "missing payload", func(t *testing.T, v volume) {
			rewriteEntries(t, v, func(e map[string][]byte) {
				for k, val := range e {
					if val[0] == 1 {
						e[k] = make([]byte, 9) // absent, length 0
						return
					}
				}
			})
		}},
		{"l0-foreign-accept", "acceptance record corrupt", func(t *testing.T, v volume) {
			editIndex(t, v, func(w index.Writer) error {
				key := append(append([]byte{1}, bytes.Repeat([]byte{0xee}, 16)...), make([]byte, 8)...)
				h, _, err := w.Get(index.Redo, []byte("\x00header"))
				if err != nil || len(h) < hdrEpoch+8 {
					return fmt.Errorf("header %x: %v", h, err)
				}
				val := append(binary.BigEndian.AppendUint32([]byte{'T'}, 1), h[hdrEpoch:hdrEpoch+8]...)
				if err = w.Put(index.Redo, key, val); err != nil {
					return err
				}
				c, _, err := w.Get(index.Redo, []byte("\x03count"))
				if err != nil || len(c) != 8 {
					return fmt.Errorf("count %x: %v", c, err)
				}
				return w.Put(index.Redo, []byte("\x03count"), binary.BigEndian.AppendUint64(nil, binary.BigEndian.Uint64(c)+1))
			})
		}},
	}
	for _, p := range plants {
		t.Run("plant/"+p.name, func(t *testing.T) {
			t.Parallel()
			tv := l0Volume(t)
			p.plant(t, tv.v)
			startRefusedKept(t, tv.v, p.want, indexPath(tv.v, 0))
		})
	}
	// The bucket of a floored volume planted into a volume whose kept
	// record names no floor (killed before the first floor).
	t.Run("plant/l0-without-floor", func(t *testing.T) {
		t.Parallel()
		tv := l0Volume(t)
		rec, present, err := redoBucket(indexPath(tv.v, 0))
		if err != nil || !present {
			t.Fatalf("no bucket: %v", err)
		}
		early := format(t, t.TempDir())
		early.Reuse, early.Trim = true, true
		c := crashCase{Hook: failpoint.ApplyBeforeApply, Nth: 5, Arm: armLive, Seed: 1, Ops: 120, Reuse: true, Trim: true}
		if rep, err := crash(t, early, c); err != nil || !rep.killed {
			t.Fatalf("early kill: %v, %v", rep.killed, err)
		}
		if g, err := readGuard(indexPath(early, 0)); err != nil || storage.MarkSequence(g.record.Floor) != 0 {
			t.Fatalf("the early volume has a floor: %v, %v", g, err)
		}
		editIndex(t, early, func(w index.Writer) error {
			for k, val := range rec {
				if err := w.Put(index.Redo, []byte(k), val); err != nil {
					return err
				}
			}
			return nil
		})
		// With no floor nothing was trimmed: the refused reuse falls back
		// to a rebuild from genesis in a new workspace (S5), and the kept
		// workspace stays as it was.
		k := latestWorkspace(early.Base)
		kept := fileTree(t, workspaceDir(early.Base, k))
		n := attach(t, early, nil)
		defer n.close()
		n.v.Reuse = true
		if err := n.start(0); err != nil {
			t.Fatalf("the fallback did not open: %v", err)
		}
		st := n.service.Reuse()
		if st.Reused || st.Fallbacks != 1 || !strings.Contains(st.Refused, "names no floor") {
			t.Fatalf("reuse %+v, want refused (names no floor) and one fallback", st)
		}
		if latestWorkspace(early.Base) != k+1 {
			t.Fatalf("workspaces %d -> %d", k, latestWorkspace(early.Base))
		}
		if d := diff(fileTreeBytes(kept), fileTreeBytes(fileTree(t, workspaceDir(early.Base, k)))); d != "" {
			t.Fatalf("the refused workspace changed: %s", d)
		}
	})
}

// fileTreeBytes adapts a fileTree for diff.
func fileTreeBytes(m map[string]string) map[string][]byte {
	out := make(map[string][]byte, len(m))
	for k, v := range m {
		out[k] = []byte(v)
	}
	return out
}
