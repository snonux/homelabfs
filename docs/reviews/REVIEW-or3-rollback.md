# Review of or3: a volume goes back to a snapshot set (R1 to R6, R8, and with transactions)

2026-12-31, by two independent reviewers who changed no product code: the first over R1 and R2, the second over R4, then over R5 and R6, then a second
look at all cures on the merge 81fa225d7. The design is [Rollback in the daemon](../design/Rollback-in-the-daemon.md). The reviewers' tests are part of
the suite: `TestReviewOr3*` and `TestRv*`, in `internal/coord`, `internal/daemoncli`, `internal/recovery/rollback` and its `olddir`. This text names
what was found; each test says what it holds.

**Verdict: every finding is cured, and nothing is known by which confirmed writes are given up without a word, or the old volume serves again.**

| Slice | What was found | Cure |
| --- | --- | --- |
| R1, R2 | A lost before its first two frames reached B and C closed the volume for good (`TestReviewOr3AIsLostBeforeItsFramesCame`) | B and C put these frames, which are in the record of the rollback, into their copy before they open a journal |
| R1, R2 | `takeover-base` did not work behind a rollback; the record of the rollback was not synced; the join record came behind frames; the check did not compare the cut; an unknown earlier answer read as "nothing was done" | each one cured; the last is an error now, also behind later takeovers |
| R4 | `L2` took what `L7` could never write: too many predecessors | the same limit at the plan, `L2` and `L7` |
| R4 | A disk lost behind `L2` left the volume held for good | `--gone NODE` with the superseded plan, for one node ([a disk that is lost](../design/Rollback-in-the-daemon.md#a-disk-that-is-lost)) |
| R4 | A takeover in the middle, in an etcd that was restored, blocked every plan | a plan can name it, and `L2` takes its reservation |
| R4 | More ended generations than one plan names; a policy of before the rollback put back behind `L7` | a limit of 48 with a clear refusal; `PutPolicy` refuses the old generation |
| R5 | An order for one of two old directories of a node was taken by the other; an authority file outside of the control directory could be missed; a journal that the node wrote itself and that is gone was not noticed | the order names the whole statement; both are refused |
| R6 | A plan of "begin again" said nothing of writes since a rollback that was committed, taken over and served; a plan that no `L6` could write | what may have served is counted and has to be named (`--served`); the plan is refused at `L0` |
| Second look, H1 | A takeover named twice in `--supersede` switched the count of the directories off, so a missing statement was not noticed (`TestRv2ATakeoverNamedTwice*`) | each name counts once |
| Second look, H2 | No way back to the old set behind a finished rollback whose A had lost its disk, though a takeover had ended that authority (`TestRv2ALostDiskOfAFinishedRollback`). Failed closed | a committed rollback counts as its authority |

**A named takeover that activates between the plan and `L2`** does not get through: `L2` is a conflict. Behind `L2` the hold refuses its activation
(`TestRv2ANamedTakeoverThatActivates`).

**Limits that stay:** 31 predecessors, 48 ended generations, 32 superseded names; two nodes lost behind `L2`; what only a lost disk knew is not in the
count of lost writes. Real ZFS and a kernel client came with [R7](../design/Rollback-in-the-daemon.md#seen-in-vms). **Not checked:** a power cut in the middle of a rollback. A set with transactions has a
section of its own [below](#snapshot-sets-with-transactions).

## R8: pack and seal

2026-12-31, an independent review of `10152ad29` and a second look at `a7a6f4b30`: "agreed". No way was found to seal a set whose volume would not come back.
Tests: `review_or3_r8_linux_test.go`, `review_or3_r8b_linux_test.go`.

| Finding | Severity | Cured by |
| --- | --- | --- |
| Behind a takeover no set of the successor could be packed: only the installed authority was read | High, failed closed | the successor's file beside it is found by the hash in the `CUT` |
| A damaged export of etcd was sealed as `RECEIVED_VERIFIED` | Medium | a sum in the papers; the export is decoded and compared |
| The text promised that changed archives would not fit the records | Medium | "What `seal` cannot see" |
| `pack` called an archive good whose slip was there, though it was gone or cut | Low | it is read again |
| A wrong allowlist was noticed only at `seal`; an equal end written twice was refused; the directory got its name though its sync had failed; leftovers | Low | each cured |
| A full pool under a daemon that serves; a seal in `SET.part` after a crash; GUIDs that nothing received | Low | said in the text |

## Snapshot sets with transactions

2027-01-01, an independent review of `fe3b2d8f1` ([part 24](../spec/Transactions/24-a-set-with-transactions.md)). No product code was changed.

**Verdict of the first look: BLOCK, until 15, 16 and 17 are cured.** No way was found to capture a set that lacks a change or a transaction that
a client was told of, and none by which two authorities act. The cut, the check, the authority of a rollback and `withoutBooks` hold. What did not hold is around them.
The tests are in `daemoncli/review_or3_txn_lab_linux_test.go`. **All five are cured the same day**, the tests of the findings pass, and the second look at the cures agreed (by reading; its one remark is in part 24, item 3):

- **15** as proposed (`olddir/named.go`). **16** as proposed (`CatchUpOptions.Snapshots`). **19** as proposed.
- **17** by the recovery generation: behind a rollback the command takes a number only with `--generation`, and its session has the generation in its name
  ([part 21](../spec/Transactions/21-the-command.md), item 10; `TestTheTransactionCommandBehindARollback`). No list of old numbers is kept.
- **18** by the authority: it has one generation for itself and its volume only behind a rollback, and a takeover keeps both (`wentBack`). A node that was started again behind such a takeover still says "not ready", as with every takeover with transactions.

| | Finding | Severity, due | Cure |
| --- | --- | --- | --- |
| 15 | **No volume that ever had a session for transactions can go back to its set.** `rollback-state` at B says "this node wrote it, something here names its frame N, and it is gone". The frame is B's acceptance (kind 5) of a slot of A's own. B keeps those in memory only, and A's certificates name them. `reader.own` in `olddir/journals.go` takes the name for a journal that was lost. One session is enough (`TestRvTxnAStatementBehindOneTransaction`). The author's tests of the commands have no session, so they did not see it; the run in three VMs of 2027-01-01 ended with the same words | High; before the merge. Fails closed | Count no name of the kind `NormalAcceptanceKind` in `written`, or in `own` |
| 16 | **Behind the first set A never trims its own journal again,** also once the set is discarded. `ownEvidencePins` keeps the records of a set until the node's book says that it has them, and `belowStarts` gives the trim no book (`CatchUpRetention.Records` is nil). Part 24, item 3, says that nothing waits for a set. The journal grows until its 1,024 instances or the disk are full, or until it is more than a takeover makes a report of (256 MiB), and `holdsRecords` keeps it behind a takeover too. The next A has the same, as the end of a held set is in its journal (`TestRvTxnTheTrimGoesOnBehindASet`: 8 of 9 journals and copies are trimmed, and without a set 9) | High; before the merge. A healthy volume stops for good | Give `belowStarts` the book of the daemon as `Records` |
| 17 | **A transaction of before the rollback is done a second time.** The command `transaction` has one session for the whole life of a volume (`transactSession`), and no launch in it. The new authority does not know it, so `status` of a number whose rename is in the set says `never_asked`, and the same command again is done again: in the test it moves a new file over the one that the first run had moved there, whose content is lost (`TestRvTxnTheCommandBehindARollback`). Part 24, item 5, says that an ID belongs to a launch and that whoever asks hears that the volume went back. Both are wrong for this session | High; before the merge | Keep for each session the highest number that the start has used, in the base of the rollback. Up to it the answer is "the volume went back, not known here", and nothing is done. Or put the recovery generation into the session and make the command name it |
| 18 | Behind a rollback **and** a takeover, `EarlierAnswer` says "nothing was done" for an ID of before the set; under the rollback itself it says that it does not know. `inheritedRuns.answer` has no `RolledBack`. This was a finding of R1, and its test fails with `HFS_TAKEOVER_TRANSACTIONS=1`, also as it waits for an answer of the next launch, which stays "not ready" (`TestRvTxnTheAnswerBehindARollbackAndATakeover` is the first half). The one caller, the mount, asks only for IDs of its own launch | Low; before another caller comes | Keep "came of a rollback" in what a successor with transactions begins with |
| 19 | `keepstore.ReadStart` ends at the first note that it cannot read, though its text says that nothing else in the directory matters. Which note comes first is up to the file system. So a set is refused, and the hold tool refuses a snapshot, for damage in a start that nobody needs (`TestRvTxnDamageBesideTheStartOfTheSet`) | Low; before use on the lab. Fails closed | Go on to the next note, and tell of the damage only if the start is not found |

**What was tried and holds**

- **Four sets while clients of B and C write and sync and a third moves files** (`TestRvTxnSetsUnderLoad`): each set has every name and move that was told before its cut, no move twice or
  half, and nothing that was asked for later. The starts go on behind them, over the records of syncs too.
- **The gate.** A run asks it under the lock of A's stream, so none is between the question and the drain. The first run of a successor passes, and the drain and `Unfinished` wait for it. Every wait has an end.
- **`withoutBooks`.** Which payloads can name a book was read one by one. The sources of a sync and of a run name choices, results, certificates and barriers only, a report of a lifetime does not occur
  with transactions, and frontiers go with what they name. `verifyFrames` still has every frame. Two takeovers behind a held set pass over many starts (`TestRvTxnTwoTakeoversBehindAHeldSet`).
- **Takeovers behind a rollback:** one before the first change, the lost node back, 150 changes, and a second one (`TestRvTxnTwoTakeoversBehindARollback`). B started again alone does not begin with the files of
  the set once more, and a takeover with the journals of A has every answered write (`TestRvTxnBIsStartedAgainBehindARollback`). A second rollback, to a set of the restored volume (`TestRvTxnASecondRollback`).
- **Damage:** one byte of each part of the start, in every directory, is noticed (`TestRvTxnDamagedFilesOfTheStart`).
- **Volumes without transactions:** `dropBases` reads the authority file now and removes nothing if that is damaged. Nothing else was found that changed for them.

**Not checked:** real ZFS, FreeBSD and VMs; a power cut within the cut of a set; a full disk; how long A's journal of finding 16 takes to fill (read, not run); the race detector.

## Without the partner's disk, and behind a takeover with transactions

2027-01-02, by an independent reviewer on `a1ea922dc`. **No way was found by which a confirmed write is given up without a word or the old volume serves again; every finding failed closed.** Its tests are `TestRvGone*`, `TestRvFill` and `TestRvHandedWithoutTheStart`.

| | What was found | Cure |
| --- | --- | --- |
| 1 | The VM test of a cut wanted pins for a set that ended before its `CUT`, so all behind it was not seen, and a page said that it was | The test, and a run to its end before the page says so |
| 2 | Behind `disk-fill --new-disk` of a partner that never served, no rollback could be planned: the plan missed a journal of the authority before, which the fill does not bring | The statement says what `disk-fill` recorded (`Filled`), and the plan leaves those out. The second look: a launch has one ID of its journal under each authority, and a fill that is given again recorded some launches before. So the mark names all launches of the lost disk, and each journal counts with its authority |
| 3 | A rollback that supersedes one of rule 3 could miss the statement of the new disk without a word | The lost directory does not count as one that has to be there (`Uncounted`) |
| 4 | With an etcd from before an earlier rollback, `--gone` alone is taken beside it, and the page said that it is refused | The page. A refusal was tried, and the second look found that it led in a circle; no harm was found in the way as it is |
| 5 | `keepstore.Handed` took evidence without the start that it names, which `Take` refuses | Both use one check (`belongs`) |
| 6 | A later fill of the same disk without `--new-disk` overwrites the mark, and then `rollback-state` refuses as before | Open, fails closed |
| 7 | The pages did not say that the command cannot check whether a takeover could still begin, nor that `takeover-base --new-disk` is refused behind a rollback | The pages |

Held: a stored successor that the lost node leads or is the partner of, a takeover that is under way and commits before or behind `L2`, a second lost node, a volume that went back before, a rollback that is begun again.
**Not checked:** the third node given up, beyond what it names; the race detector.
