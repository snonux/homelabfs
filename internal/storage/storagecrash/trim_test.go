package storagecrash

import (
	"context"
	"errors"
	"expvar"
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
	// A kill after a payload's sum update, after trims: file and sums
	// agree, the redo ends in the journal's state. A kill between the
	// pwrite and the sum update is TestTrimKillMidRewriteReopens (S6b: the
	// merge rule accepts the torn block).
	for _, k := range []uint64{4, 31} {
		cs = append(cs, crashCase{Hook: failpoint.StorageSumUpdated, Nth: k, Arm: armLive, Seed: 3, Ops: 140, Reuse: true, Trim: true, Unverified: "none"}) // E2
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
			// A write that fails alone says IO; the service knows why it stopped.
			t.Fatalf("op %d (%v): %v; the service: %+v", i, o, err, n.service.Status())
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

// heldCommit is what recordHeldCommits saw at C3 of two commits in a row.
type heldCommit struct {
	rec storage.Committed
	err error
}

// recordHeldCommits holds every commit at C3 until save has copied the index with
// the first record P that names a next_floor above its floor. It then lets commit
// P+1 go and reports P, and at the C3 after that it reports the record of P+1. That
// hold ends by itself: the writer waits for a held commit under the source lock,
// which the trim of P+1 needs.
func recordHeldCommits(n *node, ctl *failpoint.Control, save func() error) (record, successor <-chan heldCommit, _ error) {
	hold := func() (*failpoint.Activation, error) {
		return ctl.Enable(failpoint.StorageCommitFloorChosen, failpoint.Rule{Action: failpoint.Block})
	}
	held, err := hold()
	if err != nil {
		return nil, nil, err
	}
	p, after, service := make(chan heldCommit, 1), make(chan heldCommit, 1), n.service
	go func() {
		for fits := false; !fits; {
			<-held.Triggered()
			// The commit waits at C3: the record before it is the durable one and the
			// committer has no write transaction open.
			r := heldCommit{rec: service.Status().Catalog}
			if fits = storage.MarkSequence(r.rec.NextFloor) > storage.MarkSequence(r.rec.Floor); fits {
				r.err = save()
			}
			// The new rule holds the next commit and lets this one go.
			last := held
			var err error
			if held, err = hold(); err != nil {
				r.err, fits = errors.Join(r.err, err), true
			}
			last.Release()
			if fits {
				p <- r
			}
			if err != nil {
				after <- heldCommit{err: err}
				return
			}
		}
		<-held.Triggered()
		after <- heldCommit{rec: service.Status().Catalog}
		held.Release()
	}()
	return p, after, nil
}

// padUntil creates empty files until the record comes.
func padUntil(t *testing.T, n *node, want map[string][]byte, record <-chan heldCommit) storage.Committed {
	t.Helper()
	for i := range 5000 {
		select {
		case r := <-record:
			if r.err != nil {
				t.Fatal(r.err)
			}
			return r.rec
		default:
			o := op{Kind: "create", Name: fmt.Sprintf("r0-pad%04d", i)}
			if err := n.run(o, func(string) {}, func() {}); err != nil {
				t.Fatalf("pad %d: %v", i, err)
			}
			o.applyTo(want)
		}
	}
	t.Fatal("commit P+1 never reached C3")
	return storage.Committed{}
}

// lostAmongCreates returns a stopped volume whose index was put back to record P,
// after commit P+1 raised the floor to P's next_floor and trimmed up to it; saved is
// the copy of that index.
//
// Nothing holds commit P+2 (recordHeldCommits), so on a loaded machine its trim may
// be done before the test stops the trims (seen once, 2026-12-25). Two durable
// commits are then missing: another volume than the test asks for, so it is made
// again. That P+1 itself allowed no more than P's next_floor is checked each time.
func lostAmongCreates(t *testing.T) (v volume, want map[string][]byte, saved string, p storage.Committed) {
	t.Helper()
	for range 5 {
		var ok bool
		if v, want, saved, p, ok = tryLostAmongCreates(t); ok {
			return v, want, saved, p
		}
	}
	t.Fatal("fixture: the trim of a later commit ran first, five times")
	return
}

func tryLostAmongCreates(t *testing.T) (v volume, want map[string][]byte, saved string, p storage.Committed, ok bool) {
	t.Helper()
	v, want = trimmedVolume(t, 1, 120)
	indexDB := filepath.Join(workspaceDir(v.Base, 1), "data", "index.db")
	saved = filepath.Join(t.TempDir(), "index.db")
	reg, ctl := failpoint.NewForTesting()
	n := attach(t, v, reg)
	defer n.close()
	n.v.Reuse = true
	if err := n.start(0); err != nil {
		t.Fatal(err)
	}
	anchor := func() uint64 { return storage.MarkSequence(n.service.Trim().Anchor) }
	// Record P's copy must not roll back a sum whose payload bytes stay:
	// the index syncs every transaction while Reuse is on (K18), so a lost
	// commit loses catalog records, never such a sum, and a copy that did
	// would be damage, which the redo refuses (S6a). A command in flight
	// when commit P+1 is held at C3 finishes after the copy, so from the
	// hold on the workload only creates empty files: their redo over the
	// kept store writes no payload block.
	runRound(t, n, 0, 21, 160, want, func() bool {
		c := n.service.Status().Catalog
		return storage.MarkSequence(c.NextFloor) > storage.MarkSequence(c.Floor) && storage.MarkSequence(c.NextFloor) > anchor()
	})
	record, successor, err := recordHeldCommits(n, ctl, func() error { return copyIndex(indexDB, saved) })
	if err != nil {
		t.Fatal(err)
	}
	p = padUntil(t, n, want, record)
	next := storage.MarkSequence(p.NextFloor)
	// Commit P+1's T2 runs after the release; then no more trims, so only
	// commit P+1 (and the clean stop's) will be lost.
	for deadline := time.Now().Add(time.Minute); anchor() < next && time.Now().Before(deadline); {
		time.Sleep(10 * time.Millisecond)
	}
	if _, err = ctl.Enable(failpoint.StorageTrimBeforeUnlink, failpoint.Rule{Action: failpoint.ReturnError, Err: errors.New("test: no more trims")}); err != nil {
		t.Fatal(err)
	}
	st := n.service.Trim()
	if err := n.stop(); err != nil { // its commit is P+2 at the latest
		t.Fatal(err)
	}
	checkSuccessor(t, p, successor)
	at := storage.MarkSequence(st.Anchor)
	if at < next {
		t.Fatalf("trim after record P (floor %d, next_floor %d): %+v", storage.MarkSequence(p.Floor), next, st)
	}
	if at > next {
		t.Logf("the trim of a commit after P+1 ran first: anchor %d, next_floor %d", at, next)
		return v, want, saved, p, false
	}
	copyFile(t, saved, indexDB) // the commits after record P are lost
	return v, want, saved, p, true
}

// checkSuccessor (D4): the commit after record P raises the floor to P's next_floor
// and no further, whatever trims ran since.
func checkSuccessor(t *testing.T, p storage.Committed, successor <-chan heldCommit) {
	t.Helper()
	select {
	case s := <-successor:
		if s.err != nil || s.rec.Epoch != p.Epoch+1 || s.rec.Floor != p.NextFloor {
			t.Fatalf("the commit after record P (epoch %d, next_floor %d): %v, epoch %d, floor %d", p.Epoch, storage.MarkSequence(p.NextFloor), s.err, s.rec.Epoch, storage.MarkSequence(s.rec.Floor))
		}
	case <-time.After(time.Minute):
		t.Fatal("no commit followed commit P+1, not even that of the clean stop")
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
	v, want, saved, p := lostAmongCreates(t)
	indexDB := filepath.Join(workspaceDir(v.Base, 1), "data", "index.db")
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
	t.Parallel() // beside TestRestartBoundedByHistory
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

// reuseLines collects the start's lines with the reuse outcome. With Trim on a
// start also logs how much of the history is used (task ac5).
func reuseLines(lines *[]string) func(string, ...any) {
	return func(format string, args ...any) {
		if line := fmt.Sprintf(format, args...); strings.HasPrefix(line, "fsservice: start: reuse ") {
			*lines = append(*lines, line)
		}
	}
}

// TestTrimStartLine (plan 3 item 9): a start with Reuse on logs one line
// with its reuse outcome; a clean stop of a trimmed volume reopens with
// reused=true and no refusal.
func TestTrimStartLine(t *testing.T) {
	v, _ := trimmedVolume(t, 1, 120)
	var lines []string
	n := attach(t, v, nil)
	defer n.close()
	n.v.Reuse = true
	n.c.Logf = reuseLines(&lines)
	if err := n.start(0); err != nil {
		t.Fatalf("reopen: %v", err)
	}
	st := n.service.Reuse()
	if !st.Reused || st.Refused != "" || len(lines) != 1 || !strings.Contains(lines[0], "reused=true") {
		t.Fatalf("status %+v, log %q", st, lines)
	}
}

// TestTrimKillMidRewriteReopens (S6b commit 7; was S6a's
// TestTrimKillMidRewriteFailsClosed): a kill between a payload pwrite and
// its sum update, after trims, leaves a block no sum covers. With S6b's
// merge rule the redo accepts the torn block (its kept bytes are below
// L0, Lpass and this pass's cut), records it, and the volume opens in the
// model's state. The count shows in the status, the start line and the
// expvar counter (M2a-c).
func TestTrimKillMidRewriteReopens(t *testing.T) {
	for _, k := range []uint64{4, 31} {
		t.Run(fmt.Sprintf("hit=%d", k), func(t *testing.T) {
			v := format(t, t.TempDir())
			v.Reuse, v.Trim = true, true
			// In lockstep, so the kept record names a floor by then.
			c := crashCase{Hook: failpoint.StoragePayloadWritten, Nth: k, Arm: armLive, Seed: 3, Ops: 140, Reuse: true, Trim: true, Lockstep: true}
			rep, err := crash(t, v, c)
			if err != nil || !rep.killed {
				t.Fatalf("hit %d: killed %v, %v", k, rep.killed, err)
			}
			before := latestWorkspace(v.Base)
			var lines []string
			n := attach(t, v, nil)
			defer n.close()
			n.v.Reuse = true
			n.c.Logf = reuseLines(&lines)
			if err = n.start(0); err != nil {
				t.Fatalf("a volume killed mid-rewrite with Trim on did not open: %v", err)
			}
			if got := latestWorkspace(v.Base); got != before {
				t.Fatalf("workspaces %d -> %d", before, got)
			}
			ops := c.script()
			model, _, err := ackedModel(ops, rep)
			if err != nil {
				t.Fatal(err)
			}
			if _, _, err = judge(c, n, ops, rep.inFlight, model); err != nil {
				t.Fatal(err)
			}
			st := n.service.Reuse()
			start := lines[len(lines)-1]
			want := fmt.Sprintf(" redo_unverified=%d ", st.RedoUnverified)
			if !st.Reused || st.RedoUnverified == 0 || len(st.RedoRecords) == 0 || !strings.Contains(start, want) {
				t.Fatalf("status %+v, start line %q", st, start)
			}
			if got := expvar.Get("homelabfs_redo_unverified"); got == nil || got.String() != fmt.Sprint(st.RedoUnverified) {
				t.Fatalf("expvar %v, want %d", got, st.RedoUnverified)
			}
		})
	}
}
