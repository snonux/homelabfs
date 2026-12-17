# Review round 2 for task 7z4 (R21 async delivery wiring and admin lag)

Reviewed: the round-1 fixes on `origin/claude/async-wiring-homelabfs-low2ks`,
commits `9a4f6155` (tests, observation fixes, docs) and `ee71cae` (race
record), against round 1 (`origin/7z4-review-1`, `REVIEW-7z4.md`). Reviewer
host: `uname -n` = `vm` (cloud container). There is no `ask` CLI and no
`crap-check.sh` here. Neither counts as a blocker.

```text
Review round 2 for task 7z4
Checks run:
  go build ./...                                                      ok
  go vet ./internal/admin/ ./internal/normalnode/                     ok
  go test -count=1 ./internal/admin/ ./internal/normalnode/ ./internal/daemoncli/   ok
  GOMEMLIMIT=3GiB go test -race -count=1 -timeout 55m ./internal/admin/ ./internal/normalnode/ ./internal/replication/delivery/   ok
  GOMEMLIMIT=3GiB go test -race -count=30 -run 'TestDelivery|TestAdminLag' ./internal/normalnode/   FAIL (17/30, all TestDeliveryCutPassRetries)
  GOMEMLIMIT=3GiB go test -race -count=10 -run 'TestDeliveryCutPassRetries$' ./internal/normalnode/  FAIL 7/10 (idle 4-CPU host, load ~0.8)
  go test -count=20 -run 'TestDeliveryCutPassRetries$' ./internal/normalnode/ (no -race)   ok 20/20
  Same -race -count=10 with that test's PassTimeout raised 10ms -> 200ms (scratch edit, reverted)   ok 10/10
  GOMEMLIMIT=3GiB go test -race -count=10 (every other delivery/lag/default test, normalnode and admin)   ok
  ask info 7z4 / crap-check.sh: not available in the cloud (not a blocker)
  function length (awk over delivery.go, lag.go, server.go, delivery_test.go): none over 45 lines;
    admin dispatch back under 50 (read branch moved to Server.read)
  golden/testdata files changed: none; fsservice, daemoncli, viewcontrol, controlledruntime untouched
  Mutants (perl in place, go test -count=1 ./internal/normalnode/, file restored after each):
    KILLED M1   cut pass (DeadlineExceeded) treated as a stop        TestDeliveryCutPassRetries
    KILLED M2   cut pass leaves Converged true                        TestDeliveryCutPassRetries
    KILLED M3   Stopped never recorded                                TestDeliveryLocalReadFailureStopsLoop
    KILLED M4b  stop does not clear Converged                         TestDeliveryLocalReadFailureStopsLoop
    KILLED M12  closing check in pass() removed                       TestDeliveryCloseDuringPassIsNotAStop
    KILLED M13a observe() aliases Lag                                 TestDeliveryObservationIsACopy
    KILLED M13b observe() aliases Disconnected                        TestDeliveryObservationIsACopy
    KILLED M14  LastPassCut never set                                 TestDeliveryCutPassRetries
    KILLED M15  CutPasses never counted                               TestDeliveryCutPassRetries
    KILLED M16  local read failure swallowed (pass returns nil)       TestDeliveryLocalReadFailureStopsLoop
    SURVIVED M17 default PassTimeout = 1 h instead of the interval (every test sets PassTimeout)
BLOCKING:
  1. internal/normalnode/delivery_test.go:497 (TestDeliveryCutPassRetries).
     The round-1 B1(b) test is flaky under -race: 7 of 10 runs fail on an idle
     4-CPU container, 17 of 30 in the combined run. It sets PassTimeout to
     10 ms before convergedNode, so under -race the first catch-up of 5
     frames does not fit in one pass. Each pass's session is cut, the replica
     is recorded disconnected, Through stalls (0-4 of 5), and the wait at
     delivery_test.go:498 times out after about 15 000 passes with
     CutPasses 0-1. The failure is in the setup phase, before the fault is
     injected. With 200 ms it passes 10/10 under -race. docs/Test-automation.md
     requires the -race run, so this test will fail it intermittently. The
     ee71cae record (and my single -race run) passed by luck.
     To see it: GOMEMLIMIT=3GiB go test -race -count=10 -run 'TestDeliveryCutPassRetries$' ./internal/normalnode/
     Fix: converge under a generous PassTimeout (for example 200 ms-1 s) and
     let only the blocked read hit the deadline. The bound is copied at start,
     so the test must start with that value and keep the cut phase relying on
     blockRead (which waits for ctx.Done regardless of the bound). Then record
     the -race run again on the fixed commit.
NON-BLOCKING:
  - No forward-progress floor. The flake shows a real property. If PassTimeout
    is shorter than the fixed cost of opening sessions and shipping a batch,
    every pass ends with the replica disconnected and delivery never
    advances. This is visible (disconnected, BEHIND, not converged) and the
    default of 1 s is far above that cost, so it is not a correctness bug.
    Consider stating in DeliveryOptions/the spec that PassTimeout must exceed
    one session open plus one batch, or refusing values below a floor.
  - pass() (delivery.go:145) classifies a cut by errors.Is(err,
    context.DeadlineExceeded), not by pctx.Err(). A held Source whose own I/O
    returns a wrapped DeadlineExceeded while the pass deadline has not expired
    would be retried forever as a "cut" instead of stopping fail closed.
    Checking pctx.Err() != nil would match the spec's "cut by its deadline"
    exactly.
  - M17 survives: no test runs with PassTimeout zero, so the "defaults to the
    interval" rule in the spec and the DeliveryOptions doc is unpinned.
  - TestDeliveryCloseDuringPassIsNotAStop relies on a 20 ms sleep to be inside
    the blocked read. If the pass is not yet blocked it passes vacuously.
    M12 is killed in practice, so this is minor. Waiting on a signal from
    faultDisk.Open would make it deterministic.
  - The README says "ten mutants killed"; the commit lists nine kills (M1, M2,
    M3, M4b, M5, M12, M13, M14, M15). Trivial.
Verdict: BLOCKED
```

## Round-1 items, one by one

- **B1 (blocking): fixed in substance, but the new (b) test is flaky.**
  - (a) `TestDeliveryLocalReadFailureStopsLoop` injects a non-context
    held-journal read failure through `faultDisk`. It asserts that the loop
    stops, that `Passes` stops growing over 50 intervals, that `Stopped` wraps
    the error, and that the admin reply over a real socket has `stopped` set
    and `converged=false`. M3, M4b and M16 are killed.
  - (b) `TestDeliveryCutPassRetries` reaches the real cut-pass branch:
    `Pass` returns `DeadlineExceeded` from a read blocked until ctx ends. M1,
    M2, M14 and M15 are killed. It is not reliable under -race (BLOCKING 1
    above).
  - The red-first evidence is now behavioural. Test (a) failed on the
    round-0 code because a stopped loop kept `Converged:true`, and run()
    clearing it is the fix. I agree it is a real bug that round 1's M4 had
    pointed at only indirectly.
- **Offline replica reads CURRENT:** fixed as documentation.
  Administration.md, the R21 spec, both type docs and the test comment now
  say that CURRENT and `converged` are checkpoint facts, not liveness, and
  that `disconnected` covers only the last uncut pass. The code matches:
  a cut pass keeps the earlier `Lag`/`Disconnected`.
- **Stale entries after a cut pass:** fixed. `cut_passes` and
  `last_pass_cut` were added and tested. They are additive JSON fields and
  appear only when the hook is set, so status replies are unchanged.
- **Close depends on a ctx-honoring peer:** stated in the spec, the README
  and the `DeliveryOptions` doc.
- **normal3 vs admin1.0:** now recorded among the R21 decisions in
  Replication-protocol.md, with its reasoning and the default.
- **Unready node:** documented and pinned by
  `TestDeliveryRunsWithoutInstalledAuthority`. The recorded default (do not
  gate on READY; the receivers and the transport authorizer enforce
  authority) is safe, because the loop sends only durable frames of held
  streams.
- **Reply size:** the limit of roughly 35-40 entries is recorded and paging
  is deferred.
- **dispatch length:** fixed (`Server.read`). Behaviour is the same: an
  unauthorized read is "permission denied", and the lag branch is reached
  only when `readLevel` admitted it, so a nil hook is still denied and
  audited as before.
- **M5, M13:** pinned (`TestAdminLagEntryNames`,
  `TestDeliveryObservationIsACopy`). I re-ran both halves of M13 and both
  were killed.
- **Race record:** `ee71cae` records a full 29-package -race run of
  `9a4f6155` (all pass, 27 min). I did not repeat the 29-package run. My
  targeted runs show that the new cut-pass test fails under -race most of
  the time, so that record has to be redone after the fix.

## Default path and scope (re-checked)

- Round 2 does not touch `node.go` or `replication.go`. The default-off gates
  from round 1 still hold: `TestDefaultStartBuildsNoDelivery` and
  `TestReplicationLagOffByDefault` pass, and round 1's M6/M7 kills still
  apply.
- No serving-path change outside the R21 scope allowed by Direction item 3,
  no golden or format change, and the README Current status is updated in
  the same change.
