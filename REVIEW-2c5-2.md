# Review of the 2c5 merge (round 3): origin/2c5-merge at ac731bbe

**What:** independent look at how `2c5` was merged with `vb5`, `q65`, `0c5` and
`j65`. **When to read:** before `2c5-merge` goes to main. **Sections:** card;
the seven clashes; attacks; tests against undone parts; the 5,777 files; what
was not checked. Report only: no product file changed.

```text
Review round 3 for 2c5 (merge with vb5, q65, 0c5, j65)
Checks run (ac731bbe): see "Checks"
BLOCKING: none
NON-BLOCKING: N1 to N4 below
Verdict: PASS
```

## Checks

| Check | Result |
|---|---|
| `go build ./...`, `go vet ./...` | ok |
| `golangci-lint`, new since `cd4acf33` | 0 issues; one S1040 in `reopen_budget_test.go:488` and seven errcheck in nfsfront tests are on main already |
| `internal/fsservice`, full | ok |
| `internal/daemoncli`, full | ok (93 s) |
| `nfsfront`, `journal`, `fsapi`, `nfsbudget`, `csirecord`, `admin` | ok |
| `storage/storagecrash`, full | ok (447 s) |
| `-race`: refusals, blocked stops, reservations, removes at every limit, trimmed sets | ok (238 s) |
| `check_doc_size.py` | ok |
| `doc_index.py check` | only complains about this report file |
| the card's `crap-check.sh` | not on this machine |

## The seven clashes

1. **A refused create gives back the file, then the ID.** Right. One closure,
   `refused` (`mutation.go:49`), serves all three refusals before the first
   append: planning, `laterFrames`, the journal tier. After the first append
   every failure blocks, and then neither call does anything.
   The order does not matter for the result: with the two calls swapped every
   test passes, because `forgetIDs` spares an ID whose file is held and
   `forgetReservation` drops it afterwards.
2. **An unlink that fails keeps the ID.** Right. `s.reserved` still holds the
   operation, so `unused` leaves it (`opids.go:50`). The next start reads the
   file and takes the ID and the identity again. With Trim on, an identity that
   was already applied leaves `s.allocations` although its file stays; `reserve`
   then finds it in the catalog. That is as the spec says.
3. **An error of `laterFrames`.** Same path, right by reading. No input I know
   reaches it, and no test does (N1).
4. **The tier table without reservation files.** Right. `admitJournal` counts
   frames, bytes, segments and receipts only; the file count is checked in
   `reserve`. The new paragraph under the table says so.
5. **The test case `reservations`.** Still a real test: files that cannot be
   removed fill the cap of 20, creates stop, every name can still go, and a start
   that can remove files makes room. `wear()` with 700 rounds is above the cap of
   400, so a refusal that kept a file would show (it does, see below).
6. **0c5 needed no change.** Right. Files of `internal/storage`, the segment
   writer and `cleanEnd` are the same as before the merge. A skipped reclaim and
   a refusal append nothing, so the writer's end stays the last selected frame.
7. **3,584 and 2,867.** Measured again on this head with
   `TestSmallCreateBudget`. It logs the refused file too, so subtract one:

   | Files made before `NO_SPACE` | Text | This run |
   |---|---|---|
   | create | 4,095 | 4,095 |
   | create, write | 3,584 | 3,584 |
   | create, remove | 2,867 | 2,867 |
   | create, write, remove | 2,389 | 2,389 |
   | create, remove, Trim on | over 6,000 | 6,000, stopped |
   | create, write, remove, Trim on | not fixed | 2,813 |

   "About 2,860" in the guest path agrees.

## Attacks

A random model of small volumes, one limit each (operations, frames, replay
bytes, segment bytes, segments, reservations with a cap of 12). It fills,
removes, stops, crashes and starts again. New for this round:

- every second seed hands an ID of a refused command **out again**, so an ID
  given back too early meets whatever still names it;
- unlinks of reservation files fail at 0, 10, 60 or 100 percent, and a quarter
  of the starts fail their directory sync;
- cuts fall on journal steps and, in the other seeds, also inside `reserve` and
  the unlink (a run with both together passed too);
- at each stop and start: every file on disk is held, its ID and identity are
  taken, every retained frame's ID is taken, no ID is in two operations, and the
  live catalog totals and frame count equal a recount. With Trim on the ID set
  must be exactly what a restart builds, and a blocked stop must keep the guard.

| Run | Volumes | Starts after a cut | Result |
|---|---|---|---|
| Trim off, power cuts that lose unsynced data | 90 | 824 | all pass |
| Trim off, handed-out IDs and cuts in `reserve` together | 30 | 328 | all pass |
| Trim on, journal faults, then a normal Close | 72 | 864 | all pass |

No start was refused, no name was lost, no release was refused, nothing
blocked by itself. Controls: with the sparing in `forgetIDs` undone the same
model fails in five of the six cases within seconds.

- **ID against a file a crash brings back.** Safe. The file is a leftover that
  the start removes, also when the ID has been used by a journaled frame since.
  One combination would refuse the start (`Stale`, `reservation.go:89`): the
  *same* ID drawn again for a create, with a cut between its new file and the
  directory sync. That needs a repeat of 122 random bits. By reading only.
- **Guard with owed frames.** Owed frames are only counted, never written, so
  they do not move the end. In one of 72 volumes a clean stop kept the guard:
  after a crash the journal ended at frame 524, the last selected frame was 522,
  and nothing had been written since. That is 0c5's rule and the safe side; the
  next start served.

Two failures on the way were faults of my model, not of the product (an ID handed
out twice; an ID equal to the fixture's first segment). All runs in the table are
from after both fixes. With Trim on, few commands are refused outside the
`reservations` case, so nearly all IDs handed out again there come from it.

## Tests against undone parts

| Undone | Noticed by |
|---|---|
| refusal gives the file back | `TestRefusedCreatesKeepNothing`, `TestRefusalsLeaveACleanEnd`, `TestRemoveAtEveryLimit`, `TestRefusedCreateReleasesReservation` |
| refusal gives the ID back | `TestRefusalsWithoutAFileKeepNoID` |
| a held file keeps its ID | `TestRefusedCreatesKeepNothing/*/unlink-fails=true` |
| giving back when planning refuses | five tests |
| giving back when the tier refuses | three tests |
| both checks of `cleanEnd` | `TestBlockedNamespaceStopKeepsGuard` and three of 0c5's |
| giving back on an error of `laterFrames` | nothing (N1) |

## The 5,777 files

Asked by the author; not a fault of the counters and not caused by `2c5`.
The store also starts a commit when its layer is **60 seconds old**
(`internal/storage/committer.go:36,48,53`), and old receipts leave only with a
later commit. So a slower run gets more commits, drops receipts earlier and takes
more files. I ran the same loop with the default sizes and only added pauses:

| Pauses of 61 s before file | Files before `NO_SPACE` |
|---|---|
| none | 2,813 |
| 600, 1200, 1800, 2400 | 4,719 |
| 2000, 2300, 2600 | 4,930 |

Without pauses a commit comes every 585 files, and the receipts reach 7/8 of
16,384 before the next one drops any. In all three the start after it, which
recounts the catalog, succeeded and a create worked again. The same loop with small
sizes (3,000 files, 72 recounts, 436 trims) had no refusal and no difference
between live counters and recount.

## NON-BLOCKING

- **N1.** No test holds the third `refused()` (`mutation.go:77`). Either say so in
  a comment, as `unused` does for its state check, or leave it.
- **N2.** `docs/NFS11-result.md:185` says "probably the receipts, before the first
  trim", and lines 189-191 leave the cause of 5,777 open. It is the receipts, but
  after two trims: they lag behind by two commits. The cause is the 60 s rule
  above.
- **N3.** `docs/NFS11-result.md:187-189` gives one reason for both lower rows. The
  1,024 held references explain create and write (256 files, 4 receipts each).
  In create and remove the removed files hold none; that row lost one file only.
- **N4.** With Trim on and default sizes a fast client can still fill the receipts
  at about 2,800 small files, and only a restart was seen to help. Older than
  `2c5`; worth a line where Trim is offered as the way out
  (`docs/NFS-guest-path.md`, "or Trim on").

## Not checked

- Power cuts that lose unsynced data with Trim on: the model needs a real
  directory there. Only `storagecrash` covers kills with Trim on.
- An old binary, the lab, and the CSI supervisor code that came from main.
- The task's annotations: I have only the repository.
