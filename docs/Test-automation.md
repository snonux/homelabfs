# Approval and script-driven test execution

[Native integration tests](Integration-tests.md) · [FreeBSD lab](FreeBSD-test-lab.md) · [Live smoke tests](Live-smoke-tests.md)

## Mandatory approval boundary

**Since 2026-12-13, Stage 1 integration tests and Stage 2 live smoke tests need no per-run approval.** Paul's standing approval covers them ("you never ever need my GOs and approvals to start on the tasks"; see [AGENTS.md](../AGENTS.md)). The hard limits in AGENTS.md still apply: disposable lab and canary volumes only, reviewed fills only, never force-kill Rocky, never run the three guests alongside Rocky. Until 2026-12-13 each run needed Paul's explicit approval, and the earlier records reflect that rule.

Each stage has its own approval. Finishing integration tests does not authorize deployment or live smoke tests automatically. Deployment itself follows a separately authorized canary installation plan. Current scope is synthetic data in disposable lab/canary volumes; no production workload migration or NFS retirement is included. Disruptive deployment profiles use isolated test infrastructure, while live shared-host smoke remains non-disruptive.

Read-only planning may inspect versions, available resources, and existing state. It must not provision or start test VMs, stop Rocky, change configuration, install packages, inject faults, create test volumes, or issue workload I/O. Those actions belong to approved execution.

Separately requested offline infrastructure preparation may create stopped VMs without authorizing a test run. The [f3 preparation](FreeBSD-lab-preparation.md) was explicitly requested and leaves the guests stopped. Its script does not authorize booting guests, stopping Rocky, or executing either test stage.

The [initial PoC helpers](Lab-operations.md) now support explicit VM lifecycle actions and bounded compatibility checks. They were exercised during the separately approved 2026-10-25 run. They are not the complete plan-bound, crash-resumable runner specified below, and their flags do not grant approval for another run.

## Runner contract

Implement the lifecycle as version-controlled scripts with explicit inputs and machine-readable outputs. The intended workflow is:

```text
prepare plan → operator reviews and approves run → execute scripts → collect evidence → cleanup/restore → report
```

The [lab runner](Lab-runner.md) provides `plan`, `execute`, `status` and
`cleanup`/reconciliation commands. Its [Stage 2 profile](Live-smoke-runner.md)
also provides `smoke-plan` and a pinned deployment-adapter protocol with bounded
Rocky probes. Native scenario drivers and deployed management/inspection APIs
remain separate implementation prerequisites. The existing `tools/poc/`
programs are individual experimental probes and are never imported by the
runner.

A plan records a run ID, stage, immutable artifact versions/checksums, targets, directories/volumes, resource budgets, allowed disruptions, tests/seeds, runtime and I/O limits, evidence destinations, cleanup actions, and state-restoration requirements. Execution must verify the approval matches the exact plan and reject stale or changed plans. Approval is recorded explicitly by the operator; no default-yes prompt, elapsed-time approval, automatic CI approval, or LLM-generated approval token.

Once approved, the scripts execute without routine LLM participation. Deterministic setup, assertions, retries, timeouts, cleanup, and restoration are implemented in code. The approved plan covers its expected fault injection and teardown; it should not demand a new prompt at every step. Any change to targets, disruption scope, artifact versions, or resource limits requires a new plan and approval.

## Failure behavior and reporting

- Use bounded retries and deadlines. An unexpected condition stops dependent work and invokes the already approved safe cleanup/restoration path; it does not ask an LLM to invent live repairs.
- Keep run state and artifacts outside the disposable cluster. Record started/completed steps durably so execution and cleanup can resume idempotently after interruption.
- Separate assertion failures, infrastructure/resource failures, test timeouts, cleanup failures, and restoration failures. Provide a nonzero exit status for an incomplete or unsuccessful run.
- Size guest-side syscall deadlines for the HomelabFS guest (x84): a request issued while another request's ALLOCATE is pending now waits up to 30 s for it before its own 30 s request window, so one syscall can take about 60 s. Cleanup paths (close, the final release, process exit) wait uninterruptibly; other callers stop waiting on a fatal signal. An unmount also waits up to 2 s for the view to settle (z84). A request that finds its mount's view in a recall waits up to 30 s for the recall to finish and then fails with ETIMEDOUT (1a4; a page fault gets SIGBUS), so a syscall stuck behind a wedged recall returns instead of staying in D state. These windows add up: the view wait, the observation's lease exchange, the allocation wait and the request window are each 30 s, so one getattr can take about 90-120 s, and read()/write() into an hfs MAP_SHARED buffer longer (its fault pays another view wait and exchanges). Size harness alarms accordingly. A shorter harness alarm reports such a wait as a failure. The zq3 guest probe does (be4, after zq3-r14's root OPEN outlasted a 10 s admission alarm behind recalls): `guest.py` admission alarm 150 s < whole request deadline 180-240 s < `controller.py` dispatch bound (request + 15 s, at most 255 s); see the [zq3 run plan](lab/zq3-run-plan.md#guest-deadlines-and-the-guard-budget-be4).
- Produce a human-readable summary plus JSON/JUnit-style machine-readable results, package/kernel versions, seeds, timings, relevant logs, and remaining-resource inventory. Preserve useful diagnostics even when tests fail.
- An LLM may help write the runner, review a plan, or analyze collected evidence afterward. It is not part of the test control loop and cannot approve tests on the user's behalf.

## Offline recall workload model

`mage test` (plain `go test ./...`, no `-short`) also runs the zq3-r8 recall
workload model in `internal/controlledruntime` (`recall_workload*_test.go`,
task 984). It replays the bootstrap and the k64 usable gate against the
assembled runtime with a 2 s guest observer, so it pays real observation
latency: about 85-90 s of wall time (about 135 s under `-race`), with its
schedules in parallel. `go test -short` skips it. `HFS_RECALL_MODEL_LATENCY`
(a Go duration) changes the observer latency. The model's admission reuse
rule runs on a model clock (observations plus guest idle time), so its
observation counts do not drift with host load (i84).

Package durations under load: `internal/viewcontrol` runs its four long,
fsync-bound workloads (ZQ3RunWorkload, ZQ3LeaseCycles, ZQ3LeaseFreeMutations,
TransportClean128) in parallel; at load ~17 on 8 cores the package took about
14 min, inside `go test -timeout 20m ./...`. Under `-race` and load the four
together took about 37 min, so race runs of that package need a larger
`-timeout`. A package timeout skips test cleanup, so it can leave fixture
directories under `$TMPDIR`.

Since task 0u4 the package sizes itself under `-race` (`raceSized` in
`internal/viewcontrol/race_sizing_test.go`; `HFS_RACE_FULL=1` restores the
full sizes). Its cost is CPU, not output (the whole package logs about
26 KB): the race detector instruments the real provider, bridge, service
and controller stack. `TestZQ3RunWorkloadFitsLifetimeBounds`, a fixed-size
zq3 run whose margins need the whole run, skips under `-race` (600 s on its
own) and still runs in plain `go test`. `TestZQ3LeaseCyclesRecycleViewIdentities`
runs its `-short` size (120 cycles), which its own "run too small" check
still holds past both old walls. That reduced size catches only fast leaks:
the 0u4 review's mutation, leaking one view identity in 13 recycles, failed
at 350 cycles (peak 58 of 64) but passed at 120 (peak 23), so slow-leak
detection belongs to plain `go test` at full size. The test shims compare
facts with a `reflect.DeepEqual` fast path before the canonical JSON round
trip (that round trip was 7-25% of the package's `-race` CPU), and the two
pre-vj4 T1 replays that several tests share run once per binary. Their
`sync.Once` is per process, so `go test -count=N` replays them only in the
first iteration and later iterations compare against that outcome; run the
test binary several times to repeat the replays themselves.
Measured 2026-12-06, `GOMAXPROCS=4 go test -race -p 1`: the package took
673 s (was about 1680 s: the zq3 tests alone 1106 s plus 571 s for the
rest); without `-race` 176 s. Under host load it can still pass 10 min, so
race runs keep `-timeout 55m`.

Task eu4 did the same for the other two slow `-race` packages. Each has its
own `raceSized`; `HFS_RACE_FULL=1` restores the plain schedule and every
plain assertion under `-race`, but not the old busy-wait in the mapped
native reads, whose backoff applies in every build. Measured 2026-12-06,
`GOMAXPROCS=4 go test -race -p 1`, CPU-bound, small output:

- `internal/controlledvalidation`: 481 s to 104 s. 385 s of it was
  `TestReaddirCleanupFullPageWithinRealDefaultCredits`, whose seed creates
  256 entries through the real journal, and every apply re-reads the whole
  history (quadratic). The 256-entry page is the protocol's maximum and the
  point of the test, so it cannot shrink: it skips under `-race` and runs
  in plain `go test`. Under `-race` no full-page cleanup runs any more; the
  cleanup path itself still runs in the 2-3 entry READDIR_CLEANUP tests.
- `internal/controlledruntime`: 1641 s to 1550 s, measured on a busier
  host (load 4-6 against 2-4). The T1 replays are fixed-size and nothing
  is skipped; only their schedule changed. `TestZQ3T1CredentialsReplay`'s
  two runs with advance run alone in the sequential phase as
  `TestZQ3T1CredentialsReplayAlone`; the other replays run in parallel
  (four of them as parallel subtests). The mapped native reads back off
  (50 us up to 1 ms) instead of spinning, which cut the package's CPU from
  3585 s to 2875 s. Its wall time stays near 26 min because each replay is
  a sequential request chain (the package averaged 1.9 of 4 cores) and
  `go test` runs at most `GOMAXPROCS` parallel tests. The rest is product
  CPU: the race-instrumented JSON, transport ledger protection and the
  native endpoint's `/proc` checks.
- Measured-budget rule: the runs with advance check T1's 240 s budget both
  as modelled time and as measured time (modelled plus this host's work).
  The race detector inflates host work 4-6 times (2m41s-3m45s alone on a
  quiet host, 5m16s and 5m54s at load 12-17, all with 22 s modelled), so
  under `-race` the measured figure reflects the detector, not the lab's T1
  time. A race-sized build therefore only logs it ("race build: measured X
  of budget Y, not asserted"). The modelled budget and admission alarm are
  asserted in every build, and plain `go test` (or `HFS_RACE_FULL=1` under
  `-race`) still asserts the measured budget.

## One full `-race` run per change (task 445)

Measured `-race` times of the two slowest packages:

- `internal/viewcontrol`: 673 s, about 11 min (line 85 above).
- `internal/controlledruntime`: about 24-35 min. 1550 s and "near 26 min"
  (lines 102 and 109 above); 1874 s in xz3 r24 and 2102 s in r25
  (`tools/integration/artifacts/evidence/xz3-20261127-r24/README.md`,
  `.../xz3-20261127-r25/README.md`); 1451 s in an r28 follow-up run that
  skipped `TestZQ3T1CredentialsReplay`. In r26 and in r28's full suite run
  (`go test -race -p 2 -timeout 60m ./...`, under host load) it hit the
  60 min package timeout (`.../xz3-20261127-r26/README.md`,
  `.../xz3-20261128-r28/README.md`).

Until 2026-12-16 the worker and the reviewer each repeated the full race
run in every round. From now on:

- **Intermediate rounds** (the worker's commits before the last one, and
  every review round's fixes) run the plain tests of every changed package,
  plus `-race` only on the tests that round adds or changes. Anchor the
  names, because `-run TestFoo` also runs `TestFooBar`:
  `go test -race -run '^TestFoo$' <package>`, and for a subtest
  `-run '^TestParent$/^Sub$'`. A round that changes only non-test code
  adds or changes no test, so it runs no `-race` at all. That is by design:
  the final run covers it.
- **The final commit**, the one to be merged, gets one complete `-race` run.
  It covers every changed package and every package that imports one of
  them, directly or indirectly, including through tests. It runs to
  completion with no `-run` filter, no `-short` and no early stop on the
  first failure. Race-sized packages keep their usual `-timeout 55m`. If you
  pin `GOMAXPROCS` or `-p` (lines 84 and 102 used `GOMAXPROCS=4 -p 1`; the
  xz3 runs used `-p 2` under host load, and r25-r28 record `GOMAXPROCS`
  2), record them, so wall times stay comparable.
- **Record** the full commit id, the exact command, the package list, the
  wall time and the result (pass, or the failing tests). Put this in the
  task annotation and in the review hand-off note. If a run did not finish,
  record that too; it does not count as the run.
- **Run it again** after any later change that is not exempt. Only two
  kinds of change are exempt:
  - a Markdown file (`.md`) outside `testdata/` whose path no `.go` file
    refers to, through `//go:embed` or as a string. Check it with
    `git grep -F <file name> -- '*.go'`: it must find nothing. For
    example `docs/spec/Emergency-format.md` is not exempt, because
    `internal/journal/emergency/golden_test.go` reads it. Data files under
    `docs/` (for example `docs/spec/retained9p-fixtures/*.json`) are never
    exempt;
  - Go comments that are not directives and not example output.
    Directives are `//go:` lines (`//go:build`, `//go:embed`,
    `//go:linkname`, `//go:generate` and the rest), `//export` and `//line`
    comments, `// +build` lines and the cgo preamble before `import "C"`.
    `// Output:` and `// Unordered output:` comments, and the lines after
    them that `go test` compares, count as non-comment lines.

  Every other change re-runs the full race run, in particular a change to:
  a non-comment Go line, in code or in tests (a line with code and a
  trailing comment counts as non-comment, and so does a changed string
  literal); a directive; example output; any non-Markdown file under
  `docs/`; any file under `testdata/`; a file embedded with
  `//go:embed` (for example `internal/controlledruntime/probe/installed.py`);
  a file compiled into a package (`.c`, `.h`, `.s`, `.syso`, for example
  `internal/controlledruntime/process_freebsd.h`); `go.mod`; `go.sum`.
  "Test text" means test comments and test strings only, never test code;
  of those, only comments that are neither directives nor example output
  are exempt. Exempt changes still run their own plain tests, as for an
  intermediate round.
- **"Applies to its final commit"** means the run was made on that commit,
  or on an earlier commit followed only by exempt changes.
- **The merge gate does not get weaker.** A change merges only with a
  recorded, passing full `-race` run that applies to its final commit, plus
  the full plain suite and lint. The reviewer checks the record and does
  not rerun the full race suite unless the record is missing, does not
  apply to the commit under review, or is in doubt. A missing or failed
  record blocks the merge.

To list the changed packages' importers (test imports included; the list
includes the package itself), with `P` set to a changed package:

```sh
P=git.buetow.org/homelabfs/internal/fsservice
go list -test -f '{{.ImportPath}} {{join .Deps " "}}' ./... |
  awk -v p="$P" '{for (i = 2; i <= NF; i++) if ($i == p) { print $1; break }}' |
  sed 's/\.test$//; s/_test$//' | sort -u
```

The `sed` turns test binaries (`<pkg>.test`) and external test packages
(`<pkg>_test`) back into the package they test, so `go test` accepts every
name. Checked 2026-12-16 with `P=.../internal/fsservice`: 21 packages, all
accepted by `go test`. Run it for each changed package, take the union and
pass the result to one `go test -race -timeout 55m` call. If `go.mod` or
`go.sum` changed, the recipe cannot tell which packages are affected: the
race set is then `./...`.

Defaults chosen without asking (task 445, per AGENTS.md): "importers" means
transitive importers, test imports included, because that is the larger
safe set; a changed shared test helper counts as a change to every package
that uses it; a changed `go.mod` or `go.sum` makes the race set `./...`.

## tools/lab unit tests: serial reference and parallel runner (task a45)

The reference is the serial run, from the repository root:

```sh
python3 -B -m unittest discover -s tools/lab
```

It stays the command for the final check of a change (with the full suite
and lint) and for any recorded result. For worker and reviewer
intermediate rounds, the parallel runner may be used instead:

```sh
python3 -B tools/lab/run-tests-parallel.py --expect-tests <N> --expect-skipped <S>
```

It discovers the same tests as the serial run (same loader, start
directory and pattern, in a separate interpreter), then runs one
`python3 -B -m unittest <module>` per module. The modules in its
`PARALLEL_SAFE` table run first on up to four workers, longest first. Every
other module runs alone afterwards, one at a time: the lock-probe modules,
the runtime guard, `test_wait_lab_ready`, every module with a real time
bound of 20 s or less on a path whose expected outcome is success
(the c35 lesson), and any module not yet classified. Bounds inside sheet
text count: the sheet prelude's `ck() { timeout -k 1 10 ... }` puts
`test_p10_dryrun` (its fixture `testdata/p10-dryrun/session.sh.in`),
`test_sheet_pass_lines` and `test_evidence_archive` (also a 3 s copy
bound, in tests that skip where bsdtar is missing, as in the cloud) in the
alone set. It exits 1 if a module fails, errors, prints no result, exits
non-zero after printing OK, or exceeds `--module-timeout` (900 s; its
process group is killed), if discovery fails, or if a module's or the
total test count differs from the discovered count. A module with no
tests (exit 5, "NO TESTS RAN") passes, as in the serial run.
`--expect-tests` and `--expect-skipped` compare with counts given by hand,
for example a recorded serial run.

Defaults taken without asking (AGENTS.md): a test file not in
`PARALLEL_SAFE` runs alone (fail closed), and
`test_run_tests_parallel.py` fails until each `test*.py` in `tools/lab` is
classified once. A module whose short bound never came near firing in a
measured run (for example `test_native_guest_modes`' 10 s shell bound)
still runs alone. `test_run_tests_parallel.py` also checks that no
alone-phase module overlaps any other module in time. The serial command
stays the reference for the final check: the parallel runner was named
here only after repeated runs matched it.

Measured in a cloud container (4 CPUs, idle, 2026-12-17, 708 tests, after
review round 1 moved `test_p10_dryrun`, `test_sheet_pass_lines`,
`test_sheet_pass` and `test_evidence_archive` to the alone set):

| Run | Result | Wall |
|---|---|---|
| serial | OK, 708 tests, skipped 25 | 398.8 s |
| parallel 1 | OK, 708 tests, skipped 25 | 390.9 s (parallel phase 6.1 s) |
| parallel 2 | OK, 708 tests, skipped 25 | 385.3 s (parallel phase 6.6 s) |
| parallel 3 | OK, 708 tests, skipped 25 | 377.8 s (parallel phase 6.7 s) |

The saving is now about 8-21 s (2-5 %), within run-to-run noise: nearly
all of the suite's time is in modules with short real bounds, which run
alone. (Before review round 1, with `test_p10_dryrun` and three other
modules in the parallel phase, three runs took 327-341 s against 371-382 s
serial, 8-15 %; that classification broke the 10 s rule.) A real gain
needs a separate, test-only change: for example, fixtures that give `ck`
and the 3 s copy bound a larger value when run under the parallel runner,
or splitting `test_p10_dryrun` across processes and proving its bounds
hold under load.

## Guest harness sweep

The harnesses under `tools/integration/linux9p/tests/` copy kernel source by
text range, so a guest-patch change can stop one compiling without any
routine test noticing (zt4). `tools/integration/linux9p/sweep.py` (ru4) runs
all of them against one `prepare.py` tree and prints `PASS`, `FAIL` or
`SKIPPED` with the reason per harness; it exits non-zero on any `FAIL`. It
is offline (no lab host, VM, mount or kernel build) and is neither a Stage 1
nor a Stage 2 run. Run it after every guest-patch change:

```sh
systemd-run --user --scope -q -p MemoryMax=6G -p MemorySwapMax=0 \
  python3 tools/integration/linux9p/sweep.py \
  --source <prepared tree> --output <new directory>
```

The sweep takes the shared `flock` on `/home/paul/tmp/claude/harness.lock`
itself (`--lock` changes the path), so do not wrap it in `flock` again. It
sets no memory limit of its own: the 6 GiB cap above is the limit to run it
under. Harnesses that need a budget root, kernel headers or a host tree are
`SKIPPED` unless those are passed. Options, the skip list and the latest
result table are in the
[linux9p README](../tools/integration/linux9p/README.md#harness-sweep-ru4).
Its logic is unit-tested by `tools/integration/linux9p/test_sweep.py`.

`tools/integration/linux9p/test_retire_precondition.py` (zx4; plain
`python3`, no kernel tree) runs the controlled_received builder's text check
of the guest's VIEW_RETIRE precondition on the series' own text: the
unchanged text passes, the listed mutants are refused, harmless edits pass.
Nothing else runs it, so run it after a change to the series or to that
check.

The artifact tooling has its own unit tests, which no other check runs. Run
them from their directory (they import sibling modules), under the 2 GiB
Python cap:

```sh
cd tools/integration/artifacts && python3 -m unittest
```

Among them `OwnedInputPinTests` compares every pin in
`tools/integration/lib9p/owned-inputs.json` with its file. A change to a
pinned lib9p source or test input must refresh its pin in the same change;
two pins went stale unnoticed for that reason until the zq3-r30 fill ran
the suite (task xx4).

CI may build artifacts, lint the runner, and prepare test plans. Any job that runs either integration stage or live smoke stage requires a manual approval gate tied to the plan. There are no scheduled unattended runs of these suites without explicit per-run approval.
