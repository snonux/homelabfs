# Room for a power-cut run, and cleaning after older ones (o55)

What a run of [the power-cut test](Power-cut.md) needs on f3 and in the guest, and what
`power-cut-window.sh window --clean OLDRUN` does.

## The room on f3

`facts` asks for twice what the cases write, and the 5 GiB that every case wants free before
it begins (`room_wanted` in the driver):

| Part | Counted as |
|---|---|
| a plain round | 0.25 GiB: 0.23 measured in r4 |
| a round with `--trim` | 0.5 GiB: 0.43 measured. Two rounds with the trim, pace and pointer jobs grew the disk image by 460 and 440 MB (FreeBSD 15.1 in a VM, 2026-12-23) |
| what `--trimmed` adds to a round, and what `--daemon` adds | 0.25 GiB each: **assumed**, they write less than the jobs of `--trim` |
| what `--undo` adds to a round (no window in the lab has it) | 0.25 GiB: **assumed**, it fills one journal dataset of 96 MiB |
| `j0`, `bench` and `full` | 5.5 GiB: 4.2 measured in r4 for the first two; `full` ended after the last reading, so its 5 volumes of about 200 MB are added |

| Run | Wants |
|---|---|
| `--short --last 2` | 6 GiB |
| 12 rounds with every case; 24 rounds | 22 GiB; 28 GiB |
| `--trim --short`, 12 rounds; 24 | 17 GiB; 29 GiB |
| `--trim`, 24 rounds with every case | 40 GiB |
| `--trimmed --daemon --bound --short`, 12 rounds | 23 GiB |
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
