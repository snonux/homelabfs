# W1 daemon configuration (task 155)

> **Summary (not normative; the text below decides).** What: the
> off-by-default configuration keys that turn the W1 options (readiness
> gating, the promise floor with its etcd grant client, the admin socket with
> readiness and transition) on for `homelabfs replication-serve`, part of
> [Replication protocol](Replication-protocol.md) ("Not done (remaining W1
> work)"). When: before changing `internal/daemoncli/w1keys.go`, the serve
> path's wiring or these keys; before changing the transition participant
> (task 255), the restart driver (task 355) or the accept-loss key (task
> 005). Sections: keys, defaults, default-path proof, tests, race run, not
> done, transition participant (255), ordered first launch, restart driver (355), accept-loss key (W2).
> [Not installed](#not-installed-ad5-t6) and [Etcd watch](#etcd-watch-ad5-t1) (ad5) follow the defaults.

## Keys

Task 155 (the y45 split's Y3, the W1 remainder), 2026-12-17, off by
default. Configuration keys ([Configuration](Configuration.md)) turn the W1
options on for `homelabfs replication-serve`; each is allowed only with
`all_origin` and read by no other command (`serve`, `mount` and the controlled
runtime still refuse `all_origin`). Code: `internal/daemoncli/w1keys.go`.

| Key | Effect on the serve path |
|---|---|
| `all_origin_readiness` | `ReplicationConfig.Readiness`: readiness gating (R22) and the first-start formation steps |
| `all_origin_promises` + `all_origin_promise_generation` | `ReplicationConfig.Promises` with that recovery generation |
| `all_origin_etcd_endpoints`, `_ca`, `_cert`, `_key` | the promise floor's `GrantReader`: `coord.NewEtcd` with the daemon capability and verified mutual TLS, for the static registry's cluster |
| `all_origin_etcd_watch` | `etcdWatch`, report only; needs the etcd keys; [below](#etcd-watch-ad5-t1) |
| `all_origin_admin` | the replication-serve admin socket ([Administration](Administration.md#replication-serve-socket-155)), with `admin.Config.Readiness` when readiness is on, and `InspectReplica` with `all_origin_replica_inspect` ([replica inspection](../design/Lab-mount.md#inspect-a-replica); needs client io), and `RequestResync` with `all_origin_replica_resync`, which also sets `RoleConfig.Resync` ([resync](Checkpoints.md#ask-a-replica-to-resync); needs retirement) |
| `all_origin_admin_recovery_dir` | `admin.Config.Recovery`; needs the policy; [the entrance](../Security.md#the-recovery-administrators-entrance) |
| `all_origin_security_log`; `all_origin_replication_interface` | `transport.Config.SecurityEvents` and the Authorizer's hook, into the log; [the events](../Security.md#security-events-em22). `transport.Pinned` as the network of both endpoints; [the interface](../Security.md#the-interface-of-the-replication) |
| `all_origin_transition` | `admin.Config.Transition` (`Node.AdminTransitions`); needs admin and readiness |
| `all_origin_accept_loss` | `admin.Config.Loss` (`loss.Command.Serve`); needs admin; [below](#accept-loss-key-w2) |
| `all_origin_snapshot_holder` | `ReplicationConfig.SnapshotGate` and `admin.Config.Snapshot`; needs admin; with client io also snapshot checkpoints or retirement; [daemon wiring](Backup-policy.md#daemon-wiring-decisions-9b5). Also `admin.Config.BackupRelease` (ab5) |
| `all_origin_snapshot_signer` | `barrier.Config.Signer`, the seal's public key; needs the holder key |
| `all_origin_snapshot_checkpoints` | `ReplicationConfig.Checkpoints` with `FromCatchUp` over the journal root through a second `vfs.OS`, `PlanSnapshotRequests`, `RoleConfig.ExactRequests`, and the shared root, permission view and `clientTrust` of the client path, without a client; needs the holder key and retention, excludes transition; [the key](Checkpoints-W3-producer.md#the-key) |
| `all_origin_retention` | shared rolling journals, `Node.StartCatchUp` and `admin.Config.ReplicationLag`; needs promises and admin; [daemon wiring](Checkpoints-W3-daemon-wiring.md) |
| `all_origin_client_io` | `ReplicationConfig.Client` (`Node.Client`), `clientTrust`, a root and a permission view that every node derives, no new authority over earlier data; needs retention, beside the snapshot holder only with the snapshot checkpoints; [design](../design/Core-client-io.md) |
| `all_origin_checkpoints` | `ClientOptions.Checkpoints` over the journal root through a second `vfs.OS`; needs client io |
| `all_origin_retirement` | `ClientOptions.Retirement`: A's memory role releases ([design](../design/Core-client-release.md)); also `Limits.Ledger`, the permanent ledger ([design](../design/Core-client-ledger.md)); needs checkpoints |
| `all_origin_nameless_end` | `RoleConfig.NamelessEnd`: `logicalview.Config.NamelessEnd` of A's view ([design](../design/Core-client-receipts.md#the-space-of-an-object-without-a-name-tg5)); needs retirement or [transactions](Transactions/22-removed-files.md) |
| `all_origin_takeover` | `ReplicationConfig.Takeover`, and a grant client that is opened anew after a failed read (ad5, T6): [not installed](#not-installed-ad5-t6); `transport.Config.Takeover`: the [takeover session](Takeover/12-participant-messages.md#the-takeover-session), which the daemon reads since 6j; `Node.AskSelf` asks this node without a session; `admin.Config.TakeoverPlan`: the [plan](Takeover/15-the-status-of-a-takeover.md#the-plan-of-a-takeover); needs retirement, readiness and the etcd keys. With it `all_origin_takeover_etcd_cert` and `_key`: [the controller](Takeover/18-building-the-controller.md#9d-to-9f), `admin.Config.TakeoverCommand` |
| `all_origin_etcd_gate` | `ReplicationConfig.EtcdGate` and `internal/daemoncli/etcdgate.go`: [P7's gate](Takeover/08-rc01-close-and-notes.md#t2-detection), closed at first; 60 reads a minute and node, over a client of its own; needs takeover and both controller files. With it `all_origin_takeover_fence_dir` and `_guest_launch`, both or neither: `TakeoverOptions.Fence`, `Node.SuccessorServer` and `takeover.Config.Close` (`takeoverfence.go`), [a whole takeover](Takeover/19-the-successor.md#the-keys-of-a-whole-takeover) |
| `all_origin_restored` | `ReplicationConfig.Restored` (or3): this node installs an authority that begins with a snapshot set, once etcd names it ([design](../design/Rollback-in-the-daemon.md#the-restored-authority)), and the ID of its journal follows from its launch. Without it each such authority is refused. Needs the etcd gate and retirement, excludes `all_origin_nfs_lab_restart` |

## Defaults

Defaults taken under Paul's standing rule (fail closed, smallest scope,
feature deferred):
- **Formation has no configuration key.** Readiness enables the library.
  A gated first launch stays RECOVERING until an explicit formation commit.
  The ordered replica option below can carry out that commit without an
  admin operation. It never forms from silence or local receipts alone.
- **Promises without the etcd keys** get no `GrantReader`: coordination is
  unreachable, no startup floor completes and no authority is installed
  (`ErrPromiseStartup`). The etcd keys are allowed only with promises.
  `loadConfig` refuses an endpoint that is not an `https` authority
  (coord.NewEtcd's rule) and a client key that is not a regular file owned
  by the daemon UID with no group or other access (as ssh refuses a private
  key; review round 1); status admission does not inspect the key. The
  client is opened before the node lifetime, so a bad identity refuses the
  start before any lifetime exists. Its dial and request timeout is a fixed
  5 s. `run` closes it after the node.
- **The admin socket** is `control_dir/replication-admin.sock`, one per
  lifetime, distinct from the single-node per-volume socket (so
  `homelabfs status` never reads it). Status names the node and no volume;
  no control is admitted; `replication-lag` is admitted only with
  `all_origin_retention`. It closes before the node; the grant client
  closes after it.
- `ReplicationConfig.Delivery` gets no key (R21 stays test-driven);
  `all_origin_retention` runs its own delivery loop per install.

## Not installed (ad5, T6)

With `all_origin_takeover` (off by default) a node that may not install its authority runs
on: it installs nothing, serves nothing and offers no normal session, and `replication-lag` has
`not_installed`; one that has it and may not act under it any more has [`stopped`](Takeover/15-the-status-of-a-takeover.md#a-stopped-node-that-serves). Without the key a start whose promise floor closed the authority fails.
A stored answer to a takeover step holds a node **without the key too**: it runs on unready, and the
log says why.
- **`reason`**, the same from `since` on: `NO_AUTHORITY` (no file), `AUTHORITY_FILE` (not
  readable, or of another cluster), `CLOSED` (by the promise floor), `RETIRED`,
  `GATES_STOPPED` (the node [answered a takeover step](Takeover/12-participant-messages.md#a-stored-answer-holds-the-node) about it: only a successor helps),
  `GATES_STOPPED_UNANSWERED` (a step of this launch stopped the gates and stored no answer: a restart ends that, once the attempt is given up, but makes no node [A or B again](Takeover/15-the-status-of-a-takeover.md#why-a-node-holds)),
  `ANSWER_UNREADABLE` (a stored answer cannot be read, so it may be about any authority),
  `BEING_ASKED` (a takeover step [is being answered](Takeover/12-participant-messages.md#the-one-door), which keeps an install out; tried again), `BEING_INSTALLED` (so does another install),
  `QUARANTINED`, `STORE_FAILED`, `FOREIGN_GENERATION`, `EARLIER_DATA`, `STARTUP_FLOOR`,
  `EMERGENCY`, `OTHER`; `error` has the text. What the disk alone closes is told while etcd
  is away. If several hold, `also` has each of the others with its own `error`; one error is cut at 120 bytes, and the log has all of it. `needs` says [what a person does](Takeover/15-the-status-of-a-takeover.md#why-a-node-holds). `OTHER` is
  an install that failed for a cause without a name here; `error` has it.
- **`floor`**, the [startup floor](Takeover/07-rc09-rc12-rc01-promise-store.md) (P3): `UNKNOWN`, `COMPLETE`,
  `RECOVERY_ONLY`, `REFUSED` (by the store), `WAITING(coordination)`,
  `NEEDS_OPERATOR(own-journal-unreadable)` ([why](Takeover/13-building-the-messages.md#the-steps-of-t6)), `NEEDS_OPERATOR(coordination-denied)` or
  `NEEDS_OPERATOR(coordination-unreadable)`. The last two stay until a read is answered. It is completed also under another `reason`:
  a node takes no promise before. Unlike without the key, that is so over earlier data too.
  Every volume of the authority is asked, and the worst one is told: `COMPLETE` means all.
- **`waiting_since`**, `waiting_seconds` (monotonic clock, of this launch) and `last_error`:
  while no grant read is answered. No list of etcd's replies is complete, so a wait that is
  long needs a person, whatever its name. No time changes a name.
- **Denied** means that etcd refused the read, or that every endpoint refused the
  certificate; if only some did, `last_error` says so.
- The read is repeated 5 s after the last one ended, with a new client if etcd did not
  answer. So a renewed certificate is found without a restart.
- **On disk** `control_dir/participant-v1` is new, and with a controller `asks-v1` and `transition-v1`. If the first cannot be read the start fails.
  `blocked_attempts` counts the attempts with a damaged answer; the log names them.
- **`replication-lag.takeover`**, at every node with the key, also one that serves: [the attempts](Takeover/15-the-status-of-a-takeover.md#attempts) that stopped gates here.
- As without the key, the next start removes [the admin socket of a killed daemon](Administration.md#socket-and-authentication).

## Etcd watch (ad5, T1)

`all_origin_etcd_watch` (off by default) looks at etcd and reports: one log line
for each change, and `replication-lag.etcd` (with `all_origin_retention`; the log
alone without). `since` is when a round first found the state, not when it began.
- **`state`:** `ANSWERS`; `NO_ANSWER`; `NO_QUORUM`: a member answers for itself, but
  none that this node reaches answers with a quorum, also while etcd starts or elects;
  `UNREADABLE`: refused or damaged. A refused certificate looks like `NO_ANSWER`; the
  log says which side refused and why, in fixed words, once in each outage. It never has
  a name, address or path of a certificate. `ANSWERS` does not mean that etcd takes
  writes: with an alarm (`NOSPACE`, `CORRUPT`) it still answers reads.
- **`authority`:** what `activations/<volume>` names against the installed one, as of
  `authority_read`: `SAME`, `OTHER`, `NONE` (normal today: no installer writes to etcd),
  `NOT_INSTALLED`, or `ALLOCATION`: only the grant differs, which proves no activation.
  While etcd cannot be read, the last answer stays, but becomes `UNKNOWN` once another
  authority or none is installed here.
- **Another etcd:** the log warns once for each cluster ID that was not seen before (the
  first eight), and when `SAME` or `OTHER` becomes `NONE`, as nothing takes an activation
  away. An etcd restored from an old copy of its own can go unnoticed.
- **Nobody may conclude** from `ANSWERS` or `SAME` that this node may serve, or that no
  other authority exists; from any other state, however long it lasts, that a node is
  dead, fenced or has stopped; from `OTHER` that this node or its predecessor has
  stopped, or which authority is newer; from a return that anything closed is open again.
  A status can be old: `checked` is the last finished round. It is no input of a gate, a
  takeover or a fence ([part 9](Takeover/09-v1-authority-and-fence.md)).
- **Load:** a round, then 10 s of pause; reads only. While etcd answers that is one call
  a round: **at most 6 calls a minute and node**, on one connection to each endpoint of
  its own. A failed round has at most `n/2+1` reads with a quorum and `n` without for `n`
  endpoints (5 for 3, so at most 30 a minute) and opens its connections anew. Each call
  ends after 5 s, one at a time: with 3 endpoints a loss is told within 35 s.

## Default-path proof

 With every key absent:
- the configuration file names none of the keys, and `loadConfig` refuses
  each key without `all_origin` (and in another letter case);
- the wiring handed to `normalnode.Start` deep-equals what
  `replication-serve` built before (`Enabled`, the authority file, the
  roles, a zero `CarrierOptions`, every W1 option nil);
- a started serve path builds no admin socket, grant client, readiness gate
  or promise store; formation refuses with "readiness gating is off"; the
  control directory is exactly `authority`, `cluster.json`, `incarnations`,
  `incarnations/<incarnation>.json`, `node.json` and `normal-journal`; and
  the goroutine count goes 2 → 4 → 2 (started, then closed).
  `TestW1KeysAbsentChangeNothing` asserts all of this; the same body run on
  main `17cac4b` measured 2 → 4 → 2, the same listing and the same formation
  refusal;
- nothing in `internal/normalnode`, `internal/admin`, `internal/fsservice`
  or `cmd/` changed; `serve`, `mount`, the controlled runtime and the
  single-node admin socket are untouched, and the existing default tests
  (`TestDefaultDaemonBuildsNoReplicationService`,
  `TestReplicationServeOffByDefault`, `TestW1DefaultPathUnchanged`,
  `TestDefaultAdminOperationSetUnchanged`) pass unchanged.

## Tests

`internal/daemoncli/w1keys_test.go` and `w1keys_etcd_linux_test.go`. Red
first: a configuration with `all_origin_admin` failed on main with
`unknown JSON key "all_origin_admin"`.

- `TestW1KeysAbsentChangeNothing` (the default-path proof above);
- `TestW1KeysNeedAllOrigin`, `TestW1KeysCombinations`,
  `TestW1KeysEtcdValues` (17, 9 and 9 refused sets, each refused by status
  admission too), `TestW1KeysEtcdKeyFilePrivate` and
  `TestW1KeysCaseSensitive`;
- `TestServeAdminSocket`, `TestServeRunClosesAdminSocket` (a daemon stopped
  through `run` leaves no socket and starts again);
- `TestServeReadinessKeys` (three daemons install, stay unready, read
  readiness and transition over the socket, formation available);
- `TestServePromisesWithoutCoordination`, `TestGrantReaderTypedNil`,
  `TestServeReplicationPassesGrants`, `TestServeEtcdGrantClient`
  (unreachable etcd refuses the install; a bad CA refuses the start);
- against an embedded etcd with client-certificate TLS:
  `TestServeEtcdGrantClientInstalls` (no grant stored, so the startup floor
  completes and the authority installs: the client reaches
  `PromiseOptions.Grants`) and `TestServeRunClosesGrantClient`.

Review round 1 found that `TestServeEtcdGrantClient` alone passed the mutant
`Grants: nil`, since a nil reader and an unreachable etcd both leave the
floor WAITING. Mutants killed since: `Grants: nil` in `serveReplication`
and `nil` at the call site (`TestServeEtcdGrantClientInstalls`), no admin
close in `run`, no grant-client close, `grantReader` returning a typed nil,
no key permission check and no endpoint check; earlier: admin socket always
opened, readiness hook always given, readiness option always set.

## Race run

Review round 1 (task 445 rule): commit `399e349` (the code commit; the
next one adds only this record), `GOMEMLIMIT=3GiB GOMAXPROCS=4 go test
-race -count=1 -timeout 60m` over `internal/daemoncli` and its importers
(`cmd/homelabfs` (no tests), `internal/controlledruntime`,
`internal/runtimeprep`), 2026-12-17 16:44:45-17:01:54Z, cloud container
`vm`: **all pass** (`daemoncli` 13.1 s, `controlledruntime` 1005 s,
`runtimeprep` 2.1 s). Full suite without `-race` on the same tree:
16:28:54-16:39:43Z, all pass. The known `internal/normalnode` flake
(`TestR22ReplicaRestartCatchesUpWithoutGatingServing`, x55) is outside this
run: normalnode is unchanged and not an importer.

First submission: commit `93bed7e`, the same command and packages,
15:46:40-16:04:19Z: all pass.

## Not done

 No daemon path attaches a transition attempt, and the only status a daemon
path reports is the restart driver's WAITING(exclusion) (task 355, below),
so the keys enable observation and fail-closed gating only. The etcd client was not run against a real
etcd from the daemon (the coord package's own tests cover the client).

## Transition participant (255)

Task 255 (the y45 split's Y4), 2026-12-17, off by default. Code:
`internal/normalnode/transition_participant.go`. `TransitionParticipant`
is one node lifetime's side of the RC12 Installer's I3 and V1
(`transition.InstallNodes` for its own launch):

- **I3** runs `transition.InstallLocal` with `Replication` as its
  authorizer, so the successor goes through `Replication.Install` (sessions
  dropped, role state reset, closure statuses forgotten), then reports
  INSTALLING under the successor's hash. Before task 255 nothing routed it,
  and a caller handing InstallLocal the bare `authz.Authorizer` left
  `Replication` on the predecessor. With the client path, data on this
  node's disk refuses I3 before anything is touched: the predecessor stays.
- **V1** reports SERVING for the install its attempt's I3 made, only for
  a manifest that installation lists and this launch created. It is bound
  to `Replication`'s install generation, not only the hash:
  `ReportReadinessAt` refuses it after any later install, the same
  authority included, so an earlier attempt's V1 cannot reopen the gate
  after T and S again are installed (review round 1, ABA).

Defaults (fail closed, smallest scope): only a node with readiness gating
builds one, once, on request (`Node.TransitionParticipant`); no daemon
command or key asks, so `replication-serve` is unchanged. I2 and I5 are
refused (`ErrTransitionRequest`). Answers are kept per key for the lifetime
(a resend returns the kept answer; another request under the key is
refused); a restart is a new incarnation, which the controller addresses
as a different launch (WAITING). An installation that does not digest is
refused before anything is installed. A replaced A needs a sequencer and a
verifier (`TransitionParticipantConfig`), else it is refused before
installing. Members other than A and B get no V1 and stay INSTALLING.

Tests: `internal/normalnode/transition_participant_test.go` and, with the
real RC09 controller and RC12 Install routing I3/V1 at A, B and W to real
participants, `internal/recovery/transition/participant_normalnode_test.go`
(`TestControllerDrivesReadinessThroughReplicationInstall`, and a crash at
each of the eight I3/V1 failpoints). Default-path proof:
`TestTransitionParticipantAbsentChangesNothing` (no participant at start;
without gating it refuses; building one on a gated node adds no goroutine
or file and changes neither the authority nor the gate); the W1 default
tests pass unchanged and `internal/daemoncli` and `cmd/` are not touched.

Race and suite records: the task's commit messages.

Not done: a daemon path that runs a controller and builds the participant;
durable answers; V1 for members outside A and B; the replaced A's
sequencer and verifier from the node's role state.

## Ordered first launch

The text says three nodes. A [fourth node](../design/Fourth-node.md) without a copy does all that C does, and A needs its vote too.

On each of the three disposable nodes prepare a separate empty directory
owned by the daemon uid with mode 0700. Use the same fresh canonical UUID
as its basename on each node. Keep it outside the volume, mount and control
paths. Only on the first launch give `replication-serve` its absolute path
with `--ordered-formation-dir DIR` and select `--ordered-restart-port PORT`.
Use readiness, promises and coordination on all three nodes. But for the lab mount keep client service, retention and snapshots off.
From first launch the ordered port also excludes the transition and accept-loss admin operations. **With `all_origin_takeover`
give no port** and leave client service and retention on ([what differs](Static-cluster.md#daemons-that-can-be-taken-over)).
Admit exactly three replicas of one volume. For formation and installation
read activation and grant together at one revision. Require the exact A launch,
authority, recovery generation, volume history and P3 counter. Refuse any promise.

1. Once installed, each member attests its first lifetime. Copy each
   `<node>.attestation.json` unchanged into the other two directories.
2. Each member builds the same manifest, records preparation and emits
   `<node>.receipt.json`. Distribute the receipts the same way. Publish
   each complete file atomically, mode 0600, one link, daemon uid. Never
   replace a record. A foreign or incomplete record stops the exchange.
3. B and C vote over their normal sessions. A commits with both votes and
   sends its own vote. Every member needs all receipts and its required
   live votes. A new session requires another PREPARED vote. After local
   commit the same launches can repeat delivery if a session changes
   or A reports a failed send. Each sender rechecks activation, its own
   records and readiness. A needs all current PREPARED votes again.
   Delivery never rewrites the decision or reports readiness again.
   Preserve partial formations. No automatic reformation.
4. Keep a port on a later launch. Omit the formation directory and use
   `--restart` only for the single pass below. A same-boot restart waits.

## Restart driver (355)

Task 355 (the y45 split's Y5), 2026-12-18, off by default. Code:
`internal/normalnode/restart.go` (`Node.RunRestart`) and
`internal/daemoncli/w1restart.go`. `homelabfs replication-serve --config
FILE --restart` runs one restart pass for the installed closure after the
node and its admin socket start. It first classifies the closure for this
node with `recovery.ScopeOf`
([Takeover G-12](Takeover/01-recovery-unit-and-restart.md#restart-scope-for-7r3-g-12)):

| This node in the installed authority | Pass |
| --- | --- |
| A, named with an earlier incarnation | reports WAITING(sequencer-transition) at STARTING; no machine is built, no collaborator is asked |
| B, named with an earlier incarnation | reports WAITING(partner-transition) at STARTING; likewise |
| neither A nor B (an origin, a replica, or both) | the `7r3` `recovery.Machine` under `RunRecovery`, only with a known immediate predecessor launch; only ordered launches supply it, otherwise `ErrNoRestart` is logged |
| A or B named with this lifetime (a first start), outside S, or no authority installed | nothing to restart (`ErrNoRestart`, logged) |

Every status goes through `Replication.ReportReadinessAt`, bound to the
install the pass was built for, so a later install (the same authority
included) refuses its next report and stops it. Only SERVING opens the gate.

Defaults (fail closed, smallest scope, feature deferred):
- **A flag, not a key.** The pass is an operator's per-start request; the
  configuration schema is unchanged, so `TestW1KeysAbsentChangeNothing` and
  `TestNFSKeysAbsentChangeNothing` pass unchanged. The flag is refused
  without `all_origin_readiness` before anything is built.
- **A and B only wait** (G-12): only er3/fr3 resume them. Review round 1
  showed why the machine must not run for A: its EXCLUDING wait set is the
  nodes a hint names as A, minus the restarting node, so for A it is empty
  and a local proof alone would pass exclusion. ScopeOf now decides before
  anything is built.
- **The `7r3` path** needs this node's immediate predecessor launch
  (`RestartConfig.Previous`). By default only an unordered set of
  incarnations exists. Use `--ordered-restart-port PORT` from the first
  launch on each replica of a fresh disposable unit. Zero (default) disables it.
  `TestServeRestartOrderedExclusion` shows two successive restarts under
  the same A and B reaching WAITING(exclusion). Both stay closed.
  - **Local order (9d5, 6d).** Under the lifetime lock each new start adds
    one exclusive file named by its eight-digit number from 00000001,
    a hyphen and the canonical incarnation UUID in `launch-order-v1` under
    the control directory. The private file repeats the exact v1 incarnation
    fields plus `number` and `previous` (the zero UUID at the start).
    Each start checks every link and every incarnation byte for byte,
    resyncs the last link, writes and syncs its own, syncs both directories
    and reads the new link back before any service starts. A complete record
    counts even if startup later failed. A mixed history, missing entry,
    damaged file or more than 4096 starts refuses ordered startup and leaves
    the evidence in place. There is no conversion from an unordered history.
    Losing the same suffix from both directories can hide a newer start,
    even without a rollback of the whole control directory. Order cannot
    prove that a lifetime ran, held rights or was fenced. No peer can rely on
    it alone. Upgrades and existing installations remain out of scope.
  - **Streams** are the node's origin journals of the authority's volumes
    under `control_dir/normal-journal`, except this lifetime's journal.
    Every entry must be a directory named by a journal UUID; anything else
    (a symlink or a plain file included) refuses. Recovery enumerates
    them only at LOCAL_VERIFY after exclusion, again on every repeated
    verification. An empty, duplicate or foreign inventory, an unreadable
    directory or a scan for a different stream cannot advance. The listed
    histories must fit the installed candidate. The discovered authority
    must match its whole hash, including volumes with no streams. Without
    a candidate the library requires a matching scan for each volume.
    The clean-stop check at startup supplies no inventory to this pass.
  - **Hints.** The installed authority is candidate (a). Only an ordered
    start with a coordination client also reads activation (b), once
    per installed member before EXCLUDING (up to 32). All answers must
    name the same activation, roles, lineage and transaction revision.
    A missing registration, invalid response or partial vector stops
    the pass. If the first read is unavailable, the candidate alone
    supplies the initial wait set. In that case DISCOVERING reads (b)
    again before consulting the peer. Continued unavailability gives
    WAITING(coordination). A peer cannot supply the missing pointer.
    A complete startup vector needs no second read.
    When the two hints name different sequencers both must confirm.
    A pointer naming this node in either role or a role outside S stops
    plain restart. Neither hint proves authority or revocation.
  - **Local exclusion.** Only ordered starts of a fresh replication-only
    deployment with readiness, no client path (but the [lab mount's](../design/Lab-mount.md#node-c-comes-back)), emergency service or custom
    assembly can record the no-frontend contract. Each start before the
    first listener writes a private `replica-only-v1-<incarnation>.json`
    under the lifetime lock. It syncs the file and control directory and
    checks the bytes again. A checksum binds the kernel boot ID to the
    cluster, node, incarnation and launch number. The same private root
    and no rollback are assumed as for the launch order. There must be no
    inherited client domains, including from another installation.
    `Local` can report `CacheBootChanged` and `ClientsNone` only with the
    whole history from the first launch, all previous boots different
    from this one. A missing boot ID, damaged record or launch outside
    this contract leaves no proof. A same-boot restart needs mount evidence
    instead, still absent. A deployment that can enroll a guest cannot
    use this path even when no guest is connected.
  - **Sessions.** A separate port on each registry address uses the normal
    handshake with features 34. Only one installation, one volume, three
    admitted replicas, readiness and no mesh, takeover or clients (but the lab mount's). C contacts
    B but needs only A. Before its final HELLO_OK A requires the old pin and
    no bound session or active dispatch for C. A blocks both launches even on disconnect.
    On handshake EOF C may dial A once more within the same timeout, before
    STATUS. STATUS and reply bind the old launch and authority hash to this
    session. A rechecks the pin and permission. No ordinary messages.
  - **Intent before revocation.** Ordered daemon starts write one private
    `restart-excluding-v1-<successor>-<closure>.json` in the control root
    for the pass. It binds the cluster, node, both incarnations, attempt,
    closure, installed authority hash and phase. A whole matching file
    on retry needs the same readback and sync of file and parent. A different
    attempt or damaged record refuses and preserves the file. This proves no
    exclusion. Another lifetime uses its own file. No pass resumes automatically.
  - **Intent before submission.** With the coordination reader and
    peers that confirm discovery, ordered starts recheck the original
    intent and current saved proof before each RECONCILING pass. They
    sync a private `restart-reconciling-v1-<attempt>-<closure>.json` with
    the same identities, phase RECONCILING, proof hash, report count and
    SHA-256 of concatenated frame SHA-256s in submission order, including
    groups already sealed on retry. Any difference stops submission.
    This neither stores the frames nor permits installation or resume.
  - **Plan after seals.** Each INSTALLING pass
    verifies those three saved records again and syncs a private
    `restart-install-plan-v1-<attempt>-<closure>.json`. It repeats the
    report fields with phase INSTALLING and adds counts and separate
    digests, computed as above, for seals in submission order, resend
    frames in reply order and proposed DECLINEs in append order. Missing
    evidence or a changed plan stops the pass. Only the empty case below
    can resync and use this exact plan as its installation intent.
  - **Proof before inventory.** In that same ordered pass, if all facts
    are available, every LOCAL_VERIFY first checks the original intent
    again and stores the canonical G-12 exclusion attestation in the
    control root as `restart-proof-v1-<closure>-<attempt>-<sha256>`.
    The digest covers exactly the bytes reported to A. File creation,
    readback and sync follow the intent rule above. Failure stops before
    listing or scanning. Changed confirmations produce a separate file.
    Only the recovery session can confirm the peer in this deployment.
    An old proof file cannot stand in for live confirmations.
  - **Journal inspection.** Only ordered startup supplies the
    read-only LOCAL_VERIFY disk. Each pass accepts up to 64 journal
    directories (including current ones), and 4096 files and 64 MiB total
    across earlier streams and copies. Exceeding any limit stops the pass.
    Only prior local launches may have authored the local streams, in
    launch order within each stream. A prior lifetime report must name
    a still earlier launch (its immediate predecessor for a torn tail),
    the exact preceding frame when present and all fragments, choices
    and results of that launch in this prefix. A new author starts a
    continuation with its reports in one batch, newest earlier launch
    first. Only the first may name a torn tail. Contradictions quarantine
    local evidence before discovery. This check grants no authority.
    Build every report before submitting, newest launch first across streams.
    Positions on different streams cannot order two lifetimes.
    Before INSTALLING the restart machine checks each returned seal
    against A and the discovered history of the lowest volume UUID
    (G-10). Every reported partial tail must be present exactly. Both directions
    require the frame operation to name the attempt, as the builders
    write it. A requires at least one report, even for an empty stream.
    Each stream must fit the authority and the supplied payload must
    encode to the exact report bytes before A uses its frame lists.
    A follows Last links through proposed reports to the actual prefix.
    Only reports on disk count. Even a clean end must cover all known
    durable lengths (T2). This cannot prove completeness of witnesses.
    `SerialHistory.Reconcile` checks continuous A and C from frame one, no prior
    seal or trim. Tests can include B's full stream if both origins published every
    slot. Joint limit 4096 frames, 64 MiB. Only C's grants and acceptances enter its seal.
    Under A's right and stream lock, `firstSerialSeal` checks the next position,
    issued frontier, visible cut and unretired frames, then syncs and reads back
    the seal. A later error can leave it on disk. A lost reply requires continuous
    A's volatile receipt from successful sync and readback at the exact tip.
    Under the same right and lock recheck history and retention and reproduce
    the seal bytes with the original time. No receipt after restart or uncertain
    write. No second append on replay. Only durable matching reports make the seal effective.
    Verify from frame one and recheck all seals. No anchors, repairs or releases. Between report intent and
    submission sync inspected origin files, directories, spool if present and
    parents. Repeat bounded inspection for identical files, bytes and streams.
    Partial tails are evidence only.
  - **Installation.** Use the same port with promises and coordination from
    first launch. A must already be serving. Only C’s first restart with one
    empty stream, no copies and an empty ledger at A can finish. On the same
    session, status tag 1 carries proof and report, then the synced seal.
    C appends its report. Before sending its digest (tag 2) and after the
    matching seal digest reply, C rechecks coordination, all four private
    records and the exact prefix plus report. A checks coordination and its seal,
    seeds coverage and installs both expectations. Any failure holds C, even
    after A switches. No frontend or activation retry. A separate in-process test
    permits fully published first prefixes from C and optionally B. A rechecks
    each retained frame, coverage and the exact seal tip. No CLI enables it; the [lab mount](../design/Lab-mount.md#node-c-comes-back) does, with tags 3 to 5 for an open write.
  - **Receiver inspection.** Before the final local scan returns, the
    ordered pass checks up to 64 current copies under `replica-v3` (up
    to 512 directory entries above the frame files). It uses the same
    read-only inspection as for local journals. Each positive receiver
    checkpoint in the old local streams must name the exact frame at
    that position, including older confirmations. A partial received
    copy, missing confirmed copy or conflicting frame quarantines local
    evidence. No received frame enters the origin reports. Copies outside
    the current authority, anchors, quarantine, loss, gated copies and
    a closure store stop the pass. A store needs its own inventory check.
    The trees must stay immutable during verification. On an ordered
    `--restart` the daemon keeps rolling journals with retention but
    starts no receiver or delivery service. It refuses clients, snapshots,
    trim and custom assembly. The node reserves the copies for ordered
    inspection or catch-up before either starts. That choice lasts
    through errors and waits until shutdown. An ordinary launch keeps
    its existing delivery behavior.
  - **Confirmed copy loss.** After LOCAL_VERIFY quarantines a missing,
    short or different copy the daemon repeats the bounded read-only
    inventory. If the identical local confirmation again lacks its exact
    frame, the daemon writes a synced `replica-lost-v3` trace and loss
    notes. Copies are checked in stable stream order on both passes.
    This records doubt about the disk. The last local stream can still
    lack its author history check, so the trace alone cannot prove
    historical loss. A partial tail alone needs no trace. A failed
    second read or trace is logged. Even a clean second pass cannot clear
    quarantine. Before any copy advances, cover other repeated damage under
    [the damage table](Checkpoints-W3-noted-disks.md#the-places-that-learn-of-a-loss-or-of-damage).
- **One pass per lifetime**, visible over the admin `readiness` operation.
  A failure is logged and leaves the daemon running with the gate closed.

R07/RC15 items stay deferred, with their reasons updated at
[Simulation R07](Simulation.md#returning-former-owner-scenario-r07-rc15) and
[Takeover RC15](Takeover.md#rc15-returning-owner-implementation-decisions):
a restarted A or B only waits for its transition here, the `7r3` path is a
restart under a continuous A (never a rejoin), and the serve path has no
successor writes to catch up from.

Tests cover transition holds, exclusion, reinstallation and disabled
defaults in `normalnode/restart_test.go` and `daemoncli/w1restart_test.go`.
`TestOrderedActivateFirstReplica` checks the report, seal and ordinary
reconnection across three in-process daemons. `TestReviewOrderedReplicaActivation`
and `TestReviewOrderedReplicaSequencerCoordination` withdraw coordination
at each installation boundary. Boot identities and coordination are fixtures.

Tests: `internal/normalnode/restart_test.go` (`TestRunRestartReportsTransitionHold` for A and B, `TestRunRestartAOrBNeverExcludes` (review trap (c): an Excluder that proves everything is never asked), `TestRunRestartReportsExclusionWaiting` (a plain origin with a known predecessor: revocation asked of A), `...Refusals`, `...StopsAfterReinstall`, `...AbsentChangesNothing`) and `internal/daemoncli/w1restart_test.go` (`TestServeRestartFlagReportsTransitionHold` over a real earlier lifetime and the admin socket, `...PlainOriginDeferred`, `...Refusals`, `...AbsentRunsNothing`, `TestDaemonRestartCollaboratorsFailClosed`). Red first (round 1): the transition-hold test failed with "EXCLUDING ... exclusion, want STARTING ... sequencer-transition" and the trap test with "restarted A: 1 exclusion calls".

Mutants killed, with the test that fails: no scope check (`TestRunRestartReportsTransitionHold`, `TestRunRestartAOrBNeverExcludes`); B given A's reason (`TestRunRestartReportsTransitionHold`); this lifetime taken as a restarted A or B, an unknown predecessor driven (`TestRunRestartRefusals`); reporting without the install generation (`TestRunRestartStopsAfterReinstall`); the flag ignored (`TestServeRestartFlagAbsentRunsNothing`); this lifetime's journal listed, a non-directory entry listed (`TestServeRestartFlagReportsTransitionHold`); every intent admitted, `Local` proving exclusion (`TestDaemonRestartCollaboratorsFailClosed`). Not killable without a hook: the A/B hold reported without the generation, since nothing can install between the authority read and that single report.

Review round 1 run, commit `e6a304e` (the fix merged with main `ed7a194`), `GOMEMLIMIT=3GiB GOMAXPROCS=4`, cloud container `vm`, 2026-12-18: `-race` over the same changed packages and importers 03:42:27-03:55:57Z, all pass; `replication/simtest` with `-race` until 04:22:04Z, pass (1561 s); the 9p packages and then the full suite without `-race` until 04:27:40Z, all pass. staticcheck 2026.1 on `normalnode` and `daemoncli` clean.

First submission's race run (task 445 rule), commit `08c6d18`, `GOMEMLIMIT=3GiB GOMAXPROCS=4 go test -race -count=1`, cloud container `vm` (4 CPUs), 2026-12-18: the changed packages and every importer (`normalnode`, `daemoncli`, `recovery/transition`, `controlledruntime`, `runtimeprep`, three `cmd/` packages without tests), 01:33:31-01:48:03Z, all pass; `replication/simtest` alone, 01:53:49-02:18:17Z, pass (1460 s). Without `-race`: `retained9plab` and `cmd/hfs-retained9p-operator`, then the full suite except those and simtest, 02:23:42-02:28:31Z, all pass. staticcheck 2026.1 on `normalnode` and `daemoncli` clean; golangci-lint not run (built with go1.25, refuses this go1.26 module).

Still open are nonempty histories, repeated restart, frontend registration,
transitions for A or B and periodic recovery.

## Accept-loss key (W2)

Task 005, 2026-12-18, off by default. `all_origin_accept_loss` (needs
`all_origin_admin`) sets `admin.Config.Loss` on the replication-serve socket
to a `loss.Command` with the node ID, the daemon UID, the configured volume
ID (typed back by the operator), the audit file's `RecordLine`, the wall
clock, a random nonce and an `Authorize` that admits the Read level only
(EM24: no implicit daemon UID; review round 1). Code: `internal/daemoncli/acceptloss.go`. Rules:
[Accept-loss command, W2 serving](Takeover/04-rc14-rc15-rc04-accept-loss.md#w2-serving-task-005).

The daemon has no evidence source, durable step store or loss side effects,
so the command refuses everything: `recovery-evidence` answers "no evidence
report", `loss-status` and `loss-preview` error, and `loss-approve`,
`accept-loss` and `loss-resume` are audited `denied`.

Default path: with the key absent the socket denies and audits the six names
as before (`TestServeAdminSocket`), the configuration names no new key and
the serve wiring is unchanged (`TestW1KeysAbsentChangeNothing`,
`TestNFSKeysAbsentChangeNothing`, whose key list gains the name).

Tests: `TestServeAcceptLossKey`, `TestAcceptLossCommandRefusesRecovery`, the key refusals in
`TestW1KeysNeedAllOrigin` and `TestW1KeysCombinations`; in `admin`
`TestLossHookAbsentKeepsAdmin10`, `TestLossHookServesLossOperations`,
`TestAuditRecordsLossLines`, `TestLossHookSerializesRecovery`,
`TestLossHookKeepsAdmin10FrameBound`; in `recovery/loss`
`TestW2AcceptLossOverAdminSocket`, `TestW2TypedBackRefusals`,
`TestW2UnwiredCommandRefuses`, `TestW2PlanMustCutServedVolume`.

## EW1 keys

Task EW1a (l15), 2026-12-18, both off by default (the rest is task e65). `all_origin_admin_policy` (clean absolute path, needs
`all_origin_admin`, may not overlap `volume_dir` or `mountpoint`) loads the
EM24 policy at startup, fail closed, and applies it to the socket and to the
accept-loss command; `all_origin_emergency` (needs `all_origin_admin` and the
policy) serves the emergency operations, all of which refuse every effect
because the daemon installs no emergency registry. Rules:
[Administration, EW1 daemon dispatch](Administration.md#ew1-daemon-dispatch).

EW1b (task e65) adds `all_origin_emergency_control` (step C2, 2026-12-18,
off by default; clean absolute path of the binding file, needs
`all_origin_emergency`, may not overlap `volume_dir` or `mountpoint`): the
daemon opens the enrolled host emergency registry read-only at startup and
refuses to start on any defect. Absent, no binding and no store is opened
(`TestEmergencyControlAbsentChangesNothing`). Tests:
`internal/daemoncli/emergency_control_test.go` and
`internal/emergency/hostreg`.

Step C3 adds `all_origin_emergency_boot_gate` (bool, needs the control key)
and `all_origin_emergency_launch_id` (UUID, needs the boot-gate key), both
off by default: the boot gate runs before the replication listener and
refuses without a configured launch ID. Step C5 adds
`all_origin_emergency_apply` (bool, needs the boot-gate key, off by
default): emergency audit lines and the durable approval replay state; no
request has an effect yet. Rules:
[Emergency daemon wiring](Emergency-daemon-wiring.md).

Default path: with both keys absent `applyAdminPolicy` sets exactly what W2
set (`TestW1KeysAbsentChangeNothing` and `TestNFSKeysAbsentChangeNothing`,
whose key lists gain both names; `TestServeAcceptLossKey` unchanged).

Tests (`internal/daemoncli/emergency_test.go`): `TestEW1KeysRequireAdminAndPolicy`,
`TestEW1PolicyLoaderFailsClosed`, `TestServeAdminPolicyAppliesToLoss`,
`TestServeAdminPolicyNarrowsStatus`, `TestServeEmergencyKey`,
`TestEmergencyCommandPolicy`, `TestEmergencyCLI`,
`TestApplyAdminPolicyAdmitsRecoveryPrincipalToLoss`; in `admin`
`TestEmergencyHookServesItsOperations`, `TestEmergencyHookAbsentKeepsAdmin10`,
`TestEmergencyClientRefusesNonOwnerSocket`, `TestEmergencyHookSerializesRecovery`;
in `recovery/loss` `TestCommandPolicyAdmitsOnlyListedRecoveryPrincipal`,
`TestCommandInvalidPolicyAdmitsNobody`. Lab steps E01-E04:
[Emergency lab runbook](../lab/Emergency-E01-E04-runbook.md).
