# Fence exercise on f3: run-sheet (7b5)

> **Summary (not normative; the text below decides).** What: the commands,
> expected output and STOP rules for the isolated fence exercise with
> `hfs-test0`, and a separate test of the broker's file store on f3's ZFS.
> When: for the review of this fill, then for the run. Sections: 1 rules and
> defaults; 2 before the window; 3 the window; 4 after it; 5 if something
> stops, with the table "who tells the operator" (5.2); 6 facts only f3 can answer; 7 fakes; 8 evidence; 9 store on FreeBSD.

Status: **prepared, not run**. Everything here was tested against fakes only.
The exercise is not a fence proof. Background: [runbook](Fence-exercise.md),
[Lab operations](../Lab-operations.md), [replication](../Lab-replication.md).

## 1. Rules and defaults

- One run at a time, and not together with the a55 window. Nobody else uses
  Rocky, the guests or f3's VMs meanwhile.
- **Order with the broker store:** run this exercise and its `uninstall`
  (4.2) before the [lb5 store](Fence-store.md) is ever installed. Both use
  `/var/db/homelabfs-fence`: with the store there, `facts` says `BAD` and the
  install refuses; the other way round, the store's mount hides the helper.
- **One driver at a time.** Every step but `plan` first takes a lock on
  `$HOME/.hfs-fence.lock`, for all runs and checkouts of this user, and is
  refused with `another driver holds` while one lives. The kernel drops the
  lock with its last holder, so a dead driver leaves none. It does not reach
  another user or workstation: use one. Look for a live driver with 5.1 before
  any second start.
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
| `vm list` limit | 1.5 s | `arm` calls it four times and fails at about 2 s a call |
| Last new case | 45 min after Rocky's stop | bounds Rocky's downtime |
| Lost connection | the runner's own `ssh` children are killed for 40 s | no firewall change on any host |
| Rocky's kernel | must be the default kernel already | this run is not also a kernel change |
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
Each step ends with `RESULT PASS STEP` and exit 0. **Any other end is a
STOP**, also a prompt without a `RESULT` line: do not go on, keep the evidence,
see section 5. Every step but `plan` writes its own log,
`docs/lab/results/YYYYMMDD-fence-rN/driver.log`; the terminal only shows it. Do
not pipe a step into `tee` (it would do no harm).

### 2.1 Build and plan

```bash
cd "$(git rev-parse --show-toplevel)"
git status --short
RUN=fence-$(date +%Y%m%d)-r1
go build -o /tmp/hfs-fence-build ./cmd/hfs-fence
tools/lab/fence-window.sh plan --run "$RUN" --bin /tmp/hfs-fence-build
```

Build after the last merge of `main`: lb5 changed `hfs-fence`. Expected:
`git status` prints nothing; then one line
`plan .../plan.sha256sums sha256 HASH`. It makes
`docs/lab/results/YYYYMMDD-fence-rN/`. Every later step refuses if a tool, a
known-hosts file or the binary changed since. STOP if the commit is not the
reviewed one, or on `REFUSED`. A new attempt takes the next number.

### 2.2 Facts (read-only)

```bash
tools/lab/fence-window.sh facts --run "$RUN"
```

Rocky keeps running. Expected: twelve `PASS` lines and no `FAIL` or `BAD`:
every fact on f3, upload right, VM states, swap 0, VNC console, replication,
no NFS7 pin, Rocky's baseline, LAN and boot units, and the dry runs of Rocky's
stop and start. `facts/f3-facts.txt` holds one line per fact of section 6 and
the five `vm list` times:

```text
vm list run 1: N.NN s
OK slowest vm list N.NN s (limit 1.5; arm fails at about 2)
```

STOP on any `FAIL`. Do not work around a wrong fact: report it. Harmless
causes that may be cleared before a repeat: an open session naming a VM, a
login on Rocky, a running transfer. `NOTE no earlier guest stop` is allowed;
then the clean case is the first to show bhyve's exit status. The result is
valid for one hour, for `install` and for `window`; before the install, repeat
`facts` after that. After the install it can only say `BAD`, because the helper
is there: if the hour ends then, run `uninstall` (4.2) and take a new run
number.

### 2.3 Install the helper

```bash
tools/lab/fence-window.sh install --run "$RUN"
tools/lab/fence-window.sh install --run "$RUN" --apply
```

The first call prints each change. The second makes a new key,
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

Expected: each change as a `+` line, nothing changed, `RESULT PASS window`.

## 3. The window

```bash
tools/lab/fence-window.sh window --run "$RUN" --apply
```

In a second `tmux` pane, the same text from the log:

```bash
tail -F docs/lab/results/*-fence-r1/driver.log
```

One command, so that every path reaches `finish`. Ctrl-C or SIGTERM also goes
to `finish`, after the remote call that runs (up to 5 min). A lost terminal and
Ctrl-Z are ignored. `finish`, inside the window or alone, ignores all of them.
Three cases take the full 120 s each or nearly so.

| Step | What it does | Expected | STOP or cancel |
|---|---|---|---|
| before Rocky's stop | read again: replication idle, every other VM Stopped, swap 0, no pin, Rocky up on its default kernel, its projected restart | five `PASS` lines, no `FAIL` | `CANCELLED: Rocky was not asked to stop` |
| Rocky stops | replication still idle, `who` empty, iormesh clean, `vms.sh stop-rocky` | `rocky ... Stopped` | `CANCELLED`: no guest starts |
| before each guest | `rocky-down`, `guests-down`: `vm list`, vmm contexts, processes, no `hfs-zq3-*` | silent | `STOP: Rocky is not proven down` |
| guest start | `vms.sh start-guest0` (swap 0, 6 GiB, nothing else runs), wait for ssh | `hfs-test0 runs: pid N, start S` | refused, or no ssh in 180 s |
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

1. Remove the key line (tried again after Rocky if it fails).
2. Stop this run's `hfs-test0` if it is left: SIGCONT if it was suspended, then
   `vms.sh stop-lab`; SIGCONT again, then `shutdown -p now` inside it; all that
   twice. `stop-lab` is not used while `hfs-test1` or `hfs-test2` runs, and a
   guest this run did not start is left alone.
3. Only with nothing of a guest left, and no `vms.sh` call still running on f3:
   read Rocky's state, start it under the 13 GiB rule, repeat both for 10 min,
   wait for ssh. After a stop request that was not seen to work it first waits
   for the late stop.
4. Compare Rocky with `facts/rocky.txt`: new boot id, same kernel, no new
   failed unit, same state of k3s, k3s-agent, sshd, NetworkManager and wg0,
   no NFS mount, LAN check, boot check. A service that ran before and does not
   now is a `NOTE`: read it.
5. Replication is done without an error.

## 4. After the window

### 4.1 Read the evidence

```bash
E=docs/lab/results/$(date +%Y%m%d)-fence-r1
cat "$E/state"
cat "$E/clean-stop/exercise/result.json"
```

Expected: `passed` for `facts`, `install`, the five cases, `window` and
`finish`. STOP and report if any is missing. The date is the one in `$RUN`.

### 4.2 Roll back the installation

```bash
tools/lab/fence-window.sh uninstall --run "$RUN"
tools/lab/fence-window.sh uninstall --run "$RUN" --apply
```

Expected: `RESULT PASS uninstall`. It copies the launch records into the
evidence, removes the key line, then exactly the files the install and the
helper made, and the local key. It refuses while a guest or supervisor runs,
if a broker store or an unknown file is there, or if another run installed it.

After a window that did not pass it only removes the key line and says
`STOP: the window did not pass`: the launch records stay on f3 for the review.
Then add `--reviewed`.

Check by hand:

```bash
ssh f3 'doas -n ls -d /var/db/homelabfs-fence'
ssh f3 'grep -c hfs-fence-host /home/paul/.ssh/authorized_keys'
```

Expected: `No such file or directory`, and `0`. If paul's home is elsewhere,
take the path from `getent passwd paul`. The first `finish` or `uninstall`
that removed the line says `authorized_keys is byte-identical to before`, also
if the file had no final newline; a
`NOTE` instead means someone else changed the file meanwhile: read it.

## 5. If something stops

### 5.1 Look first, then repeat finish

A lost terminal does not end the driver. Look for it first; both commands only
read:

```bash
flock -n "$HOME/.hfs-fence.lock" echo 'no driver lives' || cat "$HOME/.hfs-fence.lock"
tail -n 20 docs/lab/results/*-fence-r1/driver.log
```

If one lives, wait for its `RESULT` line with `tail -F`. If the file names a pid
that is gone, its last call still runs: wait 6 minutes. With `no driver lives`
and no `RESULT PASS` of `window` or `finish`, Rocky may be down. Repeat, from any
state, also after a reboot of the workstation or of f3:

```bash
tools/lab/fence-window.sh finish --run "$RUN" --apply
```

It is refused if this run had no window, or once `finish` has passed: then it
owes nothing, and a VM that is up or down is somebody else's.

| Message or state | Meaning | Do |
|---|---|---|
| `another driver holds` | see 5.1 | never start a second one from elsewhere |
| `CANCELLED: Rocky was not asked to stop` | a check failed before the stop; Rocky kept running | read the `FAIL` line; `uninstall --reviewed`; a new run number |
| `CANCELLED: Rocky was asked to stop once` | it did not stop in 120 s, or the answer was lost | nothing; `finish` ran. It waits up to 10 min for the late stop and starts Rocky again, or checks it if it runs on 4 min after the request |
| `Rocky is not healthy` right after a cancel | Rocky may still be shutting down | look at the VNC console; repeat `finish`. Never `vm poweroff`, never a second stop |
| `a guest is not proven down` | `hfs-test0` ignored both graceful ways twice, or f3 did not answer | Rocky stays down. Tell Paul. Keep everything; repeat `finish` once it is down |
| `left alone` | a guest runs that this run did not start | ask its owner; Rocky must not start beside it |
| `Rocky is down and was not started` | the lines above it: memory, swap, a foreign VM, busy replication, or `BAD` for a context, process or call that still shows Rocky or a guest | wait or have its owner clear it; repeat `finish`. Do not start Rocky by hand (two bhyves on one disk) |
| `Rocky is down, but this run did not stop it` | somebody else did | ask; `finish` never starts it then |
| `key is STILL ENABLED` | the line in `authorized_keys` stayed | repeat `finish`, or `uninstall --apply` |
| `finish has not passed` (from `uninstall`) | Rocky may be down | `finish` first; `--reviewed` only when Rocky was checked by hand |
| `Rocky is not healthy` | the `FAIL` lines above it say what | rescue console: `ssh -L 5900:127.0.0.1:5900 f3`, then a VNC client on `localhost:5900` |
| `replication is not done` | read `finish/f3-after.txt` | repeat `finish` after the next cycle; never touch the sink |
| f3 rebooted | Rocky autostarts; no guest does | `finish`: it only checks |

An unexpected `UNKNOWN`, or any `STOPPED` in case 3 or 4, is a result to
report, not to repeat. Keep the guest's files, the launch records and the
evidence as they are.

### 5.2 After every failure: Rocky's state, and who tells the operator

"Log" is `driver.log` and the terminal. Every STOP of `window` or `finish` ends
with `Rocky on f3 now: STATE` when Rocky or the guest is the reason, then
`RESULT STOP`. "Down, kept" means that Rocky stays down on purpose.

| Point | One call fails or hangs | Ctrl-C, SIGTERM, dead `tee`, exit by a bug | Second start | Driver killed, workstation off |
|---|---|---|---|---|
| `plan`, `facts`, `install`, `uninstall` | up; log | up; prompt | refused; up | up; nothing to tell |
| `window` before the stop request | up; log `CANCELLED` | up; `finish` checks it; log | refused | up; 5.1 |
| stop request | asked once, never again. `finish` waits for the late stop, then up again or found running; log | the call ends first, then the same | refused | **down or going down; nobody tells** |
| guest start, cases 1 to 5 | down at most until `finish`; then up; log | the same; `hfs-fence` is ended first | refused; the guest is not touched | **down, a guest may be suspended; nobody tells** |
| `finish`, guest stop | repeated; up. After two full rounds: down, kept; log | ignored | refused | **down; nobody tells** |
| `finish`, Rocky's start | state read, then repeated for 10 min; up. Else down; log | ignored | refused | up or **down; nobody tells** |
| `finish`, checks | up; log says what failed | ignored | refused | up; 5.1 |
| after `RESULT PASS` | up | no driver | refused: owes nothing | no driver |

**Nobody tells** after SIGKILL, a crash, a power cut or sleep of the
workstation: no process is left that could. The signs are a prompt without a
`RESULT` line, or a log that has not grown for 15 minutes. So a person stays
with the window until `RESULT`, and then does 5.1. A sleeping workstation goes
on when it wakes; its time limits are over then, so `finish` may stop loudly
after one try: repeat it.

Other causes, at any point:

| Cause | Rocky | Who tells |
|---|---|---|
| f3 reboots | autostarts; no guest does | the case fails, `finish` checks Rocky's new boot; log |
| f3 or the network is away longer than 10 min | down | log: `f3 gives no answer`; repeat `finish` |
| swap, a foreign VM or little memory appears while Rocky is down | down | log: `admission:` names it, for 10 min or more; repeat `finish` |
| a cut call goes on on f3 | no start while it lives | log: `BAD lifecycle call still runs`; repeated |
| the evidence disk is full | up before the stop (100 MiB are needed); later down | only the terminal; free space, repeat `finish` |
| Ctrl-S, a dead terminal | no effect | the log |
| a driver of another user, another workstation, or a55's driver | **not excluded by the lock** | rule 1 of section 1; an install that is already on f3 is refused |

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
| nothing else names a VM | `ps -ax -ww -o pid,args` |
| no earlier install or broker store | `doas -n ls -la /var/db/homelabfs-fence` |
| sshd reads paul's `authorized_keys` | `grep -i AuthorizedKeysFile /etc/ssh/sshd_config` |
| `doas` allows the upload | `doas -n tee /dev/null < /dev/null` |
| VMs, memory, swap, contexts | `vm list`, `swapinfo -k`, `ls /dev/vmm` |
| replication done | `doas -n zrepl status --mode dump` |
| `/var/db`'s dataset and its `sync` | `zfs list -H -o name /var/db`, `zfs get sync DATASET` |
| `vm list` time while a guest runs | measured again in case 1, before the exercise |
| a suspended guest acts on an earlier SIGTERM after SIGCONT (bhyve ignores the signal and reads it as a kqueue event, which the kernel records first) | only cases 3 and 4 show it |

Read in vm-bhyve 1.7.5's published package (the version recorded on f3), not
on f3: `vm list` keeps saying `Running (PID)` for a process stopped with
SIGSTOP (`Suspended` means a saved state), and `vm stop` sends SIGTERM twice, a
second apart. The runbook's fact about a bhyve started from a descriptor needs
a zq3 launch; it stays unchecked, and this run does not use it.

## 7. Fakes

`tools/lab/test_fence_window.py` and `test_fence_endings.py` (section 5.2: each
failure, hang, signal and second start) run the real scripts, `vms.sh` and
`nfs7-window.sh` included. The VMs are real `sleep` processes.

| Fake | Assumes | Checked on the lab, before anything disruptive |
|---|---|---|
| `vm list`, snapshots, memory | W0's recording of 2026-12-18 | 2.2, VM states and `guest vm list row` |
| `vm start`, `vm stop` | `start` returns at once; `stop` returns before the VM is down | 2.2 reads the log; first real use is Rocky's stop |
| `ps`, `procstat` | titles `bhyve: NAME (bhyve)`; `_run NAME` is vm-bhyve's own process | 2.2, on Rocky's bhyve |
| `pgrep`, `pkill` | `-fx` matches the whole `pwait -v PID` | 2.2 `pwait command line`; the kill itself first in case 3 |
| `pwait`, `lockf`, `daemon` | output, `kqread`, lock closed in the child | 2.2, the real commands |
| `stat`, `sysctl`, `sysrc`, `sha256`, `zfs`, `getent`, `time` | FreeBSD's flags and output | 2.2, the real commands |
| signals on a suspended guest | a SIGTERM sent before SIGCONT acts after it (bhyve reads it as a kqueue event; the fake `sleep` as a pending signal) | not before case 3; a wrong one ends in `finish` |
| `ssh`: failed, cut and hung calls | a cut call returns 255, 124 or 137, and its remote side may go on | the options and the cut work on every call from 2.2 on; a real dead line is not tried |
| `ssh` to f3, tcsh | plain words reach `sh -s --` unchanged | 2.2, every call |
| forced command | tcsh expands `$SSH_ORIGINAL_COMMAND`; its startup files print nothing | 2.3, the refused preflight |
| `hfs-fence` | messages and files of the Go code (a test compares them) | 2.3; the dry run before each exercise |
| Rocky: `who`, `systemctl`, `grubby`, iormesh, LAN and boot checks | answer as recorded | 2.2, all of them |
| `zrepl status` | the recorded format | 2.2 |

```bash
python3 -B -m unittest discover -s tools/lab -p 'test_fence_*.py'
```

## 8. Evidence

In the run's folder; commit it after the run, whatever the result:
`driver.log` (all output of all steps, no `tee` needed), `plan.sha256sums`,
`run`, `state`, `journal`; `before-stop/`; `facts/` (f3's facts with the
`vm list` times, snapshot, Rocky's baseline); `install/` (config, refused
preflight); per case `config.json`, `enrolment.json`, `dry-run.out`,
`exercise/journal.jsonl`, `exercise/result.json`, `launch-dump.txt`,
`rocky-down.txt`; `finish/` (Rocky after the start, admission, f3 after);
`uninstall/launch-dump.txt`. The folder holds no key.
Write a `README.md` there with the results per case, and update the runbook's
status line.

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
