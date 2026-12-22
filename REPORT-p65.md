# Report for task p65: harness labels closed by content

Worker report, read by the orchestrator. It is not a live doc: it is not
in `docs/Index.md`, and `doc_index.py check` was run on the task commit,
before this file was added.

- **Branch:** `p65-harness-labels`, from origin/main `67795a07`.
- **Host:** `uname -n` = `vm`.
- **Commits:**
  - `a61f8df2` saves the unmerged work as it was:
    `tools/lab/wip-p65/harness-allowlist.patch` and
    `test_harness_guard.py`. The patch did not apply to the new main.
  - `09e912da` is the task, ported onto main by hand (main now has W1a
    and nfs7-jail.sh).
  - This report is the last commit.
- **Scope:** tests and fakes only. No tool that runs on a host changed,
  and `git diff origin/main` lists no `.sh` file. There is no exceptions
  file. No lab host was used.

## What is closed, and how

1. **Labels, by content.** `nfs7_recorded.HARNESS` is one fixed, named
   set:
   - `START`;
   - the 15 states an apply makes (`STATE_CHANGES`);
   - the chain's step labels;
   - the step names, W1a included;
   - the two run names.

   Only `harness_write` and `harness_read` touch `$T/harness/`, and
   only the names `start`, `state` and `step`.
   - `harness_write` refuses a value that is not in the set.
   - `harness_read` stops loudly on anything else it finds.
   - `test_harness_labels_are_the_chains` checks that the set equals
     the states the walk meets, the list's states and the chain's
     steps.
2. **Scan.** In every scanned test and fake, Python or shell, the scan
   reports:
   - any harness path;
   - any `harness_write` whose value is not `HARNESS[...]` or `START`;
   - any `harness_write` or `harness_read` of another name;
   - any use of `_harness_file`.

   The rest of h65's scan is unchanged, and all its plants are still
   reported.
3. **Run-time check.**
   - The fake ssh and the new vms.sh helper (`vms-state`) read and write
     only through those two functions.
   - The shell fake no longer touches `harness/`.
   - A state outside the set is a KeyError.
   - In the chain, a stop takes only `fx.snapshot_after_stop(
     snap-running)` as the stopped snapshot. That is the one ASSUMED
     helper, and its answers stay on the shrink-only list.
   - `test_harness_guard.py` (7 tests) plants an answer past the
     functions and shows every reader stopping loudly.

## The ten bypass forms (REVIEW-a55.md, bc28354, "B7-on-main re-check")

| Form | Probe line | Main's scan | After |
|---|---|---|---|
| E1 `with open(harness/state) as f` | 335 | missed | reported |
| E2 a second name (`x = s.strip()`) | 337 | missed | reported |
| E3 `s += open(...)` | 338 | missed | reported |
| E4 a function's return | 339 | missed | reported |
| E5 `sys.exit(open(...).read())` | 346 | missed | reported |
| E6 `for line in open(...)` | 341 | missed | reported |
| E7 `d['s'] = open(...)` | 342 | missed | reported |
| E8 shell quoted assignment | 316 | missed | reported |
| E9 shell second name (`u=$s`) | 317 | missed | reported |
| E10 shell through `case` | 318 | missed | reported |
| harness/label from a Python fake | 343 | missed | reported |

The probe has 50 plants in all. Main's scan reports 28 and misses 22: the
ten forms above, the Python fake's `harness/label`, and the literal,
computed and direct-write forms. The scan after this change reports 50 of
50, with no extra.

## Checks

- **Whole tools/lab suite**, run in 7 parallel parts that cover all 50
  top-level test files: 1156 tests, 3 failures and 5 errors. These are
  only the 8 failures already on main:
  - 5 `test_nfs7_tools` parse_and_lint;
  - `test_nfs7_rehearse` SC2015 at `nfs7-rehearse.sh:114`;
  - 2 HungServer "FAIL ss missing".
- **Per file:** `test_nfs7_fixtures` 16 OK, `test_harness_guard` 7 OK,
  `test_nfs7_chain` 10 OK. The unrecorded list is unchanged.
- **Doc checks:** doc_index check, check_doc_size, check_readme_size,
  check_links --live and the tools/docs unittest are all OK.

## Gaps

- A path that hides the directory from the scan (`h="$T/harness"`, `cd`)
  is h65's own gap. Anything written that way still cannot reach a host
  command, because every reader is `harness_read`.
- The scan does not follow `list.append` into `recorded.json`. A chain
  test checks those keys instead.
- `tools/lab/wip-p65/harness-allowlist.patch` stays as the record of the
  saved patch. This run used no `rm`.
