# Review of r15 slice 5a: the recovery reads the ordinary writes of other origins

Subject: `r15-one-order-5` at 370b0766, against its base on main (c2c4e368); the measure is
part 10 of the transactions' spec. Tests: branch `r15-review-5a-tests` (3817ba76),
`internal/normalnode/review_5a_test.go`. No product code changed. Host: `vm`. Earlier
parts: [REVIEW-r15-5-text.md](REVIEW-r15-5-text.md) and the files beside it.

## Verdict

**PASS with conditions.** Everything is off, and with the reading on no successor can
begin over such a history: `fsservice.RecoverTransactions` refuses it by name
(`ErrOthersWritesRead`) before anything is kept or built, and it is the only caller of
`origintxn.Recover`. So nothing below can reach a disk in this slice. All three
conditions are due before 5b, which takes that refusal away.

| | What | Due |
|---|---|---|
| O1 | **An answered write is read as nothing.** A's disk comes back in an older state than the write (a restored snapshot, a replica of the disk that is behind) and C's disk is not handed in. A's journal then has neither grant nor certificate, nothing waits, and the recovery succeeds without the write. Before this slice a recovery without C's disk always waited. Nothing vouches for the end of A's journal once A's certificates stand for C's. | Before 5b; the owner's call if it is to be accepted |
| O2 | **The hook in `survey` drops more than C's journal.** Two answered writes; A's disk older than the second grant; C's own journal lost its end before its first choice; C's disk is handed in and says that slot 2 was selected and that A's stream went to frame 9. Since C's journal lost a certified choice, C's sealed disk is taken out whole. The recovery reads one COMMIT, no second write, no error. | Before 5b |
| O3 | **Two recoveries that say otherwise.** C chose COMMIT durably and A lost its power before it had anything of that choice; nobody was answered. Given C's disk in an older state (before the choice or before the fragment), the recovery reads no write; given C's disk as it is, COMMIT. H3 keeps only a slot that was *chosen*; a grant that a recovery took as without effect from C's journal alone is kept nowhere. | Before 5b |

## The questions

1. **certificate.go.** `certifyGrant` takes the outcome and the choice from the
   certificate, refuses two that differ and one that does not fit its grant, and leaves
   every other grant of the node without a choice, so that the selection waits and
   `waitsForDisk` names it. `certifiable` asks for A's journal, A's sealed disk and A's
   launch in `Gone`; it does not and cannot ask whether A's journal is whole: O1.
   `lostChoice` holds a choice in C's journal against the certificate (`STALE` for
   another one). `keeps`: O3, and item 4 below.
2. **The hook in `survey`.** For a node that counts as certified, the sealed disk is
   deleted from the survey and the node is `gone`. With the disk go the check `whole`
   for it, its `Selected` (the "selected beyond the frontier" block), what it says of
   the other nodes' journals, and its `Unread` and `Mark`. For a node whose disk was not
   handed in nothing is lifted. For one whose journal lost a choice (H4) all of that
   is: O2. The smallest form: take the node's own journal out of the comparison and keep
   the rest of what its disk says.
3. **`c.cover(s.Choice)`.** It feeds only the `Sources` of this one selection, so that
   the choice counts as durable; nothing hands it on, and no later reader asks for those
   frames. The write's redo is the grant's `Mutation`, which A's ledger has. The history's
   hash is the same with and without C's disk (the author's test, and mine).
4. **H3's copy.** `Recovered.Volatile` names it; in this slice nobody writes it, since
   the history is refused before `Retain`, and outside tests nothing sets
   `runEvidence.Keep`. With it a later recovery reads COMMIT without C's disk, and also
   with C's disk in an older state (7 of 7 cuts). It is every frame that C's journal has
   of that authority, cloned in RAM, for one slot at most (only the last can lack a
   certificate): as large as C's journal. An older build, or the reading off, refuses
   such a chain before it looks at a copy.
5. **Power cuts and older disks.** A's power at each sync behind C's request, then
   recoveries over: every disk, without C's disk, C's journal without its choice, C's
   disk before its fragment, and the kept copy with and without C's older disk. An
   answered write was never read as no write there. O3 is at 2 of the cuts, both
   unanswered. O1 and O2 need A's disk older, which a power cut alone does not make.
   I cut no power of B or C myself: the author's tests do.
6. **With the reading off.** By reading, as main: `certify` and `certifiable` return at
   once, `c.selections` and `c.uncertified` stay nil, `resolve` returns the same error,
   `slotOf` and `fragment` are the old checks in the old order with the old words. What
   is new without the switch: every `SlotSelection` of a journal is noted, each node's
   frames are indexed by authority (no copy), `OwnWrite` has a field `Origin`, and a
   comment in the allocator. I did not run main beside it.
7. **V1, the stricter form.** `close` refuses any write of another origin behind a
   transaction without an outcome, by its own name, and `RecoverTransactions` refuses
   every history with such a write anyway. Right until 5b.

## What held

`TestLook5aAnOlderDiskOfAWithoutTheOriginsDisk`: with C's disk handed in, the older A is
no loss (COMMIT from C's journal). `TestLook5aTheSealedDiskOfAJournalThatLostItsChoice`:
H4 alone reads both writes. `TestLook5aTwoRecoveriesWithOtherDisks`: 11 cuts, six kinds
of evidence.

## Not checked

The author's runs; whole packages; a closure of more than one volume (a journal that lost
one stream's end and has a later choice in another); `selection.Select` itself; what a
successor's grants (`Baseline`) do to O3 once it has chosen one.

## Runs

My three tests once without `-race`: pass; none has a goroutine. golangci-lint 2.15.0,
strict, on `internal/normalnode`: 0 issues. `gofmt`, `go vet`: clean.
