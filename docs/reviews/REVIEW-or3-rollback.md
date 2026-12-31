# Review of or3: a volume goes back to a snapshot set (R1 to R6, and R8)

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
count of lost writes. Real ZFS and a kernel client came with [R7](../design/Rollback-in-the-daemon.md#seen-in-vms). **Not checked:** a power cut in the middle of a rollback; a set with transactions, which is refused.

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
