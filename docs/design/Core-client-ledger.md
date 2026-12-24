# A's ledger of operation IDs and objects (task 9d5, slice 6c3)

Built, off by default. Part of [Client I/O through the distributed core](Core-client-io.md).
Read it before changing `internal/logicalview/ledger.go` or `identity.go`, or before a view is
built from anything but an empty baseline (`6d`, `6e`, `ad5`).

**What it is.** The view on A remembers every operation ID that was granted, and every object that was
created with the operation that created it. **No entry ever goes**, and there is no function for it: a forgotten ID
would let a repeated request act twice, a forgotten object ID could be given out again. So the
ledger is bounded by a stop. With the key `all_origin_retirement` it takes 32,768 IDs and 32,768 objects
(`logicalview.Limits.Ledger`); without it 128 of both, as before.

**A full ledger is the end of writing on the volume.** Every mutation is refused with `NoSpace` before
anything is looked at, deletes too. Reads go on. Neither a restart nor another authority helps, and a
larger number would be a change of the software. What stays is to copy the files to a new
volume. One client that writes once a second gets there in about nine hours, so the key is for
disposable volumes until the clients' request numbers have a floor ("Request IDs" in Core-client-io.md).

**A refused request costs no entry (D2).** With the key:

1. The planner asks for the ID first, before permissions and names (`AskLedger`). A known ID is
   `Stale`, so a repeated CREATE does not end as `Exists`.
2. The plan only checks ID and object (`PlanIdentity`).
3. `View.Stage` enters both, in the same step that makes the candidate and after its last check. Only then
   can A write a grant, so no grant exists whose ID the ledger does not have.

A client that repeats a write on a full volume for ever therefore changes nothing. A slot that was
granted and then declined, or whose grant found no room in A's journal, keeps its entry; declined ones are
counted (`without_effect`, since the view was made). Without the key the plan reserves, as before, and refused requests
use the 128 up.

*Its price:* the ID of a refused request is not known afterwards. The same frame a second time is a new
request. No origin sends a REQUEST twice today; who gives clients request IDs of their own must close this.

**What the operator sees.** A's log has one line at 50, 75, 90, 95 and 100 %, each once for a view; a jump over
several is one line. `replication-lag` of the admin socket has `ledger`: IDs, objects, limit, percentage of the
fuller part, and `OK`, `WARNING(ledger)` from 90 %, or `STOPPED(ledger-full)`. The clients see `NoSpace`, as on a
full volume.

**What it costs**, measured at a full ledger:

| | Bytes per entry | At 32,768 | Counted in |
|---|---|---|---|
| Ledger, and the copy that a checkpoint takes | 65 + 97 | 5.3 MB | memory arena, taken whole when the view is made |
| Recovery: the JSON (430), what it decodes to, the ledger | 648 | 21 MB | recovery arena, four times the line above |
| A's answers table (6c1) | 364 to 381, counted as 512 | 17 MB | memory, as a lease of its own while the closure lives |

- The recovery arena of the daemon needs 73 MB of its pool with the key, so that pool is 96 MiB for one volume then
  instead of 64. The design had expected the 2 MB of the bare ledger; the JSON of the baseline is what costs.
- The answers table was in no budget. Each slot has an ID of its own, so the ledger's limit is the table's
  too. It is counted without the key as well (128 entries, 64 KiB).
- A new entry takes up to about 30 µs, the copy under A's stream lock 6 ms.

**Restore with a permanent ledger** takes a retired ID (state 3) whose claim the checkpoint still carries: the
claim is checked and not made live again. It refuses a ledger over its limit, an ID or object twice, an object
of an unknown operation, an object of the image that is missing, a claim whose ID is missing, an open claim that is
called retired, and a live ID whose claim is lost. Without the key it refuses state 3 with a claim, as before.

## What must stay, and for whom

- **`ad5` (another authority), `6e` (data served after a restart) and `6d` (A alone comes back; a new launch does
  not start a new ledger).** All IDs and objects go over to the next view unchanged, each object with its
  operation. The ledger is in RAM, and a checkpoint at K has it only up to K. So who builds the next view must
  enter the ID and the object of **every grant after K** too, before the first new grant.
  `TestLedgerKilledAtEveryStep` shows that the checkpoint alone does not know them.
  - *In which state.* A grant that is decided without effect, or whose effect will not be applied: retired (3).
    One that is **undecided, or whose effect must still be applied: reserved (1), its object with its own
    operation**, or it is entered by its own replay. `Stage` refuses an ID in state 2 or 3, and an object that no
    or another operation owns: entered so, an acknowledged write could not be replayed
    (`TestR9d56c3EnteredGrantCanStillBeApplied`). That fails closed, but it blocks the recovery.
  - *From which journals.* Not from A's stream alone: it can be lost, or its copy behind. The grants inside the
    origins' fragments (`GrantBytes`) count as well, in every copy, gated and quarantined ones included. If one stream
    cannot be read to its end, the ledger is not known to be complete, and no new grant may follow.
  - *How.* No function hands a ledger over to another authority yet: `Restore` wants the same authority hash,
    and `New` knows only what is in a baseline. `ad5` must build one.
  - *Transactions* are not in it. Their claims are derived from the transaction's ID and are not the operation of a
    grant. They exclude the client path today; who lifts that must enter them as well.
- **`6c4`**: `Restore` still refuses more claims than the view takes; and a checkpoint writes the whole ledger as JSON,
  about 14 MB each time at a full one, while the producer's encoding is in no budget. The compact form is part of 6c4.
  So is **a checkpoint at the stop**: one is due only after 16 new slots, and a full ledger gives no more.
  Up to 15 published slots, and their IDs, then stay out of the last checkpoint for good. They are in the
  journals, so nothing is lost, but this volume is about to be copied away. With a full ledger any published slot above
  the current checkpoint's makes one due. Test: a ledger that fills 1, 15 and 16 slots after a checkpoint; the
  last checkpoint has every ID, and no further one is written.
- **`6c5`**: until the view retires, it takes at most 63 claims, so the daemon cannot fill this ledger yet. No limit falls with
  6c3; only refused requests stop costing one.
- **The key, once on, stays on for good for that volume**, however few entries it has. Without it `Restore` refuses more
  than 128 entries, and also any checkpoint that carries a retired claim. Nothing is lost then, but A cannot restore until the key is on again.

**Tests.** `ledger_test.go` and `ledger_internal_test.go` (the ledger against the three maps it replaced, limits, Restore, room),
`logical_ledger_test.go` (the planner's order), `client_ledger_test.go` (a client that retries on a full volume
and a full view, a full ledger beside readers, the session lost at every message, A killed at every step of a
publication, the seeded model, the answers table), `r9d56c3_test.go` (the review's: the key off as before, a queue at the
bound, one ID one effect, a hung copy), `ledgerlog_test.go` (levels, three real daemons, the
daemon's budget with a full ledger).
