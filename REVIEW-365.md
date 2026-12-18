# Review round 1 for task 365

Branch `claude/worker-card-task-hy0i2p` at 940d1d6, compared with `origin/main`
(merge base e95fd4a). Reviewer host: `vm`, 4 CPUs, go1.26.0. Cloud run: there
is no `ask` CLI and no `crap-check.sh` here, so neither was run. Neither counts
as a blocker.

```text
Review round 1 for task 365
Checks run:
- git diff origin/main...origin/claude/worker-card-task-hy0i2p: 26 files, +194/-0,
  test-only. Every added line except parallel_test.go is "t.Parallel()"
  (133 top-level tests, plus 3 failpoint subtest loops). No line was removed, so
  no assertion, seed, failpoint, Drive bound or step count changed. No v1/E2
  golden or format, docs, Takeover.md or takeover code were touched, and nothing
  was wired.
- go vet ./internal/replication/simtest: ok. gofmt -l: clean.
- go test -list: 133 tests at the base, 134 after. The only new test is
  TestEveryTestIsParallel, and no test is gone.
- Test binaries run directly with -count=1 -v, one after another (times are wall clock):
    base plain                     293 s  3158 PASS
    new  plain                      80 s  3159 PASS (3158 + guard)
    new  plain -parallel 1         228 s  3159 PASS
    new  -race                     651 s  3159 PASS, 0 DATA RACE
    new  -race -parallel 16        826 s  3159 PASS, 0 DATA RACE (ran alongside the cover runs)
    new  -race -count=3           2100 s  9477 PASS (3 x 3159), 0 DATA RACE
    new  -race                     654 s  3159 PASS, 0 DATA RACE
  That makes 5 full -race runs (1 + 1 + 3), 0 failures. The sorted PASS name sets are
  identical in every run, and identical to base plain apart from the guard.
- go test -cover simtest: 88.0% before, 88.0% after.
- Importers of simtest, under -race: internal/emergency/admit ok,
  internal/checkpoint/closure ok. They do not compile simtest's _test files, so
  the change cannot reach them.
- Shared state: the package-level vars in simtest (seeds, SeedClasses,
  unpublishedClasses = SeedClasses[:4], runnable, txnClasses, Owner,
  TransitionBackoff, r05Main and the name maps) are never assigned, appended,
  sorted or mutated anywhere in the package. There is no t.Setenv, os.Chdir,
  os.Setenv, fixed port, listener or global logger. simtest assigns no exported
  var of another package. The only mutable global among the dependencies is
  vfs.simulatorDevices, which is an atomic. Loop variables are per iteration
  (go 1.26.0 in go.mod), so the parallel subtests capture i, p, trigger and class
  correctly. TestSimFaultsRun reads env vars with os.Getenv only.
- Mutants (5 run; the 3 meant to be caught were killed):
    R1 drop t.Parallel from TestRotationPlacesRoles: TestEveryTestIsParallel FAILS ("world_test.go:10:1 ... does not start with t.Parallel()"). Killed.
    R2 transition controller subtest "tw.Restarts != 1" -> "!= 2": FAILS in parallel subtests. Killed.
    R3 txn recovery subtest "r.tw.Restarts != 1" -> "!= 0": FAILS. Killed.
    R4 participant subtest "ParticipantCrashes != 1" -> "!= 2": FAILS. Killed.
    R5 guard neutered (startsParallel returns true) + R1: passes. This is the expected
       survivor: it shows that the failure in R1 comes from the guard's own check.
  (A first try, served(..., 1) -> 2, survived because that argument is a maximum
  and the mutant was equivalent. It is not counted.)
  A scratch package checked the guard's edges. Missing t.Parallel fails. t.Parallel
  as the second statement fails. Helpers, methods named Test* and TestMain are
  ignored. A test whose parameter is not named "t" is flagged: a false positive,
  which is the safe direction.
- Red first: the commit records that TestEveryTestIsParallel failed on
  origin/main for all 133 tests. R1 reproduces that failure.
- Functions under 50 lines: the new functions are 23 and 20 lines. The comments
  are true.
BLOCKING: none
NON-BLOCKING:
- Speed target on this host: -race took 651 s and 654 s on this 4-CPU host, so
  about 10.9 min, not "well under 10 minutes". The worker measured 476 s on a
  faster host: base plain took 218 s there and 293 s here, a factor of about 1.34,
  and 476 x 1.34 = 638 s, so the two hosts agree. The speedup is real: plain
  went from 293 s to 80 s (3.7x). The base -race run was not repeated here (worker: 1379 s;
  f55: 1531 s). The remaining tail is a few heavy serial test bodies under -race:
  TxnRecoveryClassesServe 140 s, TransitionSeededClassesServe 120 s,
  M01ControllerFailpoints 118 s, TraceR05AsyncReplicaThroughOwnerChange 111 s,
  R03PartnerRestartBackfill 99 s and FullRestartEveryOrderSelectsOneCut 94 s.
  Running their inner loops as parallel subtests, as was done for the three
  failpoint loops, would shorten the critical path. That is a follow-up, not part
  of this task's coverage claim.
- docs/Test-automation.md:258-266 still keeps simtest -race out of the
  pre-merge run "until replication/simtest is faster under -race". The worker
  left that for the observer to lift, and states so in the commit.
- TestEveryTestIsParallel checks only top-level Test funcs. A new failpoint loop
  whose subtests lack t.Parallel would pass the guard and run serially. It also
  flags a test whose parameter is not named `t`, and it does not check that `t`
  is the *testing.T parameter. Both are cosmetic.
- With -parallel 16 under -race, the run took 826 s (the cover runs shared the
  CPUs). There is no benefit above GOMAXPROCS. The default -parallel is fine.
Verdict: PASS
```

uname -n: vm
