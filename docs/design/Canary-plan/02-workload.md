# Canary plan, part 2: the smoke list and the paced workload (CN4, task sk5)

What was built and measured for steps 2 and 3 of [the canary plan](../Canary-plan.md): the round, the log outside the
volume, the verdicts, the cost, and what CN5 and CN9 must keep to.

## CN4 as built (task sk5)

Off the lab, 2026-12-24. Nothing here starts by itself, and both tools refuse a directory that is not the run's NFS mount.

| File | What |
|---|---|
| `tools/lab/canary_smoke.py` | The fixed smoke list (step 2): six workloads, the clean restart, three checks after it; 15 min and 2,000 operations. `list`, `commands`, `evaluate` |
| `tools/lab/canary-client.py` | `paced`: the round every 5 min (step 3). `check`: the volume against the log outside it |
| `tools/lab/test_canary_smoke.py`, `test_canary_client.py` | Their tests, with the real workloads on a local directory |
| `tools/lab/test_canary_review.py`, `test_canary_review2.py` to `4.py` | The review's attacks of its four looks (`REVIEW-sk5.md` on the branch `sk5-review-1`), ordinary tests since its conditions C1 to C5 and D1 to D10 were met. Six of the second look make real mounts and need root and a mount namespace |
| `internal/daemoncli/canary_round_test.go`, `review_canary_round_test.go` | The cost of a round, and of a round with a check, in history operations, against `nfs-serve` |

Tests: `python3 -B -m unittest discover -s tools/lab -p 'test_canary_*.py'` (6 min, most of it the random attacks of the second look); the quick set does not run them. The
Go tests of the round's cost run with their package; the two that wait for the idle release take 17 and 11 min and need
`HFS_CANARY_IDLE=1`.

**The round.** In a directory of its own on the volume: append one line to `ledger` and fsync; write 4 KiB to `tmp-N`,
fsync, rename to `f-N`; remove the oldest when more than 8 files are kept; read one older file back with O_DIRECT. The
4 KiB come from the seed and N alone. A ledger line carries N, the name, the SHA-256 of the 4 KiB and a hash over
itself and the line before, so a line that is removed, changed or moved breaks the chain. The chain starts from a
random identity of the run, so no two runs have the same ledger, whatever their seed.

**Never beside the mount.** The directory and the root of its mount are opened once and held. Every call goes to the
held directory and follows no symbolic link. Before each round both are compared, by device and inode, with what the
paths lead to now; if they differ, the lifetime ends as `unknown` before the round begins. `--dir` may not be the mount
point itself, and of two mounts on one point the later one counts. A mount over a parent, or one moved over the point,
hides the mount that the names point to: the kernel is asked which mount the open directory is on (`mnt_id` in
`/proc/self/fdinfo`), at the start and with a new open before each round, and another one is refused (exit 2) or
ends the lifetime as `unknown`.

**A list alone never says "missing".** The names are listed through an open of their own each time. A name that the
log wants, `ledger` included, and the list lacks is also opened by its name. Missing is what both say. If they
differ, both are looked at again, three times in all, and then that name is `unknown`; without the ledger nothing
more is written. A name that only the list has is read and found gone. If only the open finds a file, its bytes are
still judged: wrong ones are `fail`. If the list lacks it and the open says ESTALE, a lifetime, which holds an old
directory, says `unknown`; `check`, which opens the directory anew, says `fail`: that is the proof, and the last check
on a fresh mount gives it. Linux' own name for a removed file that a process on the client still has open, `.nfs` and
24 hex digits, is `unknown` while it is there and never written as `FAILED`, if it holds the 4 KiB of one of the run's
rounds; any other file of such a name is foreign, `fail`.

**The log outside the volume** begins with the run's identity. It gets `INTENT` before a round, `ACK` after each step
that the volume acknowledged (ledger, file, remove), `END` after the round. **Before each check and each read-back
it gets `CHECK`**, synced, and after it the result: `CHECKED pass` or `CHECKED unknown`, `READ`, `READONLY`, or `FAILED`
and `BAD`, which stay for good. A `CHECK` that no result follows, because the process was killed or the log's disk took
no more, makes the run `unknown` for good: what was seen is not known. If `CHECK` itself cannot be written, nothing is
checked or read, and the lifetime ends as `unknown`. Every line has its own checksum, every lifetime begins with `START`. A name from the volume is written in
ASCII, on one line, whatever it holds. Beside the log, `LOG.run` keeps the identity; a check and every start compare it
with the log's first line, and a log that is not shown to be this run's is `unknown` and gets no further line. The
log is known by where it really is, whatever name or link it is given by. The workload holds a lock on the log
itself and on `LOG.lock`: a second one is refused (exit 2) before it writes anything, also when `LOG.lock` was
removed. **CN5 does not tidy up `LOG.lock` or `LOG.run`** while the run lasts, and copies `LOG.run` with the log into
the evidence.

**Starts.** `--first`: the run begins, no log may be there. `--resume`: the run goes on, and a missing log is a lost
one. With neither, the identity file decides, which does not help if log and file are lost together: **CN5 always gives
one of the two.** A lost log is `unknown`, and nothing is written.

**The pace.** A round whose time has passed, because the one before it waited, is not run late: it is skipped,
counted (`skipped_rounds`, `SKIP` in the log) and taken off the lifetime's rounds.

**The verdict** of `check`, and of `paced` at its start, every 12 rounds and at its end:

| Verdict, exit status | When |
|---|---|
| `fail`, 1 | An acknowledged entry or file is missing from the volume, changed, or in another place; so is a file that a later line read back, and an entry that the next round went on from. The volume has an entry or a file that the log does not know. The directory is gone. The log has a damaged line, a gap in the rounds, a round without its lines or its `END` inside a lifetime, a read-back of other bytes, or a `FAILED` of an earlier check |
| `unknown`, 3 | A round was cut off before its `END`: what it had not acknowledged may or may not be on the volume. No round was completed. The log is lost, not this run's or torn between two rounds, or it, the ledger or a file cannot be read. An I/O error ended the workload. The directory is no longer the one that was opened. The log changed each time the volume was read |
| `pass`, 0 | Everything else. A cut round is never counted as passed, and a failure outweighs unknown |

After `fail`, after a volume that cannot be read and after a cut ledger line `paced` writes nothing more. After a cut
round the next lifetime goes on, and the cut stays `unknown` in every later check. A round removes the old file only
after `ACK file`, so a round cut before it leaves the old file certain: its loss is `fail`, not hidden by the cut.
None of these is a failure of the volume, and none is told as one: log lines torn in an open round, one or several
in a row, before the next `START` or at the log's end (the round is cut; the mark and line break, ` ~`, that end a
torn line are written in one call with the `START`; with the break alone a line that lacked only its last byte became
a whole line that no lifetime had seen written: review sk5, D11), an error while a round only reads (`RERR`), an error of the log's own disk after
a round's `END` was written, a check beside the running workload (it reads the log before and after the volume, and
again if it changed), a second workload. A line torn while **no** round was open is another matter: what it said, a
`FAILED` perhaps, is lost, so the run is `unknown` from then on, for good. A failed check and a wrong read-back stay
`fail` in the lifetime's RESULT also if the log could not take their line or the last look no longer shows it. Every
RESULT of `paced` and `check` names its run and its time (review uk5, E2): `seed`, `ident` (the identity in the log's
first line, `null` if there is none), and `began` and `ended` in whole seconds since 1970 by the client's clock, the
begin rounded down and the end up; [part 5](05-evidence.md) compares them. Smoke: a workload whose operations took
longer than its limit is `fail`; `pass` needs exactly one
`RESULT` line per workload, the last, with `"ok": true`, the hashes read after the restart equal to the written ones, and
the measured use of the history within 2,000; a missing or cut output and a use that was not given are `unknown`.

**Measured** (`uname -n`: `vm`; a cloud machine without an NFS client in its kernel, so no mount). The client of the Go
tests sent the calls that a Linux NFSv3 client is assumed to send for the round; the use of `operations` was read from
the status of a real `nfs-serve` with `metrics`:

| | Operations |
|---|---|
| CREATE unchecked / exclusive with SETATTR | 3 / 5 |
| WRITE (unstable or file_sync), SETATTR, RENAME | 1 each |
| REMOVE | 2 |
| COMMIT, LOOKUP, READ | 0 |
| A round, rounds without a wait (`TestCanaryRoundHistoryCost`, 80 rounds) | 10 to 11 |
| A round after 335 s without a call (`TestCanaryRoundAfterIdleRelease`, rounds 9 to 11) | **16** |

The difference is the front end's idle release: it keeps a handle for 300 s, the pace is 300 s, so every round pays
for the release of the last round's handles and opens the ledger again. The quick test adds these 6 to what it measures.

The review sent the calls it expects of Linux' client instead (GETATTR and ACCESS at each open, the ledger's WRITE
from the start of its last page, SETATTR with the times, two READ of 64 KiB): at most 11 without a wait as well, 0
for a check right after the rounds, and **28 for a round with the check after 335 s of quiet**
(`TestReviewCanaryKernelRound`).

**For CN5 and CN9.** Names and lists may come from the client's memory while the directory's times do not change, so
the **last check of a run uses a fresh mount** (unmount, mount, `check`), and one check follows a restart of the
daemon. CN6 asks for `"direct": true` in the result. The unit's stop time must be longer than one call may wait on a
hard mount, or SIGKILL cuts the round; a SIGKILL while a line is written between two rounds, or between a `CHECK`
and its result, makes the run `unknown` for good. A `check` beside a workload that is checking sees that `CHECK`
without its result and says `unknown`: run it again. If the client host dies with a file open, its `.nfs` name stays:
every later check is `unknown` until a person has looked at the file and removed it. CN6 keeps the RESULT of every lifetime and looks at `skipped_rounds`. CN8 kills the daemon between two rounds: a REMOVE or RENAME whose answer is
lost is sent again and gets ENOENT, which ends the workload with a cut round.

CN9 measures on Rocky's kernel client, for one round after 300 s of quiet, one round with a check, and the smoke:

1. The calls by procedure, from `/proc/self/mountstats` before and after; also `retrans` and the longest wait.
2. A packet capture on the host-only interface of one round: offset, length and stability of each WRITE, the mode of
   CREATE, the fields of SETATTR, the count of READ. A WRITE that begins before the end of the acknowledged ledger?
3. `operations` from `homelabfs_history_use` before the round, after it, and 335 s later.
4. The mount options as the kernel has them (`/proc/self/mountinfo`): `hard`, no `nocto`.
5. Lists: hold the directory open, make a file, and list both ways. Keep a file open, remove it from another process,
   and list: is the name `.nfsXXXX`, and does the workload's check say `unknown` for it?

A plain round over 25 or a round with a check over 40 lowers the pace.
