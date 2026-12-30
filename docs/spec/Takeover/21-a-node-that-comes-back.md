# Ownership, fencing and takeover, part 21: a node that comes back

Task `ad5`, T14 and T15 ([the cold start](#the-cold-start)), 2026-12-30, behind [the successor of part 19](19-the-successor.md). A
daemon does it only with the [keys of a whole takeover](19-the-successor.md#the-keys-of-a-whole-takeover). *Decided under the owner's delegation; the owner may override.*

## The return

`FollowSuccessor`. The node of the lost A starts again with its disk. It is in the set of the successor and has no role there. It keeps copies again, so the volume has three once more.

- **What it needs:** etcd, which names the successor, and that file beside its authority file. A person copies it from B or C; the choice at the start wants exactly the hash that etcd names. With it comes [the base](#the-base), without which it keeps copies too but cannot take part in a takeover. *Open:* it asks B or C itself.
- **What a person does:** start the guest again, with [a grant of the broker](11-broker-process.md) and a new guest file. Give `takeover-base` at B or C and copy the two files that it prints beside the authority file of A. Take away the admin socket that a power cut left in its control directory (`existing admin socket path preserved`), and the option `--ordered-formation-dir` of its first start. Start A's daemon. The base may come later than the authority: the daemon takes it as soon as it lies there. Both have to be private files (mode 0600) of the daemon's user.
- **At the start** the daemon asks etcd only if a stored successor lies beside its authority file; so a volume without a takeover starts as before. If etcd does not answer or names what is not here, nothing is installed, and the daemon tries again.
- **It writes a join record** under the successor before it installs it, as at any install, so the next takeover can stop this launch.
- **To start it again** later, start its guest again too, through the broker. Each launch under the successor has a join record, and the next takeover has to know that it stopped. One that ran in the guest where A is now cannot be stopped: the command is then refused by `CANNOT_FENCE` before any node stops. A stop of that guest by the broker is the way out, also with B lost. Of a guest that was started again the look of the command does not know how it ended, so it refuses too (`no-recorded-stop`), until the operator says with `takeover-start --stops-recorded` that the broker has the record. `C3` then asks the broker, and only its word counts. A person writes an approval for that question too, which names the earlier launch and stops nothing (`stop` is false in `takeover.controller.approval`). If it has none, the attempt waits there with the volume closed. *Instead of:* a question to the broker before `D2`, whose files somebody would have to carry for each look.
- **While something holds it,** such as the promise to an attempt that is over, it is about the successor all the same: the next attempt can be commanded there and reads its disk.
- **It keeps the activation** as B and C do (`KeepActivation`), before the install.
- **No false loss.** Its last checkpoint, of the old authority, covers copies that no receiver opens any more. They are no loss, and that checkpoint counts for no later report.
- **It keeps copies and nothing else.** A client there gets `UNSUPPORTED` (`ErrKeepsCopies`), and B refuses a request of it. *Why:* its disk may have frames that no survey saw. They have no effect, as nobody was told of them (`S4`). They stay where they are, and nothing here reads them.
- **B and C take each new launch of it, one at a time,** but never one that a takeover stopped (`Endpoint.AnyLaunch`). Once a later authority names it as sequencer or partner, they hold it to that launch again (`NamesLaunch`). The same goes for a B or C that was started again in the middle of a takeover: the authority names its new launch, so the other one drops the launch that it had a session with before. Elsewhere a node expects the first launch that it saw, because an origin may hold a grant. This one never gets one.
- **B and C cannot come back so:** the authority names their launches (`ErrSuccessorLaunch`). For the volume that is the next takeover: B is lost, C leads, and the node that came back is its partner.

**Shown by** `TestProofAComesBack`: A comes back twice, C writes meanwhile, and A has the frames of both. `TestNobodyWhoIsGivenUpAsks`, `TestAnyLaunch`.

## The base

The first slot of a successor follows the last one of the authority before. So the next takeover needs that view, and a report has the journals of one epoch only.

- **B and C have it in memory** since `V1`, as long as they run, and as a file beside the authority, synced before they install it (`saveBase`). A node that cannot write it does not serve, and `V1` waits; nothing looks for that room before `I4` (*open*). A base of an earlier successor stays and is never read again. *Why:* no journal of the new epoch says what it began with, so with both nodes down it would be gone. Whoever was started again is no part of the pair for another reason (its launch).
- **The node that came back gets it as a file,** `<authority file>.base-<hash of the successor>`: copied from B or C (`takeover-base` writes it there again and names it). It has the files, the ledger, the last slot, each earlier answer and the name of the history before. Both write the same bytes. *Instead of:* the journals of the epoch before, from which it would have to make the view. Its own ones can have frames that the survey of the first takeover did not know, and it was at no survey.
- **It is held against itself and then against the other node.** The reader makes the digest of the view again and compares it with the one in the file. A base of another history has another digest behind `L1` than that of the other node, and the grants of the epoch name the files (`BaselineHash`). The answers alone are guarded only by the sum of the file.
- **From there all is as in the first takeover:** the survey, the choice, the manifest and the activation. The kept activation has the whole lineage, and the controller compares what etcd has of it, the nearest one.
- **Its launches from before the successor need no fence:** they had no right under this authority, and what they had before ended with the authority before. **Those behind it do,** though they had no right either: their frames (`OriginOpen`, `NormalFrontier`) are in its journal, so the report names each launch with a join record under this authority (`launchesOf`).
- **A limit:** a node that was away for two takeovers keeps no activation of the first, so it does not follow (`ErrOtherActivation`). With three nodes there is no second takeover without it.

**Shown by** `TestProofASecondTakeover`: A is lost and comes back, B is lost, C and A take over. A takes the clients, has each earlier file and knows each earlier answer, and then B comes back in its turn. `TestOneCommandRunsASecondTakeover`: the same by commands alone, `takeover-start` at A, up to `FINISHED`. `TestTheNodeThatCameBackStartsAgain`: A is started three times more, before the second takeover and in the middle of it. `TestTheBaseIsAPrivateFile`.

## Checkpoints behind a takeover

Without them the view of the sequencer keeps every claim, and after some thousand writes a client gets `NO_SPACE`. **Built** 2026-12-30.

- **The chain of a successor begins at its first slot** and names no checkpoint before ([rule](../Checkpoints.md) of `closure.firstSerial`: a new lineage restarts at serial 1). What the authority began with is in the baseline, as in the view: its files, and the ID of each earlier write.
- **The promise that the authority came of refuses nothing.** The producer refuses a volume with a promise, as a takeover may have closed the authority. It goes on if this node knows what the authority began with, the promise is about another authority, and the floor does not close this one. The manifest has no `Promise`: this one is no frame of any journal, and the authority names its attempt.
- **Nobody waits for the node that was given up.** A checkpoint wants a journal of each admitted node. That one may never come back. If it does, it writes no change, and its stream counts from then on.
- **A takeover reads each journal from its first frame** all the same, so checkpoints free the memory of the view, not the journals.
- *Open:* a node that published checkpoints as a sequencer, was lost, came back, and becomes the sequencer again two takeovers later: its producer refuses the old one in its archive (`errCheckpointLineage`). The volume then goes on until the view is full.

**Shown by** `TestProofCheckpointsBehindATakeover`: more writes than the view has room for, with A away, with A back, and behind a second takeover over those checkpoints. `TestAPromiseBeforeTheAuthorityRefusesNoCheckpoint`.

## The cold start

T15, 2026-12-30 (`takeover/cold.go`). All three nodes were down and start again. Every launch that the authority names is over, so nobody serves, and nobody ever will under it. `takeover-start --cold` at B's node or C's makes a successor for two of the present launches. It needs the same two keys. *Decided under the owner's delegation, the safest default each time; the owner may override.*

1. **The operator says that it is one.** The trigger is `COLD`, in both logs, etcd, each request and the manifest. *Why a flag:* a B that was restarted is what an operator may have caused by mistake, and from `D2` on the volume waits for records that only the operator knows to exist. Without it the command is refused as before (`OWN_LAUNCH_OVER`, `OTHER_LAUNCH_OVER`), and the refusal names it. If B's launch of the authority still runs, `--cold` is refused (`NOT_A_COLD_START`): that launch knows more than a disk.
2. **It covers B restarted beside a lost A, or an A that still runs,** too. A's guest is stopped by the broker as ever.
3. **The proof is a [recorded stop](../Fence-store.md#recorded-stop) for each earlier guest launch,** of all three nodes, or the broker's word that [the host started again since](04-rc14-rc15-rc04-accept-loss.md#the-host-boot-route-as-built), as after a power cut that nobody saw. A guest that was never fenced starts again without a grant. `C3` asks the broker for each, with one approval that names the run and stops nothing. The rule of `C3` stays: [the pair is never stopped](11-broker-process.md#c3-at-the-node), and a stop is ordered only for A's node, with an approval of its own. That happens if A's guest runs again: its new launch joined under the old authority.
4. **A missing record is a wait, not a refusal.** This node does not know what the broker has. So the attempt comes to `C3` and is `WAITING(close:<node>)` there. The volume is closed then, which it was before.
5. **A daemon that was restarted inside its living guest is refused** (`CANNOT_FENCE`): the old launch ran in the guest in which the pair lives. The operator has the broker stop that guest, starts it again under its grant, and gives the command again.
6. **The pair is B's node, then C's, in their present launches.** Never A's node, which is the former A of [RC16](03-fr3-promotion-and-admission.md#choosing-the-prospective-pair-a-b). *Instead of the longest verified copy:* `S2` brings each of the two all frames that the other has, so the choice would save copying and never a write. Either node may lead the attempt, as neither has anything in RAM.
7. **No acknowledged write is lost.** B or C tells its client only once the frame, the grant, the `COMMIT` and the result are synced in its own journal. Both disks have to report whole and without a mark, so each such write is in the survey, also if the last certificate was in RAM only. What B's RAM alone could know is the acceptance of a write of A's own clients. There are none: a sequencer serves no client (`Equivalents`, `TestNoSequencerServesAClient`). From the day that one does, this word is false and has to come from the authority. So A's disk is not needed.
8. **Nobody serves by itself.** After a start each node installs the old authority again and joins under it, but the authority does not name its launch: no write and no read is answered until `V1`. The join record is what later proves in which guest that launch ran.
9. **etcd** has to be there with the grant and the activation of the old authority. The gates change nothing here: no node has a right to withdraw.
10. **A cold start may follow a cold start** that did not finish (`--supersede`). The guests that went down meanwhile need their proofs too.

**Not covered:**

- **A cold start of a successor.** B and C keep [the base](#the-base) on their disks since `V1`, but `FollowSuccessor` refuses a launch that the successor does not name (`ErrSuccessorLaunch`). So all nodes down *behind* a takeover leaves the volume closed. It needs that install without a right. If A never came back, it also needs the former sequencer as B', which the rules exclude today.

**Shown by** `TestOneCommandRunsAColdStart`, `TestAColdStartInEveryOrder` (six orders, A among them), `TestAColdStartBehindAColdStart`: three real daemons and a real etcd, writes of B and C, all stopped, one command, `FINISHED`, every acknowledged write and new ones. `TestAColdStartBehindAPowerCutOfTheHost`, `TestAPowerCutWithAnOlderGuardWaits`, `TestAColdStartWaitsForARecordedStop`, `TestNoColdStartInALivingGuest`, `TestNoColdStartBesideALivingB`. **Not shown:** a real broker process, host or guest, and a disk that lost its last writes with the power.
