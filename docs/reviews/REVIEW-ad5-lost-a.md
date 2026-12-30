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

# Before the merge

Independent review of 2026-12-30 of the last cures (`05f5b4783`, `c708d3c1e`, `efc056bc2`, `b5799f6d3`, `11c8c0dc8`, `dcfce939c`, `9538de4ad`, `e3b39a05c`, `609a3b8ee`, `b2a5d6fa4`, `feffcaa60`) and of the merge `b2398e7dd` in `internal/logicalview`, read in `ad5-rh`. No product code was changed. Tests: `internal/normalnode/review_ad5_before_merge_test.go`; both are red until H1 and H2 are cured.

**Verdict: PASS with conditions.** I found no way to lose an answered write, to get two views, or to call something fine that nobody knows. F1 to F7 and G1 to G4 are cured, G5 only in part (H1). H2 is older than these commits; it was found on the way, and it weighs most. The controller of a daemon stops behind `D5` (`Config.Close` is nil), so neither holds the merge back by itself. But both tests are red: cure them first, or merge without this branch.

| | Finding | Severity | Due |
|---|---|---|---|
| H2 | A node that serves and wrote in an earlier start can make no report, if the random ID of that journal is higher than that of the journal of now | high (availability) | before a daemon goes behind `C1` |
| H1 | `end-set-aside` does not see an end that was the first frame of its journal | medium (availability) | the same |
| H3 | `D5` with the full limits: "a stopped node writes nothing" is not so for frames of A | low | T11 |

## H2: the order of the journals

`OriginCloseReport.Frontiers` has to be sorted, and `sealer.records` takes the journals in the order of the disk. A look at a node that opened nothing gives them sorted. A node with a round gives the earlier ones sorted **and its own one behind them** (`planStreams`), and `nameAll` puts the empty ones last. `serveRoles` draws a new random ID at each start. So with one earlier journal that has a frame it fails in half of the cases, with more of them more often: *"journal format 2: duplicate or unsorted set key"*. That is `S1`, behind `C1`. By reading: a new start of that node helps, since it then opens nothing, but it ends the attempt. The tests before had one journal for each node that serves.

**Cure:** sort `out.disk.Journals` by `compareStreams` at the end of `nodeReport.read`. I tried it, and H2 is green with it; I took it out again. Sorting in `sealer.records` would do as well. `Pair` and the digest sort already.

## H1: an end in a journal without a whole frame

`readAside` goes through the journals of the look. The round of a node that serves leaves out a journal without a frame (`SharedJournals.Earlier`). If the power went within the **first** write of a launch and `journal-repair-tail` set that end aside, the plan and `D1` have no word of it, and the report, which lists the directories itself (`nameAll`), is UNKNOWN for good. That is G5 again.

**Cure:** `readAside` takes its journals from `EarlierStreams`, as the report does.

## H3: the margin at D5

`stopped` rests on an answer to `D3` or later that is stored and names this authority. That is right for what this node writes. An answer that was not stored, or one that cannot be read, leaves the margin in place, which is the safe side. But A still runs at `D5`, and `CatchUp.ingest` takes its frames also at a stopped node. A volume with exactly 4,096 slots at `D5` can have one more by `S2`. By reading; I did not measure how many grants A can have open. **Cure:** keep a small margin for A's open grants, and correct the comment at `limits`.

**Cured 2026-12-30:** H2, the report sorts the journals of its disk; H1, the plan takes the journals from the disk and not from the round. H3 with T11: a stopped node leaves 64 slots and 8 MiB of the margin, and so do both together (`record.ReportWorkUnderWay`).

## The questions

- **S4 in the digest.** Right. Class and launches are in it with their number before them, both nodes keep the same `.said`, and `Both.Attempt` takes no other word. `Both.Check` asks the same function as `S4`, so it refuses nothing that `S4` let pass. `OwnDenied` cannot be encoded, and ends the attempt before.
- **A partner that never served says that its RAM is whole.** Right: `served` is whether this launch ever installed an authority, and the partner is one exact launch.
- **`EndsOfCopies` and `WorkEnds`.** I found no false conflict. A report ends the work before it looks (`EndWork`), so no work of its node comes behind it. A recovery frame behind the report is said as the end of the report, so the word stays the same when one arrives between two asks. A journal that no report names is a conflict only if there is work in it. No loss is missed that the two disks show: work behind the end is seen at `S2`, below an earlier report too, and once more at `S5`.
- **A later launch begins with its report about the one before.** Nothing that the product takes today breaks it. If several launches are open the newest one comes first, and that is the last writer; the other reports have the same creator. One stream would be refused: a launch died before its first whole frame, so the next one reports about it, and not about the last writer. A does not accept that (`acceptsReport` wants one report and `ReturnedInOrder`), and nothing is appended before the seal of A. Whoever opens that way has to change `writers` too. What a takeover writes is of a recovery kind and is passed over, also in the journal of another launch.
- **Empty copies.** Right: left out only if nobody's report names them.
- **`end-set-aside` at a node whose report would be fine.** No such node, but for the known one. Only a report makes a cut end "no work", and a node with a report has answered a step and is passed over. The known one: a cut end that A settled by its seal. There the report is UNKNOWN too, so the block tells the truth.
- **The merge.** `logicalview` takes any launch of the origin's node as a holder, as `main` does. `nextview` asks for A's seal for that slot and that launch, before it restores. A seal stands in A's journal before the certificate, and a copy is a prefix, so a healthy disk has it. A trim would take it away; with the takeover key there is none.
- **Without the takeover key.** Nothing changes in how a node serves. `authority-first --ordered` gives an error before it writes the file and not after. The plan lists two directories more for each journal.

## Not checked

FreeBSD (only `go vet`) and ZFS; real daemons; the names of `C3` in a run (`new-command`), only by reading; memory; the bound for names of earlier attempts (`maxNames`) at its limit; `origintxn` and the other parts of `main` that came with the merge; the author's tests, but for those of `recovery/survey` that I ran once and that pass. My two tests ran plain and with `-race`, which found no race.

# The join with main

Independent review of 2026-12-30 of the cures of H1 and H2 (`9bb2a15c3`, `a4c049ca0`), of the merges `ee6a90411` and `ccf275641`, and of `daa307045`, `7f38364c1`, `8ef09c651`. No product code was changed. Tests: `review_ad5_joined_test.go` in `internal/normalnode` and `internal/daemoncli`; one is red until J1 is cured.

**Verdict: PASS with conditions. Nothing has to be cured before the merge.** H1 and H2 are cured. The resolution dropped no check of either side.

| | Finding | Severity | Due |
|---|---|---|---|
| J1 | `nextview` asks for a seal also for claims of an earlier authority, which the survey cannot have | medium (availability) | before a second takeover (T14) |
| J2 | `all_origin_nfs_lab_mount` can differ between nodes without retirement, and no identity file says it; from `main`, not from the merge | low | whoever next changes the file |
| J3 | The text before `TestReviewP10OnlyOneBuilderTakesNamelessEnd` says that the plain way refuses every node that can have the key. Beside the mount it takes one | text | any time |

## J1: a claim of an earlier authority

The checkpoint of a second authority keeps the claims of the first (`Range.Authority`). `Baseline.Restore` passes those over, as this view cannot judge them, so the check in the view that `builder.adopted` replaced never saw them. `adopted` gets every claim from `EachClaim`, and `Survey.Adoptions` has only the seals of the authority that ends. If a launch came back under the first authority and ended an open slot, `Build` says "without a seal on these disks", at both nodes and for good. It refuses and loses nothing. No daemon makes such a checkpoint today; the test builds one by hand.

**Cure:** `adopted` returns nil if `g.Slot.Authority != b.hash`. I tried it: J1 and all `TestSuccessorView` tests are green with it, and I took it out again. The test is red, so bring it to `main` together with the cure.

## The questions

- **H1 and H2.** The report is made with five earlier journals on both sides of the one of now, one of them empty, and stands when it is read again. The frontiers are sorted by the same fields as `compareStreams`. The plan and the report now take their own journals from the same list. An end aside that cannot be read is "not known" in the plan.
- **Does `adopted` cover what `Store.Adopt` and `Config.Adopted` did?** Yes, for the authority that ends it asks the same `Holds`, and it is stricter: each foreign source needs its seal, before it was enough that one source was good. The slots after the checkpoint are decided by the survey, as before. A serving node leaves the proof to its verifier, as on `main`; `restart_finish.go` still gives the seal to the machine, the recipient and the verifier.
- **A setting that differs unseen.** Not for the six settings of the two formats: each one, at each of the three nodes and in both directions, is refused with its name. The file gives back what went in. Checkpoints need no field: retirement needs them, and the plain way takes them only with retirement. See J2 for the mount.
- **A file of an older build.** Refused in both formats: a field that is missing, null, in capitals or there twice, and the number of one format over the fields of the other. Format 1 of `main` since PR 71 has the same fields and the same meaning. "Off" for takeover and gate in format 1 is right, as its writer refuses readiness, which both need.
- **`sync_route.go`.** Both checks are there, the gate first, then `keptSyncs`. The gate and the kept syncs never meet: `all_origin_nfs_lab` takes no checkpoints with `all_origin_takeover`.
- **The files that git joined by itself.** What `main` changed in `config.go`, `labnfs.go`, `labmount.go` and `replserve.go` came over line for line. No path of `client.go` answers past the gate.
- **`8ef09c651`** weakens nothing: it compares the same facts, once the journal did not grow between two looks, and fails if it always grows.

## Not checked

`internal/origintxn` of PR 70 (it came without a conflict); the rest of the branch; FreeBSD (only `go vet`); real daemons and VMs; `TestTakeoverFactsAtThreeDaemons` and the other author's tests, but for those named here. My tests and those of H1 and H2 ran plain and with `-race`; no race was found.

**Cured 2026-12-30:** J1 as above, J3. J2 stays open: it is older than this branch, and only a cluster without retirement has it.
