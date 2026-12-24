# Review of the design "The space of an object without a name" (`tg5-orphans`, `0b7e6a8b`)

Text only: the last section of `docs/design/Core-client-receipts.md`. No product code was changed.
Tests: branch `tg5-orphans-review-tests` (`d68b9eaf`), on top of `0b7e6a8b`.

## Checks

- Rules 1 and 2 rebuilt as a throwaway prototype (a build overlay, in no branch), on for every view with a ledger, as the text says.
- Three tests that pass on today's code, and one that is skipped until the rule is there:

| Test | Today | Prototype |
|---|---|---|
| `TestAttackEndingTakesOnlyTheNameless`: 16 seeds; two nodes link, unlink, rename over, create and write on three names; half with a lost session; a second view replays from a checkpoint in between | pass | pass, 3 runs |
| `TestAttackEndingInATransactionView`: three cross-volume renames, then a restart | pass | **fails** (C2) |
| `TestAttackEndedFilesLookLikeAnyOther`, `TestAttackReplayWithTheOtherRule`: files and redo with and without the rule; the rule is modelled in the test | pass | not needed |
| `TestAttackEditorsKeepTheVolume`: four more ways to save, 60 saves each | skipped | pass |

- The names, receipts and `rtg5` tests of `normalnode` and the packages `logicalview` and `checkpoint/...` on the prototype.
  Not run on it: the other tests of `normalnode`, and all of `fsservice`.
- Quick set of the test branch against `0b7e6a8b`: PASS, 167 s. No full suite, no lab.

## BLOCKING

None.

## CONDITIONS

**C1. The rule needs a switch of its own. Due: with the slice.**
The text says two things: the rule is on "when A's view has a permanent ledger", and a baseline of version 1 to 3 "is read without the rule".
A baseline of version 2 or 3 can only be restored into a view *with* a ledger (`ErrNeedsLedger`), so the first sentence turns the rule on for it. Steps:
1. Software of today: a file loses its last name, a checkpoint K is made, then a client writes to the file by its ID. That write is acknowledged.
2. Software with the slice restores K and replays. The first slot drops the object; the acknowledged write is then refused.
The same with a removed name that comes back: its redo says "found revision 2", the replay has nothing there: `Stale`.
It is closed, never wrong bytes, but acknowledged writes cannot be replayed. So: a flag of the view, fixed when the authority begins, and carried
in the baseline **and** in the view's recovery form (`WriteRecovery`), which has no mark today.

**C2. Not in a view that also serves transactions. Due: with the slice (refuse or switch off); solved before transactions and the key are allowed together.**
The transaction path uses the same projection in the view, but its recovery replays with `storage.Project` outside the view. On the prototype:
rename over a file of the other volume, rename back, rename again, restart: `replay request 2: STALE`, and the service does not come back.
The daemon refuses transactions on this path today, so nobody can hit it now. The flag of C1 must be off, or refused, for a closure with transactions.

**C3. The mark may not hang on the receipt floor. Due: with the slice.**
"Version 4 is 3 with this rule" leaves a gap. `baseline.version()` picks 3 only when the floor is not 0. Before the first retirement the floor *is* 0,
and a checkpoint with the rule would be written as version 2, which older software takes. Nothing in the files shows it: they are plain catalog 1.0,
and a new view accepts them and no longer knows the ended ID (`TestAttackEndedFilesLookLikeAnyOther`).
So version 4 is every baseline of a view with the rule, floor 0 included, and `logicalview.New` must not take such files as a fresh start.

**C4. Eight tests change, not five. Due: with the slice, each named in its commit.**
On my prototype these fail. The text names none of its five.

| Test | What must stay |
|---|---|
| `TestClientRename`, `TestClientNameRaces`, `TestClientNameSessionLost`, `TestRtg5bOldRequestFitsAgain` | all but the line "0 links", which becomes "not found". No main statement is touched |
| `TestClientUnlinkOfAFileInUse` | its subject is reversed. New: a write is either acknowledged before the slot of the UNLINK, or `NotFound` and in no claim |
| `TestClientNamesOnAFullVolume` | the UNLINK makes the room itself; the detour by TRUNCATE goes |
| `TestRtg5bRenameOverAWrittenFile` | "no acknowledged byte is lost" may not just be dropped. Where the RENAME was not done: read as today. Where it was: compare with the claims, and show that the new file has none of those bytes |
| `TestRtg5bSavesUntilFull` | ends at the ledger, not at the bytes (C5) |

**C5. The proof "until the ledger ends them" needs the daemon's rolling journals. Due: with the slice.**
In the default test world one origin's journal takes 4,096 frames. After about 817 operations (272 saves) a call hangs, with or without the rule:
817 plain overwrites on today's code do the same. With the option `rolls` the prototype gets to the end.

**C6. The decision belongs in the text. Due: before the design is merged; the operator text with the slice.**
The last bullet still asks. It is decided: yes. Proposed wording:

> **Decided (2026-12-24):** a program in another guest may get `STALE` when the file it has open is replaced or removed, as the NFS front end
> does today. This includes bytes that the program had already saved with `fsync`: it cannot read them back through the open file.
> Programs in one guest are not affected, as their guest renames the file to `.nfs…` first.

The lifetime sentence in Handles and locks and the row in Durability part 1 must say that they do not hold on this path.

## NON-BLOCKING

- **N1.** `projectOperation` checks the payload sizes against the limit before any later step can drop an object. A rule placed after `Project` would leave
  a RENAME on a full volume at `NoSpace`. The text has this under "To prove"; the place in the code should be named too: inside, before that sum.
- **N2.** The row "software without it: closed, not wrong" holds only once a removed name comes back. Until then the older software goes on
  with other files and another digest, and says nothing. This makes the mark (C3) necessary, not only convenient.
- **N3.** "About 10,900 saves" is for three operations a save. A save with a backup or a lock takes five: about 6,500.
- **N4.** A handle that `Restore` finds without its object refuses the whole view. On this path only A's own plan opens handles, and closes them inside the plan,
  so it cannot happen today. It is one more reason for the FUSE exclusion under "What stays".

## What holds

- **Hard links.** An object with a name left never went, in any seed: names, link counts and bytes equal the model made from the claims alone.
- **RENAME over a name while a LINK is queued.** A orders them. LINK first: the object keeps a name. RENAME first: the LINK is `NotFound`.
- **A write granted before the end and published after it** does not exist. A view has one pending slot and refuses the next until it is published.
  With the rule no claim changed an object after its end (0 in 3 runs); without it 114 did in one run.
- **A repeated operation.** The ledger refuses a used ID, for operations and for objects. A name made anew is a new object, and a request names the object it saw.
- **A takeover between.** The replay from a checkpoint in the middle has A's files exactly, with lost sessions too, when both sides have the rule.
- **Older software and version 4.** It compares the version before it reads any file and refuses it as "unknown version".
- **"An editor saves by rename" is really ended**, for space. Prototype, rolling journals, a ledger of 1,000: one temporary name and a new one
  each time both go on for 333 saves, until the ledger is full, with the volume at 6 KB. A kept backup, a backup that is removed, a second link as backup, and a
  lock directory with two nodes also stay level (at most 9 KB after 60 saves). Rules 1 and 2 are both needed, as the text says.
  What is left is the ledger, which ends the volume for good, and the room for the old and the new copy at once. The text says both.

## Verdict

**PASS with conditions.** The rule is right, and the smallest slice does what it is for. C6 is due before the text is merged, C1 to C5 with the slice.
The second half of C2 is due before transactions are allowed with the key.
