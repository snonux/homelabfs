# Ninth review of cl5: cl5-traces, slice A at 0912329e and slice B at ae5cda23

**What:** part 1, the cures of U1 to U6 and the second look (`receiver/secondlook.go`); part 2, the note of the ends and the list of losses. 2026-12-26.

| Question | Verdict |
|---|---|
| **May 0912329e be merged?** | **Yes. PASS with conditions**, none of them due before the merge |
**Tests:** branch `cl5-review-9-tests`, `cl5_review_9*_test.go`. Names with W or X are findings and red; the others are guards. No product code changed.

# Part 1: slice A

U1 to U6 are cured. I looked for a loss that the second look spares: each file of a copy lost or changed in six ways, before five kinds of end, under five conditions (as it is, an own journal cut too, no room, both, one failed read of the store), for whole and for trimmed copies with 7 to 10 frames. **Every lost or changed frame and anchor left a trace before another copy took a frame** (`TestRcl9EveryLossBeforeEveryEnd`). A copy that stays closed is always in `Refused`, which the status shows.

| | What | Due |
|---|---|---|
| W1 | A lost seal is damage, not a limit | before the owner is asked |
| W2 | The second look asks the closure checkpoint twice also if the open did not ask | before the owner is asked |
| W3, W4 | Cured, or named in the spec | before the owner is asked |

**W1 (medium). The disk's error that passes for a limit.** The last seal of a full instance is lost or halved, 80 synced bytes. The read runs into the next instance, and `verify` says `ErrLimit`. So there is no trace, for a copy (also before this slice) and, new since U4, for an own journal; shown there with the daemon's own limits (4096 frames). Then the own journal's words about copies are not known either. It fails to the safe side while the file is missing, since no such disk can be read as a whole. *Cure:* with the largest limits, more frames than one instance holds without a seal are `ErrCorrupt`.

**W2 (medium). U2 once more.** The comment says "cannot be asked, twice". That holds only if the open asked. With an own journal cut in the same power cut, or with zeros at the end, the open does not ask. The second look then asks for the first time, and one failed read marks a healthy disk for good. *Cure:* ask twice there. I do not hold the merge for it: it takes a power cut and a failed read together, a trace stops nothing in the daemon, and no disk that matters has this code.

**W3 (low). A short copy and one failed read.** The first look fails once, the copy reads whole a moment later, but it ends before a confirmed frame. The look does not compare it with the checkpoints then. Another copy takes a frame without a trace; the next start makes it. `fitsBefore` already has the comparison.

**W4 (low). U5 for a seal.** A power cut within the write of a seal, on a disk that keeps the length and zeros: 45 of 60 cuts leave a trace. The spec says that the last file is spared; it means the last frame file. Not on ZFS.
