package powercut

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"git.buetow.org/homelabfs/internal/failpoint"
	"git.buetow.org/homelabfs/internal/storage"
)

// The attack of the second review (R1): a sync is lost, the next start of the volume is
// cut at a point of its redo, and the start after that one meets the block.

// lostSync is a volume as a cut leaves it whose disk had lost a sync: a block holds the
// version of command, although a later one had been synced.
type lostSync struct {
	job                 Job
	logged, synced      int
	command, checkpoint int
}

// lostSyncs makes a volume and puts each version back that the sync of a held commit had
// replaced, one in each copy.
func lostSyncs(t *testing.T, seed uint64) (out []lostSync) {
	t.Helper()
	j, n, synced := heldFor(t, seed, 148, 8*intervalBytes)
	checkpoint := 0
	for _, p := range payloads(t, j.Dir) {
		raw, err := os.ReadFile(filepath.Join(j.Dir, p))
		if err != nil {
			t.Fatal(err)
		}
		for at := 0; at < len(raw); at += storage.BlockSize {
			versions := givenTo(t, j, p, int64(at/storage.BlockSize))
			for i := 0; i+1 < len(versions); i++ {
				if versions[i+1].command >= synced {
					break
				}
				if versions[i].command <= checkpoint {
					continue
				}
				put := func() Job {
					x := copied(t, j)
					old := bytes.Clone(raw)
					copy(old[at:], versions[i].data)
					if err := os.WriteFile(filepath.Join(x.Dir, p), old, 0o600); err != nil {
						t.Fatal(err)
					}
					return x
				}
				// Only what a first start names, as a version since the checkpoint.
				b := verifyVolume(t.Context(), put(), n).Block
				if b != nil {
					checkpoint = b.Checkpoint
				}
				if b == nil || b.Found != BlockSince || b.Parts[0] != versions[i].command {
					continue
				}
				if !b.fault(synced) {
					t.Errorf("the first start: %s", b)
				}
				out = append(out, lostSync{put(), n, synced, b.Parts[0], b.Checkpoint})
			}
		}
	}
	return out
}

// cutAt starts the volume until it stands at the point and returns it as a kill leaves
// it, with the job as the plan of the round has it. held: it stood there.
func (l lostSync) cutAt(t *testing.T, point failpoint.Name) (j Job, held bool) {
	t.Helper()
	j = copied(t, l.job)
	j.Name, j.Case, j.Resume, j.Logged, j.Point = "start", CaseStart, true, l.logged, string(point)
	var said linesSaid
	w := &writer{out: &said, armed: make(chan struct{})}
	w.cond = sync.NewCond(&w.mu)
	close(w.armed)
	go func() { _ = w.start(context.Background(), j) }()
	last := said.wait(t, "P", "N", "T", "B")
	return copied(t, j), strings.HasPrefix(last[len(last)-1], "P ")
}

// judgedStart is the last verdict on good rounds of which one start met this result.
func judgedStart(j Job, l lostSync, r Result, held bool) []Verdict {
	e := madeUp(12, Options{})
	e[0].Acks.Synced["left"] = l.synced
	i := slices.IndexFunc(e[1].Round.Jobs, func(j Job) bool { return j.Name == "start" })
	e[1].Round.Jobs[i].Point = j.Point
	if !held {
		delete(e[1].Acks.Held, "start")
	}
	*result(e, 1, "start") = r
	to := result(e, 1, "start")
	to.At, to.Logged = result(e, 2, "start").At, result(e, 2, "start").Logged
	return JudgeCuts(e, Options{})
}

// TestALostSyncBehindACutStart: at index-opened the first start has redone nothing, and at
// redo-write one frame. So the version found is a lost sync and a FAIL, except that of the
// one frame: not decided, which the verdict says. None passes.
func TestALostSyncBehindACutStart(t *testing.T) {
	t.Parallel()
	var mu sync.Mutex
	count := map[string]int{}
	t.Run("seeds", func(t *testing.T) {
		for seed := uint64(300); seed < 312; seed++ {
			t.Run(fmt.Sprint(seed), func(t *testing.T) {
				t.Parallel()
				for _, l := range lostSyncs(t, seed) {
					for _, point := range []failpoint.Name{failpoint.RecoverIndexOpened, failpoint.RecoverRedoWrite} {
						what := l.behind(t, point)
						mu.Lock()
						count[string(point)+" "+what]++
						mu.Unlock()
					}
				}
			})
		}
	})
	t.Logf("%v", count)
	at := func(point failpoint.Name) int {
		return count[string(point)+" "+Fail] + count[string(point)+" "+Inconclusive]
	}
	if at(failpoint.RecoverIndexOpened) < 8 || at(failpoint.RecoverRedoWrite) < 7 || count[string(failpoint.RecoverIndexOpened)+" "+Inconclusive] > 0 {
		t.Errorf("%v: want at least 8 FAIL at index-opened, and 7 blocks at redo-write", count)
	}
}

// behind cuts the next start at the point and judges what the one after it finds.
func (l lostSync) behind(t *testing.T, point failpoint.Name) string {
	t.Helper()
	j, held := l.cutAt(t, point)
	if !held {
		return "never held"
	}
	r := verifyVolume(t.Context(), j, l.logged)
	if r.Outcome != OutcomeOK || r.Block == nil || r.Block.Found != BlockSince {
		return "another block"
	}
	want, why := Fail, "synced after the cut in command"
	if point == failpoint.RecoverRedoWrite && l.command == l.checkpoint+1 {
		want, why = Inconclusive, "not decided: the start before this one had redone command"
	}
	vs := judgedStart(j, l, r, true)
	if v := verdictOf(t, vs, "all"); v.Verdict != want || !strings.Contains(said(vs), why) {
		t.Errorf("%s, command %d after checkpoint %d: %s, want %s because of %q:\n%s", point, l.command, l.checkpoint, v.Verdict, want, why, said(vs))
	}
	return want
}

// TestWhatTheEarlierStartHadRedone: the exception is for one version at one point, and for
// no pointer job. A start cut before its point behind the redo may have redone anything.
func TestWhatTheEarlierStartHadRedone(t *testing.T) {
	since := func(parts ...int) *BlockReport {
		kind := BlockSince
		if len(parts) == 2 {
			kind = BlockMix
		}
		return &BlockReport{Checkpoint: 140, Found: kind, Parts: parts, Rewritten: 150}
	}
	l := lostSync{synced: 155}
	for _, tc := range []struct {
		point failpoint.Name
		held  bool
		b     *BlockReport
		want  string
	}{
		{failpoint.RecoverRedoCommitted, true, since(145), Fail},
		{failpoint.RecoverServing, true, since(145), Fail},
		{failpoint.RecoverServing, false, since(145), Inconclusive},
		{failpoint.RecoverRedoCommitted, false, since(145, 152), Inconclusive},
		{failpoint.RecoverServing, false, &BlockReport{Checkpoint: 140, Found: BlockCheckpointed, Parts: []int{130}, Rewritten: 150}, Fail},
		{failpoint.RecoverIndexOpened, false, since(141), Fail},
	} {
		r := goodResult(Job{Name: "start", Kind: KindVolume, Reuse: true})
		r.Reused, r.Fallback, r.Block = false, rewrote, tc.b
		vs := judgedStart(Job{Point: string(tc.point)}, l, r, tc.held)
		v := verdictOf(t, vs, "all")
		if v.Verdict != tc.want || (tc.want == Inconclusive) != strings.Contains(said(vs), "not decided: ") {
			t.Errorf("%s, held %v, %s: %s, want %s\n%s", tc.point, tc.held, tc.b, v.Verdict, tc.want, said(vs))
		}
	}
}
