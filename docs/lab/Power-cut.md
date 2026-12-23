# Power-cut test of the storage core on ZFS (o55)

> **Summary (not normative; the text below decides).** What: the plan of S7 of
> the [storage core](../design/Storage-core.md): `hfs-test0` loses its power
> while it writes, checkpoints, rotates, trims and starts, and every
> acknowledged write must be there afterwards. When: for the review of this
> fill, then for the run. Sections: 1 what it can and cannot show; 2 rules and
> defaults; 3 cases; 4 PASS, FAIL and INCONCLUSIVE, fixed before any run; 5 the
> run; 6 if something stops; 7 evidence; 8 rehearsal without the lab; 9 open.

Status: **on 2026-12-23 the cut rounds passed, the plain run as a whole is INCONCLUSIVE**: 26 of
26 power cuts, no acknowledged write lost ([below](#second-and-third-window-r3-and-r4)), but
the case `full` never failed inside a frame, although `judge` counted it. The first window
that day was a FAIL of bhyve's NVMe disk ([r2](#first-window-power-cut-20261223-r2)), cured by
another disk type (5.1). Next: correct `full`, then the plain run again with that build, then
`--trim` and `--undo`.
The Reuse and Trim switches stay off, whatever a run says, until its evidence
has been reviewed.

## 1. What it can and cannot show

| Question | Answered by |
|---|---|
| Does an acknowledged write survive the loss of the guest's memory? | cut rounds |
| Is the order of bbolt file, payload and journal on ZFS good enough to start again? | cut rounds, held at each point |
| How often does a cut inside one `write()` leave half a frame? (task 9c5) | tear streams, a count without a verdict |
| Does bhyve turn a guest's flush into a sync of the image? | `flush`, by counting system calls on f3 |
| Does a volume open again after its journal ran out of space inside a frame? (gc5, N4) | `full` |
| How long does the sync of all segments at start (J0) take? | `j0` |
| What does the record size cost? (D9) | `bench` |

**A cut here is a hard power-off of the VM, not of f3.** What bhyve has written
is in f3's memory and survives. So a cut round cannot tell a flush that bhyve
honours from one it ignores; that is why `flush` counts instead. It can only pass
if bhyve announces a write cache for the guest's data disk, which its `nvme` does not:
`facts` is BAD then (5.1). Nothing here shows what f3's own SSD does when f3 loses power.

Not covered, and still open for `o55` or a later run: the time of the index
check on a volume of canary size with a mounted client (D11, 8.6c), the page
cost per key and freeing under snapshots (5.3).

## 2. Rules and defaults

- Only `hfs-test0` is ever powered off hard, by `power-cut-host.sh cut`, and
  only if the process is its exact bhyve: PID, start time, title, executable.
  The name of the VM is fixed in the script and is no argument.
- Never beside Rocky. Rocky is stopped with `vm stop` only and never forced;
  every way out ends in `finish`, which starts it again.
- In the guest everything lives in the run's own dataset `hfsdata0/pc-RUN`,
  which must be new. `hfsdata0/data`, `journal` and `control` are not touched.
  One thing is ever destroyed: the dataset of an older, finished run that
  `window --clean` names ([Afterwards](#afterwards)). No pattern, no `-R`, no `-f`.
- f2's received sink is never contacted; iormesh is only looked at.
- Nothing is installed on f3: its script runs from standard input. No key is
  made or copied. The one file it can change is `hfs-test0.conf`, one line of it, by
  hand and never in a window (5.1).
- The lock, `finish`, exit codes, Rocky's stop and start, and the question
  which run owes a finish are those of [`fence-window.sh`](Fence-exercise-sheet.md),
  sourced unchanged (the lock and the debts: `fence-owed.sh`). The lock file is
  shared, so the two drivers exclude each other.
- **Replication from f3 to f2 goes on during the run.** It sends what the test
  writes, up to about 30 GiB, and both sides keep it for up to 14 days. **Look at
  f2's free space by hand before the run**; no script here asks f2. The transfers
  also disturb the times of `j0` and `bench`. Section 6 says what a transfer at
  the end does.

Defaults chosen, for the reviewer:

| Choice | Value | Why |
|---|---|---|
| Rounds in one window | 12 | each of the 4 checkpoint and start points comes up 2 to 3 times (`index opened` only in rounds 5 and 9), each frame size 48 times. 16 rounds would give it a third chance, but not surely fit the quota and the 90 min: a second run does that |
| Last new case | 90 min after Rocky's stop; `j0` and `bench` 60 min | bounds Rocky's downtime; a second run can add rounds. What is left out does not fail the window: `left` still runs, and the last line names it |
| Waits of one round | 15 min until the jobs are ready, then 3 min for the held ones, 2 min for the cut | the recorder ends by itself |
| One step in the guest | 15 min; 30 min in `full` | the guest ends it itself. A measurement that takes longer is left out, any other step is a STOP |
| One trace of `flush` | 60 s | no append begins after 45 s |
| Dataset quota | 11 GiB of the 16 GiB disk | the pool never runs full. A stream ends at 128 MiB, so that 12 rounds fit; a round that meets the quota has an error in its log and does not count |
| Free space on f3 | in `facts` twice what the cases write, and 5 GiB (below); before each case 5 GiB, before `j0` 15 GiB | the images grow, and the snapshots every 10 minutes keep what was written over. The guest's own quota of 40 GiB counts too |
| Volumes | record size 16K for payload and index, default for the journal | the design's D9 |
| Segments and interval | 64 KiB and 16 KiB | a few hundred commands rotate and commit many times |
| Order | `flush`, cuts, `left`, `j0`, `bench`, `full` | the gate first; a FAIL of `full` would end the window before the measurements |
| A question to f3 without an answer | asked again for 5 min | one lost ssh call is no answer, and no reason to end a window |
| Trim | only with `--trim` | opt-in, as asked; it brings the pace and pointer jobs along, and a build without ub5 is refused before Rocky stops |
| Undo | only with `--undo` | opt-in; needs gc5, which is on main. An older build cannot be told beforehand: the case is then INCONCLUSIVE and says why |
| First FAIL | no further case, go to `finish` | nothing writes over the evidence |

**The room on f3**, from the bytes free before each case in r4 (`room_wanted` in the driver):

| Part | Counted as |
|---|---|
| a plain round | 0.25 GiB (measured 0.23) |
| `j0`, `bench` and `full` | 5.5 GiB: 4.2 measured for the first two; `full` ends after the last reading, so its 5 volumes of about 200 MB are added |
| a round with `--trim` | four plain ones: **assumed, not measured** |
| what `--undo` adds to a round | one plain one: assumed, it fills one journal of 48 MiB |

| Run | Wants |
|---|---|
| `--short --last 2` | 6 GiB |
| 12 rounds with every case; 24 rounds | 22 GiB; 28 GiB |
| `--trim --short`, 12 rounds; 15; 24 | 29 GiB; 35 GiB; 53 GiB |
| `--undo --short`, 12 rounds | 17 GiB |

The quota is 40 GiB and about 37 GiB were free before r4. So **24 rounds with `--trim` do not
pass `facts`**, nor do 12 with every other case (40 GiB): take `--short` and at most 15 rounds,
or two runs, until a trim round has been measured.

**The guest's own system disk has UFS and is cut too.** The driver syncs after
the setup and writes nothing there later, but the guest might not boot after a
cut. That is a STOP; its disks stay as they are, and f3 has the snapshots of
[the replication](../Lab-replication.md).

**The limits at 250 kB/s of synced writes.** An old note gives about that for `virtio-blk`
on this host, without the size of a write. So each limit was checked twice: 250 kB/s for
all synced bytes, and 60 syncs per second. Bytes and syncs are counted with `strace` on
Linux; ZFS writes more. The disk itself has not been measured yet.

| What | Asks for | Takes | Before | Now |
|---|---|---|---|---|
| `flush`, one part | 0.8 MB, 200 syncs, 4 s of pauses | 7 to 11 s | 15 s, then the window ended | 45 s; fewer appends or a late answer is INCONCLUSIVE |
| Until a round is ready | 130 MB, 4,000 syncs | 9 to 12 min | 4 min, then a STOP | 15 min; ready volumes leave three quarters of their time to the others and cannot run out of commands |
| Held jobs reach their points | a few 100 KB each | up to 40 s | 1 min, then the sample is lost | 3 min |
| `verify` of a round | 97 MB, 2,800 syncs | 1 to 7 min | 15 min | 15 min |
| A round in all | | 5 to 20 min | | 90 min hold 4 to 12 rounds: give a slow disk `--last 4` |
| `--short --last 2` | | 15 to 45 min (measured: 4) | | below 90 min; with every limit used up Rocky is down for 3 h, as in the full window |
| `full`, one fill | about 200 MB | up to 14 min | 15 min | 30 min; no new attempt after 90 min |
| `bench`, one of 12 | up to 146 MB or 23,000 syncs | 2 to 10 min | 15 min each, 3 h in all | none after 60 min |
| `j0` | 6 times 1 GiB | hours | 15 min, then a STOP | 15 min, then left out |

## 3. Cases

### 3.1 A cut round

One round runs these jobs at once, each with its own files:

| Job | Case | What it does until the cut |
|---|---|---|
| `plain`, `reuse` | write | writes on, without and with Reuse |
| `commit` | checkpoint | stops at `flushed`, `pages`, `meta` or `reread` of a commit, by round |
| `rotate` | rotation | stops before the rename, before or after the creation of a segment, by round |
| `left` | start | writes on; this round does not open it after its cut |
| `start` | start | starts the `left` volume of the round before and stops at `index opened`, `redo write`, `redo committed` or `serving`, by round |
| `trim` | trim | with `--trim`: stops at one of five points of the trim |
| `pace` | pace | with `--trim`: stops in a pace step (ub5): in the closing of the segment (before its rename, after the next one's creation), at the step's cut, or in the trim after it, by round. The segments are 8 MiB, so nothing but a step closes one |
| `pointer` | pointer | with `--trim`: writes 450 commands without Trim, stops cleanly, starts with Trim, and stops when the workspace is ready but `workspaces/REUSE` does not name it yet (dc5). Every second round has a kept index. Unlinked files stay as orphans, so that this start has something to commit |
| `undo` | undo | with `--undo`: its journal dataset (96 MiB quota, 16K records) runs full with the script of `full`; stops before the undo of a write that failed **inside a frame**, after its truncate or after its sync, by round (gc5). After a failure between two frames it makes room and goes on, as `full` does. After the restart the quota is raised before the volume is opened |
| `tear4k`, `tear66k`, `tear1m` | tear | four streams each: append a frame, fsync, acknowledge |
| `control` | control | the same without fsync: a real cut must hurt it |

1. The guest makes the volumes and syncs.
2. The writer sends every acknowledgement over ssh to the recorder on the
   workstation. The recorder writes and syncs its log, and only then answers;
   one sync may cover several lines that have arrived. **A write counts as
   acknowledged once it is in that log.** A volume may be at most 8 operations
   ahead of it.
3. When every job has its least number of acknowledgements, the points are
   armed. When the held jobs stand there, the streams start to write, and 0.2 s
   later the recorder asks for the cut.
4. f3 powers the guest off. The guest starts again.
5. A snapshot of the volumes is taken before anything opens them. Then each
   volume is started and compared, by an independent model, with the state after
   *k* operations, for a *k* from the acknowledged number to 8 more. It then
   takes 20 further commands, stops, and starts again.
6. The evidence so far is judged. A loss ends the window.

Each job has a seed made of the run, the round and the job, so that no run repeats the
scripts of another.

**No point lies between bbolt's data pages and its meta page**, for bbolt offers no way to
stop there; a cut hits that state only by chance.

**The last round's `left` volume** has no next round. The case `left` opens and
compares it after the last cut, without a further cut. If the window ends early
and the guest still runs, that is done as well, except after a loss.

If half a frame refuses the start, a copy is cut at the last whole frame and
checked the same way: nothing acknowledged may be missing. Such a start is
counted for 9c5 and is no FAIL here.

The pointer's own write (temporary file, fsync, rename) has no point inside, and
a power-off from f3 cannot hit it on purpose. The point before it is the one that
leaves the volume without a name for its new workspace.

### 3.2 The other cases

- **`flush`:** 200 appends with fsync and 200 without, each traced for 60 s with
  `ktrace` on hfs-test0's bhyve. Counted are `fsync` and `fdatasync` on the
  descriptor of `disk1.img`. If there is none, `flush.json` and the verdict name the calls
  that the trace saw instead. The trace is always switched off again.
- **`full`** (gc5, N4): five volumes, each with a journal dataset of 96 MiB
  quota, one with record size 128K and four with 16K. Payload and index have
  another dataset, so that the journal is what runs full. The volume is filled
  until a write fails, stopped, the quota is raised to 256 MiB, and it is
  started and compared as in 3.1. **It needs a build with gc5** (on main):
  without it a half frame refuses the start and the case is a FAIL, which names
  gc5.
  - **Which write can fail inside a frame** (measured on ZFS, FreeBSD 15.1, 128K records):
    only one whose offset and length are multiples of the record size, with more than one
    record; any other is there whole or not at all. So the script writes frames of exactly
    64 KiB, four records of 16K, and before each a short pad that brings it to a record
    border (`pad.go`). Measured on FreeBSD with 16K records: a frame of 32 KiB was
    left half (1 of 1), 49,153 and 66,000 bytes never (0 of 8), 64 KiB not yet (0 of 4).
    **With 128K records it cannot happen:** the service takes 64 KiB at once, so no frame
    of a client's write is longer than 66 KB.
  - **Tries:** a quota does it rarely even then. Filler files (66 MiB, another size in each
    attempt) take most of the room, and 8 spare ones of 2 MiB lie beside them. After a
    failure that was not inside a frame one spare goes, and the same volume goes on: at most
    9 tries in an attempt.
  - **What is recorded:** the size of the file and the end of its last whole frame as the
    undo begins (`before-undo`; the cut may be repeated in the background and take the half
    frame away later), the text of the write's and of the undo's error, the stages the undo
    reached, and the end of the journal after the stop and after the restart. The tool waits
    up to 20 s for the cut before it stops the volume.
- **`j0`:** the sync of a whole journal of 1 GiB in 64 and in 1024 segments:
  all clean, the last 4 KiB dirty (after a kill), everything dirty (the bound
  that the disk sets), and one read of the same files to compare with.
- **`bench`:** record sizes 4K, 16K and 128K, twice each and in the opposite
  order: 400 random rewrites of 64 KiB, and 4000 small creates, writes, renames
  and unlinks. Reported are latency (p50, p99, max) and the KiB that `iostat`
  counts for the guest's disks between two pool syncs.

`j0` and `bench` have no verdict. They are numbers for the design.

## 4. PASS, FAIL and INCONCLUSIVE

The rules are code (`internal/powercut/judge.go`, `flush.go`, `full.go`) with
tests against made-up evidence. They are not changed after a run has begun.

**A round counts** only if the log exists and holds no error, all jobs were
ready, the writer fell silent because of the cut, bhyve's PID and start changed,
and **the control lost a frame**. Otherwise the round proves nothing, except that
a loss in it is still a FAIL.

| Case | Samples for a PASS | At least |
|---|---|---|
| write | 16 | |
| checkpoint | 8 | 1 at each of 4 points |
| rotation | 6 | 1 at each of 3 points |
| start | 6 | 1 at each of 4 points |
| tear | 96 streams | 24 of each frame size |
| trim (`--trim`) | 8 | 1 at each of 5 points |
| pace (`--trim`) | 8 | 1 at each of 4 points |
| pointer (`--trim`) | 8 | |
| undo (`--undo`) | 6 | 1 at each of 3 points |

One job of an opt-in group in the evidence asks for the counts of its whole
group.

**Every volume and every stream that was cut is opened and judged, or the run is
INCONCLUSIVE at best and names it.** For a `left` volume that means the `start`
job of a later round of the same run, or the case `left`
(`TestEveryCutVolumeIsJudged`).

- **FAIL:** a volume does not open, or its state is not one of the allowed ones,
  or a synced stream has fewer whole frames than were acknowledged. One is
  enough, in any round. **A `start` or `pointer` job that is refused under the
  recorder counts as well**, also if a later start opens the volume, and also if
  its own round never came to its cut or the cut hit nothing.
- **A round that ended before its cut** is no sample and is named with its error.
  If a start was under way then, nobody knows how it went: INCONCLUSIVE.
- **A start that rebuilds has to say why**, under the recorder and after the cut.
  One reason can be harmless: `redo source sequence N: … payload block checksum
  mismatch: block B`, a block that was written again after the last checkpoint. Damage
  gives the same words, so **the block itself decides**. The tool compares it with all that
  the script ever put there (`block.go`), and the verdict names the commands:
  - harmless, if the rebuilt state is right: a version since the checkpoint, a mix of two
    such at a sector border, or the block as it stood **at the checkpoint**, for its sum is
    synced with each command and the block is not. The last one needs a later command in the
    journal that rewrites the block. The verdict of each case counts the three kinds;
  - FAIL: bytes the script never put there, a version from before the checkpointed one, and
    the checkpointed one if nothing rewrote it or a later version had been synced;
  - INCONCLUSIVE: a mix with the checkpointed version, or not decidable.

  These volumes sync a block that is written again in one place only: each index commit
  syncs the files of its interval before the index names it (C1, `beforeCommit` in
  `internal/storage/committer.go`). The writer says in which command such a commit had cut
  (`synced.go`): surely at `flushed` or `pages`, otherwise with its next command, so a cut
  in between leaves that sync unknown.

  (A start with no frame to redo passes `redo write` without a rebuild; that is
  harmless too.) Every other reason, or none, is a `FINDING`: nothing is lost, but
  the case and the whole are INCONCLUSIVE, and the last verdict names it.
- **What is missing is never good.** The tool writes every field, also an empty one. A file
  that lacks a field or cannot be read is an error of `judge`; a file, a count or a
  measurement that is missing is INCONCLUSIVE and named (`TestNothingMissingPasses` takes
  away each field and file in turn). Only r2, r3 and r4 may lack the newer fields: their
  rebuilds stay "assumed". `j0` and `bench` have no verdict, so `judge` does not read them.
- **A round that is not in the evidence:** if a round starts a volume whose own round
  is missing or has an empty folder, or a round has no `acks.json`: INCONCLUSIVE.
- **Runs of different builds** are INCONCLUSIVE together: `judge` compares the sum
  of the FreeBSD binary in each `plan.sha256sums`. A folder without that sum is
  INCONCLUSIVE too, and a run given twice is an error.
- **Half a frame** at the journal's end is no FAIL, wherever a start meets it: it
  is counted for 9c5 (3.1).
- **INCONCLUSIVE:** no FAIL, but fewer than 8 rounds count, or samples are
  missing, or a result is missing after a cut, or fewer than a quarter of the
  kept stores were really reused. (A start rebuilds if a block was rewritten
  after the last checkpoint. That is allowed, but it does not test Reuse, and a
  `start` job that rebuilds never stands at its point. If a point is missing for
  that, a second run adds rounds.)
- **PASS:** everything else.
- `flush`: PASS with at least 200 syncs for 200 appends and at most 20 in the
  control; FAIL below 20 syncs; INCONCLUSIVE between, or with a noisy control, or if
  the guest did not end its appends within the trace.
- `full`: PASS with at least 4 attempts that ran full and opened with every
  acknowledged command; FAIL if one does not open or lost something.
- `full inside a frame`: PASS with one write that failed inside a frame, which only two
  measured numbers prove: the file was longer than the end of its last whole frame. FAIL if
  the journal ends in half a frame after the stop or after the restart, whatever stage the
  undo reached or error it returned. A number nobody measured, or no such write:
  INCONCLUSIVE.
- `undo`: a round is a sample only if its write failed inside a frame, proved the same way;
  otherwise the verdict says where it failed. FAIL if half a frame is there after the
  restart, or refuses it after the undo had been synced.

**Not tested, whatever the verdict says:**

- **A power cut during a rebuild.** A start that rebuilds passes none of the four
  points, so no round cuts it in its start. The verdict on `start` says how many
  that were: `N of M starts rebuilt and were not cut in their start`.
- **Damage to a block that the redo does not read**, for no start names it. If the redo
  writes over it, nothing is lost.
- **A cut in the start of a volume that was trimmed before.** The `left` volume of
  a round has no Trim, also with `--trim`; the `trim` volume is opened after its
  cut, but not cut again.

The verdict `runs` names each run that was read, its rounds and its build.
**`judge` cannot know of a folder that it was not given.** So every run that began
goes into the call, also one that ended early.

The driver's own result is another thing: `RESULT PASS window` says that every
case ran and Rocky is back. What the evidence says is in `verdict.txt`. After
`--short` or `--only-cuts` the line goes on with that option and what it left out, and
after a window that ran out of time with `left out for want of time: …`.

## 5. The run

Build at the reviewed commit, outside the repository:

```sh
go build -o /tmp/hfs-powercut ./cmd/hfs-powercut
GOOS=freebsd GOARCH=amd64 CGO_ENABLED=0 go build -o /tmp/hfs-powercut.freebsd ./cmd/hfs-powercut
RUN=power-cut-YYYYMMDD-r1
W=tools/lab/power-cut-window.sh
$W plan   --run "$RUN" --bin /tmp/hfs-powercut --guest-bin /tmp/hfs-powercut.freebsd
OPTS="--short --last 12 --clean power-cut-YYYYMMDD-rN"  # what this run is; the same in all three
$W facts  --run "$RUN" $OPTS          # read-only
$W window --run "$RUN" $OPTS          # RESULT DRY RUN, exit 3: nothing was done
$W window --run "$RUN" $OPTS --apply  # Rocky stops, the cases run, Rocky starts
$W judge  docs/lab/results/YYYYMMDD-power-cut-r1
```

**One build for all runs.** The plain run, the `--trim` run and the `--undo` run use
the same two files (each run keeps them in `~/hfs-RUN`). If the build has to change
in between, the plain run is repeated with the new one.

- **`facts` gets the options of the window**, for it asks f3 for the room of exactly these
  cases (section 2). A window that wants more than `facts` asked for is refused.
- **A `NOTE` of `facts` about the guest's pool:** `setup` wants 11 GiB there and refuses
  only after Rocky's stop. The guest is off, so `facts` reads the newest evidence that has
  the number (`guest-free.txt`), adds what the runs of `--clean` used, and says if that is
  too little, or that no run has recorded it yet. Name more runs with `--clean` then.
- `facts` must be free of `BAD`. It is BAD if the data disk has a type for which bhyve
  announces no write cache (5.1). `guest-setup.txt` says what the guest's kernel makes of
  it: `takes flushes` or `takes NO flushes`. **Read `facts/power-cut.txt`:** the options of
  the guest's disk (`disk1_opts`) and the `sync` property of the image's
  dataset decide what a flush is worth. `sync=disabled` or `nocache`-like
  options must be named in the result.
- `--only-cuts` leaves out all but the cut rounds and `left`, `--short` keeps
  `flush` as well (the two together are refused), `--first N` and `--last N` choose the rounds. A new run needs a
  new run number; `judge` takes several evidence folders and judges their rounds
  together. The first round of a run has no `start` job.
- `--trim` adds the trim, pace and pointer jobs, `--undo` the undo job. Each is
  a run of its own, after a PASS without them. Give `judge` the same options, and
  all evidence folders: the longer rounds of `--trim` rebuild more often, so that
  a point of `start` may be missing there (2 of 4 rehearsals).
- Exit codes: 0 passed, 1 STOP, 2 refused, 3 dry run. `judge`: 0 PASS, 1 FAIL,
  4 INCONCLUSIVE, 2 error.

<a id="afterwards"></a>**Afterwards.** The guest keeps `hfsdata0/pc-RUN` with all volumes and their
snapshots. After the review a later window removes it: `--clean RUN`, once for each run.
`plan`, `facts` and the dry run take it too and change nothing.

- **Refused before Rocky stops:** a name that is not exactly `power-cut-YYYYMMDD-rN`, this
  run, one that is not older, one named twice, and one whose evidence folder is not beside
  this run's or whose state does not say `finish passed` (closed by hand is not enough).
  Whether the review is done no script can know: name only runs that were reviewed.
- **Once the guest runs, before `setup`:** `zfs list -r -t all` of every named dataset goes
  into `clean/RUN.before`. Each must hold nothing but names below its own, and no clone
  elsewhere may depend on it. Then `zfs destroy -r` of each, and the list of what is left
  in `clean/RUN.after`. It waits up to 10 minutes until ZFS has really freed the blocks.
- **Any doubt is a STOP** before the first dataset is destroyed; a destroy that fails is one
  too. No case runs then, and `finish` starts Rocky.
- The mount point `/pc-RUN` on the guest's own disk goes as well if it is an empty folder.
  If not, it stays, with a `NOTE`.
- What is gone already is named and is no error, so an interrupted cleaning can be repeated.
- After the cleaning and at the end of each run the free bytes of the pool, and what each
  run's dataset uses, go into `guest-free.txt`.

### 5.1 The guest's data disk: `virtio-blk`

One step, once, before `facts`; `hfs-test0` is stopped, Rocky may run, and `$W owed` names no
run. The first call is the dry run:

```sh
ssh f3 'doas -n /bin/sh -s -- disktype nvme virtio-blk'       < tools/lab/power-cut-host.sh
ssh f3 'doas -n /bin/sh -s -- disktype nvme virtio-blk apply' < tools/lab/power-cut-host.sh
ssh f3 'doas -n /bin/sh -s -- disktype virtio-blk nvme apply' < tools/lab/power-cut-host.sh  # the way back
```

It changes `disk1_type` in `hfs-test0.conf` with `sysrc`, only from the old value it was
told. If any other byte, the owner or the mode differs afterwards, it puts the old content
back and is BAD. The system disk stays `nvme`. No other file can be named. If the connection
breaks during `apply`, compare the file with the copy in `/var/tmp/hfs-power-cut-conf.*` on
f3 by hand: a second call sees only that the type is right.

**Why `virtio-blk` and not `ahci-hd`** (sources of releng/15.1). Both announce the cache and
end in `blockif_flush`, which is `fsync` (`pci_virtio_block.c:91,406`, `pci_ahci.c:754,1135`).

- A flush over AHCI has a time limit of 30 s in the guest (`ata_da.c:885`), which a
  slow one could hit. `virtio_blk.c` has none.
- `virtio-blk` takes 128 requests at once, AHCI 32, with fewer layers between.

What the change means for the guest:

| Point | With `virtio-blk` |
|---|---|
| vm-bhyve 1.7.5 | hands the word to bhyve as it is (`vm-run`, `vm::bhyve_device_disks`); the step asks `bhyve -s help` for it |
| Slot and order | still 0:4:1, behind the system disk at 0:4:0; `bhyveload` only reads disk0 |
| Names | `nda1` becomes `vtbd0`, `nda0` stays. `fstab` and the pool use `/dev/gpt/` labels, and `iostat` adds up all disks |
| Sectors | 512 bytes as before. The physical size of 128 KiB comes from the image's ZFS block; ZFS leaves an existing pool as it is |
| Largest transfer | about 500 KiB instead of 2 MiB: a 1 MiB write reaches bhyve in at least three parts, so a cut can fall between them. That suits `tear` |
| Trim | offered as before, at most 16 MiB in one request |
| Speed | each sync now costs a sync on f3 (section 2). Numbers of `j0` and `bench` from an `nvme` disk cannot be compared |

**Other tools.** `vms.sh start-guest0`, `fence-host.sh` and `guest-vm-*` read memory, UUID and
the image files, not the type. Three hold the SHA-256 of the whole file and refuse after the
step until it is taken again: an enrolment of `vms.sh` or of the fence helper (`config changed`;
each fence case makes a new one) and a plan of `prepared-lab-preflight.py` (`VM config
changed`). `prepare-freebsd-vms.sh` still writes `nvme`; it is not run again.

## 6. If something stops

- **Is Rocky down?** `$W owed` and every refusal of this driver print
  `OWES FINISH RUN` for each run, of this driver or the fence driver, whose window
  began and whose `finish` has not passed, with the command where the folder is
  there. No other run starts before that. What each line means and what to do is
  the table in 5.1 of the [fence run-sheet](Fence-exercise-sheet.md); it holds for
  this driver too, with `power-cut` in the names.
- **The evidence folder is gone or its `state` is empty:** the run still owes; the
  lock file `~/.hfs-fence.lock` names it. Bring the folder back (branch switch,
  `git stash pop`), then `finish`.
- **A debt that `finish` cannot end**, with Rocky up and healthy:
  `$W finish --run RUN --close-by-hand 'REASON' --apply`. The reason becomes
  public.
- **Replication is busy at the end.** Rocky is never started beside a transfer.
  `finish` waits about 10 minutes for it and then stops: `STOP: replication
  busy`, **with Rocky down**. That is likely after `j0`,
  which writes about 12 GiB. Look at `zrepl status` on f3; when the transfer is
  done, repeat `finish --apply`.
- **`admission: available N < 13 GiB` after much writing.** ZFS keeps freed buffers in the
  kernel's allocator (`vmstat -z`: `FREE` of `abd_chunk`, 1.8 GB after r4), and the rule
  does not count them. The rule is not lowered. Waiting does not help within an hour: the
  kernel gives them back by itself only after 15 idle minutes and then ever less (0.4 GB in
  the first 4 minutes, 6 MB every 20 s after that). `doas sysctl debug.uma_reclaim=1` on f3,
  once, with every VM stopped, releases only what is unused and keeps no setting
  (`debug_uma_reclaim` in `sys/vm/vm_kern.c`, 15.1; 1 is `UMA_RECLAIM_DRAIN`). After r4 it
  freed 2.0 GB at once. Then repeat `finish`.
- An interrupted driver (Ctrl-C, TERM, HUP) goes to `finish` by itself, but only
  when the running step has ended: up to 31 min in `full`, else up to 16. After a
  crash of the workstation nothing does: see above.
- If the guest does not stop gracefully in `finish`, Rocky stays down, as in the
  [fence run-sheet](Fence-exercise-sheet.md) section 5. It is not cut then: a
  cut belongs to a round only.
- A round that never came to its cut is a STOP; nothing was cut. Its recorder still
  writes `acks.json`, and a refused start in it is a FAIL.
- If the answer to the cut is lost, the guest decides: if it is gone within 60 s
  the round goes on as a cut, else it is a STOP.
- The window also ends, with the evidence kept, if the guest does not boot, a
  dataset is not mounted after the restart, or the evidence cannot be judged.

## 7. Evidence

`docs/lab/results/YYYYMMDD-power-cut-rN/`: `plan.sha256sums`, `commit`,
`facts/`, `driver.log`, `state`, `journal`, `verdict.txt`, and for each case:

- `cut-NN/`: `round.json` (plan), `acks.log` and `acks.json` (what the recorder
  logged), `cut.json` (which process, when, both boots), `verify.json`, and in
  the last round `left.json`;
- `flush/`: both traces, reduced to the syncs, and `flush.json`;
- `full/attempt-K.json`; `j0/64.json`, `j0/1024.json`; `bench/bench.txt`.

All data is synthetic. The two binaries are in `$HOME/hfs-RUN`, not here.

The folder becomes public. The driver writes `~` for the home directory and names
neither the local user nor the workstation, but an error of another program may.
Before the commit, in the folder: `grep -rnF -e "$HOME/" -e "$(uname -n)" .` must
print nothing.

## 8. Rehearsal without the lab

"Here" is this branch with main, which has gc5 but not ub5. "With ub5" was a
throwaway merge, made before review round 2; it is to be repeated (section 9).

| What | How | Result |
|---|---|---|
| Kill (`go test ./internal/powercut`) | the writer in its own process, SIGKILL as the cut, 4 rounds | nothing acknowledged is missing, here and with ub5; pace and pointer held in every round there. A start that rebuilds for the harmless reason does not stop at its point (section 4); any other reason fails the test, and one start at least has to be held |
| Kill in the undo (`HFS_POWERCUT_LOOP=1`, `TestKillInUndo`) | a small tmpfs runs full, 6 rounds, 2 at each point | here: held 6 of 6, nothing missing; half a frame in the 2 rounds killed before the undo. Before gc5 the point was never reached: INCONCLUSIVE |
| Power (`HFS_POWERCUT_LOOP=1`, `TestLoopCut`) | ext4 on a loop device on tmpfs, device cut off by a forced shutdown, 12 rounds in 2 chains, `--trim` jobs included | here pace and pointer cannot be held. The other cases, 3 runs: 1 run PASS in all (`start` 9 samples, 1 of 10 starts rebuilt); 1 INCONCLUSIVE for `start` (5 samples of 6, 4 of 10 starts rebuilt); 1 FAIL, in which a volume was "in use" because the rehearsal itself started a program at that moment (it no longer does), and with the FINDING of section 9. 1 to 4 volumes with zeros in each (below). With ub5, before the rule on reasons: 4 runs, trim, pace and pointer PASS in each; 1 run PASS in all, 2 INCONCLUSIVE for `start` (a point without a round that counts), 1 for `tear` (before the streams waited for the held jobs) |
| Full journal (`TestFillTmpfs`) | tmpfs runs full | here it opens with all 348 commands. Before gc5 half a frame stayed, which is the FAIL of `full` |
| Driver (`test_power_cut.py`) | the real scripts and binary, fake f3, guest and Rocky | whole run, short run, last volume, early end, a start refused without a cut or under one that hits nothing, lost calls, busy replication, gone folder, closed debt. Passes as root with dash and as a normal user with bash as `/bin/sh` (Fedora) |

**Again for the first window** (2026-12-23, build `15ed0ecf` with gc5, ub5 and 4d5, on a
32-core Linux machine): all four PASS.

| Rehearsal | Result |
|---|---|
| `TestKillKeepsEveryAcknowledgement` | PASS, 4 rounds, `--trim` jobs included |
| `TestKillInUndo` | PASS, held 6 of 6; half a frame in the 2 rounds killed before the undo |
| `TestLoopCut` | PASS in all, 12 rounds, on 4 CPUs. On all 32 it was INCONCLUSIVE for `tear` only: the 1 MiB streams were full before the cut. Nothing acknowledged was missing in either |
| `TestFillTmpfs` | PASS, opens with all 348 commands |

**For the build after r4** (2026-12-23, Linux, 4 CPUs, no ZFS): `TestKillKeepsEveryAcknowledgement`
PASS; `TestFillTmpfs` PASS, the write failed 32 KiB into a frame at a record border;
`TestKillInUndo` PASS, held 6 of 6, each inside a frame. `TestLoopCut` was not repeated. New,
without root: 146 of 160 long frames lay on a record border
(`TestLongFramesLieOnRecordBorders`), and each flipped bit that gave the words of the harmless
rebuild was told apart (`TestAFlippedBlockIsNoLostWrite`). **Whether a write fails inside a
frame on ZFS with 16K records and a quota, only the lab can show.**

The loop test is ext4, not ZFS, and does not cut inside a write: it had no torn
stream, so it says nothing about 9c5.

**Its PASS excuses a fault of ours, not one of ext4.** After a cut, ext4 may leave
zeros behind the last synced byte of a file. A volume with nothing lost then does
not start. In each run that happened to a few of the volumes. The rehearsal alone
counts it as half a frame, and only if a copy without the zeros has everything
acknowledged. In the lab it is a FAIL, and the verdict names the zeros; the 9c5
design does not expect such ends on ZFS. **Whoever puts a volume on ext4 will meet
it: the repair is part of task 9c5.**

### First window, `power-cut-20261223-r2`

Build `15ed0ecf`, `--short --last 2`, Rocky down for two minutes, healthy afterwards.
The first case ended it, as the rules ask: 200 appends with fsync in the guest, **0
fsync calls of bhyve** in the trace of f3 (4715 calls in all), and 0 without fsync
([evidence](results/20261223-power-cut-r2/verdict.txt)). No round ran.

**Cause: bhyve says that its NVMe disk has no volatile write cache.** In FreeBSD 15.1
`usr.sbin/bhyve/pci_nvme.c` fills the field `vwc` without its bit "present" (the same in
stable/15 and main on that day). A guest then never sends a flush: FreeBSD's `nda` does not
set `DISKFLAG_CANFLUSHCACHE`, Linux shows `write through` in `queue/write_cache`. The code
that would turn a flush into `fsync` is there and is never asked. `virtio-blk` and `ahci-hd`
do announce their cache.

- **What it means:** an fsync that a guest was told is done may be only in the host's memory,
  until the host's next transaction group (5 s by default). A crash or a cut of the guest loses
  nothing; a power loss or panic of the **host** can.
- **What it does not mean:** no fault of HomelabFS. A daemon on the host itself, as in the
  NFS guest gate, does not go through a virtual disk.
- It holds for every bhyve guest with an `nvme` disk, also for the three lab guests, so for
  each durability claim made inside them.
- **Next:** the data disk of `hfs-test0` becomes `virtio-blk` (5.1); then the short window
  again with a new run number and a new build. The time of its first round tells how many
  rounds fit into one window.

### Second and third window, r3 and r4

Build `2cebb90d` for both, its full suite clean; data disk `virtio-blk`. r3 was
`--short --last 2` (Rocky down for 4 minutes), r4 `--last 24` with every other case.
**`judge` says PASS for both together; the independent review does not follow it for `full`,
and so not for the whole** ([r3](results/20261223-power-cut-r3/verdict.txt),
[r4](results/20261223-power-cut-r4/verdict.txt), [both](results/20261223-power-cut-r4/judge-r3-r4.txt)).

| Case | Samples | Needed |
|---|---|---|
| `flush` | 204 syncs for 200 appends, 4 without fsync | 200, at most 20 |
| `write` / `checkpoint` / `rotation` | 52 / 26 / 26 | 16 / 8 / 6 |
| `start` | 19, every point hit | 6 |
| `tear` | 312 | 96 |
| `full` | **0 inside a frame** (`judge`: 5); each opened with all 741 acknowledged commands | 4 |

- 130 starts after a cut; none was refused, no finding. 2 of 104 streams of 1 MiB frames ended
  in part of a frame (384 and 768 KiB): so ZFS does show a torn write, for a write of more
  than one record. None of the 208 streams of smaller
  frames did, which is a small sample and not a property.
- **Rebuilds:** 15 of the 130 starts after a cut gave up the kept store, and 5 `start` jobs did
  so before their cut and were not cut. The harmless reason of section 4 fits all 20, but it
  is **assumed, not shown**: damage to such a block can give the same words. No data is at
  risk from it without Trim, since the journal holds everything.
- **`full` missed its aim.** In all 5 attempts, equal to the byte, the disk was full exactly
  between two frames, so no half frame was left. `judge` took the missing `frame_at` for 0.
  The writer's own undo returned an error each time, which the evidence does not hold.
  Whether it can cut a half frame on a full ZFS dataset is therefore **open**.
- **No cut inside an index commit:** `commit-pages` stops before bbolt writes its pages, so on
  the disk it is the same state as `commit-flushed`.
- **Time:** a round takes about 35 s, not 5 to 20 min; the disk is far faster than feared.
  24 rounds took 14 min, `j0`, `bench` and `full` together 10.
- **`j0`** (1 GiB, median of 5): 80 ms to sync 1,024 clean segments and 6 ms for 64; all
  dirty 0.33 s and 0.40 s; reading it 1.1 s and 0.7 s.
- **`bench`** (2 repeats): the record size hardly matters. 64 KiB payload commands take
  14 to 16 ms at p50, 55 to 100 ms at p99, about 60 a second; small index commands 11 ms,
  25 ms, 90 a second. 25 MiB of payload cost 200 to 215 MiB on the disk (4K and 16K 5 to
  7 % less than 128K), 4,000 index commands about 115 MiB. No reason to leave the default.
- **What it does not show:** a power loss of f3 itself. The guest lost its memory and its
  virtual disk's queue; what bhyve had synced was on f3's pool.
- **Rocky was down for 45 min**, 19 of them after the last case: its start waited for
  memory until `debug.uma_reclaim` was used (section 6).

## 9. Open before the run

**Before the window on f3, in this order:**

1. The reviews are closed: round 3 passed, and its T1 (a start refused under a cut
   that hits nothing), T2 (the reason of a rebuild) and T3 (a missing first round) are
   fixed, with tests that failed before.
2. ub5 is merged as well (gc5 is), and then **one build** is made for the plain, the
   `--trim` and the `--undo` run. Until ub5 is there `--trim` is refused, and a plain
   run made before it has to be done twice.
3. The fence window of 7b5 is done and closed: `$W owed` says `none of the N runs`.
4. All four rehearsals of section 8 are run again with that build, and their results
   are written down there, not only the PASS.
5. **A first short window:** `$W window --run RUN --short --last 2 --apply`, which is
   `flush`, two cuts and `left`. It answers what only f3 can: whether `ktrace` works
   on bhyve, the name of the sync call, the time of one round, and whether the 1 MiB
   streams still write at the cut. Look in the verdict for `full before the cut`: if
   it is there, a window of 90 minutes may end INCONCLUSIVE for `tear`.
6. f2's free space has been looked at by hand, and no large transfer is running.
7. The runs that will be judged together are written down before the first of them
   starts. The short window is one of them if it has the same build.

**Open:**

- **Solved by `4d5`: a torn identity file.** A cut between the creation of an object's
  `identity.json` and its fsync can leave the file empty. The redo now completes a file
  that it can prove unfinished; before, a `--trim` volume did not open. A build for the
  window contains `4d5`. A FINDING that names this file is therefore a fault again.
- If `fence-window.sh` or `fence-owed.sh` changes, run `test_power_cut.py` again: this
  driver wraps some of their functions.
- A start that rebuilds could get a point of its own, so that a cut hits it too
  (section 4). That changes the start's code and is not part of this task.
- Only f3 and the guest can answer: whether `ktrace` may attach to bhyve, how
  its virtio threads name the sync call (the first trace line is kept), the
  columns of `iostat -Ixd` in the guest, how long one round takes, whether
  a held start reaches `redo write` often enough, and whether the 1 MiB streams
  (128 MiB each) are still writing when the power goes.
