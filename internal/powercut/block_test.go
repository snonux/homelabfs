package powercut

import (
	"bytes"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/failpoint"
	"git.buetow.org/homelabfs/internal/nfsfront/nfsdev"
	"git.buetow.org/homelabfs/internal/storage"
)

// TestCompareBlock holds the rule: harmless is what commands after the checkpoint gave
// the block, alone or two of them joined at a sector border, and what it held at the
// checkpoint.
func TestCompareBlock(t *testing.T) {
	block := func(b byte) []byte { return bytes.Repeat([]byte{b}, storage.BlockSize) }
	join := func(a, b byte, at int) []byte { return append(block(a)[:at:at], block(b)[at:]...) }
	flipped := block(4)
	flipped[700] ^= 1
	versions := []version{{3, block(1)}, {8, block(2)}, {12, block(3)}, {15, block(4)}}
	for _, tc := range []struct {
		name            string
		got             []byte
		found           string
		parts           []int
		next            int
		harmless, fault bool
	}{
		{"the newest", block(4), BlockSince, []int{15}, 0, true, false},
		{"one between", block(3), BlockSince, []int{12}, 15, true, false},
		{"old then new", join(3, 4, 1024), BlockMix, []int{12, 15}, 15, true, false},
		{"new then old", join(4, 3, 3584), BlockMix, []int{15, 12}, 15, true, false},
		{"joined inside a sector", join(3, 4, 1000), BlockForeign, nil, 0, false, true},
		{"as at the checkpoint", block(2), BlockCheckpointed, []int{8}, 12, true, false},
		{"mixed with the checkpointed one", join(2, 4, 512), BlockMix, []int{8, 15}, 12, false, false},
		{"older than the checkpoint", block(1), BlockOlder, []int{3}, 8, false, true},
		{"mixed with an older one", join(1, 4, 512), BlockForeign, nil, 0, false, true},
		{"one flipped bit", flipped, BlockForeign, nil, 0, false, true},
		{"zeros", block(0), BlockForeign, nil, 0, false, true},
	} {
		b := &BlockReport{Checkpoint: 10}
		b.compare(tc.got, versions)
		if b.Found != tc.found || !slices.Equal(b.Parts, tc.parts) || b.Rewritten != tc.next || b.harmless(0) != tc.harmless || b.fault(0) != tc.fault {
			t.Errorf("%s: %+v, harmless %v, fault %v", tc.name, b, b.harmless(0), b.fault(0))
		}
		e := madeUp(12, Options{})
		r := result(e, 0, "reuse")
		r.Reused, r.Fallback, r.Block = false, rewrote, b
		want := Inconclusive
		if tc.harmless {
			want = Pass
		} else if tc.fault {
			want = Fail
		}
		if v := verdictOf(t, JudgeCuts(e, Options{}), "all"); v.Verdict != want {
			t.Errorf("%s: %+v, want %s", tc.name, v, want)
		}
	}
	for name, b := range map[string]*BlockReport{"nobody looked": nil, "not decided": {Checkpoint: 10, Found: BlockSince, Parts: []int{15}, Error: "x"},
		"no checkpoint": {Found: BlockSince, Parts: []int{15}}, "half a mix": {Checkpoint: 10, Found: BlockMix, Parts: []int{15}}} {
		if b.harmless(0) || b.fault(0) {
			t.Errorf("%s: %+v", name, b)
		}
	}
}

// heldVolume runs a reuse job until a commit stands before its index is written, and
// returns a copy of the volume as a kill leaves it, with the commands that ran and the
// one in which that commit had cut.
func heldVolume(t *testing.T, seed uint64, armAt int) (j Job, ran, synced int) {
	t.Helper()
	j = Job{Name: "reuse", Case: CaseCheckpoint, Kind: KindVolume, Dir: filepath.Join(t.TempDir(), "v"), Seed: seed, Reuse: true,
		SegmentBytes: segmentBytes, IntervalBytes: intervalBytes, Point: string(failpoint.StorageCommitFlushed)}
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
	c, err := openVolume(t.Context(), j, o)
	if err != nil {
		t.Fatal(err)
	}
	// With a commit held the store takes a few more commands, then one waits for
	// ever: the volume stands still.
	s := j.script()
	done := make(chan error)
	go runs(done, armAt, arm, func() error {
		defer y.done()
		return c.run(s.Next())
	})
	n := 0
	for ; n < armAt+200; n++ {
		select {
		case err := <-done:
			if err != nil {
				t.Fatal(err)
			}
			continue
		case <-time.After(3 * time.Second):
		}
		said.mu.Lock()
		defer said.mu.Unlock()
		if len(said.all) == 0 {
			t.Fatalf("command %d waits, but no commit is held", n+1)
		}
		if _, err := fmt.Sscanf(said.all[0], "S reuse %d", &synced); err != nil || synced < 1 || synced > n+1 {
			t.Fatalf("%q after %d commands: %v", said.all, n, err)
		}
		return copied(t, j), n, synced
	}
	t.Fatal("no commit was held")
	return j, 0, 0
}

// runs runs commands for ever and arms the point before command armAt+1.
func runs(done chan<- error, armAt int, arm, next func() error) {
	for n := 0; ; n++ {
		if n == armAt {
			if err := arm(); err != nil {
				done <- err
			}
		}
		done <- next()
	}
}

func copied(t *testing.T, j Job) Job {
	t.Helper()
	to := filepath.Join(t.TempDir(), "copy")
	if err := os.CopyFS(to, os.DirFS(j.Dir)); err != nil {
		t.Fatal(err)
	}
	if err := private(to); err != nil {
		t.Fatal(err)
	}
	j.Dir = to
	return j
}

// payloads lists the payload files of a volume's kept workspace, by their path in it.
func payloads(t *testing.T, dir string) (out []string) {
	t.Helper()
	err := filepath.WalkDir(dir, func(p string, _ fs.DirEntry, err error) error {
		if err == nil && filepath.Base(p) == "payload" {
			rel, _ := filepath.Rel(dir, p)
			out = append(out, rel)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// TestAFlippedBlockIsNoLostWrite repeats F2 of the review of r3 and r4: one bit is
// flipped in one block at a time. Some of them gave exactly the words of the harmless
// rebuild, with the right state after it, and passed. A block that a lost write
// explains still does.
func TestAFlippedBlockIsNoLostWrite(t *testing.T) {
	t.Parallel()
	j, n, synced := heldVolume(t, 202, 148)
	same, words := 0, 0
	for _, p := range payloads(t, j.Dir) {
		raw, err := os.ReadFile(filepath.Join(j.Dir, p))
		if err != nil {
			t.Fatal(err)
		}
		for at := 0; at < len(raw); at += storage.BlockSize {
			x := copied(t, j)
			bad := bytes.Clone(raw)
			bad[at+min(storage.BlockSize, len(raw)-at)/2] ^= 1
			if err := os.WriteFile(filepath.Join(x.Dir, p), bad, 0o600); err != nil {
				t.Fatal(err)
			}
			r := verifyVolume(t.Context(), x, n)
			switch {
			case r.Outcome != OutcomeOK: // refused: a FAIL as before
			case r.Reused:
				same++ // the redo wrote over it
			case !rewritten.MatchString(r.Fallback):
				t.Errorf("another reason: %s", r.Fallback)
			default:
				words++
				if !r.Block.fault(synced) || r.Block.harmless(synced) {
					t.Errorf("%s at %d passes as a lost write: %s", p, at, r.Block)
				}
			}
		}
	}
	if words == 0 {
		t.Error("no flipped block gave the harmless words")
	}
	t.Logf("%d gave the words of the harmless rebuild, %d were written over", words, same)
}

// TestALostWriteIsNamed: the sum of a block is newer than the block, because the cut
// took a write that nobody had synced. The report says which command's bytes stood
// there.
func TestALostWriteIsNamed(t *testing.T) {
	t.Parallel()
	j, n, synced := heldVolume(t, 202, 148)
	found, covered := map[string]int{}, 0
	for _, p := range payloads(t, j.Dir) {
		raw, err := os.ReadFile(filepath.Join(j.Dir, p))
		if err != nil {
			t.Fatal(err)
		}
		for at := 0; at < len(raw); at += storage.BlockSize {
			for _, v := range givenTo(t, j, p, int64(at/storage.BlockSize)) {
				if bytes.Equal(v.data, blockOf(raw, int64(at/storage.BlockSize))) {
					continue
				}
				x := copied(t, j)
				old := bytes.Clone(raw)
				copy(old[at:], v.data)
				if err := os.WriteFile(filepath.Join(x.Dir, p), old, 0o600); err != nil {
					t.Fatal(err)
				}
				r := verifyVolume(t.Context(), x, n)
				if r.Outcome != OutcomeOK || !rewritten.MatchString(r.Fallback) {
					break // the redo does not read this block, whatever it holds
				}
				if found[r.Block.Found]++; r.Block.Found == BlockSince && found[BlockSince] == 1 {
					startedBefore(t, copied(t, j), p, old, n)
				}
				if len(r.Block.Parts) != 1 || r.Block.Parts[0] != v.command {
					t.Errorf("command %d's bytes: %s", v.command, r.Block)
				}
				// Before the sync of the commit a cut may leave the checkpointed
				// version, behind it none that it covered.
				if want := r.Block.Found != BlockOlder; r.Block.harmless(0) != want || r.Block.fault(0) == want {
					t.Errorf("command %d's bytes before the sync: %s", v.command, r.Block)
				}
				if r.Block.Found == BlockCheckpointed && r.Block.Rewritten < synced {
					covered++
					if !r.Block.fault(synced) || r.Block.harmless(synced) {
						t.Errorf("command %d's bytes after the sync in %d: %s", v.command, synced, r.Block)
					}
				}
			}
		}
	}
	t.Logf("found %v, %d at the checkpoint and synced later", found, covered)
	if covered == 0 || found[BlockSince] == 0 || found[BlockCheckpointed] == 0 {
		t.Errorf("found %v: want a version after the checkpoint and the checkpointed one", found)
	}
}

// startedBefore: the same bytes in a volume whose job was a start are no fault, for the
// redo of that start may have written them again.
func startedBefore(t *testing.T, x Job, p string, raw []byte, n int) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(x.Dir, p), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	x.Resume = true
	if r := verifyVolume(t.Context(), x, n); r.Block == nil || !r.Block.Redone || r.Block.fault(1<<30) {
		t.Errorf("after an earlier start: %+v", r.Block)
	}
}

// givenTo is every version that the script gave a block of the payload p.
func givenTo(t *testing.T, j Job, p string, block int64) []version {
	t.Helper()
	commands, err := journalCommands(j.Dir)
	if err != nil {
		t.Fatal(err)
	}
	for i := len(commands) - 1; i >= 0; i-- {
		if id, ok := objectOf(commands[i].args); ok && strings.Contains(p, id.Allocation.String()) {
			b := &BlockReport{Sequence: commands[i].sequence, Block: block}
			_, versions, err := b.history(j.script(), commands, 0)
			if err != nil {
				t.Fatal(err)
			}
			return versions
		}
	}
	return nil
}

// TestABlockAtTheCheckpoint: harmless only if the journal holds a later command that
// rewrites the block, no sync covered that command, and the rebuilt state is right. The
// verdict counts it apart.
func TestABlockAtTheCheckpoint(t *testing.T) {
	at := func(rewritten int) *BlockReport {
		return &BlockReport{Sequence: 733, File: "f", Command: 160, Checkpoint: 140, Rewritten: rewritten, Found: BlockCheckpointed, Parts: []int{130}}
	}
	for _, tc := range []struct {
		name              string
		rewritten, synced int
		lost              bool
		want, why         string
	}{
		{"never synced", 150, 0, false, Pass, "1 at the checkpoint, 1 at a version since the checkpoint, 0 a mix"},
		{"the last sync was before it", 150, 141, false, Pass, "command 150 was the first to rewrite it"},
		{"nothing rewrote it", 0, 0, false, Fail, "no later command rewrote it"},
		{"a later version was synced", 150, 155, false, Fail, "synced after the cut in command 155"},
		{"the cut fell in that command", 150, 150, false, Inconclusive, "FINDING"},
		{"the rebuilt state is wrong", 150, 0, true, Fail, "acknowledged"},
	} {
		// As the job's own volume, and as one that a later round starts.
		for _, name := range []string{"reuse", "start"} {
			e := madeUp(12, Options{})
			r := result(e, 1, name)
			if name == "start" {
				e[0].Acks.Synced["left"] = tc.synced
			} else {
				e[1].Acks.Synced[name] = tc.synced
			}
			r.Reused, r.Fallback, r.Block = false, rewrote, at(tc.rewritten)
			if tc.lost {
				r.Outcome, r.At, r.Error = OutcomeLost, 499, "acknowledged commands are missing"
			}
			other := result(e, 2, name)
			other.Reused, other.Fallback, other.Block = false, rewrote, lostWrite()
			vs := JudgeCuts(e, Options{})
			if v := verdictOf(t, vs, "all"); v.Verdict != tc.want || !strings.Contains(said(vs), tc.why) {
				t.Errorf("%s, %s: %s, want %s because of %q:\n%s", name, tc.name, v.Verdict, tc.want, tc.why, said(vs))
			}
		}
	}
}

// TestSyncsNameTheirCommand: a sync counts only once it is over, for the command in which
// its commit had cut, also if the job's point replaces the rule that counts.
func TestSyncsNameTheirCommand(t *testing.T) {
	reg, ctl := failpoint.NewForTesting()
	y, err := watchSyncs(ctl)
	if err != nil {
		t.Fatal(err)
	}
	hit := func(n failpoint.Name) { _ = reg.Hit(t.Context(), n) }
	want := func(step string, n int) {
		t.Helper()
		if got := y.news(); got != n {
			t.Errorf("%s: %d, want %d", step, got, n)
		}
	}
	y.done()
	want("no commit", 0)
	hit(failpoint.StorageCut)
	y.done()
	want("cut in command 2, not synced", 0)
	y.done()
	hit(failpoint.StorageCommitFlushed)
	want("synced", 2)
	want("told already", 0)
	if _, err := y.enable(failpoint.StorageCommitFlushed, failpoint.Rule{Action: failpoint.Sleep, Duration: 1}); err != nil {
		t.Fatal(err)
	}
	want("another rule", 0)
	hit(failpoint.StorageCut)
	want("cut in the running command", 0)
	hit(failpoint.StorageCommitFlushed)
	want("synced while command 4 runs", 4)
}

// TestAVersionSinceTheCheckpoint (review T2): it may stand there only if no sync covered
// the next one. A mix is as old as its older part. After an earlier start of the volume
// the redo has written the versions again, so then the syncs say nothing.
func TestAVersionSinceTheCheckpoint(t *testing.T) {
	for _, tc := range []struct {
		name         string
		next, synced int
		redone       bool
		want         string
	}{
		{"never synced", 150, 0, false, Pass},
		{"the last sync was before the next version", 150, 149, false, Pass},
		{"the newest version", 0, 160, false, Pass},
		{"the next version was synced", 150, 151, false, Fail},
		{"the cut fell in that command", 150, 150, false, Inconclusive},
		{"written again by a redo", 150, 155, true, Pass},
	} {
		for _, b := range []*BlockReport{
			{Checkpoint: 140, Found: BlockSince, Parts: []int{145}, Rewritten: tc.next, Redone: tc.redone},
			{Checkpoint: 140, Found: BlockMix, Parts: []int{155, 145}, Border: 512, Rewritten: tc.next, Redone: tc.redone},
		} {
			e := madeUp(12, Options{})
			e[1].Acks.Synced["reuse"] = tc.synced
			r := result(e, 1, "reuse")
			r.Reused, r.Fallback, r.Block = false, rewrote, b
			if v := verdictOf(t, JudgeCuts(e, Options{}), "all"); v.Verdict != tc.want {
				t.Errorf("%s, %s: %+v, want %s", b.Found, tc.name, v, tc.want)
			}
		}
	}
	for _, starts := range []bool{false, true} {
		b := examine(Job{Dir: t.TempDir()}, "", rewrote, starts)
		if b.Redone != starts || b.harmless(0) || b.fault(9) {
			t.Errorf("%+v", b)
		}
	}
}
