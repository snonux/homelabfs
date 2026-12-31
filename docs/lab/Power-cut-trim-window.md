# Run sheet: power cuts before the trim key is set (rc5, o55)

> **Summary (not normative; the text below decides).** What: the lab window that has to pass
> before the daemon key `trim` is set on a disposable lab or canary volume (never on production):
> cuts of the real daemon with its key, in the start of a trimmed volume and in a volume's first
> trim. When: for the review of this fill, then for the run.
> Sections: 1 what is cut; 2 rules; 3 steps; 4 PASS, FAIL, INCONCLUSIVE; 5 time; 6 cleaning;
> 7 what it does not show, with the stop points that would need a change of the product;
> 8 rehearsal; 9 result.

Status: **run on the lab on 2026-12-25 as r6: `RESULT PASS window`, its review PASS with conditions ([section 9](#9-result-r6-of-2026-12-25)).
The key `trim` stays off.** The driver, its locks, its refusals and the general rules
are those of the [power-cut test](Power-cut.md); this sheet only adds to them.

## 1. What is cut

The rounds are those of [Power-cut.md, 3.1](Power-cut.md#31-a-cut-round) with these jobs more.
All are opt-in; without the options every plan and every verdict is as before.

| Option | Case | What happens | Where the cut falls |
|---|---|---|---|
| `--trimmed` | `trimmed-start` | The volume that a round leaves for the next is trimmed. The next round starts it with Trim, and the start is held. It **replaces** the plain case `start`, which r4 and r5 passed | 7 points: `recover.journal-synced`, `index-opened`, `l0-committed`, `storage.payload-written`, `recover.redo-write`, `redo-committed`, `serving` |
| `--trimmed` | `first-trim` | 700 commands without Trim, a clean stop, a start with Trim, then commands until the volume's first trim is held | `storage.trim-before-unlink`, `trim-unlinked`, `trim-dir-synced`, each at its first pass |
| `--daemon` | `daemon` | The real `homelabfs nfs-serve` with `"trim": true` serves a new volume over NFS on `lo0` of the guest; the tool is its client | `daemon.trimmed`: while it writes, after its first trim. `daemon.starts`: while it is killed and started again and again |

- **`storage.payload-written` in a start** lies behind the first file data that the redo writes.
  That is the first gap which r4 and r5 name.
- **Between two unlinks.** `trim-unlinked` and `trim-dir-synced` lie behind the first unlink of the
  first trim, before and after the sync of the directory. They are between two unlinks only if
  the trim had a second segment to take. So the start after the cut must find and remove one
  more. The first segment does not count if the cut brought it back (its unlink was not synced).
  Without a second one the round is no sample.
- **The daemon is not held anywhere.** It is the reviewed binary without a test hook, so it is cut
  by time. The tool says `starts` before each start and `ready` behind it, and `acks.json` keeps
  the last of them: with `starts` the cut fell into a start, but nobody knows at which step.
- **`bound` is no part of this window.** Measurements 1 and 2 of plan 6 cut no power: they kill a
  process and check counters, which do not depend on the disk. They ran in a FreeBSD VM on ZFS
  ([the numbers](../Performance.md#after-storage-step-s6b-2026-12-19-task-m65-commit-8)). In
  `hfs-test0` Rocky would have to wait for them, about 21 min by the review's estimate, and the
  driver ends a step after 15. **What stays unknown about f3** is therefore their time there: how
  long a start over a trimmed journal takes on its disk. No gate asks for it.
- The key stands in one file, `config.json` of the round's own directory. The tool writes it.

## 2. Rules

Those of [Power-cut.md, section 2](Power-cut.md#2-rules-and-defaults) hold without a change:

- Disposable volumes in the run's own new dataset of `hfs-test0`, and no other guest. The three
  guests never run beside Rocky.
- Rocky is stopped with `vm stop` only and never forced. Every way out ends in `finish`.
- A failed resource stays: no dataset of this run is destroyed by this run.
- Nothing changes in f3's configuration, and no key material is made, copied or read.

New, and to be looked at in the review:

- **Two addresses on `lo0` of the guest**, those in `power-cut-guest.sh` (`SERVED`). `nfs-serve`
  refuses a loopback address and a client that is itself. They are aliases without an entry in
  `rc.conf`, so the next boot has lost them, and a round adds them again. The script refuses if
  another interface has one of them. Nothing listens on a network.
- **A dead daemon's admin socket is removed** by the tool before each start, and only if nothing answers there.
  Since `ad5` [the daemon does it itself](../spec/Administration.md#socket-and-authentication).
- **Half a frame** at the end of the daemon's journal is cut with `volume-repair-tail` and its
  plan. The snapshot `@rNN` was taken before and keeps what the cut left.

## 3. Steps

**1. Before the day.** The cuts have run in a FreeBSD VM with the commit that is built, or with one
from which it differs only in what the review found to need no repeat (section 8):
`power-cut-vm.sh --trimmed --daemon --last 5 cuts`
([how](Power-cut.md#53-in-a-vm-outside-the-lab-power-cut-vmsh)); round 5 is the first that stops
a start at `recover.l0-committed`. No FAIL and no FINDING there, and all 5 rounds count. **For
this fill they are repeated once on the final commit** (section 8). The fill has passed its review. Look at f2's free space by hand
([Power-cut.md, section 2](Power-cut.md#2-rules-and-defaults)). The full suite has passed on
exactly the commit that is built (AGENTS.md).

**2. Build** at that commit, outside the repository, all three from one clean tree:

```sh
export GOARCH=amd64 CGO_ENABLED=0
go build -o /tmp/hfs-powercut ./cmd/hfs-powercut
GOOS=freebsd go build -o /tmp/hfs-powercut.freebsd ./cmd/hfs-powercut
GOOS=freebsd go build -o /tmp/homelabfs.freebsd ./cmd/homelabfs
```

**3. Plan, facts, dry run.** Work in `tmux`, from `bash`. `--clean` names an older, finished run if `facts` notes that the
guest's pool has no room.

```sh
RUN=power-cut-YYYYMMDD-rN
W=tools/lab/power-cut-window.sh
OPTS="--trimmed --daemon --short --last 12"    # as many rounds as section 5 allows today
$W plan   --run "$RUN" --bin /tmp/hfs-powercut --guest-bin /tmp/hfs-powercut.freebsd \
          --daemon-bin /tmp/homelabfs.freebsd
$W facts  --run "$RUN" $OPTS          # read-only; asks f3 for 19 GiB
$W window --run "$RUN" $OPTS          # RESULT DRY RUN, exit 3
```

In a new terminal set `RUN`, `W` and `OPTS` again, in the same checkout. `facts` are good for one
hour; after that repeat them. Go on only if `facts` has no `BAD`, `disk1_type` is `virtio-blk`, and `plan.sha256sums` names
`homelabfs.freebsd`. A window without the planned binary is refused while Rocky runs.

**4. Window.** `$W window --run "$RUN" $OPTS --apply`. The order is: Rocky stops, `flush`, 12
rounds, `left`, Rocky starts. A loss ends the window at once.

**If anything stops, at any step** (a `STOP`, a `REFUSED`, a prompt without a `RESULT` line, a closed
terminal, a workstation that died): Rocky may be down. Do not start another window. In the same
checkout:

```sh
W=tools/lab/power-cut-window.sh
$W owed                                       # read-only: names each run that owes its finish
$W finish --run power-cut-YYYYMMDD-rN --apply # the run that owed names; repeat it until RESULT PASS finish
$W owed                                       # now names none
```

Steps 1 to 3 stop nothing on f3, so `owed` then names no run and there is nothing to finish. If
`finish` itself stops, **take Rocky as down** until `finish` has passed: its last lines say why, and
[Power-cut.md, section 6](Power-cut.md#6-if-something-stops) says what to do (replication that is
busy, memory, a guest that does not stop, a folder that is gone). Rocky is never forced. Then
judge what is there (step 5). The run is over: it never gets a second window, and what comes next is
at the end of section 4.

**5. Judge** this run alone, after `RESULT PASS finish` or the window's last line. `verdict.txt` was written while the window ran and still
misses its end:

```sh
$W judge --trimmed --daemon docs/lab/results/YYYYMMDD-power-cut-rN
```

With the two options the judge asks for the new cases also if the window was run without them.
Not together with r4 and r5: runs of different builds are INCONCLUSIVE together, as they should be.
The plain start, which this run does not have, has its verdict from those two and their build.

**6. Look by hand** at what no verdict says, and write it into the result:

- **how long the daemon's starts take on f3.** `acks.log` of the even rounds has the milliseconds of
  every `D daemon starts` and `D daemon ready`. This gives the number, the median and the longest
  start of each round, and how much of the time a start was open, the chance of a cut to meet one:

  ```sh
  for f in docs/lab/results/YYYYMMDD-power-cut-rN/cut-*[02468]/acks.log; do
    awk '$2 == "P" && $3 == "daemon" {p = $1} $2 != "D" || !p {next}
         $4 == "starts" {s = $1} $4 == "ready" && s {print $1 - s; all += $1 - s; end = $1; s = 0}
         END {if (end > p) print "open", int(100 * all / (end - p)) "%"}' "$f" | sort -n |
      awk -v f="$f" '/open/ {o = $0; next} {a[++n] = $1} END {print f, n, "starts, median", a[int((n + 1) / 2)], "ms, longest", a[n], "ms,", o}'
  done
  ```

  These are starts over a short journal; over a long one the time stays unknown (section 1);
- the evidence before it is committed (Power-cut.md, section 7).

## 4. PASS, FAIL and INCONCLUSIVE

The rules are those of [Power-cut-verdict.md](Power-cut-verdict.md), and `judge` applies them. For
the new cases:

| Case | Samples for a PASS | At least |
|---|---|---|
| `trimmed-start` | 8 | 1 at each of 7 points |
| `first-trim` | 6 | 2 at each of 3 points |
| `daemon` | 8 | 4 of each kind, and 2 cuts in a start of the daemon |

- **PASS** of the window: `RESULT PASS window` in `driver.log`, with nothing left out for want
  of time, and from `judge` (step 5) PASS for `flush`, `write`, `checkpoint`, `rotation`, `tear`,
  `trimmed-start`, `first-trim` and `daemon`. `all` then still says INCONCLUSIVE, for one reason alone: `full is
  INCONCLUSIVE`, because `--short` leaves `full` out, as in r5. Any other reason there is one.
- **FAIL**, and one is enough: a volume that does not open; a state that is none of the script's
  from the last acknowledged command on; a start refused under the recorder, also one of the
  daemon after a kill; a daemon that dies or refuses a command while the machine still runs, at
  any time, also in a round that was never cut; a second start that shows something else than the first; a daemon that
  does not stop cleanly after the recovery. Two of them go by the clock, a command over 60 s and a
  start over 2 min: if the text says so, look at the disk first. It stays a FAIL.
- **INCONCLUSIVE**: too few samples at a point, a round that does not count, a start that
  rebuilt for a reason that is not explained, fewer than 2 cuts in a start of the daemon, a
  daemon whose first start failed (it can be the set-up: read the text), and **a daemon volume of which nobody
  knows how it took its kept store**, in any round, also in one that does not count. The tool reads that from
  `daemon.log`, one line for each of the two starts after the cut. A start without that line is a fault of the
  measurement, as no cut lies between it and the look at the log. A rebuild named there is a finding too, never
  excused, as the log does not say what stood in the block. The verdict of `daemon` says `N of M daemon volumes went on
  from their kept store`; M are its samples.

No sample, and no failure:

- a trimmed start without a frame after its checkpoint, at `recover.redo-write` (rounds 2 and 11)
  or `recover.l0-committed` (5 and 10); the tool counts the redone frames, so one that redid any
  and passed `l0-committed` is a finding;
- a trimmed start whose redo wrote no file data, at `storage.payload-written` (rounds 4, 9, 12);
- a daemon whose start after a kill was refused for half a frame, a torn tail as in every other
  job: it did not run at the cut;
- a first trim whose next start found no second segment to remove;
- a daemon volume whose journal still has its beginning.

**After INCONCLUSIVE** for want of samples, or after a STOP whose cause is known and that `judge` does
not call a FAIL: a new run with a new name, from step 3 on, with `--first 13 --last 24`, which has every
point as often as this one. If f3 has less than the 19 GiB for it, `--last 20` (14 GiB; rounds 14 to
20 have each point once) or better `--last 21` (16 GiB; `payload-written` twice). The same binaries and otherwise the
same options, judged together with this one. A FAIL of the first stays one in both. **After FAIL:**
stop, keep everything, no second window. The key stays off either way until the result is reviewed.

## 5. Time

| Part | Expected | Taken from |
|---|---|---|
| Rocky's stop, guest's start, `flush` | 3 min | r4 and r5: 2.5 min |
| 12 rounds | 12 to 18 min | r4: 42 s, r5: 53 s for a round; the new jobs write more, so 60 to 90 s are assumed |
| `left` | under 1 min | r4 and r5: 3 s |
| **The guest is needed** | **about 16 to 22 min; plan 25** | |
| Rocky's start | 1 to 12 min | r4: 45 s; r5: 11.5 min, it waited for memory (Power-cut.md, section 6) |

Plan 40 minutes without Rocky. The driver's own bounds: no new round later than 90 min after
Rocky's stop, no step in the guest longer than 15 min.

### The room on f3, and which window fits

`facts` asks for 1.125 GiB for each planned round and 5 GiB: 0.75 GiB that a round needs, half of it
as margin, and what every case wants free before it begins
([the numbers behind it](Power-cut-room.md#the-room-on-f3)). If a run takes more than that, the driver
stops before the next round with 5 GiB still free.

| Window | Need, expected | `facts` asks for | Can it pass? |
|---|---|---|---|
| **`--last 12`** | 9 GiB, 5.6 | **19 GiB** | yes: 11 trimmed starts, 8 needed; three chances at `payload-written` |
| `--last 10` | 7.5 GiB, 4.7 | 17 GiB | yes, with little to spare: 9 starts, two chances |
| `--last 8` | 6 GiB, 3.8 | 14 GiB | **never alone**: the first round starts no volume, so 7 starts, and 8 are needed |
| `--last 8`, a day later `--first 9 --last 16` | twice that | 14 GiB each time | yes, judged together: 14 starts, three chances |

`hfs-test0` had 16.4 GiB of its 40 GiB quota free on 2026-12-24. 3.8 GiB more come back when one hourly
snapshot goes on 2026-12-25 at noon, so about 20.2; about 8 GiB may stay in the daily snapshots for up
to 14 days. No snapshot is deleted by hand, and the quota stays. So:

- **Recommended: one window, `--last 12`, after that snapshot is gone.** 20.2 GiB against 19, and Rocky
  stops once. Nothing else may write to `hfs-test0` before it.
- **If `facts` then says BAD:** fewer than 19 GiB but at least 17: `--last 10`. At least 14: the
  two windows of 8. Give the option to `facts` and `window` alike.
- **Two windows before noon** would fit into the 16.4 GiB as well, but the second one only if the first
  took no more than expected and the 3.8 GiB have come. They stop Rocky twice.
- **A second window after 12 rounds** finds about 14.6 GiB if the first took what is expected, which is
  enough for `--first 13 --last 20` and no more. If it took the whole need, wait for the daily
  snapshots. What a window wrote comes back only as snapshots go, and what the guest's pool keeps
  comes back not at all.

In the guest the run stays below its quota of 11 GiB.

## 6. What is cleaned

- **By this run: nothing** of its volumes. `hfsdata0/pc-RUN` stays with all snapshots, also after a
  PASS, until the result is reviewed.
- The two addresses go with the guest's shutdown at the end of the window.
- A later window removes the dataset with `--clean RUN`
  ([what that checks](Power-cut-room.md#cleaning)). `zfs destroy -r` may stop about once in two
  cleanings, before `setup`; the next `--clean` goes on.
- On the workstation: the three files in `/tmp` and, after the review, the run's private folder
  with the binaries.

## 7. What it does not show

- **Named steps in the daemon.** Its trims and starts have the same stop points as the storage core,
  but only tests can arm them: `nfs-serve` has no way to do so, and it must not get one by a
  setting. To hold the daemon at a step, the product's start code would have to change:
  - `trimFailpoints` of `internal/daemoncli` would need a value outside tests, for example in a
    build with its own tag; the reviewed binary would then not be the one that is cut;
  - the daemon would have to tell the recorder that it stands, over its standard output or a file
    descriptor.

  Neither is done here. What stands for it: the daemon opens its volume through the same
  service and the same options as the other jobs, and those are held. **That does not cover the
  daemon's own code** (`internal/daemoncli/trim.go`, `lifecycle.go`): the choice of the kept
  workspace, the workspace itself and the moment of the `REUSE` pointer. The held jobs run its
  twin in `nfsdev`. For that code the cuts in `daemon.starts` are all the evidence, six at most.
- **The very first start** of a new volume with the key: it is never cut.
- **The way from the kept store to a rebuild** in the daemon, and a cut during a rebuild: a trimmed
  volume has none, and the rebuild has no stop point (Power-cut.md, section 9).
- **A lost commit of the first trim.** It needs storage that loses what it confirmed. A power-off
  of the VM is none.
- **Half a frame on a full dataset** (gc5's undo): 5.2 of Power-cut.md, still open.
- **The kernel's NFS client**, `volume-init` under a cut, record sizes other than ZFS's default for
  the daemon's volume, and a power loss of f3 itself.

So a PASS closes the window that the review asked for, and only with cuts in a start of the daemon
(section 4). **It does not allow the key by itself**: the undo on a full dataset stays open in the
[check list](../spec/Durability/03-reuse-trim-performance.md).

## 8. Rehearsal

In a container, on 2026-12-24, without the lab:

- **`TestLoopCutTrimmed`** (`HFS_POWERCUT_LOOP=1`, root on Linux, ext4 on a loop device that loses
  what was not synced): the 12 rounds of this sheet, with the real `homelabfs` on two aliases of
  `lo`, and with the rules of section 4. `PASS all`, 12 of 12 rounds, in 5 min: `trimmed-start` 10
  samples, `first-trim` 12, each with a second segment to unlink, `daemon` 12 of 12 volumes right
  and 5 of 6 cuts in a start. The start of round 10 had no frame to redo and passed
  `recover.l0-committed`: no sample, and round 5 had the point. A further run met the zeros that
  ext4 may leave behind the last synced byte, in the start of round 5: refused, with everything
  acknowledged in front of them. The rehearsal excuses that
  ([why](Power-cut.md#8-rehearsal-without-the-lab)); `judge` does not, and on ZFS
  it would be a FAIL. The three runs had 5, 5 and 3 of 6 cuts in a start of the daemon.
- **A fourth run, with the changes of the second look, was INCONCLUSIVE**: 12 of 12 rounds, no FAIL,
  5 cuts in a start, every other case PASS, but `trimmed-start` had no sample at
  `storage.payload-written`. Round 4 met ext4's zeros, and rounds 9 and 12 had no file data to redo.
  In the last three runs 5 of 9 such starts had none. If f3 is alike, about one window in six
  misses the point in all three rounds and then needs the second window of section 4.
- **`TestReviewShareOfStarts`**: a `daemon.starts` job has a start open for 78 % of the time in the
  container (the review measured 76 %). Not measured on the guest.
- **Since the faster start (6m5) fewer cuts fall into a start:** 4, 3, 2 and 4 of 6 on a quiet cloud machine
  (2026-12-29; 2 are needed), and none on a loaded one with the race detector (2026-12-27). One of the four was
  INCONCLUSIVE for another sample. No data case failed. Take more rounds rather than repeat a short run.
- `TestRealDaemonCutsATornTail`: the real `volume-repair-tail` on a daemon volume with half a frame.
- `test_power_cut.py`: the driver with fakes of f3 and the guest: the new window as a whole, a
  bound that does not hold, a daemon that does not run, binaries that were not planned.

**In a FreeBSD VM** (15.1-RELEASE, ZFS, under qemu on a workstation;
[evidence](results/20261224-power-cut-r91-vm/about.txt)), with the binaries of `2e603792`:
`power-cut-vm.sh --trimmed --daemon --last 3 cuts bound`. 3 of 3 rounds count, no finding, no refused
start; every case INCONCLUSIVE only for too few samples. So the reserved ports, the aliases on `lo0`,
the real `homelabfs` and both tests of `bound` work there. `TestRepeatedRedoBounded` took 9 s and
`TestRestartBoundedByHistory` 460 s, which is why `bound` left the window. It says nothing about f3,
bhyve or its disk.

**The VM run of step 1** is r92, with the binaries of `21c7c9f7`: `--last 5 cuts`. 5 of 5 rounds count, no
FAIL, no finding, 0 of 35 starts refused, INCONCLUSIVE only for the number of samples. Round 5
stopped its start at `recover.l0-committed`; one of the two cuts of `daemon.starts` met a start. Its
evidence is `docs/lab/results/20261224-power-cut-r92-vm`. After that commit, in the tool only the judge
and the writer's end when nobody reads it any more have changed, but the merge of `main` also
brought product code that every start runs (`Store.OnStop` in `fsservice.New`).
**So the cuts ran again** as r93 on that merge (`0b46ca4b`): 5 of 5 rounds count, no finding. Since then
the writer polls its output twice a second and ends its daemon if nobody reads it. That
runs in the guest, so the cuts ran once more, as r94 on `db13d470` of `main`: 5 of 5 rounds count, no
finding ([evidence](results/20261224-power-cut-r94-vm/about.txt), with the writer's tests on FreeBSD).
**The commit for the window is `8853cefe`, tag `rc5-window-freeze-3`.** The cuts ran as r98 with the
binaries of `fd984a34`, from which it differs only in two test files of `normalnode`: 5 of 5 rounds count,
no finding ([evidence](results/20261224-power-cut-r98-vm/about.txt)). r96 on the earlier `c3897ac0`: the same.
If the build is of a later commit that changes the daemon or the tool, they run again.

## 9. Result: r6 of 2026-12-25

One window, `--trimmed --daemon --short --last 12`, with the binaries of `8853cefe`
(`go version -m`: unmodified). [The judge](results/20261225-power-cut-r6/judge-r6.txt) says PASS for
`flush`, `write`, `checkpoint`, `rotation`, `tear`, `trimmed-start`, `first-trim` and `daemon`, and
INCONCLUSIVE for `all` for the one reason that section 4 allows: `full` was left out.

> No acknowledged command was lost in **12 cuts**. No start was refused for half a frame (0 of 84),
> nothing was a finding, and every round counts.

| Case | Samples | Needed | Note |
|---|---|---|---|
| `trimmed-start` | 10 | 8 | round 9 never stood at `payload-written`: its redo wrote no file data; the point has its sample from another round |
| `first-trim` | 12 | 6 | none rebuilt |
| `daemon` | 12 | 8 | **4 cuts fell into a start of the daemon**, 2 needed; three are certain, in round 12 only the call of the start is shown |

**8 volumes of the cases `write` and `checkpoint` were rebuilt from the journal**: in each, the one block that
the start named is one that the cut was allowed to take. Of the trimmed volumes' starts that were not cut
themselves the judge counts none as rebuilt: 0 of 11, and 0 of 12 first trims. Its "0 of 6" for the daemon says
nothing: that number comes from what the writer says of a start that passed its point, and a daemon job never says
that, so it would be 0 also after six rebuilds. Apart from it, the tool of that run did not ask how the daemon took its
store. The review shows it another way: all 12 daemon volumes had lost the start of their journal, so they could only start
from the kept store. **Today's judge** gives the same verdicts. For `daemon` it leaves the "0 of 6" out and says `0 of 12
daemon volumes went on from their kept store, and for 12 nobody asked`; r6 alone may lack the answer, by its name.

**How long the daemon's starts take on f3**, over a short journal (section 3, step 6):

| Round | Starts | Median | Longest | A start was open |
|---|---|---|---|---|
| 2 | 10 | 218 ms | 795 ms | 64 % |
| 4 | 9 | 219 ms | 1449 ms | 74 % |
| 6 | 9 | 407 ms | 1022 ms | 72 % |
| 8 | 10 | 101 ms | 841 ms | 61 % |
| 10 | 12 | 172 ms | 907 ms | 63 % |
| 12 | 11 | 368 ms | 1484 ms | 72 % |

**Time and room.** Rocky was down for 17 min, 16 of them for the guest; it was up again within a minute. Before
the window Rocky was stopped once more for a minute, to empty f3's swap, which `facts` wants at 0 and which
stood at 93 % (seen by hand; not in the folder). `facts` stopped twice before it passed, for the swap and for the room. The run took 5.8 GiB of `hfs-test0`'s quota (21.7 to 15.4 billion bytes free); 5.6 GiB were expected.
A second window of 12 rounds does not fit until snapshots have gone.

The verdict that the driver wrote inside the window says that the run has no end yet; that is as it
should be (section 3, step 5). Addresses, hardware addresses (one also stood in a VM's UUID), names and home paths are taken out of the
evidence; the judge says the same of both copies, byte for byte.

**The independent review** (`REVIEW-rc5-r6.md` on branch `rc5-r6-review`; its own script is
`tools/lab/review_r6_check.py`) checked all 12 cuts and the 8 rebuilt blocks without the judge and found no
acknowledged command missing.

**Not shown:** what section 7 names, unchanged. **Before the key is set on a disposable canary volume:**

1. the undo of half a frame on a full dataset, with at least 3 + 3 power-offs; a VM is enough.
   **Met on 2026-12-26** in a VM, from `8853cefe` ([r99](results/20261226-power-cut-r99-vm/about.txt));
2. these cuts again on the canary's build, or a canary built from `8853cefe`: `trim.go` and `lifecycle.go` have
   changed on `main` since. **Met for `a80ac077`** in VMs; for a later build that gets the key they are due
   again ([runbook 04, part C](Runbooks/04-one-server.md#c-rc5-trim));
3. the 12 `daemon.log` files of r6 read before its dataset is cleaned;
4. that f3's own disk honours a flush;
5. the canary's plan, driver and evidence check with a run that has `trim`; today they have none.
