# Ownership, fencing and takeover, part 21: a node that comes back

> **What:** what happens to a node, a guest or a daemon that starts again, before, in and behind a takeover. **When:** before you start
> one again, or change `FollowSuccessor`, `takeover/cold.go` or `ended.go`. **Sections:** The return; The base; What a takeover leaves behind; Checkpoints behind a takeover;
> The cold start (before the commit, the free space, of a successor); A daemon that was started again in its guest; A lost floor, and a new
> key of the broker. The text decides, not this block.

Task `ad5`, T14 and T15 ([the cold start](#the-cold-start), also [of a successor](#the-cold-start-of-a-successor)), 2026-12-30, behind [the successor of part 19](19-the-successor.md). A
daemon does it only with the [keys of a whole takeover](19-the-successor.md#the-keys-of-a-whole-takeover). *Decided under the owner's delegation; the owner may override.*

## The return

`FollowSuccessor`. The node of the lost A starts again with its disk. It is in the set of the successor and has no role there. It keeps copies again, so the volume has three once more.

- **What it needs:** etcd, which names the successor, and that file beside its authority file. A person copies it from B or C; the choice at the start wants exactly the hash that etcd names. With it comes [the base](#the-base), without which it keeps copies too but cannot take part in a takeover. *Open:* it asks B or C itself.
- **What a person does:** start the guest again, with [a grant of the broker](11-broker-process.md) and a new guest file. Give `takeover-base` at B or C and copy the two files that it prints beside the authority file of A. Take away the option `--ordered-formation-dir` of its first start. Start A's daemon. The base may come later than the authority: the daemon takes it as soon as it lies there. Both have to be private files (mode 0600) of the daemon's user.
- **At the start** the daemon asks etcd only if a stored successor lies beside its authority file; so a volume without a takeover starts as before. If etcd does not answer or names what is not here, nothing is installed, and the daemon tries again.
- **It writes a join record** under the successor before it installs it, as at any install, so the next takeover can stop this launch.
- **To start it again** later, start its guest through the broker, or the daemon alone. Each launch under the successor has a join record, and the next takeover has to know that it stopped. If only the daemon was started again and its guest runs on, [the new one closes the one before](#a-daemon-that-was-started-again-in-its-guest). Of a guest that was started again the look of the command does not know how it ended, so it refuses too (`no-recorded-stop`), until the operator says with `takeover-start --stops-recorded` that the broker has the record, or that the guest was started again through the launch guard, which [proves the end of the launch before](04-rc14-rc15-rc04-accept-loss.md#a-later-start-of-the-guest). `C3` then asks the broker, and only its word counts. A person writes an approval for that question too, which names the earlier launch and stops nothing (`stop` is false in `takeover.controller.approval`). If it has none, the attempt waits there with the volume closed. *Instead of:* a question to the broker before `D2`, whose files somebody would have to carry for each look.
- **While something holds it,** such as the promise to an attempt that is over, it is about the successor all the same: the next attempt can be commanded there and reads its disk.
- **It keeps the activation** as B and C do (`KeepActivation`), before the install.
- **No false loss.** Its last checkpoint, of the old authority, covers copies that no receiver opens any more. They are no loss, and that checkpoint counts for no later report.
- **It keeps copies and nothing else.** A client there gets `UNSUPPORTED` (`ErrKeepsCopies`), and B refuses a request of it. *Why:* its disk may have frames that no survey saw. They have no effect, as nobody was told of them (`S4`). They stay where they are, and nothing here reads them. *One exception:* a [fourth node](../../design/Fourth-node.md#slice-3c), which keeps no copy and is of no pair, serves in its first launch behind a takeover.
- **B and C take each new launch of it, one at a time,** but never one that a takeover stopped (`Endpoint.AnyLaunch`). Once a later authority names it as sequencer or partner, they hold it to that launch again (`NamesLaunch`). The same goes for a B or C that was started again in the middle of a takeover: the authority names its new launch, so the other one drops the launch that it had a session with before. Elsewhere a node expects the first launch that it saw, because an origin may hold a grant. This one never gets one.
- **B and C come back so too, and serve nobody:** the authority names their earlier launches, and only those have a right. The volume serves again behind the next takeover: B is lost, C's node and the one that came back are the pair ([the cold start of a successor](#the-cold-start-of-a-successor)).

**Shown by** `TestProofAComesBack`: A comes back twice, C writes meanwhile, and A has the frames of both. `TestNobodyWhoIsGivenUpAsks`, `TestAnyLaunch`.

## The base

The first slot of a successor follows the last one of the authority before. So the next takeover needs that view, and a report has the journals of one epoch only.

- **B and C have it as a file** beside the authority since `I3`, synced ([before the commit](#before-the-commit), `saveBase`), and in memory since `V1`, as long as they run. A node that cannot write it answers no `I3`, so without the room nothing is committed. `V1` finds the same bytes there and only syncs them. A base of an earlier successor stays and is never read again. *Why:* no journal of the new epoch says what it began with, so with both nodes down it would be gone.
- **The node that came back gets it as a file,** `<authority file>.base-<hash of the successor>`: copied from B or C (`takeover-base` writes it there again and names it). It has the files, the ledger, the last slot, each earlier answer and the name of the history before. Both write the same bytes. *Instead of:* the journals of the epoch before, from which it would have to make the view. Its own ones can have frames that the survey of the first takeover did not know, and it was at no survey.
- **It is held against itself and then against the other node.** The reader makes the digest of the view again and compares it with the one in the file. A base of another history has another digest behind `L1` than that of the other node, and the grants of the epoch name the files (`BaselineHash`). The answers alone are guarded only by the sum of the file.
- **From there all is as in the first takeover:** the survey, the choice, the manifest and the activation. The kept activation has the whole lineage, and the controller compares what etcd has of it, the nearest one.
- **Its launches from before the successor need no fence:** they had no right under this authority, and what they had before ended with the authority before. **Those behind it do,** though they had no right either: their frames (`OriginOpen`, `NormalFrontier`) are in its journal, so the report names each launch with a join record under this authority (`launchesOf`).
- **A limit:** a node that was away for two takeovers keeps no activation of the first, so it does not follow (`ErrOtherActivation`). With three nodes there is no second takeover without it; a [fourth one](../../design/Fourth-node.md#slice-3b) can miss two, and comes back on an empty disk. A *new disk* keeps none either, and it gets them as a file: [part 24](24-a-new-disk.md).

**Shown by** `TestProofASecondTakeover`: A is lost and comes back, B is lost, C and A take over. A takes the clients, has each earlier file and knows each earlier answer, and then B comes back in its turn. `TestOneCommandRunsASecondTakeover`: the same by commands alone, `takeover-start` at A, up to `FINISHED`. `TestTheNodeThatCameBackStartsAgain`: A is started three times more, before the second takeover and in the middle of it. `TestTheBaseIsAPrivateFile`.

## What a takeover leaves behind

Each takeover stores an authority (some KB) and a base (the whole volume) at both nodes of the pair, and so does an attempt that ended between `I3` and `I4`.
Until 2027-01-02 nothing ever went, and with 16 authorities beside the installed file the plan and `D1` refused every further takeover of that volume for good.

- **An authority is over** once this node keeps the activation of another one in a higher epoch of the same volumes and the same recovery generation. Etcd gives each
  epoch to one attempt and activates only upwards, so nothing can name it any more. One that cannot be read is never over.
- **The bases go** (`Node.DropOldBases`), in the loop of the daemon, once it has installed the authority whose activation it keeps. Two stay: that of the present
  authority, which a returning node, a new disk and the next takeover need, and that of the one right before it. So does each base in a higher epoch than the
  present one, as its attempt may still end well, and each whose authority is missing, damaged or of another recovery generation. A failure is in the log and is
  tried again after a minute; it holds nothing up. A base that a power cut brings back goes at the next start.
- **The authorities stay**, as an older set of snapshots and a rollback read them. Those that are over and the present one take no place from the next takeover. The
  bound of 16 is for those that could still be activated and for damaged ones: attempts that ended behind `I3` since the last takeover. In all there are at most 512.
- **What ends it at last,** each refused by the plan and `D1`, before anything is stopped: the line of authorities in the kept activation takes 256 (64 before, and the
  65th takeover would have failed behind `I4`; a build from before 2027-01-02 cannot read more than 64), the answer store takes 4,096 answers, 4 for each
  attempt, and an authority 4,096 fences. The line comes first, unless attempts fail often. The join records take 1,024 authorities, which the other bounds stay below.
- **A rollback ends them all.** It names every authority that the directories have, those of ended attempts too, and takes 1,599 of all disks together (31 in
  a build from before 2027-01-02, too few behind about 30 takeovers). Three disks have at most 1,537, and the build refuses bounds that do not fit. Only an order of
  more than 256 MiB is refused, which takes thousands of fences in each of them.

*Why by the epoch, and not by the activation in etcd:* the disk alone shows it, also while etcd is away, and it stays right for an etcd that was set back, as
the kept activation refuses that one. Tests: `TestManyTakeoversLeaveRoom` (70 takeovers), `TestARollbackBehindAllTakeovers` (256), `TestTheDaemonsClearWhatAnEndedAttemptLeft`.

## Checkpoints behind a takeover

Without them the view of the sequencer keeps every claim, and after some thousand writes a client gets `NO_SPACE`. **Built** 2026-12-30.

- **The chain of a successor begins at its first slot** and names no checkpoint before ([rule](../Checkpoints.md) of `closure.firstSerial`: a new lineage restarts at serial 1). What the authority began with is in the baseline, as in the view: its files, and the ID of each earlier write.
- **The promise that the authority came of refuses nothing.** The producer refuses a volume with a promise, as a takeover may have closed the authority. It goes on if this node knows what the authority began with, the promise is about another authority, and the floor does not close this one. The manifest has no `Promise`: this one is no frame of any journal, and the authority names its attempt.
- **Nobody waits for the node that was given up.** A checkpoint wants a journal of each admitted node. That one may never come back. If it does, it writes no change, and its stream counts from then on.
- **A takeover reads each journal from its first frame** all the same, so checkpoints free the memory of the view, not the journals.
- **A node that is the sequencer again, two takeovers later,** has a checkpoint of its first time in its archive. The new chain names that one as the one before it and takes nothing from it: its slots, claims, streams and room begin anew. *What proves that they belong together:* the lineage in the [activation that this node keeps](19-the-successor.md), back to the first authority. A checkpoint of any other authority is refused as before (`errCheckpointLineage`). *A limit:* the store has to open, so with the old manifest or its baseline damaged or gone nothing is published, and the volume ends with a full view.

**Shown by** `TestProofCheckpointsBehindATakeover`: more writes than the view has room for, with A away, with A back, and behind a second takeover over those checkpoints. `TestAPromiseBeforeTheAuthorityRefusesNoCheckpoint`. `TestProofTheFirstSequencerLeadsAgain`: three takeovers, A is the sequencer in the first and in the last, and publishes in both.

## The cold start

T15, 2026-12-30 (`takeover/cold.go`). All three nodes were down and start again. Every launch that the authority names is over, so nobody serves, and nobody ever will under it. `takeover-start --cold` at B's node or C's makes a successor for two of the present launches. It needs the same two keys. *Decided under the owner's delegation, the safest default each time; the owner may override.*

1. **The operator says that it is one.** The trigger is `COLD`, in both logs, etcd, each request and the manifest. *Why a flag:* a B that was restarted is what an operator may have caused by mistake, and from `D2` on the volume waits for records that only the operator knows to exist. Without it the command is refused as before (`OWN_LAUNCH_OVER`, `OTHER_LAUNCH_OVER`), and the refusal names it. If B's launch of the authority still runs, `--cold` is refused (`NOT_A_COLD_START`): that launch knows more than a disk.
2. **It covers B restarted beside a lost A, or an A that still runs,** too. A's guest is stopped by the broker as ever. A C that ran on saw the B of before, and an endpoint takes only the first launch of a peer. So at the install of a successor each of the pair holds the other one to the launch that the authority names (`Endpoint.NamesLaunch`): `C4` proved the end of any other. The same is true without `--cold`, if C was started again between two attempts.
3. **The proof is a [recorded stop](../Fence-store.md#recorded-stop) for each earlier guest launch,** of all three nodes, or the broker's word that [the guard started that guest again since](04-rc14-rc15-rc04-accept-loss.md#a-later-start-of-the-guest), or that [the host started again since](04-rc14-rc15-rc04-accept-loss.md#the-host-boot-route-as-built), as after a power cut that nobody saw. A guest that was never fenced starts again without a grant. `C3` asks the broker for each, with one approval that names the run and stops nothing. The rule of `C3` stays: [the pair is never stopped](11-broker-process.md#c3-at-the-node), and a stop is ordered only for A's node, with an approval of its own. That happens if A's guest runs again: its new launch joined under the old authority. It happens too if A's guest starts behind the close, where its launch cannot join any more ([rule 8 of `C3`](11-broker-process.md#c3-at-the-node)).
4. **A missing record is a wait, not a refusal.** This node does not know what the broker has. So the attempt comes to `C3` and is `WAITING(close:<node>)` there. The volume is closed then, which it was before.
5. **A daemon that was restarted inside its living guest needs no stop.** [It says itself](#a-daemon-that-was-started-again-in-its-guest) that the ones before it are over. Until 2026-12-31 such a start was refused (`CANNOT_FENCE`).
6. **The pair is B's node, then C's, in their present launches.** Never A's node, which is the former A of [RC16](03-fr3-promotion-and-admission.md#choosing-the-prospective-pair-a-b). *Instead of the longest verified copy:* `S2` brings each of the two all frames that the other has, so the choice would save copying and never a write. Either node may lead the attempt, as neither has anything in RAM.
7. **No acknowledged write is lost.** B or C tells its client only once the frame, the grant, the `COMMIT` and the result are synced in its own journal. Both disks have to report whole and without a mark, so each such write is in the survey, also if the last certificate was in RAM only. What B's RAM alone could know is the acceptance of a write of A's own clients. There are none: a sequencer serves no client (`Equivalents`, `TestNoSequencerServesAClient`). From the day that one does, this word is false and has to come from the authority. So A's disk is not needed. **As long as a disk keeps what it synced:** if C's disk lost frames of its own that it had synced, and B's copy lags by the same ones, nothing in the pair shows it. A B that lives can know it. Here only A's disk could, and nobody asks it, even if A runs. Part 19 has the same limit for a lost A.
8. **Nobody serves by itself.** After a start each node installs the old authority again and joins under it, but the authority does not name its launch: no write and no read is answered until `V1`. The join record is what later proves in which guest that launch ran.
9. **etcd** has to be there with the grant and the activation of the old authority. The gates change nothing here: no node has a right to withdraw.
10. **A write that the power cut** leaves the beginning of a frame at the end of an own journal of B or C. It is taken for a frame that was never written, if no word on either disk says otherwise ([part 13](13-building-the-messages.md#an-end-that-was-never-written)); then the start is as any other. A frame that B has a copy of and C's disk has only the beginning of is `QUARANTINED`. Other damage waits with `discovery` for a person. **Do not run `journal-repair-tail`:** the end that it sets aside is a mark that nothing clears. A cut end in a *copy* is set aside at the start by itself, unless this node confirmed that frame.
11. **A cold start may follow a cold start** that did not finish (`--supersede`). The guests that went down meanwhile need their proofs too.

### Before the commit

From `I4` on the volume has only the successor. If a node of the pair ends before the first write of C, a moment behind `V1`, the next takeover reads its disk. Without what follows that disk looks like one that lost what it had, and nobody passes over that. Until 2026-12-30 the volume was then closed for good.

- **At `I3` each node of the pair writes, in this order:** the authority, the join record of its launch under it, [the base](#the-base), and the first frame of its journal in the new epoch (`OriginOpen`), each synced. Only then it answers. An `I3` that only looks, and so `I4`, wants to find all of them (`no-successor`).
- **None of it is a right.** etcd does not name the authority yet, the node answers as the stopped one that it is, and the epoch was reserved for this attempt alone. If the attempt ends before `I4`, nobody reads them again. They stay, one authority and one base for each such attempt, until [a later takeover is done](#what-a-takeover-leaves-behind).
- **Without room at `I3`** nothing is committed, but the volume is closed since `C1`, and it waits until a person makes room. So [the look before the command, `D1` and `D5`](#the-free-space) ask for the room first.
- **A build that does not prepare** is refused before anything is stopped (`OLDER_BUILD`, `AsksLast`).
- **So no rule is weaker for a lost journal.** A node of the pair whose own journal has no frame under the successor is refused as before (without any journal `ErrNoOwnJournal`, else by the plan). A journal without a whole frame is of a launch that ended, or had no room, before its first one: it is passed over beside one that has a frame. *Instead of:* a proof that no launch ever joined, which is a proof that something is absent.
- **A copy of the other node's journal may lack** at a node of the pair, as no session opened. It is no doubt if the launch that the authority names for this node has a frame here, and the node's own journals are there from frame 1 and have only frames that no write needs: `OriginOpen`, `NormalFrontier`, recovery (`passesAbsent`). *Why:* a node that was told of a write, or told a client of one, has a frame of it in its own journal, before it says so. A copy that is there and damaged is a doubt as ever.
- **No slot was selected under it,** and the promise has to name a frame. It names the first one of an own journal (`openedUnder`). Only under an authority that came of a takeover: a first authority without a slot is a volume that was never written, `no-selected-slot`.
- **A's node is needed, as for each takeover of a successor.** It was away in the usual case. So bring it back first with `takeover-base` ([above](#the-return)), then give the command about the new authority, with `--cold` if nobody serves. The command says so before it begins.

**Shown by** `TestAColdStartBehindTheCommit` (`I4`, `I5`, `V1`; both down, or C alone), `TestOneEndsAroundTheFirstWrite` (B's node or C's, at once and 30 ms later), `TestTwoColdStartsBehindACommit`, `TestReviewT15DownBehindEachStep`; the parts: `TestAMissingCopyAtANodeThatNeverServed`, `TestIdleKinds`, `TestTheFirstFrameUnderASuccessor`. In three VMs with a real broker C lost its power right behind `I4`, and in another run right behind `V1` (`TestLabTakeoverCommitThreeVMs`). **Not shown:** a disk without room.

#### The free space

From `C1` to `V1` each node of the pair writes to three directories. **Before `C1`** each look at a node, and its plan, asks their file systems what is free (`takeover_space.go`; `Bavail`, so a ZFS quota counts), and holds that against an upper bound. Too little is `NO_ROOM_FOR_SUCCESSOR`, with how much is there and how much is wanted. Blocks of a disk are counted, not work: a frame is a file, so its bytes and 4 KiB.

| Counted | Where |
| --- | --- |
| 8 MiB for all that is small or has a limit: promise, answers, recovery, manifest, authority, join records, first frame | everywhere |
| the next base: twice the bytes that the view of the volume may have, the base of the present authority, and 1 KiB for each slot that this node or the other one knows | everywhere |
| the own report as seals, by the numbers of [part 13](13-building-the-messages.md#what-a-report-takes). A launch that ends within `S1` leaves its seal and its frames, and the next one makes both again: so one for this start and each of the 8 that are left to a stopped node, but no more than fit into the 64 MiB that a look keeps, and one for the moment of a repeat | control directory, journals |
| the same as frames; what the [write floor](../Checkpoints-W3-daemon-wiring.md#the-write-floor) keeps from copies | journals |
| the frames that still come from the old authority: 32 MiB of work, which can be 128 MiB of a disk if all are small. At a node that a step stopped 8 and 32 MiB | journals |
| **what `S2` brings:** of each journal what the other node has more, and its report as often as it can be made, at least twice. That has room too for what comes before `I2`: the other node's copy of this one's report, and its recovery | journals |

- **Who adds what `S2` brings.** The facts of a node have what is free and wanted at each place, what each journal takes on its disk, its slots and its report (`FactsSpace`). The controller, which has both, adds what each one lacks. So a node far behind is refused at `D1`, before anything is stopped. The plan asks the other node the same and shows the same line. If it gets no answer, or does not ask as an attempt of this node runs, that is no block: it says so, and why, under `FREE_SPACE` in `not_known`. The advice names the node that lacks the room. A node that has not read all of its journals says nothing of this, and `WAITING(discovery)` stands.
- **`D5` takes what `D1` let through:** its bound is 96 MiB lower, more than the 24 MiB of work that may be written in between can take, here or as what this node then lacks. It refuses only if more was written, or somebody else took the space.
- **The places.** The directory of the fence (`all_origin_takeover_fence_dir`), if it is a file system of its own, wants 8 MiB for a request, its answer and the approvals; beside another place these few KiB are in that one's number. The journals (`normal-journal`) can be a dataset of their own. A file system is asked once, for the sum (by its device number). Different ones can still share one pool, and nobody here can tell. So the one of the journals is asked for all, and that of the control directory for what goes beside the authority file too. So journals on a disk of their own want 11 MiB and the seals too much. A small control directory beside them holds nobody.

*In numbers,* with the limits of the daemon today. **A small volume** (some 5 starts, 500 slots) wants 145 MiB for all in one file system, 49 at `D5`; if they are apart 11 in the control directory and 10 beside the authority file. **At the limits** of part 13 up to 401 MiB (2,881 starts and 15,000 slots; 305 at `D5`), 84 in a control directory apart, and 25 beside the authority file. A node that lacks all of 256 MiB of work wants some 610 MiB more if the volume had small writes, and 320 with frames of 12 KB. *Decided, the safest default each time:*

- **The margin is four times the work.** That is right for small frames only, and three times too much for large ones. *Why:* nobody knows what will be written, and too low a number closes the volume. Too high a one is said while the volume serves, and room for it helps. So a healthy node with less than those 145 MiB is refused.
- **At `D5` it ends the attempt,** as every refusal there. Both nodes are stopped by then, but no promise of this node is given. A person makes room and gives the command again.
- **Behind a promise that closed the authority nothing is asked any more** at that node; what it has still counts for the other one. To end the attempt then would open nothing. A write that fails is tried again or named, as before.
- **A file system that says no size** (`ENOSYS`, `EOPNOTSUPP`, or zero blocks) is no block, or no takeover would ever begin there. The plan has `FREE_SPACE` in `not_known`. Every other error is `WAITING(discovery)`, which can pass. A call that does not return is `DISK_HANGS`.
- **Not certain:** nothing keeps others from filling the disk behind the look. What ZFS or UFS takes for a small file beside its blocks was not measured.

**Shown by** `TestAPlanWantsRoomForWhatATakeoverWrites`, `TestTheRoomThatATakeoverNeeds`, `TestTheRoomAtD5IsNoLessThanAtD1`, `TestReviewSRShowsALookThatKnowsWhatS2Brings`, `TestAPlanCountsWhatTheOtherNodeBrings`, `TestAFullDiskIsABlockUntilC1`, `TestAFullFenceDirectoryIsSaid`, `TestAnUnknownRoomIsSaid`, `TestTheRoomOfADiskThatHangs`, `TestABaseFitsItsRoom`, with a file system that a test speaks for; `TestTakeoverPlanAsksTheOtherNodeForItsRoom` with real daemons.

### The cold start of a successor

Nodes go down behind a takeover, and start again. B's node was the sequencer there, so it is the lost one, and C's node and A's are the pair. If C runs on in the launch that the successor names, it is the takeover as ever; else `--cold` says so.

- **A restarted node of the pair follows as A does** (`FollowSuccessor`): join record, base, kept activation, and copies without a right. Only the launch that the authority names is held to `V1` (`ErrServesByV1`). Its report says that its RAM is lost.
- **If A was away until now,** give `takeover-base` at the restarted B or C, and bring A back as [above](#the-return).
- **A missing copy of a journal is no doubt if A's node is its origin, or lacks it** (`onlyCopiesUnder`). *Why:* the sessions of launches that the authority does not name do not open, so the copy would never come. A's node has no right under the successor: it writes no change, and no word to a client rests on its disk. C's disk is always in the pair, and still has to have everything as before.
- **A's node opens its journal at once,** with one frame, so that `C2` can name one ([C5](18-building-the-controller.md#t19-the-close-c1-c2-and-c4)). B's and C's nodes do not: without a frame of theirs the disk is not trusted.
- **What was selected before the successor counts** for `no-selected-slot`, as far as the node has the base.
- **A report names the launches with a join record under the present authority only,** at each node. What earlier ones had ended with the authority before. Without that no takeover behind a cold start came past `S3`.

**Shown by** `TestAColdStartOfASuccessor` (all three down, C alone, B alone, B and C; led by C or by A), `TestAColdStartWithAnAThatWasAway`, `TestATakeoverBehindAColdStart`: real daemons and a real etcd, every acknowledged write, and new ones.

**Not covered:**

- **An A that never comes back.** The next pair of a successor is C's node and A's. Without A it would need the former sequencer as B', which [RC16](03-fr3-promotion-and-admission.md#choosing-the-prospective-pair-a-b) excludes. So bring A's node back as soon as it can.

**Shown by** `TestOneCommandRunsAColdStart`, `TestAColdStartInEveryOrder` (six orders, A among them), `TestAColdStartBehindAColdStart`: three real daemons and a real etcd, writes of B and C, all stopped, one command, `FINISHED`, every acknowledged write and new ones. `TestAColdStartBehindAPowerCutOfTheHost`, `TestAPowerCutWithAnOlderGuardWaits`, `TestAColdStartWaitsForARecordedStop`, `TestAColdStartInLivingGuests`, `TestNoColdStartBesideALivingB`, `TestReviewT15BesideACThatLives`, `TestReviewT15BesideABThatLives`, `TestReviewT15AIsBack`. Behind cut writes: `TestAColdStartBehindACutWrite` (B, C, both), `TestAColdStartBehindACutCopy`, `TestASecondColdStartBehindACutWrite` (all down once more at five steps, with more cut writes), `TestAColdStartOfASuccessorBehindACutWrite`, `TestAnEndThatACopyHasIsNoCut`, `TestAColdStartBehindOtherDamage`. **Not shown:** a real broker process, host or guest, and a disk whose power really went: the cut ends were put there.

## A daemon that was started again in its guest

2026-12-31, `exclusion/ended.go`, `takeover/ended.go`, `fenceSide.endedHere`: finding 3 of [the review of T10](../../reviews/REVIEW-ad5-t10.md). The daemon of B or C ended and was started again, as for a new version or behind a crash, and its guest ran on. The launch before had rights. A stop of the guest would prove its end, but the pair lives in it. So the route is [`lifetime-exclusion`](04-rc14-rc15-rc04-accept-loss.md#exclusion-after-a-cold-reboot): the daemon that runs says that the ones before it are over. *Decided under the owner's delegation; the owner may override.*

**Who says it of whom.** The living launch, asked for each attempt by [kind 56](11-broker-process.md#the-join-record-at-the-nodes), names each launch for which all of this holds:

- it is of its own node, and not itself;
- its join record names **the very guest launch** in which the living one runs. Of another guest launch it says nothing: that is for the broker;
- its start is in the history of this control root (`cluster.Launches`), as is that of the living one.

`C3` takes that word only for a launch that a join record at a node of the pair has in the same guest, without a view, and never for the sequencer. What is not said stays as it was: `CANNOT_FENCE` before `D2`, `WAITING(new-command:<node>)` behind it. A node that does not answer is `WAITING(discovery)`.

**Why it is true,** by [the four facts](01-recovery-unit-and-restart.md#positive-exclusion-excluding):

1. *Lifetime lock.* The living launch holds the lock of the control root (on `node.json` and on the directory, so another `node.json` there frees nothing, but beside a hanging daemon of a build before 2026-12-31, which has only the file), and it got it only once no process had it: the one before exited, or closed behind a drain that was certain. If the drain was not, `Node.Close` keeps the lock as long as the process lives.
2. *Local cache domains.* None: a node with a FUSE front end refuses the keys of the fence.
3. *Other clients.* The domain is the [NFS front end in the daemon](../../NFS-guest-path.md#cache-domain-rule), and it ended with the process. What a client has in its page cache is outside of the guarantee, here as behind a stop of the guest.
4. *Revocation at the sequencer.* The authority that the old launch had its rights from is closed by the same attempt: `C1` and `C2` stop both nodes of the pair, and `C3` proves the end of the third. Nobody is left that could take a message of it.

**What is closed by it:** the rights `OriginChoice` and `PartnerMemory` of the launch before, by the answer to `C2` of the launch of the pair on the same node. The promise in it binds the node, and that launch has no process any more. The log of the closes has it as `COOPERATIVE`, though the launch of the pair said it and not the one that is over; the domain names which one that was. A later look takes it from there. **Never the gate of a sequencer:** what it granted and nobody confirmed was in its memory only. So a restarted A still needs its stop.

**It rests on** one thing that nothing here can check: nobody copies a control root inside a guest and runs a second daemon over the copy, with the same identity, while the first one lives. Two daemons of one node are forbidden anyway ([Static cluster](../Static-cluster.md#exclusive-durable-local-lifetime)).

**A C that was restarted while A lives** has no session under the old authority without the [mount over a takeover](../../design/Lab-mount.md#over-a-takeover), as before. The plan then says `WAITING(partner-unavailable)`. The way on is a cold start: start the daemon of B again too, and give `--cold`.

**No command stops and records a guest outside of a takeover.** The review named one as another cure. Nothing needs it: a restarted daemon is closed here, a guest that ended by its next start or by a restart of the host, and a lost node by the stop in its takeover. It would be one more way to stop a guest.

**Shown by** `TestADaemonThatWasStartedAgainInItsGuest` (C in the middle of a takeover), `TestAColdStartInLivingGuests` (B and C, before one), `TestAMountComesBackInALivingGuest` (C twice, under a mount): real daemons and a real etcd, one stop, that of A. In three FreeBSD VMs with a Linux client that writes over NFS: `TestLabTakeoverMountDaemonsBackThreeVMs` (the daemon of B ended in order, that of C by `kill -9`, then A lost its power), passed 2026-12-31, emulated: `FINISHED` 3m32s after the command, the longest round of the client 248 s, and no VM of the pair was stopped. The parts: `TestALaunchThatEndedBeforeThePairIsClosedByIt`, `TestWhatADaemonSaysOfTheOnesBeforeIt`, and the tests of `exclusion/ended_test.go`.

## A lost floor, and a new key of the broker

2026-12-31, finding 6 of the same review.

**A floor is lost and one other node is gone.** `takeover-floors` wants both other nodes. If the disk of one of them is gone for good, a person says so: `takeover-floors … --node-gone NODE`. Then the floor of the third node is enough. If that one has none either, `--new-guests` has to stand there too. The command is refused if the node that is called gone answers, is this one, or is none of the authority. The audit log has the name. *What it costs:* no proof. A launch that was stopped never comes back, so what a lower floor lets in is still true. It costs the notice that the broker's store was put back to an earlier state, if only the lost node knew the later one.

**A new key or a new allowlist is a new store of the broker.** Every floor and every proof is bound to both, so no authority is carried over it: the launches that it names are unknown to the new store. The order, with the volume out of use from step 1 on:

1. **Stop every client and unmount.** What is written behind the set of this step is lost. No takeover is open, and `broker-run` says *nothing is open*. Then take a [snapshot set](../Backup-policy.md) and check it.
2. End the three daemons in order, then shut the three guests down. See on the host that none runs.
3. Make [the new key, store, copy and allowlist](../../lab/Fence-store.md#install-once) in new folders. Keep the old ones: they are records. The old store is never opened again with the guard. The guests may stay the same ones, unlike [behind a damaged store](../../lab/Fence-store.md#incident): each was seen to be down, the key is another, and no launch of before has a right in what follows.
4. Start each guest by the launch guard of the new store, and hand in the new allowlist and launch file. **Start no daemon on an old control directory.**
5. [Roll the volume back](../../design/Rollback-in-the-daemon.md#the-commands-in-order) to the set, into new control directories, with the new allowlist in the configuration. That needs no broker, and makes a new authority with new launches. `slots_lost_at_most` in the plan has to be 0, or what the check of the set explains; else stop, and look which client still wrote.
6. `takeover-floors --new-guests` at each node while all three run, then `takeover-plan` at B and C, and a new inventory and enrolment.

For a volume that is only a test, make a new volume in place of 1 and 5. **Not shown:** this order as a whole. Its parts are, each by its own tests.
