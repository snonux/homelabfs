# Review of sk5 (CN4): the canary's workload, its check and the smoke verdict

> **What:** independent review, report only, of `39046a9d` (`sk5-canary-workload`). It merges cleanly with
> `origin/main` `3325fdff`. **Read it** before the merge, and before CN5, CN6 and CN8 use the tools. **Sections:** verdict,
> conditions, notes, the questions, what to measure on Rocky, what ran.

## Verdict: PASS with conditions

**Nothing blocks the merge.** Nothing starts these tools yet, and the core of the check is good. In 150 random runs with up to two
cut rounds, each with one lost, changed, swapped or doubled acknowledged entry or file, none passed.

What is wrong lies around it: a loss that is told too mildly behind a cut round, three ways to a wrong `pass`
that need a second thing to go wrong, and writes outside the mount if the mount goes away.

## Conditions

| # | What | Due |
|---|---|---|
| C1 | A lost file behind a cut round is `fail` | before CN6 or CN8 accept any run with a cut round |
| C2 | The three ways to a wrong `pass` are closed | before CN5 starts the workload on the lab |
| C3 | No write outside the mount | before CN5 starts the workload on the lab |
| C4 | A volume whose directory is gone is `fail` | before CN6 |
| C5 | The tool causes no `fail` by itself | before the 24 hours (CN10) |
| C6 | The kernel client's calls are measured | in CN9, before the 24 hours |

### C1. A lost acknowledged file behind a cut round is only `unknown`

`expected_files` moves the file that a round **meant** to remove to "may be there", also when the round died before it.
The steps have a fixed order, so without `ACK file` the removal was never sent.

- Round 9 dies right after `INTENT`. `f-000001` was acknowledged and nobody removed it. Lose it: `unknown`.
- The next lifetime never removes that file, so the loss stays hidden for the rest of the volume.
- The same for the file of a cut round that a later `READ` line proves to have been there.

A person sees "round 9 was cut off" and nothing of the file. *Cure:* the old file becomes "maybe" only if the round
has `ACK file`. A `READ` or `READONLY` line of a file, and a later `INTENT` that continues an entry, make it certain.

### C2. Three ways to a wrong `pass`

1. **A failure is forgotten.** The periodic check finds an acknowledged file missing, and the lifetime ends with `fail`. The log
   gets no line of it. If the file is back a moment later (another volume for a short time, a stale answer), the next
   `check` says `pass`, and `paced` goes on. *Cure:* write the failure into the log, as `BAD` is, and keep it for good.
2. **Another run's volume.** Entries depend on seed and round only, and `--seed` has a default. Two runs with it are the same
   byte for byte: the volume of one passes with the log of the other. *Cure:* no default; the run's name as the seed.
3. **A new start instead of going on.** With the log lost and the volume empty, `paced` starts at round 1 and passes. F3
   restarts Rocky: a log on a tmpfs is enough for the first half. A `check` of 0 rounds passes too. *Cure:* the
   driver says whether this is the first start and how many rounds it knows of; 0 rounds are `unknown`.

### C3. Yes, the tool can write outside its mount

The mount is looked at once, at the start, and every call uses the path again.

- If the mount goes away in a lifetime, the next round creates `ledger` and `f-N` in the local directory below it. This needs
  that directory to exist there: always so if `--dir` is the mount point itself, else not.
- A `ledger` that is a symbolic link on the volume is followed, and the append creates a file outside.
- Of two mounts on one point, `mount_of` in `nfs7-client.py` takes the first; the calls go to the last.

*Cure:* open the directory once, check the mount of that descriptor, use `dir_fd` for every call, and `O_NOFOLLOW`.
Refuse `--dir` equal to the mount point. The open directory also keeps the volume from being swapped unseen.

### C4. The whole directory lost is `unknown`

After five good rounds the directory is removed. The mount answers ENOENT, and the verdict is `unknown`: "the ledger cannot
be read". That is the loss of everything acknowledged. *Cure:* ENOENT of the directory, with acknowledged rounds in the log,
is `fail`. Other errors stay `unknown`.

### C5. `fail` that the tool causes itself

`fail` means "end, keep everything, no second try on this volume". Four cases have nothing to do with the volume:

| Case | Today |
|---|---|
| The log's last line was torn (host died, disk full) and the workload goes on | `START` is glued to the torn line: "line is damaged", for good. `os.write` to the log also ignores a short write |
| EIO while a round only reads | `ERR` without an open round: the lifetime says `unknown`, every later check `fail` |
| `check` beside the running workload | It reads the volume first, the log second: a round in between is a "loss" |
| A second workload on the same log | Never passes, which is right, but it ruins the first one's log |

*Cure:* end a torn line with a newline before `START`, and accept exactly that; accept `ERR` after a read-only round; take a
`flock` on the log in both workloads, and refuse with exit 2.

### C6. What to measure: see below

## Notes, not conditions

- **Pace.** After one operation of an hour, twelve rounds follow without a pause. Count from the last round, not from the start.
- **Read-only rounds** read the same file each time, not "another one": `st['n']` stands still.
- **`--buffered`** may pass on a real mount. CN6 should ask for `"direct": true`, or the tool refuse it on NFS.
- **`read_direct`** cuts what it read to the size from `fstat`: bytes beyond a stale size are not seen.
- **Smoke:** the verdict does not know how long a workload took, whether it was killed, or whether the outputs "after" are really from
  after the restart. An old directory passes again. CN6 has to bind run name, times and exit status.
- **F1 can end the workload.** A REMOVE or RENAME whose answer is lost in the kill is sent again and gets ENOENT
  (`docs/design/Restart-after-kill.md` has the table). The tool then stops with a cut round. CN8 should kill between two rounds, or plan for it.
- **SIGTERM** waits for the running call. On a hard mount that can take long, and systemd's SIGKILL then cuts the round. CN5 sets
  the unit's stop time.
- **`quickset.py` runs no test of `tools/lab`.** These Python tests have to be started by hand.

## The questions

| Question | Answer |
|---|---|
| Lost, changed, swapped or doubled entry passes? | Not by itself. Behind a cut round a lost **file** is `unknown` (C1). Ledger entries are always caught |
| `unknown` shown as `pass`? | Not in one check: exit status and `ok` follow the verdict, also in the smoke at every cut of every output. But 0 rounds pass (C2) |
| A clock that jumps? | The date does not matter at all. The pace uses the monotonic clock, see "Pace" |
| Two workloads at once? | Never `pass`; a needless `fail` (C5) |
| Another volume? | Caught if its content differs. Not with the same seed and as many rounds (C2). A missing directory is `unknown` (C4) |
| Stale read from the client's cache? | **Data:** no, O_DIRECT goes to the server, and opening asks for the attributes again. **Names:** possible. The client may use names and lists that it remembers as long as the directory's times do not change, so two swapped files could look right. The last check should use a fresh mount (CN5), and one check should follow a restart of the daemon, because before that the server may answer from memory. By reading, not tried |
| Outside the mount? | Yes (C3) |

## What to measure on Rocky

A full round is 15 system calls on the volume and its files (`strace`, local directory). **Expected** from the source of Linux' client, from memory and not looked up; no kernel
client was here to ask:

| System call | Expected on the wire | Differs from the Go test |
|---|---|---|
| open `ledger` for appending | GETATTR, perhaps ACCESS; CREATE only the first time | GETATTR, ACCESS |
| write, fsync | one WRITE, FILE_SYNC, no COMMIT | It may begin at the **start of the last page** and so write old entries again |
| open `tmp-N` with O_EXCL | CREATE EXCLUSIVE, then SETATTR | SETATTR also sets the times; perhaps ACL calls |
| write, fsync | one WRITE, FILE_SYNC | - |
| rename, unlink | RENAME, REMOVE; perhaps LOOKUP | - |
| O_DIRECT read | LOOKUP or GETATTR, then **two** READ of 64 KiB, the second empty | one READ of 4 KiB |

**Measured with these calls** against a real `nfs-serve`, with the Go test client (`TestReviewCanaryKernelRound`):

| | Operations |
|---|---|
| A round, no wait between rounds | at most 11, as the author has it |
| A check right after the rounds | 0 |
| A round **with the periodic check**, after 335 s of quiet (one sample) | **28** |

So every twelfth round is over the budget of 25, and the plan does not count the check. For a day it matters little:
24 checks with about 12 more each are about 290 operations on top of 4,608. The plan should name them (with C6).

**Measure in CN9**, for one round after 300 s of quiet, one round with a check, and the smoke:

1. The calls by procedure: `/proc/self/mountstats` on Rocky before and after. Also `retrans` and the longest wait.
2. A packet capture on the host-only interface of one round: offset, length and stability of each WRITE, the mode of CREATE,
   the fields of SETATTR, the count of READ. Look for a WRITE that begins before the end of the acknowledged ledger.
3. `operations` from `homelabfs_history_use` before the round, after it, and 335 s later.
4. The mount options as the kernel has them (`/proc/self/mountinfo`): no `nocto`, `hard`.

If a round needs more than 25 operations, the pace goes down, as the plan says.

## What ran

- `sk5-review-1-tests`, on top of `39046a9d`: `tools/lab/test_canary_review.py` (24 tests, 18 of them marked `expectedFailure`: each
  shows a gap above, and says so when it is closed) and `internal/daemoncli/review_canary_round_test.go`. With
  `HFS_CANARY_IDLE=1` the Go test takes 11 minutes and is **red on purpose**: 28 operations against 25.
- `python3 tools/quickset.py origin/main` on that branch: PASS, 157 s (on `1e0bd6dd`; one more Python test came after it).
- Not run: the author's tests by themselves, the full suite, FreeBSD, a real mount, a kernel client. No lab host was used, no
  product code changed.
