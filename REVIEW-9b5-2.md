# Review of 9b5, round 2: session fixes and the barrier with fb5's producer

Independent durability review, report only. Drop this file at the merge.
Reviewed: `origin/9b5-evidence` at `1f4c3e75` against main at `707aadfe`.
No code was changed. The reviewer's tests (`TestReview…`) and mutants are not
committed; the text says what each did.

## Verdict

| Part | Verdict |
| --- | --- |
| Session fixes (`normalnode`, `authz`), active in every all-origin daemon | **PASS** |
| Snapshot barrier with fb5's producer (no configuration reaches it) | **PASS** |

Fix N1 (a test that sometimes fails) before the merge. N2 and N3 are small and
belong to the session fixes.

## Blocking findings

None. No run gave a false acknowledgement, a second application, or an
incomplete set that was reported, accepted or restored as captured.

## Non-blocking findings

**N1. `TestSnapshotEvidenceStops/the_copies_are_read/B` sometimes fails.**
It failed in the only full `-race` run of `internal/daemoncli`, and in 3 of 40 runs of:

    go test -race -count=40 -cpu 1 -run "TestSnapshotEvidenceStops/the_copies_are_read/B" ./internal/daemoncli

Without `-race` it passed 60 of 60. CI runs without `-race`.

- Message: "the received pointer is at 000… (false, nil), the CUT at …", from
  `snapshotevidence_fault_test.go:164` or `:170`.
- Cause: after a fixed 50 ms, `unusable` copies A's journal. A slow A moves its
  pointer and writes CUT only after that copy. `restored` then finds the CUT,
  opens the older copy and calls `t.Fatalf` in `checkpoint`.
- The product was right each time: the checks before that line had passed, so the
  set was not reported as captured. But `restore.Validate` was never asked, so in
  that order of events the test does not show what it claims.
- Fix: wait for a state instead of 50 ms, and let the helper return the missing
  pointer as an error.

**N2. Session rules that no author test holds.** These mutants survived the
author's tests in `normalnode` (names matching Carrier, Early, Roles, Live, Ready
or Durable) and, for the last row, all of `authz`:

| Rule undone | Reviewer's test that fails |
| --- | --- |
| waiting live messages are handled in arrival order (reversed) | `TestReviewHeldOrder` |
| DURABLE: creator is the sender | `TestReviewDurableForeign/creator` |
| DURABLE: stream origin is the sender | `TestReviewDurableForeign/origin` |
| DURABLE: an unrouted kind never waits | `TestReviewDurableForeign/kind` |
| `AwaitsReady`: class Live only | `TestReviewNoAuthority` |
| `AwaitsReady`: manifests declared; not yet READY | none, see below |

The order is promised in the comment of `SessionCarrier.receive` and matters for
CANCEL behind REQUEST. The code does keep it. The last two `AwaitsReady`
conditions are a second line of defence: by reading, the carrier holds only while
its own `awaitsPeerReady` is true and runs the full `Check` on everything else.
A unit test of `AwaitsReady` in `authz` would hold all three.

**N3. Messages of an ended session stay in memory, and go to a session that
uses the same ID again.** `dropEarly` runs only when another message is held.

- After an install, 4 of 4 waiting messages were still in `SessionCarrier.early`,
  also once the next session was READY (`TestReviewHeldThenInstalled`). The bound
  counts messages, not bytes: by reading, up to 64 messages of 1 MiB for each
  session.
- If a peer opens a new session with the old ID, a REQUEST held on the first
  session is handled on the second (`TestReviewSessionIDAgain`). The side that
  accepts the control connection chooses the ID. It is the same authenticated
  peer and its own message, and the full `Check` runs under the current
  authority, so it gains nothing. Still, it breaks "on the same session".
- Fix: delete `early[id]` where the carrier forgets a session.

**N4. "Not done" 16 is right, but understates the effect.** See the section on
idle origins: it also hits A's own origin and follows a long barrier, and the
daemon still reports READY.

**N5. The author's stop tests do not say why a set is refused.** `unusable`
accepts any error. In the reviewer's torn-write runs at HELD and at half of the
acks, the reason was always "set records are CUT and CUT, want CUT and
RELEASED". So these cases test the missing RELEASED, not the missing data. The
tests should compare the reason.

**N6. The barrier's own suite holds few of the evidence rules.** Seven of nine
mutants of the capture path survived the evidence, serve and refusal tests in
`daemoncli`. The tests in `normalnode` fail for all nine, so nothing is
unprotected; see the table below.

**N7. No security event for a held message.** A live message before READY used to
be denied with an event. Now it is held without one, and so is the 65th that
closes the session. By reading.

## Session fixes: what was checked

**(1) DURABLE before its DATA**

- *Not durable where it says:* DURABLE names a frame by hash. It is applied only
  once A retains exactly that frame, through the same recipient and Machine steps
  as before. While it waits, it binds nothing and A answers nothing.
- *Other session, epoch, authority or stream:* the queue belongs to the closure of
  one authority hash. `take` needs the same session ID. The sender must be the
  frame's creator and the stream's origin.
- *Twice:* `take` deletes. C's DATA and DURABLE replayed after publication changed
  neither the published cut nor A's next position; the session closed.
- *Replaced session:* the next session of that node drops the queue. A repeated ID
  is N3's case for live messages; for DURABLE it was only read.
- *65th:* 64 wait, the 65th closes the session with `INVALID`. An origin has at
  most 64 operations at A.
- *Changed behaviour:* a DURABLE whose frame never comes now waits quietly. Before,
  it closed the session. The operation stays open and nothing is acknowledged.

**(2) Live message before READY**

- *Without authority:* nothing waits without an installed authority, for an
  unknown session or for another peer. After `Uninstall`, a held REQUEST was not
  handled.
- *Check:* a forged reply that was held closed the session at READY, and the
  REQUEST behind it was not handled.
- *Install while three REQUESTs wait:* none was handled, on the old or the new
  session. The old session's READY and its later messages were refused.
- *65th:* closes the session with `BUSY`. An honest peer can reach this if its
  control connection is slow. Before the change, the first message did it.
- *Close:* with 64 waiting, `Close` returned within the 5 s limit in both orders
  (carrier first, replication first). The worker ended and nothing was handled.
  By reading, the new mutex is a leaf, `receive` holds no lock, and there is no new
  goroutine, so uc5's order in `Node.Close` is unchanged.
- *Order:* kept, also for a message that arrives after READY.

**Mutants, author's tests**

| Rule undone | Result |
| --- | --- |
| DURABLE does not wait; is never taken; is taken twice; is taken on any session; old queue kept; no bound | all fail |
| Live not held; no bound; ended sessions kept; handled twice; dropped at READY; own READY not needed; transport check without the exception | all fail |
| The rules in N2 | survive |

## Barrier: what was checked

**Evidence in the document's table against the code**

| Evidence | Where it is demanded | Undone: fails in |
| --- | --- | --- |
| something is published | `SnapshotGate.cut` | `TestSnapshotCutCaptures` |
| gate closed and drained | `SnapshotGate.cut` | `TestSnapshotCutCaptures`, one more |
| copies reach what K covers | `SnapshotCut.View` | `TestSnapshotEvidenceMissing/a_frame_short`, two more |
| a stream of every admitted node | `complete` | `TestCheckpointNeedsTheWholeInventory` |
| every stream of the last checkpoint | `complete` | same test |
| same install | `Capture`, and again right before the pointer moves | `TestCheckpointCapturerServesTheBarrier`; `TestCheckpointChecksTheInstallLast` |
| same authority as the last checkpoint | `gather` | `TestCheckpointRefusesAnotherLineage` |
| manifest durable before CUT | `ClosureCapturer.Capture` | `TestSnapshotEvidenceStops` |

Only the coverage and the manifest rule also fail a test of the barrier's suite in
`daemoncli` (N6). B's copy and decision, and one ack for each dataset, are bb5's
rules. Their code is not in this change.

**Foreign or incomplete evidence at the restore** (`TestReviewForeignEvidence`):
another authority, a stream of another epoch, and each dataset left out in turn
were all refused with a fitting reason. A's journal could not be left out this
way, because the author's helper opens it first.

**Kills and lost writes.** The author's kill copies the disk and then stops the
daemon in the same process. It misses:

- SIGKILL and power loss: the copy reads the page cache, so a missing or misplaced
  `fsync` never shows, for file data or for directory entries.
- A torn or reordered last write.
- One moment for the whole disk: the files are copied one after another while the
  daemon runs. The other two disks are copied later.

The reviewer cut the copies by hand:

| Damage on the copied disk, then a restart | Result |
| --- | --- |
| last 7 bytes of A's record log, of A's stream, of both, or of B's log; at HELD and at half of the acks | ABORTED(restart), restore refused |
| the same after RELEASED | RELEASED(CAPTURED), restores |
| A's pointer or manifest torn or lost, at HELD | ABORTED(restart) |
| the same after RELEASED | the old set stays captured and restores |

After the last two rows, the next barrier ended ABORTED at a cut deadline of 0.5 s;
the reason was not separated from the known refusal of another authority. A torn
*seal* of a journal segment makes the daemon refuse to start ("journal stream
corruption"). That is older, documented behaviour and fails closed.

**The hook.** `serveOptions.assemble` and `capture` are unexported. No code outside
tests sets them or `ReplicationConfig.Checkpoints`, and no configuration key leads
there. Without them, every barrier request is refused before any effect with the
same text as before. The barrier part changes no other path. The session fixes do
change behaviour without a key, as intended: no format changed, but two cases that
closed a session now wait.

## An origin does not come back: right, and worse than it sounds

Tested with three daemons and a transport timeout of 1.5 s in place of 30 s.

- **Idle:** after the timeout the sessions close and are dialled again. All three
  daemons report READY and `Origin()` returns no error. Yet every write on A, B
  **and A's own origin** fails: "origin: gated: session with the memory recipient
  closed". An install of the same authority brings B and C back.
- **After a barrier:** a set held longer than the timeout still ends
  RELEASED(CAPTURED), and then the origins of B and C are gated. The request
  command's default hold deadline is 60 s, twice the real timeout.

For a real node: 30 quiet seconds stop all writes until someone installs again,
and readiness does not show it. No data is lost and nothing false is
acknowledged. This is older than the change. Today no configuration plans a
REQUEST, so no daemon can get there. Before the wiring, item 16 should also name
A's own origin, the long barrier and the misleading READY.

## Checks run

- `go test -race`: `normalnode`, `transport`, `replication/...`, `snapshot/...` and
  `checkpoint/...` pass. `simtest` and `snapshot/book` first hit the default
  10 min limit under load and passed alone with 55 min.
- `go test -race ./internal/daemoncli`: one failure, N1. Without `-race`, every
  test of the author passes.
- `go vet ./...`; `go vet` for FreeBSD on the three changed packages; the linter on
  the same packages: clean, apart from one unused function in the reviewer's file.
- Documentation checks and their 63 unit tests: pass.
- Reviewer's tests: 9 in `normalnode`, 5 in `daemoncli`, also with `-race`. The
  torn-write test passed 25 of 25 runs.
- 20 session mutants and 9 barrier mutants, one at a time.

## Not checked

- SIGKILL, power loss, a real file system that loses unsynced writes, ZFS, FreeBSD
  at run time, and the lab.
- The real 30 s timeout: the tests used 1.5 s.
- Memory of 64 held messages of full size: by reading, not measured.
- bb5's and fb5's own code beyond what the barrier calls here, and gb5, which is
  not merged.
- A second barrier after a lost pointer with a long cut deadline.
- The planner, trust delegate and copies of the tests stand in for parts that do
  not exist yet. What the real ones will do is open.

# Round 3: N3 at `5f493364`

Reviewed: `git show 5f493364 -- internal/normalnode` only. Report only.

**PASS for the merge of `5f493364`.** N3 is closed.

**Why.**

- `forget`, the hook of a session's end, deletes the live messages that wait for
  READY; `Close` drops them all. `sessionClosed` deletes the waiting DURABLEs.
- Each message carries the registration it arrived on, as a pointer and not as an
  ID. `hold` and `dispatch` compare it with the current one, so a message in the
  inbox, or already taken by the worker, is not handled on a later session with the
  same ID.
- `TestEarlyLiveEndsWithItsSession`, skipped before, runs and covers waiting, taken
  and new messages. `TestEarly` and `TestCarrier` pass 5 times with `-race`; that
  run was on the 1d5 head `e61cd383`, which contains this commit.

**The open case: a message in hand while its session closes and opens again.**
The worker has passed the check in `dispatch`; then the session ends and another one
with the same ID becomes registered. It does not block. By reading:

| Message in hand | What can happen |
| --- | --- |
| REQUEST, DATA, DURABLE, PUBLISHED | Admitted only if the new session is READY with the same launch, authority hash and closure. It is then that peer's own message under the same authority, as if it had arrived just before the close. Grants, slots and hashes are checked as always, so it applies nothing twice and acknowledges nothing false |
| manifest, vote | must carry exactly the header of the new session, which is equal only for the same two launches, authority and ID |
| READY | must name the hashes of both current manifests |
| read | the answer goes to the same authenticated launch, which may read it anyway |
| any that is refused | `fail` closes by ID, so it can close the new session needlessly. The peers dial again |

A REQUEST handled this late can leave an operation open, as one handled just before
any close can. That is the known loss of availability, not a wrong result.

**Can an ID come back at all?** Not from an honest node: the side that accepts the
control connection draws a random UUID for each session. A faulty or hostile peer
that accepts can repeat one, but only for sessions with itself.

**Not checked.** The open case was read, not run; there is no test for it.
