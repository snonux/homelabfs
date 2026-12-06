package viewcontrol

import (
	"maps"
	"sync"
	"testing"
)

// replayOutcome is what a T1 replay's callers read after run: the recalls by
// trigger kind, the advances granted and the acquisitions that sent advance.
type replayOutcome struct {
	kinds    map[string]int
	advances uint64
	sent     [2]int
}

// preVJ4Replays holds the two pre-vj4 T1 replays that several tests compare
// against, indexed by the advance flag: without advance
// (TestZQ3AdvanceRemovesExpectedTargetRecalls' and
// TestZQ3AdvanceReplayDetectsNonCachelessGuest's baseline) and with it (the
// first test's xf4 run and TestZQ3SelfConflictRemovesCallConflictRecalls'
// pre-vj4 run). The replay is deterministic: the same guest calls on a fresh
// rig recall and advance the same way every time (both tests logged the same
// counts), so each runs once per test binary instead of twice (task 0u4: a
// T1 replay costs about a minute of CPU under -race). The sync.Once is per
// process: go test -count=N runs the tests N times in one binary, so the
// later iterations reuse the first iteration's outcome instead of replaying
// again. -count=N therefore repeats the comparisons, not the replays; run
// the binary several times to repeat a replay.
var preVJ4Replays [2]struct {
	once sync.Once
	out  replayOutcome
}

// sharedPreVJ4Replay runs, or reuses, the pre-vj4 T1 replay with the given
// advance flag on a fresh preVJ4Rig. If the run failed in the test that ran
// it, every later caller fails too rather than comparing against nothing.
func sharedPreVJ4Replay(t *testing.T, advance bool) replayOutcome {
	t.Helper()
	i := 0
	if advance {
		i = 1
	}
	s := &preVJ4Replays[i]
	s.once.Do(func() {
		p := &advanceReplay{r: preVJ4Rig(t), advance: advance}
		kinds := p.run()
		s.out = replayOutcome{kinds: kinds, advances: p.r.advances(), sent: p.sent}
	})
	if s.out.kinds == nil {
		t.Fatalf("the shared pre-vj4 T1 replay (advance %v) failed in the test that ran it", advance)
	}
	out := s.out
	out.kinds = maps.Clone(s.out.kinds)
	return out
}
