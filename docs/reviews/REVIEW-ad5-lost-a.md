# Review of ad5: a takeover without the disk of A, and the cures C1 to C4

Independent safety review of 2026-12-30: `8011ded35` (the rule for a lost A), `ae4600fff` and `58d53b0b2` (C1 to C4 of the [review of T8](REVIEW-ad5-t8.md)), read on `8d8069f94`. No product code or spec text was changed. The rule: [part 19](../spec/Takeover/19-the-successor.md#without-the-disk-of-a).
Tests: `review_ad5_lost_test.go` in `internal/recovery/survey` and `internal/normalnode`. Those with `F` and a number in their name failed until that finding was cured: see *Cures* at the end.

**Verdict: PASS with conditions.** The argument holds against the write path in the code: I found no way to answer a client, or to show a write to a reader, before the disk of its origin has fragment, choice and result. But the rule as it is written lacks one condition (F1), and one of its words is believed against evidence (F2). Nothing in a daemon calls it, so all of it is due before `T11`.

| | Finding | Severity | Due |
|---|---|---|---|
| F1 | The rule does not ask that neither node has more of the other's journal than that one reports. Over one node's pair it then loses an answered write | high | T11, with the digest at `S5` |
| F2 | `NoOwnWrites` is believed also if B lives and says that its RAM held something | medium | before anybody sets it |
| F3 | On which word about A's own clients the cut rests is written nowhere, and the two nodes can be given different ones | medium | T11 |
| F4 | Two reports that are each within the limit do not fit together, found at `S2` | low | T11 |
| F5 | The margin of the plan is not given back at `D5` | low (availability) | before a daemon goes behind `C1` |
| F6 | `survey.Pair` says of a B that kept its RAM that it lost it | low | T11 |
| F7 | Small things in text and code | low | T11 |

## Findings

### F1: the missing condition

F1 of the [review of T8b](REVIEW-ad5-t8b.md) named it; it is neither in the three points of the rule nor in `LostSequencer`. What is built:

- **Over the two disks themselves it is there.** `selection.checkStatement` holds each copy against the journal of its own node, and stops with a contradiction.
- **Over the pair of one node it is not.** `survey.Pair` gives both reports from the disk of one node, and that one does not have the other's copy of its own journal. At B the pair is refused (*work behind the seal*). At C there is a pair, `S4` says yes, and the cut lacks the write (`TestReviewLostDiskTheOtherNodeHasMore`). T7 is meant to be built from that pair.

This weighs more here than with A's disk there: A's journal names each choice of C, so a C that was set back was seen by it.

**Where it has to be checked:** at `S5`, and once more by whoever uses the pair.

1. The digest of both pairs is enough **if both nodes have to give it**: in 400 random histories with lost ends, whenever both pairs could be made the two cuts were the same and no answered write was missing; of 36 with one pair, 6 lost one (`TestReviewLostDiskBothPairsTogetherAreEnough`). An error of one node must never count as "no digest yet, go on with the other".
2. `S4` cannot know it. So a yes of `LostSequencer` is worth something only behind `S5`. The text should have it as a point 4 of the rule.
3. T7 and `T11` compare the digest again before they use their pair.
4. Cheap, and it gives a name to the end: put the ends of the other node's copies (`ReportHoldings.Copies`) into `Said`. Then the pair at C says by itself which journal it is. The test shows that too.

The digest needs A's journal as well: a last grant that only one node's copy of A has gives cuts of different length (`TestReviewLostDiskAGrantThatOneNodeHas`). No write is lost by it, but there are two views.

### F2: B's own word against `NoOwnWrites`

`Attempt.lost` sets `OwnNone` whenever `NoOwnWrites` is set, whatever the reports say. If the launch that the authority names as B reports itself and says `LostRAM`, there are two reasons only: its roles kept something, or it never served. In the first case the word "A never had clients" is wrong, and somebody who lives knows it. In the model 31 histories lose an answered write there. The table of part 19 promises `QUARANTINED` for *an own write of A against that proof*, but only a frame on a disk brings that.

It matters on the day that A's client path opens and one place still sets the word.

**Cure:** let the report of the named launch say `LostRAM` only if its roles held something (one that never served accepted nothing, so it can say that). Then refuse `NoOwnWrites` beside it as a contradiction. A B that was started again is another launch and stays as it is.

### F3: the basis is not evidence

By reading: `S4` returns no evidence (`surveyor.Perform`, `codeS4`), and what `Equivalents` proved is dropped. `NoOwnWrites` is an argument of a function in the process of the controller. T7 at B and at C needs the same word again (`InputOf` asks `a.NoOwnWrites`), and nothing carries it. If one has it and the other not, one node has a view and the other waits, behind `S5`.
**Cure:** the class of the proof (`OwnNone` or `OwnUnaccepted`) and the launches that were given up are evidence of `S4`, and go into what `S5` and `T11` hand to the nodes.

### F4: three thirds are not enough

`maxReport` is a third of `maxSealed`, for the own report twice and the other one once. The frame around each forwarded frame and the names of earlier attempts are in none of the thirds. So two reports that each pass can be refused at `S2`, when the authority is closed, and each later attempt has less room. Beside it, `remember` takes a report off three times if its seal was there from a try before.
Only reports near 85 MiB get there. **Cure:** 64 MiB for one report, as F5 of the T8b review asks for another reason, in the plan too.

### F5: the margin at D5

By reading: the plan leaves 512 slots and 32 MiB *for what is written up to `C1`*. `D5` asks both nodes again with the same facts (`factsOfDisk`, `diskBlocks`) and so with the same 3,584 slots and 256 MiB. By then B and C are stopped. A volume that was just below at `D1` and took a few more writes ends with `TOO_MANY_SLOTS`, although all of it fits.
The other side is good news: behind `D5` no origin chooses any more, so the margin cannot be used up by writes. What `S2` brings can (F3 of the T8b review), and 32 MiB is no bound for that.
**Cure:** `D5` takes the full limits.

### F6: the disk beside the report

`Set.Confirm` was changed to take `LostRAM` from the last record, which is that of the reporter. `survey.Pair` still takes it from the first, which is that of an earlier start. The reports are right; the `Disk` beside them is wrong for each node that was started more than once. Nobody reads it today. If T7 or `T11` seals these disks again, a B that lives counts as restarted and the attempt waits. **Cure:** the same change there.

### F7: small things

- **B's word ends with the attempt.** B reports under attempt 1 that it accepted nothing. It is started again, and attempt 2 calls the RAM of that launch lost and waits. The first report is on the disk and stays true: its rights were stopped for good. It may count.
- **`NoOwnWrites` and transactions.** A phase slot has A as origin although no client is at A. Nothing goes wrong today: the plan stops at a transaction, and T7 takes ordinary grants only. The definition should say *no client of its own and no transaction*.
- **A sync that failed and is repeated** (C1). After an error some file systems report success the next time without having written. Then the seal can still go with the power, and the report is UNKNOWN: it waits, nothing is lost. To write the seal under a new name is safer than to sync the old one again.

## The questions of the task

| Question | Answer |
| --- | --- |
| Can B or C answer before its own sync? | No. `origin.maybeReply` wants the state `Resulted`, which only a synced result gives; that needs a selection of its own synced choice, and that one its synced fragment with the exact grant. There is one sync for each frame and no group commit; a failed one gates the origin |
| Can a reader see it earlier? | No. Every read, also one that is asked at B or C, is served from A's view. `Machine.Protect` publishes, and it wants the result, which was synced before it was sent. A selected slot that is not published is not visible |
| Barriers | They answer for a published cut; each write in it is on the disk of its origin. A's own client gets none |
| Locks | The client path refuses every operation that it does not list, and there is no lock among them |
| Several slots | Each phase slot has fragment and choice at its origin, by the same rule. See F7 |
| A restart of the origin, `DECLINE` by the next launch | Right. A `COMMIT` beside it is a contradiction; the seal of A decides if a disk has it |
| Checkpoint, trim, retirement | A journal that was trimmed gives no cut, and one without frames no report. A result or checkpoint names the selected slot, so the frontier cannot end below it |
| Is B's memory complete? | Yes. It begins with the install, is kept by authority for the life of the process, and one that is made twice is lost. It is read behind the stop of the right and the drain. `used` is never set back once an acceptance was sent |
| Several authorities | B's roles are kept by the hash of the authority, so no word is taken for another one |
| Is the highest grant the last one? | Yes, with F1. A grant in the middle without a choice is named by the next one and is a contradiction, never *no effect*; a missing one is `unknown-frontier` |
| Item 2: a grant without a choice does not block | Right in all cases that I tried, with F1. Without F1 it is the way in which a lost `COMMIT` becomes *no effect* |

**C1 to C4.** C1: right, the seal is durable before the first frame. C2: right, counted before anything is written, but F4. C3: enough for writes, but F5. C4: the text is right.

## What I ran

- A reader that watches A's visible cut, and B and C lose their power at the moment at which it sees a random slot; 16 seeds, 85 slots. The slot and all before it were in the view that B built without A, with every write that a client was told of (`TestReviewLostDiskWhatAReaderSawIsThere`).
- Random histories of A, B and C over both pairs, with and without a lost end; an open grant in the middle; a choice without its grant.
- All of my tests, plain; with `-race` all but `F4`, whose test has one goroutine. `F2`, `F4` and `F6` are red, the others pass. `go vet` for Linux and FreeBSD, and the linter.

## Not checked

FreeBSD and ZFS, but for `go vet`; real daemons; the author's tests, which I did not repeat; the run of transactions in the real roles; `accept-loss`; the digest at `S5`, which another author builds; a node that lies. That A is really excluded is C3's proof, and is taken as given.

## Cures (author, 2026-12-30)

One line per finding. The tests with `F` in their name pass now.

- **F1**, `05f5b4783`: point 4 of the rule in part 19; the ends of the other node's copies are in `Said` and in the digest. `TestTheEndsOfCopies`. The two pairs are still held against each other at `S5` alone.
- **F2**, `05f5b4783`: a B that reports itself and denies `NoOwnWrites` is `QUARANTINED` (`own-writes:<launch>`); one that never served lost no RAM. `TestReviewLostDiskF2BDeniesThatAHadNoClients`, `TestAPartnerThatNeverServedLostNoRAM`, `TestTheBasisIsHeldAgainstTheReports`.
- **F3**, `05f5b4783`: class and given-up launches are evidence of `S4`, go to both nodes and are in the digest (`HOMELABFS-SURVEY/2`). `TestS4WithoutTheSequencer`.
- **F4**, `c708d3c1e`: only the reports of this attempt share the room; names of earlier attempts have a bound of their own; frames around forwarded frames count nowhere. `TestReviewLostDiskF4TwoReportsThatEachFit` (turned round), `TestTheRoomForReports`.
- **F5**, `efc056bc2`: `D5` takes back the margin once the node is stopped. `TestPlanBlocksOfTheDisk`, `TestTheTwoNodesTogetherHaveTooMuch`. Not if an attempt in between ended with one node stopped (part 13).
- **F6**, `b5799f6d3`: `survey.Pair` takes `LostRAM` from the last record. `TestReviewLostDiskF6ThePairForgetsThatBKeptItsRAM`.
- **F7**: B's word and the meaning of `NoOwnWrites`, text in part 19, `05f5b4783`. The sync that is repeated, `11c8c0dc8`: the seal is written again under a new name. `TestReviewLostDiskF7ASyncThatSaysYesAfterItFailed`. A new directory whose own sync failed is not cured: it ends UNKNOWN, as before.
