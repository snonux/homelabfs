# Run sheet: power cuts before the trim key is set (rc5, o55)

> **Summary (not normative; the text below decides).** What: the lab window that has to pass
> before the daemon key `trim` is set on any volume that is not made for a test: cuts of the real
> daemon with its key, in the start of a trimmed volume and in a volume's first trim, and
> measurements 1 and 2 of plan 6 on ZFS. When: for the review of this fill, then for the run.
> Sections: 1 what is cut; 2 rules; 3 steps; 4 PASS, FAIL, INCONCLUSIVE; 5 time; 6 cleaning;
> 7 what it does not show, with the stop points that would need a change of the product;
> 8 rehearsal.

Status: **prepared, not reviewed, not run.** The driver, its locks, its refusals and the general rules
are those of the [power-cut test](Power-cut.md); this sheet only adds to them.

## 1. What is cut

The rounds are those of [Power-cut.md, 3.1](Power-cut.md#31-a-cut-round) with these jobs more.
All are opt-in; without the options every plan and every verdict is as before.

| Option | Case | What happens | Where the cut falls |
|---|---|---|---|
| `--trimmed` | `trimmed-start` | The volume that a round leaves for the next is trimmed. The next round starts it with Trim, and the start is held. It **replaces** the plain case `start`, which r4 and r5 passed | 7 points: `recover.journal-synced`, `index-opened`, `l0-committed`, `storage.payload-written`, `recover.redo-write`, `redo-committed`, `serving` |
| `--trimmed` | `first-trim` | 700 commands without Trim, a clean stop, a start with Trim, then commands until the volume's first trim is held | `storage.trim-before-unlink`, `trim-unlinked`, `trim-dir-synced`, each at its first pass |
| `--daemon` | `daemon` | The real `homelabfs nfs-serve` with `"trim": true` serves a new volume over NFS on `lo0` of the guest; the tool is its client | `daemon.trimmed`: while it writes, after its first trim. `daemon.starts`: while it is killed and started again and again |
| `--bound` | `bound` | `TestRepeatedRedoBounded` and `TestRestartBoundedByHistory` (4,000 and 64,000 writes) with their directories on ZFS | no cut |

- **`storage.payload-written` in a start** lies behind the first file data that the redo writes.
  That is the first gap which r4 and r5 name.
- **Between two unlinks.** `trim-unlinked` and `trim-dir-synced` lie behind the first unlink of the
  first trim, before and after the sync of the directory. They are between two unlinks only if
  the trim had a second segment to take. So the start after the cut must find and remove one
  more. The first segment does not count if the cut brought it back (its unlink was not synced).
  Without a second one the round is no sample.
- **The daemon is not held anywhere.** It is the reviewed binary without a test hook, so it is cut
  by time. `acks.log` has a line `D daemon starts` and `D daemon ready` for each start: a cut
  between the two fell into a start, but nobody knows at which step.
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
- **A dead daemon's admin socket is removed** by the tool before each start, as the
  [operator has to](../spec/Administration.md#socket-and-authentication), and only if nothing
  answers there.
- **Half a frame** at the end of the daemon's journal is cut with `volume-repair-tail` and its
  plan. The snapshot `@rNN` was taken before and keeps what the cut left.

## 3. Steps

**1. Before the day.** The fill has passed its review. Look at f2's free space by hand
([Power-cut.md, section 2](Power-cut.md#2-rules-and-defaults)). The full suite has passed on
exactly the commit that is built (AGENTS.md).

**2. Build** at that commit, outside the repository, all four from one clean tree:

```sh
export GOARCH=amd64 CGO_ENABLED=0
go build -o /tmp/hfs-powercut ./cmd/hfs-powercut
GOOS=freebsd go build -o /tmp/hfs-powercut.freebsd ./cmd/hfs-powercut
GOOS=freebsd go build -o /tmp/homelabfs.freebsd ./cmd/homelabfs
GOOS=freebsd go test -c -o /tmp/storagecrash.freebsd ./internal/storage/storagecrash
```

**3. Plan, facts, dry run.** `--clean` names an older, finished run if `facts` notes that the
guest's pool has no room.

```sh
RUN=power-cut-YYYYMMDD-rN
W=tools/lab/power-cut-window.sh
OPTS="--trimmed --daemon --bound --short --last 12"
$W plan   --run "$RUN" --bin /tmp/hfs-powercut --guest-bin /tmp/hfs-powercut.freebsd \
          --daemon-bin /tmp/homelabfs.freebsd --bound-bin /tmp/storagecrash.freebsd
$W facts  --run "$RUN" $OPTS          # read-only; asks f3 for 23 GiB
$W window --run "$RUN" $OPTS          # RESULT DRY RUN, exit 3
```

Go on only if `facts` has no `BAD`, `disk1_type` is `virtio-blk`, and `plan.sha256sums` names
`homelabfs.freebsd` and `storagecrash.test.freebsd`. A window without the planned binaries is refused
while Rocky runs.

**4. Window.** `$W window --run "$RUN" $OPTS --apply`. The order is: Rocky stops, `flush`, 12
rounds, `left`, `bound`, Rocky starts. A loss ends the window at once.

**5. Judge** this run alone, after `finish`. `verdict.txt` was written while the window ran and still
misses its end:

```sh
$W judge docs/lab/results/YYYYMMDD-power-cut-rN
```

Not together with r4 and r5: runs of different builds are INCONCLUSIVE together, as they should be.
The plain start, which this run does not have, has its verdict from those two and their build.

**6. Look by hand** at three things that no verdict says:

- `cut-NN/acks.log` of the even rounds: how many cuts fell between `D daemon starts` and
  `D daemon ready`. Write the number into the result; 0 is no failure, but then no start of the
  daemon was cut;
- `bound/redo.txt` and `bound/history.txt`: the lines with `k=` and `N=` go into
  [Performance.md](../Performance.md) beside the Linux ones;
- the evidence before it is committed: Power-cut.md, section 7.

## 4. PASS, FAIL and INCONCLUSIVE

The rules are those of [Power-cut-verdict.md](Power-cut-verdict.md), and `judge` applies them. For
the new cases:

| Case | Samples for a PASS | At least |
|---|---|---|
| `trimmed-start` | 8 | 1 at each of 7 points |
| `first-trim` | 6 | 2 at each of 3 points |
| `daemon` | 8 | 4 of each kind |
| `bound` | both tests end with PASS | the driver's log, not `judge` |

- **PASS** of the window: `PASS case bound` in `driver.log` with both files there, and from
  `judge` (step 5) PASS for `flush`, `write`, `checkpoint`, `rotation`, `tear`, `trimmed-start`,
  `first-trim` and `daemon`. `all` then still says INCONCLUSIVE, for one reason alone: `full is
  INCONCLUSIVE`, because `--short` leaves `full` out, as in r5. Any other reason there is one.
- **FAIL**, and one is enough: a volume that does not open; a state that is none of the script's
  from the last acknowledged command on; a start refused under the recorder, also one of the
  daemon after a kill; a second start that shows something else than the first; a daemon that
  does not stop cleanly after the recovery; a bound that does not hold.
- **INCONCLUSIVE**: too few samples at a point, a round that does not count, a start that
  rebuilt for a reason that is not explained, `bound` left out for want of time.

No sample, and no failure:

- a trimmed start that had nothing to redo (`recover.redo-write`), or whose redo wrote no file
  data (`storage.payload-written`). In 12 rounds the first has two chances (rounds 2 and 10)
  and the second three (4, 8 and 12);
- a first trim whose next start found no second segment to remove;
- a daemon volume whose journal still has its beginning.

**After INCONCLUSIVE** for want of samples: a new run with `--first 13 --last 20`, the same
binaries and otherwise the same options, judged together with this one. **After FAIL:** stop, keep
everything, no second window. The key stays off either way until the result is reviewed.

## 5. Time

| Part | Expected | Taken from |
|---|---|---|
| Rocky's stop, guest's start, `flush` | 3 min | r4 and r5: 2.5 min |
| 12 rounds | 12 to 18 min | r4: 42 s, r5: 53 s for a round; the new jobs write more, so 60 to 90 s are assumed |
| `left` | under 1 min | r4 and r5: 3 s |
| `bound` | 3 to 10 min | 2.5 min in a Linux container; not measured on the guest |
| **The guest is needed** | **about 20 to 30 min; plan 35** | |
| Rocky's start | 1 to 12 min | r4: 45 s; r5: 11.5 min, it waited for memory (Power-cut.md, section 6) |

Plan 50 minutes without Rocky. The driver's own bounds: no new round later than 90 min after
Rocky's stop, no new measurement later than 60 min, no step in the guest longer than 15 min. `bound`
that takes longer is left out, which is no failure.

On f3 the run may write about 9 GiB, and `facts` asks for 23 GiB. In the guest it stays below its
quota of 11 GiB.

## 6. What is cleaned

- **By this run: nothing** of its volumes. `hfsdata0/pc-RUN` stays with all snapshots, also after a
  PASS, until the result is reviewed.
- The two addresses go with the guest's shutdown at the end of the window.
- A later window removes the dataset with `--clean RUN`
  ([what that checks](Power-cut-room.md#cleaning)). `zfs destroy -r` may stop about once in two
  cleanings, before `setup`; the next `--clean` goes on.
- On the workstation: the four files in `/tmp` and, after the review, the run's private folder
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
  service and the same options as the other jobs, and those are held.
- **The way from the kept store to a rebuild** in the daemon, and a cut during a rebuild: a trimmed
  volume has none, and the rebuild has no stop point (Power-cut.md, section 9).
- **A lost commit of the first trim.** It needs storage that loses what it confirmed. A power-off
  of the VM is none.
- **Half a frame on a full dataset** (gc5's undo): 5.2 of Power-cut.md, still open.
- **The kernel's NFS client**, `volume-init` under a cut, record sizes other than ZFS's default for
  the daemon's volume, and a power loss of f3 itself.

So a PASS closes the window that the review asked for and plan 6's measurements on ZFS. **It does not
allow the key by itself**: the undo on a full dataset stays open in the
[check list](../spec/Durability/03-reuse-trim-performance.md).

## 8. Rehearsal

In a container, on 2026-12-24, without the lab:

- **`TestLoopCutTrimmed`** (`HFS_POWERCUT_LOOP=1`, root on Linux, ext4 on a loop device that loses
  what was not synced): the 12 rounds of this sheet, with the real `homelabfs` on two aliases of
  `lo`. `PASS all`, 12 of 12 rounds, in 4 min: `trimmed-start` 10 samples, `first-trim` 12, each with
  a second segment to unlink, `daemon` 12 of 12 volumes right. One start missed
  `storage.payload-written`, for its redo wrote no file data; another round had it.
- `TestRealDaemonCutsATornTail`: the real `volume-repair-tail` on a daemon volume with half a frame.
- `test_power_cut.py`: the driver with fakes of f3 and the guest: the new window as a whole, a
  bound that does not hold, a daemon that does not run, binaries that were not planned.

Not rehearsed: anything on FreeBSD. The tool, `homelabfs` and the test binary only compile for
it here; the reserved ports, the aliases on `lo0` and `bound` meet FreeBSD first in the window. A run
of [`power-cut-vm.sh`](Power-cut.md#53-in-a-vm-outside-the-lab-power-cut-vmsh) with
`--trimmed --daemon --last 3 cuts bound` in a FreeBSD VM on a workstation would show all of
that before Rocky is stopped. **Do it before the window if such a VM is at hand.**
