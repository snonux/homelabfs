# Review of 9d5-6c5b-6: condition 6 and F2

Commit `8795b360` against `origin/main` (`2e254e70`). Tests: branch `9d5-review-6c5b-6-tests`, commit `225f1db2`.
Report only. Drop this file at the merge.

**Verdict: PASS with conditions.** An ordinary node starts and works as before. No cut end is set aside against a
word that can be read. Two small races are left, both in reads beside a running producer: F1 gives a short number,
F2 calls a sound store damaged. Neither loses a frame, and nobody asks `CopyExtent` yet.

Conditions: F1 and F2, with my tests, before the merge if you can; at the latest before anything but a test calls
`CopyExtent`.

## Findings

**F1. `CopyExtent` can give a number below the covered frame, without a doubt.** `copy_extent.go:64` reads the end of
the copy, and `holdsCovered` looks for the covered frame after that. A frame that arrives in between satisfies the
second look, but the first number is returned.

1. The closure checkpoint covers C's stream up to 3. A's copy is gone and is made again within the lifetime.
2. It has frames 1 and 2. `CopyExtent` says unknown, which is right.
3. It is asked again. It reads the end, 2; frame 3 arrives; `Holds(3)` is true.
4. The answer is `2, nil`. The comment promises `ErrCopyUnknown` for every doubt.

Test: `TestR9d5C6FrameArrivesDuringTheQuestion`. Remedy: hand the number to `holdsCovered`, and answer unknown if the
covered frame lies above it. With that change in an overlay my tests and `TestCutFrameOfAClosureCheckpoint` pass.

**F2. `ReadCurrent` calls a sound store damaged while the producer writes.** Two ways:

- *`CURRENT` is replaced.* The reader opens it, the producer renames a new one over it, the reader looks at the open
  file. On a real disk that has link count 0 now: `CURRENT has a wrong mode or link count`. This happens by itself:
  with three readers beside 60 publications, 6 of 30 runs had it. The check is older than this branch, but only now
  does the opening of a copy rest on the answer.
- *The store is made.* The reader finds no `CURRENT`, the producer makes the store, the reader lists the directory:
  `CURRENT is missing beside CURRENT`. This one is new here.

What follows: `CopyExtent` says unknown once, which is safe. `noteLost` skips the store for that round, so the status
does not show a loss. A cut end that is judged at that moment is refused, and the copy stays closed for the whole
round. That last one needs a cut end, a new round and a publication within the same instant; I did not make it happen
in a node.

Tests: `TestR9d5C6PointerIsReplacedMeanwhile`, `TestR9d5C6StoreIsMadeMeanwhile` (each time), and
`TestR9d5C6ReadersBesideAProducer` (now and then). Remedy: on `ErrCorrupt`, `ReadCurrent` looks again, a few times at
most; damage stays damage. With five looks in an overlay all of them passed 30 times.

**Notes, no condition.**

- **L1.** `ReadCurrent` does not compare the manifest length in `CURRENT` with the manifest; `Open` does. The manifest
  is found by its hash, so the answer is right. Only "as for `Open`" in the comment is a little too much.
- **L2.** `CopyExtent` reads the whole baseline (up to 1 GiB) under `c.mu`. A round that wants to begin waits for it,
  and the status waits behind that round. Read the store before the lock when 6e asks often.

## Can an ordinary node refuse to start or stop working?

No. No error of the store reaches the start of a round: `noteLost` ignores it, and a refused cut end closes that one
copy alone.

- **A first start that is killed.** I killed it at every step from the first directory to the published checkpoint,
  with and without a power loss. `ReadCurrent` always says "nothing" or gives the whole first checkpoint.
- **No store** (a node that is not A, a single server, no keys): nothing is covered, as before.
- **Upgrade.** The formats are the same. What `Open` on main accepts, `ReadCurrent` accepts.
- **A restored store.** Older than the copies: it covers less, and only its protection is weaker. Newer: the copies
  count as lost, or a cut end is refused. That is right, for those frames were confirmed.
- **What is new for a node:** a power loss within a write *and* a store that is really damaged. Main set the cut end
  aside and went on; now the copy stays closed until somebody acts. That is the aim of condition 6, and the documents
  say it.

## The author's points

1. **`noteLost` and a store that cannot be read.** No short number from the order of events. 12 seeds of 30 random
   steps (store away and back, last frame lost, new lifetime, new round, lower checkpoint, single frames, all frames):
   45 numbers, 315 doubts, never one below the covered frame. `CopyExtent` reads the store each time and wants the
   frame with its hash. The only hole is within one question: F1.
2. **Reading without the lock.** A changing `CURRENT` can look like damage: F2. It cannot look like "nothing
   published" once there was a checkpoint, since a rename leaves no moment without the name. An old manifest is never
   removed, so a reader with the old `CURRENT` still finds it. Healing gives a file a second name for a moment; that
   is F2 again, with the same remedy.
3. **Both words in `holdsAll`.** Right for a cut frame and a cut seal, in either order. A resync keeps the frames
   below its base, so a word about one of those holds. A frame that the resync passed over is not there: refused, and
   for good. A trim does the same, as the document says. No daemon trims or resyncs today; whoever turns that on must
   first settle this.
4. **`ReadCurrent` without `CURRENT` after a killed first start:** see above. Temporary files alone are "nothing".

**Frames that somebody still needs.** I found no way to set one aside: the cut must lie behind both words, and both
last frames must be there with their hash. The bytes are moved, not deleted. None is taken as present either: `Holds`
reads the file. Two limits are in the document and I agree with them: a frame on which only a release rested, and a
store directory that is gone as a whole.

## What I ran

- My tests, also with `-race`: `closurestore`, `segment`, `normalnode`.
- Changes by overlay: no `holdsCovered`, only the first word in `holdsAll`, temporary files count as a lost pointer.
  My tests notice each.
- `quickset.py` on the tests branch, and on that branch merged with main (no conflict). Build, vet and lint pass. Red
  on both: my tests for F1 and F2.
- **One failure that I cannot explain.** In the first quickset run `internal/storage/storagecrash` failed; its output
  is cut to 40 lines, which do not name the cause. Then it passed 5 times out of 5 by itself, three of them under
  load, `TestCrashCoverage` once more alone, and in the second quickset run. This change does not touch what it tests.
  I take it for a test that now and then fails under load, but that is not proven.

Not done: the full suite, a lab run, the author's runs again. The trimmed copy is judged from the code; only the
resynced one is tested.
