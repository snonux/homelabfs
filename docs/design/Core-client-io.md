# Client I/O through the distributed core (task 9d5)

> **What:** how a client's write and read go through the distributed core inside
> `replication-serve`: the rule by the existing specs, which code does each step,
> what is missing, what is refused, and the slices. It invents no protocol.
> **When:** before changing the client path of `internal/normalnode`, a REQUEST
> planner, or a refusal of `all_origin`. **Sections:** A write; A read; What a
> client sees; A holder that stops, goes away or is slow; What is lost when; Who does
> each step; The glue; Without takeover; Remaining slices; Still open; Refusals;
> Defaults taken. This summary is not normative; the text below, and above it the quoted
> specs, decide.

2026-12-23. **Slices 1 and 2a are built**, off by default, and have run on loopback
only; the other slices are design. "Today" below means main before slice 1.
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
- **denied by A**: never granted. The errno A gave;
- **in doubt**: sent, no reply. The call **waits**, and ends with `IO` once the
  origin that holds it is gated or gone. Never success, never a retry by us: a
  second CREATE would be a second operation.

| Event | New calls | Calls in flight |
|---|---|---|
| O's gate closes (session with M ended, failed sync) | `Unavailable` | write: `IO`, in doubt. Read: `Unavailable` |
| B away, O is not A | go on: O's disk and A's memory hold them | go on |
| B away, O is A | wait or `Unavailable` | in doubt |
| Another node holds the slot for longer than `slotHolderWait` | write: `Unavailable`. Read: goes on | the same |
| O stops cleanly | `Unavailable` | done, or `Unavailable`: not done |
| C (third node) away | go on; its copy falls behind. What it had queued at A is withdrawn | same |
| A away | `Unavailable` on every node | in doubt |
| Authority changes | `Unavailable` until the new one is READY | `IO`; nothing is carried over |
| The daemon restarts | `Unavailable` until a new authority names the new incarnation | gone with the process, in doubt |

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

**What is bounded is the wait of the others, not the slot.** After `slotHolderWait`
(5 s, looked at every 0.5 s) with the same slot open, A denies every request that waits
behind it, and every new one at once, with `Unavailable`. Such a request was never
granted, so it had no effect and the client may try again (NFS: JUKEBOX). Reads go on,
with one exception: A has one worker for all sessions, so while a message to one node
hangs in its connection, reads of the others wait too, for at most `slotHolderWait` and
once per lost connection. That is as long as a read's own limit, so it can end with
`Unavailable`.
The state ends by itself when the slot does. A message that A cannot hand to a node's
connection within `slotHolderWait` ends that node's session, so a node that does not
read cannot hold A's stream lock longer.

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
`slotHolderWait` until the slot ends. It is the condition for which a transition has
`WAITING(origin-close)`, seen without a transition. The way out is a new authority; the
holder's own restart (`7r3`) needs its predecessor's launch, which no daemon knows yet.
Also blocked: an origin with an uncertain sync, or whose A lost a cut it acknowledged
(`origin: gated`), and a holder that installs the authority again while its slot is open,
because the new origin object does not know the old one's operations.

**1d5 comes first.** Only the holder can end its slot, and without 1d5 its origin never
speaks again. Its rule "nothing in doubt" stays without the key; with the key the resume
above replaces it. All of this is only with `all_origin_client_io`.

## What is lost when

| Lost | Acknowledged writes | Service today |
|---|---|---|
| O alone | A's memory has them, its disk soon after | if O held the slot, writes are refused until it is back or a new authority |
| A alone | on O's disk | nothing until a new authority, then an **empty** volume |
| O's disk **and** A's memory, before delivery | **lost**; the contract accepts it, with or without takeover | the same |
| any restart of A or B | on disk, but no daemon shows them | the same |

"On disk" is not "safe": **no tool brings the data back today.** Each authority starts
from an empty baseline (RC21). Until slice 6 this path is for disposable data only.

## Who does each step today

| Step | Code | State |
|---|---|---|
| Client contract | `fsapi.Filesystem` | exists; nobody implements it over the core |
| O's operation | `replication/origin` `Submit`, `Wait`, handlers | exists, built by `normalnode/closure.go` |
| REQUEST at A | `normalnode/carrier_recv.go` `request`, `inbound.go` | needs a `Planner`; the daemon sets none (G-09) |
| Planning | `fsservice/logical.go` | exists; a WRITE needs a handle of A's view |
| Grant, select, publish | `replication/sequencer` | exists |
| M = A | `replication/memory`, `normalnode/inbound.go` | exists |
| M = B | `replication/memory` | library only; no node builds it |
| Evidence | `replication/verify` | exists for candidate, selection, publication |
| Trust in the other phases | `daemoncli/replserve.go` `baselineOnlyTrust` | refuses all but the baseline |
| Reads at A | `sequencer/reads.go` | exists; stopped by the trust delegate |
| Reads at O | `replication/allorigin` | exists; no command links it |
| Copies on the others | `normalnode/catchup*.go` | exists with `all_origin_retention` |

## The glue of slices 1 and 2a, file by file

- `normalnode/client_intent.go`: **G-09** for class 2 documents, both ways. O compares
  the grant with its request byte for byte, so the intent must be the planner's.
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
  `published.go` (the kept PUBLISHED), `client.go` `drain` (the clean stop).

## Without takeover (task ad5)

The core cannot promise that a volume goes on, or that its data is served again,
when **A is lost**, when **B is lost and A wants to write**, or after **any restart
of A or B**. "No timeout establishes fencing", so no daemon may choose a new A by
itself. The daemon then fails closed: no session with A means no grant, no
certificate and no PUBLISHED, so O cannot reply; a call in flight ends with `IO`,
a new one with `Unavailable`. There is no local mode. The operator installs a new
authority, until slice 6 over an empty volume.

## Remaining slices

In this order: the cures first, and slice 6 before 5. Slices 1 (O is not A; CREATE,
WRITE and reads by object ID) and 2a (the holder, with 1d5) are built.

| # | Content | Proof |
|---|---|---|
| 2b | The other mutations, READDIR with kind and revision | every operation |
| 3 | O is A: loopback and the memory role on B | the same tests on A; B away |
| 4 | BARRIER on the carrier: `Sync` | fsync covers other origins' writes; a gated origin fails it |
| 6 | A committed store instead of the empty baseline; retirement; restart (with ad5) | acknowledged data is served after a restart |
| 5 | Handles and references for the NFS front end; its domain closes before the authority goes | `nfs-serve` on loopback with a kernel client |
| 7 | FUSE with the positive view barrier (G-08) | two mounts, no stale read |

**Still open**, in this order:

1. *A restart begins empty* (slice 6, before slice 5): no daemon shows the data again.
2. *Request IDs*: a client's own ID reaches A, so that an NFS retry of a CREATE is known.
3. *A write that waits for ever*: the holder's own call has no limit while its session
   with A lives but A does not answer; it needs a limit or an operator's way out.
4. *`IO` in doubt at an NFS client*: applications take it as failed, but it may be done.
5. *A killed holder*: writes are refused until a new authority, which no daemon starts.
6. *A holder that installs the same authority again* with its slot open: the same.
7. *R2*: a passing planning or staging error of one node's request ends another's step;
   that node's session ends, and it resumes.
8. *A request that waits for room in A's journal* holds no grant, so the bound above does
   not apply: every write behind it waits without a limit, and no `WAITING` names it.
   Reserves of retention can keep it so while another node is away
   (`TestClientBehindARequestWithoutRoom`). Such a request could be denied after
   `slotHolderWait` as well: it was never granted.
9. Slices 2b, 3, 4, 5 and 7.

Limits until slice 6: nothing is retired, so an authority takes at most 63
mutations, 64 KiB of volume and 16 KiB per write; then `NoSpace`. A that has
published stops with `Busy` in its exit, as today: its view still holds claims.

## Refusals: which go, which stay

| Refusal | Lifted |
|---|---|
| REQUEST without a planner | slice 1, only with the key |
| Trust: ReadObservation, HandleAdmission, HandleRetirement | slice 1, only with the key, only without mounted domains |
| Trust: Backing, Retirement, Recovery and the transaction phases | slice 6 or later; refused until then |
| Empty baseline as the only baseline | slice 6 |
| `nfs-serve` with `all_origin`; `serve` and `mount` with it | slice 5, lab only; slice 7 |
| The controlled runtime with `all_origin` | stays (its 9p callers are removed) |
| Mounted domains in `allorigin` and `verify` (G-08) | slice 7; public class 1 documents stay refused |

## Defaults taken

- Key `all_origin_client_io`, only with `all_origin_retention` (the copies).
- Slice 1 leaves out O = A: A's node refuses client calls by name.
- One mutation at a time per node; more wait in a bounded queue, then `Busy`. Each
  WRITE is checked against the file's mode: there is no handle.
- READDIR, handles, `Sync` and locks answer `Unsupported`, never a false success.
- A read waits at most 5 s for A. A write waits at most about 5.5 s behind another node's
  slot; beyond that it has no time limit, and its session's end ends it.
- `slotHolderWait` and `clientDrainWait` are constants, not keys: 5 s each.
- A without B only with this key; without it, and for A's own writes, A needs B as before.
