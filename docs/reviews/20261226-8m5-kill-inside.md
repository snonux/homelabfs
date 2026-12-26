# Review: 8m5, K2, kills that land inside a call

Reviewed: `mc5-kill-inside` at ff6c6e8e, from f311f604: driver, judge, scripts, documents; no Go. Tests: `mc5-kill-inside-review-tests`,
`tools/lab/test_review_8m5.py` (14: 7 attacks that failed, 7 that show the findings C1 to C4 as `expectedFailure`).

## May it run on the real pair: yes

A PASS of `mkdir`, `rm`, `mv` or `O_EXCL` can be relied on. **For `fsync` it cannot yet (C1). So keep the captures**: after the run do not remove
`/var/tmp/hfs-RUN` in the FreeBSD VM until C1 is cured and has read them again. They have all that C1 needs, so the run is not lost. Expect FAIL for `O_EXCL`.

## Merge: PASS with conditions

| | Condition | Due |
|---|---|---|
| C1 | `fsync` counts only if the server had begun the call | before its verdict counts, so before K2 is called done |
| C2 | A start that comes near 120 s: a rule, a verdict for the kills before it, and a way back | before the merge; for the run, the by-hand rule below |
| C3 | Three counts in the reader of the capture (below) | before the evidence is judged |
| C4 | "Exists" for the first file of an `fsync` writer is a finding of `O_EXCL`, not the end of all K2 | before the merge |

## Findings

**C1. A call can count as inside although the server never had it.** The rule asks that the *VM* had it. The daemon reads the calls of one connection
one after the other (`serveConn` in `internal/nfsfront/server.go`), and Rocky has one connection. So with 12 writers **at most one call
is being worked on at a kill**; the others wait in the socket, unread. For four kinds this does no harm: PASS needs one that had been
carried out, which only the server can have done. `fsync` has no such rule: 40 kills during a `mkdir`, with two WRITEs behind it, give PASS (test). The 16
calls of `r54` may all have been unread. Cure: count for `fsync` only the oldest call, of any procedure, that is unanswered on the connection that the kill ended; the reader sees them
all, but `*.calls` does not have it. The same rule checks the others: two calls "carried out" at one kill are possible only if an answer was written and not sent.
The table should also say that "inside" means "had reached the server's VM".

**C2. Starts that get longer.** The sheet names it and has no rule. What happens now, by the code: a start over 120 s after a kill gives a refusal; the judge fails that kill.
The next `arm` waits 260 s and stops the run. Then **no kind gets a verdict**, also not from 30 good kills, though 20 are asked for (test). And the way back does
not work: SIGHUP cannot help, the supervisor lives, refuses and holds the port, so `rescue` is refused; `down` wants a serving daemon and stops (test); row 7 refuses because the supervisor runs. Only
a SIGTERM by hand ends it. Cure: stop by plan after a gap or a SIGHUP of 60 s or more and judge what is there, if 20 kills are; `down` also for an export that refuses.
**For this run, by hand:** watch the time between `arm` and `strike`; over 60 s, stop it after a `wire` and before the next `arm`. The way back then works, but there is no verdict before C2 is cured; keep the evidence and the captures for that. On the real pair I expect 20 to 30 s at kill 40, not 120: r2's starts grew by
about 3 s with some 1100 calls, and K2 makes some thousands. That is an estimate. Room: r2's 75 starts took 0.7 GB of the 6 GiB; K2 makes 80 with a longer history. `are free` in the daemon's log says it.

**C3. The reader of the capture.** (a) A call that was lost with an *earlier* connection, sent again and answered before the kill, counts as inside this kill. It must be on
the connection that the kill ended. Unlikely, as nobody writes during `arm`. (b) If the capture misses the server's last answer, the FIN's sequence number shows it, and nobody looks; tcpdump's own count of
dropped packets is the only guard. Rocky does not send an answered call again, so it cannot make a PASS by itself. (c) "Kills under it" for `mkdir` counts the 13 folders that each burst makes first. It is always all kills, also if no writer of `mkdir` had
begun; the 20 that are asked for then say nothing for this kind. For `O_EXCL` the first files count as well, which are real calls of the kind.

**C4.** The two `fsync` writers make their file with `O_EXCL` and do not note it. If the known gap hits that one, the writer dies, the burst says `ended no`, and K2 and all five kinds are
FAIL (test). With 50 KB before the kill it should be rare.

**Small.** A repeated call that got `JUKEBOX` and then "exists" counts as carried out *before* the kill; where the server made it and then said "later" (`settle`), that is wrong. Print how many had a "later" between. A `rm` that gets "no such file" because the file's own
`CREATE` was lost looks the same as one that was carried out; the writers of `O_EXCL` alone would show such a loss. The comment in `struck` "both are kept before either ends the run" is not true for Ctrl-C: the strike's words are lost.

## The questions

1. Above: the server never had it: yes (C1). It had answered already: only through C3 (a) or (b). An answer between the reading and the kill is seen as one (test).
2. **The cross-check holds.** Folders, first files, and a "later" are counted right on both sides, and a call that is made twice with two XIDs, or is missing, is seen. It compares numbers, not names: one too many and one too few in the same kind and kill
   cancel out. `fsync` has no check, but the read-back at the end covers its data.
3. **A writer that had not begun is rightly no fault**, but see C3 (c) and C4.
4. **`finish` and `end_dump` end only this run's processes**: another run's tcpdump, also `r1` against `r10`, a PID that is another program's now, and a broken PID file get no signal (tests).
   The claim store stays while a supervisor runs. But if the driver is gone, `once` fails at printing, before `end_dump`: tcpdump goes on until row 7 (tried). The sheet's "ends with the turn that stops" is too strong.
5. **Stopped by hand, it finds its way back** by the sheet if the daemon can start: wait for the turn in the VM to end (a strike waits up to 120 s), then rows 2 to 7. By reading and by single parts in a played VM, not on a pair. If starts take over 120 s, it does not (C2).
6. **The capture stays in the VM**, in all paths that I found: the driver has it in memory only, an error message has none of its bytes, `log` cannot fetch it, and `*.calls` has only times, XIDs and names of files that look like one (test). It lies in `/var/tmp/hfs-RUN/log`, beside the
   dataset, and goes with the `rm -r` of the way back. A copy of that whole folder would take it along: the sheet should say so.

## What ran

My 14 tests as root, as a user that is not root, and with bash in the place of dash; not on btrfs, which could not be made here. The author's tests of the pair and shellcheck: clean. Quick set
against 4d5fc38d, all packages with `TestWho...`, and the two packages whose tests differ from the stack that ran for mc5's evidence today: PASS. No host was contacted.
