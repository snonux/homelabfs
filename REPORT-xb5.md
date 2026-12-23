# REPORT xb5: observer of the guest's VM process

Branch `xb5-vm-observer`, code commit `6a0abac0`, on yb5's code commit `4f253315`
(without yb5's report commit). This file is a separate last commit, to be dropped at
merge. Worked on `uname -n`: `vm`.

**The FreeBSD part has never run.** It is compiled, vetted and linted for
freebsd/amd64. Everything else was tested on Linux with stand-ins for the VM.

## What changed

1. **`internal/vmproc`** names one run of the VM's bhyve process: host UUID, host boot,
   PID, start since the host's boot, and init's start. Later it says whether that run is
   over. It reads sysctls only; a test names every system call it may use.

   | The host sees | Answer |
   |---|---|
   | Same host UUID, another host boot | Ended |
   | No such PID, in the table and when asked for alone | Ended |
   | A process with that PID that started later (PID reuse) | Ended |
   | The same process, also as a zombie | Runs |
   | An error, a jail, hidden processes, another host UUID, an older process, changed init start | No answer: the stage stays |

   For the current run it needs exactly one root `bhyve` titled `bhyve: <guest_vm>`.
   None, two, or a `bhyve` that names no VM is no answer, and `Stage` is refused.
2. **`csihost.Boots`** keeps which guest boot ran in which launch, in the file `boots`
   beside `records`. It is synced before the stage is recorded. A lost or damaged file
   means unknown boots, which block as before; the daemon starts and logs it.
3. **Key `guest_vm`** in the `nfs_csi` file turns it on. It is optional and off by default.
   On another system than FreeBSD/amd64 the key refuses the start.

An ended stage goes to the claim's `Unproven` list, so other workers stay out as before.
Docs: `CSI-records.md` (new section and summary block), `CSI.md`, `CSI-driver.md`,
`Configuration.md`, `Index.md` (size class only).

## Proof

Red, with the reading of the `boots` file taken out, then restored:

```
--- FAIL: TestRebootOverRestart: observer fails: <nil>, want reason "guest-launch-unknown"
--- FAIL: TestBootIsDurableBeforeTheStage: kill 11, after false: left {... State:claiming ...}
--- FAIL: TestBootsAreBounded
--- FAIL: TestDriverWalks: nobody ends the claim of r1 stage 2
```

`internal/vmproc` was written together with its tests; there was no separate red run.

| What | Test |
|---|---|
| PID reuse, host reboot, zombie | `TestGuestReboot`, `TestDoubtIsNeverAnEnd` (vmproc) |
| Every doubt is an error | `TestDoubtIsNeverAnEnd`, `TestCurrentNeedsOneCertainProcess`, `TestLaunchNames` |
| A clock that is set changes no start | `TestDecodeTable` |
| Daemon restart, power loss, kill at each write | `TestRebootOverRestart`, `TestBootIsDurableBeforeTheStage` |
| End to end: host API, export, restart, with and without the key | `TestCSIGuestReboot` |
| Refusal on other systems | `TestCSIGuestVMRefusesToStart`, `TestNewRefuses` |
| Default path unchanged | `TestCSIKeyAbsentChangesNothing` (not touched) |

| Command | Result |
|---|---|
| `go build ./...`, linux and freebsd | clean |
| `go vet` of the changed packages, linux and freebsd | clean |
| `golangci-lint run`, linux; `internal/vmproc` for freebsd too | 0 issues |
| `go test -race` of vmproc, csihost, csidriver, daemoncli, csirecord, csihostapi | ok |
| `go test ./...` | ok, no failure (unchanged packages from the test cache) |
| `tools/docs`: links, sizes, index, README, unittest | OK |

## Decisions

- The start is counted from the host's boot, not taken from the wall clock. The kernel
  adds the boot time to it, so a clock that is set would make a living process look new.
- A launch carries the host's UUID. The lab is replicated from f3 to f2: records that
  were copied there would otherwise look like "the host rebooted" and free the stage of
  a guest that still runs on f3.
- "Not in the process table" counts only if this process can see everything: outside a
  jail, init visible, and as non-root the three `security.bsd.see_*` settings on.
- This look is no fence evidence. It frees the stage for the same worker only.
- A damaged `boots` file does not refuse the start, because the export of running pods is
  worth more than the memory of old boots.

## Open

- **Before use on f3:** run `go test ./internal/vmproc` on FreeBSD 15.1 (`TestRealTable`;
  no VM and no privilege needed), then a guest reboot with `guest_vm` set. How the kernel
  computes the start time, and bhyve's title, are from source knowledge and from the
  repository's own notes, not measured here.
- `guest_vm` is the operator's word. The wrong VM's name would free the stage of a guest
  that still runs, when that other VM ends.
- Not observed: bhyve's monitor mode (`-M`) and a bhyve started from a descriptor
  (`4: NAME`). Both are refused. A kexec in the guest keeps the process, so it blocks.
- Nothing removes `Unproven` entries (D5); after 128 guest reboots the worker blocks too.
- `sb5` and `ta5`: no conflict expected beyond those named in REPORT-yb5; `nfscsi.go`
  changes in both of my branches.
- The security and exclusivity review follows.
