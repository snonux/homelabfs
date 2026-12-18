# W1 daemon configuration (task 155)

> **Summary (not normative; the text below decides).** What: the
> off-by-default configuration keys that turn the W1 options (readiness
> gating, the promise floor with its etcd grant client, the admin socket with
> readiness and transition) on for `homelabfs replication-serve`, part of
> [Replication protocol](Replication-protocol.md) ("Not done (remaining W1
> work)"). When: before changing `internal/daemoncli/w1keys.go`, the serve
> path's wiring or these keys; before changing the transition participant
> (task 255) or the restart driver (task 355). Sections: keys, defaults,
> default-path proof, tests, race run, not done, transition participant
> (255), restart driver (355).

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
  `Replication` on the predecessor.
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

## Restart driver (355)

Task 355 (the y45 split's Y5), 2026-12-18, off by default. Code:
`internal/normalnode/restart.go` (`Node.RunRestart`) and
`internal/daemoncli/w1restart.go`. `homelabfs replication-serve --config
FILE --restart` runs one `RunRecovery` pass of a `recovery.Machine` for the
installed closure after the node and its admin socket start. Every status
goes through `Replication.ReportReadinessAt`, bound to the install the pass
was built for, so a later install (the same authority included) refuses
its next report and stops it.

Defaults (fail closed, smallest scope, feature deferred):
- **A flag, not a key.** The pass is an operator's per-start request; the
  configuration schema is unchanged, so `TestW1KeysAbsentChangeNothing` and
  `TestNFSKeysAbsentChangeNothing` pass unchanged. The flag is refused
  without `all_origin_readiness` before anything is built.
- **Who restarts.** Only a node that the installed authority names as A or
  B with an earlier incarnation; that launch is `Previous`. Any other node,
  an authority naming this lifetime, or none installed has nothing to
  restart (`ErrNoRestart`, logged). Members other than A and B, and an
  immediate predecessor that the authority does not name, are deferred: the
  lifetime store records no order of incarnations.
- **Streams** are the node's origin journals of the authority's volumes
  under `control_dir/normal-journal`, except this lifetime's journal. A name
  that is not a journal UUID refuses; no stream refuses (`recovery.New`).
- **Hints:** the installed authority (candidate (a)); the etcd pointer (b)
  is not read.
- **Collaborators.** The daemon has no recovery-only session, no local cache
  or client proof, no discovery over EXCLUDING, no seal path to A and no
  durable intent store. So `Revoke` confirms no node and `Local` proves
  nothing (silence is never exclusion): the pass stops at
  WAITING(exclusion), visible over the admin `readiness` operation, and the
  gate stays closed. Discovery, the disk, the sequencer and the frontend
  refuse; the intent store admits only EXCLUDING, whose collaborators have
  no side effect, and refuses every later phase.
- **One pass per lifetime.** A retry cannot progress with these
  collaborators; a periodic driver comes with the first real one.
- **A failure** (no streams, a refused report) is logged and leaves the
  daemon running with the gate closed.

R07/RC15 items stay deferred, with their reasons updated at
[Simulation R07](Simulation.md#returning-former-owner-scenario-r07-rc15) and
[Takeover RC15](Takeover.md#rc15-returning-owner-implementation-decisions):
this driver is the `7r3` restart of a node the authority still names, never
a rejoin, and the serve path has no successor writes to catch up from.

Tests: `internal/normalnode/restart_test.go`
(`TestRunRestartReportsExclusionWaiting`, `...Refusals`,
`...StopsAfterReinstall`, `...AbsentChangesNothing`) and
`internal/daemoncli/w1restart_test.go` (`TestServeRestartFlagReportsWaiting`
over a real earlier lifetime and the admin socket,
`...WithoutStreamsFailsClosed`, `...Refusals`, `...AbsentRunsNothing`,
`TestDaemonRestartCollaboratorsFailClosed`). Mutants killed: reporting
without the install generation, the flag ignored, this lifetime's journal
listed, every intent admitted, `Local` proving exclusion.

Race run (task 445 rule), commit `08c6d18`,
`GOMEMLIMIT=3GiB GOMAXPROCS=4 go test -race -count=1`, cloud container `vm`
(4 CPUs), 2026-12-18: the changed packages and every importer
(`normalnode`, `daemoncli`, `recovery/transition`, `controlledruntime`,
`runtimeprep`, three `cmd/` packages without tests), 01:33:31-01:48:03Z,
all pass; `replication/simtest` alone, 01:53:49-02:18:17Z, pass (1460 s).
Without `-race`: `retained9plab` and `cmd/hfs-retained9p-operator`, then
the full suite except those and simtest, 02:23:42-02:28:31Z, all pass.
staticcheck 2026.1 on `normalnode` and `daemoncli` clean; golangci-lint not
run (built with go1.25, refuses this go1.26 module).

Not done: every collaborator past EXCLUDING (recovery-only sessions and
revocation, the local cache and client proofs, discovery, the seal path,
frontend registration, a durable intent store), restarts of members other
than A and B, and a periodic driver.
