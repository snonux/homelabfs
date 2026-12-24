# guest_vm window on f3: run sheet (qc5)

> **Summary (not normative; the text below decides).** What: one window on f3 that
> measures the open conditions for `guestVMReleased`, with every command, the expected
> output and the STOP rules. It can be run from this sheet alone. When: for the review of
> this fill, then for the run. Sections: 1 what is measured, and with which guests; 2
> defaults and their price; 3 before the window; 4 the window; 5 after it; 6 if something
> stops; 7 what the window cannot answer; 8 the fakes.

**Prepared, not run.** The review of round 1 passed; a review of the changes since then
comes before any run. The constant `guestVMReleased` stays false, whatever the window says:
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
tools/lab/guest-vm-window.sh owed
tools/lab/guest-vm-window.sh plan --run "$RUN" --bin /tmp/qc5
tools/lab/guest-vm-window.sh facts --run "$RUN"
```

| Command | Expected |
|---|---|
| `git status` | Nothing |
| `git log` | The reviewed commit. After a merge of `main` the merged commit is reviewed first, because `main` can change `nfs7-window.sh`, which this window uses |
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

Condition 8, and the part of condition 9 that no tool here does. Write the answers to
`by-hand.txt` in the evidence folder, with the date and signed "the operator": **no name,
address, MAC or UUID, because the evidence is public.**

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

Expected: four lines that all begin with `1`. **All must differ.** A host that is off gets
its own note. Write "all four differ", or which do not.

### 3.5 Compare by eye

The driver cannot judge these. One that does not hold is a STOP; Rocky still runs, so
nothing is lost.

1. **Nobody else.** No fence exercise, power-cut window or NFS7 window runs, **no guest
   gate is prepared**, no driver of another user or workstation lives, and the owner of
   `iom1` to `iom3` knows. The lock sees only this user's fence, power-cut and guest-vm
   runs. `ssh f3 'doas -n jls'` must show no jail `hfsnfs7`: a prepared guest gate and an
   open NFS7 window have one.
2. **Processes on f3:** `ssh f3 'ps -ax -ww -o pid,args'`. With the word `rocky` only
   `bhyve: rocky (bhyve)` and vm-bhyve's `_run rocky`; nothing with `hfs-test0` to
   `hfs-test2`. Open no session that names a VM until `RESULT`: it would keep Rocky down.
3. **Memory:** `AFTER-STOP` in `facts/f3-facts.txt` is clearly above 13 GiB (13958643712),
   not just above. On 2026-12-23 it was 14.99e9 ([fence r2](results/20261223-fence-r2/README.md)).
4. **`facts/f3-facts.txt`:** read each `NOTE`, the date and the five `vm list` times; they
   lie well below 1.5 s. `NOTE no earlier guest stop` is allowed.
5. **`facts/rocky.txt`:** Rocky is compared with this later. The kernel is the expected
   one, every `failed` unit is known, and the `running` list is the normal one. A fault in
   it now would later count as healthy.
6. **Rescue:** open the VNC console once and see a login prompt:
   `ssh -L 5900:127.0.0.1:5900 f3`, then a VNC client on `localhost:5900`.
7. **Replication:** `ssh f3 'doas -n zrepl status --mode dump'` shows no error in the last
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
lab's own bridge. The proof says who answers for the address, so hfs-test1 is expected to
be proved: that is what a wrong proof looks like, and why the operator's list exists. If it
is not seen, the case still passes with a `NOTE`, and **condition 3 stays open**. After it
the driver deletes f3's ARP entry of that address, and the right name must be proved again.

**Rocky's return can take long, but it is bounded.** Stopping the canary takes up to 7
minutes if f3 answers badly, waiting for hfs-test1 up to 7, and each call of the shared
code is repeated for up to 10. After a `RESULT STOP` with Rocky down: section 6.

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
| `none of the N runs ... owes a finish` | Nothing: this run did not leave Rocky down |

| Message | Do |
|---|---|
| `another driver holds` | One lives, or the last call of a dead one still runs: up to 5 min after a watched end. Follow the log, then again |
| `hfs-test1 does not stop; it is not forced` | Rocky stays down. Look at the guest's console on f3 (`doas vm console hfs-test1`), let it shut down, then `finish --apply` |
| `hfs-test1 not stopped, and not this run's` | Ask who started it |
| A guest start says `both locks stay held`, or does not return for 11 min | [A waiting launch guard](Fence-store.md#a-launch-that-does-not-end) (off today). Do not start Rocky and kill nothing; look there first |
| `a guest is not proven down` | Rocky stays down. Tell Paul, keep everything; the same command once the guest is down |
| `Rocky is down and was not started` | The lines above say why: memory, swap, another VM, replication, a session that names a VM. Clear that, then the same command |
| `NOTE the canary was not seen to end on f3`, `NOTE ... does not run as the canary` | It does not hold up Rocky. It ends by itself after 4 h. `uninstall --apply` later |

Every other message is that of the shared code: [the fence sheet's
table](Fence-exercise-sheet.md#51-is-rocky-down-look-first-then-repeat-finish) has it.

### 6.1 The workstation dies or sleeps

| What happened to the workstation or the driver | Rocky | Who tells |
|---|---|---|
| Ctrl-C, SIGTERM, lost terminal | Comes back: `finish` runs | The log |
| f3 or the network away for minutes | Calls are repeated; then a loud STOP with Rocky down | The log |
| **SIGKILL, crash, power cut** after Rocky's stop | **Stays down. A lab guest may still run** | **Nobody.** No process is left that could |
| **Sleep** after Rocky's stop | **Down until it wakes.** The driver then goes on, may be past its limits, and stops loudly | Nobody while it sleeps |

So a person stays until `RESULT`. As soon as the workstation is back, in the same checkout
and as the same user: `owed`, then the command that it prints. It stops this run's guests
first and starts Rocky only when nothing shows a guest. If the workstation does not come
back: tell Paul. From another workstation nothing knows which guest was this run's.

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

| # | What is missing | Who or what |
|---|---|---|
| 3, if it ended with the `NOTE` | A wrong proof seen on f3. The tests show that a doubled address can prove the wrong VM (`TestReviewWhatProvesAWrongVM`), and the operator's list assumes it; so the key is no less safe, but the condition asks for f3 | Another window, or the reviewer of condition 12 says that the tests are enough |
| 8 | The operator's list | The operator, 3.4 |
| 9 | The hosts' UUIDs | The operator, 3.4 |
| 11 | The limit of 128 | Paul, 5.3 |
| 12 | The review of the change that sets the constant | A reviewer, after all others |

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
