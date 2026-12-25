# Review of r15 slice 4d-4b (771c61ef), a second look

Independent durability review of `r15-one-order-4d4b` 771c61ef against 4d-4 on `main`:
the wiring of the runs into the roles, behind `RoleConfig.runs`, which only tests set.
My own attacks; the author's runs were not repeated; no product code changed.

- Tests: branch `r15-review-4d4b-look-tests` (from 771c61ef),
  `internal/normalnode/review_4d4b_look_test.go`.
- Host: `vm` (`uname -n`).

## Verdict

**PASS with conditions.** 4d-4b may go to `main`, off. All conditions are due in 4d-4c,
before anything but a test can set `RoleConfig.runs`.

| ID | Condition | Due |
|----|-----------|-----|
| P1 | The release of a Machine's pins is two steps (`CertificateStop.Stop`: `set(nil)`, then `released = true` under a second lock). `closureRuns.release` calls it without the stream lock, after the service is closed and before the closure is fenced. A step of the Machine between the two sets a pin that nothing takes away: the trim of that stream stops there for good (T1 again). Measured directly: 3 and 7 of 20000 rounds. Cure: drop and mark in one critical section, or release the pins under the stream lock behind the fence. | 4d-4c |
| D1 | The roles give the gate `RoleConfig.room`, which only the client path builds. Without it the install with runs succeeds and the gate asks no disk at all (`gate.disk == nil`; a run of any size enters). Refuse runs without that room, or give the gate one. | 4d-4c |
| L1 | `runLedger` takes a frame without a token while anybody holds the stream. A call into a Machine with runs from outside the stream lock was refused before (the Machine poisoned); now it is taken while another call holds the stream, and the two race on the Machine. Today every caller has the lock (I found no other), but 4d-4c adds callers (the daemon's service, Recover, who asks it). Either hand the token of `streamLock` to the Machine, so that the check is exact again, or keep a test that fails for a call without the lock. | 4d-4c |
| C1 | `closure.release` runs under the locks of the install and calls `TransactionService.Close`, which takes the stream lock and then waits for the service's goroutines. With the test's empty log nothing waits. With the real log, history and snapshot gate none of them may need the lock of the Replication or of the roles. Show it with the real service. | 4d-4c |
| D2 | The roles give the gate no cache domains. A view that has one refuses the install with runs (`NewRunGate`), which is the safe side today. The daemon's roles need the domains and their `Clean`. | 4d-4c |

## What was attacked, and what held

1. **Lock order between an install and A's stream lock.** Read: the install has the
   Replication's and the roles' lock, then `closure.release` takes the stream lock. Under
   the stream lock the run's paths take only leaf locks: the End's, the carrier's, the
   Authorizer's (`orderSender.send` asks `auth.Ready`, not `SessionReady`). Run
   (`TestLook4d4bAnInstallBesideARunThatIsDriven`, under `-race`): eight worlds, three
   goroutines that ask, drive, look at the holder, offer B certificates and make B say
   its word, and an install of another authority beside them. No install and no caller
   waited, every request got an answer (INDETERMINATE), also one asked behind the
   release; no pin and no End stayed; the race detector said nothing.
2. **`runLedger`.** `TestLook4d4bWhatTheLedgerOfRunsTakes`: refused if nobody holds the
   stream, if a writer without a holder has the lock (as `Place`), and if a call names
   another call (an old token); the ledger without runs still refuses a call without a
   token. Taken, as far as the token goes: a call without a token beside a foreign holder
   (L1), and under the service's lock. A released role's ledger takes nothing, with a
   holder or without, and its stream does not move. A frame of one run cannot go into
   another by this way: one run has the closure at a time, and all of it is under the one
   lock. The holder is per `SerialStream`, so a second closure on the same shared journal
   is no holder for the first (read, not run).
3. **A second install in the middle of a run.** `TestLook4d4bASecondInstallInTheMiddleOfARun`:
   behind each number of frames between A and B (57 to 81 cuts), the rest lost, then the
   same authority installed again by all three nodes, by A alone, by B alone. Every run
   ended COMMITTED on the next session for the one who had asked, one service, and a
   write of C and a second run went on behind it. B's new End with its empty book is
   filled by A's repeat. After such an install B's carrier keeps a `not sent` in
   `LastError` from the session that the install ended; harmless.
4. **A phase message lost.** At a READY session with an error: the author's test; not
   repeated. Lost without an error: covered by the sweep of 3 (the next session brings
   it). At a session in its handshake
   (`TestLook4d4bAPhaseMessageAtASessionInItsHandshake`): the grant is made, nothing
   leaves (the Authorizer lets nothing out before the session is negotiated), the session
   is left alone, its READY and B's word bring the grant, and the run commits on that
   session. The order is safe: `MarkReady` comes before the End's `Ready`, and `Send`
   keeps the message under A's lock before it asks whether the session is READY.
5. **The End after the role went, twice, never.** `TestLook4d4bCallsAfterTheRoleWent`:
   after the release, READY of B and of C, `Ahead`, a word, a frame, the look at the
   holder, `drive`, a second `release`, and a new request: nothing waits, nothing is
   written, nothing is pinned, both requests hear INDETERMINATE. A second install stores
   the same End on A and a new one on B (3). An End that is never asked (carrier without
   `Order`) cannot happen through `Node`, which sets both together; not run.
6. **The pins.** They go with the role (5), except through the window of P1
   (`TestLook4d4bAPinThatIsSetWhileTheRoleGoes`).

## My conditions of 4d-4

- **G1** met: `Unfinished.AtGate`, the gate's reason in `Why`, no advice to replace B;
  `RunDomain` says who cleans a domain. A lost B still comes first.
- **G2** met: the crash world's view has a cache domain and its word is asked in a run.
- **K1** met: `KeptPartners.For` takes no stream, coverage or transfer of an install, and
  tells A through the newest install. **The changed expectation in my file is right**: it
  asked for the fact of 4d-4 (first install told), and now asks for what K1 demanded
  (newest install told), with the refusals added. The roles stay lost for the process.
- **T1** met, but for P1.
- **Z1** met: the tail of zeros stays refused, and the docs say why and that it is
  reasoned, not measured.

## With runs off

Read every changed line of today's paths. `c.runs` is nil: `verifies()` gives nil,
`stepped`, `release` and `drive` do nothing, `sequence` is `Sequence`, `joinOrder` returns
at once, the Machine is built by `sequencer.New` with the same Config, the carrier gets no
`Order`, the pins are the zero value. `baseline` is the same code moved. `reset` stores a
nil End where none was. No byte and no order differs. My earlier tests
(`TestLook4d2Off*`, `TestLook4d3TheOrdinaryRecoveryStateIsAsBefore`, `TestLook4d4*`) pass.

Reach: `runs` and `runsConfig` are unexported; no product code sets them; nothing decodes
into `RoleConfig`. `sequencer.NewWithRuns` is exported and called only from the roles
behind `runs`; `Authorizer.AdmitOneOrder` is exported and called only by tests. No key,
flag or file reaches it.

## The cut to 4d-4c

In the right place. Nothing of 4d-4c is needed for 4d-4b to be on `main`, off: the three
open parts (the service in the daemon with its log and `Recover`, B's ordinary role for
A's own writes, phase cuts in `PublishedLog`) are all needed only to switch it on, and the
spec says so. What 4d-4b cannot show for that reason: a restart of A with its roles (the
tests' log is empty and has no history), and an own write of A through B to its end.
P1, D1, L1, C1 and D2 belong at the start of 4d-4c.

## Seen, no condition

- A B that says its word again and again slows A's runs: with a word every 0.5 ms one
  run in 0.4 s commits instead of several, and without a pause none. `TellOrder` is
  called once per install and per word taken back, so no daemon does this; a B that
  flaps would.
- `closureRuns.Send` asks the Replication's End, not the closure's own. With one closure
  per process they are the same.

## Not checked

The full suite and the lab (quick set only); real sockets (the in-memory net only); the
real service log and `Recover`; more than one volume; two closures over one shared
journal; B's ordinary role; a silent loss on a session that then lives on without any
install or new session.

## Quick set

`python3 tools/quickset.py origin/main` on 27b38321, once:
`RESULT PASS quick set of 27b38321 against 1505cffb, 552 s` (over the five minutes: the
branch carries merges from `main`, whose packages ran too). The note that code of
`internal/replication/authz` and `internal/origintxn` changed without a test of the
package is the author's `Ready` and `Waits`; both are run by tests of other packages.
