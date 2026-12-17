# Review round 1 for task x55

Branch reviewed: `claude/homelabfs-test-races-lsqv76` (5cb1552) against
`origin/main`. Reviewer host: `vm` (go1.26.0), 2026-12-17.

```text
Review round 1 for task x55
Checks run:
- `ask info x55`: not available in the cloud; the criteria come from the task text in the brief.
- crap-check.sh: not available in the cloud (exit-1 case, not run). It would not apply anyway: the change is tests only.
- git diff origin/main...branch: 4 files, all *_test.go in internal/normalnode, +28/-5.
  No production code changed. No test removed (0 `-func Test`). No golden or format files touched.
- go build ./... ok; go vet ./internal/normalnode ok; gofmt -l clean.
- golangci-lint: the installed binary is built with go1.25 and refuses the go1.26 module. Not run.
- Reproduced on main: R22 failed 5/40 under -race (DATA RACE, 4 in parallel).
- R22 on the branch: 0/50 under -race.
- Replay on the branch, natural: 0/50 under -race.
- Injected delay: 100 ms sleep before detach() in transport/conn.go writeLoop, on control
  sockets whose peer is A only (that is, B's and C's side). Not committed.
  - main: 10/10 FAIL "formation_auth_test.go:140: dial 0 -> 1: EOF", the reported message.
  - branch: 0/50 FAIL.
  - All Formation* tests on the branch with the delay: PASS.
- Mutants (all killed):
  - A: the injected delay raised to 8 s, a refusal that lasts past the retry budget.
    FAIL "dial 0 -> 1 control: reconnect exhausted: EOF", so a lasting refusal is not hidden.
  - B: no lock in deliveryFixture.dial. R22 FAIL 5/40 with DATA RACE.
  - C: no lock in setReplica. R22 FAIL 9/40 with DATA RACE.
  - D: Backoff Attempts 1 (a plain dial) with the injected delay: 3/3 FAIL.
- go test -race -count=3 ./internal/normalnode: ok (89 s).
- go test -race ./internal/daemoncli (the only importer per go list): ok.
- Frozen 9p packages without -race (controlledruntime, viewcontrol, guestbridge, runtimeprep,
  controlledvalidation) and retained9plab: all ok.
- Function length: formationGroup.connect is 49 lines.

BLOCKING: none

NON-BLOCKING:
- The commit says the red proof was "a temporary 100 ms delay before B's control-socket detach".
  That is right, but the delay has to apply to B's side only. A delay on every control socket
  does not reproduce the failure: 0/10 on main. The reason is that A's
  CloseSession -> link.Close() waits for A's own writerDone, so A's redial comes after its
  delay as well. A future re-check should condition the delay on the accepting side, as above.
- connect's Reconnect retries every dial error, including authentication refusals.
  - No caller of formationGroup.connect expects a dial to fail. All 9 call sites
    (formation_test, formation_auth_test, formation_recovery*_test) Fatalf on failure and
    then go on to use the session.
  - A lasting refusal still fails, after about 5 s instead of at once (mutant A).
  - Only a refusal that clears within the budget would be masked. Today that is exactly the
    intended transport drain.
  - A later test that needs a real dial refusal must call Transport().Dial directly, not connect.
    One sentence in connect's comment would say so.
- "Same pattern elsewhere": the commit's list matches what I found.
  - memNet.plans: carrier_sim_test.go:270 is now locked, and r20_helpers_sim_test.go:78 already was.
  - deliveryFixture.replicas is written only by the constructor (before the loop starts) and by
    setReplica.
  - The other reads (delivery_test.go:266,397,435,569 and r22_replica_sim_test.go:29,43) are
    in the test goroutine, read-only, so read/read is fine. The comment on the fixture is true.
- Rates in the brief compared with mine: R22 4/40 vs 5/40 here, then 0/200 vs 0/50 here.
  Replay natural 0/260 vs 0/50 here; with the injection 0/100 vs 0/50 here. Consistent.
- Doc checks: no docs changed, nothing to report.

Verdict: PASS
```
