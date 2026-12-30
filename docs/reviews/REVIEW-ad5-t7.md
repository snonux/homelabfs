# Review of ad5, slice T7: the view of a successor authority

Independent safety review of 2026-12-30: commits 14d4920e, aa3d1608, a32fef12 and 138359cd, as merged at 5d237373 with T8a, T13 and
`authority-first --ordered`. Report only: no product code or spec text changed. My tests are `review_ad5_t7_test.go` in
`internal/normalnode` and `internal/daemoncli`. One that names a finding holds what the code does today, and the cure turns it round.

**Verdict: PASS with conditions.** Nothing holds up the merge: no daemon calls the library, and what the daemon does call (the setting in the
authority) only refuses more than before. Finding 2 is due before anything sends `C1`, 1, 3 and 6 before T11, 4 and 5 before the keys of a takeover may
stand with the ordered port. With whole input of the right authority I found no acknowledged write that the view lacks, and no ID given twice.

## Findings

| # | Severity | Finding | Due |
| --- | --- | --- | --- |
| 1 | **High once wired** | A survey of another authority gives an empty volume, without an error | before T11 |
| 2 | **High once wired** | A takeover ends at 1,365 writes of one launch, and the plan says 4,096 slots. It is found out behind `C1` | before anything sends `C1` |
| 3 | Medium | The digest does not have the ledger, so B and C can agree and know different IDs and objects | before T11 |
| 4 | Medium | The setting is "off" in every file that `authority-first` can write today, and with `--ordered --from-identities` whatever the nodes have | before `--ordered` takes the keys of a takeover, and before `all_origin_nameless_end` is offered |
| 5 | Medium | The DECLINE of an origin that came back quarantines the closure for good | before the restart of C may stand with retirement or takeover |
| 6 | Low | A checkpoint takes away no need for the journals; the text does not say so | with T11 |

### 1. A survey of another authority

`selection.Input` names no authority. `Build` compares each grant with `Old`, but if there is no grant there is nothing to compare. A survey made for another
authority over the same disks passes the frames of `Old` over (`survey`: "another authority's; no slot of this one can be in it"), finds no slot, and nothing blocks.
Seen (`TestReviewT7SurveyOfAnotherAuthorityIsAnEmptyHistory`): six acknowledged writes on whole disks, and a view at slot 0 without a file, with a valid digest
that has the hash of the right old authority. B and C would agree on it. It needs a mistake of the caller, but T11 and T14 have two authorities in hand, and the text
says that nobody can hand in a cut whose blocks they did not look at.
**Cure:** `Build` takes the reports and makes the input itself, or the input carries the authority's hash and `Build` compares it, `Admitted` too.

### 2. 1,365 writes

`survey.Seal` lists the fragment, the choice and the result of each own write in `OriginCloseReport.Retained`, which takes 4,096. The 1,366th write of one launch gives
`ErrTooLarge`. Seen on frames written again under new numbers (`TestReviewT7ReportEndsAt1365Writes`), and once in a world with 1,400 real writes at C, retirements and
checkpoints included; 1,300 went through. A checkpoint does not help: `Seal` lists the slots below it too. The plan counts slots after the checkpoint against 4,096
(`planSlots`) and nothing else, so it lets such a volume through; `S1` comes behind `C1`, and by then the old authority is closed. That is a healthy volume held for
good. This is in T4 and T8, not in T7, but it bounds every history that T7 can get.
**Cure:** first a block of the plan and of `D1` that counts these frames for each own launch. Then a report that needs no list of what lies below the base, or more than one record.

### 3. The digest and the ledger

`View.Digest` has the files, the last grant, its outcome and the setting. The doc comment says "names the whole view: B and C must have the same". The ledger is not in
it. Seen, both with the same digest: a checkpoint with one retired ID more than the slots have, and one that forgot an object which was made and removed below it. `covers`
compares operation IDs only, so the object could be given out again. The first has an
honest way, also without transactions (by reading): A stages a write, its journal has no room for the grant, and A answers `BUSY` and drops it (`AnswerRoomWait`, `Unstage`; also
`denyUnstaged` after `Issued.Stop`). The ID is then in A's checkpoint and in no slot.
**Cure:** `covers` also compares the objects of each grant that it reads. The digest gets a second part for the ledger; if only that differs, both take the
union, which is always safe.

### 4. Who says the setting

The question of the merge: is it written truly?

- **From the configs:** it is the key of A alone. `firstTerms`, what the three nodes must share, does not have it. With another key at C the file is
  built and `authority-register` puts it into etcd, where the cluster ID takes no other; only then `authority-install` refuses at C.
- **From identity files:** the file has no field for it, and `identifiedAuthority` hands an empty `Config` on, so the authority says "off". That is a statement, not
  "not known". With the key on, each node then refuses the file: closed, but the error blames the key.
- **Today both are "off" and true,** as no config with the key gets that far (`TestReviewT7NoToolSaysOn`): the key needs retirement and so checkpoints. The plain way
  refuses those, and the ordered port refuses what they need.
- **So no tool can make a volume with the key on.** Before T7 one could install the file, which said nothing, and then set the key. Now A makes no view. That is safe, but
  [Configuration](../spec/Configuration.md) still tells the reader to set it before the first write.

**Cure:** the setting is one of `firstTerms` and a field of the identity file (a new format number); an old file gives *not known*. And `authority-first` gets a way for a volume with checkpoints.

### 5. An origin that came back

Since the merge of the open write (`record.Adoption`) the next launch of C may write the DECLINE for a grant of its earlier launch. `selection.gather` takes a choice by another
launch than the grant's for a contradiction (`TestReviewT7DeclineOfAReturnedOrigin`), so the closure is quarantined, at every later takeover too. By reading: a checkpoint with
such a claim is refused by `Restore` as well, since `CheckRetired` asks a view that has no `Adoption`. Not reachable today: the restart of C excludes checkpoints and the takeover.
**Cure:** the survey reads A's `LifetimeSeal` and gives `Select` and `CheckRetired` the adoption that it proves.

### 6. What a checkpoint is good for

With the first frame of each journal gone, a build from the checkpoint at slot 4 is refused too (`TestReviewT7CheckpointDoesNotReplaceAJournal`). That is closed and
right today, as trim and retirement exclude each other. The text on T7 should say it, and also that without A's disk there is never a view: the
frontier needs the report of A's node. The comment at `FromDisks` ("after the loss of A") reads as if a lost disk were meant; it is A's memory.

## What I attacked and what held

- **Lost disks and journals** (`TestReviewT7LostDisksAndJournals`): 14 histories, A dead at another step in each. A's disk gone or empty; each disk empty; each journal cut at every
  frame, and begun later. About 470 inputs, the number differs a little from run to run: some 260 views, each with all that a client was told, and 210 refusals. Never a view without A's disk; with an empty one, whose node
  reported, always one, from the fragments alone.
- **Two nodes, one view:** 12 builds with the disks in other orders are equal in every field, ledger included, with both settings. Files, names and payloads are those of A's own last view.
- **Who gives an ID twice:** the IDs and objects of slots without effect are used up. A request that is refused before `Stage` leaves none in a permanent ledger (`PlanIdentity`); one that is dropped after it does (finding 3).
- **Room** (by reading): A's private intent has the whole command and is longer than the one that names the grant, so the bound of a claim cannot refuse here what A took. The floor is never below A's.
- **An authority with zero, a foreign digest or that of an emergency exit** is *not known*, never "off"; then only a checkpoint can say it. An emergency successor has another recovery generation and does not pass through `KeepsSettings`.
- **Open handles and locks:** none go over. A file without a name stays as an object, or ends with the key, as at A. No lock of a client is in a view, so there is none to carry.
- **Cost:** 1.6 ms a slot, 2.0 s for 1,300. `certificate` walks through all selections for each slot, so it is a square, but the bound of 4,096 slots is small. All frames of three disks are in memory at once: `maxHistory` of T8 bounds that.

## What ran, what did not

My tests alone, on Linux, and once with the race detector, but for the lost disks and the 1,365 writes. `go vet` also for FreeBSD, and the linter. Not checked: the view
in a real daemon or on a real disk; a real verifier (T12); more than one volume; transactions; the third authority (T14); a client that repeats an ID at the new
A (T12). There, an ID that was refused without a slot is unknown and would be done: the origin must not send it again. I did not repeat the author's runs.
