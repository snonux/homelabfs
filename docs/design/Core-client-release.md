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

**Before 6c5: a torn end must not close the copy (U1, decided, not built).** If A is killed while its copy
takes a later frame, the copy does not open again, and `Holds` refuses the released frames in it although they
are whole on the disk. Until 6c5 A's frame store still has them; after it A's copy is one of only two
places. So this is a step of its own, and 6c5 does not start without it:

- *What is whole counts.* At the open, the frames of the open instance before the torn end are checked one by
  one (length, checksum, sequence, predecessor), and file and directory are synced again. Then
  they are served by `Holds` and counted in the copy's end, as after a clean stop.
- *The torn end is never a frame.* It is not served, counted, confirmed to its origin or read by a recovery.
- *Nothing acknowledged is cut.* A frame is confirmed only after its sync, so a file that is too short was
  never confirmed. Only the last one can be. It is set aside under another name, not deleted, and A's log says so; the origin,
  which still has the frame, sends it again.
- *Full length, wrong bytes* can be a power loss or a confirmed frame that went bad later, and after a restart A
  cannot tell. So the frames before it are served, but it is reported as damage until the origin sends the
  frame of that very sequence; only then is the bad file set aside and the good one written.
- *Anything behind the bad frame* is damage in the middle: what is before it is served, and the copy takes no new
  frame and says so.
- *Setting aside is itself a step that can be killed:* rename, then sync the directory, then take new frames. A second
  open after a kill at any of them comes to the same result.
- *Its test exists:* `TestR9d56c2TornTailAfterARelease`, skipped as `tornTailOpen` in its three torn cases.
  Also needed: a kill at each step of the setting aside, damage in the middle, and O's own stream unchanged.

**For 6c5: a slot whose frames were trimmed from A's copy (U3).** `Holds` then gives a plain error, so the slot stays
in the memory role for ever and is reported at each step. Nothing trims today, and holding is the safe side.
Once limits fall, such slots fill the role. Decided for 6c5: a trim of A's copy waits until the
memory role and the view have released the slot. The other way, to take the checkpoint that covered
the trim for the copy, would be a second kind of proof. `TestReleaseKeepsTheCopy` of the design goes with it.

**Tests.** `client_release_test.go`: each condition, each question of the table, A killed at every
step of the disk below its copy, C's session lost at every message. `client_release_model_test.go`:
the seeded model with releases and a producer; at the end the frames of every released slot must be on
both disks after a power loss. `retirement_test.go`: three real daemons, with and without the key.
