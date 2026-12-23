# Review o55: the power-cut test on `hfs-test0`, before any run

Head `7e82a15`. Tried over the author's fakes and with made-up evidence; no lab host
was contacted. My scripts are `tools/lab/repro_o55_1.py` and
`internal/powercut/review_o55_test.go`; drop them and this file at merge.

## BLOCKING

**P1. The verdict can be PASS although a volume that was cut was never looked at.**
`internal/powercut/judge.go`, `round` (`if job.Left { continue }`). The `left` volume
of a round is opened by the next round's `start` job. The last round has no next one.
Its `left` volume has at least 60 acknowledged writes, loses its power like the
others, and is neither opened nor mentioned. If an acknowledged write is gone there,
the answer is still PASS. This is so in every run, not only in a rare case.

See it: `go test -v -run ReviewLastLeft ./internal/powercut` prints `left of round 12
has 500 acknowledgements and no result. all: PASS; 'left' named anywhere: false`.

Fix: after the last round, verify that volume too (no further cut needed). In the
judge, a `left` volume that no later round of the same run resumes is a hole, so
INCONCLUSIVE.

**P2. A start that is refused after a cut can end as PASS.** `write.go`, `start`, and
`record.go`, `line` (case `N`). The `start` job is the first opener of the `left`
volume. If that start fails, the writer sends `N start ERROR`. The recorder only notes
"point not reached"; the error goes into `acks.log`, not into `acks.json`, and the
judge never sees it. If the next start, after another cut, opens the volume, the case
passes. Section 4 says: "a volume does not open" is a FAIL, "one is enough".

See it: `-run ReviewRefusedStart`: `errors []` after `N start index.db: checksum
mismatch`, then `start: PASS`, `all: PASS`.

Fix: keep the error in `acks.json`. The judge says FAIL, except for half a frame,
which is counted as elsewhere.

**P3. A run that left Rocky down is not named if its folder is gone.**
`power-cut-window.sh`, `owing` (`[ -f "$d/state" ] || continue`). The same fault as W1
in 7b5.

1. The driver dies after Rocky's stop.
2. The evidence folder disappears from the checkout, for example by a branch switch
   after a commit, or by `git stash -u`.
3. A refusal lists no `OWES FINISH`, although `~/.hfs-power-cut-owes` still holds the
   path. `facts` of a new run is let through and does not name the old one.

An empty `state` (power cut) has the same effect, and with this branch's
`fence-window.sh` the run's own `finish` is then refused too: `this run had no window`,
Rocky down. With 7b5's `5a0e8696` that `finish` works; the listing stays silent.

Fix: take 7b5's `debt_of`, and let each noted folder that is gone or cannot be read
count as owing. `fence-window.sh owed` should know power-cut runs as well: today it
skips every run that is not called `fence-...` (by reading).

## The points asked

| Point | Answer |
|---|---|
| Only `hfs-test0` is cut | Yes. The name is fixed in the script. The cut goes by name (`vm poweroff -f hfs-test0`), never by PID, so a reused PID can hit nobody. Before it, PID, start, title and executable must all match; Rocky's PID, a wrong start and a mistyped `apply` are refused |
| Never beside Rocky, never force Rocky | Yes. Each start of the guest, also after a cut, first proves Rocky and all guests down. Rocky gets only `vm stop` |
| f2's sink, iormesh | Not contacted, only the existing look at iormesh |
| Failed resources kept | Yes. No dataset, volume or snapshot is destroyed. Only frame files with nothing but whole frames are removed, and only without a loss |
| Rocky comes back, or somebody is told | Yes after SIGTERM, SIGKILL plus `finish`, a guest that stays away, and a lost answer of the cut. Exception: P3 |
| Acknowledgements on the other machine | Yes, logged there before the writer is answered. **Not synced:** see Q1 |
| A run in which no cut hit anything | Cannot be PASS. The control without fsync must have lost frames, bhyve's PID and start must have changed, and the log must have gone silent because of the cut, in at least 8 rounds. A `kill` rehearsal is called blunt, as it should be |
| `--trim` | Opt-in in the driver, the plan and the judge. Evidence with a trim job always asks for the trim counts |

**A lost acknowledged write that was looked at is always FAIL**, also in a round that
counts for nothing else, and also behind half a frame or zeros, because the copy
without the tail must hold everything acknowledged. One that was *not* looked at is
INCONCLUSIVE and named, except for P1.

**The exception for zeros is right and hides nothing in the lab.** It exists only in
the ext4 test. There it applies only if the copy without the zeros holds every
acknowledged write; a loss keeps its own outcome. In the lab the same end is a FAIL
that names the zeros. But it is a fault of ours that is excused, not one of ext4: a
volume with nothing lost does not start after a power cut. The doc should say that,
with 9c5 as its task, for anybody who puts a volume on ext4.

**Space.** f3's pool is not in danger: about 340 GB were free in the recorded runs, and
`hfs-test0` has its own quota of 40 GiB. The quota is the limit that counts. The
streams may write up to 13 x 128 MiB a round, about 20 GiB in 12 rounds, and `j0`
writes about 12 GiB. The snapshots every 10 minutes keep what was written over. So the
check for 20 GiB can pass and the quota still run full. Then the guest's disk gives
errors: a false FAIL, or a guest that does not stop, and Rocky stays down. See Q2.

**Replication to f2** goes on during the run, and the plan does not say so. It sends
up to those 30 GiB, and both sides keep them for up to 14 days. It also disturbs the
times of `j0` and `bench`. Most important: Rocky is not started while a transfer runs.
`finish` waits 10 minutes, then stops with Rocky down (tried: `STOP: replication
busy`, `Rocky on f3 now: stopped`). That is told, but likely after `j0`.

## NON-BLOCKING

- Q1. Section 3.1 says "writes and syncs its log, and only then answers". The code says
  "The log is not synced: this machine keeps its power"; only `acks.json` is synced, at
  the end. No false PASS follows: if the workstation dies, `acks.json` is missing and the
  round is INCONCLUSIVE. Sync each line, or correct the text.
- Q2. Ask for 35 GiB in `facts`, and read the free space again before each case.
- Q3. Say in sections 2 and 6 what replication does, and that `finish` is repeated when
  the transfer is done. Look at f2's free space by hand before the run.
- Q4. If the answer to the cut is lost, the guest was cut but the recorder is killed
  before it writes `acks.json`: a real cut stays unexamined (INCONCLUSIVE). Read the
  guest's state once more before giving up.
- Q5. Rebase on 7b5 when it has passed. I ran `test_power_cut.py` with the
  `fence-window.sh` of `5a0e8696`: 13 tests, OK. This driver's own argument parser does
  not know `--close-by-hand`.

Open by the author's own word, and right to be open: `ktrace` on bhyve, the name of the
sync call, `iostat`'s columns, and `full` before gc5.

## Checks

| Check | Result |
|---|---|
| `test_power_cut.py` | 13 tests, OK |
| `go test ./internal/powercut`, `go vet` | OK |
| ext4 loop and tmpfs rehearsals (root) | read, not run |

## Verdict

P1 to P3 are small and none can hurt another VM. The cut itself is well guarded.

**BLOCKED**

# Round 2: P1 to P3, new cut points, lost answer, space, the two runs (`02496c28`)

Only the hunks since `7e82a15` that are not from a merge. Over the author's fakes and
made-up evidence; no lab host was contacted. Scripts: `repro_o55_1.py`,
`review_o55_test.go` (rewritten for this head).

**P1, P2 and P3 are closed with my steps.**

- P1: without a result for the last `left` volume the answer is INCONCLUSIVE, `round 12:
  left was cut and nobody opened it`.
- P2: a start that is refused in a cut round is FAIL, also if the next start works. A
  round without a cut is R1.
- P3: folder gone and `state` empty are both named by `owed`, `facts` and every
  refusal; `finish` brings Rocky back once the folder is there, also with an empty `state`.

Q1 to Q5 are closed as well.

## BLOCKING

Both can give a false PASS. Neither can hurt Rocky or another VM.

**R1. A refused start is still dropped if its round never came to the cut.**
`internal/powercut/load.go`, `Load` (`Nothing was cut and nothing verified: ...
continue`). The whole round is left out, with its `missed` and its `errors`. But its
`start` job opened a volume that the round before had cut.

1. Round 13: the start of round 12's volume says `N start index.db: checksum mismatch`.
2. Before the cut is asked for, another job reports an error (`E reuse command 80:
   input/output error`). One bad disk can cause both. No cut; the driver stops.
3. `early_left` opens the volume of round 12, and this time it opens.
4. `judge`: 12 rounds loaded, `start: PASS`, `all: PASS`. The refusal is named nowhere.

See it: `go test -v -run ReviewRefusedStartWithoutCut ./internal/powercut`. Section 4
says that such a refusal counts "in any round".

Fix: do not skip a round that has a `missed` start with an error that is not half a
frame. Name the `errors` of a skipped round in the verdict.

**R2. Two runs of different builds are judged as one.** `load.go`, `JudgeAll`: nothing
compares what ran. Sections 5 and 9 lead straight there: the plain run is possible now,
`--trim` is refused until ub5 is merged, and then `judge` is to get both folders. ub5
changes the ordinary start: it moves the write of `workspaces/REUSE` before serving and
adds directory syncs (`nfsdev/volume.go`). So the points of `start` can come from the
old code, the rest from the new code, and the PASS holds for no build at all.

See it: `-run ReviewTwoRuns`: the `--trim` run alone is INCONCLUSIVE with 0 samples of
`start`; both together are PASS, and no line says which build ran.

Fix: `judge` compares the FreeBSD binary's sum in each folder's `plan.sha256sums`. If
they differ, it is INCONCLUSIVE and says so. Say in section 5 that the plain run is
repeated with the build of the `--trim` run.

## "Judge the `--trim` run together with the plain run": honest?

**Yes with the same build, but it hides something that must be said.**

- Honest: the `start` job is the same in both runs, its volume never has Trim, and a
  loss in either run is a FAIL. The trim cases still need their own 8 samples each. Adding
  rounds until a point is covered is not the same as repeating until it is green.
- Only if *every* run is given to `judge`, also an aborted one. It cannot know of a folder
  that is left out. Let the verdict print the runs and rounds that it read.
- **Hidden: no start that rebuilds is ever cut.** All four `start` points lie on the way of
  the kept store. A volume whose blocks were rewritten after the last checkpoint rebuilds
  instead, and is left out just because of that. The rehearsals show that this is common. So a power cut *during a rebuild* is
  not tested, in either run; `pointer` holds only after the workspace is ready.
- Also not tested: a cut in the start of a volume that was trimmed before.

Neither gap blocks. Write both into section 4 as "not tested", and let `start` print `N of
M starts rebuilt and were not cut in their start`. Better: give a rebuilding start a point
of its own.

## The other points

| Point | Answer |
|---|---|
| Lost answer: is the guest really gone? | Yes. "Gone" needs one complete answer from f3: `Stopped` (or a lock left by a crash), no vmm context and no process that names the guest, for all three guests. No answer counts as not gone. Tried: `vm list` says Stopped while bhyve lives, and f3 silent after a cut that did not happen: both end as "the guest was not cut" |
| Rocky beside a guest | No. The cut never starts Rocky. Only `finish` does, after its own proof that no guest is left |
| A late cut hits the restarted guest | No. PID and start must match |
| New points | `pace`, `pointer` and `undo` stop where they claim to (by reading; ub5 and gc5 are not in this build). `pointer` without ub5 is refused while Rocky runs. `undo` without gc5 is INCONCLUSIVE and says why |
| Space | Right: 35 GiB in `facts`, then 5 or 15 before each case, with the quota. See S1 |
| `fence-owed.sh` | Used unchanged and in `FENCE_TOOLS`; `plan` calls `note_plan`; the own list is gone |
| The Z1 line of 7b5 | Yes. After a merge of `93c22b47` (no conflict) this driver's `finish --apply` brings Rocky back though the lock cannot be written, and says so |

## NON-BLOCKING

- S1. One lost ssh call before a case ends the window with `no room on f3`. Rocky comes
  back, but the reason is wrong and the window is spent. Repeat the look, and say `no answer`.
- S2. `index opened` has only two chances in 12 rounds (5 and 9), the other points three.
  Two rebuilds there make the run INCONCLUSIVE. Plan 16 rounds if the time allows.
- S3, for 7b5 (`93c22b47`). The new test `LockThatCannotBeWritten` never runs in the
  suite: `load_tests` in `test_fence_owed.py` lists its classes and this one is missing.
  The code is right; add the class to the list.

## What I would want before the f3 window

1. R1 and R2 fixed, with red tests.
2. ub5 and gc5 merged first, then **one build** for the plain, the `--trim` and the `--undo`
   run. Otherwise the plain run has to be done twice.
3. The fence window of 7b5 done and closed, `owed` says `none of the N runs`.
4. All four rehearsals again with that build, their results written down, not only the PASS.
5. A first short window: `flush` and two cuts (`--last 2`, then stop). It answers what
   only f3 can: `ktrace`, the name of the sync call, the time of one round, and whether the
   1 MiB streams still write at the cut. Look in the verdict for `full before the cut`.
   Without that, a window of 90 minutes may end INCONCLUSIVE for `tear`.
6. f2's free space looked at by hand, and no large transfer running.
7. The runs that will be judged together written down before the first one starts.

## Checks

| Check | Result |
|---|---|
| `test_power_cut.py`, with `93c22b47` merged | 22 tests, OK |
| `test_fence_owed.py`, same tree | 21 tests, OK; the new one for Z1 is not among them (S3), by name it is OK |
| `go test ./internal/powercut`, `go vet` | OK |
| ext4 loop, tmpfs and undo rehearsals (root) | read, not run |

## Verdict, round 2

P1 to P3 are closed and the cut is safe for Rocky. R1 and R2 are small, but this run
exists for its verdict.

**BLOCKED**

# Round 3, short: `1d5c9250`, `10fc8399`, `2f4e3df5`

Own tests: `review_o55_test.go` (`-run ReviewAttacks`) and `repro_o55_1.py`. No lab host.

**R1, R2 and S1 are closed.** A start refused in a round without a cut is FAIL. Different or
unknown builds are INCONCLUSIVE; a run given twice, also as a copy, is an error. A lost
ssh call is asked again, and `no answer` is no longer called `no room`.

**BLOCKING: none.** No evidence that the driver can leave behind gave a PASS it should not:

| Attack | Verdict |
|---|---|
| Lost write; also without a cut request or `acks.json` | FAIL |
| Refused start, in a cut round or without a cut | FAIL |
| One cut hit nothing | the round does not count; the other 11 may still PASS, which is right |
| All cuts hit nothing; recorder killed | INCONCLUSIVE |
| `cut-05` or `cut-12` emptied | INCONCLUSIVE |
| `cut-01` emptied | **PASS**, only by deleting files (T3) |
| `--short`, 12 good rounds | INCONCLUSIVE, `full` is missing |

- **Judging after a failed round** opens and changes no volume: it reads JSON on the workstation.
  After it `early_left` may open the last left volume, as before; not after a FAIL. See T1.
- **`--short`** cannot pass for a full run, and its run number cannot be used for a second window.
  But `RESULT PASS window` and `state` do not say `short`, and with `--only-cuts` `flush` is dropped silently.

## NON-BLOCKING

- **T1. A refused start is not named if the cut then hits nothing.** `power-cut-window.sh`, `case_cut`:
  `end_recorder` kills the recorder, which handles no signal, so there is no `acks.json`. Steps:
  `repro_o55_1.py Refused`. `acks.log` has `N start index.db: checksum mismatch`, the verdict is
  INCONCLUSIVE without a word about it, and `early_left` opens that volume. Section 4 wants a FAIL.
  Never a PASS, and the snapshot of the round before is kept. Fix: `record` ends on SIGTERM through its
  context (`signal.NotifyContext`) and writes `acks.json`; `end_recorder` already waits for it.
- **T2. Yes, a real fault can hide behind "rebuilt" in the kill rehearsal.** `N start` without an error
  only says that the point was not reached. Steps: in `storage/reopen.go`, `openKept`, before the point
  `RecoverIndexOpened`, `return rec, refuse("index pass: damaged")` if `MarkSequence(rec.Floor) == 0`.
  Every kept store without Trim is then refused as damaged, and `TestKillKeepsEveryAcknowledgement` is
  still ok. (If trimmed stores are refused too, the `trim` job fails it.) No data is lost: the journal
  decides. In a real run a fault in every start gives INCONCLUSIVE; one in a few starts is only counted as
  `rebuilt`, without its reason. Fix: `N start` carries `Reuse().Refused`, the verdict prints it, and
  the rehearsal accepts only the reason of a rewritten block and wants at least one held start.
- **T3.** `judge` can see that `cut-01` is missing: round 2 starts its volume. Make that a hole.

Before the f3 window: fix T1 and T2 (a few lines each), since the window is there to find such starts.

Checks: `test_power_cut.py` 27 tests, OK; `go test` of `internal/powercut` and `go vet` OK.
Root rehearsals (loop, tmpfs) not run.

**PASS**

# Round 4, short: the flush disk (`o55-flush-disk`, `49e78329`)

**PASS.** BLOCKING: none.

By reading the commit, `fence-window.sh`, `vms.sh` and the FreeBSD sources of releng/15.1; tests
over the fakes. No lab host was contacted, so nothing below was seen on f3 by me. vm-bhyve's own
source was not read: what the doc says about it (word handed on, slot 0:4:1) is the author's.

## 1. `disktype`

| Question | Answer |
|---|---|
| `bhyve -s help` | `printf("%s\n")` to **stdout**, one device per line (`pci_emul.c:351`), then `exit(0)` (`bhyverun_machdep.c:187`). The step does not refuse for ever |
| Is the old line quoted? | Yes: `disk1_type="nvme"`, in the facts of the first window |
| What does `sysrc -f` write? | It keeps the quotes that it finds, so `disk1_type="virtio-blk"`; only the last assignment is replaced. Mode and owner are copied to the new file (`sysrc.subr`, `f_sysrc_set`). Blank lines at the top or end would get lost; `changed` sees that and puts the old content back |
| `stat -f '%HT %u'` | Right: `Regular File 0` |
| Another file or guest? | No. Path and guest are fixed, links are refused, both types come from a list of two |
| Half written? | Only if f3 itself dies in that moment. `sysrc` writes a file in `/tmp` and moves it; on another dataset `mv` copies, so the config is missing or short for an instant. The old copy is then in `/var/tmp/hfs-power-cut-conf.*` |
| While a guest starts? | Checked before and after, not locked. A start in the second between is reported (`REFUSED`, exit 2), not prevented. Enough for one step by hand with no run open |

## 2. The guest afterwards

- **Boot:** `fstab` names `/dev/gpt/hfs-root0` on the system disk, which stays as it is.
- **Pool:** it is imported from the cache file, else by `zpool import -d /dev/gpt` in the guest's
  own rc script. Both use the label, none the name `nda1`. No hand is needed.
- **Flushes:** bhyve always offers `VTBLK_F_FLUSH`; `virtio_blk.c:768` then sets
  `DISKFLAG_CANFLUSHCACHE`. `kern.geom.disk.vtbd0.flags` and the word `CANFLUSHCACHE` are right
  (`geom_disk.c:1093`). The line only informs; what decides is the count of `flush`.
- **The changed file:** `vms.sh start-guest0` reads only the memory, `fence-host.sh` type and owner
  of the file. Only an old enrolment refuses (`config changed`). The doc says so.

## 3. The judge

No rule got weaker, and I found no way to a PASS with something missing.

| Case | Verdict |
|---|---|
| Rounds, `flush` or `full` left out | INCONCLUSIVE: samples, evidence or attempts are missing. `j0` and `bench` never had a verdict |
| All rounds left out | the case `left` fails, STOP |
| Trace ends before the appends | `late` is measured from before the trace began, so it errs to the safe side: INCONCLUSIVE |
| Trace fails | STOP |
| An append hangs (124, from the guest or from the local limit) | 0 appends done: INCONCLUSIVE |
| `round`, `verify`, `left` or `full` end with 124 | STOP; the missing result is a hole |
| A child that goes on writing | No: `timeout` on 15.1 signals all descendants and waits for them, `-k` kills after 10 s. The local limit is 20 s longer. Only a process stuck in the kernel stays, and it delays the end |
| Script on stdin through `timeout` | works: it makes no process group and leaves stdin alone |

`RESULT PASS window; left out for want of time: ...` has exit code 0. That is the driver's result,
not the verdict, and the line says what is missing.

## 4. Rocky's downtime

From its stop to its start, by the limits in the code. The longest case is a round that begins
just before 90 minutes, then `left`, then `finish`. `full` is shorter (two steps of 30 min).

| | Time |
|---|---|
| As the doc expects it, `--short --last 2` | 15 to 45 min, plus a few minutes |
| f3 answers, every limit of the guest and of `finish` is used up | **about 3 h** (before this commit about 2 h 40 min) |
| Every repeated question to f3 also uses up its time | about 5 h |

**The short window has the same upper bound** as the full one, if its second round begins just
before 90 minutes. If `finish` cannot prove the guest down, or replication stays busy, Rocky stays
down and the driver says so, as before.

`finish` is reached from every new path: left out, 124, late, a refused argument. On Ctrl-C too, but
**not at once**: the shell waits for the running remote step (tried with a small script, INT and
TERM). That is now up to 31 minutes in `full`, else up to 16.

## 5. The fakes

`bhyve`, `stat`, `gpart` (`   label: hfs-data0`) and the flags (`3c<CANDELETE,CANFLUSHCACHE,...>`)
answer like the real tools. `sysrc` differs in one point: the fake edits in place, the real one
replaces the file. `changed` reads by path, so its result is the same.

## NON-BLOCKING

- U1. Write the 3 h into section 2 of the doc. "90 min" there is the last new case, not the downtime.
- U2. Say in section 6 that Ctrl-C acts only when the running step has ended, and not to press on
  with SIGKILL: that is the one way to miss `finish`.
- U3. If the connection breaks during `disktype ... apply`, the script can die after the change and
  before its check. The next call then says `already: nothing to do` and checks nothing. Say in 5.1:
  look for `/var/tmp/hfs-power-cut-conf.*` and compare its `old` with the config.
- U4. The control may have 20 syncs, now in 60 s instead of 20 s. Anything that keeps the pool busy
  makes `flush` INCONCLUSIVE sooner. Never a PASS.

## Checks

| Check | Result |
|---|---|
| `go test ./internal/powercut` | OK |
| `test_power_cut.py` | 42 tests, OK, 1 skipped; 13.5 min here, more than the 5 min of the quick set |
| Full suite, root rehearsals | not run, as asked |

**PASS**
