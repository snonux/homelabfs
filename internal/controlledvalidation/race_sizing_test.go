package controlledvalidation

import (
	"os"
	"testing"
)

// raceSized reports whether the package's fixed-size full-page fixture
// skips (task eu4): under -race, unless HFS_RACE_FULL is set to run it by
// hand. The package logs about 25 KB under -race -v, so its -race cost is
// CPU, not output. Measured 2026-12-06 with GOMAXPROCS=4 (go test -race -p
// 1): the package took 481 s, 385 s of it in
// TestReaddirCleanupFullPageWithinRealDefaultCredits. Its seed creates 256
// directory entries through the real controlled journal, and every
// ApplyControlled re-reads and re-validates the whole journal history
// (apply.readHistory), so the seed is quadratic in the entry count; under
// -race the checkptr-instrumented record decoding takes about half the
// package's CPU.
//
// The 256 entries cannot shrink: the test proves a full READDIR page (the
// protocol's 256-entry limit) is closed within the real default credits,
// so a smaller page would test something else. It therefore skips under
// -race and keeps running in plain go test. What the -race run no longer
// catches: a data race that only a full 256-entry page's cleanup reaches.
// The cleanup path itself still runs under -race in the smaller
// READDIR_CLEANUP tests (TestReaddirCleanupRejectsChangedOwnership...,
// TestReaddirCleanupAtomicFailureReopenAndRetirement and the recycle
// tests), which seed 2-3 entries.
func raceSized() bool {
	return raceDetector && os.Getenv("HFS_RACE_FULL") == ""
}

// skipUnderRace skips a fixed-size test under -race (raceSized) with why.
func skipUnderRace(t *testing.T, why string) {
	t.Helper()
	if raceSized() {
		t.Skipf("fixed size, skipped under -race (task eu4; HFS_RACE_FULL=1 runs it): %s", why)
	}
}
