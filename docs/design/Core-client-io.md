# Client I/O through the distributed core (task 9d5)

> **What:** how a client's write and read go through the distributed core inside
> `replication-serve`: the rule by the existing specs, which code does each step,
> what is missing, what is refused, and the slices. It invents no protocol.
> **When:** before changing the client path of `internal/normalnode`, a REQUEST
> planner, or a refusal of `all_origin`. **Sections:** A write; A read; What a
> client sees; Who does each step; The glue; Without takeover; Slices;
> Refusals; Defaults taken. This summary is not normative; the text below, and
> above it the quoted specs, decide.

2026-12-23. **Slice 1 is built**, off by default, and has run on loopback only;
the other slices are design. "Today" below means main before slice 1.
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
| B away, O is not A | go on with `all_origin_readiness`. Without it A is not READY and refuses everything | same |
| B away, O is A | wait or `Unavailable` | in doubt |
| C (third node) away | go on; its copy falls behind | same |
| A away | `Unavailable` on every node | in doubt |
| Authority changes | `Unavailable` until the new one is READY | `IO`; nothing is carried over |
| The daemon restarts | `Unavailable` until a new authority names the new incarnation | gone with the process, in doubt |

On main a session that ends revokes the origin until the next install, and an
idle session ends after 30 s: writes then stay refused, and one in flight can end in
doubt (seen in a test). Task 1d5 lets the origin return if nothing is in doubt.

**One lost origin stops all writers.** A slot whose origin went away after the grant
stays open at A, and one slot is open at a time. Writes on every node then wait, and
end in doubt, until a new authority. Reads go on.

**A restart loses sight of the data.** Each lifetime needs a new authority and
starts from an empty baseline (RC21). Acknowledged writes are in the journals,
but no daemon shows them. Until slice 6 this path is for disposable data only.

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

## The glue of slice 1, file by file

1. `normalnode/client_intent.go`: **G-09** for class 2 documents, both ways in one
   place: command to intent at O, intent to command at A. O compares the grant with
   its request byte for byte, so the intent must be exactly the planner's.
2. `normalnode/client.go`, `client_calls.go`: the `fsapi.Filesystem` of a node. It picks IDs, submits,
   waits, and gives the three answers above.
3. `normalnode/client_replies.go`: A's REQUEST and READ replies from the carrier's
   `Observe` to the waiting call; a closed session wakes every waiter. A reply
   must not cancel a Send: that closes the connection.
4. `normalnode/client_plan.go`: a WRITE without a handle opens and releases one
   inside its own planning observation, as A's read server does for READ.
5. `replication/origin/outcome.go`: the granted attributes and the cut of a replied
   operation.
6. `daemoncli/clientio.go`: the key, the trust delegate, the start.

Changes in existing files:

- `sequencer/machine.go`: a candidate the view has no room for (`NoSpace`) is denied.
  Today it stays at the head for ever.
- `normalnode/closure.go`: with the key A's memory role holds three acceptances per
  claim of the view. With 64 it was full at mutation 22, after the grant.
- `normalnode/empty_baseline.go`: with the key the root's ID comes from the
  authority's hash. Today it is random and only A knows it.
- `daemoncli/replserve.go`: with the key the permission view's ID is common to the
  cluster. Today it is random per node, and A refuses a read that names another.
- the link test of `sequencer`: `normalnode`, and nothing else, may import `allorigin`.

## Without takeover (task ad5)

The core cannot promise that a volume goes on, or that its data is served again,
when **A is lost**, when **B is lost and A wants to write**, or after **any restart
of A or B**. "No timeout establishes fencing", so no daemon may choose a new A by
itself. The daemon then fails closed: no session with A means no grant, no
certificate and no PUBLISHED, so O cannot reply; a call in flight ends with `IO`,
a new one with `Unavailable`. There is no local mode. The operator installs a new
authority, until slice 6 over an empty volume.

Accepted by the contract, with or without takeover: O's disk **and** A's memory
lost together, before delivery, lose an acknowledged write.

## Slices

| # | Content | Proof |
|---|---|---|
| 1 | O is not A. CREATE, WRITE and reads by object ID through `fsapi.Filesystem`; the key; no mount, no listener | one of three daemons writes; the reply follows the rule; both others hold the frames after a stop |
| 2 | The other mutations, READDIR with kind and revision; the return of the origin (1d5); room given back after a denial | every operation; session loss at every step |
| 3 | O is A: loopback and the memory role on B | the same tests on A; B away |
| 4 | BARRIER and CANCEL on the carrier: `Sync` | fsync covers other origins' writes; a gated origin fails it |
| 5 | Handles and references for the NFS front end; its domain closes before the authority goes | `nfs-serve` on loopback with a kernel client |
| 6 | A committed store instead of the empty baseline; retirement; restart (with ad5) | acknowledged data is served after a restart |
| 7 | FUSE with the positive view barrier (G-08) | two mounts, no stale read |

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
| The controlled runtime with `all_origin` | stays (9p is frozen) |
| Mounted domains in `allorigin` and `verify` (G-08) | slice 7; public class 1 documents stay refused |

## Defaults taken

- Key `all_origin_client_io`, only with `all_origin_retention` (the copies).
- Slice 1 leaves out O = A: A's node refuses client calls by name.
- One mutation at a time per node; more wait in a bounded queue, then `Busy`. Each
  WRITE is checked against the file's mode: there is no handle.
- READDIR, handles, `Sync` and locks answer `Unsupported`, never a false success.
- A read waits at most 5 s for A. A write has no time limit; its session's end ends it.
- Slice 1 builds on 9b5: without it a DURABLE that overtakes its frame closes the session.
