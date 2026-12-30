# Review of ad5, slice T13: the etcd gate

Independent safety review of 2026-12-30: commits b4ccbf12, bd6f9580, 3c278f98, 4b30190f, 9348754b, 21f7c4b8, 51602231 and
2a72994e, as merged in 5d237373 (`internal/daemoncli`, `last()` in `internal/recovery/takeover`). Report and tests only; no
product code or spec changed. My tests are `review_ad5_t13_test.go` in `etcdgate`, `normalnode` and `takeover`, and
`review_ad5_t13_linux_test.go` in `daemoncli`. One with `Shows` in its name passes while its finding is there; the cure turns it round.

**Verdict: PASS with conditions.** The merge needs none of them: the key is off by default, and no attempt can be started outside a
test. I found no acknowledged write that is lost, no gate that opens after a look which failed or which showed a foreign reservation,
and no ordinary outage that leaves a gate closed for good. Findings 1 to 4 are due before the slices named with them.

## Findings

| # | Severity | Finding | Due | Cure |
| --- | --- | --- | --- | --- |
| 1 | **High once wired** | **The successor's gate can end for good before it ever opens.** Part 06 installs the successor at `I3` and activates it at `I4`. A look between the two finds the reservation of the attempt that made this very authority, while the activation is still the old one. `judge` takes that for a foreign attempt: `End` under the *new* hash. After `I4` it stays `SUPERSEDED` until the daemon restarts, and a restart ends the launch that the successor names. Test: `TestReviewT13ShowsTheSuccessorEndsBeforeItsActivation` | in T12 | Best: T12 only stores at `I3` and brings the successor into the roles after a read that shows `I4` (the review of T18 asks the same). Also in `judge`: a reservation whose epoch is that of the installed authority is a wait (`UNCONFIRMED`), no end |
| 2 | **Medium** | **An etcd that was restored from a backup has no way back.** Its revision is lower, or its cluster ID is another one (as after a restore of a snapshot with a new token). Both keep every gate closed until the daemon restarts, as `seen` is only in RAM. That is the safe side. But a restarted node does not serve under this authority again (tested for C, the same without the gate; A's launch is the authority's own). So the volume is closed for good, and part 08 says only *until a person looks* | before the key is used outside a test | A command of a person that says *this etcd is the right one*, with the revision and the ID that it accepts, audited; it forgets `seen`, and the three conditions then decide as ever. Until then the text has to say that there is no way back |
| 3 | Medium | **A finished attempt hides one that nobody knows any more.** In `last()` the new test for `Finished` comes before `c.unsure`. A takeover went well, a later attempt began here, and its logs were moved away: the log of the volume still names it, `unsure` is true, and `Last` says that there is nothing. Before 21f7c4b8 a stand with `Unsure` was given. Nodes that it stopped are then named nowhere. Test: `TestReviewT13ShowsAFinishedAttemptHidesAnUnknownOne` | before an attempt can finish (T12) | after `done`, go on to the branch of `c.unsure`; nothing only if that is false too |
| 4 | Medium | **Whoever hears of the opening can keep the gate open.** `say` calls `Changed` in the goroutine that looks, after `Node.Open`. In the daemon that is a line of the log. If standard error is not read, the write blocks, no look follows, and the gate stays open through any outage and any attempt, while calls go on. Test: `TestReviewT13ShowsABlockedListenerKeepsTheGateOpen` | before the key is used outside a test | hand the status to a goroutine of its own that keeps only the newest one. Closing is right already: `Node.Close` comes first |
| 5 | Low, text | **With the key, `D2` ends the authority and no longer `D3`.** Each living node ends its gate about a second after the reservation. An attempt that stops between the two (an emergency, a lost right, `takeover-end`) used to stop nobody. Now the volume serves nothing until a later attempt finishes, and `Stand.Stopped` names no node. Part 12 still says that `D3` stops the gates | with the end of `TAKEOVER_NOT_BUILT` | part 12 and the text of the command; the stand says it when the attempt is reserved |
| 6 | Low | **The gate of A is asked before a read and not after it.** A read that began before the closing is answered after it, however long it takes, and P7 gates completions too. The node that asked may have an open gate. No other authority can have acted by then without the proof that A's launch ended, so this is no stale read today. Test: `TestReviewT13ShowsAnAnswerOfAReadBehindTheClosedGateOfA` | before the key is used outside a test | ask again after `reads.Serve`, and refuse |
| 7 | Low, not reachable | **Two paths know nothing of the gate.** A closed A takes a `BarrierRequest` (Sync), and `finishStopped` tells the success of a repeated numbered call that the gate held, when the node stops. Both belong to the lab front ends, which exclude retirement, which takeover needs. Nothing in `startEtcdGate` says so. Tests: `TestReviewT13ShowsAClosedATakesASync`, `TestReviewT13ShowsAStopTellsAHeldSuccess` | before a front end runs beside takeover | `startEtcdGate` refuses `Barriers` and `Numbered`; or gate both |
| 8 | Low | A detection by an attempt whose write fails is never written: `supersede` tries once. Part 08 promises it for every failed write. Nothing opens by it. Test: `TestReviewT13ShowsASupersededDetectionIsNotWrittenLater` | any time | try again while `pending` is set, or change the text |
| 9 | Low, text | T2 counts the first failure of *each* read and of the watch. Only the gate's own look closes it: a failed read of the floor's client or of `all_origin_etcd_watch` does not. The own look comes within a second, so this is enough, but part 08 should say it | any time | one sentence |
| 10 | Low | A damaged file in `gate-v1` keeps the daemon from its start, though records of an earlier launch decide nothing for this one. A restart is what costs most here | before the key is used outside a test | only report damage in a file of an earlier launch, or say in part 08 that the directory may be moved away |

## Cures (author, 2026-12-30)

One line per finding, with its commit. The tests with `Shows` in their names were turned round and lost that word.

1. `c5fd8af0`: `judge` waits while the reservation is that of the installed authority (epoch, generation, configuration); any other one still ends the gate. `TestReviewT13TheSuccessorWaitsForItsActivation`, `TestAnotherAttemptEndsASuccessorBeforeItsActivation`. The rest is T12's, and part 08 says it: only stored at `I3`, in the roles after a read that shows `I4`.
2. `42624c55`: `etcd-accept`, audited; it opens nothing and is refused for what can be told to be wrong (part 08, *The way back after a restored etcd*). `TestARestoredEtcdIsAccepted`, `TestAnEtcdThatForgotIsRefused`, `TestEtcdGateAcceptsARestoredEtcd`, `TestEtcdGateAcceptsNothingWithoutEachNode`, `TestWhatANodeSaysAgainstAnEtcd`. **Left:** a copy older than the last activation has no way back, and two etcds with one ID cannot be told apart. Beside it `01eca1f8`: `takeover-start` refuses (`NO_ETCD_GATE`) while B or C runs without the key; `TestARefusedTakeoverCommandAtADaemon`, `TestFactsSayTheEtcdGate`.
3. Cured before, in `da54f13e`.
4. `c5fd8af0`: whoever hears of the gate has a goroutine of its own. It keeps the last 16 states, not only the newest, so that the log shows each closing. `TestReviewT13ABlockedListenerKeepsNoGateOpen`.
5. `c4576dbe`: the stand and `takeover.controller.reserved` say it, and such an end needs a person; the texts of both commands and parts 08, 12 and 18 name `D2`. `TestAReservedAttemptNeedsAPerson`, `TestTakeoverKeepsEveryWrite`.
6. `9a5946bd`: A asks the gate again behind each read. `TestReviewT13NoAnswerOfAReadBehindTheClosedGateOfA`.
7. `9a5946bd`: both are gated. `TestReviewT13AClosedATakesNoSync`, `TestReviewT13AStopTellsNoHeldSuccess`.
8. `c5fd8af0`: a detection that was not written is tried again. `TestReviewT13ASupersededDetectionIsWrittenLater`.
9. Part 08 says that only the gate's own look closes it. Text only.
10. `0be24212`: a damaged file of an earlier launch is renamed to `damaged-<name>`, with a warning. `TestGateLogRefusesWhatItCannotRead`, `TestGateLogCannotSetAside`.

## The questions

- **A write or read acknowledged behind a closed gate:** no at B and C. `finishGated` ends a call under the read lock, so nothing ends
  well once `Close` has returned; two seconds of a gate that flaps under four clients, also with the race detector, showed none. At
  A: finding 6. A write that A had granted before goes on and is told by B or C if their gates are open; that is as part 08 says.
- **A result that another authority contradicts:** none found. A held success is told only if the gate opens; an authority that ended
  gives `IO` for a mutation and `Unavailable` for the rest. If a successor is installed while a call waits, it is told under that one. That is
  right as long as a takeover keeps every completed write, which is what the takeover has to prove anyway.
- **Opening beside a reservation:** the last look before an opening has none, and the record compares the revisions of all four keys. A
  reservation between that look and `Open` closes the gate at the next look, as for a gate that was open. After `D3` or `C1` at this
  node `Holds` refuses.
- **From a failed look to the closing:** a look has at most 5 s, the pause is 1 s. With 1 s for a look and a way that hangs without a
  word, the gate closed after 1.01 to 1.04 s. A look that hangs in the TLS handshake ends by the same time limit. A machine that was
  suspended goes on with an open gate until its next look ends. P7 says so; the promises of B and C and the fence of A cover it.
- **A member of etcd that lags:** the look is one linearizable transaction and needs a quorum. A lower revision can only be an old copy.
- **A node that was itself replaced:** its record compares the activation and is a conflict. Another launch of the same node that records at
  the same moment opens nothing here, and the next round does.
- **Two nodes at once:** each has its own key, and none compares the other's.
- **A crash at each write:** the author has it. I added faults in any order: 1,500 histories of 40 rounds (400 stay in the tree) with
  outages, lost looks, lost answers, a recorder without a way, failed writes, crashes and restarts. The gate was open only after a good look.
  Each opening after a closing had the whole outage on the disk and exactly that withdrawal in etcd. Once all was well it opened within
  four rounds. With an attempt it never did.
- **Flapping:** 300 outages with restarts: at most 96 records, and it opens at the end.
- **Closed for good after an ordinary outage:** no. Three real members were stopped and started one after the other, then the way to one
  hung: the gates opened again each time and stayed open, and every acknowledged write was in the journals. C does not serve after a
  restart, in an outage or not, but it is the same without the key. A restored etcd: finding 2.
- **The daemon stops:** what is held ends in doubt, but for finding 7.
- **The controller's certificate:** opened for `CheckController` and `RecordWithdrawal`, closed after each, kept nowhere. No path from it to
  `Reserve`. The price of F11 stays: whoever has the root of any node has a key that may write grants.
- **Without the key:** no gate, no client, no directory. Two things change for others: `takeover-start` needs the right to
  `withdrawals/`, which is documented, and the scan of the journals knows the name `gate-v1`.

## What ran, what did not

My tests ran alone, and with `-race` but for `TestReviewT13RestartOfC`; the machine was loaded by others (up to 33). I did not repeat
the author's tests and ran no whole package. Not checked: FreeBSD (nothing in the slice depends on the system but the sync of the log,
which is that of the other stores), a real suspend, a disk that hangs under the log at a real daemon, the audit and size of
`replication-lag`, T7, T8a and the cures, which others read.

## The cures

An independent review of 2026-12-30 at 7519c10d of two sets: the cures above, and those of [the review before T10](REVIEW-ad5-t10-pre.md)
(39861091, aa48f281, 4d287e66, 0f4a6985, ce20214d, d9643826, 30499f1b, 8582f793: takeover daemons formed by commands). Tests and
report only. My tests are `review_ad5_r3_test.go` in `etcdgate` and `takeover`, and `review_ad5_r3_linux_test.go` in `daemoncli`.

**Verdict: PASS with conditions.** The merge needs none. All ten findings above are cured, and all eight of the other review. I found no
way in which `etcd-accept` or the formation lets two authorities serve or loses an acknowledged write.

| # | Severity | Finding | Due | Cure |
| --- | --- | --- | --- | --- |
| C1 | Medium, asleep | **Three nodes of which one lacks `all_origin_etcd_gate` are formed, and no takeover can ever begin there.** The builder compares `all_origin_takeover` and not the gate. `takeover-start` then refuses with `NO_ETCD_GATE`, and the way that it names, *from their next planned start on*, is none: a node of such a cluster that starts again is no member any more. It shows when A is lost. Test: `TestReviewR3ShowsAClusterThatNoTakeoverTakesIsFormed` | before `TAKEOVER_NOT_BUILT` goes | the key in `firstTerms` and format 2, *on every node or on none*; the builder says it if all are without. The refusal says what a start costs there |
| C2 | Low | **The builder reads the formation in the status of each daemon and does not compare its ID.** With another UUID at one node everything passes up to the installs, and then each node says *this launch never forms*. The cluster ID and three launches are spent, as in the old finding 6. Test: `TestReviewR3ShowsTwoFormationsGetOneFile` | before T12 | the ID in format 2, compared; also refuse one that has ended, as Static-cluster.md says already and `checkFirstOrder` does not look for |
| C3 | Low | **An attempt that only began is called reserved.** If a look of `D1` is told of a launch while a line stands against the attempt, its log of the asks begins without a find (0f4a6985). `mayBeReserved` (c4576dbe) takes it for one whose answer is not known. That log takes no reservation, and etcd has none. The stand says *the volume serves nothing until a later attempt finishes* while all gates are open, and somebody can begin a takeover for it, which does close them. Each set is right alone. Test: `TestReviewR3ShowsAnAttemptThatOnlyBeganIsCalledReserved` | before `TAKEOVER_NOT_BUILT` goes | `mayBeReserved` is false without `Finds()` |
| C4 | Low | **`etcd-accept` at an open gate looks before it asks whether anything is to be accepted.** (a) A look that fails or finds an attempt only refuses the command. The gate stays open until the next round, which waited for this look: up to 5 s more for each command. `T2` allows no such delay. (b) An old copy that no round has seen yet is taken: the gate never closes, and no record is written. An outage of more than a second excludes (b). Tests: `TestReviewR3ShowsALookOfAcceptClosesNoGate`, `TestReviewR3ShowsAcceptAtAnOpenGateSkipsTheRecords` | before the key is used outside a test | refuse with `GATE_DOES_NOT_WAIT_FOR_IT` before the look while the state is `OPEN`, and again before `seen` is replaced |
| C5 | Low, text | **Two people who accept at two nodes at once refuse each other,** as a node has one look at a time. That is safe, and the next try passes. But `NODE_DID_NOT_SAY` advises to *start the daemon of that node*, and speaks of *a disk that does not return*. Seen in the runs of `TestReviewR3ThreePeopleAcceptAtOnce` | before the key is used outside a test | for `ErrLookRuns`: give the command again, one node after the other |
| C6 | Trivial (by reading) | The facts do not say that the gate of a node has ended. If B's gate saw a reservation that the copy forgot, no node was asked and C had not seen it, C accepts and serves while B stays `SUPERSEDED`. No harm: that attempt ends with `etcd-restored`. Part 08 says that such a takeover shows at that node | any time | a word in the facts, or in part 08 |

### The questions

- **`etcd-accept` used wrongly.** *An old copy:* one without what this node saw, or with a newer reservation, is refused, also if that comes
  while the others are asked. *Another cluster:* its keys have another prefix, so it has no grant and is refused. *Two operators:* six
  commands at three nodes, four times, with a restart of etcd between: no deadlock, and every acknowledged write was kept. *A node that is away or
  sees no etcd:* refused. *A takeover elsewhere:* the authority, the promise, the answered attempt or the reservation shows it, and one that begins later closes the
  gate as ever. *The etcd before comes back:* nobody can see it by the ID, and the text says so. A second authority also needs
  the partner's answer and A excluded, so I found no way to it by etcd alone.
- **400 histories** of 60 rounds with copies, old and older, outages, lost answers, failed writes, crashes, attempts, and a person who
  accepts whatever the status shows (284 taken, 1,530 refused): the gate was open only behind a good look, with its withdrawal
  on the disk and in etcd, and never again in a launch that saw an attempt.
- **A successor that waits for ever:** no. `made` compares the configuration, which is random for each attempt. A later attempt ends
  the gate; an attempt that never comes to `I4` leaves it closed, which is right.
- **Results held and told late:** `finishStopped` ends in doubt, and nothing waits there, as the client has stopped. A read behind a closing and an
  opening in between is told; the authority was the same all the time.
- **A listener that blocks:** the looks go on. One goroutine and at most 16 states stay.
- **A formation over data or an earlier one:** the checks for a fresh journal, no earlier launch and an empty directory are as before, and the builder still
  runs all old refusals (by reading). *Two at once:* C2; two files for one cluster ID: `authority-register` takes one, and `authority-install` only that one.
- **A promise or a reservation meanwhile, and a kill:** the author's tests have each step, and I read them only. The reservation is read
  before each step, so one that comes within the last step does not stop `SERVING`. The gate does, at its next look.
- **etcd away in the middle of the formation, twice:** nobody serves meanwhile, no try is spent, and the three form (tested).
- **Unchanged for others:** without `all_origin_takeover` the ordered port is still required, and the return of C (9d5) still refuses a mesh. Its
  check against etcd has the same conditions, with words. Three things are new for an ordered daemon without the key: `authority-install` asks
  etcd, the builder wants the formation directory, and a promise is looked at once more around the commit (by reading).
- **The logs of the asks:** both kinds are of version 1.1, 1.0 is still read, and a log takes no reservation before the find.

### What ran, what did not

My tests, plain and with `-race`, on a loaded machine; `go vet` for Linux and FreeBSD; the linter. Not run: the author's tests,
whole packages, FreeBSD, three hosts, an older build over a log of version 1.1, a restore by `etcdctl` (I only read that the copy is one of the data
directory), etcd of several members of which one is of the old cluster. Not judged: T7, T8a and T10, which came in with the same merge.

### Cures of C1 to C6 (author, 2026-12-30)

- **C1**, `7bb218c0a`: the builder compares the key and format 2 carries it; a `warning` if all three are without; `NO_ETCD_GATE` says that no start helps. `TestReviewR3AClusterThatNoTakeoverTakesIsNotFormed`, `TestTakeoverFirstSaysWhatNoGateCosts`, `TestReviewP10AnIdentityCarriesTheSetting`.
- **C2**, `7bb218c0a`: the ID is in format 2 and compared, on one host too; a formation that ended or formed is refused. `TestReviewR3TwoFormationsGetNoFile`, `TestReviewR3AFormationThatEndedGetsNoFile`.
- **C3**, `7bb218c0a`: `mayBeReserved` needs a find. `TestReviewR3AnAttemptThatOnlyBeganIsNotCalledReserved`.
- **C4**, `c3e5923b4`: an open gate refuses before each of the two looks. `TestReviewR3AcceptAtAnOpenGateDoesNotLook`, `TestReviewR3AcceptAtAnOpenGateSkipsNoRecord`, `TestReviewR3AcceptBehindAnOpening`; `TestReviewR3AcceptInAnyOrder` gives the command at an open gate too.
- **C5**, `c3e5923b4`: `WAITING(other-look)`, one node after the other. `TestANodeThatLooksForSomebodyElse`.
- **C6**, `c3e5923b4`: a sentence in part 08. Text only.

An independent look at these six found them cured: [REVIEW-ad5-t10.md, The cures](REVIEW-ad5-t10.md#the-cures) (K1 to K5; K5 is about C1).
