# Approval and script-driven test execution

> **Summary (not normative; the text below decides).** What: how tests are
> approved, scripted and checked, from unit tests to lab stages. When: before
> running or adding a test suite, a lab step or a repository check.
> Sections: approval boundary, runner contract, failure behavior, race-sized
> packages, long tests of the trim key, which tests run when, no lost tests at merge, off-lab rehearsal,
> local NFS runs, storage crash harness runs, torn tail repair, journal repair and small files on real ZFS,
> documentation checks.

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
- *Historical (9p); the code is at the tag `last-9p`:* size guest-side syscall deadlines for the HomelabFS guest (x84): a request issued while another request's ALLOCATE is pending now waits up to 30 s for it before its own 30 s request window, so one syscall can take about 60 s. Cleanup paths (close, the final release, process exit) wait uninterruptibly; other callers stop waiting on a fatal signal. An unmount also waits up to 2 s for the view to settle (z84). A request that finds its mount's view in a recall waits up to 30 s for the recall to finish and then fails with ETIMEDOUT (1a4; a page fault gets SIGBUS), so a syscall stuck behind a wedged recall returns instead of staying in D state. These windows add up: the view wait, the observation's lease exchange, the allocation wait and the request window are each 30 s, so one getattr can take about 90-120 s, and read()/write() into an hfs MAP_SHARED buffer longer (its fault pays another view wait and exchanges). Size harness alarms accordingly. A shorter harness alarm reports such a wait as a failure. The zq3 guest probe does (be4, after zq3-r14's root OPEN outlasted a 10 s admission alarm behind recalls): `guest.py` admission alarm 150 s < whole request deadline 180-240 s < `controller.py` dispatch bound (request + 15 s, at most 255 s); see the [zq3 run plan](lab/zq3-run-plan.md#guest-deadlines-and-the-guard-budget-be4).
- Produce a human-readable summary plus JSON/JUnit-style machine-readable results, package/kernel versions, seeds, timings, relevant logs, and remaining-resource inventory. Preserve useful diagnostics even when tests fail.
- The evidence of a run becomes public. Before it is committed, `tools/lab/evidence_scrub.py DIRECTORY` replaces hardware addresses, UUIDs, serial numbers where it knows the label, home paths and private addresses that are not the lab's; `--check` only names file, line and kind. "look at this" is a line where it can only guess: a person decides. Work on a copy: after a run that was cut off, start again from a new copy of the raw evidence. `--keep-from FILE` keeps the listed UUIDs of volumes that the run made itself. Its head and its output say what it does not see: read the evidence all the same. It names lists of checksums in the evidence that no longer fit, because they are of the raw files. A file with terminal colours stops it before anything is written: take the evidence without them. Every error ends with exit 2, never with 1.
- An LLM may help write the runner, review a plan, or analyze collected evidence afterward. It is not part of the test control loop and cannot approve tests on the user's behalf.

## Race-sized packages

Task kb5 sized `internal/fencebroker` for race runs.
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

## Long tests of the trim key

The rc5 tests of `internal/daemoncli` fill volumes, and every write waits for the
disk. By default four of them run a smaller sample; `HFS_RC5_LONG=1` runs them at
the daemon's own sizes. Every case is in both, but only the long run of
`TestRC5ReviewFilledByRemovesOverNFS` shows that a volume of the daemon's size gets
free. **A change to trimming or to the pace of checkpoints, and the full suite before
a lab window with `--trim`, need the long run.**

| Test | Sample | `HFS_RC5_LONG=1` |
|---|---|---|
| `TestRC5ReviewKeyChangedKills` | 4 volumes, 16 kills each, redo bound 640 KiB | 45 kills each, 2.5 MiB |
| `TestRC5ReviewRunbookCountOverNFS` | An eighth of nfs-serve's history, at most 12 changes | 16,384 operations, at most 100 changes |
| `TestRC5ReviewFilledByRemovesOverNFS` | The same eighth. A volume that stays full says so | It gets free within 100 changes |
| `TestTrimKilledAtEachStep` | A quarter of serve's history, all 37 kills | 4,096 frames |

```sh
HFS_RC5_LONG=1 go test -count=1 -timeout 55m -run '^(TestRC5Review.*|TestTrimKilledAtEachStep)$' ./internal/daemoncli
```

## Which tests run when (Paul, 2026-12-23; replaces parts of task 445)

The tests took too much time and CPU: each change needed a full race run of
everything that depends on it, and every merge started that again. From now on a
change gets a quick set, and the full suite runs once per ten merges:

| When | What runs |
|---|---|
| After every change, and before its merge | **The change's own tests** (small, isolated, covering what it changes) and the **quick set**, at most 5 minutes together: both builds, vet, lint, docs checks, the fast tests of the changed packages, and a small fixed set over the real daemon: write, restart, read back, a few crash points |
| Review | The reviewer's own attacks and probes; no repeat of the author's runs |
| After every 10 merges to `main` | **Full suite**: `HFS_ALL_KILLS=1 go test -race ./...` with the long crash, random and simulation tests |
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
  The quick set also runs the offline guest gate judge on [r9](lab/results/20261223-guest-gate-r9/README.md),
  the evidence that canary B2 requires to pass before preparation.
  Of a failed step it prints the cause and the path of the whole output in `$TMPDIR`:
  keep that file and name it in the report, since a rare failure may not come again.
  With `-short`, five sweeps over crash points in `internal/replication/sequencer` take every
  third point (`shortStride`): `TestACrashAtEveryMessageOfARun`, `TestAFailedSyncInARun`,
  `TestTheServiceDiesAndItsSuccessorGoesOn`, `TestLook4d3ATornFrameInARun` and
  `TestLook4d4TheGateAndASuccessorsFirstRun`. The full run and a run of a changed test have no
  `-short` and take every point as before.
- **Skipped tests are counted.** The quick set always ends with `SKIPPED N tests ...` and
  the reasons, the most frequent first, or `SKIPPED 0 tests`: a skip is not a pass, and 358
  tests that need a mount were skipped for weeks on a test machine without root while
  nothing said so. The skipped tests of a changed package whose reason names a mount
  (`tmpfs`, `mount`, `bind`, `loop`) run a second time under `unshare -rm`: root in a user
  namespace and a mount namespace of their own, so every mount ends with the run, with the
  step's time limit and temporary files below a short `/tmp/hfs-q...`. A failure there is a
  `FAIL`; what still skips there is counted. Other "needs root" tests stay skipped: root of a
  user namespace cannot give a file to another user or take a port below 1024, and five
  such tests failed there. A machine that allows no user namespace gets a `NOTE` and goes on.
- **Lint in the quick set** needs `golangci-lint` 2.15.0 or newer and says its version
  (`PASS lint (golangci-lint 2.16.0)`). One that is missing or older is a `FAIL lint: ...` by
  name, not a pass: on 2026-12-25 cloud sessions with 2.14.0 (errcheck 1.20) reported lint as
  clean where the operator's newer one (errcheck 1.30, in 2.15.0 and later) named dropped
  errors of channel receives, `<-ch` and `case <-ch:` of a `chan error`. The repository has no
  lint configuration and lint was not skipped; only the version differed. It runs with
  `--max-same-issues 0 --max-issues-per-linter 0`: by default the linter shows three findings
  of a kind, and cures came in rounds. `mage lint` is unchanged: it skips a missing linter.
- While writing, anchor the names, because `-run TestFoo` also runs `TestFooBar`:
  `go test -race -run '^TestFoo$' <package>`, for a subtest `-run '^TestParent$/^Sub$'`.
- `HFS_ALL_KILLS=1` runs every case of `internal/smokeadapter`; without it, as in the quick set, its large
  tables run a fixed sample and log `SAMPLE: N of M cases`. A full run without it does not count.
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
  `//go:embed` (for example `internal/fencebroker/sshexec/hfs-fence-host.sh`);
  a file compiled into a package (`.c`, `.h`, `.s`, `.syso`); `go.mod`; `go.sum`.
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

### Order of the runs (observer, 2026-12-17)

- **Order of the runs** (observer, 2026-12-17): first the packages near the
  change, as their own `go test` command; then `replication/simtest` as a
  separate command. `go test` holds back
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
   hit from the committed spec (`internal/fsservice/testdata/zq3-spec.json`),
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
phase C), `test_nfs7_way_out.py` (a kill before each journal line of every step, rollback and undo-w3; `owed`'s printed way out then settles it), and `vms.sh start-guest0` by `test_vms_sh.py`. Both `DryRun*`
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
([NFS7-r8-jail](lab/NFS7-r8-jail.md#what-is-assumed)). `test_canary_dataset.py` runs
`canary-dataset.sh` (canary dataset with a quota) on `canary_zfsmodel.py`, an assumed model of ZFS, and
`canary-quota-client.py` against a fake server; `test_review_canary_dataset.py` holds its review's attacks ([its document](design/Canary-plan/01-dataset-tool.md)). Answers the recording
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

The canary's driver (task tk5, [its document](design/Canary-plan/04-driver.md)): `test_canary_window.py` runs
`canary-window.sh` from a temporary checkout with a played `ssh`; `canary-dataset.sh` runs behind it on its model. Each
point B1 to B13 is refused by itself; a read that was cut off, lost or empty is not true. About 4.5 minutes.

The run kind `canary` (task rk5, [plan](design/Canary-plan/03-run-kind.md)): `test_canary_kind.py`, on fake
hosts, about a minute. Its `OldNames` holds the tools to what `main` gave for a run named `nfs7-*` before the kind
existed: `canary_kind_record.py` runs the jail, serve, Rocky, client and net tools and the lock with fixed inputs and
gives one SHA-256 per exit status, output, list of calls and written file (`testdata/canary-kind-old-names.json`). A
change that is meant to alter one of them records the file again, from a checkout where only that change differs, and
says so in its commit; `--text` shows the pieces themselves.

`tools/lab/nfs-cost.sh` (task 065) measures the user-visible write and read
cost over a guarded mount; results in [Performance](Performance.md#user-visible-cost-on-main-task-065-2026-12-17).

`tools/lab/nfs6-profile.sh` (task 955) measures the mount profiles with one and
two clients; command and result in [NFS6](NFS6-result.md#5-how-to-run-it),
offline tests in `test_nfs6_client.py`.

## Storage crash harness runs

See [Running it](design/Storage-crash-harness.md#running-it): tmpfs, always with `-timeout`.

## Torn tail repair on real ZFS (task 9c5)

`TestZFSTornTail` (`internal/daemoncli`) needs an empty dataset, runs as its
owner, and touches nothing outside it. Build it with
`GOOS=freebsd go test -c -o daemoncli.test ./internal/daemoncli`, then:

```text
zfs create -o quota=48M POOL/tail
HFS_ZFS_TAIL=/POOL/tail HFS_ZFS_TAIL_STOP=done ./daemoncli.test -test.run '^TestZFSTornTail$' -test.v
```

Cut the power at `POWER OFF NOW (done)`. After the reboot the second line without
`HFS_ZFS_TAIL_STOP` and with `HFS_ZFS_TAIL_ACKED=40` must pass: it only starts the
volume and reads every file. Repeat on a new dataset with `HFS_ZFS_TAIL_FULL=1` in
the first run: the dataset is then full when the repair cuts.

`HFS_ZFS_TAIL_STOP=evidence` stops before the truncate and `=cut` after it, before
its sync, each with its own `POWER OFF NOW (...)`. The second run is the same as
above. If the start then refuses the half frame, it repairs once more, starts and
reads every file; its log says which it was. After `=evidence` the half frame must
be there. After `=done` it must not, so there the second run never repairs.

`HFS_ZFS_TAIL_TRIMMED=1` in the first run does all of this on a volume that keeps its
store and has trimmed its journal. It goes with every `_STOP` and with `_FULL`. The
second run needs no extra variable: it sees the store, starts twice from it and fails if
a start does not reuse it.

## The journal repair tool on real ZFS (task cl5)

Copies, rollbacks and recorded power cuts in FreeBSD VMs, no lab:
[On FreeBSD's ZFS](spec/Checkpoints-W3-noted-disks.md#on-freebsds-zfs) has the commands and the results.

## Small files on a full ZFS dataset (task el5)

`TestZFSFullDatasets` (`internal/daemoncli`) measures the bounds of the
[disk reserve](spec/Durability/05-full-dataset.md) in one call. It is built like the test above.
It makes its datasets itself below the one it is given, so it needs that right, usually root,
and 4 GiB free in the pool:

```text
zfs create POOL/el5
HFS_ZFS_FULL=POOL/el5 ./daemoncli.test -test.run '^TestZFSFullDatasets$' -test.v
```

Twenty-four cases run side by side. Thirteen fill the volume, each with its own quota (96 to 192 MiB), records of 128 KiB and
no compression: empty files, 4 KiB, both with names of 250 bytes, 4 MiB, 20 MiB, 4 MiB with records
of 8 KiB, 16 KiB and 1 MiB, two with `copies=2`, two with a snapshot. Each fills its volume until a file is refused, opens it again on
the full dataset, reads all back and prints a table of used bytes and bounds. Then it starts the
volume twice more with `remove_old_workspaces`, which works only if each start removes the
[older workspace](spec/Durability/06-old-workspaces.md) and waits for its space; with a snapshot or `copies=2` a refusal is only told. It took two
minutes on tmpfs. The two others, `last-block` and `last-block-snapshot`, leave two old workspaces that could go, fill the
dataset from outside to its last block, print what it then still allows (rename, new file, unlink, rmdir), and start with the key: the
first must open within two starts, the second may be refused and must open with a larger quota. In both a workspace that lost a part must say so.
Alone they are `-test.run '^TestZFSFullDatasets$/^last-block'`.

Nine are for task gl5, alone `-test.run '^TestZFSFullDatasets$/^(in-place|cut-files|tight)'`:

- `in-place-bytes`, `in-place-mixed`: a random history of writes, truncates and setattrs in 16 files that are there, with writes of one
  byte or of up to 64 KiB, until a command in place gets `NO_SPACE`; a clean stop, and the start on the full dataset with every
  acknowledged byte. After 40 seconds something else takes the space, and after 80 the history
  ends even if no command in place was refused, which the log then says: close to its quota ZFS makes nearly every write wait.
  These four start once on the full dataset, not three times.
- The same with `-kill`: the history runs in a daemon of its own, which gets SIGKILL while it goes on at the full dataset.
- `in-place-holes`, `in-place-symlinks`: a byte twice in each 256 KiB of two files that are holes, and 400 symlinks with the longest names and texts,
  each changed once. The stop gets just what the reserve keeps for it, and the start just what it asks for; then all is read back.
- `cut-files`, `cut-files-compressed`: files of 93 to 128 KiB, each cut to a byte, a half, a block, or nothing and then a byte written, without
  compression and with `compression=on`, which is ZFS's own default. The line `payload` compares the blocks after a `sync` with the count.
  A start with `remove_old_workspaces` waits 10 seconds for the space of what it removes, so on a very slow pool "start 1 more" can be refused;
  the message then says that it waited.
- `tight-removes`: `--start-with-less-space` after something else took the space, removes from 600 and from 320 KiB free, one with no
  free block, a stop there, and an ordinary start with the space back, which must have exactly what was not removed.

Each table has the bound that a start reads from the journal, and what was left of it. After all cases one table has a
line for each: what the index took for each frame (in the histories in place: for each frame in place, whose bound is 512 and a part
of the data) and the start at its most, each with its bound and what was left. That table comes last in the log;
the two `last-block` cases measure no start and are not in it.

The test destroys nothing; its log names the one dataset to destroy afterwards.

It fails if a file is not as it was acknowledged, if a start is refused, or if a line passes its
bound: "sums are over" means that the reserve did not hold; "the sums hold here" that a single
bound is wrong for a volume with more of that. With `copies=2`, where the bounds are doubled, and with
records of 1 MiB the reserve is known not to hold, so there it only tells. "Another limit of the volume was met first" asks for a smaller quota.

`TestZFSSmallFiles` runs one case on a dataset that you made, with files of
`HFS_ZFS_SMALL_BYTES` (0 to 64 MiB, 4096 without it): `HFS_ZFS_SMALL=/POOL/small`.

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
