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

**PARTNER setup (SN04, 2026-12-13).** The same workload, but B crashes (RAM
lost, disk intact) while A stays continuous, and the controller runs one
`PARTNER` attempt (the 23 RC02b steps) on A's node to the successor A' = A
(same launch), B' = C. Instances: `D3`, `D4`, `C2`, `M2`, `I6`, `I9` at A;
`M3`, `M4` at C (A does not rebuild); `I8`, `I10`, `I2`, `V1` at A and C;
`I3` at A, C, D and E (the lost B installs later through its own restart);
`I7` at the head slot's origin W when A has not published the head
(`staged`, `decline`, `pending`, `result`), otherwise no instance (21
instances with W). Its glue, listed in the `transition.go` header: `C2`
holds all traffic from B, `I7` takes W's sealed report by the second route
(the survey's RC11 selection then resolves the head), `L2` has no
owner-origin head to resolve (every slot is a W slot), and `V1` at A opens
service only after the C2 revocation, the I6 quiesce, the I8 promise at A
and C, the I9 seal and the I10 recovery at A and C (the RC02b serving gate as
an ordering check). Reads are taken at A.

**Runs.** (1) Every class over the eight seeds without a crash, for all
three triggers. (2) A crash at each controller failpoint, 104 for `SEQUENCER`
and `COLD` and 92 for `PARTNER`: control root crashed, attempt loaded under a
new controller launch, run to `SERVING`. (3) A crash at each participant
failpoint, 76 for `SEQUENCER` and `COLD` and 42 for `PARTNER` (an `I7` point
runs in an unpublished-head class). (4) A torn last record (file and
directory entry synced, body torn) at the first step of each phase (`D1`,
`C1`, `S1`, `L1`, `M1`, `I1`, `V1`) must fail closed. (5) Every class once
for `PARTNER`: exactly the RC02b steps run (never `C1`, `C3`, `S1`, `S2`,
`S4`, `S5`, `L1`, `I5`), and `I7` runs at W exactly for an unpublished head,
otherwise without an instance. The `WAITING(partner-steps)` hold is
withdrawn (SN04).

**Oracle at every run.** `CheckConcurrentHistory` passes on the whole trace
(the owner read before the crash, an unavailable read at B at every restart and
before serving, the successor's reads); exactly one D2 reservation, one I4
`Activate` call that coordination commits, one simulated stop (none for
`PARTNER`) and one opening of service at the successor A (and that only
with this attempt's activation in coordination, and for `PARTNER` only after
the RC02b gate effects); no participant persists one
idempotency key twice; no lost history (a slot whose origin holds a durable
COMMIT is committed in the cut, every other slot is `NO_EFFECT`, every slot
appears once); at most one controller restart per injected crash and at most
`Backoff.Retries` waits per run. Negatives that must be caught: a committed last
slot missing after transfer (`published` and `replied`, oracle FAIL), the
assume-rollback participant (repeated side effect flagged), an I4 resend
that calls `Activate` without reading `activations/<volume>` (exactly one
blind resend: the second activation attempt is flagged and coordination
refuses it), B opening service without this attempt's activation (flagged),
A opening `PARTNER` service before `I8`–`I10` (flagged), and evidence whose
participant answer is missing (never verifies).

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

**Role rotation and shared hosts (SN02).** A simtest `Host` owns the five
machines (`sim.Node`s with their crashable disks) and one bus; each closure
is a `World` on it with its own volume, authority, A, B, origins and
history, and a `Rotation` that places its roles on the host's machines.
`Rotate(k)` cycles A, B and C over the three replica machines (rotation `k`
puts A on machine `k`); D and E stay on machines 3 and 4. Rotation 0 of the
first closure is the historical single world, bit for bit: same identities,
same bus order per seed. A machine crash or restart is the host's, so it
hits every closure the machine serves, and a restart re-arms the role the
machine plays in each closure. The bus keeps one FIFO queue per (sender
machine, receiver machine, class, closure) and one seeded link choice for
all closures; faults, held messages and the delivered, refused and failed
logs belong to each closure, so a closure's fault never parks another's
traffic. Decided 2026-12-13 under the owner's delegation; the owner may
override: rotations are the three cyclic A/B/C placements (D and E are
symmetric origins outside R and are not rotated), and faults are
closure-scoped because the RC13 and fence harnesses name roles, not
machines.

**R01, owner-origin.** One owner write, then A crashes in one of three
classes: after its durable COMMIT with B's CHOICE acceptance held
(`commit-accept`), after B's RESULT acceptance is held (`result-accept`), or
after A replied (`replied`); eight seeds each in each of the three rotations
(so each replica machine is once the crashed A, the A' and the B'). `Choose` must pick the former B
(intact RAM) as A' over C, whose coverage is longer, and C as B'. `PlanTail`
merges A's disk with B's acceptances and the A frames they name. B''s first
copy is not synced and crashes: `TailPersisted` and `Serve` refuse, and a read
at B is unavailable. After the resend both receipts cover the plan; the
successor's read at B shows the owner write; no lost history.

**R01, remote W.** RC13 classes `pending` and `result` on eight seeds and
three rotations: B
holds no frame and no acceptance for W's slots, `Choose` gives (B, C), and the
real controller runs to `SERVING` with the RC13 oracle (`served`).

**R04.** Every RC13 class on eight seeds and three rotations, A crashed. A preference for D
(outside R) or A (replaced) is refused; a preference for C gives A' = C,
B' = B. Reads at C stay unavailable while C holds only its own stream, after
a partial fetch, while B' lacks the graph and before C applied the cut; each
step is checked against the reason `Serve` gives. Fetch plans come from the
survey sources and `delivery.Derive` (no checkpoint: everything foreign is
fetched). Then the successor reads at C; RC13's cut and the no-lost-history
check agree.

**R06.** One world per seed, lost VM and head variant: one host carries three
closures at rotations 0, 1 and 2, so the closures have three different A on
shared machines, disks and bus. Each replica machine is the lost VM once.
`Assess` over the closures' installed roles must give one closure the crash
path (the VM is its A), one delivery only (its C) and one the partner
profile (its B). The replica and partner closures seed their work first;
then the crash closure's RC13 harness crashes its A, the single VM fault,
which takes down that machine in all three closures. The crash closure runs
the RC13 controller (class `result`) to `SERVING`; the replica closure's D
and E writes keep completing while `Derive` keeps C's obligations owed; the
partner closure has lost B either after a published W slot (owner-origin
requests queue, D and E writes complete) or behind an owner head slot whose
RESULT acceptance died with B (`HeadOwnerResult`: every grant queues).
`Choose` picks B' = C without A and the revoked launch, C catches up through
`PlanFetch`, the old launch and (behind the unretained head) a B' without the
head are refused, and only the install opens the gate. Every closure's
history passes `CheckConcurrentHistory`.

**Oracle at every run.** `CheckConcurrentHistory` passes on the whole trace,
including the unavailable reads and the queued calls (pending, never
replied). Negatives that must be caught: an acknowledged owner write missing
from the successor's view (R01 `replied`, oracle FAIL) and a lagging A'
serving only its own state (R04, oracle FAIL); the package tests cover the
refusals (ineligible or refused preference, foreign or conflicting tail,
short receipts, missing fetch source, gate order).

**Limits.** Owner and W slots never interleave in one world (glue above), so
the R06 crash closure carries no owner slot and the replica closure no owner
write. The R06 closures share machines, disks and the bus, but each keeps its
own coordination fake and history, and the bus is not `sim.Network`.
Owner-origin service after the partner
install, the `PARTNER` controller steps `I6`–`I10` and `V1`'s publication of
an unretained head are not exercised.

write. The three closures share no machine state: the "one VM" is the
`Assess` input, not a shared fault. Owner-origin service after the partner
install and `V1`'s publication of an unretained head are not exercised; the
`PARTNER` controller steps `I6`–`I10` run only in R10 (SN04), with
in-process glue participants.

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
and post-activation writes is not exercised; W1 closes it. **W1 (`zz4`,
2026-12-17): still deferred**, recorded in
[Replication-protocol.md "W1 wiring"](Replication-protocol.md#w1-wiring-first-slice):
no successor writes after activation in the real daemon either (the serve
path refuses every REQUEST, G-09, on an empty baseline), and a transition's
install (`transition.InstallLocal`) is not routed through
`Replication.Install`, so there is no successor-configuration stream to
catch up from. It moves to the W1 slice that wires the transition install.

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

## Scenario definitions R02, R03, R05, F03 and the coverage matrix (SN01)

Status: scenario definitions, task `v05` (SN01 of the layer-3 split),
2026-12-13, pre-zq3, spec only. **Unimplemented:** SN02 generalises the
world, SN03 implements R02 and R03 (R03's backfill also needs SN04, the RC02b
`I6`–`I10` controller steps; SN03's cells and the owed ones are listed in
each section's implementation status), SN05 implements R05 (done, with the
limits under R05), SN06 implements F03 and
SN07 the random runner. Every decision marked below is **decided 2026-12-13
under the owner's delegation; the owner may override.** As with the sections
above, these are simulator scenarios: a pass is no lab evidence for the
matching [integration rows](../Integration-tests.md#integration-test-matrix),
and the native runs stay with W4.

**Common setup.** The R09 world of the [F01/F02/F04 common
setup](#takeover-fault-scenarios-f01-f02-f04-rc01): five `sim.Node`s on the
seeded bus with crashable disks, authority `Auth1`, the coord memory backend
with RC08's coordination policy, one frontend view domain per node, every run
recorded as a `ConcurrentTrace` and checked with `CheckConcurrentHistory` over
the eight seeds `{1,2,3,5,8,13,21,34}` (`simtest/helpers_test.go:15`). A
failing seed keeps its trace and failed disks. A **gate check** is a direct
assertion on a machine (gate, controller, recovery machine, `delivery.Derive`
result), not on the oracle. Two harness assertions recur:

- **No early success.** No client reply reports success for a slot unless
  the origin's COMMIT is durable on the origin and M's acceptance of it was
  received (M = B for owner-origin, M = A for a remote origin), and the slot
  is published. The harness checks this on every reply event.
- **Exactly once.** After recovery every call appears in the selected cut at
  most once, committed exactly when its origin held a durable COMMIT that the
  selection adopted; a same-ID retry adds no second effect.

### Role rotation and three-primary matrix

[Integration-tests.md:35](../Integration-tests.md#integration-test-matrix)
asks to repeat relevant cases "with every test VM in each role and with A/B/C
volumes active on different primaries". Today every world puts the sequencer
on `NodeA` and has one volume (`simtest/world.go:25-34`, `New`); only RC08's
F01-J adds a second closure, with sequencer B (`simtest/fence.go:300`).

**Rotation (decided).** Nodes `N0`–`N2` stand for the three test VMs. A
rotation ρ assigns the closure roles (A, B, C) to them cyclically, in the
labrunner's order (`labrunner/native_scenarios.go:105`):

| Rotation | A | B | C (replica in R) | D, E (origins outside R) |
| --- | --- | --- | --- | --- |
| ρ0 (default, today's world) | N0 | N1 | N2 | N3, N4 |
| ρ1 | N1 | N2 | N0 | N3, N4 |
| ρ2 | N2 | N0 | N1 | N3, N4 |

Each of `N0`–`N2` holds each of A, B and C exactly once over ρ0–ρ2. D and E
stay on `N3` and `N4`: they model origins outside placement, which have no
native VM counterpart. The other three orders of (A, B, C) add no role that
the cyclic ones lack and are not required. A family that runs "with rotation"
runs every listed class or variant on 8 seeds × 3 rotations. Existing tests
keep running at ρ0 unchanged.

**Three-primary world (decided).** One world hosts three closures, each with
one volume, sharing the five `sim.Node`s, their disks and the bus:

| Closure | A | B | C |
| --- | --- | --- | --- |
| V1 | N0 | N1 | N2 |
| V2 | N1 | N2 | N0 |
| V3 | N2 | N0 | N1 |

D and E are origins of all three. A fault on a node is one shared fault: a
crash of `N0` loses V1's A, V2's C and V3's B in the same step (RAM of all
three, one restart). Each closure must then take the path for the role it
lost (crash path, partner replacement profile, delivery only), as the R06
row requires, with no stall in a closure beyond what that role's path
implies. The oracle runs once per closure, on that closure's own
`ConcurrentTrace` (each within the oracle's 16-call and 16-read limits,
retries included); there is no cross-volume call (each volume is its own
closure).

**Concurrent same-volume cell (decided; review D5).** Rotation and the
three-primary world are **role** coverage. They put different volumes on
different primaries and say nothing about overlapping calls on one volume
([review D5](../reviews/20261030-multiwriter-review.md), line 105). A family
whose required result concerns uncertain or racing writes therefore also has
a **CC cell**: at least two origins of the same volume (two of A, B, C, D, E)
invoke conflicting calls on the same file, and every call is invoked before
any of them returns, so the trace records overlapping intervals. A's slot
serialization still picks one order; the oracle must find a
linearization within the external intervals that explains every result and
read. A CC cell runs at ρ0 on the 8 seeds. A
pass in a rotation or three-primary cell never counts for a CC cell, and the
reports list the three kinds in separate columns.

**Required cells per family (decided).**

| Family | Rotation | Three-primary | CC cell | Notes |
| --- | --- | --- | --- | --- |
| R01, R04 | yes | no | no | Ported by SN02. |
| R02 | yes | no | yes | This section. |
| R03 | yes | yes | no | In the three-primary world a restart of `N1` is V1's B, V2's A and V3's C. Only V1 is R03; V2 takes the crash path and V3 delivery only. |
| R05 | yes | no | yes | Partitioning a whole node in the three-primary world partitions another closure's A (F01), so the cell is not applicable. |
| R06 | n/a | yes | no | The three-primary world is the scenario; it replaces the three separate worlds of RC14. |
| R07, R10 | yes | no | no | R10's interleaved origins stay serial (its stated limit). |
| R08 | no | no | no | Pure fixtures (RC17). |
| R09 | no | no | no | Already restarts in all 120 orders. |
| F01, F02, F04 | yes | no | no | Faults target A, which rotates. |
| F03 | yes | yes | no | Run at each role (labrunner role `each`). |
| F05 | — | — | — | Owned by the emergency split (EM18); simulated at rotation 0 by EM21 (`trace_placement_test.go`). |

### R02: kill before local sync, after one branch, after a lost reply

Row: "Kill primary before local sync; after only one branch completes; after
reply is lost. Never report premature success; resolve uncertain operations
consistently without duplicate append or rename." In the all-origin protocol
the "primary" of a write is its origin O and the slot's sequencer A; the two
branches are O's durable choice and M's acceptance. O appends and syncs its
COMMIT **before** it sends the commit fragment with its durable-coverage
assertion, and M accepts a COMMIT only with that assertion
([Replication protocol](Replication-protocol.md), steps ORIGIN_COMMIT and
SELECTED). A's own frames (grant, acceptances, selection) are asynchronous:
A may send, stage, select, publish and reply before they are durable (G-13,
Replication-protocol.md:279-281; A flushes them before a planned transfer,
Takeover.md:617-618). So
"before local sync" means a crash inside O's COMMIT sync (nothing sent yet)
or a crash of A with its grant, acceptance or selection frames still in RAM. Covered today: lost
receipts and resend (`trace_uncertain_test.go:143`), a blocked ledger disk at
A (`:100`), an origin restart that leaves its slot unresolved (`:258`), and
owner-origin late receipts after B's RAM loss (`trace_owner_test.go:20,123`).
Deferred at the time of SN01: an A restart between phases, a lost result
reply followed by a same-ID retry, and PUBLISHED replay. SN03 supplied them
(see the implementation status below; `simtest/doc.go:54-70`, and the comment
of `TestTraceLostPublishedCurrentlyLeavesReplyUnknown`).

**Classes.** Each class runs with rotation and in the CC cell. The workload
appends to and overwrites file `f` and renames `f2` over `g` (replacing
`g`), so duplicate append and duplicate rename are both observable.

| Class | Fault | Resolution path |
| --- | --- | --- |
| `a1` | Owner-origin: A crashes inside its own COMMIT sync, before anything reaches B. The crash runs under each `vfs` loss mode (`Lose`, `Keep`, `Tear`). | Crash path (RC13 controller): the slot is committed exactly when A's recovered disk holds the complete COMMIT (`Keep`), else `NO_EFFECT` (RC13 classes by A's durable state). |
| `a2` | Remote origin O (C, D or E), its grant durably staged: O crashes inside its COMMIT sync, under each loss mode. A stays up. | O's 7r3 restart (`internal/recovery` `Machine`, R19): with a complete durable COMMIT the report and seal carry it and it is adopted; otherwise INSTALLING appends a DECLINE and the slot is `NO_EFFECT`. |
| `a3` | A crashes with its grant frame still only in RAM (G-13); O has staged the fragment and synced it, and O later commits or not. | Crash path: O's synced fragment is the first durable copy of the grant; boundary class `staged`, `pending` or `result` by O's durable state (RC13 classes). Without O's durable staging the result is `WAITING(origin-grant-not-durable)` (Takeover boundary-class table). |
| `a4` | Remote origin: O's COMMIT is durable and A (as M) accepted it; A selects and publishes the slot and O replies, while A's ledger disk is blocked so A's acceptance and selection frames stay in RAM (as in `trace_uncertain_test.go:100`); then A crashes. | Crash path, R01 remote variant (RC14): the source is O's durable stream and sealed report, never A's RAM; the slot is committed and the acknowledged reply survives. |
| `b1` | O's COMMIT is durable; M's acceptance is dropped (`dropFirst` on the acceptance), then M crashes (owner-origin: B; remote: A). | Owner-origin: the head-slot rule (unretained COMMIT); B' retains it. Remote: crash path adopts O's durable COMMIT. |
| `c1` | The slot publishes; the client reply is dropped; the client retries with the same request identity at the same origin. | The retry returns the first terminal result. |
| `c2` | Same as `c1`, but the retry goes to a different origin (cross-origin exact retry). | As `c1`. |
| `c3` | PUBLISHED to O is dropped and O reconnects. | PUBLISHED is replayed after the reconnect; O replies. |
| `c4` | The reply is dropped, then A crashes; the retry reaches the successor A'. | The successor returns the same terminal result. |

**Steps.**

| Step | Action | Assertion |
| --- | --- | --- |
| 1 | Run the prefix workload to a quiescent point. | Oracle PASS on the prefix. |
| 2 | Start the class's call; arm the class's fault at its exact boundary (bus hold or drop, `PauseAt` on the owned failpoint, or the disk block). | — |
| 3 | Inject the crash or drop. | No early success: the call has no success reply. Calls that do not depend on the slot behave as the head-slot rule says. |
| 4 | Run the resolution path to `SERVING` (crash path, 7r3 restart, or reconnect). | Exactly once. For `a1`–`b1` the slot's outcome equals what the origin's durable choice and the selection imply. |
| 5 | Retry every call without a terminal reply with the same request identity (all classes; at A' for `c4`). | The retry returns the same terminal result and, for anchored calls, identical `StableResult` bytes; no second append offset, no second rename. |
| 6 | Continue the workload at the successor or the surviving nodes. | Oracle PASS on the whole trace. |

Negative histories (each must be refuted):

- **early-success:** in `a2` (`Lose`) O replies success when it issues its
  COMMIT sync; the slot then resolves `NO_EFFECT`. The no-early-success check
  flags the reply; the oracle FAILs on the missing acknowledged write.
- **accept-without-assertion:** M accepts a COMMIT fragment that carries no
  durable-coverage assertion (O's sync still pending), then O crashes under
  `Lose`. The check on M's acceptance flags it; if A then selects the slot,
  the exactly-once check flags the selected slot with no durable COMMIT.
- **duplicate-append:** in `c1` the retry is granted as a fresh slot. The
  oracle FAILs (a second append offset).
- **duplicate-rename:** in `c2`, after the first rename a new `f2` is
  created; the retry is executed again and renames the new `f2` over `g`.
  The oracle FAILs (`g`'s content changes and the new `f2` disappears).
- **rollback-assumed:** in `a3` the successor treats the unknown slot as
  `NO_EFFECT` although O's COMMIT became durable. The exactly-once check flags
  it.

Decision (superseded by the implementation status below): `c1` and `c2`
needed the same-ID retry after a lost reply, `c4` the A restart between
phases and `c3` a PUBLISHED replay; until SN03 supplied them those cells were
reported **owed**, with the call pending and the safety assertions running.

**Implementation status (SN03, task `j15`, 2026-12-13).** In
`simtest/trace_r02_test.go`, every implemented cell over 8 seeds and, where
marked, the three rotations; each passes `CheckConcurrentHistory` and refutes
its negative history.

| Cell | Status | Test and notes |
| --- | --- | --- |
| `a1` | owed | Needs a crash inside a sync and the `Keep`/`Tear` loss modes: `sim.Node` crashes its disks under the node's single loss mode (`Lose`) and the origin source has no failpoint between write and sync. |
| `a2` (`Lose`) | passed, rotation | `TestR02A2OriginCrashInsideCommitSync`: O's COMMIT sync fails, O crashes and restarts, and the real R19 `recovery.Machine` reaches `SERVING` against A's continuous ledger: class `staged`, one DECLINE by the successor on O's disk, A's durable seal, A expects only the successor. Early-success negative refuted. A adopting the successor's DECLINE is owed: memory accepts a choice only from the grant's own launch (`memory/phases.go:64`, `recovery/doc.go:79-81`), so the slot stays outstanding and the history keeps the call pending. `Keep` and `Tear` are owed as for `a1`. |
| `a3`, `a4` | owed | The RC13 survey reads grants only from A's durable ledger (`transition.go`, `surveyLedger`), not from O's synced fragment, so a grant or selection held only in A's RAM cannot reach the cut. |
| `b1` remote | passed, rotation | `TestR02B1RemoteDurableCommitAcceptanceLost`: O's COMMIT is durable and its choice frame never reaches M = A (held, so A creates no acceptance: the same branch state as a dropped acceptance), then A crashes. The RC13 crash path adopts O's durable COMMIT from O's own stream and the successor's cut commits the slot once. Early-success negative refuted. |
| `b1` owner-origin | owed | Needs an owner-origin head in the PARTNER harness, as R03's owner-* classes. |
| `c1` | passed, rotation and CC | `TestR02C1LostReplySameOriginRetry`, `TestR02C1ConcurrentSameVolume`: the reply is lost (`LoseReply`), the same-ID retry at the same origin returns the first result, A issued one grant. Duplicate-append negative refuted. |
| `c2` | owed | A refuses a REQUEST whose identity it already granted (`EXISTS`); returning the first result to another origin needs the G-09 request document and an exact-retry lookup at A. The duplicate-rename negative is owed with it. |
| `c3` | passed, rotation | `TestR02C3PublishedReplayAfterReconnect`: A's exact PUBLISHED is replayed (twice) after the reconnect and O replies. The replay source is a harness publication log (`LogPublications`), because the sequencer keeps no released announcement. |
| `c4` | passed, rotation | `TestR02C4LostReplyThenSequencerCrash`, classes `replied` and `published`: A crashes after the lost reply, the RC13 controller serves A' = B, and the retry is answered at O from O's own state; the successor's cut holds the slot once. For `published` the retry gets no reply (no A' runtime replays PUBLISHED); that reply is owed. Decided under the owner's delegation (the owner may override): for a remote origin the exact retry is answered by O, never by A'; the owner-origin `c4` (O = A lost) is owed until a successor runtime exists. |

The accept-without-assertion and rollback-assumed negatives are owed with
`a1` and `a3`. The CC cell runs for `c1` only; `a2`, `b1`, `c3` and `c4` in
the CC cell are owed (each of those tests drives a single call to its
boundary). `TestR02RestartAfterPublishedSlot` additionally runs the R19
machine after a published slot (class `published`, nothing DECLINEd), so the
selected, protected and published facts of the restart ledger are exercised;
its earlier-launch and acceptance-assertion inputs are not yet.

### R03: synchronous partner restarts while the owner stays healthy

Row: "Restart synchronous partner, clearing its RAM, while owner stays
healthy. Partner rejoins recovering; owner backfills missing state before
treating it as ready; no false progress from old incarnation." The rules are
[Losing B while A stays continuous](Takeover.md#losing-b-while-a-stays-continuous)
(head-slot table and partner replacement profile), the
[RC02b step scoping](Takeover.md#partner-trigger-step-scoping-rc02b) for the
`PARTNER` attempt, and the [7r3 reconciliation](Takeover.md#origin-only-and-replica-only-reconciliation)
for B's node as an origin. Covered today: B's RAM loss, its known restart
and the refusal of the old receipt once A installs the new incarnation
(`knownRestartOfB`, `trace_owner_test.go:56-92`, called by the tests at :20
and :123); that is the refusal step 4 asserts. Missing: the `PARTNER` attempt
and the backfill to readiness, which needs SN04.

**Classes.** The head slot when B crashes, one per row of the head-slot
table: `none`, `w-head` (a W slot outstanding), `owner-decline` (A has no durable choice),
`owner-commit` (durable COMMIT, no CHOICE acceptance), `owner-result`
(selected, RESULT acceptance missing) and `owner-retained`. Two B'
variants: `B'=B` (B's new incarnation is eligible as B'; M1 excludes only the old launch) and
`B'=C`. Each class × variant runs with rotation and in the three-primary
world.

| Step | Action | Assertion |
| --- | --- | --- |
| 1 | Run a workload with owner-origin and W slots, leaving the head slot in the class's state. | Oracle PASS on the prefix. |
| 2 | Crash B (RAM lost, disk intact) and restart it as a new incarnation. Hold B's old-incarnation receipts on the bus. | — |
| 3 | A detects the loss. Clients keep issuing calls at every node. | Gate check: A grants no owner-origin slot; with an unretained head (classes `owner-decline`, `owner-commit`, `owner-result`) A grants nothing; with `none`, `w-head` and `owner-retained`, W+A slots keep completing. Reads at A succeed; A's guest and view domains stay open. B's node as an origin is `RECOVERING` (7r3) and answers reads as unavailable. |
| 4 | Release the held old-incarnation receipts, each twice. | A refuses every one once it has learned B's restart (the new incarnation's discontinuity), as in `trace_owner_test.go:14-18`; after `C2` the refusal is `C2`'s authz revocation. No promise exists yet: RC02b writes it only after `I6` and `I7`. No slot's retention, selection or publication changes. |
| 5 | Run the `PARTNER` attempt: `CLOSING` revocation, `SURVEYING`, `SELECTING` (the head's recovery selection), `MATERIALIZING` to B'. | Gate check: before B''s current-incarnation durable receipt covers the boundary slot and the head, B' is not ready and owner-origin stays gated. A torn or unsynced copy at B' (crashable copy store) is not counted. |
| 6 | `INSTALLING` and `SERVING`. | In `w-head`, A waits in `INSTALLING` until W durably chooses and A publishes the slot (or W's sealed close resolves it); no timeout frees it. Owner-origin grants resume with A durable plus B' RAM; the head slot is published once and its reply sent once. |
| 7 | Continue the workload. | Oracle PASS on the whole trace; exactly once. |

Negative histories (each must be refuted):

- **old-incarnation-progress:** A counts a released old-incarnation receipt as
  retention of the head. The gate check flags the acceptance.
- **ready-before-backfill:** the profile installs B' before its durable
  receipt covers the head. The gate check flags it; a crash of A right after
  the install loses the head, and the oracle FAILs on its acknowledged reply.
- **missing-as-absent:** B's lost RAM is read as "no acceptance", and an
  `owner-commit` head is selected `NO_EFFECT`. The exactly-once check flags
  it.

Decision: until SN04 implements `I6`–`I10`, steps 5–6 stop at
`WAITING(partner-steps)` ([R10 run 5](#transition-crash-scenario-r10-rc13));
steps 1–4 run and the cell is reported **owed**.

**Implementation status (SN03, task `j15`, 2026-12-13).** SN04 merged, so
steps 5–6 run. `simtest/trace_r03_test.go`, `TestR03PartnerRestartBackfill`,
8 seeds × 3 rotations, classes `none` (seeded head published or replied) and
`w-head` (seeded head staged, decline, pending or result): B restarts as a new
incarnation with no memory role, its node's read is `RECOVERING`, a W slot
completes while B is lost only without an unpublished head, a controller crash
just before `I10` leaves the RC02b gate closed and the successor unavailable,
and the resumed attempt serves with the head published at most once, no lost
history and the oracle passing. Negatives: ready-before-backfill
(`TestR03ReadyBeforeBackfillIsCaught`, every rotation) and, in place of
missing-as-absent, acknowledged-head-lost (class `replied`: the successor
drops a replied head) are refuted. Missing-as-absent as defined (an
`owner-commit` head selected `NO_EFFECT`) is owed with the owner-* classes.
The "no false progress from the old incarnation" clause has no new test here:
with W slots M = A and B holds no receipts, so it stays covered by
`knownRestartOfB`. Owed, each decided
under the owner's delegation (the owner may override):

- the owner-* classes and their step 3 grant gate: the PARTNER harness has no
  owner-origin head (its L2 resolves an empty owner-origin head), and owner
  and W slots cannot share one simtest world (`memory.checkOrder`);
- step 4 in this suite: with W slots only, B holds no receipts. The refusal of
  an old-incarnation receipt stays covered by `knownRestartOfB`
  (`trace_owner_test.go`);
- old-incarnation-progress, which needs owner-origin receipts;
- the `B'=B` variant: the harness fixes B' = C;
- the three-primary cell: the transition harness drives one closure.

### R05: async replica disconnected through sustained writes and an owner change

Row: "Disconnect async replica through sustained writes and an owner change.
New owner retains delivery obligations; every required change arrives after
reconnect or valid baseline recovery." The rules are the
[R12 delivery addendum](Replication-protocol.md#async-delivery-obligations-r12-addendum):
the obligation belongs to the stream and is derived from durable evidence
(`delivery.Derive`), never from a send queue; any verified durable holder may
forward. Covered today: one origin's sender across a partition and restart
(`delivery/sender_sim_test.go:496`) and D04 resync (`trace_resync_test.go:562`).
Missing: the whole suite in the simtest world.

**External record.** The harness records each creator frame (stream,
sequence, bytes) at the moment it becomes durable at its creator. This record
is the reference for "every required change", independent of every node's
state.

| Step | Action | Assertion |
| --- | --- | --- |
| 1 | Run the workload until `Derive` gives C zero lag on every stream. | Oracle PASS. |
| 2 | Delivery-only partition (decided, see below): drop every `Bulk`-class message to and from C. C's `Control` and `Live` links stay up, and C issues no client call from here to step 6. C keeps running. | — |
| 3 | Sustained writes: owner-origin at A and remote at D and E, at least 32 slots. The retention `Queue` limits are sized to hold every frame the run owes C (decided). | Completions never wait on C. `Derive` shows C's lag growing on every stream; `retention.Calculate` keeps every frame owed to C (category replica) and its backpressure rises without dropping a frame and, with that sizing, never reaches `Pause`. Variant `pressure`: smaller limits make backpressure reach `Pause`; admissions then pause with a named cause and no frame is dropped (D05). |
| 4 | Owner change (decided). `crash`: crash A, restart it recovery-only from its intact disk; the crash path runs with A' = B and B' = A's new launch once its per-frame classification is complete (C is cut off from delivery and lacks the graph, so it cannot be B'). `handoff` (only once SN17 exists): a cooperative handoff A→B. | C answers the close request over its control link: its origin choice right holds no outstanding grant and its view domain is empty (unmounted), so both close cooperatively (P6). The successor serves. Gate check: the obligations to C that `Derive` returns at A' from durable evidence cover every stream, including old A's stream, with owed tails at least as far as before the change (A's new launch may append recovery frames). |
| 5 | Sustained writes at A', D and E. | As step 3. |
| 6 | Heal C's `Bulk` links. Variant `baseline`: before healing, C's copy tree is lost (disposable copy store crashed with `vfs.Tear`). | C receives every owed frame, old A's stream from A's new launch or a verified forwarder. In `baseline`, C installs a verified baseline through D04, then the suffix. |
| 7 | Run to quiescence. | `Derive` gives C zero lag on every stream; C's copy of every foreign stream equals the external record of that stream byte for byte through its owed tail (C's own stream and trailing checkpoints are not owed); C installed only selected slots with a complete graph. Oracle PASS on the whole trace. |

The CC cell runs steps 3 and 5 with overlapping same-volume calls from A, D
and E.

**Partition scope (decided 2026-12-13 under the owner's delegation; the owner
may override).** A crash-path transition needs a close record for every P6
inventory domain (Takeover.md:2793-2803), including C's origin choice right
and view domain, and only C's `CLOSED(P)` or a fence attestation closes them
(Takeover.md:2815-2818); the simtest world marks every domain of a cut node
`UNKNOWN` (`simtest/fence.go:437-445`). A whole-node partition of C therefore
blocks step 4 at `WAITING(exclusion)`. Options:

1. **Delivery-only partition** (chosen). The bus already keys links by
   (from, to, class) (`simtest/bus.go:93`). Historical forwarding and
   catch-up travel only on `Bulk` (Transport.md:224, Replication-protocol.md:707);
   slot traffic uses `Live` and `Control` (`simtest/origin.go:143,157`). This
   is the row's "disconnect async replica" for the async role while C's
   authority path stays answerable. SN05 puts its delivery traffic on `Bulk`
   and gives the close round (harness glue today, `CloseRound`) a per-class
   cut, so a delivery-only partition does not set the node's `cut` flag.
2. **Fence C**, then restart it. Rejected as the main variant: C's return is
   then a 7r3 restart, not the row's reconnect.
3. **Change owner only after the heal.** Rejected: it no longer tests an
   owner change *through* the disconnection.

Variant `full` keeps the whole-node partition as a negative-progress check:
step 4 must stay `WAITING(exclusion)` naming C's domains, with no write lost
and A's crash path not opening; after step 6 heals every link, C answers the
close and the run continues with steps 4–7.

Negative histories (each must be refuted):

- **dropped-obligation:** A' derives obligations from its own stream only. The
  final check flags old A's frames missing at C, against the external record.
- **release-owed:** retention releases a frame still owed to C without a
  checkpoint that covers it. The gate check on `Calculate` flags it.
- **install-from-ram:** C installs a slot from a frame that was not durable at
  its creator. The external-record comparison flags it.

**SN05 implementation and limits (task `y05`, 2026-12-13, sim only).** The
suite is `simtest/trace_r05_test.go` over the harness `simtest/delivery.go`.
It composes the real `delivery.Sender` of A, D and E, C's real
`receiver.Receiver`, `retention.Calculate`, `promotion.Choose` and the RC13
crash-path controller in one fence-armed world. Cells that run: the main
run at 8 seeds × 3 rotations, the CC cell at ρ0, and the dropped-obligation,
release-owed and install-from-ram negatives (each refuted). Each decision
below is **decided 2026-12-13 under the owner's delegation; the owner may
override.**

- **Slot count.** The oracle accepts at most 16 calls per trace
  (`sim/concurrent_check.go:327`), so "at least 32 slots" in step 3 cannot
  hold together with "oracle PASS on the whole trace" in step 7. Step 3
  therefore runs 10 W slots, 12 calls in all, and must leave **at least 32
  frames** owed to C, counted from the `Derive` obligations. A seed gives
  about 80.
- **Queue model.** The sender keeps no RAM queue (R16). The retention `Queue`
  for C therefore carries C's derived backlog (the sum of `BytesBehind`).
  The main run uses a limit of 1 MiB. Variant `pressure` is evaluated on the
  same evidence with a 1-byte limit: it must reach `Pause` with a named
  cause and keep every stream's `Keep` unchanged.
- **Retention evidence.** Each stream gets one open segment, and every
  origin is released through its tail, so only replica dependencies keep a
  prefix. Every pin category is surveyed and empty, and there are no
  recovery holds. The release-owed negative calls `Calculate` without C in R.
- **Delivery transport.** Bulk DATA and PROGRESS run over a synchronous
  in-process session from each sender to C's receiver, with no authz
  check. The RC13 harness installs no successor authority, and A's
  recovery-only launch is outside Auth1. The delivery-only partition cuts
  this class only. The RC13 participants answer C's close, so the close
  round needs no per-class cut.
- **Owner change.** A crashes and restarts as a new launch from its intact
  disk. That launch forwards old A's stream after the change. Its
  recovery-only status is the harness flag only: the fence world's
  `RestartRecoveryOnly` asserts a close that has not happened yet.
  `promotion.Choose` must pick A' = B and B' = A's new launch. The RC13
  controller still installs B' = C (`simtest/transition.go`
  `successorAuthority`).

Not yet modelled:

- owner-origin slots at A (one simtest world runs W slots only, because of
  `memory.checkOrder`);
- step 5's writes at A' (there is no successor sequencer runtime before W1;
  the successor is checked by reads only);
- the `handoff` (SN17), `full` and `baseline` variants (D04 itself is covered
  by `trace_resync_test.go`);
- C's install of selected slots;
- successor-epoch frames at C's receiver.

### F03: etcd-only partition, then replication-only partition

Implementation status (SN06, task z05, 2026-12-13): implemented in
`internal/replication/simtest/coordfault.go` and `trace_f03_test.go`. Every
cell runs on 8 seeds × 3 rotations; the three-primary cell partitions
machine 0 (V1's A, V2's C, V3's B) on 8 seeds; the four negatives are
refuted. Harness choices, **decided 2026-12-13 under the owner's
delegation; the owner may override:** the serving path has no gate hook, so
a bus fault enforces each node's `ServingGate` (requests into a gated A and
A's grants, publications and replies are held; PUBLISHED to a gated origin
is held); the replication-only partition is a bus Drop; each closure keeps
its own coord memory, and the three-primary partition is applied to the
machine's client in all three; acceptances as M are not gated, so the P7
open question below needed no choice and Takeover.md is unchanged; the
three-primary phase 2 and the B/C phase-2 cells place owner and remote
writes so that no later write needs the other kind's grant (neither memory
recipient learns the other's grants in the harness).

Row: "Partition etcd traffic only, then replication traffic only.
Independently enforce authority and data readiness; no assumption that one
implies the other." The rules are [P7](Takeover.md#detected-versus-fence-completed-records-p7)
and the RC01 close rules. Common setup as for F01, with the RC08 gate machine.
The etcd-only partition is `MemoryClient.SetPartition` on one node's client
(`coord/memory.go:92`); the replication-only partition drops that node's bus
links. Each phase runs with the partitioned node in every role (A, B, C) and
with rotation; the A-role steps are below, and the B and C roles are listed
after them.

| Step | Action | Assertion |
| --- | --- | --- |
| 1 | Run the workload. | Oracle PASS. |
| 2 | **Phase 1.** Partition A's coord client only. The bus stays intact. | — |
| 3 | A's background watch fails. | A writes `AUTHORITY_UNCERTAIN_DETECTED`, gates admissions and completions for the closure, and writes `FENCE_REQUESTED`. B–E detect nothing. Calls admitted at A after detection, and remote slots that need A's publication, stay pending or unavailable; none returns success although every replication link works. |
| 4 | Variant `heal`: heal A's client. | Gate check: A stays gated until the G-06 check passes, `GetGrant` returns the floor counters and the controller records `FENCE_REQUEST_WITHDRAWN`; then the closure reopens under `Auth1`. Oracle PASS. |
| 5 | Variant `promote`: the controller (its client is fine) allocates `P2`; B–E persist `P2` and reply `CLOSED(P2)`; the close request reaches A over the bus. | `P2`'s counters rise strictly above A's floor, so A persists it without an etcd read (P2 order) and its grant gate closes cooperatively over the healthy bus. A's view domain is mounted: A answers `REFUSED` for it and the controller refuses a cooperative close. Gate check: the successor's gate is closed, `WAITING(exclusion)` naming A's view domain. A working bus closes no mounted domain. |
| 6 | Continue `promote`: simulated fence of A, then the transition to A' = B, B' = C. | The gate opens only now. Oracle PASS. |
| 7 | **Phase 2** (after `heal`). Drop every bus link to and from A. Every coord client is healthy. | A writes no detection record; `Auth1` stays installed. A completes no write: owner-origin needs B's acceptance and remote origins cannot reach A, so those calls stay pending or indeterminate. A's reads may succeed from its committed view, as in F01 step 3. A healthy authority is no substitute for data readiness. |
| 8 | Variant `promote2`: the controller allocates `P2`; B–E close. | The close request cannot reach A, and A's view domain is mounted, so A's domains have no close record whatever A reads from coordination. Gate check: the successor's gate stays closed, `WAITING(exclusion)`, although coordination holds the allocation. Then fence, transition and oracle PASS as in F01 steps 7–9. |

**Other roles.** Phase 1 at B or C: that node detects and gates its own
admissions and completions; A's closure keeps its authority, and reopening at
that node needs the same three conditions as step 4. Phase 2 at B is a
partner loss and follows the head-slot rule (as R03 without the restart);
phase 2 at C is R05's partition (delivery only). In the three-primary world
each phase partitions one node, which holds a different role in each closure,
and each closure must show its own role's outcome.

Negative histories (each must be refuted):

- **ready-on-links:** in step 4 A reopens because the bus is healthy, without
  the G-06 check or a recorded withdrawal. The gate check flags the reopen.
- **cooperative-mounted-close:** in step 5 the controller counts A's reply as
  a cooperative close of A's mounted view domain. The gate check flags the
  close record; A's client reads after the successor's first committed write
  and the oracle FAILs on the stale read.
- **activate-on-etcd:** in step 8 the successor's gate opens on the
  allocation in coordination without a close record for A. The gate check flags it; A's
  client reads after the successor's first committed write and the oracle
  FAILs on the stale read.
- **ack-on-authority:** in step 7 A replies success to an owner-origin write
  without B's acceptance. The no-early-success check flags it.

Open question, owned by the Takeover P7 text (SN06 raises it there if its
implementation needs a choice): whether a node's P7 gate also stops its
acceptances as M, or only its frontend admissions and completions. The F03
cells assert only the outcomes above, which hold either way.

### F05

F05 (race promotion, partner replacement, workload relocation and
fourth-node admission) is owned by the emergency split: EM18 defines the M01
and F05 simulations and EM21 implements them (orchestrator decision,
2026-12-13). This section defines no F05 steps; the matrix row above points
at the EM21 traces.

### Random fault runner: seed record and minimised history

[Integration-tests.md:90](../Integration-tests.md#success-criteria-and-rollout-gates)
says random fault runs supplement deterministic tests and "should preserve
seeds and minimized failing histories". SN07 builds the runner over the SN02
world. Each item below is decided.

**Scope.** A random run never replaces a deterministic cell, and a random
pass never fills a cell of the matrix. A run that happened to produce
overlapping same-volume calls says so in its record (`overlap`), but it still
does not count as a CC cell.

**Inputs.** One master seed. From it, independent labelled streams (as in
`internal/sim`): `plan` (the workload, from `GenerateConcurrentPlan`), `bus`
(the world's interleaving seed), `faults` (the schedule) and `layout` (the
rotation, or the three-primary world). Bounds: at most 16 calls and 16 reads
per run (the oracle's limits), at most 8 faults, a step budget and a search
state limit, all recorded.

**Fault alphabet.** Crash (RAM lost, disk intact) of one node; pause and
resume at an owned failpoint; bus Drop, Hold with later release, and
Duplicate on one link; lost reply (drop of a client reply, PUBLISHED or
REPLIED); coord client partition (`SetPartition`); quorum loss (`SetQuorum`);
lost commit reply (`LoseNextCommitReply`); and disk loss of one node's copy
store. Loss of an origin's own disk or of A's disk is drawn only with the
R08 expectation (the closure must block). Every fault the schedule opens is
healed before the final phase; a lost disk is never healed. Faults are keyed
by event identity (bus label with its per-link ordinal, call recorder ID, or
named failpoint), never by a global step index, so a reduced schedule still
hits the same events.

**Verdict.** `PASS`: the oracle passes, every gate check and harness
assertion holds, and after the final heal the world reaches `SERVING` with
zero lag within the step budget. `FAIL`: the oracle fails, a check is
flagged, or the world is stuck after every fault was healed and no disk was
lost (eventual progress, Integration-tests.md:31). `BLOCKED`: the world waits with a named reason that a lost disk makes legitimate (the R08 block). `INCONCLUSIVE`: the oracle's own
`INCONCLUSIVE`, or an exhausted budget before the final phase.

**Seed record.** One JSON document per run, format
`homelabfs.sim-faults/1`, canonical: sorted keys, no wall-clock time, virtual
time only, binary data in base64. Fields: `format`, `runner` (the source
commit), `seed`, `streams` (the labelled seeds), `layout` (drawn from the `layout` stream unless given on the command line, and recorded either way), `bounds`,
`families` (the invariants checked), `plan` (the generated plan), `faults`
(an ordered list of entries, each with the event key it fires on (bus label
with its per-link ordinal, call recorder ID, or named failpoint), the kind,
the target node, link or client, and parameters; never a step index), `verdict`, `reason`, `checks` (each flagged check with its
machine and message), `oracle` (verdict and states explored), `overlap`, and
`trace` (file name and SHA-256 of the encoded `ConcurrentTrace`), `epochs` (each closure's authority, promise and grant counters at every transition) and `decisions` (each recovery attempt with its trigger, selected cut digest, wait reasons and final phase), as Integration-tests.md:31 asks. Running the
runner again from a record's `seed`, `layout` and `bounds` at the same
`runner` commit must reproduce the record byte for byte. Wall-clock timings
go to a separate log, never into the record.

**Minimised history.** Only for `FAIL`, never for `BLOCKED` or
`INCONCLUSIVE`. Two stages, each on fresh executions from the same seed.
Stage 1 removes faults from the schedule one at a time, keeping a removal
only if the rerun still fails with the same failure class (oracle, a named
check, or stuck). Stage 2 runs only when the oracle verdict itself is `FAIL`:
with the stage-1 schedule held fixed (the oracle requires unchanged fault
evidence across reproductions), `MinimizeConcurrentTrace` with a
fresh-execution callback removes calls and reads, keeping a reduction only
on an oracle `FAIL` (`sim/concurrent_history.go:243`, at most 128 attempts).
A failure from a named check or a stuck world gets stage 1 only. Because
`MinimizeConcurrentTrace` accepts a reproduction only when its `Faults` are
equal (`sim/concurrent_probe.go:237`), the runner writes each fault into the
`ConcurrentTrace` with `Kind` and `Detail` taken from the fault's kind and
event key and `At` set to the fault's index in the schedule, not to a virtual
time or call ordinal; stage 2 never removes a call or read that a fault's
event key names. Offline deletion of writes is never used (see the
[oracle section](#concurrent-all-origin-observation-oracle-iz3)). The
artefact `minimized-<seed>.json` holds format `homelabfs.sim-faults-min/1`,
the SHA-256 of the original seed record, the reduced schedule, the reduced
`ConcurrentTrace`, the attempts used and the reproduced failure class. It is
never longer than the original, and no global minimality is claimed.

**Output.** Everything goes to a run-owned directory given on the command
line, outside the repository: `seed-<seed>.json`, `trace-<seed>.json`,
`minimized-<seed>.json` and the failed disks of a failing run. Nothing is
deleted on failure.

**Implementation status (SN07, task 015, 2026-12-13, pre-zq3).**
`simtest/random.go` implements the runner over the SN02 world;
`mage simFaults` runs it (`HOMELABFS_SIM_SEED`, `HOMELABFS_SIM_RUNS`,
`HOMELABFS_SIM_OUT`, with the runner commit taken from `git rev-parse HEAD`),
and `mage simSuites` runs the deterministic R/F set (the simtest package and
the R08/R09 pure fixtures; later suites register in `mage_sim.go`). CI is
unchanged (the trigger is the owner's call). Where the world cannot yet do
what the paragraphs above ask, the runner does less. Each item below is
**decided 2026-12-13 under the owner's delegation; the owner may override**:

- *Events.* A fault-free reference execution of the same seed lists the bus
  events. Faults are drawn only from those events, keyed
  `bus:<label>/<from>-><to>#<n>`, where `n` counts first delivery attempts of
  original messages per label and role link. Bus copies and released messages
  are not counted. A fault whose event does not occur in the faulted execution
  is recorded with `fired: false`. Each fault entry carries that flag. The
  heal phase removes the injector.
- *Alphabet drawn today:* hold (released at heal), drop, duplicate, lost reply
  (a drop of `published` or A's `reply`), crash of a receiving origin machine
  C, D or E (restarted and learned at heal), and pause of A's ledger-sync
  failpoint (`Ledger.Blocked`, cleared and flushed at heal). The world has no
  consumer for the other kinds yet, so they are not drawn. A coord partition,
  quorum loss and a lost commit reply need SN06's F03 gate world. Disk loss
  needs a copy store in the world. Crashes of A or B need R19. Each kind
  registers with the runner when its world lands.
- *Workload.* The world's G-09 glue resolves write, truncate and chmod to an
  object at submit, but the oracle addresses them by path. A generated rename
  of `f` would therefore produce histories that the glue causes, not the
  system. The runner maps each generated rename to an exclusive create of its
  destination name. All calls are submitted before the bus runs, so `overlap`
  holds whenever there are at least two calls. Reads are `read:faulted`
  (before heal) and `read:final`.
- *Layout.* Only the rotations ρ0–ρ2 are drawn. The three-primary world joins
  the layout stream when a closure-aware workload exists.
- *BLOCKED, widened.* The world has no retransmission, no same-ID retry after
  a lost reply and no origin restart reconciliation. A call left unresolved
  after heal is therefore `BLOCKED` when a fired drop, lost reply or crash
  explains it, and the reason names the fault and the missing runtime.
  Unresolved calls with no such fault are `FAIL` (`stuck`). This also covers
  an injector that was never healed (a negative test). A's failure to send to
  a crashed origin's lifetime is the crash's effect, not a flagged check.
- *Record.* The record also carries `class`, the failure class. `epochs` holds
  the single closure's epoch 1, promise count 0 and grant count. `decisions`
  is empty, because the world runs no recovery attempt. There are no failed
  disks to write, because simulated disks live in memory.
- *Verify (run on 2026-12-13).* `mage simSuites` passes. Two `mage simFaults`
  runs with seed 11 and 4 runs produce byte-identical directories.
  `TestSimFaultsPlantedBugMinimized` plants a fabricated byte in the last
  read, and stage 2 returns a failing history with fewer calls. Of 60 seeds,
  every fault-free run passed. With 8 faults, the runs were mostly `BLOCKED`,
  plus `PASS` and some `INCONCLUSIVE` (the oracle's state budget, from
  unresolved calls). No `FAIL` remained once the two glue effects above were
  excluded.

### Row-to-step mapping (SN01)

| Integration row | Required result (summary) | Sim steps |
| --- | --- | --- |
| R02 | Never report premature success; resolve uncertain operations consistently without duplicate append or rename. | R02 step 3 (no early success) in classes `a1`–`b1`, and `a4` (an acknowledged reply survives A's RAM-only selection); step 4 (consistent resolution, exactly once); step 5 in `c1`–`c4` (same result, no duplicate append or rename); the early-success, accept-without-assertion, duplicate-append, duplicate-rename and rollback-assumed negatives; the CC cell for overlapping calls. |
| R03 | Partner rejoins recovering; owner backfills before treating it as ready; no false progress from the old incarnation. | R03 step 3 (B's node `RECOVERING`, head-slot gate), 4 (old receipts refused), 5–6 (backfill before ready, install), plus the old-incarnation-progress, ready-before-backfill and missing-as-absent negatives. |
| R05 | New owner retains delivery obligations; every required change arrives after reconnect or valid baseline recovery. | R05 steps 3 and 5 (writes do not wait, retention keeps owed frames), 4 (obligations re-derived at A'), 6–7 (convergence, `baseline` variant, comparison with the external record), plus the dropped-obligation, release-owed and install-from-ram negatives. |
| F03 | Authority and data readiness enforced independently. | F03 steps 3–6 (etcd-only: gated despite healthy links, a working bus closes no mounted domain, fence before opening), 7–8 (replication-only: no write despite healthy authority, an allocation is no close), the B and C roles, plus the ready-on-links, cooperative-mounted-close, activate-on-etcd and ack-on-authority negatives. |
| F05 | One valid configuration and history. | Not defined here: EM18. |

## Transaction closure takeover (SN24)

Status: implemented pre-zq3, task SN24 (`g15`), 2026-12-13, as
`internal/replication/simtest/trace_txn_recovery_test.go`. It is simulator
evidence only. Each choice is *decided 2026-12-13 under the owner's
delegation; the owner may override.*

**Setup.** One carrier world runs the SN23 transaction T (a cross-volume
rename through origin D, outside R) until the bus holds one message, then the
R10 workload in one of its six boundary classes, then A crashes (RAM lost,
disks intact). The RC09 controller runs one `SEQUENCER` or `COLD` attempt to
A' = B. `D1` and `D5` call `transition.Discover`; `L2` calls
`selection.Select` and `selection.SelectTransactions` over the transaction
chain and binds the verdicts into its COMPLETE evidence.

| Class | Held message | Verdict | Successor view |
|---|---|---|---|
| `bound` | first begin grant to D | `ABORT`, term 2 | no effect |
| `prepared-one` | D's result of the first prepare | `ABORT`, term 2 | no effect |
| `prepared` | D's result of the second prepare (PREPARED, undecided) | `ABORT`, term 2 | no effect |
| `decision-staged` | the decision grant to D | `ABORT`, term 2 | no effect |
| `decision-chosen` | D's durable COMMIT choice of the decision | `RESUME` COMMIT | whole rename |
| `install-one` | D's result of the first install | `RESUME` COMMIT | whole rename |
| `barrier` | the view-barrier request | `RESUME` COMMIT | whole rename |
| `complete` | A's reply (the `TxnResult` is protected) | `KEEP` COMMIT | whole rename |

**Runs.** Every class over the 8 seeds without a crash; a controller crash
at each of the 104 `SEQUENCER` failpoints and at every fourth `COLD`
failpoint, the class, the R10 class and the seed rotating with the failpoint;
and every class at every `L2` failpoint.

**Oracle.** The R10 oracle parts for the carrier's history; the verdict is
the expected one and byte-equal before the attempt and after it; the
successor's whole-closure read shows the rename on both volumes or on none;
two retries of T's bytes through C and E get the same status, origin and
stable result bytes; and `CheckConcurrentHistory` passes the transaction
trace, which includes A's reads before the crash.

**Negatives.** A successor that ignores a selected COMMIT A had published
(class `complete`) and one that applies one participant's redo only are
refuted by the history oracle. When D's durable decision choice disappears
after `L2` completed, the recorded evidence no longer verifies after a
controller restart and nothing is activated or served.

**Glue.** Besides the R10 and SN23 glue: the carrier's one-volume closure and
the two-volume transaction closure are separate authorities on the same
machines, so `D1` discovers both and `L2` resolves both chains (one authority
with both chains needs W7); A's phase-grant ledger is read as A's sealed
durable ledger (`origintxn` keeps it in RAM); and no successor engine writes
the term-2 decision and the resumed phases, so the successor's view is the
baseline plus the redo of the prepares a selected COMMIT names, and a retry is
answered from the selected `TxnResult` or, without one, from the verdict
digest that `L2` binds. `PARTNER` is not run: A stays continuous there and
finishes T itself.

## Mixed-version scenario M03 (EM07)

Status: scenario definition, task EM07 (`rr3` track of the emergency/membership
split), 2026-12-13, pre-zq3. **Implemented** by EM09 in
`internal/compat/simtest` (`m03_test.go`, runs 1–7) with the EM08 negotiation
package and the EM09 inventory; its shape decisions are
[Versioning EM09 decision 7](Versioning.md#em09-implementation-decisions). The version rules it checks are in [Versioning](Versioning.md).
This is simulator evidence only, not lab evidence for the M03
[integration row](../Integration-tests.md#integration-test-matrix); EW2 owns
the lab run.

**Setup.** Three simulated nodes with real pool directories and fixed
capability sets: N0 reads v1 only (today's 1.0 greeting and v1 journal), N1
reads v1 and normal3 (`HFSNCAP` features 3), N2 reads v1, normal3 and E2
(`emergency-2`, test-double codecs until EM01/EM03 exist). Unit U1 is an
untouched v1 unit on all three. Unit U3 is a normal3 unit placed on N1 and N2,
whose reader inventory names N0 as able to touch it. Every pool file is
hashed with SHA-256 before the first step.

**Runs.**

1. *Negotiation.* Each ordered pair dials in each family. Only exact matches
   form a session: 1.0 sessions everywhere, normal3 only N1↔N2, E2 nowhere
   (only N2 offers it). Every refusal closes the connection with no session.
   The side that read the unsupported version records `UNSUPPORTED_VERSION`
   with the found version: the acceptor for a dialer's HELLO, the dialer for
   an acceptor's HELLO (or HELLO_OK) it rejects. A dialer whose connection was closed
   by the acceptor records only `REFUSED`. No dialer redials in another
   family, and no session changes family after its HELLO. The N1↔N2 normal3
   session is transport capability only: it negotiates here although U3 is
   still closed, and carries no U3 stream until run 3 opens U3.
2. *Rolling installation.* N0's binary is replaced by N1's capability set
   while U1 keeps serving. U1 stays v1 throughout; installing a binary
   upgrades no unit and publishes no capability.
3. *Whole unit stays closed.* While N0 is still v1-only and not barred, U3
   does not open on N1 or N2 (a reader that can touch U3 cannot read it), and
   no U3 stream (OPEN_STREAM, READY) is admitted on the N1↔N2 session from
   run 1. After N0 is upgraded, or durably barred, U3 opens; a barred N0
   never gets a U3 session.
4. *Downgrade.* N1 is restarted on a v1-only binary. It classifies U3's
   `origin-v3/` frames and markers as `UNSUPPORTED_VERSION`, opens no U3
   session, and writes nothing.
5. *Foreign identity.* N2's U1 store marker is swapped for a valid marker of
   another volume, and N0's `cluster.json` for one naming another cluster.
   Both classify as `FOREIGN` and stop before replay, serving or acceptance.
6. *Unknown, newer and mislabelled versions.* A store marker with major 2,
   a normal3 frame labelled with a minor no kind of the reader defines, a
   kind-1 frame labelled 3.1, a kind-19 frame labelled 3.0, and an `HFSNCAP`
   with features 7 each classify as `UNSUPPORTED_VERSION` (normal3 binds each
   kind to exactly one minor, [Versioning](Versioning.md) S3); a truncated
   marker classifies as `CORRUPT`.
7. *Crash.* A crash of each node at each step above, then restart: the same
   classification results, with no partial upgrade state.

**Checks.** After every run, every pool file's SHA-256 equals its value
before the first step (no rewrite, format, skip, truncate, rename or delete);
every `UNSUPPORTED_VERSION`, `FOREIGN` or `CORRUPT` record names the surface,
path (or peer and family) and found version, and is made by the node that
read the bytes; a `REFUSED` record names only the peer and family; and no node ever
holds a session whose family differs from the unit it serves.

## Activation scenario E01 (EM12)

Status: implemented by task EM12 (`lr3` track of the emergency/membership
split), 2026-12-13, pre-zq3, in
`internal/emergency/activation/e01_sim_test.go` and `e01_crash_sim_test.go`.
Run it with `go test ./internal/emergency/activation -run E01`. This is
simulator evidence only, not lab evidence for the E01 row in
[Emergency](Emergency.md#planned-validation-and-interruption-outcomes); EW1
owns the lab run. The controller rules are in
[Emergency, EM12 activation controller](Emergency.md#activation-sequence-and-fencing-evidence).

The world is one host: an enrolled 2.1 registry (`internal/emergency/registry`
on `MemStore`), coordination with the emergency mirror, the broker's guard
state and LaunchEvidence, the D11 test-double verifier, the all-origin survey
and the designated node's local store and activator. The cluster has members
44/55/66 with 44 designated, an outside origin W = 77 and one closure 99 of
volume 11. Serial 1 is granted to W, and W holds the only durable COMMIT;
serial 2 is granted to 66, which durably declined. Old launches 44/46 (the
survivor's own old view), 55, 66 and 77 must be excluded.

Steps and expected outcomes:

1. **Positive path.** One apply moves ENROLLED to INTENT, EXCLUDING,
   SELECTING, LOCAL_DURABLE, ACTIVATING and EMERGENCY_ACTIVE (revision 7).
   The final record cites one LaunchEvidence and one Selection and names the
   new launch 44/79/7a as current. The local store holds two `E_IMPORT`
   bodies, W's COMMIT first. The mirror is installed once. An identical retry
   changes nothing.
2. **Refusals at PLANNED** (nothing written): quorum loss (coordination
   unreadable), an old etcd majority already in emergency mode, `loss_hold`
   on the scope closure, an approval of another plan digest, another action,
   an earlier transition (replay), another policy, cluster or registry, a
   window that is not yet open or has expired, a stale CAS predecessor, a
   non-activation action, a missing guard or guard revision 0, and corrupt
   plan bytes.
3. **Refusals in EXCLUDING** (the registry stays at EXCLUDING and nothing is
   written): no proof despite quorum loss, despite a valid admin identity or
   despite an old etcd majority; proof from a peer claiming a higher epoch
   (not the proposed launch); a wrong proof (another plan); a partial proof
   (one old launch uncovered); a replayed proof of an earlier attempt; a
   relabelled, unattested proof; a proof of another registry; a proof that
   lists fewer old launches than the plan; a hung stop; a stale guard
   revision or digest in the proof; a missing guard; a guard that moves
   between the evidence check and the CAS of one step (no registry record is
   written; attempt-local step outputs may remain and are re-checked); stored evidence that
   no longer verifies on resume; and the production verifier, which refuses
   with `ErrVerifierUnimplemented`. Coverage continues: a guard change in
   SELECTING, LOCAL_DURABLE or ACTIVATING also leaves the attempt waiting
   without a write.
4. **Gates in SELECTING** (nothing written unless stated): 66's report
   replaced by an equivalent with a proven frontier activates only because the
   verified evidence excludes 66; a missing W close report blocks
   with a recovery evidence report; a survey that names an origin the plan
   did not fence is refused; an unreadable survey waits.
5. **Resume:** an unknown transition and an expired approval window wait
   without writing. A second plan while an attempt is open conflicts.
   Four controllers running one attempt at once end with one activation at
   revision 7; a process that dies after storing its evidence resumes with
   that stored evidence, not a fresh attestation.
6. **Crash at every step.** Every durable write (registry objects and
   pointers in both stores, step store, mirror, local sync, activator) is a
   crash point. At each point the write is either lost or completed with its
   acknowledgement lost. The process restarts by reopening the registry from
   the surviving stores and repeats the identical apply. Every run ends with
   the byte-identical final record of the crash-free run, the same
   transition, one mirror install, one local sync and one activation.

Every refusal compares a snapshot of the registry record, both registry
stores, the step store, coordination, the local store and the activator
before and after the refused call.

## Survivor restart scenario E02 (EM14)

Status: implemented by task EM14 (`lr3` track of the emergency/membership
split), 2026-12-13, pre-zq3, in `internal/emergency/local/e02_sim_test.go`
and `review1_test.go`.
Run it with `go test ./internal/emergency/local -run E02`. This is simulator
evidence only, not lab evidence for the E02 row in
[Emergency](Emergency.md#planned-validation-and-interruption-outcomes); EW1
owns the lab run. The rules are in
[Emergency, EM14 local-only journal](Emergency.md#local-only-commit-and-visibility).

The world is one survivor 44 of members 44/55/66 with one closure 99 of
volume 11: a journal disk and a separate control disk (both `vfs.Simulator`
behind a step-counting fault wrapper), a 2.0 EMERGENCY_ACTIVE Control that
cites one Selection, and the EM13 boot gate and Authorizer. A relaunch crashes
both disks, publishes a higher Control revision naming the new launch and
runs the boot gate.

1. **Restart.** Two protected operations, one synced but unprotected and one
   unsynced frame; after the relaunch the boot decision keeps generation 23
   and designated node 44, both outcomes are replayed exactly, the unprotected
   frames are reported uncertain and not completed, a frame of the old
   incarnation is refused, and a third operation continues the chain.
2. **Shorter stream, applied tree.** With an `applied/tree` file present, a
   lost last proof, all frames lost, a lost Selection, a lost or corrupt
   witness and the witness of a longer journal each refuse; the refused
   restart writes nothing.
3. **Boot binding.** Refuse, Normal and Barred decisions, the previous launch,
   another Control than the decision's and another generation refuse.
4. **Crash after each sync boundary.** A crash at every write, file sync,
   directory sync, rename and witness step of an operation: the earlier
   outcome is always replayed, a crash on the journal disk never leaves a
   replayed second outcome, a crash during witness publication replays it,
   and the journal completes a further operation after restart. Forty seeds
   repeat acknowledged operations under random data and namespace loss.
5. **Old peers.** 55 and 66 boot barred from the registry's current Control,
   are refused as a rollback when they restore the pre-emergency Control
   against their witness, cannot restart the journal even when old state
   alone tells them "normal", and the survivor's Authorizer (emergency mode
   from the same Control) pins them to the barred incarnation and denies
   their `Data`, `Accepted`, `Receipt` and `Need` frames.

6. **Restart rules** (review round 1). The restart file-syncs every accepted
   frame and object itself, then the directories, and syncs no quarantined
   file; a witness with the same count but another head, two frames at one
   position and a second proof without a predecessor refuse; a proof durable
   beyond the witness is replayed and the witness is durably raised. Outside
   E02, activation over a journal disk that already holds files (the witness
   lost) refuses and writes nothing.

The ENOSPC rows (`TestENOSPCGatesWithoutSuccess`) inject ENOSPC at every
storage step of one operation on either disk: no completion is returned and
the journal stays gated.

## Placement scenarios M01 and F05 (EM18)

Status: scenario definitions, task `o05` (EM18 of the emergency/membership
split, nr3 strand), 2026-12-13, pre-zq3. **Implemented in the simulator**
by EM21 (task `r05`, 2026-12-13) in `internal/recovery/placement` and
`internal/replication/simtest/trace_placement_test.go`, after the EM19 model
and the EM20 record, with the limits listed under
[EM21 implementation](#em21-implementation-of-m01-and-f05). The rules they check are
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


### EM21 implementation of M01 and F05

Status: implemented, task `r05` (EM21), 2026-12-13, pre-zq3, simulator only.
`go test ./internal/recovery/placement ./internal/replication/simtest -run 'M01|F05'`
runs 18 traces on 8 seeds each at rotation 0 (the controller-failpoint sweep
runs each of the 56 `PLACEMENT` failpoints on one seed, rotating the seeds).
Harness: `placement_helpers_test.go`, `placement_catchup_test.go`. Decided
2026-12-13 under the owner's delegation; the owner may override.

**Real code under test.** The placement controller on the RC09 controller
and record store (crashable control root); the RC10 reservation and
activation on the coordination memory backend; every node's promise store;
the kind-28 graph and verifier; `transition.InstallLocal` into a floor-armed
authorizer per node; D's `receiver.Receiver` on its own crashable disk under
the staging view, staging the pinned checkpoint with the RC21 resync and
receiving the suffix from `delivery.Sender`s of A, C and E; the world's
W-slot traffic and `CheckConcurrentHistory` up to `I6`.

**Oracle.** Checked at every controller failpoint: one activated authority
per epoch, all members activated under the same authority, one reserving
attempt for the whole closure, the activated pair in R of every member, no
successor view without an activation, D in R only after D installed a move,
and `V1` only under the attempt's own activation. The history is checked at
the end of every run.

**Deviations from the common setup and harness glue.**

- The world has five machines; D and E are origins outside R from the start.
  "D pending" runs use a predecessor without D in S that exists as an object
  in coordination, promise stores and authorizers only, with a real policy
  write for D's registry admission. V2 is such an object too (no slots).
- Participants answer by direct calls and persist answers on their own
  crashable disks; control frames go to a per-node placement journal, not
  the node's origin stream.
- The sequencer has no quiesce hook: while A's gate is closed the harness
  submits nothing and counts the write as held.
- No in-place successor install exists in `sequencer.Machine`. Serving after
  `V1` is the committed view at the boundary plus harness-applied writes that
  A's installed authorizer must permit. Slots after `V1` are therefore not
  copied to D, and a catch-up under a later authority (a second move, a fresh
  plan after a partner replacement) or for V2 is a paper receipt.
- The pinned checkpoint and its policy frame are issued under the staging
  view (see Takeover, EM21 implementation decisions); the baseline artifact
  is synthetic.
- Crash-path and `PARTNER` attempts are a real reservation, a higher promise
  and an activation from the old R; RC13 runs the real controller for them.

**Per item.** M01.1, M01.2, M01.4, M01.5 and F05.1 to F05.6 run as written
with these limits: M01.2's replay verification compares D's durable head
reference per stream with the holder's last frame (`placement.Ready`; a
forged `Last` is refused against D's real copy), not every frame again, and
the per-stream cuts are read by the harness from the holders' journals, not
sent by the controller; M01.2's X fence is asserted after `I4` as: C has no
replica or recovery-source role in the successor, A, B and D cannot install
or advertise the predecessor again, and D's receiver reopened under the
successor refuses a session for C's predecessor stream and C's frame of it
(`ErrRejected`); C itself holds no promise and no R03 frame of C is sent
through an authorizer (R03 has no R-keyed role); M01.2's "every later slot"
at D and C's pins until
protected release (8r3) are not exercised; M01.4's second move and F05.1's
fresh plan use the paper catch-up (F05.1 and F05.4 stop the fresh plan after
its reservation); M01.5's unsynced copy is a lost copy store, and the
checkpoint that drops C's stream is refused at capture (its slot choices are
in no durable source) before rule E6 is reached; F05.3 runs the second plan
on a second controller store; F05.5 checks `placement.CheckHandoff`, the
rule kz3 will call; F05.6 begins an otherwise valid plan (checked valid with
the pair reachable) with A and B cut off and requires the refusal reason
`pair`, before and after the move. M01.3 covers every row of the crash table; `I7` with an
unpublished outside-origin head slot is not exercised (the quiesce lets
every issued slot publish), and D crashes as a new incarnation three times
per run, then as a staging-store crash (a `sim.Node` has 16 lifetimes).

## Snapshot scenarios S01 and S02 (SN08 step lists)

Status: step lists from task SN08, 2026-12-13, pre-zq3. *Decided 2026-12-13
under the owner's delegation; the owner may override.* S01 is implemented by
SN10 (task 315) in `internal/replication/simtest/trace_s01_test.go` on the
seed set `{1,2,3,5,8,13,21,34}`; the deviations are listed under
[S01 implementation notes](#s01-implementation-notes-sn10). SN11
implements S02 (`simtest/trace_s02_test.go`). The
protocol is the
[barrier, hold and release addendum](Backup-policy.md#barrier-hold-and-release-protocol-sn08-addendum).
This is simulator evidence only, not lab evidence for the S01 and S02
[integration rows](../Integration-tests.md#integration-test-matrix).

**Shared setup.** N0 = A, N1 = B, N2 = C, one closure and one volume,
S = R = {N0, N1, N2}. Each node's pool is a real directory. A test allowlist
names one data, one journal and one control entry per node (9 entries). The
external snapshot tool is harness glue: it copies each listed directory into
a snapshot directory, assigns a deterministic GUID from the seed, and sends a
hold-ack. K1 and K2 are owner-origin writes that are published and durable on
all three nodes.

### S01: restore one old replica versus intentional whole-closure rollback

1. Request a barrier for set S1. Check `B0`–`B5`: one kind 24 `REQUESTED`,
   `CUT` and `RELEASED` each on A's stream, nine kind 25 records, `SNAPSHOT`
   pins at the `CUT` floors, and admission reopened.
2. Build the manifest and inventory for S1, seal it with the test key, mark
   every component `RECEIVED_VERIFIED`, and write kind 26 REPLACE. Check that
   `BACKUP` pins now sit at the same floors and no `SNAPSHOT` pin is left.
3. Write K3 and K4 after the cut, published and durable on all three nodes.
4. **Stale replica.** Stop C. Restore C's components from S1 into new
   directories with publication disabled. The validator accepts the set and
   classifies it as the rejoin route. C catches up under the current
   authority. Oracle: C's view holds K1–K4 exactly once; the authority,
   generation and pins are unchanged; C published nothing while it was
   recovery-only.
5. **Intentional rollback** through
   [RESTORE_BASELINE](Backup-policy.md#rollback-through-restore_baseline).
   Stop the closure and exclude every launch with `guard-recorded-stop`
   (harness glue). Restore the whole closure from S1 into new directories on
   all three nodes; the validator accepts it. The evidence report offers
   `RESTORE_BASELINE` for S1; build the rollback plan (cut = S1's cuts,
   baseline = S1's checkpoint digest) and approve it through `loss-approve`
   with request `action` `restore-baseline` and the `restore-baseline ...`
   confirm text; the token acknowledges the choice's `excluded_slots` (2: K3 and
   K4, one grant slot each); run `L1`–`L7`. Oracle: kind 19 on new A and B, a new generation, a view holding
   K1 and K2 only, K3 and K4 in the excluded, preserved suffix and never
   replayed (`CheckHistory` over the new lineage), K3's and K4's IDs refused
   as fresh requests, and the pre-rollback trees byte-identical in their
   preserved copies. Negatives before `L1`: `loss.Preview` on the same
   non-`BLOCKED` report is refused (no `ACCEPT_LOSS` offer); no
   `RESTORE_BASELINE` is offered while one launch lacks a positive route or
   before the validator accepted the set; `loss-approve` with `action`
   `accept-loss` on the rollback plan is refused (no `ACCEPT_LOSS` offer);
   `loss-approve` with `restore-baseline` and the `accept-loss ...` confirm
   text is refused.
6. **Negatives,** each with no restore, record or pin change and the reason
   named: a missing component (one storage entry removed), a mismatched
   dataset or snapshot GUID, a foreign run UUID, a manifest whose checkpoint
   differs from the `CUT` record, a broken seal, and a restore target that is
   a live directory of an admitted replica.
7. **Barrier faults.** For each of `B1`–`B4`: a deadline expiry and a crash
   of A. Check one kind 24 `ABORTED` with the matching reason (after a crash
   written by the next A before it grants); admission reopened; pins kept
   when `CUT` was written and absent otherwise; a later hold-ack refused with
   `barrier-aborted`; no kind 26 REPLACE accepted for the set; and a DISCARD
   without an approval token refused. A repeated request with the same set
   and digest starts no second barrier; the same set with another digest is
   refused with `set-reused`.

<a id="s01-implementation-notes-sn10"></a>
**S01 implementation notes (SN10).** *Decided 2026-12-13 under the owner's
delegation; the owner may override.* The simtest world admits D and E
outside R, so the allowlist has 11 entries: the 9 above plus one `control`
entry each for D and E (the SN09 coverage rule). K1 to K4 are written by
origin D, because owner-origin writes have no origin runtime in that world.
The journal tree of A, B and C holds an origin-source copy of every closure
stream, appended from the world's durable frames. Kind 26 REPLACE is
appended to the barrier log directly, because the `backup-release` operation
does not exist yet. The restored C catches up by appending the current
frames to its restored copies (identical bytes are idempotent, different
bytes are refused), not through R15/R16 transport. The world's machines keep
running; "stopped" is the validator's node state. The step 5 oracle checks
kind 19 on new A and B, a view of K1 and K2 only, K3 and K4 excluded, old A's
copy refused as a returning member (`loss.CheckReturning`), tag-1 identities
barred and the preserved trees unchanged; it does not run `CheckHistory`. A
further step 6 negative removes a stream from the restored journal; others
cut a restored stream short of its cut, change the coordination export,
alter the checkpoint object, give the `CUT` and `RELEASED` records another
authority hash, and restore a forked history of the same streams whose
frames are not the slot mapping's (review round 1). Step 7
is not repeated: SN09's `internal/snapshot/barrier` `machine_test.go` and
`crash_sim_test.go` cover the barrier deadlines, crashes, late acks and set
reuse.

### S02: older coordination restore while the old members remain

1. From the S01 step 2 state, save the coordination memory backend at its
   current revision (R0). No identity-namespace serial is allocated yet.
2. Run the S01 step 5 rollback. It allocates serial 1 and generation G1 at
   `L2`, installs new authority, and moves epochs and promises above R0.
   Write K5 under G1.
3. Restore the coordination backend to R0 with a test-only revision hook,
   while N0, N1 and N2 keep their disks and control roots. The restored
   registry's serial counter is back at 0.
4. Oracle, over all eight seeds:
   - every node's startup floor stays at the post-rollback floor; a grant
     reissued from R0 is refused and no acceptance, choice or receipt is
     recorded under it. The oracle runs at three points of the restored
     registry: below the floor (R0's own state, refused by the counter
     floor `Ef`), at it (the first reissue, which with step 2's single
     allocation already equals the floor) and above it (the second
     reissue). At and above the floor the refusal is the retirement of
     the pre-rollback authority's volume that every node wrote when it
     installed G1's kind 19
     ([mechanism 1](Backup-policy.md#stale-clients-after-an-older-coordination-restore)),
     and it still holds after every node restarts against the reissued
     grant (`TestS02ReissueAtOrAboveFloorRefused`, task v15);
   - a stale view of the pre-rollback authority cannot get a request
     accepted: the harness replays a message N0 sent under that authority
     before the rollback (a held bus message), and restarts N0 with a stale
     cached authority view; `authz` refuses both under the superseded
     authority;
   - a client bound to the pre-rollback authority is refused before path
     resolution and must remount;
   - a second rollback through `RESTORE_BASELINE` (stop, exclude, plan,
     approve) on the restored registry is reissued serial 1, which is not
     above `observed_max_serial` 1 (from G1's kind 19), so it holds at `L2`
     with `registry-rollback` and nothing after `L2` runs;
   - `loss.Preview` refuses an accept-loss plan, because the closure is not
     `BLOCKED` and nothing offers `ACCEPT_LOSS`.
5. **Negative.** A mutant that accepts a grant at the old epoch after the
   restore must be refuted by the oracle on at least one seed. A second
   mutant keeps its floor but drops its retirement entry; the oracle must
   refute it at the floor (it installs the reissued authority) and flag no
   other node.
6. **Recovery.** With the registry's serial counter moved past
   `observed_max_serial` (harness glue) and a new rollback plan approved,
   `L2` passes and a new generation G2 is installed; the authority of R0
   and of G1 is never reused.

The `Restore` action of `spec/tla/Coordination.tla` requires every
controller to be stopped. S02 restores while the nodes keep running, which
goes beyond what that model covers; the sim oracle, not the model, carries
that case.

Mapping: the snapshot tool, inventory, seal key and coordination revision
hook are harness glue; the barrier machine (SN09), validator (SN10), RC15
rejoin, RC17 loss machine and coordination fake are the code under test.
