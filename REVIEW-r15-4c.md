# Review of r15 slice 4c (fae9e9b5)

Verdict: **PASS with conditions** C1 to C3, all due with **4d**, before the first message
of the wire carries certificates and before anything can turn runs on. Nothing is due
before this merge: with runs off, none of them can be reached.
Report only; drop this file at the merge. Tests: branch `r15-review-4c-tests`.

"Tried" means that a test of mine ran it; "read" means that I only read the code.

## C1. B's lost answer to `Learn` blocks the closure for good (tried). Due: 4d

B takes certificates that come ahead, and its answer is lost or still under way. A cannot
know that, and each thing that it can do is refused, because B wants *exactly* the
certificates after its last slot:

- it sends them ahead again: `ErrOrder`;
- it gives a slot whose M is B, an ordinary or a phase one, and adds them: `ErrOrder`. The
  grant is installed by then, so the slot stays open. Nobody can write any more. For a
  phase grant the certificates are in the message, so that sending it again changes nothing.

`Learn` followed by a grant before the answer is enough; no message need be lost.
Red on purpose: `TestReview4cTheAnswerToLearnIsLost`, three cases.

Smallest cure (tried in the working tree, not committed): in `OneOrder.follow`, skip the
certificates at the front whose serial is not above B's last slot; the one at that very
serial must be the same, else it is a fork. The three cases then pass, and so do all tests of
`memory`, `origintxn` and `sequencer`, with two exceptions: the step "one again" of
`TestBLearnsAhead`, which asks for the refusal and has to change, and C2. A gap, another
line, one twice in the middle and a wrong order stay refused.

## C2. B's answer to `Learn` counted twice drops certificates that B never got (tried). Due: 4d

`PartnerLearned(n)` drops the first n certificates, whatever they are. If the answer comes
twice, and slots came in between, A drops new ones. B can then never prove the next slot
that it is M of, and A no longer has what is missing: a slot that stays open, as in C1.
Red on purpose: `TestReview4cTheAnswerToLearnComesTwice`.

Smallest cure (not tried): the answer names the last certificate that B took. A drops up
to that one, and does nothing if it is not in the row.

## C3. What 4d must say (nothing red). Due: 4d

- **A successor whose B never gives its word (tried).** Its first run waits, and every write
  behind it, without an answer; `DenyWaiting` does not help, on purpose. So one B with an old
  version stops the closure. Know B's word before the successor is installed, or say who
  answers and when.
- **B's order must live as long as B's launch (tried).** One made again under the same launch
  is empty, A has forgotten the certificates, and the next slot stays open. A real restart is
  a new launch and so a new authority (read). But a second install of one authority in the
  same process must keep the object.
- **The word is not checked (read).** Nothing ties it to B's roles sharing one order. Let the
  code that builds both roles give it, not a setting.

## The points of the request

| Point | Result |
|---|---|
| A serial that only one role has seen | Holds, tried: writes, declines, 65 barriers and runs over both real roles of A and B. For B built again see C3. |
| One certificate too few or too many | Too few is rightly refused. Too many: C1. |
| Harmless reorder or loss | Phase messages: tried, each may come twice, and 3038 old ones came late; nobody was stuck. `Learn`: C1 and C2. |
| B's word and a new B | The word holds for one launch and one Machine; a new B is a new authority (read). See C3. |
| What acts with runs off | Nothing that a node runs. The phase memory role (`PhasesAlone`) is built only by tests and the simulator (read). A real node's memory role has no `OneOrder`; it now only refuses certificates, which nobody sends (read). |
| Memory of A | Tried: 1069 bytes for each slot while B is M of nothing, so about 1 GB after a million slots, without a limit. Only with runs on. The limit of 256 slots that the text sets for 4d makes it about 270 KB. If B does not answer, that limit alone frees nothing: 4d must say what A does then. |

`Machine.Last` has no lock of its own. The ordinary role of A asks it under the stream lock
today (`closure.accept`, read); the phase role must do the same in 4d.

## Checks

Quick set of 4e7a5ac3 (tests branch) against fae9e9b5: build, vet, lint and all fixed tests
pass. RESULT is FAIL because of the two red tests above, and for no other reason. No full
suite, no lab.
