# Review of r15 slice 4d-4g, part 1: B's ordinary role for A's own writes

> **What:** an independent durability review of `r15-one-order-4d4g` 43c39e77 against
> `origin/main` 9f30847e. **Verdict:** PASS with conditions S1, M1, R1, R2, T1.
> **Sections:** Verdict; Findings; What held; Nothing in a daemon reaches it; The tests
> that changed; Rights (ad5 6f-2); Not checked; Runs. Tests: branch
> `r15-review-4d4g-tests`, file `internal/normalnode/review_4d4g_test.go`. No product code
> changed. Host: `vm`.

## Verdict

**PASS with conditions.** Part 1 may go to main, off. No client is answered for an own
write, and after a power cut nothing of one counts: I found no way around that. One
sentence of the spec is not held by the code (S1).

| | What | Due |
|---|---|---|
| S1 | A sealed B still takes a new slot of the ordinary role. Part 8 item 4 says that it refuses. | Before part 2 (A's end), or the sentence of the spec is changed with a reason; in any case before part 3 reads an ordinary chain |
| M1 | What B's ordinary role holds is never released: the kept role has no coverage verifier, and nothing calls `Release` for it. The room fills over the life of the process, and B then refuses each own write for good. | With part 2, which makes results come; with a test of the limit |
| R1 | DURABLEs that wait for their frame are never forgotten. Eight that name frames which never come make B refuse each DURABLE that overtakes its frame, for the life of the process. Needs an A that is wrong. | With part 2 |
| R2 | A fragment forgets the choice that B keeps, also a repeat that B answers as before. Behind it the DURABLE waits, and B neither answers nor refuses until the session ends. | With part 2 |
| T1 | The spec's list of what no test shows is shorter now (below); `RESULT_ACCEPT`, the certificate at B and the limit of eight frames stay unshown. | With part 2, which makes them reachable |

## Findings

**S1.** `KeptPartners.Seal` ends the phase role and tells A that B is lost. It does not
lose the order: `memory.OneOrder.Lose` is called only for an order that was made again. So
a fragment that A sent before it heard is prepared and answered behind the seal, and so is
the choice (`TestLook4d4gASealedBBehindAGrant`: two acceptances). The author's
`TestALostBRefusesAsOwnWrite` returns before it comes there, because A hears first. In
part 1 this costs nothing: the seal gives nothing of the ordinary role, and a chosen own
write is refused by the recovery. It matters as soon as a seal is taken as all that B held.

**M1.** `KeptPartners.For` refuses a config with a coverage verifier, and `Release` needs
one. `client_release.go` releases A's recipient only. In part 1 no own write gets a result,
so nothing could be released anyway.

**R1.** `partnerWrites.early` is cleared by nothing: not by a fragment, a session or an
install (`TestLook4d4gEightDurablesThatWaitForEver`). With the frame first B stays well.

**R2.** `partnerWrites.keep` clears the frames for every fragment before `Prepare` has
looked at it (`TestLook4d4gAFragmentAgainBetweenTheChoiceAndItsDurable`). The choice sent
again ends it. A well A sends a fragment twice in one session only if a resume races a
grant; I did not build that race.

## What held

- **An acceptance that B cannot keep.** A new session and a second install of the same
  authority find the role with what it holds. A frame or a DURABLE on a session that ended
  is refused, not READY, and changes nothing. A restarted B is another launch: it is not
  the authority's partner and takes nothing. A new epoch is a new authority and a new
  role. All of it is RAM, and item 5 says so.
- **A DURABLE before its frame** waits, is not answered, and is answered when the frame
  comes; both again are answered as before, nothing is held twice.
- **The session ends before A's DURABLE:** the origin says so, the slot stays as on the
  disk, and the next session brings all of it again; B takes it then.
- **Power cuts on disks that keep or tear** what was not synced, of A and of both, at each
  sync: the successor begins without the write or is refused; it never shows it.
- **Two roles, one order.** Read: both admit through one `OneOrder` under one lock; a phase
  frame is taken by the carrier before `Replication.Data` sees it, so neither role answers
  for the other. A certificate is B's ordinary role's only if its choice was made by A.
- **A fragment of another stream, creator or revision.** Creator and origin are checked
  against the sender; the grant's authority hash and sequencer against the installed one.
- **A counts B's answer once.** A repeat gives the same bytes; the acceptance names its
  target frame.
- **No lock over a send.** The answer is sent outside B's lock and outside the
  Replication's. It is sent from the carrier's receive worker, as the phase role does.
- **A cut of a transaction between two own writes** cannot be built in part 1: A's own
  slot stays open, and the Machine grants nothing behind it.

## Nothing in a daemon reaches it

`RoleConfig.runs` is unexported and has no setter. The one `RoleConfig` built outside
tests is in `internal/daemoncli/replserve.go`, another package. `partnerOf` returns
"not mine" without runs, before it looks at the session, so `Data` and `Control` go the way
they went; the only difference is one more lock and unlock of the Replication.

## The tests that changed

`TestCertificatesGoBeforeAnOwnGrantToB` (about 100 lines less):

| Assertion that went | Where it is held now |
|---|---|
| A gives one grant for its own request | `runWorld.own`, which the test calls |
| What goes to B: certificates, fragment, DURABLE | kept, same list |
| The slot is `Staged` behind the grant | kept |
| On the next session the same goes again, and nothing behind it | kept, with the choice in the list |
| B ends the session before A's DURABLE: the origin says not READY | nowhere in the author's tests; now `TestLook4d4gTheSessionEndsBeforeAsDurable` |
| B refuses A's own fragment | the rule changed (part 8). For a B without runs nothing shows it; by reading the path is as before |

`catchup_review_test.go`, `checkpoint_lease_test.go` and `checkpoint_test.go` (four
places): each receive now names its error. No assertion went; three fail as before if the
channel answers, and the fourth only logs.

## Rights (ad5 6f-2)

Places where B's right as memory holder must be asked, and nothing asks today:

1. `Replication.partnerData`, before `Prepare`: a `PREPARED_ACCEPT` is a promise.
2. `KeptPartner.asserted`, before `Choose` and `Result`, on both ways to it: from
   `partnerDurable` and from `partnerData` when the DURABLE came first.
3. `Replication.answerOwn`, before the send, also for a repeat that is answered as before.
4. `roleState` where it calls `KeptPartners.For` at the install (`run_roles.go`): a role
   whose right is missing is not built, and the kept role outlives installs as rights do.
5. `KeptPartners.Seal`: whoever seals ends these too. That is S1.

## Not checked

- normalnode whole and the author's quick set on 43c39e77; the full race suite.
- `RESULT_ACCEPT` and A's certificate at B, and the limit of eight frames.
- A registry revision other than the installed one, by a test: read only.
- The room limit by a test (M1 is from reading).

## Runs

- `python3 tools/quickset.py origin/main` once, on c0a35208:
  `RESULT PASS quick set of c0a35208 against fda38c89, 187 s`. The last test was added
  after it and ran alone.
- My tests under `-race`: ok. golangci-lint 2.16.0 with
  `--max-same-issues 0 --max-issues-per-linter 0` on `internal/normalnode`: 0 issues.
