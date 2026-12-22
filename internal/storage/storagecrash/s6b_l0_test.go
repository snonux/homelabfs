package storagecrash

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/failpoint"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/index"
	"git.buetow.org/homelabfs/internal/storage"
)

// Storage step S6b commit 5 (task m65; plan sections 2 and 4, P1-P4, F1,
// R1, R2, R4, K0-K3): the durable L0, written once per epoch, raised per
// pass, deleted with record P+1.

// redoBucket is the redo bucket of an index file (on a copy): every
// record by key. present is false when there is none.
func redoBucket(path string) (records map[string][]byte, present bool, err error) {
	records = map[string][]byte{}
	err = readIndexCopy(path, index.V2, func(ix index.Index) error {
		return ix.View(func(r index.Reader) error {
			return r.Scan(index.Redo, nil, nil, 1<<30, func(k, v []byte) error {
				records[string(k)] = v
				present = true
				return nil
			})
		})
	})
	return records, present, err
}

// redoPass is the bucket's pass counter.
func redoPass(records map[string][]byte) uint32 {
	v := records["\x02pass"]
	if len(v) != 4 {
		return 0
	}
	return binary.BigEndian.Uint32(v)
}

// noBucket requires no redo bucket in the latest workspace.
func noBucket(v volume, _ int) error {
	_, present, err := redoBucket(indexPath(v, 0))
	if err == nil && present {
		err = errors.New("a redo bucket is present")
	}
	return err
}

// bucketAt returns a check that, after the last child, the bucket is
// complete (header, entries, count) with the pass counter at pass.
func bucketAt(pass uint32, last int) func(volume, int) error {
	return func(v volume, child int) error {
		if child != last {
			return nil
		}
		rec, present, err := redoBucket(indexPath(v, 0))
		switch {
		case err != nil:
			return err
		case !present || rec["\x00header"] == nil || rec["\x03count"] == nil:
			return fmt.Errorf("no complete redo bucket (%d records)", len(rec))
		case redoPass(rec) != pass:
			return fmt.Errorf("pass counter %d, want %d", redoPass(rec), pass)
		}
		return nil
	}
}

// onceAcross checks, for a redo3 case, that the bucket after child 3 is
// the one after child 2 byte for byte but for the pass counter, which is
// 2: the header and the L0 entries are written once (R2, R4).
func onceAcross() func(volume, int) error {
	var after2 map[string][]byte
	return func(v volume, child int) error {
		if child < 2 {
			return nil
		}
		rec, present, err := redoBucket(indexPath(v, 0))
		if err != nil || !present {
			return fmt.Errorf("no redo bucket after child %d: %v", child, err)
		}
		if child == 2 {
			after2 = rec
			return nil
		}
		if redoPass(rec) != 2 || len(rec) != len(after2) {
			return fmt.Errorf("pass %d, %d records (child 2: %d)", redoPass(rec), len(rec), len(after2))
		}
		for k, val := range after2 {
			if k != "\x02pass" && !bytes.Equal(rec[k], val) {
				return fmt.Errorf("record %x rewritten by pass 2", k)
			}
		}
		return nil
	}
}

// s6bL0Cases are the harness cases of commit 5.
func s6bL0Cases() []crashCase {
	r2 := func(h failpoint.Name, nth uint64, label string, expect func(volume, int) error) crashCase {
		return redoCase(armRedo2, h, nth, label, expect)
	}
	present := bucketAt(1, 2)
	cs := []crashCase{
		r2(failpoint.RecoverSuffixMeasured, 1, "", noBucket),                    // P1
		r2(failpoint.RecoverL0Scanned, 1, "", noBucket),                         // P2
		r2(failpoint.RecoverL0Pages, 1, "", noBucket),                           // P3
		r2(failpoint.RecoverL0Committed, 1, "", present),                        // P4
		r2(failpoint.RecoverL0Reread, 1, "", present),                           // P4
		r2(failpoint.ApplyBeforeApply, 1, "first", present),                     // F1
		r2(failpoint.RecoverRedoWrite, 1, "", present),                          // R1
		r2(failpoint.RecoverRedoWrite, 2, "mid", present),                       // R1
		r2(failpoint.RecoverRedoWrite, 0, "last", present),                      // R1
		redoCase(armRedo3, failpoint.RecoverRedoWrite, 0, "last", onceAcross()), // R2
		redoCase(armRedo3, failpoint.RecoverL0Reused, 1, "", onceAcross()),      // R4
		r2(failpoint.StorageCommitFloorChosen, 1, "redo", present),              // K0
		r2(failpoint.StorageCommitFlushed, 1, "", present),                      // K1
		r2(failpoint.StorageCommitPages, 1, "", present),                        // K2
		r2(failpoint.StorageCommitMeta, 1, "", lastRedoKept),                    // K3
		r2(failpoint.StorageCommitReread, 1, "", lastRedoKept),                  // K3
		r2(failpoint.StorageLayerDropped, 1, "", lastRedoKept),                  // K3
		r2(failpoint.RecoverRedoCommitted, 1, "", lastRedoKept),                 // K3
		r2(failpoint.RecoverServing, 1, "", lastRedoKept),                       // K3
	}
	for i := len(cs) - 5; i < len(cs); i++ {
		cs[i].Unverified = "last" // K3
	}
	return cs
}

// lastRedoKept is K3's check after child 2: no bucket, and Meta
// redo-unverified names the redo commit P+1 from P with child 2's total
// (the default entry tears no block: 0). The reopen reports it as the last
// redo (Unverified "last").
func lastRedoKept(v volume, child int) error {
	if err := noBucket(v, child); err != nil || child != 2 {
		return err
	}
	var raw []byte
	err := readIndexCopy(indexPath(v, 0), index.V2, func(ix index.Index) error {
		return ix.View(func(r index.Reader) error {
			b, ok, e := r.Get(index.Meta, index.RedoUnverifiedKey)
			if ok {
				raw = append([]byte(nil), b...)
			}
			return e
		})
	})
	switch {
	case err != nil:
		return err
	case len(raw) < 24:
		return fmt.Errorf("Meta redo-unverified %x", raw)
	}
	epoch, from, total := binary.BigEndian.Uint64(raw), binary.BigEndian.Uint64(raw[8:]), binary.BigEndian.Uint64(raw[16:])
	if epoch != from+1 || total != 0 {
		return fmt.Errorf("Meta redo-unverified: epoch %d from %d total %d", epoch, from, total)
	}
	return nil
}

// TestRedoL0WrittenOnceAndDropped (S6b commit 5): pass 1 writes the
// bucket once and is cut after it; a payload of X grows outside the store
// between the passes; pass 2 raises the pass counter and rewrites nothing
// (M-h); pass 3 opens, serves the model and its record P+1 has no bucket
// (Lemma 5). A redo write before the seal fails closed (M-g), and an
// absent L0 for an object the plan creates is accepted (M-m: plan
// section 4, P4 create-unapplied comes with commit 7).
func TestRedoL0WrittenOnceAndDropped(t *testing.T) {
	v, b1 := redoPass1(t)
	path := indexPath(v, 0)
	// Grow a payload of X by one byte: a rewrite of L0 would see it.
	var grown string
	for k := range b1 {
		if len(k) == 16 && b1[k][0] == 1 {
			grown = filepath.Join(workspaceDir(v.Base, latestWorkspace(v.Base)), "data")
			grown = objectFile(t, grown, []byte(k))
			break
		}
	}
	if grown == "" {
		t.Fatal("no present L0 entry")
	}
	info, err := os.Stat(grown)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.Truncate(grown, info.Size()+1); err != nil {
		t.Fatal(err)
	}
	if _, err = startOn(t, v, nil, failAt(t, failpoint.RecoverL0Reused)); err == nil {
		t.Fatal("pass 2 was not cut")
	}
	b2, _, err := redoBucket(path)
	if err != nil || redoPass(b2) != 2 || len(b2) != len(b1) {
		t.Fatalf("after pass 2: %d records, pass %d, %v", len(b2), redoPass(b2), err)
	}
	for k, val := range b1 {
		if k != "\x02pass" && !bytes.Equal(b2[k], val) {
			t.Fatalf("pass 2 rewrote record %x", k)
		}
	}
	if err = os.Truncate(grown, info.Size()); err != nil {
		t.Fatal(err)
	}
	n, err := startOn(t, v, nil, nil)
	if err != nil {
		t.Fatalf("pass 3: %v", err)
	}
	defer n.close()
	if err = noBucket(v, 0); err != nil {
		t.Fatalf("after P+1: %v", err)
	}
}

// TestEntriesAreDeterministic (task db5): every redo2 and redo3 entry of
// the table, run twice beside each other, leaves the same kept record,
// floors, suffix and kinds of L0 entries; the default one has three present
// L0 entries.
func TestEntriesAreDeterministic(t *testing.T) {
	entries := map[string]crashCase{}
	for _, c := range append(tableCases(), crashCase{Arm: armRedo2, Seed: 1, Ops: 120}) {
		if c.Arm == armRedo2 || c.Arm == armRedo3 {
			e := entryCase(c)
			if e.Interval == 0 {
				t.Fatalf("%s: the entry has no interval of its own", c.name())
			}
			entries[fmt.Sprintf("%s/hold%d/interval%d/%s", e.name(), e.Hold, e.Interval, e.Workload)] = e
		}
	}
	state := func(t *testing.T, e crashCase) string {
		v, b := redoPass1Of(t, e)
		_, rec := sourceFrames(t, v)
		var present, absent int
		for k, val := range b {
			if len(k) == 16 {
				present += int(val[0])
				absent += 1 - int(val[0])
			}
		}
		r := rec.record
		return fmt.Sprintf("record %d through %d floor %d next_floor %d, suffix %d frames, L0 %d present %d absent", r.Epoch, storage.MarkSequence(r.Through),
			storage.MarkSequence(r.Floor), storage.MarkSequence(r.NextFloor), suffixFrames(t, v), present, absent)
	}
	def := entryCase(crashCase{Seed: 1, Ops: 120})
	for name, e := range entries {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			a, b := state(t, e), state(t, e)
			if a != b {
				t.Fatalf("two runs differ:\n%s\n%s", a, b)
			}
			if e.Hold == def.Hold && e.Nth == def.Nth && e.Workload == "" && !strings.Contains(a, "L0 3 present") {
				t.Fatalf("the default entry left %s, want three present L0 entries", a)
			}
			t.Log(a)
		})
	}
}

// redoPass1 kills the default entry case and cuts a first redo start after
// its L0 commit; it returns the volume and the bucket, which holds present
// L0 entries (entryCase).
func redoPass1(t *testing.T) (volume, map[string][]byte) {
	t.Helper()
	return redoPass1Of(t, entryCase(crashCase{Seed: 1, Ops: 120}))
}

// redoPass1Of is redoPass1 for the given entry child.
func redoPass1Of(t *testing.T, entry crashCase) (volume, map[string][]byte) {
	t.Helper()
	v := killedTrim(t, entry)
	if _, err := startOn(t, v, nil, failAt(t, failpoint.RecoverL0Committed)); err == nil {
		t.Fatal("pass 1 was not cut")
	}
	b1, present, err := redoBucket(indexPath(v, 0))
	if err != nil || !present || redoPass(b1) != 1 {
		t.Fatalf("after pass 1: %d records, pass %d, %v", len(b1), redoPass(b1), err)
	}
	return v, b1
}

// objectFile is the payload path of the object whose allocation is key,
// under the data root dir (storage objectPath).
func objectFile(t *testing.T, dir string, key []byte) string {
	t.Helper()
	return payloadPath(dir, key)
}

func payloadPath(dir string, key []byte) string {
	var a fsapi.UUID
	copy(a[:], key)
	s := a.String()
	return filepath.Join(dir, "objects", s[:2], s, "payload")
}
