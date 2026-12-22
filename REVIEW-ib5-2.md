# Durability review: task ib5, round 2

Reviewed: code commit ddfc9339 on `claude/homelab-fs-task-tpout9`, against round
1 (3a7b6388, `REVIEW-ib5.md`). `main` was at 3f3343b. Report only; no code was
changed.

**Verdict: APPROVED. Nothing blocks.** B1 of round 1 is fixed, and N1 to N3 are
done. This slice can be merged alone. I found no way to lose, reorder, duplicate
or wrongly report an acknowledged frame.

One finding should be fixed soon (N1): on a full stream, `Machine` hides an
uncertain append behind "waiting for room".

**Draft:** the race run is still going for six slow packages (see Checks).

## BLOCKING

None.

## NOT BLOCKING

### N1. A torn append can look like a full stream

`OriginSource.Admits` does not look at `s.err`, and `StreamAllocator.Admits` does
not look at `s.gated`. Both answer "no room, nothing written" for a stream that
an earlier append left torn.

My probe gates A's shared stream with a failed append and then calls
`Machine.Step`:

| Stream | `Step` returns |
|---|---|
| gated, has room | `ErrPoisoned`, naming the torn append |
| gated, full | `Waiting`, no error |

The second case never ends: a trim cannot help, because the allocator stays
gated. It fails closed. Nothing is written, granted or reported committed, and
`Append` itself still returns the torn error. Only the diagnosis is wrong. It can
also happen without retention, at the hard bound.

Fix: `Admits` returns `s.err` or `s.gated` first, and `Machine` waits only for a
real `ErrNoRoom`. Add a test for both.

### N2. A barrier at a full origin stops the whole closure

`Origin.Submit` asks for room, but `SubmitBarrier` does not. In my probe O's
stream is full, `SubmitBarrier` succeeds, and the barrier body that A then sends
is refused with `ErrFull`. A holds the closure's lease until that barrier is
done, so no node gets a grant until O's stream is trimmed. This is no deadlock:
a barrier is only issued when no slot is open, so the trim can run. The document
says "a barrier stays submitted", but not that everyone waits. Ask for room in
`SubmitBarrier` before barriers are wired.

### N3. Nothing sends the message again

`ErrFull` relies on "the redelivered message". `Machine.Resend` has no caller
outside the tests, and nothing tells the `Machine` when a trim made room. Until
that is wired, an operation refused after its grant stays open, and
`Origin.Wait` ends only with the caller's context. Wire this together with roles
and retention.

### N4. The proof has a gap for instances of one frame

A release frame that rolls seals the instance before it. The next pass can then
free more, so it does not reuse that release and needs a second one. With
`Segments: 1` only one is held back. In my model such a stream stayed full for
good (seeds 1063 and 2074), although the lease holder kept its checkpoint as
required. With two or more frames per instance it never happened. Refuse
`Segments: 1` at the start, or say so in step 4 of the proof.

### N5. Denied requests use up the room

This is documented, but the number is small. On an empty stream with 64 MiB
instances, 4 denied requests fill 2 instances, 9 fill 4 and 37 fill 16. After
that every `Submit` returns `ErrFull` until the `Origin` is replaced. A denial is
an everyday answer, so it must reach the origin before roles run with retention.

### N6. Three small test gaps

See the survivors under "Mutants".

## B1 and the claim

Both probes of round 1 are now tests of the branch, and they pass:

- `TestRetentionChoiceResolvesGrantInsideReserve`: the choice is taken inside the
  reserve, and one trim follows.
- `TestReserveLetsOpenOperationFinish`: COMMIT and result are written. The next
  `Submit` gets `ErrFull` before its REQUEST, and nothing is gated.

**My own model** goes beyond the one on the branch. It has up to 7 slots open at
once, with their frames mixed in any order; declines; grants up to 30,000 bytes;
trims while a RESULT acceptance is still missing; announcements that never come;
crashes; replicas that are away; and 2 to 8 instances with frame and byte limits.
In 1,000 streams with at least two frames per instance:

- every frame that finishes an open slot was taken;
- after 4,756 drains, 364 of them from a full stream, a trim made room and new
  work was accepted.

Not in my model: the recipient role (M = B), receiver checkpoints, transaction
frames and the anchor bound. I judged those from the code. At the anchor bound
trims stop, open slots still finish, and new work is refused in the end.

**`ExpectGrants(n)`:** if n is too low or missing, the fragment is taken only
when its choice and result fit too. If n is too high or the grant never comes,
new work waits (N5), but nothing that is open does.

**Install or transition:** the reserve belongs to the source and is not touched.
A new `Origin` starts again at zero. The old one is revoked first.

## Full or small streams

- **Full before retention starts:** the start succeeds and `Reserve.Short` says
  so. A release frame is still taken if it fits. Otherwise the stream needs more
  instances. That is the honest answer, since no rule can make room there.
- **Two small instances:** with at most 16 frames or 16 KiB per instance the
  node's start now fails if `Retention` is set, also for an existing stream that
  works today. That is right. The error comes before any write, appends work
  without retention, and more instances fix it. No default setting is affected.

## `ErrNoRoom` and `ErrFull`

- `Append` returns `ErrNoRoom` only before a write. A source that is already
  poisoned returns its own error first. `Admits` is the exception (N1).
- `StreamAllocator`, `Machine` and `Origin` all tell it apart from an uncertain
  sync. A fragment that was already sent to M before the refusal stays uncertain,
  which is right.
- I found no operation that is reported committed or lost, or that is retried
  under a second identity.
- `ErrFull` is a safe answer to the origin. At `Submit` nothing was registered or
  sent. Later the operation keeps the state of its durable frames.
- **`Machine` can wait for good** for a grant that never fits. It then holds up
  the closure, but nothing that a trim needs, because no slot is open. This is
  documented. Before the fix the same case poisoned the closure.

## Default path

The change is right, except for N1. At the hard bound the append is refused
before the old instance is sealed and before any write, so the position really
is free. My probe without retention fills the stream while an operation is open:
the result gets `ErrFull`, the operation stays `Committed`, and the origin is not
gated.

One effect is new. The next `Submit` still sends its REQUEST, although its grant
can no longer be staged. That is no worse than before: the unfinished result
already holds the closure. The distributed roles are off by default.

## N1 to N3 of round 1

- **N1:** all six guards now have a test. The six mutants are killed.
- **N2:** the document says that the source keeps the reserve after a failed
  start or a close.
- **N3:** `RetentionObservation.Reserve` shows what is withheld and why.

## With fb5's first slice (901164a0)

The trial merge has two conflicts: one comment in `retention_test.go` and one in
`Checkpoints-W3-daemon-retention.md`. I resolved the first only. The merge
builds, and the tests of the five packages pass. My probe for B1 of
`REVIEW-fb5.md` still fails there, as it must: ib5 does not touch it.

Evidence pins and slots do not disturb each other; both of my probes for them
pass. N1 of `REVIEW-fb5.md` remains: a quiet foreign stream pins the journal, the
stream fills up, and the checkpoint that would move the pin is refused as new
work. It is now refused cleanly, with `ErrNoRoom`. The reserve for receiver
checkpoints must solve this.

## Merge

Yes, merge this slice alone. It merges into `main` without a conflict. The parts
left for later (resync stages, anchor compaction, a reserve for receiver
checkpoints) make a stream stop early. They do not make it lose anything.

Before roles and retention run on one stream: N1, N2, N3 and N5, and the open
item in the document about the next position after a trim.

## Mutants

35 mutants of the fix and of the round 1 guards: 31 killed, 4 survived.

| Survivor | Judgement |
|---|---|
| later frames counted without the extra 4,096 bytes | test missing: nothing drives a stream to the byte limit with later frames larger than the first |
| a release frame taken although it uses owed room | test missing |
| a repeated frame of an open slot treated as counted | test missing; no writer repeats one |
| `RetentionObservation.Reserve` not refreshed on read | test missing |

My model did not catch the first two either, in 300 streams each.

## Checks

| Check | Result |
|---|---|
| Build, Linux and FreeBSD | pass |
| `go vet` on everything; FreeBSD vet of the changed packages | pass |
| gofmt; golangci-lint on the five changed packages | clean |
| Docs: index, links, sizes, README | pass |
| `-race`, the five packages | pass; `normalnode` on the second run (below) |
| `-race`, 22 of 28 direct importers | pass (one has no tests) |
| `-race`, `controlledruntime`, `viewcontrol`, `fsservice`, `simtest`, `storagecrash`, `sim` | **still running** |

`TestDeliveryCatchesUpOfflineReplicaAndAdminLagReturnsToZero` failed once in the
race run. It is an old flake: repeated alone it failed 1 time in 180 on this
commit and 1 time in 180 on 3a7b6388. The test can see "converged" before the
frames it just added. A second full run of `normalnode` passed.

Not checked: the lab, a real FreeBSD host, and a power loss on real disks.
