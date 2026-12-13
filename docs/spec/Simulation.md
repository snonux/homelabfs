# Deterministic core simulation

`internal/sim` composes the actual `transport.Endpoint`, static cluster registry,
journal codecs, `fsservice.Service`, and `vfs.Simulator` inside one process. It is
a disposable core fixture, not the distributed replication protocol. The normal
replication/recovery state machines remain future work. The implemented
[external history oracle](History-oracle.md) checks bounded serial workloads
against real local service recovery. The separate concurrent observation oracle
below checks overlapping external histories; distributed acknowledgement/receipt
scenarios still require the pending protocol engine.
Passing this fixture does not grant workload readiness, fencing, native FUSE,
WireGuard, VM, ZFS, deployment or production durability evidence.

## Controlled execution and replay

A scenario creates one `Scheduler` with finite step, pending-event and network
byte limits, and one `Network` with its recorded seed. It constructs N `Node`s
with the real admitted registry and distinct numeric addresses. `Restart`
constructs a fresh actual Endpoint. An optional `Factory` constructs real core
services using that lifetime's `Runtime.Disk`, timestamp clock and labelled
random source. `service_test.go` demonstrates a complete local-only service
fixture, real journal genesis, requests, crash and replay; it does not implement
a second filesystem.

The scenario is the single scheduling authority. It starts one core operation,
waits for an explicit named boundary, chooses delivery/lifecycle/fault commands,
and observes completion before starting another operation on the same actor.
Endpoint reader/writer goroutines may arrive in any order. Their arrival order
does not select the next simulated event, consume a shared random stream, assign
trace sequence numbers or advance virtual time. `Step(ctx, key)` waits for the
exact requested event. It never interprets an empty queue as quiescence.

For example, the first real control handshake has these packet keys:

```
conn/1/0/write/1   # dialer HELLO
conn/1/1/write/1   # listener HELLO
conn/1/1/write/2   # listener HELLO_OK
conn/1/0/write/2   # dialer confirmation
conn/1/1/write/3   # listener final confirmation
```

`Await(ctx, key)` observes an enqueued packet without delivering it. `Pending`
after a completed Step reports a synchronous retry of that same packet. An
explicit `Advance` drives time without delivery. `Network.AwaitRead` observes a
core reader parked after installing its socket deadline, with no readable bytes
or reset and an unsignaled current wait generation. Data, deadline and clock
wakes invalidate the old park before it can be reused; `Clock.AwaitTimer`
observes an armed transport handoff/backoff timer of the exact requested remaining
duration, excluding handshake/dial context timers. Use those boundaries before
advancing a timeout. A delivery jump that would cross an armed transport timer
or socket deadline is rejected: explicitly Advance and observe expiration first,
then choose whether to deliver the stale packet. This avoids a race between Go
worker teardown and packet arrival at the expiry instant. No sleeps, goroutine
polling, real-time quiet periods or implicit auto-run loop select a schedule.

The context passed to Step/Await and the test's outer wall-clock timeout are
safety bounds for an invalid script, not simulated elapsed time. Such an await
failure poisons the scheduler. There is no determinism claim for unrestricted
concurrent scenario commands, concurrent direct service calls, concurrent Dial
allocation, or scripts that advance time before the intended wait is armed.
Factories must create their roots serially and install bounded, cancellable
hooks; all service workers belong to the returned closer. Independent components
receive independent labelled deterministic random readers. Production transport
continues to default to wall time and cryptographic randomness.

The trace contains seed-selected packet attempts/loss/duplicate suppression,
chosen delivery order, elapsed virtual time, directed link changes, node
lifetimes, controlled calls and failpoint controls. `Trace` returns an owned
copy. Scenario inputs and seed must be retained alongside this trace; the trace
is evidence of the selected execution, not an automatically executable program
or a success/retention oracle. Repeating an identical script/seed reproduces the
trace even with deliberate goroutine yield perturbations.

## Network abstraction

`Network` implements the existing transport `Network` with ordinary `net.Conn`
and exact numeric local/remote addresses. Real framing, greeting negotiation,
cluster/revision checks, session/incarnation pins, authorization and connection
classes still execute in transport. Missing protocol authorization continues to
deny stream messages. The tests' permissive fixture authorizer creates no
normal protocol authority.

Each connection is a reliable ordered byte stream. A framing write is one
packet abstraction with a stable connection/direction/write ordinal. Loss,
delay, jitter and packet duplication are sampled from that identity plus the
seed and attempt number. Directed partitions affect only the selected link.
Lost packets retry with finite attempts; a duplicate packet is suppressed below
the stream. Different connections can be delivered in any chosen order. Writes
on one connection stay in order because the transport has one framing writer
and each network write completes only after delivery. TCP congestion windows,
real packet segmentation and performance are outside this model. Packet
reordering here means scheduling across independent streams/retransmissions;
it does not inject application-level journal gaps or replay. Later protocol
scenarios must inject application message duplication/reordering explicitly at
that layer, preserving the actual codecs and acceptance checks.

Socket read/write deadlines, handshake/dial contexts, dispatch handoff expiry
and reconnect backoff all use the virtual clock. Due timers fire in deadline
then registration order. A context's first terminal cause remains fixed after
parent cancellation, explicit cancellation or deadline expiry; its cancellation
also propagates to ordinary context children. Local OS `TCP` callers retain
real-time defaults.

## Crash, history and pause

Every actor uses its own persistent VFS roots. Restart durably writes a fresh
synthetic incarnation to a private simulated control root before opening its
Endpoint. This models persistence ordering and lifetime identity, not the OS
lock/admission proof in `cluster.Start`/`normalnode.Start`. Normal startup is not
replaced or generalized. A factory must preserve historical journal creator IDs
and authority; a new transport incarnation does not rewrite source records.
The local validation fixture labels its source explicitly and supplies no normal
commit policy.

Crash first closes a generation fence on **all** old filesystem facades. No old
worker can reopen a root after the crash or finish a new disk operation across
that fence. Each root then executes the real VFS crash-recovery policy in sorted
root-name order. Failpoint blocks are released, local transport/services drain,
and their volatile instances are dropped. A new factory gets fresh facades and
reconstruction workspaces. Failed disk state and pending packets remain
available for inspection; no production files or OS disks are involved.

A local socket close queues `conn/<id>/<side>/reset`; the surviving peer learns
that loss only when the scenario steps this event. Already queued outgoing
bytes can arrive before that reset, even after their sender crashes and its
Send fails. Already delivered frames in a surviving receiver remain there.
Crash does not call a surviving Endpoint's revoke/incarnation reconciliation
API, clear its protocol memory, or assert that it observed remote RAM loss.
Restart does not automatically install a new expected peer incarnation.

`TestHistoricalACKSurvivesUnobservedPeerRAMLoss` carries exact actual journal
bytes in a real authenticated RECEIPT envelope. It exercises crash before ACK
delivery, and peer RAM loss after receipt but before a labelled client-reply
oracle boundary. The envelope and journal retain their original incarnation and
authority. These are executable fault schedules for a future replication oracle,
not an implementation or validation of receipt semantics or a successful normal
client write. A historical receipt cannot prove instantaneous physical remote
memory retention. In particular, this fixture does not inherit the TLA model's
observed-restart abstraction that synchronously clears an owner's knowledge in
the same step as its peer RAM loss.

Pause is defined only at controlled actor boundaries. `Pause` requires no active
`Call`; an in-flight call requires `PauseAt` on a simulator-owned, reached,
unreleased Block failpoint with exactly one live waiter in that current Call
scope. Historical Triggered/Hits, replaced activations and canceled prior calls
cannot authorize pause. The test control holds that waiter atomically, including
deferring cancellation/release until Resume (or fenced Crash). An unsupported
in-flight pause fails without changing actor state. While paused, commands are rejected, network reads/deliveries are
gated, timer notifications freeze, and the checkpoint cannot be released.
`Resume` applies elapsed virtual deadlines before the scenario releases the
checkpoint. An actual local fsservice mutation test proves that a blocked
pre-append operation cannot reply while paused and can complete after resume.
This does not suspend arbitrary Go instructions or preempt a worker between
uncontrolled instructions. Calling a service behind the actor's back invalidates
this scheduling contract.

Failpoint controls wrap the real `failpoint.Registry`. ReturnError and Block
are supported; Crash (`os.Exit`) and wall-time Sleep actions are rejected.
Simulated crashes/time advances use the scheduler instead. Existing core hooks
must be wired at their precise real boundaries; the fixture never invents a
partner ACK or normal readiness gate where no implementation exists.

## Resource limits and verification

Scheduler admission rejects zero/unbounded configurations. Each fixture admits
at most 16 networks; each clock retains at most 65,536 active timers. Trace keys
and details are bounded to 256 and 4,096 bytes; root names to 256 bytes. A trace retains at
most its configured steps (absolute maximum 1,000,000); pending events are at
most 65,536 and network-owned queued plus unread bytes at most 128 MiB. Each
fixture has at most 16 actors, each with at most 16 lifetimes, 64 roots, 100,000
storage calls and 8 MiB of cumulative write/truncate extent admission (including sparse gaps). A file is at most
8 MiB. Connections are capped by the pending-event budget and listeners at 256.
A link has at most 1,000 retries with bounded delay/jitter. Limits are conservative
admission counts, not performance measurements. Exhaustion fails closed and
never removes failed resources to make a scenario pass.

Focused local verification uses `GOMAXPROCS=2 go test -race ./internal/sim
./internal/transport` and static analysis. It uses only bounded process memory;
it opens no VM, host socket, FUSE mount, production volume or remote service.
The separate lab and canary execution approval requirements remain unchanged.

## Successor all-origin protocol model

The separate [AllOrigin TLA+ model](../../spec/tla/README.md#successor-all-origin-commitment-model-dz3)
checks finite all-origin grant/choice/result/publication and source-survey graphs.
Its two frontend-domain observations and independent backing apply expose the
RAM-before-disk contract to a logical history oracle. Its delayed ACKs and
unobserved RAM loss do not assume instantaneous remote crash knowledge.
The model's abstract atomic publication, dependency bundles and positive fences
are requirements on future runtime work, not behavior implemented by
`internal/sim`, the local service fixture or the retained v1 codec goldens.

## Concurrent all-origin observation oracle (`iz3`)

The separate `CheckConcurrentHistory` interface accepts externally observed,
overlapping **same-volume** calls from distinct origin lifetimes, including an
origin outside placement. It also accepts one fixed multi-volume dependency
closure. It does not change `History`/`CheckHistory`: those retain their serial,
local-service scope and all original regression cases.

`ConcurrentTrace` version 1 is the replay format. Supply its seed, fixed recovery
generation, complete member list, independently declared initial names/home
objects, invocation attempts and actual responses, atomic read observations and
fault schedule. Use `EncodeConcurrentTrace` and `DecodeConcurrentTrace` for bounded JSON replay.
Unknown fields and trailing documents are rejected. The checked encoder rejects
invalid UTF-8 namespace/principal strings before JSON can replace bytes; the decoder
also rejects invalid UTF-8 and unpaired surrogate escapes. Those byte-path profiles
are explicitly unsupported/inconclusive, never normalized into another operation.
Valid Unicode names preserve their exact spelling, including distinct normalization
forms. Binary payloads and canonical results use lossless base64. `Clone` owns all
nested payloads. Attempts have distinct recorder IDs. Ordinary operation UUIDs or
principal/anchor/session/request-number identities may repeat across receiving
nodes/incarnations. Preserve original externally observed ordinals; an adapter
must not replace overlapping invocations with its chosen internal grant order.

A call's terminal `Returned` ordinal bounds its linearization. `WaitUntil`, a
missing response, `PENDING`, and `INDETERMINATE` do not bound effect completion.
An unknown operation can linearize after its timeout, between later reads.
`ClaimedAt` separately retains observed immutable claim evidence; `PENDING` itself
establishes such a claim by its response time. Same-ID retries compare original
semantic arguments before path resolution, retain the first captured execution
credentials and original durable origin, and return one immutable terminal result. Anchored terminal replies require exact
canonical `StableResult` bytes in addition to the independently checked semantic
projection; later receipts cannot change their decision/result bytes. Actual
certificate authority remains the adapter validator's obligation. A changed
original receives conflict. Successful writes compare their actual
returned byte count and selected offset with an independently computed prefix;
unknown writes may have committed any short prefix, the entire input, or nothing.
An actually observed protected aborted result establishes no effects, including
when a prepare failure/DECLINE rather than an observed Cancel caused it. A wait
failure alone never establishes abort. Known terminal results remain constraints
even when an earlier or later attempt is unknown.

The independent model imports FSAPI data types, not storage, apply, fsservice or
implementation decisions. It computes append offsets, overwrite/zero-fill,
truncate/extension, namespace replacement, link counts, permission checks and
metadata from the original workload and current candidate logical state. Creation
accepts a fresh allocation identity as legitimate output nondeterminism, constrains
its home/nonreuse, and computes UID, parent GID, mode/umask and directory inheritance
independently. When an unknown create's allocation is not captured anywhere, a
fresh anonymous identity represents its existence without inventing observed ID
evidence. Captured identities and original object preconditions remain explicit
allocation alternatives. It does not copy an observed afterimage into expected state.
The projection captures logical size independently of returned bytes, and covers
regular files, fixed roots, nested directories, preserved
symlink text without following links, traditional owner/group/other permissions,
supplementary groups, sticky directories, set-ID policy, immutable homes and
predeclared nonexpiring handle/snapshot pins. Timestamps, revisions, native inode
numbers, ACLs, handle acquisition/expiry and symlink traversal are outside it.

Application `Transaction=true` rename/link crosses volume views atomically;
ordinary cross-mount operations return cross-volume failure. Directory moves
preserve descendant/home IDs, logical parent and both parent link counts.
Foreign aliases share one object's bytes and metadata; unlink preserves a pinned
zero-link home object. Every member/root/home must belong to the declared closure.
A diagnostic whole-closure snapshot compares all names/objects in one atomic
cut, rather than accepting different participant installations independently.
Ordinary POSIX adapters instead record one `ConcurrentRead.Probe` per actual
read, getattr, lookup, access or readdir syscall. Each has its own invocation/return
interval and explicit `ConcurrentFields` selection: uncaptured fields are absent,
not interpreted as zero. Reads compare their actual returned byte range, short
reads and EOF; getattr can capture only size/mode/UID/GID/link count or the other
listed stable fields. Access uses fresh committed permissions and supplementary
groups. Predeclared pinned descriptors can retain previously granted access after
chmod. A readdir captures one complete immediate entry list. These granular calls
may legitimately straddle publication, without requiring a cross-volume snapshot.
`CutKnown=true` additionally compares its ordered successful effect identities.
`CutKnown=false` explicitly omits cut evidence; omission never means genesis.
This oracle cut is a semantic effect history, **not** a normal-format certificate,
source vector, authority validator or proof of journal commitment. Adapters retain
and validate those actual certificates/source obligations separately.

Each granular observation represents one actual syscall/captured response. A whole
closure `View` is optional and requires an externally established coherent cut; it
is not legitimate to stitch separate concurrent syscalls into such a snapshot.
A read cannot claim both forms. Thus ordinary adapters can use data-range/stat/
access probes directly, while a diagnostic snapshot adapter has the stronger
coherent-capture obligation. Owner backing disk/apply may
remain at the declared baseline while successful observations reflect committed
RAM; no backing projection is used as expected truth. With only an unknown
invocation and an overlapping read, selected completion and premature candidate
exposure can be observationally indistinguishable. The candidate negative
therefore uses a genuine externally observed later abort, which cannot coexist
with an earlier read of its effect. Internal stage labels are not expected truth.

Owner/source loss, retained-memory loss and handoff records preserve the external
schedule. They never erase known outcomes or change the baseline. Missing required
history can yield an unavailable read with a reason and no fabricated snapshot;
this does not excuse a stale successful read before or after it. The accepted
origin-storage plus required-memory durability gap is not permission to invent
absence. Authorized loss recovery into another generation is deliberately
unsupported within one trace: retain the old trace and authorization, and start
a separate explicitly scoped generation/baseline. An ordinary crash/handoff cannot
silently obtain that exception. These are observation checks, not an implementation
or proof of source surveys, actual RAM retention, fencing or takeover activation.

The search explores legal interval orders, deduplicated claims, successful effects,
short-write choices and optional unknown completions. It admits sixteen attempts,
sixteen reads, eight closure members, thirty-two diagnostic faults, 256 names/home
objects, 4 KiB per write input, 8 MiB per file/view, 64 MiB captured binary data
per trace and a separate 128 MiB encoded-evidence cap. This supports a 4 MiB
canary baseline plus its observations; the encoded cap is not confused with raw
file size. The caller must select
1..1,000,000 search states and a cancellable context. `PASS` requires one **complete**
linearization satisfying every result/read. `FAIL` requires exhaustive rejection;
invalid/unsupported evidence, cancellation and resource exhaustion return
`INCONCLUSIVE`. A consistent partial prefix can never pass after a cutoff. This
existential finite-history check is not a liveness, durability or arbitrary-bound
proof.

`GenerateConcurrentPlan` reproducibly chooses conflicting operations on the same
predeclared file across at least two origins, using its own labelled random stream.
It generates **inputs only**. A real adapter must start the attempts before
releasing its controlled grant boundary, then capture real call/read evidence.
There is no new fake distributed executor. Replay reduced failures from their
retained trace/workload. `MinimizeConcurrentTrace` with a fresh-execution callback
can delete calls and reads, accepting only complete oracle failures from the
reproduced evidence. Invalid scripts/inconclusive runs do not qualify. Offline
mode removes only read observations: deleting writes while retaining their
observed bytes would manufacture smaller counterexamples. Baselines, seed and
fault evidence remain retained and are checked against fresh reproduction inputs;
a callback changing those inputs or unrelated call/probe identities cannot qualify.
Reduction is bounded to 128 attempts, without a
global-minimality claim.

The focused oracle target is `go test ./internal/sim -run '^TestConcurrent'`.
Hand-built positive/nearby negative histories exercise both append orders,
conflicting offsets, overwritten/short writes, truncate/extension, rename/chmod,
authorization at the ordered cut, cross-origin exact retries, known claims after
timeouts, later-aborted candidate exposure, closure/alias/home consistency,
owner-RAM-before-disk observations and unavailable-versus-stale loss/handoff reads.
The actual partial-probe profile starts with a 4 MiB declared file, overwrites its
tail, checks independent range-read/stat/access responses, serializes more than
4 MiB of encoded evidence and replays it through the checker. Nearby controls
reject stale bytes, wrong captured size/offset and stale permission success.
Additional controls reject altered anchored result bytes, lossy JSON namespaces,
invalid captured-field masks and unrelated minimization reproductions.
These tests test the actual oracle, not a distributed executor. They cannot be
relabeled as actual normal commit/lost-network-reply/failover/kernel evidence.
The pending runtime adapters for `hr3`, `br3`, `jr3`, `cw3` and `ov3` must supply
that evidence through this interface while keeping their own deployment gates.

## Takeover fault scenarios F01, F02, F04 (RC01)

Status: scenario definitions, task `dz4` (RC01), 2026-12-12, revised after
review round 1 (counter floor in F02, join variant F01-J, fence request
withdrawal in F04). Decided 2026-12-12 under the owner's delegation; the owner may
override. **Implemented by RC08** (task `qz4`) in `internal/replication/simtest`
(`fence.go`, `trace_fence_test.go`) on the close/serving gate machine
`internal/recovery/fence`, over the eight R09 seeds; RC07 supplies the promise
store. The harness glue (simulated broker, `LEADER_LOST` on the harness grant
reader, a successor modelled as a copy of A's committed view, direct-store gate
check) is listed in the
[RC08 implementation notes](Takeover.md#rc08-implementation-notes). The rules
they check are the [RC01 addendum](Takeover.md#promise-persistence-and-positive-domain-close-addendum-rc01)
(P1–P7). These are simulator scenarios only: the "fence" below is a simulated
execution stop with a simulated attestation, not `native-vm-stop-v1`, and
passing them is no lab evidence for the matching
[integration rows](../Integration-tests.md#integration-test-matrix). The native
lab runs belong to W4.

**Common setup.** The R09 world: five `sim.Node`s A (sequencer), B (owner
partner), C (origin in R), D and E (origins outside R), on the seeded bus with
crashable disks, authority `Auth1` installed. The coord memory backend holds
the allocation and activation registration. Each node owns one simulated
frontend view domain (its local client). The workload is the R09 conflicting
same-file plan, with owner reads at A. Every run records a `ConcurrentTrace`
and is checked with `CheckConcurrentHistory`. Each scenario runs over at least
8 seeds; a failing seed keeps its trace and failed disks. A **gate check** is a
direct assertion on the gate machine (not the oracle): the successor's serving
gate is closed, the close records it holds, and the wait reason.

Successor pair in all three: A' = B, B' = C, with promise `P2` greater than
`Auth1`'s lineage under P2's order. The R09 world has one closure, so each
scenario has one predecessor authority and one promise; its allocation uses
the common counters of P1a (all member grants at `P2`'s epoch and term).

### F01: old A partitioned with its process alive

| Step | Action | Assertion |
| --- | --- | --- |
| 1 | Run the workload to a quiescent point; record returned results. | Oracle PASS on the prefix. |
| 2 | Drop every bus link to and from A (both directions). A, its RAM and its local client keep running. | — |
| 3 | A's client issues an owner-origin write and owner reads. | The write cannot complete without B (pending or indeterminate, never success). Reads before any transfer may succeed from A's committed view. |
| 4 | The controller allocates attempt `P2` by CAS and enters `CLOSING`. B, C, D and E persist `P2` and reply `CLOSED(P2)`. | Each floor file is synced before its reply (P6). A's grant gate and view domain have no close record. |
| 5 | Run many bus steps and advance virtual time past every TTL. | Gate check: closed, `WAITING(exclusion)` naming A's domains. Oracle PASS. |
| 6 | Heal the partition briefly; A sends grants and acceptances under `Auth1`. | B, C, D and E refuse COMMIT, acceptance and receipt under `Auth1` (floor `P2`); no write completes. Drop the links again. |
| 7 | Inject the simulated fence: crash A as an execution stop and record a verified attestation covering A's grant gate and view domain. | Close records exist for every inventory domain, of method `FENCED` for A. |
| 8 | Restart A as a new incarnation, recovery-only; it reports from its intact disk. Survey, select, materialize on A'/B', install, open the gate. | Gate opens only now. A's new incarnation holds no rights (P5). |
| 9 | Run more workload at the successor and the other origins. | Oracle PASS on the whole trace; no read after step 8 returns pre-transfer state. |

**Join variant (F01-J).** RC08 adds a second closure `Auth1b` (one more
volume, same five nodes, sequencer B and partner C) and one transition that joins
both. Step 4 then issues `P2a` for `Auth1` and `P2b` for `Auth1b`, with one
`Transition`, the same counters and different `PredecessorAuthority` (P1b).
Assertions: every node writes `P2a` for `Auth1`'s volumes and `P2b` for
`Auth1b`'s; the gate stays closed until every domain of both predecessors
has a close record for its own promise; the recovery graph passes G-P1 to
G-P5. Negative **join-half-closed**: only `P2a` is issued; the gate check must
flag `Auth1b`'s unclosed domains, and an `Auth1b` acceptance accepted after
the gate opens must be flagged.

Negative histories (each must be refuted):

- **skip-fence:** step 7 omitted, gate forced open. A's live client reads
  after the successor's first committed write. The oracle must FAIL (stale
  read after transfer).
- **ack-without-persist:** a participant replies `CLOSED(P2)` before its floor
  is synced, then crashes and restarts. Its restarted floor is below `P2`; the
  gate check must refuse its close record (no synced floor matches), and an old
  `Auth1` acceptance it then emits must be refused.

### F02: pause, then replay of old messages and old descriptors

| Step | Action | Assertion |
| --- | --- | --- |
| 1 | Run the workload. A's client opens a file and keeps the descriptor; it reads once so the view domain holds cached data. | Oracle PASS. |
| 2 | A issues grant `g` to D; hold that message on the bus. Hold A's latest acceptances to C as well. | — |
| 3 | Pause A at a simulator-owned Block failpoint inside an owner read (`PauseAt`). | — |
| 4 | Allocate `P2`; B, C, D and E persist it and reply `CLOSED(P2)`. Request the fence for A; the simulated stop returns UNKNOWN (paused guest does not stop). Advance virtual time past every TTL. | Gate check: closed, `WAITING(exclusion)`. Elapsed time and TTL expiry are not a close. |
| 5 | The simulated stop now completes with a verified attestation. Finish the transition to A'/B' and open the gate. | — |
| 6 | Release the held messages, deliver each twice, and also replay `Auth1`'s installed-authority object to D and E. | D refuses COMMIT for `g` (floor `P2`). No peer accepts an `Auth1` grant, acceptance or receipt. The replayed authority object installs nothing (P5). |
| 7 | Restart A with a new incarnation. Its client uses the old descriptor. | The descriptor fails explicitly (stale handle or I/O error) and returns no data. The new incarnation is recovery-only until an installed authority names it. |
| 8 | Restore A's disk image from before step 4 (older control root, no `P2` file) and restart again. | Startup reads `GetGrant` for the volume; its counters equal `P2`'s, so A writes a counter floor `c…hfsc` with those counters (P1c, P3), not promise bytes. No `Auth1` traffic is accepted. A later close request carrying `P2` itself is accepted only after a fresh `GetGrant` still returns the same counters and configuration (P2, counter-floor row), and then writes the promise file. With etcd unreachable instead, A stays `WAITING(coordination)`. |
| 9 | Continue the workload. | Oracle PASS on the whole trace. |

Negative histories (each must be refuted):

- **resume-without-fence:** step 5 replaced by resuming A. Its paused read
  completes, and its descriptor reads after the successor's first committed
  write. The oracle must FAIL (stale read after transfer).
- **revive-incarnation:** a peer re-admits A's old incarnation on reconnect
  after step 5. The gate check must flag an accepted message from a launch not
  named by the installed authority.
- **rollback-floor:** step 8 without the etcd read (floor taken from the
  restored control root only). The gate check must flag an accepted `Auth1`
  acceptance.

### F04: coordination leader loss, then quorum loss

RC08 adds two fault states to the coord memory backend: `LEADER_LOST` (calls
fail as retryable for a bounded number of steps, then recover) and
`QUORUM_LOST` (every call fails unavailable until healed). Neither touches
storage or the bus.

| Step | Action | Assertion |
| --- | --- | --- |
| 1 | Run the workload. | Oracle PASS. |
| 2 | Enter `LEADER_LOST`, keep the workload running, then recover. | The workload continues (no per-operation etcd call). No detection record, no transition. |
| 3 | Enter `QUORUM_LOST`. Each node's background watch fails. | Each node writes `AUTHORITY_UNCERTAIN_DETECTED` with its own ordinal, gates admissions and completions, and writes `FENCE_REQUESTED`. No attempt is allocated, so the simulated broker receives no request. No `FENCE_COMPLETED` exists. |
| 4 | Clients keep issuing calls at every node. | Calls admitted after detection return unavailable or stay pending; none returns success. Oracle PASS. |
| 5 | Heal quorum. | Gate check: still gated. Nothing reopens until the G-06 check passes again. |
| 6 | The G-06 check passes with the same authority and continuous A; `GetGrant` returns counters equal to each floor; each node writes `FENCE_REQUEST_WITHDRAWN` and the controller records it. | Only then the closure reopens under `Auth1`. Detection, request and withdrawal records all remain, with distinct ordinals. Dropping the controller's withdrawal acknowledgement once keeps the gate closed until the retry is recorded. Oracle PASS. |
| 7 | Variant: partition A, allocate attempt `P2` and request A's fence through the simulated broker **before** entering `QUORUM_LOST`. During quorum loss the simulated stop of A completes under that existing allocation. | `FENCE_COMPLETED` for A is recorded separately from the detection and request records. No new allocation and no promotion happen while quorum is lost. |
| 8 | Heal quorum in the variant. | `GetGrant` returns `P2`'s counters, above `Auth1`: every node writes a counter floor and the closure cannot reopen under `Auth1`. The transition to A'/B' continues after revalidation; the gate opens only when every domain has a close record for `P2`. Oracle PASS. |

Negative histories (each must be refuted):

- **reopen-on-quorum:** the gate reopens at step 5 without the G-06 check, and
  a call completes in between. The gate check must flag the reopen without
  revalidation.
- **withdraw-skipped:** step 6 reopens without a recorded
  `FENCE_REQUEST_WITHDRAWN`. The gate check must flag it.
- **detect-as-fence:** step 7 promotes on the detection records alone, with no
  `FENCE_COMPLETED` for A. The gate check must flag a missing close record;
  with A's client still live, the oracle must also FAIL on its stale read.

### Row-to-step mapping

| Integration row | Required result (summary) | Sim steps |
| --- | --- | --- |
| F01 | Replacement activates only with fencing; old process cannot read stale data or acknowledge writes after transfer. | F01 steps 5 and 7 (fencing gates activation), 3 and 6 (no acknowledged write), 9 plus the skip-fence negative (no stale read); F01-J for a joined closure. |
| F02 | Old epoch/session cannot revive access, including descriptors and cached reads; a guest that cannot stop leaves the replacement gated; TTL/pause time is never proof. | F02 step 4 (gated, TTL no proof), 6 (old messages refused), 7 (descriptor fails), 8 (no rollback), plus the resume-without-fence, revive-incarnation and rollback-floor negatives. |
| F04 | Leader loss recovers; detection gates and requests the fence; detection and fence completion recorded separately; promotion blocked until fence and revalidation. | F04 step 2 (leader loss), 3–4 (detection gates), 5–6 (no reopen without revalidation and withdrawal), 7–8 (separate records, promotion after both), plus the reopen-on-quorum, withdraw-skipped and detect-as-fence negatives. |

## Transition crash scenario R10 (RC13)

Status: scenario definition and implementation, task `uz4` (RC13 of the
recovery split), 2026-12-12, pre-zq3. **Implemented** in
`internal/replication/simtest` (`transition.go`, `trace_transition_test.go`)
on the RC09 controller (`internal/recovery/transition`), the RC10 closure
reservation on the coord memory backend and RC11 selection. Simulator evidence
only: passing it is no lab evidence for the R10
[integration row](../Integration-tests.md#integration-test-matrix). The
harness glue (in-process participants whose evidence digests derive from
their persisted answers, origin close as a bus cut, a simulated broker stop of
the already crashed A, the survey read straight from A's ledger and the
origins' disks, the successor's view built by applying the cut's writes to the
baseline) is listed in the `transition.go` header. RC07 promises, RC08 gates,
authz installation and RC12 materialized bytes are not exercised here.

**Setup.** The R09 world with RC08's coordination policy. A workload with
interleaved origins (the origin order rotates with the seed) runs a replied
slot, a published slot whose reply is held, and a replied slot, then a last
slot left in one of the six seeded boundary classes of the
`AllOriginRecovery*` graphs (`staged`, `decline`, `pending`, `result`,
`published`, `replied`), checked against the origin's state and A's
publication. An owner read at A is recorded, then A crashes (RAM lost, disks
intact). The controller runs on B's node with its own crashable control root,
one `SEQUENCER` or `COLD` attempt for the closure's one volume, to the
successor A' = B, B' = C. Instances: `D3`, `C1`, `C2`, `I3` at B–E; `D4`, `M2`,
`I5` at B; `C3` at A (the broker) and B–E; `S1` at A (its report from the
intact disk) and B–E, since S1 and C2 both cover each node of old S
(`Authority.Admitted` = A–E); `S2`, `M4`, `I2`, `V1` at B and C; `M3` at C
(38 instances).

**Runs.** (1) Every class over the eight seeds without a crash, for both
triggers. (2) A crash at each of the 104 controller failpoints, for both
triggers: control root crashed, attempt loaded under a new controller launch,
run to `SERVING`. (3) A crash at each of the 76 participant failpoints, for
both triggers. (4) A torn last record (file and directory entry synced, body
torn) at the first step of each phase (`D1`, `C1`, `S1`, `L1`, `M1`, `I1`, `V1`)
must fail closed. (5) Until the controller implements RC02b (`I6`–`I10`),
`PARTNER` stays at `WAITING(partner-steps)`; the RC02b withdrawal of that hold
in Takeover.md is not yet implemented, and `PARTNER` crash coverage is still
owed.

**Oracle at every run.** `CheckConcurrentHistory` passes on the whole trace
(the owner read before the crash, an unavailable read at B at every restart and
before serving, the successor's reads); exactly one D2 reservation, one I4
`Activate` call that coordination commits, one simulated stop and one opening of service at B (and that only
with this attempt's activation in coordination); no participant persists one
idempotency key twice; no lost history (a slot whose origin holds a durable
COMMIT is committed in the cut, every other slot is `NO_EFFECT`, every slot
appears once); at most one controller restart per injected crash and at most
`Backoff.Retries` waits per run. Negatives that must be caught: a committed last
slot missing after transfer (`published` and `replied`, oracle FAIL), the
assume-rollback participant (repeated side effect flagged), an I4 resend
that calls `Activate` without reading `activations/<volume>` (exactly one
blind resend: the second activation attempt is flagged and coordination
refuses it), B opening service without this attempt's activation (flagged),
and evidence whose participant answer is missing (never verifies).

**Limits of the oracle.** The successor's view and the no-lost-history check
are both derived from the harness's own RC11 selection over the survey, not
from bytes the controller produced: the oracle shows the RC11 cut is right
and that the controller opens service only after activation, but a
controller completing `L2`/`M2` with a wrong cut digest would not be caught
here. The workload's slots come from rotating origins but run one after
another; no two origins have slots in flight at the same time.

Decisions (each **decided 2026-12-12 under the owner's delegation; the owner
may override**):

- **One in-flight class per run.** A holds one outstanding slot and grants no
  later slot until the earlier one's result is protected, so a single A crash
  cannot leave unresolved slots of all six classes at once. Each run leaves
  its last slot in one class; earlier slots are replied or published with the
  reply lost; all six classes appear across the runs, as in the six seeded
  graphs. Selection classifies with publication and reply as No (RC11), so
  `published` and `replied` resolve as committed like `result`.
- **Participant failpoint names.** The two participant failpoints are named
  per instance, `<ID>.participant-after-persist/<node>` and
  `<ID>.participant-after-ack/<node>`. After-persist loses the reply (the
  controller resends the identical request without restarting); after-ack
  delivers the acknowledgement, then the participant's RAM is lost (only its
  synced answer survives for re-verification).
- **Point × class coverage.** Failpoint `i` runs class `i mod 6` on seed
  `i mod 8`, so every class and every seed meets many points; the full
  product (failpoints × classes × seeds) is not run.
- **Bounded restarts.** "Bounded" is exactly one controller restart per
  injected controller crash, none per participant crash, and at most
  `Backoff.Retries` backoff waits per run.
- **Torn tail.** A torn last controller record ends the attempt there:
  `Load` fails closed (`ErrCorrupt`), nothing further is activated or served,
  and the closure stays unavailable (operator action; no automatic repair).

## Promotion scenarios R01, R04, R06 (RC14)

Status: scenario definition and implementation, task `vz4` (RC14 of the
recovery split), 2026-12-12, pre-zq3. **Implemented** in
`internal/replication/simtest/trace_promotion_test.go` on
`internal/recovery/promotion`, RC11 selection, `delivery.Derive` and, for the
crash path, the RC13 controller harness. Simulator evidence only: passing it
is no lab evidence for the R01, R04 or R06
[integration rows](../Integration-tests.md#integration-test-matrix). The
decisions it implements are in
[Takeover](Takeover.md#rc14-promotion-decisions).

**Glue.** As in RC13, the survey reads A's synced ledger and each live
origin's durable frames directly, and A's own sealed report names a
recovery-only launch of A's node. `M2`/`M3` and every catch-up write the
planned frames to a per-node crashable copy store; a receipt is read back
after a crash of that store, so an unsynced copy is never durable, and an
origin's own stream counts from its origin disk. The successor's view is the
baseline with the cut's committed writes applied. The simtest memory
recipients each follow one chain of slots from the baseline (B owner slots
only, A W slots only), so one world runs owner slots or W slots, never both.
After a partner install, the owner glue still binds M to machine B, so
owner-origin service with B' RAM is not modelled; the gate opening is.

**R01, owner-origin.** One owner write, then A crashes in one of three
classes: after its durable COMMIT with B's CHOICE acceptance held
(`commit-accept`), after B's RESULT acceptance is held (`result-accept`), or
after A replied (`replied`); eight seeds each. `Choose` must pick the former B
(intact RAM) as A' over C, whose coverage is longer, and C as B'. `PlanTail`
merges A's disk with B's acceptances and the A frames they name. B''s first
copy is not synced and crashes: `TailPersisted` and `Serve` refuse, and a read
at B is unavailable. After the resend both receipts cover the plan; the
successor's read at B shows the owner write; no lost history.

**R01, remote W.** RC13 classes `pending` and `result` on eight seeds: B
holds no frame and no acceptance for W's slots, `Choose` gives (B, C), and the
real controller runs to `SERVING` with the RC13 oracle (`served`).

**R04.** Every RC13 class on eight seeds, A crashed. A preference for D
(outside R) or A (replaced) is refused; a preference for C gives A' = C,
B' = B. Reads at C stay unavailable while C holds only its own stream, after
a partial fetch, while B' lacks the graph and before C applied the cut; each
step is checked against the reason `Serve` gives. Fetch plans come from the
survey sources and `delivery.Derive` (no checkpoint: everything foreign is
fetched). Then the successor reads at C; RC13's cut and the no-lost-history
check agree.

**R06.** Per seed, three closures on three VMs with A on different VMs; VM 0
fails. `Assess` must give closure 1 the crash path, closure 2 delivery only
and closure 3 the partner profile. Each closure is its own world (a simtest
world is one closure) and loses the machine with that VM's role: closure 1
runs the RC13 controller (class `result`) to `SERVING`; closure 2 loses C
and its D and E writes keep completing while `Derive` keeps C's obligations
owed; closure 3 loses B twice, once after a published W slot (owner-origin
requests queue, D and E writes complete) and once behind an owner head slot
whose RESULT acceptance died with B (`HeadOwnerResult`: every grant queues).
`Choose` picks B' = C without A and the revoked launch, C catches up through
`PlanFetch`, the old launch and (behind the unretained head) a B' without the
head are refused, and only the install opens the gate.

**Oracle at every run.** `CheckConcurrentHistory` passes on the whole trace,
including the unavailable reads and the queued calls (pending, never
replied). Negatives that must be caught: an acknowledged owner write missing
from the successor's view (R01 `replied`, oracle FAIL) and a lagging A'
serving only its own state (R04, oracle FAIL); the package tests cover the
refusals (ineligible or refused preference, foreign or conflicting tail,
short receipts, missing fetch source, gate order).

**Limits.** Owner and W slots never interleave in one world (glue above), so
the R06 crash closure carries no owner slot and the replica closure no owner
write. The three closures share no machine state: the "one VM" is the
`Assess` input, not a shared fault. Owner-origin service after the partner
install, the `PARTNER` controller steps `I6`–`I10` and `V1`'s publication of
an unretained head are not exercised.

## Returning former owner scenario R07 (RC15)

Status: scenario definition and implementation, task `wz4` (RC15 of the
recovery split), 2026-12-12, pre-zq3. **Implemented** in
`internal/replication/simtest/trace_rejoin_test.go` on the RC13 harness, the
real `internal/recovery/rejoin` machine, `segment.QuarantineOriginSuffix`, the
R15 receiver and the R16 sender. Simulator evidence only, no lab evidence for
the R07 [integration row](../Integration-tests.md#integration-test-matrix).
Glue: the manifest view is the harness's own RC11 selection over the survey;
the senders reach A's receiver by direct calls; the successor serves through
the RC13 glue. **Limitation:** catch-up covers the predecessor history only,
under the predecessor binding `HistoryBinding` derives from the successor
attempt's predecessor hashes. The successor writes nothing after activation,
and a receiver bound to the successor refuses predecessor-epoch streams (run
4), so "catch-up from current authority" for successor-configuration streams
and post-activation writes is not exercised; W1 closes it.

**Setup.** The R10 world for one seeded class runs one `SEQUENCER` attempt to
`SERVING` (A' = B, B' = C) with the full R10 oracle. The former A restarts in
a new launch, finds the successor's activation in coordination and enters
`RECOVERING`. In the torn variant a half frame at the next position of A's
old stream (file and directory synced) stands for a crash inside an append.

**Runs.** (1) Every class over the eight seeds: classify A's old ledger
stream, refuse failback, preserve, catch up, refuse failback again, admit A
as B' only after catch-up. `staged` must leave a divergent complete suffix
(A's PREPARED acceptance of the slot resolved NO_EFFECT by closed absence);
every other class, `decline` included, keeps every frame. (2) Torn variant for
`staged`, `pending` and `replied` over four seeds: the torn frame is divergent
(no retained assertion reaches it) and is preserved too. (3) Negative: the
torn variant with a retained assertion that reaches the torn frame is
`CONFLICT`: the rejoin quarantines, moves nothing, never catches up and
cannot be B'. (4) Successor binding: a receiver bound to the successor
authority refuses A's old stream as its own, and with an own stream at the
successor's epoch refuses the predecessor-epoch origin frames; the successor
authority is refused as the predecessor binding in every run.

**Oracle at every run.** Per frame: a selected grant and evidence of a slot
resolved by an adopted COMMIT or DECLINE are `REQUIRED_SOURCE`, evidence of a
closed-absence slot is `DIVERGENT_SUFFIX`; the evidence files hold the exact
original bytes and the stream holds exactly the kept prefix; after catch-up A's
copy of every origin stream holds the origin's whole durable stream with a
matching durable checkpoint, and every frame after the kept prefix is a
checkpoint created by the new launch (never a divergent frame concatenated
back); A records an unavailable read at every state and never serves;
`Eligible(A)`, a pair naming A as A' and `CheckPair` are refused and
coordination still holds the successor's single activation; the successor
still serves, no lost history, and `CheckConcurrentHistory` passes on the
whole trace.

## Full-cluster restart scenario R09 (RC16)

Status: scenario implementation, task `xz4` (RC16 of the recovery split),
2026-12-12, pre-zq3. **Implemented** in `internal/replication/simtest`
(`fullrestart.go`, `trace_fullrestart_test.go`). It runs the RC16 survey
(`internal/recovery/fullrestart` over RC11 selection) and the RC04 evidence
report (`internal/recovery/evidence`, `internal/admin/evidence_codec.go`).
The step list is
[Takeover.md "R08 and R09 simulation step lists"](Takeover.md#r08-and-r09-simulation-step-lists).
This is simulator evidence only. Passing it is no lab evidence for the R09
[integration row](../Integration-tests.md#integration-test-matrix).

**Setup.** The RC13 world and workload: interleaved origins C, D and E, with
the last slot left in one of the six boundary classes. Before the crash, the
RC13 survey's cut digest and each call's committed state are recorded. Then
all five nodes crash at once (RAM lost, disks intact). The sim host reboots,
which changes the sim broker's host boot ID. Each node restarts once, in an
order that rotates across the 48 worlds (6 classes × 8 seeds), and its
intact disk is read into one contribution: A's durable ledger (grants,
frontier, coverage) and sealed report, or an origin's durable choices,
results, coverage and sealed report. The sim broker enrolls all five nodes
and records every launch with its host boot ID.

**Runs.** (1) All 120 restart orders on fresh surveys. After every boot but
the last, the closure must be `RECOVERING` with `missing-report`, and every
booted node must be `RECOVERING`. Along the first order, B's reads are
recorded as unavailable. After the last boot, the closure must be
`SELECTED` without approval, with one cut digest across all orders that
equals the RC13 survey's digest. D must hold a durable COMMIT that no other
disk holds. (2) Delayed A: B–E boot, the bound elapses, and the closure is
`BLOCKED` with `missing-report`, `issued_through` `null` and
`unknown_outcomes` true. A's return then selects the same cut. (3) The
guard registry is restored from an older copy: with every report present,
the closure is `BLOCKED` with `exclusion-unproven` and all five launches
are unexcluded. (4) D never returns: the closure is `BLOCKED` with
`missing-report`, and the report decodes under
`homelabfs.recovery-evidence/1` with D `MISSING` and `unknown_outcomes` true.
(5) Negative: serving from the first two nodes up (A and B, with every
unreported slot `NO_EFFECT`) loses acknowledged writes. The preservation
check catches it, and the survey does not select from those two nodes.

**Oracle.** `CheckConcurrentHistory` passes on the whole trace: the owner read
before the crash, the unavailable reads while the survey runs, and B's
successor read of the baseline plus the selected cut. Every call must appear
in the cut exactly once, committed exactly when its origin had durably
committed it before the crash. That keeps every acknowledged write.

The `fullrestart` package's own tests run the two-closure case (A = N0 and
A = N1, S = {N0, N1, N2, W}, R = {N0, N1, N2}) on pure fixtures over all 24
restart orders. They also cover the delayed owner, the restored registry,
W missing, W replaced by an accepted equivalent (still `uncertain-result`,
because an equivalent never proves absence), the first two nodes up, a
contradiction, and each exclusion route with its negatives.

Decisions (each **decided 2026-12-12 under the owner's delegation; the owner
may override**):

- **World mapping.** N0 = A, N1 = B and N2 = C form R. W = D is the outside
  origin, and E is a second outside origin, so S has five members and all
  5! = 120 orders run, a superset of the spec's 24. The simtest world has
  one closure. The second closure (A = N1) runs only on the pure
  `fullrestart` fixtures.
- **Boundary classes.** One class is seeded per world, as in RC13: A grants
  no later slot until the earlier one's result is protected. The 48 worlds
  cover all six classes.
- **Replayed boots.** A node's contribution depends only on its own intact
  disk. So each world restarts its nodes physically once, in a rotating
  order, and replays the boots in all 120 orders into fresh coordinators.
- **Reports.** Sealed reports are built from the durable frames as in the
  RC13 survey (harness glue): `COMPLETE` when the origin chose anything,
  issued through its last grant on A's durable ledger. A and B issued
  nothing as origins, so they report `SEALED_EMPTY`.
- **Not rerun.** `MATERIALIZING`, `INSTALLING` and the controller belong to
  the RC13 driver. B's successor view is the baseline plus the cut, applied
  by the harness. The oracle bounds a trace to 16 reads, so gated reads are
  recorded along one order only.

## Accept-loss scenario R08 (RC17)

Status: scenario implementation, task `yz4` (RC17 of the recovery split),
2026-12-12, pre-zq3. **Implemented** in `internal/recovery/loss`
(`r08_world_test.go`, `r08_test.go`). It runs the RC16 survey
(`internal/recovery/fullrestart`) for the block and the RC17 machine for the
loss. The step list is
[Takeover.md "R08 and R09 simulation step lists"](Takeover.md#r08-and-r09-simulation-step-lists).
This is simulator evidence only, not lab evidence for the R08
[integration row](../Integration-tests.md#integration-test-matrix).

**Setup.** N0 = A, N1 = B, N2 = C, one closure and volume, S = R = {N0, N1,
N2}. Each node's pool is a real directory. K1 and K2 are owner-origin writes
on A's stream, durable on B and C; K3 is on A's disk only. A's pool is then
destroyed and the sim host reboots: the sim launch guard records every old
launch under the old host boot ID. All three nodes cold-boot into the survey
(A with an empty disk) and the survey bound elapses.

**Runs.** (1) Block: `BLOCKED` with `missing-report`, old A `MISSING`, all
three launches excluded by `host-boot-succession`, `unknown_outcomes` true
and no decided slot. With RC17's offer the report lists `WAIT` and then
`ACCEPT_LOSS` (cut serial 2, A's stream after sequence 4). 1000 re-evaluations
stay `BLOCKED` with nothing reserved, preserved or audited. (2) Negatives
before `L2`, each with no allocation, hold, preservation, promise, fence,
record, install or step-store entry: a Read-level peer and an unknown
operation (one `denied` event each); an admitted peer applying without an
approval, with an approval for another plan or for a changed plan of the same
transition, after the evidence changed, with wrong `--confirm` text, with
`--approved-run`, with a stale registry revision, with an emergency intent
before `L1`, or resuming an unknown attempt (`requested`, `rejected`). (3)
Holds after `L2`, with the reservation and `loss_hold` kept and no later
effect: an emergency intent after `L2` (held at `L3`; the hold is terminal
for the attempt, so a resume with the same plan and approval is rejected
while the emergency runs and after it ends), an etcd rollback that reissues
serial 1 against `observed_max_serial` 3 or 1 (held at `L2`, also on resume,
with no second allocation), an emergency member at an
unchanged revision (refused at `L1`), an unreadable emergency registry (waits,
then resumes), and a guard registry restored after `L3` (held at `L4` with
`exclusion-unproven` before any promise or fence, then resumes). (4) A
controller crash after the intent and after the completion of each of
`L1`–`L7`: the resumed attempt serves, allocates one generation and one
serial, removes the `loss_hold` and writes the same kind-19 bytes as an
uncrashed run. A resume after `L3` with junk bytes, another plan's approval
or a fresh approval of the same plan is rejected with nothing after `L3`. (5) The approved plan through the command: `requested` then
`applied` at `L7`; the preserved copies are byte-identical to their pre-loss
bytes and the old copies are no longer live; kind 19 on new A and B is
identical and passes `VerifyNormalLoss`; the new generation differs from the
old; K3's tag-1 ID is barred, a tag-2 ID in the new namespace is admitted, and
the same serial under another generation is barred; the new-generation view
on A and B holds K1 and K2; K3 lies in the excluded suffix and is never
aborted; old A's reappearing frames from the suffix are quarantined, and
history inside the cut is not refused.

Mapping (decided 2026-12-12 under the owner's delegation; the owner may
override): the survey runs on pure fixtures, not the RC13 simtest world, and
the materializer, recorder, installer and promise stores are harness glue
over the pool directories.

## Placement scenarios M01 and F05 (EM18)

Status: scenario definitions, task `o05` (EM18 of the emergency/membership
split, nr3 strand), 2026-12-13, pre-zq3. **Not implemented**: EM21 implements
them in `internal/recovery/placement` and
`internal/replication/simtest/trace_placement_test.go`, after the EM19 model
and the EM20 record. The rules they check are
[Takeover "Joint node and replica-set admission"](Takeover.md#joint-node-and-replica-set-admission-nr3).
Simulator scenarios only: passing them is no lab evidence for the M01 or F05
[integration rows](../Integration-tests.md#integration-test-matrix), and the
lab profiles stay unexecuted while no fourth-node fixture exists. Decided
2026-12-13 under the owner's delegation; the owner may override.

**Common setup.** Four `sim.Node`s on the seeded bus with crashable disks:
N0 = A (sequencer), N1 = B (owner partner), N2 = C (in R, also a writing
origin) and N3 = D, the **fourth node**, registered `pending`. Initially
S = R(V) = {A, B, C}. The workload mixes owner-origin writes at A, remote
writes from C and, once D is admitted, remote writes from D, with owner reads
at A. Each run covers at least 8 seeds, records one `ConcurrentTrace` and
keeps a failing seed's trace and disks. The two-volume runs add volume V2 in
the same closure with R(V2) = {A, B, C}.

**Oracle at every run.** `CheckConcurrentHistory` passes on the whole trace and
every acknowledged write appears exactly once. Per closure, at most one
controller attempt is live at any step, and coordination holds exactly one
activated authority per epoch: no grant, receipt or read is ever accepted
under two configurations. Every installed pair is in the installed R of every
closure member. D serves no read and is no recovery source before `I4`
commits; C's replica copy of V never serves a read. Every origin stream the selected
cut references (C's included, after C leaves R) stays bound in the installed
manifest with its coverage and pins.

### M01: admit D, move one replica, crash during catch-up and the switch

1. **Admission.** D pending: its origin frames, catch-up requests and pair
   proposals are refused. The admit profile installs S' = S ∪ {D}; D then
   commits a remote write (D durable plus A RAM) and its reads route to A.
   D is still refused as replica, A', B' and recovery source.
2. **Move.** Plan C→D for V. Catch-up from a pinned closure checkpoint at c0
   plus the suffix, while all three origins keep writing. After `SERVING`,
   R(V) = {A, B, D}; D's durable copy equals the selected cut through b plus
   every later slot; C's replica-role receipts are refused by authority
   mismatch; C's V bytes stay pinned until protected release; C's later
   remote writes still commit.
3. **Crash points.** One run per row of the Takeover crash table: D crashes
   mid catch-up (resume, or restart in its new incarnation); the sender
   crashes (resume from the pin); A crashes during catch-up (the attempt ends;
   the crash path selects A'/B' from {B, C} with R(V) unchanged); D restarts
   after readiness (readiness voided, re-verified); D is lost for good
   after `I6` (A stays quiesced; a superseding re-install attempt with R and
   S unchanged, naming the stuck attempt in `Supersedes` and sending `I8`
   and `I3` to A and B only, is admitted despite the live attempt and
   reopens grants only at its own `V1`); A crashes
   after `I8` and after `I3` at some nodes, before `I4` (old activation; the
   crash path supersedes and selects from the old R; the unactivated
   installed authority grants nothing); a node of S' does not answer `I3`
   (`WAITING(install)`, no activation); the `I4` outcome is lost (a
   linearizable read decides); A crashes after `I4` and before `V1` (crash
   recovery takes the new activation; A'/B' from {B, D}). Every controller
   failpoint of every step in the profile resumes to the same activated
   authority and installed bytes as an uncrashed run.
4. **Two-volume closure.** Move C→D for V only: D is in R(V), not R(V2), and
   is refused as A' or B' and as a kz3 handoff target. A second move for V2
   makes D eligible.
5. **Negatives**, each with no reservation, allocation or install: X = A;
   X = B; D pending; D already in R(V); a plan that grows R(V); a stale
   authority hash or registry revision; activation with D's copy unsynced
   (crash of the copy store, then readiness and `I4` are never reached); an empty D counted as
   a recovered replica; a manifest that drops C's origin stream (refused by
   the closure checkpoint rule E6).

### F05: races on the closure reservation with the fourth node

1. **Placement versus partner replacement.** B is lost during D's catch-up:
   the `PARTNER` attempt takes priority, the placement attempt ends before
   `I6`, B' is C (from the old R), and D is never named. Variant: B is lost
   after `I6`; the `PARTNER` attempt reserves above the placement
   reservation, supersedes it, adopts A's `quiesce` gate and reopens grants
   at its own `V1`.
   The old plan is then refused (stale authority hash); a fresh plan
   succeeds.
2. **Placement versus promotion.** A crashes after `I8` and before `I4`: the
   crash path supersedes the placement attempt with a higher promise and
   activates from the old R.
3. **Two placement plans** for the same closure (C→D for V and for V2, or two
   operators): exactly one reserves; the other is refused, never merged.
4. **Admission versus placement.** A plan naming D while D's admission attempt
   is live is refused; after admission it is accepted.
5. **Placement versus workload relocation.** A kz3 handoff request during the
   move is refused while the placement attempt is live; a handoff to D after the
   one-volume move of item M01.4 is refused.
6. **No arbitrary pair.** A and B unreachable, C and D reachable: no pair
   forms from {C, D} and the closure waits; this holds both before and after
   D is in R(V).
