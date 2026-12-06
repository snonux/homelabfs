package controlledruntime

import (
	"os"
	"testing"
)

// raceSized reports whether the package's T1 replays take their -race
// schedule (task eu4): under -race, unless HFS_RACE_FULL is set to run the
// plain go test schedule by hand. The package logs about 165 KB under
// -race -v, so its -race cost is CPU, not output: the assembled runtime's
// request path instrumented by the race detector. Measured 2026-12-06 with
// GOMAXPROCS=4 (go test -race -p 1): the package took 1641 s, the
// sequential tests about 345 s, then the parallel phase was held up by
// TestZQ3T1CredentialsReplay's four sequential replays (1200 s: 458 s and
// 400 s without advance, 171 s and 170 s with it) beside
// TestZQ3T1ReplayDetectsNonCachelessGuest's two (862 s) and
// TestZQ3T1PeerConflictReplay (340 s).
//
// No replay shrinks and no assertion changes: a T1 replay is fixed-size
// (it replays T1's exact syscalls). Only the schedule changes. The replays
// whose checks see host time only through the wait windows' capped
// allowance (recallModel.since caps it at hostOverheadAllowance; plain go
// test already runs three replays at a time) run as parallel subtests
// (t1RaceParallel). The two whose figures include uncapped measured host
// time, TestZQ3T1CredentialsReplay's runs with advance, run alone in the
// sequential phase (TestZQ3T1CredentialsReplayAlone). A race-sized build
// logs their measured budget instead of asserting it (t1BudgetVerdict:
// the detector inflates host work 4-6 times, so the figure measures the
// detector, not the lab); plain go test, or HFS_RACE_FULL=1, asserts it.
// Nothing is skipped, so the -race run still executes every replay; what it
// no longer does is run those two beside other replays, an interleaving
// plain go test still covers.
//
// HFS_RACE_FULL=1 restores the plain schedule and the measured assertion
// under -race, but not the old spin: mappedReadNative's backoff applies in
// every build.
//
// Independently of -race, mappedReadNative backs off instead of spinning
// while a native cell is unanswered, which frees the cores the parallel
// replays share.
func raceSized() bool {
	return raceSizedFor(raceDetector, os.Getenv("HFS_RACE_FULL"))
}

// raceSizedFor is raceSized's rule for a build (race) and an HFS_RACE_FULL
// value (full), separate so that tests can check every combination.
func raceSizedFor(race bool, full string) bool {
	return race && full == ""
}

// t1RaceParallel makes a T1 replay subtest parallel under -race
// (raceSized). Only replays whose checks read host time at most through
// the capped wait allowance may call it.
func t1RaceParallel(t *testing.T) {
	t.Helper()
	if raceSized() {
		t.Parallel()
	}
}
