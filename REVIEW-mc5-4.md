# Fourth review of mc5: the cure of the alarm, and the run on a pair of VMs

> **What:** independent review, report only. Part 1 is `b8b70dfe`, the cures of C1 and C2 of review 3; part 2
> is the run on two VMs, at `ad19bf3f`. **When:** before the merge, before the run, and before the key is set.
> **Sections:** part 1, part 2, what ran, the cures of D1 to D7 (at `3c080296`, which is the last word on them).

## Part 1: PASS

**C1 and C2 are met, and I found nothing new that is unsafe.** No condition is left for the merge or for the key in a VM.

| Attack | Result |
|---|---|
| C1: SIGHUP after an unstage (`TestReviewSighupWithoutStage`, red before) | The alarm ends at the first answer |
| Does that allow too much? (`TestReviewUnstageArmsOneOnly`) | One restart, no more: the next stage's first kill is followed by a restart, its second by IO, also under a new supervisor |
| A stage that is recorded and not served, because its claim was lost (`TestReviewLostClaimDoesNotArm`) | Nothing is allowed, the alarm stays 1, and the next kill gives IO |
| Records that are damaged, then readable again (`TestReviewUnreadableRecordsThenGone`) | Nothing is allowed until they can be read and hold no stage |
| C2: one bad look, and `nfs_csi` unusable at the start (red before) | The series is 1, and the later `refused` keeps `spent` |
| Supervisor killed 0 to 200 ms after its daemon | The series says what the file says, 10 of 10 |
| N1, the data race | Gone: look 1 is green with `-race` |
| The key off, compared with what I saw in review 3 | The same |

Two small things, both without a condition and by reading:

- **"A good answer" without a stage can come from a daemon that is blocked for good.** The answer is `refusing` in both
  cases, so SIGHUP ends the alarm then too. It is not unsafe: such a daemon tells `no_restart`, so no restart follows its kill.
- **`settled` reads the records in the supervisor's loop.** If their disk hangs, signals wait up to 10 s, once. The
  look before it, for SIGTERM, always did the same.

## Part 2: PASS with conditions

The scripts are careful where it counts: nothing outside the run's own jail got a signal or was removed in any attack, and
evidence that is cut or has two files exchanged never passed. **No condition for the merge** (tools and documents
only) **and none for the key. Seven before the run on the VMs**, because evidence that lacks something cannot get it afterwards.

The tests are `tools/lab/test_review_mc5_4.py` on `mc5-review-4-tests`. Those named `test_red_...` are red at `ad19bf3f`.

### Conditions, all due before the run on the VMs

| | Finding | What cures it |
|---|---|---|
| D1 | **Evidence of another run passes.** No file of a turn names its run: all of M4 and M5 from an older run gave PASS. So did one round of M4 copied over the other 20, with the same PIDs and times | Each file has the run's name, and the judge compares it with `plan.txt`. Times rise from turn to turn, and each `kill` of M4 has the PID that the `hup` before it reported |
| D2 | **A good M2, M3, M6 or M7 can be red.** M1 lets Rocky take 60 s to connect again. The others tell the writer to stop about 11 s after the gap (M6 and M7: 5 s). If Rocky is still waiting then, the call that waited is its last one, and the judge says "it did not write before and after the gap". Shown with the real writer: a gap of 45 s, connected 30 s after it | `finish` first waits, up to the limit of M1, until some calls have begun after the gap and returned |
| D3 | **The load is not in the evidence.** Neither VM nor the laptop writes it down. A red `umount` over 15 s, or a daemon that did not serve within 120 s, then looks like a fault of the product: this is what spoiled fl5's times | Load of the laptop and of both VMs, and the CPU time stolen from them, at the start and end of each step; the judge prints it beside the numbers |
| D4 | **If Rocky does not answer the question for its clock, the clocks "agree".** `ahead` gives 0.0 for Rocky then, so only FreeBSD is compared, with the laptop. The run ends with PASS. FreeBSD's silence is seen, and one silent look of three is enough for Rocky | No answer is no number, for both |
| D5 | **M6 does not see volume `b` stand still in its second round.** The writer `plain` only fills Rocky's cache; just its `close` needs the server, and how long that took is written down only if it failed. A `close` of 70 s leaves the same evidence as one of 0.1 s | `sync` on `b` in both rounds, or the time of `close` in the evidence and in the rule |
| D6 | **M8 hides errors and a log with holes.** It has no `finish`, and `verify` counts only the calls that succeeded. Five calls with EIO before the kill, or 14 of 20 lines missing from Rocky's log, still give PASS. A lost byte whose line is missing too would not be seen | `verify` also says the errors with their times, and whether the numbers in the log have no gap; the rule of M8 asks for both |
| D7 | **The way back does not work in four cases**, see below | The sheet and the scripts |

**D7, what is left after a STOP:**

- `begin` stopped: jail, `devfs` and perhaps a claim store are there. `F do $N end end -` is REFUSED ("begin did not end well"),
  and the dataset is busy, so `zfs destroy` cannot work either.
- `end` stopped: the sheet's command has the same label, so it is REFUSED ("ran already"). With another label it stops at the first
  claim store that has ended already, and the jail stays for ever. No label can be used twice, which the sheet does not say.
- `finish` was sent, and Rocky's calls hang: the sheet says to answer them and to begin again. The second `finish`
  stops with "File exists".
- After `rescue`, rows 4 and 5 cannot work (by reading): it serves no host API, so there is no `unstage`, and no daemon that could be
  sent `down`. The sheet should lead from there to the `end`, after `rescue` itself is ended.

Also left, and not in the sheet: if nobody listens after a gap of M1, `tcpdump` stays in the FreeBSD VM until it sees one more packet.

### Can the reader tell a fault of the product from one of the script?

Mostly from the last line of the file, not from the table of verdicts. After a STOP, the step that stopped and every step that **never ran** have the same
words there: FAIL, "its turns are not those of the plan, each with exit 0". Better: "not run", and for the one that stopped its RESULT STOP line.

| Red | Whose |
|---|---|
| "nothing serves or refuses after 260 s", "the daemon does not serve", "killed.json stays" | The product, or a loaded host (D3) |
| wrong or missing records, a writer's error, not one start, no EIO, a third daemon | The product |
| "too late: it had served", "a command failed with", clocks, "a fact is BAD", "ran already" | The script or the pair |
| "it did not write before and after the gap" | Usually the script (D2) |
| "the umount took", M6 "no gap that ended with a daemon that serves" | Cannot be told apart without D3. In M6 a start has only some 50 s, because 60 s and the hold come off the 120 s |
| "the alarm says" | Perhaps the script: the file is read once, 1 s after `killed.json` changed. A wait for the value would be safer (by reading) |

### Small, without a condition

- The sheet says that `begin` stops if the jail does not see `failmode=wait`. It only writes the answer down. No false PASS
  follows, since each restart is then refused, but the first red comes only after the 26 minutes of M1.
- `--steps m7` alone ends with `RESULT PASS`, though its only verdict is INCONCLUSIVE.
- `killed.json` with `{}`, `null` or without a verdict counts as gone. Only forged evidence can have that: `hup` waits until there is no file.
- The driver knows a lab host as a word of its own: `-J f3` is refused, `-Jf3` and `-W[f3]:22` are not. An ssh configuration can hide one too.
  Both scripts refuse on such a machine before they do anything, but a jump host is contacted. Look at the configuration before the run.
- M8 does not know who rebooted Rocky. If somebody had switched it off, the step would pass as well; only the JOURNAL lines tell.

### Attacks that found nothing

| Attack | Result |
|---|---|
| Every file of M2, M5 and M8 cut at every line | FAIL each time |
| Every file of M2 with the text of every other one | FAIL each time |
| Signals and removals outside the run, by reading and with the author's played commands | Each signal follows a look at jail, parent, user and command line; the end asks whose jail it is |
| `f0` to `f3`, `r0` to `r2`, `hfs-test*`, `rocky.lan`; a VM host; a k3s node; the prefixes exchanged | Refused by the scripts before anything is made (by reading) |

## What ran

| | Result |
|---|---|
| Quick set, on this branch and on `mc5-review-4-tests` | PASS. **It runs no test of `tools/lab`**: a red one there does not show in it |
| `test_restart_pair.py`, once | 40 of 40 |
| `test_review_mc5_4.py`, also as `nobody` | 4 green, 16 red, as meant |
| Part 1: my tests of reviews 2b, 3 and 4 with `-race`; the two new ones with real daemons 10 times more | PASS. They start no goroutine of their own, so not 200 times |
| Packages that use a changed one, without `-race`; `daemoncli` whole (1160 s) | PASS |
| All `TestWho...` | PASS |
| shellcheck 0.11.0 on `restart-pair.sh` | Clean |
| golangci-lint 2.15.0, both limits 0, `daemoncli` and `metrics` | **One issue, not of this branch**: errcheck at `supervise_refuse.go:134` (`<-r.done`), a line of 23 December. The commit of review 3 has it too, whose report said 0; the quick set's lint does not show it |
| btrfs, a machine without dash | Not run for the new tool tests |

**Not shown:** nothing here ran on FreeBSD, on ZFS or with Rocky's kernel; the scripts met played commands only. How long Rocky 5.14 really takes to connect
again (D2) is what M1 will say. No lab host was contacted. The files of fl5's pair were left out.

## The cures of D1 to D7, at `3c080296`: PASS

**All seven are met, and nothing makes the evidence of the run that has begun worthless.** Two small holes are left in D2;
the evidence has the numbers for both, so they can be read afterwards. They are due before the verdict on this run is accepted.

All 16 tests that were red are turned round and green, none is left. Their attacks are the same; one assertion that pinned the judge's old rule went.
My new attacks are in `tools/lab/test_review_mc5_5.py` on `mc5-review-4-tests`.

| | Met | Shown |
|---|---|---|
| D1 | Yes | Older runs, copies, and two rounds of M4 that change places: FAIL. After `evidence_scrub.py`, with a UUID and a home path that it did clean, every verdict and number is the same. It left 372 run names and times alone |
| D2 | Yes, but for the two holes | A writer whose call never returns: `finish` stops after 300 s, also when asked again. Back 59 s after the gap is PASS, 61 s is FAIL |
| D3 | Yes | Load at both ends of each step, also after a STOP; "unknown" breaks no rule |
| D4 | Yes | No answer is no number, and stops the run |
| D5 | Yes | `sync2` on `b` in the second round, and the time of `close` |
| D6 | Yes | Errors before the kill, others than EIO, and holes in the log are a FAIL |
| D7 | Yes, by reading and with played commands | `end` clears a `begin` that stopped and may be repeated; `finish` too; `rescue` has a way of its own; `tcpdump` ends with its turn. The real proof is the way back on the VM |

### Two holes in the 60 s of D2 (`test_red_...` in the new file)

- **E1: a second call that begins just before the supervisor says "serving".** It says so up to a second late. The call that waited comes back in that
  second, the next begins in it and hangs for 200 s: PASS, because `waited` takes `min(late)`. `max` would see it.
  **For this run:** no `slowest` of M2, M3, M6 or M7 may be over the gap plus 60 s.
- **E2: `flood` in the second round of M6.** Only its `close` waits for the server, and its 60 s count from when it began, some 10 s after the gap.
  So Rocky may be away for about 70 s. The end of the `close` should be compared with the end of the gap.
  **For this run:** `last` + `close` of `m6-flood` must be at most 60 s after `settled` of the second `release`.

One sentence of the sheet is not what the judge does: the 60 s for the call that waited are not asked in M1 (`math.inf`). There the first segment
has the limit, and an answer that comes later is only in the SLOW lines. Read them, or change the sheet.

### Small

- `docs/Index.md` has 24568 bytes on `mc5-pair`, limit 24576. The line of this report does not fit there without a shorter one elsewhere, so this branch keeps its old base.
- E1, E2 and M1's sentence change the judge only. Cured later, it can judge the same evidence again; the scripts on the VMs stay as they are.

### What ran for this part

Quick set on both branches, the packages that use a changed one, `daemoncli` whole (1129 s), all `TestWho...`: PASS at `3c080296` plus my
Python tests. `test_review_mc5_4.py` 20 of 20 and `test_review_mc5_5.py` 5 of 7, as meant, also as `nobody`. shellcheck: clean. golangci-lint: only
the old errcheck at `supervise_refuse.go:134`. No new test has a goroutine.

**Not shown:** still nothing on FreeBSD or Rocky by me; the emulated runs in the sheet are the author's. Not run on btrfs or without dash. No host was contacted.

## The gap of M1 in milliseconds, `051b3bb2`: PASS, and r2 counts with it

`gone` is written before the count begins and `listens` after it ends, so what the judge computes cannot be less than was asked for. The real `gap()`
with the real clock, in dash and bash, 40 times 5 s begun at different parts of a second: 5.081 to 5.093 s. E1 and E2 are cured too: all 27 of my tests are green.
**Not tried by me:** FreeBSD's `date +%s%3N`. If it gave no plain number, M1 would stop at its first gap; it could not pass falsely.

No other wait has that fault (by reading):

| Wait | Counted | What the judge asks |
|---|---|---|
| M6, 60 s | By the driver, with fractions, and only after `hold` has ended, which itself sleeps 3 s after the kill | At least 60 s from the kill: some 3 s to spare |
| M7 and M8, 150 s | By the supervisor; the script only waits for its word | At most 190 s, and no least time |
| `until_true` and the 60 s for a new daemon | Whole seconds, so up to 1 s less than the number | Nothing. Each is a limit that stops the run, and is well above the judge's: 90 for 60, 260 for 190 |
| Pauses of 5 s | By the driver, with fractions | More than 2 s before and after a gap |

r1 stays a FAIL for M1. Its other steps do not use `gap()`.
