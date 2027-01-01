# Client I/O through the distributed core (task 9d5)

> **What:** how a client's write and read go through the distributed core inside
> `replication-serve`: the rule by the existing specs, which code does each step,
> what is missing, what is refused, and the slices.
> **When:** before changing the client path of `internal/normalnode`, a REQUEST
> planner, or a refusal of `all_origin`. **Sections:** A write; A read; What a
> client sees; A holder that stops, goes away or is slow; What is lost when; Who does
> each step; The glue; Without takeover; Restart and retirement; M1; Remaining slices (with
> what is still open); Refusals; Defaults taken. The specs and the text below decide.

2026-12-27. Slices 1, 2a, 6a, 6b and 2b run on loopback with explicit options.
6d has a replica-only path. The earlier descriptions of "today" refer to the code before slice 1, then to 6a from "What is lost when" and to 2026-12-24 in "Who does each step today". The client key there is `all_origin_client_io`.
**After a restart of A or of all three nodes the data is kept, but not served until `ad5`.**
Roles: **A** is the sequencer (preferred owner), **B** the owner partner, **O** the
node whose daemon got the call, **M** the memory recipient: A when O is not A, B
when O is A.

## A write, from the call to the acknowledgement

**Who accepts it.** Any admitted node. O never forwards it to A as A's own write.
**When it is ordered.** When A grants it. One grant per closure is outstanding; A
plans the command, permissions included, on its committed view.

**What must hold before the reply.** The [protocol](../spec/Replication-protocol/01-roles-grants-commit.md):

> `valid grant + O durable COMMIT/fragment + M retained COMMIT_ACCEPT`

> For O != A, the required hosts are O durable + A retained RAM; B is **not** an
> extra synchronous dependency. For O = A, they are A durable + B retained RAM.
> Self-counting is forbidden.

and the [durability contract](../spec/Durability/01-acknowledgement-and-reads.md):
"Receipt is necessary but does not itself define commitment."

| Step (O is not A) | On disk | In memory |
|---|---|---|
| REQUEST O to A | nothing | the claim at O |
| Grant A to O | the grant in A's journal (G-13, option a) | the staged candidate at A |
| Fragment | the whole grant with its redo and bytes in O's journal | the same frame at A, then PREPARED_ACCEPT |
| COMMIT | O's choice, irrevocable | at A, then COMMIT_ACCEPT |
| SELECTED | A's certificate | |
| Result | O's result frame | at A, then RESULT_ACCEPT |
| PUBLISHED | | A's view shows the write |
| **Reply** | | O answers the client only now |

The third node takes no part in the reply. It gets O's frames later, by
delivery (`all_origin_retention`), and so does A's disk: a stop right after the reply
can leave them without it. **No timer decides.** "No timeout establishes fencing;
there is no automatic local-only fallback." "A deadline, disconnect, missing record, cancelled wait or
absent result does not close a slot."

## A read, and why it is never stale

[Reads](../spec/Replication-protocol/02-reads-and-daemon-wiring.md): nonowners
route to A, "they may not answer from their own stale applied tree". A answers
from its committed view at one visible cut. Three facts make that fresh:

1. A publishes in its view **before** it sends PUBLISHED, and O replies only
   after PUBLISHED. A read that starts after a reply, on any node, therefore finds
   the write.
2. O names the newest cut it knows (`AtLeast`). A never answers older
   (`ErrReadBehind`). This is a second guard, not the reason.
3. Only the installed A answers. Another A needs a new authority, and that needs
   the old one fenced first ("Without takeover").

A read has no effect, so it may end with an error after a bounded wait. A that
has published nothing yet does not answer (`ErrNoPublishedCut`). Nothing may be
cached above this path: a mounted domain needs a positive view barrier (G-08), and
a cache time of zero is not one.

## What a client sees

"An error, timeout or interrupted wait after admission does not prove the
operation was rolled back." So three answers must stay apart:

- **not admitted**: nothing was sent. `Unavailable`; NFS turns it into JUKEBOX and
  the client may try again;
- **denied by A**: never granted, no slot, no effect. The errno A gave, or the nearest the wire has: `TooManyLinks` arrives as `NoSpace`.
  `Unavailable` too if A's plan is not the mutation that O asked for: look again and ask again;
- **In doubt** means sent without a reply. The call waits until its origin
  is gated or gone, or the optional `ReplyTimeout` expires. It then returns
  `IO`. We never retry it. A second CREATE would be a second operation.

| Event | New calls | Calls in flight |
|---|---|---|
| O's gate closes (session with M ended, failed sync) | `Unavailable` | write: `IO`, in doubt. Read: `Unavailable` |
| B away, O is not A | go on: O's disk and A's memory hold them. A brings B's last frames to its own disk ([how, and what is left](Core-client-release.md#a-copy-that-stays-behind)) | go on |
| B away, O is A | wait or `Unavailable` | in doubt |
| Another node holds the slot for longer than `slotHolderWait` | write: `Unavailable`. Read: goes on | the same |
| O stops cleanly | `Unavailable` | done, or `Unavailable`: not done |
| C (third node) away | go on, as with B; its copy falls behind. What it had queued at A is withdrawn | same |
| A away | `Unavailable` on every node | in doubt |
| A new authority on an empty volume | `Unavailable` until every node told A that its disk holds no earlier data | none |
| A new authority over earlier data | `Unavailable`: refused (6a) | none |
| The daemon restarts | `Unavailable` on that node; for A on every node | gone with the process, in doubt |

A session also ends after 30 s without traffic. The origin goes on with the next one
(1d5), and a write that was in flight has ended as in doubt. Setting
`all_origin_readiness` is no way out: it keeps every node unready (nothing reports SERVING).

## A holder that stops, goes away or is slow (slice 2a)

The **holder** is the origin of the one granted slot. While the slot is open no other
write can be granted.

**Who may end a grant, and on what proof.** Only the rules that exist
([grants](../spec/Replication-protocol/01-roles-grants-commit.md),
[takeover `I7`](../spec/Takeover/06-rc02-steps-and-partner-trigger.md)):

- the holder, by its durable COMMIT or DECLINE, which A answers with the certificate;
- without the holder, its sealed close report under a promise, or what a new authority
  installs from it. "Closing or fencing W alone never resolves the slot ... and no
  timeout frees it." So a fence is no proof here, and this slice adds none.

A never ends a grant by itself: the holder may have a durable COMMIT that A has not
seen. There is no second authority and no clock in that decision.

**What is bounded is the wait of the others, not the slot.** After `slotHolderWait` (5 s, looked at every 0.5 s,
counted from A's first look at the slot, which a hanging grant can put off by as much again) with the same slot
open, A denies every request that waits behind it, and every new one at once, with `Unavailable`. Such a request
was never granted, so it had no effect and the client may try again (NFS: JUKEBOX). Reads go on, with one
exception: A has one worker for all sessions, so while a message to one node hangs in its connection, reads of
the others wait too, for at most `slotHolderWait` and once per lost connection. That is as long as a read's own
limit, so it can end with `Unavailable`. The state ends by itself when the slot does. A message that A cannot
hand to a node's connection within `slotHolderWait` ends that node's session, so a node that does not read
cannot hold A's stream lock longer.

**A write that A has published** is complete for everyone but its caller. A keeps its
PUBLISHED, frees the slot also when that cannot be sent, and sends it again on request.
The view was changed and every proof held before, so the next grant builds on it.

**The holder comes back** on a new session between the same two launches under the same
authority. A restart is another launch and never comes back this way. The origin first
passes the rules of 1d5 (authority, launches, A's cut covers all it acknowledged, no
other gate). What was in doubt no longer keeps it gated; it sends again what A may miss:

| The holder's own durable state | It sends | What becomes of the write |
|---|---|---|
| REQUEST, no grant seen | CANCEL, never the REQUEST again | WITHDRAWN or UNKNOWN: no effect. GRANTED: A sends the same grant again, the holder DECLINEs it: no effect |
| Grant staged | the fragment and DURABLE | goes on; COMMIT |
| COMMIT or DECLINE | the fragment, the choice and DURABLE | that choice, never the other |
| Result | the result and DURABLE | A repeats RESULT_ACCEPT and PUBLISHED |

A answers a repeated frame with the acceptance and certificate it already has, byte for
byte: no second acceptance, slot or publication. The call itself ended with `IO` when
the session did, so nothing is acknowledged late or twice. The write may still take
effect afterwards, in its own slot, which lies before every later write: no reordering.
A REQUEST is not repeated for that reason: it would get a **new** slot, perhaps behind a
later write of the same client.

| Case | What ends the slot | The others |
|---|---|---|
| Stops cleanly | It first takes no new call, sends CANCEL or DECLINE for what has no COMMIT, and lets a COMMIT finish, for at most `clientDrainWait` (5 s) | go on. If the session with A is away at that moment, nothing can be sent: as killed |
| Session lost and back | the table above | wait, or `Unavailable` after `slotHolderWait` |
| Slow | the holder, when it answers | the same |
| Killed, or away for good | nothing in this slice | `Unavailable`; reads go on |

**Blocked on purpose (fail closed).** The killed holder: its journal may hold a COMMIT.
A reports `WAITING(slot-holder)` with the node and the slot, in the daemon's log, from
`slotHolderWait` until the slot ends, and with the node for a sync that is open so long. It is the condition for which a transition has
`WAITING(origin-close)`, seen without a transition. The way out is the transition of `ad5`
(6a refuses a new authority over this data). The ordered restart of C below
requires a known predecessor and cannot resolve this outstanding grant.
Also blocked: an origin with an uncertain sync, or whose A lost a cut it acknowledged
(`origin: gated`), and a holder that installs the authority again while its slot is open,
because the new origin object does not know the old one's operations.

**1d5 comes first.** Only the holder can end its slot, and without 1d5 its origin never
speaks again. Its rule "nothing in doubt" stays without the key; with the key the resume
above replaces it. All of this is only with `all_origin_client_io`.

## What is lost when

| Lost | Acknowledged writes | Service today |
|---|---|---|
| O alone | A's memory has them, its disk soon after | if O held the slot, writes are refused until it is back in the same process, else until `ad5` |
| A alone | on O's disk | nothing until `ad5`; a new authority is refused |
| O's disk **and** A's memory, before delivery | **lost**; the contract accepts it, with or without takeover | the same |
| a restart of B | on disk, and A serves them | goes on for C through A; B is not served |
| a restart of A, or of all three | on disk, but no daemon shows them | nothing until `ad5` |

"On disk" is not "safe": **no tool brings the data back today.** Each authority starts
from an empty baseline (RC21). Until 6e this path is for disposable data only.

## Who does each step today

| Step | Code | State |
|---|---|---|
| Client contract | `fsapi.Filesystem` | key: `normalnode/client.go`, on a node that is not A; no front end calls it yet |
| O's operation | `replication/origin` `Submit`, `Wait`, handlers | exists, built by `normalnode/closure.go` |
| REQUEST at A | `normalnode/carrier_recv.go` `request`, `inbound.go` | key: `client.go` sets the `Planner`, for the operations of `client_intent.go` in class 2 documents. Without the key there is none, and every REQUEST is refused (G-09) |
| Planning | `fsservice/logical.go` | exists; a WRITE needs a handle of A's view, which `client_plan.go` opens with the key |
| Grant, select, publish | `replication/sequencer` | exists |
| M = A | `replication/memory`, `normalnode/inbound.go` | exists |
| M = B | `replication/memory` | library only; no node builds it |
| Evidence | `replication/verify` | exists for candidate, selection, publication |
| Trust in the other phases | `daemoncli/replserve.go` `baselineOnlyTrust` | refuses all but the baseline; key: `clientTrust` also accepts reads and A's own handles |
| Reads at A | `sequencer/reads.go` | exists; served with the key, else stopped by the trust delegate |
| Reads at O | `replication/allorigin` | exists; built only with the key, for reads |
| Copies on the others | `normalnode/catchup*.go` | exists with `all_origin_retention` |

## The glue of slices 1 and 2a, file by file

- `normalnode/client_intent.go`: **G-09**, class 2, both ways, for every mutation. `client_names.go`: UNLINK, RMDIR and RENAME name the objects that O found at A, which looks again after `Unavailable`. O compares the
  grant with its request byte for byte; since `tg5` A does so first (`sequencer/frames.go`, `sameIntent`), as a refused grant leaves the slot open for ever.
- `client.go`, `client_calls.go`, `client_replies.go`: the `fsapi.Filesystem` of a node
  and A's replies to its calls. A reply must not cancel a Send: that ends the connection.
- `client_plan.go`: a WRITE without a handle opens and releases one in its own plan.
- `replication/origin/outcome.go`: the attributes and the cut of a replied operation.
- `daemoncli/clientio.go`: the key and the trust delegate.
- `sequencer/machine.go`: a candidate the view has no room for (`NoSpace`) is denied.
- `normalnode/closure.go`: with the key A's memory role holds three acceptances per
  claim of the view. With 64 it was full at mutation 22, after the grant.
- `normalnode/empty_baseline.go`, `daemoncli/replserve.go`: with the key every node
  derives the same root and permission view. Without it both are random.
- `normalnode/ended_sessions.go`: a closed session withdraws its queued requests,
  and a grant or denial that cannot be sent ends its own session, not another's step.
- 2a: `replication/origin/resume.go` (what the holder sends again, and its clean end),
  `sequencer/holder.go` (who holds the slot, the denial of those behind it),
  `normalnode/slot_holder.go` (the bounded wait, repeated frames, CANCEL, the status),
  `answers.go` (the kept PUBLISHED), `client.go` `drain` (the clean stop).
- 6a: `normalnode/earlier_data.go` (the scan, the refusal), called by `Start`, `InstallAuthority`,
  `daemoncli/authority.go` and each install (`installChanging`); `earlier_report.go` (what the nodes tell
  A, and A's wait for it).
- 6b: `normalnode/client_checkpoint.go` over `checkpoint.go`, `CatchUp.inventory`,
  `Machine.Between`, `Receiver.Copy`; `daemoncli/clientio.go` gives it disk and log.

## Without takeover (task ad5)

The core cannot promise that a volume goes on, or that its data is served again,
when **A is lost**, when **B is lost and A wants to write**, or after **any restart
of A or B**. "No timeout establishes fencing", so no daemon may choose a new A by
itself. The daemon then fails closed: no session with A means no grant, no
certificate and no PUBLISHED, so O cannot reply; a call in flight ends with `IO`,
a new one with `Unavailable`. There is no local mode. A new authority is taken over an
empty volume only (6a); over data it needs `ad5`.

## Restart and retirement (slice 6; 6a and 6b are built)

### Never an empty volume over earlier data (6a, built)

A's view starts empty under every authority. Over a disk with acknowledged data the volume
would look empty, and new writes would build on that. So, with `all_origin_client_io` or `all_origin_snapshot_checkpoints`:

- **Each node looks at its own disk before it installs an authority**, before anything is
  written. It reads the whole of `control_dir/normal-journal`: every tree, generation,
  configuration and epoch of the volume. **Any file is data**, also a lone grant, a fragment
  without a COMMIT, a copy of another node's stream or a file nobody knows. Empty
  directories, and the directories of another volume, are not.
- **What cannot be read or decoded is refused**, never taken for empty. A read error can
  pass, so the daemon looks again after 5 s, then after ever longer pauses of at most 5 min,
  ten times in all; after that only a restart looks again. Data that was read, or a damaged
  frame, stays refused.
- **The same authority passes.** A frame that names it was written after a check that
  passed, so the node only restarted.
- **A grants nothing until every node that the authority names said that it looked.** The
  node with data may be another one than A. Each says so right after its READY
  (`EarlierDataChecked`, [control kind 14](../spec/Normal-format/02-control-async-release-transition.md)),
  bound to the session, its launch and the authority. A node without A's key, or with older
  software, says nothing and so counts as **not checked**. A itself counts the same way.
  Until then a write gets `Unavailable` and had no effect. Later absence changes nothing.
- `authority-install` makes the same check, and then does not write the authority file.

The daemon logs the refusal and serves nothing: `WAITING(sequencer-transition)`, or
`WAITING(partner-transition)` when only B changed. It names the volume, the files found, the
other authority or the damaged file, and that the data is still on the disk. A without the
word of a node logs `BLOCKED(missing-report)` with that node's ID, and whether it has no
session or is connected and silent.

**The way out** for disposable data is only new, empty directories: a new `control_dir` on
each node. The old one stays as it is. No option skips the check.

**A power cut in the first frame** can leave a damaged file and nothing that shows whose it
is. The node then refuses also the authority that is installed already. The disk proves
neither the cause (a later fault of the disk looks the same) nor that the write was not
acknowledged: a torn copy in `replica-v3` can be of an acknowledged one. The log says so.
Only if you know that nobody ever wrote to the volume, start it again with new, empty
directories on every node; otherwise keep the disk. No service is lost by the refusal: a restarted node is a new
launch and gets no session under the old authority anyway.

**A node that is lost before the first write.** The authority names B's launch, so a B that
restarted cannot join it, nor can a C that is gone for good. A then waits for ever.
**`authority-install` cannot repair this safely, and does not try:** it replaces no authority
file, and it cannot know that no daemon runs under the old one any more.

**Never replace or empty a node that refuses: it holds data.** Nobody asks the disk of a
replaced node; if the volume was ever written, it may hold the only copy, and the steps then
end in an empty volume beside it. A cannot tell a node that refuses from one that is away,
since neither has a session: read the log of that node first. Only for a volume that was
never written, by hand, in this order (A's log says the same):

1. Stop the daemons on **all** nodes. A's restart ends the old authority for good.
2. If a node is gone for good, put its replacement, a new node with a new `control_dir`,
   into the cluster file (`all_origin_cluster`) of every node.
3. On every node move the file `all_origin_authority` away. Touch no journal.
4. Start the daemons. Make a new authority with the next epoch, the new launches of A and B
   and the nodes that exist now.
5. Run `authority-install` with it on every node.

Every node that is left looks at its disk again. A write acknowledged under *this* authority
is on O's disk and its grant on A's, so the loss of one node does not hide it and the steps
end in the refusal. Data of *earlier* authorities can be on the lost disk alone.

**What worked before and ends here**, only with the key:

1. A new authority over directories in which the volume was written, after any restart. It
   gave an empty volume. A volume that was never written still takes one.
2. The first write of an authority while B or C has not been there yet, or runs without the
   key or with older software.
3. A restart under the *same* authority, in one corner: the node holds files, but no
   readable frame that names an authority (the power cut above).

**What it does not see:** the local volume in `volume_dir` was never part of the distributed
one. Files that somebody deleted, or a journal directory whose dataset is not mounted, look
like files that never were. An A of older software ends the session of a node that says kind
14, so update every node before setting the key.

### The design of the rest

A restart of A, B or the whole unit still needs the full transition
(`er3`, `fr3`, `gr3` in `ad5`). Only C can use the narrower 7r3 path.
See [restart scope](../spec/Takeover/01-recovery-unit-and-restart.md#restart-scope-for-7r3-g-12).

> A (sequencer): `WAITING(sequencer-transition)` ... Resume only through the full crash
> transition above (`er3`). [...] Whole cluster, or A and the origin together: `gr3`, or
> `er3`, through the full transition.

"There is no separate restart algorithm" and "A node never asserts `ServingReady` from
its own disk" ([cold boot](../spec/Takeover/04-rc14-rc15-rc04-accept-loss.md)). Serving
from the first two nodes with matching tails is listed there as rejected. "No endpoint is
readmitted with only a shorter durable tail and fresh UUID"
([recovery](../spec/Replication-protocol/03-claims-recovery-async-obligations.md)). A
clean stop changes none of this: a node's own claim to have stopped is no exclusion.

**On disk today** (O is not A), in the order of the writes. All lie in
`control_dir/normal-journal`, each frame synced on its own (`segment.OriginSource.Append`).
B writes nothing before the reply; O = A is not built.

| # | Frame | Disk | Written by |
|---|---|---|---|
| 1 | grant, with the redo and bytes | A | `sequencer` `issue`, `install` |
| 2 | fragment; it is sent while it syncs, so 3 may come first | O | `origin.stage` |
| 3 | PREPARED_ACCEPT | A | `normalnode/inbound.go` `accept` |
| 4 | COMMIT or DECLINE | O | `origin.choose` |
| 5, 6 | COMMIT_ACCEPT, then SELECTED | A | `accept`, then `sequencer` `Choose` |
| 7 | result | O | `origin.write` |
| 8 | RESULT_ACCEPT; then publication and reply, both only in memory | A | `accept`, then `Protect` |
| 9 | copies of all streams (`replica-v3`), some time later | A, B, C | `normalnode/catchup.go` |

**Ordered restart of C (6d).** The [daemon settings](../spec/Replication-protocol-W1-config.md)
require a new boot, continuous A, unchanged B binding, no frontend and one empty stream on C.
Only a first successor can finish. A drains and excludes C’s old launch before sealing.
C checks the saved plan and appended report before requesting activation and after A replies.

| Part | State |
|---|---|
| `checkpoint/closurestore`, `checkpoint/baseline` (`Restore`), producer `normalnode/checkpoint.go` (W3) | built; no key starts it; it refuses to continue another authority's checkpoint |
| `CatchUp` and `receiver` | in the daemon; A's durable copy of the others' streams |
| `recovery` (`7r3`), `recovery/transition`, `fence`, `selection`, `fullrestart` | the daemon uses 7r3 for C under the restrictions above. Full transition remains separate |
| `StoreBaseline`, the storage core | holds no history of the distributed core |
| the authority file | names the authority only, and is never replaced |

**What a node may serve before it knows that it is current: nothing.**

| Restarted | Acknowledged data | The restarted node |
|---|---|---|
| C, neither A nor B | served all the time by A, whose view did not change | `Unavailable`; `WAITING(exclusion)` until `7r3` |
| B | served by A to C; writes of C go on | `Unavailable`; `WAITING(partner-transition)` |
| A | on the disks, served by nobody | `Unavailable` everywhere; `WAITING(sequencer-transition)` |
| All three | the same | the same; `BLOCKED` with `exclusion-unproven` or `missing-report` if a proof is missing |

In process only, `TestOrderedSuccessorReadSession` uses real sessions, modeled boots and in-memory coordination.
`TestOrderedSuccessorWithoutPartner` stops B. C can still read and write through A while A’s own origin is gated.
`TestOrderedPartnerPublications` checks that C sees B’s later overwrite after rejoining. The CLI refuses nonempty histories.

**Each crash point.** The table gives the spec decisions. Client restart stays closed.

| Last frame on disk | Acknowledged? | What the spec makes of it |
|---|---|---|
| before 1 | no | nothing was granted |
| 1, or 3 without 2 | no | no choice exists, but only O's sealed report shows that; `WAITING(origin-grant-not-durable)`, or [stage-then-DECLINE](../spec/Takeover/02-r17-streams-reconciliation.md#stage-then-decline) |
| a torn last frame | no | released only under A's seal and if no acceptance covers it (G-04), else `QUARANTINED` |
| 2 or 3 | no | no effect: O's successor DECLINEs (`7r3`), or the sealed survey shows that no choice exists |
| 4 (DECLINE) | no | completed as no effect |
| 4 (COMMIT), 5 or 6 | no, in doubt | adopted, never aborted; the result is written from the same bytes |
| 7 or 8 | 7 no, 8 perhaps | kept; the publication is finished once, with the same result |
| 8, with O's disk and A's memory lost before 9 | perhaps | the accepted loss; the closure stays gated and says so |

**Retirement: three things that must not be mixed.**

1. *A's memory role* (three acceptances per claim). `memory.Recipient.Release` exists. Its
   proof is a durable copy of O's stream through the result on a node other than O: A's own
   copy, confirmed by its receiver. Missing: a `CoverageVerifier`; it is nil today.
2. *A's view* (64 versions, 64 claims: the limit of 63). `logicalview.Store.Retire` exists.
   It needs `MarkBacking` durable at a cut K, then a proof for the claims. Both are A's
   published closure checkpoint at K, checked by `closure.Verify`. "Owner A's committed RAM
   overlay is capture input, never a durable checkpoint"; a reply or an empty delivery queue
   "supplies no durable replacement coverage" ([checkpoints](../spec/Checkpoints/01-closure-checkpoint-and-release.md)).
3. *Frames in the journals.* Nothing is deleted in slice 6. They need the leases of W3.

Two findings from reading the code: `Retire` keeps every claim ID in `identities`, on
purpose, and that map holds 128. Alone it therefore only moves the limit to below 128; the
IDs need a durable ledger with a bounded cache. And `CheckpointState` writes only the claims
still in the view, with their evidence, so the checkpoint *after* a retirement would lose
those of the retired ones (their IDs, allocations and used objects are still written). It
must carry them over from the one before. "Compacting the payload state is not permission
to erase permanent identity/decision evidence."

**A node that was away** needs nothing special in slice 6: the frames are still there and
`CatchUp` sends them from its anchor. Once frames go, an absent replica holds them back
("Capacity pressure throttles/stops admission rather than drops needed origins"). Only an
operator's `BASELINE_REQUIRED` with a resync frees them. That is `hb5`; without it: refuse.

**Sub-slices.** Each is off by default and can be merged alone.

| # | Content | Needs |
|---|---|---|
| 6a | *Never an empty volume over earlier data.* **Built**, see above | nothing |
| 6b | The checkpoint producer in the daemon beside the client path, publishing only. **Built**, see below | items 7, 10, 12, 14, 15, 16 of [W3](../spec/Checkpoints-W3-producer.md) "Not done"; inventory and promise |
| 6c | Retirement 1 and 2, the ID ledger and the carried claims. The 63 falls. Designed in [Core-client-retirement.md](Core-client-retirement.md), eight parts | 6b |
| 6d | C rejoins under the same A and B in the restricted case above | client enrollment and nonempty histories remain outside the CLI |
| 6e | A's view from the recovered cut instead of `EmptyBaseline`; trust phase Recovery. Restart of A, B or all three | `ad5`; 6b; [conditions 2 to 6](Core-client-release.md#before-6e-before-a-recovery-that-asks-or-before-a-trim) |

### The checkpoint producer beside the clients (6b)

**What W3 asks before a wiring, item by item** ([W3](../spec/Checkpoints-W3-producer.md#not-done)).

| Item asks | 6b needs | There already | Waits |
|---|---|---|---|
| 7: where a write waits while the gate is closed | nothing waits and nothing is refused | `Machine`, view and stream end change only under A's stream lock | with the gated producer instead: [the wait at the client](../spec/Checkpoints-W3-producer.md#beside-clients) |
| 10: a stream that is full at an install gets no checkpoint | nothing: 6b trims nothing, and a request that waits for room does not hold a capture up | the leaser's use of the checkpoint before | 6e: a new install gets its K |
| 12: a barrier record refused by a full stream | nothing: this producer excludes the barrier | the room for a whole set (hc5) | the barrier beside clients |
| 14: one transaction frame stops the trim | nothing: no survey runs, and the client path writes no transaction | the fixed list `plainFrame` | whoever writes such frames |
| 15: the cost of the survey | not the survey's, but the capture's own: about 0.4 ms under the stream lock with a full view of small files, 0.1 s in all (in memory, `TestClientCheckpointFullView`) | | a leaser; a slow disk |
| 16: an origin in doubt does not come back | nothing more | done with the key (1d5, slice 2a) | 6c: once A published, its close and another install end with `BUSY` |

**Decisions**, each the smallest that fails closed:

- **An own key**, `all_origin_checkpoints`, below `all_origin_client_io`. It writes a new kind of
  file on A's disk that nothing deletes. A node that runs clients today must not start that
  by an update, and must be able to stop it alone.
- **No gate.** A takes K, its stream's end and the view's state in one turn under its stream lock,
  between two slots. A turn is memory only. A holder that keeps its slot leaves no such
  moment; then the pass ends without a checkpoint. Everything on disk comes after the lock.
- **An own handle on the journal root.** `vfs.OS` holds one lock over each open, rename and
  directory sync, so a slow one of the producer would stop A's next append.
- **A copy counts up to K only.** Another node's copy grows on while it is read. Its cut ends
  before the first fragment, choice or result that K does not cover: a trim must never take
  such a frame for one that the baseline holds.
- **Every slot has its claim.** The ledger must name exactly one resolved claim for each serial from
  1 to K: those of the view, and those that a retirement took out of it, carried over from the
  checkpoint before. One that is missing or in doubt refuses the checkpoint.
- **No archives.** They serve a trim. Without one they would only double the journals.
- **No lease**, so nothing can be trimmed because of it. **[A limit](../spec/Checkpoints-W3-daemon-wiring.md#the-archive-and-its-limit)** of free space.
- **A promise in the lineage refuses.** The manifest must name its frame, which this node does not
  know. Only a transition makes one (`ad5`).
- **At 16 new slots**, a quarter of the view, not at every slot: at most three checkpoints
  for the 63 mutations. After a failure the pause doubles, up to 64 intervals.
- **A waits for its own copy**, up to 10 s. A write is acknowledged from O's disk and A's memory,
  and the frames reach A's disk a little later, or [A fills them in](Core-client-release.md#a-copy-that-stays-behind).

**Built** (`internal/normalnode/client_checkpoint.go`; key off: no producer, no store, no file).
`Machine.Between` says when A is between two slots, and `closure.pump` offers that moment to a
waiting capture before each step: behind a full queue the next slot opens in the same turn.

**Limits.**

- The store only grows: old checkpoints, and what a failed try left. It shares the disk
  with the journals, so it can help to fill it.
- An install of another authority, and `Close`, wait for a pass on a disk that hangs, as with
  the gated producer. Clients do not. A pass of more than 30 s is reported while it runs (6c0).
- A node of the authority whose stream A has no copy of, or a failed copy, stops the
  publishing until it is there again. A's log names it.
- On a disk with a store the check of 6a counts its files as data. A's own frames beside
  them show the authority, so the same authority still installs.

**6c0, built** (`client_checkpoint_loop.go`, below the same key; the conditions of 6b's review for a
retirement, which came with 6c5d):

- *Proven, not only published.* After each publication, and for what the first look finds, A
  reads the manifest, its predecessor's, the whole baseline and `CURRENT` back and verifies them. If
  that fails, A reports it, and any new slot makes a new checkpoint due: the view still has every
  claim. After a damaged manifest it takes two. A manifest damaged before the store is
  opened keeps it shut, as before. The machine's cache may answer such a read.
- *The pause* doubles only after a failure that began to write. With 32 slots that no
  proven checkpoint has, each new slot allows one more try within a second, and after a
  failure of the store's disk there is one every 2 s without a new slot: a full view makes none.
  The same cut keeps its checkpoint ID, so these tries do not pile up files.
  *Open, before 6c5:* a damaged checkpoint at the last slot of a full view. No new slot can replace
  it, and the tries only read it again.
- *An origin gone right after its acknowledged write* stopped the checkpoints. Since 2026-12-30 A fills its
  copy from its memory (link above). If a frame is missing there, the report names it, and the way out is `ad5`.
- *A hang* of more than 30 s is in A's log, each one, whatever failed before, and again every hour
  that it lasts: at most 120 lines an hour. The producer's errors that differ only in a slot or a
  digest count as one. The observation has `Since`, `Proven` and `ProvenCut`, and takes `Current`
  from the store.

**6c1, built** (`answers.go`; below the key of the client path; nothing is released): A's table of
published slots replaces the two maps of `published.go`. An entry has no payload, about 375 bytes with the maps: the cut, the
references of grant, result and A's RESULT_ACCEPT, and the three fields that the bytes of the
acceptance need besides.

- *The result of a published slot again*, or its DURABLE, gets the first PUBLISHED and RESULT_ACCEPT
  again, byte for byte. Both come from the entry, without the frame store, the memory role or
  a disk. If the entry does not give the exact bytes, nothing is sent and the session ends.
- *It is compared, not kept.* Other bytes at its position are a conflict. A new fragment, choice or
  result for a published slot is refused and not kept; one that A still holds is answered as
  before. A new frame that the memory role refuses is dropped; only one whose obligation
  went to another node stays.
- *An entry that would not give the exact bytes* stays incomplete, and A's log names the slot. The
  memory role then gives the first acceptance, and PUBLISHED comes from it and the cut.
- *Only published slots are in it.* While `Publish` fails after an accepted result, the slot stays
  selected and the origin's repeat ends it, as before.
- *Without the client path* the table has the cuts alone, for readers, and nothing else changes.

It is per authority, in RAM, never drops an entry, and is in the budget since 6c3. **Built, key
`all_origin_retirement`:** 6c2, the memory role releases a published slot ([release](Core-client-release.md)); 6c3,
the permanent ledger of IDs ([ledger](Core-client-ledger.md)); 6c4, claims written once ([design](Core-client-retirement.md)). No limit falls yet.

**For 6c.** Retire only through the cut of a *published* checkpoint: a claim retired before one
holds it makes every later checkpoint refuse. With the key a baseline of version 2 (6c4) names
its claims in artifacts of their own, and Restore takes any number of them, as retired. In version 1,
without the key, the baseline has them all and Restore refuses more than
`Limits.Claims`. `Versions` in the
baseline is K's alone.

6a and 6b serve nothing. The goal of slice 6, data after a restart of A or of all nodes, is
reached only with 6e. The seeded simulation with stop, kill and restart at each step belongs to 6d and 6e.

## M1 for one disposable volume

**Works since 2026-12-27, as three processes on one Linux host and in three FreeBSD VMs.** The target is a single uncached NFSv3 RPC client with positive receipts, no kernel mount, writeback or retained data. A kernel NFS client is the next step, also built: [Lab mount](Lab-mount.md). FUSE mounts still need a proven G-08 cache barrier.
A orders, retains and publishes. C admits calls for both endpoints and commits to disk. A's own origin still needs B. A lost A–C session ends the lab run. No partner replacement, restart with data, takeover, retirement, trim or snapshot.

1. **First start.** `authority-first --disposable-validation --a CONFIG --b CONFIG --c CONFIG --output FILE` builds one source from three live daemons of one host. Across hosts each node writes its own `authority-first-identity`, and `authority-first --from-identities` reads the three files ([how](../spec/Static-cluster.md#first-formation-across-three-hosts-m1)). Then `authority-install` on each node. The startup promise checks need a reachable etcd. With the lab key a node that ran before refuses to start and keeps its files (`openLabNFS`).
2. **NFS operations.** `nfsfront.Config.ObjectMode` implements GETATTR, unreferenced LOOKUP, guarded CREATE, READ, WRITE and COMMIT by object ID. Use mode-only guarded CREATE for the first publication. GETATTR cannot name a cut before that.
3. **Durability.** `ClientOptions.LabNFS` reserves dispatch for C's `LabOrigin`: 32 operations and 32 barriers, the exact file or directory Sync after publication, then positive observation. When the client has its answer, the change is on C's disk and in A's memory; A's disk copy follows later.
4. **Forwarding.** `normalnode.LabEndpoint` is the entry of A and of C. A sends every step to C over their READY session (feature 67, tag 23), checks the reply against the exact call and the returned confirmation against its own, and ends the session on any doubt, as C does. Nothing is sent twice. The run stays on this one session, so an empty PING keeps it open while the client is idle ([Transport](../spec/Transport.md#normal-control-carriage-r01-addendum)).
5. **Observation.** The listener has a private hello and reply receipt; the receipt releases the RPC at C, for A's calls through the returned confirmation. The XIDs increase across both endpoints. An unconfirmed answer closes the gate and the session for good, so both ends say that the run is over.
6. **Daemon.** `all_origin_nfs_lab` with `all_origin_nfs_lab_listen` and `_client`, off by default, the same on all three nodes (`internal/daemoncli/labnfs.go`). A listens once every node said that its disk is empty, C once it is READY, B never. The log says `lab NFS export ready`, or `lab NFS: the run is over`. A stop ends the export before the sessions, and returns an error if an answer was never confirmed.
7. **One Linux host.** `TestLabNFSThreeProcesses` runs the three programs with an etcd and `cmd/hfs-m1-client`, stops B half way, checks C's journal and that C does not start again. It needs reserved ports: root, or `unshare -rn` with `lo` up.
8. **Three VMs.** The identity exchange across hosts (step 1) is built, and `hfs-m1-client` also takes private IPv4 addresses: all four, with A and C on two hosts. `tools/cloud/three-nodes.sh` runs `TestLabNFSThreeVMs`: each daemon on its own FreeBSD VM and pool, the client on a Rocky VM, the etcd on the host. It checks what step 7 checks, and that all three nodes stay out when they start again.

## Remaining slices

Beyond M1, slice 3 (A as an origin; not built, as [B can take the calls of A's clients](Lab-mount-without-C.md)) needs A's loopback and B's memory role, slice 4 needs barrier retirement and recovery, slice 5 needs mounted handles and references, and slice 7 needs FUSE with G-08. Slice 2b covers READDIR with kind and revision, UNLINK, RMDIR and RENAME.

1. *Serving data after restart* still needs 6c, then `ad5` with 6e.
   **For 6c:** `internal/logicalview/store.go`, `Store.Retire`, keeps every ID and object for good (6c3); and `internal/daemoncli/clientio.go`, `clientTrust`, refuses `BackingInstalled`, `BackingDurable` and `Retirement`, which a retirement needs in that order.
   **For 6e:** first [conditions 2 to 6](Core-client-release.md#before-6e-before-a-recovery-that-asks-or-before-a-trim): what a copy may be said to hold. A transition asks 6a too (`installChanging`), so over data it is refused; a node that it installed does not tell A that it looked (`selfChecked`), so A would grant nothing. Bind the two.
   **For the replacement of a node:** `internal/normalnode/earlier_report.go`, `Replication.unconfirmed`, asks the nodes that the authority *names*, not the registry; a node that a new authority leaves out may hold the only copy and is not asked.
   **For slice 3 (O is A):** "the loss of one node does not hide it" above, and `newStart` in `internal/normalnode/earlier_report.go`, hold only while A takes no client calls (`internal/normalnode/client.go`); once it does, O's and A's disk are one, so look at the sentence and the steps again.
2. [Request IDs](Core-client-ledger.md#numbered-mutations): opt-in retries at one origin are built. NFS, retries through other nodes and recovery still need a durable anchor.
3. *A write that waits for ever*: by default the holder waits while the session
   with A lives. A positive `ClientOptions.ReplyTimeout` bounds the wait after
   `Submit` returns. It excludes queue time, transport and local disk work.
   The origin checks for a final answer even on timeout. In doubt the caller
   gets IO, queued calls get Unavailable and this client takes no new calls.
   The protocol can still finish the write. No daemon selects this option.
4. *`IO` in doubt at an NFS client*: applications take it as failed, but it may be done.
5. *A killed holder*: writes are refused until `ad5`; since 6a no new authority helps.
6. *A holder that installs the same authority again* with its slot open: the same.
7. *R2*: by default another origin's planning or staging error ends the session. With `ClientOptions.IsolateDispatchRetries`
   and without runs, a pre-grant retry waits for the next step or tick. Its own request and ledger errors still fail.
8. *Waiting for room in A's journal* is unbounded by default without runs
   (`TestClientBehindARequestWithoutRoom`). With `ClientOptions.BoundRoomWait` on A,
   after `HolderWait` from its first look at the same ungranted head, A drops any
   unwritten candidate, answers that write BUSY and those behind it UNAVAILABLE.
   A grant starts a separate holder wait. Runs keep their own rule. No daemon opts in.

Without 6c5 the view retires nothing. Each authority takes at most 63 mutations, 64 KiB per volume and 16 KiB per write before `NoSpace`. After publishing, A exits with `Busy` because its view still holds claims.

## Refusals: which go, which stay

| Refusal | Lifted |
|---|---|
| REQUEST without a planner | slice 1, only with the key |
| Trust: ReadObservation, HandleAdmission, HandleRetirement | slice 1, only with the key, only without mounted domains |
| Trust: Backing, Retirement, Recovery and the transaction phases | 6c5d, only A's producer for its own turn; else refused |
| Empty baseline as the only baseline | slice 6 |
| `nfs-serve` with `all_origin`; `serve` and `mount` with it | slice 5, lab only ([built](Lab-mount.md) with keys of its own); slice 7 |
| The controlled runtime with `all_origin` | stays (its 9p callers are removed) |
| Mounted domains in `allorigin` and `verify` (G-08) | slice 7; public class 1 documents stay refused |

## Defaults taken

- Key `all_origin_client_io`, only with `all_origin_retention` (the copies).
- Slice 1 leaves out O = A: A's node refuses client calls by name.
- One mutation at a time per node; more wait in a bounded queue, then `Busy`. Each WRITE is checked against the file's mode: there is no handle.
- UNLINK, RMDIR, RENAME (`tg5`): O asks again only if a name has another object by then, at most 8 times, then `Unavailable`. An object without a name is still read and written by its ID and **keeps its space**: nobody tells A who has it open (slice 5). A TRUNCATE to 0 first frees its bytes, not its record of almost 1 KiB; a removed name keeps its trace too. So 29 saves by rename of a 1 KiB file fill 64 KiB for good. One call can take 8 times the waits below. A repeat after `IO` is a new operation: it can hit a new object of that name (open item 2). Others' links shrink a file's largest WRITE ([proposal](Core-client-ledger.md#proposal-other-users-links-shrink-a-files-largest-write-tg5-finding-1)).
- READDIR lists kind and revision of every entry and continues past one page while the directory revision and serving generation hold. Handles, `Sync`, locks, an append, a CREATE that is not exclusive, SETATTR with "now", times in a TRUNCATE and objects of another volume answer `Unsupported` before anything is sent, never a false success.
- A read waits at most 5 s for A across all its pages. A write waits at most about 5.5 s behind another node's
  slot, or 10.5 s if A's grant to that node hangs (above); beyond that it has no time limit, and its session's end ends it.
- `slotHolderWait` and `clientDrainWait` are constants, not keys: 5 s each.
- 6a acts only with this key and `all_origin_snapshot_checkpoints`: without one a new authority over old journals goes on as before.
- 6a asks every named node once, not a majority: any one may hold the only copy.
- 6a keeps no mark on the disk that a check passed, so a torn first frame stays refused.
- A without B only with this key, after B's first session; without it, and for A's own writes, A needs B as before.
