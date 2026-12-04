# zq3-r28 filled run inputs (2026-11-29)

[Run sheet](run-sheet.md) · [Pins](pins.json) · [Phase 1 facts](facts/) ·
[Run plan](../../zq3-run-plan.md) · [zq3-r27 fill](../20261128-zq3-r27-filled-plan/README.md) ·
[zq3-r27 record](../20261128-zq3-r27/README.md) ·
[r28 candidate](../../../../tools/integration/artifacts/evidence/xz3-20261128-r28/README.md) ·
[2q4 correlator rule](../../../../tools/lab/retained9p/README.md)

These are the exact run inputs for `zq3-r28`, the twenty-eighth attempt of
zq3: Phases 0 and 1 of the [run plan](../../zq3-run-plan.md) only, made on
the workstation from `main` `8ecb7d8`. They follow the
[zq3-r27 fill](../20261128-zq3-r27-filled-plan/README.md).

**No authority follows from these files.** Every class A step in the
[run sheet](run-sheet.md) still needs Paul's explicit final GO, the Phase 1a
unload and T7 (A8) included. Paul has not given GO for r28. His standing
approval covers the operator key copy, but only after the review and that
GO. The private `operator/` directory is empty, and nothing in
the fill read a key. **zq3 acceptance stays incomplete by design**, because
T5 does not run.

**f3 memory (Q1): narrow at the last reading, below the native guard's
floor before that.**
Phase 4's guard needs free + inactive of at least 3.5 GiB (917,504 pages).
It was 877,700 pages (39,804 short) at 15:31:17Z and 888,554 pages (28,950
short, about 113 MiB) at 15:47:51Z. The coordinator's read-only watch then
read 14,859 pages above the floor at 16:12:37Z and 13,852 above at
16:17:37Z. **While it is short, the run cannot start.** `memgate` checks it
in Phase 1 and right before Phase 4's first guarded step. A narrow pass in
Phase 1 can still fail in Phase 4 (Q1).

**Run timing.** r28 did not run on 2026-11-29. Every run follows the
[run-day order](#run-day-refresh). **Phase 5 starts by 21:25 UTC** on the
run day, and the run ends before the next 22:55 UTC dnf run (cutoffs: no
new case or step after 22:15 UTC, fallback 22:35 UTC, guest poweroff
before 22:45 UTC). These fixed times assume winter time.

## The kernel split and the approved reboot

- **The split:** the first read-only facts (2026-11-29 15:25:04Z) showed
  that dnf **#70** (00:55 EET, the 2026-11-28 22:55 UTC nightly run) had
  made `5.14.0-741.28.1.el9_9` the grub default while Rocky still ran
  `741.27.1`. The fill stopped there.
- **The reboot:** Paul approved one maintenance reboot, and the
  orchestrator did it. The records (private,
  `/home/paul/tmp/claude/hfs-xz3-20261128-r28/reboot-20261129/`) give
  `stop-rocky` issued at 15:29:03Z (`rc 0` by 15:29:09Z) and `start-rocky`
  `rc 0` at 15:29:10Z. These are action times, not a measured downtime. The
  15:29:51Z check showed Rocky on `741.28.1`. **That approval is used up**;
  another split needs a new one.
- **The pre-reboot facts** are kept, unchanged, in the private fill
  (`pre-reboot-facts-20261129T152504Z/`, with their `STAMP`). No input uses
  them. The live facts were taken again at 15:31:17Z.

## What changed since zq3-r27

- **Run ID** `zq3-r28`, guard root `/var/tmp/hfs-20261129-zq3r28-fdq`.
- **Candidate `86bc0cb7…`** (from `64a9e58`, also its repository baseline).
  The pins and package hashes below were computed from the package and
  agree with its evidence README:
  - **guest kernel, new** (3q4/5q4): build ID `1817bbb3…`, bzImage
    `cc8ad991…`, vmlinux `ef427aba…`, System.map `dd24f024…`. The plan's
    config, `modules.*` and the five modules equal zq3-r27's;
    `Module.symvers` (not in the plan) is `b68cf94a…` again;
  - **daemon, new** (1q4/7q4): `6d8719af…`. It has never run on f3, so
    **Phase 4 step 1a is required**;
  - **window, new:** `899753f8…`, `3b77c39c…`, inspector `6d8719af…`;
  - **exporter** `8cadae40…`, unchanged.
- **Stock kernel `741.28.1`** in the kernel plan, Phases 1, 3, 11 and 12 and
  the final checks. No pinned tool hard-codes a stock version: no `.py`,
  `.sh`, `.go` or `.json` file under `tools/`, `internal/` or `cmd/` names
  one.
- **`n1-gate.py` expects dnf #70.**
- **Tools:** `controller.py` and `rocky_kernel.py` have new hashes.
  **`correlate.py` is re-pinned** from `d20f9753…` to `8e685ac8…` (2q4).
  `hfs-runtime-prep` and the signer were rebuilt at `8ecb7d8`. `git diff
  64a9e58 8ecb7d8` changes no `.go` file, `go.mod` or `go.sum`, so both
  match the candidate's source.
- **Sheet:** see the next two sections and "New for zq3-r28" in the
  [run sheet](run-sheet.md).

**The "staged" `correlate.py` is the workstation snapshot's copy.** It is
not in either staging tarball and was not in zq3-r27's: it never runs on f3
or Rocky. The sheet runs it from `$S`, and `pins.json` names its hash
(`workstation_tools.lab_tools`).

## Sheet decisions

1. **READDIR refusal (1q4/7q4).** The `PREPARING` / INDETERMINATE / `-110` /
   `Open` ≥ 1 text is gone. A refused page ends TERMINAL/IO in the same
   CALL, the `listdir` fails at once, and `Open` returns to 0. It and any
   `malformed READDIR page` line are findings.
2. **Advance lines (3q4/5q4).** Both strings are copied from patch 0004
   (after its `9p-hfs: session %pUb ` prefix). They are expected. An
   `EXPECTED_TARGET` recall after one of them is R27-2 again.
3. **Correlator rule (2q4).** Stated in the sheet. **Any refusal still
   stops the matrix.**
4. **Baseline recall check: included.** `controller.py` records no baseline
   OBSERVE. `correlate.py` binds only the one it is given, refuses a row of
   `evidence.controller.recalls.recalls` with `outcome` `OPEN`, and needs
   rising sequences, not consecutive ones. From the second case on it also
   needs the baseline to follow the previous release, which a later OBSERVE
   still does. So a second baseline for one case is allowed, and no tool was
   changed:
   - `basewait CASE` (session.sh) is in T1-T4's BEGIN/END blocks, between
     the baseline and `probe`/`next`. `sh/p10-baseline.py` uses the
     correlator's own checks. It refuses a recall without one of the
     daemon's three outcomes (OPEN, COMPLETED, ABANDONED;
     `internal/viewcontrol/recall_history.go`);
   - a recall in flight means a 10 s foreground wait and a fresh OBSERVE at
     the next sequence, at most twice (zq3-r27's longest recall took 8.6 s).
     Nothing is overwritten. Any other result means the case is not
     dispatched, and the run goes to Phase 11;
   - `BL` names the accepted baseline. The old pass, `BL` and `RT` are
     cleared first (round 2 below).
5. **Block 2b (R27-3).** Its lines are single simple commands
   (`ownersnap`, `ownercheck`, `ownerretry`) with R25-2's behaviour.
6. **Kept:** gn4, 9n4, hp4 (any `view retire` errno other than 0 or -11 is a
   finding), the R25-2 retry and the R23-2 wait rule.
7. **Past T1 (first real run).** T8's check named zq3-r10's m1 session
   (`df8e1015-…`); it now names this run's (`9cb9dc17-…`). T9's lost-reply
   check does not use the fence rule; T10 needs a quiesced controller, and
   T11 binds no OBSERVE. Uncertain points are Q3 and Q4.

## Review round 1 (2026-11-29)

The candidate, pins and staging passed. Six findings blocked the fill:

1. **Changed dnf transaction.** The reviewed `phase1` exited 0 on a new
   transaction, and `gate` ignored it. `phase1` now exits 3 for one and 2
   for a bad record. `gate` also takes the saved `p1-upgrade.json` and
   refuses a missing, non-boolean, duplicated or `false` field, and any
   difference from the record. Phase 1a's `kldunload` lines run only behind
   `p1ok`, which needs `gate`'s GO and a passed memory check. After a stop, the
   run starts again at step 1 of the [run-day order](#run-day-refresh).
2. **Memory check.** `memgate` and `sh/mem-floor.py` replace the prose: page
   size exactly 4096, free at least 262,144 pages and free + inactive at
   least 917,504. Anything else fails closed. Phase 1 takes at most 8
   readings, 30 s apart, each in its own new file (520 s at most with round
   2's pass: 25 s per call and 11 s per check are enforced). Phase 4 takes one (58 s) right
   before its first guarded step, and the guard runs only behind `mem-ok`.
   If that one is short, step 1a's failure path applies. It covers what
   exists by then: U2 (`rocky_kernel.py remove`) removes an unselected test
   kernel, and the staged trees stay as evidence. **While memory is short,
   the run cannot start.** Nothing may free memory or lower a floor to pass
   it, and the GO says so.
3. **Recall OPEN at the retained OBSERVE: included, with one extra rule.**
   `retainwait CASE` runs between the first retained OBSERVE and
   `correlate.py case`:
   - **The evidence for the extra rule:** a later retained OBSERVE alone
     could hide a real failure. The correlator compares only the baseline
     and the OBSERVE it is given. If the case itself left no journal effect,
     background activity during the wait can still move the position, and
     the correlator accepts (a test shows this). So **the first retained
     OBSERVE must already show the position ahead of the baseline**;
   - every retained OBSERVE must pass each check that does not depend on the
     OPEN recall, against the baseline and against the OBSERVE before it. So
     a change that appears and goes away again stops the run. The checks are
     the correlator's own functions (`sh/p10-retained.py`). Nothing may go
     backwards, and a recall record may only go from OPEN to COMPLETED;
   - it waits only if exactly the newest recall is OPEN and unfenced (the
     daemon allows no other) and every other new one is COMPLETED and
     unfenced. Only the OPEN recall's participants are not judged yet. It
     takes at most two fresh OBSERVEs, 10 s apart, all kept;
   - **pairing holds:** `RT` names the last retained OBSERVE. The unchanged
     `correlate.py case` judges it in full, and any refusal still stops the
     matrix. The next baseline and T9 start from `$RT`, so no sequence is
     used twice. With fixed names, one more OBSERVE made T2 reuse a
     sequence ("non-monotone sequence 6 (last 6)", reproduced);
   - any other end leaves `RT` empty: no `correlate.py`, no `release`, the
     payload stays, and the run goes to Phase 11. `retainwait-CASE.jsonl`
     holds every digest, sequence and journal position, and whether the
     position moved during the wait.
4. **Run ID.** The zq3-r14 note's wait-helper line named `zq3-r27` as the
   current run. No other old run ID is used as the current one in the sheet,
   this README or the helpers.
5. **Contradicted claims.** T1's probe took 183, 180 and 194 s in zq3-r25 to
   zq3-r27, so "fits easily" and its timeline are gone. The Phase 5 estimate
   is not "similar": see below.
6. **OBSERVE limits and sequences.**
   - Every OBSERVE is ended locally after 50 s plus 5 s to the kill. The
     daemon may use 5 s to read the request, 30 s to observe and 5 s to
     reply, and ssh 5 s to connect: 45 s. SSH keepalives do not end a hung
     command.
   - `tf3` records the sequence in `obs-seq.log` (`sh/p10-seq.py`, fsynced)
     **before** sending, and sends nothing that is not above every recorded
     one. `nextseq` reads that log, so a killed, hung or lost call cannot
     have its number reused. Gaps are allowed: the daemon only refuses a
     number at or below the last accepted one.

**Time budget (enforced limits, updated in round 2):** `retainwait` is 3
checks of 11 s, 2 waits of 10 s and 2 OBSERVEs of 55 s: 163 s. `basewait`
is 11 s more for its pass (174 s), and `caseok` is 11 s. Other short local
helpers, such as the sequence log's, use the slack, as in round 1. A dispatch is 255 s plus up to 4 s for
its ssh to end (`controller.py`'s `bounded_child`): 259 s.

| T1-T4, per case | s |
|---|---|
| Baseline OBSERVE | 55 |
| `basewait` | 174 |
| `caseok` | 11 |
| `probe` or `next` | 259 |
| Retained OBSERVE | 55 |
| `retainwait` | 163 |
| `release` | 259 |
| Slack (not enforced) | 90 |
| **Total** | **1066** |

- **Latest T1-T4 start:** 3600 − 1066 − 300 = **2234 s** (37:14) after the
  launch. The review's 740 s, 2560 s and 5345 s assumed 80 s per wait, which
  the limits do not give.
- **Worst-case sum:** 180 + 4 × 1066 + 300 + 615 + 990 + 300 = **6649 s**,
  above the 3600 s guard. A slow run stops early, as before.
- **Restoring Rocky:** every budgeted step still ends at least 300 s before
  the guard's bound. A case started just before the 22:15 UTC cutoff ends by
  **22:32:46**, 134 s before the 22:35 fallback. So the 22:35 and 22:45
  steps and Phase 12 keep their times. Phase 11's own lines are not all
  under local limits, so this shows only that the new budget does not cut
  into them.
- **Still without a local limit:** ARM and RESTART (the client itself ends
  after 100 s) and some SSH lines in Phases 4 to 12.

**Phase 5 with a negative estimate (code and sheet).** It was −0.26 GB at
15:31:17Z and −0.19 GB at 15:47:51Z, against +0.17, +0.18 and +0.10 GB in
zq3-r25 to zq3-r27 (`p5-estimate.py` on the raw records). The 15:47Z reading
has no `c_min`, so the 15:31Z value is used. Laundry and Rocky's RSS are in
neither reading, and the `active_based` estimate does not use them.
1. `p5-estimate.py` prints `short_of_bar: true` and `drain_recommended:
   true`, and always exits 0.
2. Step 1b drains once. It records pages before and after, but **nothing
   estimates again**.
3. **Nothing stops.** Steps 2-3 select the test kernel and stop Rocky.
4. **Phase 6 is the only binding check of the bar, after Rocky has
   stopped.** It does not drain again, because step 1b already did. **If it
   fails, the recovery is U3** (one boot of the test kernel under the normal
   config, then a reboot to stock).

zq3-r18 and zq3-r19 started at −1.25 and −1.28 GB, drained and passed Phase
6 by 0.26 and 0.37 GB, but after a swap clearing that this run does not do.
The Phase 1/4 memory check is a separate rule and says nothing about this
bar. This review changed no Phase 5 or 6 rule or limit.

**GO text.** Paul has a standing approval for the operator key copy, so the
GO does not ask about it. The orchestrator copies it only after the review
passes and Paul gives GO for r28, and only `sign_watch.py` uses it. **r28
still needs Paul's GO.** The GO excludes another Rocky reboot (beyond the
sheet's own stop, start and U3), freeing memory to pass the Phase 1/4 check,
and lowering any limit (round 2's wording). Phase 5's reviewed drain stays allowed as its own
step.

## Review round 2 (2026-11-29)

Four findings blocked c2b7004. They share one fault: every sheet line runs
in its own shell, so a failed check stopped its own line but not the later
ones. Now a check removes its old pass file first and writes a new one
last, and each protected line checks that file itself (`sh/gate-pass.py`).
**Round 3 passed these four fixes. r28 still needs Paul's GO.**

1. **Dispatch (T1-T4).** Each `$CTL probe`/`$CTL next` line starts with
   `caseok CASE &&`. `basewait` removes the old pass and clears `BL` and
   `RT` before anything else. Its new pass holds the case, the accepted
   baseline's name, its SHA256 and its sequence. `caseok` needs `BL`, the
   unchanged file and the newest entry in `obs-seq.log` to match it, and
   `p10-baseline.py` must pass again.
2. **Phase 1 memory pass.** `p1begin` starts each attempt with a fresh ID
   and removes both memory passes. `memgate` removes the old pass before
   it checks its arguments, and each attempt can use it only once. `p1ok`
   checks the attempt, the reading's hash and the times, and runs
   `mem-floor.py` on the reading again. It refuses a time in the future
   and a reading or pass older than **900 s**: about twice the estimates
   for Phases 1 and 1a (5 + 2 min). Phase 1's files must be in the block's
   order. An old pass stops counting only after `p1begin` starts a new
   attempt.
3. **Phase 4 memory pass.** `memgate p4` removes the old pass first, and
   only `mem-ok` writes a new one, for this Phase 1 attempt. Later guards
   and host changes start with `p4ok &&`, also when they are added by hand
   for a retry or a `-resume`. It has no age limit: a resume may run until
   its 55 min plan expires, and a limit could stop it half way, after
   `setup`. The native guard also checks memory itself at each start.
4. **Sequence log.** `seqinit` creates `obs-seq.log` once, in Phase 8, with
   `L` as its first entry. It never replaces a log and refuses once
   OBSERVE evidence exists. `intent` never creates a log, and a missing,
   empty or damaged one stops an OBSERVE before anything is sent. Every
   OBSERVE that the sheet sends (Phase 9, T1's baseline, `obs`, the waits
   and the failure block) goes through it. The `usable` gate's own ones
   come before it, and Phases 11 and 12 send none. The log covers OBSERVE
   only, not ARM or RESTART. If the log **and** all OBSERVE evidence are
   deleted, nothing local can notice.
5. **Failed OBSERVE (included).** `obsfile` gives a reply its `.json` name
   only after exit 0 and keeps any other as `.failed`. A used name is
   never used again. So a failed call that returned a valid reply cannot
   become a baseline.

**Every Phase 4 command line** (the list in `dryrun/review2.py`; a test
compares it with the sheet and, separately, finds what runs a guard or
changes a host):

| Block | Gated | Read-only on f3 or Rocky | Workstation only |
|---|---|---|---|
| 1 | none | hashes, `ldd`, `p4-libs.sh`, `stat`, window `facts`, ssh hash, `ps`/vmm/`kldstat` | `hpin`, append the library hashes |
| 2 | none; **the window plan's write to `$R/records` comes before the memory check, so no pass exists yet** | the plan's hash | split the facts, `F3_NOW`, fill the plan, `WP` |
| 3 | `unsupported-before` guard (directly behind `memgate p4 1 &&`) | the test's `stdout`, checked on the same line | none |
| 4 | `process-observer` guard | its stdout and stderr | `p4-observer.py` |
| 5 | window `setup`, `qualify` guard, `fusefs` load | directory `stat`, `absent`, `--check-descriptor-exec` (no child or runtime) | `W` |
| 6 | `ssh-keygen`, public key to Rocky, `enrol` | print the public key | `EA` |

The cleanup for a Phase 4 failure is in other blocks and needs no pass: U2,
the window restore and the observer key removal on Rocky and f3.

**Whole-sheet search.** No other instance was found in the code that these
fixes touch, so nothing else was changed. But many other checks only print
a result, and **a later line does not depend on it**. The command lines
were read, and for each check or group of checks one or more later lines
were run (`scratch/sweep-r2.py`, private). That is 34 runs, each in its own
bash, without a network and with recording stand-ins. The listed checks
were not made to fail; their results were simply missing. All 34 reached a
command, but the stand-ins hide refusals by the real tools. Four of the 34
are the last bullet's. **lq4 tracks the others.** Round 3 added operator
checks for some of them, but these still block nothing automatically:
- **Phase 5, the most serious:** the nightly gate's STOP, the rechecks, an
  iormesh VM or a failed `select` do not stop the `select` or
  `stop-rocky` line;
- **Phase 1 to 3:** other Phase 1 facts (iormesh VM, swap, `/.autorelabel`,
  kernel split, pod runtime) do not stop the unloads. `p1ok`'s refusal and
  the `absent`, hash and pod digest checks do not stop staging, the kernel
  install or the pod build;
- **Phase 4:** a failed F1, host state or plan hash check, a failed
  `unsupported-before` test or a failed step 1a (`p4-observer.py`) does
  not stop the later writes, guards and `setup`. A failed `setup` or
  `qualify` does not stop the `fusefs` load or the key lines;
- **Phase 6 to 8:** a failed bar, swap or descriptor check does not stop
  `host.py setup`. A failed setup does not stop `volume-init`, and Phase
  7 failures, `hpin` or the key check do not stop the bootstrap line;
- **Phase 9 and 10:** `gbudget`'s STOP and `p9-observe.py` do not stop the
  OBSERVE or dispatch lines. Failed cases, the T7 request hash and an ARM
  that is not `ARMED` do not stop the T6, T7, T9 and T10 lines. The
  controller refuses lifecycle steps unless every planned case is
  released, but it does not read `t9-armed.json`;
- **Phase 11 and 12:** `gone=no`, a native mount that is still listed, a
  set `next_entry`, an unfinished Phase 11 or a failed `check --expect
  stock` do not stop the cleanup, poweroff, start or `remove` lines. From
  the code only: `host.py cleanup --child-pid` refuses while that PID
  exists;
- **safe after a failed `retainwait`:** the real controller and correlator
  ran on a copy of the dry run's timeout. `case`, `release`, T2's three
  lines, T9's first OBSERVE, and the first T9 and T10 lifecycle steps
  changed no controller file or state and made no call to the stub f3,
  and the payload stayed retained (nothing else was compared). A refused ARM or RESTART command sends only an empty
  `doas -n`.

## Review round 3

Round 2's four fixes passed. Three wrong instructions blocked the fill.
**This round changed only sheet and README text, operator checks and
tests.** Every `sh/` helper, `session.sh`, limit, tool, fact, plan and
tarball is unchanged. **Review round 4 (2026-11-30, a0c911f) passed these changes. r28
still needs Paul's GO.** The `unsupported-before` command came later
(next section).

1. **`select` and `stop-rocky`.** `| tee` makes a failed `select` line exit
   0, and the failure rule came after `stop-rocky`. Now the stop rules and
   Checklist A come before `select`. Checklist B and its failure steps come
   between `select` and `stop-rocky`. Saved results count only by their
   contents. Repeated checks and failure steps save under new names. "Failure in step 1" does not apply
   after `select`, because it assumes an empty `next_entry`. If a stop was
   or may have been sent and Rocky is not clearly stopped, the run stops
   for inspection, because U1 and U2 must not run during a shutdown.
2. **T9.** Only an exact `ARMED` from `jf $E/t9-armed.json status` lets CALL
   run. Anything else stops the rest of T9, T10 and T11. A clear `REFUSED`
   runs T8 and then Phase 11; an unclear result goes straight to Phase 11.
   **Timing (read from the code, not measured):** no timer runs between ARM
   and CALL, and the correlator sets no time limit between them. The real
   limits are the guard's and the controller's 3600 s and the 22:15 UTC
   cutoff. `guest.py` asks for the ARM "immediately before" CALL, but
   nothing enforces it. A longer gap still has a cost: another MKDIR on m0
   could fire the fixture first, and other journal activity could change
   the classification. So CALL runs at once after `ARMED`.
3. **Run-day order.** This README and the sheet now have the same one
   ([below](#run-day-refresh)).

**Small fixes:** an `EXISTS` line stops the run before extraction, and an
old pass stops counting only after `p1begin`. `unsupported-before` needs
`"error": null`, `"exit": 0` and a passed test. **The guard's line cannot
show whether the test was skipped:** a skipped test also exits 0, and
zq3-r27's run log records only `exit 0`. Only the guard's `stdout` file on
f3 can show it. This round added no new host command, so it only named
that file. The next section adds the command.

**These are operator checks.** A separate later line is still not blocked
automatically: after a failed `select` or a refused ARM, `stop-rocky` or
CALL would still run. A test shows this, and lq4 tracks it.

**Checks:** red first, on 254e09c with stand-ins and no network:
- the `select` line exits 0 although `select` exits 1, and `stop-rocky`
  still runs (the rule stands below it);
- CALL still runs after a refused, empty or missing ARM reply;
- the README and the sheet give different run-day orders.

The private tests (`scratch/review3-tests.py`, 15) check the order of the
rules, look for old conflicting wording, and require each new host
command to be in the 254e09c sheet already. They run the new `jf` lines on
good, failed, empty, missing, malformed and wrong-value files, and on
zq3-r27's real ones. Two drafting mistakes were fixed before any of these
tests ran: a path after `select` that assumed an empty `next_entry`, and
two different restart steps.

**Discarded run:** one run of the recall scenarios overlapped the laptop's
sleep (2026-11-29 21:08:09Z to 2026-11-30 07:28:06Z). It passed but does
not count. Its log is kept, no process was left, and the rerun with the
same limit passed. The other checks of the new sheet also ran again after
the sleep, on its final text. Red first had finished before the sleep.

## After review round 3: the `unsupported-before` check

The orchestrator approved **one new read-only f3 command**. No other
command changed. The helpers, `session.sh`, limits, tools, facts, plans
and tarballs are unchanged too. **Review round 4 passed it; r28 still needs Paul's
GO.**

- **The line** is the second one in Phase 4 block 3, right after the guard.
  It reads only this stage's `stdout` file, with step 1a's `f3 "doas -n
  cat …"` form. The guard makes the stage directory root-only (`0700`).
  Unlike step 1a's line, whose plain `>` would overwrite an older file, it
  needs a saved file that does not exist yet. It has no pipe (step 1a's
  read has none either), so a failed read cannot be hidden. The read and
  the check share one line, so the check only sees a file that this line
  just read in full.
- **A pass** is the size, then exactly `native-unsupported-test: PASS` and
  `rc=0`, together with the guard's `"error": null` and `"exit": 0`. The
  saved file must be exactly the three expected lines; only the time may
  differ. Anything else stops Phase 4. Checklist A uses the saved result.
- **Where the format comes from:** a real FreeBSD run of this test alone,
  under the native guard, with the sheet's flags except for a 45 s timeout
  (`20261105-w24-descriptor/summary.json`). No saved run shows a skip of
  this test alone, or a failure or cut-off output of it. Those shapes come
  from the runner of the staged binary's Go version (go1.27.4), with the
  sheet's flags and a stand-in test of the same name (a 1 s timeout for
  the timeout case, and changed flags for the wrong-name, other-test and
  duplicate cases). Its pass has the same shape as the real one. Real
  skips and passes in larger runs agree line by line.
- **Red first on 3b42ef5:** for a skipped test, the real guard code
  reports `error` null and `exit` 0, and no command line read the test's
  output. A wrong test name, a duplicate pass and an early exit 0 also
  exit 0.
- **Tests** (`scratch/review4-tests.py`, private): 12 pass. The exact line
  runs in its own bash on real and go1.27.4 outputs; skipped, failed,
  missing, wrong, duplicate, conflicting, reordered, empty, cut-off and
  malformed output; missing and unreadable files; failed SSH calls (one
  with a complete-looking copy); old and existing files; and a retry. The
  Phase 4 list has the line as read-only, before the next guard. Of 33
  changes that each break one part, 32 are caught, and the control
  passes. The other one, `>>` instead of `>`, changes nothing, because
  the saved file cannot exist at that point. One change (a `FAIL` result
  before a final `PASS`) first had no test; it has one now.
- **It is an operator check.** A test shows that after `STOP`, the next
  guard line still runs when someone runs it (lq4).

## Phase 1 facts (2026-11-29 15:31:17Z)

Read-only, as in zq3-r27: pinned host keys, `StrictHostKeyChecking=yes`, no
global known_hosts, one bounded batch per file. Nothing was written on f3 or
Rocky. The [public facts](facts/) are zq3-r27's set; the Rocky Phase 1 batch,
the stderr files, the f3 ssh line and the pre-reboot facts stay private.

**f3:**
- boot `1794574308`, unchanged; `rocky` Running (PID 54016); `freebsd`,
  hfs-test0..2 and **iom1-3 Stopped**; no iormesh k3s VM listed; `/dev/vmm`
  holds only `rocky`;
- `fdescfs.ko` 44 and `fusefs.ko` 45 loaded, no fuse/fdesc mount: **Phase
  1a runs**. Swap 0: no Phase 0b;
- memory (15:31:17Z, 2 minutes after the reboot): free 749,889 pages (3.07
  GB), inactive 127,811 (0.52 GB), active 1.53 GB, wired 11.33 GB, ARC 9.90
  GB. At 15:47:51Z: free 760,737, inactive 127,817, ARC 9.93 GB, swap 0;
- the r28 paths are absent; zroot ONLINE, 340G free; the PoC share present;
  f3 `/usr/bin/ssh` `6a9e5573…`;
- **UEFI vars `234b6c57…`** (`7c270026…` at the zq3-r27 fill);
  `rocky.conf` `c101adf1…`, vm-run `43753bc8…` and firmware `6b48e967…` are
  unchanged.

**Rocky:**
- lstart `Sun Nov 29 15:29:10 2026` UTC, boot ID
  `23ba7631-5bdf-48c6-8efc-90815d4455ef`;
- **running kernel = grub default = `saved_entry` = `741.28.1`**,
  `next_entry` empty, `needs-restarting -r` `rc 0`, systemd `running`;
- Enforcing; no `/.autorelabel`, `hfs-xz3` boot file or `/etc/homelabfs`;
  `authorized_keys` `e08542dc…` (one line), python3.9 `729ac37f…`;
- stamp `2026-11-29` (00:58:54 EET). dnf **#70** altered 18 packages, all
  kernel ones, and removed 741.22.1. The pod runtime hashes and NEVRAs equal
  zq3-r27's, so the pod pins did not move.

## Run-day refresh

r28 did not run on 2026-11-29. **Every run follows this one order**, the
same as in the [run sheet](run-sheet.md):
1. **That day's dnf stamp:** the nightly run (22:55 UTC the evening
   before) has stamped the run day's local date.
2. **Phase 0.** Also `git diff --stat 8ecb7d8 <main>` over the tools: it
   must be empty, or show tests and docs only.
3. **Read-only facts, for comparison only,** against the 15:31:17Z ones.
   Save them outside `$E`. They are never Phase 1 records, so no `p1begin`
   and no `memgate`.
4. **Any update or new fill that a difference needs, then its review**
   (below). With no difference, there is nothing to do here.
5. **Phase 0 again.**
6. **Paul's GO.** The operator key is copied only after it.
7. **A new Phase 1** (`p1begin` first), **then Phase 1a straight away.** A
   difference found here stops the run; start again at step 1.

What a difference means:
- **dnf #71 or later:** stop for a reviewed update, even if nothing pinned
  changed. In that case, update `n1-gate.py`'s expected transaction and the
  sheet's N1 lines, then its hpin in `session.sh`, then `session.sh`'s hash
  in the Phase 0 list and `pins.json`. hpin refuses a stale pin.
- **The running kernel differs from the grub default (the kernel split):**
  Paul must approve a reboot. Then come a new fill and its review.
- **A Rocky restart, an f3 reboot or changed UEFI vars:** a new fill and
  its review. Changed UEFI vars also need a new argv record.
- **A changed pod runtime or f3 `ssh`:** update the affected template or
  plan and its pins, then get it reviewed.
- **Changed tools or workstation `ssh`:** follow the sheet's plan-revision
  or refill rule, then get it reviewed.
- **iormesh VMs, swap or modules:** the sheet's stops apply unchanged, and
  Phase 1's memory floors must be met.

A second Phase 1 needs `p1begin` and a new label. Never reuse passes, `EA`,
window plans, boot entry IDs or readings from an earlier attempt. An old
pass stops counting only after `p1begin` starts a new attempt.

The N1 gate refuses a Phase 5 start sooner than 35 minutes after the nightly
run. Phase 2 does not start before then either (23:30 UTC). **The sheet's
fixed UTC cutoffs assume winter time (EET, UTC+2).** In summer time they
would be an hour too late: Phase 1's EET check stops the run, and the sheet
needs a reviewed update.

## Inputs

[pins.json](pins.json) holds the full hashes. The main ones:

| Input | SHA256 |
|---|---|
| Candidate manifest | `86bc0cb7daac4f9af9164f740642d469621046ee65a1f826eee90aee09de6788` |
| `hfs-runtime-prep` / signer | `78aa26c1…` / `86af6f6c…` (go1.27.4, `vcs.modified=false`; two builds of each, the second with `-a`, were identical) |
| `controller.py` / `rocky_kernel.py` / `correlate.py` | `76390391…` / `7b9a02f3…` / `8e685ac8…` |
| `guest.py` (the batch `probe_sha256`) | `e436ae72…`, unchanged |
| Spec | `0351b3ca…` (zq3-r27's renamed) |
| Bundle: runtime config / request template / volume-init | `a8f0bcd7…` / `b17d6e95…` / `96a88ebd…`; sessions hfs0 `53d620f0-…`, hfs1 `9cb9dc17-…`; volume `457790b4-…` |
| Argv record | `4b47c6aa…`, args `28352929…` |
| Kernel plan | `aa77b919…` |
| Bootstrap template / filled plan | `78db4a10…` / `e5ab2aae…` |
| Batch template / synthetic check copy (not a pin) | `e33bed12…` / `18931c28…` |
| Guard argv | `1acd30e8…` |
| Pod template | `f29ce0c5…` |
| Lock-probe templates m0 / m1-T8 | `b85101e7…` / `4e58101a…` |
| Window pins | `593e7309…` |
| Staging tarballs f3 / Rocky | `b04957ec…` / `80ecfefa…` |
| `session.sh` / watcher | `b1dd5ba3…` / `b1073515…` |
| `n1-gate.py` / `p4-observer.py` / `p10-baseline.py` | `b2bea383…` / `6e42c25f…` / `e32f2e9c…` |
| `p10-retained.py` / `p10-seq.py` / `mem-floor.py` / `guard-budget.py` | `17f14c94…` / `c4c4d283…` / `541755ce…` / `4eddaae4…` |
| `gate-pass.py` (new in round 2) | `58a88c91…` |

The staging tarballs hold 17 f3 and 18 Rocky files (tar mtime
`2026-11-29T00:00:00Z`, `0/0` owners, no parent entry). Against zq3-r27,
these files changed:
- **f3:** the daemon, the two window artifacts, the argv record, volume-init
  and the runtime config;
- **Rocky:** bzImage, System.map, the kernel plan and `rocky_kernel.py`.

Both tarballs came out the same when built again, and all 35 extracted
hashes matched. The private keys, the runtime config and the tarballs are
never committed.

## Signing and run-time fills

As in the [zq3-r27 fill](../20261128-zq3-r27-filled-plan/README.md#signing),
with these values:
- the watcher `b1073515…` signs only the two exact commands in
  `pins.json` (`bootstrap.signer_enroll` and `signer_bind`), and only with
  the signer `86af6f6c…`;
- the operator key path is
  `/home/paul/tmp/claude/hfs-xz3-20261128-r28/zq3-r28-fill/operator/operator-signing-key`.
  It is empty until Paul's GO.

The [run-time fills](../20261128-zq3-r27-filled-plan/README.md#run-time-fills)
are zq3-r27's, with stock `741.28.1`, dnf #70, module ids 44 and 45, the
15:31:17Z incarnation, and daemon `6d8719af…` in F3a (**required**). F1
(`6a9e5573…`) and F24 (`hfs_fdattr`) are filled. `PM` is expected to be
`34a71569…`; any other digest is explained before `build`. `BL` is new:
`basewait` sets it for each case.

## Checks

All ran on the workstation. Only the facts and the later memory reading
contacted a host, read-only.

- **Snapshot and clone:** the snapshot archive and a fresh `git archive
  8ecb7d8` are the same bytes, and the extracted contents match. The clone
  is clean and at `8ecb7d8`.
- **Phase 0 block**, extracted from the final sheet: `argv.py verify`,
  `check-argv`, `bootstrap.py check`, the synthetic batch check (four cases,
  T5 deferred, `fd_attr` true), workstation ssh `d4c70b09…`, `hpin`,
  `okpin` and the six `sha256sum` pins passed.
- **Kernel plan negative:** the r27 package refuses: "use the r28 rebuild
  (86bc0cb7)".
- **Bootstrap:** the unfilled template refuses and the filled plan passes.
  Refused: a missing fd_attr field, the r27 manifest, the r27 kernel plan, a
  missing manifest, and the r27, r26, r25, r23/r24 and r21/r22 daemons.
- **Batch:** the template refuses as designed and the synthetic copy passes.
  The superseded candidates `63b9060b…` (r27), `80cd01bb…` (r26), r25 to
  r20 and the first r21 rebuild all refuse. So do the seconds, deferral and
  fd_attr shape cases.
- **Accepted on purpose:** the pre-bl4 shapes without any fd_attr field, in
  the batch and the bootstrap plan (as in zq3-r27). They are not this
  run's plans.
- **Guard argv** equals `bootstrap.py`'s and passes `runtime-guard.py`'s
  own checks. **Pod template** accepted; its malformed variants and the old
  fixture pins refuse.
- **Window (synthetic fills):** zq3-r8's real facts with the r28 hashes
  fill. The r27 and older artifact hashes refuse, and so do facts with both
  modules loaded.
- **N1 gate:** 24 fixed-time checks. The real 15:31Z records give GO at 15:40Z and
  21:25Z and STOP at 21:26Z. **The #69 negatives:** r28's gate on a #69
  record, and zq3-r27's own gate (which expects #69) on the real #70 facts,
  both report `dnf_unchanged: false`. r28's `phase1` exits 3 (r27's exits
  0), as it does for #68 and a synthetic #71, and r28's `gate` says STOP
  for all three.
- **Helpers on zq3-r27's real records:** process observer (renamed with
  `6d8719af…` passes; with its own daemon, or unrenamed, it refuses), fence
  (`fenced: false`, twice), recalls (6; advances 34, self_admissions 11),
  READY and batch fill (refuse the r27 run), admission (8910.9 ms, no
  failure), `p5-recheck` (the old lstart refuses, the new one passes) and
  `p5-estimate` (byte for byte). The lock-probe templates and the `NG` line
  pass their tools' own checks. Guard budget: 22 cases, with T1's latest
  start now 2234 s. The watcher signed
  only the two exact requests with a fake signer, and the real pin refused
  the fake one.
- **Sheet dry run:** 101 lines, `HARNESS-DONE lines=101 L=2` (zq3-r27's 91
  plus four `basewait` and four `retainwait` lines, `seqinit` and the ARM
  check), with the real tools and
  stub hosts. The
  direct failure OBSERVE (the harness's own copy, at a fixed sequence) and
  38 helper cases passed. A READY run without `hfs_fdattr` rows refuses. The
  dry run never wrote the live `vars.env`.
- **Recall scenarios** (`scratch/dry-scenarios.py`, private): the same 101
  lines, T9 to T11 and T8 included, with the stub host keeping a recall
  OPEN for 0, 1 or 2 retained OBSERVEs in every case, 1 baseline and 1
  retained OBSERVE, and 2 of each. Each correlation binds the last retained
  OBSERVE, T9 follows it, and the sequences only rise. With 3 OPEN
  retained OBSERVEs, T1 stops at the timeout with no correlation, no
  release, its payload retained and `RT` empty.
- **Round 2 tests** (`dryrun/review2.py`, with `r2base.py`): 43 tests, all
  passing. After each failed check, every later protected line runs
  alone, in its own bash, and does nothing. That covers timeouts, killed
  and failed calls, wrong arguments, and skipped, old, junk, tampered
  and other attempts' passes, for all four cases. They also test the log,
  `seqinit`, failed OBSERVEs and the Phase 4 list. The four cleanup lines
  run without a pass, and no Phase 11 or 12 line needs a pass or the log.
- **Round 2 red first** (`scratch/red-first-r2.py`, private), on c2b7004's
  exact lines, each in its own bash: 29 cases, and one control (the short
  reading stops its own line). Dispatch ran after four kinds of failure
  in all four cases (16). Both unloads ran with four bad memory passes
  (4). Seven Phase 4 lines ran after `mem-short`, all three host-changing
  key lines included (7). A deleted log let 4 be sent twice, and an
  empty one let 9 be sent (2). **Out of order:** `gate-pass.py` and the
  `p10-seq.py` change were drafted before this ran. It used only the
  saved c2b7004 helpers, `session.sh` and sheet, never the drafts.
- **Round 2 mutation tests** (`scratch/mutate.py`, private): 151 mutants,
  all killed: round 1's 63 whose code still exists (ten had their code
  replaced) and 88 new ones. Each counted batch also ran the unmodified
  files, and both suites had to pass on them. Earlier rounds of the
  same work:
  - on a first version, four new mutants survived: two pass checks, the
    case name and the log's number format. Each got a direct test. Two
    duplicate checks and one duplicate return were removed. One batch
    timed out without a result. All of those results were discarded;
  - on the final code, one batch timed out and was rerun, and three
    round 1 mutants survived: the waits' `|| return 2` after a failed
    `freshobs` (two) and the limit on the number of readings. Each got
    a direct test. The first rerun did not count, because its control
    failed on a mistake in a new test. With that fixed, the control
    passed and all three were killed. The other mutants ran before
    these last tests were added; the tested code did not change.
- **Test processes.** Round 1's killed-shell test could leave its fake
  ssh running: `timeout` gives each command its own process group, and
  the fake ignores TERM. Every bash test now has a limit and a kill
  delay, marks its processes, and fails if one is left. The larger
  checks ran under a bounded runner (`scratch/bounded.py`, private); the
  r27 T1 check ran under `timeout -k`. The runner stops only processes
  it started or marked. At first it did not reap the orphans it
  adopted, which made three artifacts tests fail. With that fixed and
  tested, all 50 pass.
- **Review tests** (`dryrun/review1.py`, updated for round 2): 46 tests,
  all passing. They take
  the Phase 1, 1a, 4, 5 and 10 lines from the sheet itself and cover #71 in
  `phase1`, `gate` and `p1ok`; short, recovering, missing, malformed,
  wrong-page-size, hung and killed memory readings, and free below 1 GiB
  with a passing sum; the OBSERVE limit, hung and killed OBSERVEs, and the
  sequence log; and `retainwait` with 0 to 2 retries, timeouts, abandoned,
  fenced, missing and malformed recalls, 26 kinds of identity or state
  change (each in the first OBSERVE, and in the second before a good
  third), lost replies, a failed call with a valid reply, existing files, a
  stale `RT`, and a full-correlator refusal after the wait.
- **Red first:** 43 of the first 44 review tests fail on the reviewed
  files, many only because a helper did not exist yet.
  `scratch/red-first.py` (private) therefore shows ten old behaviours:
  - with #71, `phase1` exits 0 and `gate` says GO;
  - Phase 1a unloads with #71, and no Phase 1 or 4 line checks memory;
  - an OPEN recall stops T1, and one more OBSERVE alone makes T2 reuse a
    sequence;
  - unknown and missing outcomes pass the baseline check;
  - a hung OBSERVE has no limit, and a killed one's number is reused.
- **Round 1 mutation tests** (replaced by round 2's run above): 73 mutants of the
  helpers, `session.sh`, the sheet lines and the budget. The first run
  stopped at its time limit after 54 of 72; nine had survived, and each
  got a direct test. A full rerun in batches then left one survivor (a
  failed call with a valid reply), which got a test for both waits and
  one more mutant. All 73 are now killed. The other 71 ran before that
  last test change, which only added tests.
- **`basewait` dry run** (`dryrun/basewait.py`): 11 scenarios for each of the
  four sheet lines, all as designed. No recall in flight: ready, with no f3
  call. One or two in flight, then none: ready with `-2` or `-3`. Three in
  flight: timeout, `rc 3`. A failed or empty OBSERVE, a missing recall
  history, an unknown or missing outcome or an existing retry file:
  `rc 2`. An old ABANDONED recall is valid. Every failure leaves `BL`
  empty, even after a stale one. The correlator's recall check refuses the
  in-flight baseline and accepts the fresh one.
- **Block 2b dry run:** zq3-r27's four scenarios, with the same results. It
  also checks that every line but the final `ls | grep` is a simple command.
- **Suites** at `8ecb7d8`: retained9p 461, directlaunch 26, `tools/lab` 249
  (3 skipped), artifacts 50, and `go test -race` for
  `internal/runtimeprep` and the two tool packages (which have no tests).
  `shellcheck` is clean for `build-stage.sh` and the `sh/` shell helpers.
  `session.sh` has only SC2034 and SC2153 (names that the sheet's lines
  use or set) and SC2086 (the intended splitting of `$O` and the host key
  options). Seven SC2034/SC2086 findings were already in zq3-r27's file.
  This fill adds the ones on `RT`, `CASE`, `f3m` and `f3o`.
- **No full Go suite was run:** no Go code changed since `64a9e58`, and the
  candidate's evidence README has that suite, its `-race` timeout and its
  two `provider` harness failures.

**Staged correlator on zq3-r27's real T1.** These runs used scratch copies
of r27's `ctrl-run` and the two OBSERVEs. The plan, state, case log and both
OBSERVEs hash the same before and after in r27's fill. `release` was not
run.
- **With the staged `controller.py`**, the staged `correlate.py` refuses:
  that controller admits only `86bc0cb7…`, and r27's plan names `63b9060b…`.
  That is by design, before any correlation rule.
- **With r27's own `controller.py` (`466fd5dc…`)**, the same staged
  `correlate.py` (`8e685ac8…`) **accepts T1**. The record is exactly the
  expected
  `a6bbffe7330f7810772970676cee4e7f0e59b612df0fe257c2e592081d3085b4`.

So this checks the staged correlator's rule on real evidence, but not the
exact pair that r28 runs. The synthetic dry run covers that pair.

## Findings and open questions

- **Q1 f3 memory (narrow, above the floor at 16:17:37Z).** See the numbers
  above. **Nothing here says what it is now.** zq3-r25 to zq3-r27 had
  488,673, 520,109 and 500,414 pages to spare at Phase 1. By Phase 5, free +
  inactive had fallen by 73,496, 51,191 and 93,602 pages (from their raw
  records). With the 13,852 pages to spare at 16:17Z, the same fall would
  go below the floor, so **Phase 4 may refuse even after Phase 1 passes**.
  How much of that fall happens before Phase 4 is not recorded.
  The native guard (`native-test-guard.py`, host profile) would refuse Phase
  4's first guarded step, after staging but before Rocky stops. The sheet's
  Phase 1 check stops earlier, before Phase 1a, and the Phase 4 reading
  stops right before the guard, before Rocky stops. The reboot left less
  inactive memory than at the r27 fill (1.73 GB there). Lowering the floor or freeing memory is a decision
  for Paul, not a fill or run-time step.
- **Q2 is settled** (review round 1, finding 3): `retainwait`.
- **Q3 T10 after T9.** `correlate.py` allows RESTART only with
  view-controller `Leases` and `Reservations` 0, no recall and a matching
  ledger. T9 blocks m0 on purpose, and zq3-r26's blocked m0 session held
  1 lease and 4 tickets at its failure OBSERVE. Whether hh4 ABANDON and dh4
  clear them has never been seen. If not, T10 and T11 are unrun, as the
  sheet says.
- **Q4 other first runs:** T1's release, the T2-T4 cases (T3's peer-rename
  guard and T4's link(2) and READDIR included), T6, T7, and T8 to T11 after
  a passed matrix have never run. The dry run uses stubs for the guest,
  host and daemon, so it shows that the commands fit together, not how real
  services behave. In-case recall counts above zq3-r27's have not been
  tried.
- **Q5 the daemon `6d8719af…` and kernel `1817bbb3…` have never run on f3
  or Rocky.** Phase 4 step 1a must pass first. No harness runs the guest's
  `hfs_iterate` on a host-built page or models 3q4/5q4's recall.
- **Q6 the guard budget.** The worst cases (6649 s) do not fit the 3600 s
  guard, so a slow run stops early. Whether a normal matrix fits is unknown:
  nothing past T1's probe has ever been timed in a real run.
- **Q7 T5 is deferred**, so the run cannot complete zq3 acceptance.
- **Q8 iormesh VMs.** All were Stopped at the facts. The sheet never starts
  or stops one; if one runs, stop and coordinate.
- **Q9 drift:** any Rocky restart changes the UEFI vars, the PID and the
  boot ID, and means a refill. A workstation ssh update is caught by Phase
  0.
- **Q10 the zq3-r27 sheet** records no fill review result.
