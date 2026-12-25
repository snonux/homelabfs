# Review of tk5-watcher (`c82e5a74`): the driver starts, looks at and ends the daemon with its watcher

> **What:** the driver's steps `watch`, `look`, `unwatch` and the seam to `canary-watch.sh`. **Part 1** reviews `c82e5a74` (F0 to F12);
> **part 2** reviews the cures at `c46a1ee2` (S1 to S7); **part 3** the cure of those at `2234b6c5` (V1, U1 to U3);
> **part 4**, at the end, the cure of those at `aefbb803`. **The verdict of part 4 counts now**, with what part 2 still asks for the rehearsal and F12. **When:** before the
> first `prepare --apply` and the first `watch --apply` on f3, and before the rehearsal. **Sections of each part:** verdict; conditions; findings;
> your places; other cases; what was run.

## Part 1: verdict PASS with conditions

The branch may be merged. **`watch --apply` must not run on f3 yet**: with the real watcher `unwatch` never passes (F0), and `look` says GOOD of a
dead daemon (F2). Both are hidden because the tests play both tools. I ran the driver over the real `nfs7-serve.sh` and the real `canary-watch.sh`.

I found no way in which the new steps touch a host's configuration, a production dataset or a `da` device, and no signal to a foreign process.

## Conditions

| Due | What |
|---|---|
| **Before the first `prepare --apply`** | Nothing from this slice, if `cleanup` follows at once and no daemon starts. What the fourth look asked for (its F3) still holds: zrepl's line with `configcheck` and restart, `dry-dataset`, the dataset tool alone, the values of B4 to B6, `PASS check`. Know that a run uses the copies its plan made: **a run planned before the cures can never be watched**, and needs a new name |
| **Before the first `watch --apply`** | F0, F2, F3, F4, F5, F6, F9, F10; and one test in the repository that runs the driver over both real tools (mine may be taken) |
| **Before the rehearsal** (CN9) | F1, F7, F8, F11. The rehearsal then shows on FreeBSD what is still only played: `watch`, `look`, `unwatch`, `cleanup` in one go with the real daemon, a watcher killed with `kill -9`, an `ssh` cut during `start` |
| With the next change of the text | F12 |

## Findings

Each has a test that asserts what is wanted and is marked `open_finding`; F12 is by reading.

**F0 (high). With the real watcher nothing comes home.** `take_all` fetches `watcher/metrics` as a file. The real watcher makes a **directory**
of that name, with `homelabfs-NODE.prom` in it. The host's text answers `== odd`, and the driver then drops the whole answer: no `minutes.jsonl`, no
`metrics.prom`, no log. `unwatch` ends with STOP each time. `cleanup` ends KEPT and takes nothing either; the files stay on f3. The play writes a plain file `metrics`.
*Cure:* fetch the one `.prom` file by its name. One odd file should also not cost the others.

**F1 (medium). `daemon.log` is always "taken twice".** The real `logs` ends with the lines of `serve.journal`. After a clean `unwatch`, `cleanup` calls `stop`
again, and `stop` writes two lines there even with no daemon. So the second copy differs, `daemon.log.later-TIME` appears, and part 5 makes
every such run INCONCLUSIVE. *Cure:* `cleanup` does not take again what `unwatch` took whole.

**F2 (high). `look` says GOOD while the daemon is dead.** It prints `ALIVE no` and then `RESULT GOOD look: the daemon serves`. `look_judge` reads the daemon's
status and never uses it. The same with `"serving":false`. It lasts until the heartbeat is 120 s old. `status` says the same. *Cure:* GOOD needs
one `ALIVE yes`, `MODE run`, and `"serving":true` with `"domain_closed":false`; no such line is NOT KNOWN; `ALIVE no` is said as what it is.

**F3 (medium). `nfs-status.json` is taken once, whatever it says.** Two ways to spoil a whole canary in its first second:

- The daemon hashes its own program in the background after its ready line, and leaves out `binary_sha256` until then (`ownbinary.go`). `watch` asks
  right after the start. Without the hash the evidence can never pass, and the name is taken for good. On a quiet f3 the hash is probably there; nothing makes sure.
- No answer at all gives an empty line. The file then has one byte, `[ -s ]` is true, and `watch` passes.

*Cure:* ask for up to 30 s until the line has `serving` true and the **plan's** hash; another hash ends the start.

**F4 (medium, safety). After a cut `start` there may be no dead-man, but the driver says there is.** `nfs7-serve.sh` starts the dead-man last, after the ready line. If
`ssh` is lost while it waits, its shell dies at its next line of output: the daemon serves, and nobody guards it. If the driver's `stop` is lost too, it says "the
dead-man ends the volume". Nothing would. Nothing is mounted then, but the daemon holds f3's memory until a person comes. `look` afterwards says `nobody guards`, and `cleanup` works. *Cure:*
`start` ignores `HUP` and `PIPE`, as `kill9` does already; until then the text says that `look` must follow.

**F5 (medium). A closed run is opened again.** `look --apply` and `unwatch --apply` do not ask whether the journal ends with `undone`. They call
the host and write behind it, also behind the last line of `driver.log`. `cleanup` then takes the run for open, which D1 of the second look closed: it could take
back a later run's jail or table, whose names are the same for every run. *Cure:* the check of `cleanup`, in both.

**F6 (medium). One `ps` that gives no answer ends a healthy canary.** `canary-watch.sh status` turns a failed `ps` into `WATCHER not known` and `not seen`. `look --apply` reads that as
END IT and sends `fail`. The watcher itself wants three looks for the same. f3 is a host that swaps, so this will happen in 24 h. *Cure:* `not known` is NOT KNOWN. END IT for
a missing watcher or dead-man needs a second reading some seconds later. For that, `status` must say "not read" and "not there" apart.

**F7 (low). `cleanup` stumbles over the watcher's own questions.** The watcher asks `nfs7-serve.sh status --run RUN` every 10 s. If the list of processes catches one, `cleanup`
stops with "a call of this run still runs". That is by chance, and also when `look` has just said `cleanup AT ONCE`. *Cure:* ask three times, a few seconds apart.

**F8 (low). `ENDED` is believed although the volume serves.** The watcher writes `ended` before its first try. Killed right there, with the dead-man gone, nobody ends
the volume, and `look` says that nothing is to be done. *Cure:* `ENDED` with a daemon that still serves is END IT.

**F9 (medium). `look --apply` takes no lock.** Between the daemon's start and the watcher's it says "the watcher does not run" and ends the canary that
just begins. `watch` runs on for some seconds there, so a person who looks in a second window hits it. *Cure:* while a `watch` or `unwatch` of this run holds the lock, `look` only
reads. With another holder it must still act.

**F10 (medium). `watch` starts a daemon while another run owes its end.** `canary_lock` treats every action but `prepare` as an undo. Also, nothing of B8 to B10 is read again, however long ago
`prepare` was; only the watcher refuses at 75% swap, after the daemon has started. *Cure:* `watch` refuses as `prepare` does, and reads swap and Rocky's state again first.

**F11 (low). A cut start of the watcher is written as failed.** `watcher_up` turns 124, 137 and 255 into 1, so the journal says `result watcher rc=1`; part 4 promises `not known`. The daemon is
stopped all the same.

**F12 (low, text and small things).**

- `watch_hours` 25 gives an end exactly 26 h away, the watcher's limit. If f3's clock is behind by more than the start takes, the watcher refuses.
- A `fail` whose answer was lost is said as "did not end the volume (status 4)". It is not known.
- Two later copies within one second have the same name; the second replaces the first.
- The run's folder also holds `watch/`, `look-*/`, `home/` and others, which part 5 does not know. Say who leaves them out of the evidence.

## Your four places

| Place | Answer |
|---|---|
| `look_judge`, half read | The watcher's text: right. Without its last line, with a line missing or doubled, or with a `FAILED` line it is NOT KNOWN. The daemon's text: only its last line is asked for, its content never (F2) |
| `watch` cut between the two starts | A kill of the driver is safe: the dead-man is there. A lost `ssh` during `start` is not (F4) |
| `take`, a name once | It does what it says: the first bytes stay with their line, and a cut between file and line heals. But it hits `daemon.log` in every run (F1), and it keeps a first answer that is no good (F3) |
| The real start and the real line | **Time: enough.** In the guest gate's r9 on f3 a start took 0 to 1 s on a normal volume, and 24 s on the fullest one; the limit is 150 s, the daemon's own 100 s. **The line:** one line in the real evidence, as the driver expects; `binary_sha256` is newer than that evidence (F3) |

## Your other cases

| Case | Result, with the real tools unless said |
|---|---|
| The watcher dies | `look --apply` sends one `SIGUSR1` through `fail`; without a look the dead-man does. Right |
| The daemon dies | `look` says GOOD for up to 120 s (F2) |
| A stop while Rocky holds a mount | `unwatch` and `cleanup` change nothing, status 3, and both guards go on. `look --apply` does not ask, rightly: `fail` answers the mount with errors and does not take the server away. (`pin-check` played) |
| The PID belongs to a stranger | No signal by `look`, `unwatch` or `cleanup` |
| A second run beside the first | The lock keeps two drivers apart, but not `look --apply` (F9), and a debt does not stop `watch` (F10) |
| A host's configuration, a production dataset, a `da` device | By reading: the new file calls only the two tools and the reading texts. `zrepl.yml` is only named in a message |

## What was run

`tools/lab/test_canary_review_seam.py` on `tk5-review-5-tests`: 21 tests, 6 of them for what is right. All behave as described as root on ext4, and as a user that
is not root, on btrfs, with PIDs from 1,500,000 on, and with bash in place of dash. `HFS_SHOW=1` makes the open findings fail and say why.
The author's modules were not run again. The quick set of the tests' branch (`b4ea152b`, golangci-lint 2.15.0) passes.

**Not shown:** FreeBSD, `daemon(8)`, a real jail, the real program, f3 or Rocky. Times were short in the real tools (dead-man 12 s). F4 rests on a closed pipe as Linux gives it. How often F3 and F6 happen on f3 is not measured.

# Part 2: the cures (`tk5-watcher-seam` at `c46a1ee2`)

## Verdict of part 2: PASS with conditions

*Later: part 2 overlooked V1 (part 3), which was already in `c46a1ee2`. Its "yes" for F3 and its "`watch` held" were too good.*

The branch may be merged, with the new hash below. The seam to the real tools now works: `watch`, `look`, `unwatch` and `cleanup` pass over both. **Two of the eight
conditions for `watch --apply` on f3 are not met whole (F6, F9).** What is left is all in `look`. The watcher, the dead-man, `watch`, `unwatch` and `cleanup` held against every attack below.

| Condition | Met? | Why |
|---|---|---|
| F0 files come home | **yes** | One odd file no longer costs the others |
| F2 dead or not serving is never GOOD | **yes** | But a dead daemon can stay NOT KNOWN for ever (S1) |
| F3 the first status | **yes** | Asked until it serves with the plan's hash |
| F4 a start whose `ssh` is lost | **yes** | On Linux; the rehearsal shows it on FreeBSD |
| F5 a closed run stays closed | **yes** | |
| F6 one missing answer ends nothing | **no** | Cured for the watcher's `ps` in the first reading. Not for the order "unread, then missing" (S6), and not for the daemon's own `ps` (S3, S4) |
| F9 `look` beside `watch` | **no** | Cured while `watch` holds the lock. Not if it gives the lock back between look's last reading and its call (S7) |
| F10 a debt, swap and Rocky | **yes** | A lost read there starts nothing, and `watch` may run again |

F1, F7, F8 and F11 are cured too.

## Conditions of part 2

| Due | What |
|---|---|
| **With the merge** | `test_rk5_review.py` is red on the merged tree until its hash is renewed (below). `main` at `e4ba1310` merges without a conflict |
| **Before the first `prepare --apply`** | Nothing new. As before: a run uses the copies its plan made, so **plan after the merge and after the cures of S2 to S7** |
| **Before the first `watch --apply`** | S2, S3, S4, S6, S7. All can be cured in `canary-watchsteps.sh` alone, so neither tool and no hash changes again |
| **Before the rehearsal** (CN9) | S1, S5. The rehearsal shows what part 1 lists, above all an `ssh` cut during `start` on f3 |
| See F12 below | what is left of F12 |

## Findings of part 2

Each has a test in `tools/lab/test_tk5_review_6.py` that asserts what is wanted and is marked `open_finding`.

**S7 (medium). `look --apply` can end the canary whose `watch` has just passed.** `look` judges first and takes the lock after. It reads "no watcher" twice while `watch`
starts it. `watch` then passes and gives the lock back; `look` finds it free and sends `fail` on the old reading. The window is about one call long. *Cure:* judge once
more after the lock is taken, and act on that.

**S6 (medium). "Unread, then missing" ends a healthy canary after one missing reading.** The second reading of a missing watcher is made only if the *first* reading said missing. After an
unread one the next `missing` is final. Part 4 of the plan promises two. *Cure:* count the missing readings, not all readings.

**S3 (medium). One `ps` without an answer makes a living daemon DEAD.** `nfs7-serve.sh status` prints `ALIVE no` when its own `ps` gives no answer. `look` believes one reading, says "there is
nothing to end" and names `cleanup` as the one command; that would end a healthy run. *Cure:* DEAD needs a second reading, as a missing watcher does.

**S4 (medium). The same `ps` makes `look` say "The volume was ended" when no signal was sent.** `fail` refuses with `no live nfs-serve`, and the driver takes that for a good end. In the test nobody
guards the daemon and it goes on serving. *Cure:* after this refusal read the status once more; only a second `ALIVE no` is the good end.

**S2 (medium). A hung daemon that nobody guards is only NOT KNOWN.** No `NFSSTATUS`, no watcher, no dead-man: `look --apply` does nothing, each time, and says "the dead-man acts by itself". The status above it says `GUARD
nobody`. In `c82e5a74` this was END IT, so the cure of F2 made it worse. *Cure:* `GUARD nobody` (seen twice) with `ALIVE yes` goes before the missing `NFSSTATUS`; and the sentence about the
dead-man is said only if `DEADMAN runs`.

**S5 (low). A clock set back by a few seconds ends the canary in one reading.** The watcher allows 5 s (`JUMP_S`). `look` reads `HEARTBEAT -3 s old` as no heartbeat, with no second reading. The next heartbeat, at most
10 s later, would show it is well. *Cure:* the same 5 s, or a second reading.

**S1 (low). A canary that died is NOT KNOWN for ever.** If the daemon dies and nobody beats, the dead-man puts a refuse-all server in its place. `status` then says `ALIVE yes`, `MODE refuse-all`, and `look`
says "look again" without end. Nothing is unsafe, and `cleanup` ends that server cleanly (tested). But nobody is told to call it. *Cure:* `MODE refuse-all` is ENDED, with `cleanup`.

## Your places

| Place | Answer |
|---|---|
| `look_free` | The rule holds: a dead PID, another run whose name begins alike, this run's line further down, or its `cleanup` do not count, and `look` acts. The gap is the time before it (S7). If a stranger has the old holder's PID, `look` waits without need; it only reads then, which is the safe side |
| `look_settled` | Missing, unread, missing: END IT, and right, since it was missing twice. Missing, unread, good, and missing, unread, unread: nothing ends. Unread first: S6 |
| `trap '' HUP PIPE` | Right. I closed the pipe after each of the first lines, and sent `HUP` to the waiting start: never a daemon without a dead-man. The daemon does not inherit it, the dead-man does. The dead-man still ends by `TERM` and by `stop`. The refuse-all server that it starts later also ignores `HUP`; `TERM` works |
| `still_true` | Right. A lost answer of f3 or of Rocky is STOP with no line `daemon` in the journal |

## Your other cases

| Case | Result, with the real tools |
|---|---|
| `ssh` breaks in each call of `watch` and `unwatch`, before its effect and after it (20 cases) | A lost read is made again. A lost change never passes; after `watch` no daemon stays, `unwatch` goes on when called again. `cleanup` ends all of them, and no `SIGUSR1` is sent |
| Two drivers | Two `look --apply` at once: one or two `SIGUSR1`, only to this daemon, and `cleanup` ends well. `look` beside `watch`: S7 |
| f3 restarts between two readings | DEAD, no signal, no `end-volume` in the journal |
| A wrong "lives" | None found that says GOOD. S1 and S2 hold a dead or hung canary as NOT KNOWN |

## The two tools outside the canary

`canary-watch.sh` has no other user. Its two changed lines are texts of `status`; the watcher's own loop is as before.

`nfs7-serve.sh` is also used by the guest gate and the NFS7 window. **No use is changed for the worse.** `say` can no longer end the tool, and nothing there relied on that: no caller asks `say` for its status. From a launch on,
the actions `start`, `hung`, `stop --restart` and `stop --then-refuse-all` go on after a lost `ssh`. That closes the same gap there. The volume's lock may then stay held until the daemon is ready, up to 100 s in the guest gate; the next action waits for it.

**This review covers the new hash.** Merged with `e4ba1310` the tool has **175** lines beyond its base (173 before), with the SHA-256
`917f5828ddd51b697f0945c05df05070771b505379c43b8219edc0cf297b588f`. The two new ones are the `say` that never fails and the `trap`. Any further change of that file needs its own reading.

## F12: what is left

The lost answer of `fail` is cured. The rest is acceptable for this long:

| Left | Until |
|---|---|
| `watch_hours` 25 gives an end at the watcher's limit of 26 h | A plan with 25. The plan has 24. If it happens, the watcher refuses and the daemon is stopped: safe, but the run is lost |
| Two later copies in one second have one name | The first evaluation that is to count. Also seen: `unwatch` called again after a PASS puts a `daemon.log.later-TIME` beside the first, and still says PASS. Do not call it twice |
| The run's folder holds `watch/`, `look-*/`, `home/` | The first evaluation (the rehearsal's). Somebody must say who leaves them out |

## What was run for part 2

`test_tk5_review_6.py` (branch `tk5-review-6-tests`, `96f7310cd`): 7 open findings, the others hold. As root on ext4 on the branch. Then merged with `e4ba1310`, together with `test_canary_review_seam.py`: as a user that is
not root, on btrfs, with PIDs from 1,500,000 on, and with bash in place of dash; all 64 behave as described. `test_rk5_review.py` on the merged tree: only the hash is red. The quick set of the tests' branch
passes (golangci-lint 2.15.0, no test skipped). The author's modules were not run again.

**Not shown:** FreeBSD, `daemon(8)`, a real jail, the real program, f3 or Rocky. How often a `ps` on f3 gives no answer is not measured.

# Part 3: the cure of S1 to S7 (`tk5-look` at `2234b6c5`)

## Verdict of part 3: PASS with conditions. `watch --apply` may not run on f3 yet

The branch may be merged. **All seven findings are cured as they were written**, and the cure itself opened nothing that is unsafe. But my runs found an older fault in the same file
that hits `watch` and `look` on a slow f3: **V1. One name must change first.** With that done and the three V1 tests green, `watch --apply` may run on f3; it needs no further review if nothing else changes.

| S1 | S2 | S3 | S4 | S5 | S6 | S7 |
|---|---|---|---|---|---|---|
| yes | yes | yes, for one missing answer; a longer one: U1 | yes | yes | yes | yes |

## Conditions of part 3

| Due | What |
|---|---|
| **Before the first `watch --apply`** | V1. The run is planned after that change, since it uses the copies its plan made |
| **Before the rehearsal** (CN9) | U1. Until then: no `cleanup` after `RESULT DEAD` while the lines above it say `WATCHER not known` or `DEADMAN not read`; look again first |
| With the next change of `look` | U2, U3 |

## Findings of part 3

Each has a test in `tools/lab/test_tk5_review_7.py`, marked `open_finding`.

**V1 (high for the run). The pause between two readings is also the time limit of `status`, `heartbeat` and `fail`.** `guestgate.sh` has `LOOK_S`, 40 s, and its `serve` gives these three calls that many seconds.
`canary-watchsteps.sh` is read after it and sets the same name, `LOOK_S=${CANARY_LOOK_S:-5}`. So on the lab each of them has **5 s**, with the `ssh` connection in it, and the text says "time limit of 180 s". It came with the cure of F6 (`b46d74866`).
The watcher gives the same question 30 s. f3 swaps, and there it goes wrong three ways:

- `watch`: a first status over 5 s stops the healthy daemon that just began. The run is lost.
- `look --apply`: a cut read is NOT KNOWN after one reading. While f3 stays slow, **a canary that nobody guards is left, each time**, which is just when it must be ended.
- `fail` itself is cut after 5 s, and its answer is lost.

I met it by chance: with the tests' pause of 1 s, 3 of 40 runs of `watch` were stopped on a loaded machine, twice in a row. *Cure:* another name for the pause, for example `PAUSE_S`, in `canary-watchsteps.sh`. Tried in a throw-away copy:
the three tests and the rest of the module hold, and none of the 36 repeated runs that finished was stopped. The text should also name the limit that was used (40 s).

**U1 (medium). A `ps` without an answer in two readings still makes a healthy canary DEAD.** The same readings say `WATCHER not known` and `DEADMAN not read`: the driver has it in writing that `ps` does not answer, and believes `ALIVE no` all the same. It then
names `cleanup` as the one command. Nothing is ended by `look`; a person who follows it ends a healthy run. *Cure:* `ALIVE no` beside `not known` or `not read` is unread, not soft. The same holds after a `fail` that found no daemon: its one status follows at once,
so one silence of `ps` covers both.

**U2 (low). Two different things, each missing once, add up to END IT.** A heartbeat not readable in one reading and a dead-man not seen in the next: `look` counts verdicts, not reasons. The table says "a second reading says the same". It was so before the cure.
*Cure:* count what is missing; `GUARD nobody` may count for the watcher and for the dead-man.

**U3 (low). One canary without a guard stays NOT KNOWN for ever.** The watcher wrote `ended` and was killed before its first try, the dead-man is gone, and the daemon hangs. `GUARD` says `none needed`. It needs three faults at once, and it was so before.
*Cure:* `ENDED` with a watcher that does not run, no dead-man and no `NFSSTATUS` is END IT, twice.

## Your four places

| Place | Answer |
|---|---|
| (1) The lock for all readings | **It keeps `cleanup` and `unwatch` away, and nothing that is urgent.** Both are refused before their first call and leave no line; type them again. A second `look --apply` does not wait: it acts without the lock, and ended the volume while the first one hung. **15 s is not the upper limit:** slow calls count too, so a hanging f3 can hold it for minutes, up to the 180 s limit of one call. A call that is cut ends `look` at once. After a `kill -9` the lock stays only as long as what `look` left running: its pause, or its one call. The lock file's text stays as it was. The refusal shows the line of the old `watch`, whose process is gone; that is confusing, not wrong |
| (2) After NOT ENDED | **Yes, it stands without a guard until somebody calls again, and that is said:** the line has `nobody guards`, `no signal was sent` and `At once again:` with the command. The same command ended it as soon as `fail` found the daemon. `cleanup` ends it too |
| (3) END IT and DEAD in three readings | **They do not block each other for long.** end, dead, end is END IT; end, dead, dead is DEAD; only a third reading that is unread gives NOT KNOWN, with "no dead-man was read as running: look again now". The next look starts anew. For ever NOT KNOWN: V1 on a slow f3, and U3 |
| (4) 5 s in the future | **Right.** The watcher ends the run itself if the clock goes back by 5 s or more, so `look` is not milder than it. A dead watcher is still seen with such a heartbeat. The price is that a stale one is seen up to 5 s later |

`status` in `canary-window.sh`: right. It has one reading, says so, and changes nothing. But its last line can still be `RESULT DEAD ... cleanup`, with "one reading only" in the line above.

## What was run for part 3

`test_tk5_review_7.py` (branch `tk5-review-7-tests`, `43451298e`) as root on ext4. On btrfs, as a user that is not root, with PIDs from 1,500,000 on and bash in place of dash: this module, `test_tk5_review_6.py`, `test_canary_review_seam.py` and the author's
`test_canary_watchsteps.py`, 110 tests. All behave as described but for one stop by V1. **Until V1 is cured these modules can fail now and then on a loaded machine.** `test_rk5_review.py` passes with the new hash. The quick set of the tests' branch passes (golangci-lint 2.15.0, no test skipped).

**Not shown:** FreeBSD, the real program, f3 or Rocky; how long `status` takes there while it swaps.

# Part 4: the cure of V1 and U1 to U3 (`43451298..aefbb803`)

## Verdict of part 4: PASS. `watch --apply` may run on f3 after the merge

V1, U1, U2 and U3 are cured. No condition is left before the first `watch --apply`. As before, **the run must be planned after the merge**: a run uses the copies its plan made.
The rehearsal still shows what part 1 lists, and F12 stands as in part 2.

| Question | Answer |
|---|---|
| **V1: the limits** | **Yes.** Read from the arguments of `timeout` with no setting of the tests: `status`, `heartbeat` and `fail` have 40 s; `start`, `watch-start` and `watch-status` have 180 s |
| **V1: the static test** | **It fails for the old mistake**, and also for `LOOK_S` set in `canary-steps.sh` or inside a function. It does not see `local LOOK_S=5`, which in bash reaches the called `serve` too. No such line exists today |
| **Can `look` end a healthy canary?** | **I found no way with one fault.** It needs one of the firm rows, or the same thing missing in two readings. `ALIVE no` beside a `ps` that does not answer is no longer believed, also after a `fail` |
| **Can it leave one that nobody guards without saying so?** | **No.** Each NOT KNOWN without a dead-man says `no dead-man was read as running: look again now`. If the daemon's status is cut after 40 s, `look` says that too, but not the `GUARD nobody` that it had already read |

**Two small things, with the next change of the driver; neither blocks:** a *read* that was cut at 40 s still says "time limit of 180 s" (`got` in `canary-window.sh`; the changing calls name both limits now). And the static test could read `local` lines too.

## What was run for part 4

On btrfs, as a user that is not root, with PIDs from 1,500,000 on and bash in place of dash: `test_tk5_review_7.py`, `test_tk5_review_6.py`, `test_canary_review_seam.py` and `test_canary_watchsteps.py` at `aefbb803`, **115 tests, all pass**, with no stop as V1 gave before.
`main` at `abc0c2636` merges without a conflict and changes no file of the driver. On that merged tree: the test of the limits and the static tests, also with the four mistakes above put in. No new test was written. Not shown: FreeBSD, the real program, f3 or Rocky.
