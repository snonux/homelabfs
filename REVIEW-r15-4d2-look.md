# Review of r15 slice 4d-2: the wire of the one order

Subject: branch `r15-one-order-4d2`, commit ded7c2e4. Independent review with my own
attacks; no product code changed. Tests: branch `r15-review-4d2-look-tests`
(from ded7c2e4). Earlier review of mine: `REVIEW-r15-4d1-look.md`.

## Verdict

**PASS with conditions.** The slice is off (only through `CarrierConfig.Order`, which no
daemon sets), and with it off I found no envelope and no answer that differs. Two
findings must be cured before an End is put into a daemon.

| | Finding | Due |
|---|---|---|
| W1 | A result whose sync failed is sent all the same, and over the wire M takes it as durable | before 4d-4 makes the End (4d-3 is fine) |
| W2 | The book keeps a frame of a slot from any peer; a third node can end the session of B | before 4d-4 makes the End |
| W3 | The off path is tested by the author only with `AdmitOneOrder` on every node | with the cure of W2, or 4d-3 |

## W1: "an origin sends it only after its sync" is not true on one path

`origintxn.Origin.selected` puts the result frame into the slot before the sync
(`s.result, err = o.write(...)`, then `o.sync()`). If the sync fails, the frame stays in
the slot and `s.selection` is not set. A repeated selection (the next session) finds
`s.result.raw != nil`, does not write or sync again, and sends `MsgResult` with
`Through` at the frame's sequence.

- In one process M refuses that message: the selection beside it is nil.
- Over the wire an origin other than A sends only its own frame (`book.out`, MsgResult,
  `m.Frames[:1]`). The receiver adds A's selection, which it has, and sets
  `Through = r.Sequence` (`book.in`). M retains the result, and A can answer with it,
  while no sync of the origin covers it.

The choice path is safe (`s.value` is set only after the sync, and every send looks at
it). The sentence in the spec, "the frame itself says that it is durable", rests on the
origin; the wire removes the one check (`Through`) that M had of its own.

Test: `internal/origintxn/review_4d2_look_test.go`,
`TestLook4d2AResultWhoseSyncFailedIsSentAllTheSame`, red on purpose. The wire's part is
modelled in the test (the book cannot be imported there); the lines are named in it.

Cure, one of: set `s.result` only after the sync; or an origin whose sync failed sends
nothing more (latch). `fsservice` already latches its journal's error, so the service
of today is not affected; a daemon origin of 4d-4 would be.

## W2: the book takes a frame of a slot from any peer

`book.in` uses `from` only for `Message.From`. The Authorizer lets every origin send a
choice or a result to its memory A (`toMemory`); it does not know the slots. So a node D
with a session to A can send a result that names the grant of an operation of A's own
(memory B). The book puts it where A's result lay. D loses its session, but the frame
stays. B's acceptance of the result then goes to A's engine beside D's frame; the
engine refuses it, and B's session ends, each time, until A sends its result again.

It needs an admitted node that misbehaves, costs it its session, and breaks no safety:
the engine checks every creator. It is a way to hold up A's own transactions.
A fragment cannot be used so: the codec ties its creator to the grant's origin.

Test: `internal/replication/orderwire/review_4d2_look_test.go`,
`TestLook4d2TheBookTakesAFrameOfASlotFromAnyPeer`, red on purpose.

Cure: `book.in` takes a frame only from the party of the slot that may create it
(origin: fragment, choice, result; recipient: acceptances; sequencer: grant, selection),
and refuses the others before it stores anything.

## W3: the author's "without the order" test admits the order

`TestCarrierWithoutTheOrder` calls `AdmitOneOrder` on every node and only leaves the End
out. The state of every daemon today (no admission, no End) had no test. Mine cover it
(see below); they should stay.

## What held

1. **Off.** The advertised capability comes from the Authorizer's flags, not from the
   carrier's `runtimeCapability` (now 15, the width of the codec only). An ordinary run of
   three nodes over the real carrier sends 21 envelopes; their destinations, classes,
   kinds, payload types, manifest capabilities and lengths to the byte are the same in
   f4922955 (the build before the slice, in a worktree of its own) and in ded7c2e4.
   No 47 or 48 goes out, every manifest names features 3. A forged 47 in such a session
   ends it by the Authorizer ("inbound refused"). One difference, which no peer can see:
   the old build refused such an envelope in `Deliver` (codec), the new one queues it and
   refuses it on the worker.
2. **Certificates.** A row without its first certificate ends the session and B learns
   nothing. A row with a gap or backwards does not get through the codec. Doubled, late
   and old rows change nothing. A fragment of A's write without the 48 before it: B holds
   nothing, accepts nothing, the session ends; with the 48 it holds the slot, and beside
   the open slot B gives no `Last`.
3. **The newest four.** The phase sequencer keeps `cur` until RESULT_ACCEPT, so no fifth
   phase slot is opened while a frame of the first is needed. An old grant that comes
   again pushes no newer slot out (it is dropped itself). Only A can open slots (the
   Authorizer's `phaseGrant`).
4. **Choice after sync.** True on every path of `Origin.choose` and `sendChoice`. Frames
   of ordinary grants are not `Phase`, so the ordinary DATA path cannot bring an unsynced
   frame to `End.Frame`. The result path: W1.
5. **The lost word over the real carrier.** B is lost in the step that makes its
   acceptance, and `TellOrder` is called from another goroutine: in 20 worlds, also under
   `-race`, A got the acceptance first and the word behind it.
6. **INDETERMINATE.** After the proof, with the holder still stuck and `Recheck` called
   again, status, a repeat and a cancel all give the proved outcome; a cancel behind a
   stuck holder gets INDETERMINATE and decides nothing of its own. The order is only
   INDETERMINATE, then the proof.
7. **Bounds.** The book holds four slots with one frame of each kind; 1000 different
   fragments for one slot leave one. 48 is bounded by the codec (256 certificates,
   1 MiB - 4 KiB); the carrier's inbox as before.

## Observations, no condition

- An acceptance that B made before it was lost is sent after the loss, in front of the
  word, and A uses it as proof (the author's reading of L2). The copy it speaks of is
  gone by then. A knows it one message later; I did not prove that every step of the
  Machine between the two is safe.
- `End.heard` clears `asked` on every word, also on one that does not answer the part.
  I found no harm by reading and wrote no test.
- The engine gets a grant that the book has dropped; its answer cannot be sent
  (`ErrUnknown` each time). Only for a slot five behind.

## Not checked

- The origin of A itself (O = A) with a real journal: that wiring is 4d-4.
- Two binaries, old and new, over real sockets; FreeBSD at run time; the lab.
- `Ahead` and the parts of certificates (`asked`) beyond reading; `Seal` on the wire;
  what the carrier does when the send of a word fails.
- The author's tests were read, not run again, except by the quick set.
- The full suite and the full race suite (quick set only, as told).

## Runs

- `python3 tools/quickset.py origin/main` once, on f57ad0ff (tests branch) against
  fdca8ec0: **RESULT FAIL, 258 s**, and only by my two tests that are red on purpose:
  `TestLook4d2AResultWhoseSyncFailedIsSentAllTheSame` (origintxn, W1) and
  `TestLook4d2TheBookTakesAFrameOfASlotFromAnyPeer` (orderwire, W2). Everything else
  passed: build, build freebsd, vet, vet freebsd, lint, the four doc checks, the
  packages compat, record, authz, memory, sequencer, transport, the changed tests of
  fsservice, daemoncli, normalnode, compat, record, authz, memory, transport, sequencer,
  and the fixed tests (daemoncli, powercut, csidriver, storagecrash).
- My tests alone, and those of normalnode three times under `-race`.
- The digest of the ordinary run in a worktree of f4922955 (removed again):
  63ec4e36697a5ee9c5fb938e4a37b521e38146704cf276944a2883515a333e81, the same as in ded7c2e4.

## My tests

| File | Tests |
|---|---|
| `internal/origintxn/review_4d2_look_test.go` | W1 (red) |
| `internal/replication/orderwire/review_4d2_look_test.go` | W2 (red); an old grant again; one frame of a kind |
| `internal/normalnode/review_4d2_look_test.go` | off: envelopes as before; off: a peer that speaks of the order; the lost word over the carrier |
| `internal/replication/sequencer/review_4d2_look_test.go` | certificates doubled, late, with a gap; a B without them |
| `internal/fsservice/review_4d2_look_test.go` | a proved outcome stays behind a stuck holder |

`uname -n`: vm
