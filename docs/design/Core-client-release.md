# A's memory role gives finished slots up (task 9d5, slice 6c2)

> **What:** how A's memory role forgets finished slots, A's view then their claims and its frame store their frames (built, off by default), and how a copy whose last write was cut
> off opens again (built, for every receiver), and what a node says about its copies (partly built); part of [Client I/O through the distributed core](Core-client-io.md).
> **When:** before changing `internal/normalnode/client_release.go`, `replication/origin/forget.go`, `memory.Recipient.Release`, `receiver.Receiver.Holds`
> `client_retire.go`, `copy_fill.go`, `copy_extent.go`, `receiver/lost.go` or `segment.OpenCutCopy`. **Sections:** when a slot may go and what it still answers (this part), After it: the view, The frames go, O's memory, A copy that stays behind, A copy
> whose last frame was cut off, Before 6e (conditions 2 to 6 are built, 7 is for later), How a loss ends (way 1 is built). This summary is not normative; the text below decides.

**What it is.** The key `all_origin_retirement` (needs `all_origin_checkpoints`) lets the memory
role on A forget a slot: the frames of its origin and the credits of its three acceptances.
It is the first part that gives memory up; the view and the frame store follow (below). Without the key A holds every slot.

**When a slot may go.** Both must hold, and nothing else counts for one of them:

1. *It is published*, and its entry in the answers table (6c1) is complete and names the same slot,
   grant and result. An accepted result is not enough: if `Publish` failed after it, only the
   memory role can answer the repeat that ends the slot. An incomplete entry never lets a slot go.
2. *A's own disk has the fragment, the choice and the result*, each with the hash that the role
   holds. Only A's receiver is asked. It takes a frame into its copy after file and directory are
   synced, and `Holds` reads each file again. The word of another node, a reply or a time is not
   taken. The origin's disk is the second one: it made the frames durable before A accepted them.

So the bytes that were on O's disk and in A's memory are on O's disk and on A's.

**When A looks.** At each step of the catch-up, and nowhere else. The disk is read without the memory
role's lock, outside A's stream lock and not on the worker that handles A's sessions, so a slow disk
holds up no slot and no node. No write needs the release first: the role has room for every
claim of the view. A pass of the checkpoint producer releases too, right before the view retires.

**What keeps a slot.** A copy that is behind or has a gap is no fault: A asks again. A copy in
conflict, failed, full or with other bytes is reported in A's log as `memory role`, and the slot stays.

**A read that never returns** stops A's catch-up, not the writes: no PROGRESS, no receiver checkpoint, and a stop of the daemon
waits for it. After 30 s A's log says so as `memory role release`, again each hour, and once when it ends. The time only
makes that line; it decides nothing. The catch-up's other disk calls (its checkpoints, the start of a round) can hang unreported as before.

**What a released slot still answers.**

| Asked for | Answer |
|---|---|
| The result again, or its DURABLE | the first PUBLISHED and RESULT_ACCEPT, byte for byte, from the table |
| A read that names its cut | served |
| CANCEL | as before the release |
| The fragment or the choice again | refused, and the session ends. A correct origin repeats only its result |

**A refusal by the memory role** no longer says that nobody needs the frame: the role also refuses a slot
that it released. A frame that the evidence of a resolved slot names is therefore never dropped
(`isEvidence`, with or without the key). No other step of A takes the role's refusal for more than an error.

**Not in it.** A restart: the memory role is in RAM and starts empty, as before. The trims of A's copy
are those of the [retention](../spec/Checkpoints-W3-daemon-wiring.md), which need a checkpoint that
covers the frames; a release adds no reason to trim.

## After it: the view gives the claims up (6c5d)

Built, with the same key. Each pass of the checkpoint producer ends with A's view retiring **every claim up to the cut K of the checkpoint, or none**.
The conditions and why they are enough are in [the design](Core-client-retirement.md#the-view-retires-6c5). The bound of 63 is then one of the
claims that no checkpoint has yet; the bound of about 460 for the volume fell with [6c6](Core-client-receipts.md).

**The order in a pass.** Checkpoint published, or healed if it was damaged; read back whole; copies and A's own stream read; claims and files
compared; the memory role's release; the turn under A's stream lock, in memory only. Healing never comes after a turn: a claim that is gone heals nothing.
What one pass read counts for no other: the next one starts from nothing.

**What was decided while building.**

- *The answer decides too.* If A's complete answer for a slot names another cut, grant or result than the claim, that is a contradiction like a differing hash.
- *A contradiction* ends this producer: nothing is published or retired until A restarts, its checkpoint counts as unproven, so no lease rests on it,
  and clients go on until the view is full. Log and status say it.
- *"Not yet" is no failure.* A slot that the memory role still holds since a copy is behind keeps all claims, and the pass counts as good. The next one reads
  checkpoint and streams again, each minute, until it is through. The fifth in a row over the same newest slot counts as failed (since 6c6).
- *A copy that ends before what the last checkpoint has of it* ends the pass, and names its origin.
- *The hashes of whole claims* live for one pass. An artifact with claims that are left over is decoded once more in the next one.

**The status.** `replication-lag` of A has `retirement`: `last_pass` (why the producer's last pass failed, if it did), `state`, `through` (the last retired slot), `copies_read` (when a pass last read all copies whole up to it,
as read on A's disk) and `refused` (each origin whose copy A refuses now or could not read then; at most four lines, `omitted` counts the rest). `kept` is why the last turn took nothing, from the first such pass on, with
`WARNING(claims-kept)`: until a turn goes through it is never `OK`. `WARNING(one-disk)`: as far as A knows, the slots of those
origins are on one disk only. It is said too, without waiting for a pass, for a copy that is missing or ends before a frame of a retired slot (a new catch-up
round knows only what it finds on the disk), for a copy that lost confirmed frames until a later start of the daemon finds them again, if one of A's own
earlier streams does not open, or did not before in this lifetime (then under A's own name, for all copies), and if the release finds damage in a later slot while the turn goes through. `STOPPED(contradiction)`: as above. `OK` says nothing about the origin's disk, which A cannot see.

**Tests.** `client_retire_test.go`, `client_retire_model_test.go`; in three real daemons `TestCheckpointsWithThePermanentLedger`.

## The frames go, and a full view says "later" (6c5e)

Built, with the same key. A's `FrameStore` held every frame of every slot. Right after a turn that went through it forgets each frame of a slot *below* K that
this very pass read from A's disk, with exactly this hash: also frames of slots that were retired before, and frames that no claim names, such as the
fragment of a cancelled mutation. A frame that the pass did not read stays, and the next pass looks again. K's own frames stay until a later K. A turn that takes
nothing forgets nothing. Measured over 300 small writes with a checkpoint at every tenth (`TestFramesOfTheNewestCutStay`; the store alone, frames and
their bytes right before a pass):

| Mutations | Before 6c5e | With it |
|---|---|---|
| 100 | 800 frames, 1.11 MB | 88 frames, 0.12 MB |
| 200 | 1,600 frames, 2.23 MB | the same |
| 300 | 2,400 frames, 3.34 MB | the same |

**Who still asks the `FrameStore`, and what a question for a forgotten frame gets.** "Forgotten" is always a retired slot below K.

| Who asks | What it gets now |
|---|---|
| Fragment or choice again (`data`, `repeated`) | refused as `Stale`, not kept, and the session ends. Before, the memory role refused it |
| DURABLE for a fragment or choice without its frame (`durable`) | it waits for the frame like one that overtook it: no answer, at most 64 in a session, gone with the session. The frame then is refused. Before, a choice was refused here and a fragment ignored |
| Result again, with or without DURABLE | never asks: the answers table gives the first PUBLISHED and RESULT_ACCEPT |
| CANCEL, a read that names its cut | never ask |
| `accept` (is the acceptance there already?), the certificate in a result's DURABLE, `finished` | ask only for a slot that the memory role holds, and the role lets it go before the claim |
| `isEvidence` | the choices of claims that the view still has are there. A frame that is gone counts as evidence, so nothing is dropped because of it |
| The Machine (`choiceOutcome`) and the verifier | only frames of the slot under way. Its predecessor is checked against the view's cut; K's frames stay all the same |
| `Machine.Resend`, after a session of B or C came back | never asks: it has the bytes of the slot under way. An older slot has nothing to send |
| The delivery of A's stream to B and C, and its repeats | never ask: they read A's journal |
| The producer (`behind`) | the choices of claims that are not retired: there |
| Transition and transfer (`transferredPayload`) | `Unavailable`, as for any frame that is missing. No daemon wires either |
| A sync of the [lab mount](Lab-mount.md#a-volume-that-goes-on) | never asks for one: its cut is the newest slot, whose frames stay |
| Recovery, and a restart of A | never ask: the store is in RAM and starts empty; the journals have the frames |

**A full view.** The mutation too many got `NoSpace`. Now it gets `Unavailable` ("later") while a pass may still make room. `NoSpace` stays:

- after a pass that failed, until one succeeds, also while the next try runs; a pass that hangs counts as failed after 30 s. `last_pass` and the log say why;
- after five good passes in a row that kept the claims over this same newest slot (`keptLimit`, about five minutes), until one takes them. The
  reason may stay: a frame that A's copy lacks, of a node that never comes back. Such a pass counts as failed, so `last_pass` and the log say why here too.
  A node that went away just after a write, also by a clean stop, stopped the writes of all 63 changes later in that way. Now A fills its copy from
  its memory ([below](#a-copy-that-stays-behind)), and that is left only where a frame is missing there too;
- without a producer, or once it is closed;
- after a pass that saw this very slot as the newest one and left nothing to try: it made no room, so the next would not either;
- without the key, and for a full ledger, volume or journal, whatever the passes do.

Both answers come before any grant: no frame in A's journal, no slot, no ledger entry. The place is the one of before, the view's refusal of the candidate, and not
`DenyQueued` as the design had it: that would answer before the plan, and an operation that was done and is sent again would hear "later" instead of
`Stale`. Its client could then do it a second time. A pass that keeps the claims for now, since a copy is a moment behind, is not a failed one.
For the same reason A asks the ledger before it lets a request wait behind another node's slot, or refuses it there (`refuseBehind`, since 6c6).

**Tests.** `client_frames_test.go`; `TestR9d56c5eLaterWithoutEnd`, `TestKeptPassesAreCountedOverOneSlot`, `TestFinishedOperationBehindAHolder`; `TestRetirementModel` holds the store to the claims that are left.

## O's memory (6c7)

The other sections are about A. The origin of a node that is not A (O) kept every operation of its clients for as long as it lived:
request, grant and grant frame. With the key it drops one that is over (`origin.ForgetAnswered`). Without the key nothing changes.

**When.** *After PUBLISHED, and once the call has its answer.* PUBLISHED alone is too early: the call asks the origin for the outcome
only after it was woken, and an operation that the origin does not know counts as never sent. Its client would hear "had no effect" for a write
that is done. So the client path says when: its mutations run one by one, and between two of them no call is left that asks. An operation that A
denied goes the same way.

**What stays.**

- *Whatever is in doubt*, in every state from the REQUEST to the durable result, although its client heard `IO` long ago. `Resume` and `Drain` need
  it. Once it is over, the next mutation of this node takes it along.
- *A withdrawn operation* (A answered its CANCEL). Should a grant come all the same, only O can decline it, and a grant that nobody declines
  holds A's only slot for ever. This is the one thing that still grows: a request (its data, at most 16 KiB, and about 1 KiB) for each session that is lost
  between a REQUEST and its grant.
- *The newest cut* of all that was forgotten. `Return` still refuses an M that comes back without it.

**A late message.** A sends again what O may have missed, also for slots that are over; an error would end the session. It is dropped without an
error if O knows no operation for it and its slot is not newer than the newest forgotten one. That is safe, since A opens a slot only after
the one before has ended, and a slot granted to O ends only by O's own durable choice: up to there nothing waits for O any more. Still refused: a
newer slot, another authority or sequencer, a grant to another launch, an acceptance for another origin, and for the newest forgotten slot
another certificate. What O can no longer see is a contradiction about an older slot, also
about one whose own operation is still in doubt: a message under another grant for it is dropped. It has no effect either, since the
operation in doubt is found by its exact grant alone, and a second grant under its own ID and slot is still refused.

**It is never an answer to another operation.** The known operations are looked at first, by the exact grant, and the slot must be that grant's. A
grant is matched by its operation ID; one of a slot that is over is dropped even if that ID is in use again. No client uses an ID twice, and A's
ledger answers `Stale` to one that does.

**Measured** (2026-12-24, in memory, no lab). An operation that stays takes 8 KB with a write of 3 bytes, and 13 KB with one of 1,000 bytes on the
client path. With the key the heap of the origin grew by 59 KB over 16,000 operations, 41 KB of it in the first 4,000; the last 10,000 added less than
2 bytes each. Barriers go the same way since 2026-12-30 (`ForgetBarriers`; [Lab mount](Lab-mount.md#a-volume-that-goes-on)).

**Tests.** `origin/forget_test.go`: `TestOriginForgetsReplied`, `TestOriginLateMessageAfterForget`, `TestOriginKeepsWhatIsInDoubt`,
`TestOriginStillRefusesAfterForget`, `TestOriginMemoryIsFlat`. On the client path `client_forget_test.go`: a session lost at each message of a write.

## A copy that stays behind

A write is acknowledged from its origin's disk and A's memory; the next delivery, within about a second, brings the frames to A's disk. An origin that
stops before it used to end all writes: no checkpoint over the gap, no claim given up, a full view after 63 slots, until a takeover.
Now A fills its copy itself (`copy_fill.go`, under [D2](../spec/Replication-protocol/03-claims-recovery-async-obligations.md)):

- **When.** A checkpoint pass finds the copy behind. Without a session with the origin it fills at once, else after 3 s without progress.
- **From what.** The `FrameStore` (writes), the memory role (syncs) and the origin's own receiver checkpoints, which stand between the
  writes. An origin sends them as PROGRESS before each DURABLE (`own_frames.go`), and the frame of a Sync that lost its session before its CANCEL. A keeps what its copy lacks: at most 512, or 512 KiB, of a journal, and 8 journals.
- **No copy yet**: A fills before it lists the copies. If a takeover began the journal, A knows frame 1 by its hash in the manifest.
- **If one is missing** nothing is written, and `last_pass` names the frame and its node; only a takeover helps then. That can be a frame that A
  refused, a checkpoint before A's first bulk connection to that launch (about a second), or, before its delivery, an opening written since the
  session began or the release of a trim. An origin that stops before A knows of any frame still ends the writes.
- **Stopped in the middle**, the copy is a beginning of the journal, and the next pass goes on.

A node that stops in order also sends what it has then and waits for the word of the copies, for at most 3 s (`handOver`). A crash does not need
it. Not helped: a node that is killed with its own slot open ([holder](Core-client-io.md)).

**Tests.** `copy_fill_test.go`, `own_frames_test.go`; `TestWritesGoOnWithoutTheLastFramesOfB` with real daemons, and
`TestLabRowPartnerStopsThreeVMs` in VMs.

## A copy whose last frame was cut off

Built (finding U1), for every receiver and without a key. A kill or a power cut within the write of a
copy's last frame closed the whole copy: `Holds` refused the released frames in it, although they are whole
on the disk, and it took no frame any more. `segment.OpenCutCopy` opens it again. The rules are those of the
[torn tail repair](Torn-tail-repair.md#conditions); the move is `ReleaseOriginTornTail`.

- *What is whole counts.* Every frame before the end is read and checked and the open instance synced anew, as at
  each open. `Holds` serves them, and the copy ends at the last of them.
- *What is cut off is never a frame.* It is not served, counted or confirmed. It is moved unchanged to
  `replica-v3/torn-evidence/`; no code deletes it. A's log says `copy cut short`, with the frame and the path.
- *No confirmed frame can be in it.* The copy confirms a frame after file and directory are synced, and a kill does
  not shorten a synced file. The disk is asked all the same: a frame at or below this node's latest checkpoint of the
  stream stays where it is.
- *A kill within the repair* leaves the frame in one of the two places. The next open syncs both and comes to the same end.
  The same frame may be cut at the same byte again.
- *Each later start names what lies there* as `cut writes kept`, with the directory and the number of files: a kill
  between the move and its log line hides nothing. If the directory cannot be listed, that line says so with the
  error, and the whole copy opens all the same (X3): the list is for the log only.

**A seal that was cut off** (U1b). A seal of 80 bytes ends each instance (4096 frames or 64 MiB in the daemon). It is written
after every frame of the instance is synced and before the next frame, so no frame is missing and its bytes follow from
the frames. The part that is there is moved like a cut frame, as `x<number>.<sha>.partial`; the log names the seal, and the next
frame writes the same seal again. Surely a cut seal is only this, and all of it is checked before anything moves:

- it is the last seal, right behind the last instance, shorter than 80 bytes, and the exact beginning of the seal that
  the frames on the disk give;
- every frame of the copy is whole, none is missing, and no frame, whole or cut, lies behind that instance: its write
  would have needed the whole seal;
- the instance is full: it has all its frames, or the largest frame would not fit;
- this node's latest receiver checkpoint names no frame behind it, nor does its current closure checkpoint cover one (6 below), and the last frame of each is there with its hash.

**Refused as before**, with the old error and not a byte changed: a last frame of full length with wrong bytes, or
one with zeros for a part of its magic, version, stream or sequence; the beginning of another frame; a whole frame with wrong
length fields; frames behind it, or one missing before it; a cut frame in a sealed instance; another frame than the
confirmed one before it; a seal for which one of the points above does not hold; and any cut frame or seal while one of this node's earlier journals does
not open, or its closure checkpoint cannot be read, because then nobody knows what it confirmed. If only one thing is wrong, that this node confirmed
the cut frame or a later one, the copy opens as *lost*, and the cut frame stays in place too (4 below).

**Who learns that the copy is shorter.**

| Who | What it had | What happens |
|---|---|---|
| O | nothing for the cut frame. What it heard of the copy's end beyond the last checkpoint is in RAM and never moves its start | sends again from behind this node's last checkpoint; frames that are there are compared and change nothing |
| C, or A if the copy is B's | nothing: a node reports only its own copy | nothing |
| This node | the memory role starts empty | its next checkpoint names the end that is there |

**Without any new key** three things change. A copy with a cut last frame or seal opens, where the catch-up said "journal stream corruption"
until somebody acted. The open of each copy looks at the disk for `torn-evidence` and lists it. And a node may have that directory.
A node's *own* stream with a cut end, a seal too, is refused as before: others may have been told of it. An operator can ask them
([a torn earlier journal](../spec/Checkpoints-W3-daemon-retention.md#a-torn-earlier-journal)).

**Limits.** A frame that was confirmed by a reply only, with no checkpoint yet, and whose file was shortened by a
fault of the disk later, looks the same as a cut one. It is set aside, and O still has it: O lets frames go only on
checkpoints. If the disk lost synced bytes *and* the checkpoint, the copy just ends earlier, as it did when whole files were lost.

A receiver checkpoint is not the only thing that rests on a copy (W4). A *closure checkpoint* of A and a *release* of the memory role
rest on synced frames of A's copy that no receiver checkpoint may name yet. No kill and no power loss cuts those. A fault of the disk
after the sync can. What the closure checkpoint covers then stays where it is, and the copy is lost (4 and 6 below). A frame that only a release rested on
is set aside like a cut one: O still has it and sends it again, but until then
A has it neither in the copy nor in the memory role. So the log says only what the code knows: the frame "is in no receiver checkpoint of this node".

What was set aside when a copy was opened is not compared with the frame that comes for its place (W5, `TestR9d5U1AnotherFrameForThePlace`). In a lost copy it is (4 below), but only until the move: after a kill between
the move and the append the next launch has no cut end any more, and takes another valid frame of that number (`TestReview45AnotherFrameAfterAKill`).
An honest origin cannot send another one: its own stream has one frame per number. The bytes are kept for whoever wants to compare.

**Still open.**

- A last frame of *full length* with wrong bytes, and damage in the middle, refuse the whole copy, also the whole frames before
  it (W2). A disk that makes the length durable before the data ends most power losses within a write so: in the review all 127
  block patterns of one frame with full length and wrong bytes were refused. The same holds for a seal of 80 bytes. Only a checkpoint or O could tell it from damage of a confirmed frame.
  On ZFS a power cut does not make such a tail (by reasoning, [not measured](../spec/Checkpoints-W3-daemon-retention.md#a-torn-earlier-journal)).
- A copy that was resynced and has no frame yet, and the copy of an origin that left, are not repaired.

**Tests.** `receiver/cut_test.go` and `cut_seal_test.go`: a cut at every byte of the frame and of the seal, a power loss at every step
of the repair and of the writes after it, torn writes by seed, each refusal. `TestCatchUpCutSeal`: both log lines. `TestR9d56c2TornTailAfterARelease`: with released frames; its case `power, torn` leaves zeros within the
magic and is refused. `TestCatchUpCopyCutShort`: the origin sends the frame again.

## Before 6e, before a recovery that asks, or before a trim

Conditions 2 to 6 were those of [6c5](Core-client-retirement.md#the-view-retires-6c5), with its slice 6c5b. Its review took them out: a copy is opened when
an authority is installed, in practice when the daemon starts. A started A is a new launch and not the sequencer, so it releases and retires nothing. A cut end, a lost
copy and a cut own stream therefore never meet a retirement. Until then all of them fail closed and delete nothing. They bind whichever comes
first: 6e, a recovery or new authority that asks how far a copy goes, or a trim.

**Which of them can stand alone (6c5b).** Three groups, each with its own review:

| Group | What it changes | State |
|---|---|---|
| 2 and 3 | Only what a node asks and answers, with what 3 needs of 5: what this lifetime ever saw confirmed. Nothing on a disk, nothing in the receiver. 3 needs 2, since a cut own stream is one of its causes | built |
| 6 | One more refusal when a copy is opened, and the end of each copy compared with the manifest, since a last file that is gone is no cut frame. It needs neither 4 nor 5, and keeps more bytes in place than before. In `segment.OpenCutCopy`, `receiver/cut.go` with its `Config`, and `copy_extent.go` | built |
| 4 and 5 | The repair of a lost copy. Never one without the other: 4 alone would bring a cut copy back and call it whole too early. In the receiver and `segment` | built; 5 also changes copies without any new key |

6 came before 4 and 5 because the number of 3 was not good for a recovery without it.

**Before a trim: a slot whose frames were trimmed from A's copy (U3).** `Holds` then gives a plain error, so the slot stays
in the memory role for ever and is reported at each step. A trim of A's copy must wait until the
memory role and the view have released the slot. The other way, to take the checkpoint that covered
the trim for the copy, would be a second kind of proof. `TestReleaseKeepsTheCopy` of the design goes with it. Until then a trim and
`all_origin_retirement` together are refused (6c5a).

**2. A's own stream is cut off by the same power loss (W1).** Then A does not know what its earlier journals
confirmed, so no copy is repaired. From 6c5 on A's copy may be the only place on A with the
bytes of a released slot. Decided: such an A retires, releases and serves nothing by
its copies until its own tail is released, by `ReleaseOriginTornTail` with its authority or by the operator's `journal-repair-tail`; then the copies are
opened again and repaired. No second way decides about the own tail. The producer refuses
already; the memory role's release must ask the same question. `TestReleaseAsksForTheOwnTail` cuts both ends at one power loss.
*Built:* `CatchUp.holds` refuses every copy while one of A's earlier streams does not open, and A's log says so as `memory role`. The next install of an authority or start
of the daemon opens the copies again; the number of 3 stays unknown until the start. If the *current* own stream does not open, no catch-up round runs at all, and that was a refusal before.

**3. "Unknown" is an answer (X1).** For others such an A is not a node without a copy. If a recovery or a new authority asks how far its copies go, A answers
"unknown", never "none" and no number, and whoever asks waits. Example: A released slot 7, so its bytes are at O and in A's copy; the
power cuts A's own stream, and O is lost. With "no copy" slot 7 would count as never written, and an acknowledged write would be
gone although it is whole on A's disk. A released slot must never count as never written. One function
says how far a copy goes: a number, or *unknown* (own stream cut, copy failed, refused, lost or not listed). `TestCopyExtentUnknown`: each cause.

*Built:* `CatchUp.CopyExtent` (`copy_extent.go`). The status of A uses the same list of refused copies; nobody else asks yet. Decided while building:

- *A full copy is unknown too*, though its frames are good: it is on the receiver's list of refused copies, and there is one list.
- *Also unknown:* no catch-up round under the present install, a node outside the volume's replicas, a copy that ends before a frame of a retired claim, and a node's own stream.
- *0 is a number.* It means a copy that is open, whole and empty and of which no checkpoint in the node's own streams says more. A stream without such a copy is unknown.
  A node whose disk was replaced, own journals included, answers 0 too once the origin has made contact: 0 is not "never had anything".
- *Of a trimmed or resynced copy the number is its end.* The frames below its base are gone.
- *A loss counts for the whole lifetime of the daemon*, also when all frames are back and the receiver has ended it (5).
  Only the next start compares the confirmed frame with its hash and ends it. `TestCopyExtentStaysUnknownAfterALoss`.
- *So does a round that could not see a loss.* While an own stream does not open, the receiver finds none and writes a lower checkpoint, which hides the loss from
  the next round, also when that stream opens then. So each copy stays unknown until the next start, and the status says so under A's name. A copy in conflict that
  lost frames gets the lower checkpoint too, so every copy that ends before its checkpoint counts as lost (`r9d56c5b_test.go`).
- *Both are the answer only:* `Holds`, the receiver's own state and the producer end the loss once the confirmed frame is back (5).
- *The number alone is not enough for a recovery.* It knows what receiver checkpoints confirmed and, since 6, what the current closure checkpoint covers. A frame that only
  a release rested on, and that a fault of the disk cut or took away, leaves a smaller number and no doubt. So nothing may take a slot for never written
  by this number alone: who asks must also hear from O.

**4. A lost copy is cut off while it is filled again (W3).** An earlier launch confirmed that number, so the
copy was refused for good (`TestR9d5U1CutWhileALostCopyIsFilled`), although O has the frame. Decided: the cut frame may be set aside only
once O has sent the very frame of that number, with the confirmed hash where one is known, and the bytes on the disk are its beginning. If O no
longer has it, the copy stays refused. So it opens up to its last whole frame as *lost* and moves nothing until O's frame is there; the lower
checkpoint that this node writes tells O where to begin.
`TestLostCopyCutFrameWaitsForO`: other bytes, another hash, O without the frame: not a byte changes. `TestLostCopyRepairKilledAtEachStep`. Built together with 5, see there.

**5. That repair does not end the loss (X2).** If this node confirmed frame 5 and the cut frame was 4, the copy still ends before 5 once 4 is
there. It stays reported as lost, and counts for no more than it has, until 5 is back with the confirmed hash. A cut *seal* meets the
same refusal (`TestR9d5U1bSealCutWhileALostCopyIsFilled`), and there is no cut frame that O could send. It may be set aside only once
O has shown that it still has the frames behind the seal, up to the confirmed one with its hash; then the same holds until that frame is back. Default: it stays refused.
The highest frame ever confirmed is looked up over all checkpoints in this node's own journals, and `Holds` refuses until it is back. Before, the first
lower checkpoint ended the loss for the rest of the launch; that changed for every lost copy, on every node. `TestLostCopyStaysLost`: 4 is back, 5 not yet.

*4 and 5 are built,* without any key (`receiver/lost.go`, `segment.OpenHeldCopy`, `segment.ReleaseHeldFrame`). Decided while building:

- *What must come back* is the last frame that the latest receiver checkpoint names, that of the highest one, and, if the end looked cut off, the one that the closure
  checkpoint covers. Each counts with its hash. When all are there the copy is good again; the frames between them follow from the order.
- *Another frame at such a place is a conflict,* like another frame for one that is there: the frame is kept in quarantine, the copy unchanged and blocked until
  somebody decides. The same holds for a frame that does not begin with the cut bytes. Before, a lost copy took any valid frame of its origin there.
- *The cut frame is compared right before the move,* read anew from the disk. The move is the one of `OpenCutCopy`, and the bytes go to the same place. A kill between the move and
  the write of the whole frame leaves a copy that is only shorter, and still lost.
- *Until then nothing can be written over it.* The copy is opened as if the file were not there, and refuses a new file of that name.
- *The daemon's log* says `copy lost frames` at the start, now also that a cut frame waits. When it is set aside later there is no line of its own; the next start names it as `cut writes kept`.
- *The status has it all the time,* on every node and without any key: `refused_copies` of `replication-lag` has the journal, both numbers, whether a cut frame waits, and which
  frame the creator must send ([fields](../spec/Checkpoints-W3-daemon-wiring.md#observation)).
- *One failed read is no loss.* A confirmed frame that cannot be read when the copy is opened makes it lost, and each flush reads it again, so that ends with the first read that works.
- *Two different confirmed frames of one number* both count, whichever journal was read first. The copy has one at most, so it is lost, and no frame ends that. Only a disk
  from before this change can have them, and only if an origin sent two frames of one number.
- *The frame that ends the wait costs three reads of the whole copy,* with the receiver's lock held, and the flush that waits for it holds the own stream. Once for each cut frame.
- *A frame that a closure checkpoint covers* is treated alike, so the cut frame of 6 no longer closes a copy. If the last covered file is gone altogether, or the cut frame came
  back and a later covered one did not before a restart, the receiver does not know of the loss. `CopyExtent` and the status do (6). The same after a kill between the move of such a frame and
  the append: the copy opens as good and one frame shorter, where it was closed before (`TestReview45ClosureWordAfterAKill`). Without `all_origin_retirement` the next checkpoint
  may then cover less, and the word is forgotten. To ask `Covered` at every open, not only at a cut end, closes it.
- *A cut seal stays refused,* the default above. Nothing in the daemon can ask O whether it has frames without taking them.
- *A resync does not go over a copy with a waiting cut frame.* It ends with an error that names the frame, before it changes any copy, and also if its base covers that
  frame ([way 3](#how-a-loss-ends-way-1-is-built-2-to-4-are-a-proposal)). Without one, a base at or above the lost frames ends the loss.

What this changes on every node: while a copy is lost nobody reads from it, nothing of it is trimmed, and no closure checkpoint of this node that needs its frames is published. If the
origin cannot send the lost frames, that lasts: no daemon resyncs yet. Until one does such a copy stays lost, and on A the volume stops taking writes once its view is full. The same holds for a copy that
stays closed because a kill cut a *seal* off while it was filled again. Before, a loss ended with the next checkpoint and only one log line told it. The own streams keep
the higher checkpoint for as long. The launch that itself confirmed what is lost says nothing about the copy until the next launch, as before.

**6. A closure checkpoint rests on the copy too (W4).** What the current manifest covers of a stream counts as confirmed, as in 4. If the store
cannot be read, no cut end of A's copies is set aside; no store at all is not that case. The producer owns the store, and `Open` takes a lock, makes directories and sweeps,
so the receiver needs a read without all that (`closurestore.ReadCurrent`). `TestCutFrameOfAClosureCheckpoint`.

*Built,* for every node whose journal root has a store, whatever its keys are now. Decided while building:

- *Both words must hold.* The receiver checkpoint and the closure checkpoint are each compared with the copy: their last frame lies before the cut, and is there with its hash.
- *When a copy is opened, the store is read only if its end looks cut off in every other way.* A whole copy opens beside a store that cannot be read.
- *A last file that is gone altogether is no cut frame,* and the copy just ends earlier. So each round compares the end of every copy with the manifest, which it reads once. A
  shorter copy counts as lost, in the answer of 3 and in the status, until the next start finds the covered frame. As in 3 the receiver itself knows nothing of it: it takes
  frames, and writes its lower checkpoint. A's log has no line for it yet, only the status.
- *What cannot be read:* a bad or foreign `CURRENT`, a bad manifest or baseline, and a store that lost its `CURRENT`. `ReadCurrent` took the last one for "nothing published";
  now it is an error, as for `Open`. A directory that is gone as a whole cannot be told from no store.
- *The producer may write while the store is read.* A `CURRENT` that is replaced or first made in between looks like damage once, so `ReadCurrent` looks again, five times at most.
  Wrong bytes or a wrong mode are damage at the first look.
- *`CopyExtent` asks it too, for every copy.* A copy that does not have the last covered frame, with its hash, is unknown, and so is each copy beside a store that cannot be read.
  A copy that was made anew within a lifetime counts again as soon as it has that frame. The status does not ask: it would read the store at each question. So it
  does not show a store that cannot be read.
- *A copy whose covered frame is cut off* opens as lost since 4 is built. A refused one stays closed, also the frames before the cut. No power loss leads there, only a fault of the disk after the sync, or a power loss
  within a write beside a bad store. An operator sees `cannot be read` as the reason, or `this node confirmed frames behind it` for a seal.
- *After a trim* the last covered frame may lie below the base of the copy. Then a cut end is refused, and the extent unknown. With `all_origin_retirement` nothing is trimmed (U3).
- *Only the current checkpoint of the installed closure counts.* The ones before it cover less.

**7. A store that stays shut (6c5c).** Only the lifetime that published can heal.
When 6a refuses an install over earlier data, the client path also reads the
closure's `CURRENT`, manifest and baseline if present. `ReadCurrent` checks the
recorded manifest length as `Open` does. The refusal identifies a failed read
or baseline decode, even when no producer opens the store. This diagnostic
does not check claims or archives and does not change the original retry rule.
Recovery still needs an older whole checkpoint **and** the frames after it.
Using the older checkpoint alone could lose acknowledged writes. Keep the
store shut and preserve it as described in [Configuration](../spec/Configuration.md#when-the-checkpoint-store-stays-shut).

### How a loss ends (way 1 is built, 2 to 4 are a proposal)

**Why.** Today only the origin ends a loss, by sending the frames. If it cannot, the copy stays LOST through every restart. On A no checkpoint is then
published, for no stream, and the volume stops taking writes once the view is full (`TestReview45LostForGoodStopsTheVolume`: 12 slots, then UNAVAILABLE).
`Receiver.AdvanceResync` has no caller in the daemon.
**Hard condition:** the ways 1 to 4 are built and reviewed before `all_origin_checkpoints` holds data that matters, and before anything trims. With
trims one fault of A's disk is enough, since the origin lets frames go on A's word.

**Rules.** A copy goes to frame t, and its node P once confirmed frame n.

- Only a proof ends a loss: frame n with the confirmed hash, or a checkpoint that covers n, or the word of *every* node that it has none of the frames t+1 to n.
  Never a time, a number of tries, a restart, or a node that does not answer.
- **The confirmed hash proves frame n and no other** (P1, `TestReview2R45ConfirmedHashProvesOneFrame`). Frames have no link to the one before. A frame that
  its origin does not send itself needs a proof of its own: its hash in some receiver checkpoint, or the same bytes from a second node. Else it waits for the origin.
- **A disk that lost frames of any journal once is no clean witness for the later frames of the journals that it had then, also after the loss ended** (P3, `TestReview2R45RepairForgetsTheLoss`). See below.
- **Nothing sets aside, gives up or numbers anew a frame that any node has whole.** It is fetched. This holds for P's copy and for the origin's own journal.
- Until one way is through, everything stays as it is now: refused, named in the status, nothing deleted.

| | Way | Who decides, by which proof | Cost |
|---|---|---|---|
| 1 | The origin sends t+1 to n, *also from an earlier journal whose end is cut off*. That journal is opened for reading up to its last whole frame, as `OpenHeldCopy` does for a copy, and nothing is written to it | nobody; the confirmed hash | **built** (`SharedJournals.Torn`); what it does and its limits: [a torn earlier journal](../spec/Checkpoints-W3-daemon-retention.md#a-torn-earlier-journal) |
| 2 | A third node sends them from its copy, also from a lost one the whole frames that it has (P6). They are collected aside and checked up to n before the first goes to `Ingest`: one wrong frame would close the copy for good (P2). A wrong one is reported and dropped, and is no conflict | nobody; for each frame its own proof (P1) | a question "who has t+1 to n", a sender from copies, a side file. No new format |
| 3 | A resync: a closure checkpoint that covers n | the sequencer's `ReplicaPolicy`, with the checks of `AdvanceResync` | the driver, the policy chain and an fsync ([F7](../spec/Checkpoints-W3-daemon-wiring.md)). Only for a node other than A: A makes the checkpoints |
| 4 | The frames are given up, if no node has any of them | an operator, on stopped nodes, by a command that names the journal, t+1 to n and the hash | a command and a new durable record; the frames are gone |

The daemon tries 1, then 2, then 3. It never comes to 4 by itself.

**Way 3 and a cut frame.** If the base lies at or above the cut frame that waits, the checkpoint covers it. Its bytes then go to the evidence, by the same move as
now, after all copies were looked at and before the first anchor (a kill between the two is the known limit of F5). If the base lies below it, the resync stays refused. Until this is built every resync beside a waiting
frame is refused, before it changes any copy.

**After a loss: no clean witness (P3).** A lost frame 5 and gets it back by way 1. Its disk had lost its end, so frame 6 with an acknowledged COMMIT can have been on it too.
Before, the repair of the origin's cut frame 6 refuses, because A has less than it confirmed; after, nothing would say so any more, and 6 would be set aside. So the
node keeps a durable note for *each journal on the disk*, whichever of them lost confirmed frames, *before* that copy takes the first frame again (built: `receiver/lostnote.go`). Its witness for those journals is never clean from then on, whatever the
copy has. And a loss that no daemon has seen yet refuses as well, in any journal of any disk that is asked. A torn journal then stays torn: that stops the trims of its node, not the writes. Or a person decides, as in way 4. A lower checkpoint after a higher one shows a loss too, but is no
substitute for the note: a frame can come back before it is written, and the journals of several starts have no order.

**Way 4 is always the acceptance of a loss**, never a repair (P4), by the rules of [accept-loss](../spec/Takeover/04-rc14-rc15-rc04-accept-loss.md). An acknowledged write needs only O's synced COMMIT and A's memory, so
it can be in t+1 to n though nothing durable rests on them. The command says so, and asks first for old disks and snapshots. Every node that any disk knows of gives a witness, made for this question while all
nodes stand still: it has none of the frames t+1 to n whole. A node that is gone for good cannot, and a book that was healed and says LOST or "unknown" is no witness for "none"; then the way is shut. So it is if a claim,
closure checkpoint, promise or release rests on one of the frames.

- *The record* goes into P's own stream: journal, t, n, every confirmed hash, the digest of each witness, the starts of each node, and the operator's statement about acknowledged writes.
  From then on the copy *ends* at t for good, `CopyExtent` stays unknown, and a frame that still arrives is refused and reported.
- *It settles exactly t+1 to n for the repair too* (P5, `TestReview2R45ConfirmationNamesTheCutFrame`). The confirmations of A and B and the record itself name those frames, and today the repair
  would refuse for that for ever. After a kill the plan is made anew from the record, not continued.
- *It must outlive the word that it settles* (P7), so it has a pin of its own. If it is lost, the copy is LOST again, which is the safe side.

**A cut seal** behind which confirmed frames are missing: no frame is cut, so the copy opens as LOST without the seal, takes frames by 1 or 2 into memory
or a side file, and sets the seal aside once n is there with its hash (from a third node by P1 and P2). Until then it stays closed.

**The origin's journal is cut off too, and both wait for each other** (N5 of the review of `hb5`, the repair of a torn own journal with
`journal-repair-tail`). A lost frame 5, which it confirmed. The origin has 1 to 5 whole and half of 6. The repair refuses, because A has less than it confirmed and may
have had 6. A stays LOST, because a torn journal is not opened and sends nothing. In the end A stops the writes of the volume. Both refusals are right. It is decided so:

| A lost frame n, the origin's frame k is cut | What happens, in this order |
|---|---|
| n < k: the origin has n whole | Way 1. A compares the hash and the loss ends: A's checkpoints and the writes go on. The repair still refuses about k, by A's note (P3); the origin's journal stays torn, or a person decides |
| n ≥ k, some node has k to n whole | Way 2 for A. The repair *never* sets k aside: A's word proves that k was whole and may have been used. The origin gets k to n back from that node, each frame by the proof of P1; for k its cut bytes must also be the beginning. This needs a step of its own in `hb5` |
| n ≥ k, no node has k | Way 4, one decision for both: the operator names A's frames and the origin's cut end in one plan, with one set of witnesses. If A and B both lost frames, each writes a record. Only when all are durable are the origin's bytes set aside. After a kill in between the plan is made anew (P5) |

All other cases (P6): **first fetch every whole frame that any node has, then look at the table again.** Two different confirmed frames of one number have no way at all: one disk or one
origin is wrong, nothing here can tell which, and the copy stays closed.

So the loss ends first, and the repair comes after it. The repair itself is never the proof that ends a loss, and "A is LOST" is never the proof that nobody has the frame. If A still has
k whole and is not LOST, it is the second row without way 2. In the rows 2 and 3 an operator keeps all disks as they are until their ways are built.

**May A rest on its own checkpoint that covers n (way 3 for A)?** To publish the next checkpoint: yes, if the store was read whole just then and the covered frame n has the confirmed hash.
For `Holds`, `CopyExtent` and the release of a slot: no. It needs a small review of its own.

### Tests

`client_release_test.go`: each condition, each question of the table, A killed at every
step of the disk below its copy, C's session lost at every message. `client_release_model_test.go`:
the seeded model with releases and a producer; at the end the frames of every released slot must be on
both disks after a power loss. `retirement_test.go`: three real daemons, with and without the key.
`copy_extent_test.go` and `r9d56c5b_test.go`: conditions 2 and 3, over restarts on one disk. `copy_covered_test.go` and
`receiver/cut_covered_test.go`: condition 6. `receiver/lost_test.go` and `segment/origin_source_cut_held_test.go`: conditions 4 and 5, with the review's `review_6c5b45_test.go` there and in `normalnode`.
