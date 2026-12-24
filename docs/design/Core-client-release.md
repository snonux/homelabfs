# A's memory role gives finished slots up (task 9d5, slice 6c2)

Built, off by default. Part of [Client I/O through the distributed core](Core-client-io.md).
Read it before changing `internal/normalnode/client_release.go`, `memory.Recipient.Release`
or `receiver.Receiver.Holds`.

**What it is.** The key `all_origin_retirement` (needs `all_origin_checkpoints`) lets the memory
role on A forget a slot: the frames of its origin and the credits of its three acceptances.
It is the first part that gives memory up. No limit falls yet: the view still takes 63 claims, and
A's frame store keeps its copy of the frames until 6c5. Without the key A holds every slot.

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
holds up no slot and no node. No write needs the release first: until 6c5 the role has room for every
claim of the view.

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

**Refused as before**, with the old error and not a byte changed: a last frame of full length with wrong bytes, or
one with zeros for a part of its magic, version, stream or sequence; the beginning of another frame; a whole frame with wrong
length fields; frames behind it, or one missing before it; a cut frame in a sealed instance; a frame that this
node confirmed, or another one than confirmed before it; and any cut frame while one of this node's earlier journals does
not open, because then nobody knows what it confirmed.

**Who learns that the copy is shorter.**

| Who | What it had | What happens |
|---|---|---|
| O | nothing for the cut frame. What it heard of the copy's end beyond the last checkpoint is in RAM and never moves its start | sends again from behind this node's last checkpoint; frames that are there are compared and change nothing |
| C, or A if the copy is B's | nothing: a node reports only its own copy | nothing |
| This node | the memory role starts empty | its next checkpoint names the end that is there |

**Without any new key** three things change. A copy with a cut end opens, where the catch-up said "journal stream corruption"
until somebody acted. The open of each copy makes one more look at the disk, for `torn-evidence`. And a node may have that directory.
A node's *own* stream with a cut end is refused as before: others may have been told of it.

**Limits.** A frame that was confirmed by a reply only, with no checkpoint yet, and whose file was shortened by a
fault of the disk later, looks the same as a cut one. It is set aside, and O still has it: O lets frames go only on
checkpoints. If the disk lost synced bytes *and* the checkpoint, the copy just ends earlier, as it did when whole files were lost.

**Still open.** A kill within the write of a *seal*, which ends each instance (4096 frames or 64 MiB in the daemon), refuses the copy as
before (`TestCutSealIsStillRefused`); 6c5 needs that too. A copy that was resynced and has no frame yet, and the copy of an origin
that left, are not repaired.

**Tests.** `receiver/cut_test.go`: a cut at every byte of the frame, a power loss at every step of the repair, torn
writes by seed, each refusal. `TestR9d56c2TornTailAfterARelease`: with released frames; its case `power, torn` leaves zeros within the
magic and is refused. `TestCatchUpCopyCutShort`: the origin sends the frame again.

## Next

**For 6c5: a slot whose frames were trimmed from A's copy (U3).** `Holds` then gives a plain error, so the slot stays
in the memory role for ever and is reported at each step. Nothing trims today, and holding is the safe side.
Once limits fall, such slots fill the role. Decided for 6c5: a trim of A's copy waits until the
memory role and the view have released the slot. The other way, to take the checkpoint that covered
the trim for the copy, would be a second kind of proof. `TestReleaseKeepsTheCopy` of the design goes with it.

**Tests.** `client_release_test.go`: each condition, each question of the table, A killed at every
step of the disk below its copy, C's session lost at every message. `client_release_model_test.go`:
the seeded model with releases and a producer; at the end the frames of every released slot must be on
both disks after a power loss. `retirement_test.go`: three real daemons, with and without the key.
