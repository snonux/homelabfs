# Durability and read freshness, part 3 of 3: Reuse, journal trim and performance

> **What:** part 3 of 3 of [Durability and read freshness](../Durability.md),
> lines 466-594 of the old single file, moved with rebased links (task v55);
> task m65 (commit 9b) then added the S6b text, task gc5 J0. **When:** for
> the journal sync at every start (J0), reuse of the
> store across a restart (S5), journal trim (S6) with the S6b redo of a torn
> block, and the performance consequence. **Sections:** A start syncs the
> journal before it reads it (J0, also on the default path); Reuse of the store
> across a restart (storage step S5, task k55, 2026-12-18), with the
> operator rule on `IntervalBytes` after a crash; Journal trim
> (storage step S6, task k55 part 2, 2026-12-18), with The pace of the history (task ub5;
> rc5: also what a trimmed volume keeps of it with Trim off), Operation IDs under
> Trim (task q65) and Redo of a torn block
> (storage step S6b: durable L0, the merge rule, acceptance records and
> the residual, upgrade and U1, a blocked stop and the undo of a failed
> journal write, downgrade, bounded reopen,
> when Trim may go on, with a check list); The undo on a full ZFS dataset; Performance
> consequence and validation. This summary is not normative; the text below
> decides.

<!-- moved text below (task v55); the S6b subsection was added by task m65,
the J0 section by task gc5 -->
## A start syncs the journal before it reads it (J0, task gc5, 2026-12-23)

Every start, with `Reuse` and `Trim` on or off, first syncs the segment
files it will depend on and the journal directory (`segment.SyncAfter`,
`recover.journal-synced`), and only then reads a frame. A failed sync
refuses the start. J0 changes no byte of the journal.

- **Why.** A killed run can leave its last frame written but not synced. A
  start reads that frame, applies it and commits an index record that names
  it, before `NewWriter` syncs the file. A power cut in between took the
  frame and left the record. Before gc5 only a start over a floor ran J0.
- **Which files.** Over a kept record: every segment that may hold a frame
  after its mark. With Reuse off, with an empty workspace, and again before
  the rebuild after a refused reuse (a refused record's mark proves
  nothing): every segment.
- **The default path.** With Reuse off gc5 adds one sync per segment and one
  directory sync at start, and a truncate of the open segment to the size it
  has ([why](#the-undo-on-a-full-zfs-dataset)). The rest of the start is the
  same (`TestDefaultStartOnlyAddsJ0`). A workspace built with
  Reuse off is not reused today (its record names no mark), so there J0
  guards against a start's own power cut tearing the last frame.
- **Every start needs write access to the segments it syncs**, because it
  opens them read-write: with Reuse off that is every closed segment, not
  only the open one as before. A read-only copy of a journal cannot be
  started, for inspection or otherwise; use a writable copy.
- **Cost.** `BenchmarkSyncAfter`, a clean 1 GiB journal (the default
  maximum) on a Linux VM's disk: 2 ms with 64 segments of 16 MiB, 34 ms with
  1,024 segments; one read of the same files, which every start does, took
  138 and 183 ms. Not measured on ZFS; `o55` does
  ([S5 plan](../../design/Storage-core-S5-plan.md) 8).
- Tests: `TestStartSyncsBeforeItCommits` (kept record, a record the start
  could not read but the recovery could, empty workspace,
  fallback, Reuse off; a power cut that drops or tears the frame),
  `TestRedoAfterUnsyncedTailDropped`, `TestFallbackSyncsTheWholeJournal`,
  `TestFailedJ0RefusesTheStart`.

## Reuse of the store across a restart (storage step S5, task k55, 2026-12-18)

Switch `storage.Config.Reuse`, **off by default** and not switched on
outside tests before `o55` (S7, power cut on FreeBSD/ZFS;
[S5 plan](../../design/Storage-core-S5-plan.md) 8). With it off every start
rebuilds from genesis as in S4b; nothing below applies. It changes no
acknowledgement boundary and deletes no journal data (trim is S6).

With it on:

- **Writing.** The index syncs every commit. Before a commit the committer
  fsyncs every payload file written or truncated in the interval (C1, I2);
  a failed fsync writes no record and blocks the store. Each record names
  its journal mark: the last selected frame its catalog holds, the chain
  digest at it (D5) and the slot count (C2 checks it never goes back).
- **What a restart trusts, and how it checks it** (plan 6.2):

  | Trusted | Checked before serving |
  |---|---|
  | `index.db` and its checkpoint record | R1: format markers; `index.db` present and private; opened as an existing HFSIDX 2.0 file with no write; record CRC, version, a journal mark. D11 at every reuse: every catalog record recounted, derived records checked, totals and set digests equal to the record's. The service's own index verification at open runs as well. |
  | the record's journal mark | R3: a selected frame of this journal, same reference, same chain digest, slot count equal to the record's receipts. |
  | the journal | R2: complete verification from genesis (the floor is always none at S5). |
  | payload blocks | Not at open. Verified on every read, including every block redo reads, with Trim on or off. |

- **Redo.** The selected effects after the mark are redone through the
  normal apply path in one layer, without a cut, and committed once at the
  journal's end (R7, R8). The suffix is bounded: at most 40,960 frames and
  ten intervals of bytes (R5). Without pre-image logs (not built in part 1),
  redo can meet a block that a lost interval changed in part. That block
  fails its checksum, and the reuse is refused. Redo never merges
  unverified bytes, with Trim on or off.
- **Unfinished identity file (task 4d5).** A power cut between the creation
  of an object's `identity.json` and its fsync can leave it empty, short or
  missing. Redo completes the file only when both hold: it applies the
  frame that creates the object, which the kept checkpoint therefore does
  not hold, and the file is private, shorter than what redo writes and a
  beginning of it. Any other file (complete with other contents, a wrong
  byte, zeros at the end) is damage: it stays as it is and the reuse is
  refused, which with a floor means that the volume does not start. The
  identity file of an object in the checkpoint is never written. A reuse
  does not read it either, so damage there is not reported at a start.
- **Do not lower `IntervalBytes` after a crash (operator rule, task 0c5).**
  The byte bound is ten times the `storage.Config.IntervalBytes` of the
  **new** start (0 is 16 MiB), not of the run that crashed. A start with a
  smaller value can therefore refuse a healthy kept store ("journal suffix
  of N frames and M bytes after the checkpoint exceeds the redo bound").
  Without a floor that costs a rebuild from genesis; with a floor (Trim on)
  the volume does not start. The refusal changes no file: start again with
  the old value or a larger one. To lower the value, first stop the service
  cleanly, then change it. No daemon key sets it today; only code does
  (`nfsdev.TrimSizes`). Test: `TestLowerIntervalAfterCrashRefuses`.
  A new version with a smaller default does the same to a killed trimmed volume:
  stop cleanly before such an upgrade, else start the old version once more.
- **Fall back.** Any refusal (a missing, stale, foreign or corrupt
  checkpoint, a mark not in this journal, a suffix over the bound, a redo
  failure) is `storage.ErrReuseRefused`. The store is closed without a commit.
  For R1-R5 refusals `index.db` stays byte for byte as it was. The service
  then rebuilds from genesis in a fresh workspace (`FreshWorkspace`). The
  refused workspace is preserved, never deleted, and no longer named by
  nfsdev's `workspaces/REUSE` pointer. A `REUSE` that is a dangling symlink refuses the
  nfsdev start too (task 9c5; `TestReuseDanglingPointer`). Before, it counted as no
  pointer: the start built a new workspace and published over the link. Without a fresh
  workspace the start
  fails closed. A refusal never yields a shorter history: the result is the
  full replay or nothing. `Service.Reuse()` reports the outcome and reason.
- **Generation.** A reused workspace serves with a new generation (the
  caller's `Workspace.ID`), so handles from an earlier start stay stale.

## Journal trim (storage step S6, task k55 part 2, 2026-12-18)

Switch `storage.Config.Trim`, **off by default**; it requires `Reuse` (K2)
and is turned on by tests, `nfsdev.OpenTrimming` and the daemon key
[`trim`](../Configuration.md#trim) (rc5), which turns on both. It is refused with a
`Protocol` (`TestTrimRefusesProtocol`). With it off nothing below applies, except to a
volume that was trimmed before (the pace, below). With it on
([S5 plan](../../design/Storage-core-S5-plan.md) 4 and 6.1):

- **Floor.** Each record names a `floor` and a `next_floor`, both SEALs.
  `next_floor` of record K+1 is the last SEAL at or below record K's mark;
  record K+1's floor is record K's `next_floor` if every holder allows it,
  so the floor trails the committed records by one (D4). The redo commit
  raises nothing. A record written with Trim off carries both unchanged and
  names no new SEAL: the journal may start after `next_floor` already, and
  then nothing else opens the volume. It cannot become wrong with time: it is
  at or below a committed mark, and marks never go back
  (`TestKeptNextFloorStaysTrue`). After a kill the redo can note a SEAL before
  the kept mark, with the slot count of the mark, as that at the SEAL was not
  kept. When it becomes the floor, receipts of frames between the two go
  early, though the journal still has them. Nothing needs them: the redo
  begins above the mark, and the window's own identities refuse a duplicate
  (`TestASealBeforeTheMarkAfterAKill`).
- **When a segment is unlinked (T2).** Only after a commit whose record was
  reread (C5) and whose layer was dropped, never for the redo commit, and
  only closed segments ending at or below that record's floor, oldest
  first, each followed by a directory sync, and only if the segment after
  the floor starts with an OPEN naming the floor (`segment.TrimClosed`;
  the only other unlink is recovery's abandoned rotation file). A failed
  trim leaves the files for the next one.
- **The first trim of a start waits for the workspace's name (task dc5).**
  A trimmed journal can be opened only with the workspace whose checkpoint
  covers the trimmed part. So a caller that remembers which workspace the
  next start reuses makes that durable in `Config.WorkspaceReady`, which the
  service calls before the first trim may run; an error fails the start with
  the journal untrimmed. nfsdev syncs the workspace's directories there,
  then writes and syncs `workspaces/REUSE`. It does so whenever `Reuse` is
  on, also with Trim off, unlike the rest of this section. Before, it
  wrote the pointer after the start had allowed trims. With orphans to reclaim, the start
  sweep's last commit could trim in between, and a kill there left a volume
  that no start could open. Without orphans nothing is committed at that
  point: the start's index verification has waited for every earlier commit
  (`TestKillBeforeReusePointer`).
- **What a trimmed start trusts.** The journal starts after the kept
  record's floor, or after its `next_floor` when the commit that raised
  the floor was lost (R2), also when that was the very first trim and the
  record has no floor yet (`TestRC5ReviewLostCommitOfFirstTrim`). That start
  takes the floor: its redo commit, before it serves, writes the anchor as the
  record's floor, also if there was nothing to redo
  (`TestFirstTrimLostTakesFloor`). It does so only when the acceptance is proven:
  the journal goes on from `next_floor` without a gap, its OPEN names that SEAL,
  and the record's mark is a frame of it. This is the one floor that recovery
  raises (an exception to I7) and that a start with Trim off writes; it
  drops nothing. Later redos then have their guard
  (`TestRC5Review2AfterFirstTrimLostThenKill`). The redo of that one start has
  none, so it is refused, with both keys, and so is every later one, if a block
  that the kept record has a checksum of was changed in part since that record.
  **One ordinary acknowledged write is enough, such as an append to a file; no
  kill is needed** (`TestRC5Review3PartOfBlockInRedo`), because the payload is
  then newer than its checksum. A torn block and a kill during this redo do the
  same. So the acceptance helps only a volume without such a write. Leftovers of a
  cut-short trim at or below that anchor are skipped, except when the commit
  of a later trim is lost and that trim was cut short as well: this is
  refused, although nothing is missing (`TestLostCommitInterruptedTrim`).
  A journal that starts anywhere else is a stale index: the start fails closed, with no rebuild (genesis is gone), and journal
  and workspace stay as they are. The history, selection, operation IDs
  and receipts (D3) are kept only for the retained window; a reference
  below the floor is refused. An operation journaled again with the same
  ID after its first apply left the window is no longer caught by a
  receipt; the store refuses it by the kind's precondition (design
  Storage-core.md 6.1), tested for create, unlink, rename, write,
  truncate, setattr, link and reclaim (`TestDuplicateAfterTheWindowIsRefused`).
- **Redo over a payload ahead of the record.** The killed run can have
  applied operations the record does not cover. With Reuse on, the redo
  verifies each block it reads against the sums with the file's own length,
  and a Reclaim whose payload is already gone succeeds. A Write or Truncate
  whose payload is missing recreates it empty only when the object has no
  sum record (the trace of a Reclaim the killed run applied: it drops every
  sum before it unlinks); a missing payload whose object still has sums is
  a loss and is refused, with Trim on or off
  (`TestRedoRefusesARemovedPayloadWithSums`). Any block that does not
  match its sums is refused, with Trim on or off: a torn block (a kill
  between the payload write and the sum update) and a loss alike
  (`TestRedoRefusesATornBlock`, `TestRedoRefusesALostPayload`,
  `TestRedoRefusesALossAnEarlierRedoHides`). With a floor set, S6b's
  merge rule (below) accepts a mismatch whose kept bytes are all inside
  the lengths, and refuses every other one.
- **Consequence.** With Reuse alone a refusal rebuilds from genesis.
  With Trim on there is no genesis, so a refused redo leaves a volume that
  does not open (S6a: `TestTrimKillMidRewriteFailsClosed`). S6b (below)
  makes a kill between a payload write and its sum update reopen
  (`TestTrimKillMidRewriteReopens`) and bounds the reopen's work.
- **Refused while Trim is on, and with Trim off on a trimmed volume (K9).** The
  controlled cut, its journal info and the controlled suspend
  (`TestControlledRefusesTrimmedVolume`), and `Store.Export` once receipts were
  trimmed (image 1.0 needs every receipt).
- **Defaults.** 8 MiB segments and a 512 MiB journal window when unset.

### The pace of the history (task ub5, 2026-12-23)

- **The problem** (found by q65, measured by its review). A floor needs a
  SEAL and three checkpoints after it. Segments rotate by bytes and
  checkpoints are cut by catalog bytes, keys or 60 s, but the history limits
  count frames, journal bytes, receipts and segments. One-byte writes, as
  fast as they go, got `NO_SPACE` with no trim at write 1,788 (all
  defaults), 1,763 (64 KiB segments) and 14,334 (frame limit 131,072, or the
  64 MiB NFS budget); 64 KiB writes with all defaults at write 883.
- **Why not other default sizes.** No fixed pair of sizes fits every load:
  4,096 frames of small writes are about 2 MiB of journal, 64 MiB of large
  writes about 2 MiB of catalog. So the limits set the pace, and the sizes
  and all defaults stay as they are.
- **The rule.** With Trim on the service takes a *step* before a journal
  command once the history grew, since the last step, by 1/16 of any limit
  (frames, journal bytes, receipts, segments) or by 1/4 of the redo bound
  (R5). A step waits for the pending commit and its trim, closes the
  segment, and has the store cut at the next applied operation. While more
  than half of a limit is held a step is due at 1/256. At a start everything
  retained counts as grown, so runs shorter than a step still take steps.
- **Bound.** Write S(k) for the SEAL of step k and C(k) for the cut right
  after it. C(k) covers S(k); C(k+1) names it `next_floor`; C(k+2) makes it
  the floor and its trim unlinks up to it; the receipts below it go at
  C(k+3). Each step waits for the one before, so at most four steps are
  held, and five are assumed. A step is at most one command longer than its
  share. So no command gets `NO_SPACE` from history alone when each limit
  holds five steps below the growing commands' share (7/8). A
  kill leaves at most two steps to redo. The redo bound holds them while a
  command, with a SEAL, is at most five checkpoint intervals. A configuration with a
  smaller `IntervalBytes` than that is not refused: a start after a kill may
  then need a larger `IntervalBytes` (the operator rule above).
- **Kills in a row** (2026-12-27). The bound is that of one run. The commit of a
  start raises no floor and drops no receipts (I7), so runs that are killed early
  add up. Count the runs since the last one that dropped the receipts of the runs
  before it, which is one commit after it raised the floor above them: after n
  such runs up to 5 + n steps are held (`TestEarlyKillsAddUp`). Past half of a
  limit a step is short, but each run still takes a segment. With 16 segments the
  13th run in a row that was killed before the first commit after its start's got
  `NO_SPACE` for a write. Nothing is lost and no larger limit is needed: there one
  release and a restart, or two releases, brought the trims back. A run that
  lives until its third trim is back within five steps.
- **Small limits** (2026-12-23). A limit too small for that bound does not
  refuse the start: a volume that works with Trim off must not become one
  that cannot start because Trim is switched on. It is as safe as with Trim
  off, where the same reserves hold and nothing ever makes room. The start
  logs the limit and the smallest value that is enough (for bytes about 9 MiB
  with 1 MiB commands). Below it a command may get `NO_SPACE` before a trim,
  and at fewer than 13 segments a volume may fill. A volume that Trim off
  had filled allows at most one remove fewer in the smallest limits
  (`TestTrimWithSmallLimits`), and may stay full (below).
- **Leftovers count.** A clean stop commits a floor and unlinks nothing, and
  a killed trim leaves files. Every discovery counts these files against the
  limits of segments and bytes, but the writer did not: a volume that filled
  before the next trim was blocked, or never started again. Now the writer
  counts them, with Trim on and off, and with Trim on a start unlinks them
  before it serves, after it synced the workspace and its pointer
  (`TestFullVolumeWithLeftoversStarts`, `TestWriterCountsLeftovers`). A
  volume already stopped in that state starts with a larger limit. With Trim
  switched off again leftovers stay and also count against `Apply.MaxBytes`,
  which a start does not ask of them: the volume takes less than it could
  until Trim is on.
- **What it does not cover.** A failed trim or commit, a floor holder that
  blocks (none exists today), and the limits that do not count history
  (space, objects, reservations) still end in their own errors.
- **A volume filled with Trim off** and then opened with Trim on. Filled by
  growing commands it needs a few freeing commands before it grows again
  (`TestTrimAfterFullWithoutTrim`). Filled by its removes too, it stays full
  at any limit: a step needs a SEAL, and removes may use the history to its
  end. Then no command is admitted, no step comes and no trim, over any
  number of starts. It can be read as before. The way out is a larger limit:
  the start logs the limit, what is used and a value that is enough. Two
  limits count the journal's bytes, and the line names each that is too small.
  Changes then get the history trimmed. Keep the larger limit until a start
  logs at most half of the old one used: every start with Trim on logs what is
  used. After too few changes the old limit refuses the start
  (`TestVolumeFilledWithoutTrimStaysFull`). These lines never refuse a start
  (`TestHistoryLinesNeverRefuseAStart`). Under a very small old limit
  (seen at 5 segments and at 10,000 and 20,000 journal bytes) use never falls
  to half: such a limit stays raised.
- **Cost.** One extra segment and one checkpoint per step: with the
  defaults one per about 128 small writes.
- **With Trim off** nothing is counted, waited for or cut
  (`TestPaceOffWithoutTrim`, `TestNeverTrimmedIsNotPaced`), **unless a trim has
  dropped the journal's beginning** (rc5). Such a volume has no genesis to rebuild
  from, so a suffix over the redo bound would end it whatever the switch says. It
  takes the steps of the redo bound: wait for the pending commit, then ask for a
  cut. It closes no segment and drops nothing (`TestTrimOffAgainKillReopens`).
- **A commit that hangs, fails or is slow** cannot leave a suffix over the bound,
  with Trim on or off again. The next step waits for it, so the writes wait. A
  failed one blocks the store before the next append, and a start that cannot
  commit adds nothing to the journal. Tests kill the volume in each state and
  open it (`TestHungCommitStopsWrites`, `TestFailedCommitStopsWrites`,
  `TestSlowCommitKeepsBound`). A trimmed volume that is over the bound all the same,
  by a changed bound, is told what starts it (`TestOverBoundNamesTheWay`).
- Tests: `TestSmallWritesNeverFillHistory` (each limit as the first one),
  `TestMixedHistoryOverRestarts`, `TestShortRunsNeverFillHistory`,
  `TestLargeWritesNeverFillHistory`, `TestSlowCommitterNeverFillsHistory`,
  `TestKilledRunsNeverFillHistory`, `TestEarlyKillsAddUp`,
  `TestKilledLargeWritesReopen` (the redo bound), `TestPaceTakesFewCheckpoints`, `TestStepGivesWayNearLimit`,
  `TestTrimNamesSmallLimits`. The loads check the bound after every command.

### Operation IDs under Trim (task q65, 2026-12-22)

- **What the service's set protects.** `newUUID` never issues an ID that a
  retained frame or a reservation file carries. The set does not stop a
  second apply. That is the receipt's work while the operation is retained,
  and the per-kind precondition's after its receipt was trimmed (design
  Storage-core.md 6.1).
- **How long a caller may repeat an ID: not at all.** No caller can. An
  `fsapi.Command` carries no operation ID, so a client's retry is a new
  operation with a new ID. The one entry that takes an ID from its caller
  (`PlanControlled`) is reached only through `Service.Controlled`, which
  refuses while Trim is on (K9). A repeated ID can so
  only come from a bug or from two equal random UUIDs.
- **Why forgetting at the floor is safe.** A frame at or below the floor is
  never replayed, and a restart already forgets its ID. If the ID came back
  all the same, 6.1 refuses the repeat without a change. This holds for one
  node only; replicas (`105`/`8r3`) must argue it again.
- **The rule.** With Trim on the set is exactly what a restart builds: the
  operations of all retained frames and of all reservation files. An ID
  enters when its frame is appended or its reservation is made. It leaves
  when the last frame that carries it is at or below the floor, unless a
  reservation file carries it (a start refuses two files with one
  operation). A floor between a MUTATION and its COMMIT keeps their ID.
  Pins, segments and commands refused before their first append have IDs no
  frame header carries; they do not enter the set. A pin ID stays guarded by
  the pin's own record, a segment ID by the writer's list of segments.
- **Bound.** At most `Apply.MaxFrames` plus `Limits.Reservations` IDs,
  below `newUUID`'s budget, however long the run.
- **Between a commit and its trim** the live set still holds the IDs that a
  restart at the new floor would drop. It never lacks one a restart keeps.
- Tests: `TestTrimmedRunPastIDBudget`, `TestLiveIDSetEqualsRestart`,
  `TestIDSetAfterKill`, `TestDropToKeepsSplitOperation`. They keep the
  default limits but set a 1 KiB interval and 4 KiB segments; runs with the
  default sizes are the tests of the section above. With Trim off
  every issued ID is kept, except one of a command refused before its first
  append (task 2c5).

### Redo of a torn block (storage step S6b, task m65, 2026-12-19)

Applies only with Trim on and a kept record that names a floor (the
[S6b plan](../../design/Storage-core-S6b-plan.md) decides; its sections
are cited by number). With no floor, everything above is unchanged.

- **Precondition.** The killed run applies a frame only after it is
  durable (pinned in a test, commit 1). The journal, `index.db` and the
  payloads are on one ZFS dataset; another layout needs its own power-cut
  run first (plan 0).
- **J0** (above) ran before the start read the suffix. Every later pass
  therefore reads the same suffix.
- **Durable L0.** The first redo pass of epoch P stats every payload the
  suffix changes (the set X), writes those lengths (L0), a header naming
  P, its record digest and the suffix end, and a pass counter to the
  optional index bucket `redo` in one synced transaction, and reads it
  back, before the first redo write. Later passes of P load and check it
  and only raise the pass counter. A bucket that is corrupt, stale, for
  another suffix, incomplete, or names a missing payload the plan neither
  creates nor reclaims refuses the start (plan 2, reader table). The redo
  commit P+1 deletes the bucket in the same transaction as its record.
- **Merge rule (plan 1).** A block that fails its sums is accepted only if
  every byte the merge keeps from the file is either discarded by a later
  applied Truncate to at most its offset or a later Reclaim (clause D), or
  below all of L0, this pass's starting length and this pass's smallest
  earlier cut of the object (clause T). The gap of an extending write
  merges as zeros. Anything else is refused ("kept byte N is not below L0,
  Lpass and this pass's cut"), and with a floor set the start fails closed
  and keeps every file. A missing payload is recreated empty only when the
  object has no sums and the suffix reclaims it later (tightened rule 1a).
- **Acceptance records and the residual.** Every accepted block is written
  as an acceptance record (object, block, clause, pass, epoch) in the same
  index transaction as its new sum, with a running count; a count that
  differs from the records refuses. The total of all passes of the epoch
  is `ReuseStatus.RedoUnverified` with `RedoRecords`, the start line
  (`redo_unverified=N ... records=[...]`) and the expvar
  `homelabfs_redo_unverified`; P+1 stores it in Meta `redo-unverified`,
  shown as the last redo (`LastRedo`). The residual (plan 1, Lemma 3 iv):
  damage in place inside every length (bit rot, an outside write, or an
  outside cut and extension before pass 1) is accepted, recorded and shown,
  not detected; a nonzero count is not a failure by itself.
- **Upgrade and U1.** A floored epoch whose redo began under S6a is never
  continued by S6b. Every floored S6b start puts the guard (bucket
  `s6b-open` and Meta `s6b-epoch`) before it appends or redoes anything,
  and only a clean stop with an empty suffix deletes it; an S6a binary
  refuses an index that holds the guard or the `redo` bucket. A floored
  start with no guard and a non-empty suffix is refused (U1: "floored
  epoch P has a suffix that an older binary left; finish it under that
  binary to a clean stop, or discard the workspace").
- **A blocked stop keeps the guard (task 0c5).** A clean stop is one of a
  service that nothing blocked, whose journal writer vouches that the file
  ends at the last selected frame (`Service.cleanEnd`,
  `segment.Writer.End`). Any other normal stop keeps the guard, and the
  next start takes the crash path: J0, then the redo of every complete
  COMMIT in the file. A command answered as failed may then be there, whole,
  or be absent; an error never promised a rollback
  ([Filesystem service](../Filesystem-service.md)). Before, such a stop
  dropped the guard with a suffix left, and U1 refused every later start.
- **A failed journal write is undone (task gc5; every mode, Trim on or
  off).** When a frame write fails or comes up short (`ENOSPC`, `EIO`), the
  writer cuts the file back to the end of its last complete frame and syncs
  it, then reports the error
  ([rule](../Journal-format/02-record-kinds-and-segments.md#torn-tails-corruption-and-recovery)).
  The service still blocks, and `segment.Writer.End` still vouches for
  nothing, so the guard is kept although the file now ends cleanly: the next
  start takes the crash path above, finds no trace of the failed frame, and
  the next clean stop drops the guard. So a volume whose pool filled up
  starts again once there is space (`TestUndoneWriteReopens`,
  `TestKernelShortWriteReopens`). Half a frame can be left only if
  the cut itself fails, the process is killed before it, or a power cut
  comes before the cut is durable. After a kill behind the cut, J0 of the
  next start makes the cut durable. Every start refuses half a frame, with
  Trim on or off, and the guard stays: the service never repairs a torn
  tail (`TestFailedUndoReopen`). An operator can cut it with the volume stopped
  ([task 9c5](../../design/Torn-tail-repair.md)); the guard stays on through that,
  and the next start takes the crash path. A full ZFS dataset has
  [its own section](#the-undo-on-a-full-zfs-dataset).
- **Downgrade.** Start S6b to a clean stop, then downgrade. A start on a
  journal that ends in an unselected frame (a SEAL, or a MUTATION without
  its COMMIT) needs one more journaled command before its stop is clean.
  An S6a binary neither shows `redo-unverified` nor keeps it current, and the next S6b
  redo commit overwrites it; an earlier redo's residual then survives only
  in its logged `recover.unverified-reported` line.
- **Bounded reopen.** The reopen's work follows the suffix, not the
  history: frames redone and read, L0 entries, J0's synced files, one L0
  sync on pass 1 (`TestRestartBoundedByHistory`,
  `TestRepeatedRedoBounded`; numbers in
  [Performance](../../Performance.md)).
- **When Trim may go on outside tests (plan 6, Q15).** Only after S6b is
  merged after its durability review, the measurements hold, and o55 (S7:
  power cuts on FreeBSD/ZFS during writes, truncates, commits, trims and
  the redo) has passed; then only on disposable lab and canary volumes,
  through `nfsdev.OpenTrimming` or the daemon key `trim`. Never
  on production. Until then Trim stays off by default.
- **Check list before the key is set anywhere (rc5).** All of it, in this order:
  1. o55 has passed on FreeBSD/ZFS with `--trim`, power cuts during a step
     (SEAL, then cut), gc5's undo and the pointer write included, and plan 6's
     measurements 1 and 2 were repeated there.
  2. `volume-repair-tail` repairs a volume with a `REUSE` pointer. **Closed** with
     43700adb (`TestTrimKilledHalfFrame`); this was gate 3 of the ub5 review.
  3. The volume is a disposable lab or canary volume in the local profile, on a
     node that never replicated.
  4. The operator has read the [runbook](../../Trim-runbook.md) and has a snapshot
     from before the first trim, and knows that going back to it discards every write
     acknowledged since.
  5. A lost commit of the first trim, or one before a start with the key off, leaves a
     volume that starts, except as below, and that then survives the next ordinary
     kill. **Closed** (N1, B1 and N7 of the rc5 review). Open, refused, with every file kept: a later trim that
     was cut short, with its commit lost as well; and, after a lost commit of the first
     trim, any write to a part of a block since the last kept checkpoint, an ordinary
     append without a kill included (N9, above). Both need storage that lost a commit
     it had confirmed.
  6. Power cuts in the first starts with the key, on a volume that ran without it (D3 of 6m5): the kept store is taken or built
     anew, never short of a file. **Closed** in a VM on 2026-12-27 ([result](../../lab/Power-cut-starts.md#6-result)).

## The undo on a full ZFS dataset

Measured on FreeBSD 15.1 with a quota of 48 MiB (2026-12-23). A frame of more
than one record (128 KiB) that fails with `EDQUOT` can leave its first records
in the file. The truncate cuts them off and still returns `EDQUOT`; it is then
not in the intent log, and an fsync does not make it durable. That happens when
its transaction group is written, within about 5 s; only then does the freed
space count, and a truncate succeeds.

The code was then measured on the same system (`TestZFSFull` at 4f75ba66, the
same day): 8 of 8 runs on full datasets passed, with 131072 bytes of the failed
frame in the file and the cut after 1.0 s. With the power off:

| Power off | Next start |
|---|---|
| at once after the undo | starts, 4 of 4 |
| at once after the failed write | refused, 2 of 2 (the gap under "What is left") |
| a few seconds after either | starts, 4 of 4 |

- **The writer** goes by the size of the file. If nothing of the frame is
  there, it is done. If the truncate returned an error, it repeats it every
  second in the background, for at most 15 s, and syncs after one succeeded.
  It does not sync before: that would log the half frame's writes without the
  cut. It looks at the size before each truncate and leaves a file alone that
  is not as long as the failed write left it. If it could not see that length,
  it truncates only a file that already ends at the last good frame. Nobody
  waits: the command has its error at once, and the blocked service refuses the
  next ones at once. It logs when the cut is put off, durable or given up.
- **A stop** makes one last try and waits at most 5 s for it. A truncate on a
  suspended pool cannot be interrupted: the writer then reports
  `ErrUndoRunning` and leaves the descriptor to that call. The daemon and
  `nfsdev` then keep the volume's lock until the call has returned, whatever
  state the store is in, so that it cannot cut a new writer's frame. A start
  before that is refused, in the same process with a text that says why. The 5 s
  hold for this repetition only: a stop still waits for a call that hangs in the
  first cut, in a start's truncate or in the store's last commit.
- **The next start** truncates the open segment to the size it has, which cuts
  nothing. Its J0 may just have logged the writes of a half frame; the
  truncate puts the size behind them. Without it a power loss could leave
  parts of that frame behind a new, acknowledged one: corruption, which no
  repair may cut. If the dataset is still full, this truncate fails. The start
  serves reads all the same, and every command that needs a frame gets
  `ENOSPC` until the repeated truncate has succeeded. This holds for a record,
  a seal and a rotation; a new segment is a new file and owes nothing. Any other
  failure of this truncate (`EIO`, a file that is not as long as verified) is
  answered the same way, so that reads go on, but does not end with free space:
  `writes_refused` in the admin status names the reason (`dataset-full`,
  `size-mismatch`, `truncate-failed`), and each new reason is logged.
- **What is left.** A power loss before that transaction group is written can
  bring the half frame back as a torn tail, and then every start refuses. No
  acknowledged write is lost, and `volume-repair-tail` cuts it by the same rule:
  no sync before a truncate has succeeded. It takes the transaction group before the cut's,
  or something that put the frame's writes into the intent log meanwhile: J0 of
  a start, and by reading the ZFS source, not measured yet, `sync(8)`, an fsync
  of the file by another process, and `sync=always` on the dataset.
- **Other truncates and failed writes** need no change. A payload truncate or
  write that fails (`storage`) blocks the service before the command is in the
  index record. The next start repeats it from the journal, and refuses while
  there is no room. It must not take the cut for done: only a truncate that
  succeeded is durable with the payload's sync. The same holds for the empty
  payload of a new object.
- **Tests.** `undo_full_test.go`, `undo_owed_test.go` and `undo_look_test.go` in
  `segment` (a model of the above), `undo_lock_test.go` in `nfsdev` and
  `daemoncli`, `TestFullPoolPowerLoss`, `TestStartOnFullPool`, and `TestZFSFull`
  on a real dataset; its comment says how to run it, also with a power loss.

## Performance consequence and validation

With A, an unbatched sequential daemon write waits at least
`max(local journal sync, partner receipt) + commit/visibility work`. B would remove
the partner wait from ordinary replies but still pay local sync; fsync would wait
for the partner backlog. B trades lower possible ordinary-write latency for a
weaker failover guarantee. Group commit and bounded pipelining can amortize sync
cost under either option without acknowledging past a missing required prefix.

The historical [PoC benchmark](../../PoC-fuse-and-benchmarks.md) measured host
FUSE/ZFS at 1278.9 random 4 KiB write+fsync IOPS (about 0.782 ms per serial loop),
and 9p/FUSE/ZFS at 867.8 IOPS (about 1.152 ms). Median run fsync p95 values were
0.750 and 0.954 ms respectively, excluding the write syscall. Sequential buffered
writes were 303.3 and 241.7 MiB/s. These are transport-only observations with no
journal or replication. They cannot quantify A versus B latency without partner
and journal measurements; illustrative extra per-write waiting of 1 ms on a
1.152 ms serial loop would reduce throughput to about 465 IOPS. This is arithmetic,
not a prediction or measured network cost.

Future approved tests must exercise positive and rejected operations, short
writes, concurrent barriers, denied access, delayed apply, interrupted accepted
writes, partner loss, daemon restart, journal replay and crash windows. Verify
read-after-write and rename atomicity, permission freshness, writable mmap sync,
directory persistence and cached old-generation fencing on each supported native
adapter and separately on the full 9p path. Include an external oracle of replies
and recovery, and loss of both volatile copies where applicable. No tests were
run to establish these promises while drafting this spec.

References: [Replication](../../Replication.md), [filesystem semantics](../../Filesystem-semantics.md),
[platform contract](../../Platform-interfaces.md), [performance](../../Performance.md),
[deployment gates](../../Deployment-tests.md), [test approval](../../Test-automation.md).
