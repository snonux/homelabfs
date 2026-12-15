```text
Review round 1 for task u25
Host: vm (uname -n)
Branch reviewed: origin/u25-r36-2-t9-errno (73c53dd) against origin/main (base is main)
Checks run:
- `git diff origin/main...origin/u25-r36-2-t9-errno`: 5 files (README.md,
  docs/lab/zq3-run-plan.md, tools/lab/retained9p/{README.md,correlate.py,
  test_correlate.py}). No internal/, no fsservice/normalnode/daemoncli, no
  golden, testdata or v1/E2 format file. `git diff --check` clean.
- `ask info u25` and crap-check.sh: not available in this cloud container
  (no `ask` CLI, no crap-check script); not counted as blockers. No Go
  changed, so crap-check and `go test -race` do not apply.
- tools/lab/retained9p `python3 -m unittest`: 580 run, 1 error, 5 skipped.
  The one error (test_pod_fixture
  test_workload_params_and_local_identity, EINVAL reading
  /proc/self/attr/current, no SELinux here) fails the same way on clean
  origin/main (574 run, same single error): environmental.
- `python3 -m unittest test_correlate`: 83 OK on the branch (77 on main;
  3 new methods x 2 classes).
- tools/lab `python3 -m unittest`: branch 658 run, 3 failures, 1 error,
  23 skipped. Current origin/main (4 commits past the branch base, which
  adds 11 tests) gives 669 run with the same 3 failures and 1 error, all
  environmental: test_native_single_node generated_transport...,
  test_fill_delta r33_to_r34..., test_guest_lock_probe_faults
  signal_just_before_cleanup (SIGINT), test_runtime_guard
  record_failure_still_stops_runtime. These are the four the worker named;
  u25 touches no tools/lab top-level file.
- Red first: the branch's test_correlate.py against main's correlate.py
  gives 8 failures and 4 errors (the r36 EACCES test fails on
  armed_domain_blocked False; errno_findings missing). The commit message
  carries the `Red first:` annotation with the failing assertion.
- Mutants (test_correlate, each run separately):
  KILLED  M1 BLOCKED_ERRNOS = {EHOSTDOWN} only
  KILLED  M2 errno_findings never appends
  KILLED  M3 LOST_REPLY_CALL_ERRNO = EIO
  KILLED  M10 record carries errno_findings = []
  SURVIVED M4 `fired = True` always (not-fired branch untested)
  SURVIVED M5 m1 lstat also allows EHOSTDOWN
  SURVIVED M6 armed m0 listing also allows 0
  SURVIVED M7 armed m0 lstat also allows ENOENT
  SURVIVED M8 `armed = index == 0` (ignores fired)
  SURVIVED M9 not-fired mkdir also allows EPROTO
- Errno claims checked against the guest patches:
  0002 hfs_bridge_error: RETIRED_CELL -> -ESTALE, UNAVAILABLE -> -EHOSTDOWN,
  any other ERROR -> -EPROTO (r36 "exporter ERROR 1" -> -71: true).
  0003 hfs_control fault path: hfs_session_block(session, "uncertain control
  result", ...) (line ~2319): true. hfs_capture_owned returns -EACCES when
  session->blocked (~1206): true. Requests on a blocked session -EHOSTDOWN
  (~3481) and poll halt -EHOSTDOWN (~1477): true. Block line text "later
  operations on this mount fail with EACCES or EHOSTDOWN" (~1115): true.
  So the expected sets (CALL {EPROTO}; m0 re-read {EACCES, EHOSTDOWN}) are
  exact for the MKDIR-filtered drop, not too wide.
- Classification: classify() unchanged. r36's shape (MKDIR exposure,
  committed, m1 lstat 0 dir listing 1, m0 EACCES) still gives
  dropped-reply-effect-committed-and-visible; all old lost-reply tests pass.
- Function length: errno_findings 25, effect_seen 15, lost_reply_record 32
  lines (all under 50).
BLOCKING: none
NON-BLOCKING:
- tools/lab/retained9p/correlate.py:719-741 (probe_validity, T11/K04) has
  the same EHOSTDOWN-only assumption u25 just fixed for T9, and u25's own
  errno model (correlate.py:548-557: a blocked session refuses captures with
  EACCES) now contradicts its docstring and the module notes at lines 24
  and 77 ("EHOSTDOWN is the guest's own refusal for a session it already
  blocked"). In zq3-r36, m1 logged its ERROR 5 block after T10, and T11's
  lstat/listdir/create all failed with 13, yet blocked_evidence was [] and
  probe_reached_host true. By u25's own reading those EACCES may be local
  capture refusals, so r36's "probe was not vacuous / K04 refusal observed"
  may be unproven. Pre-existing and outside T9's scope, and not simply
  fixed by adding EACCES (a host Permission error also maps to -EACCES;
  telling them apart needs the block line or a session-state signal). This
  needs its own task before the next fill. The next fill re-pins
  correlate.py anyway, so a fix there would not move another pin. The
  plan's T11 row ("if m1 also shows the guest's own EHOSTDOWN ... vacuous")
  has the same gap.
- guest.py:69 and guest.py after_loss docstring (~1280) still say the
  blocked m0 refuses with EHOSTDOWN. These are comments only; no check
  reads them, and leaving them avoids moving guest.py's pin. They are false
  for userspace lstat/listdir/open (EACCES). Acceptable for now, but fix
  them the next time guest.py's pin moves anyway, together with the K04
  item above.
- Test gaps (mutants M4-M9 survive): nothing asserts errno_findings for the
  not-fired branch (expected mkdir 0, m0 {0, ENOENT}), for an unexpected m1
  errno, or for a widened m0 set. Because the guard is fail closed, add at
  least: (a) a fixture-not-fired record has errno_findings == [] and a
  not-fired mkdir EPROTO is a finding; (b) m1 lstat EHOSTDOWN or EACCES in a
  fired run is a finding; (c) m0 listing 0 in a fired run is a finding.
- Behaviour edge, untested: with m1 unmounted and m0 at EACCES,
  effect_seen now gives decider None, so the classification is
  effect-undetermined. Before u25 it was `inconsistent` (m0 decided). The
  new result is consistent with the existing EHOSTDOWN case
  (test_unmounted_m1_with_blocked_m0_is_undetermined) and is arguably more
  correct, but "classification logic unchanged" holds only for classify()
  itself. Add the EACCES variant of that test.
- In a fired run where a background CALL takes the drop (the plan's
  unfiltered caveat), the mkdir would fail EACCES or EHOSTDOWN, not EPROTO,
  and is now a finding. That fails closed, which is fine. Say so in the
  plan's unfiltered paragraph so the reviewer is not surprised.
- zq3-run-plan.md "zq3-r36 showed exactly this shape": r36 had no
  errno_findings field, and m0's listing errno is not quoted in the record.
  "showed this shape (errnos)" would be more exact.
Verdict: PASS
```
