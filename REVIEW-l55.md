# Review round 2 for task l55 (7z4, storage design S2: lazy plan)

Branch `claude/homelabfs-storage-lazy-plan-si3g44`, head `d8abf4f`, merge
base with main `abd762f`. Scope: only what changed since round 1
(`1f21417` round-1 fixes, `d8abf4f` merge of main with f55 and i55).
Host (`uname -n`): `vm`. Cloud run: no `ask` CLI and no `crap-check.sh`
(neither counts as a blocker).

```text
Review round 2 for task l55
Checks run:
- go build ./... ; go vet ./internal/fsservice ./internal/storage: ok.
  gofmt -l on both: clean. golangci-lint: not run (installed binary is
  built with go1.25, module targets go1.26; tool limit, not a finding).
- go test -count=1 storage, fsservice, workstats, apply: ok.
- go test -race -count=1 storage fsservice apply workstats checkpoint
  daemoncli fuseadapter logicalview nfsbudget nfsfront nfsfront/nfsdev
  normalnode replication/sequencer sim (the non-9p importers): all ok
  except one fsservice failure, TestPrefixCheckUnderSteadyLoad/damage
  ("no commit in the 202ms before the damage was found: the load had
  stopped", commit_tail_test.go:673), while the plain simtest/9p run
  shared the CPUs. Rerun: -race -count=5 of that test on the branch and on
  origin/main: 5/5 pass each; whole fsservice package -race alone: ok
  (118 s). See NON-BLOCKING 1.
- go test -count=1 (no -race) replication/simtest, controlledruntime,
  viewcontrol, guestbridge, runtimeprep, controlledvalidation,
  retained9plab: all ok (simtest 698 s, controlledruntime 618 s,
  viewcontrol 562 s).
- Lost tests (func Test/Fuzz/Benchmark/Example, abd762f vs HEAD): none
  lost; 11 new. TestPlanPassesCountVisited (i55) is rewritten, explained
  in d8abf4f (admitPlan on a fresh lazy plan visits 0, not every object).
- tools/docs/check_doc_size.py: OK (137 docs, none grew past a limit).
  Performance.md 295 lines / 24769 bytes. No golden, testdata or spec
  file changed. go.mod: btree loses its "// indirect" marker only.
- i55 tests, measured here (small -> large, per 4 KiB write + sync):
  History PASS, visited 6 -> 6; FileSize SKIP (g55) hashed/read grow,
  visited 6 -> 6; Files SKIP, visited 8 -> 106, syncs 22 -> 316, opens
  11 -> 158 (post-commit export); StoredData SKIP, hashed/read grow,
  visited 8 -> 14; CountersAllCounted PASS. Green: history only. These
  match d8abf4f and the Performance.md table exactly.
- TestPlanWorkBoundedByCatalogSize: identical per-command plan visits
  with 2 and 64 other files (create 5, rename 9, rmdir 6, write 2, sync
  1, statfs 0, ...). TestReadDirPageWorkBoundedByDirectorySize: 3 index
  entries with 8 names and with 400.
- Mutants, each against the named test only, each reverted (git status
  clean after):
  M1 finish() drops one changed object, lazy plan only
     -> TestLazyPlanPropertyRandomSequences FAILS at step 0 (lazy vs full
        mutation differ). This is the mutant round 2 asked for: killed.
  M2 finish() drops one changed object, both plans -> FAILS (service
     blocks with IO on the store's apply check, line 145).
  M3b storeSource.names drops the first name -> FAILS.
  M4 admitPlan ignores newNames -> FAILS (budget at exact count).
  M5 admitPlan ignores created objects -> FAILS.
  M6 empty() asks for len(removed) names instead of +1 -> FAILS (145).
  M7 storage.ReadDir stops counting Visited -> TestReadDirPageWork...
     and TestPlanPassesCountVisited FAIL (note 2's floor works).
  M8 storeSource.object stops counting Visited -> TestPlanWork...
     ("getattr/read/sync counted nothing") and TestPlanPassesCountVisited
     FAIL.
  M3 storeSource.names drops the last name when it returns more than
     one -> SURVIVES. See NON-BLOCKING 2.
BLOCKING: none
NON-BLOCKING:
1. internal/fsservice/commit_tail_test.go:673 (f55's test, unchanged by
   this branch): TestPrefixCheckUnderSteadyLoad/damage failed once under
   -race with about 20 other test processes on the host; passes alone on
   the branch and on main. Timing sensitivity of f55's test, not an S2
   regression. Worth a note to f55's owner if it recurs in the merge-time
   race run.
2. internal/fsservice/plan.go:321 (empty): the property test never asks
   the store for more than one name, because no single command removes a
   name from a directory and then checks that directory for emptiness
   (limit = len(removed)+1 is 1 in every reachable case I found). A
   mutant that truncates a multi-name answer survives. Probably
   equivalent today; TestPlanEmptyCountsOwnRemovals covers the limit > 1
   branch directly. No action needed unless a future command makes it
   reachable.
3. The round-1 BLOCKING item is resolved: TestLazyPlanPropertyRandomSequences
   exists (8 seeds x 150 commands, every command kind, tight budgets, an
   injected store failure and a restart per seed, floors
   ok>=300/refused>=20/faults>=8/restarts>=16) and kills the lazy-plan
   "drop one changed object" mutant at step 0.
   Round-1 notes: 2 (non-zero floors) present and proven by M7/M8;
   3 (TestStatfsCountsRetiredObjects, before and after restart) present
   and passing; 5 (open check's scope) and 6 (reap's export still
   remaining) stated in docs/Performance.md. Note 1 (i55 counters) done in
   the merge: planVisits and readDirVisits are gone, every planning hook
   counts in workstats.Visited, no hook from main lost (Export's count in
   image.go, newPlan, admitPlan kept; store reads, name lists, the full
   index count shared by rebuild and VerifyIndex, and ReadDir added).
4. Pre-existing long functions (prepareMutation 242 lines, planControlled
   266, etc.) are outside this round's scope.
Verdict: PASS
```
