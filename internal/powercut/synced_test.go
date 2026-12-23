package powercut

import (
	"path/filepath"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/failpoint"
	"git.buetow.org/homelabfs/internal/nfsbudget"
	"git.buetow.org/homelabfs/internal/nfsfront/nfsdev"
)

// TestTheFrameOfTheCutDecides (review R6): the cut fell in the very command that was the
// next to rewrite the block. The frame that the cut names tells whether that write was
// before it, a lost sync, or behind it, which a power cut may take. Without the frame it is
// not decided, and the verdict says so.
func TestTheFrameOfTheCutDecides(t *testing.T) {
	const command, commit = 150, 600
	for _, tc := range []struct {
		name  string
		frame uint64
		want  string
		why   string
	}{
		{"the cut was behind the write", commit, Fail, "up to frame 600 of the journal (command 150 is frame 600)"},
		{"and further on", commit + 9, Fail, "up to frame 609"},
		{"the open of the file brought about the cut", commit - 2, Pass, ""},
		{"the evidence has no frame", 0, Inconclusive, "not decided: the cut fell in command 150 too"},
	} {
		for _, b := range []*BlockReport{
			{Checkpoint: 140, Found: BlockCheckpointed, Parts: []int{130}, Rewritten: command, RewrittenAt: commit},
			{Checkpoint: 140, Found: BlockSince, Parts: []int{145}, Rewritten: command, RewrittenAt: commit},
			{Checkpoint: 140, Found: BlockMix, Parts: []int{155, 145}, Border: 512, Rewritten: command, RewrittenAt: commit},
		} {
			for _, name := range []string{"reuse", "start"} {
				e := madeUp(12, Options{})
				by, r := e[1].Acks, result(e, 1, name)
				if name == "start" {
					by, name = e[0].Acks, "left"
				}
				if by.Synced == nil {
					by.Synced, by.SyncedThrough = map[string]int{}, map[string]uint64{}
				}
				by.Synced[name], by.SyncedThrough[name] = command, tc.frame
				r.Reused, r.Fallback, r.Block = false, rewrote, b
				vs := JudgeCuts(e, Options{})
				if v := verdictOf(t, vs, "all"); v.Verdict != tc.want || !strings.Contains(said(vs), tc.why) {
					t.Errorf("%s, %s, %s: %s, want %s because of %q:\n%s", tc.name, name, b.Found, v.Verdict, tc.want, tc.why, said(vs))
				}
			}
		}
	}
}

// TestPayloadsSyncedIsTheCheckpointOfTheCut: the store names the frame of a cut once its
// files are synced, before the index holds it, and it is the frame that the index then has.
func TestPayloadsSyncedIsTheCheckpointOfTheCut(t *testing.T) {
	reg, ctl := failpoint.NewForTesting()
	j := Job{Dir: filepath.Join(t.TempDir(), "v"), Seed: 7, Reuse: true, SegmentBytes: segmentBytes, IntervalBytes: intervalBytes}
	if err := nfsdev.Init(t.Context(), j.Dir, 0o700); err != nil {
		t.Fatal(err)
	}
	v, err := nfsdev.OpenGate(t.Context(), j.Dir, nfsbudget.Default(), nfsdev.GateOptions{Reuse: true, Failpoints: reg,
		Sizes: nfsdev.TrimSizes{SegmentBytes: segmentBytes, IntervalBytes: intervalBytes}})
	if err != nil {
		t.Fatal(err)
	}
	c, s, service := &client{v}, j.script(), v.Service // Close forgets the service
	for range 60 {
		if err := c.run(s.Next()); err != nil {
			t.Fatal(err)
		}
	}
	held, err := ctl.Enable(failpoint.StorageCommitFlushed, failpoint.Rule{Action: failpoint.Block, Nth: 1})
	if err != nil {
		t.Fatal(err)
	}
	failed := make(chan error, 1)
	go func() {
		for range 60 {
			if err := c.run(s.Next()); err != nil {
				failed <- err
				return
			}
		}
		failed <- nil
	}()
	<-held.Triggered()
	index := filepath.Join(j.Dir, "workspaces", keptWorkspace(j.Dir), "data", "index.db")
	said := service.PayloadsSynced()
	// The index is open here, so a copy of the volume is asked.
	x := copied(t, j)
	before, err := checkpointed(filepath.Join(x.Dir, strings.TrimPrefix(index, j.Dir)))
	if err != nil || said <= before {
		t.Errorf("held after the sync: %d, and the index is at %d: %v", said, before, err)
	}
	held.Release()
	if err := <-failed; err != nil {
		t.Fatal(err)
	}
	if err := v.Close(); err != nil {
		t.Fatal(err)
	}
	last := service.PayloadsSynced()
	if at, err := checkpointed(index); err != nil || at != last || last <= said {
		t.Errorf("after a clean stop: %d, the index is at %d: %v", last, at, err)
	}
}
