# Emergency wiring EW1b: the plan (task e65, plan only)

> **What:** the plan for EW1b, part 2 of the emergency split: wiring the
> host registry, the boot gate, the LaunchEvidence verifier, the four
> controllers, durable approval replay, the emergency audit lines and the
> fsservice local-only path into the real daemon, all off by default, and
> what the lab runs E02-E04 need. No code is written by this task.
> **When:** before writing or reviewing any EW1b commit, before adding a
> crash point for an emergency file, and before filling an E02-E04 window.
> **Sections:** 0 status; 1 what exists on main; 2 change list; 3 rules to
> keep; 4 crash points and files; 5 lab E02-E04; 6 open questions.
> This summary is not normative; the text below decides.

## 0. Status and scope

Task e65. Status 2026-12-19: C1-C5 built, off by default, never run on the lab. C6-C9 not written:
they wait for the broker process (W9), C9 also for Q1. See [wiring](../spec/Emergency-daemon-wiring.md).

Source: the EW1 row of `REPORT.md` on branch
`origin/plan-report/20261213-emergency-membership-split` (section 2.2, "Post-zq3 stubs"): *wire
EM12-EM17 and EM24: fsservice local-only mutation path, normalnode boot gate, daemoncli `hfsctl
emergency`, admin recovery dispatch, host broker registry installation and the `lv3` verifier;
lab E01-E04.* EW1 was split in l15's review round 1. EW1a (l15, merge `87158045`) delivered the
EM24 policy and the emergency operations, every effect refused. EW1b is everything else in that
row ([Administration, EW1 daemon dispatch](../spec/Administration.md#ew1-daemon-dispatch)).

Binding context: [Direction](../Direction.md) (new wiring stays off by default; the single-node
default path must not change), AGENTS.md's hard rules, and Paul's standing rule for decisions
(fail closed, smallest scope, defer the feature). Every default in section 6 is taken under that
rule and the owner may override it.

**The plan's main finding.** The seven `internal/emergency` packages are simulation components
with memory stores and interface seams. Four things they need do not exist in the repository: a
host-side registry that three guests can reach, a real broker executor and launch guard (broker task W9), a
recovery-administrator client (EW4), and a way for fsservice to author emergency-format frames.
EW1b can wire and test everything in the real daemon process on one machine, but the lab runs
E02-E04 cannot pass honestly before the first three exist (section 5). The plan therefore orders
the code so that each commit is useful and safe without the lab.

## 1. What exists on main after EW1a

### 1.1 Wired by EW1a (reachable in the daemon, off by default)

| What | Where |
|---|---|
| Keys `all_origin_admin_policy`, `all_origin_emergency`; their dependency checks | `internal/daemoncli/config.go:64-70`, `w1keys.go:48-67` |
| Policy file loader: `O_NOFOLLOW`, regular file, owner = effective UID, no group/other write, 16 KiB, canonical bytes, `daemon_uid` = effective UID | `internal/daemoncli/emergency.go:55-83` |
| Policy applied to the socket, to accept-loss and to the emergency command | `emergency.go:88-112` (`applyAdminPolicy`), called from `w1keys.go:193` (`startServeAdmin`, `w1keys.go:167`) |
| `emergencyCommand`: status answers `{"registry_installed":false}`, previews refused, approve/apply/resume write one `denied` admin Event and return `errNoEmergencyRegistry` | `emergency.go:115-152`, error at `:51` |
| CLI `homelabfs emergency --config FILE --status\|--request FILE` | `emergency.go:157-195`, `cli.go:34` |
| Server hook: `EmergencyService`, Recovery-level operations serialized with controls, `CallEmergency` | `internal/admin/emergency_serve.go:25-53`, `:58-90`; `server.go:104`, `:140`; `types.go:142-144` |
| EM24 policy: `Validate`, `Allows` (exact level, no implicit daemon UID or root), `Authorize`, `DecodePolicy` | `internal/admin/policy.go:39`, `:80`, `:96`, `:115` |
| Accept-loss takes the policy instead of the daemon-UID rule | `internal/recovery/loss/command.go` (`Command.Policy`) |

### 1.2 Present but not wired (simulation components, PRE-zq3)

| Package | Entry points EW1b will call | Stores that are memory-only today |
|---|---|---|
| `internal/emergency/registry` | `Enroll` `registry.go:101`, `Open` `:141`, `Current` `:155`, `Reconcile` `:177`, `CAS` `:227`, `Preview` `coordination.go:159`; `Config` `registry.go:40` (needs `Signer`, `Approvals`, `Policy`); `LossObserver` `lossview.go:18` | none: `VFSStore` `vfsstore.go:20` is durable (`objects/<kind>-<sha256>`, pointers `CURRENT`, `FRONTIER`, `store.go:17-18`) |
| `internal/emergency/gate` | `Decide` `boot.go:115` over `BootEvidence` `:91`; `Authorizer` `authz.go:94`, `New` `:103`, `Install` `:122`, `Check` `:172` | `Witness` `boot.go:64` has no store: "the caller persists the returned witness" |
| `internal/emergency/activation` | `Controller` `controller.go:111`, `New` `:116`, `Apply`/`Start` `apply.go:35`/`:47`, `Run`/`Step` `run.go:17`/`:28`; seams `Guards` `:47`, `Mirror` `:54`, `Exclusion` `:61`, `Survey` `:67`, `LocalDurable` `:81`, `Activator` `:87` | `StepStore` `stepstore.go:33` (only `MemStepStore` `:39`) |
| `internal/emergency/local` | `Activate` `journal.go:129`, `Append` `:194`, `Sync` `:312`, `Protect` `protect.go:33`, `Restart` `restart.go:37`; `Disk` `store.go:20` | none: disk layout `frames/`, `objects/`, `evidence/`, `quarantine/`, witness `PROTECTED` (`store.go:27-34`); a simulation layout, not the segment format |
| `internal/emergency/admit` | `Admit` `admit.go:26`, `Revoke` `revoke.go:31`, `Revalidate`/`Resume`/`ReleasePins` `controller.go:221`/`:232`/`:250`, `OpenPeer` `peer.go:81`, `GateSessions` `controller.go:38` | `Pins` `pins.go:15` (only `MemPins` `:31`) |
| `internal/emergency/exit` | `Start` `start.go:28`, `Run` `run.go:16`, `Participant` `participant.go:86` (`Hold` `:110`, `Install` `:145`, `Protect` `:302`, `Commit` `:316`) | `StepStore` `stepstore.go:18`, `NodeStore` `participant.go:43`, `Lineage` `lineage.go:64` (only `MemLineage` `:79` over `coord.Memory`) |
| `internal/emergency/retain` | `NewLedger` `admit.go:94`, `Admit` `:118`, `Complete` `:183`, `VerifyArchive` `archive.go:79`, `Gate.Trim` `trim.go:35`, `AfterDiskLoss` `diskloss.go:25` | the `Ledger` is in memory and rebuilt from the Budget |
| `internal/journal/emergency` | `LaunchEvidenceVerifier` `control_launch.go:104`, `DefaultLaunchEvidenceVerifier` `:116` (refuses every version), `CheckLaunchEvidence` `:123` | - |
| `internal/admin/emergencyadmin` | `EmergencyApprovalGuard` `emergency_codec.go:506` (in memory, `Admit` `:534`), `EmergencyEvent` `:622`, `EncodeEmergencyEvent` `:638`, plan/approval documents `:117`, `:228` | the guard's nonces, transitions and last ordinal |
| `internal/fencebroker` | broker machine `broker.go:36`, `CheckLaunch` `guard.go:51`; strict codec and its verifier (`NewVerifier` `codec/verifier.go:65`, `Verify` `:82`, `Check` `:105`, forms 1 and 2 `codec/envelope.go:29`) | `MemStore` and the file store `filestore` (8b5), SSH executor and preflight `sshexec` (s15); nothing opens or runs them |

### 1.3 The seams EW1b must cut into

- **Daemon start.** `replication-serve` calls `normalnode.Start`
  (`internal/daemoncli/replserve.go:124`), then `startServeAdmin`. `normalnode.Start`
  (`internal/normalnode/node.go:77`) loads the cluster registry, starts the lifetime, builds
  replication, sets the Authorizer (`normalAuthorizer`, `node.go:116`) and only then listens.
  There is no emergency check before `endpoint.Listen`.
- **Audit.** `admin.AuditLog.RecordLine` (`internal/admin/audit.go:93`) accepts only an admin
  Event or a LossEvent (`validateAuditLine`, `audit.go:166`). An `EmergencyEvent` line is
  refused today.
- **fsservice.** The only commit seam is `Protocol.Protect` (`internal/fsservice/types.go:49`),
  called from `journalProtected` (`service.go:463`). No production `Protocol` exists:
  `configure` (`service.go:596-604`) wants a Protocol unless the disposable Validation profile
  is set, and the daemon refuses every non-validation publication
  (`internal/daemoncli/cli.go:152`). `replication-serve` serves no filesystem at all
  (`w1keys.go:163-166`). fsservice appends v1 `record.Mutation`/`record.Commit` frames under a
  v1 `record.Authority`, which the Emergency spec says cannot carry an emergency ([format
  gates](../spec/Emergency/03-exit-retention-gates.md#format-and-implementation-gates)).
- **Crash harness.** `internal/storage/storagecrash` kills a child that serves through
  `fsservice.New` with the validation profile (`volume_test.go:45`, `:200`); points come from
  `failpoint.StorageNames()` (`internal/failpoint/names.go:158-174`) and `TestCrashCoverage`
  (`coverage_test.go:166`) fails for a registered point without a case or a named delegate. The
  daemon's own child-kill test is `internal/daemoncli/crash_test.go:43`.

## 2. Change list

Nine commits, each mergeable on its own, each behind a key that is absent by default. Every
commit starts with its failing test and records "Red first: `<test>` failed with `<message>`"
(worker card). Every commit also extends `TestW1KeysAbsentChangeNothing` and
`TestNFSKeysAbsentChangeNothing` with its key name, so the default path proof grows with the
keys.

### 2.1 Keys

All are read only by `replication-serve`; `serve`, `mount` and `nfs-serve` refuse them, like the
W1 keys.

| Key | Needs | Effect when set | Commit |
|---|---|---|---|
| `all_origin_emergency_control` (clean absolute path of a binding file) | `all_origin_emergency` | open the enrolled registry read-only; real status and previews | C2 |
| `all_origin_emergency_boot_gate` (bool) | the control key | boot decision and witness before `Listen`; emergency Authorizer installed | C3 |
| `all_origin_emergency_apply` (bool) | the boot gate key | approve, apply and resume have effects; durable replay; audit lines | C5-C8 |
| `all_origin_emergency_local` (bool) | the apply key | the local-only journal and the retention ledger behind the service seam | C9 |

There is deliberately **no key for the verifier and none for retention**: a switch that selects
a verifier is what D11 forbids, and a switch that turns stop-writes off would be a way to lose
accepted work. The verifier is chosen by the enrollment pins alone; retention is always on with
the local path.

The binding file (`homelabfs.emergency-binding/1`, canonical JSON, checked exactly like the
policy file: no symlink, regular, owned by the daemon UID, no group or other write, at most 16
KiB) holds: registry, cluster and run UUIDs, the object minor, the frontier key ID and
**public** key, the host-store, audit-store, witness and journal directories, the host boot ID,
and the broker pins (policy, allowlist and attestation key digests). It holds no private key.
Each named directory must exist, be owned by the daemon UID with mode 0700, and sit outside
`volume_dir`, `mountpoint` and each other; a missing directory refuses the start and is never
created ("no missing-file initialization is allowed on boot").

### 2.2 Commits

**C1. Audit lines.** `internal/admin/audit.go`: `validateAuditLine` also accepts one canonical
`EmergencyEvent` line (decoded strictly through a validator the `emergencyadmin` package
registers, since `admin` cannot import it). Switch: none needed; nothing writes such a line
until C5.
- Red first: `TestAuditAcceptsEmergencyEvent` (a valid `requested` line is refused today
  with `validateAuditLine`'s "invalid audit record").
- Negative: `TestAuditRefusesMalformedEmergencyEvent` (unknown field, null plan digest on a
  non-denied outcome, approver UID not the peer's on approve);
  `TestAuditReopenValidatesEmergencyLines` (reopen of a file holding all three line kinds; a
  torn last line is refused as today).

**C2. Registry installation, read-only.** New package `internal/emergency/hostreg`: load the
binding, open both `VFSStore`s on the `os` backend, `registry.Open` with a nil `Signer` and nil
`Approvals` (so no CAS can succeed and every approval is refused). `emergencyCommand` gets the
registry: `emergency-status` reports mode, generation, designated node, phase and revision, the
gates, the witness and the last durable progress, and `registry_installed:true`; the three
previews call `Registry.Preview` and return a plan document. Approve, apply and resume stay as
in EW1a. Switch: `all_origin_emergency_control`.
- Red first: `TestEmergencyStatusReportsEnrolledRegistry` (status still says
  `registry_installed:false` with a test-enrolled registry on disk).
- Negative: `TestEmergencyControlRefusesStart` table: binding symlinked, group-writable,
  noncanonical, foreign owner; directory missing; pointer missing (never initialized); CURRENT
  older than the frontier (continuity lost: start refused, files byte-identical afterwards);
  pending publish (status says "pending", previews refused, **no Reconcile on boot**).
  `TestEmergencyControlAbsentChangesNothing` (no file opened, same replies as EW1a).
  `TestPreviewWritesNothing` (directory listing and hashes before and after).

**C3. Boot gate and emergency Authorizer.** `normalnode.Config` gains an optional `Emergency`
hook (nil by default) that `Start` calls after `cluster.Start` has fixed the incarnation and
**before** `startReplication` and `endpoint.Listen`. The hook (in `hostreg`) loads the enrolled
members, the persisted witness, the exact CURRENT Control bytes and the broker guard, calls
`gate.Decide` (`boot.go:115-140`) and acts on its one outcome. Switch:
`all_origin_emergency_boot_gate`.

| Outcome (when) | Written | Endpoint | Sessions |
|---|---|---|---|
| *Refuse* (identity, Control or witness check fails; guard unreadable or revision 0, `boot.go:182-187`; designated node with another launch) | nothing | never listens; `Start` fails, the process exits, so no admin socket either | none |
| *Normal* (Control ENROLLED or EXIT_COMMITTED) | the witness, synced before anything else | listens | normal Authorizer wrapped in `gate.Authorizer` |
| *Barred* (Control active, this node not designated) | the witness | **listens**: an admitted peer needs a session for its grant (C7) | every normal frame and join refused; only a current recovery-only grant's transfer kinds; no authority installed, never ready, no autojoin |
| *RecoveringEmergency* (designated, exactly `Control.Current`) | the witness | listens | emergency policy; replication's authority stays uninstalled; serving waits for C9 |

A failed witness sync is a Refuse. The guard is checked before the phase, so **without a guard
source no outcome but Refuse is reachable**, a Normal boot included.
- Red first: `TestBootGateBarredAdmitsNoNormalSession` (an active Control names another
  designated node and the guard is readable: today the daemon accepts a normal session; after
  C3 it listens, refuses that session and has persisted the witness).
- Negative: `TestBootGateRefuseOpensNoListener`, a table through the real `Start`: control
  unreadable, corrupt, below the witnessed revision, another registry, guard below the witness,
  guard unreadable or revision 0, designated node with another launch: each refuses, opens no
  listener (checked with a dial) and writes nothing.
  `TestBootGateAbsentKeepsNormalAuthorizer` (key absent: `endpointAuthorizer` exactly as today).
  `TestWitnessPersistedBeforeActing` (kill after the decision and before the witness sync: next
  start decides again from the old witness).
- The guard reader arrives with C4 and has nothing to read until the broker store exists, so
  outside tests **every boot with this key refuses at guard load**. That is the intended
  fail-closed state.

**C4. Guard source and the LaunchEvidence verifier (lv3).** New package
`internal/emergency/launchverify`: an `em.LaunchEvidenceVerifier` that admits only
`verifier_version` 2 with `coverage_form` 2, decodes the artifact with the pinned strict codec
(`fencebroker/codec`, form 2), checks the signature against the enrolled attestation key, the
pinned policy and allowlist digests, the plan's old launches (full coverage, no launch missing
or extra), the successor refs, the pinned host boot and current guard continuity through
`codec.GuardState`. Anything else returns `ErrVerifierUnimplemented`. `hostreg` builds it from
the binding's pins; with a pin missing it is the refusing default. A read-only guard reader over
the broker's store interface is added beside it; without a readable broker store it returns an
error (C3 then refuses to boot). Switch: none of its own; reached only under the boot gate and
apply keys.
- Red first: `TestLaunchVerifierAcceptsPinnedForm2` (the default verifier refuses a correctly
  signed form-2 fixture built by the broker machine with a test key).
- Negative (each must refuse and leave the registry unchanged): wrong key, wrong policy or
  allowlist digest, form 1, version 1 or 3, another plan, one old launch not covered, an extra
  launch, replayed evidence of an earlier transition, guard revision below the evidence, another
  host boot, truncated or trailing bytes (fuzz seed corpus from the codec's goldens).
  `TestVerifierComesOnlyFromPins`: the one constructor takes the binding's pins and nothing
  else, and every incomplete pin set yields the refusing default (D11; a test on the
  constructor's inputs, not a source scan).
- This commit does not write a broker file store, executor or enrolment preflight: those are broker task W9
  (section 6, Q3).

**C5. Approve, durable approval replay, emergency audit lines.** New durable replay state
(section 4) replaces the in-memory `EmergencyApprovalGuard` bookkeeping: nonces, the
transition-to-plan binding and the last audit ordinal are loaded at start and synced before an
approval is admitted. `emergency-approve` checks the confirm text and the policy, fills UID,
connection and window on the server, and returns an approval document; the registry's
`ApprovalVerifier` checks it against the audit file. Every audited operation writes
`EmergencyEvent` lines: `requested` before the effect, then `applied` or `rejected`; `denied`
stays one line. Switch: `all_origin_emergency_apply`.
- Red first: `TestApprovalReplayRefusedAfterRestart` (a consumed approval is admitted again by a
  fresh process today, because the guard is in memory).
- Negative: replayed nonce, lower or equal ordinal, another plan for a bound transition, expired
  window, approver not listed for Recovery, approver equal to the daemon UID, policy digest
  changed since approval, full replay store (refuses, never forgets).
  `TestAuditUnavailableDeniesEffect` (audit append fails: no effect, no replay record).
  `TestReplayRecordSyncedBeforeEffect` (kill between the replay sync and the registry CAS:
  restart resumes the same transition and does not admit a second apply).

**C6. Activation controller.** `emergency-apply` (action 1 or 2) and `emergency-resume` drive
`activation.Controller` with: a durable `StepStore`, the real registry with its `Signer` (Q2),
the C4 verifier, a `Mirror` over `coord` when etcd endpoints are configured (unreachable
coordination refuses), `Guards` and `Exclusion` from the broker reader, `Survey` over the node's
own journal root. Without a broker the attempt stops in EXCLUDING and waits: `status
--transition` names the missing evidence. Switch: `all_origin_emergency_apply`.
- Red first: `TestApplyActivationReachesExcludingAndWaits` (apply returns
  `errNoEmergencyRegistry` today).
- Negative, sim E01 against the real daemon process: quorum loss, valid admin identity, old etcd
  majority, higher claimed epoch, wrong, partial or replayed proof, hung stop, missing guard:
  none passes EXCLUDING and the registry, step store and local stores are byte-identical.
  `TestTwoPlansOnePredecessorOneWinner`. Crash at every step resumes the same attempt with
  byte-identical objects (section 4).

**C7. Admission controller.** `emergency-apply` (action 3), revoke on budget deadline,
`admit.Controller` with durable `Pins`, `admit.GateSessions` over the C3 Authorizer; the
admitted member opens `admit.OpenPeer` when its own boot gate says Barred and the exact grant
names its launch. Staging stays private and is never installed here. Switch:
`all_origin_emergency_apply`.
- Red first: `TestApplyAdmitPublishesOneGrant`.
- Negative: a second unrevoked grant, a grant for another launch, a peer restart with a new
  incarnation (grant not valid), revocation persists before sessions close and pins survive it,
  a recovery-only peer sends a normal ACK (session closed), `Peer.Serving()` and `Ready()` stay
  false.

**C8. Exit controller.** `emergency-apply` (action 5): `exit.Controller` with durable
`StepStore` and `NodeStore`, a `Lineage` over the real coordination client, `Pair` over the
recovery session to the admitted peer, successor authorities installed through the existing
`normalnode.InstallAuthorityFile` path only after both EXIT_COMMITTED records are durable.
Switch: `all_origin_emergency_apply`.
- Red first: `TestExitCommittedBeforeAnyGate` (gate-release oracle).
- Negative: one receipt only, wrong B incarnation, partial MODE_INSTALL, crash at each of the
  six steps, a local-only completion attempted after NORMAL_REQUIRED (refused), a barred
  member's rejoin after exit (refused), an unbarred known member's rejoin (M02: admitted through
  RC15).

**C9. Local-only path and retention.** New package `internal/emergency/serve`: an
`fsservice.Protocol` whose `Protect` asks the retention `Ledger` for a ticket (stop-writes
before the reserve), appends and syncs the proposal's frames and dependencies in the
`local.Journal`, calls `Journal.Protect` and returns the encoded completion; `Authorize`
verifies that proof against the witness; `Check` refuses unless the boot decision was
RecoveringEmergency for this launch and the Control is EMERGENCY_ACTIVE. The activation
`Activator` and `local.Restart` open it. A gated journal blocks the service (`Service.block`),
exactly as a failed partner protection does today. No edit to `journalProtected`. Switch:
`all_origin_emergency_local`.
- Red first: `TestEmergencyProtocolRefusesUnsyncedProposal`.
- Negative: ENOSPC and a failed sync gate without a success reply (E02, E04 sims against the
  adapter), admission at `stop_at - 1`, `stop_at` and the reserve, no trim without
  `VerifyArchive`, completion refused after NORMAL_REQUIRED (`exit.Participant.Protect`),
  restart replays the proof chain and quarantines uncovered frames, a stream shorter than the
  witness refuses.
- **Scope limit (Q1).** fsservice writes v1 frames under a v1 Authority. Until a reviewed
  mapping to emergency-format frames exists, the adapter is built and tested against proposals
  but **no daemon command constructs an fsservice with it**: `replication-serve` serves no
  filesystem and `serve`/`nfs-serve` accept only the validation profile, and this commit changes
  neither. C9 is the last commit so that it can be cut without touching C1-C8.

### 2.3 Checks for every commit

Own tests while working; then once: full suite, `-race`, lint; the changed packages once as a
non-root user (the policy, binding and directory ownership checks behave differently as root).
C3 and C9 touch `normalnode` and the fsservice seam: run the near packages and every importer
(`go list -deps -test`) first, `replication/simtest` and the frozen 9p packages as separate
commands ([Test
automation](../Test-automation.md#frozen-9p-packages-in-storage-and-nfs-work-observer-2026-12-17)).
Each commit states in its message that the single-node default path is unchanged and names the
test that shows it.

## 3. Rules EW1b must keep

From [Emergency-format](../spec/Emergency-format.md) (parts 2, 3, 6):

1. **One registry, never initialized on boot.** Only the explicit `Enroll` creates it. `Open`
   never writes. A restored older CURRENT or audit, another key or a missing witness is lost
   continuity and blocks for good; the daemon must not offer a repair.
2. **Publish order** (EM11 decision 1): referenced objects, the Control record, the signed
   frontier object, the audit `FRONTIER` pointer, the host `CURRENT` pointer; each object an
   exclusive create, file sync and parent sync; each pointer a temporary file, sync, rename and
   parent sync. EW1b adds files around this order and never inside it.
3. **Pending publish.** Only the identical pending publish is completed, and only by an explicit
   `Reconcile` from an authorized resume, never by a boot or a status read.
4. **Kind 8 needs the pinned strict verifier** with guard continuity and full coverage. An
   unknown verifier blocks. A raw hash, a missing process, a signature alone or a timestamp is
   not evidence (D11: no configuration selects a test double).
5. **Cold start order.** Identity, control, guard, audit frontier, promises, namespace bars and
   the selected graph load before network acceptance, client APIs or mount publication. Only
   status under the admin socket may precede readiness.
6. **Serial and `deny_v1` never go back;** grants and revocations are append-only; at most one
   unrevoked grant per role.
7. **Local-only predicate** ([Emergency part
   2](../spec/Emergency/02-activation-commit-admission.md#local-only-commit-and-visibility)):
   frames and everything they name synced by this launch, then one E_PROTECT, then the graph
   verified over synced bytes only, then the proof synced, then the witness republished. Any
   failed write, sync or rename gates the journal until restart; no retry of a failed sync.
8. **No inherited receipts.** A new launch re-syncs what it accepts, quarantines what no proof
   covers, and never replays an applied tree.

From [Takeover](../spec/Takeover.md) (part 4, "Normal recovery generation and the emergency
generation"; part 9, fence policy):

9. **The two flows exclude each other.** Preview and every new-transition CAS refuse while
   `loss_hold` names a scope closure or the closure of an unavailable volume; no hold source
   fails closed. The loss machine reads the emergency state through `loss.Emergency`
   (`internal/recovery/loss/effects.go:60`, read at `machine.go:209` and `:227`); wherever the
   daemon builds those effects, C2 supplies `registry.LossObserver`, so an unreadable or pending
   registry makes the loss step wait. `acceptLossCommand` (`internal/daemoncli/acceptloss.go:41`) supplies no observer in
   that file today (review round 1); C2's first test pins where it must go.
10. **Approvals are not interchangeable** between accept-loss and emergency, and a normal-mode
    approval never stands in for an activation or a loss.
11. **Fence policy is `native-vm-stop-v1` only,** with its enrolled targets and bounds. EW1b
    adds no stop, power, Rocky or production action and no force. An UNKNOWN broker outcome
    keeps the gates shut.
12. **Registry beats mirror; denial wins.** The etcd emergency policy is written only after the
    INTENT CAS, and a node consults its local emergency state first (G5).

From
[Administration](../spec/Administration.md#privilege-levels-and-the-recovery-administrator-em24)
(EM24):

13. **No implicit daemon UID,** no implicit root, no GID match, no inheritance between levels.
    `recovery` never lists the daemon UID. EW1b code must not add a path where the daemon
    process itself approves, applies or resumes: a resume after a restart happens only on a
    Recovery principal's request, and the boot path may read and decide but never CAS.
14. **Identity is the kernel peer UID** on the existing socket. No second socket, no
    JSON-supplied identity. The server, not the client, fills UID, connection and window of an
    approval.
15. **Audit before effect.** If the audit append fails, the request is denied and nothing
    changes. Status and preview are not audited.

Fail closed, in general:

16. Every key absent: byte-for-byte EW1a behaviour. Every key present with a missing dependency:
    the start refuses with the named key.
17. An ambiguous sync result keeps gates closed and preserves both the candidate and its
    predecessor. Nothing EW1b adds deletes, truncates or rewrites a registry, audit, witness,
    journal or quarantine file, with two stated exceptions: `ReleasePins` unlinks a pin file
    after an explicit reconciliation, and the existing `VFSStore.CreateObject` unlinks the
    residue of an unsynced create whose bytes do not match its name.
18. A phase label is never proof: each step rechecks its predicate from durable bytes.

A reviewer of each commit compares its summary with these rules (AGENTS.md asks this for the
safety specs).

## 4. Crash points and files outside the journal

### 4.1 New files

Every file below is outside the volume journal and outside `fsservice.Workspace`. "Read at
start" is the boot path of C3 unless stated. Paths are relative to the binding's directories.

| File | Steps | Read at start by | Short, empty, torn or missing | Commit |
|---|---|---|---|---|
| Binding file | written by the operator, never by the daemon | `hostreg` loader | any defect refuses the start | C2 |
| Host store `objects/<kind>-<sha256>` | exclusive create, write, fsync, parent sync (existing `VFSStore.CreateObject`) | `registry.Open` through CURRENT | a name whose bytes differ from its hash is the residue of an unsynced create: unlinked and recreated by the next create, never at boot | C2 (read), C5 (write) |
| Host `CURRENT`, `CURRENT.tmp` | temp create, write, fsync, rename, parent sync | `registry.Open` | leftover `.tmp` ignored; CURRENT one behind the frontier is the pending publish (wait for an explicit resume); anything else blocks | C5 |
| Audit store frontier object, `FRONTIER`, `FRONTIER.tmp` | as above, before CURRENT | `registry.Open` | frontier ahead by more than one, or missing: continuity lost, blocks | C5 |
| Boot witness `<witness>/BOOT`, `BOOT.tmp` (new) | temp create, write, fsync, rename, parent sync; written before the decision is acted on | boot gate | missing: the zero witness (no restriction witnessed yet) only when no host store pointer exists either, otherwise refuse; torn or lower than the Control: refuse | C3 |
| Approval replay `<witness>/approvals/<nonce>` and `ORDINAL` (new) | one exclusive create per consumed approval (fsync, parent sync), then the ordinal pointer by temp and rename; both before the CAS | apply and resume, and at start | an approval file without a registry record is a consumed approval whose effect did not happen: it stays consumed (never widened); a torn file refuses approve/apply/resume, not the start | C5 |
| Activation step outputs `<witness>/steps/<transition>/<step>` (new) | exclusive create, fsync, parent sync, before the step's CAS | resume | missing: the step is recomputed and must produce the identical bytes or the attempt waits; torn: refuse resume, preserved | C6 |
| Transfer pins `<witness>/pins/<grant>` (new) | exclusive create before the grant CAS; removed only by `ReleasePins` (unlink, parent sync) | admit resume, revoke | a pin without a grant is kept (over-retention, never under) | C7 |
| Exit step outputs and node state `<witness>/exit/<exit>/...`, `NODE`, `NODE.tmp` (new) | as the activation steps; `NODE` by temp and rename | exit resume, boot gate (NORMAL_REQUIRED) | a torn `NODE` refuses the start: a rolled-back NORMAL_REQUIRED must block serving | C8 |
| Local journal `frames/`, `objects/`, `evidence/`, `quarantine/` | existing `local` package order | `local.Restart` | uncovered or torn frames move to `quarantine/`, reported, never deleted | C9 |
| Protected witness `PROTECTED`, `PROTECTED.tmp` (on the witness directory, not the journal's) | temp, fsync, rename, parent sync, after the proof sync | `local.Restart` | a proof durable beyond the witness is replayed and the witness raised; a journal file with no witness refuses (authority reconstruction) | C9 |
| Emergency audit lines (same audit file as today) | append, fsync (existing `AuditLog`) | `OpenAudit` | a torn last line is refused as today | C1, C5 |

### 4.2 Crash points

Names are added to `internal/failpoint/names.go` in a new list `EmergencyNames()` (not
`StorageNames()`: the storage coverage test must not demand storage cases for them). Production
leaves the registry nil, as for the storage points.

| Point | After which step | Expected at restart |
|---|---|---|
| `emergency.witness-tmp`, `emergency.witness-renamed` | boot witness temp synced; rename done, parent not synced | decide again; same or higher witness; no listener before it is durable |
| `emergency.approval-created`, `emergency.ordinal-renamed` | replay file synced; ordinal pointer renamed | the approval stays consumed; resume continues the bound transition; a second apply is refused |
| `emergency.audit-requested` | `requested` line synced, no effect yet | no effect; a resume writes the outcome line; never two `applied` lines for one approval |
| `emergency.object-created`, `emergency.control-created`, `emergency.frontier-created`, `emergency.frontier-pointer`, `emergency.current-tmp`, `emergency.current-renamed` | each boundary of the publish order | before the frontier pointer: old Control current, residue ignored; between frontier and CURRENT: pending, completed only by an authorized `Reconcile`; never two winners |
| `emergency.step-created` (per controller step) | step output synced, CAS not sent | resume publishes byte-identical objects |
| `emergency.mirror-installed` | etcd mirror CAS done, EXCLUDING CAS not sent | registry INTENT with an emergency mirror: restrictions hold, resume continues |
| `emergency.pins-held`, `emergency.grant-published`, `emergency.revocation-published` | pins synced; grant CAS done; revocation CAS done, sessions not yet closed | pins kept; exactly one grant; after a revocation the next start closes the sessions before listening |
| `emergency.exit-step` (six) and `emergency.node-renamed` | each exit step; NORMAL_REQUIRED persisted | same attempt resumes; gates closed until both EXIT_COMMITTED are durable; no local-only completion after NORMAL_REQUIRED |
| `emergency.frames-synced`, `emergency.proof-written`, `emergency.proof-synced`, `emergency.protected-renamed` | the four boundaries of the local predicate | before `proof-synced`: the operation is uncertain, quarantined, not acknowledged; after it: replayed and the witness raised |
| `emergency.ledger-admitted` | retention ticket taken, nothing appended | the ledger is rebuilt from durable bytes; no ticket leaks, no admitted byte is lost |

### 4.3 How the a65 harness runs them

- **Reuse, not a copy.** The child re-exec, the fd-3 report protocol, the SIGKILL watcher, the
  "every crashed workspace is still on disk" check and the `verdict` rule (a reopen refusal
  fails unless the table names it as the allowed outcome for that point) are reused from
  `internal/storage/storagecrash`. The shared pieces move to an internal test helper only if the
  first emergency case needs more than a copy of one function; otherwise the emergency cases
  live in `internal/daemoncli` next to `crash_test.go`, because they must kill the **real
  daemon** (`replication-serve` with the keys set), which the storage harness does not start.
- **Oracle.** The parent's model is: the audit lines read back, the registry's `Current` after
  an explicit open in a fresh process, the replay store, and, for C9, the acknowledged
  completions against the replayed proof chain. Checks: nothing acknowledged lost; no effect
  without its `requested` line; no approval admitted twice; at most one Control per revision;
  every pre-crash file still present and byte-identical unless the table names the step that may
  replace it.
- **Coverage rule.** `TestEmergencyCrashCoverage` fails for a point in `EmergencyNames()` with
  no case and no named delegate. Delegates that already exist: the registry's sync-boundary test
  on `vfs.Simulator` (`internal/emergency/registry/crash_test.go`) for the six publish points,
  and `local`'s E02 simulation for the four predicate points. The daemon-level cases are still
  required for the new files (witness, approvals, steps, pins, node state), which no existing
  test writes.
- **Mutants.** Two, each must fail at least one case: "replay record after the CAS" (C5) and
  "witness after acting" (C3).
- **Limit carried over.** SIGKILL keeps the page cache, so a torn or short write never appears.
  The torn-file rows of 4.1 are tested by planting the file (as g65 did for the progress files)
  and, for the registry and the local journal, by the existing `vfs.Simulator` crash tests.
  [Storage-crash-harness](Storage-crash-harness.md) gets one row per file of 4.1 in its
  inventory and one line per point or delegate, in the commit that adds the file.

## 5. Lab runs E02-E04

The steps are in the [runbook](../lab/Emergency-E01-E04-runbook.md); it is revised and reviewed
again once C1-C8 are merged. Nothing below has run.

### 5.1 What each run needs

| Need | E02 | E03 | E04 | State today |
|---|---|---|---|---|
| EW1b commits | C1-C6 | C1-C8 | C1-C6, C9 | not written |
| N1: a registry three guests reach, outside every guest's rollback | yes | yes | yes | none; the spec wants it host-side with the launcher (Q2) |
| N2: broker file store, guard and `native-vm-stop-v1` executor (positive exclusion) | yes | yes | yes | W9: file store (8b5) and executor (s15) written, not run; guard not written (Q3) |
| N3: pinned verifier | yes | yes | yes | C4 |
| N4: a client the recovery UID can use | yes | yes | yes | EW4; today only the daemon UID reaches the socket (Q4) |
| N5: all-origin normal history on the guests to select from | yes | yes | yes | the distributed core has never run on the lab |
| N6: a workload path in emergency mode | read-back only | yes | yes (fill toward the reserve) | none (Q1) |
| N7: a second recovery account on each guest, policy and binding files, a run-owned control dataset | yes | yes | yes | a lab fill item |
| N8: a reviewed fill, a result directory and an Index line | yes | yes | yes | per window |

So **E02, E03 and E04 cannot be run as written until N1, N2, N4 and N5 exist**; C1-C9 alone do
not make them runnable. With exactly the EW1b code and no guard source, a start can only be
refused where it loads the binding, the Control or the guard (C3's table). That is all the lab
can reach early:

- **Load refusals, before N1 (after C2):** on one guest, `replication-serve` with the control
  key and (a) no binding, (b) a defective binding (symlink, group-writable, noncanonical), (c)
  a binding whose directories are missing or hold no pointer. Expect the named refusal, no
  listener, no admin socket, nothing created; a restart repeats it.
- **Guard-load refusal, after N1 (after C4):** a registry enrolled by N1's reviewed step is
  readable, the boot gate key is set and no broker store exists. Expect "unreadable broker", no
  listener, no witness written, on every guest whatever the Control says.
- **Behind N2, not reachable before it:** every Barred, RecoveringEmergency or gated Normal
  boot (so the "old peers boot, no autojoin" half of E02), and every request that needs the
  apply key, since that key needs the boot gate and a refused start opens no socket. E03's
  negatives (an admit plan against an ENROLLED registry, an exit plan without a grant) are
  therefore steps of E03 itself. A reviewed lab guard source in place of N2 would be a new need
  with its own review; this plan defines none and takes none as a default (D11's reasoning).
- **E04:** no early part; stop-writes needs N6.

### 5.2 Windows and order relative to NFS7

- The NFS7 window (task a55) is open on the lab: the fifth attempt stopped at W5b with its state kept ([Progress
  report](../Progress-report.md)). It owns f3's VM order until NFS7 step W9 has restored the end state
  and the replication check has passed. **No emergency window opens before NFS7 step W9**, and none
  while an NFS mount pin holds (plan §5a).
- NFS7 forbids any lab guest while Rocky runs. Every emergency run needs the three guests (6
  GiB) and therefore Rocky stopped cleanly for the whole run: a clean stop, a bounded wait,
  never a force. The same memory admission as NFS7 phase B applies, with three guests instead of
  one.
- After NFS7 comes the guest gate NFS8 (`b55`). It has priority over emergency lab work
  (Direction: progress is measured by the furthest NFS gate). Order: NFS7 step W9 → NFS8 →
  the load refusals (one short window, optional) → after N1, the guard-load refusal → after N1,
  N2, N4 and N5: E01's positive half, E02, E03, E04, one profile per window, in that order,
  since each needs the state the previous one proves.
- Within a run: three guests up → record status on each → the profile's steps → SIGTERM, wait,
  unmount → collect evidence → guests stopped → Rocky started → replication check (f3 → f2, the
  next 10-minute job).
- Hard rules, checked by the fill, not assumed: disposable run-owned volume and control
  directories only; no production data, PV, consumer or production NFS; never the received sink
  or iormesh; a failure stops the run and preserves control directory, audit file, registry,
  witness and journal; no key material is read (the fill may hash a public key, never open a
  private one).

### 5.3 Evidence per run

Daemon commit hash; configuration, policy and binding files; `--status` before and after each
step; every request and reply; the audit file; recursive listings with SHA-256 of the registry,
audit, witness and journal directories before and after; listener probes; `uname -n` of each
guest; f3's VM state before and after; the replication job result.

## 6. Open questions, each with the default taken

All defaults are taken under Paul's standing rule and recorded here; none parks the task. The
owner may override any of them.

1. **Can fsservice serve in emergency mode at all?** It writes v1 frames under a v1 Authority;
   the Emergency spec says version 1.0 cannot carry an emergency, and `local.Journal` is a
   simulation layout without segments or rotation. *Default:* C9 builds and tests the Protocol
   adapter but no daemon command constructs a service with it; no change to `journalProtected`,
   the segment writer or any format. The frame mapping (v1 proposal to emergency-format frames
   and back at exit) is a separate spec-and-golden task, filed when C9 is reviewed. E04 and the
   write half of E03 wait for it.
2. **Where does the registry live, and who holds the frontier signing key?** The spec wants one
   host-side registry with the launcher, outside every VM. Guests have no approved path to f3's
   storage (9p is frozen), and `registry.Config.Signer` is a private key. *Default:* the daemon
   takes directories from the binding and never decides placement; it opens the registry with no
   signer until the apply key is set, and then reads the signer only from a file the binding
   names, with the policy file's ownership checks. No lab run enrolls a registry until a
   reviewed fill says where it lives; a guest-held registry is **not** taken as the default,
   because it rolls back with the guest disk and three guests could then hold three registries.
   Agents never read the key; a lab key is generated by the enrollment step inside the run and
   stays there.
3. **Is the broker (task W9) part of EW1b?** The row says "host broker registry installation and the
   lv3 verifier", not the executor. *Default:* no. EW1b adds a read-only guard reader and the
   verifier over the existing strict codec. The file store, the SSH executor and the enrolment
   preflight stay broker task W9. Consequence: outside tests, no activation passes EXCLUDING, which is the
   correct state until a real positive exclusion exists.
4. **How does the recovery administrator reach the socket?** The shipped client refuses any
   caller that does not own the control directory, the socket and the config. *Default:*
   unchanged in EW1b (EW4 owns it). Tests reach the Recovery path with a raw client over the
   hook, as EW1a's do. No test or lab step runs the daemon as root to get around it.
5. **Does a boot ever resume or reconcile by itself?** *Default:* no. A boot reads and decides.
   A pending publish, an open transition and an expired window all wait for a Recovery
   principal's `resume` (rule 13). Cost: after a crash in mid-transition the node stays gated
   until an operator acts.
6. **Audit ordinal scope.** EM24 left open whether the ordinal is per guard, per registry or per
   transition. *Default:* per registry, strictly increasing, stored with the replay state;
   out-of-order application still refuses the earlier approval until re-approved. It refuses and
   never widens.
7. **Missing boot witness.** A first start has none. *Default:* the zero witness is accepted
   only while the host store has no pointer at all (an unenrolled node); with any registry
   present and no witness the start refuses. An operator who deliberately moves control storage
   must re-enroll through a reviewed step.
8. **The emergency mirror without etcd quorum.** `CoordPolicy` gives only linearizable reads, so
   every plan refuses without quorum (EM11 gap 8), which is exactly the case an emergency is
   for. *Default:* keep it refusing. A second `PolicyReader` (a serializable read of the
   survivor's own member, D9 source 2) is a separate reviewed task; C6 leaves the seam.
9. **Loss plans (action 2) through the daemon.** *Default:* the code path is the same as
   activation, but `loss: true` previews are refused in EW1b with a named error. Loss needs the
   namespace bar and rejection authority proven on real history first (deferred feature).
10. **One key per controller or one for all effects?** *Default:* one
    (`all_origin_emergency_apply`). Activation without admission and exit would leave a state
    with no way out; three keys would allow exactly that combination.
11. **Where do the daemon-level crash cases live?** *Default:* `internal/daemoncli`, reusing the
    storage harness's method (4.3). The storage harness stays self-contained, as its own doc
    states.
12. **Runbook and spec updates.** *Default:* each commit updates [Administration, EW1 daemon
    dispatch](../spec/Administration.md#ew1-daemon-dispatch) and the W1 config key list for its
    key, and [Storage-crash-harness](Storage-crash-harness.md) for its files. The README status
    paragraph changes only when the first effect is reachable in the daemon (C5), by replacing
    text.
13. **Where does the daemon get its launch ID?** (found by C3; owner default 2026-12-18.)
    *Default:* only from the key `all_origin_emergency_launch_id`, absent by default. With the
    boot-gate key and no valid ID the gate refuses by name ("no launch id configured") before
    any listener; never the hostname, the machine ID, a PID or another file. C3 also adds
    `members` to the binding. Detail: [wiring](../spec/Emergency-daemon-wiring.md).
14. **C4 needs three format decisions** (found 2026-12-18): one attestation for several old
    launches, the cluster guard from per-VM tombstones, the form-2 `run`/`recovery` pins.
    *Decision (2026-12-19):* fail-closed default for each, implemented. Detail: wiring, C4.

## 7. Gaps of this plan

- Line numbers are those of main at `1c1c1d63` and will drift.
- The plan was written from the specs' sections named above, the package documentation and the
  exported entry points. The bodies of the controllers were not read line by line, so a seam may
  need one more small interface than listed here; the commit that finds it says so.
- No test was run for this plan and no lab state was inspected. The NFS7 state in 5.2 is the
  progress report's last entry, not an observation.
- Direction ("Current direction"): core wiring runs at most two tasks at a time, so C1-C9 are
  one task's commits in sequence, or at most two workers (C1-C5, then C6-C8), never nine. No
  new broad spec or codec work: the binding file stays as small as the policy file (one strict
  canonical JSON object, no version negotiation), and Q1's frame mapping is filed, not started.
- Q2 lets the daemon read the frontier signing key from a file once the apply key is set. That
  is a key-custody decision taken as a default; C5's and C6's reviewers check it against
  Emergency-format before code.
- This doc is near its size limits. Per-commit detail goes to the commits and the specs (Q12),
  not here; if it must grow, sections 5 and 6 move to a part.
