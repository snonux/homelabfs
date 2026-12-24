# PASS: durability review of hb5-denials

> **What:** independent review of `hb5-denials` at `5a38d0ff` (spec `ed65a0d2`): a denied request ends at its
> origin, and A answers `BUSY` when its admission budget is full. **When:** before the merge, and before
> `tg5-compare` adds denials. **Sections:** Verdict, The five points, What tg5 must keep, Findings, Mutants,
> Not checked, Tests.

## Verdict

**PASS** for the merge, without a condition. In no run did a client hear "no effect" for a write that had
one, and nothing that A denied was found at A afterwards: no grant, no slot, no ledger entry, no trace on its disk.

One property is new in weight, not in kind: **a denial cannot be taken back**. If A denies and still grants, its
one slot stays open for good. The code of this slice cannot do that. `tg5` can, if it keeps the rules below
only by accident. They are conditions for `tg5`, not for this merge.

A is the sequencer, O the origin of a request.

## The five points

### 1. Can A answer BUSY for something queued, granted or with an effect?

No. `Machine.Submit` asks `inUse` before the budget, so what is queued or granted gives `Exists`, never
`ErrCapacity`. `Budget.reserve` returns `ErrCapacity` before it charges or creates a lease, and `Submit` writes
nothing. It all happens inside one `serial.Sequence`.

- What A's ledger knows is answered `Stale` by `refuseBehind`, which comes before `submit`. Tested with a full
  budget. A hold of the snapshot gate comes earlier still, see finding 2.
- Random run: B and C write, A's budget fills and empties, C's session is lost at random messages. For every
  operation that A denied the test looks for a grant sent, for the ID in the Machine and in the ledger, and for
  the ID's bytes in every file of A's disk. That is all that A has after a restart. The same look finds every
  granted operation, so it is not blind. Nothing found; A's budget ends as it began.
- A `BUSY` that cannot be sent ends the session. A keeps nothing, and O gets its room back on the next one.

### 2. Overtaking, an old A, an old O

Within one session there is no overtaking: REQUEST, its reply, CANCEL, its answer and the grant all go on the live
connection, in A's order (`controlClass`, `SessionCarrier.Grant`). Only DURABLE, PUBLISHED and the session's own
messages use the control connection. What can mix is two sessions, and `Refused` compares the whole header.

- A model of A against the real origin, 400 seeds, sessions that end anywhere: about 2,200 denials, 3,700
  withdrawals, 240 declined grants. No operation was both denied and granted, none stayed in doubt, no waiter
  hung, and the announced room was exact after every step.
- Denial and grant at the same moment, which a correct A never sends: O takes exactly one of them.
- **Old A** (ends the session instead of `BUSY`): run in the simulated cluster by refusing A's `BUSY`. Clients hear
  "in doubt", which is true; the next session settles it.
- **Old O** (gives the room back, wakes nobody): run as a mutant in the same cluster, see "Mutants".

### 3. `settle`: "no effect" for an effect, or the write twice

No. `op.refused` needs that there is no grant frame, and `HandleGrant` refuses once it is set, both under the
origin's lock. So a denial and an effect of one submission exclude each other, whichever `settle` reads first. The
path that uses the reply alone also holds: that reply is bound to the call's own session.

A second try has a new ID and is a new write. It is safe because each answer that invites one (`BUSY`, "unavailable")
was given only where A's ledger has nothing. The random run checks exactly that for every client answer. "In doubt"
stays `IO`; as before, a guest that repeats after `IO` may write twice.

### 4. Is a denial read as a statement about a frame?

No. All readers of `refused`, `denial` and `Denied` are in the origin (`closed`, `cancel`, `Drain`, `HandleGrant`,
`HandleCancelReply`, `ForgetAnswered`) and in `settle`. None is in retention, trim, checkpoint, survey or release.
The one indirect way is the announced room, `ExpectGrants`. It only decides whether the own stream takes new
work; it never frees a frame. A denied operation has no frame of its origin at all (tested).

### 5. A grant after a denial

The author is right, and it is worse than "the slot stays open": **the closure takes no write from anyone** until a
new authority is installed. `TestReviewDenialAfterAGrantBlocksTheClosure` shows it. O refuses the grant and the
session ends; the client's `BUSY` stays true, as nothing is written. On the next session O has forgotten the
operation and sends nothing. A waits, and B and C both hear "unavailable" from then on.

A withdrawn operation behaves differently: O keeps its ID, stages a late grant and declines it, and the slot ends.
That matters, because A answers `UNKNOWN` to a CANCEL for a request that is staged but not granted yet, and may
grant it later. CANCEL can afford that. A denial cannot.

## What tg5 must keep

1. **Deny only while nothing is staged.** `slot.staged` is the border, not the grant: after `View.Stage` a
   failed install is tried again and can still grant. `DenyWaiting` checks this; every new denial must too.
2. **Take it out first, then answer.** Remove the request from the queue or the slot and release its lease, then
   send the reply, in the same `serial.Sequence`. If the release fails, send no denial.
3. **Never deny what is `InUse` from the outside**, and never on a poisoned Machine: its last install may be
   durable. After an install that failed without a clear answer, stay silent.
4. **One final answer per submission.** After a denial the Machine must not know the operation any more, so that no
   later `Step`, `Resend` or CANCEL can grant it or name a grant for it.
5. **A known ID gets `Stale`**, never `BUSY` or "unavailable", and never the result of a comparison that failed.
6. **A comparison that could not be made is no denial.** A read error, a context that ended or missing evidence
   keeps the request at its place, as `deny` does today for errors without a code. An error that wraps an
   `fsapi.Errno` by accident *is* a denial there, so new errors need a look.
7. **A denial says nothing about frames.** A comparison that denies because frames differ must report that on its own
   way, not through the denial.

I recommend one test in `tg5` for all of this: after any run, no operation has both a denial and a grant among
A's sent messages. `reviewNever` in my tests does it and can be used as it is.

`tg5-compare` is not in the repository yet. These rules come from what this slice needs, not from that code.

## Findings

No finding blocks. By weight:

1. **Low, for tg5 or later: nobody can end a slot after a wrong denial.** See point 5. O could decline a grant for
   an operation that it knows as denied, as it does for a withdrawn one. That would turn a fault of A that stops the
   closure into one lost session or none. It needs `Forget` to leave the ID for a while. The refusal of today is
   safe for the data, so this is about availability. The spec should say that the closure stands still until a new
   authority, not only that "the slot stays open".
2. **Low: under a hold, a finished operation hears `BUSY` instead of `Stale`.** `snapshot.refuse` runs before
   `refuseBehind`, whose comment says why "later" is wrong for what was done. It was so before this slice, and no
   origin sends a REQUEST twice. The table in the spec says `Stale` without this exception. Either swap the two or
   say it there.
3. **Low: a full budget is silent at A.** Before, a session ended and A's last error said why. Now a guest sees an
   I/O error (`BUSY` maps to `NFS3ERR_IO`) and A reports nothing. If a configured cost never fits, that is so for
   every write. A counter or a line in the status would do.

## Mutants

22 mutants of the slice's lines, first against my tests, then the survivors with the author's tests too.

- **Origin, 11: all caught.** 7 by my tests; a denial of another session, a withdrawn one that becomes denied, a
  CANCEL for a denied one and its answer only by the author's.
- **Node, 11.** 6 caught: 2 by assertions of mine (old A, "in doubt" told as `BUSY`), 3 only by the author's
  (`BUSY` for every error, the origin's denial not read, the operation not forgotten). The sixth, `BUSY` for
  what is queued, fails a test of the author's and then hangs until the time limit.
- **Survivors, 5, none a gap:**
  - `submit` goes on to `pump` after its `BUSY`: nothing of the request is there, so it changes nothing.
  - `submit` drops the error of the reply: the carrier ends the session by itself (`sendOrEnd`).
  - `settle` reads a denial although there is a grant: the origin excludes that before.
  - The room is kept, in the cluster: that simulation has no small stream; the same mutant is caught at the origin.
  - **Old O**, in my cluster runs, as it should be: clients get true answers there. One test of the author's catches
    it, which takes away the reply that an old client path waits for.

## Not checked

- `tg5-compare`: not pushed.
- No old binary ran. Old A and old O are imitated as said above.
- A real restart of A with its journal. A denial leaves no byte there, and that is what was tested.
- Real sockets: the runs use the simulated connections. That one connection carries reply and grant is by reading.
- Barriers and O = A, which have no client path.
- Not run, by the test rule: the author's runs as such, and the full suite.

## Tests

Branch `hb5-review-denials-tests`, on top of `5a38d0ff`:

- `internal/replication/origin/denied_review_test.go`: the model, the race, the grant after a denial, the waiters.
- `internal/normalnode/denied_review_test.go`: the random run with a new and an old A, a `BUSY` that cannot be
  sent, `BUSY` beside an open slot, the denial after a grant, the repeat of a finished write.

The new tests pass, also with `-race`; the random run passed several times over. `python3 tools/quickset.py 5a38d0ff`: PASS.
Trial merge of the slice with `main` at `243f5ef9`: no conflict.
