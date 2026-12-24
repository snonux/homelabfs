PASS with conditions

# Independent review of rk5-canary-kind e7a22722

**What:** the run kind `canary-YYYYMMDD-rN` in the lab tools and the lab's lock (CN3 of
`docs/design/Canary-plan.md`). No product code was changed. **Tests:** branch
`rk5-review-tests`, 9e9bd4a4, `tools/lab/test_rk5_review.py`: `test_r<N>_*` are the findings and
red, the others are guards and green. Fake hosts only; no lab host was contacted.

No canary can run before its driver (CN5) exists, so nothing here is in danger today, and
nothing blocks the merge. R1 to R3 must be settled before that driver relies on the lock.

## Conditions

| | What | Due |
|---|---|---|
| C1 (R3) | `close-line` compares `--run` with the run of the folder (its `plan.json`, or the lock's line for that folder) and refuses another | before the merge of CN5 |
| C2 (R1, R2) | For a canary only `undone` settles; an empty journal beside a state that names steps is a debt, as a missing one is | before the merge of CN5 |
| C3 | CN5 says who takes a canary's directory out of `/var/tmp/hfs-nfs7-keep` on both hosts, and when. Otherwise W0 of every later NFS window refuses | before the first canary |

## Findings

**R1. A step called `W9` or `undo-w3` settles a canary.** D13 and the text say: every step
but `W0` is a debt until `undone`. But `JOURNAL_AWK` still takes `result W9 rc=0` and
`result undo-w3 rc=0` as an end, whoever wrote it. With `prepare` and `smoke` done and
not undone, `owed` then says that nothing is owed. A driver built from the window's parts
could well have such a name. By reading: `guest0-started` with a result is no debt either.

**R2. An empty journal owes nothing.** If the journal is missing and `state.json` names a
step, the way is `look`. If the journal is there with no bytes, nothing is owed. A crash of
the workstation before the first lines are on its disk can leave that. It is the same for a
window, and was before rk5.

**R3. `close-line` under another run's name.** It reads no plan and takes any run name with any
`--evidence`. Its line takes the place of the folder's line in the lock, and the name
decides how the journal is read:

- a window's name on a canary's folder: the window's list knows none of the canary's steps,
  so `owed` says "none of the runs owes a finish" and a second window can start beside the
  canary. This is new with rk5;
- a canary's name on a window's folder: Rocky, stopped by that window, is still named, but
  with `canary-window.sh cleanup`, which starts no VM and does not exist there.

The printed command has the right name, so it takes a person who types another one.

**R4 (no condition, older than rk5). A name of two lines passes in jail, serve and net.**
`grep` takes the name if one of its lines is a run name. `nfs7-x`, a line end and a
canary's name gets past the net tool's rule for a canary, up to `vm switch create`. The
drivers cannot send it (they check with bash's own pattern, and `safe_args`), so it takes
root by hand on f3. A `case` on the whole name would end it.

## The attacks

- **The lock, in both directions.** Six forms of a canary's line, also with "owes nothing", a
  gate's or a window's step name or a dry run, are read by the journal while the folder is
  there, and as a canary. Cut and odd journal lines stay a debt. Apart from R1 to R3 I found
  no line that hides a canary or makes it a gate.
- **An old checkout** (`main` at b968371b). Gate, window, fence and power cut runs are all
  refused beside an unfinished canary, in both forms of its line, and leave the file as it
  is. An old rollback does get in, as it must, and drops the canary's name and folder; the
  file then says that something was lost, and everything stays refused. That mark also stays
  after the canary's cleanup, until a person clears it. The text says only that an old
  checkout refuses; it should say this too.
- **Rocky and the net.** Every action that is not in the text's list is refused, also when
  `--run` is given twice and the canary's name comes last. No path to pf, to
  `rocky.conf`, to the switch or to packages was found, except by R4. The jail tool only
  reads pf's counters. `prep-net` makes the card's connection and the canary's own nft table,
  as the plan's step 1 names; the rollback takes back only what this run's journal holds.
- **Old names on paths that the recorder does not take.** I compared the code itself with
  `main`: in jail and client one line differs, the name's pattern; in serve that line, the
  `case` for the added key and the three places that print or write it. So
  `self-test --apply`, `start --refuse-all`, `hold`, `hung`, restart and the dead-man cannot
  behave otherwise for an old name.
- **Crafted names.** 17 names (paths, blanks, `;`, `$(id)`, `*`, a wrong case, four digits, both
  kinds in one) are refused by all five tools before anything is written.
- **`metrics`.** Only for a name that begins with `canary-`, set anew in each call, so nothing from
  the environment gets in. The exception is again a name of two lines.
- **W0's keep check.** It refuses a canary's keep and run directories on f3 and on Rocky by
  their name, and takes nothing of them for a window's. So it fails closed, but for good: see C3.

## Runs

Quick set on 9e9bd4a4 against b968371b: PASS, 176 s. My Python tests: 13, of which the five
`test_r*` are red and the rest green. The author's tests were not run again.
