# Normal replication, commitment and visibility, part 2 of 5: Committed reads; R10, R11 and R20 daemon wiring

> **What:** part 2 of 5 of
> [Normal replication, commitment and visibility](../Replication-protocol.md),
> lines 448-901 of the old single file, moved unchanged except rebased links
> (task v55). **When:** for committed reads, caches and barriers, the
> all-origin adapter (R10), the daemon wiring and serve path (R11) and 4r3
> acceptance (R20). **Sections:** All-origin adapter (R10 part 2); Daemon
> wiring (R11, first slice); Daemon serve path (R11); An origin after its
> session (1d5); 4r3 acceptance through the node wiring (R20). This summary is
> not normative; the text below decides.

<!-- moved text below, unchanged except rebased links (task v55) -->
## Committed reads, caches and barriers

Every admitted node can accept reads of every volume. Initially nonowners route
the observation to A's committed logical view; they may not answer from their
own stale applied tree. This read routing does not route remote writes into
owner-local durable commitment. A's RAM view covers bytes/extents, overlapping
writes, truncation/zero-fill/holes, sizes, object and entry revisions, directory
entries, links/aliases, symlinks, permissions, timestamps and open-unlinked/home
lifetimes. It combines a verified durable baseline and ordered committed overlay;
this is not a bytes-only cache. Planning and access checks use the same view.

A captures V under the closure gate for each read/lookup/getattr/readdir/access.
The answer is an atomic observation of a committed cut at least as new as that
capture, never staged or partially applied backing data. A read invoked after a
completed write must include it. Reads concurrent with publication may linearize
before or after it. Generation-bound handles and foreign aliases carry home and
closure dependencies. No raw backing-file passthrough bypasses this rule.

The protocol requires a positive frontend view barrier for **all admitted reader
and writer domains**, including independent FUSE clients and every cached alias,
9p mount, descriptor and mmap domain. Before exposing a new cut or returning
success, close conflicting old-generation observations, drain in-flight reads,
invalidate/update their data and metadata, and obtain positive acknowledgements
before reopening them on the new generation. Entry TTL zero and daemon gating
alone do not intercept cache hits. Dirty mapped/writeback data must be drained
through ordered origin requests before a conflicting grant is frozen; the
frontend must stop new conflicting dirtying while that gate is held. The grant
wait must not hold a lock needed by such drain requests. Failure to drain or
positively exclude a domain gates the affected closure; a timeout cannot stand
in for an acknowledgement. A disconnected client is still a domain to fence.

This is a required interface, **not an implemented cache algorithm or evidence
that native FUSE/9p can supply it**. `fz3` and the platform gates must choose and
validate concrete mechanisms, including mmap, before normal publication. A
platform lacking them remains unsupported, rather than gaining stale reads or
a blanket single-client substitute. Same-guest advisory locks remain application
coordination only. Crash takeover additionally requires positive old-domain
fencing; an etcd lease/UUID/TTL provides neither barrier.

File, directory and conservative volume BARRIER requests enter the same sequencer
queue as grants and capture an exact selected cut/source graph across **all
origins**, not merely the caller's local stream. A barrier waits for preceding
slots/results/publication and protects its own origin-local fragment plus the
designated distinct memory copy. A barrier is protected nonmutating evidence,
not a second mutation/recursive COMMIT: A holds the queue cut while O syncs its
exact BARRIER/cut/result and M retains them, then returns that attested result
before the next grant. It covers foreign-home and transaction decision requirements
transitively. Later unsynchronized writes are excluded. O_SYNC,
O_DSYNC, fsync/fdatasync and directory fsync use [Durability](../Durability.md); no
second durable copy or implicit cross-file transaction is added. Requests not
yet submitted by a buffered guest require the verified frontend drain contract.

### Remote Sync (9d5)

`ClientOptions.Barriers` is on only in tests and with `all_origin_nfs_lab` (32, with
[the mount](../../design/Lab-mount.md) 64), on all nodes of one fresh install. Refused with runs, checkpoints or retirement.
O must differ from A. The client queues Sync behind its local mutations and
checks the object and durability scope with GETATTR at A. It takes no handle.
File, data and directory scopes all ask for the whole closure's cut.

The [control messages](../Normal-format/02-control-async-release-transition.md)
require a ready session from O to A, with A also the memory recipient.
A queues one barrier at a time with the grants. While the cut is held,
O syncs its own kind 8 frame. A checks its bytes against the captured cut,
matches its DURABLE in either arrival order and retains the frame before DONE.
Only the origin's matching successful DONE completes Sync. An empty cut needs
no frame in the sequencer. Before the first publication GETATTR cannot
name a cut, so even Sync on the root fails with UNAVAILABLE. A failure to
send the cut ends only that origin’s session. The previous publisher still
gets its answer. GETATTR and Sync share the read deadline. A lost session or
timeout without confirmation is a failure, even if the frame reached disk.

A lost session withdraws a queued barrier and fails the Sync at O. A dispatched cut stays
held until O is back: O then sends CANCEL for it (`origin.Resume`), A gives it up
(`Machine.EndBarrier`), and O drops it with A's answer. That is safe: a barrier changes
nothing, no DONE for it counts any more, and a frame of it on O's disk is verified prefix
only. Meanwhile, after the holder wait, A refuses queued and later writes with UNAVAILABLE;
time alone releases nothing, and an O that restarted, or whose authority was installed
again, does not ask. Each client allows 32 submissions and A accepts at most 32 per install,
lost ones too, because the evidence is retained. A full allowance, or a Sync while A still
has another one, gets BUSY. No O = A path, no mount. Test: `TestClientSyncOverSockets`.

### All-origin adapter (R10 part 2)

`internal/replication/allorigin` is the first fsservice all-origin adapter. It
is off by default (its `Config.Enabled` is false; only the client path of the
off-by-default key `all_origin_client_io` builds one, for its reads). It
routes admitted internal (class 2) requests to the origin state machine and a
non-owner's LOOKUP, GETATTR, READDIR, READ (by object, no handle)
and READLINK to A's READ_REQUEST server, passing the newest cut it has seen as
`AtLeast` and refusing a reply that does not answer the request. Three open
owner items were settled on 2026-12-15 under Paul's standing rule ("always
assume the default": the safest default, smallest scope, feature deferred):

- **G-07 (non-owner role): decided, thin role.** The non-owner verifies and
  journals A's grant through the origin state machine and is not a full
  fsservice Service; it never applies application state itself.
- **G-08 (mounted domains): first adapter, empty domains only.** A
  configuration naming any mounted cache domain is refused `Unsupported`. The
  view barrier that lets a mounted domain close or receive publication is
  still open.
- **G-09 (grant representation for application writes): open in part.** The
  adapter itself refuses every application write and every public (class 1)
  request document `Unsupported`, with and without a key. With
  `all_origin_client_io` a client's exclusive CREATE, WRITE, MKDIR, SYMLINK,
  LINK, UNLINK, RMDIR, RENAME, TRUNCATE and SETATTR (explicit times) go past the
  adapter, as class 2 documents (`normalnode/client_intent.go`, tasks 9d5 and tg5;
  [design](../../design/Core-client-io.md)). A denies a plan with another
  intent than the request's `UNAVAILABLE`, before any grant; O's own check of
  the grant stays. UNLINK, RMDIR and RENAME name the objects that O saw at A,
  and O looks again before it asks again. Without the key every REQUEST is refused. A class 1 document names a
  Rename or Link of the transaction API; that never rides in a `NormalGrant`
  ([kinds 40 to 54](../Normal-format/03-placement-and-transaction-kinds.md#transaction-kinds-40-to-54-sn20-addendum)),
  so its refusal stays.

Everything else fails closed: unknown operations and document classes, a read
on A itself (A reads locally), another mount, a handle, a required source cut,
and a READDIR whose directory revision or serving generation changes. The
adapter asks for a page with bit 63 of the cookie set. It lists each entry's
kind and revision, continuing past A's page of 1024 until it fills the caller's
limit or reaches EOF. It discards the whole result on a refusal or a change
of serving generation or directory revision between replies.

### Daemon wiring (R11, first slice)

`internal/normalnode` carries the replication wiring behind
`ReplicationConfig`, whose zero value is off: `Start` then builds no
replication service. The daemon sets it only from the off-by-default
`all_origin` and `all_origin_authority` configuration keys
(`internal/daemoncli`), and the disposable validation daemon (`serve`,
`mount` and the controlled runtime) refuses to serve with `all_origin` set, because it has no normal node start (registry,
transport, role state) and so can never reach READY. Decisions taken on
2026-12-15 as the default under Paul's standing rule ("always assume the
default": fail closed, smallest scope, feature deferred):

- **G-06 (authority installation): local installer file only.** A node learns
  its installed `NormalAuthority` only from a private (0600), canonical local
  file written by an explicit installer, checked like the cluster
  configuration: opened without following a symlink or blocking, a regular
  file of mode exactly 0600, owned by the daemon UID and singly linked. It
  never discovers one from peers, etcd or an allocation. An absent file is no authority: the node stays
  unready, negotiates nothing and serves nothing. A present file that is not
  private, not canonical or for another cluster fails startup closed. The
  installer (task y25) is `homelabfs authority-install`
  (`normalnode.InstallAuthorityFile`, [Configuration](../Configuration.md)):
  first install only, offline, private file linked into place without
  replacing anything and read back through the loader. Replacing an
  installed authority (the R17/R19 transition rules) is not implemented
  and is refused.
- **Session READY.** Each session is negotiated under the installed authority,
  then exchanges `SessionManifest` frames once and `SessionReady` frames that
  name both exact manifests (`record.CheckSessionReady`). A side whose manifest
  lists a missing dependency cannot send READY; a manifest is never replaced,
  so the side reconnects under a new session once the dependency arrived. A
  new session of a peer drops the old one and never imports its READY. A node
  without attached role state (no coverage provider) never becomes READY.
- **Node READY (smallest scope).** A node is READY only with an installed
  authority that admits its launch and a READY session with its dependency: A
  for every node other than A, and B (the owner-origin memory partner) for A.
  With a readiness gate, or with the client path (task 9d5), A has none: remote
  O+A completions need no B, and `OwnerOriginReady` gates A's own.
  Reads are served only when the node is READY and the request arrives on a
  READY session from that session's bound peer, under the same authority and
  closure. Closing a session calls every registered close hook
  (`Replication.OnSessionClose`), and A's read server's
  `sequencer.ReadServer.DropSession`, which drops that session's read gates.
- **A's read server (task v25).** With a read source attached
  (`ReplicationConfig.Reads`, `Replication.AttachReads`; nil by default), A
  builds a new `sequencer.ReadServer` on every install whose sequencer is its
  own launch, bound to that authority, and drops the previous one; any other
  node builds none. The source supplies the committed view, observer,
  namespace view and published history for that exact authority. The
  server is built before the authorizer sees the new authority. A source
  that fails, or an authority the authorizer refuses, fails the install
  closed: every session is dropped and no authority is left installed,
  neither in `Replication` nor in the authorizer
  (`authz.Authorizer.Uninstall`, which also clears installed incarnation
  expectations), so nothing negotiates, is READY or is served until the
  next successful install. A source attached after an install
  (`AttachReads`) that fails fails closed the same way; it stays attached,
  so the next install builds from it again.
  `Replication.Reads` serves only through the READY gate and only through
  the server of the installed authority; before it exists, on a node other
  than A, and after close, a read is refused unanswered. Owner default
  (standing rule): one source per lifetime, and no read server outlives the
  authority it was built for.
- **A's shared stream.** Every Machine call runs under the stream lock that
  the origin's `Place` also takes (`normalnode.SerialStream`); the Machine's
  ledger refuses an install whose context lacks the current call's token
  (outside Sequence, a finished call, or an unrelated caller). The token
  check and the install are one step under the ledger's install lock, and
  Sequence clears its token under that lock before releasing the stream, so
  an install carrying the token cannot run after its call has ended. Each PUBLISHED is recorded in
  A's published history before it is sent (`normalnode.PublishedLog`).
- **G-13 stays at option (a)** in the wiring: the allocator syncs each grant
  before it is sent. Since 2026-12-26 that is the owner's decision and not a
  deferral ([decision 2](01-roles-grants-commit.md#message-schema-addendum-r01-gaps-g-01-and-g-13)):
  the recovery of a mixed chain rests on it. Before that: moving the sync to the FIFO append queue of decision (b)
  was deferred; (a) is the fail-closed choice. Task y25 re-took this decision
  on 2026-12-15 under Paul's standing rule (defer the feature): option (b)
  removes A's grant sync from the send path, so it needs the FIFO append
  queue with its poisoning rule (decision 2, point 3), the
  sync-before-seal/drain/release rules (point 2) and crash tests for an
  unsynced grant frame; until those exist, (a) keeps every sent grant
  durable on A.

- **Role state in a running node (task x25).** With `ReplicationConfig.Roles`
  set (nil by default, and refused unless `Enabled` is set, so it never
  reaches zq3's single-node path; `normalnode.TestDefaultStartBuildsNoRoleState`),
  A builds on an install of a new authority, bound to it and before the
  authorizer sees it: the committed view over a verified baseline captured
  from A's real local store (`normalnode.StoreBaseline`,
  `storage.Store.Capture`; the baseline hash is a domain-separated SHA-256
  over the canonical image and payloads), its planner, the evidence
  verifier, A's shared stream on its real segment journal
  (`normalnode.SegmentJournals`) behind `SerialStream`, the PUBLISHED-first
  history (`PublishedLog`), the sequencer Machine, A's memory recipient for
  remote origins and the read server, which serves from that same committed
  view. A re-install of the identical authority keeps A's closure (its
  Machine, view and published history, which readers' cuts still name); an
  install of another authority, a failed install and `Close` release it:
  its journal source is fenced and its view is closed, returning its
  reservation to the shared `Budget`. A view still retaining published
  claims cannot close before retirement (RC/W). Task y25 (x25 review): such
  a released closure is held, fenced and unreachable with its reservation
  still counted, and retried on every later reset instead of being dropped;
  while one is held, A builds no new closure, so an install of another
  authority fails closed with `BUSY` and installs nothing, and
  `Replication.Close` reports `BUSY` (the node then keeps its lifetime
  pinned for inspection). Every node
  builds its origin on its first READY session with its memory recipient M (A for O != A; B for O = A, on A's shared stream).
  Inbound REQUEST, DATA and DURABLE/PUBLISHED reach the Machine, the
  recipient and the origin only through the READY gate
  (`Replication.Request`, `Data`, `Control`); every Machine and recipient
  call runs inside one `SerialStream.Sequence` call. Session manifests come
  from role state, not from test coverage: A names its newest published cut
  as selected and visible, and each origin lists its staged grants that are
  not yet selected as unresolved. A three-node sim (8 seeds, rotated roles)
  runs an admitted C's create through the real Machine, recipient and
  origin to publication and serves C's READY read from A's committed view at
  that cut. Defaults recorded 2026-12-15 under Paul's standing rule: no
  default trust delegate (a nil `Trust` fails A's install closed); a nil
  `Carrier` refuses every send (the socket carrier is G-01, task y25); one
  closure volume per authority; `Budget` and `Limits` have no default and
  a config without them is refused (the logical view's default limits do
  not fit a small admission budget); one origin per install, gated (durable
  state kept) when its session closes and going on only as "An origin after
  its session" below says; an install releases it for good, its journal
  source fenced, and the next READY session with M builds a new one;
  `StoreBaseline` holds `Exclusive`, the store's writer lock, across
  `Capture` and refuses to capture without one (task y25, x25 review
  exclusion rule): a daemon path that sets `Roles` must pass the lock every
  local writer of that store holds; the
  baseline hash input (domain tag and length-prefixed fields) is pinned by
  `normalnode.TestBaselineHashIsDomainSeparated`; A's closure starts from its committed baseline with no
  trusted selected cut (restoring an existing normal3 history is RC21/W1
  work); retained acceptances and missing dependencies are not yet reported
  in manifests (reconciliation is RC/W work), so nothing is claimed that is
  not held; mapping a request document to a command stays G-09, so
  `Replication.Request` takes the planning input from its caller (with
  `all_origin_client_io` the client path's planner). The
  daemon links `origin` through `normalnode`; `daemoncli` set no `Roles`
  until the serve path of task 435 (below).

- **Session carrier (G-01, task y25).** `normalnode.SessionCarrier` carries
  session manifests, READY and every role message (REQUEST, grant,
  fragment, acceptance, choice, DURABLE, result, selection, PUBLISHED,
  replies and reads). Each travels as one exact normal 3.0 transport
  envelope (`transport.EncodeNormalFrame`, runtime capability features 3,
  binding the closure ID, class fixed by kind) on a `Link` of the
  authenticated session it belongs to, and the lifetime's normal-role
  Authorizer checks it in both directions (`Outgoing` before the send,
  `Incoming` before dispatch), as the socket Endpoint checks every stream
  frame. `Open` binds the session, builds the local manifest, registers the
  link and sends the manifest (the manifest exists before the link is
  registered, task 135); the peer's manifest triggers READY unless a
  dependency is missing. Delivery is
  asynchronous (x25 review): `Deliver` only decodes, matches the transport
  identity and connection to the registered session and queues; one worker
  dispatches outside every Replication, role-state, stream and origin lock,
  and sends take only the carrier's own lock. Defaults recorded 2026-12-15
  under Paul's standing rule: the `Link` is supplied by the caller (since
  task 135, `SocketLink` over a live normal socket session, below); an inbound message
  the Authorizer or Replication refuses closes its session (the peer
  reconnects under a new one), except a READ_REQUEST the read server
  refuses, which stays unanswered and keeps the session; a REQUEST is
  refused without a `Planner` (G-09); a message to the local launch is
  refused (an O = A loopback is no transport session); RequestReply and
  ReadReply go to `Observe` (nil drops them). CANCEL needs `all_origin_client_io`
  and barriers need the test option above. The inbox holds 1024 messages, and a full inbox
  refuses the envelope (`BUSY`) and closes its session. A three-node test
  (4 seeds) carries every message of C's create to publication and C's read
  through the carrier. `daemoncli` constructed no carrier until task 435.

- **The carrier over the live socket (task 135).** A `transport.Endpoint`
  with `Config.Normal` set (off by default; Transport.md, "Runtime normal
  sessions") negotiates HFSNCAP features 3 in its control greeting, binds the
  session with the normal-role Authorizer during the handshake and carries
  only 3.0 envelopes afterwards. `normalnode.SocketLink` is the carrier's
  `Link` over one such session (its control and live connections; bulk is
  not carried) and `SessionCarrier.OpenSocket` opens it: `Open` with the
  negotiated descriptor, then one reader per connection that hands each
  envelope, unchanged, to `Deliver` (the hold-until-Open contract: what
  arrives earlier waits in the transport, within its handoff timeout). A
  connection that ends, or an envelope `Deliver` refuses, closes the session
  and its sockets; a session Replication closes closes its sockets (the
  carrier's close hook); the carrier's `Close` stops its readers, which
  close their sessions. A real-socket test (three nodes, two seeds) brings
  A-B and A-C to READY over loopback sockets and carries C's READ_REQUEST
  to A over the live connection. Defaults recorded 2026-12-15 under Paul's
  standing rule: live and bulk keep the 1.0 handshake (the codec carries the
  runtime greeting on control only); the authz `Negotiate` accepts a repeat
  by the same launch of an undeclared session (the handshake binds, then
  `Replication.Open` binds again) and refuses every other rebinding; no
  PING on a normal session, so an idle session expires at the transport's
  read timeout and the peer reconnects under a new session; `daemoncli`
  constructed no Endpoint, roles or carrier until task 435. The authority installer
  now also requires `--cluster UUID` naming the authority's cluster
  (Configuration.md).

### Daemon serve path (R11)

Task 435, off by default. `homelabfs replication-serve --config FILE`
([Configuration](../Configuration.md)) is the only daemon path that constructs
the normal node start, and only with `all_origin`, `all_origin_cluster` and
`all_origin_port` set; without them it refuses before starting a lifetime,
and `serve`, `mount` and the controlled runtime still refuse `all_origin`.
It builds, in order: the static cluster registry (format 1 file); a fresh
node lifetime (`normalnode.Start`); the `Replication` with `Roles` and its
`SessionCarrier` (`ReplicationConfig.Carrier`: Start builds the carrier and
makes it the role state's carrier, closed before the Replication); and a
`Normal` transport Endpoint whose Authorizer Start supplies from the
lifetime (a `Normal` Endpoint is refused without the wiring or with a
caller's Authorizer). An accept loop pairs each accepted control
connection with the live connection of its session and calls `OpenSocket`;
a dial loop, once per tick, installs the authority file if none is
installed yet (`Node.InstallAuthority`), dials every dependency the node has
no session with and calls `OpenSocket`, and logs READY changes. An
in-process test brings three daemons to READY over loopback sockets, each
building its origin (A's on its shared stream). It mounts nothing and
publishes nothing: nothing is served to a workload. Defaults recorded
2026-12-15 under Paul's standing rule (fail closed, smallest scope):

- **Committed state: an empty baseline.** daemoncli has no normal volume
  store, so A's closure starts from an empty root of the authority's one
  volume, formatted in RAM on each install (`normalnode.EmptyBaseline`,
  the optional `AuthorityCommitted` interface). The disposable local volume
  is never opened, read or exported. Restoring real state is RC21/W1 work.
- **Trust: baseline only.** The trust delegate accepts only the `Baseline`
  phase (of that self-formatted empty baseline) and refuses every other
  phase, so reads, handles, candidates, selection, publication, backing,
  retirement and recovery all fail closed until a real delegate exists.
  Pinned per phase, and in process: a read built on a serve-path A under
  C's READY session (not carried from C over the socket) is refused by the
  delegate at `ReadObservation` (review round 1).
  No `Planner` is set either, so every REQUEST is refused (G-09). Only the
  off-by-default key `all_origin_client_io` changes both (task 9d5;
  [design](../../design/Core-client-io.md)).
- **Resources: fixed.** Origin journals on disk under
  `control_dir/normal-journal` (a fresh journal ID and permission-view ID
  per lifetime, so each lifetime writes a new stream and earlier ones are
  kept), a 128 MiB recovery admission pool (64 MiB per volume), the role
  tests' view limits, transport timeout 30 s, dial tick 1 s, at most 16
  connections and 16 pending accepted half-sessions. A failed dial of a
  peer is retried after tick*2^(n-1) for n consecutive failures, capped at
  30 s, and a successful dial resets it (review round 1). Each paired
  accepted session is opened in a goroutine of its own, so a peer whose
  Open stalls holds no other accept.
- **Who dials.** Each node dials its dependency: A for a node other than A,
  B for A; of the mutual pair A-B only the smaller node ID dials, since a
  second session of a peer replaces the first (`Replication.DialPeers`).
  Only the first registry replication address is used, at the configured
  port.
- **Authority pickup.** The authority names A's and B's launches, and
  every start mints a fresh incarnation, so the authority must be installed
  for the running lifetimes: a running daemon without one reads the file at
  its next dial tick. An installed authority is never replaced (R17/R19);
  after a restart A's or B's old launch no longer matches, the node is not
  admitted and stays unready (fail closed) until a new authority is
  installed into a fresh configuration.
- **First-seen incarnation on A (C's admission).** No reconciliation exists
  to install C's expected incarnation, so A, and only A, installs the first
  incarnation of an admitted node other than A and B that negotiates under
  the installed authority. A's own launch is bound into that authority, so
  A has served every lifetime of that node that could hold a grant of this
  closure. An expectation is never replaced: a later incarnation of C is
  refused until reconciliation (RC work) installs it. B pins nothing.
- **Idle sessions reconnect.** There is still no PING on 3.0, except on the
  M1 lab profile's sessions ([features 67](../Transport.md#normal-control-carriage-r01-addendum)): an idle
  session expires at the transport timeout, and the next dial tick redials
  it under a new session, which never imports READY; the node is unready
  in between. Other profiles have no keepalive. What becomes of the origin:
  "An origin after its session" below.

Not in this slice: a real committed store and trust delegate (the serve
path runs on an empty baseline and refuses every phase but `Baseline`), a
keepalive for idle normal sessions (reconnect only), reconciliation of
incarnations and of the peer's unresolved grants and retained acceptances,
BARRIER routing by default ([remote Sync](#remote-sync-9d5) is for tests and the lab export, CANCEL is routed only with
`all_origin_client_io`), an O = A loopback, replacing an
installed authority (R17/R19), G-13 option (b), the G-09 request mapping
(in part there with `all_origin_client_io`, see G-09 above),
and the adapter's fidelity gap of handle reads, which is carried: the wiring
does not route a mounted frontend through the adapter yet.

### An origin after its session (1d5)

An origin O is bound to its session with its memory recipient M (A; B for the
origin on A). The end of that session gates it. Measured with three real daemons
over loopback (`daemoncli/sessionreturn_test.go`), tick 1 s, timeout 30 s:

| The session ends by | Next session | The origin before 1d5 | The origin now |
|---|---|---|---|
| a lost connection | at the next tick | gated until an install | goes on, if nothing is in doubt |
| 30 s without traffic, also under a longer HELD | after 0.98 s | gated until an install | goes on, if nothing is in doubt |
| the same, with an operation in doubt | at the next tick | gated until an install | the same |
| a restart of A | none | gated until a new authority | the same |
| a restart of B | none for B | B has none; C: see below | the same |
| a restart of C | none for C | C has none; B goes on | the same |

**What a caller sees.** `Submit` on a gated origin returns `ErrBlocked` at once
and registers nothing. An operation already out never ends: `Wait` returns only
when its caller's context does. A barrier not yet attested ends as an error.
Reads go on, and the node is READY; so the daemon logs `origin: gated` while the
gate stays beside a READY session.

**What may go on without an install, and on what proof** (`origin.Return`). All of:

1. *Same authority.* The session is READY under the installed hash. Each install,
   of the identical authority too, releases the origin object.
2. *Same launches.* O's is the process itself. M's is the one that the authority
   names; a session with another is refused, and so is one below the promise
   floor, which `Negotiate` reads again.
3. *Nothing in doubt at O.* Each operation is `Replied`, or A denied it before
   any grant. Each barrier is attested or refused. With `all_origin_client_io`
   neither is a hindrance in doubt: once the session is READY, O sends its
   own durable frames again and cancels a REQUEST without a grant and a barrier (`origin.Resume`;
   [design](../../design/Core-client-io.md), "A holder that stops, goes away or is slow").
4. *Everything acknowledged is still there.* The `Selected` cut in M's manifest
   is the newest slot O replied for, or a later one of the same sequencer.
5. *The ended session is the only reason.* A revocation or an uncertain sync is
   never lifted, whichever came first.

The origin then keeps its claims and its journal position and takes messages of
the new session only. If 3 fails, it stays gated; if 4 fails, for good.

**What must not:** a new launch of O, A or B; another authority; a released role;
an uncertain sync; without `all_origin_client_io` also an operation in doubt: then
a frame or message lost with the socket is not sent again, and A's one outstanding
slot may hold the operation. Another launch would need the exact ledger
reconciliation of [part 3](03-claims-recovery-async-obligations.md), which does not exist.

**A keepalive only hides this.** A pause longer than the timeout and a lost
connection still end a session, so the return is needed with it too. It would
save the gap of up to one tick after each idle timeout, in which writes fail with
`ErrBlocked`. It needs a new 3.0 frame on both connections, as each has its own
read deadline. Not in this slice.

**Can a node that was cut off and replaced ungate itself?** Not towards the new
authority: hash, header and launch differ, and every session is refused. O and
the *old* A, cut off together, can return to each other. That gives them nothing
that an unbroken session between them would not have: exclusivity never came from
a session, but from the promise floor, the fence and the old holders' close
reports, without which no new authority starts. A return reads the floor again,
so it is stricter than a session that never ended.

**The origin on A** (M = B) follows the same rules. B's manifest names no cut, so
it returns only while it has replied for nothing; after that, 4 gates it. Its
operations cannot finish in a daemon today.

**Still open, required before any use:**

- *A without B.* Without `all_origin_readiness` and `all_origin_client_io` A is not
  READY while it has no session with B, also in the tick after an idle timeout. It
  then closes C's session on C's REQUEST, and C stays gated with that operation in
  doubt. This is easy to hit: after a quiet time both sessions expire almost
  together, and a write from C as soon as C is READY again can come before B's
  session is back. With the second key A serves C without B
  (`daemoncli/clientio_test.go`, `TestClientIOWithoutB`).
- *An operation in doubt*, without `all_origin_client_io`, blocks its caller without
  a bound, and its origin until an install. In a daemon only a restart under a new
  authority is an install.
- Restarts (RC/W), and the keepalive.

### 4r3 acceptance through the node wiring (R20)

Task 6z4, 2026-12-17, sim only, off by default (Direction item 3 lets it
start before zq3). `TestR20AcceptanceThroughRealWiring`
(`internal/normalnode/r20_acceptance_sim_test.go`, 6 seeds, rotated roles)
runs three nodes on the R11 wiring with SessionCarriers: every message is an
exact normal 3.0 envelope checked by the Authorizer on both sides; A's real
Machine plans on `fsservice.LogicalPlanner` over its committed logical view
(baseline captured from a real local store) and journals on a simulated
disk; B and C run real origins on their own simulated disks. B and C are
concurrent origins of the same volume and the same directory. Their writes
enter through `allorigin.Adapter.Submit` and every read through
`allorigin.Adapter.Dispatch` to A's read server under the READY gate. Each
client call and each read is recorded and checked by
`sim.CheckConcurrentHistory`; each read is a probe naming the exact cut A's
reply named, which must equal the certificate A published at that serial.
Families: concurrent creates of distinct names; an exclusive create race on
one name (one commits, the other is DENIED `exists` without a slot); a
chmod and a truncate from different origins on each other's files; a
delayed owner disk; reads throughout. A negative check rewrites one read
that saw a created file to name the cut before it (a read of the candidate)
and requires the oracle to fail.

Decisions recorded under Paul's standing rule (safest default, smallest
scope):

- **No application writes are needed (G-07, G-08, G-09 unchanged).** The
  acceptance submits admitted internal (class 2) request documents through
  the adapter, with the planning input supplied by the test (the G-09 glue
  the carrier tests use: O's claim is bound to the granted intent when A's
  grant reaches O, and O's own REQUEST for it is dropped). `Dispatch` still
  refuses every application write; the non-owner role stays thin; no
  mounted domain is configured. No extension was made.
- **Delayed owner disk.** A's backing store is held under its writer
  exclusion for the whole run and never changes (its capture hash is equal
  before and after), while committed reads succeed from A's RAM view: A
  serves before its own disk persistence. A's journal is then blocked:
  because the wiring keeps G-13 option (a), A syncs each grant before
  sending it, so a blocked A journal holds remote writes. The test pins
  that no grant leaves A, that reads keep answering the previous published
  cut without the staged candidate, and that both writes publish once the
  journal is only delayed. Remote writes independent of A's disk need
  option (b), still deferred.
- **Reads before A's first publication are unavailable.** A's read server
  refuses a read while its view is at the baseline
  (`sequencer.ErrNoPublishedCut`: a READ_REPLY must name a selected
  certificate), so the history records such reads as unavailable and the
  test publishes one create before the delayed-disk phase. Kept fail
  closed (finding R20-3); naming the baseline in a reply needs a wire
  change.
- **Location.** The plan named `internal/replication/simtest`; the test is
  in `internal/normalnode`, because the node wiring and its sim helpers
  (unexported) live there and simtest composes the role machines without
  the node.

Findings fixed in the node wiring (off by default, `normalnode.publishingView`,
which the Machine uses as its view):

- **R20-1:** the committed view refuses publication (`BUSY`) while a read
  observation is open. With reads concurrent to a publication the Machine
  failed the slot, the carrier refused the inbound message and closed the
  origin's session. Publish now waits for open reads to drain (they never
  take A's stream lock), polling every 50 µs for at most 5 s; anything
  else, or the deadline, fails as before.
- **R20-2:** the read server answers from the view's visible cut, which
  became visible before the Machine recorded it in A's published history
  (`PublishedLog`, written when PUBLISHED is sent). An adapter that learnt
  the new cut from a READ_REPLY named it as `AtLeast` on its next read and
  was refused `INVALID` ("never published"). The cut is now recorded before
  the view makes it visible; a publication that fails removes a record it
  added. A manifest may then name a cut the view is still waiting to make
  visible; a reader naming it is only held behind (`ErrReadBehind`).

Limits of these fixes (6z4 review, 2026-12-17):

- The acceptance test does not reliably catch a regression of R20-2 (one
  faithful revert was detected in 1 of 180 runs).
  `TestPublishWaitsForReadsAndRecordsFirst` is the deterministic guard.
- If a publication fails after R20-2's early record, the record is removed,
  and a peer that already named the cut from a manifest is refused
  `INVALID` (not `ErrReadBehind`) until the slot is retried and recorded
  again. This fails closed.
- On the real carrier `SessionCarrier.read` serves READ_REQUEST inline on
  the single worker that also runs Publish, so carried reads cannot trigger
  R20-1; only in-process readers (as in the test) can.
- `logicalview.Store` has no writer preference: a steady read load can hold
  publication until the 5 s deadline, and it then fails closed.

Not covered: owner-origin writes (no O = A loopback), DECLINE and holes,
lost receipts and replies, barriers, crashes and restarts, B's late receipt,
and writes or reads of file data through handles (the adapter's fidelity
gaps). Native `br3` stays downstream; no lab run.

Race record (Test-automation.md, task 445): commit `ed214e4e2092f1fb99cdbfa24e609b4d16caab59`,
`go test -race -timeout 55m` over `./cmd/hfs-controlled-runtime
./cmd/hfs-retained9p-operator ./cmd/hfs-runtime-prep ./cmd/homelabfs
./internal/controlledruntime ./internal/daemoncli ./internal/normalnode
./internal/retained9plab ./internal/runtimeprep` (normalnode and its
importers; the sequencer change is a comment only), 4 CPUs, GOMAXPROCS
unset, `-p` default, under a 6 GiB memory cgroup (peak 2.85 GB, no limit
hit): pass, wall 1201 s (controlledruntime 1151.8 s, normalnode 13.8 s),
2026-12-17 04:25-04:45 UTC, cloud container.

