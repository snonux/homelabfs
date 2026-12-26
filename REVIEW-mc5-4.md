# Fourth review of mc5: the cure of the alarm, and the run on a pair of VMs

> **What:** independent review, report only. Part 1 is `b8b70dfe`, the cures of C1 and C2 of review 3; part 2
> is the run on two VMs, at `ad19bf3f`. **When:** before the merge, before the run, and before the key is set.
> **Sections:** part 1, part 2, what ran.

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
