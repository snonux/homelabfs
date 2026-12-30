# Independent review: T12, first part, `I1` to `I4` (task ad5)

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
