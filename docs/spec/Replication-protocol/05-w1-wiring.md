# Normal replication, commitment and visibility, part 5 of 5: W1 wiring (first slice)

> **What:** part 5 of 5 of
> [Normal replication, commitment and visibility](../Replication-protocol.md),
> lines 1639-2125 of the old single file, moved unchanged except rebased links
> (task v55). **When:** for the W1 wiring: replication-serve, its slices and
> the remaining W1 work. **Sections:** W1 wiring (first slice). This summary
> is not normative; the text below decides.

<!-- moved text below, unchanged except rebased links (task v55) -->
### W1 wiring (first slice)

Status: task `zz4`, 2026-12-17, off by default. Paul allowed W1 to start
before zq3 completes ([Direction](../../Direction.md) item 3) on the R20-R22
terms: everything new is off by default, no lab use, T5/d45 keep priority,
and the pinned zq3 and d45 candidates do not pick it up. Because W1 reaches
the node and admin code, it carries an explicit default-path proof (below)
for its own reviewer. Decisions are the defaults under Paul's standing rule
(fail closed, smallest scope, feature deferred). Untouched by this slice:
`internal/fsservice`, `internal/daemoncli`, `cmd/`, `internal/viewcontrol`,
`internal/controlledruntime`, `internal/guestbridge` and
`internal/replication` (the plan needs none of the guarded three).
`internal/recovery` changes in comments only (`transition/doc.go`,
`transition/status.go`).

#### First-start formation (W1)

No spec defines the initial formation of a volume, so the narrowest rule
was taken (`internal/normalnode/formation.go`): a closure may reach
SERVING on its first start only through an explicit, recorded one-time
initialisation with every configured member present and proven empty.
It needs readiness gating; without it every step refuses with
readiness-off and writes nothing.

**Superseded by z45 ([Authenticated formation](#authenticated-formation-w1-z45)):
a fully authenticated formation now reports SERVING; everything else stays
fail closed.** The zz4 text follows as history. zz4's slice recorded the
initialisation but never reported SERVING; a gated first start stayed fail
closed (RECOVERING, `unknown-status`). Review
round 1 (B1) showed why: attestations and receipts carry no proof of
origin. A receipt is computable from the manifest, and an attestation names
only public values, so a member that lost its disk could fabricate its
peers' attestations and receipts and re-form alone. When a commit still
reported SERVING, that member reached ServingReady, and a re-formed
sequencer was fully `Ready`: a lost disk looked like a new volume. The
orchestrator's default (b) applies. The codebase has no node signing key,
and collecting each peer's prepared record over an authenticated session
would need a new control message (codec work, excluded by Direction item 1).
So no unauthenticated path to SERVING is shipped. Treating the operator as
the trust boundary is not accepted.

- **Members** are the installed authority's `Admitted` set; A's and B's
  members must be the authority's launches.
- **Proven empty** (`FormationAttest`, writes nothing): the control root
  has no `formation-v1` entry at all (a leftover temporary file refuses
  too) and `incarnations/` lists exactly the current incarnation, so this
  lifetime is the node's first. Missing or unreadable evidence refuses;
  only this positive proof admits. This is local evidence only: a wiped
  disk passes it, which is why it can never be enough on its own.
- **Steps, carried by the operator** (zz4; z45 adds the authenticated votes
  below). `NewFormationManifest` takes one
  attestation per member under a fresh formation UUID. `FormationPrepare`
  re-proves emptiness, records `formation-v1/<cluster>/prepared.json` once
  (exclusive link of a synced 0600 file, directory synced) and returns a
  receipt (formation, launch, manifest SHA-256). `FormationCommit` checks
  this lifetime's prepared manifest and exactly one receipt of it per member
  by its manifest launch. **It records nothing** (review round 2, B1: no
  unmarked `committed.json` that a later slice could take as proof) and
  reports no readiness. No protocol message is added.
- **Scheme.** zz4 wrote `prepared.json` as `{"scheme":"unauthenticated-v1",
  "manifest":...}`; z45 wrote `"authenticated-v1"`, 055 `"authenticated-v2"`. Every reader must check
  the scheme:
  `FormationCommit` refuses a record of any other scheme or with unknown
  fields.
- **Records of the scheme `unauthenticated-v1` prove nothing.** They are
  never evidence of formation for readiness, for a restart, or for a later
  authenticated formation. A later formation uses a new scheme and treats
  these records only as "not empty" (fail closed): a node holding one
  cannot attest or prepare again.
- **What the local record holds.** A member's `prepared.json` refuses a
  second attestation and preparation on that member, and a restart is never
  a first start (the manifest names the launches at formation). It proves
  nothing about the other members: receipts are unauthenticated. A
  repeated commit only re-checks.
- **Not done.** (Formation: z45; half-formed recovery: 055,
  [part](../Replication-protocol-formation-recovery.md).) No daemon command or
  admin control exposes the steps. Still fail closed: a member that restarts
  after A committed but before its own commit.

Tests (`internal/normalnode/formation_test.go` and
`formation_forged_test.go`, three real nodes on their own control
directories):
- the review's two probes, `TestFormationForgedReceiptsLostMember` and
  `TestFormationForgedReceiptsLostSequencer`. Red first: both failed with
  the lost member ServingReady after a forged commit returned nil. zz4 had
  them assert that the forged commit was accepted (the receipts being
  unauthenticated); z45 turned them into refusals (red first: both failed
  with "forged commit not refused: <nil>");
- `TestFormationFreshStartRecordsButStaysClosed` (the only record is
  `prepared.json`, of scheme `authenticated-v2` since 055, and no member
  serves before its commit);
- `TestFormationRestartAfterFormationStaysClosed` (the review round 2
  restart probe: a formed member restarted on its own disk stays closed)
  and `TestFormationPreparedSchemeChecked` (a record of another or an empty
  scheme, without the scheme key or with an unknown field refuses the
  commit);
- `TestFormationCommitNeedsThePreparedManifest` (review round 3, N2: a
  complete commit of a manifest this node never prepared, same members,
  another formation UUID, is refused);
- `TestFormationLostMemberDoesNotReachServing`;
- `TestFormationPartlyInitialisedGroupDoesNotReachServing`;
- `TestFormationSecondInitialisationRefused`;
- `TestFormationOffWithoutReadiness` and `TestFormationManifestChecks`;
- one test per review mutant: `TestFormationEarlierLifetimeIsNotEmpty`
  (M3), `TestFormationPrepareNeedsThisLifetime` (M4) and
  `TestFormationCommitNeedsExactReceipts` (M8).

Mutants killed: `complete()` always admitting; `empty()` always admitting;
M3, M4 and M8; and a commit that reports SERVING again (the two probes, the
fresh-start test and the second-initialisation test). Round 2: MC2 retargeted
at the only remaining record (`Start` reports SERVING when `prepared.json`
exists) is killed by the restart test; `prepared()` without its scheme check
by `TestFormationPreparedSchemeChecked`; a prepare that writes no scheme by
seven formation tests. M5 no longer applies: there is no commit record.
Round 3: MunknownField (no `DisallowUnknownFields`) and MnoDecodeCheck (the
decode error ignored) are killed by the unknown-field case of
`TestFormationPreparedSchemeChecked`, and MnoManifestCmp (no comparison
with the prepared manifest) by `TestFormationCommitNeedsThePreparedManifest`.

#### Authenticated formation (W1, z45)

Task z45 (2026-12-17, observer decision under Paul's standing rule: may
start before zq3 on zz4's terms, off by default, no lab use; this one
control message was an explicit exception to the 2026-12-14 Direction
item 1, and the current Direction item 5 names it as its exception). A fully
authenticated formation now reports SERVING; everything else is refused
and reports nothing.

**Proof of origin: the authenticated session, not a key.** The codebase has
no node identity key, signing helper or key store; `cluster` node identity is
admission metadata (Configuration.md). A key a member generates for itself
proves nothing, since a member that lost its disk generates one for its
forged peers too, and binding keys to members would need new key
distribution. The one existing anchor is the transport session: the
registry's pinned addresses, the 3.0 handshake and the Authorizer's
installed expectations (A and B from the authority, A's first-seen pin of
other members) bind each session to one peer launch, and the codec and
Authorizer bind every control header's `Sender`, `Receiver` and `Session` to
that session. So the committing node collects each peer's preparation over
those sessions, as votes, instead of operator-carried data.

**Message.** Control kind 11 `FormationVote{Formation uuid, Manifest Hash,
Phase u8}` (the `HFSNCTL` 3.0 namespace after tags 1-10, which are
unchanged; `Formation` a valid UUID, `Manifest` the nonzero SHA-256 of the
manifest's JSON, `Phase` 1 or 2), Control class ([Normal format](../Normal-format.md#control-bodies-r01-addendum)
kind table, [Transport](../Transport.md) class table and Authorizer rules). PREPARED (1) goes from a member other than A to A; COMMITTED
(2) goes from A to a member. The Authorizer admits it without READY and
without declared roles, but only in those directions and on the sending
launch's negotiated session under the installed authority. A vote names no member: its origin is the
session's authenticated peer launch. A received vote is kept on its session
(the latest one) and ends with it.

**Steps.** As zz4 (attest, manifest, prepare), plus:

1. `FormationPrepare` records `prepared.json` with scheme
   `authenticated-v2` (055; v1 is refused).
2. `FormationAnnounce` on every member other than A sends A a PREPARED vote
   of the manifest this lifetime prepared (formation UUID and manifest
   SHA-256) over its session with A's installed launch.
3. `FormationCommit` on A checks, as before, its own record (this scheme,
   exactly this manifest, naming this lifetime) and one operator receipt per
   member, and then a PREPARED vote of this manifest from every other
   member's exact manifest launch on a bound session. Only then does it
   report SERVING (`recovery.Serving`, under the installed authority's hash,
   through `ReportReadiness`), and it sends each other member a COMMITTED
   vote. On another member, `FormationCommit` checks its own record, the
   receipts and A's COMMITTED vote of this manifest, then reports SERVING.
   A repeated commit re-checks and re-sends.

**Fail closed.** Every refusal reports nothing and leaves the status as it
was:
- a missing peer or a partly initialised group: no complete vote set;
- a lost-disk member: the others are not empty and do not prepare again; A
  pinned its first incarnation, so its new lifetime cannot even negotiate;
- a second initialisation: preparation is refused on every formed member,
  so no vote of it can exist;
- replay: a vote counts only for the manifest whose formation UUID and hash
  it names (the manifest names every member's launch), only on the session
  it arrived on (a header naming another session is refused) and only while
  that session lives;
- mismatched authority or wrong identity: a header that is not exactly the
  session's reversed header (another sender launch or incarnation, another
  authority) is refused on arrival, and a carrier never sends a header that
  is not its session's;
- identity change: a restart ends the member's sessions, so its votes are
  gone, and its new lifetime is neither named by the manifest nor admitted
  where the authority names its old launch;
- the old scheme: a `prepared.json` of `unauthenticated-v1` (or any other
  scheme) refuses announce and commit. It is never upgraded or trusted and
  counts only as "not empty".

**What still is not durable.** SERVING lives in the lifetime's readiness gate
only (since 055 `committed.json` precedes SERVING, to refuse a recovery).
A restart is never a first start and stays
RECOVERING until a restart driver exists (unchanged from zz4). A COMMITTED
vote lost with a closed session is re-sent by a repeated commit on A.

**Default path.** Every step still needs readiness gating, and only
readiness gating (`AttachReadiness`) lets the Authorizer pass votes
(`AdmitFormationVotes`, review item 8). Without it the Authorizer denies
every vote in both directions: a node never sends one, and one that arrives
on an R11 session is denied and the session closes. Replication refuses a
vote handed to it directly (`errReadinessOff`) as a second guard. The end
state matches main, where kind 11 did not decode (refused, session closed),
but the path does not: the frame now decodes and passes the codec and is
denied by the Authorizer, so the refusal is recorded with another error
text (review item 6). Nothing else changes: no state, file or goroutine is added, and
`TestW1DefaultPathUnchanged`, `TestDefaultAdminOperationSetUnchanged` and
the other default tests pass unchanged. The zq3 path (replication off) never
reaches the code.

Race run (task 445 rule): `GOMEMLIMIT=3GiB GOMAXPROCS=4 go test -race
-count=1 -timeout 60m` over the four changed packages and every package
that imports them (70 packages), on `fcccfd3` (main merged at 4f33e5d2),
2026-12-17 12:38:13-13:13:39Z: 63 passed, 6 have no tests, and
`internal/fsservice` failed once in
`TestPrivateControlNamespaceReservationAndExistingConflict` (BUSY from
`Store.Capture` at `private_namespace_test.go:56`). That code is untouched by
z45: the test captures the store while the service may still use it, and
`Capture` requires the caller to exclude all store use. It passed 10 of 10
alone under `-race`, and the whole package passed under `-race` (114.8 s) on
`adb4a42`, which adds only Markdown (it merges main at f34042bf, whose
changed files no Go file names). It is a pre-existing, load-dependent flake, recorded and
not fixed here.

**Review round (non-blocking items, both reviews PASS).** A reports SERVING
before it sends COMMITTED; a failed send now returns `ErrCommittedNotSent`,
not a refusal, and a repeated commit on A re-sends
(`TestFormationAuthenticatedCommittedNotSent`). Votes are read only under the
installed authority hash, pinned by
`TestFormationAuthenticatedVotesOnlyUnderInstalledHash` (the reviewers'
surviving mutant M8). The Authorizer admits votes only after
`AdmitFormationVotes` (`TestFormationVoteDeniedByDefault`), and its comment
now says that PREPARED is admitted from any admitted launch other than A
(membership is the formation code's check).
`TestFormationVoteControlClass` (`internal/transport`) pins the Control
class in the transport codec (the reviewers' surviving M5 there).
`TestFormationVoteControlKind` is split into the layout test and
`TestFormationVoteControlKindRefusals`.

Review-round race run: the same command over 72 packages (the changed
packages and their importers), on `9cbc108` (main merged at 4e81a38),
2026-12-17 14:31:41-15:12:33Z: 63 passed, 8 have no tests, and
`internal/normalnode` failed in one test,
`TestR22ReplicaRestartCatchesUpWithoutGatingServing`. That failure is a data race
in test-only fixture code that z45 does not touch: the test writes
`f.replicas` (`r22_replica_sim_test.go:34`) while the delivery goroutine
reads it in `deliveryFixture.dial` (`delivery_test.go:236`) with no lock.
It fails 2 of 20 runs under `-race` both on this branch and on unmodified
origin/main 83a79eb. The rest of `internal/normalnode` passed under `-race`
with that one test skipped. It is recorded here, not fixed, because the fix
is outside the review items.
`TestFormationAuthenticatedVoteNeedsReadiness` now expects the Authorizer's
refusal on send and on arrival.

Tests (red first: the two forged probes failed with "forged commit not
refused: <nil>"):
- `TestFormationForgedReceiptsLostMember` and `...LostSequencer` now see the
  forgery refused;
- `TestFormationAuthenticatedFreshGroupServes` (three real nodes on normal
  socket sessions A-B and C-A reach SERVING; the admin projection reads
  SERVING);
- `TestFormationAuthenticatedPartlyInitialisedNeverServes`,
  `...SecondInitialisationNeverServes`, `...ReplayRefused`,
  `...WrongIdentityRefused`, `...IdentityChangeRefused`,
  `...LostMemberCannotVote`, `...CommitOnlyFromSequencer` and
  `...VoteNeedsReadiness`; `TestFormationPreparedSchemeChecked` gained the
  old scheme and the announce refusal;
- `TestFormationVoteControlKind` (`internal/journal/record`: the byte layout
  built independently, phase and zero-field refusals) and
  `TestFormationVoteRules` (`internal/replication/authz`: directions,
  header, session and class).

Changed zz4 tests (none deleted): the formation group now runs normal
endpoints and carriers with sessions A-B and C-A; `form()` announces and
commits A first; `TestFormationFreshStartRecordsButStaysClosed` stops before
the commit (it formed completely and expected no SERVING);
`TestFormationSecondInitialisationRefused` expects the first formation still
serving after the refused second one; `TestFormationPreparedSchemeChecked`
forms the group first and expects `authenticated-v2` (since 055).

Mutants, each killed: the vote check always admitting; A skipping one
member; the vote compare ignoring the formation UUID, the hash or the phase;
a member taking COMMITTED from any peer; SERVING reported before the checks;
the arrival header check dropped, or only its sender part dropped; the
scheme check dropped; an announce without a prepared record; votes kept
without gating; the old scheme written; the Authorizer admitting any
direction; the codec admitting any phase or a zero formation or hash; the
vote left out of the transport codec's or the carrier's Control class. One
mutant is equivalent and was dropped: also keying votes by node alone (the
Authorizer admits only the exact expected launch on a session).

#### R22's stale-status window (closed)

`ReadinessGate` entries now carry the authority hash they were reported
under, and `ServingReady(closure, hash)` admits only under the installed
hash. `Replication.ReportReadiness(hash, status)` records a status only for
the installed closure and hash and runs under the lock `Install` holds, so
a report from the old authority's driver either lands before the install
(which forgets it) or is refused with `ErrStaleAuthority`. `RunRecovery`
takes the reporter and the hash, so an old driver stops at its next step.
Red first: `TestLateOldAuthorityReportCannotRestoreServing` failed on main
with "a late report of the old authority restored SERVING: Ready() =
<nil>"; `TestReportReadinessRefusesAndStopsOldDriver` covers no gate, no
authority, another closure, and an install in the middle of a run.

#### Promise floor and transition status

- **Promise store** (`ReplicationConfig.Promises`, nil by default, needs
  `Enabled`): Start opens the RC07 store in the control root and binds it
  as the Authorizer's promise floor before any install. Every install
  (Start and `InstallAuthority`) first completes each volume's startup
  floor from the configured `GrantReader`; until every volume is
  `StartupReady` nothing is installed (Start stays unready,
  `InstallAuthority` returns `ErrPromiseStartup`), and the Authorizer
  refuses any authority the floor closes. A nil `GrantReader` is
  unreachable coordination. `Node.Promises` exposes the store for
  transition participants. The node's own stream evidence is passed as
  none (no verified close report carries a promise on the serve path yet).
- **Transition status** (RC09): `Node.AttachTransition` (needs readiness
  gating) adds a running attempt; `Node.AdminTransitions` is the
  `admin.Config.Transition` hook, nil by default, which serves the opt-in
  `transition` operation ([Administration](../Administration.md#transition-w1)).
  Observation only: an attempt's SERVING opens no gate.

#### Default-path proof

With every W1 option off there is no new state, file, goroutine or admin
behaviour, and the single-node path zq3 tests is not changed:

- `TestW1DefaultPathUnchanged` (`internal/normalnode`), three cases:
  - replication off (the zq3 path);
  - the R11 wiring with every W1 option nil;
  - the R11 serve wiring as `replication-serve` starts it: roles, a
    `Carrier` and a `Normal` endpoint, every W1 option nil (review round 1).

  In every case:
  - the goroutine count returns to its starting value after Close: one
    more while started for the first two cases, two more for the serve
    wiring;
  - the control directory is exactly `cluster.json`, `incarnations`,
    `incarnations/<incarnation>.json` and `node.json`;
  - no readiness, formation, promise or transition state is built.

  The same test body measures identically on main's current head
  `2571da5` (2 → 3 → 2, 2 → 3 → 2 and 2 → 4 → 2 goroutines, the same
  listing) and before that on the merge base `9b43644`.
- `TestDefaultAdminOperationSetUnchanged` (`internal/admin`): with no hook,
  `status` is the only Read-level operation and `test-fault` the only
  control; `replication-lag`, `readiness`, `transition`, `formation` and
  unknown names are denied and audited. The real `status` reply read from
  the socket has no `transitions`, `readiness` or `replication_lag`. Review
  round 1 found that the earlier check encoded a hand-built reply and missed
  mutant A4 (`transitions` added to every status reply); A4 is now killed.
- `TestFormationOffWithoutReadiness` and `TestNoPromiseFloorByDefault`: the
  formation steps and the promise store write nothing without their
  options.
- The single-node daemon (`serve`, `mount`) never calls `normalnode.Start`,
  and no file under `internal/fsservice`, `internal/daemoncli` or `cmd/`
  changed.

#### Not done (remaining W1 work)

- **Daemon configuration.** Done by task 155: opt-in keys on
  `replication-serve` set `Readiness`, `Promises` (with an etcd grant
  client) and the admin hooks. Details, defaults and the default-path proof:
  [W1 daemon configuration (155)](../Replication-protocol-W1-config.md).
- **Transition controller driving readiness.** Task 255 routes I3 through
  `Replication.Install` and reports INSTALLING/SERVING
  ([participant](../Replication-protocol-W1-config.md#transition-participant-255)).
  No daemon path builds it; the other participants (closers, surveyors,
  materializers, etcd, fence broker) are not in the daemon.
- **Restart driver in the daemon.** Task 355: `replication-serve --restart`
  (off by default) runs one restart pass
  ([Restart driver (355)](../Replication-protocol-W1-config.md#restart-driver-355)).
  By G-12 a restarted A or B reports its transition hold; the `7r3`
  `recovery.Machine` for any other node is deferred in the daemon (its
  immediate predecessor launch is not known).
- **R07/RC15 deferrals** stay deferred, with the reasons recorded at
  [Simulation R07](../Simulation.md#returning-former-owner-scenario-r07-rc15)
  and [Takeover RC15](../Takeover.md#rc15-returning-owner-implementation-decisions):
  catch-up from the successor authority needs successor writes after
  activation (without `all_origin_client_io` the serve path refuses every
  REQUEST, G-09; with it, a new authority over written data) and a transition
  run in the daemon (task 255 routes I3, but nothing builds the participant);
  the launch-exact "held by its own old launch" check
  needs `internal/recovery/rejoin` wired into a running node, and on the
  serve path an installed authority is never replaced.
- **Authenticated formation** (the first-start path to SERVING), its
  transport, and recovery of a half-formed group (above).
- **The gate's exported `Report`** (review round 1, N2): any in-process
  caller holding the installed hash can set a status without forming, and a
  direct `Report` under an old hash can overwrite the current entry (fail
  closed, liveness only). No daemon path reaches it; narrow it in the next
  slice.

Race record of the first submission (superseded by review round 1's
record below; task 445 rule): commit
`528d67517dc7af986ddca025bfabdd9753762dab` (the last code commit; later
commits change only Markdown and Go comments),
`GOMEMLIMIT=3GiB GOMAXPROCS=4 go test -race -count=1 -p 2 -timeout 55m` over
29 packages (`internal/admin`, `internal/normalnode` and every package that
imports either, including through tests:
`cmd/{hfs-controlled-runtime,hfs-lab,hfs-retained9p-operator,hfs-runtime-prep,hfs-smoke-driver,homelabfs}`,
`internal/admin/emergencyadmin`, `checkpoint/closure`, `controlledruntime`,
`daemoncli`, `emergency/{activation,admit,exit,gate,local,registry}`,
`journal/emergency`, `labrunner`, `metrics`,
`recovery/{evidence,fullrestart,loss}`, `replication/simtest`,
`retained9plab`, `runtimeprep`, `snapshot/{barrier,restore}`),
2026-12-17 08:50:56-09:23:34Z, wall 32 min 38 s, cloud container `vm`
(4 CPUs): **all pass** (`replication/simtest` 1778 s, `controlledruntime`
1027 s, `normalnode` 24.4 s, `daemoncli` 11.6 s, `admin` 3.2 s). Lint:
staticcheck 2026.1 on `normalnode`, `admin` and `recovery/transition`
clean; golangci-lint not run (the installed binary is built with go1.25 and
refuses this go1.26 module).

Race record of review round 1 (task 445 rule): commit
`d68f34a2` (the last code commit), the same command and the same 29
packages, 2026-12-17 09:48:33-10:19:48Z, wall 31 min 15 s, cloud container
`vm` (4 CPUs): **all pass** (`replication/simtest` 1752 s,
`controlledruntime` 986 s, `normalnode` 18.4 s, `daemoncli` 8.4 s, `admin`
3.2 s). Staticcheck 2026.1 on `normalnode` and `admin` clean.

Race record of review round 2 (task 445 rule): commit
`cf3123a9` (the last code commit), the same command and the same 29
packages, 2026-12-17 10:53:24-11:25:50Z, wall 32 min 26 s, cloud container
`vm` (4 CPUs): **all pass** (`replication/simtest` 1842 s,
`controlledruntime` 1071 s, `normalnode` 20.7 s, `daemoncli` 11.6 s,
`admin` 3.2 s). Staticcheck 2026.1 on `normalnode` and `admin` clean.

Race record of review round 3 (tests only, `internal/normalnode` the only
changed package, as the orchestrator asked): commit `664c6fe3` (after
merging `origin/main`), `GOMEMLIMIT=3GiB GOMAXPROCS=4 go test -race -count=1
-timeout 55m ./internal/normalnode`, 2026-12-17 11:42:37-11:42:59Z, cloud
container `vm`: **pass** (18.7 s). 664c6fe3 had deleted
`TestFormationLostMemberDoesNotReachServing` and
`TestFormationPartlyInitialisedGroupDoesNotReachServing` by mistake;
`d19ee8af` restores both verbatim from `cf3123a9`. Race record of that
commit: the same command, 2026-12-17 11:48:52-11:49:14Z, cloud container
`vm`: **pass** (18.7 s).

Reserve bounded credits before grants for origin staging/sync/result fragments,
A's complete logical overlay, M's accepted graph, retries, reader domains and
recovery/control reserve. Fairly queue origins/volumes, bound client waits and
background workers, and persist admitted obligations beyond client cancellation.
Use persistent control/live-data/bulk classes with one framing writer per socket;
all classes authenticate authority and bound messages/bytes/connections. Slow
origin, partner or offline replica eventually backpressures its affected closure.

Concrete conflicting and uncertain histories for the successor model:

| Trace (all slots share one closure authority) | Required outcome |
|---|---|
| File initially `abcd`. O1 wins slot 1: overwrite offset 1 with `XY`; O2 wins slot 2: truncate to 2, then slot 3 extends to 4. | Reads after slot 1 see `aXYd`; after slot 3 see `aX` plus two zero bytes, including on A before disk apply. A staged slot 2 cannot affect a slot-1 read. |
| Empty file. O1 and O2 concurrently append `aa` and `bb`; A grants O2 first. | O2 gets offset 0, O1 gets offset 2, final bytes `bbaa`; retrying O2's same claim cannot append again. |
| A grants O1's chmod removing U's write permission; U's O2 write was already queued. | A publishes chmod first, then authorizes the O2 request against that new cut and denies it. O2's earlier cached mode cannot supply authority. |
| Outside origin O3 durably COMMITs slot 4; A selects/publishes it only in RAM; reply is lost; then A crashes. | O3's COMMIT/result and all earlier origin dependencies preserve the selected history. R's two surviving replica disks alone cannot declare slot 4 absent. Missing O3 with no equivalent complete coverage gates recovery; same-ID retry remains unknown until resolved. |
| O1 receives slot 5 then pauses before any durable choice; O2 requests slot 6. | O2 waits. Timeout cannot free slot 5. O1's exact durable DECLINE permits protected NO_EFFECT; its delayed original grant cannot later COMMIT. |
| O=A syncs COMMIT; B emits COMMIT_ACCEPT then crashes; its old receipt arrives before A learns that fact. A can finish before that notification. | Receipt certifies B's earlier retention. Losing A's unique disk too may lose the result under the accepted durability gap. A new B incarnation cannot use its empty tail to prove ABORT or regain readiness. |

Task `dz3` must check at least these concrete traces, with delayed messages and
unobserved RAM loss, independent backing apply and an external reply/read oracle:

- O1/O2 overlap writes to one offset; append/append; create/create; rename/unlink;
  truncate then extension; chmod then an otherwise permitted write. One grant
  order determines redo, permissions, offsets and observations.
- O1 gets a grant then pauses. O2 cannot leap the hole. A deadline cannot create
  NO_EFFECT; a durable DECLINE can. A delayed grant after DECLINE cannot commit.
- O1 outside R syncs COMMIT; A selects in RAM while its disk/apply is blocked.
  A read and O2's next planning cut include the result. Staged O2 is invisible.
- Lost PREPARED_ACCEPT/COMMIT_ACCEPT/SELECTED/PUBLISHED/result reply; duplicate
  exact request through O2; A or O restart between phases. Preserve original
  choice and result; conflicting canonical intent and reused grant are rejected.
- Owner-origin rejects self memory; B's pre-crash acceptance arrives late after
  unobserved RAM loss. Model the accepted durability loss case without perfect
  detection. Known restart cannot restore old readiness or prove tail absence.
- A crashes after interleaved O1/O2 durable fragments. Survey all S, including
  outside R; a missing report without equivalent complete coverage, or a missing
  dependency, prevents activation. Two placement replicas and a new etcd epoch cannot invent the missing source.
- A transaction/foreign home and a concurrent remote chmod/write/barrier share
  the closure order and one view barrier. Missing prepare/result/source pins
  cannot yield partial namespace/data visibility or permit retention.
- Two independent reader/cache domains, delayed invalidation and writable mmap;
  no post-success stale result, speculative read or cache bypass. A failed
  positive fence/barrier blocks publication/activation rather than weakens it.

Conditional progress assumes stable installed authority, available O/A (and B
for owner-origin), fair finite load/delivery/workers, sufficient capacity and
working frontend barriers. Failed origins or unknown close reports can block;
client wait deadlines do not weaken safety. Passing old v1 profiles or this
prose review proves none of the new distributed/runtime/kernel obligations.
No test or lab execution is authorized here; each run retains
[Test automation](../../Test-automation.md) approval requirements.
