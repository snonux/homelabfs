# Review of the text of r15 slice 5: part 10 of the transactions' spec (a mixed chain)

> **What:** my review of `docs/spec/Transactions/10-one-order-mixed-chain.md` at 9604021b on
> `r15-one-order-5` (against a60012a1). Nothing is built, and I ran nothing. **When:** before
> step 5a is begun. **Sections:** verdict and conditions; 1 the histories; 2 the view; 3 the
> checkpoint; 4 the steps; 5 the defaults; what I did not check.

Beside [REVIEW-r15-4d6.md](REVIEW-r15-4d6.md). No product code, no tests: each history
below is small enough to read. Host: `vm`.

## Verdict

**PASS with conditions.** The main rule is right: O's durable choice decides, a choice in
O's journal counts, a grant without a choice is empty only on a proof, and nothing waits
on a clock. Every error that I found fails closed but one (H1), and that one cannot
happen with the code of today. Each condition is a change of the text.

| | What | Due before |
|---|---|---|
| H1 | "A's certificate decides when O is gone" is sound only if A's journal has every grant and certificate that led to an answer. That is so today because the allocator syncs each frame of A before it is sent (option (a) of G-13). The spec's delegated decision is (b): A's grant need not be durable, and "A's durable tail never proves a grant absent". Part 10 names neither. | 5a |
| H3 | What a successor decided from one disk or from RAM must be durable where the next recovery reads it, before it serves. The text says so for A's own writes (`Volatile`), not here. And a choice in a copy of O's stream on another disk must count, as B's copy of A's stream does in part 9. | 5a |
| H4 | "A certificate against a journal of O that has no choice: `STALE`" is the wrong side. The certificate proves that O chose; the journal lost its end. | 5a |
| V1 | Item 3 says that the evidence cannot show an ordinary write behind an open transaction. Part 6, item 3 makes that history on purpose and leaves it to slice 5. | 5b |
| B1 | Item 4 (the one base, and the end of today's refusal of a lower base) is in no step. | 5b |
| K1 | The checkpoint's list is short: sessions, floors and affinity copies, the digest of the history at its place, and the open transactions of an earlier authority, which are not "none". | 5c |
| K2 | The text does not say until when the result of an ordinary write may be asked for, so it cannot say that a trim below a checkpoint loses none. | 5c |
| S1 | Between 5a and 5b the recovery reads writes that the view does not apply. Slice 3a had a refusal by name for that (`fsservice.OwnWritesRead`); 5a names none. | 5a |
| S2 | A checkpoint needs a version: one of a build before 5c must not be a base for a recovery, and an older build must refuse one of 5c and not take its image alone. | 5c |

## 1. The histories (A sequencer and M, O the other origin, B; A is gone)

- **H1, an answered write is lost.** Only under option (b). O's write w runs to its end
  and the client is answered; A's grant and certificate are in A's journal and not yet
  synced. A loses its power, then O's disk is lost. A's journal has no grant of w and so
  no grant without a certificate; nothing waits; the successor begins without w. With
  (a) the certificate is durable before O hears of it, and w is decided COMMIT.
- **H2, a refused write appears.** I found none. A NO_EFFECT certificate rests on O's
  durable DECLINE; a write without a grant leaves nothing; a client that waited hears a
  doubt, and a COMMIT that it never heard of is no refusal.
- **H3, two successors decide differently.** O synced its COMMIT, A accepted it in RAM
  and lost its power before the certificate. Recovery 1 reads the choice in O's journal:
  COMMIT. S1 serves and shows w. S1 loses its power and O's disk is lost. Recovery 2
  reads every predecessor again: a grant without a certificate and without O's journal,
  which "waits for O's disk", for ever. S1 said COMMIT, S2 says nothing. No write is
  lost, but a closure that served is dead. The same with a choice that only A's seal had.
- **H4, the answer depends on which disk is shown.** A's journal has the certificate; O's
  disk lost its end and has no choice. Shown: `STALE`, for good. Not shown: COMMIT. A
  refusal that goes away when a disk is hidden invites that. Another choice than the
  certificate names is a contradiction and stays `STALE`. With "none" the certificate
  should decide, and O's journal then is not whole, so its other grants wait.
- **A second crash while the recovery runs,** before the successor serves: the next
  recovery waits or decides the same; nothing differs as long as nothing was served.

## 2. The successor's view

The order (by authority, then serial) and the answers table are right. V1: at a takeover
with an adopted transaction without a decision and no word from B, the first run is
taken back, the others' writes go on under the successor, and "the next `Recover`
aborts them ... and must read past an authority without phases (slice 5)". The next
restart has that evidence. If item 3 refuses it, the closure never recovers; if `Recover`
aborts the transaction first, it is not open. The text must say which, with a test of
that history. Only within one authority does a run hold the closure.

## 3. The checkpoint

Cutting between slots only is right. K1: a successor's first run holds the setup records
of the old chain, so a recovery from a checkpoint needs them; a later grant names the
digest of the history before it (`Baseline`), which a recovery that starts at the
checkpoint cannot compute; and after a first run that was taken back (V1), or while one
with a decided COMMIT waits for B's word, a transaction is open below every place. K2:
the checkpoint carries the outcomes of transactions and the table of identities, so
below a trim an ordinary write's result is nowhere. A repeat is refused as a repeat,
which is the default of part 9 for a successor; the text should say that it now holds
without a takeover too, or keep the result.

## 4. The steps

S1 and S2 above; B1. All of it is behind `runs`, so only a test world can run a build
between two steps, but there S1 loses writes in silence. 5d after the key is safe:
`ExportTransfer` keeps refusing.

## 5. The two defaults

- *The certificate alone decides:* right as a rule, and it narrows the gap that the
  replication spec accepts. It needs the owner for one thing: it fixes option (a) of
  G-13, which the spec calls not settled. With (b) it is wrong (H1).
- *No checkpoint inside a run:* right, and needs no owner. Its price is that a run that
  never ends (a lost O or M) also ends the checkpoints, and so the trims.

## Not checked

The code of `origintxn.Recover` beyond `witness.go` and the input's comments; whether a
transaction that the recovery aborts counts as open in slice 3b's refusal; the model of
part 3; parts 1, 2, 4 and 7. No history was run.
