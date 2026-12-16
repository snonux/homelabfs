# Review round 1 for task y35

Reviewed in the cloud (host `vm`) on 2026-12-16: branch
`y35-r39-candidate` (`50de7df`, `3a1d23e`) against its merge base with
`origin/main`, `1a9c605b`. Since then `origin/main` has gained only
`3dd7f3a` (a docs progress report). There is no `ask` CLI and no
`crap-check.sh` here, and neither counts as a blocker. The change has no
Go code, so steps 2, 4–6 of the card apply only to the pin tests.

```text
Review round 1 for task y35
Checks run:
- git diff origin/main...origin/y35-r39-candidate: 23 files, all docs,
  evidence records, the window pins/build record/recipe default and the
  retained9p and window pin code and tests. No .go file, golden, testdata
  or v1/E2 format. Nothing under internal/fsservice, internal/normalnode
  or internal/daemoncli (only internal/guestbridge/README.md, prose).
- Kernel reuse: git diff --stat 43fbbcf5 1a9c605b over
  tools/integration/linux9p (patches, series, source.json, prepare.py),
  tools/integration/artifacts/*.py, artifacts/kernel.config,
  tools/integration/lib9p, go.mod/go.sum, tools/lab/fdescfs-namespace.c
  and every source.json under tools/integration: only linux9p/README.md,
  build.py, test_build.py and tests/controlled_received/et4_test.inc
  changed. None is a kernel input. Reuse justified.
- Daemon Go changes: git diff --name-only 43fbbcf5 1a9c605b '*.go'
  without tests = 17 files in internal/{controlledruntime,daemoncli,
  normalnode,viewcontrol}. All four are in GOOS=freebsd CGO_ENABLED=1
  go list -deps ./cmd/hfs-controlled-runtime. The linked homelabfs package
  set (30 packages) is identical at 43fbbcf5 and 1a9c605b. The record covers
  w35 (participant_fence.go, unstopped_fence.go, facts.go), x35
  (evidence.go), the normalnode lint fix (carrier_socket.go, e7fada6) and,
  correctly, 435's off-by-default serve path (d095751, 21dbf75, in range).
- Two equal daemon builds and two equal window runs: taken from the
  evidence README and build-record.json (toolchain_cross_check equal,
  597d6ad7 both sides). The local build output is not reachable from the
  cloud.
- Pins: controller.py ADMITTED and FD_ATTR = {9cd7f951…}, 8a8770b9 added
  to SUPERSEDED; rocky_kernel.py ADMITTED = {9cd7f951…}, 8a8770b9 in
  SUPERSEDED; pins.json daemon 597d6ad7, helper 3dd8f2cf, test a6d29576;
  build-record.json source_commit 1a9c605b and cross-check 597d6ad7;
  recipe CANDIDATE=1a9c605b…; run-plan Candidate, Daemon and Guest kernel
  rows and the FD_ATTR sentence at line 1376; s64-fd-attr.md;
  test_fdescfs_window_plan.py ADMITTED_DAEMON_SHA256 and source_commit.
  No remaining "current r38" pin anywhere in tools/, docs/, internal/.
  r38 evidence README is marked superseded.
- Pin mutants (test_fd_attr, test_rocky_kernel, test_preparation,
  test_fdescfs_window_plan):
  M1 controller ADMITTED -> 8a8770b9: killed (33 F, 20 E);
  M2 controller FD_ATTR emptied: killed (1 F);
  M3 pins.json daemon -> 8c936d1e: killed (1 F);
  M5 rocky_kernel ADMITTED -> 8a8770b9: killed (1 F);
  M4 recipe CANDIDATE -> 43fbbcf5: survived (see NON-BLOCKING).
- python3 -B -m unittest discover in tools/lab: 670 tests, 3 F, 1 E, 23
  skipped. In tools/lab/retained9p: 619 tests, 1 E, 5 skipped. All five
  (test_native_single_node …both_hops_and_copy,
  test_fill_delta …r33_to_r34…, test_guest_lock_probe_faults
  …signal_just_before_cleanup (SIGINT), test_runtime_guard
  …record_failure_still_stops_runtime, test_pod_fixture
  …workload_params_and_local_identity: EINVAL reading
  /proc/self/attr/current, no SELinux) fail identically on the base
  1a9c605b in this container. They predate the change and come from the
  environment. Every pin test module passes on the branch.
- .gitleaksignore: the two new entries are 50de7df reuse.json lines 94 and
  95, freebsd/libvmmapi.a and libvmmapi_pie.a sha256 digests. They are
  false positives of the kind the file header names, and nothing else was
  added. gitleaks is not installed here, so it was not rerun.
- golangci-lint: not applicable (no Go change). The local 2.5.0 built with
  go1.25 does not match the module's go 1.26.
- Evidence README (xz3-20261216-r39): says plainly that nothing was
  installed, booted or run and that no SSH was used; says
  controlled_received --scenario both was still running at the pin commit
  and does not yet qualify the candidate; the kernel is r38's, booted in
  zq3-r38. kernel-recheck.json agrees (booted false, all steps 0).
- README.md Current status: a new r39 line is present; the r38 line no
  longer claims to be the admitted candidate.
BLOCKING: none
NON-BLOCKING:
- tools/lab/build-fdescfs-window-artifacts.sh:28: no test ties the
  recipe default CANDIDATE to build-record.json source_commit. M4 (reset
  to 43fbbcf5) survives all of tools/lab. The value is correct now, and
  the gap is older than this task (r38 had it too). A one-line assert in
  test_build_fdescfs_window_artifacts.py (its readonly reader at line 192)
  would catch a stale default next time.
- The task brief listed the daemon's Go changes as w35, x35 and the lint
  fix. The record also names 435's R11 serve path, which is correct (its
  commits are in 43fbbcf5..1a9c605b and linked). Good, but the
  orchestrator's brief understated it.
- The controlled_received result is still owed in a follow-up commit. As
  briefed, this does not block: the orchestrator gates the fill on it.
Verdict: PASS
```
