package storagecrash

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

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

func copyFile(t *testing.T, from, to string) {
	t.Helper()
	raw, err := os.ReadFile(from)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(to, raw, 0o600); err != nil {
		t.Fatal(err)
	}
}

// runRound runs a prefixed seeded workload on n and adds it to want.
// after returning true ends the workload there.
func runRound(t *testing.T, n *node, round int, seed uint64, ops int, want map[string][]byte, after func() bool) {
	t.Helper()
	for i, o := range script(seed, ops) {
		o.Name, o.To = fmt.Sprintf("r%d-%s", round, o.Name), prefixed(round, o.To)
		if err := n.run(o, func(string) {}, func() {}); err != nil {
			t.Fatalf("round %d op %d: %v", round, i, err)
		}
		o.applyTo(want)
		if after != nil && after() {
			return
		}
	}
}

// TestTrimLostCommitAndStaleIndex (S6, B8; D4, R2): the floor trails the
// committed records by one. Record P names next_floor N above its floor;
// commit P+1 raises the floor to N and its T2 unlinks up to N. When P+1
// is lost (here: index.db is put back to record P, copied while P+1 was
// held at C3), the start still reuses the store from N and serves every
// byte. An index older than that, after the journal was trimmed past its
// next_floor, is a stale index: the start refuses, rebuilds nothing and
// leaves journal and workspace as they are.
func TestTrimLostCommitAndStaleIndex(t *testing.T) {
	v, want := trimmedVolume(t, 1, 120)
	indexDB := filepath.Join(workspaceDir(v.Base, 1), "data", "index.db")
	saved := filepath.Join(t.TempDir(), "index.db")

	reg, ctl := failpoint.NewForTesting()
	n := attach(t, v, reg)
	n.v.Reuse = true
	if err := n.start(0); err != nil {
		t.Fatal(err)
	}
	var (
		held    *failpoint.Activation
		copied  = make(chan storage.Committed, 1)
		stopped *failpoint.Activation
		p       storage.Committed
	)
	runRound(t, n, 0, 21, 160, want, func() bool {
		c := n.service.Status().Catalog
		if held == nil && storage.MarkSequence(c.NextFloor) > storage.MarkSequence(c.Floor) && storage.MarkSequence(c.NextFloor) > storage.MarkSequence(n.service.Trim().Anchor) {
			var err error
			if held, err = ctl.Enable(failpoint.StorageCommitFloorChosen, failpoint.Rule{Action: failpoint.Block}); err != nil {
				t.Fatal(err)
			}
			go func() {
				<-held.Triggered()
				// Commit P+1 waits at C3: record P is the durable one and the
				// committer has no write transaction open.
				rec := n.service.Status().Catalog
				raw, err := os.ReadFile(indexDB)
				if err == nil {
					err = os.WriteFile(saved, raw, 0o600)
				}
				if err != nil {
					panic(err)
				}
				held.Release()
				copied <- rec
			}()
		}
		if held != nil && stopped == nil {
			select {
			case p = <-copied:
			default:
			}
		}
		if storage.MarkSequence(p.NextFloor) != 0 && stopped == nil && storage.MarkSequence(n.service.Trim().Anchor) >= storage.MarkSequence(p.NextFloor) {
			var err error
			if stopped, err = ctl.Enable(failpoint.StorageTrimBeforeUnlink, failpoint.Rule{Action: failpoint.ReturnError, Err: errors.New("test: no more trims")}); err != nil {
				t.Fatal(err)
			}
			return true // only commit P+1 (and the clean stop's) will be lost
		}
		return false
	})
	st := n.service.Trim()
	if stopped == nil || storage.MarkSequence(st.Anchor) != storage.MarkSequence(p.NextFloor) {
		t.Fatalf("trim after record P (floor %d, next_floor %d): %+v", storage.MarkSequence(p.Floor), storage.MarkSequence(p.NextFloor), st)
	}
	if err := n.stop(); err != nil {
		t.Fatal(err)
	}
	n.close()
	copyFile(t, saved, indexDB) // the commits after record P are lost
	n, err := reopenReuse(t, v, false)
	if err != nil {
		t.Fatalf("lost commit after a trim: %v", err)
	}
	if got, err := n.snapshot(); err != nil || diff(got, want) != "" {
		n.close()
		t.Fatalf("after the lost commit: %v %s", err, diff(got, want))
	}
	runRound(t, n, 1, 22, 80, want, nil)
	if st := n.service.Trim(); st.Trims == 0 || storage.MarkSequence(st.Anchor) <= storage.MarkSequence(p.NextFloor) {
		n.close()
		t.Fatalf("no trim past record P's next_floor: %+v", st)
	}
	if err = n.stop(); err != nil {
		t.Fatal(err)
	}
	n.close()

	// Record P again, now that the journal starts past its next_floor.
	copyFile(t, saved, indexDB)
	files := journalFiles(t, v)
	if _, err = reopenReuse(t, v, false); err == nil || !strings.Contains(err.Error(), "stale index") {
		t.Fatalf("stale index after trims: %v", err)
	}
	if got := journalFiles(t, v); !slices.Equal(got, files) || latestWorkspace(v.Base) != 1 {
		t.Fatalf("refused start changed the journal or workspaces: %v -> %v, latest %d", files, got, latestWorkspace(v.Base))
	}
}

// growth is one round's measurement of TestTrimBoundsJournalAndRestart.
type growth struct {
	files            int
	bytes            int64
	frames, retained uint64
	restart          time.Duration
}

func journalBytes(t *testing.T, v volume) int64 {
	t.Helper()
	dir := filepath.Join(v.Base, "source", baseConfig().Stream.Directory())
	var total int64
	for _, name := range journalFiles(t, v) {
		info, err := os.Stat(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		total += info.Size()
	}
	return total
}

// measureGrowth runs rounds of a workload with Reuse on (and Trim when
// trim), each followed by a clean stop and a reuse restart, and measures
// the journal on disk, the frames the start reads (the retained window)
// and the restart's wall time.
func measureGrowth(t *testing.T, trim bool, rounds, ops int) []growth {
	t.Helper()
	v := format(t, t.TempDir())
	v.Reuse, v.Trim, v.LogicalBytes = true, trim, 1<<30
	n := attach(t, v, nil)
	if err := n.start(0); err != nil {
		t.Fatal(err)
	}
	want := map[string][]byte{}
	var out []growth
	for round := range rounds {
		full := false
		for i, o := range script(uint64(30+round), ops) {
			o.Name, o.To = fmt.Sprintf("r%d-%s", round, o.Name), prefixed(round, o.To)
			err := n.run(o, func(string) {}, func() {})
			if !trim && err != nil && strings.Contains(err.Error(), fsapi.NoSpace.Error()) {
				full = true // S5: the journal history limit (journal_budget.go)
				break
			}
			if err != nil {
				t.Fatalf("trim %v round %d op %d: %v", trim, round, i, err)
			}
			o.applyTo(want)
		}
		if full {
			break
		}
		if err := n.stop(); err != nil {
			t.Fatal(err)
		}
		n.close()
		began := time.Now()
		var err error
		if n, err = reopenReuse(t, v, false); err != nil {
			t.Fatalf("round %d: %v", round, err)
		}
		took := time.Since(began)
		if s := n.service.Reuse(); !s.Reused {
			t.Fatalf("round %d: %+v", round, s)
		}
		through := storage.MarkSequence(n.service.Status().Catalog.Through)
		g := growth{files: len(journalFiles(t, v)), bytes: journalBytes(t, v), frames: through, retained: through - storage.MarkSequence(n.service.Trim().Anchor), restart: took}
		out = append(out, g)
	}
	if got, err := n.snapshot(); err != nil || diff(got, want) != "" {
		t.Fatalf("after %d rounds: %v %s", rounds, err, diff(got, want))
	}
	n.close()
	return out
}

// TestTrimBoundsJournalAndRestart (S6, B8, acceptance): over many rounds
// of writes and restarts, with Trim on the journal on disk and the frames
// a start reads stay bounded by the window, while with Reuse alone (S5)
// they grow with the history. Wall time is reported, not asserted (K16).
func TestTrimBoundsJournalAndRestart(t *testing.T) {
	rounds := 12
	if testing.Short() {
		rounds = 4
	}
	const ops = 100
	s5 := measureGrowth(t, false, rounds, ops)
	s6 := measureGrowth(t, true, rounds, ops)
	if len(s6) != rounds {
		t.Fatalf("trim: %d of %d rounds", len(s6), rounds)
	}
	for i := range rounds {
		line := fmt.Sprintf("round %2d: S6 %3d files %8d bytes %6d of %6d frames read, restart %v", i+1, s6[i].files, s6[i].bytes, s6[i].retained, s6[i].frames, s6[i].restart.Round(time.Millisecond))
		if i < len(s5) {
			line += fmt.Sprintf(" | S5 %3d files %8d bytes %6d frames read, restart %v", s5[i].files, s5[i].bytes, s5[i].frames, s5[i].restart.Round(time.Millisecond))
		} else {
			line += " | S5 refused writes: journal history limit (NO_SPACE)"
		}
		t.Log(line)
	}
	last, first := s6[rounds-1], s6[1]
	// Bounded: the trimmed journal after the last round is no larger than
	// after the second plus a few segments, and the frames read at a start
	// stay below what one round plus the trailing interval writes.
	if last.bytes > first.bytes+4*trimSegmentBytes || last.retained > 2*s6[0].frames {
		t.Fatalf("trim: journal grew from %d to %d bytes, %d frames read (first round wrote %d)", first.bytes, last.bytes, last.retained, s6[0].frames)
	}
	// S5 alone grows with the history until its journal limit refuses.
	s5last := s5[len(s5)-1]
	if len(s5) == rounds && s5last.bytes < 3*last.bytes || len(s5) > 1 && s5last.bytes < int64(len(s5)-1)*s5[0].bytes/2 {
		t.Fatalf("reuse alone: journal %d bytes after %d rounds (first %d), trim %d", s5last.bytes, len(s5), s5[0].bytes, last.bytes)
	}
}

// TestRedoUnverifiedIsReported (S6, review k55s6 round 1 point 2): the
// torn blocks a start's redo merges are shown in ReuseStatus, logged in
// the start line and added to the exported process counter. A clean stop
// reports zero in all three (what the lab power-cut test o55 checks on a
// volume that was not killed mid-write).
func TestRedoUnverifiedIsReported(t *testing.T) {
	reopen := func(t *testing.T, v volume) (fsservice.ReuseStatus, []string, int64) {
		t.Helper()
		var lines []string
		before := fsservice.RedoUnverifiedTotal()
		n := attach(t, v, nil)
		defer n.close()
		n.v.Reuse = true
		n.c.Logf = func(format string, args ...any) { lines = append(lines, fmt.Sprintf(format, args...)) }
		if err := n.start(0); err != nil {
			t.Fatalf("reopen: %v", err)
		}
		return n.service.Reuse(), lines, fsservice.RedoUnverifiedTotal() - before
	}
	check := func(t *testing.T, st fsservice.ReuseStatus, lines []string, added int64) {
		t.Helper()
		want := fmt.Sprintf("redo_unverified=%d", st.RedoUnverified)
		if !st.Reused || len(lines) != 1 || !strings.Contains(lines[0], want) || added != int64(st.RedoUnverified) {
			t.Fatalf("status %+v, log %q, counter +%d", st, lines, added)
		}
	}
	t.Run("clean stop", func(t *testing.T) {
		v, _ := trimmedVolume(t, 1, 120)
		st, lines, added := reopen(t, v)
		check(t, st, lines, added)
		if st.RedoUnverified != 0 {
			t.Fatalf("clean stop: %d blocks merged unverified", st.RedoUnverified)
		}
	})
	t.Run("killed between payload write and sum update", func(t *testing.T) {
		var merged uint64
		for _, k := range []uint64{4, 31} {
			v := format(t, t.TempDir())
			v.Reuse, v.Trim = true, true
			c := crashCase{Hook: failpoint.StoragePayloadWritten, Nth: k, Arm: armLive, Seed: 3, Ops: 140, Reuse: true, Trim: true}
			if _, err := crash(t, v, c); err != nil {
				t.Fatalf("hit %d: %v", k, err)
			}
			st, lines, added := reopen(t, v)
			check(t, st, lines, added)
			merged += st.RedoUnverified
		}
		if merged == 0 {
			t.Fatal("no kill left a torn block for the redo")
		}
	})
}
