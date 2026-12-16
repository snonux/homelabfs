```text
Review round 1 for task v35
Host: uname -n = vm (cloud container)
Reviewed: origin/v35-t7-ipc-sit0 (8817412), one commit on 55a5aa1 (main
before the r38 record merged). It merges cleanly onto origin/main
(8f38ae0) according to git merge-tree.

Checks run:
- No `ask` CLI and no crap-check script exist in this cloud session.
  Neither counts as a blocker. No Go file changed, so the Go race and
  CRAP checks do not apply.
- Scope: the diff touches README.md, docs/lab/{Run-sheet-passes.md,
  zq3-run-plan.md, results/20261216-zq3-r38/v35-t7-harness-follow-up.md},
  and tools/lab/retained9p/{README.md, pod_fixture.py,
  test_pod_fixture.py, test_pod_preflight.py}. It touches nothing under
  internal/ and changes no v1/E2 golden or format.
- python3 -B -m unittest in tools/lab/retained9p: 616 tests, 1 error
  (LockProtocolTests.test_workload_params_and_local_identity:
  /proc/self/attr/current gives EINVAL in this container). The base
  55a5aa1 gives the same error over 602 tests.
- python3 -B -m unittest in tools/lab: 670 tests, 3 failures and 1 error
  (test_native_single_node, test_fill_delta r33->r34,
  test_guest_lock_probe_faults SIGINT, test_runtime_guard). The base
  55a5aa1 gives the same four, so this change causes none of them.
- Red first: I ran the branch's test_pod_fixture.py against the base
  pod_fixture.py.
  test_w0_ipc_is_shareable_so_w1_may_join_it fails with
  "['--ipc=private'] != ['--ipc=shareable']".
  test_down_addressless_sit0_is_accepted_only_with_ipv6_sit fails with
  "w0: network links are ['lo', 'sit0'] ... expected only lo".
  This matches the commit's Red first: annotation.
- Mutants, run against test_pod_fixture plus test_pod_preflight:
  M1  w0 --ipc=shareable -> private                    killed (2 fail)
  M2  config gate accepts n/unavailable                killed (2 fail)
  M3  sit0 IFF_UP check removed                        killed
  M4  IPv6-on-non-lo check removed                     killed
  M5  non-loopback IPv4 check removed                  killed
  M6  missing /proc/config.gz reads as "y"             killed (3 fail)
  M7  unobserved addresses accepted                    killed
  M8  preflight never starts w1                        killed (8 fail, 3 errors)
  M9  preflight never releases w0                      killed: the tests hang on
                                                       the 120 s bound (stopped by hand)
  M10 missing sit0 flags treated as 0x0                killed
  M11 kernel_option: >1 "# ... is not set" -> "n"      SURVIVED (see NON-BLOCKING)
  pod_fixture.py was restored afterwards: git status is clean.
- Each of the three fail-closed conditions for sit0 has a killed mutant:
  config y/m (M2, M6), not UP (M3), only loopback addresses (M4, M5, M7).
  A missing or non-gzip /proc/config.gz gives "unavailable" and refuses
  (test_baseline_records_ipv6_sit_..., test_sit0_on_a_kernel_without_config_gz_fails).
- IPC semantics: in podman 5.x, `--ipc=shareable` gives the container
  its own private IPC namespace, and other containers may join it. The
  host's namespace is not used. w1 joins w0 with `--ipc=container:<w0>`.
  The existing ISOLATED ipc check (w0 ipc != guest ipc) still runs, and
  test_exact_isolation_flags_and_no_weakening still bans --ipc=host.
  Isolation is not widened beyond the w0/w1 pod.
- Preflight cleanup paths, read in the code:
  - Bound: the whole pair has one 120 s deadline, and w0's exit wait
    gets at least 1 s more.
  - Never kills: w0 is always released (EPIPE is tolerated). A w0 that
    never reports or never exits is recorded as "still running;
    preserved". `podman rm` without --force then fails on it, so it
    stays and container_removed=false.
  - w1 timeout: Host.run kills only the podman client. w1's process is
    in w0's PID namespace, so it ends when w0's init exits.
  - The behaviour is tested by test_w0_that_never_reports_is_uncertain_and_never_killed,
    test_w1_client_timeout_fails_and_still_releases_w0 and
    test_r38_non_shareable_ipc_refusal_of_w1_fails.
- Claims checked against the repository:
  - tools/integration/artifacts/kernel.config has CONFIG_IPV6=y,
    CONFIG_IKCONFIG=y and CONFIG_IKCONFIG_PROC=y, and no IPV6_SIT line.
  - kernel.py runs allnoconfig, then olddefconfig.
  - The orchestrator's check of the r38 package (CONFIG_IPV6_SIT=y)
    confirms the inference.
- Pins: no test under tools/lab pins the live pod_fixture.py digest.
  test_pod_fixture and test_pod_preflight compute it. test_rehearsal and
  testdata/fill-helper-pins-r30 hold synthetic or historical values that
  do not track the file.
- Function length: the new and changed functions are under 50 lines,
  except preflight_pair at 51 lines including its def line and docstring.

BLOCKING: none

NON-BLOCKING:
1. docs/lab/results/20261216-zq3-r38/README.md "Next steps" items 1-2 are
   not updated and do not link the new v35-t7-harness-follow-up.md.
   The base had no record, so the separate file was reasonable. After the
   merge, add one pointer line to the record's Next steps. The follow-up's
   "[zq3-r38 record](README.md)" link and the run plan's link to
   results/20261216-zq3-r38/README.md are dead on this branch alone.
   They resolve after the merge with main.
2. The R38-2 wording ("very likely, still an inference", "the resolved
   config was not read") can now say that CONFIG_IPV6_SIT=y was confirmed
   in the r38 package's resolved config (orchestrator check). The T7
   verdict's baseline.kernel_config will confirm it on the guest anyway.
3. The local_ipv4 docstring (pod_fixture.py, "Every IPv4 address of the
   namespace has one, whether its device is up or not") is likely too
   strong. I recall that Linux removes an address's LOCAL route when its
   device goes down after the address was added, though I did not check
   this against kernel source here. Such an address would not show in
   fib_trie. The practical risk is nil here: the kernel creates sit0
   with no address, and the containers run with --cap-drop=all. Consider
   softening the wording, or also reading /proc/PID/net/dev or a netlink
   address dump.
4. Mutant M11 survived: no test has a config.gz with two
   "# CONFIG_IPV6_SIT is not set" lines. The outcome is "n" either way,
   which refuses, so the effect is fail-safe. A one-line subTest would
   pin it.
5. preflight_pair is 51 lines, one over the 50-line guideline. The
   post-run w0 judgement could move into a helper.
6. The task notes say the preflight "never kills". The w1 client is
   still killed by Host.run on a timeout, the same as the old
   single-container preflight. The code comment says so ("Killed only
   that client"). Mention it in the run plan for clarity.

Verdict: PASS
```
