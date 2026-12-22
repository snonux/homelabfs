# Review round 3 for a55 fill r8: the final fill

Reviewed: `origin/a55-r8` at `1d965dce`: the fix `d59f8220..9e4da1e7` and the
fill `docs/lab/results/20261223-nfs7-r8`. No lab host was contacted and no code
was changed. Rounds 1 and 2 are on `a55-r8-review-1` and `a55-r8-review-2`.

**Verdict: PASS.** Nothing blocks. The window may run from `1d965dce` with
`plan.json` SHA-256
`6771e66c638898c87c191cd31f1d91746382c849614dfebfed09d8625c0b6b4d`.

## Checks

| Check | Result |
|---|---|
| Changed tests (`jail`, `tools`, `window`, `chain`, `stepdry`) and `keep`, `r5`, `blockers`, with `SHELLCHECK_OPTS='-e SC2015'` | 304 tests, all pass, 1 skipped |
| `rollback_all` and its helpers, text unchanged, against a stubbed f3 | 1200 combinations, no deviation |
| `w0_checks` of the head, run again on the committed W0 evidence (iormesh result given as clean, as recorded) | rc 0 |
| SHA-256 of all 8 tools at `1d965dce` against `plan.json` and `artifacts.txt` | equal |
| `check_readme_size`, `check_doc_size`, `check_links` | OK |
| `doc_index check`, and with it 1 of 62 `tools/docs` tests | **FAIL**: the fill's README is not in the index (F1) |

I did not run the full suite; your 1148 tests are your result.

## 1. The fix of P1 to P4

Right and complete.

- **P1:** `rocky.conf` is compared with W0's SHA-256 first. If it differs and the
  copy is missing or empty, the tool fails and leaves the switch alone.
- **P2:** a later `rollback` with Rocky running removes the switch if the journal
  says that `rocky.conf` is W0's; the tool then proves it again. If NIC or switch
  stay, it says so, names the command and ends with 1.
- **P3, P4:** exit 3 is passed on everywhere and is now tested.

The 1200 combinations add "`rocky.conf` already proven" to round 2's. In none
does Rocky stay stopped on a proven `rocky.conf`, start on an unproven one, lose
anything while pinned, or end with 0 while jail or switch are left.

**Does exit 1 after W5b confuse a later step or W9?** No. `stop_window` only
prints the rollback's exit code and treats 3 specially. `rollback` writes nothing
to `state.json`, and no step reads it. W9 does not call `rollback_all`; its own
jail rollback can be repeated. W9 still ends with 0 with NIC and switch kept,
which is the planned end state (section 9), and its record says so.

## 2. The fill

- **Tools:** every hash is the head's. Against r7, `nfs7-jail.sh` is new and
  `nfs7-net.sh`, `nfs7-serve.sh` and `nfs7-window.sh` changed. The other plan
  fields are r7's plus `"jail":"hfsnfs7"`.
- **Binaries:** both hashes are r7's (`6678aa75`). The files are not in git; I
  compared the hashes only. That commit already has what the self-test reads: it
  counts a refusal in `refused_connections` before it closes the connection.
- **Section 2 (memory):** `M0` 14,913,078,936 bytes; plus 12 GiB that is
  27.8 GB, needed 14.0 GB. Swap unused, all other VMs stopped.
- **Section 3 (replication):** Rocky and the lab subtree are `DONE`.
- **Section 6 (W0):** all jail facts are there and right: `pflog0` but no
  `enc0`, `pfsync0` or epair; no jail; the three bridge values 0; installed and
  running kernel both `15.1-RELEASE-p2`. Against r7, only counters, times and
  snapshot counts changed, and the new sections and tools were added. pf's rules
  are the same.
- **W1 dry run:** the same as r7's apart from the time.
- **Rehearsal** at `d59f8220`: all steps pass. The fix after it touches only the
  rollback, which the rehearsal does not run.

## 3. What the operator must compare; no script does

**Before W1a**

1. The checkout is `1d965dce` with no local change. `rocky-iormesh-check.sh` and
   the known-hosts files are used but are not in `plan.json`.
2. f3 has not rebooted and nobody has updated its kernel since W0 (22:12Z). W1a
   does not read W0's facts again. If in doubt, run W0 again.

**At W1a, after the apply**

3. The self-test shows `ok: control: a broadcast ping raises pf's block counter`
   with the second number higher. The line `pf is not enabled on f3: no control`
   also ends in PASS, but would not match W0: stop there.
4. f3 besides our own names is as in W0: `vm switch list` has the same `public`
   and `hfslab` rows, plus `hfsnfs` with address `-`. `ifconfig -a` has the same
   addresses and members on `re0`, `vm-public`, `vm-hfslab` and `wg0`; new are
   only `vm-hfsnfs` and `hfsnfs7h`. `pfctl -s rules` and the routes are equal.
5. Rocky was not touched: the same bhyve PID as in W0 (6387), ssh answers.
6. `dmesg` on f3 has no new warning from `if_epair`, the bridge or the jail. No
   script reads it.
7. The staged `/var/tmp/hfs-nfs7-nfs7-20261223-r8/bin/nfs7-serve.sh` has SHA-256
   `5c9782cb…f5ee`. The scripts check only the binary next to it.

**Before W1b (the first Rocky stop)**

8. f3's free memory **now**. W1b's dry run projects from W0's `M0`, and the real
   check comes only after Rocky has stopped. Work out section 2's formula from a
   fresh read: the result plus 12 GiB must be at least 13 GiB, swap 0.
9. Rocky's default kernel is still W0's (`grubby --default-kernel`). W1b
   compares the kernel only after the reboot.
10. The VNC console really shows a login through the tunnel of section 8, and the
    login is known. The script checks only that the port listens.
11. The iormesh session has been told the time (section 6, W2). The script sees
    only what runs at that moment.

**At any point:** after a STOP or a `rollback`, do not go on in this run.
`state.json` still says `passed` for W1a, so the gate would allow W1b although
jail and switch are gone. Rocky would be stopped for nothing.

## NON-BLOCKING

- **F1.** Add the fill's README to `LIVE` in `tools/docs/doc_index.py` and
  regenerate the index before the merge. No planned tool changes with that. This
  review file is not indexed either, as in rounds 1 and 2.
- **F2.** If f3's `rollback-conf` is cut after its `cp` but before its journal
  line, the next rollback finds `rocky.conf` right and writes no result. The next
  run's W0 then refuses the open entry. This is older than r8 and fails closed.

## Verdict

**PASS.** The window may run, with the comparisons of section 3.
