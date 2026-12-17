# D45-1: the d45 diagnostic's ENOSPC, reproduced off-lab (task n45)

Status: 2026-12-17, cloud container (`uname -n`: `vm`). No lab access, no
product code, spec, fill or lab plan change. Finding D45-1 is from
zq3-d45-1 ([fill](results/20261217-d45-recall-timing-filled-plan/README.md),
[plan](D45-recall-timing-plan.md)): T1-T4 passed and were released. Then
`controller.py diagnose --name mapped-dirty-16` ran, and the guest's
`ftruncate` of `dirty` to 4 MiB got ENOSPC at its sequence 4 (after
`mkdir-exclusive`, `open-leaf` and `create-exclusive`). No mmap, MS_SYNC or
recall followed.

## Short answer

- **The operator's guess is half right.** The cause is the 4 MiB
  `Service.LogicalBytes` budget, and files written by T1-T4 are what fill it.
  But **releasing T1-T4 does not give the bytes back.** In the lab the four
  cases had already been released before `diagnose` ran, and the ftruncate
  still failed. Unlinked objects stay in the image as orphans and keep their
  size. The controlled runtime has no reclamation, so nothing ever removes
  them.
- **One byte already on the volume is enough.** The budget is exact
  (`<= 4,194,304`). T1-T4 leave 4,199 logical bytes, so any later 4 MiB file
  is refused.
- **T5 fails the same way** whenever it runs after T1-T4 on the same volume.
  This covers option D as written in [T5-replan.md](T5-replan.md), where the
  canonical batch runs T1-T4 first, and T5 at its canonical place in a full
  matrix. The deferral (z64) is the only reason no zq3 run has reached it.
- **Recommended default** (see [Choices](#choices)): for T5, run it as the
  first writer on a fresh run-owned volume, with T1-T4 credited by z15
  `resumed`. **No creditable T1-T4 exists today**, so this first needs a
  separate non-diagnostic run of T1-T4 (with T6-T11; T5 deferred) on the
  exact candidate, installed manifest, `guest.py` and `fd_attr` the T5 run
  will use. That is an extra VM window; see
  [Sequencing](#sequencing-the-credit-run-and-the-t5-run). For a d45 retry,
  make the diagnostic file fit beside T1-T4's bytes. That changes
  `guest.py`, so it must land before the credit run. No spec budget
  change. Nothing is changed yet; each route needs its
  own reviewed task and an off-lab rehearsal under the new rule in
  [Test-automation.md](../Test-automation.md#off-lab-rehearsal-of-every-new-lab-step-n45).

## Where the budget is and how it is counted

The value is pinned in four places. They must all agree:

| Where | What |
| --- | --- |
| `internal/runtimeprep/testdata/zq3-spec.json` `Service.LogicalBytes` | 4194304 |
| `internal/controlledruntime/runtime_config.go:185` | the runtime validator refuses any `Service.LogicalBytes` other than `4<<20` |
| `internal/daemoncli/controlled.go:26` (`OpenControlled`) | refuses limits other than "the full 4 MiB canary" |
| `internal/daemoncli/initialize.go:156` (`serviceConfig`) | `Limits{LogicalBytes: 4 << 20, ...}` |

The check that returns ENOSPC to a truncate:
`internal/fsservice/mutation.go` `admitPlan`. `prepareMutation` calls it for
every mutation (Create, Write, Truncate, Setattr, Link, Rename, Unlink,
Mkdir, Rmdir); see `mutation.go:338`. The controlled planning path
(`controlled.go:270`, `:329`) uses the same `planningConfig.logicalBytes`. The
check sums `Attr.Size` over **every object in the plan's image**
(`p.objects`, built from `image.Objects`). It returns `fsapi.NoSpace` (guest
errno ENOSPC) as soon as the sum would exceed `LogicalBytes`. `Statfs` uses
the same sum for `BytesFree` (`observation.go:94-104`).

What counts:

- **A regular file's logical size**: the end of its last write, or the size
  its last truncate set. Sparse ranges count in full: an ftruncate to 4 MiB
  charges 4 MiB at once, before any page is written. That is why the
  diagnostic failed at the ftruncate and not at a page write.
- **Symlink text length.** Directories are 0, and metadata is 0. Object,
  entry and receipt counts are separate limits in the same function
  (`storage.Limits`, default 4096 objects).
- **Unlinked objects, open or not.** Unlink only removes the name and drops
  `Nlink`. The object stays in `image.Objects` until a `Reclaim` operation
  deletes it (`internal/storage/catalog.go:334-357`). Reclaim comes only from
  `Service.reap` (`internal/fsservice/lifetimes.go`), and reap needs a
  `Config.Reclamation` policy. `Service.Controlled` **refuses** to serve when
  one is set (`controlled.go:80`: `s.config.Reclamation != nil` →
  `Permission`). `daemoncli` never sets one, and the package says "No
  production verifier is supplied". An `fsapi.Reap` without a policy is an
  OK no-op. So in the zq3 runtime, **removing a file never returns its
  bytes.** Truncating it to 0 first does: the object stays, but with size 0.

## T1-T4's files (fd_attr on, as in the d45 fill)

From `tools/lab/retained9p/guest.py` (case functions, `PAYLOAD_FILES`,
`FD_ATTR_PAYLOAD_FILES`):

| Case | File | Logical bytes | From |
| --- | --- | ---: | --- |
| T1 credentials | `group` | 12 | `"group-secret"` |
| | `group-tail` | 15 | `"full-group-tail"` |
| | `setgid/created`, `sticky/owned` | 0 | create only |
| T2 sync | `ordinary`, `sync`, `dsync` | 16 + 12 + 13 | name + `"-receipt"` |
| | `mapped` | 4096 | ftruncate 4096 |
| T3 metadata | `renamed` = `linked` (one object) | 8 | 16-byte write, then ftruncate 8 |
| | `peer-renamed` (fd_attr) | 19 | `"peer-rename-receipt"` |
| | open-unlinked `unlinked` (no name, no release entry) | 8 | `"retained"` |
| T4 namespace | `namespace` | 0 | create only |
| **Total** | | **4,199** | |

The leaf and payload directories add 0. T3's open-unlinked file is an
orphan from the moment the case runs, so even a release that zeroed every
named payload would leave 8 bytes.

## The reproduction (Go, exact zq3 spec values)

`internal/fsservice/d45_logical_budget_test.go`, run with `go test
./internal/fsservice/ -run TestD45 -count=1 -v`. The fixture reads
`Service` from `internal/runtimeprep/testdata/zq3-spec.json` and asserts
`LogicalBytes == 4194304`. It uses the real `Service` and `admitPlan` (the
same check the controlled path calls), the Unix permission policy and no
reclamation policy, as in the runtime. `diagnose` is `mapped_dirty_small`'s
first effect: mkdir the leaf, exclusively create `dirty`, then Truncate it
through the handle to 4 MiB.

| Test | Volume state before the 4 MiB ftruncate | Used bytes (Statfs) | Result |
| --- | --- | ---: | --- |
| `TestD45DiagnosticTruncateOnEmptyVolume` | (a) empty | 0 | **OK**, then 4,194,304 used |
| `TestD45DiagnosticTruncateBudgetIsExact` | empty, 4 MiB + 1 asked; and one 1-byte file present | 0 / 1 | **NoSpace** both (negative) |
| `TestD45DiagnosticTruncateAfterRetainedT1T4` | (b) T1-T4 retained | 4,199 | **NoSpace** |
| `TestD45DiagnosticTruncateAfterReleasedT1T4` | (c) T1-T4 released as `guest.py` releases (unlink files, rmdir dirs and leaf), then `Reap` | 4,199 | **NoSpace**: the bytes do not come back |
| `TestD45ReleasedT1T4ObjectsKeepTheirSizes` | fresh volume, then T1-T4 released: per-object image breakdown | 0, then 4,199 | fresh = root only; after release 18 unlinked objects, 9 sized (see below) |
| `TestD45RecordImageUnpinnedOrphansStillCount` | the d45 record's image: T1-T4 released, every lookup pin forgotten, then leaf + `dirty` | 4,199 | 21 objects, 2 linked, unpinned orphans 8 8 12 12 13 15 16 19 4096; **NoSpace** |
| `TestD45DiagnosticTruncateAfterZeroingRelease` | hypothetical release that truncates each payload file to 0 before its unlink | 8 | **NoSpace**: T3's orphan |

### What stays in the image (orchestrator follow-up)

The cloud review of the d45 record reports correctly that every T1-T4 case
was released. A release unlinks every `PAYLOAD_FILES` entry and rmdirs the
payload directories and the case leaf (`guest.py` `release_steps`). So "the
files were still on the volume" is **false for their names**. It is **true
for their objects and sizes**. `TestD45ReleasedT1T4ObjectsKeepTheirSizes`
exports the image before and after:

- **(b) A fresh zq3 volume** holds only the root directory, with size 0.
  `daemoncli` `initializeSource` appends one `VolumeInit` and nothing else.
  `runtimeprep` writes only host files, and the guest's retention records
  live outside the tested volume. Every other object after T1-T4 therefore
  comes from the harness.
- **(a) After T1-T4's release**, the root lists no entries and has `Nlink`
  2 and size 0. **18 objects remain**, all with `Nlink` 0:
  - 6 directories (4 case leaves, `setgid` and `sticky`), each size 0;
  - 3 empty files (`setgid/created`, `sticky/owned`, `namespace`);
  - 9 sized regular files: 8, 8, 12, 12, 13, 15, 16, 19 and 4096 bytes,
    **4,199 bytes in all**. These are the released payloads plus T3's
    open-unlinked file.

  There are no symlinks. The volume adds no file of its own. Neither the
  directories nor the case leaf carry any size. The whole charge comes from
  regular files whose names are gone but whose objects are never reclaimed.

The cause the tests support: the **budget is filled by the unreclaimed
objects of released files**, not by files still linked on the volume. This
is the review's reading of `admitPlan`, with one fact added: unlinking does
not remove the object, and in the controlled runtime nothing else does.

Red/green, honestly: the guess predicts (b) NoSpace and (c) OK. (a) and
(b) agree with it. For (c), the test was first written to the guess's
prediction (`want OK`) and failed: `(c) T1-T4 released: 4 MiB ftruncate got
NO_SPACE`. It now asserts NoSpace and passes. All seven tests pass on the
unchanged product code. They are characterization tests, so there is no
product fix to turn green.

The lab state is (c): `diagnose` runs after the release of every planned
case (`controller.py` and the plan's batch order). (c) reproduces D45-1.

## Why task 945 and h45 did not catch it

- **945** (`TestT5ScaleDirtyDrainRetirement`,
  [T5-scale-test.md](T5-scale-test.md)) took its `Views` and `Providers`
  values from `zq3-spec.json`, **but not `Service`**. Its rig
  (`internal/viewcontrol/controller_test.go` `newRigWith`) leaves
  `fsservice.Limits` zero, and `Service` defaults zero to **64 MiB**
  (`service.go:552`). It also starts on a **fresh volume**: the 4 MiB
  TRUNCATE is the first data on it. Either difference alone hides D45-1.
- **h45's** `tools/lab/retained9p/test_diagnostic.py` runs `guest.py`'s
  `mapped_dirty_small` against a local temporary directory. That is a host
  filesystem with no HomelabFS logical budget, and no T1-T4 files are
  present.
- **T5-replan** option D budgeted `Views.SourceBytes` ("one T5 on a fresh
  volume (the source-cut limit holds)"), not `Service.LogicalBytes`, with
  T1-T4 still run first on that volume.
- `controller.py`'s module docstring says release-then-next keeps "the 4MiB
  logical canary [from ever holding] two cases' payloads". That is true of
  the names, not of the logical bytes. Left unchanged (lab helper; not this
  task's scope). Noted here for the next harness task.

## Why `generate_test` lists 8 MiB

`internal/runtimeprep/generate_test.go` `specRefusals` has a
`"runtime canary": s.Service.LogicalBytes = 8 << 20` entry. It is a
**refusal** case (`TestGenerateRefusals`): every entry must be refused, and
names starting with `runtime ` must be refused by the actual runtime
validator (`runtime_config.go:185`). 8 MiB is listed to prove that a spec
cannot raise the budget above the pinned 4 MiB. It is not a supported value.
It was added in `8df3671` (2026-12-16). Any budget change must therefore
change this test, the validator, `OpenControlled` and `serviceConfig`, and
needs a new daemon candidate.

## The d45 record's image, reproduced exactly

The d45 record (commit `2811e036`,
`docs/lab/results/20261217-d45-recall-timing/README.md`) checked the evidence
offline. The newest retained cut before the refusal, 6 s earlier, holds 21
catalog objects. The only linked names are the step's leaf and its size-0
`dirty`. Nine unlinked objects with **no active pin** keep 8, 8, 19, 12, 13,
15, 4096, 16 and 12 bytes, 4,199 in all.

`TestD45RecordImageUnpinnedOrphansStillCount` builds that image and checks
it:

1. It runs T1-T4 and releases them. At this point 18 lookup pins are
   active, one per released object; the test asserts this.
2. It sends the FORGETs the guest's evict would send. Afterwards **no pin
   is active**.
3. It mkdirs the leaf, creates `dirty` and truncates it to 4 MiB.

The image after step 3 has **21 objects**. Two are linked (the leaf and
`dirty`, both size 0). The unpinned orphans with a size are exactly
**[8 8 12 12 13 15 16 19 4096]**. The truncate gets **NoSpace**. This is
the record's case: unlinked, unpinned objects are still counted.

## Should unlinked, unpinned objects count? Yes: not a product defect

The governing text:

- [Handles-and-locks.md](../spec/Handles-and-locks.md), "`Reap` requests a
  serialized sweep" paragraph. Zero-link objects with empty reference
  ledgers and no local lookup or open obligations are only **candidates**
  for reclamation. "With no verifier, or a verifier returning
  Busy/WouldBlock, **payloads and pins remain retained**." The same section
  says "No production verifier is implemented", and "A completed release
  without reclaim leaves a **retained orphan**". Having no pin does not free
  an object; only a proof-authorized RECLAIM does.
- [Filesystem-service.md](../spec/Filesystem-service.md), around line 271.
  The service caps "total logical bytes", and Statfs reports "admitted
  logical object/data capacity". A retained orphan's payload is admitted
  data still held in the workspace.
- [Checkpoints.md](../spec/Checkpoints.md), around line 888. "Callers must
  admit aggregate storage for every retained baseline, **orphan**, ... No
  unlimited-write or net space-recovery claim is made."
- The only text that could be read the other way is
  [Acceptance-profiles.md](../spec/Acceptance-profiles.md) line 51: "4 MiB
  maximum **live** regular-file payload". That is the workload fixture
  envelope for the whole fixture set, not the service's admission check.
  Even read as "linked only", a cap on what the workload may write does not
  say the service may admit bytes beyond what it still retains.

So `admitPlan` counting every image object is the specified behaviour, and
the fail-closed reading. It is **not a product defect**, so no product fix is
proposed and the zq3 default path stays as it is. Not counting orphans would
admit 4 MiB of new data while 4,199 bytes are still retained, so the cap
would no longer bound what the volume holds. That would be a spec change for
the distributed core's reclamation work, not for zq3.

What follows (the note's second branch): **the harness or plan must adapt.**
A step that needs the full 4 MiB, which T5 does ("no reduced canary"),
needs a fresh volume where it is the first writer. A step that does not need
the full 4 MiB, such as the diagnostic, must size its file below 4 MiB minus
the residue: at most 4,190,105 bytes, or 1022 pages, with T1-T4 at fd_attr
on. The harness's premise that release-then-next keeps the canary from
holding two cases' payloads is the defect. It is true of names, not of
logical bytes.

## Choices

The constraint: a 4 MiB file fits only when **no other logical byte is
charged on the volume**. Charged bytes include unlinked files, as long as the
controlled runtime has no reclamation.

| Choice | Works? | Scope | Trade-offs |
| --- | --- | --- | --- |
| 1. Remove T1-T4's files before T5 or the diagnostic | **No.** Test (c) shows the bytes do not come back. A zeroing release would still leave T3's 8-byte orphan (test "zeroing release"). | Harness change, and still fails | Rejected. Would also need a reclamation policy in the controlled runtime, which `Controlled` refuses by design. That is product work outside zq3's harness. |
| 2a. T5 on a volume without T1-T4's bytes: option D with T1-T4 credited by z15 `resumed` from an earlier released run on the same candidate | Yes, if T5 is the first writer on its run's fresh volume (every zq3 run gets a new volume: lv4 `p2-absent`, Phase 7 `runtime-volume-init.py`) | No spec, case, product or code change, but **not fillable today**. It needs **one extra VM window first**, for a non-diagnostic credit run. `check_resumed` (`controller.py:886-907`, `SAME_CANDIDATE` at `:411`; [zq3-run-plan.md](zq3-run-plan.md) around line 1911) credits a case only from an earlier non-diagnostic run with the same `candidate_manifest_sha256`, `installed_manifest_sha256`, `probe_sha256` (the `guest.py` digest) and `fd_attr`. zq3-d45-1 is the only run on candidate `88f79061`, and it is a diagnostic run, so its cases are never credit (`:904-907`). r40 ran on `9cd7f951`, which is superseded. | T1-T4 are not re-measured in the T5 run, which they do not need to be. Any change to the candidate, the installed kernel or modules, or `guest.py` between the credit run and the T5 run voids the credit, and the T5 run then starts at T1 and hits D45-1. Rehearse T5 off-lab at the exact spec on an empty volume first. |
| 2b. Diagnostic retry on a volume without T1-T4's bytes | Only with a harness change: `validate_diagnostic` refuses `resumed` on purpose ("a diagnostic run measures its own T1-T4") | Controller review | Loses the run's own T1-T4 recalls, which the d45 decision rule counts (10 unperturbed DOMAIN recalls). Reverses an h45 decision. |
| 2c. Diagnostic file sized to fit beside T1-T4: at most 4,194,304 − 4,199 = 4,190,105 bytes, so 1022 pages (4,186,112 bytes, 4 MiB − 8 KiB) | Yes | One `guest.py` constant (the step is already its own kind, never T5) and its test | Keeps T1-T4 in the same run and keeps 16 dirty pages. The file is 0.2 % smaller, and T5-lab-timing ties ledger save size to file size, so it is not byte-identical to T5's shape. The size is coupled to T1-T4's bytes, and the new rehearsal rule pins that coupling. |
| 3. Reviewed spec budget above 4 MiB (for example 4 MiB + 64 KiB) | Yes, for both | Largest: the spec, `runtime_config.go`, `OpenControlled`, `serviceConfig`, the `"runtime canary"` refusal test, a new daemon candidate with full re-admission, and every T5 and view budget note derived from 4 MiB (T5-replan, T5-scale-test, source cut) | Changes a value the code pins deliberately ("the full 4 MiB canary is preserved"). Touches the daemon build when the direction (Direction.md) is to make one zq3 run finish. |

**Recommended default** (safest, smallest scope; Paul's rule of
2026-12-15, recorded here and on the task). Since the spec says orphans
count, the product stays unchanged, and only the plan and harness adapt:

- **T5: choice 2a, in two runs.** First, a non-diagnostic **credit run**:
  T1-T4 released, T5 deferred, T6-T11 as in r40. No creditable T1-T4
  exists today (row 2a), so this run is the prerequisite, in its own VM
  window. Then the **T5 run**: it credits T1-T4 from the credit run by
  `resumed` and dispatches only T5, so T5 is the first writer on its fresh
  volume. Both runs use the identical candidate, installed manifest,
  `guest.py` (`probe_sha256`) and `fd_attr`. There is no spec change and no
  product change. Before the T5 fill, T5 is rehearsed off-lab at the exact
  spec on that volume state.
- **d45 retry: choice 2c.** The diagnostic file is sized to fit beside
  T1-T4's 4,199 bytes, rounded down to whole pages. This is a small harness
  task with its own review. Until it is done, no diagnostic fill.
  **Ordering:** 2c edits `guest.py`, which changes `probe_sha256`. So 2c,
  and every other `guest.py` change the T5 run needs (for example a
  T5-only deadline, T5-945-1), must land **before** the credit run. After
  the credit run, `guest.py` must not change until the T5 run has
  finished. Otherwise the credit run's T1-T4 can never be credited.
- **Choice 3 is deferred.** It is needed only for a full T1-T11 run with
  T5 at its canonical place. Decide it together with T5-replan's full-matrix
  question, after option D has measured T5's time.

Nothing in the spec, the lab plan, the fill or any tool changes in this
task.

## Sequencing: the credit run and the T5 run

The observer has decided, under Paul's standing rule, that **zq3 completes
when T5 passes in its own run, and T1-T4 plus T6-T11 hold in one other run,
both on the same candidate and spec.** That other run (the companion) can
be the non-diagnostic credit run above, provided it comes before the T5 run
on the identical candidate and probe. One VM window then serves twice: its
T1-T4 are the companion evidence and also the T5 run's `resumed` credit.

**Does the plan's sequencing allow a run that skips T5 and still continues
to T6-T11? Yes, with today's code.** zq3-r40 did exactly this:
- `controller.py` `DEFERRABLE = {"mapped-pressure"}` (around line 382)
  lets a plan defer T5 with a reason.
- `planned_cases` (around line 941) is CASES minus the deferrals.
- `syscall_batch_success` becomes true once every planned case is released
  (around line 1671).
- `check_step_order` (around line 1443) gates the lifecycle steps T9-T11
  only on `syscall_batch_success`: "every planned (non-deferred) case
  payload released. A deferred case never ran, so it holds no payload that
  could still be retained."
- T6, T7 and T8 are not controller cases. They run after the last planned
  release ([zq3-run-plan.md](zq3-run-plan.md) around line 1945).
- Only a diagnostic plan refuses lifecycle steps (`lifecycle`, around line
  1800).

The credit run is therefore an ordinary non-diagnostic plan with T5 in
`deferred` and no `diagnostic` key. `check_resumed` does not refuse a run
whose state also holds lifecycle steps or ended after T10's FENCED restart:
it checks only the credited case's `released` entry, its correlation and
its release terminal.

In order:
1. Land every `guest.py` change either run needs (2c, any T5 deadline),
   then build and admit the candidate.
2. **Credit and companion run:** T1-T4 released, T5 deferred, T6-T11. This
   is a non-diagnostic plan.
3. **T5 run:** a fresh volume, T1-T4 `resumed` from run 2, and only T5
   dispatched. Same candidate, installed manifest, `probe_sha256` and
   `fd_attr` as run 2. T6-T11 are not in scope.
4. The record lists each test with the run that passed it. zq3 counts as
   complete under the observer's rule only if run 2's T1-T4 and T6-T11 and
   run 3's T5 all pass on the same candidate and spec.
   `zq3_acceptance_complete` in the controller stays false; that is tool
   output, not the observer's verdict.

A d45 diagnostic retry, if still wanted, is a separate diagnostic run. Its
cases are never credit. It can run before step 2 or after step 3, but never
between them if it needs a `guest.py` change.

**Proposal: a cross-run acceptance check (task v45, 2026-12-17; not
implemented, no code changed).** `controller.py` has no zq3 acceptance
computation: `zq3_acceptance_complete` is a constant `false` in the fresh
run state (around line 1578), never set true, and the tests
(`test_lifecycle_steps.py`, `test_resume.py`, `test_correlate.py`,
`test_diagnostic.py`, `test_preparation.py`) assert that it stays false. It
therefore encodes neither the old rule ("T1-T11 in one run") nor the
[changed rule](../Direction.md#zq3-completion-rule--changed-2026-12-17), and
nothing in it has to change for the two-run route. A per-run field can never
become true under the changed rule, because completion needs two runs. If a
tool verdict is wanted, the smallest change would be:
1. Keep the per-run `zq3_acceptance_complete` false and document it as
   "this run alone never completes zq3".
2. Add a separate, read-only cross-run check (for example a `correlate.py`
   or `controller.py` subcommand) that takes the companion run's and the T5
   run's `plan.json` and `state.json` and returns complete only if: both
   plans pin the same candidate manifest, spec digest, `probe_sha256` and
   `fd_attr` choice; the companion released T1-T4 (not `resumed`), declared
   only T5 `deferred`, and records T6-T11 as passed (run record and
   `correlate.py` outputs; T11's `k04_basis` reported as is,
   `host-exchange` staying weaker); the T5
   run credits T1-T4 by `resumed` from exactly the companion's run ID and
   state digest and released T5 itself; neither is a diagnostic plan; and
   each record names the other run ID.
3. Tests: one positive pair, plus negatives for a different candidate or
   spec, r40 as companion, a diagnostic companion, a missing T6-T11 step,
   and a T5 run resumed from another run.
This would need its own task and review; until then the verdict is the
observer's, from the two run records.
