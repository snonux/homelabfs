```text
Review round 1 for task j55
Host: vm (uname -n). Branch reviewed: claude/worker-card-task-itldvy (3b3518b),
diffed against merge base e95fd4a (origin/main has moved on to a079fec; only
the j55 commit is under review).
Not available in the cloud: `ask info` CLI and crap-check.sh (not run; neither
counts as a blocker).

Checks run:
- go build ./... ok; go vet on fsservice and all 25 importers ok; gofmt -l
  internal/fsservice clean.
- Reproduction on base: 4 parallel loops of the -race fsservice test binary,
  -test.run TestPrivateControlNamespaceReservationAndExistingConflict.
  Round 1: 3/200 failed, round 2 (with the full suite running alongside):
  2/200 failed. Base total 5/400. Every failure was
  "private_namespace_test.go:56: BUSY", the CheckPrivateControlNamespace call
  on line 55, not Store.Capture. This confirms the worker's diagnosis.
- Loaded rerun on the branch, same load: 0/200 and 0/200 = 0/400.
- Red first: completion_order_test.go copied onto base: 3/3 fail with
  "completion_order_test.go:35: completion published while the request is
  still accepted".
- Mutants (TestCompletionVisibleOnlyAfterRequestLeavesAccepted, -race, 3 runs each):
  M1 Complete outside s.mu, then delete under lock (the asked-for mutant): KILLED 3/3
  M3 drop delete(s.accepted, ...):                                  KILLED 3/3
  M5 drop Dispatch's Done()->Stale check:                             KILLED 3/3 (line 46)
  M2 delete under lock first, Complete after unlock (the rejected order): survives
  M4 Complete under one s.mu hold, delete under a second hold:          survives
- go test -race -count=1 -timeout 30m on fsservice plus every package
  importing it (go list -deps -test): cmd/hfs-nfs1-dev, checkpoint/closure,
  daemoncli, emergency/admit, fsservice (865s), fuseadapter, nfsbudget,
  nfsfront, normalnode, recovery/transition, replication/{allorigin,origin,
  sequencer}, retained9plab, sim: all ok (the other cmd/* and nfsfront/nfsdev
  packages have no test files).
- Without -race: controlledruntime, controlledvalidation, guestbridge,
  runtimeprep, viewcontrol (frozen 9p), replication/simtest: all ok.
- No test removed (diff only adds completion_order_test.go). No golden, format,
  doc, Takeover.md or takeover code touched. Scope: service.go finish() only;
  lifetimes.go, controlled.go and internal/storage untouched.

Focus questions:
- Deadlock: none. finish() is called only from the run goroutine: run() (4
  sites plus the drain of s.pending), retryLocks(), and cancelLock/exitLocks/
  closeLocks/closeProcessLocks. Those four are reached via execute() from
  evaluate() (run goroutine) or from the controlled task closure (controlled.go
  :548), which also runs on the run goroutine after Controlled() has already
  released s.mu (controlled.go:103). No s.mu hold reaches any of them.
  Under the new hold, finish calls only Completion.Complete (takes the
  completion's own c.mu, validates, clones, closes done; no callbacks) and
  setState/publishStatus (atomics only). The lock order is s.mu -> c.mu, the
  same as Dispatch (s.mu, then Done(), which takes no lock). No path takes
  c.mu and then s.mu. permit.Close() is still outside the lock.
- Woken waiter needing s.mu: Completion.Wait returns without s.mu. A woken
  caller that then calls Dispatch or CheckPrivateControlNamespace blocks for at
  most the rest of finish (one map delete) and then sees the request done and
  gone. Harmless; that is the intended effect.
- Stale on redispatch: Dispatch checks Done() before accepted[r], both under
  s.mu. With publish+delete atomic under s.mu, a redispatch sees either
  (not done, accepted) -> Busy or (done, gone) -> Stale. Never (not done,
  gone), the window the rejected delete-first order would open and in which a
  second command for the same request would be admitted; its later Complete
  fails with Exists and finish would set Blocked "completion-failed". The
  chosen order is correct.

BLOCKING: none

NON-BLOCKING:
- internal/fsservice/completion_order_test.go:17 does not cover the rejected
  order (M2) or a split-hold variant (M4); both pass the new test. M4 brings back
  the j55 window, which is narrow but real. A test that races Dispatch(r) against
  completion (or a mutex-handoff hook) would pin both. The requested mutant
  (publishing outside the lock) is killed, so this is a coverage suggestion.
- service.go:300 comment "Complete only closes a channel": Complete also
  validates, clones the result and takes the completion's own mutex. The point
  (no callbacks, no s.mu) holds; wording could say "takes only the
  completion's own lock and runs no callbacks".
- Commit message says the BUSY came from "test line 55". The call is on line
  55 and the failure is reported at line 56 (t.Fatal). Accurate enough.
- Task text attributed the BUSY to Store.Capture; reproduction shows Capture
  never failed. The worker correctly said so; the task record should be
  corrected when it is closed.

Verdict: PASS
```
