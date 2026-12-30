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
