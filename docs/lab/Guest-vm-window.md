# guest_vm window on f3: run sheet (qc5)

> **Summary (not normative; the text below decides).** What: one window on f3 that
> measures the open conditions for `guestVMReleased`, with every command, the expected
> output and the STOP rules. It can be run from this sheet alone. When: for the review of
> this fill, then for the run. Sections: 1 what is measured, and with which guests; 2
> defaults and their price; 3 before the window (**3.0: every step in order, from the hashes
> and the tag to `window --apply`**); 4 the window, and how long Rocky is off;
> 5 after it; 6 if something stops, with the way back from every step; 7 what the window
> cannot answer, and the open conditions; 8 the fakes; 9 the fill: every value, and which
> ones are still to be read on f3.

**Prepared, not run.** Three reviews passed, and their conditions are worked in. On 2026-12-25
it was read again against `main` `af8560b3` and against what changed on f3
([3.0](#30-what-changed-on-f3-and-what-the-operator-does-in-order)); no tool had to change.
The short look at that passed with conditions, which are worked in. The constant `guestVMReleased` stays false,
whatever the window says: changing it is a change of its own, with its own review (condition 12).

The conditions are those of
[CSI records](../spec/CSI-records.md#before-guestvmreleased-may-become-true).

## 1. What is measured, and with which guests

| # | Where | Step | Guests |
|---|---|---|---|
| 1, 7, 10 | Off the lab | Met | - |
| 2 | f3 | `two-guests` | hfs-test0 and hfs-test1, Rocky off |
| 3 | f3 | `duplicate` | hfs-test0 and hfs-test1, Rocky off |
| 4, 5 | f3 | `end-reboot`, `end-shutdown`, `end-stop` | hfs-test0, Rocky off |
| 6 | f3 and Rocky | `install`, `guest-end`, and the part after Rocky's return | Rocky itself; no FreeBSD guest |
| 8 | By hand | [3.4](#34-by-hand) | - |
| 9 | f3 | `install`; the UUIDs by hand | Rocky runs |
| 11 | By hand | [5.3](#53-by-hand) | - |

Rocky is the only guest that can reach a daemon on f3: pf drops the lab guests' TCP
([why](../spec/CSI-records.md#where-the-daemon-with-guest_vm-runs-qc5)). So Rocky is the
canary's NFS client, and **the window's one stop and start of Rocky is the guest's reboot
of condition 6**. No second restart of Rocky is needed.

The order inside the window:

1. `install`, Rocky running: the daemon starts on f3, Rocky gets a stage.
2. The daemon's etcd stops. Rocky stops cleanly. The daemon sees the process end, writes
   down "rebooted", and cannot release the claim: it is in the middle of that end.
3. `guest-end`: the daemon gets SIGKILL there. etcd and the daemon start again, and the
   end must be finished: no stage, one unproven stage in the claim. Both then stop.
4. The cases with the FreeBSD guests.
5. `finish`: no guest is left, Rocky starts and is healthy.
6. The canary starts again. Rocky's new boot gets IO or JUKEBOX, then its own stage.

## 2. Defaults and their price

- **The rules of the lab hold.** Never three guests, never a guest beside Rocky, nothing
  is forced off, `/etc/pf.conf` is not touched, no production data, volume or consumer.
- **The daemon is a test binary.** `hfs-lab` is the test binary of `internal/daemoncli`.
  It runs the daemon's own `nfs-serve` with the real observer and lifts only the refusal
  of `guest_vm`. No installed binary can do that, and the product has no switch for it.
- **Its own user** is the uid 8750, which has no name on f3, with no other group, by
  `chroot -u` on `/`. No account is made. Root owns the binaries. Signals to the canary
  are sent as this user, so they can hit no process of anybody else.
- **Two ports on the LAN**: 10.20.0.133:32050 (NFS) and :32051 (API), from `install` to
  the end of the window. The export serves Rocky's address alone, from a reserved port;
  the API wants the run's certificate. The volume is new, empty and disposable.
- **Each canary process ends by itself after 4 h**, also if the workstation dies.
- **No mount on Rocky.** A hard mount could hold up its shutdown. A program sends the
  mount call and one FSSTAT instead. A kernel client is not measured here.
- **The run's keys are new**, last 24 h and are deleted by `uninstall`. The client's key
  goes through the workstation's memory and is written nowhere there.
- **The evidence is public.** The driver removes MAC addresses, f3's UUID and its boot ID from
  the canary's part only; `facts/f3.txt` and `facts/projected.txt` keep them (5.3).
- Log, lock, `owed`, Rocky's stop and start and `finish` are those of the
  [fence exercise](Fence-exercise-sheet.md), sourced from `fence-window.sh`.
- **Rocky does not come back by itself if the workstation dies** ([6.1](#61-the-workstation-dies-or-sleeps)):
  a job on f3 for that could start it beside a guest that a returning workstation still handles.

## 3. Before the window

Take about two hours. After a failed `install` take the next `rN`: no number is used twice.

### 3.0 What changed on f3, and what the operator does, in order

- **The ZFS cache is limited to 1.5 GiB** since 2026-12-25 13:16 UTC. What it gave back may
  stand unused in the kernel's zones. **No check counts that**, nor more of the cache than what
  is above its floor; hfs-test1's own 2 GiB are free pages only. So a check can refuse too
  early because of it, not too late. If it is `AFTER-STOP`, Rocky still runs; if it is Rocky's
  own start, section 6 has the way (`uma_reclaim`).
- **A restart of f3 takes the limit away**, and what was read or proved before it counts no more.
  So `kern.boottime` is read in steps 5 and 8. After a restart the operator first sets the limit
  again, `ssh f3 'doas -n sysctl vfs.zfs.arc.max=1610612736'`; no tool does it.
- **No condition needs a second pool.** Only the [launch guard](Fence-store.md#f3-has-one-device)
  does; f3 has one disk, so its window does not come and `end-reboot` says `again`.
- **Never edit zrepl's configuration;** a tool makes it. This window takes no snapshot. Whoever
  takes one by hand under the lab's datasets removes it, for nothing prunes it any more.
- **`da0` is a stick with encryption keys.** Nothing here touches it. Look only at the paths
  that are named here: no `find`, no listing of mounts or of other disks.
- `nfs7-serve.sh` and `guestgate-f3.sh` are not used. The canary's signals are its own: each goes
  out as uid 8750, after a look that the PID is that user's and runs the canary's binary.

| # | Do, one after the other | Go on if |
|---|---|---|
| 1 | On a branch from today's `main`: build, 3.2, first block. Put both new `hfs-lab` hashes and the commit into section 9, take the mark `OUT OF DATE` away, and merge that into `main` | The merge holds no other change |
| 2 | Check out the merged commit, build and compare again, first block. **Then tag it: that is the frozen commit.** Nothing is merged or pulled after that | Three times `: OK`. Else Go code came in between: step 1 again |
| 3 | On exactly the tag, not on the laptop: `HFS_ALL_KILLS=1 go test -race -timeout 55m ./...` and `python3 -B -m unittest discover -s tools/lab -p 'test_*.py'` | Both pass. A fix is a new commit: step 1 again |
| 4 | On any day, Rocky running: the UUIDs, and Paul's answer to form D. Keep both for the form, which is copied in step 6 | - |
| 5 | On the day: the `READ` commands of section 9, except `AFTER-STOP`, which `facts` writes in step 6. Note f3's start time. Swap is not 0: stop, see 3.5 | All as wanted |
| 6 | 3.2, second block; then copy the form and fill it in, 3.4 and 3.5 | A and B: no line is "no" or empty |
| 7 | Both dry runs, 3.3; then `install --apply`, 3.6 | `RESULT PASS install` |
| 8 | f3's start time again. `facts` again if it is older than 45 minutes. Then form B1 and B2, and B8 last | The same. **Another start time (more than the few seconds of a corrected clock): the run is over.** `uninstall --apply` (5.2; with `--reviewed` if `window --apply` was tried), back to step 5, then the next `rN` as `RUN` |
| 9 | `window --apply`, section 4; section 5 after it | - |

### 3.1 The place and the person

- **A person stays from `window --apply` to its `RESULT` line.** If the workstation dies,
  Rocky is down and nobody else is told.
- The workstation is on power. It must not sleep, shut down or lose its network until
  `finish` has passed: switch sleep and automatic updates off.
- Not in the hours of another window, a guest gate or a canary, which holds the lab for a day.
- Work in `tmux`, from `bash`, in one checkout, that of the frozen commit. Leave it alone
  until `finish` has passed: every later step refuses if a tool or binary changed.

A step is done with `RESULT PASS STEP` (exit 0), or `RESULT DRY RUN STEP: nothing was done`
(3) without `--apply`. `RESULT STOP STEP`, `... and a check FAILED` (1) and `REFUSED ...` (2:
the step did not begin) are a STOP. **So is any other end**, also a prompt without a `RESULT`
line. Only `owed` and `plan` have none. Each step writes `docs/lab/results/YYYYMMDD-guest-vm-rN/driver.log`.

### 3.2 Build, plan, facts

```bash
cd "$(git rev-parse --show-toplevel)"
git status --short
git log -1 --format=%H
mkdir -p /tmp/qc5
CGO_ENABLED=0 go test -c -trimpath -o /tmp/qc5/hfs-lab.linux ./internal/daemoncli
env GOOS=freebsd GOARCH=amd64 CGO_ENABLED=0 go test -c -trimpath -o /tmp/qc5/hfs-lab.freebsd ./internal/daemoncli
env GOOS=freebsd GOARCH=amd64 CGO_ENABLED=0 go test -c -trimpath -o /tmp/qc5/hfs-vmproc.freebsd ./internal/vmproc
sha256sum /tmp/qc5/hfs-*
awk -F'`' '$2 ~ /^hfs-/ && length($4) == 64 {print $4 "  /tmp/qc5/" $2}' docs/lab/Guest-vm-window.md | sha256sum -c
```

Step 6, on the day, in the same checkout; `/tmp/qc5` may have changed since:

```bash
RUN=guest-vm-$(date +%Y%m%d)-r1
awk -F'`' '$2 ~ /^hfs-/ && length($4) == 64 {print $4 "  /tmp/qc5/" $2}' docs/lab/Guest-vm-window.md | sha256sum -c
tools/lab/guest-vm-window.sh owed
tools/lab/guest-vm-window.sh plan --run "$RUN" --bin /tmp/qc5
tools/lab/guest-vm-window.sh facts --run "$RUN"
```

| Command | Expected |
|---|---|
| `git status`, `git log` | Nothing; the commit |
| `sha256sum -c` | Three lines that end with `: OK`: the binaries are those of section 9. In step 1 the old hashes still say `FAILED`. **`plan` does not compare them: no `plan` without three `OK`** |
| `owed` | `none of the N runs in ... owes a finish`. A user without an earlier run gets `NO RECORD` or `NO RUN`: then make sure by hand that Rocky runs |
| `plan` | `plan .../plan.sha256sums sha256 HASH`. Compare the lines of that file with those of the review |
| `facts` | 14 `PASS` lines, no `FAIL` or `BAD`, then `RESULT PASS facts` |

STOP on any `FAIL`, `BAD` or `REFUSED`. Only these causes may be cleared before a repeat: an
open session that names a VM, a login on Rocky, a running transfer. **`facts` counts for one
hour**, for `install` and for `window`; the canary does not disturb a repeat between them.

### 3.3 Dry runs

```bash
tools/lab/guest-vm-window.sh install --run "$RUN"
tools/lab/guest-vm-window.sh window --run "$RUN"
```

Expected: each change as a `+` line, then twice `RESULT DRY RUN ...: nothing was done`. The
second also shows `PASS the look at f3's processes is N s old ..., limit 60`. If N is above 40,
find out what is slow: above 60 the window cancels itself.

### 3.4 By hand

Condition 8, and a part of condition 9. Copy [the form](guest-vm-by-hand.txt) into the evidence
folder, which `plan` made, and fill it in: **no name, address, MAC or UUID; it is public.**

```bash
cp docs/lab/guest-vm-by-hand.txt "docs/lab/results/$(echo "$RUN" | awk -F- '{print $3 "-guest-vm-" $4}')/by-hand.txt"
```

**The operator's list** ([why](../spec/CSI-records.md#when-the-named-vm-is-proved-wrongly)),
for `rocky` and 10.20.0.123. The last command sends three ARP questions and changes nothing:

```bash
ROCKY=(ssh -o UserKnownHostsFile=docs/lab/rocky-known_hosts -o HostKeyAlias=rocky root@rocky.lan)
"${ROCKY[@]}" 'ip -o -4 addr show; ip -br link; sysctl net.ipv4.ip_forward'
ssh f3 'doas -n vm list'
ssh f3 'ping -c 1 10.20.0.123'
ssh f3 'arp -n 10.20.0.123'
ssh f3 'ifconfig -n vm-public addr'
ssh f3 'ifconfig -n -a'
"${ROCKY[@]}" 'arping -D -c 3 -I INTERFACE 10.20.0.123'
```

The six points of the list are lines A1 to A6 of the form, each with what must be seen. The
commands answer A1 to A3 and a part of A4; the rest is what the operator knows.

**The UUIDs.** `HOST` is every FreeBSD host that could ever serve this volume: f0, f1, f2
and f3. (The lab's FreeBSD guests run no VM and are not meant.) The command reads one number
and touches neither f0's NFS nor f2's replication sink:

```bash
for h in f0 f1 f2 f3; do ssh "$h" sysctl -n kern.hostuuid; done | sort | uniq -c
```

Expected: four lines that all begin with `1`. **All must differ** before `guest_vm` is set on
these hosts; the window itself does not depend on it. A host that is off gets its own note.

### 3.5 Compare by eye

The driver cannot judge these. One that does not hold is a STOP, with Rocky still running.

1. **Nobody else.** No other window runs, **no guest gate or canary is prepared**, no driver of
   another user or workstation lives, and the owner of `iom1` to `iom3` knows. The lock is one
   for all lab drivers, but only of this user on this workstation. `ssh f3 'doas -n jls'` must
   show no jail `hfsnfs7`: a prepared guest gate and an open NFS7 window have one.
2. **Processes on f3:** `ssh f3 'ps -ax -ww -o pid,args'`. With the word `rocky` only
   `bhyve: rocky (bhyve)` and vm-bhyve's `_run rocky`; nothing with `hfs-test0` to
   `hfs-test2`. Open no session that names a VM until `RESULT`: it would keep Rocky down.
3. **Memory:** the driver checks this one, in `facts` and again directly before Rocky's stop:
   `AFTER-STOP` is at least **14.25e9** bytes. Rocky's start itself needs 13 GiB (13958643712),
   and that is too near: what is left then was up to 0.35e9 lower than this number after a
   window with much writing ([r6](results/20261225-power-cut-r6/driver.log)), and 0.7e9 in
   [r5](results/20261224-power-cut-r5/driver.log), where Rocky stayed down for 11 minutes more.
   Below 14.25e9 it is a `FAIL`, and Rocky runs on. Look at what the zones hold unused:
   `ssh f3 'vmstat -z' | awk -F'[:,]' '{b += $2 * $5} END {printf "%.0f\n", b}'`. If that is
   what is missing, wait one hour, not longer, and repeat `facts`: the kernel begins after 15
   idle minutes, and after the first 0.4 GB gives back about 1 GB an hour
   ([measured](Power-cut.md#6-if-something-stops)). `uma_reclaim` was only ever used with every
   VM stopped, so **not while Rocky runs**. If the hour does not help, or **swap is in use**,
   there is no window that day. Before r6 Rocky was stopped for a minute to empty the swap; such
   a stop is a step of its own, which the operator decides.
4. **`facts/f3-facts.txt`:** read each `NOTE`, the date and the five `vm list` times; they
   lie well below 1.5 s. `NOTE no earlier guest stop` is allowed.
5. **`facts/rocky.txt`:** Rocky is compared with this later. The kernel is the expected
   one, every `failed` unit is known, and the `running` list is the normal one. A fault in
   it now would later count as healthy.
6. **Rescue:** open the VNC console once and see a login prompt:
   `ssh -L 5900:127.0.0.1:5900 f3`, then a VNC client on `localhost:5900`.
7. **Room:** 4 GiB in f3's `/var/tmp` (`facts` checks it), and at least 1 GiB `AVAIL` for
   hfs-test0 and for hfs-test1 in `zfs list`, which no tool checks. Without it a guest may
   not boot or not stop.
8. **Replication:** no error in the last cycle, by the command of row B8 in section 9. **Never
   without its `--mode dump`:** that opens a screen in which a key can wake or reset a job. Start
   just after a cycle, not just before the next (every 10 minutes).

### 3.6 The canary

```bash
tools/lab/guest-vm-window.sh install --run "$RUN" --apply
```

Expected, among other lines, and then `RESULT PASS install`:

```text
PASS TestRealTable as root and as the daemon's user
PASS VM 2 with the address of VM 2: right
OK etcd runs, pid N
OK serve runs, pid N
PASS before a stage the export answers IO
PASS the staged export serves Rocky
PASS the claim names the stage
```

VM 0 is hfs-test0, 1 is hfs-test1, 2 is rocky. The numbers keep VM names out of f3's
process table, where the shared checks would take them for the VM.

On STOP the canary is stopped and Rocky was never touched. Read `install/`, then `uninstall`
([5.2](#52-remove-the-canary)). After `BAD etcd runs, and ps does not show its pid` (or
`serve`) no tool can stop that process, and `uninstall` refuses until it ends. Go on with the
window soon: each canary process ends by itself after 4 h.

## 4. The window

```bash
tools/lab/guest-vm-window.sh window --run "$RUN" --apply
```

In a second `tmux` pane, the same text from the log:

```bash
tail -F "$(sed -n '1s/.* log //p' "$HOME/.hfs-fence.lock")"
```

It always ends in `finish`: after a failed case, 45 minutes after Rocky's stop, and after
Ctrl-C or SIGTERM once the running call has ended. No key ends `finish` itself; waiting is
right. Leave Ctrl-\ alone.

| Case | Expected lines | What a FAIL means |
|---|---|---|
| Before Rocky's stop | `PASS the canary still serves Rocky`, `OK etcd ended`, six more `PASS` | `CANCELLED: Rocky was not asked to stop`. Rocky runs on; take a new run number |
| `guest-end` | `the end is decided and not complete`, `PASS the next daemon finished the end` | The daemon lost or never saw the end: the key stays refused |
| `two-guests` | Four `PASS VM ...`: 0-0 and 1-1 right, 0-1 and 1-0 wrong | A proved wrong VM is the worst result: the proof is not usable |
| `duplicate` | `the wrong proof was seen`, then right and wrong as before | See below |
| `end-reboot` | `ended=true` with another launch, `PASS ... again`. Once the [launch guard's lines](../spec/Fence-store.md#closing-the-open-paths) are on f3: `runs=none`, `PASS ... gone`, then a new start | An end is reported too early, never, or an old PID keeps the tap |
| `end-shutdown`, `end-stop` | `ended=true runs=none`, `PASS ... gone` | The same |
| `finish` | `PASS Rocky is healthy` | Section 6 |
| After Rocky's return | `PASS the new boot gets IO or JUKEBOX`, `PASS one stage of the new boot, one unproven stage` | The new boot is served without a stage, or gets none |

Each case ends with `PASS case NAME`. **The last line is `RESULT PASS window`.** It comes
only if the part after Rocky's return passed too.

A wrong direction counts only if the refusal says that the address is behind a tap which
another PID opened. A refusal for a missing table entry is a FAIL.

`FAIL the watch does not begin: no tap has the VM's PID`: f3 shows the PID of a tap in
another form than assumed. The guest was not asked to end. Condition 5 stays open.

**`duplicate` only observes.** hfs-test1 takes 172.31.253.11 too, for at most 90 s, on the
lab's own bridge. Before rounds 2 and 3 f3 forgets its ARP entry, so both guests answer anew
and either may win. The proof says who answers for the address, so hfs-test1 is expected to
be proved: that is what a wrong proof looks like, and why the operator's list exists. If it
is not seen, the case still passes with a `NOTE`, and **condition 3 stays open**. After it
the driver deletes f3's ARP entry of that address, and the right name must be proved again.

### 4.1 How long Rocky is off

| Part | Expected | Basis |
|---|---|---|
| Rocky's stop | 5 s | fence r2, power-cut r4 to r6 |
| `guest-end` | 1 min | Not measured on f3; its waits are 120 s and 60 s |
| `two-guests`, `duplicate` | 3 min | A guest answers 12 s after its start (fence r2) |
| Three `end-*` | 3 min | A clean stop took 10 to 20 s |
| Rocky's start until healthy | 1 min | fence r2: 35 s |
| **In all** | **about 8 min; plan 30** | fence r2 with five cases: 7 min; power-cut r6 with 12 cuts: 17 |

30, because memory can hold up the start: 11 minutes in power-cut r5 (section 6). With every
limit used up it is about two hours: 45 minutes in which cases may begin, up to 15 for the
last one, and an hour for a `finish` that repeats each call for up to 10 minutes. It then ends
in a loud STOP. After a `RESULT STOP` with Rocky down: section 6. All times are from before the
limit of the cache, which may add some seconds.

## 5. After it

### 5.1 The end state

```bash
tools/lab/guest-vm-window.sh owed
ssh f3 'doas -n vm list'
"${ROCKY[@]}" 'uptime; systemctl is-system-running; systemctl --failed'
```

Expected: `none of the N runs ... owes a finish`; `rocky` has a PID, `hfs-test0` to
`hfs-test2` are `Stopped`; Rocky is up since the window, `running` or `degraded` as in
`facts/rocky.txt`, with no new failed unit.

### 5.2 Remove the canary

```bash
tools/lab/guest-vm-window.sh uninstall --run "$RUN"
tools/lab/guest-vm-window.sh uninstall --run "$RUN" --apply
ssh f3 'ps -ax -o uid,pid,args' | grep '^ *8750 '
ssh f3 "doas -n ls -d /var/tmp/hfs-$RUN"
"${ROCKY[@]}" "ls -d /var/tmp/hfs-$RUN"
```

Expected: `RESULT DRY RUN uninstall: nothing was done`, then `RESULT PASS uninstall`; then
no line of uid 8750, and twice `No such file or directory`. It removes the run's folder on
f3 and on Rocky, with keys and volume.

After a window that did not pass it says `STOP: the window did not pass` and keeps both
folders for the review. After the review: `uninstall --run "$RUN" --reviewed --apply`.

### 5.3 By hand

Condition 11: Paul confirms that a volume takes at most
[128 unproven stages](../spec/CSI-records.md#the-guests-vm-process-xb5), that each reboot
of the guest with a stage adds one, and that no tool removes one. One line in `by-hand.txt`,
signed "the operator". An agent cannot confirm this for him.

Before the evidence is committed, look through it for names, addresses, **MAC addresses and
UUIDs**: first `facts/f3.txt` and `facts/projected.txt`, where `facts` writes f3's `ifconfig -a`
and `rocky.conf` unfiltered. Put one fixed word for each, `MAC` and `UUID` as in power-cut r6.
Then the table of conditions gets the evidence folder for each met row. A row without its
output stays open.

## 6. If something stops

**Never** start or stop Rocky by hand, and never `vm poweroff`. Look first; this only reads:

```bash
tools/lab/guest-vm-window.sh owed
```

| It prints | Do |
|---|---|
| `A DRIVER LIVES` | Start nothing. Run the `tail -F` it shows, wait for `RESULT`, then `owed` again |
| `OWES FINISH RUN (...): cd ...` | **Rocky may be down.** Copy everything from `cd` on and run it as it is. It is `finish --apply` and can be repeated |
| `OWES FINISH ?`, or a run whose folder is not there | The same, and the run was not found: look where the line says, bring the folder back, `owed` again |
| `OWES ROLLBACK`, `CLEANUP`, `UNDO-W3` or `CLOSE-LINE` | Not this window's: an NFS7 window, a guest gate or a canary was cut off, and no window starts before that is settled. **Rocky may be down.** [The fence sheet](Fence-exercise-sheet.md#51-is-rocky-down-look-first-then-repeat-finish) says what to do with each |
| `CLOSED BY HAND RUN` | Nothing: when and why that debt was ended |
| `NO RUN`, `NO RECORD` | Another checkout, user or workstation than that of the window: go there |
| `none of the N runs ... owes a finish` | Nothing: this run did not leave Rocky down |

| Message | Do |
|---|---|
| `another driver holds` | One lives, or the last call of a dead one still runs: up to 5 min after a watched end. Follow the log, then again |
| `hfs-test1 does not stop; it is not forced` | Rocky stays down. Look at the guest's console on f3 (`doas vm console hfs-test1`), let it shut down, then `finish --apply` |
| `hfs-test1 not stopped, and not this run's` | Ask who started it |
| A guest start says `both locks stay held`, or does not return for 11 min | [A waiting launch guard](Fence-store.md#a-launch-that-does-not-end) (off today). Do not start Rocky and kill nothing; look there first |
| `a guest is not proven down` | Rocky stays down. Tell Paul, keep everything; the same command once the guest is down |
| `Rocky is down and was not started` | The lines above say why: memory, swap, another VM, replication, a session that names a VM. Clear that, then the same command |
| `admission: available N < 13 GiB` | The rule is not lowered. The kernel keeps freed ZFS buffers. With **every VM `Stopped`**, once: `ssh f3 'doas -n sysctl debug.uma_reclaim=1'`. It releases only what is unused and keeps no setting ([why](Power-cut.md#6-if-something-stops)); after power-cut r4 it freed 2.0 GB. Then the same command |
| `admission: swap in use` | Swap does not empty itself. [6.3](#63-empty-f3s-swap-while-rocky-is-down), then the same command |
| `REFUSED free pages N bytes, want 2 GiB for hfs-test1 itself` | The window ends and Rocky comes back, if f3 has 13 GiB for it; if not, the driver says so and `finish --apply` brings it back once there is memory. ZFS held the memory. Another window when f3 has written less before it |
| `Rocky is down, but this run did not stop it, or started it again since` | Somebody else stopped it. No tool starts it: a person decides |
| `cannot be written (a full disk?)` | Free space on the workstation, `owed`, then the same command |
| `NOTE the canary was not seen to end on f3`, `NOTE ... does not run as the canary` | It does not hold up Rocky. It ends by itself after 4 h. `uninstall --apply` later |

Every other message: [the fence sheet](Fence-exercise-sheet.md#51-is-rocky-down-look-first-then-repeat-finish).

### 6.0 The way back from every step

`FINISH` is `tools/lab/guest-vm-window.sh finish --run "$RUN" --apply`, as `owed` prints it.
It can be repeated, stops this run's guests first, and starts Rocky only when `vm list`, the
vmm contexts and the process table show none: **no way back starts Rocky beside a guest**.

| Step | Rocky | A failure, or Ctrl-C | Workstation dead, or f3 not reached for more than 10 min |
|---|---|---|---|
| `plan`, `facts`, dry runs | Runs | Nothing to undo | Nothing to undo |
| `install` | Runs | The driver stops the canary | Rocky runs. The canary ends after 4 h; then `uninstall --apply` |
| `window` until Rocky's stop is asked for | Runs | `CANCELLED`, and `finish` | Rocky runs; `owed`, `FINISH` |
| Rocky's stop | Goes down | Asked once only. `finish` waits up to 10 min for a late stop, then starts it | **Down or going down.** `owed`, `FINISH` |
| `guest-end` | **Down**, no guest | `finish` stops the canary, starts Rocky | **Down**, no guest runs. `FINISH` |
| `two-guests`, `duplicate` | **Down**, both guests may run | `finish` stops hfs-test1, then hfs-test0, then starts Rocky | **Down, both may run.** The doubled address goes after 90 s. `FINISH` |
| `end-*` | **Down**, hfs-test0 may run | The same | The same. `another driver holds` for up to 5 min first |
| `finish`: the guests | **Down** | Not ended by a key; two graceful rounds, then a STOP | **Down.** `FINISH` |
| `finish`: Rocky's start | Down, then up | Tried again for 10 min, then a STOP | Up or **down**. `FINISH` reads its state first and never starts it twice |
| After `finish passed` | Runs | The canary stops; `RESULT STOP window` | Rocky runs, `owed` names nothing. The canary ends after 4 h; `uninstall --reviewed --apply` |

If only the connection to f3 is lost, the driver lives: each call is given up after 15 s of
silence and repeated for up to 10 minutes. Then `RESULT STOP`, and `FINISH` when f3 is back.

### 6.1 The workstation dies or sleeps

Ctrl-C, SIGTERM and a lost terminal lead to `finish`. After **SIGKILL, a crash or a power
cut** following Rocky's stop, **Rocky stays down, a lab guest may still run, and nobody is
told**. While the workstation **sleeps** it is the same; the driver then goes on, may be past
its limits, and stops loudly. As soon as the workstation is back, in the same checkout and as
the same user: `owed`, then the command that it prints.

**The workstation does not come back.** From another one no tool knows which guest was this
run's, so a person decides: Paul, or whom he names. The dead workstation must be **off**, not
asleep: a driver that wakes goes on. In a checkout with the same keys, one by one:

```bash
ssh f3 'doas -n vm list'
ssh f3 'doas -n arp -d 172.31.253.11'
ssh -o UserKnownHostsFile=docs/lab/f3-known_hosts -J paul@f3 root@172.31.253.12 'shutdown -p now'
ssh -o UserKnownHostsFile=docs/lab/f3-known_hosts -J paul@f3 root@172.31.253.11 'shutdown -p now'
ssh f3 'doas -n vm list; ls /dev/vmm; swapinfo -k; ps -ax -ww -o pid,args'
ssh f3 'doas -n zrepl status --mode dump'
ssh f3 'sysctl -n hw.pagesize vm.stats.vm.v_free_count vm.stats.vm.v_inactive_count kstat.zfs.misc.arcstats.size kstat.zfs.misc.arcstats.c_min' | paste -s -d ' ' - | awk '{a = $4 - $5; if (a < 0) a = 0; printf "%.0f\n", ($2 + $3) * $1 + a}'
tools/lab/vms.sh --approved-action start-rocky
```

1. Wait 5 minutes after the workstation went off: a cut call may still start a guest.
2. `arp -d` always: after `duplicate` f3 may still send hfs-test0's packets to hfs-test1. That
   it finds no entry is fine. The two `shutdown` lines only for a guest that `vm list` shows
   with a PID. One that gives no answer gets the second graceful way,
   `ssh f3 'doas -n vm stop hfs-test1'` or `ssh f3 'doas -n vm stop hfs-test0'`, and time.
3. Go on only if all three guests and Rocky are `Stopped`, `/dev/vmm` is empty or not there,
   no process names a VM, swap is 0 (else [6.3](#63-empty-f3s-swap-while-rocky-is-down)), no
   transfer runs, and the number is at least 13958643712. `vms.sh` looks only at the guests' state. **If one does not hold, Rocky stays down.**
4. When the old workstation is back: `owed` there still names the run. `FINISH` then finds
   Rocky running, compares it and ends the debt.

### 6.2 f3 crashed or rebooted in the window

vm-bhyve then says `Locked (f3...)` for a guest that ran.

- **Rocky came up by itself** (its autostart): `finish --apply` as above. It takes a
  `Locked` hfs-test0 or hfs-test1 for down if the lock is this host's and no vmm context or
  process of the guest is left, compares Rocky and ends the debt.
- **Rocky did not come up:** `finish` says `Rocky is down and was not started`, for `vms.sh`
  starts it only beside three `Stopped` guests, and not if Rocky itself is `Locked`. Tell
  Paul: the lock is his to clear, after a look that nothing of the VM is left. Then
  `finish --apply`.
- **Rocky runs, and `finish --apply` still ends in STOP** for a cause that is known and
  wanted, such as a new kernel after the reboot. Only then close the debt by hand. Look
  first: `ssh f3 'doas -n vm list'` shows `rocky` with a PID and no guest that runs, and
  Rocky is healthy as in 5.1. Then:

```bash
tools/lab/guest-vm-window.sh finish --run "$RUN" --close-by-hand 'f3 crashed in the window; Rocky runs and was looked at by hand; finish fails only for CAUSE'
tools/lab/guest-vm-window.sh finish --run "$RUN" --close-by-hand 'f3 crashed in the window; Rocky runs and was looked at by hand; finish fails only for CAUSE' --apply
```

Put the cause for `CAUSE`; the text becomes public. It starts and stops nothing, and is
refused while Rocky does not run or a guest is not proven down. It ends with
`RESULT PASS close-by-hand`, and `owed` then says `CLOSED BY HAND`. The run has not passed:
`uninstall --reviewed --apply` after the review.

### 6.3 Empty f3's swap while Rocky is down

Look directly before it, and only go on if both hold: `ssh f3 'doas -n vm list'` shows
**every VM `Stopped`** and no driver lives (`owed`); and the memory number of 6.1 is larger
than the used KiB of `ssh f3 'swapinfo -k'` times 1024, for all of it must fit into memory.

```bash
ssh f3 'doas -n /bin/sh -s' <<<'swapoff -a; swapon -a; swapinfo -k'
```

Send it exactly so. f3's login shell is tcsh, which once split such a line, and f3
[lost its swap](Run-sheet-passes.md#f3-strings-and-csh-cu4-r29-2). Here only `sh` reads
the three commands, and `swapon` runs also if `swapoff` fails. **It must end with the same
device as before (`/dev/ada0p3` in r6) and 0 used.** No device: the same line once more, and
if it is still missing, tell Paul; Rocky stays down. Still used: memory is short; look again.

## 7. What the window cannot answer

**Decided off the lab**, so the window need not show it:

- **"A guest that restarts without the end of its process stays blocked"** (last sentence
  of condition 4). The observer reads only the host's process table, never the guest, so a
  new boot in the same process is the same launch and not an end (`TestGuestReboot` in
  `internal/vmproc`). The host then keeps the old stage and refuses the new boot, whatever
  boot ID it says (`TestGuestReboot` in `internal/csihost`, `TestCSIGuestReboot` in the whole
  daemon). Every way to reboot the FreeBSD guest here ends its process, and a trick inside
  the kernel could hang the guest and keep Rocky down.
- **What condition 5 needs before the end:** the watch begins only if a tap has the VM's
  PID (`TestWatchNeedsTheTapFirst`), so a `PASS` of an `end-*` case is also one for
  condition 5.
- **The canary volume is disposable** (condition 8, first half): `setup` refuses a folder
  that exists, and the volume is made in it.

**Open after a green window**, unless the named person or thing adds it:

One window is enough for all that f3 can show, 2 to 6 and 9. **Only 3 can need another one.**
After a green window without the `NOTE`, with form A all "yes" (8), four UUIDs that differ (9)
and Paul's answer in form D (11), all on `main`, **only 12 is open**.

| # | This window? | What is done | Met when | What stops the run |
|---|---|---|---|---|
| 3 | Yes, `duplicate`. **Another one if it ends with the `NOTE`**, or the reviewer of 12 accepts the tests (`TestReviewWhatProvesAWrongVM` shows that a doubled address can prove the wrong VM) | hfs-test1 takes hfs-test0's address too; three looks at both names | `the wrong proof was seen`, and `PASS case duplicate` | The address does not go, or afterwards the right name is not proved: FAIL, `finish`. The `NOTE` does not stop it |
| 8 | Before it, Rocky running; no VM is touched | The operator's list, 3.4. That the volume is disposable is met | `by-hand.txt` says that all six points hold | One that does not: no `window --apply`. `guest_vm` would then name a wrong VM |
| 9 | `install`, and the UUIDs on any day | `TestRealTable` as root and as uid 8750; four UUIDs, 3.4 | `PASS TestRealTable as root and as the daemon's user`; four lines that begin with `1` | A `FAIL` or skip ends `install`, Rocky untouched. Two equal UUIDs do not stop the window: no `guest_vm` on those hosts |
| 11 | No, on any day, without f3 | Paul reads the limit of 128, 5.3 | His line in `by-hand.txt` | Nothing in the window |
| 12 | Never | Review of the change that sets the constant, after the evidence of all others is on `main` | That review passes | `guestVMReleased` stays false until then |

**Not measured, and no condition asks for it:**

- An end that completes within one life of the daemon, without a kill. The Go tests have
  it; the lab would need a second restart of Rocky.
- A kernel NFS client on Rocky across this reboot, and any load. IO or JUKEBOX for the
  *old* boot: it cannot ask any more, so the new boot asks for the ended stage.
- `TestRealTable` on another host than f3.

## 8. The fakes

`tools/lab/test_guest_vm.py` and `test_guest_vm_aborts.py` run the real scripts against
fakes. The head of the first lists what they assume of f3, with the step that sees it first.
Only two are first seen after Rocky's stop: that an added address answers ARP at once
(`duplicate`), and `Locked (HOST)` after a crash of f3. The canary itself is rehearsed in Go
with a made-up VM: `TestGuestVMLabRehearsal`, as root.

## 9. The fill

`READ` marks a value that only the hosts can give. Nothing here has read them: "last seen"
is from the evidence in the repository. Every command changes nothing on the hosts, but some
print MAC addresses, UUIDs or names: paste no output into the form. `ROCKY` is set in 3.4.

**Known now**

| Value | Fill |
|---|---|
| Run | `guest-vm-YYYYMMDD-r1`, the day of the window |
| Commit | The tag of step 2 |
| `hfs-lab.linux` | `8869e34f82f7cbcae1566c3e4d4cae8c69ccb76a73684c3e0f1dc8f1cec2d2fc` **OUT OF DATE: never take it, step 1 puts the new one here** |
| `hfs-lab.freebsd` | `190fc55ad11a3302626eafeb9cd736b6a13f2820f3062c70c3f5020137d2b83f` **OUT OF DATE: never take it, step 1 puts the new one here** |
| `hfs-vmproc.freebsd` | `61c56c5ac2ff4aed416c552310845e93360942d7ba1cd7be58b1d4726bd41885` |
| Go for these three | `go1.27.5`, with the commands of 3.2, at `af8560b3`. `main` had other Go code already at `2555ac08`, so both `hfs-lab` are wrong there, and `sha256sum -c` says `FAILED`. A commit that changes only text leaves the binaries as they are |
| Addresses, ports, uid | f3 10.20.0.133, Rocky 10.20.0.123, guests 172.31.253.11 and .12; 32050, 32051, 32379, 32380, free as `facts` checks; 8750 |

**To be read on the day**

The first column names the line of [the form](guest-vm-by-hand.txt). Its lines marked `[you]`
have no command: they ask what only a person knows.

| Form | Value | Command | Last seen | Wanted; else STOP |
|---|---|---|---|---|
| B1 | READ: who else works | `tools/lab/guest-vm-window.sh owed`; `ssh f3 'doas -n jls'` | - | `none of the N runs`; no jail `hfsnfs7` |
| B10 | READ: f3's start time | `ssh f3 'sysctl -n kern.boottime'` | Not recorded here | Write it down in step 5; the same in step 8, but for a few seconds |
| B3 | READ: VM states and swap | `ssh f3 'doas -n vm list; swapinfo -k'` | Rocky up, all others `Stopped`; 0 used | The same |
| B3 | READ: `AFTER-STOP` | `facts`, in `facts/f3-facts.txt` | 14.74e9 before power-cut r6, before the limit of the cache | At least 14.25e9 (3.5); the driver checks it |
| B3 | READ: limit and size of the cache, its floor | `ssh f3 'sysctl vfs.zfs.arc.max kstat.zfs.misc.arcstats.size kstat.zfs.misc.arcstats.c_min'` | Limit 1.5 GiB; size and floor not recorded since | 1610612736, and at most about that size. A limit of 0: f3 started again since. Set it first (3.0), then all of step 5 |
| B3 | READ: unused in the zones | The `vmstat -z` line of 3.5 | Never recorded | Write it down |
| B2 | READ: processes that name a VM | `ssh f3 'ps -ax -ww -o pid,args'` | Rocky's two | The same |
| B7 | READ: room for the canary | `ssh f3 'df -h /var/tmp'` | Never recorded | 4 GiB |
| B7 | READ: room of the guests | `ssh f3 'zfs list -r -o name,used,avail,quota zroot/bhyve/homelabfs-lab'` | hfs-test0 14.4 GiB after r6; hfs-test1 never recorded | 1 GiB each |
| B9 | READ: hfs-test1's last stop | `ssh f3 'doas -n tail -n 5 /zroot/bhyve/homelabfs-lab/hfs-test1/vm-bhyve.log'` | Never looked at | Its last run ended by itself; no error in the last start |
| B9 | READ: a guest's extra settings | `ssh f3 'doas -n grep -e on_restart -e bhyve_options /zroot/bhyve/homelabfs-lab/hfs-test0/hfs-test0.conf /zroot/bhyve/homelabfs-lab/hfs-test1/hfs-test1.conf'` | None | Nothing printed. Lines of the launch guard: the scripts start no guest then |
| - | READ: the launch guard's store | `ssh f3 'ls -d /var/db/homelabfs-fence'` | Absent on 2026-12-25 | `No such file or directory` |
| B10 | READ: f3's release | `ssh f3 'uname -r'` | 15.1-RELEASE-p2 | The same. After an upgrade: first the [runbook](../spec/CSI-records.md#runbook) |
| B5 | READ: Rocky's kernel | `"${ROCKY[@]}" 'uname -r; grubby --default-kernel; who'` | 5.14.0-741.35.1.el9_9 | Both the same; nobody logged in |
| A | READ: `INTERFACE` for 3.4 | `"${ROCKY[@]}" 'ip -o -4 addr show'` | `enp0s5` | The one with 10.20.0.123 |
| A | READ: forwarding on Rocky | `"${ROCKY[@]}" 'sysctl net.ipv4.ip_forward'` | Never recorded | Write it down. 1 is usual with k3s and no fault: Rocky is itself the client |
| B8 | READ: replication | `ssh f3 'doas -n zrepl status --mode dump'` | Done, no error | The same, just after a cycle |
| C | READ: four UUIDs | 3.4 | Never compared | All differ. No STOP for the window (section 7) |
