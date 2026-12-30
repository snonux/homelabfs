# Independent review: T12, first part, `I1` to `I4` (task ad5)

> **What:** the independent reviews of T12, each with its findings, their cures and its verdict.
> **When:** before curing a finding, or before the [keys of a whole takeover](../spec/Takeover/19-the-successor.md#the-keys-of-a-whole-takeover) are used.
> **Sections:** the first part, `I1` to `I4` (F1 to F6); The second part, `I5`, `V1` and the broker's files (G1 to G5); The third part, the join records, the floors and the daemon (H1 to H4). This summary is not normative; the text below decides.

2026-12-30, of `980f514f5` to `6631c6545`, against [part 19](../spec/Takeover/19-the-successor.md#the-authority-its-manifest-and-the-activation), the rows `I1` to `I4` and the T18 rules of part 06, and [the design](../design/Takeover-in-the-daemon.md). My tests are `review_ad5_t12_test.go` in `internal/recovery/takeover` and `internal/normalnode`.

**Verdict: PASS with conditions.** With an etcd that keeps what it took, I found no way to two activations, to an activation without the manifest and the authority at both nodes, or to one behind a newer attempt. With an etcd from an old copy there is one: F1. No daemon can reach this code, so nothing is due before the merge.

| # | Finding | Severity | Due |
| --- | --- | --- | --- |
| F1 | An etcd set back to a copy from between `D2` and `I4` takes a second successor of one authority, also from the controller whose log has `I4` done | **high once `V1` serves** | before `V1`, and before any daemon sets `CloseConfig.Survey` |
| F2 | The list for the second part leaves out things that `I4` makes final | medium | before the second part begins |
| F3 | A first try that lands within the look of the second one ends the attempt as if another had won | low | with `V1` |
| F4 | An attempt that is ended while its transaction is open says nothing of it | low | before a daemon sets the option |
| F5 | `I4` does not look at the installed authority file | low | with the choice at a start |
| F6 | `authority-replace` and `authority-register` do not see a takeover everywhere | low | before the first is switched on; with T14 |

**Five tests are red:** one for each of F1, F3, F4, F5, and one for the first half of F6. They have to be green, or be turned round, when these are cured. *2026-12-30: all five are green, unchanged but for `TestReviewT12ADeadLaunchInTheActivation` and `…TheNextAttemptAtEachCall`, which now expect the names of `I5`. [F1](../spec/Takeover/19-the-successor.md#the-kept-activation), F3, F4 and F5 are cured, F6 for `authority-replace`; `authority-register` is due with T14.*

## F1: two successors of one authority

`TestReviewT12AnOldCopyOfEtcdBehindADoneTakeover`, **red**. An attempt comes to `I4`, and its log has the COMPLETE. etcd is set back to a copy from right before the transaction. Then `takeover-start` against the old authority, naming that attempt, is **accepted**. It comes to `I4` with another authority. So it is in the same launch, and in a new launch of C over the same disk.

Nothing objects, because everything that `restored` compares is older than the copy: the reservation is there with its revision, and the next epoch is above both promises. That etcd lost the activation is known only by the log of the controller, and nobody asks it (`Reached` is asked for the status alone). At B nobody knows it at all: it has a manifest and a stored authority, as after an attempt that died before `I4`.

Today nobody serves the first successor, so no write is lost. Once `V1` serves it, each write that it answered is in no survey of the old authority. This is the skipped authority of finding 1 of the [review of T18](REVIEW-ad5-t18.md), now reachable by an old copy.

The comment at `TestAnOldCopyOfEtcdBehindTheActivation` says that "a restored etcd never lets the next command begin". That test gives no next command. Part 19, *Exactly once*, says that at most one is ever made: true only while etcd forgets nothing.

**Cure, both halves:**
1. Now, and cheap: `restored` asks the attempt log for each attempt over the volume. `I4` done, and etcd has neither that activation nor one behind it: `ETCD_RESTORED`. `I4` begun and not done stays as it is: nobody knows.
2. With `V1`: B **and** C keep the activation, synced, before the first grant or read under the successor. Their facts name it, and the look refuses each authority but that one. The condition from T18 has only what "a start or `I5` saw"; it has to be both nodes, before anything is served, and the look has to read it. Then a command at B sees it too.

And the two texts.

## F2: what the list for the second part lacks

The list is: `I5`, `V1`, roles from the view, which authority a start takes, the conditions from T18, duty 7. I miss:

1. **The registry revision, before `I4` and not behind it.** `resolved.Successor` takes the revision of the promise, which is that of the old authority. `origintxn.succeeds` wants a higher one, so recovery with that chain (`RecoverTransactions`) refuses this successor. The notes say "to settle before T11 and T12"; it is not settled. The authority is fixed at `M2` and final at `I4`: a successor that turns out to be unusable then closes the volume for good. By reading.
2. **A new start of B or C behind `I4`.** The authority names both launches. The last look cannot exclude it, as part 19 says, and it also holds for the whole time after `V1`. Neither a command against the old authority (`SUCCESSOR_ACTIVE`) nor one against the successor (`OTHER_AUTHORITY`) begins: `TestReviewT12ADeadLaunchInTheActivation`. Part 19 says "then `V1` has to find it", and `V1` can do nothing about it. The design says for B that it waits until T14; for C between `I4` and `V1` nothing says it. So T14, or at least a takeover of a successor under which nothing was served, has to be there before a daemon sets the option, or the operator has to be told this before `takeover-start`.
3. **F1, second half,** at both nodes.
4. **H2 and H3 of the [review of T11](REVIEW-ad5-t11.md) are open,** and H3 grew: a node now has to know asks 10 and 11. A build with 1 to 9 at B is found out at `I2`, behind `C1`, as a node that does not answer, and B cannot get a new build without a new start. The facts should name the highest ask, and `D1` want 11. H1 holds for asks 10 and 11 too: `Courier.Install` makes a new `Look` for each try.
5. **A second takeover and A.** The activation has only the hashes right before it in its lineage. A node that was away for two takeovers gets `ErrNotSuccessor`, "a person", and not a wait, also when somebody brings the newest authority (`TestReviewT12AComesBackBehindTheActivation`). For T14.

## F3: the late first try

`TestReviewT12ALateFirstTryAtEachCallOfTheSecond`, **red** at two of its calls. The first transaction has no answer. The second try reads etcd: nothing. The first one lands between the read in `unchanged` and that in `look`, a few reads later. `Blocks` then has `SUCCESSOR_ACTIVE`, and `recheck` ends the attempt with it: "attempt X activated authority Y in place of this one", where X is this attempt. etcd is right and nothing is lost. But the log of the asks keeps an end, so after a restart `committed` is not asked, and the status does not say `I4`. At all other calls the attempt comes to `I4`.

**Cure:** in `recheck`, with an INTENT of `I4`, a `SUCCESSOR_ACTIVE` of the own attempt is a wait, as `unchanged` has it.

## F4: an end while the transaction is open

`TestReviewT12TheWordOfAnEndInTheOpenTransaction`, **red**. The transaction was made, its answer is lost, and a person gives `takeover-end`. The stand is `NEEDS_OPERATOR(ended-by-a-command)` without a step, and tells the person to name the attempt in a later command. The same crash without the end says `activation-unknown` and what to do. An emergency or `ETCD_DENIED` in this place is the same by reading. It is safe, as the next command reads etcd. **Cure:** ask `Reached` also for an attempt with an end, and add the sentence about `SUCCESSOR_ACTIVE`.

## F5: the installed file

`TestReviewT12TheLookOfI4SeesTheInstalledFile`, **red**. At `I4` a node reads the successor's file only (`Stored`). A start needs the installed one beside it. If that was removed or damaged since `I3`, `I4` goes on, and that node can never choose the successor. `I3` checks this, and part 19 calls the look before `I4` everything once more. **Cure:** `Stored` also loads the installed file and checks `descends`. It is one read, at the last moment at which an end does no harm.

## F6: the other commands

- **`authority-replace`** is switched off (`authorityReplaceOn`). It takes no notice of a stored successor: another authority of epoch 2 went into the place of the first one beside a stored successor of epoch 2, and no start can choose that one any more (`TestReviewT12ReplaceBesideAStoredSuccessor`, **red**). **Cure** before it is switched on: refuse with `HasSuccessorFiles`, and ask etcd.
- **`authority-register`** refuses at B and C by the promise and the stored file. On the disk of A there is neither, since `I3` does not go there. So with an etcd that was set up anew it would register the first authority again if it is given at A. No takeover follows from that, as the promises at B and C have the epoch already, and no node serves: B and C are closed, and a new launch of A does not form. By reading. The text of the command should say: never at the node that was lost.
- **`authority-first`** makes a new file for new launches; it needs what `authority-register` needs. **`repair-journal`** shows kind 18 by its name. **Older builds:** the kind of the manifest is old, and every reader takes it by `RecoveryKind`. An older controller finds the grant and the activation of another authority and refuses.

## What I attacked and what held

- **What the transaction compares:** the revisions of the policy (with it mode and registry), of the reservation, of the grant of `D1` and of the activation of `D1`. Attempt, reservation and grant history are of one record that no code writes twice, so epoch and term need no compare of their own. The store's own ID is not in it: F1 is the case for that, and an ID would not help there, as `D1` of the new attempt sees the new store.
- **The next attempt at every point:** C is started again and its next attempt runs to its end at each call of the first controller to etcd behind `M4`, while the first process lives on. Each time exactly one transaction was made, etcd had that one, and only its attempt said `I4` (`TestReviewT12TheNextAttemptAtEachCall`).
- **What can change between the last look and the commit:** an emergency that etcd does not know, a dead B or C, a lost disk. No two owners follow from any; the volume can stay closed (F2, 2).
- **The next attempt before `I4`:** if C is started again, it goes on. If B is, no attempt can, as before.
- **B and C behind `I3` and `I4`:** a node there runs under the old authority and is closed by its promise, before and behind a new start. It has the stored file and nobody looks at it. An attempt can talk to it; after `I4` the look refuses first.
- **A comes back:** the choice of T18 gives nothing with etcd (`ErrSuccessorAbsent`) and without (`ErrActivationUnread`). The start of today under the old authority is refused by the grant and the activation of `I4`, by the grant alone, and without an answer (`TestReviewT12NoStartUnderTheOldAuthority`). If its old process lives, which `C3` excludes, the etcd gate closes at the first look, by the reservation and then by the epoch of the grant. By reading.
- **Another closure, a second volume:** `D1` takes an authority of one volume only, and the reservation has the same members. `Activate` wants a revision for each. By reading.
- **What a node takes in asks 10 and 11:** the authority comes from its own recovery, which is bound to the digest of both. The manifest is held against promise, reports, recovery, roles and fences.
- **No way to the option:** no code but tests makes a `CloseConfig` or a `SurveyConfig` or sets the field (`TestReviewT12NoProductCodeSetsTheOption`, which reads every Go file of the repository; keep it until the option is allowed). The seams of the daemon reach the disk and the asks alone.

## Not checked

The author's tests and the proof over three daemons, which I did not repeat; a real etcd restored from a snapshot (F1 is over the one in memory, which keeps revisions as a real copy does); real daemons for F2, 2; FreeBSD but for `go vet`; the size of a report at its limit with one more recovery and manifest; the time of the looks before `I4` on a large volume.

# The second part: `I5`, `V1`, the kept activation, what serves, and the broker's files

2026-12-30, of `889b764a5` to `17eef1ada`, against [part 19](../spec/Takeover/19-the-successor.md#i5-and-v1) from "`I5` and `V1`" to "What serves behind the activation". My tests are `review_ad5_t12b*_test.go` in `internal/daemoncli`, `internal/recovery/takeover` and `internal/recovery/exclusion/brokerfiles`.

**Verdict: PASS with conditions.** I found no way to lose an answered write or to do one twice, to two authorities that act, or to a view other than the agreed one. F1, F3, F4, F5 and the first half of F6 are cured. Nothing is due before the merge, as no daemon can reach this code. G1 and G2 are due before a daemon sets `CloseConfig.Survey`, G3 and G4 before one uses `brokerfiles`.

| # | Finding | Severity | Due |
| --- | --- | --- | --- |
| G1 | A node that can never serve a successor is found out at `V1`, behind the commit point | **high once a daemon sets the option** | before that |
| G2 | The attempt ends `FINISHED`, "B and C serve", although C is over | medium | before that |
| G3 | The files give a carrier one minute for a question, and three for a stop with two round trips | medium | before a daemon uses `brokerfiles` |
| G4 | "The guard still stands" from an earlier ask counts for a later one | low | the same |
| G5 | Three small ones | low | with the above |

**All five are cured,** each at its own place below. **Two tests were red:** one for G2 and one for G4.

## G1: nobody asks whether a node can serve

`Node.SuccessorServer` refuses a node with transactions, with a lab mount, without shared journals, or without a client for etcd. Its answer comes at the start of the daemon. The facts do not have it: `ownFacts` always says `Asks: record.ReportLast` (`takeover_facts.go`), and neither `D1` nor the look before `I4` asks for more. So such a node goes through `C1` and `I4`, and says `serve-not-built` at `V1`. `goesOn` refuses to go on after that, and another build or setting needs a new start, whose launch is not in the activation. The volume is closed for good, until T14. `TestNothingServesHere` of the author shows the way. By reading for a real daemon.

**Cured** 2026-12-30: `CANNOT_SERVE` in the facts, asked at `D1`, `D5` and before `I4` (`TestWhoCannotServeIsRefusedBeforeTheCommit`).

**Cure:** the facts say whether this launch has a server. `D1` refuses by a name of its own, and the look before `I4` asks once more, where an end does no harm yet.

## G2: `FINISHED` without C

`TestReviewT12bFinishedWithoutC`, **red**. The controller is at B. C answers ask 13 and is started again. B serves, and the attempt ends `FINISHED`: "nothing: B and C serve the successor authority", nobody has to look. In truth nobody can write, for good until T14, as C's new launch is not in the authority. B can take long at `V1`, so this is more than the moment that no check can close. No write is lost.

**Cured** 2026-12-30: `partnerServesStill` makes ask 13 at C again; the test is green.

**Cure:** at `V1` of B, behind its answer, ask C once more (its facts, as `pairOver` does, or ask 13). Another launch is `successor-launch-over`, no answer is a wait.

## G3: the time for a carrier

The package says that "a person or a script" brings each file. `exclusion.question` gives its call one minute (`shortTime`), and `submit` gives three to `Submit` **and** `Current` together. `Client.call` removes the ask when that time is over, and each try has a new name; a question has a new nonce too. So an answer that comes later is thrown away. A carrier that needs more than a minute never brings a recorded stop. One that needs more than 90 s for each way never gets an attestation taken, although the guest of A is stopped, since the attestation is stored only behind `Current`. The pauses between questions grow to one hour, so after a day without a carrier an ask is there for one minute of each hour. At `I5` the volume is closed meanwhile. By reading. It fails closed.

**Cured** 2026-12-30: [the calls as files](../spec/Takeover/11-broker-process.md#the-calls-as-files), `TestC3OverASlowCarrier`. The names stay random: behind an answer *the host could not* the same bytes need another one.

**Cure:** let the ask lie as long as its question or request is open, under a name that is made of its bytes, and take the answer at a later call. Both are signed, and a question has its nonce. Only `Current` needs a fresh ask each time. Or say in the text that only a script with a round trip of some seconds works.

## G4: an old word about the guard

`TestReviewT12bAnOldWordAboutTheGuard`, **red**. Two asks of the kind `current` about one guard have the same bytes, so also the same digest. Only the file name tells them apart, and it is not in the answer. An answer to the first, under the name of the second, is taken, though the guard went on since. It is the one word without a signature that lets a proof in. It takes a carrier that mixes up names; the comment of the package says that this cannot matter. For the other kinds it does not: a question has a nonce, and a request is one operation.

**Cured** 2026-12-30 as proposed; the test is green.

**Cure:** put the name of the file into the ask. Then the digest binds it.

## G5: small ones

- Behind `I4` the attempt has 1024 questions (`maxQuestions`), and then asks for "a new command". A new command goes on with the same attempt, so it can never ask again. That takes more than a month. **Cured:** `I5` has no last question.
- If a try of `enters` left its mark at the door and the next one ends with another error, nobody takes the mark back (`GiveUp`). Every ask is `BUSY` until the mark is too old, two pauses of the node. A wait, no more. **Cured:** a try that ends takes it back.
- `serves` in the spec is shown by a proof that asks the server itself. The way through the door was not run anywhere; my test does it now.

## What I attacked and what held

- **`V1` through the real door:** three daemons, a real etcd, asks 12 and 13 from C's controller. Meanwhile C's server was asked by three others, and both asks were repeated without a pause while clients wrote. Each node served once, behind two waits (`ErrServeWaits`), without a deadlock. All 20 writes were there and each earlier ID had its answer. Behind it, another view is `activation-other`, and asks 10 and 11 are refused (`TestReviewT12bServeThroughTheDoor`, also with `-race`).
- **B first, without C:** B installs and grants nothing, C takes no call. Once C has it, all goes on (`TestReviewT12bTheSequencerFirst`, also with `-race`).
- **etcd from a copy before `I4`,** at each call behind it, and the controller started again at once: no command at C makes a second successor, and none at B from the first receipt on (`TestReviewT12bSetBackAndStartedAgain`). Before the first receipt the gap of the spec holds: nobody serves.
- **A delayed ask 12 or 13:** it names attempt, promise and launch. A later promise or a new launch refuses it, and the server reads etcd twice, the second time right before the install.
- **A comes back:** B and C take nothing of the old epoch. With an etcd that was set back, the old authority still names a launch of A that is over.
- **The exception to the check of the disk:** it holds for the hash in `inherited` alone. That is set under `installMu` behind the second read of etcd, and taken away if the install fails. A server that served once never makes the view again: it says `ErrNotReady`, so no write behind `V1` can be hidden by the older view. By reading.
- **An install that fails half-way:** the node has no authority then. The floor keeps the old one out, its rights stay stopped, as they are kept by the hash, and the next try begins anew. By reading.
- **A new launch of B or C** serves nothing: the author's proof covers it, and the ask names the launch.
- **The kept activation:** each way through `KeepActivation` syncs or refuses, a damaged file is never "none", and `Lost` takes only the same or one behind it. By reading, beside the author's power cuts.
- **What a client sees:** a call that was open ends `EIO` and is never sent again, `mutateNames` too. A success that waited at the gate is in the view, as the report comes behind the drain. A read that waited there began before any new write. Numbered requests of the old install are `Stale`.
- **`ErrNotSuccessor`, `ErrNotActivated`, `ErrSuccessorLaunch` as ends:** none of them passes by itself. All others are waits.
- **The files:** an answer that was cut at any place, or is of another kind or ask, is an error and never "not stopped" (`TestReviewT12bAPartOfAnAnswer`). `ErrNotSent` is said only while the ask has no name that a carrier would take (`TestReviewT12bNotSent`); a failed rename or sync counts as sent.
- **The question of `I5`** orders nothing, and `C4` holds with both proofs in the log.

## Not checked in the second part

A real etcd restored from a snapshot; the failed install and the emergency in the middle of `enters` in a running node; a power cut of a real disk; a real broker behind the files; how long `V1` takes over a large volume, and its memory; FreeBSD but for `go vet`. I did not repeat the author's tests, but ran the five red ones of the first part: green.

# The third part: join records, floors, and the keys of the daemon

2026-12-30, of `17eef1ada` to `a71db8702`, against [the join record](../spec/Takeover/11-broker-process.md#the-join-record-at-the-nodes), [its rule](../spec/Takeover/08-rc01-close-and-notes.md#t2-launch-join) and [the keys](../spec/Takeover/19-the-successor.md#the-keys-of-a-whole-takeover). My tests are `review_ad5_t12c*_test.go` in `internal/recovery/takeover` and `internal/daemoncli`.

**Verdict: PASS with conditions.** I found no launch that gets a right before its record is synced where a controller reads it, no record that is read as none, and no stop or proof for another launch, guest or attempt. Without the keys nothing starts anew. But one write that a client was told of can be lost (H2), and a takeover that the records already show to be hopeless still closes the volume (H1). Nothing is due before the merge, as both need the keys. **H1 and H2 are due before anybody sets the keys on a volume that is needed.**

| # | Finding | Severity | Due |
| --- | --- | --- | --- |
| H1 | The dry look says yes where `C3` or `C4` then waits for good: a guest that was started again, and a known launch without a record | **high** | before the keys are used |
| H2 | The first write of the successor can undo a write of a client that was told OK | **medium**: an answered write is lost, but only the access time of the root | the same |
| H3 | The dry look has no time limit | low | with H1 |
| H4 | Below the write floor nobody can read behind a takeover | low | text now, cure before a real use |

**Four tests were red:** two for H1, one each for H2 and H3. *2026-12-30: all four are green, unchanged. H1, H2 and H3 are cured, each at its own place below; H4 is said in part 19.*

## H1: yes, and then closed for good

Part 19 says: "What cannot be fenced is refused before a node is stopped." `Excluder.Look` goes "up to the first question", and these three pass it. `takeover-start` is taken, `D2` and `D3` stop B and C, and nothing brings the volume back.

1. **A was started again in a new launch of its guest,** as after a power cut. Its daemon cannot serve under the old authority, but it writes its join record, as `installOrHold` joins also while something else holds the node. Then there are two launches of one guest and no recorded stop: `C3` orders no stop (`alone`). This is the usual way to lose A, and a person whose A came back and does not serve gives this very command.
2. **C was started again in a new launch of its guest,** as for an update of its system, at any time before. The old launch can only be closed by a recorded stop, and nobody recorded one (`spare`).
3. **B or C knows a later launch of A by a session, and it has no record:** A went down again before it joined, or ran without the keys. `C4` waits with `discovery` for good. `D1` has that launch in its facts and does not hold it against the records.

`TestReviewT12cAGuestThatWasStartedAgain` (1 and 2) and `TestReviewT12cAKnownLaunchWithoutARecord` (3), **red**. That such a launch cannot be proven is known (finding 3 of the [review of T10](REVIEW-ad5-t10.md)). New is that the command does not say so, although all of it is in what `D1` reads.

**Cured** 2026-12-30, without the plan, which still says nothing of it: 1 and 2 are `CANNOT_FENCE`, 3 is `WAITING(discovery)`, and both refuse the command. They count until `D2` and not until `C2`: the reservation ends the etcd gate of every node, so nothing is lost behind it, and the next attempt may go on. A recorded stop in the log of an attempt came behind `D2` as well, so it needs no exception of its own (`TestALookBeforeAnybodyIsStopped`, `TestALaunchThatWasToldBeforeTheCommand`, `TestALaunchWithoutARecordBehindTheReservation`).

**Cure:** in the look, a guest with more than one open launch, or an old launch of B or C in an earlier launch of its guest, is `CANNOT_FENCE`, unless the log of the asks has a recorded stop of it. Each launch of `Facts.Launches` and of `begun` has to be in the records, else `discovery`, which at `D1` refuses. An attempt that takes the place of one that has already closed B and C may go on, since nothing is lost by that (`TestC3AfterAPowerCut` needs it). `TestC3CoversALaunchThatWasTold` begins with case 3, so it has to be told of the launch behind `D1`. The same lines belong into the plan. Until then part 19 has to say what the look does not see.

A related gap stays by design: a broker that is away, or whose key is not that of the allowlist, shows only at `C3`.

## H2: a write that is undone

`TestReviewT12cTheFirstWriteHidesNoWriteOfAClient`, **red in two of five runs**. A client of C sets the access time of the root while `V1` ends, and is told OK. `writesFirst` looked for a slot before that and found none, and its own call is in the queue behind the client's. It sets the time from before the takeover. The answered write is gone, at both nodes.

The comment names this danger for the mode and takes the access time instead, but it is the same for that. `touch` and `utimensat` on the root of a mount are ordinary calls, and clients that waited out the takeover all come at this moment.

**Cured** 2026-12-30 as proposed: `Client.executeJob` asks `lacksFirst` when the turn of the first write comes, and drops it without sending (`TestTheFirstWriteLooksAgainAtItsTurn`).

**Cure:** look for the slot again where the mutations run one by one, in the worker of C's client (`Client.run`), right before the call is sent. Only C takes calls and the lab mount is excluded, so nothing that was answered can come between.

## H3: a look without a time

`TestReviewT12cTheLookOfC3HasTheTimeOfALook`, **red**. `Facts`, `Emergency` and `Selected` have one minute each (`one_look.go`), as a disk that hangs does not hear the end of a context. `Exclusion.Look` has none. It reads the join records and the floors of this node under the locks of their stores, which a write to a disk that hangs keeps. Then `takeover-start` does not come back, and `takeover-end` gets no turn.

**Cured** 2026-12-30: `CloseConfig.bounded` has `Look` and `Domains`, which reads the same records at `C4`. A look that is not finished is `WAITING(discovery)`, never `CANNOT_FENCE`; behind `D3` it ends no attempt (`TestADiskThatHangsInTheLookOfC3IsAWait`).

**Cure:** put it into `CloseConfig.bounded`, like `Selected`.

## H4: reads need room for a write

Below the write floor each new write is refused before it gets a slot (`diskRoom.begin`). So `writesFirst` tries again every 200 ms and never gets its certificate, and all reads stay `UNAVAILABLE`, though a full volume could be read before the takeover. No write is lost, and it passes once there is room. By reading.

**Not cured,** 2026-12-30: part 19 says it, the plan does not. To let this one write below the floor is no small change: C refuses it before it sends (`fencedSource.ExpectGrants`) and B before the grant (`clientWrites.PlanExact`), and B cannot tell it from a client's.

**Now:** say it in part 19 and in the plan. **Before a real use:** a reply that needs no slot, or room that is kept for this one.

## The tests whose expectations changed

None was weakened.

- `TestReviewCuresC4Keeps…` and `TestReviewAStaleJoinRecordIsNotBelieved` were tests that *show* a finding; they now want its cure, `TestReviewCuresC4Keeps…` for the next attempt too.
- `TestReviewAd5T19ALaterLaunchOfA` wants a wait where it wanted `C4`, and has the old way as a case of its own.
- `TestTheNextAttemptAsksForTheRecordedStop` has a wait more, and `TestTheGuardWentOn` gives the later launch the record that a real one has.
- `TestTheBrokerDoesNotConfirm` lost the case of a launch that is named and then not named any more. `TestALaunchThatIsNamedBehindTheCommit` has it, and wants more: nobody serves.
- The two list tests let one file through, and hold it to exactly the uses that it has.

## What I attacked in the third part and what held

By reading, against the author's tests, which I read and did not repeat.

- **A right before the record:** `mayHaveRights` stands in `beforeInstall`, which every install passes, also that of the successor, whose hash is another one and needs a record of its own. The memory of a confirmed record is of one launch and one authority. A peer that is older, has no keys, another allowlist or a disk that hangs confirms nothing.
- **Where it is read:** a record of A is at B or C, one of B or C at its own node, and a controller reads both. If only one node has the keys, the other one of the pair refuses to say its records, or A has none: `discovery` at `D1`, and nobody is stopped.
- **After a crash or a failed write:** each load syncs the directory and every file before it is believed, so "the same record again" is never one that is only in the cache. A temporary file is ignored, and nobody was told of it.
- **Damaged, doubled, stale:** an error for the authority; two that differ are a conflict, also across the two nodes; a recorded stop that names a launch of the guest without a record is no proof. What is *missing* is seen by the frames and by what was named once. A control root of B or C that is lost can hide an old launch that only it had, as part 11 says.
- **Another launch, guest or attempt:** the request is made of the guest in the record and of the attempt, and the approval is compared with both, and with the run. Its digest is that of the bytes that were read, so a file that changes behind that changes nothing. A copy, a link, a file under another number, a second use, and a used number that was written anew all approve nothing. The used numbers come from the log, not from the files.
- **`takeover-floors`:** a floor that any node can show refuses the word "new", or is taken. The word passes for a guest that was stopped only if the control roots of both nodes that had the floor are lost at once **and** the person is wrong. A damaged one is never replaced.
- **`Selected`:** from the end of each copy to the first certificate, the highest slot over all journals of A. In a round only the prefix that is durable is visible; unopened, the files are synced first. Too low is harmless, as the survey takes what both disks have. Too high cannot be, as it is on the disk of the controller, and `S2` brings it to the other node. A round that changes meanwhile is an error, not an old answer.
- **The first write otherwise:** it begins once behind a finished install, ends with the node or with another authority, and a repeat of `V1` starts no second one. A crash of C ends the launch, and with it all of this.
- **Without the keys:** no store, no limit on the memory, no server, no writer; `takeover-start` is `TAKEOVER_NOT_BUILT`, now with another text. Two things differ at a node with `all_origin_takeover` alone: it says 14 asks, so an older partner is `OLDER_BUILD`, and `takeover-floors` is known there and refused with a line in the audit.

## Not checked in the third part

A real host, guest or broker; a real power cut; FreeBSD but for `go vet`, and there not the size of the memory; the soft limit under a report of full size; a second takeover. I did not repeat the author's tests or the three-daemon proofs. My test for H2 did not run with `-race`; the other three are red with it too. G1 to G5 and the daemon of A behind `I4` are cured elsewhere and were not looked at.

# The cures of the second and third part

2026-12-30, of `a18fc000b` to `bb36cdef0`: G1 to G5, `JOINS_CLOSED`, H1 to H4. My tests are `review_ad5_t12d*_test.go` in `internal/normalnode` and `internal/daemoncli`.

**Verdict: PASS with conditions.** G1, G2, G4, G5, H1, H2 and H3 are cured. G3 is cured but for one way (J1). H4 is only text, as it says. No cure opened a way to lose an answered write, to two authorities, or to a right that `C3` does not see. A daemon without the keys does nothing else than before.

| # | Finding | Severity | Due |
| --- | --- | --- | --- |
| J1 | A stop that was asked for by an attempt that was replaced still lies there, and who carries it stops the guest of A | medium | before the merge, as its test is red; else before the keys are used |
| J2 | The look of H1 refuses for good a takeover that `C3` could finish, if only the broker knows of the stop | low now, **high** with a command that stops and records a guest | text now, cure before that command |

**After the look:** J1 is cured as proposed (a start that gives another attempt, and the end of the daemon, clear the directory; its test is green). The sentence for J2 is in part 19.

## J1: the stop of the attempt before

`TestReviewT12dAStopOfAnAttemptThatWasReplaced`, **red**: the guest of A was stopped once, for an attempt that was over, while the next one waited for an approval of its own. Part 11 says that the end of an attempt removes all that lies there. `tell` and `takeover-end` do that. But `takeover-start --supersede` in the same daemon ends the old attempt in `closeOld`, which tells nobody. The next attempt clears the directory only with its first question, and that waits for a person first. So the request can lie for hours.

It needs the command to come between two tries: a call that is cut off takes its ask away. That is up to 30 s of each 3.5 minutes. The same holds for an orderly end of the daemon, until it starts again. A stop needs an approval, and the volume is closed by then, so no data is in danger. But a person approved it for something else, and to give a new command is what the texts advise when a stop does not come through.

**Cure:** behind a `turn.Start` that gives another attempt than the one before, call `asksNoMore` as `takeover-end` does; and once more in `takeoverControl.stop`, behind the end of the runner. An attempt that goes on at `I5` keeps its question.

## J2: what only the broker knows

`closable` counts each launch before the one that a guest is in as open, and asks no broker. If the broker did record that stop, `C3` gets it by its first question and comes to its end: I ran both on one bench, the look said `no-recorded-stop`, and `C3` finished. Before the cure of H1 such a takeover went through.

Today only an attempt can order a stop, that is behind `D2`, and there the refusal does not count. So nobody meets it now. But part 11 tells a person to have an old B or C stopped by the broker **before** its guest starts again, "else each takeover waits for it". Whoever does so, once there is a command for it (finding 3 of T10), is refused by `CANNOT_FENCE` for good.

**Now:** say that in part 19, beside `no-recorded-stop`. **With that command:** the look takes a recorded stop that a person hands in, or the command asks the broker's question before `D2`; it stops nothing.

For the same day: with two open launches of one guest `prove` asks about the first one anew before `alone` gets its answer about the second one, and each question removes the other. A carrier that needs longer than the pause between two questions never brings the second answer. By reading. The proof of either has to be asked for until it is there.

## What I attacked in the cures and what held

- **An ask that lies for hours:** its answer counts by the digest of the very file, for the same bytes only. Another attempt, promise, floor or launch makes other bytes. An old "not stopped" can only lead to a stop that a person approved. Whether the guard stands is never taken from an old answer.
- **A restart** clears the directory before anything is asked, and no question of before is asked again, as what is open is in memory alone. An answer to an ask that was removed is read by nobody.
- **The nonce behind `ErrNotSent`:** only if no call of this launch ever gave these bytes a name. A failed rename or sync counts as sent, and a failed look for the old ask too.
- **`JOINS_CLOSED` at the moment of `C1`:** launches of A joined without a pause while C promised, and whoever read right behind the promise had every record that was ever kept (`TestReviewT12dJoinsAtTheMomentOfThePromise`, also with `-race`). The promise is looked at under the lock of the readers.
- **A promise that is only on the disk:** a C that was started again refuses A before it tried any install (`TestReviewT12dARestartedNodeKeepsJoinsClosed`). A second attempt names the same predecessor, so its promise closes the same authority. Behind a successor the kept activation does it.
- **A launch of A with a right that `C3` does not read:** none. A right needs a record at B or C, and both refuse from `C1` on. The one exception is a launch that a node told of before. A look can have told it to a command that was refused, so the attempt need not know it. It ran in a guest that `C3` stops, or its record is seen at the looks before `I4` and at `I5`. It is a wait, and no right counts there: both have promised, and the etcd gate is shut.
- **New launches of B and C behind `C3`:** they get a record, and no right: the own promise on the disk holds the node. The attempt ends by the other launch, and behind `I4` the activation names the launch before. Behind the kept activation they do not join any more either.
- **`CANNOT_FENCE` and `discovery` until `D2`:** a log that cannot be read counts as "not reserved", an etcd that does not answer is a block, so neither passes unseen. Behind `D2` a refusal never holds: the own reservation or that of the attempt before lifts it. What comes between the last look of `D1` and `D2` is not seen; no look can close that. A launch that was told once and died without a record is kept by this controller until its daemon ends. That was so before; now it is refused with the volume open. The controller of the other node can still go on, if it never heard of it.
- **The time of the look:** a look that still runs is an error of its own, never an older answer, so `C4` does not read what was true before `C1`.
- **The first write:** it is dropped only if a slot of the authority is known here, and that is just what reads need, or if the authority is over. A client whose write ended in doubt leaves no slot, and then it is made. So reads do not stay `UNAVAILABLE` by that. `Dispatch` and `DispatchNumbered` queue the same job as before.
- **`CANNOT_SERVE`** is in the facts of each launch and is left out by a controller that ends at `C4`. **`V1`** asks C again behind each answer of B. **The mark at the door** is taken back by its own hash only.

## Not checked in the cures

A disk that hangs under the broker's directory: `Clear` waits for it, and so does the end of an attempt. A real carrier, broker, host or guest; FreeBSD but for `go vet`. I ran my own tests, and the red ones of the parts before: all of those are green. I did not repeat the whole takeover of the author.
