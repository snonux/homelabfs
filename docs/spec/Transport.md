# Replication transport 1.0

> **What:** Replication transport 1.0: address identity, envelope, handshake,
> bounds and normal control carriage. **When:** Before changing
> internal/transport. **Sections:** Address identity and admission; Exact
> envelope; Handshake and session ownership; Bounds, revocation and protocol
> integration; Normal control carriage (R01 addendum); Normal-node lifetime;
> Simulation dependencies. This summary is not normative; the text below
> decides.

All-origin boundary (`cz3`): the implemented 1.0 envelope/negotiation and old
role authorization remain scoped local capabilities. The successor
[normal protocol](Replication-protocol.md) adds exact origin/grant/slot, durable
source and selected-result semantics; it is not implemented by these tags.
`ez3` must version/validate new messages before use. The future Authorizer must
distinguish origin, sequencer, designated memory recipient and historical
forwarder; normal origin admission includes nodes outside replica placement.

`ez3` adds explicit [normal3 representation helpers](Normal-format.md#transport-and-observation-seams),
with an indivisible component capability descriptor and preserved creator bytes.
The current Endpoint handshake remains strictly1.0 and does not negotiate or
dispatch normal3 traffic. Normal publication remains closed.

Implemented by `internal/transport` for disposable synthetic testing. This is a
socket/session boundary for [Replication-protocol](Replication-protocol.md),
not an implementation of its stream state machine, acceptance ledger, continuity
proof, fencing, or workload publication. `internal/normalnode` supplies a separate
normal-node startup caller; the disposable local CLI remains a separate fixture.
No lab deployment, WireGuard policy validation, native compatibility gate or
normal distributed service readiness is claimed.

## Address identity and admission

`Network` supplies context-aware numeric-address `Listen` and `Dial` operations,
returning ordinary `net.Listener`/`net.Conn` sockets with exact numeric local and
remote addresses. A simulator can replace the network without replacing session
validation. `TCP` binds only the configured host IP, binds the outgoing source IP,
and dials only the selected approved numeric destination/port. DNS, wildcard,
IPv4-mapped IPv6, address zones, multicast, and unspecified addresses are rejected.
An ephemeral local port is supported for disposable tests. No route or alternate
interface fallback exists. Returned socket addresses are independently checked.

Each connection checks its observed host against the immutable static cluster
registry and its claimed node. Both endpoints explicitly compare the cluster
UUID and exact registry revision. The local identity must already be admitted at
the configured host address. WireGuard authenticates the host only under the
external routing, AllowedIPs and firewall assumptions in [Security](../Security.md).
TCP cannot inspect a WireGuard public key or prove the ingress/egress interface;
these assumptions still require deployment validation. No custom authentication
scheme is introduced.

The first successfully authenticated peer incarnation is pinned for this local
Endpoint lifetime. Disconnect and registry replacement retain that pin. A new
UUID cannot supersede a known peer lifetime merely by connecting. The future
recovery/coordinator caller must explicitly install an externally reconciled
`ExpectIncarnation` before changing a pin. That call closes all existing classes
for the peer, does not clear revocation, does not prove fencing or accepted-tail
continuity, and supplies no serving rights. A newly started Endpoint has no
knowledge of prior peer lifetimes and must remain RECOVERING until the protocol
layer reconciles them; this in-memory pin is not durable anti-rollback evidence.

## Exact envelope

All integers are unsigned big-endian. UUIDs are raw 16-byte nonzero semantic
identities. Protocol 1.0 has no optional features or flags. Unknown versions,
message/class tags, reserved bits, malformed identities and trailing bytes fail
closed. An envelope has the following fixed 144-byte header:

| Offset | Size | Field |
|---|---:|---|
| 0 | 4 | Total frame bytes, including length and header |
| 4 | 4 | ASCII `HFST` |
| 8 | 2 | Protocol major = 1 |
| 10 | 2 | Protocol minor = 0 |
| 12 | 2 | Message tag |
| 14 | 1 | Connection class |
| 15 | 1 | Reserved = 0 |
| 16 | 16 | Session UUID |
| 32 | 16 | Connection UUID |
| 48 | 16 | Source node UUID |
| 64 | 16 | Source daemon incarnation UUID |
| 80 | 16 | Destination node UUID |
| 96 | 16 | Destination daemon incarnation UUID |
| 112 | 16 | Correlation UUID |
| 128 | 16 | Stream binding UUID |
| 144 | remainder | Body bytes |

Tags 1–21 are respectively HELLO, HELLO_OK, OPEN_STREAM, RESUME, READY, DATA,
ACCEPT_REQUEST, ACCEPTED, RECEIPT, PROGRESS, NEED, FETCH, ARTIFACT_CHUNK, CREDIT,
WAIT, STATUS, STATUS_REPLY, ERROR, CLOSE, PING and PONG. Classes 1–3 are control,
live-data and bulk. DATA uses live or bulk, ARTIFACT_CHUNK uses bulk, ERROR/CLOSE/
PING/PONG may use any class, and other established messages use control.

Only HELLO may omit a session or destination incarnation; control HELLO starts
without a session. Every stream message (OPEN_STREAM through STATUS_REPLY)
requires a nonzero binding. Connection/correlation and both node/source
incarnation identities are always mandatory. Established dispatch compares all
session, connection, source/destination and incarnation identities and the class
against the authenticated connection. Correlation is never an operation ID.

The decoder reads exactly four length bytes before allocating. It rejects any
length below 144, above the configured limit or above the absolute 16 MiB cap.
`Decode` returns a view into its input; `ReadFrame` owns the allocated bytes.
`Send` takes an owned copy before queuing. Caller mutation during Send is invalid.
Transport does not reinterpret journal creator IDs or serialize journal records
a second time: a DATA body can retain the exact original journal bytes. Complete
journal/graph/stream validation belongs to the mandatory protocol Authorizer.

## Handshake and session ownership

HELLO and HELLO_OK have an exact 48-byte body:

| Body offset | Size | Field |
|---|---:|---|
| 0 | 2 | Journal major = 1 |
| 2 | 2 | Journal minor = 0 |
| 4 | 8 | Installed registry revision |
| 12 | 4 | Maximum complete message bytes |
| 16 | 4 | Maximum queued messages |
| 20 | 8 | Maximum queued bytes |
| 28 | 4 | Maximum queued operations |
| 32 | 16 | Cluster UUID |

Both endpoints send HELLO. The dialer supplies a fresh connection/correlation;
the acceptor's greeting echoes these and authenticates the reverse direction.
The acceptor selects the componentwise lower limits in HELLO_OK and allocates a
fresh session UUID for control. The dialer validates and confirms that exact
HELLO_OK with reversed endpoint identities. The acceptor installs the session
before echoing a final HELLO_OK; the dialer installs it after validating that
confirmation. The full handshake has one bounded deadline. No control session
is exposed before confirmation; duplicate control sessions are rejected.
A session whose control connection has stopped is no duplicate, also before that
connection is cleared away; clearing it takes nothing from the session after it.
One whose peer is gone unnoticed stays one until its read timeout.
Simultaneous control dials may both fail closed and require the caller to retry.

Additional live/bulk connections repeat the full handshake, naming the exact
control session and both live incarnations. Unbound or stale connections fail.
Closing/losing a control socket invalidates all sockets in its session. Losing a
data socket leaves control alive. A new control connection always creates a new
session. Reconnect retries only the same pinned destination, with bounded
exponential backoff, finite attempts and caller cancellation; it does not resume
stream readiness or infer retained bytes from a previous socket.

## Bounds, revocation and protocol integration

There is exactly one framing writer per connection, including during handshake.
Every write has a deadline and serializes the whole encoded frame. Queued plus
currently writing bytes/operations are reserved before encoding. Capacity errors
provide immediate backpressure. Send cancellation closes the socket because
partial delivery is uncertain. Each connection has one bounded reader and an
unbuffered delivery handoff, so the transport retains at most one incoming frame
outside the caller. Peers must exchange timely traffic/heartbeats: an idle read
expires at the configured timeout (maximum one minute). An undelivered frame
also has that bounded handoff timeout; a stalled application closes its socket
and control-owned session rather than indefinitely hiding EOF behind dispatch.
Socket loss during a blocked handoff is detected no later than that handoff
budget, subject to local scheduling. Neither PING nor a
successful socket write creates a receipt, lease or fencing evidence.

Maximum connections includes pending outgoing dials and all unauthenticated
accepted sockets. An accepted socket whose observed source address no admitted,
unrevoked node owns (`cluster.Registry.AdmittedAt`) is closed before it takes a
connection slot, and one source address may hold at most three unauthenticated
handshakes (one per class) at a time (EM23, SEC07). Decided 2026-12-13 under the
owner's delegation; the owner may override. These are resource rules only: the
handshake still checks the claimed node against the observed address. Pending
dials have deadlines and are cancelled/drained on shutdown. A queue permits at most 1024 messages/operations and 64 MiB; the product
of configured connections and queued bytes cannot exceed 128 MiB per Endpoint.
Incoming frame storage is separately bounded by connections × maximum message
bytes, also at most 128 MiB. Kernel socket buffers, caller-owned frames and future
protocol retention budgets are outside these transport-owned byte budgets.
Accepted-connection notification storage is bounded by the connection cap.

`Revoke` blocks new connections immediately, closes all active/pending identified
classes and prevents queued dispatch. Registry replacement requires a strictly
newer revision in the same cluster, validates local admission, cancels pending
dials, and closes every session/handshake before resetting explicit revocations.
Authorization is checked again after a protocol callback and before delivered
traffic is returned, so a callback cannot restore revoked admission. Already
transmitted bytes cannot be withdrawn: receivers must independently enforce
installed protocol authority and revocation when accepting or applying work.

`Authorizer.Check` is mandatory for every stream message in both directions.
Absent authorizers deny all stream traffic. The callback must be bounded,
nonblocking, concurrency safe and a validation check without side effects; it
may run more than once for incoming messages. It must validate the exact stream
binding, full generation/configuration/epoch/term, per-volume assignments,
installed authority/promises, readiness/continuity, graph dependencies and any
fresh receipt/acceptance restrictions. Transport authenticates the current
forwarder; that identity need not equal an immutable historical frame's creator.
The callback must distinguish historical forwarding from fresh proposals and
fresh reporter evidence. No default permissive protocol implementation exists.

## Normal control carriage (R01 addendum)

Status: specified by task `ny4`/R01 on 2026-12-12. The representation is
implemented by task `oy4`/R02 in `internal/transport/normal_codec.go`
(`NormalControl`, `NormalGreeting`). Since task 135 (2026-12-15) an Endpoint
with `Config.Normal` set (off by default) negotiates and carries it on live
sockets ([Runtime normal sessions](#runtime-normal-sessions-task-135)); every
other Endpoint stays strictly 1.0.
Decided under the owner's delegation; the owner may override. The 1.0 envelope,
tags 1–21, the HELLO body and every existing golden are unchanged.

The normal transport envelope (144-byte layout, protocol 3.0) gains one tag:
**22 CONTROL**. Its body is exactly one
[`HFSNCTL` control body](Normal-format.md#control-bodies-r01-addendum). The
existing DATA, ACCEPTED, PROGRESS and STATUS_REPLY seam with `HFSNREC` bodies
stays as it is. A 1.0 envelope carrying tag 22 is rejected.

Tag 22 is gated by a capability feature. `HFSNCAP` with `features` = 1 stays the
representation-only descriptor of the ez3 helpers. A runtime normal Endpoint
requires `features` = 3 exactly (bit 0 is normal records, bit 1 is normal
control). Any other value, or a peer without bit 1, fails before stream traffic.
`SessionManifest` repeats the exact negotiated bytes so that READY binds them.

Feature bit 2 (r15, 2026-12-24) adds the transaction request kinds 40 to 46
([Normal-format](Normal-format/02-control-async-release-transition.md#transaction-request-bodies-r15)).
It says that a node knows the kinds, not that it serves them. With it the
descriptor has `features` = 7, and everything below that names 3 holds for 7
too. No key offers it: every daemon offers 3 with the bytes of before.
[Versioning](Versioning.md) rules 3 and 4 hold: 7 and 3 are never lowered to
each other, so a node that offers 7 has **no session** with one that offers 3.
Before a key may offer it, every node must run a version that knows the bit, and
all nodes then change together, as with any normal wire change.

Feature bit 3 (r15 slice 4d-2, 2026-12-24) adds the two kinds of the one order, 47 and 48,
since 2026-12-30 also 58 and 59 for the starts of a recovery
([Normal-format](Normal-format/02-control-async-release-transition.md#the-one-order-of-a-and-b-r15)),
and phase grants (records 40 to 53) as live DATA. It needs bit 2, so the descriptor has
`features` = 15, and all that is said here of 7 holds for it too: no key offers it, and it
is never lowered, neither to 7 nor to 3.

Feature bit 4 (value 16) is that of the takeover session (`ad5` T6, 2026-12-25). Its descriptor has
`features` = 18: bits 1 and 4, no records. It is a session of its own beside the normal one, whose descriptor does not change, and
it alone carries the control kinds 49 to 57, on the control class
([Takeover, part 12](Takeover/12-participant-messages.md#the-takeover-session)). Only an `Endpoint` with
`Config.Takeover` (off by default) dials and takes it, `DialTakeover` and `AcceptTakeover`; any other refuses it as before. No Negotiator names it.

Feature bit 6 adds **tag 23 FRONTEND** only with `features` = 67, the
base runtime plus this bit, or 79, the one order (15) plus this bit. Both HELLOs and session manifests must agree.
67 carries ordinary records and controls, including retention,
and excludes transaction and one-order features, which 79 has. Both exclude takeover and restart features. The
[M1 profile](../design/Core-client-io.md#m1-for-one-disposable-volume)
uses the control connection of that same normal session. The codec alone
enables no caller. The authorizer must require READY, the exact installation
and the A and C roles in the indicated direction.

- A sends a call to C before origin admission. C sends the reply. A sends
  positive observation only for the final reply of that RPC. Absence of
  confirmation never releases a reader. C echoes the same ID and digest with the
  header reversed only after releasing the RPC. A must check that echo before
  reporting completion to the lab client. C remains the sole origin for the
  call. A transport ID confers no right to repeat an uncertain mutation.
- Each body starts with `HFSNFWD1`, a one-byte subtype (1 call, 2 reply,
  3 observed), a normal control header and a nonzero call UUID. Session
  and both launches match the envelope, closure equals Binding, and the UUID
  equals Correlation. Fields use big endian. CRC32C covers all preceding
  body bytes. The fixed layouts are in `transport/frontend_codec.go`.
- Each call carries a fresh ID, the RPC's nonzero XID and step 1 through 8,
  credentials including up to 16 supplementary groups, and exactly one
  object command. The only operations are GETATTR, unreferenced LOOKUP,
  guarded CREATE, READ, WRITE and Sync. Names preserve up to 255 bytes,
  writes carry up to 16 KiB, and reads ask for up to 64 KiB.
- The reply reverses the header and names the call by ID and SHA-256 of
  its entire body. It carries the operation and a matching result or an
  error alone. Observed reverses the reply header and names the reply by
  ID and SHA-256 of its entire body. The session owner checks uniqueness,
  step order, and completion against the outstanding reply.

R02 fixes the carriage (decided 2026-12-12 under the owner's delegation; the
owner may override). A runtime HELLO and HELLO_OK use the protocol 3.0 envelope
on the control class with a 72-byte body: the 48-byte HELLO layout above with
journal major 3 and minor 0, then the exact 24-byte `HFSNCAP` descriptor with
`features` = 3. The limits must admit this 216-byte HELLO. The 1.0 HELLO body
and its decoder are unchanged and reject journal 3.0. The codec helpers accept
`features` 1 or 3 for the `HFSNREC` typed-frame seam; tag 22 and the runtime
HELLO require 3. A tag 22 frame follows DATA's identity rules (session,
destination incarnation and stream binding required), and the codec rejects a
control header whose sender, receiver or session differs from the frame's
source, destination (with incarnations) or session.

The class is fixed by control kind, and any other class fails:

| Class | Control kinds |
|---|---|
| Control | `SessionManifest`, `SessionReady`, `Durable`, `Published`, `FormationVote` (kind 11, z45), `EarlierDataChecked` (kind 14, 9d5) |
| Live | `Request`, `RequestReply`, `Cancel`, `CancelReply`, `ReadRequest`, `ReadReply`, `SnapshotAsk` and `SnapshotAnswer` (kinds 12 and 13, bb5), `PlacementSummary` (kind 20, W6), `PlacementAck` (kind 23, W6), the transaction kinds 40 to 46 (r15), `OrderKnown` and `OrderCertificates` (kinds 47 and 48, r15) |

Ordering:

- Grant DATA from A to O uses the same live connection as that pair's
  REQUEST/CANCEL exchange, so each direction stays ordered.
- `Durable` may overtake the DATA frames it covers. M binds it only once it
  holds those frames; until then it waits, at most 64 per session.
- A live message may overtake its sender's READY. A receiver that has sent its own
  READY keeps it, at most 64 per session, and checks and handles it after the
  peer's READY. One more closes the session, with a security event; one that only
  waits gives none. What waits ends with its session, and a later session with
  the same ID does not get it.
- `OrderCertificates` for a grant whose memory is B, and the frame that opens that slot at B,
  go one after the other on the live connection; so do B's acceptances and an `OrderKnown`
  that B says after them. A `DURABLE` is not sent for a phase choice or result (r15).
- Bulk carries historical forwarding and catch-up. With
  `all_origin_retention` it carries a creator's own frames
  ([W3 daemon wiring](Checkpoints-W3-daemon-wiring.md#transport)).
  A READY replica of every volume may request a checkpoint from the
  sequencer (`StageRequest`, kind 32). The sequencer returns `StageChunk`
  (kind 33) on that bulk connection with the request correlation. Without
  a configured holder it answers `NOT_HELD`. Only tests configure staging.
  A 4 MiB chunk travels in pieces that fit the message limit, 1 MiB in the
  daemon, one queued at a time
  ([Staging control bodies](Normal-format/02-control-async-release-transition.md#release-anchor-policy-and-staging-rc05-addendum)).
  The holder replies beside its reader, so a reply holds up no frame. A single
  read of 4 MiB and the way of its first piece that together take longer than
  half of the idle limit can end the connection. A request opens the connection if none
  runs, and delivery takes that one over: a second one would end the first. The
  transfer runs beside the steps of the catch-up. The end of its round cancels it, but not
  between the first changed copy and ROOT. The daemon does not start resync.

The future Authorizer checks each control kind against the roles that
`SessionManifest` granted, and denies anything else:

- `Request` and `Cancel` go from ORIGIN to SEQUENCER;
- `Durable` goes from ORIGIN to MEMORY;
- `Published` and the replies go from SEQUENCER;
- `ReadRequest` goes from READER to SEQUENCER;
- `FormationVote` (W1, z45) needs no READY and no declared role: PREPARED
  goes only to the installed sequencer and COMMITTED only from it, on the
  sending launch's negotiated session under the installed authority
  ([Replication protocol](Replication-protocol.md#authenticated-formation-w1-z45));
- `EarlierDataChecked` (9d5) goes only to the installed sequencer and needs no READY: it
  follows the sender's own, before the sequencer's may have arrived;
- `SnapshotAsk` (bb5) goes only from the installed sequencer to its owner
  partner and `SnapshotAnswer` only back, and only on a lifetime with the
  snapshot barrier's key;
- `PlacementSummary` (W6, q15) goes from ORIGIN to the installed SEQUENCER,
  `PlacementAck` back. Only a lifetime that exchanges summaries
  (`all_origin_placement`) may send either or take an ack; any other drops an
  incoming summary and keeps the session. The codec carries the summary's body
  opaquely, up to 16 KiB; the collector checks it
  ([W6 wiring](Preferred-owner-W6-wiring.md));
- the transaction kinds (r15) pass only on a session that negotiated feature bit
  2: 40 to 43 from ORIGIN to SEQUENCER, 44 to 46 back. A sequencer without a
  transaction service answers each ask with `TransactionRefusal` and keeps the
  session;
- `OrderKnown` goes only from the installed owner partner to its sequencer and
  `OrderCertificates` only back, on a session that negotiated feature bit 3;
- `OrderStart` goes only from the installed sequencer, to any node of the authority, and
  `OrderStartProven` only back, on such a session too;
- a phase grant (records 40 to 53, live DATA) needs bit 3 too. It goes from the installed
  SEQUENCER to the ORIGIN that it names, or, if that is the sequencer itself, to the owner
  partner as its MEMORY, and it names the right memory;
- until both READYs arrive on the current session, only `SessionManifest`,
  `SessionReady`, `FormationVote`, `EarlierDataChecked` and historical-forwarding DATA are
  allowed. Every other
  stream message needs both READYs.

A control body never authorizes historical forwarding: it is not a creator
record.

### Runtime normal sessions (task 135)

`transport.Config.Normal` turns an Endpoint into a runtime normal Endpoint. It
is off by default: unset, the Endpoint sends and accepts only the 1.0 HELLO and
envelope and offers no normal capability, whatever its Authorizer can
advertise (`transport.TestDefaultEndpointOffersNoNormalCapability`). Set, it
requires an Authorizer that is a `Negotiator` and limits that admit the
216-byte normal HELLO. Defaults recorded 2026-12-15 under Paul's standing
rule ("always assume the default": fail closed, smallest scope):

- The control connection's HELLO and HELLO_OK use the 3.0 envelope with the
  72-byte runtime greeting, carrying the descriptor the Negotiator advertises.
  Only features 3 is offered (7 or 15 after the switches that no daemon calls, r15); without an advertisement (for example no
  installed authority) nothing is offered and every control handshake fails.
  Each side requires the peer's descriptor to equal its own. A normal Endpoint
  refuses a 1.0 control greeting and a 1.0 Endpoint refuses the 3.0 one.
- Live and bulk connections keep the 1.0 handshake, because the codec carries
  the runtime greeting on the control class only. They bind to a control
  session that negotiated the capability and carry only 3.0 envelopes after
  it. On a normal Endpoint a live or bulk connection whose control session
  is gone, was replaced or is not normal when its handshake completes fails
  that handshake instead of staying 1.0. A default Endpoint never reads a
  3.0 greeting, even when its Authorizer is a Negotiator: a peer that forces
  one is refused before the Negotiator is called.
- Once the control session is installed, the handshake binds it with the
  Negotiator (`Negotiate` with the peer's descriptor): the acceptor before its
  final HELLO_OK, the dialer before `Dial` returns and its reader starts. A
  peer's first stream frame therefore never meets an unbound session, which
  the Authorizer would deny (closing the socket). A refusal fails the
  handshake. The session's owner may repeat the binding: the normal-role
  Authorizer accepts a repeat by the same launch of a session it has not
  declared yet, and refuses any other rebinding.
- Every frame after the handshake is a 3.0 envelope: tag 22 CONTROL on the
  class its kind fixes, and the `HFSNREC` typed frames. 1.0 PING, CLOSE and
  ERROR are not sent on a normal session, so an idle normal session expires at
  the configured read timeout. Only with `features` = 67 or 79 does each side send
  an empty PING on every connection that wrote nothing for a third of that
  timeout (Correlation = Connection, no Binding); the receiver checks its
  identities and drops it, without a PONG. A build of `features` 67 from before
  2026-12-27 refuses that PING, so all three nodes run the same build. `Conn.SendNormal` sends an exact envelope its
  owner built; its identities must be the connection's own, and the
  Authorizer checks it as for `Send`.

## Normal-node lifetime

`normalnode.Start` loads the static registry and validates local admission, then
calls durable `cluster.Start` before constructing any Endpoint/listener/session.
A fresh node is RECOVERING; no workload service is created here. The held
Lifetime persists until transport workers and explicitly attached services have
drained. An attached closer failure preserves exclusive lifecycle admission,
including a process-lifetime reference preventing garbage collection from
releasing the lock. Such a node requires process exit/inspection; retrying Close
does not release an uncertain lifetime. Failed listener startup closes transport
before releasing local exclusivity. The local fixture CLI does not use this
normal-cluster startup path or fabricate normal membership/fencing evidence.

## Simulation dependencies

`Config.Clock` supplies every transport timer and bounded context, including
handshake/dial, socket read/write deadlines, dispatch handoff and reconnect
backoff. Nil retains real-time behavior. An injected Network must interpret
socket deadlines on the same time source. `Config.Random` supplies connection,
correlation and session UUID entropy; nil retains cryptographic randomness.
Fixture readers must be concurrency safe and deterministic under their documented
caller ordering. Neither dependency grants identity or protocol authority.
The explicitly controlled in-process fixture and its limitations are documented
in [Simulation](Simulation.md).
