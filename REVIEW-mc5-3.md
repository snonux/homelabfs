# Review of mc5, slice 3: the alarm for a killed daemon, N1 and N3

> **What:** independent review, report only, of `c6e26922` against `origin/main` `15e5d582`. **Read it**
> before the merge, and before `nfs_restart_after_kill` is set anywhere. **Sections:** verdict,
> conditions, the six questions, non-blocking, what ran.

## Verdict: PASS with conditions

No attack got two daemons onto the volume, a start past a look that hangs, or a refuse-all or a stop
that waits for it. With the key off nothing is different but one more series, always 0. **Nothing is
due before the merge.** The alarm itself has two gaps, one in each direction.

| | Condition | Due | Shown by |
|---|---|---|---|
| C1 | After SIGHUP without a recorded stage the alarm goes on, although the state is `serving` | Before the key is set in a VM | `TestReviewSighupWithoutStage`, red |
| C2 | A new supervisor can say 0 although the restart is spent and nobody sent SIGHUP | Before the key is set in a VM | `TestReviewSpentAfterOneBadLook`, `TestReviewSpentAfterUnusableRecords`, red |

### C1. SIGHUP does not end the alarm if no stage is recorded

`answered` calls `arm` only if the daemon's answer is `serving`. Without a stage it never is. So: the
daemon is killed and restarted, the pod ends and the node unstages, the page comes. The operator
does what its text says and sends SIGHUP. The state is `serving`, `killed.json` stays, and the page goes
on until some later stage is served. A stop and a new supervisor do not end it either. The only way out
is then to remove `killed.json`, which the documentation forbids.

That the restart stays spent without a stage is slice 2 and harmless. New is a page that the operator
cannot end. The texts promise otherwise: "ends this alert once the daemon serves".

**Suggested:** let `arm` also run if the daemon that SIGHUP started gives a good answer and no stage is
recorded. `prove` already takes that for a healthy daemon.

### C2. The series can be 0 while the restart is spent

`used` is set from `killed.json` in one place only, `remember`, before everything else. Its comment
says that `recall` refuses if the file cannot be read. That holds only if both looks fail:

- **One bad look.** The look of `remember` fails or takes more than 10 s. That of `recall` comes later,
  after the check of the volume, and works. The log says "the one automatic restart is spent until SIGHUP",
  the daemon is started, and the series is 0.
- **`nfs_csi` cannot be used at the start.** Then `remember` does nothing, and `attach` at the SIGHUP does
  not make up for it. If that daemon ends before it serves, the new `refused` is written without `spent`:
  the used restart is forgotten for every later supervisor too.

In both cases the next kill still gives IO, since the decisions read the file. Only the alarm is missing,
and in the first one nothing else pages.

**Suggested:** set `used` from what `recall` read, and call `remember` at the end of `attach`.

**I tried both suggestions together** in a scratch copy, three small changes: all my tests of the series
are green, and so are the nine tests of slices 2 and 3 that I ran on it (`TestRestartOnce`,
`PlannedArms`, `Record`, `Proves`, `KeyOff`, `TestSuperviseTextfile*`, `TestSupervisorRemembersTheRestart`).

## The six questions

### 1. The series across supervisors

| Attack | Result |
|---|---|
| Down to 0 without SIGHUP | **Yes, C2.** Otherwise no |
| 1 after a SIGHUP | **Yes, C1.** Also if `killed.json` cannot be removed; then the log says so and another SIGHUP helps |
| Supervisor killed 0 to 200 ms after its daemon, 10 moments | The next one says what the file says (7 times `restarted`, 3 times no file). SIGHUP gives 0 each time |
| File missing, torn, empty, doubled, of another format, with an unknown field, a link, readable by all | A supervisor that starts the daemon says exactly what the file says. For everything unreadable it refuses. SIGHUP clears it |
| An older supervisor (`main`) and a file with `spent` | It refuses: "unknown JSON key". The field is only in a `refused`, which stops it anyway. SIGHUP removes the file. `restarted` has no new field and works as before |
| Back to an older supervisor | Its textfile has no such series, so the page ends without SIGHUP. By reading |

### 2. The look that hangs keeps the slot

**No way around it found.** Every start goes through `prepare`, which needs the slot. The three looks (in
`prepare`, in `launch`, after the start) were made to hang one after the other in the whole loop
(`TestReviewProgramDiskHangs`):

- refuse-all answers `NFS3ERR_IO`, and before that the daemon of the third look is gone;
- SIGHUP and SIGUSR1, twice each, start nothing;
- SIGTERM ends the supervisor. A stop needs only the slot of the records.

If the daemon survives SIGKILL, the state is `unanswered` and nothing else is started, as before. One
thing is less than with a free slot: refuse-all then begins without a look at the volume's lock ("the
volume's lock is unknown"). That gives IO beside a foreign daemon at worst, not a second daemon, and
every other look that hangs did the same before.

### 3. A replaced program for up to 10 s

**It can do everything that the daemon does.** `TestReviewReplacedProgramWhileLookHangs`: while the look
hangs, the program opens the volume and answers the guest, here 76 ms after its start (126 to 575 ms with `-race` under load). So it can also
recover, trim or write with its own format, and it compares the configuration only if its version knows
how. After SIGKILL the volume was usable in the test, where the program was the same version.

**It is better than before, not worse:** without the bound the program ran as long as the disk hung. It
needs two things at once: the file is replaced in the moment between two looks, and the disk hangs
directly after `exec` read from it. The price is that a healthy daemon is ended too if the look takes
over 10 s; then the guest gets IO, which is the safe side.

**The one-byte gate** is due neither for the merge, nor for the key in a VM, nor for the steps M1 to M8, as
long as nobody replaces the program during the run: those volumes are disposable. It is due before the
key is set for a volume whose data somebody needs.

### 4. The metrics bridge

**No daemon of any version loses its metrics by it.** In the whole history of `main`
only `supervisor.go` makes a name with `homelabfs_supervisor_`; no daemon ever had one. Unknown families of a newer
daemon still pass, also with names close to it (`TestReviewUnknownFamiliesPass`). A later daemon that got
such a family would lose everything, `homelabfs_up` included. `TestReviewSupervisorPrefixIsFree` fails for
that; please take it over, since the author's test checks only the three present names.

### 5. SIGUSR1 while the supervisor decides

The signal waits and is not lost. The guest ends with IO in all three cases
(`TestReviewFenceWhileDeciding`):

| Decision | `killed.json` |
|---|---|
| Yes, and the daemon is started | "SIGUSR1 ended the automatic restart" |
| No | The reason of the no; SIGUSR1 is not named |
| Yes, but the start fails | The reason of the failure; SIGUSR1 is not named |

### 6. The key off

`TestReviewKeyOffTranscript` ran on `main` and on this branch: a kill, SIGHUP, SIGUSR1 to a serving daemon and
to refuse-all, a second kill, unstage, stop, with an old `killed.json` in the directory. States, reasons and
files are the same, and the old file is untouched. The log is the same but for one older warning about
the claim, which comes or does not come from run to run on both. **The only difference:**
`homelabfs_supervisor_restart_spent 0` in the textfile. The bridge's new rule holds without the key too.

## Non-blocking

- **N1. A data race, older than this slice.** If the look in `prepare` hangs, its goroutine is given up, but
  it reads `s.deadline` when the disk answers, while `notAfterAll` writes it. I see no harm: the slot is
  still taken, and the result is dropped. `TestReviewProgramDiskHangs/look_1` is red with `-race` only.
  *Cure:* read the deadline before `within`. With that, 10 of 10 runs are green.
- **N2. "`killed.json` names SIGUSR1, whatever the daemon was doing"** in the design is not true for the
  last two rows of question 5. Refuse-all also takes the signal without a log line. One word in the
  design is enough.
- **N3. A new supervisor can begin up to 10 s later** if the disk of `nfs_csi` hangs just then: `remember`
  waits before refuse-all, the first state and the first signal. Only with the key. By reading.

## What ran

- **Own attacks** on `mc5-review-3-tests`: `review_mc5_3_test.go`, `review_mc5_3_hang_test.go` and
  `review_mc5_3_off_test.go` in `internal/daemoncli`, `review_mc5_3_test.go` in `internal/metrics`. Three
  tests are **red on purpose** (C1, C2), and `look_1` with `-race` (N1): do not merge that branch before the fixes.
- **200 times under load** (four at once), no failure: `FenceWhileDeciding`, `ForeignKilledFiles`,
  `ReplacedProgramWhileLookHangs`, looks 2 and 3 of `ProgramDiskHangs`, all with `-race`; look 1 without it.
  `SpentAtAnyMoment` and `KeyOffTranscript` start processes and ran 4 times with `-race`.
- **`tools/quickset.py origin/main`** on the tests branch, so with the slice in it: every step passes but
  "changed tests", where exactly the three red ones fail. 350 s beside other tests. Lint: 0 issues.
- **Once without `-race`:** the packages that use `daemoncli` or `metrics`: PASS. All `TestWho...`: PASS.
  `internal/daemoncli` whole, on `c6e26922`: PASS in 1192 s.
- `promtool` (module v0.313.0) on the rule file and its tests: PASS.
- **Not run:** the full suite, FreeBSD (built and vetted only), btrfs, a user that is not root, a real kernel
  mount, a disk that really hangs under a program (the look was made to hang), a really different program
  version. The run on a host is still open. No host was contacted.
