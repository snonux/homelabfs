package powercut

import (
	"bytes"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/failpoint"
	"git.buetow.org/homelabfs/internal/nfsfront/nfsdev"
	"git.buetow.org/homelabfs/internal/storage"
)

// Attacks of the independent review of o55-inside (REVIEW-o55-tool.md). The names of the
// findings are those of the report. A test that holds what the review asks for, and that
// the reviewed commit does not do, fails there; the report lists which.

// judged is the last verdict on one evidence folder and everything that was said.
func judged(t *testing.T, dir string) (string, string) {
	t.Helper()
	vs, err := JudgeAll([]string{dir}, Options{})
	if err != nil {
		return "error", err.Error()
	}
	return vs[len(vs)-1].Verdict, said(vs)
}

// putAttempt replaces attempt k of an evidence folder.
func putAttempt(t *testing.T, dir string, k int, a FullAttempt) {
	t.Helper()
	p := filepath.Join(dir, "full", fmt.Sprintf("attempt-%d.json", k))
	if err := os.Remove(p); err != nil {
		t.Fatal(err)
	}
	if err := WriteJSON(p, a); err != nil {
		t.Fatal(err)
	}
}

// TestReviewSyncedVersionLost (T2): C1 of a commit had synced a later version of the
// block, and the block holds an earlier one since the checkpoint. The volume is opened
// for the first time after the cut, so no redo can have written the earlier one again:
// the disk lost what an fsync had promised. The interval is eight times that of the lab's
// jobs: with theirs a commit covers one to four commands, so two versions of one block
// between two commits are rare.
func TestReviewSyncedVersionLost(t *testing.T) {
	t.Parallel()
	var mu sync.Mutex
	lost, passed := 0, 0
	t.Run("seeds", func(t *testing.T) {
		for seed := uint64(300); seed < 312; seed++ {
			t.Run(fmt.Sprint(seed), func(t *testing.T) {
				t.Parallel()
				l, p := syncedVersionsLost(t, seed)
				mu.Lock()
				defer mu.Unlock()
				lost, passed = lost+l, passed+p
			})
		}
	})
	t.Logf("%d blocks at a version since the checkpoint under a synced later one, %d of them harmless", lost, passed)
	if lost == 0 {
		t.Fatal("no such block: the test shows nothing")
	}
	if passed > 0 {
		t.Errorf("%d lost syncs pass as harmless", passed)
	}
}

// syncedVersionsLost puts each version of a block back that C1 of the held commit had
// replaced on the disk, and counts what the start names and what passes.
func syncedVersionsLost(t *testing.T, seed uint64) (lost, passed int) {
	j, n, synced := heldFor(t, seed, 148, 8*intervalBytes)
	for _, p := range payloads(t, j.Dir) {
		raw, err := os.ReadFile(filepath.Join(j.Dir, p))
		if err != nil {
			t.Fatal(err)
		}
		index := filepath.Join(j.Dir, p[:strings.Index(p, "/objects/")], "index.db")
		through, err := checkpointed(index)
		if err != nil {
			t.Fatal(err)
		}
		commands, err := journalCommands(j.Dir)
		if err != nil {
			t.Fatal(err)
		}
		checkpoint := 0
		for i, c := range commands {
			if c.sequence <= through {
				checkpoint = i + 1
			}
		}
		for at := 0; at < len(raw); at += storage.BlockSize {
			versions := givenTo(t, j, p, int64(at/storage.BlockSize))
			for i := 0; i+1 < len(versions); i++ {
				v, next := versions[i], versions[i+1]
				if v.command <= checkpoint || next.command >= synced {
					continue
				}
				x := copied(t, j)
				old := bytes.Clone(raw)
				copy(old[at:], v.data)
				if err := os.WriteFile(filepath.Join(x.Dir, p), old, 0o600); err != nil {
					t.Fatal(err)
				}
				r := verifyVolume(t.Context(), x, n)
				if r.Block == nil || r.Block.Found != BlockSince || r.Block.Parts[0] != v.command {
					continue
				}
				lost++
				if r.Block.harmless(synced) {
					passed++
					t.Logf("command %d had rewritten the block and was synced (cut in %d), outcome %s: %s", next.command, synced, r.Outcome, r.Block)
				}
			}
		}
	}
	return lost, passed
}

// heldFor runs a reuse job until a commit stands before its index is written, and
// returns a copy of the volume as a kill leaves it, with the commands that ran and the
// one in which that commit had cut. With a commit held the store takes a few more
// commands, then one waits for ever at the hard limit: the volume stands still, and only
// then may it be copied. That is asked of the store. A silence of some seconds says
// nothing: on a loaded machine a command, or a commit that is not held yet, takes as long.
func heldFor(t *testing.T, seed uint64, armAt int, interval int64) (j Job, ran, synced int) {
	t.Helper()
	j = Job{Name: "reuse", Case: CaseCheckpoint, Kind: KindVolume, Dir: filepath.Join(t.TempDir(), "v"), Seed: seed, Reuse: true,
		SegmentBytes: segmentBytes, IntervalBytes: interval, Point: string(failpoint.StorageCommitFlushed)}
	if err := nfsdev.Init(t.Context(), j.Dir, 0o700); err != nil {
		t.Fatal(err)
	}
	var said linesSaid
	w := &writer{out: &said}
	w.cond = sync.NewCond(&w.mu)
	o, arm, y, err := w.hold(j)
	if err != nil {
		t.Fatal(err)
	}
	// The rule never fires; it counts the waits at the hard limit.
	waits, err := y.enable(failpoint.StorageHardLimitWait, failpoint.Rule{Action: failpoint.Block, Nth: math.MaxUint64})
	if err != nil {
		t.Fatal(err)
	}
	c, err := openVolume(t.Context(), j, o)
	if err != nil {
		t.Fatal(err)
	}
	s := j.script()
	done := make(chan error)
	var began atomic.Int64   // commands begun
	var before atomic.Uint64 // the waits before the last of them
	go runs(done, armAt, arm, func() error {
		defer y.done()
		before.Store(waits.Hits())
		began.Add(1)
		return c.run(s.Next())
	})
	// held is the command in which the held commit had cut, 0 before one is held.
	held := func(n int) (at int) {
		said.mu.Lock()
		defer said.mu.Unlock()
		if len(said.all) == 0 {
			return 0
		}
		if _, err := fmt.Sscanf(said.all[0], "S reuse %d", &at); err != nil || at < 1 || at > n+1 {
			t.Fatalf("%q after %d commands: %v", said.all, n, err)
		}
		return at
	}
	look := time.NewTicker(5 * time.Millisecond)
	defer look.Stop()
	for n, answered := 0, time.Now(); n < armAt+200; {
		select {
		case err := <-done:
			if err != nil {
				t.Fatal(err)
			}
			n, answered = n+1, time.Now()
			continue
		case <-look.C:
		}
		// Command n+1 has no answer. It stands if it came to the hard limit while the
		// commit of an earlier command is held: no other commit can be what it waits for.
		if synced = held(n); synced > 0 && synced <= n && began.Load() == int64(n)+1 && waits.Hits() > before.Load() {
			return copied(t, j), n, synced
		}
		if time.Since(answered) > time.Minute {
			t.Fatalf("command %d waits for a minute; held commit of command %d, %d waits at the hard limit", n+1, synced, waits.Hits())
		}
	}
	t.Fatal("no commit was held")
	return j, 0, 0
}

// TestReviewSwappedBlocks: two blocks of one volume change places. None may pass as a
// lost write.
func TestReviewSwappedBlocks(t *testing.T) {
	t.Parallel()
	j, n, synced := heldVolume(t, 202, 148)
	tried, named := 0, 0
	for _, p := range payloads(t, j.Dir) {
		raw, err := os.ReadFile(filepath.Join(j.Dir, p))
		if err != nil {
			t.Fatal(err)
		}
		for at := 0; at+2*storage.BlockSize <= len(raw); at += storage.BlockSize {
			a, b := raw[at:at+storage.BlockSize], raw[at+storage.BlockSize:at+2*storage.BlockSize]
			if bytes.Equal(a, b) {
				continue
			}
			x := copied(t, j)
			bad := bytes.Clone(raw)
			copy(bad[at:], b)
			copy(bad[at+storage.BlockSize:], a)
			if err := os.WriteFile(filepath.Join(x.Dir, p), bad, 0o600); err != nil {
				t.Fatal(err)
			}
			tried++
			r := verifyVolume(t.Context(), x, n)
			if r.Block == nil {
				continue
			}
			named++
			if r.Block.harmless(synced) || !r.Block.fault(synced) {
				t.Errorf("%s at %d: swapped blocks pass: %s", p, at, r.Block)
			}
		}
	}
	t.Logf("%d swaps, %d named by the start", tried, named)
	if named == 0 {
		t.Error("no swap was named")
	}
}

// TestReviewOneAttemptIsNotFour (T3): the same attempt four times is one measurement.
func TestReviewOneAttemptIsNotFour(t *testing.T) {
	dir := writeEvidence(t, madeUp(12, Options{}))
	for k := 1; k <= 4; k++ {
		putAttempt(t, dir, k, fullAttempt(true))
	}
	if v, text := judged(t, dir); v == Pass {
		t.Errorf("one attempt was counted four times:\n%s", text)
	}
}

// TestReviewCutOfAnotherRound (T3): one cut.json in all rounds, so one process that was
// cut twelve times and one pair of boots.
func TestReviewCutOfAnotherRound(t *testing.T) {
	e := madeUp(12, Options{})
	for i := range e {
		c := *e[0].Cut
		e[i].Cut = &c
	}
	if v, text := judged(t, writeEvidence(t, e)); v == Pass {
		t.Errorf("one cut was counted twelve times:\n%s", text)
	}
}

// TestReviewFolderOfAnotherRound (T3): the folder's number is not that of the plan in it.
func TestReviewFolderOfAnotherRound(t *testing.T) {
	dir := writeEvidence(t, madeUp(12, Options{}))
	if err := os.Rename(filepath.Join(dir, "cut-12"), filepath.Join(dir, "cut-40")); err != nil {
		t.Fatal(err)
	}
	if v, text := judged(t, dir); v == Pass && !strings.Contains(text, "cut-40") {
		t.Errorf("round 12 lies in cut-40 and nobody says so:\n%s", text)
	}
}

// TestReviewWindowThatFailed (T4): the driver's own state says that the window failed.
func TestReviewWindowThatFailed(t *testing.T) {
	dir := writeEvidence(t, madeUp(12, Options{}))
	if err := os.WriteFile(filepath.Join(dir, "state"), []byte("1 plan passed\n2 window started\n3 window failed\n4 finish passed\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if v, text := judged(t, dir); v == Pass && !strings.Contains(text, "window failed") {
		t.Errorf("PASS, and not a word that the window failed:\n%s", text)
	}
}

// TestReviewACutOffFile (T5): a driver that dies while it writes leaves an empty file.
// That must not be a PASS (it is none), and the twelve good rounds must stay readable.
func TestReviewACutOffFile(t *testing.T) {
	for _, name := range []string{"full/attempt-4.json", "flush/flush.json", "cut-07/verify.json", "cut-07/cut.json", "cut-07/acks.json"} {
		dir := writeEvidence(t, madeUp(12, Options{}))
		if err := os.WriteFile(filepath.Join(dir, name), nil, 0o600); err != nil {
			t.Fatal(err)
		}
		v, text := judged(t, dir)
		if v == Pass {
			t.Errorf("an empty %s passes", name)
		}
		if v == "error" {
			t.Errorf("an empty %s and nothing is judged: %s", name, text)
		}
	}
}

// TestReviewALossBesideACutOffFile (T5): a loss is a FAIL, whatever else is broken.
func TestReviewALossBesideACutOffFile(t *testing.T) {
	e := madeUp(12, Options{})
	r := result(e, 3, "plain")
	r.Outcome, r.At = OutcomeLost, 480
	dir := writeEvidence(t, e)
	if err := os.WriteFile(filepath.Join(dir, "full", "attempt-4.json"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if v, text := judged(t, dir); v != Fail {
		t.Errorf("%s, want FAIL: %s", v, text)
	}
}

// TestReviewACorrectRunOnZFS (T1): what the VM measured five times out of five. Every
// volume ran full and opened with everything, and no write failed inside a frame. With
// the segment test as the proof of the undo such a run has to be able to pass.
func TestReviewACorrectRunOnZFS(t *testing.T) {
	dir := writeEvidence(t, madeUp(12, Options{}))
	for k := 1; k <= 4; k++ {
		a := fullAttempt(false)
		a.Name, a.Filler = fmt.Sprintf("v%d", k), int64(k)
		putAttempt(t, dir, k, a)
	}
	if v, text := judged(t, dir); v != Pass {
		t.Errorf("%s:\n%s", v, text)
	}
}

// TestReviewOtherScripts (T6): two halves of one binary, driven by different scripts.
func TestReviewOtherScripts(t *testing.T) {
	e := madeUp(12, Options{})
	first, second := writeEvidence(t, e[:6]), writeEvidence(t, e[6:])
	sums := filepath.Join(second, "plan.sha256sums")
	raw, err := os.ReadFile(sums)
	if err != nil {
		t.Fatal(err)
	}
	other := strings.Replace(string(raw), strings.Repeat("1", 64), strings.Repeat("9", 64), 1)
	other = strings.Replace(other, strings.Repeat("2", 64), strings.Repeat("8", 64), 1)
	if err := os.WriteFile(sums, []byte(other), 0o600); err != nil {
		t.Fatal(err)
	}
	vs, err := JudgeAll([]string{first, second}, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if v := vs[len(vs)-1].Verdict; v == Pass && !strings.Contains(said(vs), "script") {
		t.Errorf("other scripts and another recorder, and nobody says so:\n%s", said(vs))
	}
}
