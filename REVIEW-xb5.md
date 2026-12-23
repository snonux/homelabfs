# REVIEW xb5, round 1: exclusivity

Reviewed: branch `xb5-vm-observer`, code commit `6a0abac0`. Independent; the reviewer
wrote none of it. Report only: no product code was changed. The tests written for this
review are `reviewxb5_test.go` in `internal/csihost` and `internal/vmproc`, on this branch
only. Three of them **fail on purpose**, because they show B1 (two) and N2 (one): do not
merge them as they are. Worked on Linux; nothing ran on FreeBSD or on a lab host.

**Result.** The process identity itself is sound: I found no way in which a living bhyve
process is taken for an ended one on one host. The stage can still be freed under a
running guest through the *name* of the VM. One such way is there even when the
configuration is correct, and it must be fixed before merge (B1). Two more points must
be closed before `guest_vm` is set anywhere (N1, N2).

## BLOCKING

### B1. A launch does not say of which VM it is, so a corrected `guest_vm` still frees a running guest's stage

- **Where:** `internal/vmproc/vmproc.go:88` (`launchFormat` has host, boot, init, PID and
  start, no VM), `vmproc.go:207` (`Ended` never uses `o.vm`),
  `internal/csihost/settle.go:37-47` (a known boot is never tied again), and
  `internal/csihost/boots.go` (the comment "stays true": true of the process, not of the
  tie between boot and process).
- **How it happens.**
  1. `guest_vm` names another VM, `other`. The guest `rocky` stages; its boot is tied to
     `other`'s process and that is written to `boots`.
  2. The operator sees the mistake, writes `rocky` and restarts the daemon.
  3. The boot is known, so nothing looks at `rocky`'s process, also when `rocky`'s own
     boot stages again.
  4. Any time later `other` stops or reboots. The daemon ends the stage of `rocky`, which
     runs, under a configuration that is correct.
- **Evidence.** `TestReviewLaunchOfAnotherVM`: the observer of `rocky` answers
  `true, nil` for a launch of `other`. `TestReviewCorrectedVMName`: the stage is gone,
  the export refuses, and the running guest's next `Stage` gets `ErrOtherBoot`.
- **Effect.** The running guest gets `NFS3ERR_IO`, loses its unwritten pages, and cannot
  stage until it reboots. No second writer follows from this alone: the export refuses,
  the old `s` stays in `Unproven`, and a new stage needs another boot ID.
- **Fix.** Put the VM's name into the launch, now, while no `boots` file exists anywhere.
  Treat an entry of another VM as an **unknown boot**, exactly like a lost file: it
  blocks, the export goes on, and the guest's own next `Stage` ties it to the right
  process. Do not make it only an error in `Ended`: after a restart that would answer
  JUKEBOX without end and refuse the `Stage` that could repair it. Test both: a changed
  name frees nothing, and the guest's own boot is tied again.

## NON-BLOCKING

N1 and N2 do not block a merge, because the key is off by default. They **block the first
use of `guest_vm`**; the spec should say so.

### N1. Nothing links the VM to the NFS client (question 3): before first use

- `guest_vm` is the operator's word, as the author says. A name that no VM has is
  harmless: `Current` answers `ErrNone` and `Stage` is refused. The name of another VM
  that runs is accepted without a warning, and its end frees the stage (B1's effect).
- **Judgement: before first use, not before merge.** The effect is IO and lost pages in
  one guest, not two writers; the key is off; and any proof needs facts measured on
  FreeBSD first.
- **The daemon can probably prove it, read-only:** client address → MAC (ARP table) →
  bridge member `tapN` (the bridge's address table) → "Opened by PID" of that tap
  (`ifconfig tapN` shows it) → must equal the PID that `Current` found. Do this in
  `enterBoot`, while the guest's own request is there, so the ARP entry is fresh. Missing,
  double or contradicting answers refuse the `Stage`. This chain is from knowledge of
  FreeBSD, not measured; plan step 12 measures it.
- Until then the runbook needs the same check by hand, for each host, each time that
  `guest_vm` or the VM's network changes.

### N2. A dead guest's request can be served under the new boot's stage (question 2): before first use

- **Where:** `internal/nfsfront/authority.go:93-107`: `Revoke` resets only *bound*
  connections, those that had a call admitted. A connection that waits in the accept
  queue, or was accepted and not read yet, survives the end of the stage. The next
  `Grant` admits what is in its buffer.
- **Evidence.** `TestReviewDeadGuestsRequestUnderNewStage`, 21 of 21 runs: the old guest
  connects and sends one call, `Accept` is held back, its process ends, the stage ends,
  the new boot stages, `Accept` goes on: the dead guest's call **reaches the service**.
  The test sends a GETATTR; WRITE passes the same admission (`admitCall`).
- **How likely.** Very unlikely. The accept loop or the connection's goroutine must stand
  still from before the guest's death until after the new boot's `Stage`, while the rest
  of the daemon works; a guest needs seconds to boot. If the whole daemon is stopped and
  continued, it is a race of microseconds against several file syncs. The delay in the
  test is simulated.
- **Why it belongs to xb5.** The front end is unchanged and right for its old callers:
  after an authority change late pages may come, and after a proven umount there are none.
  `EndBoot` with an observer is the first caller that needs "nothing of the old guest is
  ever served again".
- **Fix.** For the end `rebooted`, end every accepted connection, bound or not, and close
  and reopen the listener (that resets the accept queue) before the next `Grant`. Or give
  each connection the epoch at its accept, refuse a later one, and drain the queue.
- What holds: calls inside the service or in the queue of a bound connection. See below.

### N3. The limit of 128 has no way out (question 6)

- `TestReviewUnprovenLimit`: after 128 reboots with a stage, `Stage` answers
  `ErrExhausted` (`record-limit`), also after further reboots and restarts. The claim
  still names the worker, so every other worker is refused, and provisioning gets a
  conflict. **An operator cannot get out with any tool**: the way is a new volume, or an
  edit of etcd by hand, which no document describes or allows.
- One reboot is enough to bind the volume to its worker for good: the first `Unproven`
  entry keeps all others out, even after a clean unstage.
- Better than before (one reboot blocked the volume). Needed: a sentence for operators in
  `CSI-records.md`, a warning in the log well before 128 (`ClaimStatus` has the count),
  and a task for removal after a proven end (D5).

### N4. Smaller points

- **Equal host UUIDs.** `vmproc.go:220`: records copied to a host with the *same* UUID
  read as "the host rebooted", so `Ended` is true while the guest runs on the first host
  (`TestReviewSameUUIDOtherHost`). Only the zero UUID is refused (`vmproc.go:109`), but
  some boards share a vendor default. Such a copy is dangerous without xb5 too: it
  readopts the stage. Check that the hosts' UUIDs differ (plan step 2), and add an
  optional expected UUID in the file, or refuse the known defaults.
- **A skipped test looks like a pass.** `system_freebsd_amd64_test.go:17`: `TestRealTable`
  skips if processes are hidden. On the lab a skip must count as a failure.
- **Root is trusted to see all.** `system_freebsd_amd64.go:95` does not check the
  `see_*` settings as root. With `security.bsd.suser_enabled=0` and `see_jail_proc=0` a
  bhyve in a jail would be hidden while init is visible. Exotic; one more sysctl check
  closes it.
- **A launch from a descriptor** has the program name `4`, not `bhyve`. Alone it gives
  "none", which refuses. Beside a real `bhyve: NAME` it is not counted as a second
  process, although the spec's sentence reads as if it were noticed. The kernel does not
  allow two VMs of one name, so this is wording only.
- **Any root bhyve without a readable title blocks every `Stage`** on that host, also for
  another VM. Safe. An operator will need the reason, which is only in the log.
- **A guest resumed from a snapshot in a new process** is served by its old mount until
  the next look, up to about 1 s. If another boot has staged since, its old pages can
  land there in that time. Forbid suspend and restore for a guest with `guest_vm`.
- **The kernel's version is not checked**, only size, layout number, init and this
  process. `internal/fuseadapter/participant_abi.go` accepts 15.1 only. Say which
  releases were measured.
- The ready line in the log has a new, empty `guest_vm` without the key. Harmless.

## What held

| Question | Result |
|---|---|
| 1. PID reuse, also with a start in the same second | Told apart by the microsecond of the start (`TestReviewIdentity`, `TestGuestReboot`). An older start is an error |
| 1. Stopped or suspended bhyve, zombie | Same PID and start: runs. A zombie is not over until it is reaped |
| 1. exec of a new image, renamed process, changed title | `Ended` looks at PID and start only: still runs |
| 1. Two processes, truncated or odd titles, a user's fake `bhyve` | Two or an odd root title: refused. A user's process is ignored |
| 1. Jail | A daemon in a jail is refused. The host sees a jailed bhyve (but see N4) |
| 1. Guest reboot in a new process | Seen as an end |
| 1. Reset or kexec inside the same process | Not seen: the old stage blocks. Safe |
| 1. A set clock | Start minus boot time does not move; a moved init is an error |
| 2. A call already in the service at the guest's end | The stage does not end and the new boot is refused until it has left (`TestReviewEndWaitsForAdmittedCall`) |
| 2. Unread calls on a connection that was used | The connection is reset, a late reply is dropped |
| 4. Torn, cut, longer, changed, empty, lost `boots` | Unknown boot: blocks, serves on, logged |
| 4. Order | The boot is synced before the stage. A `boots` made visible but not synced by a killed process is safe: the stage record's sync is of the same directory |
| 4. Older copy | Knows less, never something false (except B1) |
| 4. Copy on another host | Another UUID: error, frees nothing (but see N4) |
| 4. Bounds | 64 boots, 256 bytes a name, 64 KiB read; the current stage's boot is never dropped |
| 5. Error paths | Every error of `look`, `absent`, `title`, `parseLaunch`, `put`, and a cancelled context gives `false` with an error. Five failed looks in a row freed nothing and the export served on (`TestReviewServesUntilTheNextLook`) |
| 7. Wrong size or layout | 1087 or 1089 bytes, another layout number, an unended name: refused. The offsets agree with those in `internal/fuseadapter` and with my knowledge of `sys/user.h` |
| 8. Key absent | `TestCSIKeyAbsentChangesNothing` passes; no file, no look |
| 8. Other systems | The start is refused (`TestCSIGuestVMRefusesToStart`) |

Runs: `go test -race -count=1` of `vmproc`, `csirecord`, `csihostapi`, `csihost` (with
`TestDriverWalks`) and `TestCSI*` of `daemoncli`: ok. `GOOS=freebsd GOARCH=amd64`:
`go build ./...` and `go vet` of the three changed packages: clean.

## Read-only plan for the first run on a FreeBSD host

It starts, signals and changes no VM and no setting. Run it as the daemon's user and
again as root, on each host and release that will use the key. Any other result than the
one named: stop, report, leave the key off.

1. `uname -m`, `freebsd-version -k`: amd64; write the release down.
2. `sysctl -n kern.hostuuid`: lowercase, not zero, **different on every host**.
3. `sysctl -b kern.boot_id | wc -c`: 16. Two reads are equal; two hosts differ.
4. `sysctl security.jail.jailed` is 0. As non-root `security.bsd.see_other_uids`,
   `see_other_gids` and `see_jail_proc` are 1. `security.bsd.suser_enabled` is 1. No MAC
   policy module that hides processes is loaded (`kldstat`).
5. `sysctl -b kern.proc.proc | wc -c` divides by 1088 without rest. The first 8 bytes,
   `sysctl -b kern.proc.proc | hexdump -C -n 8`, are `40 04 00 00 00 00 00 00`.
6. The test binary of `internal/vmproc`, built for freebsd/amd64, run with `-test.v`:
   all pass, and `TestRealTable` **passes, not skips**.
7. For each bhyve, `ps -o pid,ppid,uid,ruid,svuid,state,comm,lstart -p PID`: comm `bhyve`,
   all three users 0. `procstat -b PID` names the system's bhyve.
8. `sysctl -b kern.proc.args.PID | hexdump -C`: exactly `bhyve: NAME` and a NUL. Do it for
   **every** root bhyve: one with another title refuses every `Stage`.
9. A small read-only probe (still to be written) prints `Current` and `Ended` of the first
   launch, once a second. The PID equals that of `vm list`; the start agrees with
   `lstart`; init's start is constant.
10. Leave the probe running for 24 h with the time daemon on: launch and init's start never
    change, `Ended` is never true, and errors are rare. Count "bhyve names no VM" and
    failed table reads.
11. `sysctl kern.proc.pid.N` for an unused N: "No such process", not an empty success. An
    empty success would mean that an end is never proven.
12. The link of N1: `arp -n CLIENT`, `ifconfig BRIDGE addr`, `ifconfig TAP`: address → MAC →
    tap → "Opened by PID" gives the PID of step 7, for every VM. Note what a non-root
    daemon may read.
13. If a guest reboots or powers off for its own reasons while the probe runs: note the old
    and the new PID, a zombie if any, and that `Ended` is true only once the old PID is
    gone from `ps`.

**Not read-only; a later, separate run on a disposable guest:** a guest reboot, power-off,
kexec, a stopped and continued bhyve, a host reboot, and the same with a stage and a
writing guest.

## Not checked

- Anything on FreeBSD. Kernel facts here (start time, `kern.boot_id`, titles, `ESRCH`, tap
  owner) are from source knowledge and the repository's notes.
- yb5's commit `4f253315`, which has its own reviewer, except where xb5 uses it.
- Whether FreeBSD 14 and 15 differ in the structure; no kernel source was read here.
- The guest's driver, etcd's own faults, and `golangci-lint`.
- N2 with a real stall of the daemon: the delay was simulated.

## Appendix: the tests that show the faults

B1, in `internal/vmproc` (helpers from `vmproc_test.go`):

```go
m, rocky := newMachine()
name := must(t, &Observer{vm: "other", sys: m})
m.end(500) // other ends; rocky (PID 700) runs
over, err := rocky.Ended(t.Context(), name) // got true, nil
```

B1, in `internal/csihost` (helpers from `helpers_test.go`):

```go
h := newHost(t)
h.launches.now = "run of the other VM"
h.mustSettle()
h.mustStage(boot1)
h.launches.now = "run of rocky" // name corrected
h.start()
h.mustSettle()
h.mustStage(boot1) // not tied again
h.launches.over["run of the other VM"] = true
h.mustSettle()
_, ok := h.current() // got false: freed
```

N2: as `heldCall` in `inflight_test.go`, with a listener whose `Accept` takes the
connection and returns it only once `let` is closed:

```go
h.mustStage(boot1)
conn.Write(getattr(root)) // the old guest's last bytes
<-l.got
h.launches.reboot()
h.mustSettle() // the stage ended, the export refuses
h.mustStage(boot2)
close(l.let)
<-service.entered // reached: served under boot2's stage
```

BLOCKED
