# Review of mc5, slice 2: one automatic restart after a kill

> **What:** independent review, report only, of `80b1c69b` against `origin/main` `2be2a950` (it
> merges cleanly). **Read it** before the merge, and before `nfs_restart_after_kill` is set
> anywhere. **Sections:** verdict, the four questions, conditions, non-blocking, the seven points, what ran.

## Verdict: PASS with conditions

No attack got two daemons onto the volume, a second restart without SIGHUP, or a daemon serving
without its claim. With the key off I found nothing that is wrong.

Four conditions, all about the restart itself. The key is off by default and set nowhere, so the
merge can come first. **C1 to C4 must be met before the key is set on any host, also for steps M1 to M8.**

| | Condition | Shown by |
|---|---|---|
| C1 | The restart can take a changed configuration (`trim` too) or program with it | Two red tests |
| C2 | A failed background commit stops the store and is not told | Red test |
| C3 | SIGUSR1 during the restart is ignored, and the export serves again | Red test |
| C4 | What a repeated call does is not said where an operator reads about the key | Reading |

## The four questions

| Question | Answer |
|---|---|
| Two daemons with the volume open, or answering for it? | **No.** The child is reaped first, with all its threads. After that the records' lock, the volume's lock and the port each admit one. A foreign daemon in the gap makes the child exit, and the export refuses. The supervisor was killed at 15 moments from 0 to 320 ms after the daemon's kill, in three runs (the first with 9 moments): always one daemon |
| A daemon that serves without its claim? | **No.** The supervisor reads the claim before the start. The daemon reads it again in `Readopt`, and that decides |
| A second restart without SIGHUP? | **No.** Every restart needs `killed.json` to be absent, and only a SIGHUP whose daemon then serves removes it. In the runs above, each kill after a recorded restart gave IO, also under a new supervisor |
| A changed configuration, program or `trim`? | **Yes, in a short window:** C1 |

## Conditions

### C1. The restart can run with a changed configuration, `trim` or program

`asStarted` compares in `prepare`. After it come the stop file (up to 10 s if a disk hangs), the
unlock and the start, and then **the daemon reads the configuration file itself**. Nothing compares
what it read. `checkReady` looks at the address, client, volume, records directory and `read_only`,
but not at `trim`, although the ready line carries it, nor at the rest. `launch` looks at the
program again but only stores the result.

- `TestReviewTrimSetInTheGap`: `trim` is written after the last look. The daemon logs "the journal
  drops what a checkpoint covers" and serves the stage.
- `TestReviewProgramReplacedInTheGap`: the other program is started.

The window is normally some milliseconds. But the design calls this a must, because dropped frames
do not come back. A check of `trim` in `checkReady` alone comes too late: the daemon may have
trimmed before its ready line.

**Suggested:** for an automatic restart, give the child a digest of the configuration and the
`nfs_csi` file that were compared. It refuses, before it opens the volume, if what it read differs.
In `launch`, compare the program with `s.program` if there is a deadline. A few instructions between
that look and `exec` remain; say so in the design.

### C2. A failed background commit is not told

The design says of the reasons that the daemon tells: "This list is complete". One is missing. The
store's committer runs beside the worker. If its sync of the data, its index commit or the read-back
fails, `Store.finish` stops the store: it serves nothing until it is rebuilt. **Nobody is told, and
the service stays `Serving`** until the next command meets the failure.

`TestReviewFailedCommitIsTold`, with `trim` and without: after a failed data sync the store refuses,
the service says `Serving`, `Blocking` was not called. The next command blocks the service and tells it.

- A kill in between is followed by a restart, as if nothing had been wrong.
- `nfs-status` says `serving` meanwhile, so the supervisor's own question sees nothing, and `prove`
  could take such a daemon for proven (point 4).
- `failmode=wait` keeps an EIO of the pool away. It does not cover a full dataset or a record that
  reads back different.
- I found no lost data: a trim runs only after a successful commit. I did not test what a start makes
  of a record that read back different.

This way to fail is older than slice 2, but only the restart makes it matter.

**Suggested:** a callback of the store, called in `finish` before `ready` goes false, that ends in
`stopFor`, as the background pass has one. Then add the row to the design's table.

### C3. SIGUSR1 during the restart is lost

`child.signal` ignores everything while the daemon is not ready. The design tells the operator: "To
make the export answer IO by hand, use SIGUSR1." `TestReviewFenceInTheGap` sends it in the state
`starting`: "signal ignored" is logged, and then the export serves (0, not `NFS3ERR_IO`).

Without the key this cannot happen: after a kill the export refuses already. So with the key an
operator who wants to stop the volume just after a kill loses, for up to 120 s.

**Suggested:** during an automatic restart, SIGUSR1 cancels it: end the daemon, record `refused`,
answer IO. The same if the signal came while the supervisor was still deciding.

### C4. The repeated calls belong where the key is described

The table is right (point 7), but only in the design. Neither the key's entry in `Configuration.md`
nor "One restart after a kill" in `CSI-supervisor.md` mentions or links it. An operator who decides
there does not learn that `mkdir`, `rm`, `rmdir`, `mv`, `ln` can report an error although they
worked, or that a repeated REMOVE or RENAME can hit a name that was made anew.

**Suggested:** one sentence with this and a link, in both places.

## Non-blocking

1. **A start that fails leaves no refusal.** If `launch` fails after the restart was recorded, the
   export refuses but `killed.json` keeps `restarted`, so a new supervisor starts the daemon
   (`TestReviewLaunchFails`). A failed `fork` when memory is short is a realistic case. Record it as
   `notAfterAll` does. I would fix it together with C1, in the same lines.
2. **A healthy daemon is ended if the node unstages at once.** With no stage left it answers
   `refusing`, and `prove` ends it: in 4 of 5 runs of `TestReviewUnstageWhileProving`. Nobody has a
   mount then, but no new stage begins until SIGHUP. The design says this happens "at the
   deadline"; it happens at once. No stage at all could count as proven.
3. **A write of `killed.json` that hangs for more than 10 s** can leave `restarted` after a refusal
   too: `keepNo` cannot write while the first write hangs. The log says so. By reading.
4. **Old evidence stays while the key is off.** If it is switched on again later, an old `refused`
   stops the first start until SIGHUP. Safe, but surprising; one sentence would do.
5. **A changed certificate or key file** behind an unchanged path is not noticed, only the
   configuration that names it. By reading.

## The seven points

1. **The gap before the child's locks.** Safe against a second daemon. Not against a changed
   configuration or program: C1.
2. **`killed.json`.** The supervisor killed before the record: the next one starts the daemon, and one
   restart is left. After it: the restart is spent, and either the new supervisor starts the daemon or the
   orphan serves alone and the new one waits. I saw no damaged file and no second restart. Left: items 1 and 3.
3. **Refusals only in memory.** All ways through the service's `Blocked`, the background pass, the claim
   and SIGTERM are told before anybody can see them. A failed trim refuses nothing. The store's own
   failure is missing: C2.
4. **`prove`.** "Serving" follows from the service's state, the authority and the claim, the same facts
   that admit a call; the export itself is asked too. The exception is C2. A healthy daemon is ended in
   item 2.
5. **The default path.** Right and safe:
   - The states and their order are the same with the key off.
   - The look at the program before a start ignores its error and touches the file that `exec` needs anyway.
   - `OOMScoreAdjust=-900` for the supervisor alone is right: the daemon still gets 0, as before. New for
     an operator who protected the whole unit on purpose: the daemon loses that. Worth a line.
   - `protect -p` on FreeBSD: another check, reported to me and not repeated here, saw on 15.1 that it
     protects only that process and not a child started later. With an empty PID it succeeds silently, so
     the warning does not come. That needs a supervisor that ended just before, so it hardly matters.
6. **The changed tests of slice 1.** Nothing needed is checked less. "IO before the verdict" had to
   go, since the decision now comes first; that IO follows a no is still checked. "Nothing is written"
   became "only a yes writes the evidence".
7. **The repeated calls.** The table is right, and careful in one place. Linux v5.14 (mainline
   source, not Rocky's kernel) never sends a CREATE that empties a file: `nfs_create` sets only the
   mode, and `open` drops `O_TRUNC` for a file it has just made. For an existing file it sends a SETATTR
   with size 0. So "probably, not checked" can become a statement about mainline. Place: C4.

## What ran

- Own attacks, on `mc5-review-2-tests`: `internal/daemoncli/review_mc5_2_test.go` and
  `internal/fsservice/review_mc5_2_test.go`. **Six of the seven tests are red on purpose**, one per
  finding; do not merge the branch before the fixes. `TestReviewSupervisorKilledInTheGap` is green.
  `TestReviewUnstageWhileProving` is a race and passes sometimes.
- `python3 tools/quickset.py` on `80b1c69b`: PASS in 246 s, with lint, both builds and the documentation checks.
- Not run: the full suite, `-race`, FreeBSD, a real kernel mount, a pool that suspends, a real memory
  shortage. No lab host was used.
