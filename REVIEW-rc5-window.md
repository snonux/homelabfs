# Review of the preparation of the trim window (rc5-window-prep, `2e603792`)

> **What:** an independent look at the run sheet, the power-cut tool and its scripts before the window that
> cuts the real daemon with its trim key. **When:** before the fill is released. **Sections:** verdict,
> findings, 1 to 5 the five questions, 6 the author's note, 7 what was run and what was not,
> 8 the rehearsal on FreeBSD, with the time of `bound`, **9 the second look at `21c7c9f7`**, whose verdict
> replaces the one below.

## Verdict of the first look

**PASS with conditions.** The window may run once these are done:

1. **W1:** a daemon that dies or refuses a command before the power is cut must not end in a PASS.
2. **W4 and W6:** `recover.l0-committed` has one chance in 12 rounds, a harmless start can spoil it, and the
   sheet's second window cannot make up for it. Otherwise Rocky may be stopped for a run that cannot pass.
3. **W2:** `daemon` may be PASS only if cuts fell into a start, or the sheet makes that count a rule.
4. **W8:** `--bound` leaves the window. On f3 it probably does not end within the driver's 15 minutes, and it
   needs no cut ([section 8](#8-the-rehearsal-on-freebsd)). If it stays, W5 has to be done and its time planned.
5. **The rehearsal in a FreeBSD VM: passed**, by Paul's report of 2026-12-24. The changes for 1 to 3 touch the tool,
   so its cuts run there once more, best with `--last 5`, which reaches `recover.l0-committed`.

No loss was found that the tool calls a PASS. Nothing was found that touches Rocky or foreign data. The key
stays off after a PASS, and the sheet says so.

## Findings

| | Weight | What | Shown by |
|---|---|---|---|
| W1 | **medium** | The daemon dies by itself between the request for the cut and the cut: `PASS daemon`, `PASS all` | `TestReviewADaemonThatDiesByItself` |
| W4 | **medium** | Rounds 13 to 20 never cut a start at `recover.l0-committed` | `TestReviewSecondWindowHasEveryPoint` |
| W6 | **medium** | A start with nothing to redo at that point is a finding, which bars a PASS for good | `TestReviewNothingToRedoIsNoFinding` |
| W8 | **medium** | `bound` on f3: about 20 min by my estimate; the driver ends a step after 15 | section 8 |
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
- Section 8: `TestRestartBoundedByHistory` with `-short` and `bench index` here under `strace`, for their syncs.
- `python3 tools/quickset.py` on the tests branch: builds, vet, lint and documentation checks PASS, and so
  do the fixed crash tests. Its result is FAIL, for `internal/powercut` has my red tests; the author's new and
  changed tests there pass when run without mine. The driver's Python tests are not part of it.
- A trifle: `round.go:186` names a test, `TestFirstTrimUnlinksSeveral`, that does not exist.
- **Not run:** the full suite, the author's loop and rehearsal runs, and by me nothing on FreeBSD, ZFS or the lab.

## 8. The rehearsal on FreeBSD

Reported by Paul, its files not seen by me: `power-cut-vm.sh --trimmed --daemon --last 3 cuts bound`, FreeBSD
15.1-RELEASE-p8, ZFS, qemu, binaries of `2e603792`. Exit 0, 3 of 3 rounds count, no FINDING, 0 of 21 starts
refused, every case INCONCLUSIVE only for too few samples. The daemon was cut 3 times and each point of `first-trim`
once. So the reserved ports, the addresses on `lo0`, `homelabfs` and both tests work on FreeBSD. One block accepted by the
redo merge rule is no failure by itself (S6b plan, section 6). Whether the one cut of `daemon.starts` met a start
is in the `D` lines of its `acks.log` and not in the verdict (W2). It says nothing of f3's disk.

**Are the 8 minutes in the sheet's time?** Those of the VM are: the sheet has 3 to 10 min for `bound`, and its parts
add up to 18 to 32 min. **Those of f3 probably are not (W8).** The test leaves out only the
journal's syncs. Counted here with `strace`: 16,735 syncs for 4,500 writes, 3.7 for each. `bench index` makes
5.8 for each command, and in r4 it took 115 to 119 s for 4,000 commands on f3, so about 5 ms for a sync. 68,000 writes
are then about 21 min, against 460 s in the VM (1.8 ms for a sync by the same count). It is an estimate: the
syncs were counted on Linux, and some may overlap. The driver ends a step after 15 min
(`STEP_MAX`), so the likely result is 15 more minutes without Rocky and `bound` left out, INCONCLUSIVE.

**Does `bound` need the window? No.** It cuts no power: it kills a process, and its journal does not even sync.
What it asserts are counters, which do not depend on the disk or on f3. The plan wants it repeated "on ZFS", the check
list on FreeBSD/ZFS, and the VM is both. **I would take the VM's run as measurements 1 and 2**, if its two
logs with the sums of the binaries are committed and the numbers go into `Performance.md`, named as a VM's.
The times of f3 are then not known; no gate asks for them. "Beside Rocky" holds for a VM on a
workstation only. In `hfs-test0` on f3 it does not: Power-cut.md, section 2, allows no guest there while Rocky runs.

Without `bound` the guest is needed for about 16 to 22 min; plan 25, and 40 without Rocky. The sheet's option,
step 6, sections 4 and 5 and its PASS (which now begins with `PASS case bound`) have to follow. The last case is
then `left`, so the PASS should ask for `RESULT PASS window` in its place.

**Does 24 to 165 ms agree with "bounded"? Yes, with what plan 6 means by it.** Bounded there is the *work* that
follows the journal: frames read and redone, L0 entries, synced files. They stayed: 16 frames redone at
4,000 writes and 13 at 64,000; the test also asserts the others and passed. "Wall time is reported, not asserted."
It grew 6.9 and 6.8 times for 16 times the writes; `Performance.md` has 10 times on Linux and gives the
reason: a start counts through the catalog, whose receipts a trim does not drop. **So nobody may write "the start
takes bounded time".** From these two points a start gains about 2.4 ms (pass 1) and 5.8 ms (pass 2) for each
1,000 writes; if that goes on in a line, which nobody measured, a million writes make 2 to 6 s. That is no
fault and no gate, but it belongs beside the numbers.

**The line "the window began, and no end".** The order is the same in the lab driver, and it is right. Both judge after
each case, so that a loss stops the run at once, and note `window passed` only when all cases are through. The
`verdict.txt` of r4 and r5 have the same line, and it is gone when their finished folders are judged. Nothing is
hidden by it, and Power-cut-verdict.md explains it. What counts is `judge` after `finish`, step 5 of the sheet;
a VM's folder wants the same. Worth having, but no condition: both drivers judge once more after the last line of
`state`, for "or its driver was killed" is a false alarm at the end of a good run.

## 9. Second look: `21c7c9f7`

**PASS with conditions.** All of W1 to W8 are met as far as I asked. Two small things are left before the window,
and neither changes what runs in the guest, so the VM cuts need not be repeated for them:

1. **N1:** a daemon that dies *before* its point must not be passed over either (judge, or a rule in the sheet).
2. **N3:** the sheet's steps name the VM run and say what to do if the window stops half way.

| | Met | How it was checked |
|---|---|---|
| W1 | **yes**, as asked; N1 is the rest of it | `TestReviewADaemonThatDiesByItself` is green |
| W2 | **yes** | `acks.json` has the last state, 2 cuts in a start are needed, no word is a hole |
| W3 | **yes** | half a frame is `T`, and no sample |
| W4 | **yes** | the point comes in rounds 5 and 10, 17 and 22; rounds 14 to 20 have each point once |
| W5 | **yes** | the Python test is green, and `bound` has left the window |
| W6 | **yes** | excused only if the tool counted no redone frame |
| W7 | **yes** | the three sentences are right now |
| W8 | **yes** | `bound` is out; the VM's logs and sums are committed; `Performance.md` says "the work, not the time" |

| New | Weight | What | Shown by |
|---|---|---|---|
| N1 | **low to medium** | The daemon dies or refuses a command before its point, for example in the volume's first trim: `round 5 was never cut`, and `all` can be PASS | `TestReviewADaemonThatDiesInItsFirstTrim` (red) |
| N3 | **low to medium** | An operator who follows section 3 of the sheet meets neither the VM run nor a way out | reading |
| N2 | low | A writer whose standard output is closed is ended by SIGPIPE; its daemon lives on | `TestReviewWriterEndsItsDaemon` (red, needs `HFS_POWERCUT_LOOP=1`) |

**(1) Death and refusal.** *Behind the point* every one that the writer sees is a FAIL: an error of a command (E)
and a start after a kill that is refused (N), whether the round was cut or not. The writer cannot report a daemon that dies
in the last moment before the cut, or one that hangs for less than the client's 60 s; the volume is
compared all the same.
*Before the point* it is not (N1). The job reaches its point only when the first trim is done, so a crash in that
trim falls here, and the machine runs for certain, as no cut was asked for. In the window the driver stops
(`the round never came to its cut`), so that run has no `RESULT PASS window`. But the sheet then reads as INCONCLUSIVE, with a
second window "judged together", and the judge says `PASS all` over the two (16 rounds, the death only in a line). My first report asked only for the time
behind the point; that was too little. *Asked for:* `E daemon command N` is a FAIL at any time (the judge alone
can do that), or the sheet lists it under FAIL. A first start that fails may be a hole instead, for it can be the set-up.

*Can a sound run be failed?* I found no way. When the writer ends its own daemon it does say `E daemon behind its
point`, but by then the recorder has ended or the connection is gone. Reserved ports do not run out: 688 starts in 60 s
here, no refusal. What stays: one call over 60 s or one start over 2 min on f3 is a FAIL by the clock. A FAIL whose
text says so has to be read as that first.

**(2) No sample, no excuse for a loss.** The judge looks at the volume before it asks whether the round is a
sample. `TestReviewNoSampleHidesNoLoss` takes the three reasons (half a frame after a kill, nothing to redo, no data to
redo), each with six results (short, lost, wrong, refused, torn and short, zeros): 18 times FAIL. One limit, older than this
change: "nothing to redo" is the start's own word. If it overlooked frames, the start that verifies the volume would
have to show it; nobody compares the count with the journal.

**(3) The zeros on ext4: out of reach.** `excuseZeros` is in a `_test.go` file, so no binary has it. In the product
code `Zeros` only adds a text to a FAIL, and the text that ext4 gave is `N` for the daemon's job as well
(`TestReviewZerosUnderTheRecorderFail`). The rehearsal's excuse covers *any* refusal under the recorder if the
later start met zeros; that is wide, but it judges nothing of the lab.

**(4) The writer that waits.** Right for what it was made for: the volume is free when `Write` returns, and 10 s
bound it. It does not help if the recorder's side of the pipe is gone: the next line that a job writes ends the
program (SIGPIPE) before it kills anything, and the daemon keeps its volume and the address. In a window that
needs a round without a cut or a lost connection. The driver stops then, the last `left` volume is another one, and the
guest is stopped in `finish`; so nothing is lost and nothing passes. `signal.Ignore(syscall.SIGPIPE)` in `write` would
do. No condition.

**(5) The sheet.** The times add up: 16 to 22 min, plan 25, 40 without Rocky with r5's slow start of 11.5 min.
`--first 13 --last 24` has every point as often as the first window. The first start of a new volume with the
key is named as never cut, and the daemon's own code as shown by six cuts at most. That a start's length over a long journal
on f3 is unknown is said rightly. But this window does give some of it: `acks.log` has the
milliseconds of every `D daemon starts` and `D daemon ready`. Step 6 should ask for them, as they also say how many cuts can
fall into a start. In 20 such cuts so far (three rehearsals on ext4, r92) 14 did, so fewer than 2 of 6 is unlikely if f3 is
alike.

**(6) Half way (N3).** The driver is safe there: `owed`, `finish`, and no second `window` for the same run. The sheet is
not enough by itself:

- "Before the window the cuts are repeated in the VM" is the last paragraph of section 8. It belongs into step 1.
- No step says what to do if the window stops or the workstation dies: `$W owed`, then
  `$W finish --run "$RUN" --apply`, and Power-cut.md, section 6. Without that Rocky may stay down.
- `RUN`, `W` and `OPTS` are gone in a new terminal, and `facts` are good for one hour. One line each.
- After a STOP the run is over: the next one has a new name and `--first 13`. The sheet says that for
  INCONCLUSIVE only.

**The VM cuts of this commit** (r92, reported to this session, files not seen): 5 of 5 rounds count, no FAIL, no
FINDING, 0 of 35 starts refused, INCONCLUSIVE only for the number of samples. `recover.l0-committed` was hit in round 5. One of
two cuts of `daemon.starts` met a start. The rebuild of round 2 (`commit`) is a block at a version since the
checkpoint; the judge does not call it a finding. This meets condition 5 above. Please commit the folder, as with r91.

**What was run.** Old and new judge over the 7 stored runs (no option, `--trim`, `--undo`) and r4 with r5: the same
bytes, the same status. All tests of the first look at this commit, green, but for the two of them that need the loop
switch, which I did not repeat. The new tests are in `internal/powercut/review_window2_test.go`.
`python3 tools/quickset.py 21c7c9f7` on the tests branch: builds, vet, lint and the fixed crash tests PASS; its
result is FAIL only for the red test of N1. The one of N2 is skipped there without the loop switch.
**Not run:** the full suite, the author's loop, FreeBSD, the lab.
