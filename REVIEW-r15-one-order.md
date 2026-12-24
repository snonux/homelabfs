# Review: one order for ordinary and phase grants (r15 slice 4, the text)

Text: `r15-one-order`, 941ab1db, the last section of
`docs/spec/Transactions/03-sn20-schemas-sn23-phases.md`, against the code at the same
commit. I wrote neither the text nor the code. Report only. Drop this file at the merge.

## Verdict: PASS with conditions

The design is right: one Machine, one lease, a run as a third holder, a head apart from the
visible cut. Eight sentences are wrong or leave out a case that loses order or stops the
closure for good. They must change **before 4a starts**, because F2, F4, F5 and F8 decide what
the Machine's run looks like. The new sentences are below. No second review of the text is
needed if they are taken as they stand; another rule for M (F1) needs one.

| | Item | What | Shown by |
|---|---|---|---|
| F1 | 6 | M's new rule lets a fork at its own last slot pass, and the graph does not prove it at write time | test (phase M), reading |
| F2 | 1 | The Machine's `Ledger` is one stream; a run needs one for each member volume | test |
| F3 | 2 | Checkpoint, snapshot and handover also read the visible cut; a capture leaves a run out without a word | test |
| F4 | 1, 5 | Turns of the budget do not keep the order of the setup records | test |
| F5 | 4, 5 | A run that finds a stream full waits for room that only its own end can make | reading |
| F6 | 4 | The drain ends before the turn, so new dirty data can come before the run starts | reading |
| F7 | 2 | "The recovered one" is today the last view barrier's; the generation goes back | reading |
| F8 | 5 | A Machine built again under the *same* authority starts at serial 1 again | reading |

## Conditions

### F1. The rule for M (item 6)

What the old check gives: M refuses a second grant at a serial it has, and any grant that does
not continue its own last slot. It is the only check of A's order by another party.

What is wrong with the new one:

- "At exactly serial - 1" is what the codec already requires of every grant
  (`validPredecessor`). M would check nothing new.
- "Not below its own last slot" lets a predecessor *at* that serial with *another*
  certificate pass. M would accept a fork of the very slot it retained.
- "Proved by the graph": no graph is walked when a write is acknowledged. `verify/slot.go`
  checks one slot "without following the predecessor chain"; `verifyGraph` runs only for a slot
  without a predecessor. The verifier compares with A's own trusted cut. If A's head is wrong,
  that is wrong with it. The graph is read at recovery, after the acknowledgement.
- There are two M's on a node. A run goes to `origintxn.Memory`, which checks no order at all:
  in the test one M gives all acceptances to two different grants of serial 1. "Its own last
  slot" does not say that both count.

What is lost if the proof is wrong: with a correct A, nothing. If A gives a serial twice (F8, or
a grant planned from the visible cut after a run), both grants get every acceptance and both
writes are acknowledged. The bytes stay on their origins' disks, but only one can be in the
order. Recovery finds the contradiction and quarantines the closure. So: exclusivity at once,
and then one acknowledged write, or the service of the closure until a person decides.

A stricter rule works. Certificates name their predecessor by hash, so M can check descent
itself. If M is A, the Machine's head is in the same process. If M is B, then O is A, and A has
the certificates and a session to B. No third node takes part. The cost is one small frame for
each slot that this M did not see, and none if the predecessor is its own last slot.

Must change: "With runs enabled M requires A's certificate at exactly serial - 1, not below its
own last slot; that it is the true one is then proved by the graph, not by M."

New: "With runs enabled M accepts another predecessor only with proof that it descends from the
last slot M retained, in either memory role, ordinary or phase (from serial 1 if it has none):
if M is A, the predecessor is exactly the Machine's head; if M is B, A sends the certificates
between, each naming the one before. Another certificate at M's own last serial is refused, and
a second grant for a serial that either role has seen as well. The phase role checks the same.
A gives out no run before B has said that it knows this rule."

The last sentence: a B that does not know the rule refuses only *after* the grant is installed,
and such a slot stays open for ever.

### F2. The ledger (item 1)

`StreamAllocator` takes frames of one stream and refuses others, and a refused install poisons
the Machine. A phase grant lies in A's stream of the volume it is for, and the graph rules
demand that (`verifyTxnBarriers`: the install's stream is the participant's). In the test, 4 of
the 15 grants of one rename and its setup are refused as "frame for another stream". A run over two
volumes would poison the closure at its first affinity copy.

Must change: "and appends through the Machine's `Ledger`."

New: "and appends through the Machine, whose ledger then has one stream of A for each member
volume, each with its own next position, all under the one stream lock; a failed append in one of
them stops all."

### F3. Who else reads the visible cut (item 2)

"The next grant and a barrier name the head, never the visible cut" is right but not the whole
list. These take the visible cut for the end of the order today:

- `checkpoint/closure.Capture`. If a run ends *above* the cut (a session, a refused or aborted
  transaction, every `TxnResult`), it passes and says "issued through" the cut, with nothing
  unresolved. In the test a grant at serial 2 is in A's stream and the manifest says 1. A
  kind 3 grant in that place is listed. If a run lies *below* the cut, it refuses every later
  capture, because only kind 3 maps to a slot. Then no trim follows and the stream fills.
- `Machine.ExportTransfer`: `IssuedThrough` is the visible serial, and "busy" does not know a
  run. The new A would not know a claim or a result: the same request could run twice.
- `Machine.Between`: "the view shows every slot that was ever granted" stops being true.
  `Quiescent`, `Holder` and `DenyWaiting` do not know a run either.

Must change: "The next grant and a barrier name the head, never the visible cut."

New: "The next grant and a barrier name the head, never the visible cut. A run, queued or
holding, makes `Quiescent` false, and one that holds makes `Between` false. Until they can carry
phase slots, a checkpoint, a snapshot cut and a transfer export refuse once this Machine has given
out a run; none of them may leave one out. So nothing with a bounded stream is wired before the
checkpoint can."

### F4. The order of setup records (items 1 and 5)

The FIFO of SN23 did a second job: a successor queues sessions, floors, tombstones, affinity
copies and then the open transaction, and each needs those before it. The budget turns by volume
and then by origin. Keyed as the Machine keys its requests, the test gets: session 1, **affinity b**,
session 2, **open transaction**, session 3, affinity a. A transaction before its affinity is
refused with `PLACEMENT_CONFLICT`, or, if its outcome was adopted, cannot be encoded. That is an
engine error, so it poisons the closure, and again after each restart. A queue of the budget is
also bounded (128 for a volume), while CLOSED sessions count for good.

Must change: "Turns are the budget's, fair by origin; that replaces the FIFO of SN23 item 4."

New: "Turns are the budget's, fair by volume and origin; that replaces the FIFO of SN23 item 4
between runs that do not need each other. What does need an order is one run: all that a
successor protects again, with its open transaction, is a single run and the Machine's first
turn, and a session is one run with the affinity copies that it brings."

And in item 5 "no ordinary grant goes out before `Resuming` is false" becomes "no ordinary grant
goes out before that run has ended": `Resuming` looks at open transactions only and is false while
setup records still wait.

### F5. A full stream (items 4 and 5)

A holder also waits for room, which the list leaves out. For an ordinary request the code knows
the danger (`DenyWaiting`): room comes from a trim, a trim needs a checkpoint, a checkpoint needs a
Machine without a holder. An ordinary request is refused before its grant. A run behind its claim
cannot be. So one full stream, of A, O or M, in the middle of a run is a deadlock without end.
Item 5 as written makes it worse: "a failed append" includes `ErrNoRoom`, which writes nothing and
does not poison today.

Must change: "A holder waits only for O, M, open readers and cache domains, and none of them may
need a grant to answer."

New: "Before its first grant a run reserves room for all its slots, reissues included, in every
stream of A, O and M that it writes, and in M's credits and the view; without it, it is refused and
nothing was claimed. After that a holder waits only for O, M, open readers and cache domains, and none
of them may need a grant to answer."

Must change: "a failed append of either path, or an error of the phase engine, poisons it for
both."

New: "an append of either path whose outcome is uncertain, or an error of the phase engine itself,
poisons it for both. A refusal for want of room and a refused message from a peer do not."

### F6. Old dirty writes (item 4)

Part 1 says: drain "and stop new dirtying". The text keeps only the drain, and ends it before the
transaction *asks* for its turn. Between that and the turn lies the whole queue. A client that
dirties a page then makes the domain refuse, and domains are asked only at the view barrier, after a
COMMIT that cannot be undone. The page can leave only as a write, the write needs a grant, and the run
holds the order: nothing ends it. This concerns FUSE domains with write-back. For NFS the
domain is the front end, and dirty guest pages are later writes.

Must change: "So the drain of old dirty writes ends before the transaction asks for its turn, and a
domain that still has any refuses."

New: "So every domain of the closure first stops new dirtying and drains, before the transaction asks
for its turn, and stays so until the run ends. On its turn, before the claim, each domain confirms that it
has none; one that cannot ends the turn, and nothing was claimed. After a COMMIT no domain
may refuse because of dirty data."

"Of the closure", because the paths are resolved only after the claim.

### F7. Generations (item 2)

A serial as the generation works for both paths: the barrier's serial is below COMPLETE's, and that is
below the next write's. But "the recovered one" is, in `Recover`, the highest generation of a
`TxnViewBarrier`. Ordinary writes behind the last transaction are above it. Example: barrier at
serial 14, writes up to serial 100. A reader has seen 100, the successor begins at 14.

Must change: "A generation is the recovered one plus a serial: the slot's own, or the
`TxnViewBarrier`'s."

New: "A generation is a base plus a serial: the slot's own, or the `TxnViewBarrier`'s. The base is
0 for the first authority; for a successor it is the old base plus the highest serial that the old
chain resolved, of any kind."

For the code: the barrier's generation must be set from the header while the grant is built
(`viewBarrier` fixes it before), so that a barrier issued again gets its new serial. The ordinary
generation is computed in three places (`sequencer/evidence.go`, `normalnode/published.go`,
`normalnode/answers.go`); all three need the base.

### F8. The same authority again (item 5)

A restart and a new authority are safe: another launch is another hash. A third case is missing. If an
install fails, `roleState.reset` drops A's closure, and the next install of the *same* authority builds a
new Machine at serial 1, in the same stream. What prevents that today is a view that will not close
(`errHeld`) or one that published (`errGone`). A run that only protected a session, or was refused,
leaves no claim in the view and publishes nothing: the view closes and neither guard holds. Its
serials would be given a second time.

Must change: "*Restart of A, new authority:* order, queue and head were RAM."

New: "*The same authority:* a Machine that gave out any slot, a run's included, has no successor
under its authority; only a new authority goes on. *Restart of A, new authority:* order, queue and head
were RAM."

## The six questions

1. **A serial twice, skipped or reordered.** Not by the lease: there is one, and nothing but its
   holder ends it. Twice: F8, and F1 is what would catch it. Skipped: no; an uninstalled serial is taken
   by the next grant, and that is right. Reordered: not the serials, but the setup records (F4). A
   poisoned Machine gives out nothing more, and that is right, except for F5.
2. **M.** See F1: exclusivity, then an acknowledged write or the service. The stricter rule works.
3. **Generations.** One rule is right; its base is not (F7).
4. **Must every write wait?** Yes. The quoted sentence is in part 1 as quoted, and the phase rule says it
   more sharply: "A issues no grant of any other operation, ordinary or phase, in that closure's chain".
   `VerifyTxnCommitted` also needs an unbroken run. 6 + 3n and two are right (each declined
   phase adds one, and n includes the session's anchor and the lowest member). Dirty writes: F6. A barrier waits like a write, so an
   `fsync` waits for the whole run; say so in item 3. A snapshot hold waits for the run and refuses new
   ones, which is right once `Quiescent` counts runs (F3); it hangs only by F5 or with a silent domain.
   Starvation: none; turns go round by volume and origin.
5. **"Exactly today's path."** The same frames are needed but not enough. Compare with bytes recorded
   *from the commit before the change* and kept in the test, not with a second run of the new code. The
   history must contain a refusal, a DECLINE, a barrier with and without a cut, both kinds of M, a full
   stream, a poisoned ledger and a seeded restart, and the test compares events, replies and errors as well
   as frames. The existing tests of the Machine, M, the view and the verifier stay unchanged. "Every check
   above is today's" is true only with runs disabled: enabled, M's rule differs even if no run comes.
   Write "With runs disabled, the default," in place of "Without a transaction".
6. **4a to 4d.** The cut is not in the text, the commit message or any file of the repository, so I could not
   judge it as it is. It should stand in the section. Each part can be merged alone if:
   - runs are one switch, off by default, with a test like
     `TestNoProductionPathBuildsATransactionService` that no daemon path sets it;
   - the Machine refuses a run until M's rule (F1), the view's proof and the refusals of F3 are in. So these
     come before the part that joins `origintxn`, or the switch cannot be set until then;
   - `ClaimTransactionOrder` keeps shutting out ordinary writes until the last part, which removes
     the engine's own serials in the same merge. Two givers of serials must never exist with it lifted;
   - `memory.checkOrder` keeps today's rule when off. That code runs in the real daemon.

## Right as written

- Item 1: the Machine as the one place, the lease as the reservation, a run as a holder.
- Item 2: the view plans on its image and accepts the head only with a proof for each slot between.
- Item 3: planned only on its turn, never on an image that the transaction then changes.
- Item 4: one reservation, no timeout ends a holder, queued writes may only be refused.
- Item 5: an installed grant is resolved only by O's durable choice; nothing is wired before slice 5.
- Item 7: head and visible cut are the same while no run was given out.

## Notes, no conditions

- N1. One chain has one `Baseline`. Today the Machine's is the hash of the captured files and the
  engine's the digest of the lineage. Slice 5 must choose; M checks it at serial 1.
- N2. `VerifyTxnCommitted` does not prove that the visible cut is an ancestor of the claim, and says so. With
  ordinary slots in the chain, the proof of item 2 should cover the claim's predecessor too.
- N3. Locks: the service calls the Machine under its own lock, and the snapshot drain asks the Machine
  under the stream lock. If the Machine then asks the service, the two orders cross.
- N4. The closure of the daemon has one volume (`roleState.build`), so no cross-volume run is possible there yet.

## What I ran

Four throwaway tests, `review_one_order_test.go` in `internal/origintxn`,
`internal/checkpoint/closure` and `internal/replication/sequencer`. **All four are red on purpose** and
must not go to `main` as they are. They show the code of today, which the text builds on: F1 (the phase
M; the two gaps in the new sentence for the ordinary M are from reading), F2, F3 (the capture; the export is
from reading) and F4 (the budget alone, with the Machine's keys; what the engine then does is from reading).
F5 to F8 are from reading; no run exists yet that could show them.

`tools/quickset.py 941ab1db`: build, vet and lint pass, for FreeBSD too, and the fixed tests pass. It
ends in FAIL, by these four tests only. Not run: the full suite, the lab, FreeBSD itself.
