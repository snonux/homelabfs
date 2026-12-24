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

**When A looks.** At each step of the catch-up, and before it takes a new fragment. The disk is
read without the memory role's lock and outside A's stream lock, so a slow disk holds up no other slot.

**What keeps a slot.** A copy that is behind or has a gap is no fault: A asks again. A copy in
conflict, failed, full or with other bytes is reported in A's log as `memory role`, and the slot stays.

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

**Tests.** `client_release_test.go`: each condition, each question of the table, A killed at every
step of the disk below its copy, C's session lost at every message. `client_release_model_test.go`:
the seeded model with releases and a producer; at the end the frames of every released slot must be on
both disks after a power loss. `retirement_test.go`: three real daemons, with and without the key.
