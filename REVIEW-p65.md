# Review round 1: p65, harness labels as a closed set

> **What:** review of `origin/p65-harness-labels` (`a61f8df2`, `09e912da`), report only.
> **When:** before its merge; drop this file then. **Sections:** Verdict, Blocking,
> Non-blocking, The five questions, New bypass forms, Checks run.

## Verdict

**BLOCKED**, on two points in tests and fakes. Both have a fix of a few lines that I tried.
No host tool changed, no test was lost, and both trial merges work.

The ten forms of `bc28354` are closed (E1 to E10: the branch's own probe reports each). The
real fakes contain no cheat today. The findings are about the promise "a closed set, so
`harness/` cannot hold a host answer, whatever a fake does with what it reads"
(`tools/lab/nfs7_fakescan.py:60`).

## Blocking

1. **The set is not closed: any string can join it, and every test still passes.**
   `tools/lab/nfs7_recorded.py:83`, `tools/lab/test_nfs7_chain.py:255-265`.
   `test_harness_labels_are_the_chains` says "`rec.HARNESS` is closed and exact", but it
   compares only `STATE_LABELS` and `STEP_LABELS`, never `HARNESS`. The scan accepts
   `HARNESS[anything]` and does not read `nfs7_recorded.py`.
   - **Seen, end to end.** I added `'FreeBSD hfs-test0'` to the tuple in `HARNESS`, wrote it
     with `rec.harness_write(t, 'step', rec.HARNESS['FreeBSD hfs-test0'])`, and let the fake
     ssh answer `uname -sn` with `print(R.harness_read(T, 'step'))`. The command got
     `FreeBSD hfs-test0`. Scan, chain, fixtures and guard: all pass.
   - **Fix (tried, chain and guard pass):** in that test add
     `assertEqual(set(rec.HARNESS), {rec.START} | met | {n for n, _, _ in self.steps})`.
     This needs `STEP_NAMES` and `CHAIN_RUNS` taken out of `HARNESS`; nothing uses them
     there (question 2). Also make it a `types.MappingProxyType`: today it is a plain dict,
     so `HARNESS['x'] = ...` works at run time.
2. **The scan now lets a fake print what it read from `harness/`; main's scan does not.**
   `tools/lab/nfs7_fakescan.py:684-685` returns "no problem" for every `harness_read` that
   reaches an output. Four forms that main's scan reports are therefore quiet (P11 to P14
   below): printing a label as the answer, and printing it after `HARNESS` was extended or
   `harness_read` replaced inside the fake. Finding 1 needs this line too.
   - **Seen:** the same probe file on both scans.
   - **Fix (tried):** report it instead, `return [(m.name, m.line(e), 'a harness label')]`.
     All four are then reported and the real tests still scan clean, since no real fake
     prints a label. Only the probe's own line 38 (`sys.stderr.write(step)  # allowed`)
     must become a plant, and `SCAN_PLANTS` 51.

## Non-blocking

1. **A row forged into the served table counts as RECORDED.** `test_nfs7_chain.py:59-62`,
   `:248`. Seen: after `table = rec.answers()` I appended a row for Rocky's `true` with the
   output `never recorded`. With the list regenerated, all chain and fixture tests pass, the
   step says 6 RECORDED instead of 5, and the list *shrinks* by one, which looks like
   progress. `test_recorded_answers_carry_no_state_label` checks a fresh `rec.answers()`, not
   the table that was served, so the report's "a chain test checks those keys instead" is not
   true. Main has the same gap. Fix: keep the served table and compare it with
   `rec.answers()` after the walk.
2. **A test can set the state back.** Seen: `harness_write(t, 'state', rec.START)` before W0.
   Reads after undo-w3's apply are then listed as made in r5's recorded end state, "recordable
   read-only now". With the list regenerated all tests pass, again one entry shorter. The
   list's diff shows it. Main has the same gap. Fix: assert that the walk never returns to a
   state it left.
3. **One set serves three files.** `start` accepts any state and `state` accepts a step name
   (T10, T12). Fix: a set per file: `start` {START}; `state` START and `STATE_LABELS`; `step`
   `STEP_LABELS`. In the chain, a wrong `state` is caught by the comparison with the list.
4. **The scan covers `test_nfs7_*.py` only.** `test_harness_guard.py` uses the same fake hosts
   and is outside by its name, on purpose. Any other test file can do the same. Fix: scan
   every test that imports `test_nfs7_window`, and name this one file as the exception. Its
   name also keeps it out of `-p 'test_nfs7_*.py'`, the command in `test_nfs7_fixtures.py:19`.
5. **Two sentences promise too much.** `nfs7_fakescan.py:60` (see above), and the report's
   "still cannot reach a host command, because every reader is `harness_read`": a fake that
   hides the path when it writes and when it reads (P1, S6) is quiet and has no run-time
   check. State the limit: the guard holds for readers that use `harness_read`.
6. **Older gaps of h65's scan,** the same on main: see the table. The cheapest to close are
   `print(..., end=)`, `sys.exit(text)`, `sys.stdout.buffer.write`, `os.write`, and in shell
   `then echo` and `a=text; echo "$a"`.

## The five questions

1. **More bypass forms:** 48 invented, 43 pass; table below.
2. **Is every member a label?** No member is a host's answer today. `START`, the 15 states and
   the 33 step labels are harness text that no host prints, and the chain compares them
   exactly. The other two groups do not belong there. The two run names are text a host does
   print, inside longer lines (W0's keep listing prints `D nfs7-...`, `nfs7-window.sh:531`).
   The bare step names are not used as labels, except `W0`, which is a step label itself.
3. **Test strength:** nothing deleted or weakened. The diff of the three existing test files
   removes no `def test` and no assertion; the chain gains one test with four assertions, and the guard adds 7 tests. The probe grows from 26 to 50 plants, and all 26 old
   ones are still there. The only loss is blocking finding 2, in the scan itself.
4. **Host tools:** none changed. The diff has no `.sh` file, no `nfs7-client.py`, nothing in
   `cmd`, `internal` or `docs`.
5. **Trial merges:** both pass.
   - `4b5-serve-lock` first, then p65: no conflict. The set needs no new state, and the
     regenerated list of 4b5 fits.
   - `b55-gate-prep` and p65: no conflict in `tools/lab`. The two conflicts, `docs/Index.md`
     and `tools/docs/doc_index.py`, are b55 against main and appear without p65 as well.

## New bypass forms

Each is one small test file given to `fakescan.scan()`, with controls that are reported.
"Quiet" means that the scan misses it. Same on main unless noted.

| Form | Scan |
|---|---|
| **Python fake** | |
| P1 path in two parts, `'/har' + 'ness/state'` | quiet |
| P2 `glob(T + '/*/state')` | quiet |
| P3 `'HARNESS'.lower()` in the path | reported |
| P4 `os.write(1, ...)`; P5 `stdout.writelines`; P6 `stdout.buffer.write` | quiet |
| P7 `print('', end=text)`; P8 `w = sys.stdout.write`; P9 `sys.exit(text)` | quiet |
| P10 `subprocess.run(['echo', text])` | quiet |
| P11 `HARNESS[x] = text`, then write, read and print it | quiet, **main reports it** |
| P12 `R.harness_read = lambda ...: text` | quiet, **main reports it** |
| P13 `HARNESS.update(...)`, then read and print | quiet, **main reports it** |
| P14 `print(R.harness_read(T, 'step'))` | quiet, **main reports it** |
| P15 `getattr(R, '_harness' + '_file')` | reported (by the text `_file`) |
| P16 answer in an environment variable; P18 `chr` of numbers | quiet |
| P17 answer table keyed by a label; P19 `print(R.START)` | reported |
| P20 `print(R.HARNESS['W0'])` | reported, main misses it |
| P21 `list.append`; P22 `dict.setdefault` | quiet |
| **Shell fake** | |
| S1 `if :; then echo text; fi`; S2 `command echo` | quiet |
| S3 `a=text; echo "$a"`; S10 `set -- text; printf %s "$1"` | quiet |
| S4 `awk`; S5 `sed`; S8 `python3 -c` | quiet |
| S6 `cat "$T"/har*/state`; S7 `h=harn; cat "$T/${h}ess/state"` | quiet |
| S9 the state label out of `ssh.log` | quiet |
| **Test** | |
| T1 row appended to `recorded.json`; T2 row edited; T9 `rec.answers` patched | quiet |
| T3 `json.dump`; T4 `print(file=)`; T5 `writelines`; T6 through `sh -c`; T16 symlink | quiet |
| T7 answer in `h.env` | quiet |
| T8 `HARNESS` grown in the test; T13 `START` replaced | quiet; the fake ssh stops, as it loads its own set (read) |
| T10 `start` set to a later state; T11 `state` set back; T12 a step name as `state` | quiet |
| T14 file copied, T15 text written, into `harness/` by a hidden path | quiet; `harness_read` stops on it |

## Checks run

All in worktrees in the clone; no lab host was contacted.

| Check | Result |
|---|---|
| main: all `test_nfs7_*` | 375 run, 3 skipped, no failure |
| p65: all `test_nfs7_*` | 376 run (one new), 3 skipped, no failure |
| 4b5 and p65: all `test_nfs7_*` | 387 run, 3 skipped, no failure |
| b55 and p65: all `test_nfs7_*` | 376 run, 3 skipped, no failure |
| p65, and 4b5 and p65: `test_harness_guard` | 7 ok on each |
| b55 and p65: guest gate and guard | 276 run, 1 skipped, no failure |
| Three mutants (blocking 1, non-blocking 1 and 2) | all survive |
| Both blocking fixes | chain and guard ok; scan clean; one probe line to change |

Not run: `shellcheck` (not in this container, so its tests skip here and I cannot confirm the
report's 8 known failures), the rest of `tools/lab` outside the NFS7 and guest gate tests, and
the wip patch, which is dropped at the merge.
