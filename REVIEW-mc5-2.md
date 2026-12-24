# Review of mc5, slice 2: one automatic restart after a kill

> **What:** independent review, report only, of `80b1c69b` against `origin/main` `2be2a950` (it
> merges cleanly). **Read it** before the merge, and before `nfs_restart_after_kill` is set
> anywhere. **Sections:** verdict, the four questions, conditions, non-blocking, the seven points, what ran, **second look (`19a07fd9`): PASS**.

## Verdict of the first look, `80b1c69b`: PASS with conditions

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

# Second look: `19a07fd9`

## Verdict: PASS

C1 to C4 are met, and so are the non-blocking items 1 to 5. No new condition: from this review nothing
stands in the way of the merge, or of the key for the steps on Rocky. Three small things are left
below. `origin/main` is at `9bc27ec7` by now: the merge conflicts in `docs/Index.md` only, which
`tools/docs/doc_index.py` generates. No other file was changed on both sides.

## C1. Configuration and program

**Does the digest miss anything from outside? I found nothing that matters.**

| What the daemon takes | Covered |
|---|---|
| Both files | Every value. `TestReviewDigestCoversEveryKey` changes each one by itself and fails if a new one does not count. The only field left out is `layout`, a fixture that is never read from a file |
| Certificates and keys | The six files, by content. `nfs-serve` under `nfs_csi` reads no other file that the configuration names |
| Command line, environment | Built by the supervisor, or inherited from it, so the same as for the killed daemon |
| The claim, the records, the volume's own record | Not in the digest, and rightly: they are state. The daemon reads them under its own locks and decides |

**The refusal comes before the volume.** With `trim` set in the gap, `TestReviewRefusedBeforeTheVolume`
finds the volume and the control directory unchanged to the inode and the time. Only the records file is
written anew, with the same content, as at every start. The second comparison comes after the
opening. It catches a certificate that changed in between; `trim` was compared before.

**The short moment of a replaced program is acceptable.** `TestReviewReplacedProgramRuns` swaps the file
beside 1497 starts. In 378 the second look ended the program. In one of those it had written its first
output, and from `exec` to SIGKILL it took at most 0.23 ms. No replaced program was taken for the old
one. A daemon needs some milliseconds of configuration, certificates and locks before it opens the
volume, and SIGKILL is an end that the volume has to survive anyway.

- **An open file or a private copy: I would not.** Starting an open file needs `/proc/self/fd` on Linux
  and a mounted `fdescfs` on FreeBSD. A copy is one more file to keep right.
- **There is a small cure** (N1 below), if you want one.

## C2. The store tells its end

| Question | Answer |
|---|---|
| Deadlock? | None found. The callback takes neither the service's nor the store's lock. `TestReviewStopBesideReaders` asks the service and the store from six sides while the commit fails, then closes: five rounds with `-race`, everybody got an answer, and every acknowledged write was there afterwards |
| A long wait? | Only through the log: N2 |
| A store refused for reuse and replaced | Not told, rightly: the report is switched on for the final store only. By reading |
| A stop between the opening and the switch | Told at once by `OnStop`, and `Serving` cannot cover it, since the stop reason wins. The daemon then starts as blocked, tells it behind its ready line and answers IO; `prove` ends it. By reading |
| Told as stopped although it serves | No. It is told only where the store's error is set for good directly afterwards, or where `ready` goes false. By reading |
| Durable, and refused | Possible. A command that finishes just when a background commit fails is durable and gets `NFS3ERR_IO`; before, only the next one did. That is allowed: the volume refuses everything from then on, the caller must take the result as unknown, and the next start keeps the write. The other checks beside the worker do the same |

Without the key this is an improvement: a stopped store shows at once in the state, and the guest
gets IO, also when nobody sends a command.

## C3 and the new rule for an unstage

- **SIGUSR1 at 16 moments** from 0 to 150 ms after the kill (`TestReviewFenceAtAnyMoment`, four
  runs): the guest always ended with IO, and it stayed so. Either the supervisor ended the restart, or the
  daemon already served and got the signal itself.
- **Unstage, and a new stage at once** (`TestReviewNewStageWhileProving`): the new stage is served, the
  daemon stays, the restart stays spent, and the next kill gives IO.
- A stage that is marked as refused is still not taken for ended. That is right.
- If the end of a stage hangs until the deadline, because the claim store is down for example, the
  daemon is ended. Then the host API beside refuse-all finishes it. Acceptable. By reading.

## Non-blocking

- **N1. The second look at the program has no bound.** The 0.23 ms are from an idle machine. When memory
  is short, which is when the kernel kills daemons, the supervisor may run much later. If the disk
  hangs, `os.Stat` in `child.sameProgram` does not return, and signals and the deadline wait with it,
  while the program runs. *Small cure:* the daemon of an automatic restart waits before `openVolume` for
  one byte from the supervisor, sent after the second look. That closes the gap for every version that knows
  it. Put the look into `within`. At least, "for less than its own start takes" in the design is
  usual, not certain.
- **N2. The log line is written under the store's lock.** `storeStopped` calls `s.logf` before `OnStop`'s
  caller goes on. If the log hangs, everybody who then asks the store waits, also without the key. The
  export can still answer IO, because the service is blocked first (`TestReviewStopWithASlowLog`).
  Cure: write the line from a goroutine.
- **N3. `killed.json` does not name the operator.** After SIGUSR1 it says "it was never ready" or "this
  supervisor was ending it". The state and the log do name SIGUSR1.

## What ran

- On `mc5-review-2-tests`, on top of `19a07fd9`: two new files, `review_mc5_2b_test.go` in
  `internal/daemoncli` and in `internal/fsservice`, seven tests, all green; those of `fsservice` with
  `-race`. My tests of the first round are green too. `golangci-lint` on the new tests: no issue.
- Not run: the author's tests, `quickset.py` and the full suite on this commit, FreeBSD, a real mount, a
  real memory shortage. No lab host was used.
