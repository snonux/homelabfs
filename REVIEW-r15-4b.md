# Review of r15 slice 4b (b44c73b0)

Verdict: **PASS with one condition**, C1, due with **4d**, before anything can turn
runs on. Nothing is due before this merge.
Report only; drop this file at the merge. Tests: branch `r15-review-4b-tests`.

"Tried" means that a test of mine ran it; "read" means that I only read the code.

## C1. Without evidence, a write at the head holds the closure (tried). Due: 4d

When the proof fails, `Step` returns an error and the write keeps its place. The text
says so on purpose. But none of the node's own ways to free the closure then works:

- `Holder` names nobody, so the node's holder check never denies anything;
- `DenyWaiting` says no, because the slot is planned but not `waited`. So a snapshot that
  drains does not finish either (this step is read).

Two writes and a barrier got no answer in 20 Steps. If the evidence is gone for good, this
ends only when the client of the write at the head cancels (tried) or its session ends
(read). The next write then meets the same error. No write is lost or answered wrongly.
Every run is off in the daemon today, so nobody can reach this now.

Red on purpose: `TestReviewAWriteWithoutEvidenceCanBeDenied`.

Smallest cure (tried in the working tree, not committed): in `Machine.issue`, set
`s.waited = true` before the return on an error of `planStands`, and
`s.waited = m.runs != nil` before the return of "stage candidate". My red test, the whole
`sequencer` package and the `normalnode` tests of denials, snapshots and room then pass.
Removing `!s.waited` from `DenyWaiting` is **not** a cure: `TestDenyWaitingGuards` fails.

The cure lets a drain finish. Outside a drain nobody calls `DenyWaiting`, so 4d must also
say who answers such a write, and after what time.

## The points of the request

| Point | Result |
|---|---|
| (a) A write above a run | Holds, tried. 12 random histories, 50 refused or cancelled transactions, 156 writes (some declined), and barriers, over the real view and verifier: the last write is always shown, and each phase slot is proved once. The proof needs no ordinary frame that a retirement forgets below its cut. |
| (b) The claim of a transaction | Holds. Tried: a write that the view does not show is never skipped, from any visible cut below it, and a refusal is not cached as a proof. Read: `Before` cannot be nil, since the walk refuses a claim without a predecessor. |
| (c) `Capture` | Holds, tried. `Verify` also refuses each phase kind from SESSION to COMPLETE as a mapped or unresolved grant, so a manifest cannot name one even when no stream shows the grant. |
| (d) `Spent()` with runs off | It does not stop an ordinary node that could go on before. Tried: the same authority installed again beside an open slot keeps its Machine. Read: a slot is given only after its claim is in the view, so `errHeld` or `errGone` refuses already, and for every authority; without runs a Machine is poisoned only while it writes the frame of such a slot. |
| (e) An error at each Step | C1. |
| (f) Granted, never published | Holds, tried. After a failed install the authority is spent, and only that one. `errHeld` answers first. With the held closure taken away by the test, the same authority gets `errSpent` and another one does not. |

## Not covered

- Runs in the real daemon: no code turns them on yet.
- A view that takes ordinary writes and commits together (4d), and a restored view (slice 5).

## Checks

Quick set of 8372a471 (tests branch) against b44c73b0: build, vet and lint (each also for
FreeBSD where the set does so) and all fixed tests pass. RESULT is FAIL because of the one
red test above, and for no other reason. No full suite, no lab.
