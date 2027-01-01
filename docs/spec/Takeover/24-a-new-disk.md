# Ownership, fencing and takeover, part 24: a node on a new disk

> **What:** the disk of a node is gone for good, and the node comes back under its own ID on a new, empty one (task `nr3`, the part that three nodes need).
> **When:** before changing `takeover-base --new-disk`, `disk-fill --new-disk` or `FilesForANewDisk`; and as the operator who replaces a disk.
> **Sections:** Why the ID stays; What the disk lacks; A disk that is lost within a takeover; For the operator; What is refused; What it does not cover; What shows it. This summary is not normative; the text below decides.

*Decided 2027-01-01 under the owner's delegation; the owner may override.* Off by default: both commands need the [keys of a whole takeover](19-the-successor.md#the-keys-of-a-whole-takeover), and only the operator gives them. In this part **A**, **B** and **C** are the roles as they are now: the sequencer, its partner and the third node.

## Why the ID stays

A volume with a dead node has two copies, and bears no second loss. To move that copy to a *fourth node* with an ID of its own is `PLACEMENT`, behind an `ADMIT` ([part 3](03-fr3-promotion-and-admission.md#joint-node-and-replica-set-admission-nr3), [part 17](17-moving-a-replica.md)): five new messages, sessions with a node outside of S, and records with another replica set.
**Decided: a machine or a disk that replaces a dead one takes over its ID.** The sets S and R(V) stay what they are, so nobody has to admit anything, and each rule of a takeover holds as it is. A fourth node is needed only to have four, or to take a healthy node out.

What makes it safe is that **an ID gives no right**. Each right belongs to a launch. The ones of the lost disk are over, by a stop of the broker or by the end that a takeover proves, and the new disk starts as a new launch, like any restart.

## What the disk lacks

| It lacks | Where it comes from | If it is forgotten |
| --- | --- | --- |
| The installed authority file, the successor of now with its base, and the authority right before that | each node that serves has them | the daemon waits, and serves nobody |
| The kept activation, with the line of all authorities back to the first one. etcd has only the last step of it | the same | the node does not follow (`ErrOtherActivation`, or *none of its predecessors*). **Before this part that was for good:** behind a second takeover no new disk came back |
| The journals under the authority of now: what the node wrote, what it confirmed, and its copies | its copies come by themselves. Its *own* frames only come by `disk-fill`, from the copies that A and B have | a takeover is refused before anything is stopped (`NEEDS_OPERATOR(disk-set-back)` or `(no-selected-slot)`) |
| The floors of the broker's guests | `takeover-floors` at the node, while the other two run | the plan says so, and a takeover at that node is refused (`floor-lost`) |
| Its promises and answers to takeovers | the promise from A or B, by `disk-fill`. The answers from nowhere | see [below](#a-disk-that-is-lost-within-a-takeover) |
| Its starts of before | the join records and the grants of A name those that count; `disk-fill` records them | as for the journals |
| Checkpoints, the snapshot book, the audit log | nowhere. The node makes its next checkpoint itself | its part of older snapshot sets is gone |

**Which of the two ways?** It depends on whether the node ran *under the authority of now*:

- **No: the takeover was made without it.** It owes nothing to this authority, so the files are enough. That is each A and each B that lost its disk, as the volume has to be taken over without them first.
- **Yes: it is C.** Under a first authority A certified writes of it. Behind a takeover it only kept copies, but its starts and what it confirmed count. Each later takeover asks for both. So it needs `disk-fill`. The [rule](../../design/Fill-an-older-disk.md#the-rule) is that of an older disk: every frame that a certificate names has to be there after it. That rule never counted on what the older disk had.

**The lost promises.** Behind a takeover that was made without the node, what it once promised was about an authority that is over. The floor of its new disk comes from the grant in etcd and is that of the authority of now, or higher. Only C can have answered a takeover against the authority of now on the disk that is gone. That is the next section.

## A disk that is lost within a takeover

*Decided and built 2027-01-01.* C leads a takeover, here **X**, and its disk is gone for good before X is `FINISHED`. From `D2` of X on nobody serves, so without a way back for C the volume stays closed, though the disks of A and B are whole. `disk-fill --new-disk` goes on all the same, up to `I1` (but for a moment of `S2`), and the next takeover at C names X by `--supersede`. It is the same under a first authority and behind a takeover. *Not looked at:* an X with `--owner-stays`, which A leads and in which C only answers.

**Why what C answered to X binds nobody.** Only the transaction of `I4` makes an authority, and it wants etcd to have the volume reserved for X. The next takeover takes that reservation over at its own `D2`. Behind that X can never commit, and each ask of a step looks at the reservation first. If X did commit before, the next takeover is refused (`SUCCESSOR_ACTIVE`). The launch of C that answered is over, by the broker's word as for every earlier launch of C, and the new one begins without a right. So no answer has to be known. What has to be true is the [rule of `disk-fill`](../../design/Fill-an-older-disk.md#the-rule), as without X, and that the new disk does not contradict what A and B kept of X:

| A or B kept | since | What the new disk gets |
| --- | --- | --- |
| an answer to X | `D3` | its mark `disk-fill-v1` names X (`attempts`). The daemon counts X as answered (`cluster.FilledAttempts`, `factsAnswered`, `stoppedUnder`): so what stopped it is X and nothing unknown (by itself the mark stops nothing; the promise does), and an etcd that was set back to before X is found |
| the promise, to end this authority | `C1` | the same file, as a promise is the same bytes at each node. C may have given it or not: with it the node is as strict as the lost disk was or stricter, and no older attempt gets another word of it. Of several the highest |
| the report of C, frame by frame (kind 17) | `S2` | those frames, behind the journal that they were in. *Why:* each later survey finds them at B, and they name that journal up to its last frame. Without them it is `QUARANTINED`, as a disk that lost its end. The report has to be whole, and every end that it names has to be there. If the journal goes on behind what B kept of a report, the rest of it came by a later attempt, and nothing is asked of that one |
| the manifest (kind 18), which names C's recovery | `I2` | **nothing: it is refused.** C's recovery is on no other disk, and etcd may have the authority of X already. The fill goes on only if one of the disks has that recovery: a later attempt brought it to B (its `S2`), and then X is over, or it is on a disk of `--own`. `I2` asks the node with the lower ID first. If that is C, and its disk is lost before B was asked, B has no manifest: then there was no `I4`, as that wants both, and the fill goes on as at `I1` |

**The node does not try to install an authority that its promise closed** (`Node.follows`). On the lost disk the stored answer stopped that. Without it the daemon tried once a second behind a takeover, each try threw away the look at the disk that ran, and the next takeover waited for good with `discovery`.

An answer or a promise that cannot be read refuses the fill. An *older* disk of C is refused if A or B knows an attempt that it does not know: there can be a newer one, which would be the one to fill. If there is none for good, C gets a new one. An older disk that knows the attempt and lacks the promise gets it too.

## For the operator

**First: is the disk gone for good?** If it can be read at all, take it: [an older disk](../../design/Fill-an-older-disk.md) has more than a new one. Never start the lost disk again once the new one has started.

1. **Who is the node now?** `takeover-plan` at another node names A and B.
   - *It is A or B:* take the volume over without it. For B at A, [`takeover-start --owner-stays`](23-a-new-partner.md#for-the-operator); for A at C, `takeover-start`. Wait for `FINISHED`. Behind it the node is the third one, and did not run under that authority.
   - *It is C of a volume with transactions:* [give it up](25-a-third-node-given-up.md#for-the-operator) at A. Behind `FINISHED` it did not run under that authority, so go on as for A or B.
   - *It is C:* A and B go on, unless a takeover was under way: from `D2` on nobody serves. If C was cut within a write, they only read until the takeover of step 5, or until they [give C up](25-a-third-node-given-up.md). Do not restart A. **If a takeover that C led was under way,** it does not go on without C's disk. If it had stopped A's guest, start that again with a grant of the broker and then A's daemon, before step 3: its disk is needed, and step 4 asks all three. B stays up. From `I2` on, and if B had just begun to take C's report (`S2`), [no new disk of C can be made](#what-it-does-not-cover); `disk-fill` says so, and writes nothing.
2. **Make the new control directory.** `homelabfs node-init --control DIR --node-id ID`, with the ID that the node had. The command makes `DIR` itself: if it has to be the mount point of a dataset, give it another place and copy `node.json` to the dataset (owner and mode as they are). Make `DIR/normal-journal`, empty, 0700, or mount its dataset there. The configuration, the certificates, the cluster file, the folder of `all_origin_takeover_fence_dir` with its `allowlist`, and the launch file of the guest are as before. Leave out `--ordered-formation-dir`.
3. **Bring what it lacks,** before its first start.
   - *It was A or B:* at a node that serves, `homelabfs takeover-base --config FILE --volume UUID --new-disk`. It names four files, or five behind a second takeover. Copy all of them into the new control directory under the same names, 0600, for the user of the daemon.
   - *It is C:* pictures of the control directories of B and then of A, as for [an older disk](../../design/Fill-an-older-disk.md#for-the-operator), step 3. Then `homelabfs disk-fill --config FILE --a DIR --b DIR --new-disk`, and again with `--confirm`. It takes the files of the authority from the picture of A. If it is stopped in the middle, give the same again.
4. **Start the guest** through the broker and then the daemon. Once all three run, **`takeover-floors --config FILE --volume UUID` at this node,** without `--new-guests`.
5. *It is C, and the volume was never taken over, or a takeover that C led was under way:* `takeover-start --stops-recorded` at C, as behind [each restart of C](22-nodes-that-start-again-under-a-mount.md). If an attempt of the lost disk is open, that is refused by `ATTEMPT_LIVE`, which names it: give the command again with `--supersede` and that ID. **Name no other one,** also if `disk-fill` printed more: only the last one has the volume, and another name is refused by `NAMED_ATTEMPT_NOT_LIVE`. Else behind a takeover C follows by itself. If C's disk is lost once more before it is `FINISHED`, begin again with step 1. Behind it C is the partner, and step 1 holds.
6. **With all three up, `takeover-plan` at this node,** with A as the lost one. Only if nothing stands there does the volume bear the next loss.

New datasets have other GUIDs. So the allowlist of the next [snapshot set](../Backup-policy.md) has to name the new ones, and a set from before has no part of this node any more.

## What is refused

- `disk-fill --new-disk` on a directory with anything but `node.json`, an empty `normal-journal` and what the configuration names: it may be a word that the node gave. If only the control dataset is gone and the journals are left, they are kept aside, and the node gets both anew. A directory that was started too early is given up, and another one is made.
- `disk-fill` on an empty directory *without* `--new-disk`. The usual reason for an empty one is a dataset that is not mounted.
- `--new-disk` with `--own` or `--starts`: if a disk of the node is left, that one is filled.
- A or B as the node of `disk-fill`: first the takeover.
- C with [what `disk-fill` refuses anyway](../../design/Fill-an-older-disk.md#what-it-refuses): transactions, first frames that were released, a certified frame that neither A nor B has.
- A volume that was [rolled back](../../design/Rollback-in-the-daemon.md) before (`ErrNewDisk`). Its first authority needs a record that this was never tried with.

## What it does not cover

- **C, if its disk is lost between `I2` at B and the first moment behind `V1`** of a takeover that it leads. B has the manifest, and C's recovery, or the first frame that C wrote under the new authority, was on that disk alone. Then **the volume stays closed, though the disks of A and B are whole**, and only the [restore of a snapshot set](../Backup-policy/07-recovery-bundle.md) is left (not tried from there). Those steps follow each other without a wait for a person; in the emulated VMs they took about three minutes. The longest wait of a takeover, the approval at `C3`, lies before them. Once B serves and C is its partner, step 1 holds.
- **C, if its disk is lost in the middle of `S2`.** B keeps C's report first and gets C's last frames then. If B still lacked some, the report names frames that nobody has any more (`frame N of this node's journal`). If B was cut as well, it has only a part of the report. Both are refused, with the same end.
- **A new host, a new guest or a new virtual disk, for the broker.** Its allowlist names the guest's UUID, its datasets and its disks on the host. Another one of these is [a new store of the broker](21-a-node-that-comes-back.md#a-lost-floor-and-a-new-key-of-the-broker), with the volume out of use meanwhile. So as long as the guest stays and only what is *in* it is made anew, the volume goes on; else it does not.
- **C with transactions.** Its disk cannot be filled. Since 2027-01-01 A and B [give it up](25-a-third-node-given-up.md) by one command, and behind that it comes back on a new disk as A or B would (`takeover-base --new-disk`).
- **Two disks lost at once.** With A's and B's both gone, what A certified last is gone: [accepted loss](04-rc14-rc15-rc04-accept-loss.md).
- **A fourth node,** see [part 17](17-moving-a-replica.md#conditions-for-n15).

## What shows it

- *Small disks* (`internal/recovery/diskfill/newdisk_test.go`): a stop behind each write and the command given again, then a start; each refusal, with nothing written. `reports_test.go`, the same behind a lost takeover: the promise, the report, two attempts, a part of a report, the manifest. `review_nr3_attempt_test.go`, of the review: an attempt that is over, an older disk with the last one beside it.
- *Three real daemons with etcd* (`internal/daemoncli/newdisk_linux_test.go`). `TestEachNodeComesBackOnANewDisk`: each node in turn loses its disk, comes back and leads the next takeover, three times, so that no node has its first disk any more and every file is there. `TestNewDisksWithTransactions`: twice, on a volume with transactions, each answer as before. `TestTheThirdNodeGetsANewDisk` and `TestTheThirdNodeBehindATakeoverGetsANewDisk`: C by `disk-fill`, up to a takeover that it leads. `TestTheDiskIsLostInAnAttempt`: C's disk is lost within an attempt of its own, behind `D2`, `D4`, `C1`, `C3`, `S2`, `S5`, `M3`, `M4`, `I1`, and `I2` if only C has the manifest, three times also in the next attempt. Each time the next one is `FINISHED`, with every file, and serves. Behind `I2` at B and behind `I4` it is refused. `TestReviewDiskLostInAnAttemptBehindATakeover`: the same behind a takeover, at `S5`. `TestTheFilesAloneAreNoDiskOfTheThirdNode`: the wrong way for C is refused, with nothing stopped.
- *Three FreeBSD VMs with ZFS*: rows [`NewDisk` and `NewDiskInATakeover`](../../lab/Native-suite.md#8-rows-in-vms).
