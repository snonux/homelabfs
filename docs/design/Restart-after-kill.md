# Restart after a kill of the storage daemon (task mc5)

> **What:** facts and a design: when the guest may wait instead of getting `NFS3ERR_IO`
> after the daemon of `nfs-supervise` was killed. Slices 1 (the verdict), 2 (the restart) and 3 (the
> alarm) are built, off by default and never run on the lab (summary; the text below decides). **When:**
> before changing or reviewing it. **Sections:** recommendation, what the documents say, what the
> supervisor knows, reasons the daemon tells, wait or IO, a failed sync, out of memory, the Linux
> client, a call that is sent again, needs, exclusivity, operator, slices and red tests, what
> Rocky must prove, what came to main since, open.

Extends the [CSI export supervisor](../spec/CSI-supervisor.md). Terms: *stage*, *claim* and
*mark* as in [CSI records](../spec/CSI-records.md#the-mark-fc5) (`fc5`, on main).

## Recommendation

**The supervisor starts the daemon again by itself, once, and only after a SIGKILL that came
from outside.** Every other end stays `NFS3ERR_IO` at once, as today. Until the new daemon
answers, nobody does, as in a planned restart: a hard mount waits. The supervisor never answers
JUKEBOX. If the new daemon does not serve in time, or is killed again, the export answers IO
until an operator acts.

Off by default: key `nfs_restart_after_kill` in the main file, read by supervisor and daemon.

Why SIGKILL alone: it is the one end in which the daemon had no part in the decision. A panic, a
fatal signal or an exit means that the daemon itself found, or was, the fault. SIGKILL does not
prove the daemon healthy either: see [out of memory](#out-of-memory).

## What the documents say already

| Where | What |
|---|---|
| [Supervisor](../spec/CSI-supervisor.md#what-it-does), "Why not restart at once after a crash" | The guest would keep its unwritten pages. But a daemon that died has shown that something is wrong, and a loop of crashes would let writes through between them. Default: refuse, tell, let an operator decide |
| [CSI](../spec/CSI.md#restart-handling-k01k05), K01 | Crash: IO until SIGHUP. Planned restart: the mounts wait, no IO |
| [NFS7 window plan](../lab/NFS7-window-plan.md#5-665s-guard-adapted-to-hard-mounts-on-rocky), §5.3 | No daemon: refuse-all at once. Made for a test window, where a hang costs more than the data |
| [NFS guest path](../NFS-guest-path.md) | `hard` was chosen for "no silent I/O errors on a short outage". Gate G8: I/O waits, then continues **or fails clearly**. A state that cannot end by itself must not be JUKEBOX (task `565`) |

Both objections shape the design: "something is wrong" limits it to SIGKILL, "a loop" to one restart.

## What the supervisor knows at the moment of a kill

| Fact | Known | From |
|---|---|---|
| Nothing of the daemon is left: no thread, listener or lock | Yes | `Wait` has returned; then it takes the records' lock |
| How it ended; that the supervisor did not do it | Yes | Wait status, own state. Who sent SIGKILL the kernel does not tell |
| It was ready, being ended, or seemed hung | Yes | Own state |
| The stage, its state, its mark | Yes | The records, final under the lock |
| Whether the claim still names the stage | **No** | It must ask the claim store |
| Whether the volume is whole | **No** | Only the new daemon's recovery finds out, before its ready line |
| What only the daemon's memory held | **No** | The daemon tells it, below |

SIGKILL keeps the host's page cache: every completed write is still there for the recovery. The
[crash harness](Storage-crash-harness.md) kills at named points and compares after reopening.

**A kill in the middle of a write.** A frame that is cut short would make the new daemon refuse the
volume (a torn tail, task `9c5`), and the restart would then help nobody. On FreeBSD with ZFS a kill does not
do that: 0 of 13,064 kills in a VM, under load too, and `zfs_write` looks at no signal in its
loop ([numbers and program](../lab/results/20261224-kill-during-write-vm/about.txt)). On Linux with tmpfs the
same program finds thousands. So a torn tail after a kill on f3 would be a finding, not a case to
expect; the volume then stays refused until an operator repairs it, and the export answers IO.

## The reasons that the daemon tells

Before it acts on one of these, the daemon writes `{"no_restart":"<reason>"}`, once, into the pipe that
carried its ready line. A pipe outlives its writer and needs no disk. **This list is complete;** a new
way to refuse must be added here and to the tests.

| Reason, only in memory | Told in |
|---|---|
| Volume blocked: failed append, sync, read-back or apply; authority check; completion | `fsservice` `setState` |
| **The store stopped:** a commit in the background failed (sync of the data, index, read-back), or an index read. Nobody waits for that commit, so before the review of slice 2 it showed only in the next command | `storeStopped`, before the store refuses its first call (`Store.OnStop`) |
| Volume blocked by the background pass (index, payload) or the check of the journal's prefix. **These two never call `setState`** | `stopFor`. The pass tells before the store itself blocks |
| SIGUSR1, or a front end that did not close | `stopFor` |
| The claim is another's, seen while serving, also if the mark cannot be written | `csihost` `doubt`, before the export is withdrawn |
| **The same at the daemon's first look.** The ready line comes before that look, so this daemon may never have served the stage | `withhold`, before the mark |
| The CSI record store failed | `noteFailed` |
| **A panic in the CSI part,** which the daemon survives | `contain` |
| **It got SIGTERM: told at once, before anything else, and never restarted.** Else `kill`, then `kill -9` during a long close, looks like a kill from outside | `daemoncli` `wait` |

Not reasons: a claim that is free, missing, older or unreadable (JUKEBOX; the living daemon would serve
again too, and the supervisor's own look decides); a lost listener (a restart cures it); the duplicate
cache; SIGUSR2. Left over: a SIGKILL within milliseconds of the SIGTERM, before the daemon ran.

## Wait or IO

"Wait" means the one restart. All rows must hold; the first that does not decides for IO.

| Condition | Else IO at once because |
|---|---|
| Ended by a SIGKILL that this supervisor did not send | Panic, SIGSEGV, exit 1: the daemon's own fault. Exit 0, SIGTERM: somebody wanted it to end |
| It was ready and not being ended; its last answer was good and no question overdue | A start that fails would fail again; a hang points at a disk |
| It told no reason, and the pipe was read to its end within 1 s | Above. A pipe that stays open leaves that unknown |
| Exactly one stage, `staged`, without the mark | A refused stage is never served again. Any other state serves nobody |
| No automatic restart is spent, and this one is on disk | A loop of crashes |
| The configuration, the `nfs_csi` file, the certificates and keys they name, and the program are those that the killed daemon was started with | An operator prepared something for the next SIGHUP. `trim` for example cannot be taken back once a daemon has run with it |
| The [checks before a start](../spec/CSI-supervisor.md#what-it-does) pass, so nobody else has the volume | **An unknown writer**, a missing pool, a broken file, or a `view` or `read_only` that was [changed too early](../spec/CSI-views.md#read-only-views) |
| `nfs_ready_timeout_ms` is at most 120 s | Who set it higher has a slow recovery, which the deadline would end after the full wait |
| Every part of the volume is on ZFS with `failmode=wait` | [A failed sync](#a-sync-that-fails-while-the-kill-lands) could go unseen |
| The claim store answers within 10 s and the claim names exactly this stage | **A lost claim**, or a store that is down: a daemon would answer JUKEBOX for as long as that lasts |
| The new daemon recovers the volume, is ready and serves before the deadline | **A store that is not proven whole**, or JUKEBOX without end (task `565`) |

**One deadline.** From the kill on (the moment that the killed daemon was reaped), whatever step it is
in, the supervisor gives the new daemon **120 s until it is ready and serves**. "Serves" is the daemon's
own word on its admin socket (`answer`), asked every second: ready alone may mean JUKEBOX. If it
answers IO itself, it is ended at once, unless the node has ended the stage meanwhile: then nobody
waits, and it stays as a healthy daemon without a stage. Then it ends it, which takes at most **70 s** (30 s to
SIGQUIT, 30 s to SIGKILL, 10 s for the volume's lock), and answers IO: 190 s at worst. The guest sees
that IO up to one connection attempt later. Usually it is the time of a planned restart. As today,
only a daemon that survives SIGKILL has no bound: it still has the volume.

**Why no JUKEBOX from the supervisor.** It must give up the port before the start anyway, and a
JUKEBOX that no daemon stands behind is one more state that must end by itself.

## A sync that fails while the kill lands

A process that gets SIGKILL during a sync stays in the kernel until the sync is over. If it fails, nobody
is left to tell, for the whole length of the sync: up to about 100 s before the supervisor says
`hung`. A page-cache file system then takes the lost pages for clean. The next daemon reads them, syncs
"successfully" and confirms data that is not on the disk. The review showed that on ext4: 0 of 4194304
bytes were left after the cache was gone. **So an answered `fsync` could be lost.**

[Local-io](../spec/Local-io.md), "Assumed storage contract", already excludes it: ZFS with
`failmode=wait`. There a failed write suspends the pool, the sync does not return, and SIGKILL does not
end the daemon, so nothing answers, as today. **The supervisor checks that** for each directory of the
volume (`statfs`, `zpool get failmode`) and refuses the restart otherwise, and on every system but
FreeBSD. SIGHUP has the same gap, but there a person decides.

## Out of memory

The kernel kills the process that uses most, so a leak in the daemon is a likely cause. A loop is excluded
by the one restart. But memory may still be short: the recovery reads the whole journal.

| Written before the kill, `trim` off | Peak while serving | Peak after the restart | Guest without an answer |
|---|---|---|---|
| 30 MiB | 171 MiB | 178 MiB | 1.6 s |
| 180 MiB | 803 MiB | 839 MiB | 9.5 s |

One run each on Linux with a volume of 64 MiB, in a test process, so only the relation counts:
**the recovery needs about as much as the daemon had, 4 % more.** If that is not there, the restart
fails, or the kernel takes a neighbour: another export's daemon, the guest, or this supervisor, and
then nobody answers. So both service files protect the supervisor (`OOMScoreAdjust`, `protect(1)`),
and it starts the daemon with the normal value, which it would inherit otherwise.

The log names where to look for the killer: `dmesg` or `journalctl -k`; `/var/log/messages` on FreeBSD.

## What the Linux client does

Read in the source of [Linux v5.14](https://github.com/torvalds/linux/tree/v5.14), the base of Rocky 9's
kernel, without Red Hat's many changes, and checked by the review. "Seen" is a run of our own.

| Situation | Behaviour |
|---|---|
| JUKEBOX, `hard` or `soft` | Repeats the call every 5 s without a limit. Seen: [r8](../lab/results/20261223-nfs7-r8/README.md) |
| Nobody listens | `hard` tries without end, `soft` gives an error in the end |
| Nobody listens, then a daemon does | For a refused connection a fixed 3 s between tries, no doubling: expect about 3 s, 60 s at worst (`xs_tcp_default_timeout`, not `timeo`). **Measured:** 0.6 to 2.6 s, 24 times, after gaps of 5 to 300 s |
| IO for a WRITE | The page is dropped. The next `fsync` or `close` reports it, once: `close` does not see what an `fsync` has reported. Seen: r8 |
| `fsync` or `close` while it waits | The wait for a page cannot be killed; the wait for the COMMIT after it can |
| WRITE done, COMMIT missing | Sent again to the new daemon, whose write verifier differs |
| `umount` while it waits | Writes the dirty pages first, so it blocks (source not checked). The [driver](../spec/CSI.md#unmounting-bounded-retry-never-forced) does not begin one while nothing answers |
| `umount` after the restart (G8) | May answer `EBUSY` for some seconds, 15 s are allowed; the new daemon must report the last stop as `killed` ([NFS3](../NFS3-result.md#44-gate-g8-rule-observer-decisions-2026-12-17)) |

**What is lost today:** a program that ignores the result of `close` loses data without a sign, and its
file can have holes. That is the strongest reason for the change.

## A call that is sent again

Between the kill and the restart the guest's calls wait: nothing listens, so its connection is reset
or refused, and it tries again. A call that ran, but whose answer the kill took, comes a second time to a
daemon that does not know it: the duplicate cache was only in memory. Every NFSv3 server has this limit;
without the restart the guest gets IO there. `TestRestartRepeatedCalls` sends each
form of CREATE, MKDIR and REMOVE across a real kill; the other rows follow from the protocol and the code:

| Call | The second time | What a program sees |
|---|---|---|
| WRITE | The same bytes again | Nothing |
| CREATE EXCLUSIVE, which Linux sends for `O_EXCL` | The same file: its verifier came with it, in one journal frame, so no kill leaves the file without it (`TestExclusiveCreateKilledAtEveryStep`). A file that a server before task 8m5 left so gets "exists", as before. Another verifier gets "exists" | Nothing: `O_EXCL` stays exact, also for lock files |
| CREATE UNCHECKED, for `O_CREAT` without `O_EXCL` | The same file | Nothing: Linux v5.14 (mainline source) never empties a file with this call |
| SETATTR with size 0, which it sends for `O_TRUNC` on an existing file | Emptied again | What **another** process of the guest wrote to it between the two is lost. The program itself has not written yet: its `open` has not returned |
| CREATE GUARDED | "exists" | Linux sends it only to a server without EXCLUSIVE, so not here |
| MKDIR, SYMLINK, LINK | "exists" | An error although it worked |
| REMOVE, RMDIR, RENAME | "no such file" | The same. If somebody made the name anew between the two, the new one goes |

If the kill came before the call was durable, the second one is simply the first.

## What the automatic restart needs (slice 2, built: `supervise_restart.go`)

1. **Evidence before the start.** `killed.json` in the `nfs_csi` directory: verdict with reason, stage,
   time; PID and wait status only for people. Written and synced first. If that fails: IO. What
   cannot be read or is not understood counts as spent.
2. **One, not a rate.** While it says that a restart was made, there is no second one, whatever time
   has passed: that bounds a deadly call and a slow leak without a clock.
3. **Armed again by an operator only:** a SIGHUP removes the file once its daemon serves. If no stage is
   recorded there is no guest to serve: then a good answer of that daemon is enough, or the alarm could not
   be ended after an unstage. While a stage is recorded that is not served, or the records cannot
   be read, the file stays, and the next answer is looked at again.
4. **A "no" lasts too:** a new supervisor that finds one refuses until SIGHUP. Without the key it starts
   the daemon, as before. The "no" is written after the export answers IO, and tried again every
   second until it is there. Only a supervisor that is killed before that leaves none.
5. **The same way as every start:** `prepare`, the stop file `killed`, the claim, the child. No host API
   meanwhile, and a stop stays refused.
6. **What runs is what was checked.** The daemon reads the files itself, a moment after the last look. So
   it gets a SHA-256 over the values, certificates and keys that were checked, and refuses **before it
   opens the volume** if what it read differs. The ready line of every daemon under the key says
   what it read: if a file changed during an operator's start, that start goes on, but no kill is followed
   by a restart. The program is compared directly before and directly after the start; if it is
   another one then, it gets SIGKILL at once. Each look has 10 s: if the disk hangs, signals and the
   deadline wait no longer than that, it is not known what runs, and that is ended too. **Left over:** in that
   moment a replaced program could have run, usually for less than its own start takes, but up to those
   10 s; and a file that is replaced and put back between the two looks. The start itself (`exec`)
   reads the same disk and has no bound, as in every start.
7. **SIGUSR1 ends it.** Until the new daemon serves, an operator's SIGUSR1 ends it, and the export
   answers IO. One that comes during the decision does the same as soon as the daemon was started.
   `killed.json` names SIGUSR1, whatever that daemon was doing. If it was being ended already, or an
   operator's start failed after an ignored one, the reason says that SIGUSR1 came meanwhile. **Not named**
   there: a SIGUSR1 that comes during a decision that is a no, or before a start that then fails. There is no
   daemon to end, the export answers IO all the same, and the reason in the file is the true one. The log
   says that SIGUSR1 changed nothing.
8. A daemon that is not its own child and ends gives IO, as today (`takeRecords`). `Restart=no` stays.

## Exclusivity

**The restart gives this host no right that its living daemon did not have a moment before.** That daemon
served stage `s`, or has told that it did not. The new one serves `s` only if the claim names
`s`, read twice: by the supervisor, and by the daemon in `Readopt`, which decides.

| Case | Outcome |
|---|---|
| Two daemons, or a daemon beside refuse-all | Excluded as today: reaped first, the records' lock, the volume's lock, one listener per port |
| The claim passed to another worker unseen | The claim is read: IO. Better than without a kill |
| The same, and the operator restored the old claim before the kill | Serves `s`, as the living daemon did. The [rule for the operator](../spec/CSI-records.md) forbids that restore |
| IO because of the claim, then the claim names `s` again | The mark: IO. If it could not be written, the daemon has told: IO. **This is why the pipe is needed** |
| The guest rebooted in the gap | As in a planned restart: the old boot's stage blocks a new `Stage` |
| The supervisor is killed too | The next one starts the daemon, as today. No automatic restart is left |
| Something changes between the decision and the start: another process opens the volume, a file is edited | The checks run again directly before the start: IO, and the evidence becomes a "no". After them the new daemon's own locks decide, and its comparison with what was checked |

## What an operator sees

One log line at the kill, state `starting` with the reason, then `serving`; IO names why there was no
restart. The rule [`HomelabFSDaemonKilled`](../spec/CSI-supervisor.md#alarms), `page`, fires because a restart
that works must not hide the crash. It needs `--textfile` and is installed nowhere; the log and
`killed.json` show the kill in any case.
Then: find the cause, look at `killed.json`, SIGHUP. To make the export answer IO by hand, use SIGUSR1.

## Slices and red tests

**Slice 1, built: the verdict, in the log only.** It is a commit, not a waiting period: no kills will
come where nothing is deployed. Its tests:
the verdict table, a last word written 100 times just before a SIGKILL, every way to block told
before anybody can see it, an open pipe, real daemons killed under a stage, and the key off.

**Slice 2, built: [the restart](../spec/CSI-supervisor.md#one-restart-after-a-kill).** The decision now comes
before refuse-all listens, or the guest would get IO first. So with the key a kill that is not
followed by a restart gives IO some milliseconds later than without it, and up to 51 s later if
disks or the claim store hang; any other end gives it at once. Tests: a real daemon killed under a stage, and a repeating guest never gets
IO; killed again, also under a new supervisor, IO and no third daemon, until SIGHUP; each row of "Wait
or IO" gives IO and no start; `killed.json` cannot be written, damaged volume, ready too late, ready but
never serving: IO within the deadline; another process takes the volume in the gap.

**Slice 3, built: the alarm.** A series of its own, `homelabfs_supervisor_restart_spent`, because the state
cannot carry it: it is `serving` again. It is 1 from the moment the restart is on disk until
SIGHUP allows the next one (3. above). `killed.json` carries it
over a new supervisor, behind a later refusal by the field `spent`; no decision reads that field. A
new supervisor looks for it at once, and again before its first daemon, so one bad look does not lose it. A
supervisor that cannot read the file refuses, which has its own alarm. Default taken: no page after an accepted
stop, but again once a supervisor runs. Tests: real daemons and supervisors killed in turn, `promtool`
for the rule, and the metrics bridge rejects a daemon's reply with the series.

**Real mounts: what Rocky must prove**, with `hard,timeo=600,retrans=2`. The steps are in the
[gate's run sheet](../lab/Guest-gate-run.md#addition-mc5-one-restart-after-a-kill), not run on the lab. On a local pair of
VMs with the real kernels [M1 to M6, M4a and M8 passed](../lab/results/20261226-restart-pair-r2/README.md) on 2026-12-26, and M7 [with k3s](../lab/results/20261229-csi-probe/about.txt) on 2026-12-29. The key stays
off. The tests here use a client of their own, not a kernel mount.

1. The time from "listens again" to the first call, with the daemon away for 5, 30, 120 and 300 s.
2. A writer without `fsync` keeps every byte through a kill; one with `fsync` gets success, no error.
3. `umount` after a kill within 15 s (G8's open condition for `hard` on 5.14).
4. A pod whose liveness probe reads the mount, through a gap of the full limit: what kubelet does, and
   that the pod ends by itself afterwards.
5. A second volume on the node, written meanwhile: how much it slows down.
6. A guest that shuts down in the gap: that it ends, and when.

## What came to main since the design (looked at before slice 2)

| Change | Does the design still fit |
|---|---|
| `rc5`, the key `trim` | Yes, with one new condition. A start with it recovers from the kept workspace, as after any crash; it leaves no reason in memory that is not told. But a changed key would have been taken over by a restart that nobody asked for, and dropped frames do not come back. Hence "the same configuration", and for the same reason the same program |
| The admin socket of a killed daemon | Yes. `prepare` removes it only under both locks and if nothing listens there, as for SIGHUP |
| `wc5`, stages that are ending | Yes: the condition is one stage, `staged`, without the mark |
| `zb5`, `view` and `read_only` | Yes: the check before a start compares them with the stage |
| `gc5`, the undo of a failed journal write | Yes. The failed write blocks the volume, which is told. An undo that hangs keeps the process, so nothing is started. Half a frame on the disk is refused by the next start: IO |
| `9c5`, the repair of a torn tail | Yes: it holds the volume's lock, so there is no restart beside it |

## Defaults taken, and open

- **Unreachable claim store: IO.** Waiting would be kinder but has no end that this host controls.
- **Armed by SIGHUP, not by time.** After a forgotten first kill the second gives IO.
- **Several stages:** one daemon has one view today. With more (D8), each needs its own verdict.
- **The key's name stays** `nfs_restart_after_kill`: slice 1 only logged under it, and it is set nowhere.
- **A renewed certificate counts as a change:** the daemon reads it only at its start. So after a renewal
  send SIGHUP, or the next kill gives IO.
- **Tried on FreeBSD 15.1 in a VM:** `zpool get failmode` as the supervisor calls it, which also
  refuses UFS and devfs, and `protect -p`, which covers the supervisor and no later child.
- **Also seen there, 2026-12-26:** in a plain jail `zpool` does not find the pool, so every restart is refused. That is the
  safe side; [what the jail needs](../lab/Restart-pair.md#a-jail-and-its-pool) is not checked before a kill.
- **Not known:** both memory peaks on FreeBSD. M1 to M8 have a
  [run sheet for a local pair](../lab/Restart-pair.md), run on 2026-12-26: [r2 passed](../lab/results/20261226-restart-pair-r2/README.md).
  M7 [passed with k3s](../lab/results/20261229-csi-probe/about.txt). K2, kills inside a call, [passed on emulated pairs](../lab/results/20261229-restart-pair-k2/README.md). What is due before the key is in the [review](../reviews/20261226-mc5-pair-evidence.md), task `8m5`.
