# Canary plan, part 8: smoke, load, unload and verdict (CN5, as built)

> **What:** the steps of `canary-window.sh` between `prepare` and the verdict that mount the volume on Rocky, run the
> smoke and the paced workload, end both, and judge the run: what each does in order, what it refuses, its way back.
> **When:** before running or changing one of them, before the rehearsal (CN9) and the run sheet (CN10).
> **Sections:** the whole run in commands; the files; smoke; load; unload; cleanup and the served volume; verdict;
> **the way back from every point**; what is repeated; time limits; the evidence; f3's ZFS cache; another pair of
> hosts; **what only a real host can show**; not checked.
> Not normative for the forms: [part 5](05-evidence.md) decides what the evidence must hold.

None of these steps has run on f3 or on the lab's Rocky; the tests play the hosts. `canary-load.sh` and its unit ran on a
Rocky VM ([below](#what-only-a-real-host-can-show)).

## The whole run in commands

`plan` prints the path of the copy to call from then on. Each line needs the one before it to end with `RESULT PASS`.
Without `--apply` each step after `check` is a dry run and ends with 3.

    tools/lab/canary-window.sh plan --run RUN --bin HOMELABFS --suite RECORD --apply
    canary-window.sh check   --run RUN
    canary-window.sh prepare --run RUN --apply
    canary-window.sh smoke   --run RUN --apply
    canary-window.sh watch   --run RUN --apply
    canary-window.sh load    --run RUN --apply
    canary-window.sh fail F1 --run RUN --apply
    canary-window.sh fail F2 --run RUN --apply
    canary-window.sh fail F3 --run RUN --apply
    canary-window.sh unload  --run RUN --apply
    canary-window.sh unwatch --run RUN --apply
    canary-window.sh cleanup --run RUN --apply
    canary-window.sh verdict --run RUN --apply

`load` follows `watch` at once: within three paces less 120 s (13 minutes at 300 s), or it is refused (D85). `fail F1`
wants a whole round first, and 900 s lie between two failures. `unload` is refused until `watch_hours` are over.
`look` may be typed at any time; with `--apply` it also passes the watcher's `READONLY` on to the workload.

## The files

| File | Runs on | What it is |
|---|---|---|
| `canary-hosts.sh` | the workstation | the names, addresses and sizes of the two hosts that these steps use, and nothing else |
| `canary-loadsteps.sh` | the workstation | `smoke`, `load`, `unload`, sourced by `canary-window.sh` |
| `canary-verdictsteps.sh`, `canary_evidence.py` | the workstation | the evidence's journal, its states and clocks, its directory; `verdict` |
| `canary-load.sh` | Rocky, on stdin | the unit: `start`, `stop`, `status`, `check`, `read-only`; one smoke command; the kernel log |
| `nfs7-client.sh`, `nfs7-serve.sh`, `canary_smoke.py`, `canary_eval.py` | as before | the mount, the daemon, the fixed list and its verdict, the evaluator |

The mount is `mnt-a` (and `mnt-b` in the smoke) in the run's directory below `/var/tmp`, in the private namespace of
`nfs7-client.sh`, with the options of profile `p2` ([NFS6-result](../../NFS6-result.md)). No other place, never below
`/home`, and no mount of Rocky's own is read or changed.

## smoke

Refused without a `prepare` that passed, after `watch`, and a second time: it is made once. It first reads again that
no other run is there and that B9 and B10 hold.

| # | Evidence step | What |
|---|---|---|
| 1 | `smoke-before` | the daemon's start; the history's use; namespace, `mnt-a`, `mnt-b`; the first seven commands of the list, each output into the evidence |
| 2 | `restart` | a clean stop and a new daemon in one call, with the mounts kept (`--pin held --restart`, D83) |
| 3 | `smoke-after` | the last commands (all data read again with O_DIRECT); the use; the verdict of `canary_smoke.py` |
| 4 | - | both unmounts, the end of the namespace, `pin-check`, the kernel's superblock is gone, the daemon's clean stop |

While it lasts the driver itself gives the heartbeat, every 20 s, from its own process (D84): when it dies or the
workstation goes, the heartbeat ends with it and the dead-man ends the volume after 120 s, so that no mount hangs for
ever. Step 4 is made also after a failed command. It passed only if the journal has `smoke-passed`.

## load

Refused without a `watch` and a smoke that passed, too late after `watch`, and once it passed.

1. `look`'s rules say GOOD. 2. The mark `hfs-canary-mark RUN watch` in Rocky's kernel log. 3. The namespace and `mnt-a`, as
far as they are missing. 4. `canary-load.sh start --first`: the unit `hfs-RUN.service`, transient. 5. Its first round is
acknowledged within 180 s. Then the evidence's step `watch` has its result.

**The unit ends by itself**, with the workstation gone too. The driver computes its seconds at the start: the
watcher's end less 1,800 s (D86). At that time the client ends after its round and makes its last check. 600 s later
systemd sends SIGTERM, and 900 s after that SIGKILL (the unit's `RuntimeMaxSec` and `TimeoutStopSec`). A process that
waits on a dead hard mount goes with the SIGKILL. The watcher's end comes after the client's own.

## unload

Refused before `watch_hours` are over, and once it passed. Without F1, F2 or F3 it says that the verdict will not be `PASS`.
It needs a daemon that answers.

| # | Evidence step | What |
|---|---|---|
| 1 | `stop-workload` | the second mark; `canary-load.sh stop` (after its round, never forced); the log and every output come home with their hashes |
| 2 | `remount` | one normal unmount; the kernel dropped the superblock, so its page cache is gone; a new mount |
| 3 | `final-check` | `canary-client.py check` on the new mount: every acknowledged entry. `unknown` is asked three times |
| 4 | - | the unmount, the kernel's log since `watch`, the end of the namespace, `pin-check` |

A last check that says `fail` is a result: step 4 still follows, the step ends with `RESULT FAILED unload`, and
`cleanup` keeps the volume. F3 takes the kernel's log of the first boot before Rocky goes down.

## cleanup and the served volume

`cleanup` knows every call of these steps. In this order it: looks for a running call of this run on both hosts and
changes nothing while there is one; stops the workload; unmounts what is mounted, once and normally; ends the
namespace; then does what it did before.

**A served volume goes only with a verdict of `PASS`** (D87). When `unload`'s last check and `unwatch` passed, the
driver puts the evidence together as it would be if this cleanup ended well, and lets `canary_eval.py` judge it. Only
after its `PASS` is the volume marked passed and removed by `nfs7-serve.sh`, and the dataset goes. Anything else, also
`INCONCLUSIVE`: volume and dataset stay, the run is owed, and a person closes it with `kept` as before.

## verdict

No call to a host. Refused until `cleanup` or `kept` has ended the run. It makes `evidence/` once, by the names of part 5,
with its `SHA256SUMS`, and writes `verdict.txt`. Its last line is `RESULT VERDICT PASS|FAIL|INCONCLUSIVE RUN (...)`, 0
only for `PASS`. Typed again it judges the same directory again and never makes it anew.

## The way back from every point

`CLEANUP` is `canary-window.sh cleanup --run RUN --apply`. "Gone" means that the workstation or the driver died there.

| Where | The step itself | Gone |
|---|---|---|
| `smoke`, before the daemon | nothing to undo; `smoke` again | the same |
| `smoke`, a command fails | unmounts, stops the daemon, `RESULT FAILED`. `CLEANUP` | no heartbeat: refuse-all after 120 s, then `CLEANUP` can unmount |
| `smoke`, a call's end is not known | starts nothing more, gives no heartbeat. `CLEANUP` some minutes later | the same |
| `smoke`, no daemon after the restart | the tool starts refuse-all itself; unmount. `CLEANUP` | the same |
| `load`, before the unit | `load` again takes it up, while its time lasts; else `CLEANUP` | the same. The daemon goes on under its watcher |
| `load`, the unit runs, no first round | `load` again reads the unit and does not start a second one; else `CLEANUP` | the workload goes on and ends by itself |
| the hours between | - | the watcher and the unit both go on; come back with `look`. Nobody comes: the unit ends, then the watcher ends the volume, `INCONCLUSIVE` |
| `unload`, any point | `unload` again: a step that has its result is not made again | the same; else `CLEANUP` |
| `unload`, the unmount hangs | the call ends after its limit; nothing on f3 is stopped (3). `unload` again | the same. As long as no daemon answers, `CLEANUP` stops there too |
| `CLEANUP`, any point | `CLEANUP` again | the same. A volume that was marked passed goes; no second verdict is needed |
| `verdict` | again | again; a half-made directory is renamed, not used |

## What is repeated and what is not

- `smoke`, the start of the workload and each failure are made once. A smoke that did not pass ends the canary.
- `load` and `unload` may be typed again until they passed. The unit's own state and log decide whether it was started,
  never the driver's memory. A mark that is there is not written twice.
- A call whose end is not known is not tried again in the same step (4).

## Time limits

No call of the driver waits for ever, also when the mount hangs.

| Call | Limit on Rocky | The driver's |
|---|---|---|
| a smoke command | its own seconds in the list, then SIGKILL after 10 s | the same and 40 s |
| `mount`, `umount` | 60 s | that of every call |
| the last check | 150 s, then SIGKILL after 10 s | that of every call |
| `stop` of the unit | 150 s, never forced | that of every call |
| the kernel's log | 60 s | that of every call |

A process in an uninterruptible wait outlives even SIGKILL. Then the ssh ends by the driver's limit, `cleanup` finds
the call on Rocky and changes nothing until it is gone; the dead-man's or the watcher's refuse-all lets it end.

## The evidence

- The evidence's own journal is `steps.journal`: the thirteen steps of part 5, each once, written while they happen.
  The driver's journal has every call and stays the lab's record of what is owed.
- `state-before.json`, `clocks.json` and step `check` are taken inside `prepare`, under the lock, before the first change.
- The program itself is not copied into `evidence/`; its hash is in `plan.json` (D88). The repository is public.
- Of the kernel's log only the lines about NFS, hung tasks and the marks come home, with the number of the others
  (D89): a firewall's lines hold addresses. Lines `NFSD:` are left out and counted too: they are of an NFS server in that
  host itself, which the canary's client is not. Only the VM script below has one there.

## f3's ZFS cache

B10, F3 and the checks before `watch` and `smoke` read `vfs.zfs.arc.max` (D90). It must be there, not 0, and at most
1.5 GiB. It is set at runtime, so a start of f3 takes it away; the message says that, and the command that a person types.
The driver never sets it. Swap must still be 0.

## Another pair of hosts

`canary-hosts.sh` is the one file with what these steps know of the hosts. A rehearsal on two VMs replaces it before
`plan`, which copies and hashes it. `canary-load.sh` runs alone on the client and has its own line `SERVER=`. The
logins are `guestgate.sh`'s, as before.

## What only a real host can show

**A stock Rocky 9.9 VM of one's own**, SELinux enforcing, with `nfs-utils`, as root, about 5 to 8 minutes, from a checkout.
It refuses a host with the lab's names or address, and one that exports something.

    bash tools/lab/canary-load-vm.sh

It ends with `RESULT PASS n checks`. It shows: the unit starts from a call on stdin under SELinux and lives on in
systemd; the limits that systemd holds; the stop within a round; the end by the client's seconds, and by systemd when
the client hangs; `nsenter` into the namespace of a real `systemd-inhibit`; that a command on a mount without a server is
ended in time; the mark and its form in the real kernel log; no SELinux denial. On 2026-12-25 it ran on Rocky 9.9
(5.14.0-741.22.1.el9_9, nfs-utils 2.5.4-45): 28 of 29 checks held. The one that failed found that journald names a
mark's line `unknown`; the tool, the evaluator and the plays take that form since.

**Run on Rocky 9.9** at `bcfe28a9` (the operator, 2026-12-25): `RESULT PASS 29 checks`, and nothing was left over.

It does not show HomelabFS: its server is the VM's own. **Only the rehearsal (CN9)** shows the real daemon's start,
restart with kept mounts, the smoke's time and use on it, `fail F2` under a real client, and a whole run.

## Not checked

- The plays of `nfs7-client.sh` and `nfs7-serve.sh` are changes of files with the tools' last lines. The whole run
  (`test_canary_whole.py`) has the real workload, check, evaluator and `canary-load.sh`, and its hour is played by one
  clock for all of them.
- How long a real unmount takes after a day, and whether the kernel drops the superblock within 60 s then.
- Whether 1,800 s are enough at the end when `unload` has to be typed twice.
- `journalctl --since` over a clock that was set.
