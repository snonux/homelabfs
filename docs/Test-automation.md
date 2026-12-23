# Approval and script-driven test execution

> **Summary (not normative; the text below decides).** What: how tests are
> approved, scripted and checked, from unit tests to lab stages. When: before
> running or adding a test suite, a lab step or a repository check.
> Sections: approval boundary, runner contract, failure behavior, offline
> recall workload model, which tests run when, no lost tests at merge,
> off-lab rehearsal, local NFS runs, guest harness sweep, storage crash
> harness runs, documentation checks.

[Native integration tests](Integration-tests.md) · [FreeBSD lab](FreeBSD-test-lab.md) · [Live smoke tests](Live-smoke-tests.md)

## Mandatory approval boundary

**Since 2026-12-13, Stage 1 integration tests and Stage 2 live smoke tests need no per-run approval.** Paul's standing approval covers them ("you never ever need my GOs and approvals to start on the tasks"; see [AGENTS.md](../AGENTS.md)). The hard limits in AGENTS.md still apply: disposable lab and canary volumes only, reviewed fills only, never force-kill Rocky, never run the three guests alongside Rocky. Until 2026-12-13 each run needed Paul's explicit approval, and the earlier records reflect that rule.

Each stage has its own reviewed plan. Finishing integration tests does not start deployment or live smoke tests automatically. Deployment itself follows a separately authorized canary installation plan. Current scope is synthetic data in disposable lab/canary volumes; no production workload migration or NFS retirement is included. Disruptive deployment profiles use isolated test infrastructure, while live shared-host smoke remains non-disruptive.

Read-only planning may inspect versions, available resources, and existing state. It must not provision or start test VMs, stop Rocky, change configuration, install packages, inject faults, create test volumes, or issue workload I/O. Those actions belong to execution, which the standing approval of 2026-12-13 covers; the hard rules in AGENTS.md still bind.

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

Task kb5 did the same for `internal/fencebroker`.
`TestNoSingleFileChangePermitsMore` removes, swaps and rolls back every single
broker record at every recorded state (125 states, 36,627 changes, 22 questions
each). The whole table runs in plain `go test`, which fails if a state or change
goes missing, so **a change to this package needs the plain run as well as
`-race`**. A race run compares only the six states after an answer, in memory
and over files, and logs how many it skipped: the broker answers one call at a
time, so the table proves record rules, not freedom from data races.

```sh
go test -count=1 -run '^TestNoSingleFileChangePermitsMore$' -v ./internal/fencebroker
HFS_RACE_FULL=1 go test -race -count=1 -timeout 55m ./internal/fencebroker   # whole table
```

Measured 2026-12-22 on 4 CPUs, whole package: `-race` 14 s, and 44 s beside 12
busy processes (before: 90 s alone, 325-334 s beside other work); plain 13 s;
`HFS_RACE_FULL=1` 59 s. With the store copy tests of lb5 the `-race` run takes
30 s, and 62 s beside 12 busy processes. Questions that only read share one broker and no store
is copied, which is most of the gain and drops nothing.

## Which tests run when (Paul, 2026-12-23; replaces parts of task 445)

The tests took too much time and CPU: each change needed a full race run of
everything that depends on it, and every merge started that again. From now on a
change gets a quick set, and the full suite runs once per ten merges:

| When | What runs |
|---|---|
| After every change, and before its merge | **The change's own tests** (small, isolated, covering what it changes) and the **quick set**, at most 5 minutes together: both builds, vet, lint, docs checks, the fast tests of the changed packages, and a small fixed set over the real daemon: write, restart, read back, a few crash points |
| Review | The reviewer's own attacks and probes; no repeat of the author's runs |
| After every 10 merges to `main` | **Full suite**: `go test -race ./...` with the long crash, random and simulation tests |
| Before a lab window, and at the end of the project | The full suite on exactly the commit whose program goes to the lab, plus the lab drivers' own tests. It must pass |

- **This holds for storage-critical changes too** (disk format, sync, journal, replay,
  recovery, trimming, ownership, fencing, takeover). Paul accepts that `main` can
  hold a fault for up to ten merges, because it carries only test data. They keep
  their independent review. Before HomelabFS holds data anyone wants to keep, this
  point is decided again.
- **Counting.** Every merge that changes something other than Markdown counts. A
  stack counts as the number of changes in it. The orchestrator records the commit,
  result and wall time of each full run on a task and in its merge note, starts the
  next run at the tenth merge at the latest, and not on the laptop.
- **While a full run is going, nobody waits:** agents go on with the next changes, each
  in its own branch, with quick set and review as usual. Merges to `main` wait for the
  result, so that the tested ten stay separate from what follows. After a pass the
  finished branches merge at once; after a failure see below.
- **When a full run fails,** collect all failures first, then fix them together. Find
  the merge that caused each one with `git bisect start --first-parent` between the
  last passing full run and the failing one, running only the failing test. Until it
  is fixed or reverted, nothing else merges into the packages concerned. A failure is
  never explained as "timing" without a repeat on a quiet machine.
- **No test is deleted or weakened** by this rule; it changes only when a test runs.
- **The quick set is `tools/quickset.py [BASE]`** (default `origin/main`), on a
  committed worktree. Packages that take minutes by themselves are listed in it as
  `SLOW`: of those only the tests that the change adds or edits run. Its `NOTE`
  lines (code without a test, a removed test) are for the reviewer.
- While writing, anchor the names, because `-run TestFoo` also runs `TestFooBar`:
  `go test -race -run '^TestFoo$' <package>`, for a subtest `-run '^TestParent$/^Sub$'`.
- A full run has no `-run` filter (splitting a package into parts
  that together cover every test is fine), no `-short` and no early stop. Slow
  packages keep `-timeout 55m`. Record `GOMAXPROCS` and `-p` if you pin them.
- **Record** for each full run the full commit id, the exact command, the package list, the
  wall time and the result (pass, or the failing tests). Put this in the
  task annotation and in the review hand-off note. If a run did not finish,
  record that too; it does not count as the run.
- **Run the quick set again** after any later change that is not exempt. Only two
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

  Every other change re-runs the quick set, in particular a change to:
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
- **Merge gate.** A change merges only with a passing quick set that applies to its
  final commit, or to the batch it is merged with, and with its review passed.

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
accepted by `go test`. For direct importers use `.Imports`, `.TestImports` and
`.XTestImports` of plain `go list` instead of `.Deps`. Run it for each changed
package, take the union and pass it to `go test -timeout 55m`, as
needed. If `go.mod` or `go.sum` changed, the recipe cannot tell which packages are affected: the
race set is then `./...`.

Defaults chosen without asking (task 445, per AGENTS.md): "importers" without
"direct" means transitive importers, test imports included, because that is the
larger safe set; a changed shared test helper counts as a change to every package
that uses it; a changed `go.mod` or `go.sum` makes the race set `./...`.

### Frozen 9p packages in storage and NFS work (observer, 2026-12-17)

`internal/controlledruntime` and `internal/viewcontrol` belong to the frozen
9p path and dominate race time: in `l55`'s race run they took 1,600 s and
1,121 s, against 258 s for `internal/fsservice`. For storage and NFS work
(the storage-core steps S2 to S8 and the NFS gates) the rule above changes
as follows:

- The 9p packages (`controlledruntime`, `viewcontrol`, `guestbridge`, `runtimeprep`,
  `controlledvalidation`) run only in the full suite.
- No test is dropped. Default-path reviews (Direction item 4) keep their
  rules. Runs already in progress when this rule was written may finish.
- **Order of the runs** (observer, 2026-12-17): first the packages near the
  change, as their own `go test` command; then `replication/simtest` and the
  frozen 9p packages as separate commands, in parallel. `go test` holds back
  the results of every package listed after a slow one, so one slow package
  must never hide the others.
- **`go build ./...` and `go vet ./...` before every merge** cover all importers; their
  tests run in the full suite. On 2026-12-17 `main` was broken for 3.5 h because
  `daemoncli` was not run; Paul accepts that risk for up to ten merges.
- **`replication/simtest`** runs in the full suite.

## No silently lost tests at merge (observer, 2026-12-17)

**Rule.** Before each merge, the orchestrator compares the test function
names on the branch with those in its merge base with `main`. Every test that
exists there and is missing on the branch must be explained in the merge note (renamed
to X, merged into Y, or deliberately removed and why). An unexplained
missing test blocks the merge. This caught a test deleted by mistake
during zz4's round-3 fixes.

One way to list the names on a commit (Go `Test`/`Fuzz`/`Benchmark`/`Example`
functions and Python `test_` methods, with their files):

```sh
names() {
  git grep -h -E '^func (Test|Fuzz|Benchmark|Example)[A-Za-z0-9_]*\(' "$1" -- '*_test.go' |
    sed -E 's/^func ([A-Za-z0-9_]+).*/\1/'
  git grep -h -E '^\s*def test_[A-Za-z0-9_]*\(' "$1" -- '*.py' |
    sed -E 's/^\s*def ([A-Za-z0-9_]+).*/\1/'
}
T=$(mktemp -d)
BASE=$(git merge-base origin/main HEAD)   # not origin/main: newer tests there are not lost
names "$BASE" | sort -u >"$T/main"
names HEAD | sort -u >"$T/branch"
comm -23 "$T/main" "$T/branch"   # in the merge base, gone on the branch
```

Names are compared, not files, so a test that only moved between files does
not show. A name that appears in more than one file counts once; when a
duplicate name may have been deleted, compare `name file` pairs instead.

## Off-lab rehearsal of every new lab step (n45)

**Rule.** No new lab step (a case, diagnostic, lifecycle step, or a change to
an existing step's syscalls or sizes) may enter a fill until it has been
rehearsed off-lab with all three of these:

1. **The exact runtime spec.** The rehearsal reads every limit the step can
   hit from the committed spec (`internal/runtimeprep/testdata/zq3-spec.json`),
   including `Service` (`LogicalBytes`, `Handles`, `Lookups`, ...) as well as
   `Views` and `Providers`. A package default does not count, and neither
   does a temporary directory on the host filesystem.
2. **The preceding cases' files present.** The volume holds what every
   earlier step of the same plan leaves, in that plan's order. Released
   cases are included: in the controlled runtime, unlinked objects keep their
   logical bytes until reclamation, and there is none.
3. **A recorded result.** The step's first effect, and each later effect
   that allocates bytes or objects, succeeds there. Where the step is
   expected to be refused, a negative test pins the refusal.

The fill review checks for the rehearsal and its test name.

Why: D45-1 (zq3-d45-1). The diagnostic's 4 MiB ftruncate got ENOSPC
because T1-T4's 4,199 logical bytes stayed charged after their release.
945's rig used a 64 MiB default budget on a fresh volume, and h45's tests used
a host directory, so neither saw it
([D45-1-enospc.md](lab/D45-1-enospc.md)). The reference rehearsal is
`internal/fsservice/d45_logical_budget_test.go` (`go test
./internal/fsservice/ -run TestD45`).

## Local NFS runs (task 665)

**Rule.** Every `tools/lab/nfs*.sh` script that mounts NFS on a workstation
(today nfs1-gonogo, nfs2-namespace, nfs3-f1-diag, nfs4-authority,
nfs11-budget, nfs-cost, nfs5-daemon, nfs6-profile; any new one too) sources `tools/lab/nfs-guard.sh` and:

1. **Mounts in a private mount namespace.** After its preflight the script
   re-runs itself under `unshare --mount --propagation private` (as a normal
   user through `sudo -n`, then back to the caller's uid and the user's
   configured groups with `setpriv --init-groups`). The test mount exists
   only there: no file manager, indexer or shell sees it, and it goes away
   with the run. Only an allowlist of variables crosses (`HFS_*`, `PATH`,
   `HOME`, locale, `TMPDIR`, Go build paths), through a mode-0600 file in
   a private directory; no value is ever on a command line, where `ps` and
   sudo's log would show it.
2. **Puts the mount point under `/var/tmp` or `/run`.** The run directory
   comes from `HFS_NFS_RUN_BASE` (default `/var/tmp`); a base that resolves
   anywhere else, such as `/home` or a `TMPDIR` under it, is refused. A
   symlink is followed: it is accepted only if its target is under
   `/var/tmp` or `/run`. `TMPDIR` is no longer used for the run directory.
3. **Runs a no-progress watchdog.** Progress is a line the script prints or
   a server reply: `bytes_recv` (not `bytes_sent`, which also grows for a
   soft-mount RPC that timed out unanswered) of the per-op lines for the
   run's mounts in `/proc/self/mountstats`. After `HFS_NFS_WATCHDOG` seconds without
   progress (default 120; nfs11-budget 300) it stops the run's own server,
   checked by PID and command line: SIGTERM with SIGCONT, after
   `HFS_NFS_WATCHDOG_GRACE` seconds (default 10) SIGQUIT, whose goroutine
   dump lands in the run's `server*.err`, and SIGKILL only if that fails.
   The soft mount then answers errors, the blocked step fails, and cleanup
   unmounts normally. Each signal is printed as a `WATCHDOG` line and kept
   in the run's `watchdog.log`. A knfsd comparison has no hfs server; there
   the watchdog only reports. **Hard mounts** (NFS7 on rocky.lan, never on
   the laptop) are not ended by a stopped server: there the watchdog must
   fail the server, not stop it (`SIGUSR1` to `nfs-serve`, or
   `nfs-serve --refuse-all` for a hung daemon; task 865, [NFS7 window
   plan](lab/NFS7-window-plan.md) section 5).

The Go tests that mount NFS keep the same three rules themselves: `unshare --mount`, `/var/tmp`, a watchdog (60 s) that stops their own
servers. Mounts are soft; `…_HARD=1` is only for a disposable VM. Without root and their variable they are skipped. `TestRealNFSMount` in
`internal/nodemount` (task ua5) wants `HFS_NODEMOUNT_NFS=1`. The CSI cases K01–K05 (task xa5, `internal/csiintegration`) have a script:
`tools/integration/csi-nfs.sh build DIR`, then as root `… run DIR`; `DIR/result.txt` says PASS, FAIL or SKIP by name. **Before a merge, also as
root:** `go test -v` of `internal/{nodemount,csicommand,csihostapi,csiintegration}`: some tests there are a SKIP for other users, and the package still says ok.

The normal unmount is still the first try; a forced lazy unmount stays a
failed step. Why: on 2026-12-17 a hung soft loopback mount under
`/home/paul/tmp` held the orchestrator and the file manager in state D for
47 minutes (task 065).

Tests: `tools/lab/test_nfs_guard.py` (run base, namespace, watchdog against
a SIGSTOPped `hfs-nfs1-dev` and a stub that ignores SIGTERM) and
`tools/lab/test_nfs_scripts.py` (`GuardWiring` for every `nfs*.sh` but
the NFS7 window tools; `HungServer` runs each script as root against a server
that stops answering and a mount that blocks until the server is gone).

The NFS7 window tools (task a55, `tools/lab/nfs7-*`) run on f3 and Rocky
under the plan's own §5 guard, not `nfs-guard.sh`; they are tested with
fakes on `PATH` by `test_nfs7_tools.py`, `test_nfs7_client.py` and
`test_nfs7_window.py` (refusals, journal resume, the hard-mount watchdog,
phase C), and `vms.sh start-guest0` by `test_vms_sh.py`. Both `DryRun*`
classes run the real apply sequence first, then every action without
`--apply` on every journal state it wrote, and accept only read-only calls;
rollback tests use journals the real steps wrote, never hand-written ones.
The window tests' fake f3 and Rocky answer with W0's recording
(`docs/lab/results/20261218-nfs7/W0-preflight/`) in the plan's phase states
A, B and C, built by `tools/lab/nfs7_fixtures.py` with every edit listed in
one table; `test_nfs7_fixtures.py` holds each fixture against the recording
and walks W0 to W9 as dry runs through those states. `test_nfs7_stepdry.py`
runs the real serve and client tools in fake f3 and Rocky roots that keep
their state, and checks each step's dry run (W4-W9, rollback) on what the
previous apply left ([NFS7-r3-fixes](lab/NFS7-r3-fixes.md)); `test_nfs7_keep.py`
runs W0's keep check on fill r4's real reads (B5); `test_nfs7_r5.py` runs
W0, `undo-w3` and the step walk from window r5's end state (B6,
[NFS7-r5-fixes](lab/NFS7-r5-fixes.md)). `test_nfs7_jail.py` runs `nfs7-jail.sh`
(fill r8) with the real `nfs7-serve.sh` on `nfs7_jailmodel.py`, a model of f3's
jails, epairs, bridge and pf that nobody recorded: each assumption is listed
with its source and the lab check that fails if it is wrong
([NFS7-r8-jail](lab/NFS7-r8-jail.md#what-is-assumed)). Answers the recording
lacks (`ip -o` forms, `GENERAL.CON-UUID`, `udevadm` after the pin, ...) are
in `fx.NOT_RECORDED`, built from recorded values only; the fakes' own
starting values (dnf ids, drop counters) are `fx.ASSUMED`; faults come from
named helpers (`fx.FAULTS`, `fx.FAULT_ANSWERS`). Its `NoHandWrittenHosts`
test checks on the syntax tree of every `test_nfs7_*.py`
(`tools/lab/nfs7_fakescan.py`, task h65) that a fake answers only through
the fixtures: a string or bytes constant a fake returns as a command's
output anywhere else (an answer file, a shell fake's echo, a Python fake's
print), also through another module, a `.get` default or a helper's
keyword, fails it. HomelabFS's own tool stubs are exempt by command name;
`test_nfs_scripts.py` (the nfs1-5 guest-path scripts, not the NFS7
window) is not scanned.

The NFS7 off-lab rehearsal (task a55 phase 3) is the exception that runs on
a workstation: `sudo tools/lab/nfs7-rehearse.sh` (`--dry-run` prints the
settings and steps). It enters the `nfs-guard.sh` namespace, serves
`homelabfs nfs-serve` on a veth pair as `nfs5-daemon.sh` does, mounts
**soft** only (`soft,timeo=30,retrans=2` plus the profile options) and calls
the window's own W6-W8 functions and watchdog from a sourced
`nfs7-window.sh`, with local stand-ins for `nfs7-serve.sh` and
`nfs7-client.sh` and every workload through the real `nfs7-client.py`.
Extra: EIO within 5 s of `SIGUSR1`. A short `HFS_NFS_WATCHDOG` (such as 20)
is allowed; `HFS_NFS7R_DEADLINE` (default 90 min) bounds the whole run, and
mount state is read only from `/proc/self/mountinfo`. One PASS/FAIL line per step, `RESULT`, and `summary.json` in
the run directory; tests in `test_nfs7_rehearse.py`.

The NFS guest gate (tb5): `test_guestgate_eval.py`, `_client.py`, `_runner.py` and
`_rehearse.py` test evaluator, workloads, driver and rehearsal offline;
`sudo tools/lab/guestgate-rehearse.sh` is its rehearsal ([run sheet](lab/Guest-gate-run.md)).

`tools/lab/nfs-cost.sh` (task 065) measures the user-visible write and read
cost over a guarded mount; results in [Performance](Performance.md#user-visible-cost-on-main-task-065-2026-12-17).

`tools/lab/nfs6-profile.sh` (task 955) measures the mount profiles with one and
two clients; command and result in [NFS6](NFS6-result.md#5-how-to-run-it),
offline tests in `test_nfs6_client.py`.

## Guest harness sweep

*Historical (9p), frozen 2026-12-17:* the 9p guest harness stays as the way
back until NFS10 removes it; do not extend it.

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

`tools/integration/linux9p/test_harness_compat.py` (j45; plain `python3`, no
kernel tree, no compiler) checks two drifts that broke the `controlled` and
`controlled_received` harnesses after f45: every positional
`Hfs9pVerifier` initializer under `tools/integration` must give one value
per field of `lib9p/src/hfs9p.h`, and `controlled_received` must define the
kernel clock names `hfs_mmap.c` and `hfs_view.c` use and copy every
`hfs_mmap_timing_*` helper. Run it, and then the harness sweep
(`sweep.py`, which is what actually builds the harnesses), after any change
to the guest patches (0004, 0005) or to the lib9p `hfs9p*` sources or
headers. A candidate whose patches or exporter sources changed must also
run `controlled` and `controlled_received --scenario both` before its fill
review; f45 listed neither as not run, and both had stopped compiling.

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

## Storage crash harness runs

See [Running it](design/Storage-crash-harness.md#running-it): tmpfs, always with `-timeout`.

## Documentation checks

The AGENTS.md documentation rule (tasks r55/s55, 2026-12-17) is checked by
plain `python3` scripts under `tools/docs/`. Run them by hand from the
repository root before committing a doc change:

- `check_readme_size.py`: `README.md` at most 150 lines and 12 KiB (12,288
  bytes); both limits apply on their own.
- `check_doc_size.py`: no live doc over 600 lines or 48 KiB (49,152
  bytes; task z55, so text packed into long lines counts), except those
  listed with their lines and bytes in `tools/docs/oversized-docs.txt`;
  both counts may only shrink. A necessary correction to a listed doc may
  add one `margin PATH: +N lines / +M bytes, reason, date` line (at most
  +10 lines and +2 KiB), which the doc's split removes; and every other
  live doc over 150 lines starts with a summary block (`> **What:** ...
  **When:** ... **Sections:** ...`, or `**Parts:**` for a split doc) in its
  first 12 lines (task v55). With `--base REV` (CI passes the merge base of
  a pull request, or the commit before a push to main) it also compares the
  list with its version at REV: no doc newly listed, no count raised, no
  existing margin raised.
- `doc_index.py check`: `docs/Index.md` lists every live Markdown file once
  and every other file sits under a listed history folder; the index itself
  stays within 200 lines and 24 KiB and matches `doc_index.py write`
  (rerun `write` after adding a doc or when a size class changes). Only the
  9p and zq3 material that existed on 2026-12-17 is history; a later lab run
  under `docs/lab/results` or a new `docs/lab` or `docs/design` file is live
  and needs its own line.
- `check_links.py FILE...` (or `--live`): every relative link and `#anchor`
  resolves (GitHub heading slugs, duplicates numbered, explicit `<a id>`);
  run it over every doc a change touches.
- `cd tools/docs && python3 -m unittest`: the scripts' own tests.

A live doc over 600 lines becomes an index plus parts with
`split_doc.py split DOC` (task v55): the doc keeps its title, a summary block
and the text before its first `##` heading; the rest moves unchanged, except
rebased link targets, into parts under a folder named after it, each under
600 lines and within 48 KiB with its own summary block (a `##` section over
48 KiB is cut at a `###` or `####` heading). The index ends with a section map: an
`<a id>` per old heading, so every old `DOC.md#anchor` link still lands, one
click from the part. The parts table gives the old line ranges for line
citations. The parts folder gets one indented line under the doc in
`docs/Index.md` (`SPLITS` in `doc_index.py`), with the number of parts and
their size classes; the doc's Parts table says what each part holds. The split's config is in
`split_doc.py` (a doc that is mostly prose before its first `##` sets `keep`
and names its parts' `topics`; the parts of a history doc stay under its
history entry, without a line of their own); remove the doc from `oversized-docs.txt` in the same change.

`check_doc_size.py` and `doc_index.py` consider only Markdown files git
tracks (`git ls-files`), so untracked local agent worktrees under
`.claude/worktrees/` do not fail them on a developer machine (task y55).
Outside a git work tree they walk the tree and skip hidden directories.
A new doc is seen on the git path only once it is `git add`ed, so a missing
index line shows up after staging; CI is unaffected.

They run in CI in their own workflow, `.github/workflows/docs.yml`, on every
push to main and every pull request (added by the orchestrator at the r55
merge, 2026-12-17; the agent token could not change workflow files). It is
kept apart from `.github/workflows/ci.yml` on purpose: that workflow still runs
only on `workflow_dispatch` and on pushes to `codex/linux-fuse-ci-20261029`, so
the documentation checks add no Go, FUSE or lab job to pushes on main. Moving
the Go checks onto main is a separate decision.

`tools/docs/status_log.py verify docs/Status-log.md` re-proves the one-off
move of the old README status entries into `docs/status-log/`;
`split_doc.py verify` re-proves every split (byte-identical text, old anchors,
links of every doc that cites it) and `summary_blocks.py verify` that the v55
summary blocks were pure insertions. These three need old commits, so they
are run by hand, not in CI. They prove a move, not today's text: once moved
text is edited they fail on main, so run them in a `git worktree` at the
commit of the move: `d6e71f7d` for the status log, `edac42d2` for the summary
blocks, `61b6de26` for the splits of 2026-12-17.

CI may build artifacts, lint the runner, and prepare test plans. Any job that runs either integration stage or live smoke stage is started by hand for one reviewed plan. There are no scheduled unattended runs of these suites.
