Review round 1 for task c65

Branch: origin/claude/storage-reclaim-pin-flake-yh5bxw (one commit, ab91647) against origin/main.
The branch path in the brief was garbled (a scratchpad path); the branch was taken from the task title.
Reviewer host (`uname -n`): vm

Checks run:
- No `ask` CLI and no crap-check script in the cloud (not counted as blockers); criteria taken from the task text in the brief.
- Read AGENTS.md and docs/Direction.md "Current direction". Diff is test-only (internal/storage/apply_local_test.go, +96/-18): in scope, no wiring, no default path change, no v1/E2 golden or format touched, no docs touched, no Takeover code. No test removed (0 `-func Test` lines).
- `go build ./...`: ok. `go vet ./internal/storage`: ok. `gofmt -l internal/storage`: clean.
- `go test -count=1 ./internal/storage`: ok (16.7s). `go test -race -count=1 ./internal/storage`: ok (110.6s).
- Importers of internal/storage, plain, `-count=1` (includes the frozen 9p packages controlledruntime, viewcontrol, guestbridge, runtimeprep, controlledvalidation, without -race): apply, checkpoint, controlledruntime, controlledvalidation, daemoncli, fsservice, fuseadapter, guestbridge, logicalview, normalnode, replication/..., sim, viewcontrol, runtimeprep: all ok. The change is in a _test.go file, so importers cannot see it; run per the card.
- Flake reproduction under load (4 CPUs; two parallel `-race` runs of the whole storage test binary as stress):
  - origin/main test, `-race -count=5 -run TestApplyWorkBoundedByCatalog`: 2 of 5 subtest failures.
  - c65 test, same load: 5 of 5 pass; reclaim fastest time 181-194 us -> 560-628 us (about 3.3x against the 8x+100us bound); index records read 6 -> 6; allocation flat.
- Mutants (each reverted afterwards; tree clean):
  1. Task mutant, reclaim pre-S4b shape: whole-name scan (`cat.all(index.Entries, ...)`) in installReclaim before the pin lookup. KILLED on all three bounds: allocated 11432 -> 703192 B; index records read 22 -> 2054; fastest 27 us -> 1.08 ms.
  1b. Same mutant with the time bound disabled (factor 1e6): still KILLED on bytes and reads, so the strict counters prove "no scan" without the timing.
  2. rmdir: whole-name scan before the Rmdir live-child check (overlay.go:450), time bound disabled: KILLED (records read 23 -> 2055, allocated 19232 -> 710992 B).
  3. Test mutant: countingReader.Scan stops counting, plus mutant 1, time off: reads 6 -> 6, so the Scan counting is what catches the scan (allocation still catches it here).
  4. Test mutant: drop the flushLayer in countIndexReads, plus mutant 1, time off: PASSES (bytes 6680 -> 55448, reads 6 -> 6). The flush is load-bearing and the commit's reasoning for it (a scan of the in-memory layer is not counted and stays under 2x+64 KiB) is true.
- Race safety of the index swap: the commit goroutine reads `l.ix` off the lock, but flushLayer waits for its `done`, and every later commit starts under `s.mu`, which the swap holds; nothing applies between flush and swap. `-race` run clean.
- Claims in the commit message checked: mutant numbers, "old median bound caught it by time only" (mutant 4 reproduces 6.7 -> 55 KiB), "Red first:" (original test fails under load, reproduced here 2/5). True.
- Doc checks: no docs changed; not run.

BLOCKING: none

NON-BLOCKING:
- internal/storage/apply_local_test.go: applyWorkAt is 58 lines (was 54 at main, already over the 50-line rule; grew by 4). Moving the sample loop into a helper would bring it under.
- The time bound is now loose (8x+100us, fastest of 15); it is no longer what proves "no scan", the index-read and allocation counts are. The comments say so; fine. The reclaim own time still grows ~3x from 16 to 2048 files with flat counts (recorded as a gap in the commit); worth a follow-up task if it matters.
- docs/Performance.md S4b rows still quote median times from the old measurement; optional to add a line that the test now judges time by the fastest of 15 and bounds index reads.

Verdict: PASS
