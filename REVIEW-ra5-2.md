# ra5: security and exclusivity review, round 2

Fix commit `ff151f9`, on top of the merge `7850015`. Round 1 is `REVIEW-ra5.md` on
`ra5-review-1b`. `uname -n`: `vm`. No code was changed.

```text
Review round 2 for ra5
Checks run:
  go build ./...; FreeBSD cross go vet (csihostapi, csirecord)      ok
  golangci-lint run (csihostapi, csirecord)                         0 issues
  go test -race -count=1 csihostapi csirecord secevent transport authz   ok
    (the changed packages and every importer of csirecord, csihostapi, secevent)
  17 mutants with go test -overlay                                  all red
  4 probe tests over real TLS and real records                      see below
  readme size, doc size --base origin/main, doc index, links        ok
  go list -deps ./cmd/...: csihostapi and csirecord still not linked
  NOT RUN: crap-check.sh (not on this machine), full go test ./...
BLOCKING: R1
NON-BLOCKING: S1 to S4
Verdict: BLOCKED
```

B1, B2 and B3 are resolved. R1 is one new false sentence about exclusivity in the `Backend`
contract, together with a new rule for the node service that leads to the same
mistake. Text alone can fix it.

## Round 1 findings

| No. | State | Evidence |
|---|---|---|
| B1 | Resolved | `Stage` with epoch 2^64-1 gives `stale-authority`; claim free, no record. Removing `r.Authority != installed` turns a test red in both packages |
| B2 | Resolved | All three mutants are red: own worker name and `Unproven: 0` in `TestAnotherWorkersClaim`, fixed generation in `TestUnpublishNamesItsGeneration` |
| B3 | Resolved | `admits` requires a port below 1024; without the check, or with `<= 1024`, `TestSECHostAPIReservedSourcePort` is red. The text is now true for both |
| N1, N4, N5, N7, N9 | Done | N5's new text contains R1 |
| N2 | Done | IP, email, unknown usage, `NotBefore`, CA expiry, write deadline, other volume, server usage: all red now. Session tickets stay untested, which is fine |
| N3 | Written down | See R1 and S2 |
| N6, N8 | Recorded for `sa5` in CSI.md | |

## BLOCKING

**R1. ra5, `internal/csihostapi/api.go:250-252`: "An old stage ends only through
`csirecord.Store.EndBoot`, after the host itself saw the old VM process end" is false.**
After a guest reboot, a normal `Unstage` through the API ends the old stage as `unmounted` and frees
the claim. `UnstageRequest` carries no boot ID, so neither the server, the Backend nor
csirecord can tell.

How to see it (probe over the API, real records):

1. Boot 1 stages `volA`: generation 1.
2. Boot 2 sends `Stage`: `other-stage`, as intended.
3. Boot 2 reads generation 1 and the authority from `Status` and sends `Unstage`: success.
4. The claim is free and `Unproven` is empty. Worker r1 stages the volume at once.

CSI.md, K01 (line 487), demands the opposite: the old `s` stays recorded as ended without proof and
keeps blocking another worker. An honest node service can do this too. The new rule in
`docs/spec/CSI-host-api.md:41-43` tells it to unstage "a stage it did not ask for", and after a
reboot the old boot's stage is one.

The behaviour of `Unstage` is older than this fix, and I missed it in round 1; my N5 asked for this
text. What is new is that the contract promises a protection that does not exist, so `sa5`
would not add it. A lying guest is not the point: the design trusts the
guest for its umount. The point is that a reboot is taken for a umount.

Fix, either one:

- Text: say that `Unstage` and `Unpublish` do not check the boot; that the node service must compare
  `Status.Stage.Boot` with its own boot ID and never end a stage of another boot; and add the gap to
  "Open" in CSI.md. Put the same condition in the "unstages again" rule.
- Better: put `Boot` in `UnstageRequest` and refuse a boot other than the stage's. An honest
  node then cannot make the mistake. The wire format has no user yet, so this is the cheapest time.

## Paths the fix opened

- **`Store.Stage(ctx, r, installed)`, order and crash.** Sound. The comparison comes before `begin`, so
  before any record write, claim read or claim write; the order after it is unchanged, and so are
  the crash cases. A zero `installed` never matches. A lost claim reply leaves `claiming`; another
  authority then changes nothing; after `Readopt`, `Stage` under the new authority resumed
  generation 1.
- **Authority transition between `Status` and `Stage`.** Refused as `stale-authority`; the caller
  asks again. A transition **during** `Stage` is a gap in the contract: S1.
- **`admits` and `anyPort`.** Sound. `anyPort` is an unexported field that `Config` does not have and `New`
  never sets; the only writes are in `_test.go` files of this package. The same holds for `testLoopback`. Code
  outside the package cannot set either.
- **`StatusResult.check`.** A backend that uses the constants is never refused for good. Ready with
  answer `refusing` (no stage yet) and not ready with a zero authority both pass. One trap: an empty `Stop`
  is refused, so a host that never stopped before must say `unknown` (S3).
- **Raw close after a failed reply write.** Sound. It only happens once the write has failed, when TLS
  cannot continue anyway. The later `tls.Conn.Close` and the stop hook then act on a closed socket,
  which is harmless. Without it, or without the write deadline, `TestSECHostAPIReplyDeadline` is red.
- **Split into `CSI-host-api.md`.** Nothing lost. A word diff of the old section against the new file shows
  only the intended changes: the name rule, the installed authority, the source port, the node service
  rules and link targets. The old anchor `CSI.md#host-api-security` still exists, and all links resolve.

## NON-BLOCKING

- **S1. A transition while `Stage` runs can strand the stage.** The contract (`api.go:246-247`) asks only that a
  stage is readopted before `Status` reports the new authority. Probe in exactly that order: `Stage` has
  read authority 1; the transition calls `Readopt`, which finds no stage; `Stage` then succeeds under
  authority 1; `Status` reports authority 2. From then on `Stage`, `Unstage` and `EndBoot` under
  authority 2 all give `stale-authority`, and the claim blocks other workers until something calls
  `Readopt` again, which does repair it. It fails closed. Add to the contract: no `Stage` may be running
  across a transition, or the Backend compares again after `Stage` and readopts. Worth fixing in
  the same edit as R1, and `sa5` needs a test for it.
- **S2.** `CSI-host-api.md:41`: closing stops a request that was not fully **sent**, not one that had "not
  fully arrived": TCP still delivers what the guest's kernel has buffered. So a `Status` read can also come
  before the late `Stage`. A reset instead of a normal close would narrow this.
- **S3.** Say at `StatusResult.Stop` that the first start ever is `unknown`.
- **S4.** `refusal_test.go:171` says the test also covers resuming an unfinished stage. It covers a new and a
  completed one only. My probe of the `claiming` case passed; add it or change the comment.
