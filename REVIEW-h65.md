Review round 1 for task h65
Branch: claude/nfs-port-111-fault-test-d9zacr (commit 3a1897f, one commit on origin/main 07c1ea2). Host: `uname -n` = vm (cloud).

Checks run:
- No `ask` CLI and no crap-check script in the cloud; neither is counted as a blocker.
- Rules read from disk: AGENTS.md, docs/Direction.md, docs/Test-automation.md. Not a takeover change, not a spec change, no v1/E2 golden touched, no `tools/lab/*.sh` changed (`git diff --stat origin/main... -- '*.sh'` is empty).
- Full suite: `python3 -B -m unittest discover -s tools/lab -p 'test_*.py'`. Branch: 1045 tests, FAILED (failures=2, skipped=29). origin/main: 1043 tests, the same 2 failures (test_nfs_scripts HungServer test_nfs_cost and test_run_base_under_home_is_refused, "ss missing" in this container). The +2 adds up: 2 old NoHandWrittenHosts tests replaced by 3 new ones, plus 1 new LanPin test. No other test was lost. `-race` and the Go/9p package runs do not apply (Python only).
- The moved answers behave the same: the new NOT_RECORDED entries for forwarding and swap are '0\n', the old `|| echo 0` defaults; '2048' became '2048\n' inside `$(cat)`; and the full suite passes as before.
- Doc checks: check_readme_size, `check_doc_size --base origin/main`, `check_links docs/Test-automation.md`, `doc_index.py check` and the tools/docs unittests all pass. Test-automation.md is 549 lines and 36,161 bytes.
- Port-111 mutants:
  - M1: lan_check's `no_portmapper` call commented out (nfs7-rocky.sh:449). The new `test_lan_check_fails_when_port_111_listens` FAILS. Killed.
  - M2: the ASSUME_PY port-111 check in nfs7-window.sh:962-963 removed. test_nfs7_r5 `test_each_assumption_stops_on_its_fault [port 111]` FAILS (0 != 1). Killed; the worker's account is correct.
- Red first for the scan: these were planted into the real test files and run against `NoHandWrittenHosts`:
  - P1: `'enp*'` restored at blockers:579 → FAILS ("answer file self.r.fake / 'nm-match' holds 'enp*'").
  - P2: `echo disabled` restored in the systemctl fake → FAILS.
  - P3: `|| echo 0` restored in the sysctl fake → FAILS.
- Scanner mutants (the NoHandWrittenHosts suite run against a mutated nfs7_fakescan):
  - Killed: returns of local functions not followed; heredoc check dropped; `print` no longer an output; `replace` no longer a data method; nearest-binding lookup off.
  - Survived: f-strings ignored (the probe has no f-string plant); loop-element following off (equivalent: the scope fallback still finds the binding).
- Evasion probe (a scratch test_nfs7_evade.py run through `nfs7_fakescan.scan`):
  - CAUGHT: f-string, `+` concatenation, `.format`, bytes, a local helper returning a literal (directly and through a variable), `%`, `''.join`, `.replace` on a NOT_RECORDED entry, `open(..., 'w').write`, `+=`, slicing, an `fx.FAULTS[...]` edit applied to a literal, printf in a shell fake (including `\x` escapes), heredoc and here-string, `echo ... | tee "$FAKE/calls"`.
  - MISSED:
    - E5/E6/P5: a variable assigned in another module (`other.X`, `from other import X`, or `T.X` for a constant in the scanned test_nfs7_tools.py);
    - E9: subprocess `input=`;
    - E10/E11: a positional argument to any call outside fx, such as `textwrap.dedent('...')` or `base64.b64decode('...')`;
    - E24: a dict `.get(key, 'default')` default;
    - E12/E13/E14: the arguments of named fx helpers, such as `fx.render_section([['x', ['FreeBSD hfs-test0']]], 'x')`, `fx.section([[...]], 'x')` and `fx.mountinfo_pin(mnt, server='10.9.9.9')`;
    - E19/P4: numbers, such as `'%d\n' % 1` into `forwarding`;
    - E22: `print(..., file=)`;
    - E23: `shutil.copyfile`;
    - E26/S2: an environment variable read by a shell fake;
    - E31: a lambda;
    - S5: `awk 'BEGIN{print "..."}'`;
    - S8: echo into the log path followed by cat of the log.

BLOCKING:
- tools/lab/nfs7_fakescan.py:520-523 (`check`, the `ast.Attribute` branch) and :518-519 (an `ast.Name` with no binding in its module). Problem: a literal host answer held in a variable assigned in another module is not caught. That is one of the task's named routes ("a variable assigned in another module"), and it breaks the acceptance criterion "a literal host answer ... anywhere else in a fake fails the test". Even modules the scan itself parses are not followed. How to see it:
  1. Append `NM_MATCH_X = 'enp*'` to test_nfs7_tools.py.
  2. Change test_nfs7_blockers.py:579 to `.write_text(T.NM_MATCH_X)`.
  3. Run `python3 -B -m unittest test_nfs7_fixtures.NoHandWrittenHosts`. It reports OK, where P1 (the same answer written inline) fails.
  `from x import Y` is also unresolved. The window tests already share constants across modules (T.ROCKY_FAKES, T.LOG, `NR = fx.NOT_RECORDED`, W.*), so this is the route a future fake is most likely to take. Fix: resolve `module.NAME` and imported names against the scanned modules; treat an unresolved import as an error rather than as clean. Add a plant for this to PROBE.
- tools/lab/nfs7_fakescan.py:555-558 and :562-563, 574-575 (`_check_call`). Problem: the forms the scan allows can carry a host answer, against the orchestrator check "the allowed forms (keys, section names, paths, named-helper arguments) cannot carry a host answer":
  - Every argument of a named fx helper is skipped, so `fx.render_section([['x', ['FreeBSD hfs-test0']]], 'x')`, `fx.section(<literal secs>, ...)` and `fx.mountinfo_pin(mnt, server='<any text>')` all pass.
  - Every positional argument of a call outside fx counts as a "selector", so `fx.NOT_RECORDED.get('nope', 'hand answer\n')` passes. That is the `|| echo default` pattern this task removed, rewritten in Python. So do `textwrap.dedent('answer')` and `base64.b64decode(...)`.
  How to see it: write one of these into `self.fake / 'x'` in the PROBE and run `test_the_scan_reports_exactly_the_plants`; the line is not reported. Fix: check fx helper arguments that are not a str constant used as a key, name or path (list, dict and keyword text such as `server=`); count `.get`'s second argument and the arguments of calls of unknown, non-fx functions as data; add plants for each.

NON-BLOCKING:
- Numbers are an "allowed" form but carry answers. `write_text('%d\n' % 1)` into `forwarding` passes the scan (P4 in the real tree), and it is the same answer as FAULT_ANSWERS['sysctl -n net.inet.ip.forwarding (on)']. The task names only str/bytes constants, so this is outside the letter of the criterion. Worth a follow-up for int constants in `%`/`str()`/`write_text` sinks.
- Other uncaught routes, all less likely: subprocess `input=` (no current fake answers that way; test_nfs7_keep:173 and nfs7_window:448 feed the code under test), `print(file=)`, `shutil.copy*`, environment variables read by shell fakes, lambdas, awk/sed producing literal text, echo into the log path then cat.
- The f-string handling has no plant in PROBE: the mutant that disables `ast.JoinedStr` survives. Add one f-string plant.
- nfs7_fixtures.py: the new `NOT_RECORDED.update` adds invented values ('dnf history id' 41/42, 'nft drops' 0/1, 'systemctl (other)' 'disabled'). These sit under the header "NOT_RECORDED = {} # ... from recorded values" (line 81), and Test-automation.md:396 still says NOT_RECORDED is "built from recorded values only". The commit message admits these values are not recorded. Either move them to a separate START/assumed dict or reword both claims. This is small, but it is a false doc claim on a check whose whole point is provenance.
- WINDOW_TESTS no longer scans test_nfs_scripts.py: the old marker scan covered it, and the docs drop it silently. That file is not an NFS7 window test (nfs1-3 scripts), and the new scan reports 8 findings on it (mount doubles and STUB_SERVER), so leaving it out is reasonable. Say so in the commit or the doc.
- SERVE_FAKES' `uuidgen` now reads /proc/sys/kernel/random/uuid. That works on Linux only and returns lowercase where the old fake returned uppercase. The suite passes, but it ties the fake to Linux.
- nmcli fake "connection add": `echo "$2"` after the shift loop prints an empty line if `con-name` is ever missing. It is harmless today.
- Functions under 50 lines: everything new passes. test_nfs7_fixtures.py `problems` (56) and nfs7_fixtures `_not_recorded` (71) and `_not_recorded_b6` (57) predate this change.
- Overlap with B7 (the whole-chain recorded fake host): no B7 branch was visible among the origin branches I can list, so I could not compare. h65 edits nfs7_fixtures.py (an append at the end), test_nfs7_tools.py (COMMON, ROCKY_FAKES, SERVE_FAKES, Rig.__init__, START), test_nfs7_blockers/r5/window/client/stepdry and test_nfs7_fixtures. A B7 that rewrites the same fakes will conflict in test_nfs7_tools.py's fake dicts, and its new fakes must pass this scan.

Verdict: BLOCKED
