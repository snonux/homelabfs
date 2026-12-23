# Audit of the idle tasks, 2026-12-23

> **What:** a verdict for each of the 17 idle tasks, checked against `origin/main`
> 9ce81948. **When:** before you close, merge or order these tasks. Drop this file at a
> merge. **Sections:** Result; Urgent before 2026-12-25; Table; Evidence per task;
> Overlaps; Small rests; Stale text; Limits of this audit.

## Result

- **No task is DONE and none is OBSOLETE.** 16 are OPEN, 1 is LAB ONLY (`qc5`).
- Close nothing on this audit. Two tasks can be folded into others: `sc5` into `hb5`,
  `cb5` into the rest of `9b5`.
- `v55` is nearly done: one document is left to split.

## Urgent before 2026-12-25

Only `rc5` touches a single server. The other 16 cannot lose data or make a single-server
volume unusable: they are multi-server, off by default, features, tools or docs.

- **`rc5`, data:** I found no way in which its open points lose acknowledged data.
- **`rc5`, use:** with Trim off a volume fills for good. About 2,860 empty files, or
  16,384 operations, end in `NO_SPACE`; then at least 256 removes work, then none
  (`docs/NFS-guest-path.md:130-146`). Everything stays readable. The code that prevents
  this (Trim) is on main, but no daemon key reaches it.
- **It should not be rushed.** The rule for turning Trim on
  (`docs/spec/Durability/03-reuse-trim-performance.md:394`) asks for a passed power-cut run
  with trims. Runs r3 and r4 were without trim and are INCONCLUSIVE as a whole.
- **`9c5` is not on the list, but matters more.** A power cut inside a journal write can
  leave half a frame. Every start then refuses the volume, and the repair command is not on
  main (`docs/design/Torn-tail-repair.md`; code only on `origin/9c5-repair` eb5a4f31).
  Acknowledged data is intact.

## Table

| Task | Verdict | Size | Single-server risk | What is missing |
|---|---|---|---|---|
| hb5 | OPEN | large | no | Resync transport and driver, bootstrap from baseline plus suffix, a lease holder |
| ad5 | OPEN | large | no | Takeover in the daemon; the recovery libraries have no daemon caller |
| cw3 | OPEN | large | no | The real deployment adapter; the runner still checks for 9p |
| nv3 | OPEN | large | no | The canary snapshot tool and a tested restore |
| tr3 | OPEN | medium | no | A FreeBSD package, its build target, boot order, publication |
| v55 | OPEN | small | no | Split `docs/design/Storage-core.md` |
| mb5 | OPEN | large | no | Broker process, launch guard, authorizer, takeover side; one test |
| ya5 | OPEN | medium | no | A reviewed K01-K05 plan and fill, then the run |
| e65 | OPEN | large | no | C6 to C9; C6 to C8 wait for `mb5` |
| mc5 | OPEN | medium | no | Slice 2 (the restart), slice 3 (alarm), proof on Rocky |
| zb5 | OPEN | large | no | Readers on several workers, subtrees, several views, certificates |
| 9b5 | OPEN | large | no | The checkpoint producer in the daemon behind a key |
| qc5 | LAB ONLY | - | no | The f3 window, then one reviewed constant |
| rc5 | OPEN | medium | **yes: fills up** | Refusal with replication, daemon key, runbook, small findings |
| sc5 | OPEN | small | no | Durability review and merge of a finished branch |
| cb5 | OPEN | small | no | Blocked by `9b5`; no run sheet exists |
| r15 | OPEN | large | no | Two blocked branches, six slices, the daemon wiring |

## Evidence per task

### hb5: OPEN, large

- Demand "resync in the daemon": missing. `docs/spec/Checkpoints-W3-daemon-retention.md`,
  "Not done" 3, still lists it. `AdvanceResync` is called only from
  `internal/replication/simtest`.
- Demand "fsservice bootstrap": missing, the same list, item 4.
- No lease holder: `opts.retention` (`internal/daemoncli/replserve.go:72`) is set only by
  tests. The design is only on `origin/hb5-design` 2c331c89.
- Later-list item from `2d5` still true: `internal/replication/receiver/resync.go:585-594`
  continues over an artifact that is present without syncing its directory.
- `docs/spec/Checkpoints-W3-daemon-wiring.md`, "Before any lease holder", still has open
  items (1 to 4, 9, 10, 12, 14, 15, part of 16).

### ad5: OPEN, large

- `internal/daemoncli` and `internal/normalnode` import only
  `internal/recovery/transition` of the recovery libraries
  (`normalnode/transition_admin.go:17`, `transition_participant.go:39`).
- `docs/design/Core-client-io.md`, "Without takeover (task ad5)", says the same.
- Since 0b106aaf (`9d5` slice 6a) a new authority over earlier data is refused, so the
  missing takeover fails closed. `transition_participant.go` has yet to be bound to that
  refusal ("For 6e" in the same document).

### cw3: OPEN, large

- `docs/Live-smoke-runner.md:113-115`: the deployment, export and observability APIs "are
  not implemented yet".
- The runner still expects 9p: `internal/labrunner/smoke_driver.go:281,320,326-327` and
  `tools/lab/smoke-probe.py:150-153`.
- Obsolete in it: every 9p note. Still valid: the pinned adapter, checks of the NFS mount,
  identities of several origins, an uncertain completion.

### nv3: OPEN, large

- No canary snapshot tool: outside tests `zfs snapshot` is only in
  `tools/lab/power-cut-guest.sh:112,114`.
- `docs/spec/Backup-policy/01-policy.md:20`: "No canary restore has passed".
- On main as parts: `internal/snapshot` with `restore.Validate`, and `homelabfs snapshot`
  (`internal/daemoncli/snapshotcmd.go`).
- Missing: snapshot, hold and transfer; the artifact bundle with checksums; the restore
  into separate datasets; negative tests with a fake executor.

### tr3: OPEN, medium

- No package build: `magefile.go` has no such target and there is no `+MANIFEST`.
- `deploy/nfs-supervise/homelabfs_supervise` is an example that "nothing installs".
- `docs/Packaging-and-rollout.md:78`: "nothing is implemented yet" on the NFS path.
- Obsolete in it: the kernel and 9p module packages.

### v55: OPEN, small

- `tools/docs/oversized-docs.txt` has one entry, `docs/design/Storage-core.md` (1,415
  lines, 105,081 bytes). Its blockers `m65`, `ub5` and `ac5` are merged.
- The rest is on main: `check_doc_size.py` and `doc_index.py check` pass (run here); the
  other splits are in `docs/Index.md`; the tooling tests are in
  `tools/docs/test_docs_checks.py`; CI is `.github/workflows/docs.yml:39`.
- `internal/viewcontrol/README.md` went with `d55`.

### mb5: OPEN, large

- `docs/spec/Takeover/09-v1-authority-and-fence.md`, "Remaining slices of 8b5", items 4 to
  8: none is built. `PermitLaunch` and `CheckLaunch`
  (`internal/fencebroker/guard.go:24,51`) have no production caller; `fencebroker.New` is
  called only in tests.
- The test that `lb5-review-2` asked for (R2: A killed before the audit, then A, then B;
  the tombstone alone put back) is not there. The case "after a killed one" in
  `check_test.go` is another one.
- R1 (the key step in the runbook) is fixed: `docs/lab/Fence-store.md`, step 5.
- **Gap:** items 1 to 3 of that list (the store on real ZFS, its installation on f3, the way
  back from a damaged store) are in no task's title. `docs/lab/Fence-store.md` says "not
  run", and the report of `7b5` (fence-r2) does not mention the store.

### ya5: OPEN, medium

- Not LAB ONLY, because the plan and the fill are missing. No document in `docs/lab` plans
  K01 to K05 over CSI; `docs/spec/CSI.md:521` demands a reviewed one.
- The cases run off the lab: `internal/csiintegration`, `tools/integration/csi-nfs.sh`
  (`xa5`, 39f7ef46). `CSI.md:523` lists what they do not show: a cut link, the retry
  window, and a hard mount except in a VM. The guest's reboot is not run either.
- `docs/spec/CSI-deployment.md`: the manifests were never applied, there is no image, and
  the guest's filter rules are not installed by anything.
- K01 with a guest reboot needs `guest_vm`, so `qc5` comes first.

### e65: OPEN, large

- C1 to C5 are on main (dae1f494), listed with tests in
  `docs/spec/Emergency-daemon-wiring.md`.
- C6 (activation), C7 (admission), C8 (exit) and C9 (local-only, retention) have no daemon
  code. Without a guard source each start with the boot gate refuses (`ErrNoGuardSource`).
- The real blocker is the broker and launch guard of `mb5`. The lab runs E02 to E04
  (`docs/lab/Emergency-E01-E04-runbook.md`) are impossible before.

### mc5: OPEN, medium

- "Decide with facts": done, `docs/design/Restart-after-kill.md`.
- Slice 1: on main (91db093a), it only logs. `internal/daemoncli/supervise_verdict.go:23`;
  tests in `supervise_verdict_test.go`.
- "Pods cannot be unpublished before SIGHUP": solved by `7c5` (a845ec0c;
  `docs/spec/CSI-supervisor.md`, "The host API while it refuses"), except without usable
  records.
- Missing: slices 2 and 3 and the proof on Rocky.
- Not a data risk: synced data is safe, unsynced pages end in IO errors as documented
  (K01), and SIGHUP brings the volume back.

### zb5: OPEN, large

- Read-only views: on main (2c68862a), `internal/csihost/backend.go:135-136,449`; tests
  `nfscsireadonly_test.go` and `TestK05ReadOnlyView`.
- Several volumes: on main by `lc5` (03c2f262), `internal/csidriver/hosts.go`; tests
  `several_test.go` and `k05_test.go`.
- Missing, by `docs/spec/CSI.md:256-264`: subtree views (refused today,
  `internal/csidriver/controller.go:103`), several views of one volume, readers on several
  workers, and certificates (nothing issues or renews them, or checks that each daemon has
  its own CA).

### 9b5: OPEN, large

| Demand | State |
|---|---|
| Barrier behind an off-by-default key | On main, `all_origin_snapshot_holder` (394b29e6); `TestSnapshotHolderKey`, `TestSnapshotKeyAbsent` |
| Closure gate | `internal/normalnode/snapshot_gate.go`; `TestSnapshotGateHoldsEveryInstall` |
| R2, pins before the reopen | `TestRecoverInstallsPinsBeforeTheReopen`, `TestRecoverHoldsPinsWithoutTheAbort` |
| R3, abort and advance try pins first | `TestAbortTriesPinsBeforeTheReopen`, `TestServiceAdvanceTriesPinsBeforeTheReopen` |
| R4, sync once after the replay | `TestOpenLogSyncsWhatItReplays` |
| `Gate.Open` never ends another owner's closing | `TestSnapshotGateOpenKeepsOtherHolds` |
| Abort on a transition | `TestSnapshotServiceSeesATransition`, `TestAuthorityChangeEndsTheBarrier` |
| Capture in a real daemon | **Missing** |

- Every barrier is refused with "this daemon has no checkpoint producer"
  (`TestSnapshotRefusedWithoutAProducer`).
- The way there is in `docs/spec/Checkpoints-W3-producer.md:318-344`: "Not done" 2, 7, 10,
  12, 14, 15 and 16, then G-09 and RC21, then a key. That document says no task names G-09
  and RC21.

### qc5: LAB ONLY

- **Step:** the window on f3 of `docs/lab/Guest-vm-window.md` ("Prepared, not run"), for
  conditions 2 to 6 and 9 of `docs/spec/CSI-records.md`, "Before `guestVMReleased` may
  become true". Conditions 8 and 11 are by hand. Conditions 1, 7 and 10 are recorded there
  as met.
- Ready on main (f6bba081): `tools/lab/guest-vm-window.sh`, `guest-vm-host.sh`,
  `guest-vm-rocky.sh`, their tests, `TestGuestVMLabRehearsal`.
- Before it: the look at the changes since round 1 that the sheet asks for, if it has not
  happened, and the full suite on that commit. The gates `7b5` and `b55` have passed.
- **Rest after a green window (condition 12):** set `guestVMReleased`
  (`internal/daemoncli/nfscsi.go:106`, false today) in its own reviewed change.

### rc5: OPEN, medium

| Demand | State |
|---|---|
| Refuse Trim with replication | Missing. The only rule is "Trim requires Reuse" (`internal/fsservice/service.go:751`). No daemon can set Trim today, so nothing is exposed |
| Off-by-default daemon key | Missing. Nothing in `internal/daemoncli` sets `Storage.Trim` or `Storage.Reuse`; only `internal/nfsfront/nfsdev` and the power-cut tool do |
| Runbook for a full volume | Partly. The rule is in `03-reuse-trim-performance.md:245-259` (a larger limit); there are no operator steps |
| Sentence R3-N1 (wait for the pool, keep the lock file) | Missing in `docs` |
| Background pass compares `identity.json` with the index (`8d5`) | Missing: `internal/fsservice/background_pass.go` has no such check |
| Tests of `4d5` | Missing: symlink, FIFO, owner, write error (`internal/storage/redo_identity_test.go:62-77`) |
| Text "if nothing is to be mounted here" | Missing: `internal/daemoncli/initialize.go:163` |
| Mutants of `d55` | No test for the truncate at open (`internal/fsservice/execute.go:159`) or the kind check of Sync (`:184`) is known to me; the finding is the review's |
| Crash pins leave orphans (D45-1) | Open, `docs/NFS-guest-path.md:120-124` |
| The 150 seeds of `TestStopSeedsBlocked` | Done, a62bd2b1 in 2cebb90d |
| Half frame on a full ZFS dataset | Done, 9ce81948; the rest is `9c5` |

Not checked: the `promtool` run of the alert tests, and the settle line in `shortReclaim`.

### sc5: OPEN, small

- The fix is only on `origin/sc5-quiet-receiver` e79789d2, without a review.
- `docs/spec/Checkpoints-W3-daemon-wiring.md` still states the stop at 512 checkpoints
  ("Limits" 1, "Before any lease holder" 10).
- It stops confirming and loses nothing. Conflicts are likely in that document and in
  `retention_full_test.go`.

### cb5: OPEN, small once unblocked

- Not LAB ONLY: the daemon refuses every barrier (see `9b5`), so S01 and S02 cannot run.
- There is no run sheet or fill. S01 and S02 exist as simulations only
  (`docs/spec/Simulation/05-placement-and-snapshots.md:190`).

### r15: OPEN, large

- Slice 1 is on main (772ac14a): cross-volume Rename and Link in
  `internal/fsservice/transaction_service.go` and `transaction_planner.go`, with
  `transaction_*_test.go`. `NewTransactionService` has no production caller.
- "Lift the normal3 grant rejection": not done. `verifyNormalGraph` still answers "holds
  transaction kinds; use VerifyTxnGraph" (`internal/journal/record/normal_codec.go:130`),
  and the sequencer refuses public request documents
  (`internal/replication/sequencer/machine.go:118`, G-09).
- Not on main: the resume part (05234075, BLOCKED on C) and the verifier (c61ccf8f, BLOCKED
  on D). Both reviews are on `origin/r15-resume-review-2`.
- Before any wiring, transactions must ask the closure gate (`snapshot_gate.go`).

## Overlaps

1. **One task for the producer:** the rest of `9b5`, slice 6b of `9d5`, and the producer
   part of `hb5` are the same wiring. `cb5` is its lab step.
2. **`ad5` and slice 6e of `9d5`** are one piece of work. It needs the producer and the
   takeover side of `mb5`.
3. **`sc5` belongs in `hb5`**, as its first step: review and merge the branch.
4. **`e65` should depend on `mb5`**, not only on `205`.
5. **G-09** blocks both `9b5` and `r15`, and has no task of its own.
6. **`cw3`, `ya5` and `qc5`** are all acceptance on real hosts. Keep them apart, in the
   order `qc5`, `ya5`. The change of `cw3`'s checks from 9p to NFS is a small slice alone.
7. **`nv3`** needs `tr3` and the producer.

## Small rests, one line each

- `v55` to a doc task: split `docs/design/Storage-core.md` with `split_doc.py` and remove
  its line from `oversized-docs.txt`.
- `qc5` to its own change: set `guestVMReleased` after a green window, with a review.
- `mb5` to a new lab task: test the fence store on ZFS, install it on f3, and try the way
  back from a damaged store.
- `cw3` to a small task: replace the 9p checks in `smoke_driver.go` and `smoke-probe.py`.

## Stale text found (not changed)

- `docs/design/Restart-after-kill.md` says "`wc5` (not on main yet)"; it is merged
  (4fa91c29).
- `docs/Progress-report.md:113` calls the full-disk fix "in work"; it is on main
  (9ce81948).

## Limits of this audit

- Read only. I ran the two documentation checks and no Go test. A test named here exists; I
  did not run it.
- Lab results are taken from the documents on main, not measured again.
- In `hb5` I did not check the review findings H1 to H4, Q1, and N1, N3 and N4 of `7d5` one
  by one. They cannot change the verdict.
- Dependencies are taken from the task texts; I cannot see the database.
