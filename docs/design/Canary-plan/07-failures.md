# Canary plan, part 7: the planned failures F1 to F3 (CN8, as built)

> **What:** `canary-window.sh fail F1|F2|F3 --run RUN [--apply]`: what each step does in order, what it refuses, and
> the way back from every point.
> **When:** before running or changing a planned failure, before changing the steps that start and stop the workload ([part 8](08-load.md)).
> **Sections:** the files; before each failure; F1; F2; F3; **the way back from every point**; what is repeated;
> the records; cleanup; the workload's names; what only a real host can show.
> Not normative for the forms: [part 5](05-evidence.md) decides what `Fn.json` must hold.

Nothing of it has run on f3 or on Rocky. The tests play the hosts. `canary-fail.sh`, whose guard makes the cut
itself since the first review (W7), passed on a FreeBSD 15.1 VM as it is at `4171d580`: 18 checks.

## The files

| File | Runs on | What it is |
|---|---|---|
| `canary-failsteps.sh` | the workstation | the three steps, sourced by `canary-window.sh` |
| `canary-fail.sh` | f3, on stdin; its `guard` from the copy that `prepare` stages in `bin/` | f3's clock and records; the cut of the link and its way back |
| `canary-load.sh` | Rocky, on stdin | the paced workload: `status`, `stop`, `start`, `check` |
| `vms.sh` | the workstation, from the reviewed copy | `stop-rocky` (clean, about 120 s, never forced) and `start-rocky`; both judge f3 themselves (below) |

`plan` records all four and `canary-client.py`; `prepare` stages `canary-fail.sh` on f3 and `canary-client.py` on Rocky.
`nfs7-serve.sh` and `canary-watch.sh` are not changed.

## Before each failure

Without `--apply` the step reads all of this, says what is not true and what it would do, and ends with 3 (1 if
something is not true). With `--apply` it takes the lab's lock as `watch` does, and reads it again. If anything is not
true, or was not read, the step ends with 1, the journal has no `intent Fn`, and it may be tried again.

1. `watch` passed; the canary's end has not begun; no failure is open or did not pass; the order is F1, F2, F3 (D71).
2. `look`'s own rules say GOOD, the watcher runs, and `READONLY` is `no`.
3. f3's and Rocky's clocks are within 3 s of the workstation's: f3 judges a late call by a time that Rocky's clock gave.
4. 900 s since the failure before (D72), and time before the watcher's end: 900 s for F1 and F2, 2,700 s for F3 (D73).
5. The workload's unit is active, a round was completed, and its log has no error line.
6. F3 only: nobody is logged in on Rocky, iormesh is clean, no replication runs, only Rocky runs on f3, swap is 0, and
   what is available plus what Rocky's bhyve holds is at least 13 GiB. **And no VM that is not the lab's is configured
   on f3, running or stopped** (D80): f3 as recorded has `iom1` to `iom3` and since 2026-12-25 `r2`, so F3 is refused there
   until its owner decides otherwise. That is said at once. Then the replication is waited for, and everything else is
   read after that wait. What is waited for is a transfer that runs: one whose **target is gone** (zrepl says
   `planning-error`) has none, so the step says so and goes on (D92).
7. F1 and F2 only (D45, D74): no round is open, and the next is due in 15 to 60 s. The step waits for that time and looks
   once more. f3 itself refuses the disturbing call when it comes later than 15 s before the round.

**`vms.sh` judges once more, on f3, right before `vm(8)`.** The driver's reading may be old when the call arrives.

| Action | Refuses |
|---|---|
| `start-rocky` | a VM that is not `Stopped`; swap in use; less than 13 GiB available (free, inactive, the ZFS cache above its floor); anything that cannot be read |
| `stop-rocky` | a VM beside Rocky that is not `Stopped`; swap in use: Rocky could not be started again. The 13 GiB are the caller's to project |

A refusal is no lock: the same command judges anew. A run that was cut off and owes Rocky's start is told that Rocky
stays stopped, why, and to give its own command again. Two reasons need a person: a VM of others, which its owner
stops, and swap that f3 keeps although memory is free (`swapoff`, `swapon` of the device).

## F1: the daemon is killed

| # | Journal | Call |
|---|---|---|
| 1 | `F1-began` | f3 writes when it begins |
| 2 | `F1-kill` | `guestgate-f3.sh kill9 --apply`, which refuses later than 15 s before the round, read after its lock and its proof. The driver sends no signal |
| - | - | the workload is read while no daemon runs: a round that began since the last look makes F1 "not known" (D81) |
| 3 | `F1-start` | `nfs7-serve.sh start --apply` with 100 s to get ready. Then the daemon must serve and have the plan's hash |
| 4 | - | the first round after it, within 300 s; one new lifetime, another PID |
| 5 | - | `canary-client.py check`; `look` says GOOD |
| 6 | `F1-record` | `failures/F1.json` on f3, then home |

## F2: the network is gone

| # | Journal | Call |
|---|---|---|
| 1 | `F2-arm`, before `intent F2` | `canary-fail.sh arm`: the guard runs on f3 under `daemon(8)`, seen by `ps`. Then the time of D45 is read again |
| 2 | `F2-cut` | `canary-fail.sh cut` asks; the guard sets `hfsnfs7h` down and says so |
| 3 | - | the guard sets it up after 60 s. The driver only reads; after 90 s it calls `up` itself (`F2-up`), and F2 did not pass, without a record |
| 4 | - | the first round after it, within 300 s; the same daemon; no error line. A round acknowledged more than 2 s before the link was up: nothing was cut, "not known" |
| 5 | - | `check`; `look` says GOOD |
| 6 | `F2-record` | `failures/F2.json` |

**Only the run's own link.** Before every change three things are read: the jail `hfsnfs7` has this run's directory as
its path, this run's jail journal names its apply, and `hfsnfs7h` is a member of `vm-hfsnfs`. No other name is ever set.

**No cut without its way back.** The cut and the guard share one directory, `failures/link/turn`; `mkdir` gives it to
one of them only. `cut` must have it, and only asks: the guard sets the link down and up, one after the other, so a cut
that is held up cannot outlive its way back (D82). If no cut came within 60 s, the guard takes it and
ends, and no cut can begin any more. The guard counts its own seconds, so a clock that is set does not make the cut
longer. It tries until it reads `UP`, for up to 30 min, and looks 30 s more (D75).

## F3: the client host is restarted

| # | Journal | Call |
|---|---|---|
| 1 | `F3-began` | f3 writes when it begins |
| 2 | `F3-load-stop`, `F3-umount`, `F3-ns-down` | the workload ends after its round; one normal unmount; the namespace |
| 3 | - | `pin-check` says NOT PINNED and Rocky's kernel dropped the export. **Else Rocky is not stopped**, and the daemon and its watcher go on |
| 4 | `F3-watcher-stop`, `F3-daemon-stop` | point 6 of the list above again; the watcher; a last heartbeat, the clean stop, `release`: all within the dead-man's 120 s |
| 5 | `rocky-stopped` | point 6 and `pin-check` once more, then `vms.sh stop-rocky`; `vm list` says Stopped, no vmm context |
| 6 | - | f3 is asked every 30 s, for up to 900 s: Rocky and every guest stopped, swap 0, 13 GiB available, no replication |
| 7 | `rocky-started` | `vms.sh start-rocky`; ssh answers from a new boot; `lan-check`; `boot-check` |
| 8 | `F3-net` | `prep-net` again |
| 9 | `F3-daemon`, `F3-watcher` | the daemon, then at once its watcher, which keeps its first end time. Without the watcher the daemon is stopped |
| 10 | `F3-ns-up`, `F3-mount`, `F3-load-start` | the namespace, the mount, the workload with `--resume` |
| 11 | - | the first round; the kernel is the same; `check`; `look` |
| 12 | `F3-record` | `failures/F3.json` |

## The way back from every point

`CLEANUP` is `canary-window.sh cleanup --run RUN --evidence E --apply`, `BACK` is `canary-window.sh fail F3 --run RUN
--evidence E --apply`. Both can be repeated, and the last line of every run names the one to type. **No way back starts
Rocky beside a guest or below 13 GiB, and none stops it by force.**

| Point | Rocky | A step fails | The driver, ssh or the workstation dies |
|---|---|---|---|
| Dry run; before `intent Fn` | Runs | Nothing to undo; try again | The same. An armed guard without a cut ends by itself after 60 s |
| F1, before the kill | Runs | `CLEANUP` | The daemon runs on under its watcher, to the end time at most. `CLEANUP` |
| F1, killed, not started | Runs, its mount waits | `CLEANUP` | The dead-man starts refuse-all 120 s after the last heartbeat; until then `CLEANUP` stops at the unmount and changes nothing more. `CLEANUP` again |
| F1, started | Runs | `CLEANUP` | The daemon runs under its watcher. `CLEANUP` |
| F2, cut | Runs, its mount waits | The guard sets the link up; after 90 s the driver does too. `CLEANUP` | **The guard sets the link up after 60 s.** The daemon and the watcher do not notice. `CLEANUP` |
| F2, the guard cannot set it up | Runs, its mount waits | It tries for 30 min. `CLEANUP` waits for its end, sets the link up, then unmounts | The same. By hand on f3: `ifconfig hfsnfs7h up` |
| F2, the guard and the driver both dead after the cut | Runs, its mount waits | - | The link stays down. The daemon and its watcher go on. `CLEANUP` sets it up, then unmounts |
| F3, until the watcher's stop | Runs | Pinned: `RESULT FAILED`, nothing else is stopped. `CLEANUP` | The daemon runs under its watcher. `CLEANUP` |
| F3, watcher stopped, daemon not yet | Runs, nothing mounted | `CLEANUP` | The dead-man: refuse-all after 120 s. `CLEANUP` |
| F3, Rocky's stop | Goes down | `BACK`: it waits up to 8 min for a late stop, then starts Rocky | **Down or going down.** `BACK`, then `CLEANUP` |
| F3, waiting for 13 GiB | **Down**, no daemon | Not admitted for 900 s: it stays down. `BACK` when f3 has room, then `CLEANUP` | **Down.** `BACK`, then `CLEANUP` |
| F3, a VM of others starts while Rocky is down | **Down** | Not admitted, by the driver and by `vms.sh`; that VM is never touched. `BACK` when its owner stopped it, then `CLEANUP` | The same |
| F3, Rocky's start | Down, then up | `BACK` reads its state and never starts it twice; then `CLEANUP` | Up or **down**. The same |
| Any point of F1 to F3: **f3 itself restarts** | **Goes down with f3: it is a VM there.** It does not start by itself | `HOST`, then `CLEANUP` | The same; the journal names no debt of Rocky's, so `BACK` is refused |
| F3, after the boot | Runs | `CLEANUP` | A daemon runs under its watcher, or, cut between the two, its dead-man ends it after 120 s. `CLEANUP` |

`CLEANUP` refuses while the journal says that this run stopped Rocky and did not see it start, and names `BACK`.

`HOST`, by a person, after a restart of f3: jail, pair, daemon and watcher are gone, and so is Rocky's mount with its
boot; the canary is over. `vm list` may show Rocky as `Locked` by f3 itself: a person makes sure that no bhyve of it runs
and clears the lock. Then `tools/lab/vms.sh --approved-action start-rocky`, by its own rules (no other VM, swap 0,
13 GiB); while `r2` is there Rocky stays down. The ZFS cache's limit has to be set again (D90). `CLEANUP` asks Rocky, so
it comes after its start. This way was not played.

## What is repeated and what is not

- A failure is made once. `F1` or `F2` typed again after its `intent` is refused without a call. The first that does not
  pass ends the canary (D71).
- `fail F3 --apply` typed again, when Rocky was stopped and not seen up, is only `BACK`: it starts Rocky, no daemon and
  no mount, and ends with 1, because F3 did not pass (D78).
- `F2-arm` may be repeated as long as nothing was cut; the unused directory is renamed, not removed.
- A call whose end is not known is not tried again. The step ends with 4.

## The records

`Fn.json` is written once, on f3, by f3's clock. `began` is taken right before the first disturbing command. `ended` is
f3's clock minus the age of the first acknowledged round by Rocky's own clock: at most one call late, never early.

| What happened | `Fn.json` | The evaluator |
|---|---|---|
| Survived | `ok: true` | judges the facts |
| Not survived, and it is known | `ok: false`, with the facts so far | `FAIL` |
| Not survived, and a later read stayed unknown | `ok: false` | `FAIL` |
| Not known: a lost call, a check that stayed `unknown`, a clock that was set meanwhile, back or forward, when only times speak against the volume | none | `INCONCLUSIVE` |
| The host or this tool kept it from being made: no kill, no cut, a guard that died, no room for Rocky | none | `INCONCLUSIVE` |
| F3 over 1,800 s, and only by the wait for f3's memory | none | `INCONCLUSIVE` |

What a failure excuses is `began` to `ended`, 5 s wider on each side for the clocks, and at most 300 s (F1, F2) or
1,800 s (F3) ([part 5](05-evidence.md)). `test_canary_failsteps.py` puts the driver's own records into a whole run and
asks the evaluator at 5 s and at 6 s on both sides. The driver's journal has more lines than part 5 allows; the
evidence has its own ([part 8](08-load.md#the-evidence)).

## Cleanup

When the journal names a planned failure, a smoke or a `load`, `cleanup` first asks both hosts whether a call of this run still runs (the
workload and F2's guard are not counted) and changes nothing while one does. Then it makes sure that no guard runs and the link is up, stops the
workload, unmounts once and ends the namespace. Then come its usual questions, `pin-check` first. The workload's
log and outputs come home into `workload/`, and Rocky's run directory goes, each file by its hash. The volume was
served: it goes only with the verdict `PASS` (D87), else the canary ends as kept.

## The workload's names

The steps that start and end the workload are in [part 8](08-load.md). They use these names (D76); `canary-load.sh` has them.

| What | Name |
|---|---|
| Unit | `hfs-RUN.service`, transient; it does not outlive a boot |
| Directory on the volume | `mnt-a/canary` in Rocky's run directory |
| Log | `workload/acks.log` there; outputs `workload/paced-NN.out`; flag `workload/read-only` |
| Start | `canary-load.sh start --first --pace S --max-seconds S --py-sha SHA --apply` |

## What only a real host can show

**A FreeBSD VM of one's own**, as root, about 4 minutes. It refuses a host with a bhyve guest or with the lab's names.

    sh tools/lab/canary-fail-vm.sh tools/lab/canary-fail.sh

It ends with `RESULT PASS n checks`. It shows: the flags as `ifconfig` prints them, `jls -j NAME path`, that `daemon(8)`
keeps the guard and `ps` shows it, that nothing passes during the cut, that the guard alone sets the link up after 60 s
with address and bridge as before, that an unused guard lets no cut begin, and the date form of the record.

**Run on FreeBSD 15.1** at `4171d580` (the operator, 2026-12-25): `RESULT PASS`, 18 checks.

**A stock Rocky VM**, as root: `systemd-run` with these properties under SELinux, `systemctl stop` of the unit while a
round runs, and `nsenter` into the holder's namespace: `canary-load-vm.sh` ([part 8](08-load.md#what-only-a-real-host-can-show)). It passed on Rocky 9.9 at `bcfe28a9`.

**f3 and Rocky**, in a canary after `load`. Each first without `--apply`:

    tools/lab/canary-window.sh fail F1 --run RUN
    tools/lab/canary-window.sh fail F1 --run RUN --apply
    tools/lab/canary-window.sh fail F2 --run RUN --apply
    tools/lab/canary-window.sh fail F3 --run RUN --apply

- Whether Rocky's NFS client goes on within 2 min after the link is up. Its retry interval can grow during the cut.
- Whether a second `prep-net` in one run works after a boot. The code allows it; it was not tried.
- Whether f3 has swap 0 at all after a day with Rocky running. On 2026-12-25 it had 93 % in use; since its ZFS cache has a limit
  (D90) 87 readings had 0. With swap in use F3 is refused, and the canary cannot be `PASS` (D77).
- How long f3 needs to have 13 GiB available again. After power cut r5 it took a while; F3 has 1,800 s in all.
- Whether `vms.sh stop-rocky` ends within its 120 s with the namespace's shutdown inhibitor gone.
