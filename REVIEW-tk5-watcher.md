# Review of tk5-watcher (`c82e5a74`): the driver starts, looks at and ends the daemon with its watcher

> **What:** the driver's steps `watch`, `look`, `unwatch` and the seam to `canary-watch.sh` (vk5, `883965ab`). **When:** before the
> first `prepare --apply` and the first `watch --apply` on f3, and before the rehearsal. **Sections:** verdict; conditions; findings;
> your four places; your other cases; what was run.

## Verdict: PASS with conditions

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
