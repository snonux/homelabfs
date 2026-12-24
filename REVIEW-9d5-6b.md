# Verdict: PASS. Nothing blocks the merge (off by default); three findings are conditions for slice 6c

Independent review of task 9d5, slice 6b: `9d5-producer`, `7fc45d8c` against main
`fe3f7ab8`. Report only. Drop this file at the merge. Tests: branch
`9d5-review-6b-tests` (`TestR9d56b...` in `internal/normalnode` and
`internal/daemoncli`), run under the race detector, all passing. The author's runs
were not repeated; no full suite, no lab.

I found no way to publish a checkpoint that names something A had not published,
or that leaves out a claim, and none to refuse or falsify a client's write.

## Findings

| # | Finding | Merge | Later slices |
|---|---|---|---|
| F1 | A published checkpoint is not proof that its bytes are readable | no | blocks 6c |
| F2 | After failures the producer pauses for up to 64 minutes, whatever healed since | no | blocks 6c |
| F3 | A producer that hangs is reported nowhere | no | blocks 6c |
| F4 | `CheckpointObservation.Current` can name the checkpoint before the current one | no | 6c must not use it |
| F5 | No checkpoint can follow under a new authority | no | 6e |

**F1. A damaged baseline passes the open, and after a retirement it is final.**
`closurestore.Open` checks an artifact's size only (`store.go`, `present`); the
bytes are read by `Get`. The producer calls `Get` only when it has to carry a
retired claim.
Steps (`TestR9d56bDamagedBaselineAfterARetirement`): publish at 2, stop, change one
byte in the middle of the baseline, open again. The next pass publishes at 3 and
says nothing. With the claims 1 and 2 retired first, the same pass ends with
`closure store: corrupt`, and so will every later one: the view gave the claims up
and the only file that has them is damaged. In 6b nothing retires, so nothing is lost.
*For 6c:* read the baseline back (`Get` and `baseline.Decode`) before the view
retires by it, in the same lifetime, and not only at the publication. The design's
"retire only through the cut of a published checkpoint" is too weak as it stands.

**F2. The pause is blind to why the pass failed.** `runBeside` doubles the pause for
every error, up to 64 intervals. "A slot is under way", "the copy is behind" and "no
catch-up round yet" count like a broken disk, although the first and the last leave
no file behind, which is the reason given for the pause. Six such failures take
about an hour; the next look can then be 64 minutes away although the cause is gone.
In 6b that only makes a checkpoint late. In 6c the room in the view depends on it:
the clients can fill the rest of the view meanwhile and get `NO_SPACE` until the next
look. (By reading, with the pauses that `TestClientCheckpointBacksOff` shows.)
*For 6c:* pause long only after a failure that wrote something, or look at once when
the view gets full.
The same slice needs an answer for an origin that is gone for good right after
its write was acknowledged. A's copy then never reaches the cut, so no checkpoint
follows, nothing is retired, and the view fills. The design names the first half only.

**F3. A hang is silent.** `Report` runs at the end of a pass. A pass that hangs on
the disk never ends, so the log says nothing. The design says that `ChangesWaiting`
shows it, but no code of the daemon reads `CheckpointObservation`; only tests do. The
first sign is a stop, or an install, that does not end.
Steps: `TestR9d56bHungDiskHoldsOnlyTheStop`; A's stop still waits after 2 s and ends
once the disk answers. That wait itself is documented and was so for the gated
producer.
*For 6c:* report a pass that takes longer than its bounds. The sentence in the
design should say today that nothing shows it.

**F4.** When the directory sync after the pointer's rename fails, the outcome is
unknown. The next pass opens the store again, finds the new checkpoint and is rightly
content, but `obs.Current` and `obs.Published` stay on the one before
(`TestR9d56bObservationAfterAnUncertainRename`). Nothing reads them in the daemon.
6c has to take the current checkpoint from the store.

**F5.** (By reading.) `gather` refuses a store whose checkpoint is of another
authority (`errCheckpointLineage`), and `wholeLedger` wants slots 1 to K of A's
present authority. Both are right today, since 6a lets no new authority over data. 6e
brings one: then the producer refuses for ever. "For 6c" in the design names the two
gaps of `logicalview.Restore`, but not these two.

## The six questions

**1. Can a checkpoint be wrong?** Not found.
- The cut is K, the coverage, the end of A's stream and the view's state in one turn
  under the stream lock. A selected or granted slot, a poisoned machine and a pending
  candidate all refuse. K is a published slot, so every proof was held.
- *Loss:* A's copy of C cut after every single frame, and with every single frame
  missing in the middle: 11 variants refused, none published; the whole copy
  publishes with a result for each slot.
- *Reordering:* a copy counts up to its first frame of a later slot. If a covered
  frame came after it, the copy would end before the coverage and be refused
  (by reading).
- *New authority during the wait:* the pass ends within a millisecond and publishes
  nothing. *At the pointer's rename, after the last question:* the install waits, and
  what is published is the whole old state.
- *In doubt, missing or twice:* `wholeLedger` refuses. Retired claims are carried only
  when the view says that it retired them.

**2. Between the cut and the disk.** What is written is the cut. The state is copied
in that turn, the images are immutable, A's stream is read to the end taken then, and
a copy to the last frame that K covers. Only the predecessor is older than the cut,
and it is this producer's own.

**3. Clients.** Never refused, never answered wrongly, no wait without bound.
- *Hung disk, three daemons:* the view takes 44 creates beside a hung producer and 44
  without a producer; the longest call was 186 ms and 243 ms.
- *Writers and six readers without a pause:* 1105 reads, 50 writes, no failed call, and
  no pass missed its cut.
- *Stream lock:* 0.6 ms with 63 slots of 12 KiB (9 ms under the race detector), so the
  design's 0.4 ms is the right order. That store took 3.6 MB.
- *Full disk:* the producer shares the disk with the journals and can fill it. While
  nothing retires that stays small: a view has room for at most three checkpoints, and
  a repeated try without new slots writes the same baseline name. 6c lifts that bound.
- *Close and install* wait for a hung disk, see F3.
- *A kill at each step* is the author's test; I read it and did not repeat it.

**4. Two producers, damage.** Each node has its own directory, and a second producer on
the same one is locked out. 204 changed bytes, spread over every file, and each
missing file were all found by a reader that opens the store, verifies the chain and
decodes each baseline. A reader that only opens it finds less: F1. An older, whole
pointer cannot be recognised (by reading); only a disk that goes back in time makes one.

**5. The key.** Off: no producer, handle or file. On without the client key: refused.
Taken away or given at a restart: a new authority is refused as before, and no byte on
A changes, whether a store is there or not.

**6. `trim.go` and `quiesce.go`.** No change for what runs today. `trimmable` asks the
same questions in the same order with the same texts; `Copy` and `Between` are new, and
only the producer calls them. The gated producer does the same steps, only split in two
functions. Without the key `pump` does one more atomic load per step. (By reading.)

## Not done

No real full or slow disk, no power cut on real hardware, no takeover (`ad5` does not
exist), no run longer than some seconds with the daemon's own interval.
