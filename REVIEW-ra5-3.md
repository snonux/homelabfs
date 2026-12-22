# ra5: security and exclusivity review, round 3

Fix commit `d8b139e`, compared with the merge `b20b5a9`. Round 2 is `REVIEW-ra5-2.md` on
`ra5-review-2`. `uname -n`: `vm`. No code was changed. The other tasks' changes that came
in with the merge were not reviewed.

```text
Review round 3 for ra5
Checks run:
  go build ./...; FreeBSD cross go vet (csihostapi, csirecord)      ok
  golangci-lint run (csihostapi, csirecord)                         0 issues
  go test -race -count=1 csihostapi csirecord secevent transport authz   ok
    (the changed packages and every importer of csirecord, csihostapi, secevent)
  11 mutants with go test -overlay                                  all red
  4 probe tests, one of them with 204 crash points                  ok, see below
  readme size, doc size --base origin/main, doc index, links        ok
  go list -deps ./cmd/...: csihostapi and csirecord still not linked
  NOT RUN: crap-check.sh (not on this machine), full go test ./...
BLOCKING: none
NON-BLOCKING: T1 to T3
Verdict: PASS
```

## R1: resolved

**The four steps of round 2, over the API with real records:**

1. Boot 1 stages `volA`: generation 1.
2. Boot 2 sends `Stage`: `other-stage`.
3. Boot 2 reads `Status` and sends `Unstage`, twice: `other-boot` both times.
4. The claim still names generation 1 of boot 1. Worker r1 gets `ErrClaimHeld`, before `EndBoot` and after it.

A request without a boot ID is `invalid-request`.

**Other boots and repeats:**

| Call | Stage is current | After its generation ended |
|---|---|---|
| `Unstage`, `EndBoot` from another boot | `other-boot`, no revocation, nothing changed | No-op |
| `Unpublish` from another boot | `other-boot` | No-op |
| `Publish` from another boot | `other-boot` | Refused, not staged |
| `Unstage`, `EndBoot`, `Unpublish` repeated from the same boot | Works or resumes | No-op, also when the next boot already has a stage |

**A crash at each step.** I killed the host before and after every durable step of `EndBoot` and of
`Unstage`, with three kinds of power loss: 204 crash points, which left the record
`staged`, `closing`, `releasing` or gone. After each reopen, boot 2 tried `Unstage`, `EndBoot` and
`Publish`, and for the `EndBoot` runs also `Unpublish`. While the record existed they were
refused, except `Unpublish` of a publication that had already ended, which is the usual no-op. No call from boot 2
revoked anything or changed the claim. Finishing the interrupted call always gave the right end:
one unproven entry after `EndBoot`, a free claim after `Unstage`.

**Every check has a test that fails without it:**

| Mutant | Red |
|---|---|
| No boot comparison in `compare` | `TestOtherBootChangesNothing`, `TestInterruptedUnstageAfterReboot`, `TestCrashAtEveryStep`, `TestRebootIsNotAnUnmount` |
| No boot comparison in `Unpublish` | `TestOtherBootChangesNothing`, `TestRebootIsNotAnUnmount` |
| Boot compared before the retired check, in `compare` or in `Unpublish` | `TestLateCallFromTheOldBoot`; for `Unpublish` also `TestOtherBootChangesNothing` |
| Empty boot ID accepted | `TestLateCallFromTheOldBoot` |
| `Stage` ignores the boot | Both claim contract tests, `TestRebootIsNotAnUnmount` |
| `other-boot` not mapped on the wire | `TestRebootIsNotAnUnmount` |
| `EndBoot` may continue an `unmounted` end | `TestInterruptedEndKeepsItsReason`, `TestInterruptedUnstageAfterReboot` |
| `rebooted` leaves no unproven entry | Five tests in the two packages |

**Is there still a path that records an old boot's stage as unmounted?** Only these, and all are
documented:

- The guest sends the old boot ID. That is a lie of the same kind as one about a umount, which the design
  already trusts the guest for.
- The old boot's own `Unstage` was recorded before the reboot. The unmount was then really reported, and the
  host finishes it with the boot from the record. The new boot cannot.

A `claiming` stage, whose `Stage` call never returned, ends as `abandoned` and frees the claim, also through
`EndBoot`. That is right, because nothing was ever mounted. See T2 for the wording.

## S1 to S4 of round 2

- **S1: repaired in the contract, not impossible in csirecord.** The `Backend` comment now names the race,
  both ways out, and that `Status` stays not Ready until readoption worked. "Open" in CSI.md gives it to
  `sa5`, with a test. `TestTransitionDuringStage` shows that the rule works, also with the claim store down;
  it goes red if the comparison after `Stage`, or the retry in `Status`, is removed. Both are in the
  test backend, because no real one exists. So the protection itself is still `sa5`'s to build.
- **S2, S3, S4:** done. The unfinished stage under another authority is now tested.

## Documents

The changed text in CSI.md, CSI-host-api.md, CSI-records.md and the `Backend` contract agrees with the code,
apart from the details in T2. It says plainly that the boot ID guards an honest node service only.

## NON-BLOCKING

- **T1. The race of S1 also exists for a reboot.** A `Stage` of the old boot can still be running, for example on
  a slow claim store, when the host sees the VM end. `EndBoot` then finds no stage or gets `ErrBusy`, and the
  old boot's stage is recorded afterwards. Probe: the new boot gets `other-stage` until the host calls
  `EndBoot` again, which repairs it. It fails closed. The contract covers this case only for the authority. Add for
  `sa5`: after `Stage` returns, check that the VM of that boot still runs, or keep the observed end and
  apply it to any later record of that boot.
- **T2. Three details of wording.** `CSI-host-api.md:48-51` says a stage of another boot gives `other-stage` for `Stage`
  and stays recorded as unproven. While it is ending, the answer is `stage-ending`; and a stage that never
  completed leaves no unproven entry. `api.go:252` says "every later call is stale-authority";
  that holds for calls with the authority that `Status` reports, not for the replaced one.
- **T3.** The host should finish an old `Unstage` only after `EndBoot` answered `ErrEnding`, never by calling
  `Unstage` with the recorded boot first: on a `staged` record that would record a reboot as an unmount.
  The comments imply this order; one explicit sentence for `sa5` would be safer.
