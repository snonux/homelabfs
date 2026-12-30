# Review of ad5, T8: the report of a stopped node

Independent safety review of slice T8a (`b4f51261` to `28d55546`: a stopped node seals and appends one report, B and C keep it; its own stream promises at `Startup`; C61), made on 2026-12-30 in `ad5-t8r`. No product code was changed. Rules: [part 13, "The report of a node"](../spec/Takeover/13-building-the-messages.md#the-report-of-a-node).
Tests: `review_ad5_t8_test.go` in `internal/normalnode` and in `internal/daemoncli`. Those with `F` and a number in their name **fail until that finding is cured**.

**Verdict: PASS with conditions.** F1 is due before the merge: it is the only part of the slice that a daemon runs today. F2 to F6 are due before T8b, as nothing calls the report before that. I found no way to a frame of work behind the seal, no report with a frame that was never synced, and no altered report that is kept.

## Findings

| | Finding | Severity | Due |
|---|---|---|---|
| F1 | With `all_origin_takeover`, one damaged frame in the journal of an old launch keeps the node from ever serving again; the status says that etcd is missing | high (availability), with the key only | **before the merge** |
| F2 | A disk that was set back behind its seal gets a second report that says less, without a mark | medium | T8b |
| F3 | A report that a crash cut makes the report of every later attempt UNKNOWN for good | medium | T8b |
| F4 | `journal-repair-tail` does not know the seal and says to move it away; and a repair of a cut report frame spoils a good report | medium | T8b |
| F5 | The 256 MiB count the report itself: a node can report once and then neither repeat nor forward | low | T8b |
| F6 | Each call reads every frame four times and syncs every file again | low | T8b |

### F1: a damaged old journal holds the node for good

`completeFloor` calls `streamPromises` first, and any journal that does not read is an error there. So the floor never completes and nothing is installed.
Before T8 the same node was installed: its catch-up reports the journal, doubts its copies and releases nothing (`Earlier`, `Damaged`), and the look for earlier data lets it pass on purpose, *"a power cut leaves such a frame, and the journal's readers decide on it"*. The test runs both: with an empty answer in place of the look the node is installed, with the look it is not, for a flipped bit and for zeros at the end of the last write. The second is what the slice's own power-cut test counts as damage in up to a third of its torn cuts, so an ordinary power cut can do it on a file system that leaves such an end. A cut end that is only short is fine.

What makes it worse:

- **No way out.** `journal-repair-tail` takes only a cut end. Nothing repairs a damaged frame, and part 13 says only that the floor stays incomplete.
- **The status is wrong:** `STARTUP_FLOOR`, floor `WAITING(coordination)`, needs *"etcd must answer; then it passes by itself"*. etcd did answer. The early return skips `floorIs`, so the state of the pass before stays.
- **A stopped node too:** its floor is not complete, so it can take no promise of a later attempt.
- **A promise that was found is lost:** the first bad journal ends the look, and a promise in a good one, which would quarantine, is not handed over.
- **Cost:** every try, one in 5 s, reads all own journals again. The look for earlier data keeps its finding and doubles its pause for this very reason. A healthy start reads each own frame twice more than before.

Cure:

1. Hand over what the readable journals say, also beside a bad one.
2. If one is bad, ask etcd whether an attempt ever reserved a volume above this authority (`Attempts.GetReservation` is there already; check first that the record outlives its attempt). If none did, no promise can exist, and the floor completes.
3. Otherwise a name of its own, such as `NEEDS_OPERATOR(own-journal-unreadable)`, with the journal and what a person can do; and the pauses of `earlierFinding`.

If 2 is not wanted now: do 1 and 3, and say in part 13 that the key turns such a node off.

### F2: a second report behind a seal

The seal of an earlier launch is read only to judge a cut end (`mark`, `behindTheSeal`). `sealAnew` looks at the seal of its own launch alone. In the test the first launch reports work up to frame 4; then the journal root, but not the control directory, is set back to frame 3. The next launch reports 3, not UNKNOWN, while the seal beside it says 4. Part 13 promises *one report for one attempt, over all later launches*.
Whoever kept the first report refuses the second (`ErrOtherReport`), and a copy elsewhere may name frame 4. But this node knows of the loss and says nothing.
**Cure:** before a new seal, hold every older seal of the attempt against the disk: each frontier of it must still be there with the same last frame. If not, it is a mark.
Beside it, for the text: a single journal that is gone as a whole, with others left, is no mark either. `ErrNoOwnJournal` sees only a disk without any.

### F3: the next attempt

`reportSeals` is of one attempt, so the seal that explains a cut frame is not found under the next one. The likely story: a node loses its power while it writes its report, the attempt ends, a person starts another, and that report says *the last write was cut off* and is UNKNOWN for good, though no work is lost.
**Cure:** read the seals of all attempts of this authority for `behindTheSeal`, each checked under its own promise. The same bytes of the frame prefix are not needed, the place is enough, as now.

### F4: the repair

- `journal_control.go` lists every name of a control directory. `takeover-report-v1` is on no list, so `journal-repair-tail` and `journal-witness` refuse with *"this version does not know the name. If it is no part of HomelabFS, move it out of control_dir"*. Whoever does that takes away the seal, and a cut report frame becomes a mark. The seals name frames, so they have to be read there and not only passed.
- The error of such a journal (`errOwnCut`) sends the operator to that command. Once it works, setting aside a cut **report** frame makes the mark *"an end was set aside"*: a new report is UNKNOWN, and one that is whole already is `ErrBroken` for good. Both are in the test.

**Cure:** teach the command the directory; judge an end that was set aside by its place, which its name has, as `behindTheSeal` does.

### F5: the limit

`reportDisk.left` begins at `maxHistory` in the first look and in each later one, and counts every frame. A disk just below 256 MiB is sealed and the report written. With it, and two kept reports, the next look is above: no repeat, so a lost answer cannot be asked for again, and no forward. By reading, not by a test. **Cure:** do not count the close and forwarded reports of this attempt, or keep room for them before the seal.
**Text:** part 13 lists more than 256 MiB under what *"another try or a new start can end"*. Nothing ends it but a trim. The same list should say that a node that lives with a cut old journal needs a new start first, which costs B its RAM.

### F6: the cost of a call

Measured: 5 opens of each own frame in `SealReport`, in its repeat, and in each `ForwardReport`, one of them a sync. A frame is a file. An ask has 20 s. **Cure, with T8b:** sync once in a launch, and let a forward use the look of the report.

## Attacks that found nothing

| Attack | Result |
|---|---|
| A frame behind the seal | `EndWork` is per stream and node, also for a journal opened later; `Reopen` of a trim keeps it. The look comes after it. A trim needs a release frame, which is refused, and an authority that is not closed |
| A frame that a killed writer had not synced | It is reported, and outlives a power cut behind the report |
| Two cuts in a row, every pair of syncs, then a third launch | One report, no mark, the same after another cut |
| A report altered: each frame left out, doubled, exchanged or cut, a bit in every eighth byte | All refused, nothing written |
| A write that ended uncertainly in this launch | `settled` refuses, so no report before a new start |
| A foreign copy that grows, or a checkpoint that changes, behind the seal | The records do not depend on them; a repeat is the same |
| A damaged seal beside a whole report | Refused by name. Fail closed, but no text says what a person does |
| An install beside a report | None gets past the closed floor, and one that was before the promise sets `everInstalled` under the lock that the report takes (by reading) |
| A start that was cut | Its name is whole, so `Launches` counts it. It takes no strange name |
| No key | `promiseStartup` still hands over none; `Startup` and the rest are unchanged. The journal has one more boolean |
| C61 | Only the text of the refusal changed; what is accepted as ended is the same |
| A higher grant or a later attempt at the floor | A stream promise below the floor is passed; only one above it, or another at the same counters, quarantines |

## What ran, and what not

- My tests once without and once with `-race` (the cost test and the one in `daemoncli` without only): the attacks above pass, F1 to F4 fail as described, no race. `go vet`, also for FreeBSD, and the linter on my files: clean.
- **Not checked:** FreeBSD and ZFS at run time; a real power cut; a disk near 256 MiB; a report of a node with hundreds of starts, where an UNKNOWN one repeats every frontier in every record and grows with the square; the author's tests again; T7, T13 and the cures, which others read; the phases of transactions behind C61, which I took from part 14.

# The cures

Independent safety review of 2026-12-30 of `b72b87d60`, `6fd8f0a82`, `20df45896` and `e24fa1c1c`, which cure F1 to F6 above and 1, 2, 3, 5 and 6 of [T7's review](REVIEW-ad5-t7.md), as merged at `7519c10d6`. No product code was changed.
Tests: `review_ad5_cures8_test.go` in `internal/normalnode`. The two with `C1` and `C2` in their name **fail until that finding is cured**.

**Verdict: PASS with conditions.** Each finding is cured, and nothing holds up the merge. The only cure that a daemon runs today, that of F1, forgets no promise as long as etcd is not an old copy. C1 to C3 are due before T8b, or before anything sends `C1` if that is earlier.

| | Finding | Severity | Due |
|---|---|---|---|
| C1 | A seal whose last sync failed is taken for durable by a second try in the same launch. A power cut then makes every later report UNKNOWN | medium | T8b |
| C2 | Reports have no bound at all any more, and a look holds them all in memory | low, medium with hundreds of starts | T8b |
| C3 | `REPORT_TOO_LARGE` has no margin for what is written between the plan and `C1` | low | before anything sends `C1` |
| C4 | Text: the cure of F1 rests on an etcd that forgot nothing, and part 13 does not say so | low | with T8b |

**C1.** `PublishFile` renames the seal and then syncs the directory. If that sync fails, or the 20 s of the ask end just there, the seal is visible and perhaps not durable. The next try finds it, and `sealAnew` goes on to the frames without a sync. If the power goes within a frame, the seal can be gone and the cut frame there: *"the last write was cut off at frame 3"*, UNKNOWN for good, and no work is lost. Part 13 promises that the seal is synced before the first frame. It was so before the cures; the first review missed it. No report that was given is lost. **Cure:** `sealAnew` syncs the directory of the seal, and that above it, before it takes one that is there.

**C2.** Opened by the cure of F5. Before it, the 256 MiB counted every frame. Now `RecoveryKind` frames count nowhere: not the own reports, not the kept ones, not those in a copy, whose bytes another node chose. The seals have 256 MiB for each attempt and nothing over all of them. A report grows with the starts that wrote times the journals, 458 bytes each: by calculation 18 MB at 200 starts and 115 MB at 500. The plan lets one through up to 256 MiB, and a node keeps three for each attempt and reads all of them again. In the test 12 attempts leave 0.8 MB behind a bound of 4 KiB. A node with 2 GiB ends there without memory, and again at each try. **Cure:** a second bound for the bytes of reports and seals together, with an error of its own; the plan counts three reports for a node; a look keeps the references of report frames of other attempts and not their bytes.

**C3.** By reading. The plan takes exactly what the report takes. Without the etcd gate the old authority serves up to `C1`, so a volume just below 256 MiB passes `D1` and one more write makes S1 impossible, behind `C1`. `TOO_MANY_SLOTS` has the same edge. **Cure:** both block some way below the bound.

**C4.** If the control directory was set back, the journal with the report is damaged and etcd is a copy from before the reservation, the floor completes and the authority is open again (in the test). With a whole journal the floor is quarantined. Three things have to go wrong, and part 7 says that a restored etcd needs a new generation. But part 13 says "none is ever deleted" without this exception. **Cure:** one sentence.

## Each cure

| Finding | Result |
|---|---|
| T8 F1 | **Cured.** The journals are read before etcd is asked, and only this launch could promise after that, so no promise falls between. With the attempt or a later one in etcd, or etcd away, the floor stays incomplete over repeated tries, also if every own frame is damaged. No client for etcd is no answer. The price stays: after any attempt that was begun, such a node is out until a person or a successor helps. It could make no report either |
| T8 F2 | **Cured.** A frame that is gone behind the seals of two attempts: refused for the attempt that has a report, a mark for the next one |
| T8 F3, F4 | **Cured.** A place counts as no work only from the first frame of a seal in the same journal, or in a journal that the whole report does not name. No launch writes work behind its seal. The repair reads the seals, and what they name still stands against it |
| T8 F5, F6 | **Cured,** with C2. An append that ended uncertainly still refuses before the disk is read, so "synced once" hides none |
| T7 1 | **Cured.** The survey names its authority, and `Build` compares it and the admitted nodes |
| T7 2 | **Cured,** with C3. No code reads `Retained` of a close report. The 512 bytes of the plan for a frontier are enough (458) |
| T7 3 | **Cured.** The union is the same from both sides and a second time, retires every ID, changes no answer, and refuses an object with two makers, one of an unknown ID, and zeros. A successor starts from it |
| T7 5 | **Cured.** A forged seal needs a frame by A's launch, and no journal of another node can hold one. A seal for another launch, or one without the report before the DECLINE, allows nothing. A second return is refused, so there are no two seals for one grant. A COMMIT of the earlier launch beside a seal that calls the grant open is now a contradiction. That is right: A gave the say away |
| T7 6 | **Cured** in the text |

**Without the key** (by reading): `promiseStartup` is as before; the selection without adoptions and a view without `Adopted` decide as before; the repair reads one more directory, which such a node does not have.

**Ran:** my tests with and without `-race`; the tests of the authors and of the first reviews for these findings once, also in `daemoncli`: green; `go vet`, also for FreeBSD, and the linter on my file.
**Not checked:** a real etcd, disk or power cut; memory at 256 MiB of work; a report of hundreds of starts; FreeBSD at run time; T10 and the rest of the merge.
