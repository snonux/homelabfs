# Storage crash harness (S4 plan 4.4, task a65)

> **What:** the crash harness `internal/storage/storagecrash` of
> [Storage-core-S4-plan](Storage-core-S4-plan.md) 4.4: named crash points,
> SIGKILL of a child process at a named point, reopen and compare with the
> acknowledged model; its hook x outcome table and findings (F1, F2,
> fixed by task b65; d65's F3, fixed by task f65); the inventory of every
> file the service creates outside the journal, each with its crash case
> (task g65). Since task k55 part 1 (S5) it also runs cases with storage
> reuse on (`recover` arm, the S5 points, a seeded soak of them and the
> trusted-checkpoint mutant), since part 2 (S6) cases with journal
> trim on as well, and since task m65 (S6b) every kill point of the S6b
> plan with its case.
> **When:** when adding a crash point or a file the store writes, or when
> touching segment rotation, start, the checkpoint record, the reuse of
> the store or the trim.
> **Sections:** how it works; file inventory; storage step S5 cases;
> storage step S6 cases; storage step S6b cases; coverage table; findings;
> gaps.

Task a65, 2026-12-18, cloud container (`uname -n`: `vm`), on main at
`2781a8f6` (S4b complete).

## How it works

- **Named points.** `failpoint.StorageNames()` registers the apply
  boundaries (`apply.` plus the `apply.Boundary` value) and the store's own
  points (`storage.apply-overlay-built`, `payload-written`, `sum-updated`,
  `apply-merged`, `cut`, `commit-pages`, `commit-meta`, `commit-reread`,
  `layer-dropped`, `hard-limit-wait`, `index-reset`, `index-keep`; since
  g65 also `format-marker`, `format-dirs`, `index-created`, `object-dir`,
  `object-identity`, `object-payload`, `payload-unlinked`). The store
  hits them on `storage.Config.Failpoints`, which production leaves nil;
  only a `failpoint.NewForTesting` registry can enable one. The segment
  writer's rotation stages come through its existing
  `segment.Options.Failpoint` (`segment.before-rename`, `before-create`,
  `after-create`).
- **Kill.** A child test process (re-exec of the test binary) serves a
  disposable volume through `fsservice.New` on the `os` backend (real
  bbolt, interval 2 KiB so the layer cuts every few commands) and runs a
  seeded workload: create, write, truncate, rename, unlink, and reap
  (unlink while open, then release). The chosen hit of the point blocks;
  a watcher sends SIGKILL to the child. Arming: during the workload
  (`live`), during the replay of a second start (`replay`), or just before
  the release of the first reap (`reap`: hit 1 is the release frame, hit 2
  the reclaim frame). `restart` (task b65) chains two children: the first
  is killed at `segment.after-create` (hit `cut1` or `cut3`), leaving an
  empty next segment; the second starts the volume again and is killed at
  `segment.before-remove` or `after-remove`, inside its start's first
  journal recovery (the harness passes the segment seam to
  `Segment.Recovery.Failpoint` too). Such a workspace dies before its data
  root is formatted; the preservation check then wants that root empty.
- **Oracle.** The child reports on fd 3 before and after every mutating
  command. The parent builds the model from the acknowledged commands,
  reopens through the real open path in a fresh workspace, plants the
  crashed workspace's `index.db` in the new data root at `index-reset`, and
  reads every name and byte back: nothing acknowledged lost, nothing never
  sent visible, the in-flight command all or nothing, and applied when its
  frame was durable before the point (the apply boundaries and the store's
  apply points). Every crashed workspace must still be on disk.
- **Reclaims (task d65).** At each reopen the committed catalog totals
  count every object the workload created and removed exactly once:
  retired (its reclaim applied once) or still an orphan, never both, never
  twice (`checkReclaims`). After a `reap` kill the reopened service's start
  sweep must apply the reclaim (`waitReclaimed`), and the second reopen
  must show no orphan.
- **Verdict (task d65).** `TestCrashCoverage` and `TestCrashSeeds` judge
  every result by one rule (`verdict`, pinned by `TestVerdict`): a reopen
  refusal fails at every point, inside a rotation or not (the b65 rule;
  a65's F1/F2 and d65's F3 outcomes are unknown outcomes and fail); only
  the seeds may miss their point. The one refusal that does not end the case
  is a torn tail (next item).
- **Torn tail (`torn_kill_test.go`).** The child reports each journal write
  before it starts and after it returned. If the first reopen refuses a torn
  tail that begins exactly at the write that had not returned, the harness runs
  the operator's repair (`fsservice.PlanTailRepair`, `RepairTail`). The volume
  must then pass everything a case checks, over two starts. The refusal alone
  never passes. A torn tail with no journal write in flight, or in an earlier
  frame, fails. A journal write also comes from an open or a release, so it can
  be in flight without a client's mutating command.
  `TestKilledInJournalWrite` kills inside a MUTATION, COMMIT, PIN and SEAL with
  Reuse and Trim off, Reuse on, and both on. `TestTornTailMutants` must fail: a
  torn frame with no write in flight, a torn earlier frame, a damaged whole
  frame, and a repair that loses an acknowledged command.
- **Coverage rule.** `TestCrashCoverage` fails if a registered point has
  no case and no named delegate, if a case does not reach its point, or if
  an outcome is not allowed for that point.
- **Mutant.** `TestStaleIndexMutantDies` keeps the planted stale index (an
  error at `storage.index-keep` skips the removal at start). It must fail
  at least one case; it fails all six (the format of the fresh replay
  finds the old catalog in the index: `fresh replay destination: INVALID`).
- **Hard-limit wait in flight (task d65).** Besides the case killed at the
  first hit, `hard-limit-wait#0/live/inflight` blocks each hit in turn and
  kills at the first one reached while a client's mutating command is sent
  and not acknowledged (plan 4.2: the waiting command is not acknowledged);
  `verdict` fails it if nothing was in flight.
- **Held commit (task l65).** Both hard-limit cases (`SlowCommit`) hold
  each commit at `commit-meta` until the worker reaches the hard-limit
  wait with it pending; a hit that is passed lets the held commit go and
  holds the next. Before l65 a 20 ms sleep at `commit-pages` let the
  commit finish first when the worker was slow (a loaded host), so the
  case ended without reaching its point. `commit-meta` is after the index
  transaction, so the worker's own index writes (a reclaim's) never wait
  for the held commit. A workload that ends without the point lets the
  commit go and fails as not reached. `TestHardLimitUnderLoad` runs both
  cases with the worker slowed to 30 ms per apply (red before l65) and an
  unreachable hit (must end, not reached). A not-reached verdict quotes
  the end of the child's output (a refused reuse names its reason there).
- **Hung child (task 4c5).** A child that reports nothing for 5 minutes
  (`childSilence`; it reports every command) gets SIGQUIT, then SIGKILL, and
  its case fails as `the child hung`, with the case's name and the stack of
  every goroutine (`TestHungChildIsNamed`). Before, one such child held the
  package until its timeout. The known cause is fixed: a hard-limit case
  left its hook to the kill's goroutine, and on a loaded host the worker
  passed the hook first and waited for ever for the held commit
  (`TestHardLimitArmIsNotLate`).
- **Time.** The table (62 cases since g65, parallel) runs in about 6 s
  without `-race`; `TestCrashSeeds` runs 200 seeds (plan 4.4; none under
  `-short`), 18 to 22 s on the 4-CPU cloud container without `-race`
  (task d65, three runs); `HFS_CRASH_SEEDS=N` changes the count. The seeds
  draw from the reached points and the three rotation stages.

## File inventory (task g65)

Task g65, 2026-12-18, cloud container (`uname -n`: `vm`), on main at
`e0afc07`. A grep of `internal/storage`, `fsservice`, `journal`, `index`,
`checkpoint`, `retention`, `apply` and `daemoncli` for every create
(`O_CREATE`, `WriteFile`, `bolt.Open`, `Mkdir`), write, rename, link,
unlink and truncate, grouped by file kind. "Reopen" means `fsservice.New`
on the same source and reservation roots. Its workspace `data` and
`journal` roots must be new and empty at every start
(`fsservice.Workspace`). The `progress` root may be kept across starts.
The harness and the daemon (`daemoncli.openLocalWith`, one
`workspaces/<uuid>` per start) both give every start fresh roots, so a
later start reads nothing from an earlier workspace. The only exception
is the harness's planted `index.db`.

**With Reuse on (S5, S6; inventory repeated by task j65, 2026-12-23, on
main at `4db45f14`)** a start keeps the latest workspace, so the files
below are read again, and the "never read again" and "rebuilt" entries of
the table hold for Reuse off only. The table's last rows are what S5 and S6
added. Everything here has a case with Reuse on too (`files_test.go`): the
steps of a start in the volume's first start (`first` arm) and in a rebuild
after a refused reuse (label `rebuildN`: the first child's `index.db` is
removed), and the object files, payload removals and progress leftovers in
the workload, the object files also after trims. What a reuse does with
each file:

- `format.json`, both roots: checked (`storage.Reopen`). A partly formatted
  workspace is refused and kept unchanged, and the start rebuilds in a new
  one (`TestPartialFormatIsRefused`).
- `index.db`: opened, its record checked and the catalog recounted;
  missing, stale or corrupt refuses the reuse. The checkpoint record, the
  S6b guard and L0 are keys in it, not files of their own.
- Object directory, identity and payload: kept. The redo of the suffix
  finds what the killed run made and checks a payload block it reads
  against its sum. A payload that a kill removed may be gone already.
  A power cut, unlike a kill, can leave the identity empty or short: the
  redo of the creation completes it, and refuses any other one
  (`identity_test.go`, task 4d5, which cuts the file after the kill).
- Files with the same steps (create exclusively, later compare) that no
  start reads: `StageCheckpoint`'s and `PublishCurrent`'s temporary files
  (nothing calls them) and `internal/checkpoint`'s manifest and baseline.
  A cut can leave one unfinished; a repeated publication under the same ID
  is then refused, and a new ID works. Not changed by task 4d5.
- Progress root: `apply.Recover` runs `checkProgress` as the replay does; a
  damaged `APPLIED` refuses the reuse (`TestProgressPlantReachesReuse`).

A refused reuse rebuilds only while the journal still starts at genesis;
after a trim it fails closed (S6 K3).

Steps: SIGKILL keeps the page cache, so a write that returned stays whole.
A write still running at the kill can be cut short between two pages (Torn
tail, below). Each point follows a group of steps. A group is split only where the reopen could see a difference. A kill before a file's first
point leaves the same state as a kill at the point before it.

| File kind (path) | Steps (create, write, sync, rename) | Read at open by | Short, empty, torn or missing | Crash case |
|---|---|---|---|---|
| Store format marker (`<data>/format.json`, `<journal>/format.json`) | `writeExclusive`: create O_EXCL, write, fsync, dir sync; then `checkpoints/`, `staging/` (`objects/` in data), root sync | `storage.Open` only (restart's `Reopen`). `Format` runs at every start, wants empty roots and never reads an older one | never read again: every start uses fresh roots | `storage.format-marker` #1 #2, `storage.format-dirs` #1 #2 (replay) |
| Derived index (`<data>/index.db`) | `openIndex`: unlink any old one, `bolt.Open` (create), no sync (`NoSync`) | removed unread at every start (index-reset) | removed and rebuilt; the mutant that keeps it dies | `storage.index-reset`, `storage.index-created` (replay), `TestStaleIndexMutantDies` |
| Object directory (`<data>/objects/xx/<alloc>/`) | mkdir shard and object, each followed by a dir sync | not read; the replay rebuilds it in a fresh root | rebuilt | `storage.object-dir` (replay #1 root, live #1 #9) |
| Object identity (`.../identity.json`) | `immutable`: create O_EXCL, write, fsync, dir sync | not read at open (fresh root) | rebuilt | `storage.object-identity` (replay #1, live #1 #9) |
| Payload (`.../payload`) | create O_EXCL, or on reset reopen and truncate to 0; fsync; dir sync; later a `pwrite` or truncate per command | not read at open; the replay rebuilds it | rebuilt | `storage.object-payload` (replay #1, live #1 #9), `payload-written`, `sum-updated` |
| Payload removal (reclaim) | unlink `payload`, dir sync | not read | rebuilt | `storage.payload-unlinked` (live #1 #3, reap #1) |
| Apply progress (`<progress>/image-<ws>-<n>.json`, `APPLIED.tmp-<ws>-<n>`, `APPLIED`) | `apply.publish`: `vfs.PublishFile` (temp, fsync, rename, dir sync) for the image, then for `APPLIED`. Only `SuspendRestart` publishes | `checkProgress`, in `apply.Replay`, `apply.Recover` (Reuse) and the controlled baseline, reads `APPLIED` and, only if it is there, the image it names; the restart's `Reopen` reads both too. Nothing lists the root | leftover image and temp files are ignored at open. An unfinished image (versions before 7d5) is refused by name at the next suspend. A damaged `APPLIED` is refused; no crash makes one, because it appears only by renaming a synced temp | `progress.image-empty`, `image-written`, `applied-tmp-empty`, `applied-tmp-written` (planted into each reopen's progress root, and still there byte for byte after the open: `checkPlanted`, j65); `apply.image_durable` ... `applied_durable` delegated; negative control `TestProgressPlantReachesOpen` |
| Reservations (`reservations/allocation-<alloc>.hfr`) | `reserve`: create O_EXCL, write 104 bytes, fsync, dir sync | `scanReservations` at every `New` | since f65 an empty or short file that no journal record cites is removed at start (F3); any other damaged file is refused (`INVALID`). Since vb5 a complete file is removed after its create or at the next start | task f65's: `TestTornReservationSeed`, `TestTornReservationReopens`; task vb5's `storage.reservation-*` cases (live #1 #9, live with Trim #9, leftover #1), and no reopen may leave a file |
| Journal segments (`source/.../`) | the segment writer and recovery (rotation, SEAL rename, b65 removal) | journal recovery | see F1, F2 | the `segment.*` rows (a65, b65) |
| Old store publication (`<data>/checkpoints/<id>/`, `staging/<id>/`, `CURRENT`, `CURRENT.tmp-<id>`) | none since p55 removed the helpers and the v1 checkpoint package | none: `Open` admits the names and ignores the files | ignored, left as they are | none: `storage.TestOpenIgnoresOldCheckpointFiles` |
| Retention (`reclaim-<lease>` intent; frame and seal unlink) | `trim_files.writeExclusive`, `trim.unlinkInstance` | retention | - | none: not on the service path (`internal/retention` tests) |
| Origin source (resync temp and rename, quarantine and torn renames) | `segment/origin_source_*` | replication origin | - | none: this is replication, not the service (`origin_source_*_test.go`) |
| Daemon files (`node.json`, `volume.json`, `fixture.json`; `workspaces/<uuid>/...` roots; replication journal root) | `writeNewJSON`: refuses an existing name, then `vfs.PublishFile` (temp, fsync, rename, dir sync; since 7d5). `createPrivate`: mkdir, syncs | `inspectVolume` and `checkNode` at every serve | `initVolume` writes `volume.json` last, after the durable `VOLUME_INIT`. A kill before that leaves no volume: serve refuses, and so does a new Initialize on the preserved partial directory. Initialize had not returned, so nothing was acknowledged and no volume exists; g65 counts this refusal as correct, not as a finding. A leftover partial `workspaces/<uuid>` is never read, because the next start makes a new one. An unfinished file of an older version is named with what to do; nothing replaces it | none in this harness, which serves through `fsservice.New`, not the daemon. `daemoncli.TestInterruptedVolumeInitIsRefused` (j65) plants the partial directory, with no and with an empty `volume.json`; `TestUnfinishedInitFilesAreNamed` (7d5) adds short ones and `node.json`. The daemon's own child-kill test is `daemoncli/crash_test.go` |
| Cluster binding (`<control>/cluster.json`) | `vfs.PublishFile`, before `incarnations/` is made | `cluster.Start` | `docs/spec/Static-cluster.md`: finished only if provably of a first start that never got further, else refused. Open (review N1): a missing one is judged by `incarnations` alone, so with both gone and a filled `normal-journal` a start still binds; no power cut leads there | none here. `cluster.TestFirstStartCutAnywhere` cuts at every step (7d5) |
| Dev volume manifest (`nfsdev` `volume.json`) | written last by `Init`, `vfs.PublishFile` | `nfsdev.Open` | refused by name; removing the directory is advised only if it provably holds nothing but what init makes, and `source` no more than the genesis (`initleft`; the daemon's `volume.json` too). In any other case the message says that data may be there and to change nothing | `nfsdev.TestUnfinishedVolume`, `TestNoRemovalOf...`, `internal/initleft` (7d5)  |
| Object ID reservation (`staging/<op>/allocation.json`) | `Store.Allocate`: `vfs.PublishFile`; no production caller | `Allocate`, `Apply`, `Open` | a temp is ignored; an unfinished one is refused by name. Versions before 7d5 refuse the store while a temp is there (N4) | `storage.TestAllocationCutAnywhere` (7d5) |
| Kept conflicting frame (receiver quarantine) | `preserve`: `vfs.PublishFile` | the receiver at start counts any entry | a leftover temp or an unfinished file still blocks the stream; neither is returned as evidence | `receiver.TestPreserveCutAnywhere`, `TestUnfinishedQuarantineBlocksAndIsNamed` (7d5) |
| Handoff records (`placement-v1/.../attempts/<a>/`) | `handoff.Store.write`: `vfs.PublishFile` through `record.tmp`; no production opener | `Store.Load` | `record.tmp` is ignored; an unfinished last record is refused by name, a damaged one is never called unfinished. Open (N3): the check before the rename does not exclude a second process, so only one may write an attempt. Versions before 7d5 refuse a log with `record.tmp` (N4) | `handoff.TestLogCutAnywhere` (7d5) |
| Lifecycle lock | `flock` on `volume.json`; no file is created | - | the kernel releases it at the kill | - |
| Reuse pointer (S5; `nfsdev` `workspaces/REUSE`, `REUSE.tmp`) | `writeReusePointer`, after every successful start with Reuse on: temp create and truncate, write, fsync, rename, dir sync | `readReusePointer` at the next start with Reuse on | `REUSE.tmp` is never read, and the next start truncates it. No pointer: a new workspace is rebuilt and the orphan kept. A damaged pointer, or one naming no workspace, refuses the start; no kill makes one | `nfsfront.TestReusePointerLeftovers` (planted, j65) |
| Journal trim (S6; closed `source/.../` segments) | `segment.TrimClosed`: unlink, dir sync, oldest first | journal recovery, from the kept record's floor or next_floor | leftovers at or below the floor are skipped | the `storage.trim-*` rows |
| Kept payload made again (S6b redo) | `recreateReclaimed`: create O_EXCL, fsync, dir sync | the redo of the suffix | a kill after it leaves an empty payload without sums, which the next redo accepts | `recover.payload-recreated` (delegated) |
| Clean-stop file (`nfscsi` host API, `stopFile`) | `writeStop`: temp, fsync, rename, dir sync | `nfscsi` at start | anything but the two known lines reads as unknown | none here: not on the service path (`daemoncli` tests) |

### Emergency control files (task e65, EW1b)

Outside the journal and outside this harness; the daemon-level crash cases
come with the commits that write (plan section 4). State after C5:

| File kind (path) | Steps | Read at open by | Short, empty, torn or missing | Crash case |
|---|---|---|---|---|
| Admin audit file, `EmergencyEvent` lines (C1, written by C5) | append, fsync (`AuditLog.RecordLine`): `requested` before the effect | `admin.OpenAudit` validates every line | a torn or malformed last line refuses the reopen, as for the other line kinds | `TestAuditReopenValidatesEmergencyLines` |
| Binding file (C2) | written by the operator, never by the daemon | `hostreg.LoadBinding` at startup | any defect refuses the start | `TestEmergencyControlRefusesStart` |
| Host store `objects/`, `CURRENT`; audit store `objects/`, `FRONTIER` (C2) | none: the daemon opens them read-only | `registry.Open` | missing pointers: not enrolled, start refused. CURRENT one record behind: pending, left pending. Anything else: continuity lost, start refused. Files unchanged in every case | `TestEmergencyControlRefusesStart`, `TestEmergencyControlPendingPublishStaysPending`, `TestOpenRefusesWithoutWriting` |
| Boot witness (`<witness>/BOOT`, `BOOT.tmp`) (C3) | `hostreg.WriteWitness`: temp create and truncate, write, fsync, rename, dir sync; only when the decision's witness differs | `hostreg.ReadWitness` in the boot gate, before any listener | missing, torn or noncanonical: the boot refuses. A leftover `BOOT.tmp` is never read and is truncated by the next write | `TestWitnessPersistedBeforeActing` (stop before create, sync and rename: the old witness stays), `TestBootGateRefuseOpensNoListener` |
| Approval replay (`<witness>/approvals/<nonce>`, `ORDINAL`, `ORDINAL.tmp`) (C5) | `hostreg.ReplayStore.Consume`: exclusive create, write, fsync, dir sync; then the pointer by temp, fsync, rename, dir sync; both before the effect | `ReplayStore.Load` when the admin socket is built | a record above the pointer counts as consumed; anything missing, torn or noncanonical refuses apply, not the start | `TestReplayStoreCrashPoints`, `TestReplayRecordSyncedBeforeEffect` |

## Storage step S5 cases (task k55 part 1)

Additive (`reuse_test.go`, a `Reuse` flag on the case and the volume):

- **Reuse mode.** Every start reuses the latest workspace with
  `storage.Config.Reuse` on and a new serving generation; a refused reuse
  rebuilds from genesis in the next workspace number. The reopen checks
  every earlier workspace is preserved, then the model comparison and
  `afterReopen` are the table's.
- **Points.** `storage.commit-flushed` (after C1) and
  `storage.commit-tail-covered` (after C2) run live. The recovery points
  `recover.index-opened`, `index-pass`, `anchored`, `through-checked`,
  `authorized`, `suffix-measured`, `redo-write`, `redo-committed` and
  `serving` use the `recover` arm: a first child is killed at
  `apply.before_apply` (hit 13 or 41): that durable frame is not yet
  applied, so a journal suffix always follows its last committed record; a second child reuses the workspace and is killed
  at the point. The parent then reopens (reuse or rebuild) and compares.
- **Mutant.** `recover.trust-index` (an error skips R3 and the reuse's
  index pass) is delegated to `TestTrustedCheckpointMutantsDie`. It must
  fail on a stale checkpoint (the index of another history with the same
  IDs) and on a corrupt one (one catalog record changed under a valid
  record CRC). It does: the stale one serves names the volume never had;
  the corrupt one is still caught by the service's own index check at
  open. `TestReuseRefusesStaleAndCorrupt` shows the correct outcome for
  both: a refusal, the kept `index.db` unchanged, and a rebuild that
  matches the model.
- **Soak.** `TestCrashSeedsReuse` runs `HFS_CRASH_SEEDS` seeds over the
  S5 points with reuse on. `TestCrashSeeds` leaves those points to it.
  60 seeds after the merge with d65, f65 and g65: 60 of 60 reached,
  no failure.

## Storage step S6 cases (task k55 part 2)

Additive (`trim_test.go`, a `Trim` flag on the case and the volume; 16 KiB
segments so floors and trims come within a short workload):

- **Points.** `storage.trim-before-unlink`, `trim-unlinked` and
  `trim-dir-synced` (per segment T2 unlinks) at the 1st and 3rd hit, and
  `storage.commit-floor-chosen` with Trim on, run live. `sum-updated` runs
  after trims (hits 4 and 31, seed 3). A kill at `payload-written` after
  trims (before the sum update) is not a case: S6a merges no torn block,
  so the volume refuses to open, which `TestTrimKillMidRewriteFailsClosed`
  requires (no service, no rebuild, workspace preserved).
  `recover.index-opened`, `anchored`, `redo-committed` and `serving` use
  the `recover` arm after a first start that trimmed (cut at apply 97 of
  120).
- **Soak.** `TestCrashSeedsReuse` also draws the trim points, and every
  third seed runs with Trim on. 60 seeds: 60 of 60 reached, no failure.
- **Findings.** The first runs refused reopens that S5's fall back had
  hidden: a redo over a payload its killed run already changed (sums
  ahead, file shorter or longer) and over a Reclaim already applied, and,
  10 of 53 kills at `payload-written`, a torn block. The first two are
  fixed (Durability.md, "Journal trim"); the torn block is refused (S6a),
  its exception is S6b.
- **Other S6 tests** in the package: `TestTrimUnlinksAndReopens`,
  `TestTrimLostCommitAndStaleIndex` (D4 and R2),
  `TestTrimRefusesControlledPaths` (K9) and
  `TestTrimBoundsJournalAndRestart` (acceptance numbers).

## Storage step S6b cases (task m65)

Every kill point of the [S6b plan](Storage-core-S6b-plan.md) section 3
has the harness case its section 4 names; the cases arrived with their
points, commits 1-7 (branch `claude/m65-s6b-impl`). With a floor set the
redo merges a torn block under the S6b rule, so a kill at
`payload-written` after trims reopens (`TestTrimKillMidRewriteReopens`,
which replaces `TestTrimKillMidRewriteFailsClosed`).

- **Files.** `s6b_test.go` (guard, U1-U8, plants of commit 1),
  `s6b_j0_test.go` (J0, J2/J3 with a simulated power cut over
  `vfs.Simulator`), `s6b_l0_test.go` (P, F, R, K rows),
  `s6b_recreate_test.go` (tightened 1a, C1-C3, D2), `s6b_merge_test.go`
  (E, A, T, R rows and the entry and op tables), `s6b_damage_test.go`
  (D rows: damage plants and L0 plants), `s6b_bound_test.go` (section 6
  measurements), `s6b_gaps_test.go` (K4 and T3, code review round 1).
- **Arms.** `redo2` and `redo3` (a second or third child killed in the
  redo, at an entry or a labelled op: `create`, `cut`, `up`, `last`),
  `after-accept`, `held` and `held-truncate` (the commit before a torn op
  is held until that op's apply is between its payload and its sums, then
  let go to the case's point, which kills), and `plant` (the parent
  changes the workspace between children). A case may require the
  acceptance records (`Unverified`: none, some, a clause D record, or the
  last redo's from Meta) and a workload tail (`truncate`, `extend`, `gap`,
  `writes`, `grow`, `reap`) set up before the seeded script, with a 32 KiB
  interval so the floor lags the kill.
- **Lockstep (task db5).** A redo entry, and every other first child whose
  case needs a floor or a certain suffix, runs in step with its committer:
  each apply waits until no commit is pending, and each command also until
  the last floor's trim is done. From op `Hold` on, commits block at
  `commit-flushed`: the kept record stays the one before that op, and every
  frame from it on is in the suffix. Record, floors, suffix and the kinds
  of L0 entries then depend on the script alone, on any disk or CPU
  (`TestEntriesAreDeterministic`). `checkEntry` asserts what the case needs
  and nothing is retried. Before, the background committer decided it, and
  on fast storage the record reached too far. The other live cases, the
  history bound and the hard-limit cases keep a free committer: that
  concurrency is what they test.
- **What lockstep gives up.** In a lockstep child no apply overlaps a
  commit, so the case never sees a record, floor or suffix that such an
  overlap leaves, and each case is one state instead of a new one per run.
  `TestCrashSeedsFreeCommitter` (`free_test.go`, m65 review round 4, N1)
  keeps that: seeded `redo2` and `redo3` cases with a free committer, a
  random interval, entry and redo point, and a script whose writes and
  truncates mostly grow the file. A seed may miss its point, but at least
  one in four must reach it (default 60 seeds; `HFS_CRASH_SEEDS`). With the
  growth fix of db5 reverted it was refused in 1 of 600 seeds, so it is a
  soak and the named cases stay the proof.
- **Nothing in flight (`quiet_test.go`).** Tests without a child that copy a
  serving volume between two commands (`grow`) run it in lockstep as well
  (`attachInStep`), and `lostCommit` the worker's half of it (`stepApplies`).
  `quiet` then takes no pause for a proof: every cut layer is dropped
  (`storage.layer-dropped` as often as `storage.cut`) and the trim reports the
  record's floor. It fails after 2 minutes and names what did not end. Before,
  12 ms without a change counted as quiet. A slower fsync or a busy CPU then
  gave other records, and a test missed its moment or skipped
  (`TestGrowOnSlowDisk`). Every copied record now reaches the journal's end; a
  test that needs frames after the record mixes an older index in.
- **Blocked stop (task 0c5).** `TestStopSeedsBlocked` (`blocked_stop_test.go`)
  has no kill. A seeded step of the journal writer (a write, a sync, a step
  of a rotation) fails, the service blocks and stops normally. The stop
  must keep the S6b guard, the next start must serve every acknowledged
  command with the failed one whole or absent, and the next clean stop must
  drop the guard (default 60 seeds; `HFS_CRASH_SEEDS`; at least half must
  block on a floored record).
- **Undone journal write (task gc5, `undo_append_test.go`).** A case with
  `CutFrame` cuts one frame write of the child in half with `ENOSPC` (a
  MUTATION, COMMIT, SEAL or OPEN) and kills it inside the writer's undo:
  after the truncate (`segment.undo-truncated`) and after its sync
  (`segment.undo-synced`), with Reuse and Trim off, Reuse on, and both on.
  All 24 reopen. A kill before the truncate leaves half a frame and every
  start refuses it, as before (`TestKilledBeforeUndoRefuses`).
  `TestFullPoolPowerLoss` cuts the power after a failed write on a full ZFS
  dataset, whose truncate is lost until one has succeeded;
  `TestStartOnFullPool` starts again while it is still full.
  `TestStopSeedsBlocked` also cuts a frame at a random byte. The failed
  command must then be there exactly if its own COMMIT was complete before the
  cut (task rc5): a create journals its handle's pin, and an unlink its
  reclaim, after its COMMIT is synced and applied. An error from that later
  frame is no rollback ([Filesystem service](../spec/Filesystem-service.md)).
  `TestStopSeedsCutFrame` holds both sides with fixed seeds (660 first).
- **J0 at every start (task gc5, `s6b_j0_test.go`).**
  `TestStartSyncsBeforeItCommits` cuts the power at the writer's first sync,
  after a commit per frame, on every path of a start without a floor.
- **Per-op arm (task db5).** A `redo2` case with a `RedoOp` kills in the
  redo of that op only. The parent decodes the suffix, finds the one frame of
  the op, and the child enables the kill at that frame's `apply.before_apply`.
  After the kill the length of the op's payload must be the one only that op
  gives. Before, a label in a redo child was only a name, and the kill came
  at the hook's first hit in the whole redo.
- **Truncate up (task db5).** `truncate-cut#ahead/redo2` (two kills) and
  `payload-written#last/live/grow` (one kill) were refused at the reopen
  until the redo cut before it extends (S6b plan part 1, "Growth
  and cut in the redo"). The first was seen once in 17 full runs, when a loaded
  committer left a scripted Truncate up in the suffix.
- **Serve (K4).** A `redo2/serve` case's second child runs the rest of the
  script once its redo committed P+1, and is killed in T2 of P+2. The model
  is both children's acknowledged commands; the entry's in-flight frame
  must be durable, so the redo applied it. Both children are in lockstep, so
  no P+3 overtakes the trim. The entry must leave a next_floor
  above the floor (`floorDue`), or P+2 has nothing to trim.
- **Outcomes.** `wantRefused` (the start fails closed with a named reason
  and keeps every file) and `wantResidual` (the start opens, and the
  damage is accepted, recorded and shown: Lemma 3 iv).
- **Soak.** `TestCrashSeedsReuse` also draws the S6b points with Trim on.
- **Mutants.** M-a to M-s and M2a-M2c each die by a named case (plan
  section 4 list; commit messages record the killing case).

The S6b rows of one `TestCrashCoverage` run (2026-12-19, 172 cases, all
reopen):

| Point | Cases | killed, nothing in flight | killed, in-flight applied | killed, in-flight absent | Other |
|---|---|---|---|---|---|
| storage.payload-written | 8 | 0 | 8 | 0 |  |
| storage.sum-updated | 7 | 0 | 7 | 0 |  |
| storage.truncate-cut | 7 | 0 | 7 | 0 |  |
| storage.commit-pages, commit-meta, commit-reread | 8, 6, 5 | 4, 2, 1 | 4, 4, 4 | 0 |  |
| storage.commit-floor-chosen | 6 | 1 | 5 | 0 |  |
| storage.guard-put, close-committed | 1 each | 1 each | 0 | 0 |  |
| storage.guard-skip | - | - | - | - | delegated: `TestS6bPlants`, `TestUpgradeFromS6aRedoRefused` |
| recover.journal-synced | 2 | 0 | 2 | 0 |  |
| recover.l0-scanned, l0-pages, l0-reread, l0-reused | 1 each | 0 | 1 each | 0 |  |
| recover.l0-committed | 2 | 0 | 2 | 0 |  |
| recover.payload-recreated | - | - | - | - | delegated: `storage.TestRecreateCutThenReopened`, `TestRecreateNeedsALaterReclaim` |
| recover.redo-write | 8 | 2 | 6 | 0 |  |
| recover.torn-merged, unverified-reported | 1 each | 0 | 1 each | 0 |  |

The other section 4 rows run outside the table, as named tests of the
files above (entry, op, plant, held and in-process cases).

## Coverage table

One run of `go test -run TestCrashCoverage -v` (task g65, after merging d65 and f65). The committer
points run off the worker, so where their kill lands (and the in-flight
column) varies between runs.

| Point | Cases | killed, nothing in flight | killed, in-flight applied | killed, in-flight absent | Other |
|---|---|---|---|---|---|
| apply.before_apply | 6 | 5 | 1 | 0 |  |
| apply.after_apply | 4 | 3 | 1 | 0 |  |
| apply.effects_durable ... apply.applied_durable (5) | - | - | - | - | delegated: `apply.TestEveryApplyBoundaryCrash` (SuspendRestart; no service path calls it at S4) |
| storage.apply-overlay-built | 2 | 1 | 1 | 0 |  |
| storage.payload-written | 2 | 0 | 2 | 0 |  |
| storage.sum-updated | 2 | 0 | 2 | 0 |  |
| storage.apply-merged | 2 | 1 | 1 | 0 |  |
| storage.cut | 3 | 2 | 1 | 0 |  |
| storage.commit-pages | 2 | 2 | 0 | 0 |  |
| storage.commit-meta | 2 | 1 | 1 | 0 |  |
| storage.commit-reread | 2 | 1 | 1 | 0 |  |
| storage.layer-dropped | 2 | 1 | 1 | 0 |  |
| storage.hard-limit-wait | 2 | 1 | 1 | 0 |  |
| storage.index-reset | 1 | 1 | 0 | 0 |  |
| storage.index-keep | - | - | - | - | delegated: `TestStaleIndexMutantDies` |
| storage.reservation-before-remove (vb5; torn file: `fsservice.TestTornReservationRemovalStages`) | 4 | 0 | 4 | 0 |  |
| storage.reservation-after-remove (vb5; torn file: as above) | 4 | 0 | 4 | 0 |  |
| storage.reservation-dir-synced (vb5) | 4 | 0 | 1 | 3 |  |
| storage.format-marker (g65) | 2 | 2 | 0 | 0 |  |
| storage.format-dirs (g65) | 2 | 2 | 0 | 0 |  |
| storage.index-created (g65) | 1 | 1 | 0 | 0 |  |
| storage.object-dir (g65) | 3 | 1 | 2 | 0 |  |
| storage.object-identity (g65) | 3 | 1 | 2 | 0 |  |
| storage.object-payload (g65) | 3 | 1 | 2 | 0 |  |
| storage.payload-unlinked (g65) | 3 | 3 | 0 | 0 |  |
| segment.before-rename | 2 | 2 | 0 | 0 |  |
| segment.undo-truncated (gc5, 2026-12-23) | 12 | 4 | 0 | 8 |  |
| segment.undo-synced (gc5, 2026-12-23) | 12 | 4 | 0 | 8 |  |
| segment.before-create | 2 | 2 | 0 | 0 |  |
| segment.after-create | 2 | 2 | 0 | 0 |  |
| segment.before-remove (`restart`) | 2 | 2 | 0 | 0 |  |
| segment.after-remove (`restart`) | 2 | 2 | 0 | 0 |  |
| progress.image-empty (g65) | 1 | 1 | 0 | 0 |  |
| progress.image-written (g65) | 1 | 1 | 0 | 0 |  |
| progress.applied-tmp-empty (g65) | 1 | 1 | 0 | 0 |  |
| progress.applied-tmp-written (g65) | 1 | 1 | 0 | 0 |  |
| storage.commit-flushed (reuse) | 2 | 1 | 1 | 0 |  |
| storage.commit-tail-covered (reuse) | 2 | 0 | 2 | 0 |  |
| recover.index-opened (`replay`, `recover`) | 3 | 3 | 0 | 0 |  |
| recover.index-pass ... recover.serving (8, `recover`) | 2 each | 2 each | 0 | 0 |  |
| recover.trust-index | - | - | - | - | delegated: `TestTrustedCheckpointMutantsDie` |
| storage.commit-floor-chosen (reuse, trim) | 4 | 1 | 3 | 0 |  |
| storage.trim-before-unlink, trim-unlinked, trim-dir-synced (trim) | 2 each | 0 | 0 | 2 each |  |

With S6 (task k55 part 2) `payload-written` and `sum-updated` have 4 cases
each (2 with trim) and the four `recover` points run once more with trim;
all reopen.

Task j65 (2026-12-23) added 33 cases with Reuse on. With all S5 to S6b
cases the file rows are then: `format-marker` and `format-dirs` 6 each,
`index-reset` and `index-created` 3 each, `object-dir` and
`object-identity` 8 each, `object-payload` 7, `payload-unlinked` 9, each
`progress.*` step 2; all reopen.

A refused reuse rebuilds and serves the same bytes, so since task ic5 these
cases also name what the first reopen must do (`crashCase.Reopen`): reuse
the kept workspace after a kill in the workload, rebuild after a kill before
the first index record, and after a kill later in a rebuild either, but then
refused only for a lost commit (no record, or past the redo bound). The
second reopen, after a clean stop, must reuse in every case with Reuse on.

The S5 rows come from the run of task k55 (2026-12-18, `uname -n`: `vm`);
the table also gained two reuse cases at `storage.commit-pages` and
`storage.apply-merged`.

Since task b65 (2026-12-18) every case also writes once more through the
reopened service, stops it, reopens a second time and reads everything back
(`afterReopen`); any refusal at either reopen is `FAILED`. The F1 and F2
outcomes are gone from the harness.

## Findings

Both were pre-existing (not caused by a65). a65 pinned them as their own
outcomes; task b65 fixed both at journal open, red first through these
cases (see [Durability](../spec/Durability.md#interrupted-segment-rotation-task-b65-2026-12-18)).

- **F1 (handled): the first reopen after a kill inside a segment rotation
  was refused.** Killed after the SEAL and before the next OPEN, the
  journal ends in a SEAL. The reopen replayed that history, then
  `segment.NewWriter` finished the rotation and appended the next OPEN, and
  `rebuildTail` (`fsservice/commit_tail.go`) refused that extra frame:
  `verified journal prefix changed: frame N differs from the applied
  history`. The second reopen worked because its replay included the OPEN.
  Cause fixed: `NewWriter` no longer adds a frame to a stream that ends in
  its SEAL; the first append writes the OPEN. The prefix check is unchanged.
- **F2 (handled): a kill between creating the next segment and writing its
  OPEN refused every reopen** (`missing/incomplete OPEN`). Recovery now
  treats an empty newest segment, or one holding only a torn OPEN for the
  next sequence, after a verified SEAL as an interrupted rotation: it holds
  no record, so recovery removes it and syncs the directory. A record in
  it, a torn frame of another kind, a corrupt SEAL before it, or an empty
  first segment is still refused (mutants in
  `internal/journal/segment/rotation_cut_test.go`).
- **F3 (task d65; handled by task f65): a kill inside `fsservice.reserve`
  refused every reopen** (`INVALID`): the O_EXCL create left an empty or
  short `allocation-*.hfr`. The start now removes exactly that unfinished
  shape when no journal record cites the allocation, with a
  directory-synced unlink between the two `storage.reservation-*` points
  (see [Durability](../spec/Durability.md#unfinished-reservation-files-task-f65-2026-12-18)).
  `TestTornReservationSeed` repeats d65's seed
  `layer-dropped#3/live/seed236` (on main 8 of 20 runs refused before the
  fix); `TestTornReservationReopens` plants an empty and a 50-byte file.
  d65 found it with the 200 seeds (`layer-dropped#3/live/seed236`; also
  `commit-meta#3`, seed 236), reproduced on main at `32866c0`, and first
  accepted exactly that shape as a known failure; with f65 merged that mark
  is gone, and `verdict` fails every refusal again (`TestVerdict` pins the
  old F3 outcome string as not allowed).

- **g65: no new finding.** Every g65 case reopens twice with nothing
  acknowledged lost, so there is no F4. Through the service, only files in
  the source and reservation roots outlive a start, and the source holds
  the journal. The list found one refusal: an empty or short reservation
  file after a kill between its create and its write. That is F3, which
  task f65 has fixed, so it is not numbered again. Per the task notes, a
  new finding would have been numbered from F4.
- **Torn tail by SIGKILL (2026-12-24, 4 cores, loaded): no store fault, the
  harness was wrong.** 1 of 42 runs of table and seeds failed:
  `layer-dropped#25/live/seed132`, a tail at 22821 of 24576. The committer's kill
  cut the client's unanswered write; nothing acknowledged was lost. That seed
  alone: 4 of 7188 runs, the same tail each time. Without HomelabFS, 768 of
  11,669 kills cut a 3192-byte `pwrite` (ext4), all at a multiple of 4096. The new
  harness repaired and passed 7 such tails in 1684 runs with the kill aimed at a
  journal write; 4095 runs without aim met none.

## Gaps

- The 4.1 rows of the journal append itself (`in W2`, `after Flush`, the
  f55 read-back), the create's identity fsync and the payload `pwrite`
  torn by power loss need a simulator crash (`vfs.Simulator.Crash()`),
  which this harness does not drive: SIGKILL keeps the page cache. Way (a)
  and way (c, injected `EIO`/`ENOSPC`) of plan 4.4 are not built; the
  store's points ignore a returned error.
- `apply` and `fsservice` tests do not use the harness yet; it is
  self-contained in its package.
- The seeded soak picks one point per seed, not a random hit of any point.
  It leaves the start-only points (format, index, hard limit) to the table.
- A torn reservation file's cases are f65's (in-process, see F3). The
  daemon's own files, and the publication, checkpoint, retention and
  origin-source files, have no case in this harness: no `fsservice.New`
  path writes them (checked again at S6 by j65), and their packages test
  their own steps. When a service path starts writing one of them, add its
  points here.
- The operator's torn tail repair (9c5) has its own child process and points
  (`repair.synced`, `evidence-written`, `evidence-synced`, `truncated`, `done`):
  `TestTornTailKilledRepair` kills at each, `TestTornTailRepairPowerCut` drops the
  power there. They are not in `StorageNames` or the table.
- j65: no test kills a real `initVolume` or `writeReusePointer`; their cases
  plant the state a kill leaves, as the progress cases do. The daemon has no
  crash points of its own.
- The progress cases plant the state that each publication step leaves
  behind. They do not kill a real publication, since only `SuspendRestart`
  publishes.
- l65: the S5 cases `recover.redo-write` and `recover.redo-committed`
  at cut 13 missed their point under load at `fce2f7cf` (before f5262d2,
  608f76b and 4c23f9a changed the redo over payloads the killed run had
  already changed). At `07c1ea2` none missed in over 200 loaded runs, nor with
  any commit of the first child delayed (2 to 300 ms, commits 1 to 6) or
  its kill delayed (1 to 100 ms). A redo can still refuse a reuse by
  design (a block a lost interval changed in part), and which interval is
  lost depends on commit timing; if they miss again, the verdict now shows
  the refusal reason.
- S5: pre-image logs, the flusher's own points and C7/C8 do not exist yet
  (S5 plan status), so their points of plan 6.3 have no case. The
  simulator way (a) with an index model that loses its last commit (plan
  3 item 10) is not built either.

## Running it

`internal/storage/storagecrash` syncs after every command of every child,
so the file system under `TMPDIR` decides its run time. Run it on tmpfs and
always name a timeout:

```sh
mkdir -p /dev/shm/hfs
TMPDIR=/dev/shm/hfs go test -count=1 -timeout 60m ./internal/storage/storagecrash
```

- `TestRestartBoundedByHistory` writes 4,000 and then 64,000 one-byte
  commands and is the longest test. Since task ic5 the child that writes them
  does not sync its journal (`noSyncFS`): SIGKILL keeps the page cache, so the
  volume it leaves is the same. The commits and the reopens keep their syncs.
  It also runs beside the table, the seeds and the trim bound (`t.Parallel`).
  Both took the package from 402 to 269 s on a 4-CPU cloud disk; before, this
  test alone took more than 10 minutes on btrfs, which is Go's default limit
  for a whole package. A loaded or slower host still needs `-timeout`. The sizes stay: the proof
  compares two history sizes a factor of 16 apart. `-short` uses 500 and 4,000.
- SIGKILL keeps the page cache, so tmpfs proves the same as a disk here. A
  power cut is not what this package tests.
- Run it on a disk as well before a merge that changes the committer or the
  redo: slow and fast fsync give different interleavings of the cases that
  leave the committer free. The redo entries run in lockstep with it and do
  not depend on it (Lockstep, above).
