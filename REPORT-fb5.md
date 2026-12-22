# REPORT fb5: checkpoint producer, slices 1 to 3, with the review's fixes

> **Summary.** What the branch holds after REVIEW-fb5-2.md: the producer (archive,
> baseline, capture at A), the merge of `fb5-slice1-fix`, and the fixes of N1 to N4,
> N8 to N11 and N13. Everything is off by default and unwired. Drop this commit at
> the merge. Sections: commits, findings, deviations, proof, decisions, open.

- **Branch:** `claude/fb5-checkpoint-producer`
- **Host:** `uname -n` = `vm`

## Commits, in review order

| Commit | Content | Reviewed |
| --- | --- | --- |
| `48814c6a` | merge of 9b5 | |
| `a33263d4`, `441c515d`, `8543630a`, `255d0990` | store and archive, baseline, capture, stop on a promise | REVIEW-fb5-2: PASS |
| `6042759c`, `a3666450` | first merge of `fb5-slice1-fix`; a capture names the promise that interrupted it | **no** |
| `894f70cc` | merge of `fb5-slice1-fix` at `702df860`, with main `2979fa3a` | **no** |
| `952ce066` | N8, N10 (lost `CURRENT`), N11 | **no** |
| `c45147c1` | N9, N11 | **no** |
| `851d18c7` | N1, N2 (text), N3, N4 (text), N13, N11; `Checkpoints` needs `Promises` | **no** |
| `da018864` | a race in a test's own counter | **no** |

## Findings

| | What changed | Seen red |
| --- | --- | --- |
| N1 | With admission closed the loop only takes K, the end of A's stream and the view's state, all from memory. It reads A's stream afterwards. A timer opens admission `Drain` (2 s) after the hold, whatever hangs. | `read origin-v3/.../s00000000000000000001.hfsn with the gate closed` |
| N2 | Spec, "Not done" 7: three options, recommendation below. | text |
| N3 | `Close` cancels the barrier's capture too, waits for it and refuses later ones. | `Close` returned over the capture; the test then hung |
| N4 | The spec says that the short closed time is the loop's only; the barrier's capture does everything with admission closed, bounded by its context. | text |
| N8 | `VerifyArchive(stream, from, through)`, in the store and in `RetentionLease`. A `from` below the chain's anchor is refused. | `frames 1 to 6 of a chain from 4: <nil>` |
| N9 | `Baseline.Restore` takes the baseline's view generation. | `checkpoint_test.go:91: STALE` |
| N10 | The open that creates a store writes a `CURRENT` that names nothing before any other file. A missing one beside a manifest or an artifact is `ErrCorrupt`. | `file 0: <nil>` |
| N11 | A test for each guard the review names. | see below |
| N13 | No mutex is held over the open of the store. | `the observation waits for the disk` |

## Deviations and additions

- **N1 goes further than asked**: not even the tail is read with admission closed.
  Frames below the noted end never change and the lease excludes a trim, so the
  whole read can come after the gate opened.
- **N8 after an interrupted trim.** The pass must not give the first whole
  instance as `from`: with only a partly unlinked one left, the range would be
  empty (`frames 7 to 6`, seen red). It gives the end of that instance, so the
  archive that holds it is read. The old call without `from` covered this.
- **`Checkpoints` needs `Promises`**, for the reason `Retention` does: without the
  floor a capture on a hung disk keeps a closed authority permitted.
  `CheckpointObservation.ChangesWaiting` shows changes that wait.
- **An existing store without `CURRENT`** that an earlier commit of this branch
  created and never published to is refused now. Only tests had such stores.

## Proof

| Check | Result |
| --- | --- |
| `go test -race`, changed packages and all importers with tests (57) | all passed. The first run, at `851d18c7`, reported one race, in the counter of the new test `TestCheckpointAdmissionBound`; fixed in `da018864`, then `normalnode` ran again in full. The other 56 ran at `851d18c7`; only that test file changed since. |
| `go build ./...`, linux and `GOOS=freebsd` | passed |
| `go vet`: normalnode, checkpoint, logicalview, journal, daemoncli | passed |
| `golangci-lint run`: normalnode, checkpoint, logicalview, journal | 0 issues |
| `doc_index.py check`, `check_doc_size.py --base origin/main`, `check_links.py --live`, `check_readme_size.py` | OK at `da018864`'s docs. With this report `doc_index.py` fails, only because the report has no index line; it goes away when this commit is dropped. |

Mutants: 26 guards of the fixes and of N11 broken one at a time. 25 are caught
(one through a test that hangs until its limit). The other, `from == 0`, was
redundant and is removed. Of the 25, three mutants did not compile at
first and one needed a new test; all four were caught when run again.

## Decisions

- N2, recommended default: **a new submission waits at admission for the
  producer's own hold**, which `Drain` bounds, and gets `BUSY` only after that or when
  a barrier or an install holds the gate. Not built; the producer stays unwired
  until this is decided.
- An `Install` still waits for a capture whose disk hangs. `ChangesWaiting` shows it.
- The restore helper overrides the caller's generation silently, as its comment
  says; the verifier still decides about the baseline.

## Open: remaining slices

1. **Slice 4, the survey.** Each category needs a real source. The authority lease
   alone does not close the window between the barrier's `CUT` and `SetPins`: the
   barrier must hold it through `SetPins`, or the survey takes the pin table with
   the log. `Pins` is not reliable before bb5.
2. **Slice 5, the real `RetentionLeaser`** over the store, with the end-to-end run of
   the retention loop. The tests use the real trim and `VerifyArchive`, not the loop.
3. **Wiring** in `replication-serve`, after bb5: a key (off by default), rolling
   journals, inventory, promise, and the decision on N2.
4. **Transport** of checkpoints to the other creators.
5. **First checkpoint after a transition**: `closure.Capture` starts at the
   predecessor's K + 1, where the verifier wants 1. It refuses today.
6. **Cleanup** of superseded checkpoints, failed attempts (N12) and temporary files.
7. Not asked for and still open from the review: N5 (more than 4096 new slots), N6
   (a copy rebuilt with other instance bounds), N7 (repair of a damaged archive
   artifact), and N10's directory mode and missing store lock.
