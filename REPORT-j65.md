# Report: 3c5, 4c5 and j65 (drop at merge)

Branch `j65-storage-tests`, from `origin/main` at `4db45f14`. `uname -n`: `vm`.
Tests and one doc only; no product change. No lab host was contacted.

| Task | Commit | What |
|---|---|---|
| 3c5 | `5d6d3b33` | The time part of the apply work bound tolerates load and still fails for growth |
| 4c5 | `83652375` | A hung crash child is a named failure; the known cause of the hang is fixed |
| j65 | `b1012f35` | Progress plants are checked; file cases with Reuse on; inventory brought to S5/S6 |

## 3c5

**Changed.** The exact counts (allocated bytes, index records read) keep
their bounds and come from the first round, as before. Only the time is
measured again, for up to 10 rounds with growing pauses (about 5 s), and the
fastest is compared.

- Red first (1 round): `TestApplyWorkTimeToleratesLoad` failed, "work of one
  reclaim Apply grows with the catalog: fastest time 31.316µs -> 5.462474ms".
- Mutant kept as a test (`TestApplyWorkTimeFailsForGrowth`: a recheck of
  in-memory maps at every Apply): still about 1 ms after 10 rounds, bound
  about 0.38 ms. The counts do not see this one; only the time does.
- Product mutant (a scan of the objects bucket in `Store.Apply`, reverted):
  all three rows failed on bytes, records and time.
- Load: 20 runs of the three tests, all 60 passed. 48 CPU spinners on 4 CPUs
  ran for the first 9 minutes only, about the first eight runs; the rest ran
  without that load.

## 4c5

**Changed.** A child that reports nothing for 5 minutes gets SIGQUIT, then
SIGKILL, and its case fails with its name and all goroutine stacks. Cause of
the known hang (N5 of m65's review): the kill's goroutine enabled the
hard-limit hook, so on a loaded host the worker could pass the hook first
and wait for ever. The hook is now enabled before that goroutine starts.

- Red first (old order, goroutine delayed 3 s): both hard-limit cases failed,
  "hard-limit-wait#1/live: the child hung: no report for 30s, op -1 in
  flight", with the worker in `Store.waitLayer`.
- Now `TestHardLimitArmIsNotLate` and `TestHungChildIsNamed` pass.

## j65

1. **Progress plants.** `checkPlanted` requires the planted leftover, byte
   for byte, after the open. Red first with a plant that plants nothing for
   `applied-tmp-written` (m65's surviving mutant 4): that row FAILED, the
   other three passed.
2. **Killed `initVolume`.** Built, not only listed:
   `daemoncli.TestInterruptedVolumeInitIsRefused` plants the directory
   without `volume.json` and with an empty one. `inspect`, `mount` and a new
   `volume-init` refuse it, and nothing in it changes.
3. **Inventory at S5/S6.** The old table assumed fresh roots at every start.
   With Reuse on, `format.json`, `index.db`, the payloads and the progress
   root are read again, and no file step had a case for that. Added:
   33 table cases with Reuse on, `TestPartialFormatIsRefused`,
   `TestProgressPlantReachesReuse` and, for nfsdev's new `REUSE` pointer,
   `nfsfront.TestReusePointerLeftovers`. The store's checkpoint and
   publication files are still not written by a service path: the S5 record is
   a key in `index.db`. S5's 12 points all have cases.
   Mutant (reverted): `holdsStore` looks for `index.db` instead of
   `format.json`. The first-start format cases and
   `TestPartialFormatIsRefused` failed ("fresh replay destination").
4. **Long functions.** `tableCases`, `TestCrashCoverage` and `reopen` were
   already under 50 lines on main. `crash` and the child's `workload` were
   over and are split, as this change touches them.
5. **Doc wording.** `checkProgress` and the other rows in
   `docs/design/Storage-crash-harness.md`.

**No product fault found.** Two observations, neither reproduced as a fault:

- `nfsdev` writes `REUSE` after `fsservice.New` has opened trimming. A trim
  before the pointer is durable, then a kill, would leave a trimmed journal
  that no pointer's workspace serves. I could not produce it: 5 runs through
  `OpenTrimming`, and 3 with every commit slowed by 200 ms, trimmed nothing
  until a command arrived, and none can arrive before the pointer. I did not
  try a volume whose start sweep has orphans to reclaim.
- `nfsdev.Init` does not sync the directory after creating `volume.json`
  (the daemon's `initVolume` does). Only a power cut could show it.

## Checks (on `b1012f35`)

```
TMPDIR=/dev/shm/hfs go test -count=1 -timeout 60m ./internal/storage/storagecrash        ok 276.556s
TMPDIR=/dev/shm/hfs go test -race -count=1 -timeout 60m ./internal/storage/storagecrash  ok 750.227s
go test -count=1 -timeout 60m   storage 75.5s, apply 38.3s, failpoint 0.1s,
                                fsservice 140.6s, daemoncli 41.4s, nfsfront 124.6s       all ok
go test -race -count=1 -timeout 60m   storage 214.1s, daemoncli 46.8s, nfsfront 255.2s   all ok
go build ./... ; go vet ./...                                                            clean
GOOS=freebsd CGO_ENABLED=0 go vet  storage, nfsfront, daemoncli                          clean
tools/docs: check_readme_size, check_doc_size, doc_index check, check_links, 63 unit tests  OK
```

- `golangci-lint`: nothing in new or changed lines. Older findings left
  alone: `apply_local_test.go:559` (QF1001), 7 errcheck in `nfsfront` tests.
- Not run: `-race` of `apply`, `fsservice` and `failpoint` (not changed);
  storagecrash in full on a disk.
- `git merge-tree` with `origin/main` (`8b6fb3d6`), 0c5 (`c6ae5da5`) and 2c5
  (`02afe122`): no conflict with any of them. The merged trees were not tested.

## Decisions

- All five points of the j65 record were done.
- No edit to the functions 0c5 and 2c5 change; new tests are in new files.
- `runCase` (55 lines) and `arm` (54) stay as they are: just over 50, and not
  named by the task.

## Left open

- No test kills a real `initVolume` or `writeReusePointer`; the cases plant
  the state a kill leaves. The daemon has no crash points of its own.
- The two observations above, if they should become tasks.
- The cards could not be annotated from here (`ask` is not available).
