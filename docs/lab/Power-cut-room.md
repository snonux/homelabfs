# Room for a power-cut run, and cleaning after older ones (o55)

What a run of [the power-cut test](Power-cut.md) needs on f3 and in the guest, and what
`power-cut-window.sh window --clean OLDRUN` does.

## The room on f3

`facts` asks for what the planned rounds and cases need, a margin of at least half of that, and
the 5 GiB that every case wants free before it begins (`room_wanted` in the driver). So the
limit follows `--first` and `--last`; `window` refuses more rounds than `facts` asked for.

| Part | Wanted, margin included | Need, from bytes free before each case |
|---|---|---|
| a plain round | 0.5 GiB | r4 of 2026-12-23: 0.23, the worst 0.28. r4 of 2026-12-24: **0.33, the worst 0.45** |
| what `--trim` adds | 0.5 GiB, so 1.0 for the round | r5: the round 0.40, the worst 0.63 |
| what `--trimmed` and `--daemon` add | 5/16 GiB each, so **1.125** for the round | **0.75 for the round, estimated** (below) |
| what `--undo` adds (no window in the lab has it) | 0.5 GiB | 0.25 **assumed**: it fills one journal dataset of 96 MiB |
| `j0`, `bench` and `full` | 11 GiB | 4.2 in r4 of 2026-12-23 for the first two; `full` ended after the last reading, so its 5 volumes of about 200 MB are added |

**The round of the trim window** has not run on f3. Its need comes from what the rounds did: over
the 48 rounds of r3, r4, r4 and r5, f3 lost 1.04 MiB for each MiB of tear frames and 0.046 MiB for
each small command (least squares; the three longer runs come out at 254, 324 and 401 MiB a
round, measured 235, 337 and 411). The most that a round took beyond that sum is 179 MiB. The
trim window's commands are those that r92 counted in the VM; the frames are those of r4 and r5
on f3, because the VM writes fewer; the daemon's 64 KiB writes count twice, for journal and file.

| | Frames | Small commands | Daemon | GiB |
|---|---|---|---|---|
| a usual round | 270 MiB | 3,155 | 507 | **0.47** |
| the worst round | 347 MiB | 3,537 | 675 | 0.60, and 0.77 with the 179 MiB |

12 rounds are expected to take 5.6 GiB, 8 rounds 3.8. The need is counted as 0.75 for *every* round,
9 and 6 GiB, and the margin is half of that: 4.5 and 3 GiB. What f3 really takes replaces the
estimate after the first window.

| Run | Wants |
|---|---|
| `--short --last 2` | 6 GiB |
| 12 rounds with every case; 24 rounds | 22 GiB; 28 GiB |
| `--trim --short`, 12 rounds; 24 | 17 GiB; 29 GiB |
| `--trim`, 24 rounds with every case | 40 GiB |
| `--trimmed --daemon --short`, 8 rounds; 10; 12; 24 | 14 GiB; 17 GiB; 19 GiB; 32 GiB |
| `--undo --short`, 12 rounds | 17 GiB |

The quota is 40 GiB and about 37 GiB were free before r4, so 24 rounds with `--trim` need
`--short`.

## The room in the guest

`setup` wants 11 GiB in `hfsdata0` and refuses only after Rocky's stop, and every run keeps
its dataset. The guest is off when `facts` runs, so `facts` reads the newest evidence that
has the number, adds what the runs of `--clean` used, and gives a `NOTE` if that is too
little, or if no run has recorded it yet. After a cleaning and at the end of each run the free
bytes of the pool, and what each run's dataset uses, go into `guest-free.txt`.

## Cleaning

`--clean OLDRUN`, once for each run. `plan`, `facts` and the dry run take it too and change
nothing. No pattern, no `-R`, no `-f`.

- **Refused before Rocky stops:** a name that is not exactly `power-cut-YYYYMMDD-rN`, this
  run, one that is not older, one named twice, and one whose evidence folder is not beside
  this run's or whose state does not say `finish passed` (closed by hand is not enough).
  Whether the review is done no script can know: name only runs that were reviewed.
- **Read what it says of each named run**, in `plan`, in the dry run and again before Rocky
  stops: how its window ended, the last line of its `verdict.txt`, what `judge` of this build
  says of it now, how many of its rebuilds are not explained, and the rounds without
  `verify.json`, whose volumes nobody has read. `finish passed` says only that Rocky is back.
  **None of this refuses:** the operator decides. After a FAIL the volumes are the only copy of
  what went wrong. It says 2 and 18 for r3 and r4, whose evidence has no block reports; they
  were read out on 2026-12-23
  ([table](results/20261223-power-cut-r4/rebuilds-read-out.tsv)).
- **Once the guest runs, before `setup`:** `zfs list -r -t all` of every named dataset goes
  into `clean/OLDRUN.before`. Each must hold nothing but names below its own, and no clone
  elsewhere may depend on it. Then `zfs destroy -r` of each, and the list of what is left
  in `clean/OLDRUN.after`. It waits up to 10 minutes until ZFS has really freed the blocks.
- **Any doubt is a STOP** before the first dataset is destroyed; a destroy that fails is one
  too. No case runs then, and `finish` starts Rocky.
- **`is busy`:** a running process in the guest uses or has mounted something of that run.
  A part may be destroyed already; the next `--clean` goes on with the rest.
- The mount point `/pc-OLDRUN` on the guest's own disk goes as well if it is an empty folder.
  If not, it stays, with a `NOTE`.
- What is gone already is named and is no error, so an interrupted cleaning can be repeated.

Tried on real ZFS (FreeBSD 15.1 in a VM, 2026-12-23): the look, the cleaning, the same again,
a foreign clone, this run itself, and a busy dataset with the call after it.
