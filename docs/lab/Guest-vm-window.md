# guest_vm window on f3: run sheet (qc5)

> **Summary (not normative; the text below decides).** What: one window on f3 that
> measures the open conditions for `guestVMReleased`, with every command, the expected
> output and the STOP rules. It can be run from this sheet alone. When: for the review of
> this fill, then for the run. Sections: 1 what is measured, and with which guests; 2
> defaults and their price; 3 before the window; 4 the window, and how long Rocky is off;
> 5 after it; 6 if something stops, with the way back from every step; 7 what the window
> cannot answer, and the open conditions; 8 the fakes; 9 the fill: every value, and which
> ones are still to be read on f3.

**Prepared, not run.** Three reviews passed with conditions, which are worked in. The last
([its report](https://github.com/snonux/homelabfs/blob/qc5-review-window-2/REVIEW-qc5-window-2.md))
asked for two more limits in the tools: 14.25e9 bytes before Rocky's stop (3.5), and 2 GiB of
free pages for hfs-test1 (section 6). **A short look at these changes comes before any run.** The constant `guestVMReleased` stays false, whatever the window says:
changing it is a change of its own, with its own review (condition 12).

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
- **The evidence is public.** The driver removes MAC addresses, f3's UUID and its boot ID.
- Log, lock, `owed`, Rocky's stop and start and `finish` are those of the
  [fence exercise](Fence-exercise-sheet.md), sourced from `fence-window.sh`.
- **Rocky does not come back by itself if the workstation dies** ([6.1](#61-the-workstation-dies-or-sleeps)).
  Nothing on f3 starts it after a deadline. Such a job would be a second place that starts
  Rocky, with its own copy of the memory, guest and replication rules, and it could start
  Rocky while a returning workstation still stops or starts a guest. That is not a small
  change, so it is not made: in doubt Rocky stays down.

## 3. Before the window

Take about two hours. Nothing below is run twice with one number: after a failed `install`
take the next `rN`.

### 3.1 The place and the person

- **A person stays from `window --apply` to its `RESULT` line.** If the workstation dies,
  Rocky is down and nobody else is told.
- The workstation is on power. It must not sleep, shut down or lose its network until
  `finish` has passed: switch sleep and automatic updates off.
- **The order of the windows.** Not in the hours of another one, and before the
  [launch guard's window](Fence-store.md#one-window-for-all-of-it): once its store is on f3,
  `facts` says `BAD /var/db/homelabfs-fence exists`, and this window cannot run any more
  without a change of the tools. After the [trim window](Power-cut-trim-window.md): that one
  wants nothing else to write to hfs-test0 before it, and this one boots hfs-test0.
- Work in `tmux`, from `bash`, in one checkout: that of the reviewed commit, merged with
  today's `main`. Leave it alone until `finish` has passed: no pull, no other branch.
  Every later step refuses if a tool or binary changed.

How a step ends:

| Last line | Exit | Meaning |
|---|---|---|
| `RESULT PASS STEP` | 0 | Done |
| `RESULT DRY RUN STEP: nothing was done` | 3 | No `--apply`; its checks passed |
| `RESULT DRY RUN STEP: nothing was done, and a check FAILED` | 1 | STOP |
| `RESULT STOP STEP` | 1 | STOP |
| `REFUSED ...`, or `OWES FINISH ...` after it | 2 | STOP; the step did not begin |

**Any other end is a STOP**, also a prompt without a `RESULT` line. Only `owed` and `plan`
have none. Each step writes `docs/lab/results/YYYYMMDD-guest-vm-rN/driver.log`.

### 3.2 Build, plan, facts

First the full suite and all tests of the lab drivers have passed on exactly this
commit (`AGENTS.md`, Tests).

```bash
cd "$(git rev-parse --show-toplevel)"
git status --short
git log -1 --format=%H
RUN=guest-vm-$(date +%Y%m%d)-r1
mkdir -p /tmp/qc5
CGO_ENABLED=0 go test -c -trimpath -o /tmp/qc5/hfs-lab.linux ./internal/daemoncli
env GOOS=freebsd GOARCH=amd64 CGO_ENABLED=0 go test -c -trimpath -o /tmp/qc5/hfs-lab.freebsd ./internal/daemoncli
env GOOS=freebsd GOARCH=amd64 CGO_ENABLED=0 go test -c -trimpath -o /tmp/qc5/hfs-vmproc.freebsd ./internal/vmproc
awk -F'`' '$2 ~ /^hfs-/ && length($4) == 64 {print $4 "  /tmp/qc5/" $2}' docs/lab/Guest-vm-window.md | sha256sum -c
tools/lab/guest-vm-window.sh owed
tools/lab/guest-vm-window.sh plan --run "$RUN" --bin /tmp/qc5
tools/lab/guest-vm-window.sh facts --run "$RUN"
```

| Command | Expected |
|---|---|
| `git status` | Nothing |
| `git log` | The reviewed commit. After a merge of `main` the merged commit is reviewed first, because `main` can change `nfs7-window.sh`, which this window uses |
| `sha256sum -c` | Three lines that end with `: OK`: the binaries are those of section 9. `plan` does not compare them |
| `owed` | `none of the N runs in ... owes a finish`. A user without an earlier run gets `NO RECORD` or `NO RUN`: then make sure by hand that Rocky runs |
| `plan` | `plan .../plan.sha256sums sha256 HASH`. Compare the lines of that file with those of the review |
| `facts` | 14 `PASS` lines, no `FAIL` or `BAD`, then `RESULT PASS facts` |

STOP on any `FAIL`, `BAD` or `REFUSED`. Do not work around a wrong fact. Harmless causes
that may be cleared before a repeat: an open session that names a VM, a login on Rocky, a
running transfer.

**`facts` counts for one hour**, for `install` and for `window`. Repeat it between them if
needed; the canary does not disturb it.

### 3.3 Dry runs

```bash
tools/lab/guest-vm-window.sh install --run "$RUN"
tools/lab/guest-vm-window.sh window --run "$RUN"
```

Expected: each change as a `+` line, then `RESULT DRY RUN install: nothing was done` and
`RESULT DRY RUN window: nothing was done`. The second also shows
`PASS the look at f3's processes is N s old ..., limit 60`. If N is above 40, find out what
is slow: above 60 the window cancels itself.

### 3.4 By hand

Condition 8, and the part of condition 9 that no tool here does. The form with every point is
[`guest-vm-by-hand.txt`](guest-vm-by-hand.txt). Copy it into the evidence folder, which `plan`
made, and fill it in: **no name, address, MAC or UUID, because the evidence is public.**

```bash
cp docs/lab/guest-vm-by-hand.txt "docs/lab/results/$(echo "$RUN" | awk -F- '{print $3 "-guest-vm-" $4}')/by-hand.txt"
```

**The operator's list**
([why](../spec/CSI-records.md#when-the-named-vm-is-proved-wrongly)), for `rocky` and
10.20.0.123. The last command sends three ARP questions and changes nothing:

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

| Point | True if |
|---|---|
| The address is Rocky's own and fixed | `ip addr` shows 10.20.0.123 once, on an interface of the VM, not as a second address that a failover tool moves. If it says `dynamic`, the DHCP server must have it reserved |
| Its MAC is seen everywhere | The MAC of that interface in `ip link`, in the `arp` line and in one line of `vm-public addr` is the same. That line names a `tapN` |
| The tap is Rocky's | `tapN` in `ifconfig -a` says `Opened by PID P`, and `vm list` shows `rocky` with `(P)` |
| Nothing else has the address or the MAC | `arping -D` ends with `Received 0 response(s)`; `vm list` shows no copy or clone of Rocky that runs, and you know of none elsewhere |
| Nothing is between Rocky and f3 | No NAT, router or proxy ARP: follows from the second and third point together |
| The address does not move | No CARP, VRRP or other failover address: you know of none |

**The UUIDs.** `HOST` is every FreeBSD host that could ever serve this volume: f0, f1, f2
and f3. (The lab's FreeBSD guests run no VM and are not meant.) The command reads one number
and touches neither f0's NFS nor f2's replication sink:

```bash
for h in f0 f1 f2 f3; do ssh "$h" sysctl -n kern.hostuuid; done | sort | uniq -c
```

Expected: four lines that all begin with `1`. **All must differ** before `guest_vm` is set on
these hosts; the window itself does not depend on it. A host that is off gets its own note. Write "all four differ", or which do not.

### 3.5 Compare by eye

The driver cannot judge these. One that does not hold is a STOP; Rocky still runs, so
nothing is lost.

1. **Nobody else.** No fence exercise, power-cut window or NFS7 window runs, **no guest
   gate is prepared**, no driver of another user or workstation lives, and the owner of
   `iom1` to `iom3` knows. The lock is one for all lab drivers (fence, power-cut, guest-vm,
   NFS7, guest gate), but only of this user on this workstation. `ssh f3 'doas -n jls'` must
   show no jail `hfsnfs7`: a prepared guest gate and an open NFS7 window have one.
2. **Processes on f3:** `ssh f3 'ps -ax -ww -o pid,args'`. With the word `rocky` only
   `bhyve: rocky (bhyve)` and vm-bhyve's `_run rocky`; nothing with `hfs-test0` to
   `hfs-test2`. Open no session that names a VM until `RESULT`: it would keep Rocky down.
3. **Memory:** the driver checks this one, in `facts` and again directly before Rocky's stop:
   `AFTER-STOP` is at least **14.25e9** bytes. Rocky's start itself needs 13 GiB (13958643712),
   and that is too near: what is left when Rocky starts was up to 0.28e9 lower than this number after a window with much writing
   ([r4](results/20261224-power-cut-r4/driver.log)), and 0.7e9 lower in
   [r5](results/20261224-power-cut-r5/driver.log), where Rocky then stayed down for
   11 minutes more. This window writes little, like fence r2, where it was 0.18e9 higher.
   Below 14.25e9 it is a `FAIL`, Rocky runs on: wait, for ZFS and the kernel give memory back slowly.
4. **`facts/f3-facts.txt`:** read each `NOTE`, the date and the five `vm list` times; they
   lie well below 1.5 s. `NOTE no earlier guest stop` is allowed.
5. **`facts/rocky.txt`:** Rocky is compared with this later. The kernel is the expected
   one, every `failed` unit is known, and the `running` list is the normal one. A fault in
   it now would later count as healthy.
6. **Rescue:** open the VNC console once and see a login prompt:
   `ssh -L 5900:127.0.0.1:5900 f3`, then a VNC client on `localhost:5900`.
7. **Room:** `df -h /var/tmp` on f3 (`facts` wants 4 GiB there; the binaries, the volume and
   the logs take well under 1), and in `zfs list` (section 9) at least 1 GiB `AVAIL` for
   hfs-test0 and for hfs-test1. No tool looks at the second. A guest without room for its
   disk may not boot or not stop.
8. **Replication:** `ssh f3 'doas -n zrepl status --mode dump'` shows no error in the last
   cycle. Start the window just after one, not just before the next (every 10 minutes).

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

The tools check this themselves: without a number behind `pid` the install fails with
`BAD etcd runs, and ps does not show its pid` (or `serve`). Rocky was not touched. That
process then cannot be stopped by these tools; it ends by itself after 4 h, and `uninstall`
refuses until then.

On STOP the canary is stopped and Rocky was never touched. Read `install/`, then
`uninstall` ([5.2](#52-remove-the-canary)). Go on with the window soon: the canary ends by
itself after 4 h.

## 4. The window

```bash
tools/lab/guest-vm-window.sh window --run "$RUN" --apply
```

In a second `tmux` pane, the same text from the log:

```bash
tail -F "$(sed -n '1s/.* log //p' "$HOME/.hfs-fence.lock")"
```

It always ends in `finish`. A failed case ends the window: no later case runs, and Rocky
comes back. No new case begins later than 45 minutes after Rocky's stop. Ctrl-C and SIGTERM
also go to `finish`, after the call that runs; `finish` itself cannot be ended by a key, and
waiting is right. Leave Ctrl-\ alone.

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
| Rocky's stop | 5 s | fence r2, power-cut r4, r5 |
| `guest-end` | 1 min | Not measured on f3; its waits are 120 s and 60 s |
| `two-guests`, `duplicate` | 3 min | A guest answers 12 s after its start (fence r2) |
| Three `end-*` | 3 min | A clean stop took 10 to 20 s |
| Rocky's start until healthy | 1 min | fence r2: 35 s |
| **In all** | **about 8 min; plan 30** | fence r2 with five cases: 7 min |

30, because memory can hold up the start: 11 minutes in power-cut r5 (section 6). With every
limit used up it is about two hours: 45 minutes in which cases may begin, up to 15 for the
last one, and an hour for a `finish` that repeats everything. It then ends in a loud STOP:
stopping the canary takes up to 7 minutes if f3 answers badly, waiting for hfs-test1 up to
7, and each call of the shared code is repeated for up to 10. After a `RESULT STOP` with Rocky down: section 6.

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

Look through the evidence for addresses and names before it is committed. Then the table of
conditions gets the evidence folder for each met row. A row without its output stays open.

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
| `OWES ROLLBACK`, `CLEANUP`, `UNDO-W3` or `CLOSE-LINE` | Not this window's: an NFS7 window or a guest gate was cut off, and no window starts before that is settled. **Rocky may be down.** [The fence sheet](Fence-exercise-sheet.md#51-is-rocky-down-look-first-then-repeat-finish) says what to do with each |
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

Every other message is that of the shared code: [the fence sheet's
table](Fence-exercise-sheet.md#51-is-rocky-down-look-first-then-repeat-finish) has it.

### 6.0 The way back from every step

`FINISH` is `tools/lab/guest-vm-window.sh finish --run "$RUN" --apply`, as `owed` prints it.
It can be repeated, stops this run's guests first, and starts Rocky only when `vm list`, the
vmm contexts and the process table show none. So **no way back starts Rocky beside a guest**,
and hfs-test2 is never started at all.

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
told**: no process is left that could. While the workstation **sleeps** it is the same; the
driver then goes on, may be past its limits, and stops loudly.

So a person stays until `RESULT`. As soon as the workstation is back, in the same checkout
and as the same user: `owed`, then the command that it prints. It stops this run's guests
first and starts Rocky only when nothing shows a guest.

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
   no process names a VM, swap is 0 (else [6.3](#63-empty-f3s-swap-while-rocky-is-down)), no transfer runs, and the number is at least 13958643712.
   `vms.sh` itself looks only at the guests' state. **If one does not hold, Rocky stays down.**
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
the three commands, and `swapon` runs also if `swapoff` fails. **It must end with the same device as before and 0 used.** No device: the same line
once more, and if it is still missing, tell Paul; Rocky stays down. Still used: memory is
short; wait, look again.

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
fakes. These answers of f3 are assumed, and first seen in a step that harms nothing:

| Assumed | Seen first in |
|---|---|
| `chroot -G -g -u` with numbers gives that uid and only that group | `facts` |
| pf's table has Rocky, and the rule for `vm-public` exists | `facts` |
| `daemon -f -o` and `timeout -k` detach a process and end it | `install` |
| `ps -o uid= -o args=` shows the binary's path as the first word | `install`: fails without a pid |
| A user outside `wheel` sees VMs, bridge and taps | `install`: the proof for Rocky |
| Rocky reaches f3's `vm-public` address on the two ports | `install`: the first answer |
| `kill` as uid 8750 reaches the canary | Before Rocky's stop: `OK etcd ended`, else `CANCELLED` |
| `ifconfig IF inet ADDRESS/32 alias` answers ARP at once | `duplicate` only |
| `Locked (HOST)` after a crash of f3 names `hostname` | Only after a crash; else it is not down |

The canary itself is rehearsed in Go with a made-up VM: `TestGuestVMLabRehearsal`, as root.

## 9. The fill

`READ` marks a value that only the hosts can give. Nothing here has read them: "last seen"
is from the evidence in the repository. Every command only reads. Write what you see into
`by-hand.txt`, without names, addresses, MACs or UUIDs.

**Known now**

| Value | Fill |
|---|---|
| Run | `guest-vm-YYYYMMDD-r1`, the day of the window |
| Commit | The one that passed the review and the full suite. `git diff --stat REVIEWED HEAD -- tools/lab internal cmd go.mod go.sum` prints nothing |
| `hfs-lab.linux` | `66ebf0af6cd66a2da8bb34f735d4124be61c8b4fac45a1ead7209e151e8a1da8` |
| `hfs-lab.freebsd` | `8e7177389a541237218bef43e1b686bc3e9481e455a381d13368917ac6950f60` |
| `hfs-vmproc.freebsd` | `61c56c5ac2ff4aed416c552310845e93360942d7ba1cd7be58b1d4726bd41885` |
| Go for these three | `go1.27.5`, with the commands of 3.2, at `0ab10f3e`. Another version or commit gives others: **`main` has moved since, so fill both `hfs-lab` in again on the frozen commit** |
| Addresses, ports, uid | f3 10.20.0.133, Rocky 10.20.0.123, guests 172.31.253.11 and .12; 32050, 32051, 32379, 32380, free as `facts` checks; 8750 |
| Limits | Canary 14400 s, doubled address 90 s, one watched end 240 s, last new case 2700 s, `facts` 3600 s |

**To be read on the day**

| Value | Command | Last seen | Wanted; else STOP |
|---|---|---|---|
| READ: who else works | `tools/lab/guest-vm-window.sh owed`; `ssh f3 'doas -n jls'` | - | `none of the N runs`; no jail `hfsnfs7` |
| READ: VM states and swap | `ssh f3 'doas -n vm list; swapinfo -k'` | Rocky up, all others `Stopped`; 0 used | The same |
| READ: `AFTER-STOP` | `facts`, in `facts/f3-facts.txt` | 14.18e9 before power-cut r5; about 14.7e9 after it, reckoned from its last reading | At least 14.25e9 (3.5); the driver checks it |
| READ: room for the canary | `ssh f3 'df -h /var/tmp'` | Never recorded | 4 GiB |
| READ: room of the guests | `ssh f3 'zfs list -r -o name,used,avail,quota zroot/bhyve/homelabfs-lab'` | hfs-test0 16.4 GiB; hfs-test1 never recorded | 1 GiB each |
| READ: hfs-test1's last stop | `ssh f3 'doas -n tail -n 5 /zroot/bhyve/homelabfs-lab/hfs-test1/vm-bhyve.log'` | Never looked at | Its last run ended by itself; no error in the last start |
| READ: a guest's extra settings | `ssh f3 'doas -n grep -e on_restart -e bhyve_options /zroot/bhyve/homelabfs-lab/hfs-test0/hfs-test0.conf /zroot/bhyve/homelabfs-lab/hfs-test1/hfs-test1.conf'` | None | Nothing printed. Lines of the launch guard: the scripts start no guest then |
| READ: the launch guard's store | `ssh f3 'ls -d /var/db/homelabfs-fence'` | Absent | `No such file or directory` |
| READ: f3's release | `ssh f3 'uname -r'` | 15.1-RELEASE-p2 | The same. After an upgrade: first the [runbook](../spec/CSI-records.md#runbook) |
| READ: Rocky's kernel | `"${ROCKY[@]}" 'uname -r; grubby --default-kernel; who'` | 5.14.0-741.35.1.el9_9 | Both the same; nobody logged in |
| READ: `INTERFACE` for 3.4 | `"${ROCKY[@]}" 'ip -o -4 addr show'` | `enp0s5` | The one with 10.20.0.123 |
| READ: forwarding on Rocky | `"${ROCKY[@]}" 'sysctl net.ipv4.ip_forward'` | Never recorded | Write it down. 1 is usual with k3s and no fault: Rocky is itself the client |
| READ: replication | `ssh f3 'doas -n zrepl status --mode dump'` | Done, no error | The same, just after a cycle |
| READ: four UUIDs | 3.4 | Never compared | All differ. No STOP for the window (section 7) |
