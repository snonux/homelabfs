# Review 2c5: removes on a full volume

- What: durability review of task 2c5 (journal reserves so that removes work on
  a full volume), base main 47494423. Report only.
- Read when: fixing or merging 2c5, or merging it with vb5 or 0c5.
- Sections: round 1 (5c6985e1 and 02afe12), round 2 (9fd0cbd), then the
  evidence: limits, IDs, Unreferenced, old volumes, Trim, merges, mutants.

**The property holds.** I found no frame journaled past a limit that a reopen
enforces, and no full volume that failed to start because of one. What blocks
is one missing statement about older binaries and one missing annotation.

## Round 1

```text
Review round 1 for 2c5 (5c6985e1, then 02afe12)
Checks run: on 02afe12: go build ./... ok; go vet ok; go test fsservice ok
  (all but my B1 probe), nfsfront, fsapi, nfsbudget, daemoncli ok,
  storagecrash ok (443 s); -race on the remove, reopen, Unreferenced and Trim
  tests of fsservice ok. golangci-lint (new since base, on 5c6985e1): nothing
  in the author's files. crap-check.sh: NOT AVAILABLE here (path missing).
BLOCKING: B1, B2, B3 (below)
NON-BLOCKING: N1-N10 (below)
Verdict: BLOCKED
```

### B1. A file with more than 4096 released pins can never be removed

FIXED in 9fd0cbd (round 2). `internal/fsservice/journal_budget.go:208-217`
(`laterFrames`), called by `mutate` before the commit. The unlink encodes the
future `Reclaim` to learn its size. That frame cites every release of the
object and an array holds 4096, so the encoding error refused the unlink.

How to see it: create a file, 4100 times Lookup and Forget, then Unlink.

```text
base:              unlink 1: IO; lookup afterwards: NOT_FOUND
5c6985e1, 02afe12: unlink 1: IO; lookup afterwards: OK (every later unlink too)
9fd0cbd:           unlink 1: OK; lookup afterwards: NOT_FOUND
```

### B2. A volume the new code leaves behind may not start with the old binary, and no doc says so

2c5, `docs/spec/Durability/02-journal-verification-and-limits.md:228-233`. OPEN.

An orphan with more than 4096 released pins makes the base binary refuse to
start: its start sweep tries the reclaim and fails. The new code answers that
unlink with OK, leaves that orphan and opens the volume. After going back to
the old binary the same volume does not open.

How to see it: on 47494423, make the file of B1, unlink it, close, start again:

```text
unlink: IO
START REFUSED: journal format 2: array count
```

I ran this with a volume written by the base. The new code journals the same
frames for it (pins, releases, the unlink, no reclaim); I did not run the
new-to-old pair for this case. An orphan whose reclaim is larger than a segment
probably behaves the same; not tried.

That the old binary fails is older than 2c5, and 9fd0cbd cures it for new
binaries. The assignment asks that such a volume starts with the old binary
**or that the docs say so**. Fix: one sentence in that list item. All other
full volumes I tried do start with the old binary (see "Old volumes").

### B3. No `Red first:` annotation on the task (card rule 5)

OPEN. The task record has only the cloud worker annotation. The tests exist and
I confirmed the main one: `TestRemoveOnVolumeFullOfEmptyFiles`, copied
unchanged to 47494423, fails there (after the restart, LOOKUP answers 28). So
this is one line on the task, not missing work:
`Red first: TestRemoveOnVolumeFullOfEmptyFiles (nfsfront), TestRemoveObjectWithMoreReleasesThanAReclaimCites (fsservice)`.

### The questions on 02afe12 (Trim on: unlink answered IO)

I traced the fault independently and found the same cause: `syncWindow`
(`trim.go:257-268`) compacts `s.releases[id]` in place, between the first
encoding in `laterFrames` and the second one in `owed`.

- **Is the copy enough?** Yes. It is taken before anything can compact the
  list, on the worker that does the compacting. After a trim the charged size
  can only be too large.
- **Does another planned or owed frame share memory with live state?** No. Pins
  and releases are built from IDs and integers. `s.selection.Through` and the
  retention reference are copied as values. `s.orphans` holds sizes only.
  `retirementRequest` copies the list before the real reclaim. `trim.go:258` is
  the only in-place edit of a list that a frame cites.
- **Is there a test that fails without it?** Yes, but only in the crash
  harness. With the copy undone `TestTrimBoundsJournalAndRestart`,
  `TestCrashSeeds` and `TestCrashSeedsFreeCommitter` fail.
  `TestLayoutOptionalRedoBucket`, which the commit also names, PASSED in my one
  run without the copy, so do not rely on it. No fsservice test fails; see N1.

### NON-BLOCKING

- **N1.** Add a small fsservice test for the copy: Trim on, a file with several
  releases, a trim that drops some of them, unlink. Today only suites that run
  for minutes catch it, and they were not run before 5c6985e1 was pushed.
- **N2.** Parts of the change that no test holds (undone, everything still
  passes): the rotation margin in `within`, the new segment tiers (`max(3,...)`,
  `n - 2`), the `largest` packing allowance, the `Serving` check in `unused`,
  and in the NFS front end not keeping a reference that was never taken, and
  `learnName` returning the ID. My model and a sweep of the limits in small
  steps do not tell the first three apart either. They look right and only make
  admission stricter; either test them or say that they are extra caution.
- **N3.** Old volumes, not in the docs: a volume whose reads used the old
  service tier up to the limit starts, but allows 0 removes. The "at least 256
  removes" of `docs/NFS-guest-path.md` holds for volumes filled by the new code.
- **N4.** Truncate to smaller shares the removing tier, so truncates can use up
  the 256 removes. Say so next to the number.
- **N5.** `NO_SPACE` for a LOOKUP also comes from a full queue or from
  `Limits.Lookups` and `Limits.Pins`, so the unreferenced fallback also runs on
  volumes that are not full. Harmless: such a handle turns STALE on unlink. The
  comment and the docs name only the full volume.
- **N6.** `newLifetime`: if the second `newUUID` (the pin) fails, the first ID is
  not given back. It leaks one ID of the allowance.
- **N7.** With Trim on, a reclaim judged too large when planned may fit after a
  trim. It is then journaled without having been charged. It still passes the
  limit check, so no start is at risk; it can take one frame from the share.
- **N8.** An orphan of B1 keeps its space for good with Trim off, and the admin
  socket does not list orphans (the author says so). Worth a follow-up task: an
  NFS client can cause it with about 4,100 opens of one file, each after the
  front end dropped its reference.
- **N9.** An old fault, NOT from 2c5 (same result on the base): with Trim on, a
  journal step that fails (an injected error in a commit), then a normal Close,
  makes the next start refuse in 3 of 8 cut points: "U1: floored epoch 163 has
  a suffix of 1 frames that an older binary left". It needs its own task before
  Trim is turned on anywhere. Test: 200 writes, fail journal failpoint hit 4, 5
  or 6 of a setattr, Close, start again.
- **N10.** The merge notes below.

## Round 2: the B1 fix

```text
Review round 2 for 2c5 (9fd0cbd)
Checks run: go vet ok; golangci-lint 0 issues; go test fsservice and
  journal/... ok; go test storagecrash ok; -race on the new and the remove
  tests ok; my B1 probe and my limit sweep ok.
BLOCKING: B2, B3 (both open, above) | B1 is fixed
NON-BLOCKING: N7, N8
Verdict: BLOCKED
```

- The fix is right: the unlink no longer depends on whether a reclaim can be
  written, nothing is owed for such an object, and the reclaim is skipped at
  the unlink, the explicit sweep and the start sweep alike.
- `reclaimSize` is a little stricter than the writer (it asks for two SEALs and
  512 bytes; the writer needs one SEAL and an OPEN). An error is on the safe
  side: an orphan instead of a refused append that would block the service.
- `unused(op)` in `reapObject` is safe: that ID was never journaled.
- The new tests cover unlink, rmdir and rename over the file, serving and
  restarted, Trim off and on, and the small segment. The first was red before
  the fix (my own probe of the same case was red too).
- storagecrash, the whole suite: ok (416 s).
- Random model, Trim off, 60 seeds for each of the five limits: ok, 2,022
  starts after a cut inside a commit, none refused.
- Not run on 9fd0cbd: nfsfront and daemoncli (ok on 02afe12; the fix does not
  touch them).

## Evidence

### 1. The limits

Random model over fsservice: small limits, create, mkdir, write, setattr,
rename, lookup, open, forget, release, truncate, unlink, rmdir; clean stops;
crashes that drop unsynced data; cuts at a random step inside a commit (also in
the last frame); up to four crashes in a row at the limit; then fill, wear out
setattrs and pins, remove until refused, and start four more times.

- 5c6985e1, Trim off: five limits (operations, frames, bytes, segment bytes,
  segments), 60 seeds each, about 2,000 starts after a cut inside a commit. No
  start refused, no owed release refused, no block, no acknowledged name lost.
- Sweep: 40 limits in small steps for each of four limits, fill, remove, start:
  no start refused.
- **Pins left by a crash** are not counted, as the author says. That cannot make
  a start need more than the limit: a start appends only reclaims, those pass
  the limit check, and the local policy answers Busy for an object with such a
  pin. They only mean fewer reclaims.
- **Concurrent commands:** one worker admits and appends, under `sourceCut`.
- **Default sizes over NFS:** 256 removes after the restart, as stated. In the
  small models the number can be 0 when earlier removes already used the share.

### 2. IDs of refused effects

I found no way to forget an ID that reached the disk. `unused` works only while
the service is Serving; every failure after the first append, or after a
reservation file was started, sets Blocked first. A create keeps its ID because
its reservation file cites it.

### 3. Unreferenced lookup

Permissions are checked before it runs. The attributes come from the same plan
as for a normal lookup. Object IDs are random and never reused, so an old handle
turns STALE and never names another file. It is refused for other operations and
with controlled views. The open cache keeps nothing for it.

### 4. Old volumes

Small limits, all five limits:

| Volume | Started by | Starts | Removes |
|---|---|---|---|
| filled by the new code | old binary | yes, all five | 0 |
| filled by the old code | new binary | yes, all five | 20 / 17 / 10 / 10 / 4 |
| old, reads used the limit | new binary | yes, all five | 0 |

Removes are for operations, frames, bytes, segment bytes and segments. The
exception to the first row is B2.

### 5. Trim on

- Kills inside a commit: storagecrash passes on 02afe12 (it failed on 5c6985e1
  and passed on the base).
- Random model with Trim and Reuse on, 02afe12's code, five limits, 3 seeds
  each, 108 to 524 trims a run: every start succeeded, no name lost.
- NOT covered: a power cut that loses unsynced data with Trim on. The simulator
  has no host path for the kept index, so this model ran on real files with
  stops only. Injected journal errors gave N9.

### 6. Trial merges (5c6985e1; nothing pushed)

**origin/vb5-q65-merge** conflicts in `mutation.go` (`mutate`) and `service.go`
(the constructor: `orphans` and `reserved`). Clashes in meaning:

- The error return of `laterFrames` must also give the reservation back
  (`s.released(ctx, reserved, false)`), or a refused create leaks its file.
- Keep the `len(p.created) == 0` guard on `unused`: a reservation file whose
  removal failed still cites the ID.
- When `reserve` gets NO_SPACE both are needed: `unused(op)` and vb5's own
  bookkeeping. With vb5 and Trim on, `unused` has nothing to do there.
- **`TestRemoveAtEveryLimit/reservations` fails** after the merge, serving and
  restarted (588 files, 167 removes, 423 left). vb5 gives reservations back, so
  the case fills the history and no longer the reservations. Rewrite the case.
- The comment "a creation's reservation file cites it" and the gap "refused
  creates still keep reservation files" are then out of date.

**origin/0c5-guard-on-blocked-close** merges cleanly; fsservice, segment and
storage pass. storagecrash failed there with the IO fault of 5c6985e1. I did
not repeat this merge on 02afe12 or later, nor run 0c5 alone: run storagecrash
again when merging.

### 7. Do the tests fail when a part is undone?

- Yes: charging `later`; owed pins; owed orphans; forgetting an orphan after
  its reclaim; the removing tier for unlink; for truncate to smaller; the
  freeing tier for setattr; the pin tier; `unused`; the NFS fallback; the copy
  of 02afe12 (crash harness only).
- No: the six parts in N2.

My model, sweep and probes are not committed (report only).

Verdict: BLOCKED

Open: B2 (one sentence in Durability part 2) and B3 (one annotation). With both
done I have no blocking finding left on 9fd0cbd.
