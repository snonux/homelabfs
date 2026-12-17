# W1 daemon configuration (task 155)

> **Summary (not normative; the text below decides).** What: the
> off-by-default configuration keys that turn the W1 options (readiness
> gating, the promise floor with its etcd grant client, the admin socket with
> readiness and transition) on for `homelabfs replication-serve`, part of
> [Replication protocol](Replication-protocol.md) ("Not done (remaining W1
> work)"). When: before changing `internal/daemoncli/w1keys.go`, the serve
> path's wiring or these keys; before changing the transition participant
> (task 255). Sections: keys, defaults, default-path proof, tests, race run,
> not done, transition participant (255).

## Keys

Task 155 (the y45 split's Y3, the W1 remainder), 2026-12-17, off by
default. Configuration keys ([Configuration](Configuration.md)) turn the W1
options on for `homelabfs replication-serve`; each is allowed only with
`all_origin` and read by no other command (`serve`, `mount` and the
controlled runtime still refuse `all_origin`). Code:
`internal/daemoncli/w1keys.go`.

| Key | Effect on the serve path |
|---|---|
| `all_origin_readiness` | `ReplicationConfig.Readiness`: readiness gating (R22) and the first-start formation steps |
| `all_origin_promises` + `all_origin_promise_generation` | `ReplicationConfig.Promises` with that recovery generation |
| `all_origin_etcd_endpoints`, `_ca`, `_cert`, `_key` | the promise floor's `GrantReader`: `coord.NewEtcd` with the daemon capability and verified mutual TLS, for the static registry's cluster |
| `all_origin_admin` | the replication-serve admin socket ([Administration](Administration.md#replication-serve-socket-155)), with `admin.Config.Readiness` when readiness is on |
| `all_origin_transition` | `admin.Config.Transition` (`Node.AdminTransitions`); needs admin and readiness |

## Defaults

Defaults taken under Paul's standing rule (fail closed, smallest scope,
feature deferred):
- **Formation has no key.** normalnode already makes the formation steps
  available exactly when readiness gating is on. No daemon command or admin
  control exposes them (they take operator-carried manifests and receipts;
  a control operation for them is new admin protocol, deferred). A gated
  `replication-serve` therefore installs the authority and stays RECOVERING
  (`ErrNotServingReady`): nothing reports a status yet.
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
  no control is admitted; `replication-lag` is not admitted (no delivery
  loop on the serve path). It closes before the node; the grant client
  closes after it.
- `ReplicationConfig.Delivery` gets no key: the serve path has no held
  streams or replica dialer to deliver (R21 stays test-driven).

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

 No daemon path reports a readiness status, attaches a
transition attempt or runs a restart driver, so the keys enable observation
and fail-closed gating only. The etcd client was not run against a real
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
  `Replication` on the predecessor.
- **V1** reports SERVING under the hash its attempt's I3 installed, only
  for a manifest that installation lists and this launch created;
  `ReportReadiness` refuses it once another authority is installed.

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

Race run (commit `7c9fd7c`, cloud container `vm`): `GOMEMLIMIT=3GiB
GOMAXPROCS=4 go test -race -count=1 -p 2` over `internal/normalnode`,
`internal/recovery/transition` and their importers (`cmd/{homelabfs,
hfs-controlled-runtime,hfs-runtime-prep}` (no tests), `checkpoint/closure`,
`controlledruntime`, `daemoncli`, `emergency/{admit,exit}`,
`recovery/{placement,promotion}`, `replication/sequencer`, `runtimeprep`),
2026-12-17 22:41:56-22:55:12Z: **all pass**. Without `-race`, separately:
`replication/simtest` (219 s) and `retained9plab` pass; the full suite
23:05:09-23:13:40Z passes; the two changed packages pass as uid 65534.

Not done: a daemon path that runs a controller and builds the participant;
durable answers; V1 for members outside A and B; the replaced A's
sequencer and verifier from the node's role state.
