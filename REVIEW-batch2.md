# Review batch 2: ua5, 3b5, qa5, pa5, 1b5, n65

> **What:** independent review of closed tasks, report only. **When:** before
> follow-up work on them; drop this file at merge. **Sections:** Checks; BLOCKING;
> NON-BLOCKING; Verdict.

Review round 1 for ua5, 3b5, qa5, pa5, 1b5, n65. Base: `origin/main` `b85afb6c`.
No code was changed and no lab host was contacted. "Seen" means that I ran it;
"read" means that I only read the code. The reproducers and mutants were
temporary; the steps below are enough to write them again.

## Checks

| Check | Result |
|---|---|
| `go vet ./...` | clean |
| `go test -race -count=1` of `nodemount`, `nfsfront`, `csirecord`, `daemoncli` | all pass (4 s, 227 s, 41 s, 29 s) |
| `GOOS=freebsd go build ./...`, `gofmt -l internal` | clean |
| `golangci-lint` of the three packages | 7 `errcheck` reports, all in `nfsfront/budget_exhaustion_test.go` and `deadline_test.go`, which these tasks did not touch |
| `tools/docs`: README size, doc size (also `--base e078dd98^1`), index, links `--live`, its own tests | all pass on `b85afb6c`. On this branch `doc_index.py check` fails for this report alone: it is not indexed, because it is dropped at merge |
| `test_nfs7_tools` (all classes), `test_nfs7_chain`, `test_nfs7_stepdry` | all pass |
| `TestRealNFSMount` | **not run**: this machine has no NFS client. The kernel's option forms are checked only against the recorded mountinfo line |

Own tests, all with the fake guest of `fake_test.go` or the real service:

- **ua5, crash at every step.** Stage, publish, unpublish and unstage, with the
  driver ended at each of its 29 calls to the guest, with instant and with 2 s
  children, then repeated by a new driver. Always: no mount left, never two
  children at once, every record `unmounted`. Crashes between two record
  writes with no guest call in between are not covered.
- **ua5, window.** The same during a busy umount after a server restart: one
  recorded window, no attempt later than it allows plus one per later call.
- **3b5, stress.** A `ViewSet` with the whole volume and a writable subtree; four
  writers and a `LOOKUP ".."` loop on the subtree while the other view moves the
  file, or its directory, out and back. No write landed while the file was
  outside, and `..` never named an outside directory. The same test fails
  when the lock is removed (first in round 7) or taken after the check (round 0).

## BLOCKING

- **ua5:** none.
- **3b5:** none. Items 1 to 3 of the previous review are fixed: removing the second
  revision comparison makes `TestSubtreeRaceKnownEdges` and `TestSubtreeRaceSearch`
  write to the outside file again; removing the second `..` check fails
  `TestSubtreeRaceDotDot`.
- **qa5, pa5, 1b5, n65:** none in the merges.
- **955 wording:** none.

## NON-BLOCKING

### ua5

1. **A late page is recorded as a G8 failure.** Fix before the first G8 run.
   `finish` (`unmount.go`) sets `Done` to the time when the superblock was gone and
   `Overrun` from it. But `Overrun` is defined as "a retry window ended before the
   umount did (gate G8 fails)". Seen: server restart, first umount works at once,
   superblock gone after 28 s (the task measured 28.8 s on 7.3.4). Result:
   `Attempts:1 Done:28s Overrun:true`, logged as an error and durable. Keep the end
   of the umount and the end of the superblock apart. CSI.md rule 7 should also
   say which one it means.
2. **Two mounts of one view are possible if the host changes the port.**
   `conflicts` and `absent` compare source and port only, never `ID.Volume` and
   `ID.View`. Seen: stage 1 mounted on port P; `Stage` of the same volume and view as
   stage 2, port P+1, other target: succeeds, two mounts. A correct host does not
   do this (one stage per volume), and CSI.md defines the proof by port. But after a
   replaced host record file the node's own record is the only one that knows.
   One more comparison in `conflicts` closes it.
3. **A wrong bind of our own can get stuck.** If the staged mount vanishes between
   the check in `Publish` and the bind, the child binds the local directory. `ours`
   sees another source, so the mount counts as unknown: `Publish` and every later
   `Unmount` answer `unknown-mount`, and it stays at the pod's target. Seen.
   Nothing is served wrongly, but `doc.go` and step 5 say that such a mount is
   unmounted.
4. **Exit status 16 is not "busy".** `child.busy` takes 16 from `umount.nfs` as EBUSY. In
   nfs-utils 2.6.4 it is `EX_FILEIO`, returned for every failed `umount(2)`
   (`mount_libmount.c`, `nfsumount.c`). Seen with the fake: exit 16 with "Input/output
   error" is tried 16 times and reported as `umount-busy`. These are still normal
   umounts, so nothing is forced. The text "is busy" is enough;
   `TestOtherFailureIsNotRetried` uses status 32 only.
5. **`Stage` can undo an unfinished `Unmount`.** After an `Unmount` that gave up on a
   refused mount, a `Stage` of the same generation unmounts it, sets `failed`, and
   the next `Stage` mounts again. Seen. `PhaseUnmounting` says "never goes back". A
   caller that keeps its order does not reach this.
6. **Guards without a test.** Each works (seen, or read where marked), but removing
   it passes the package's tests:
   - `conflicts` between targets while the first mount child is blocked and not
     yet in `mountinfo`; this is what stops a second mount child;
   - `stagedFor` inside `conflicts` (stage unmounted while `Publish` runs);
   - a writable publication of a read-only stage; an empty authority;
   - device from `stat` against `mountinfo`;
   - read only: two live records for one target; an unknown stop kind; the file
     and directory sync in `save`.

Looked for and not found: `-f`, `-l` or any kill in the library; a second child of one
record; success with a copy in another namespace; a mount of another port, root
inode or option value accepted (`actimeo` and `lookupcache` are required in the
kernel's form, and a second value is refused); a turn or lock kept after a call.
A child lock lasts as long as the child or its helper, as intended.

### 3b5

1. **The order "lock, then check" has no test.** Taking the lock after `confine` in
   `checked` (`authority.go`) passes every subtree, view, claim and revoke test,
   because `TestViewSetHoldsMovesBack` starts its move only at the later OPEN. The
   code is right. With that mutant my stress test shows writes outside the view in
   the first round. Add a move that starts during the check.
2. **The reference test for a refused `..` proves nothing.** Dropping the `releaseAll` in
   `lookup` passes: `HeldReferences` and `LeakedReferences` count only what the front
   end already knows. Count FORGET commands or the service's own references.
3. **A subtree guest can slow every rename of the volume.** The search for an
   outside handle runs under the shared lock. Seen with 300 directories and four
   callers: worst RENAME 235 ms, 16 ms when quiet. It grows with the subtree. Writers
   are not starved, because a waiting RENAME goes before new readers. The Open item in
   CSI.md about a limit should name this effect.
4. **An outside handle may never get STALE.** While another view keeps creating and
   removing files in the subtree, all 200 of 200 calls with an outside handle
   answered JUKEBOX, each after up to four searches. An inside handle answered
   normally, 200 of 200. It fails closed and matches the text, but a hard mount
   repeats such a call without end.
5. Leaving RMDIR out of the lock passes the tests. I found no escape through it: an
   object below a directory keeps that directory from being removed.

No deadlock found (read): each call takes the lock once, releases it before the
deferred reference drops, and duplicates wait before they reach the lock. A call
that waits for the lock counts as admitted, so a stuck call in one view can make
`Revoke` of another return `ErrNotClosed`; that is safe, but the comment in `viewset.go`
that views are independent should say so.

### Merges

- **`CSI-records.md`:** the text is byte for byte the old section; only the heading and
  the note above it are new. All links resolve.
- **CSI.md conflicts** (`45f0e0ee`, `7aacbf83`, `bd360049`, `b85afb6c`): both sides are kept
  where they differ. The dropped lines are done by a merged task, or are said
  elsewhere. `d2517a54`, `6678aa75`, `68903132` and `e078dd98` had no conflict. The combined
  `checked`, `answer` and `NewViewSet` are right: claim first, then the lock.
- **`authority.go` comment:** the sentence after the changed one still says that a
  connection without an admitted call answers "only NULL, MOUNT and JUKEBOX". It
  can also answer `NFS3ERR_IO` (final refusal or refused claim) and an
  authentication error.
- **`authority_test.go`, `claim.go`:** the AUTH_NONE case and the Grant order are correct.
- **`53e3e1eb` (n65):** effective. Without the heartbeat refresh in `stop --restart`,
  `test_restart_under_a_tick_with_a_stale_heartbeat` fails.

### 955 wording (`0c9cc725`)

The new column agrees with `nfs6-profile.sh` and `nfs6-client.py`: no step uses `O_SYNC`,
and only `fsync` is followed by a kill. The run's `umount.err` is not in the
repository, so "is empty" is not checked here. The file holds the error text of
umounts; one ended by `timeout 20` would write none, so "collects every failed
attempt" is slightly too strong.

## Verdict

| Task | Verdict |
|---|---|
| ua5 | PASS. Items 1 to 4 need a follow-up before the node service uses the library; item 1 before any G8 run |
| 3b5 | PASS. Add the test of item 1 soon: it guards the main fix |
| qa5 | PASS (merge only) |
| pa5 | PASS (merge only) |
| 1b5 | PASS (merge only) |
| n65 | PASS (merge and `53e3e1eb`) |
| 955 wording | PASS |
