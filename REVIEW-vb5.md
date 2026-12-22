# Review of vb5 (removal of reservation files), round 1

Review round 1 for vb5

- Reviewed: `a8c5a2a2`, `59b0cecf`, `e62d0284` on `5b210cd8` (m65, not judged here).
- Machine: cloud container, 4 cores, Linux. No lab host, FreeBSD, ZFS or real
  power cut.
- "Probe" means a test I wrote for this review and did not commit.

The claim holds. I found no crash point where an acknowledged create is lost
or an object appears twice, and the limit of 4,096 creates in a volume's life
is gone.

## Checks run

| Check | Result |
|---|---|
| `go build ./...`; `go vet` on the changed packages | ok |
| `go test -race ./internal/fsservice` | ok, 851 s |
| storage, failpoint, daemoncli, fuseadapter, guestbridge, sim, apply, journal, nfsbudget, normalnode | ok |
| `go test ./internal/nfsfront/...` | ok, 88 s |
| `storagecrash`: `TestCrashCoverage` | ok, 37 s |
| `storagecrash`: all other tests | ok |
| Red first: `TestCreatesPastReservationLimit` on `a8c5a2a2` | fails in all 4 cases, passes on the branch |
| `golangci-lint` on fsservice, storage, failpoint, nfsfront | 9 findings, none in lines vb5 changed |
| `check_doc_size.py --base 5b210cd8`, `check_links.py --live` | ok |
| `doc_index.py check` | fails only for this file, which is dropped at the merge |

Five mutants, each killed by at least one of the branch's tests: no
`Allocated` check in `reserve`; removal with a Protocol; removal while
blocked; start without the directory sync; unlink before the journal write.

Probes:

| Probe | Result |
|---|---|
| Power cut at 10 journal points, 1st to 3rd hit, unsynced data lost or kept, Reuse on and off; 120 cases, 3 rounds each, index rebuilt at each start | every acknowledged create back once with its own identity, no file left |
| Cuts with the index kept, Reuse and Trim on, creates and removes; 132 cases, 335 cuts, 209 starts on a trimmed journal | no create lost or doubled in the 131 cases that finished; 1 case ended at a start refused by the m65 fault below |
| 1,000 creates at a limit of 50, 7 restarts, Trim off and on | ok |
| Default NFS budget, Trim on (1 MiB interval), 8,600 create+remove, 5 restarts | ok, 2.1 times the old limit, 0 files left |
| Old volume with 4,096 files | opens in 106 ms against 83 ms with none; all removed; creates work |
| Trial merge with q65 | see N1 |

## Answers

- **Unsynced unlink that comes back, unsynced directory:** harmless. The next
  start removes the file. Its identity is in the journal or the catalog by
  then, or was never used.
- **Journal tail lost or torn after the unlink:** cannot lose the identity.
  The unlink comes after the COMMIT is synced and applied. At a start,
  `NewWriter` syncs the open segment before the first unlink.
- **Index lost and rebuilt:** without Trim, the replay from the first frame
  names every identity. With Trim, a lost index refuses the start, as before.
- **Refused create, failed unlink:** a refused create's file is removed and its
  identity freed. After a failed unlink the create still succeeds and the file
  counts against the limit until the next start.
- **Two creates in flight:** not possible, one worker runs them in turn.
- **Identity issued twice or reused after retirement:** `reserve` asks
  `Store.Allocated`, which knows live and retired objects. Forced redraws were
  refused with Trim off and on.
- **Repeated or late command:** no client command carries an operation ID. A
  retry is a new create, answered by name.
- **Profiles with a Protocol:** files stay. Two small differences: the limit now
  counts files only, not the root or journal allocations, and `Allocated` is
  asked as well.
- **Downgrade:** the old binary opens the volume and leaves files again. See N4.
  Judged by reading, not run.
- **Cost:** one unlink per create, about 0.16 ms here, no extra fsync. The
  directory sync per create existed before. A start costs one unlink per file
  and one directory sync, at most 4,096 files.

## Next lifetime limits of a small NFS volume

1. **Trim off, as `nfs-serve` runs today: operation receipts.** 14,336 for
   growing commands, never freed, not by a restart either. The branch's
   evidence test gave me 3,840 create+write, 2,868 create+remove or 2,389
   create+write+remove.
2. **4,096 live objects.** Plain creates stop at 4,095.
3. **Journal bytes with Trim off:** 7/8 of 256 MiB, counting every byte ever
   written. Larger files reach this first.
4. **Trim on:** receipts can still run out before the first trim (2,813
   create+write+remove at default sizes); a restart helped. After that,
   retired descriptors and removed names grow without a limit, in disk and in
   start time.

These match the "since vb5" numbers in the docs. I did not measure the
"before" column again.

## BLOCKING

none

## Found on the way, not from vb5: needs its own task (m65)

**With Trim on, a failed journal sync followed by a normal stop can leave a
volume that never starts again.** `Service.Close`
(`internal/fsservice/service.go:240-250`) tells the store that the journal ends
at the last *selected* frame. If the service is blocked because a write's
MUTATION and COMMIT reached the file and their sync then failed, a frame lies
after that point. The clean stop then deletes the S6b guard, and the next start
sees a frame without a guard and refuses:

    U1: floored epoch 56 has a suffix of 1 frames that an older binary left

- How to see it: Trim on, 1 KiB interval, 4 KiB segments, 40 to 177 one-byte
  writes, an error at the segment point `before-sync`, `Close` (returns no
  error), start. 4 of 8 volumes refused.
- Same result, 4 of 8, on `5b210cd8`, so vb5 did not cause it. No reservation
  file takes part.
- The data is still on disk, but a trimmed journal cannot be replayed from the
  start, so the volume stays down. It must be fixed before Trim is used outside
  tests. Likely fix: keep the guard when the service is blocked.

## NON-BLOCKING

- **N1, merge with q65.** `internal/fsservice/reservation.go` conflicts.
  `types.go` merges without a conflict but does not compile: both branches
  declare `Service.reserved` with different types. The merge must also make
  `reservedID` store `reservation{id: id}`, make `forgetIDs` test for presence
  in the map, and make `TestTrimDropsOperationIDs` expect 0 reservations. With
  that done in a local trial, the selected `fsservice` tests, both tasks'
  included, and all of `internal/apply` passed. The vb5 spec text describes
  the same merge.
- **N2, a start now depends on the unlink.** If one unlink or the directory
  sync fails (`EIO`, full pool), `releaseReservations` refuses the start.
  Before vb5 those files did not stop a start. Consider logging and serving
  instead: a file that stays only counts against the limit.
- **N3, IDs of creates refused at the reservation limit** stay in `s.ids` until
  a restart. q65 fixes this when Trim is on.
- **N4, the downgrade is not documented.** An old binary counts allocations
  from the journal, so a volume with 4,096 or more creates in its retained
  journal opens but refuses new creates. With Trim it also does not know the
  trimmed identities, so only the 122 random bits prevent reuse.
- **N5, a create refused for a full journal** still pays the two syncs of
  `reserve`. Not new.

## Not checked

FreeBSD and ZFS, a real power cut, index damage from a cut (the simulator has
no index, so my kept-index probe held it on real files), the CRAP score (script
not available here), the race detector outside `fsservice`.

## Verdict of round 1

PASS

# Round 2

Review round 2 for vb5

- Reviewed: `origin/vb5-q65-merge` at `b774c6ba`: merges `268e3f12` (q65) and
  `398d587c` (vb5), fix `20da3f8e`, docs `ef664eb3` and `b774c6ba`.
- Only the points asked for. Same container, no lab host.

## Answers

**Was the merge resolved as N1 says, with nothing lost? Yes.**
- The merged parents are the reviewed tips, `d1d9bf51` and `e62d0284`.
- I replayed both merges and compared them with what was committed. q65: no
  conflict, only `REPORT-q65.md` is dropped. vb5: exactly N1's changes, plus
  one line in q65's `restartSet` test helper and the spec paragraph on q65,
  which is true of the merged code.
- No test of either task was removed or weakened by the merges.
- The two tasks work together. After 1,000 creates with Trim on, the ID set
  holds 14 entries; vb5 alone held 127.

**Can `20da3f8e` free or reuse an identity whose file stays? No.**
- An identity is dropped only after its unlink and the directory sync both
  succeeded in the same start. A kept one stays in `allocations`, `ids` and
  `reserved`, and a trim spares its operation.
- With Trim on, a create whose unlink failed does leave `allocations`, as
  before this fix. The catalog names it and `reserve` asks the catalog.
- One limit of the promise is N7 below; it does not lose or double anything.

**Can it count one twice? No.** A start sets the count to the number of kept
files, and each later create adds at most one, for its own file. In my probe
the count equalled the set after every command.

**Can it hide a disk that is really broken? Not from the data path.** The
journal is still synced before the first unlink and refuses the start when that
fails. If the reservation directory cannot be synced, the first create blocks
the service, as before. But the operator sees too little of it: N6.

**Can the limit be passed? No.** `reserve` refuses at the limit, kept files
included. A start accepts one file more, and one is enough: `reserve` syncs the
directory each time, so at most one unlink is unproven when the next file
appears. A start that finds limit + 1 files and can remove none serves, and
refuses creates. With a Protocol the old limit stays.

**Are the two doc changes true? Yes**, with one number to correct (N8).
- `ef664eb3`: the table and the causes match `REVIEW-q65.md` and the code
  (trigger sizes, 60 s). I did not measure the table again.
- `b774c6ba`: matches the code before vb5.

## Checks run on `b774c6ba`

| Check | Result |
|---|---|
| `go build ./...`; `go vet` on fsservice, failpoint, apply, storage | ok |
| `go test -race ./internal/fsservice` | ok |
| apply, storage, failpoint, daemoncli, nfsfront, nfsbudget, sim, fuseadapter | ok |
| `storagecrash`, whole package | ok, 453 s |
| `check_links.py --live`, `check_doc_size.py --base 3c0fc83c`, `doc_index.py check` | ok |
| Mutant: a failed directory sync frees the identities | killed by 2 tests |
| New probe: unlinks and directory syncs of the reservation directory fail at random, 64 seeds, 576 starts (382 with kept files), about two in three after a power cut, limit 6, 2,515 creates, 504 repeated identities drawn on purpose; Trim off | no start refused, no identity given twice, no acknowledged file lost, never more files than counted |
| Round 1 probes (boundaries, kept index, 4,096 old files, many lifetimes) | same results as in round 1 |

The kept-index probe again ended one case of 132 at the m65 "U1" refusal, and
its reproducer again refused 4 of 8 volumes. That fault is still open and still
needs its own task before Trim goes on.

My random probe never produced limit + 1 files, because the simulator does not
keep an unsynced name while it drops an unsynced unlink. That case rests on the
argument above and on the branch's `TestStartWithOneFileOverTheLimit`.

## BLOCKING

none

## NON-BLOCKING

- **N6, `KeptReservations` does not reach the operator.** It is in
  `fsservice.Status`, but `volumeStatus` (`internal/daemoncli/admin.go:83`)
  does not copy it, so the admin status does not show it. The log line is the
  only sign, until creates get `NO_SPACE`. Add the field to the admin status,
  or let the spec say that only the log shows it.
- **N7, a restart without a power cut forgets a failed directory sync.** The
  spec says the identities stay taken "until a later start removes it". After
  a failed sync the names are already gone from the running system, so a
  second start sees no files, counts 0 and does not sync. The unlinks are
  still unproven. A later power cut may bring the files back, and the next
  start then removes them; journaled identities are in the journal or
  catalog, the others were never used. The start could be refused only if a
  full set of 4,096 came back together with two newer files, on a disk that
  loses a failed sync for good. Not new: before `20da3f8e` the second start
  saw the same empty directory. One sentence in the spec is enough.
- **N8, `docs/spec/Durability/02-journal-verification-and-limits.md`,
  Downgrade.** With Trim off the older binary refuses from 4,095 creations on,
  not 4,096, because it counts the root too, as the paragraph itself says. My
  N4 had the same slip. The statement is true, but the threshold is one lower.

## Not checked

FreeBSD and ZFS, a real power cut, an old binary run on a new volume, the race
detector outside `fsservice`, `golangci-lint` on the merged branch.

## Verdict

PASS
