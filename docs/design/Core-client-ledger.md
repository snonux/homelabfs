# A's ledger of operation IDs and objects (task 9d5, slice 6c3)

Built, off by default. Part of [Client I/O through the distributed core](Core-client-io.md).
Read it before changing `internal/logicalview/ledger.go` or `identity.go`, or before a view is
built from anything but an empty baseline (`6d`, `6e`, `ad5`).

**What it is.** The view on A remembers every operation ID that was granted, and every object that was
created with the operation that created it. **No entry ever goes**, and there is no function for it: a forgotten ID
would let a repeated request act twice, a forgotten object ID could be given out again. So the
ledger is bounded by a stop. With the key `all_origin_retirement` it takes 32,768 IDs and 32,768 objects
(`logicalview.Limits.Ledger`); without it 128 of both, as before.

With `all_origin_transactions` and `all_origin_nameless_end` the ledger has one entry for each launch of a node and not for each change, and A's answers go once every node has them
([Transactions, part 23](../spec/Transactions/23-no-end-of-the-ledger.md)). What follows is about volumes without them.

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
request. No origin sends a REQUEST twice. The optional local retry path below also keeps denials.

## Numbered mutations

Only tests set `ClientOptions.Numbered`. It excludes runs, checkpoints and retirement.
One trusted adapter on an origin other than A gets one session from `MutationSession`.
The adapter uses consecutive numbers from one and supplies the same ID on retries to
`DispatchNumbered`. It uses a fresh completion each time. The REQUEST carries the
session and number to A. The operation and any allocation still get their own IDs.

- The mutation worker checks the ID before any name lookup or submission. It accepts
  one-step mutations including exclusive CREATE and WRITE. Reads, Sync and changes
  requiring name resolution at the origin are unsupported here.
- It keeps at most 32 original commands, credentials and answers for the installation.
  Exact repeats get the same answer even after a later mutation. Changing the command
  or credentials under the same ID, or skipping a number, gives Invalid. At the limit
  new numbers get NoSpace. Nothing is evicted. A refusal by DispatchNumbered itself
  speaks only for that dispatch. The caller must keep the original ID.
- A submitted operation in doubt answers IO, also to duplicates already queued at
  shutdown. It blocks later numbered submissions. Its protocol may finish later.
  The cached IO does not resolve that uncertainty.
- Another origin or installation refuses the session. Even reinstalling the same
  authority invalidates it. The history is local to this process. There is no
  cross-origin lookup, durable result recovery, session retirement, NFS mapping or
  public key for this path. Ordinary Dispatch still makes every call a new operation.


**What the operator sees.** A's log has one line at 50, 75, 90, 95 and 100 %, each once for a view; a jump over
several is one line. `replication-lag` of the admin socket has `ledger`: IDs, objects, limit, percentage of the
fuller part, and `OK`, `WARNING(ledger)` from 90 %, or `STOPPED(ledger-full)`. The clients see `NoSpace`, as on a
full volume.

**What it costs**, measured at a full ledger:

| | Bytes per entry | At 32,768 | Counted in |
|---|---|---|---|
| Ledger, and the copy that a checkpoint takes | 65 + 97 | 5.3 MB | memory arena, taken whole when the view is made |
| Recovery: the JSON (430), what it decodes to, the ledger | 648 | 21 MB | recovery arena, four times the line above |
| A's answers table (6c1), and what the checkpoint producer keeps of each claim (6c4b) | 364 to 381, and 78; counted as 512 | 17 MB | memory, as a lease of its own while the closure lives |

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
  - *How.* `Restore` wants the same authority hash, and `New` knows only what is in a baseline. So `ad5` built
    [a way of its own](../spec/Takeover/19-the-successor.md#t7-the-view-of-a-successor), which no daemon calls yet.
  - *Transactions* are not in it. Their claims are derived from the transaction's ID and are not the operation of a
    grant. They exclude the client path today; who lifts that must enter them as well.
- **`6c4`, built.** A checkpoint has the ledger in binary form: 2.2 MB at a full one instead of about 14 MB of JSON. What a pass of
  the producer needs is reserved first, in the memory pool: 25.4 MB with the daemon's limits. Without room the pass does not
  start, and no client is refused for it. The most that was measured is 19.6 MB, without what Go's collector has not freed yet: a full ledger, as many writes of 16 KiB as the view
  takes, and as many in the checkpoint before. It does not grow with the history (6c4b; before, it did, to 60 MB at slot 320).
  **A checkpoint at the stop:** with a full ledger any published slot above the current checkpoint's makes one due, not only
  the 16th, so the last checkpoint has every ID (`TestLastSlotsBeforeTheStop`).
- **`6c5`, view built (6c5d)**: the view no longer ends at 63 claims. Since 6c6 the receipts in the
  volume's image do not end it at about 460 mutations either, so a daemon can fill this ledger.
- **The key, once on, stays on for good for that volume**, however few entries it has. Without it `Restore` refuses more
  than 128 entries, and also any checkpoint that carries a retired claim. Nothing is lost then, but A cannot restore until the key is on again.

**Tests.** `ledger_test.go` and `ledger_internal_test.go` (the ledger against the three maps it replaced, limits, Restore, room),
`logical_ledger_test.go` (the planner's order), `client_ledger_test.go` (a client that retries on a full volume
and a full view, a full ledger beside readers, the session lost at every message, A killed at every step of a
publication, the seeded model, the answers table), `r9d56c3_test.go` (the review's: the key off as before, a queue at the
bound, one ID one effect, a hung copy), `ledgerlog_test.go` (levels, three real daemons, the
daemon's budget with a full ledger).

## Proposal: other users' links shrink a file's largest write (tg5, finding 1)

Not built; default off, client path only. Whoever can reach a file and write any directory can LINK it, and the owner's WRITE is then `NoSpace`.

**Why.** A stages each mutation as JSON of at most `MaxClaimBytes` (64 KiB, `logicalview/store.go`, `Stage`). It has the data twice, each base64 in base64: 3.56 bytes per byte. So 16 KiB
take 58.2 KiB, the rest 6.3 KiB, and each link about 235 bytes: 871 bytes are left, three links. From about 95 links the estimate of 512 bytes per link (`validation.go`) is the tighter bound.

| Links | 0 to 3 | 4 | 20 | 50 | 100 |
|---|---|---|---|---|---|
| Largest WRITE now, KiB | 16 | 15 | 14 | 12 | 4 |
| with `MaxClaimBytes` 96 KiB | 16 | 16 | 16 | 16 | volume full (its 64 KiB) |

**Proposed:** `serveViewLimits.MaxClaimBytes` 96 KiB, and the client's limit stays 16 KiB (today it is a quarter of it). By the arithmetic there is room for about 140 links; the names fill the volume before.
It costs per volume about 4.4 MiB of memory arena, 16.3 MiB of recovery arena and 4 MiB of a pass. No format changes, but older software refuses a checkpoint with a claim over 64 KiB: so no way back over such data.
That, and the pools, want a review of their own: **not in this slice**. When the 64 KiB per volume grow, a limit on links has to come with it (`TooManyLinks` at 128), or the same comes back.
With the lab's larger volume (`all_origin_nfs_lab_large`) it has: a file takes about 86 links with names of 255 bytes, then each LINK, and each WRITE of 1 KiB, is `NoSpace` (measured on 2026-12-30). A refused WRITE takes no room, and a REMOVE gives back its name's.

**Not proposed:** a lower WRITE limit (8 KiB for everybody, for a rare case); a short write (`NoSpace` does not say which limit it was); links as a delta or the data once (a change of the claim's format; right for later).
