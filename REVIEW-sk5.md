# Review of sk5 (CN4): the canary's workload, its check and the smoke verdict

> **What:** independent review, report only, of `39046a9d` (`sk5-canary-workload`). It merges cleanly with
> `origin/main` `3325fdff`. **Read it** before the merge, and before CN5, CN6 and CN8 use the tools. **Sections:** verdict,
> conditions, notes, the questions, what to measure on Rocky, what ran, second look (`82a4f2ae`), third look: what is shown late (`3a3c12a4`), last look (`72324e3e`), **the CHECK line (`8fe9ae0f`)**.

## Verdict of the first look, `39046a9d`: PASS with conditions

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

# Second look: `82a4f2ae`

## Verdict: PASS with conditions

Nothing blocks the merge. C1 and C4 are met; C2, C3 and C5 are met but for the rest below. My 24 tests of the first look are green.

| # | What is left | Due |
|---|---|---|
| D1 | A failure can still be forgotten and end in a wrong `pass` | before CN5 uses it on the lab |
| D2 | `mount_of` and `mount_point` name a hidden mount | before CN5 uses it on the lab |
| D3 | The lock belongs to a name, not to the log | before CN5 uses it on the lab |
| D4 | A wrong `fail` when the log's own disk fails | before the 24 hours (CN10) |
| D5 | Nobody compares `LOG.run`; a cut end of the log is not seen | with CN6 |

### D1. Two ways to forget a failure

1. **A damaged line before a `START` counts as harmless** (D17), also when no round was open. Then nothing is `unknown`. If the line was
   `FAILED`, half written because the log's disk was full, the next lifetime goes on, and `check` says `pass` once the file is
   back. The lifetime itself had ended as `unknown`, not `fail`. *Cure:* a torn line with no open round is `unknown` for good. In
   the lifetime, a failed check stays `fail` in the RESULT also if the log cannot take the line.
2. **A name on the volume that is not UTF-8.** `log.add('FAILED ...')` raises `UnicodeEncodeError`: no `RESULT`, no `FAILED` in
   the log. A damaged directory is just when this comes. *Cure:* write names with `ascii()`; that also keeps a line break out.

### D2. `mount_of`: better, not right

`>=` is correct for two mounts made one after the other on one point. Two real cases are not covered. In both, tried with real
mounts, the workload wrote two rounds into the wrong file system and passed:

- **A mount over the parent.** The NFS mount on `p/m` is hidden by one on `p`. The longest name still wins.
- **A mount moved over the point** (`mount --move`). The one on top is older and stands earlier in `mountinfo`.

`open_place` cannot see it, since root and directory are both on the wrong file system. *Cure:* ask the kernel. Open the
directory, take `mnt_id` from `/proc/self/fdinfo/N`, and find that number in `mountinfo`. The same in `still_there`.

**For the other tools** (`nfs7-client.py`, `guestgate-client.py`) the change is safe: the result differs only for several mounts on one point, and
there the new answer is right except after a move. Their test is green. A private mount namespace, as `nfs7-client.sh` makes
it, makes both cases unlikely.

### D3. The lock

| Case | Result |
|---|---|
| Holder killed | Free at once; the next lifetime goes on and passes |
| Holder stopped (SIGSTOP), or hanging in a call | Still held: refused, exit 2. Right |
| The log by another name (symbolic link) | **Both run**, and the first one's log is ruined |
| `LOG.lock` removed while it is held | **Both run**, the same |
| On NFS | Refused if the log's directory is there. But a `LOG` that is itself a **link** to the NFS mount is accepted |

This gives no `pass`, but a needless `fail` that costs the volume. *Cure:* resolve the log's path once and use that everywhere; lock
the log itself, or compare the lock file's inode with its name after locking. CN5 must not tidy up `*.lock`.

### D4. `ERR` after a complete round

`END` is in the log and its fsync fails. The tool then writes `ERR`, which stands outside a round, so every later check says `fail`.
*Cure:* decide by what the log holds, or read an `ERR` for the round that just ended as `RERR`.

### D5. For CN6

- **`LOG.run`** is only looked at when the log is missing. With log and directory both from another run, `check` passes. CN6 should
  compare the identity in the log's first line with `LOG.run` and its own plan.
- **A log that was cut** is caught as soon as a round's line is gone (tried at every byte up to the last `END`). A cut that takes only what
  follows, such as `FAILED`, is not seen. If log and volume both go back to an older state, that passes too.
- So CN6 keeps the `RESULT` of every lifetime, and one `fail` decides. It compares the number of rounds, and it looks at
  `skipped_rounds`: a lifetime that skipped nearly everything can pass.

## The questions

| Question | Answer |
|---|---|
| `still_there`, lazy unmount | `unknown`, nothing written into the local directory. Real mount |
| Another volume with the same root inode | `unknown`, nothing written: the device number differs. Real mount |
| The same volume mounted again | Goes on and passes, which is right. Real mount (bind) |
| Another volume with the same device and inode | `still_there` is blind to it. Harmless: every call goes to the **held** directory. With the look switched off, the other directory got nothing. On NFS the held handle names the old volume, and the server answers a foreign one with STALE (`TestForeignHandleAnswersStaleWithoutDispatch`). That ends as `unknown` |
| A wrong `fail` from the new rule for a missing `ACK file`? | None found. `ACK file` is on the disk before the removal is sent. 120 random runs with one to three cuts, before and after each call reached the volume: no failure before the damage, and then every lost file was `fail` |
| The tests that were changed | There are three, all fair. The random test removes `LOG.run`, because each case is a new run. The second workload is refused now, so the first must **pass**, which is stricter. The Go test's limit went from 25 to 40 for a round with a check: the plan says so too, and it is my one sample of 28 with room |

The real mounts were tmpfs under the lab's source name, in a mount namespace of their own. **No NFS mount was tried**: that two NFS mounts of
different volumes get different device numbers is not shown. As said above, the result does not hang on it.

## What ran

- `sk5-review-2-tests`, on top of `82a4f2ae`: `tools/lab/test_canary_review2.py`, 20 tests, 10 of them marked `expectedFailure` (D1 to D5).
  The six with real mounts need root and are skipped without it.
- Also `test_canary_review.py` and `test_nfs7_client.py`: green. `python3 tools/quickset.py origin/main`: PASS, 176 s.
- Not run: the author's `test_canary_client.py`, the idle test of 11 minutes, the full suite, FreeBSD, NFS. No lab host was used, no product code changed.

# Third look: what is shown late (`3a3c12a4`)

## Verdict: PASS with conditions

The fact is confirmed, and my second look missed it: I ran on ext4 only. On a real btrfs `82a4f2ae` has 93 failures in the canary's tests, and
`3a3c12a4` has none; on xfs and ext4 it has none either. D1 to D5 stay as they are. Two conditions come with it, both a wrong `fail`.

| # | What | Due |
|---|---|---|
| D6 | One list alone decides that a file is missing | before the 24 hours (CN10) |
| D7 | The client's own `.nfsXXXX` names count as foreign files | before the 24 hours (CN10) |

### D6. The same assumption is still in `read_volume`

`list_names` makes the list fresh. But a name that is not in it is never asked for: the file counts as missing, and without `ledger` in the
list **every** acknowledged entry does. In a lifetime, one such list writes `FAILED`, and the volume is given up for good, though
the file could be read by its name all along.

An NFS client may list from its memory while the directory's times look unchanged, and a list of several replies can end early if the
server forgets a cookie (`internal/nfsfront/readdir.go` names that case). The canary's few names should fit into one reply. *Cure:* for each name that
has to be there, `ledger` included, also open it by name. Missing is `fail` only if both say so; if they differ, look
again, then `unknown`. A name that only the list has needs nothing: that case is already right.

### D7. `.nfsXXXX`

If a process on the same mount has a file open, the client does not remove it: it renames it to `.nfsXXXX` and removes that at
the last close, or never if the host dies first. A `check` beside the workload is allowed, and it opens the oldest file. If the
workload removes it just then, the next look finds `.nfs...`: "belongs to no round", `fail`, for good. The moment is short,
but it grows when the server is slow, as in F1 and F2. *Cure:* such a name is no failure: `unknown` while it is there, and not written as
`FAILED`. Until then CN5 runs no `check` on the workload's own mount while the workload runs.

## The other places

| What is held or cached | What the tool says | |
|---|---|---|
| Held directory, calls by name (`dir_fd`) | Goes to the server, or ends with ESTALE | `unknown`, no `FAILED`. Tried for each kind of call |
| Held directory is gone on the server | ESTALE in the lifetime: `unknown`. A later `check` opens anew, gets ENOENT: `fail` | Right |
| `os.stat` in `still_there` answered from the cache, the directory already another one | The round still goes to the held one; the new one gets nothing | Right, tried |
| Held root | Only device and inode number are compared, which do not change for one mount | Right, by reading |
| A removed name still in the list | The open says ENOENT, the name is dropped | `pass`, right, tried |
| Size of a file (`fstat` in `read_direct`) | Opening asks the server for the attributes, unless mounted with `nocto` | Right, by reading; CN9 checks the mount options |
| Names on a second mount (`nosharecache`) or after a change on the server | May be up to 60 s late (`acdirmax`), or longer if the directory's times do not change | So: the last check on a fresh mount, as the plan has it |
| First start: "the directory is empty" | A late list could hide what another mount has made | Harmless: a later check says `fail` |

`guestgate-client.py` and `nfs6-client.py` list by path, so with an open of its own each time.

**To measure in CN9:** on Rocky, hold the directory open, make a file, and list both ways. Then keep a file open, remove it from another process, and
list. That settles both cases for the real client. What is said here about it is from memory of its source.

## What ran

- `sk5-review-3-tests`, on top of `3a3c12a4`: `tools/lab/test_canary_review3.py`, 9 tests, 4 of them marked `expectedFailure` (D6, D7).
- All `test_canary*.py`, with those of the second look, on btrfs and xfs (loop devices in a mount namespace of their own); without those of the
  second look on ext4: green, with the 14 (ext4: 4) expected failures.
- `python3 tools/quickset.py origin/main`: PASS, 289 s. Not run: the full suite, NFS, a lab host. No product code changed.

# Last look: `72324e3e`

## Verdict: PASS with conditions

D2 to D7 are met. D1 is met but for one point, D8. Nothing blocks the merge.

| # | What is left | Due |
|---|---|---|
| D8 | A failure whose line got **no byte** into the log is forgotten: a wrong `pass` | before CN5 uses it on the lab |
| D9 | Two damaged lines in a row are a wrong `fail` | before the 24 hours (CN10) |
| D10 | Three real failures stay `unknown` for ever | with CN6 |

### D8. The failure that the log did not take at all

A half-written `FAILED` is seen now. A line of which nothing was written leaves no trace. I let the log's disk get full after each
single number of bytes while a check failed. At exactly one of them, right before `FAILED`, the next `check` says `pass`, with or without
a new start in between. With a disk that has gone read-only (EROFS) it is not one point but every time.

- **A failed check:** the lifetime's own RESULT says `fail`, so CN6 can still see it if it keeps every RESULT.
- **Other bytes read back while a round only reads:** worse. `BAD` cannot be written, the error is caught as one of the volume, and the RESULT
  says only `unknown`. The next `check` says `pass`. Nothing tells of the wrong bytes.

*Cure:* write a line `CHECK` **before** each check and each read-back, and its result after it. A `CHECK` without a result makes the run `unknown` for
good. If `CHECK` cannot be written, the lifetime ends. This also covers a kill in between. And note a wrong read-back in the RESULT before
`log.add('BAD')`.

### D9. Two damaged lines in a row

Only the line right before a `START` counts as torn. If the log's disk stays full, the first lifetime leaves a torn line. The next start
ends it with a line break and tears its own `START`. After the third start the first line is "damaged": `fail`, for good, though the volume is
whole. The same if `START` gets no byte, or the process is killed between the line break and `START`. *Cure:* write the line break
and `START` in one call, and take all damaged lines in a row before a `START` or at the end as torn, so `unknown`.

### D10. Really gone, or foreign, and only `unknown`

None of them is ever a `pass`, and the message names the file. But it never becomes `fail` either:

| Case | Today | Better |
|---|---|---|
| The list lacks the file, and the open says ESTALE at each of three looks | `unknown`, with the message that the open "finds it", which is not so | `fail` in a `check` that opened the directory anew and can list it |
| Only the open finds the file, and its bytes are **wrong** | `unknown`: what was read is thrown away | `fail` |
| A foreign file named `.nfs` and eight or more hex digits | `unknown` | A real one has 24 digits and the bytes of a file that the run removed; anything else is `fail` |

Until then CN6 must not take `unknown` for "only a cut round". It has to read the reasons.

## The questions

| Question | Answer |
|---|---|
| Forgotten by a kill | A half line is `unknown` for good; a whole line without its line break counts. Left: D8 |
| Full disk, restart | D8 and D9 |
| Two processes | Refused, also with another name and after `LOG.lock` was removed |
| A second log | `--first` on the same directory: refused. A hard link: `unknown`, no identity. A copy with its `LOG.run` can go on by itself; then the first log says `fail` |
| Really gone: neither list nor open | `fail`, for a file and for `ledger` |
| Only the list has it | `fail` at once, right |
| Only the open finds it, bytes right | `unknown`, right: nothing is lost |
| A loss behind a `.nfs` name | `fail`: an acknowledged file that has such a name now is missing under its own |
| My expected failures | Turned round honestly. Only the marks and the text at the top of the files went; no test body changed |
| btrfs | Green: my tests of all four looks, on a real btrfs |

**For CN8:** `.nfsXXXX` stays for good if the host dies with the file open. Then every later check is `unknown`, and each lifetime ends at its first
periodic check. A person has to look at the file and remove it.

`mount_of` in `nfs7-client.py` still takes the hidden mount in the two cases of D2. The canary asks the kernel now;
the other lab tools do not. Their private mount namespace makes it unlikely.

## What ran

- `sk5-review-4-tests`, on top of `72324e3e`: `tools/lab/test_canary_review4.py`, 13 tests, 7 of them marked `expectedFailure` (D8 to D10).
- The four `test_canary_review*.py` on btrfs; the new one on ext4 too. `python3 tools/quickset.py origin/main`: PASS, 145 s.
- Not run: the author's `test_canary_client.py` (so its state on btrfs is not checked here), the full suite, NFS, a lab host. No product code changed.

# The CHECK line: `8fe9ae0f`

## Verdict: PASS with conditions

D8, D9 and D10 are met. One condition is new; it is a wrong `fail`, never a wrong `pass`.

| # | What | Due |
|---|---|---|
| D11 | An `INTENT` that lacks only its line break comes back to life | before the 24 hours (CN10) |

**D11.** The log's disk gets full exactly one byte before the end of an `INTENT` line. The next start reads that line as torn and
begins round 9. Its `START` then writes the missing line break first, and so makes the old `INTENT 9` a whole line. Now the log has round 9 twice:
"round 9 follows round 9", `fail` for good, and the volume is whole. I tried a full disk at every byte of a round: it is the only one. The fault is
older than this change; my earlier test left bytes out. *Cure:* end a torn line with something that keeps it torn, such as ` torn` and then the
line break, or remember its state as it was read.

## Looked at

- **The changed test** (`test_a_wrong_read_back_on_a_log_that_takes_nothing`): **right.** I had wanted `fail` where the cure now reads
  nothing. If `CHECK` cannot be written, no wrong bytes are seen, so there is nothing to forget, and `unknown` is the honest answer. The
  test proves that nothing was read, and its second half keeps my case: `CHECK` fits, `BAD` does not, and it is `fail` and later
  not `pass`. The other marks went without a change to a body.
- **A kill** right before or after each line of a lifetime whose check fails: once `CHECK` is written, no later check passes.
- **`CHECK` without a result** stays `unknown` over a torn line, a `STOP` and a new `START`. For CN5: a SIGKILL during a check that hangs costs
  the run its `pass`, as I had asked for.
- **`.nfs` names** need 24 digits and the bytes of a round of this run. By reading, and my tests of the last look.

**Ran:** `test_canary_review5.py` on `uk5-review-1-tests`, 2 tests, 1 marked `expectedFailure`; all five `test_canary_review*.py` on a real btrfs:
green. The quick set is in `REVIEW-uk5.md`. The branch conflicts with `origin/main` `df012df4`; see there.
