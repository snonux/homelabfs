# guest_vm window on f3: run sheet (qc5)

> **Summary (not normative; the text below decides).** What: one window on f3 that
> measures the open conditions for `guestVMReleased`, with its commands, expected output
> and STOP rules. When: for the review of this fill, then for the run. Sections: 1 what
> is measured, and with which guests; 2 defaults and their price; 3 before the window;
> 4 the window; 5 after it; 6 if something stops; 7 what stays unmeasured; 8 the fakes.

**Prepared, not run.** A review of this fill comes before any run. The constant
`guestVMReleased` stays false, whatever the window says: changing it is a change of its
own, with its own review (condition 12).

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
| 8 | By hand | [3.2](#32-by-hand) | - |
| 9 | f3 | `install`; the UUIDs by hand | Rocky runs |
| 11 | By hand | [5.2](#52-by-hand) | - |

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
  `chroot -u` on `/`. No account is made. Root owns the binaries.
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

## 3. Before the window

Take a day without a transfer of the replication in the way, and about 90 minutes. Run
everything from the checkout of the reviewed commit. Nothing below is run twice with one
number: after a failed `install` take the next `rN`.

### 3.1 Commands

```bash
mkdir -p /tmp/qc5
CGO_ENABLED=0 go test -c -trimpath -o /tmp/qc5/hfs-lab.linux ./internal/daemoncli
env GOOS=freebsd GOARCH=amd64 CGO_ENABLED=0 go test -c -trimpath -o /tmp/qc5/hfs-lab.freebsd ./internal/daemoncli
env GOOS=freebsd GOARCH=amd64 CGO_ENABLED=0 go test -c -trimpath -o /tmp/qc5/hfs-vmproc.freebsd ./internal/vmproc
tools/lab/guest-vm-window.sh owed
tools/lab/guest-vm-window.sh plan --run guest-vm-YYYYMMDD-r1 --bin /tmp/qc5
tools/lab/guest-vm-window.sh facts --run guest-vm-YYYYMMDD-r1
tools/lab/guest-vm-window.sh install --run guest-vm-YYYYMMDD-r1
tools/lab/guest-vm-window.sh window --run guest-vm-YYYYMMDD-r1
```

Expected: `owed` says that no run owes a finish; `plan` prints a digest; `facts` ends in
`RESULT PASS facts`; the last two are dry runs and end in `RESULT DRY RUN` (exit 3).
STOP on any `FAIL`, `BAD` or `REFUSED`. On a workstation without an earlier run `owed`
says `NO RECORD` or `NO RUN`: then make sure by hand that Rocky runs.

`facts` counts for one hour. `install` and `window` need fresh ones, so repeat `facts`
between them if needed.

### 3.2 By hand

Condition 8, and the part of condition 9 that no tool here can do. Write the answers, with
your name and the date, to `by-hand.txt` in the evidence folder.

1. The [operator's list](../spec/CSI-records.md#when-the-named-vm-is-proved-wrongly), each
   point for `rocky` and 10.20.0.123: is it true today?
2. `ssh HOST sysctl -n kern.hostuuid` on every FreeBSD host of the lab that could ever
   serve this volume. **All must differ.** Write down "all differ" or which do not, not
   the UUIDs: the evidence is public.
3. Nobody works on Rocky or f3, and no terminal has a VM's name in its command line.

### 3.3 The canary

```bash
tools/lab/guest-vm-window.sh install --run guest-vm-YYYYMMDD-r1 --apply
```

Expected, then `RESULT PASS install`:

```text
PASS TestRealTable as root and as the daemon's user
PASS VM 2 with the address of VM 2: right
PASS before a stage the export answers IO
PASS the staged export serves Rocky
PASS the claim names the stage
```

VM 0 is hfs-test0, 1 is hfs-test1, 2 is rocky. The numbers keep VM names out of f3's
process table, where the shared checks would take them for the VM.

On STOP the canary is stopped and Rocky was never touched. Read `install/`, then
`uninstall`. Go on with the window soon: the canary ends by itself after 4 h.

## 4. The window

```bash
tools/lab/guest-vm-window.sh window --run guest-vm-YYYYMMDD-r1 --apply
```

It always ends in `finish`. A failed case ends the window: no later case runs, and Rocky
comes back. No new case begins later than 45 minutes after Rocky's stop.

| Case | Expected lines | What a FAIL means |
|---|---|---|
| Before Rocky's stop | `PASS the canary still serves Rocky` | `CANCELLED`: Rocky was not asked to stop |
| `guest-end` | `the end is decided and not complete`, `PASS the next daemon finished the end` | The daemon lost or never saw the end: the key stays refused |
| `two-guests` | Four `PASS VM ...`: 0-0 and 1-1 right, 0-1 and 1-0 wrong | A proved wrong VM is the worst result: the proof is not usable |
| `duplicate` | `the wrong proof was seen`, then right and wrong as before | See below |
| `end-reboot` | `ended=true` with another launch, `PASS ... again` | An end is reported too early, never, or an old PID keeps the tap |
| `end-shutdown`, `end-stop` | `ended=true runs=none`, `PASS ... gone` | The same |
| After Rocky's return | `PASS the new boot gets IO or JUKEBOX`, `PASS one stage of the new boot, one unproven stage` | The new boot is served without a stage, or gets none |

A wrong direction counts only if the refusal says that the address is behind a tap which
another PID opened. A refusal for a missing table entry is a FAIL.

**`duplicate` only observes.** hfs-test1 takes 172.31.253.11 too, for at most 90 s, on the
lab's own bridge. The proof says who answers for the address, so hfs-test1 is expected to
be proved: that is what a wrong proof looks like, and why the operator's list exists. If it
is not seen, the case still passes with a `NOTE`, and **condition 3 stays open**. After it
the driver deletes f3's ARP entry of that address, and the right name must be proved again.

## 5. After it

### 5.1 Commands

```bash
tools/lab/guest-vm-window.sh owed
tools/lab/guest-vm-window.sh uninstall --run guest-vm-YYYYMMDD-r1
tools/lab/guest-vm-window.sh uninstall --run guest-vm-YYYYMMDD-r1 --apply
```

`uninstall` removes the run's folder in `/var/tmp` on f3 and on Rocky, with keys and
volume. After a window that did not pass it refuses until the review: then add
`--reviewed`. Look through the evidence for addresses and names before it is committed.

### 5.2 By hand

Condition 11: Paul writes one line into `by-hand.txt`: that a volume takes at most
[128 unproven stages](../spec/CSI-records.md#the-guests-vm-process-xb5), that each reboot
of the guest with a stage adds one, and that no tool removes one. An agent cannot
confirm this for him.

Then the table of conditions gets the evidence folder for each met row. A row without its
output stays open.

## 6. If something stops

The rules and commands of the fence exercise hold, with this script's name:
[If something stops](Fence-exercise-sheet.md#5-if-something-stops). In short:

- `tools/lab/guest-vm-window.sh owed` says which run may have left Rocky down, with the
  command for it. `finish --apply` can be repeated.
- `STOP: hfs-test1 does not stop; it is not forced`: Rocky stays down. Look at the guest's
  console on f3, let it shut down, then repeat `finish --apply`. Never `vm poweroff`.
- `hfs-test1 not stopped, and not this run's`: ask who started it.
- `NOTE the canary was not seen to end on f3`: it does not hold up Rocky's start, and ends
  by itself. Repeat `uninstall --apply` later.

## 7. What stays unmeasured

- An end that completes within one life of the daemon, without a kill. The Go tests have
  it; the lab would need a second restart of Rocky.
- **"A guest that restarts without the end of its process stays blocked"** (part of
  condition 4). Only Go tests have it. Every way to reboot the FreeBSD guest here ends its
  process, and a trick inside the kernel could hang the guest and keep Rocky down.
- A kernel NFS client on Rocky across this reboot, and any load.
- `TestRealTable` on another host than f3.

## 8. The fakes

`tools/lab/test_guest_vm.py` runs the real scripts against fakes. These answers of f3 are
assumed, and first seen in a step that harms nothing:

| Assumed | Seen first in |
|---|---|
| `chroot -G -g -u` with numbers gives that uid and only that group | `facts` |
| pf's table has Rocky, and the rule for `vm-public` exists | `facts` |
| `daemon -f -o` and `timeout -k` detach a process and end it | `install` |
| `ps -o uid= -o args=` shows the binary's path as the first word | `install`: `serve runs, pid N`; without a pid STOP |
| A user outside `wheel` sees VMs, bridge and taps | `install`: the proof for Rocky |
| Rocky reaches f3's `vm-public` address on the two ports | `install`: the first answer |
| `ifconfig IF inet ADDRESS/32 alias` answers ARP at once | `duplicate` only |

The canary itself is rehearsed in Go with a made-up VM: `TestGuestVMLabRehearsal`.
