# Power-cut test of the storage core on ZFS (o55)

> **Summary (not normative; the text below decides).** What: the plan of S7 of
> the [storage core](../design/Storage-core.md): `hfs-test0` loses its power
> while it writes, checkpoints, rotates, trims and starts, and every
> acknowledged write must be there afterwards. When: for the review of this
> fill, then for the run. Sections: 1 what it can and cannot show; 2 rules and
> defaults; 3 cases; 4 PASS, FAIL and INCONCLUSIVE, fixed before any run; 5 the
> run; 6 if something stops; 7 evidence; 8 rehearsal without the lab; 9 open.

Status: **prepared, not run**. The scripts were tested against fakes only.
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
honours from one it ignores; that is why `flush` counts instead. Nothing here
shows what f3's own SSD does when f3 loses power.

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
  No script destroys a dataset or a volume.
- f2's received sink is never contacted; iormesh is only looked at.
- Nothing is installed on f3: its script runs from standard input. No key is
  made or copied.
- The lock, `finish`, exit codes and Rocky's stop and start are those of
  [`fence-window.sh`](Fence-exercise-sheet.md), sourced unchanged. The lock
  file is shared, so the two drivers exclude each other.

Defaults chosen, for the reviewer:

| Choice | Value | Why |
|---|---|---|
| Rounds in one window | 12 | each of the 4 checkpoint and start points comes up 2 to 3 times, each frame size 48 times |
| Last new case | 90 min after Rocky's stop | bounds Rocky's downtime; a second run can add rounds |
| Waits of one round | 4 min until the jobs are ready, then 1 min for the held ones, 2 min for the cut | the recorder ends by itself |
| One step in the guest | 15 min | |
| Dataset quota | 11 GiB of the 16 GiB disk | the pool never runs full |
| Free space on f3 | at least 20 GiB | the images grow |
| Volumes | record size 16K for payload and index, default for the journal | the design's D9 |
| Segments and interval | 64 KiB and 16 KiB | a few hundred commands rotate and commit many times |
| Order | `flush`, cuts, `j0`, `bench`, `full` | the gate first; `full` needs gc5 and a FAIL ends the window |
| Trim | only with `--trim` | opt-in, as asked |
| First FAIL | no further case, go to `finish` | nothing writes over the evidence |

**The guest's own system disk has UFS and is cut too.** The driver syncs after
the setup and writes nothing there later, but the guest might not boot after a
cut. That is a STOP; its disks stay as they are, and f3 has the snapshots of
[the replication](../Lab-replication.md).

## 3. Cases

### 3.1 A cut round

One round runs these jobs at once, each with its own files:

| Job | Case | What it does until the cut |
|---|---|---|
| `plain`, `reuse` | write | writes on, without and with Reuse |
| `commit` | checkpoint | stops at `flushed`, `pages`, `meta` or `reread` of a commit, by round |
| `rotate` | rotation | stops before the rename, before or after the creation of a segment, by round |
| `left` | start | writes on; nobody opens it after this cut |
| `start` | start | starts the `left` volume of the round before and stops at `index opened`, `redo write`, `redo committed` or `serving`, by round |
| `trim` | trim | only with `--trim`: stops at one of five points of the trim |
| `tear4k`, `tear66k`, `tear1m` | tear | four streams each: append a frame, fsync, acknowledge |
| `control` | control | the same without fsync: a real cut must hurt it |

1. The guest makes the volumes and syncs.
2. The writer sends every acknowledgement over ssh to the recorder on the
   workstation. The recorder writes and syncs its log, and only then answers.
   **A write counts as acknowledged once it is in that log.** A volume may be at
   most 8 operations ahead of it.
3. When every job has its least number of acknowledgements and the held ones
   stand at their point, the recorder asks for the cut.
4. f3 powers the guest off. The guest starts again.
5. A snapshot of the volumes is taken before anything opens them. Then each
   volume is started and compared, by an independent model, with the state after
   *k* operations, for a *k* from the acknowledged number to 8 more. It then
   takes 20 further commands, stops, and starts again.
6. The evidence so far is judged. A loss ends the window.

If half a frame refuses the start, a copy is cut at the last whole frame and
checked the same way: nothing acknowledged may be missing. Such a start is
counted for 9c5 and is no FAIL here.

### 3.2 The other cases

- **`flush`:** 200 appends with fsync and 200 without, each traced for 20 s with
  `ktrace` on hfs-test0's bhyve. Counted are `fsync` and `fdatasync` on the
  descriptor of `disk1.img`. The trace is always switched off again.
- **`full`** (gc5, N4): five volumes, each with a journal dataset of 48 MiB
  quota, three with record size 128K and two with 16K. Payload and index have
  another dataset, so that the journal is what runs full. The volume is filled
  until a write fails, stopped, the quota is raised to 256 MiB, and it is
  started and compared as in 3.1. **It needs a build with gc5**
  (`origin/gc5-undo-append`): without it a half frame refuses the start and the
  case is a FAIL, which names gc5.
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
| trim (opt-in) | 8 | 1 at each of 5 points |

- **FAIL:** a volume does not open, or its state is not one of the allowed ones,
  or a synced stream has fewer whole frames than were acknowledged. One is
  enough, in any round.
- **INCONCLUSIVE:** no FAIL, but fewer than 8 rounds count, or samples are
  missing, or a result is missing after a cut, or fewer than a quarter of the
  kept stores were really reused. (A start rebuilds if a block was rewritten
  after the last checkpoint. That is allowed, but it does not test Reuse.)
- **PASS:** everything else.
- `flush`: PASS with at least 200 syncs for 200 appends and at most 20 in the
  control; FAIL below 20 syncs; INCONCLUSIVE between, or with a noisy control.
- `full`: PASS with at least 4 attempts that ran full and opened with every
  acknowledged command, one of them with a write that failed inside a frame;
  FAIL if one does not open or lost something.

The driver's own result is another thing: `RESULT PASS window` says that every
case ran and Rocky is back. What the evidence says is in `verdict.txt`.

## 5. The run

Build at the reviewed commit, outside the repository:

```sh
go build -o /tmp/hfs-powercut ./cmd/hfs-powercut
GOOS=freebsd GOARCH=amd64 CGO_ENABLED=0 go build -o /tmp/hfs-powercut.freebsd ./cmd/hfs-powercut
RUN=power-cut-YYYYMMDD-r1
W=tools/lab/power-cut-window.sh
$W plan   --run "$RUN" --bin /tmp/hfs-powercut --guest-bin /tmp/hfs-powercut.freebsd
$W facts  --run "$RUN"          # read-only
$W window --run "$RUN"          # RESULT DRY RUN, exit 3: nothing was done
$W window --run "$RUN" --apply  # Rocky stops, the cases run, Rocky starts
$W judge  docs/lab/results/YYYYMMDD-power-cut-r1
```

- `facts` must be free of `BAD`. **Read `facts/power-cut.txt`:** the options of
  the guest's disk (`disk1_opts`) and the `sync` property of the image's
  dataset decide what a flush is worth. `sync=disabled` or `nocache`-like
  options must be named in the result.
- `--only-cuts` leaves out all but the cut rounds, `--first N` and `--last N`
  choose the rounds. A new run needs a new run number; `judge` takes several
  evidence folders and judges their rounds together. The first round of a run
  has no `start` job.
- `--trim` adds the trim job. It is a run of its own, after a PASS without it.
- Exit codes: 0 passed, 1 STOP, 2 refused, 3 dry run. `judge`: 0 PASS, 1 FAIL,
  4 INCONCLUSIVE, 2 error.

**Afterwards.** The guest keeps `hfsdata0/pc-RUN` with all volumes and their
snapshots. After the review it is removed by hand, in a later window, by its
full name and only after `zfs list -r` of it has been read.

## 6. If something stops

- **Is Rocky down?** Every refusal of this driver lists `OWES FINISH RUN (DIR)`
  for each run whose window began and whose `finish` has not passed. Then:
  `$W finish --run RUN --apply`, with `--evidence DIR` if it is not the usual
  folder. It can be repeated. No other run starts before that.
- An interrupted driver (Ctrl-C, TERM, HUP) goes to `finish` by itself. After a
  crash of the workstation nothing does: see above.
- If the guest does not stop gracefully in `finish`, Rocky stays down, as in the
  [fence run-sheet](Fence-exercise-sheet.md) section 5. It is not cut then: a
  cut belongs to a round only.
- A round that never came to its cut is a STOP; nothing was cut.
- The window also ends, with the evidence kept, if the guest does not boot, a
  dataset is not mounted after the restart, or the evidence cannot be judged.

## 7. Evidence

`docs/lab/results/YYYYMMDD-power-cut-rN/`: `plan.sha256sums`, `commit`,
`facts/`, `driver.log`, `state`, `journal`, `verdict.txt`, and for each case:

- `cut-NN/`: `round.json` (plan), `acks.log` and `acks.json` (what the recorder
  logged), `cut.json` (which process, when, both boots), `verify.json`;
- `flush/`: both traces, reduced to the syncs, and `flush.json`;
- `full/attempt-K.json`; `j0/64.json`, `j0/1024.json`; `bench/bench.txt`.

All data is synthetic. The two binaries are in `$HOME/hfs-RUN`, not here.

## 8. Rehearsal without the lab

| Test | What | Result on 2026-12-23 |
|---|---|---|
| `TestKillKeepsEveryAcknowledgement` (always) | the same rounds with `kill -9` | every volume whole; the judge says INCONCLUSIVE, because a kill does not hurt the control |
| `HFS_POWERCUT_LOOP=1 go test -run LoopCut ./internal/powercut` (root) | ext4 on a loop device whose backing store is cut, 12 rounds, with trim | all six cases PASS with the exception below, 12 of 12 rounds count |
| `HFS_POWERCUT_LOOP=1 go test -run FillTmpfs ./internal/powercut` (root) | a full tmpfs instead of a quota | without gc5 FAIL (half a frame); with gc5 merged it opens with all 348 commands |
| `tools/lab/test_power_cut.py` | the three scripts against fake hosts with the real tool | whole run, dry runs, refusals, interrupt, loss, guest that stays away |

The loop test is ext4, not ZFS, and does not cut inside a write: it had no torn
stream, so it says nothing about 9c5. **Its PASS has one exception that the lab
does not have:** in each of two runs 1 or 2 of 70 volumes ended in zeros after the
last synced byte and refused to start, with nothing acknowledged missing. The 9c5
design knows this and does not expect it on ZFS. The rehearsal alone counts it as
half a frame; in the lab it is a FAIL, and the verdict names the zeros.

## 9. Open before the run

1. The fence driver is not merged yet. Its review point U1 (a wrong run number
   hides the run that owes Rocky) is met **here** by section 6; in
   `fence-window.sh` itself it is open. If that file changes, run
   `test_power_cut.py` again: this driver replaces some of its functions.
2. gc5 is not merged. Before that, run with `--only-cuts` or expect the FAIL of
   `full`, which comes last.
3. Only f3 and the guest can answer: whether `ktrace` may attach to bhyve, how
   its virtio threads name the sync call (the first trace line is kept), the
   columns of `iostat -Ixd` in the guest, how long one round takes, and whether
   a held start reaches `redo write` often enough.
