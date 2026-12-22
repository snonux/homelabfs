# Report s15: SSH/ACPI fence executor, enrolment preflight, exercise tool

- Branch `claude/ssh-acpi-fence-executor-47rl31`, code commit `726f410`
  (this report is a separate last commit; drop it at merge).
- `uname -n`: `vm`. No lab host was contacted.
- State: first mergeable slice. The task is **not finished**: the exercise on
  f3 and the slices below are open.

## What changed

- `internal/fencebroker/sshexec/hfs-fence-host.sh`: f3 helper behind an SSH
  forced command. Verbs `inspect`, `arm`, `stop`, `observe`, only for
  `hfs-test0..2`. No start, reset, poweroff or destroy.
- `internal/fencebroker/sshexec/*.go`: pinned SSH runner, protocol client,
  read-only preflight (enrolment document, optional `allowlist.bin`), the
  `fencebroker.Executor`, the bounded exercise.
- `cmd/hfs-fence`: `helper-sha256`, `preflight`, `exercise` (dry run unless
  `-apply`).
- Spec section "SSH executor and enrolment (s15)" in Takeover part 9, runbook
  `docs/lab/Fence-exercise.md`, index line, two comments in `fencebroker`.

## Proof

| Check | Result |
|---|---|
| `go test -count=1 -race ./internal/fencebroker/sshexec ./cmd/hfs-fence` | ok, 22.1 s |
| `go test -count=1 -race` on `fencebroker`, `codec`, `launchverify`, `hostreg` | ok, all four |
| `go test -count=1 -p 4` on the other 93 packages (no `-race`) | no failure; 80 ok, the rest have no tests |
| `go vet` on `fencebroker`, `emergency` and `cmd`; `golangci-lint` on the changed packages | clean, 0 issues |
| `go build ./...` for linux and freebsd, `CGO_ENABLED=0` | ok |
| README size, doc size, index and link checks, `tools/docs` unit tests | ok |
| `test_vms_sh.py` | 22 ok, 1 skipped |

Default path unchanged: `cmd/homelabfs` does not import `sshexec`, and its
binary (`-trimpath -buildvcs=false`) is byte-identical before and after: linux
`40b74f59…`, freebsd `722a2c0f…`.

The tests run the real helper under `sh` with stub FreeBSD tools, also below
the real broker machine (COMPLETED on a clean stop, UNKNOWN on a hung guest).

### Red output

**Deviation from red-first:** the tests were written after the first draft and
passed on their first run. To show that they can fail, 17 safety checks were
removed one at a time. In the first round 14 went red. Two stayed green (the
helper's target list, the missing end line), so those tests were strengthened.
One mutant did not compile and was corrected. All 17 are red now:

| Check removed | Failing test | Message |
|---|---|---|
| helper target list | `TestHelperRefusesForeignTargetsAndCommands` | `rocky: ... refused: armed identity differs` (a later check caught it) |
| live identity before stop | `TestStopRefusesAnyChangedIdentity/pid_reused` | `stop accepted` |
| supervision before stop | `.../supervisor_lost` | `stop accepted` |
| one signal per attempt | `TestStopAttemptIsSignalledOnce` | `repeated attempt accepted` |
| missing process is not an exit | `TestObserveIsNotPositiveWhenAmbiguous/supervisor_lost_before_the_exit` | `positive: ...` |
| vmm context | `.../vmm_context_remains` | `positive: ...` |
| `vm list` state | `.../replacement_in_vm_list` | `positive: ...` |
| process list | `.../vm-bhyve_still_loops` | `positive: ...` |
| host boot, helper | `TestStopRefusesAnyChangedIdentity/host_boot` | `stop accepted` |
| host boot, client | `TestObserveAcceptsOnlyACompleteReply/other_boot` | `positive: ...` |
| bhyve exit status | `.../crash` | `positive: ...` |
| ssh error or timeout | `TestTransportFailureIsNeverProof` | `lost connection: ...` |
| closing line | `.../cut_after_facts` | `positive: ...` |
| launch guard | `TestExecutorNeedsAProvenLaunchGuard` | `err <nil>` |
| exact target match | `TestExecutorRefusesOtherTargetsWithoutACall/VM` | a call was sent |
| Rocky stopped | `TestPreflightRefusesUnfitHosts/rocky_runs` | `enrolled: ...` |
| recheck before exercise | `TestExerciseRefusesBeforeTheFirstStop/rocky_started` | `err <nil>` |

## Decisions taken (safest default)

1. The `Executor` refuses an enrolment without a proven launch guard. The spec
   says the policy is unavailable without one, and none exists, so **the
   Executor refuses every enrolment made today**. Only the exercise can run.
2. An exercise result always says `fence_proof: false`.
3. Only bhyve exit status 1 (guest power-off) counts. A crash or halt does not.
4. Lost supervision is never renewed for the same launch.
5. Host boot is `kern.boot_id`; without it, enrolment refuses.
6. A disk identity is a digest of dataset GUID, file name and inode, because
   the spec named none.
7. That all clients run inside the guests is an operator statement in the
   config; the host cannot show it.

## Open

Not verified, because it needs FreeBSD or f3: `kern.boot_id`, the `pwait -v`
text and `kqread` wait channel, `lockf` closing its lock in the child, and
bhyve's exit status after an ACPI stop. The runbook lists them; a wrong
assumption should make the tools refuse.

Remaining slices, in this order:

1. Local orchestrator: review, install the helper, run the exercise and its
   negative cases from `docs/lab/Fence-exercise.md`.
2. Launch guard on every vm-bhyve launch path of the three guests, calling
   `CheckLaunch`, with the helper reporting its digest instead of `none`.
3. File-backed broker `Store` under `/var/db/homelabfs-fence`, and the external
   evidence copy of the tombstone.
4. Real `Collateral` inventory and controller `Authorizer`.
5. The broker process on f3 that joins 2 to 4 with this Executor, then a
   broker-driven exercise for `205`.
