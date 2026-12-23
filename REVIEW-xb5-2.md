# REVIEW xb5, round 2: exclusivity

Reviewed: branch `xb5-vm-observer`, head `21f10727`; the change since round 1 is that one
commit (`a5f532ff` below it is a merge of work with its own reviews). Report only: no
product code was changed. My tests are `reviewxb5r2_test.go` in `internal/csihost`,
`internal/nfsfront` and `internal/vmproc`, on this branch only. One of them **fails on
purpose** (`TestReview2DecidedEndThenBootUnknown`, point 1 below). Worked on Linux; nothing
ran on FreeBSD or on a lab host.

**Result.** B1 and N2 are fixed. I found no new way in which the stage of a running guest is
freed, or a dead guest is served, apart from N1: that is task `cc5`, and until it is done
the spec forbids `guest_vm`. This PASS is for the merge with the key off, not for its use.

## BLOCKING

None.

## Round 1, point by point

| Point | State | Evidence |
|---|---|---|
| B1, VM name in the launch | Fixed | `TestLaunchOfAnotherVM`, `TestCorrectedVMName`, `TestSpoiledVMName`. With `Mine` taken out both csihost tests fail. An entry in the old format, without a name, counts as unknown (`TestReview2OldFormat`) |
| N2, a dead guest's late request | Fixed | `TestDeadGuestsRequestIsNeverServed`, 3 of 3 with `-race`. With the check of the replaced listener taken out it fails as in round 1 |
| N3, limit of 128 | Documented, warned from 96 on | `TestUnprovenLimit`. There is still no way out; the spec says so |
| N4 | Done, except for the UUID list (point 3) | A skipped lab test fails, `suser_enabled`, descriptor launch, suspend and restore, release |
| N1, VM and NFS client | Open as `cc5` | `CSI-records.md`, `CSI.md` and `Configuration.md` say: do not set the key anywhere. The daemon does not enforce it (point 6) |

The author's tests are my round 1 tests with the expected result turned round, plus the
missing cases.

## The attacks

| Attack | Result |
|---|---|
| **Another process takes the port** between close and reopen | Safe. The end fails (`export-not-closed`), the claim stays, the new boot is refused (`stage-ending`), and each second it is tried again. Once the port is free the end completes, the new boot stages and is served (`TestReview2PortTaken`) |
| **Reopen under load** | Six clients connecting without a pause, 300 reopens, three runs with `-race`: no reopen failed, no slot leaked. About 80 % of the connection attempts were refused meanwhile, and a new attempt afterwards worked (`TestReview2ReopenUnderLoad`) |
| **The new guest's connection is dropped** | It has none that matters. The new boot mounts only after its `Stage` succeeded, and that is only after the end is complete. A refused or reset connection is tried again by a TCP client; the kernel client's own retry was not tested here |
| **The daemon stops in the middle of the end**, also with a power loss | The next lifetime opens a fresh listener, reads the decided end and finishes it (`TestReview2RestartDuringTheEnd`). But see point 1 |
| **Planned restart of `ta5`** at that moment | Safe by reading `CSI-supervisor.md` and its code at `60f5ec8e`. The daemon's stop cancels the step and waits for it, then closes the server; a server that closes reopens nothing (`TestRevokeAllBesideClose`) |
| **Refuse-all of `ta5`** at that moment | The supervisor takes the port only after its child was reaped and it has the records' lock, and it never probes the port. So it cannot step into the gap. A `--refuse-all` started by hand can: then the first row applies, and the guest gets IO |
| **`guest_vm` changed and changed back**, with a `Stage` under the wrong name | The other VM's end frees nothing; the guest's next `Stage` ties it to the right VM (`TestReview2ChangedAndBack`) |
| **Helpers outlive the VM; a new VM's beside old ones** | Five generations left behind: the launch is always the VM's own, ended when it ended (`TestReview2Helpers`) |
| **A helper that keeps the title `bhyve: NAME`** | Not what was measured. While it lives beside the VM, two processes have the name: every `Stage` is refused. It never keeps or ends the VM's own launch |

Other checks: `go test -race -count=1` of `nfsfront`, `vmproc`, `csihost` (with
`TestDriverWalks`), `csidriver`, `csirecord`, `csihostapi`, and `TestCSI*`, `TestNFS*` of
`daemoncli`: ok. FreeBSD/amd64: `go build ./...` and `go vet` of the four changed packages:
clean.

## NON-BLOCKING

1. **A decided end can get stuck for good. Fix before the first use of `guest_vm`.**
   `internal/csihost/settle.go:84-87`.
   - The end is recorded (`closing`, `rebooted`), but not complete: the port is taken, or a
     call has not left. Then the daemon restarts, and the boot is unknown, because `boots`
     is lost or `guest_vm` was changed. `endBoot` returns without doing anything, on every
     look. The new boot gets `stage-ending` without end, and the old boot, which could be
     tied again, is dead (`TestReview2DecidedEndThenBootUnknown`, both cases).
   - It frees nothing wrongly; it only blocks. By the code, naming the old VM again would
     heal the second case; nothing heals a lost file. Taking the key out does not help.
   - Reopening the listener makes it more likely than before: an operator with a taken port
     will restart and change settings.
   - **Fix:** if the record's `End` is already `rebooted`, finish it without asking for the
     launch. The observation was made before that was written. Do not do the same for
     `unmounted` without thought: there the look is what tells that the guest is gone.
2. **A taken port is hard to see.** While nothing listens, `Status` still says ready, the
   daemon's own `listening` flag (`internal/daemoncli/nfscsi.go:457`) stays true, and a
   supervisor goes on saying `serving`. Only the log tells it, and
   `internal/csihost/backend.go:228` writes that line at every try, so once a second without
   end; `Run` already drops repeats, this line does not. Log a change only, and let the
   status or a metric show the lost listener.
3. **The UUID list is shorter than the one of FreeBSD's own host ID script**, as I remember
   it: `890e2d14-cacd-45d1-ae66-bc80e8bfeb0f`, `8e275844-178f-44a8-aceb-a7d7e5178c63`,
   `dc698397-fa54-4cf2-82c8-b1b5307a6a7f` and everything that ends in
   `-ffff-ffff-ffff-ffffffffffff` are accepted (`TestReview2UUIDs`). FreeBSD replaces those
   itself, so this matters only for an ID set another way. Compare with `/etc/rc.d/hostid`
   on the host and copy its list. The rule "compare the hosts" covers the rest.
4. **`RevokeAll` promises slightly too much** (`internal/nfsfront/authority.go`): "nothing
   that was sent before it returned nil is ever served". A connection made after the reopen
   and before the return survives. For a guest that was dead before the call this makes no
   difference. Write "before it was called".
5. **The helpers' user, program name and parent** are partly invented in the recorded case,
   as its comment says. Record PID, parent, users, program name and the exact title bytes
   of all three at the next look, also just after a start of the VM.
6. **The ban on `guest_vm` is text only.** A daemon on FreeBSD accepts the key. Until `cc5`
   is merged a refusal at start would be the fail-closed form; the tests replace the
   observer anyway. At the least keep the merge of `cc5` a condition of any runbook.
7. **For the merge with `ta5`** (`60f5ec8e`): textual conflicts in `docs/Index.md`,
   `docs/spec/Configuration.md`, `internal/daemoncli/cli.go` and `config.go`. None is in the
   code reviewed here. Run both test sets after it.

## To add to the read-only FreeBSD plan of round 1

- With `HOMELABFS_VMPROC_LAB=1`, as the daemon's user and as root.
- All three processes of a VM with `ps -o pid,ppid,uid,ruid,svuid,comm,lstart` and
  `sysctl -b kern.proc.args.PID`. `Current` must give the PID that "Opened by PID" names.
- `sysctl net.inet.ip.portrange`: the export's port should be outside the range from which
  the host takes ports for its own connections.
- Not read-only, but it needs no VM: `go test ./internal/nfsfront` on FreeBSD, for the
  reopen beside open connections. The rules for binding a used port differ from Linux.

## Not checked

- Anything on FreeBSD, above all closing and reopening the listener there.
- The kernel NFS client against a reopened listener.
- `ta5` and this branch running together; I read its spec and code only.
- The merged work below `21f10727`, `cc5`, `golangci-lint` and the documentation tools.

PASS
