# Restart after a kill of the storage daemon (task mc5)

> **What:** facts and a design, no code: when the guest may wait instead of getting
> `NFS3ERR_IO` after the daemon of `nfs-supervise` was killed (summary; the text below
> decides). **When:** before building it, or for the review of its exclusivity.
> **Sections:** recommendation, what the documents say, what the supervisor knows, wait or
> IO, the Linux client, what a restart needs, exclusivity, what an operator sees, slices
> and red tests, open.

Extends the [CSI export supervisor](../spec/CSI-supervisor.md). Terms: *stage*, *claim* and
*mark* as in [CSI records](../spec/CSI-records.md); the mark is task `fc5`, not on main yet.

## Recommendation

**The supervisor starts the daemon again by itself, once, and only after a SIGKILL that came
from outside.** Every other end stays `NFS3ERR_IO` at once, as today. Until the new daemon
answers, nobody does, exactly as in a planned restart: a hard mount waits. The supervisor
itself never answers JUKEBOX. If the new daemon does not serve in time, or is killed again,
the export answers IO until an operator acts.

- Off by default: key `nfs_restart_after_kill` in the main file, read by supervisor and daemon.
- It needs `fc5` merged first: without the mark, a restart can serve a stage that got IO.
- First slice: only the verdict. The supervisor finds out and reports whether it *would*
  restart, and still answers IO.

Why SIGKILL alone: it is what the kernel sends when memory runs out and what a person sends
from outside. It says nothing bad about the daemon's own state. A panic, a fatal signal or an
exit does: there the daemon itself found, or was, the fault.

## What the documents say already

| Where | What |
|---|---|
| [Supervisor](../spec/CSI-supervisor.md#what-it-does), "Why not restart at once after a crash" | The gap would be shorter and the guest would keep its unwritten pages. But a daemon that died has shown that something is wrong, and a loop of crashes would let writes through between them. Default taken: refuse, tell, let an operator decide |
| [CSI](../spec/CSI.md#restart-handling-k01k05), K01 | Crash: IO until SIGHUP. Planned restart: the mounts wait, no IO |
| [NFS7 window plan](../lab/NFS7-window-plan.md#5-665s-guard-adapted-to-hard-mounts-on-rocky), §5.3 | No daemon at all: refuse-all at once. The rule was made for a test window, where a hang costs more than the data |
| [NFS guest path](../NFS-guest-path.md) | `hard` was chosen for "no silent I/O errors on a short outage". Gate G8: I/O waits, then continues **or fails clearly**. A state that cannot end by itself must not be JUKEBOX (task `565`) |
| [Direction](../Direction.md) | Nothing about IO after a crash. It asks for small steps, wiring off by default, and no use on shared hosts before gate `b55` |

Both objections stand and shape the design: "something is wrong" limits it to SIGKILL, "a
loop of crashes" to one restart.

## What the supervisor knows at the moment of a kill

| Fact | Known | From |
|---|---|---|
| Nothing of the daemon is left: no thread, listener or lock | Yes | `Wait` has returned; then it takes the records' lock |
| How it ended | Yes | Wait status: a signal, or an exit code (a Go panic exits with 2) |
| Who sent SIGKILL | Only whether it did so itself | The kernel does not tell; out of memory is in the system log |
| It was ready; it was being ended; it seemed hung | Yes | Its own state |
| The stage, its state, its mark | Yes | The records, final under the lock |
| Whether the claim still names the stage | **No** | It must ask the claim store |
| Whether the export gave IO because of the claim | Up to 10 s old | The questions of every 10 s; after `fc5` also the mark, unless it could not be written |
| Whether the volume was blocked for good (a failed write or sync, SIGUSR1) | **No** | Only in the daemon's memory. A new daemon forgets it and serves |
| Whether the volume is whole | **No** | Only the new daemon's recovery finds out, before its ready line |

**The two dangerous gaps are states that exist only in the daemon's memory.** They have one
solution: the daemon tells the supervisor *before* it acts on them, through the pipe that
already carries its ready line. What was written into a pipe outlives the writer and needs no
disk. So the line arrives even if the reason is a full or failed disk.

SIGKILL keeps the host's page cache. So for the volume it is milder than a power cut: every
completed write of the daemon is still there for the recovery. The
[crash harness](Storage-crash-harness.md) kills at named points and compares after reopening.

## Wait or IO

"Wait" means the one restart. All rows must hold; the first that does not decides for IO.

| Condition | Else IO at once because |
|---|---|
| Ended by SIGKILL that this supervisor did not send | Panic, SIGSEGV, SIGBUS, SIGABRT, exit 1: the daemon's own fault. Exit 0 or SIGTERM: somebody wanted it to end |
| It was ready, was not being ended and was not `hung` | A start that fails would fail again; a hang points at a disk |
| It has told no reason against a restart, and the pipe was read to its end within 1 s | Blocked volume, SIGUSR1, a claim in doubt, a failed record store or a panic in the CSI part. A pipe that stays open leaves that unknown |
| Exactly one stage, `staged`, without the mark | `fc5`: a refused stage is never served again. Any other state serves nobody. No stage: nothing waits |
| No automatic restart is spent (below), and this one is on disk | A loop of crashes |
| The [checks before a start](../spec/CSI-supervisor.md#what-it-does) pass, so nobody else has the volume | **An unknown writer**, a missing pool, a broken file. If another process has the locks, the supervisor answers nothing, as today |
| The claim store answers within 10 s and the claim names exactly this stage | **A lost claim**: another worker's, free, missing, older or damaged. An unreachable store too: a daemon would answer JUKEBOX for as long as that lasts |
| The new daemon recovers the volume and is ready in time | **A store that is not proven whole** |
| It serves within 60 s of its ready line | JUKEBOX without end is what task `565` forbids |

The last two are found out after the restart has begun: the guest has waited, and then gets IO.

**How long at most.** Each number is a limit that exists today or is named here:

| Step | At most |
|---|---|
| Read the pipe; write the evidence; the checks; the stop file; the claim | 1 s + 4 × 10 s |
| The daemon starts: the smaller of 2 min and `nfs_ready_timeout_ms` | 120 s |
| Ready, but the export does not serve (the daemon answers JUKEBOX) | 60 s |
| The daemon is ended and the volume's lock looked at | 70 s |
| **Sum: then IO** | **291 s, about 5 min** |

Usually it is the time of a planned restart. As today, only a daemon that survives SIGKILL has no
bound: it still has the volume, so nothing may answer.

**Why the supervisor does not answer JUKEBOX.** It would have to give up the port before the
start anyway, so the silent part stays. It could only cover the steps before the
start, 41 s at most, and those only take long if a disk or the claim store hangs. And a JUKEBOX that no daemon stands behind is one
more state that must end by itself. Against that stands one disadvantage, below: the
client's reconnection delay.

## What the Linux client does

Read in the source of [Linux v5.14](https://github.com/torvalds/linux/tree/v5.14), the base of
Rocky 9's kernel, without Red Hat's changes. "Seen" is a run in our own records.

| Situation | Behaviour | Basis |
|---|---|---|
| JUKEBOX | Repeats the call every 5 s without a limit | `nfs3_rpc_wrapper`, `nfs3_async_handle_jukebox`. Seen: [r8](../lab/results/20261223-nfs7-r8/README.md), 133 s until the drill ended it |
| JUKEBOX, `soft` mount | The same: neither function looks at the option. `soft` limits only a missing answer | As above |
| Nobody listens, `hard` | Goes on trying without end; a `soft` mount gives an error in the end | [Profile](../NFS6-result.md#2-chosen-profile); the source only from a summary |
| Nobody listens, then a daemon does | Tries to connect after 3 s, then doubles the delay up to a limit. We did not find the limit for certain; about 60 s with `timeo=600` is likely | `xprt_reconnect_backoff`. **To measure**: it adds to the gap |
| IO for a WRITE | The page is dropped, not kept for another try. The error is reported by the next `fsync` or `close` of the file | `nfs_write_completion`, `nfs_file_fsync`, `nfs_file_flush`. Seen: r8, writer gets EIO |
| `fsync` or `close` while it waits | Waits for the page. SIGKILL does not end this wait (the exact sleep state only from a summary) | `file_write_and_wait_range` |
| A pod that ends while it waits | A call that waits between two tries can be killed; a process that waits for a page cannot. It stays until the export answers, then ends by itself. The pod is `Terminating` meanwhile | As above; the pod part is a conclusion, not seen |
| `umount` while it waits | Writes the dirty pages first, so it blocks. The [driver](../spec/CSI.md#unmounting-bounded-retry-never-forced) does not begin one while the export answers JUKEBOX or nothing | `generic_shutdown_super` |
| `umount` after the restart (G8) | After a kill it may answer `EBUSY` for some seconds; up to 15 s are allowed. The new daemon therefore must report the last stop as `killed` | [NFS3 result](../NFS3-result.md#44-gate-g8-rule-observer-decisions-2026-12-17): 2 of 20, on 7.3.4 |

**What is lost today:** a program that calls `fsync` learns of it. One that ignores the result
of `close` loses data without a sign, and its file can have holes where the dropped pages
were. That is the strongest reason for the change.

**What a wait costs: calls that ran, but whose answer was lost.** The client repeats them, and
the new daemon does not know them: its duplicate cache was in memory. Then REMOVE, RMDIR and
RENAME can answer "no such file", MKDIR, LINK and SYMLINK "exists", although they worked.
WRITE and exclusive CREATE are safe to repeat. Every NFSv3 server has this limit after a
crash ([NFS3](../NFS3-result.md)); today the guest gets IO for such a call, which is as
unclear. A planned restart hardly has it, since a clean stop finishes its calls.

## What the automatic restart needs

1. **Evidence before the start.** `killed.json` in the `nfs_csi` directory: time, PID, wait
   status, stage, verdict with reason. Written and synced first. If that fails: IO.
2. **One, not a rate.** While `killed.json` says that a restart was made, there is no second one,
   whatever time has passed. A call that kills the daemon each time comes back at once
   with the client's repetition; a slow memory leak kills it once a day. One restart
   bounds both without a clock.
3. **Armed again by an operator only:** a SIGHUP whose daemon then serves removes the file. A
   new supervisor process reads it and does not arm.
4. **The same way as every start:** `prepare` (records' lock, checks, volume's lock, stale
   socket), the stop file `killed`, then the claim, then the child. No second path to a
   daemon.
5. **No host API meanwhile,** as in a planned restart; it belongs to the daemon again after.
6. **A stop stays refused:** SIGTERM to the supervisor in the gap is answered as during any
   start. A supervisor that already accepted a stop starts nothing. A host shutdown sends SIGTERM
   first, so the daemon exits by itself and is not restarted.
7. **Never the supervisor itself:** `Restart=no` stays. Its restart would forget what the
   pipe said.

## Exclusivity

The argument for the review: **the restart gives this host no right that its living daemon did
not have a moment before.** The daemon served stage `s` until the kill. The new one serves `s`
only if the claim names `s`, now read twice: by the supervisor, and by the daemon in `Readopt`.

| Case | Outcome |
|---|---|
| Two daemons, or a daemon beside refuse-all | Excluded as today: reaped first, the records' lock, the volume's lock, one listener per port. The restart uses them unchanged |
| The claim passed to another worker while this daemon served (a lost key was provisioned anew) | The daemon had not looked and still served. Now the claim is read: IO. Better than without a kill |
| The same, and the operator restored the old claim before the kill | The restart serves `s`, and so did the daemon without a kill. Not made worse; the [rule for the operator](../spec/CSI-records.md) forbids that restore |
| The export gave IO because of the claim, then the claim names `s` again | The mark (`fc5`): IO |
| The same, but the mark could not be written | The daemon has told before it withdrew the export: IO. **This case is why the pipe is needed** |
| The claim changes between the supervisor's look and the daemon's | The daemon's look decides; IO or JUKEBOX, and then the 60 s |
| The guest rebooted in the gap | As in a planned restart. The export cannot tell the boots apart; the node service keeps the new one from mounting until a `Stage` of its own, which the old boot's stage blocks |
| Old packets of the guest | The old connections died with the process. What comes on a new one is this guest's repetition, under the stage it still has |
| The supervisor is killed between evidence and start | The next one starts the daemon, as today after any end of a supervisor. No automatic restart is left |

**Left over:** a kill in the instant between a failed sync in the daemon and its line in the
pipe. The guest had no answer yet. The recovery may read data from the page cache that is
not on the disk. The operator's SIGHUP has the same gap today.

## What an operator sees

| Moment | Sign |
|---|---|
| Kill, restart allowed | State `starting` with `reason` "killed from outside; the one automatic restart", then `serving`. Log, as an error, every minute until SIGHUP: "THE DAEMON WAS KILLED at T and restarted by itself; a second kill gives the guest NFS3ERR_IO. Find out who killed it (out of memory?), then SIGHUP" |
| Kill, not allowed | `refusing` as today; `reason` now also says why there was no restart |
| Restart failed | `refusing`, with both reasons |
| Alarm | New series `homelabfs_supervisor_restart_spent` (0 or 1) and rule `HomelabFSDaemonKilled`, `page`: a restart that works must not hide the crash |

What to do: find the cause, look at `killed.json`, then SIGHUP. That is a planned restart: the
guest waits shortly and gets no IO. `kill -9` by hand no longer stops the export if the key is on;
to make it answer IO, use SIGUSR1 as today.

## Slices and red tests

**Slice 1: the verdict only.** With the key on, the daemon writes at most one more line,
`{"no_restart":"<reason>"}`, before it blocks the volume, withdraws the export because of the claim, or
loses the record store. After a kill the supervisor reads the pipe to its end and
writes `killed.json` and the log line "would restart" or "would not, because …". The guest gets
IO as before, and not later: refuse-all listens first. Real kills then show whether the verdict is
right, before anything depends on it.

| Red test | Fails today because |
|---|---|
| Verdict table: each wait status, not ready, ending, hung, told, no stage, closing, marked, spent | There is no verdict |
| A fake daemon writes its line and is killed at once, 200 times: the verdict always knows it | The supervisor drops everything after the first line |
| Blocked volume, SIGUSR1, and a mark that cannot be written: the line is in the pipe before the first changed answer | No line |
| A process that keeps the pipe open: "would not" after 1 s, and IO is not delayed | – |
| Key off: the same output, states and files as before; `TestSuperviseKilledDaemon` unchanged | Guards the default path |

**Slice 2: the restart**, after `fc5` and slice 1.

| Red test | Fails today because |
|---|---|
| Real daemon killed under a stage: a repeating guest never gets IO, same stage, new PID, last stop `killed` | IO at once |
| Killed again, also after a new supervisor: IO, no third daemon. After SIGHUP it is armed again | No restart |
| Claim of another worker, free, missing, older, unreachable: IO, and no daemon was started | Guard: remove the look and it turns red |
| Panic, SIGSEGV, exit 0, SIGTERM, SIGUSR1 then kill, hung then kill, marked stage: IO, no start | Guard for each condition |
| `killed.json` cannot be written; damaged volume; ready too late; ready but never serving: IO within the limit | Guard |
| Another process takes the volume in the gap: no start, no answer | Guard |

**Slice 3: series, rule and rule test; then real mounts.** On Linux, a real NFS mount: a writer
without `fsync` through a kill keeps every byte; the gap is measured with the daemon away for 5, 30
and 120 s; `umount` within 15 s. On Rocky it belongs to the guest gate `b55` (G3, G8 killed)
under its own reviewed fill. The key stays off until then.

## Defaults taken, and open

- **Only SIGKILL.** A panic loses the guest's pages as today. Widening it needs an argument for
  each kind of panic, and there is none yet.
- **Unreachable claim store: IO,** although the claim very likely still stands. Waiting would be
  kinder to the guest, but has no end that this host controls.
- **Armed by SIGHUP, not by time.** The price: after a forgotten first kill the second gives IO.
- **Several stages:** one daemon has one view today. With more (D8), each needs its own verdict.
- **Not known:** the client's largest reconnection delay; Rocky's own kernel changes; how kubelet
  acts on a pod whose probe fails while its I/O waits up to 5 min.
