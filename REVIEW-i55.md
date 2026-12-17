# Review round 1 for task i55

Reviewer host: `vm` (`uname -n`), cloud container. Branch reviewed:
`claude/write-scaling-test-counters-34imei` at `91b87a0`, one commit on
`origin/main` (`c50b7c9`, merge base `d55b108`).

```text
Review round 1 for task i55
Checks run:
- Read AGENTS.md, docs/Direction.md "Current direction", docs/Performance.md
  (Paul 2026-12-17 section), docs/Test-automation.md; no lab, guest-path or
  Takeover code touched.
- `ask info i55` and crap-check.sh: not available in the cloud (not counted
  as blockers).
- go build ./... : ok. go vet on the changed packages: ok. gofmt -l internal/:
  clean. golangci-lint: not run (installed binary is built with go1.25, the
  module targets go1.26; tool limit, not a finding).
- go test -count=1 -timeout 60m ./internal/{workstats,fsservice,apply,storage}
  ./internal/journal/... : all ok (fsservice 46 s).
- go test -race -count=1 -timeout 60m on the same packages: all ok
  (fsservice 273 s, apply 126 s, segment 71 s).
- go test -v -run TestWriteWorkBounded ./internal/fsservice: all four SKIP as
  known failures (f55, g55, files, total data), each far over its bound
  (history hashed 1.07 MB -> 3.85 MB; file size 0.76 MB -> 37.9 MB; files
  syncs 56 -> 938; data hashed 1.37 MB -> 152 MB).
- Mutants (separate worktree):
  M1 bound loosened (factor 2 -> 1000): history FAILS "now within its bound:
     remove its knownFailures mark (f55)". Killed; the mark-removal check works.
  M2 "history" mark deleted: FAILS "grows with history". Killed.
  M3 HashedPayload stops adding to Hashed: workstats TestCountersAndSub FAILS.
     Killed.
  M4 segment/reader.go RecordRead(len(data)) -> RecordRead(0): segment and
     fsservice still pass. Survived (see NON-BLOCKING 1).
  M5 mutation.go admitPlan Visited(len) -> Visited(0): files test still skips
     (other counters grow). Survived (same note).
- No test file at the merge base deleted or edited (diff adds
  write_scaling_test.go and workstats_test.go only).
- No golden, wire or on-disk format touched. Every hook is a single atomic add
  after the existing work, on the success path, with no change to results,
  ordering or error returns (read: record/frame.go, segment/{reader,writer,
  recovery}.go, storage/{catalog,image}.go, apply/{progress,replay}.go,
  fsservice/{plan,mutation}.go).
- Spot checks against the code: Export runs 3x per unit (fsservice plan for
  the write, for the sync, apply/advance.go:108), syncObject = 2 file + 4 dir
  syncs per regular object (storage/image.go:429-457), 1000 files x 6 x 3 =
  18,000 of the 18,038 fsyncs in the table; progress budget 256 MiB default,
  r.used cumulative over the Replay's life, no progress image removed
  (apply/advance.go:75-125, apply has no Remove of images). (c) and (d) causes
  and the l55/m55 proposals match the code.
- f55 conflict check: branch claude/commit-cost-journal-history-r16bgk
  (7506083) does not touch segment/reader.go today; `git merge-tree` reports
  content conflicts in README.md and docs/Performance.md (both insert at the
  same place). Code merges cleanly.

BLOCKING:
- docs/Performance.md:31 and :54-58 (table column "Reread records / bytes"
  and the History cause), problem: the count is described as "journal records
  and bytes read back", but RecordRead sits only in segment.Reader.next
  (reader.go:149). Every commit opens a fresh reader via segment.NewReader,
  which first runs segment.Recover over the whole stream
  (reader.go:50, recovery.go:190 -> consume), and that pass is not counted.
  So the column shows one of the two read passes: at 1000 commits it says
  4.9 MiB reread while the physical Read column shows 10.0 MiB, and f55
  measures the reread as about twice the journal. "Each commit's
  apply.Advance reads the whole journal ... One unit rereads about two
  records per earlier commit" therefore understates the reread by half and
  omits Recover. How to see it: grep RecordRead (one call site); compare the
  Reread and Read columns in the history rows. Fix: either count records in
  the Recover scan too (one atomic add next to consume in recovery.go) and
  regenerate the table, or relabel the column as "records returned by
  segment.Reader (the Recover scan reads them again)" and name Recover in the
  History cause. Docs or one hook only; the bounded tests are unaffected.

NON-BLOCKING:
1. No test pins the core hooks: removing RecordRead or admitPlan's Visited
   (M4, M5) passes every test, because the bounded tests are skipped and
   other counters still grow. Suggest one small fsservice test asserting that
   one write+commit makes every workstats counter non-zero, so a lost hook
   cannot make a fixed dimension look bounded later.
2. Dimension coupling: (b) builds the file with 1 MiB journal writes, (c)
   creates files one command each and (d) writes 16 MiB through the journal,
   so all three also carry history. Once g55 or the files/data tasks land,
   their tests will keep skipping until f55 lands too. The doc says this for
   (c); suggest saying it in the knownFailures comments ("needs f55 as well")
   so a fixing task is not misled by a skip that remains.
3. Isolation: no test in internal/fsservice calls t.Parallel, and top-level
   sequential tests never overlap parallel ones, so other tests cannot disturb
   workstats while these run. The only goroutine in the service
   (service.go:415, Protocol.Protect) is not used by the local validation
   fixture. A future t.Parallel test in fsservice would add noise; the warning
   comment covers it. Bounds are not flaky under -race or load: they are on
   deterministic counters only (time is logged, never compared), and today's
   overshoot is 3.6x-110x; -race gave the same verdicts.
4. Bound strength: 2x small + slack at a 10x (history), 64x (file size), 50x
   (files) and 256x (data) step catches linear growth and anything above
   about log growth. Reasonable.
5. docs/Performance.md "6 fsyncs per object": directories have one file, so 5;
   true for the (c) measurement (empty regular files).
6. record/frame.go puts the workstats import in the standard-library group
   (gofmt accepts it; goimports would move it).
7. README.md: one paragraph line runs to about 150 chars ("and 10 to 369 ms
   ... Each commit also writes a whole catalog image"); rewrap.
8. Merge with f55: resolve the README/Performance.md conflict by keeping both
   paragraphs; f55's "History: root cause found" text and i55's table should
   agree on Recover + Advance (see BLOCKING).

Verdict: BLOCKED
```
