package storagecrash

import (
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/failpoint"
	"git.buetow.org/homelabfs/internal/index"
	"git.buetow.org/homelabfs/internal/storage"
)

// Storage step S6b commit 6 (task m65; plan section 1 "Tightened rule
// 1a", section 4 C1-C3, D2, F2): a payload missing at a floored redo
// write is recreated empty only with no sums, no Create of this pass
// before the write, and a Reclaim of the object after it.

func init() {
	// A killed run cannot reach recover.payload-recreated: the service
	// commits the record that covers a write before it reclaims the
	// object, so no suffix holds a Write and the Reclaim of its object
	// (decision recorded in commit 6).
	delegated[failpoint.RecoverPayloadRecreated] = "storage.TestRecreateCutThenReopened (F2: the start cut at the point, pass 2 opens) and storage.TestRecreateNeedsALaterReclaim"
}

// s6bRecreateCases are the harness cases of commit 6: C1 and C2, pass 1
// of the reap workload killed after it unlinked the reclaimed payload
// (no point sits between the sums' drop and the unlink: C1 shares it).
func s6bRecreateCases() []crashCase {
	c := redoCase(armRedo2, failpoint.StoragePayloadUnlinked, 1, "", bucketAt(1, 2))
	// The entry kills before the tail's Reclaim applies (its second
	// apply after the unlink: the first is the handle release), so the
	// Reclaim frame is durable and pass 1 redoes it.
	c.Workload, c.EntryLabel, c.EntryNth = "reap", "tail", 2
	return []crashCase{c}
}

// startRefusedKept starts the volume with S6b and requires a refusal whose
// reason contains want, no new workspace, no file removed, and the planted
// path as the plant left it: a refusal in the redo keeps every file (the
// index and the payloads the redo reached may have changed).
func startRefusedKept(t *testing.T, v volume, want, planted string) {
	t.Helper()
	before := fileTree(t, v.Base)
	k := latestWorkspace(v.Base)
	n := attach(t, v, nil)
	defer n.close()
	n.v.Reuse = true
	err := n.start(0)
	if err == nil || n.service != nil {
		t.Fatalf("opened, want a refusal (%s)", want)
	}
	if !errors.Is(err, storage.ErrReuseRefused) || !strings.Contains(err.Error(), want) {
		t.Fatalf("refused for another reason: %v (want %q)", err, want)
	}
	n.close()
	if got := latestWorkspace(v.Base); got != k {
		t.Fatalf("workspaces %d -> %d", k, got)
	}
	after := fileTree(t, v.Base)
	for p := range before {
		if _, ok := after[p]; !ok {
			t.Fatalf("a refused start removed %s", p)
		}
	}
	raw, was := before[planted]
	got, is := after[planted]
	if was != is || raw != got {
		t.Fatalf("a refused start changed the planted %s (present %v -> %v)", planted, was, is)
	}
}

// plantEntries are entry kills (apply.before_apply, 120 ops) whose X
// often holds a kept object with sums (seed 1) or one without sums, an
// all-zero object that the suffix does not reclaim (found by a probe of
// seeds 1-4, kill points 40-119; seed 3 #74 and #80 reclaim theirs, so
// their start rightly opens).
var plantEntries = map[bool][]crashCase{
	true: {
		{Hook: failpoint.ApplyBeforeApply, Nth: 40, Arm: armLive, Seed: 1, Ops: 120, Reuse: true, Trim: true},
		{Hook: failpoint.ApplyBeforeApply, Nth: 54, Arm: armLive, Seed: 1, Ops: 120, Reuse: true, Trim: true},
		{Hook: failpoint.ApplyBeforeApply, Nth: 84, Arm: armLive, Seed: 1, Ops: 120, Reuse: true, Trim: true},
		{Hook: failpoint.ApplyBeforeApply, Nth: 90, Arm: armLive, Seed: 1, Ops: 120, Reuse: true, Trim: true},
	},
	false: {
		{Hook: failpoint.ApplyBeforeApply, Nth: 48, Arm: armLive, Seed: 3, Ops: 120, Reuse: true, Trim: true},
		{Hook: failpoint.ApplyBeforeApply, Nth: 60, Arm: armLive, Seed: 3, Ops: 120, Reuse: true, Trim: true},
		{Hook: failpoint.ApplyBeforeApply, Nth: 90, Arm: armLive, Seed: 2, Ops: 120, Reuse: true, Trim: true},
	},
}

// xVolume returns a volume after a pass-1 cut (redoPass1At over
// plantEntries[sums]) and the payload path of a non-empty object of X
// that the kept record holds (no redo Create of the suffix makes it),
// with sums or without.
func xVolume(t *testing.T, sums bool) (volume, string) {
	t.Helper()
	for try := 0; try < 4; try++ {
		for _, e := range plantEntries[sums] {
			v, b := redoPass1At(t, e)
			if x := xObject(t, v, b, sums); x != "" {
				return v, x
			}
		}
	}
	t.Fatalf("no entry left a kept object of X (sums %v)", sums)
	return volume{}, ""
}

func xObject(t *testing.T, v volume, b map[string][]byte, wantSums bool) string {
	t.Helper()
	data := filepath.Join(workspaceDir(v.Base, latestWorkspace(v.Base)), "data")
	for k, val := range b {
		if len(k) != 16 || val[0] != 1 || binary.BigEndian.Uint64(val[1:]) == 0 {
			continue
		}
		var kept, sums bool
		err := readIndexCopy(indexPath(v, 0), index.V2, func(ix index.Index) error {
			return ix.View(func(r index.Reader) (e error) {
				var a [16]byte
				copy(a[:], k)
				if _, kept, e = r.Get(index.Objects, index.AllocationKey(a)); e != nil {
					return e
				}
				return r.Scan(index.Sum, []byte(k), nil, 1, func(_, _ []byte) error { sums = true; return nil })
			})
		})
		if err != nil {
			t.Fatal(err)
		}
		if kept && sums == wantSums {
			return objectFile(t, data, []byte(k))
		}
	}
	return ""
}

// TestS6bRecreatePlants are the plants of commit 6 (plan section 4 C3 and
// D2): a payload of X removed, between passes or before pass 1, with sums,
// of an all-zero object (no sums) that no later Reclaim removes, or
// replaced by a longer file, is refused and the files are kept.
func TestS6bRecreatePlants(t *testing.T) {
	t.Run("plant/removed-with-sums", func(t *testing.T) {
		t.Parallel()
		v, x := xVolume(t, true)
		if err := os.Remove(x); err != nil {
			t.Fatal(err)
		}
		startRefusedKept(t, v, "payload missing while its object has sums", x)
	})
	t.Run("plant/removed-not-reclaimed", func(t *testing.T) {
		t.Parallel()
		v, x := xVolume(t, false)
		if err := os.Remove(x); err != nil {
			t.Fatal(err)
		}
		startRefusedKept(t, v, "no later Reclaim", x)
	})
	before := func(t *testing.T) (volume, string) {
		// Pass 1 cut after its L0 commit names X; dropping the bucket
		// is the state before pass 1 (the guard was put by then too).
		v, x := xVolume(t, true)
		editIndex(t, v, func(w index.Writer) error { return w.DeleteBucket(index.Redo) })
		return v, x
	}
	t.Run("plant/removed", func(t *testing.T) {
		t.Parallel()
		v, x := before(t)
		if err := os.Remove(x); err != nil {
			t.Fatal(err)
		}
		startRefusedKept(t, v, "payload missing while its object has sums", x)
	})
	// The file comes back shorter than the bytes it kept: those bytes
	// are not below this pass's cut, so the merge rule refuses. A file
	// extended past the kept bytes is the D5 residual instead.
	t.Run("plant/removed-then-recreated-short", func(t *testing.T) {
		t.Parallel()
		v, x := before(t)
		if err := os.Remove(x); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(x, []byte{0}, 0o600); err != nil {
			t.Fatal(err)
		}
		startRefusedKept(t, v, "not below L0", x)
	})
}
