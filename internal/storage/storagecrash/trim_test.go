package storagecrash

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/failpoint"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/fsservice"
	"git.buetow.org/homelabfs/internal/storage"
)

// Storage step S6 (task k55 part 2; docs/design/Storage-core-S5-plan.md
// 4 and 6): the harness with storage.Config.Trim on as well as Reuse.

// s6Points are the points reached only with Trim on.
var s6Points = []failpoint.Name{failpoint.StorageTrimBeforeUnlink, failpoint.StorageTrimUnlinked, failpoint.StorageTrimDirSynced}

// trimCases are the S6 points: each step of T2 at the first and a later
// segment unlink (live), and the floor choice and an anchored recovery
// with Trim on, after a first start that trimmed and was killed.
func trimCases() []crashCase {
	const ops = 120
	var cs []crashCase
	for _, h := range append(s6Points, failpoint.StorageCommitFloorChosen) {
		for _, k := range []uint64{1, 3} {
			cs = append(cs, crashCase{Hook: h, Nth: k, Arm: armLive, Seed: 1, Ops: ops, Reuse: true, Trim: true})
		}
	}
	// A kill between a payload pwrite and its sum update, after trims:
	// the redo merges the torn block (no rebuild to fall back to).
	for _, h := range []failpoint.Name{failpoint.StoragePayloadWritten, failpoint.StorageSumUpdated} {
		for _, k := range []uint64{4, 31} {
			cs = append(cs, crashCase{Hook: h, Nth: k, Arm: armLive, Seed: 3, Ops: 140, Reuse: true, Trim: true})
		}
	}
	for _, h := range []failpoint.Name{failpoint.RecoverIndexOpened, failpoint.RecoverAnchored, failpoint.RecoverRedoCommitted, failpoint.RecoverServing} {
		cs = append(cs, crashCase{Hook: h, Nth: 1, Arm: armRecover, CutNth: 97, Seed: 1, Ops: ops, Reuse: true, Trim: true})
	}
	return cs
}

// trimSegmentBytes is the segment size of a Trim volume: a few frames of
// the workload each, so SEALs, floors and trims come within 60 commands.
const trimSegmentBytes = 16 << 10

// TestTrimFloorRisesInService (S6, B1): with Reuse and Trim on, a real
// service's records name a floor and a next_floor within one workload; the
// floor trails the record's mark and never passes its next_floor.
func TestTrimFloorRisesInService(t *testing.T) {
	v := format(t, t.TempDir())
	v.Reuse, v.Trim = true, true
	n := attach(t, v, nil)
	defer n.close()
	if err := n.start(0); err != nil {
		t.Fatal(err)
	}
	var last storage.Committed
	for i, o := range script(1, 120) {
		if err := n.run(o, func(string) {}, func() {}); err != nil {
			t.Fatalf("op %d: %v", i, err)
		}
		c := n.service.Status().Catalog
		if f, nf, th := storage.MarkSequence(c.Floor), storage.MarkSequence(c.NextFloor), storage.MarkSequence(c.Through); f > nf || f != 0 && f >= th {
			t.Fatalf("record %d: floor %d, next_floor %d, through %d", c.Epoch, f, nf, th)
		}
		last = c
	}
	if storage.MarkSequence(last.Floor) == 0 {
		t.Fatalf("no floor after 120 commands (record %d, next_floor %d)", last.Epoch, storage.MarkSequence(last.NextFloor))
	}
	t.Logf("record %d: floor %d, next_floor %d, through %d", last.Epoch, storage.MarkSequence(last.Floor), storage.MarkSequence(last.NextFloor), storage.MarkSequence(last.Through))
}

// journalFiles lists the segment files of the volume's owner stream.
func journalFiles(t *testing.T, v volume) []string {
	t.Helper()
	dir := filepath.Join(v.Base, "source", baseConfig().Stream.Directory())
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range entries {
		out = append(out, e.Name())
	}
	sort.Strings(out)
	return out
}

// trimmedVolume runs a seeded workload with Reuse and Trim on in this
// process, checks the journal was trimmed while serving, and stops
// cleanly. It returns the volume and the model.
func trimmedVolume(t *testing.T, seed uint64, ops int) (volume, map[string][]byte) {
	t.Helper()
	v := format(t, t.TempDir())
	v.Reuse, v.Trim = true, true
	n := attach(t, v, nil)
	defer n.close()
	if err := n.start(0); err != nil {
		t.Fatal(err)
	}
	want := map[string][]byte{}
	for i, o := range script(seed, ops) {
		if err := n.run(o, func(string) {}, func() {}); err != nil {
			t.Fatalf("op %d (%v): %v", i, o, err)
		}
		o.applyTo(want)
	}
	if st := n.service.Trim(); st.Trims == 0 || st.Removed == 0 || st.Failures != 0 || st.Window == 0 {
		t.Fatalf("trim status after %d commands: %+v", ops, st)
	}
	if got, err := n.snapshot(); err != nil || diff(got, want) != "" {
		t.Fatalf("serving after trims: %v %s", err, diff(got, want))
	}
	if err := n.stop(); err != nil {
		t.Fatal(err)
	}
	return v, want
}

// TestTrimUnlinksAndReopens (S6, B2-B4): with Reuse and Trim on, closed
// segments behind the floor are unlinked while the service serves (no
// genesis segment is left), the service keeps serving every byte, and
// every restart reuses the store from the floor and serves the model,
// also after more trims in between.
func TestTrimUnlinksAndReopens(t *testing.T) {
	v, want := trimmedVolume(t, 1, 120)
	if files := journalFiles(t, v); len(files) == 0 || strings.HasPrefix(files[0], fmt.Sprintf("%020d-", 1)) {
		t.Fatalf("genesis segment still on disk after trims: %v", files)
	}
	for round := range 3 {
		n, err := reopenReuse(t, v, false)
		if err != nil {
			t.Fatalf("round %d: %v", round, err)
		}
		if s := n.service.Reuse(); !s.Reused {
			n.close()
			t.Fatalf("round %d: %+v", round, s)
		}
		got, err := n.snapshot()
		if err != nil || diff(got, want) != "" {
			n.close()
			t.Fatalf("round %d after reopen: %v %s", round, err, diff(got, want))
		}
		for i, o := range script(uint64(10+round), 60) {
			o.Name, o.To = fmt.Sprintf("r%d-%s", round, o.Name), prefixed(round, o.To)
			if err := n.run(o, func(string) {}, func() {}); err != nil {
				n.close()
				t.Fatalf("round %d op %d: %v", round, i, err)
			}
			o.applyTo(want)
		}
		if err = n.stop(); err != nil {
			t.Fatal(err)
		}
		n.close()
	}
	if latestWorkspace(v.Base) != 1 {
		t.Fatalf("a restart left workspace 1 (latest %d)", latestWorkspace(v.Base))
	}
}

func prefixed(round int, name string) string {
	if name == "" {
		return ""
	}
	return fmt.Sprintf("r%d-%s", round, name)
}

// TestTrimRefusesControlledPaths (S6, B6, K9): while Trim is on, the
// controlled cut, the journal info for it and the controlled suspend
// (which read or rebuild from the complete history) refuse; the service
// keeps serving.
func TestTrimRefusesControlledPaths(t *testing.T) {
	v := format(t, t.TempDir())
	v.Reuse, v.Trim = true, true
	n := attach(t, v, nil)
	defer n.close()
	if err := n.start(0); err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	if err := n.service.Controlled(ctx, profile, func(context.Context, *fsservice.ControlledCut) error { return nil }); !errors.Is(err, fsapi.Unavailable) {
		t.Fatalf("Controlled with Trim on: %v", err)
	}
	if _, err := n.service.ControlledJournalInfo(ctx, profile); !errors.Is(err, fsapi.Unavailable) {
		t.Fatalf("ControlledJournalInfo with Trim on: %v", err)
	}
	if _, err := n.service.SuspendControlled(ctx, 1<<20); !errors.Is(err, fsapi.Unavailable) {
		t.Fatalf("SuspendControlled with Trim on: %v", err)
	}
	for i, o := range script(1, 5) {
		if err := n.run(o, func(string) {}, func() {}); err != nil {
			t.Fatalf("op %d after the refusals: %v", i, err)
		}
	}
}
