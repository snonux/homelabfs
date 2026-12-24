# Review of the preparation of the trim window (rc5-window-prep, `2e603792`)

> **What:** an independent look at the run sheet, the power-cut tool and its scripts before the window that
> cuts the real daemon with its trim key. **When:** before the fill is released. **Sections:** verdict,
> findings, 1 to 5 the five questions, 6 the author's note, 7 what was run and what was not.

## Verdict

**PASS with conditions.** The window may run once these are done:

1. **W1:** a daemon that dies or refuses a command before the power is cut must not end in a PASS.
2. **W4 and W6:** `recover.l0-committed` has one chance in 12 rounds, a harmless start can spoil it, and the
   sheet's second window cannot make up for it. Otherwise Rocky may be stopped for a run that cannot pass.
3. **W2:** `daemon` may be PASS only if cuts fell into a start, or the sheet makes that count a rule.
4. **W5:** `bound` passes only if both tests have printed their numbers.
5. **The rehearsal in a FreeBSD VM has passed.** The sheet only recommends it; nothing of this has met FreeBSD.
   That run is Paul's and is not part of this review.

No loss was found that the tool calls a PASS. Nothing was found that touches Rocky or foreign data. The key
stays off after a PASS, and the sheet says so.

## Findings

| | Weight | What | Shown by |
|---|---|---|---|
| W1 | **medium** | The daemon dies by itself between the request for the cut and the cut: `PASS daemon`, `PASS all` | `TestReviewADaemonThatDiesByItself` |
| W4 | **medium** | Rounds 13 to 20 never cut a start at `recover.l0-committed` | `TestReviewSecondWindowHasEveryPoint` |
| W6 | **medium** | A start with nothing to redo at that point is a finding, which bars a PASS for good | `TestReviewNothingToRedoIsNoFinding` |
| W2 | low to medium | `acks.json` does not say whether a cut of `daemon.starts` met a start; the judge counts it all the same | `TestReviewACutThatMetNoStart` |
| W5 | low | A bound test that did not run: `RESULT PASS window`, without a word | `test_review_a_bound_that_was_not_measured_is_no_pass` |
| W3 | low | Half a frame after a `kill -9` of the daemon is a FAIL; for every other job it is a torn tail | `TestReviewHalfAFrameUnderTheRecorder` |
| W7 | low | Three sentences claim more than is so (5 and 6) | reading |

The six tests named here (five in Go, one in Python) **fail at `2e603792`** on purpose: they hold what the review asks for.

**W1.** A real cut ends the writer's stream without a word. An `E` line behind the request is therefore always a
fault: the daemon crashed, or answered a command with an error. The recorder keeps the line, but the judge only
says `round N does not count`. Eleven rounds are left, eight are needed, all is PASS. The volume opens
afterwards, so no other rule catches it. By the sheet the reader would see it as "any other reason", so a
careful reader is not misled, but the tool is. *Asked for:* an error of the daemon job, once it has stood at
its point, is a FAIL. The first start of a new volume may stay what it is.

**W4 and W6.** In 12 rounds `l0-committed` comes in round 5 alone. It would come next in round 13, but a
second window that begins there has no left volume to start. The next chance is round 21. So if round 5 is no
sample, the sheet's remedy (`--first 13 --last 20`) can never give the PASS.
Round 5 can be spoilt harmlessly: if the cut before it fell right behind a checkpoint, there is no frame to
redo, and the start does not write L0. The writer then says `reused, but it did not stop`. The judge excuses
that only at `redo-write` and `payload-written`; here it becomes a FINDING, and `all` stays INCONCLUSIVE with
any number of further rounds. No such start is in the stored evidence, so it is not frequent; how likely it is
was not measured. *Asked for:* say "no frame after the checkpoint" at this point too and count it as no
sample; put the point into the 12 rounds twice (`payload-written` has three); let the second window go to 21.

**W2.** `P daemon daemon.starts` comes before the first kill, and the `D` lines go only into `acks.log`. In
practice a hit is likely: with the real daemon in this container 76 % of the time lay inside a start (223 starts
in 20 s). The guest was not measured. *Asked for:* the recorder keeps the last `D` state in `acks.json`, and
the judge wants at least one or two cuts inside a start. (A new field must not break the old evidence.)
At the least, the sheet should make 0 an INCONCLUSIVE.

**W5.** Go answers `no tests to run` and exits 0 if the binary lacks the test. The driver looks for `k=` or
`N=` in both files together, so the numbers of one hide the other. Both names exist at this commit, and
step 6 of the sheet would show the gap. *Asked for:* look into each file by itself.

**W3.** The daemon's refusal arrives as text, so `miss` does not see that it is half a frame. It errs on the
safe side, and is unlikely on ZFS, but one such start would end the window with a FAIL that is none.

## 1. Can a PASS hide something

- **A loss: none found.** A volume three commands short of the log, with half a frame at its end, is *lost*
  also after `volume-repair-tail` (`TestReviewRepairHidesNoLoss`). The comparison is by content of every file
  read over NFS without a cache, from the last logged command on.
- **Not examined:** a missing result, a missing opener and a round without `cut.json` are holes as before.
  Exceptions are W1, and W5 for `bound`, which `judge` does not see at all.
- **Not cut where the round says:** W2. The held jobs do say where they stood. "Between two unlinks" holds: the
  first trim took 20 segments of 22 in my run, so a second one is not luck.
- **An unlucky round** is no sample, and too few samples are INCONCLUSIVE and never PASS. W6 is the opposite
  mistake: luck that counts as a finding.
- `judge` learns the cases from the evidence. If `--daemon` was forgotten in the window, no line says
  so. Give step 5 the options `--trimmed --daemon`.

## 2. Rocky, lock, foreign data

**As before.** `power-cut-host.sh`, `fence-window.sh`, `fence-owed.sh` and `fence-host.sh` are unchanged, and so
is every line of the product. In `power-cut-window.sh` the change adds options, copies two more reviewed
binaries into the private folder with their sums, uploads them and adds the case `bound`. Lock, finish, refusals,
the order of the stop and `--clean` are not touched. A window without its planned binaries is refused while
Rocky runs. No new line destroys anything. All new files lie below the run's own dataset `hfsdata0/pc-RUN`;
the only other change is the two addresses, which the next boot has lost.

## 3. r4 and r5

**The same.** The judge of `origin/main` (`b128c867`) and the new one gave the same bytes and the same exit
status in 50 comparisons: each of the 7 stored runs with no option, `--trim`, `--undo` and both, all 21 pairs,
and all together. r4 alone is `PASS all`; r5 alone is INCONCLUSIVE only for `full`, which it left out;
r4 and r5 together are `PASS all`, 22 of 22 rounds.

## 4. Socket and addresses

- **A living daemon is not hidden.** One that answers, or that stands still (SIGSTOP), keeps its socket. The
  one gap is a living daemon whose queue is full: FreeBSD, as far as I know, answers ECONNREFUSED there too (not
  tested). I took the socket away from a living real daemon: the second one was refused by the lock on
  `volume.json` (`exclusive volume lifecycle`), and the first served on (`TestReviewRealDaemonLock`). A refused
  start is a FAIL and not silence. The tool only looks into the directory of its own round.
- **The addresses** are used nowhere else in the repository. The script refuses if another interface has one,
  also if `lo0` has it as well, and is not confused by `10.254.254.10` (`AddressReview`). It cannot see a
  neighbour in the network with such an address; the guest would not reach that one for one boot.

## 5. What a PASS allows

**Said rightly where it counts:** section 7 of the sheet and the runbook both keep the key off until the undo of half
a frame on a full dataset is shown. Two sentences should follow them (W7):

- The summary says the window has to pass "before the key is set on any volume that is not made for a test".
  That reads as if such volumes came next. The rule is: disposable lab and canary volumes only, never production.
- "A PASS closes the window that the review asked for" is true only with cuts inside a start (W2).

The check list in the spec still does not name this window or a disk that honours flushes; the runbook does.

## 6. Is a cut by time enough

**Yes for "the real daemon with its key loses nothing when the power goes while it writes, trims and starts";
no for any named step of the daemon.** The sheet says the second. But its reason, "the same service and the same
options as the other jobs", is too short (W7): the choice of the kept workspace, the workspace itself and the
moment of the `REUSE` pointer are the daemon's own code (`internal/daemoncli/trim.go`, `lifecycle.go`). The held
jobs run the twin in `nfsdev`; only the write of the pointer file is shared. For that code the cuts in
`daemon.starts` are all the evidence there is, six at most. That is why W2 matters. The very first
start of a new volume with the key is never cut; section 7 should say so.

I would not ask for a stop point in the product.

## 7. What was run

- Own tests on branch `rc5-window-review-1-tests`: `internal/powercut/review_window_test.go` and
  `tools/lab/test_power_cut_window_review.py`. Two need `HFS_POWERCUT_LOOP=1` and root (real `homelabfs` on
  `lo`).
- `python3 tools/quickset.py` on the tests branch: builds, vet, lint and documentation checks PASS, and so
  do the fixed crash tests. Its result is FAIL, for `internal/powercut` has my red tests; the author's new and
  changed tests there pass when run without mine. The driver's Python tests are not part of it.
- A trifle: `round.go:186` names a test, `TestFirstTrimUnlinksSeveral`, that does not exist.
- **Not run:** the full suite, the author's loop and rehearsal runs, anything on FreeBSD, ZFS or the lab.
