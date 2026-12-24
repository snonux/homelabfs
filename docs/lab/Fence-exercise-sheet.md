# Fence exercise on f3: run-sheet (7b5)

> **Summary (not normative; the text below decides).** What: the commands,
> expected output and STOP rules for the isolated fence exercise with
> `hfs-test0`, and a separate test of the broker's file store on f3's ZFS.
> When: for the review of this fill, then for the run. Sections: 1 rules and
> defaults; 2 before the window, with the list to compare by eye (2.5); 3 the
> window; 4 after it; 5 if something stops: is Rocky down (5.1), "who tells the
> operator" (5.2), the signals and how to end `finish` (5.3); 6 facts only f3
> can answer; 7 fakes; 8 evidence; 9 store on FreeBSD.

Status: **passed on 2026-12-23** as [r2](results/20261223-fence-r2/README.md); r1 stopped at `facts`.
The exercise is not a fence proof. Background: [runbook](Fence-exercise.md),
[Lab operations](../Lab-operations.md), [replication](../Lab-replication.md).

## 1. Rules and defaults

- One run at a time, and not together with the a55 window. Nobody else uses
  Rocky, the guests or f3's VMs meanwhile.
- **Order with the broker store:** run this exercise and its `uninstall`
  (4.2) before the [lb5 store](Fence-store.md) is ever installed. Both use
  `/var/db/homelabfs-fence`: with the store there, `facts` says `BAD` and the
  install refuses; the other way round, the store's mount hides the helper.
- **One driver at a time.** Every step but `plan` and `owed` first takes a lock
  on `$HOME/.hfs-fence.lock`, for all runs and checkouts of this user, and is
  refused with `another driver holds` while one lives. The kernel drops the
  lock with its last holder, so a dead driver leaves none. It does not reach
  another user or workstation: use one. A refused step writes neither into the lock file nor into a log. A read-only home: `finish` still runs alone.
  NFS7 windows and guest gates take the same lock (vc5), refuse to open while a run owes, and owe what their journal shows done and not undone (Rocky stopped, a switch, an export, a guest change), whatever their line says; `owed` names the one way out that works then.
- **No new window while a run owes a finish.** A run owes one if its `state` has
  a `window` line and no `finish passed` after it, unless it was closed by hand
  (end of 5.1). What is missing, damaged or older than its journal or the lock
  file counts as owing. `facts`, `finish` and refusals name it: `OWES FINISH`.
- Rocky and a guest never run together. Rocky is stopped with `vm stop` only,
  and never forced. If it is not down after `vms.sh`'s 120 s, the exercise is
  cancelled: no guest starts, and no second stop is sent.
- Every path ends in `finish`: no guest left, then Rocky started and checked.
  If a guest does not stop gracefully, Rocky **stays down** and Paul is told.
- f2 is never contacted. The scripts neither pause nor configure replication;
  they only read its status, and wait while a transfer runs.
- iormesh VMs and its files are only looked at. One running VM of theirs is a
  STOP, also for Rocky's restart.
- The run's key and binary live in `$HOME/hfs-RUN`, never in the evidence.

Defaults chosen, for the reviewer:

| Choice | Value | Why |
|---|---|---|
| Guests | `hfs-test0` only, four boots | the task card; the runbook's "each guest once" is not done |
| Order | clean stop first | the riskier cases need a proven normal one |
| Install | before Rocky's stop | key, forced command and digest are proven while nothing is disturbed |
| End of a dry run | `RESULT DRY RUN STEP: nothing was done`, exit 3 | never `RESULT PASS`, never 0: neither a person nor a script can take it for done |
| `vm list` limit | 1.5 s | `arm` calls it four times and fails at about 2 s a call |
| Last look at f3's processes | at most 60 s before Rocky's stop is asked for, else cancelled | a session that names Rocky or a guest can be opened at any time and bars the restart |
| Last new case | 45 min after Rocky's stop | bounds Rocky's downtime |
| Lost connection | the runner's own `ssh` children are killed for 40 s | no firewall change on any host |
| Rocky's kernel | must be the default kernel already | this run is not also a kernel change |
| Memory after Rocky's stop | free pages + ARC above its floor + what Rocky's bhyve holds (its RSS, or its largest memory object if that is more), at least 13 GiB | what Rocky really holds, not its configured 12 GiB; inactive pages may be Rocky's and are left out, so none counts twice; an unread value refuses |
| One remote call | dead line: about 15 s; else cut after 150 s, `vms.sh` after 300 s | set from outside: `vms.sh` and `nfs7-window.sh` belong to the a55 fill and are unchanged |
| A failing call in `finish` | repeated for up to 10 min (small checks 1 to 2 min) | f3 has a record of single timeouts; a second start of Rocky reads its state first |
| Key line without `from=` | as in the runbook | which address f3 sees is not known here, and a wrong one only locks the run out; `restrict` and the forced command are the limit |
| First unexpected result | no further case, go to `finish` | fail closed |

To change in `vms.sh` once the a55 window is over (not needed for this run):
give its `ssh -o BatchMode=yes f3` the options of its fault branch
(`ConnectTimeout=10`, `ServerAliveInterval=5`, `ServerAliveCountMax=2`), add a
`stop-guest0` that stops `hfs-test0` only, and let `start-rocky` name the guest
that makes it refuse. Then `ssh()` in `fence-window.sh` keeps only its timeout.

## 2. Before the window

Run everything on the workstation, in the reviewed checkout, in `tmux`, from
`bash`. The workstation must not sleep or shut down until `finish` has passed.
The last line and the exit code of a step:

| Last line | Exit | Meaning |
|---|---|---|
| `RESULT PASS STEP` | 0 | done |
| `RESULT DRY RUN STEP: nothing was done` | 3 | `install`, `window`, `finish` or `uninstall` without `--apply`; its checks passed |
| `RESULT DRY RUN STEP: nothing was done, and a check FAILED` | 1 | STOP |
| `RESULT STOP STEP` | 1 | STOP |
| `REFUSED ...`, or `OWES FINISH ...` after it | 2 | STOP; the step did not begin |

**Any other end is a STOP**, also a prompt without a `RESULT` line: do not go
on, keep the evidence, see section 5. An `OWES FINISH` line anywhere is a STOP
too: 5.1. Every step but `plan` writes its own log,
`docs/lab/results/YYYYMMDD-fence-rN/driver.log`; the terminal only shows it.

### 2.1 Build and plan

```bash
cd "$(git rev-parse --show-toplevel)"
git status --short
tools/lab/fence-window.sh owed
RUN=fence-$(date +%Y%m%d)-r1
go build -o /tmp/hfs-fence-build ./cmd/hfs-fence
tools/lab/fence-window.sh plan --run "$RUN" --bin /tmp/hfs-fence-build
```

Build after the last merge of `main`: lb5 changed `hfs-fence`. Expected:
`git status` prints nothing; `owed` says `NO RUN` or `NO RECORD` before this
user's first run ever, later `none of the N runs`; then one line
`plan .../plan.sha256sums sha256 HASH` (`plan` has no `RESULT` line). It makes
`docs/lab/results/YYYYMMDD-fence-rN/`. Every later step refuses if a tool, a
known-hosts file or the binary changed since, so **leave this checkout alone
until `finish` has passed**: no pull, no other branch. STOP if the commit is
not the reviewed one, or on `REFUSED`. A new attempt takes the next number.

### 2.2 Facts (read-only)

```bash
tools/lab/fence-window.sh facts --run "$RUN"
```

Rocky keeps running. Expected: twelve `PASS` lines, no `FAIL` or `BAD`, and
`RESULT PASS facts`: every fact on f3, upload right, VM states, swap 0, VNC
console, replication, no NFS7 pin, Rocky's baseline, LAN and boot units, the dry
run of Rocky's stop, and the projection of its start. `facts/f3-facts.txt` holds
one line per fact of section 6, the five `vm list` times and the memory:

```text
vm list run 1: N.NN s
OK slowest vm list N.NN s (limit 1.5; arm fails at about 2)
memory: RSS of Rocky's bhyve N KiB, its largest object N pages, N free pages of 4096, ARC N, its floor N
AFTER-STOP BYTES
```

STOP on any `FAIL`. Do not work around a wrong fact: report it. Harmless
causes that may be cleared before a repeat: an open session naming a VM, a
login on Rocky, a running transfer. `NOTE no earlier guest stop` is allowed;
then the clean case is the first to show bhyve's exit status. The result is
valid for one hour, for `install` and for `window`; before the install, repeat
`facts` after that. After the install it can only say `BAD`, because the helper
is there: if the hour ends then, run `uninstall --apply` (4.2) and take a new run
number.

### 2.3 Install the helper

```bash
tools/lab/fence-window.sh install --run "$RUN"
tools/lab/fence-window.sh install --run "$RUN" --apply
```

The first call prints each change and ends with
`RESULT DRY RUN install: nothing was done`. The second makes a new key,
`/var/db/homelabfs-fence` and one line in paul's `authorized_keys`, and ends
with:

```text
OK installed; key line enabled
PASS refused: rocky is "
RESULT PASS install
```

That refusal is the wanted answer: the real `hfs-fence preflight` reached the
real helper over the forced command, its digest matched, and it refused only
because Rocky runs. STOP on anything else, and undo it with section 4.2.

### 2.4 Dry run of the window

```bash
tools/lab/fence-window.sh window --run "$RUN"
```

Expected: the six checks of section 3's first row pass; then
`PASS the look at f3's processes is N s old where Rocky's stop would be asked
for, limit 60`; then each change as a `+` line, `Rocky on f3 now: running`, and
`RESULT DRY RUN window: nothing was done`. N is what the real window will need
too: if it is above 40, find out what is slow first, for above 60 the window
cancels itself and costs a run number.

### 2.5 Compare by eye, then start

The driver cannot judge these. One that does not hold is a STOP; Rocky still
runs, so nothing is lost.

1. **Fill:** the commit is the reviewed one, merged with today's `main`. A
   merge can change `nfs7-window.sh` and `nfs7-rocky.sh`: build and `plan` after
   it and compare the plan's hash with the reviewed one. `git status` is empty.
2. **Nobody else:** the a55 window is closed; no driver of another user or
   workstation runs; the owner of `iom1` to `iom3` knows. The lock cannot see
   these.
3. **Processes on f3:** `ps -ax -ww -o pid,args`. With the word `rocky` only
   `bhyve: rocky (bhyve)` and vm-bhyve's `_run rocky`; nothing with
   `hfs-test0` to `hfs-test2`. The driver reads this too, as its last check and
   at most 60 s before the stop; a session opened after that keeps Rocky down
   until it is closed.
4. **Memory:** `AFTER-STOP` in `facts/f3-facts.txt` is clearly above 13 GiB
   (13958643712), not just above. r8 had 14.4 GiB (15.44e9) after the stop.
5. **`facts/f3-facts.txt`:** read each `NOTE`, the date and the five `vm list`
   times; they should lie well below 1.5 s, not just below.
6. **`facts/rocky.txt`:** this is what Rocky is compared with later. Kernel
   `5.14.0-741.35.1.el9_9` if nothing was updated since r8; every `failed` unit
   is known; the `running` list is Rocky's normal one. A fault in it now would
   later count as healthy.
7. **Rescue:** open the VNC console once and see a login prompt. `facts` only
   sees that something listens.
8. **Replication:** the last cycle ended without an error. Start just after
   one, not just before the next.
9. **`authorized_keys` on f3:** exactly one `s15-RUN` line with
   `restrict,command=`, and the other lines are as before.
10. **Workstation:** no sleep, on power, inside `tmux`, a second pane with
    `tail -F` of the log (section 3). Leave Ctrl-\ alone: it cannot end the
    driver, but it ends the running case.

## 3. The window

```bash
tools/lab/fence-window.sh window --run "$RUN" --apply
```

In a second `tmux` pane, the same text from the log (of the run that the lock
file names first):

```bash
tail -F "$(sed -n '1s/.* log //p' "$HOME/.hfs-fence.lock")"
```

One command, so that every path reaches `finish`. Ctrl-C or SIGTERM also goes
to `finish`, after the remote call that runs (up to 5 min). A lost terminal and
Ctrl-Z are ignored. `finish`, inside the window or alone, ignores all of them
and Ctrl-\ (5.3). Three cases take the full 120 s each or nearly so.

| Step | What it does | Expected | STOP or cancel |
|---|---|---|---|
| before Rocky's stop | read again: replication idle; no pin; Rocky up on its default kernel; every other VM Stopped; swap 0; last, what would bar a start of Rocky or the guest (a process that names one, a `vms.sh` call still running, a context, `hfs-zq3-*`), and with it the projected restart | six `PASS` lines, no `FAIL` | `CANCELLED: Rocky was not asked to stop` |
| Rocky stops | replication still idle, `who` empty, iormesh clean; the last look at the processes is at most 60 s old; `vms.sh stop-rocky` | `rocky ... Stopped` | `CANCELLED`: no guest starts |
| before each guest | `rocky-down`, `guests-down`: `vm list`, vmm contexts, processes, no `hfs-zq3-*` | silent | `STOP: Rocky is not proven down` |
| guest start | its record is written to the disk; `vms.sh start-guest0` (swap 0, 6 GiB, nothing else runs), wait for ssh | `hfs-test0 runs: pid N, start S` | no record, refused, or no ssh in 180 s. A start that does not return can be [a waiting launch guard](Fence-store.md#a-launch-that-does-not-end) (off today): do not start Rocky, look there first |
| 1 `clean-stop` | `vm list` time again; preflight, dry run; Rocky as target and in the config; exercise | two `PASS refused`, `result: STOPPED 1 False hfs-test0 (rc 0)` | other result |
| 2 `changed-launch` | new boot; exercise with case 1's enrolment and `-apply` | `PASS refused: changed since enrolment`; no `arm` or `stop` journalled; same pid | it armed or stopped |
| 3 `lost-supervisor` | same boot: SIGSTOP, exercise, kill `pwait` after the first `observe`, SIGCONT | `result: UNKNOWN 1 False hfs-test0 (rc 1)`, guest down | `STOPPED` is a **defect** |
| 4 `hung-guest` | new boot: SIGSTOP, exercise, SIGCONT after the result | `UNKNOWN`; the guest may then power off | `STOPPED` is a **defect** |
| 5 `lost-connection` | new boot: exercise, ssh children killed for 40 s | at least 3 lost replies, then `UNKNOWN`, or `STOPPED` after a complete last reply | fewer lost, or other |
| finish | see below | `PASS Rocky is healthy`, `RESULT PASS window` | section 5 |

Each case ends with `PASS case NAME`. Signals go only to the pid whose title,
start time and binary are `hfs-test0`'s bhyve. `result:` shows outcome, stop
attempts, `fence_proof` and target.

`finish`, in this order:

1. End `hfs-fence` if a failed case left it. Remove the key line (tried again
   after Rocky if it fails).
2. Stop this run's `hfs-test0` if it is left: SIGCONT if it was suspended, then
   `vms.sh stop-lab`; SIGCONT again, then `shutdown -p now` inside it; all that
   twice. `stop-lab` is not used while `hfs-test1` or `hfs-test2` is not
   Stopped, read again before each use (a failed read is repeated), and a guest
   this run did not start is left alone. If this run started none and all three
   are Stopped, there is nothing to stop.
3. Only with nothing of a guest left, and no `vms.sh` call still running on f3:
   read Rocky's state, start it under the 13 GiB rule, repeat both for 10 min,
   wait for ssh. After a stop request that was not seen to work it first waits
   for the late stop.
4. Compare Rocky with `facts/rocky.txt`: new boot id, same kernel, no new
   failed unit, same state of k3s, k3s-agent, sshd, NetworkManager and wg0,
   no NFS mount, LAN check, boot check. A service that ran before and does not
   now is a `NOTE`: read it.
5. Replication is done without an error. Only then `state` gets
   `finish passed`.

## 4. After the window

### 4.1 Read the evidence

```bash
E=docs/lab/results/$(date +%Y%m%d)-fence-r1
cat "$E/state"
cat "$E/clean-stop/exercise/result.json"
```

Expected: `passed` for `facts`, `install`, the five cases, `window` and
`finish`. STOP and report if any is missing. The date is the one in `$RUN`.
Only a step with `--apply` (and `facts`) writes to `state`.

### 4.2 Roll back the installation

```bash
tools/lab/fence-window.sh uninstall --run "$RUN"
tools/lab/fence-window.sh uninstall --run "$RUN" --apply
```

Expected: `RESULT DRY RUN uninstall: nothing was done`, then
`RESULT PASS uninstall`. The second copies the launch records into the
evidence, removes the key line, then exactly the files the install and the
helper made, and the local key. It refuses while a guest or supervisor runs,
if a broker store or an unknown file is there, or if another run installed it.

After a window that did not pass, `--apply` only removes the key line and says
`STOP: the window did not pass`: the launch records stay on f3 for the review.
After the review:

```bash
tools/lab/fence-window.sh uninstall --run "$RUN" --reviewed --apply
```

Check by hand:

```bash
ssh f3 'doas -n ls -d /var/db/homelabfs-fence'
ssh f3 'grep -c hfs-fence-host /home/paul/.ssh/authorized_keys'
```

Expected: `No such file or directory`, and `0`. If paul's home is elsewhere,
take the path from `getent passwd paul`. The first `finish` or `uninstall`
that removed the line says `authorized_keys is byte-identical to before`, also
if the file had no final newline; a `NOTE` instead: someone else changed it, read it.

## 5. If something stops

### 5.1 Is Rocky down? Look first, then repeat finish

As the user who ran the window, in the checkout of the exercise (`cat
~/.hfs-fence.lock` shows its path, the part before `/docs/`). This only reads:

```bash
tools/lab/fence-window.sh owed
```

| It prints | Do |
|---|---|
| `A DRIVER LIVES`, always the first line | **Start nothing**, whatever else it prints. Run the `tail -F` it shows, wait for the `RESULT` line, then run `owed` again |
| `OWES FINISH RUN (...): cd ...`, `OWES ROLLBACK RUN (...): cd ...` (an NFS7 window cut off), `OWES CLEANUP RUN (...): ...` (a guest gate); `OWES CLOSE-LINE`: a journal line that cannot be read; `bring the folder or its journal back`: no command | **Rocky may be down.** Copy everything after `): ` and run it as it is. `CLOSE-LINE`: first read that line and those around it, look at Rocky (`ssh f3 'doas -n vm list'`), decide what it was (a stop of Rocky: who starts it is decided by a person, `vms.sh --approved-action start-rocky`), then run the `cd ... && ... close-line ...` at its end and `owed` again. No command: find the folder as in the next row |
| `OWES FINISH RUN (its folder ... is not there`, `... holds no run`, or `OWES FINISH ?` | **Rocky may be down, and the run was not found.** Look where the line says: another branch (`git switch`), `git stash list` (`git stash pop`), another checkout. Bring the folder back, run `owed` again. If it is nowhere: tell Paul; see "Never found" below |
| `none of the N runs ... owes a finish` | nothing: this exercise did not leave Rocky down. If it is down, ask who stopped it |
| `NO RUN`, `NO RECORD` | wrong checkout, user or workstation: go to the right one. Until then Rocky may be down |
| `CLOSED BY HAND RUN ...` | nothing: when and why that run's debt was ended |

The copied command may take an hour; let it run (5.3). It is done when it ends
with `RESULT PASS finish` and `owed` says `none of the N runs`. Several `OWES`
lines: run each; one that says `this run did not stop it` again after the others.

**Never** start or stop Rocky by hand, and never `vm poweroff`. If the command
ends in any other way, find the line in its output:

| Message | Meaning | Do |
|---|---|---|
| `another driver holds` | one lives | first row above |
| `ROCKY MAY BE DOWN` (`differs from the reviewed fill`) | files changed after the plan, for example by a pull; nothing was done | run the `git checkout COMMIT -- FILE...` that it shows, then the same command again |
| `a guest is not proven down` | `hfs-test0` ignored both graceful ways twice, or f3 did not answer | Rocky stays down. Tell Paul. Keep everything; the same command once the guest is down |
| `left alone` | a guest runs that this run did not start | ask its owner; Rocky must not start beside it |
| `Rocky is down and was not started` | the lines above it say why: memory, swap, a foreign VM, busy replication, or `BAD` for a context, process or call that still shows Rocky or a guest | wait or have its owner clear it; the same command again |
| `Rocky on f3 now: locked`, or `admission: hfs-test0 is not stopped` with nothing of it running | f3 crashed and vm-bhyve kept the VM's `run.lock` | tell Paul; the lock is his to clear. Then the same command |
| `f3 gives no answer` | f3 or the network is away | the same command when f3 is back |
| `Rocky is down, but this run did not stop it`, `stopped by somebody else` | another run or person did, or stopped it again after this run started it; no tool starts it then | another `OWES` line first; else a person decides who starts it |
| `FAIL Rocky: another kernel`, and no other `FAIL` | Rocky is up, no emergency: it was updated since `facts`, so `finish` can never pass | do not repeat it. By day: close it by hand, below |
| `Rocky is not healthy` | the `FAIL` lines above it say what; it may still be shutting down or booting | look at its console: `ssh -L 5900:127.0.0.1:5900 f3`, then a VNC client on `localhost:5900`. Then the same command |
| `replication is not done` | Rocky is up | the same command after the next cycle (10 min); never touch the sink |
| `key is STILL ENABLED` | the line in `authorized_keys` stayed | the same command again |
| `cannot be written`, `cannot write`, `does not take the line` (zc5) | a full disk or a file that is no file. `.hfs-fence.lock`: the step ended as the lines above say, the lock does not name it; `f3.txt`, `guests.txt`, `driver.log`: Rocky stays down, finish stops no guest and starts nothing without its record; `state`: Rocky is up | free space (`df -h ~ EVIDENCE`), then `owed`, then the same command |

**Close by hand**, only if `finish --apply` ran and each `FAIL` it still prints
has a known, wanted cause, such as a new kernel. In the checkout, look:

```bash
ssh f3 'doas -n vm list'
ssh f3 'doas -n zrepl status --mode dump'
ssh -o UserKnownHostsFile=docs/lab/rocky-known_hosts -o HostKeyAlias=rocky root@rocky.lan 'uname -r; systemctl is-system-running; systemctl --failed; systemctl is-active k3s k3s-agent sshd NetworkManager wg-quick@wg0; findmnt -t nfs,nfs4'
```

Wanted: `rocky` runs, the three guests are Stopped; no replication error; the
kernel you expect; `running` or `degraded`; failed units and the five states as
in the run's `facts/rocky.txt`; no NFS mount. Then copy the command of the
`OWES` line and end it with `--close-by-hand 'REASON' --apply` in place of
`--apply` (first without `--apply`).

`REASON` becomes public with the evidence: it must hold no names, addresses or
keys. The commit of the evidence says who closed it. It starts and stops
nothing. It is refused while Rocky does not run, a guest is not proven down, or
a stop of Rocky may still come (240 s after the request: the same command
then). It ends with `RESULT PASS close-by-hand`. Then 4.2 with `--reviewed`; if
`$HOME/hfs-RUN` is lost, that is refused, and the key line on f3 is Paul's to take out.

**Never found:** after the same look by hand, with no driver alive and no other `OWES` line left:
`mv ~/.hfs-fence.lock ~/.hfs-fence.lock.old`. Name the lost run in the next run's `README.md`.

### 5.2 After every failure: Rocky's state, and who tells the operator

Messages of the other steps:

| Message | Meaning | Do |
|---|---|---|
| `no new window while another run owes a finish` | an earlier run may have left Rocky down | 5.1 |
| `CANCELLED: Rocky was not asked to stop` | a check failed before the stop, or the last look at the processes got older than 60 s, or the disk did not take the record; Rocky kept running | read the `FAIL` and `BAD` lines; if `finish` has passed, `uninstall --reviewed --apply`; a new run number |
| `CANCELLED: Rocky was asked to stop once` | it did not stop in 120 s, or the answer was lost | nothing; `finish` ran. It waits up to 10 min for the late stop and starts Rocky again, or checks it if it runs on 4 min after the request |
| `finish has not passed` (from `uninstall`) | Rocky may be down | `finish --apply` first; `uninstall --reviewed --apply` only when Rocky was checked by hand. That alone does not end the debt: a new window still needs this run's `finish passed` or a close by hand (end of 5.1) |
| `RESULT DRY RUN` where something had to be done | `--apply` was forgotten | the same command with `--apply` |

An unexpected `UNKNOWN`, or any `STOPPED` in case 3 or 4, is a result to
report, not to repeat. Keep the guest's files, the launch records and the
evidence as they are.

"Log" is `driver.log` and the terminal. Every STOP of `finish`, alone or in
`window`, ends with `Rocky on f3 now: STATE`, then `RESULT STOP`; also if
`finish` itself was killed. "Down, kept" means that Rocky stays down on purpose.

| Point | One call fails or hangs | Ctrl-C, SIGTERM, dead `tee`, exit by a bug | Second start | Driver killed, workstation off |
|---|---|---|---|---|
| `plan`, `facts`, `install`, `uninstall` | up; log | up; prompt | refused; up | up; nothing to tell |
| any dry run | as it was; log | as it was; prompt | refused | as it was; nothing to tell |
| `window` before the stop request | up; log `CANCELLED`. Also for a process, call or lack of memory that would bar the restart, and if the checks took too long | up; `finish` removes the key and checks Rocky; log | refused | up; the key stays enabled; 5.1 |
| stop request | asked once, never again. `finish` waits for the late stop, then up again or found running; log | the call ends first, then the same | refused | **down or going down; nobody tells** |
| guest start, cases 1 to 5 | down at most until `finish`, which first ends `hfs-fence`; then up; log | the same. Ctrl-\ ends only `hfs-fence`: the case fails | refused; the guest is not touched | **down, a guest may be suspended; nobody tells** |
| `finish`, guest stop | repeated; up. After two full rounds: down, kept; log | ignored, Ctrl-\ too | refused | driver alone: its subshell goes on, brings Rocky up, only the log tells. All of it: **down; nobody tells** |
| `finish`, Rocky's start | state read, then repeated for 10 min; up. Else down; log | ignored, Ctrl-\ too | refused | driver alone: as above. All of it: up or **down; nobody tells** |
| `finish`, checks | up; log says what failed | ignored, Ctrl-\ too | refused | up; 5.1 |
| after `finish passed` | up | no driver | refused: owes nothing | no driver |

**Nobody tells** after SIGKILL, a crash, a power cut or sleep of the
workstation: no process is left that could. The signs are a prompt without a
`RESULT` line, or a log that has not grown for 15 minutes. So a person stays
with the window until `RESULT`, and then does 5.1. A power cut loses no record
that `finish` needs: the start of the window, the stop request, a guest's start
and its suspension are on the disk before the step itself, and without that
record the step is not done. A sleeping
workstation goes on when it wakes; its time limits are over then, so `finish`
may stop loudly after one try: repeat it with `--apply`. If only the driver was
killed inside `finish`, a new one is refused until the subshell that goes on
has ended.

Other causes, at any point:

| Cause | Rocky | Who tells |
|---|---|---|
| f3 reboots | autostarts; no guest does | the case fails, `finish` checks Rocky's new boot; log. A guest that ran is `Locked (HOST)` and counts as down, with a `NOTE` |
| f3 crashes and Rocky does not autostart | down; not started beside a `Locked` guest, nor if locked itself | log: `admission:` or `Locked`, for 10 min; 5.1's table |
| f3 or the network is away longer than 10 min | down | log: `f3 gives no answer`; repeat `finish --apply` |
| swap, a foreign VM or little memory appears while Rocky is down | down | log: `admission:` names it, for 10 min or more; repeat `finish --apply` |
| someone opens a session that names Rocky or a guest while Rocky is down | down until it is closed | log: `BAD processes name`; repeated |
| a cut call goes on on f3 | no start while it lives | log: `BAD lifecycle call still runs`; repeated |
| the evidence disk is full | up before the stop (100 MiB are needed, and the stop needs its record); later down. No guest is started or suspended without its record | only the terminal; free space, repeat `finish --apply` |
| the checkout changes during the run | as it was; no later step begins | `REFUSED`, with `ROCKY MAY BE DOWN` if `finish` is owed; 5.1's table |
| a wrong `--run` | as it was | `REFUSED`, or the step's own end; both name the run that owes, as `OWES FINISH` |
| Ctrl-S, a dead terminal | no effect | the log |
| a driver of another user, another workstation, or a55's driver | **not excluded by the lock** | rule 1 of section 1; an install that is already on f3 is refused |

### 5.3 Signals, shells and subshells; how to end finish

**How to end a driver.** `facts`, `install`, `uninstall`: Ctrl-C, after the call
that runs. `window` up to its last case: Ctrl-C or SIGTERM, and `finish`
follows. **`finish` cannot be ended by a key or SIGTERM, and waiting is right**:
it is what brings Rocky back. It takes some minutes if nothing fails. If calls
fail it repeats them, each for at most 10 min, and that can add up to an hour or
more; every loop has a limit, so it always ends with a `RESULT` line. Read the
log to see what it waits for, and clear that. Only SIGKILL ends it early, to the
driver **and** its subshell (`ps -o pid,args --ppid PID`; to the driver alone it
goes on). That may leave Rocky down with nobody to tell: then 5.1.

A subshell `( ... )` or `$( ... )` inherits only *ignored* signals. It loses the
driver's traps and also bash's own habit of ignoring QUIT. So what must not end
the driver is ignored in `start_log`, before the first subshell starts. A key
(Ctrl-C, Ctrl-\, Ctrl-Z) reaches the driver, its subshells, the `tail` and
`hfs-fence`. It does not reach `ssh` calls of the driver: `timeout` puts itself
and its command into a process group of their own.

| Signal | Driver | `finish` (a subshell) | Terminal's `tail` | `hfs-fence` in a case |
|---|---|---|---|---|
| INT, TERM | `window`: `finish` follows; in `finish` ignored | ignored | ignored | ends it (it asks for both itself, so "ignored" does not last) |
| HUP | ignored in `window` and `finish` | ignored | ignored | ignored |
| QUIT (Ctrl-\) | ignored | ignored | ignored | a Go program ends with a stack dump: the case fails, `finish` follows |
| TSTP, TTIN, TTOU | ignored | ignored | ignored | ignored |
| PIPE, USR1, USR2 | ignored | ignored | ignored | no effect |
| ALRM and others that end a process | its exit trap runs: in `window`, `finish` follows | ends it; the driver names Rocky's state | ends it; the log goes on | most have no effect, else the case fails |
| KILL | nobody tells (5.2) | the driver names Rocky's state | the log goes on | the case fails |
| STOP | frozen until CONT, like a sleeping workstation | the same | the log goes on | the case fails at its limit |

The checks before Rocky's stop run in a subshell of their own that INT and TERM
do end. The driver then still has its own `--apply`, so the `finish` that
follows really removes the key.

## 6. Facts only f3 can answer

`facts` answers all of these but the last two rows; the commands are for a
check by hand. None changes anything. (`pwait` and `lockf` run on own
processes; `/COPYRIGHT` is locked for a moment, never written.)

| Fact | Read-only command on f3 |
|---|---|
| `kern.boot_id` is 16 bytes | `sysctl -b kern.boot_id \| wc -c` |
| `pwait -v` prints `PID: exited with status N.` and waits in `kqread` | `sleep 20 &`, `pwait -v PID &`, `ps -o wchan,args -p PWAIT-PID` |
| `lockf -kn` does not pass its lock to a detached child | `lockf -kn /COPYRIGHT daemon -f sleep 5`, then `lockf -kn -t 0 /COPYRIGHT true` exits 0 |
| bhyve exits 1 after an ACPI power-off | `doas -n grep -E 'exited with status\|stopped' /zroot/bhyve/homelabfs-lab/hfs-test0/vm-bhyve.log` |
| directories are real and root's | `stat -f '%HT %u %N' /var /var/db /zroot /zroot/bhyve /zroot/bhyve/homelabfs-lab /zroot/bhyve/homelabfs-lab/hfs-test0` |
| commands are in the helper's `PATH` | `which daemon procstat sha256 timeout vm lockf pwait` |
| `vm list` takes at most 1.5 s | `/usr/bin/time -p vm list`, five times |
| bhyve's title, start and binary | `ps -ww -o args,lstart -p PID`, `doas -n procstat -b PID` |
| guest config, UUID, 2 GiB, disks | `sysrc -f /zroot/bhyve/homelabfs-lab/hfs-test0/hfs-test0.conf -a` |
| nothing else names a VM, no `vms.sh` call runs | `ps -ax -ww -o pid,args` |
| what Rocky's bhyve really holds (its RSS, in KiB) | `ps -o rss -p PID`, `procstat -v PID` (PRES of the largest `sw` line, in pages); r8 did not record it. About 2 GiB became free at r8's stop. On 2026-12-23 the RSS was 1.1 GiB and the object 2.4 GiB. If both leave out guest memory, the projection is too low: it can then only refuse |
| no earlier install or broker store | `doas -n ls -la /var/db/homelabfs-fence` |
| sshd reads paul's `authorized_keys` | `grep -i AuthorizedKeysFile /etc/ssh/sshd_config`; one in a `Match User` block of one other user does not count |
| `doas` allows the upload | `doas -n tee /dev/null < /dev/null` |
| VMs, memory, swap, contexts | `vm list`, `swapinfo -k`, `ls /dev/vmm` |
| replication done | `doas -n zrepl status --mode dump` |
| `/var/db`'s dataset and its `sync` | `zfs list -H -o name /var/db`, `zfs get sync DATASET` |
| `vm list` time while a guest runs | measured again in case 1, before the exercise |
| a suspended guest acts on an earlier SIGTERM after SIGCONT (bhyve ignores the signal and reads it as a kqueue event, which the kernel records first) | only cases 3 and 4 show it |

Read in vm-bhyve 1.7.5's published package (the version recorded on f3), not
on f3: `vm list` keeps saying `Running (PID)` for a process stopped with
SIGSTOP (`Suspended` means a saved state), `vm stop` sends SIGTERM twice, a
second apart, and a `run.lock` without a process shows as `Locked (HOST)`. The
runbook's fact about a bhyve started from a descriptor needs
a zq3 launch; it stays unchecked, and this run does not use it.

## 7. Fakes

`tools/lab/test_fence_window.py`, `test_fence_endings.py` (section 5.2: each
failure, hang, signal and second start), `test_fence_restart.py` (what would
keep Rocky down, and 5.3), `test_fence_dry_run.py` (dry runs, the last check and
the records on the disk), `test_fence_two_runs.py` (5.1 with two runs) and
`test_fence_owed.py` (5.1 with something missing) run the real scripts, also
`vms.sh` and `nfs7-window.sh`. The VMs are real `sleep` processes. All: `python3 -B -m unittest discover -s tools/lab -p 'test_fence_*.py'`.

| Fake | Assumes | Checked on the lab, before anything disruptive |
|---|---|---|
| `vm list`, snapshots | W0's recording of 2026-12-18 | 2.2, VM states and `guest vm list row` |
| memory | r8's values before and after Rocky's stop; the RSS of Rocky's bhyve is what became free then (not recorded) | 2.2, the `memory:` line; 2.5 item 4 |
| `Locked (HOST)` | vm-bhyve's source; HOST is `hostname` | not checked: it needs a crash of f3 |
| `vm start`, `vm stop` | `start` returns at once; `stop` returns before the VM is down | 2.2 reads the log; first real use is Rocky's stop |
| `ps`, `procstat` | titles `bhyve: NAME (bhyve)`; `_run NAME` is vm-bhyve's own process | 2.2, on Rocky's bhyve |
| `pgrep`, `pkill` | `-fx` matches the whole `pwait -v PID` | 2.2 `pwait command line`; the kill itself first in case 3 |
| `pwait`, `lockf`, `daemon` | output, `kqread`, lock closed in the child | 2.2, the real commands |
| `stat`, `sysctl`, `sysrc`, `sha256`, `zfs`, `getent`, `time` | FreeBSD's flags and output | 2.2, the real commands |
| signals on a suspended guest | a SIGTERM sent before SIGCONT acts after it (bhyve reads it as a kqueue event; the fake `sleep` as a pending signal) | not before case 3; a wrong one ends in `finish` |
| `ssh`: failed, cut and hung calls | a cut call returns 255, 124 or 137, and its remote side may go on | the options and the cut work on every call from 2.2 on; a real dead line is not tried |
| `ssh` to f3, tcsh | plain words reach `sh -s --` unchanged | 2.2, every call |
| forced command | tcsh expands `$SSH_ORIGINAL_COMMAND`; its startup files print nothing | 2.3, the refused preflight |
| `hfs-fence` | messages and files of the Go code (a test compares them); SIGQUIT ends it | 2.3; the dry run before each exercise |
| Rocky: `who`, `systemctl`, `grubby`, iormesh, LAN and boot checks | answer as recorded | 2.2, all of them |
| `zrepl status` | the recorded format | 2.2 |
| `sync FILE DIR` on the workstation (the real one behind a recorder) | GNU coreutils: the file and its name are on the disk when it returns | the call works in 2.3 or 3, else cancelled; a real power cut is not tried |

## 8. Evidence

In the run's folder; commit it after the run, whatever the result:
`driver.log` (all output of all steps, no `tee` needed), `plan.sha256sums`,
`run`, `commit` (of the checkout at `plan`), `state`, `journal`; `before-stop/`
(`f3-before.txt`: processes, calls and the projected memory; `checked-at`: when
they were read); `facts/` (f3's facts with the `vm list` times, snapshot, Rocky's
baseline); `install/` (config, refused preflight); per case `config.json`, `enrolment.json`, `dry-run.out`,
`exercise/journal.jsonl`, `exercise/result.json`, `launch-dump.txt`,
`rocky-down.txt`; `finish/` (Rocky after the start, admission, f3 after);
`uninstall/launch-dump.txt`. The folder holds no key. It becomes public: the
driver writes `~` for the home directory, and each `config.json` is a copy
without the local paths (the one used stays in `$HOME/hfs-RUN`). An error of
another program may still name them. So look before the commit, in the folder:
`grep -rnF -e "$HOME/" -e "$(uname -n)" .` must print nothing; else replace the
names it shows, and say so in the `README.md`.
Write a `README.md` there with the results per case, and update the runbook's
status line. Compare `AFTER-STOP` with the memory in `rocky-stop-after.txt`: it
shows how good the projection is.

## 9. Store on FreeBSD (separate, no VM)

Slice 1 of [the fence policy](../spec/Takeover/09-v1-authority-and-fence.md#remaining-slices-of-8b5).
It needs only one disposable directory below `/var/db`: the store refuses
parents that others can write, so `/var/tmp` does not work. lb5's `Open` also
wants a tombstone copy on another file system; this test opens the one store
below it (the same parent check, then the same `open`), so it needs no second
place and says nothing about the copy. It does not touch
`/var/db/homelabfs-fence`, so the order rule of section 1 is not concerned. It starts and stops no VM,
and Rocky keeps running. Do it before or after the window, never during it.
It shows `flock`, directory `fsync` and a real SIGKILL on ZFS. It shows
nothing about a power cut.

```bash
D=/var/db/hfs-fence-store-r1
GOOS=freebsd GOARCH=amd64 CGO_ENABLED=0 go test -c -trimpath -o /tmp/filestore.test ./internal/fencebroker/filestore
GOOS=freebsd GOARCH=amd64 CGO_ENABLED=0 go test -c -trimpath -o /tmp/fencebroker.test ./internal/fencebroker
ssh f3 'df -T /var/db'
ssh f3 "doas -n mkdir -m 0700 $D"
ssh f3 "doas -n tee $D/filestore.test" < /tmp/filestore.test > /dev/null
ssh f3 "doas -n tee $D/fencebroker.test" < /tmp/fencebroker.test > /dev/null
ssh f3 "doas -n sha256 -q $D/filestore.test $D/fencebroker.test"
sha256sum /tmp/filestore.test /tmp/fencebroker.test
ssh f3 "doas -n chmod 0500 $D/filestore.test $D/fencebroker.test"
```

Expected: type `zfs`; equal digests. STOP if the type differs or `mkdir` says
`File exists` (take the next number).

```bash
ssh f3 "doas -n env TMPDIR=$D HFS_FILESTORE_KILL_BASE=$D $D/filestore.test -test.v -test.timeout=10m -test.skip=TestOnlyTestsOpenUnprivileged"
ssh f3 "doas -n env TMPDIR=$D $D/fencebroker.test -test.v -test.timeout=20m -test.run=TestBrokerOverFilesSurvivesAKillAtEveryWrite"
```

Expected: `PASS` as each last line; `N of 30 kills left a temporary file` with
N above 0 (0 means no kill hit a write: say so). The skipped test reads the
source tree, which is not on f3. STOP on `FAIL`: keep the directory and report.

After a pass, look first and then remove exactly that directory:

```bash
ssh f3 "doas -n ls -la $D"
ssh f3 "doas -n rm -r $D"
```

Keep the output of all commands as `store.txt` with the evidence.
