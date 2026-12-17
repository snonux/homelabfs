# Emergency activation, admission and exit, part 2 of 3: Activation, local-only commit and peer admission

> **What:** part 2 of 3 of
> [Emergency activation, admission and exit](../Emergency.md), lines 307-611
> of the old single file, moved unchanged except rebased links (task v55).
> **When:** for the activation sequence and fencing evidence, local-only
> commit and visibility, and recovery-only admission of one peer.
> **Sections:** Activation sequence and fencing evidence; Local-only commit
> and visibility; Recovery-only admission of one named peer. This summary is
> not normative; the text below decides.

<!-- moved text below, unchanged except rebased links (task v55) -->
## Activation sequence and fencing evidence

| Phase | Preconditions, effects and completion |
|---|---|
| `PLANNED` | Validate current plan/approval, independent control/key roots, supported future format and exact scope. Gate all cluster workload publication and normal acceptance at cooperating nodes. Preserve accepted/uncertain work; unreachable nodes are still potentially serving. |
| `EXCLUDING` | Durably register transition intent and deny-default admission externally and locally. Revoke old sessions at reachable members. Obtain positive exclusion and durable restart inhibition for every barred node and every prior conflicting serving domain, including survivor old views. Preserve unique volatile collateral tails before any voluntary stop. |
| `SELECTING` | Recover/discover full closures and semantic old histories using actual evidence. A missing dependency/absence proof leaves that closure unavailable. Obtain separate explicit loss authority if needed; preserve original copies and select a consistent clean replacement recovery unit. |
| `LOCAL_DURABLE` | Sync complete selected closure baselines, suffixes, requests/results, decisions/prepares, homes/ledgers, affinity, pins and fence/control evidence on the designated node. Persist new generation/authority and exact available/unavailable scope. No partner or majority is asserted. |
| `ACTIVATING` | Replay behind gates, finish all installs and shared visibility/cache barriers, verify mount/view identities and the full activation vector. Publish emergency activation in durable control and each included closure before any ServingReady assertion. Partial installation remains gated. |
| `EMERGENCY_ACTIVE` | Only designated/current incarnation and explicitly ready closures serve local-durable operations. All other nodes and unrecovered closures remain barred. Monitor guard continuity, authority, retention and local sync failures. |

The initial acceptable external proof is exactly Takeover's approved
`native-vm-stop-v1`: enrolled `hfs-test0`–`hfs-test2` only, exact host/VM/dataset/
config/launch/incarnation/view bindings, independent host management and restricted
broker principal, durable launch inhibition before stop, bounded graceful ACPI
stop (120 seconds total, 10-second RPC bound, at most three transport attempts
inside that window), positively supervised exact-launch exit/no execution domain,
and verified signed canonical attestation plus continuing guard coverage. Bind
the proof to this emergency transition, predecessor/successor scope and approved
plan; an artifact from an unrelated attempt cannot be relabelled. Reattestation
may reuse an already revoked launch only after verifying current inhibition and
exact new vector coverage. Excluded stale etcd/client launches stay inhibited.

Network silence, isolation of replication alone, guest SSH, a stop-command return,
clock expiry, an etcd majority or a survivor declaration cannot substitute for
that proof. Losing management, a hung/paused guest or an unknown guard blocks
activation, with inhibition/evidence preserved. No automatic force-kill, reset,
physical-host action, Rocky/host-FUSE/9p or production action is included. A
different fence profile would need concrete reviewed options and Paul's separate
critical decision; it is not selected here. Native tests must not run alongside
the 12 GiB Rocky VM. No infrastructure inspection was performed for this design.

Inventory every role/workload in a stopped VM, including unrelated closures and
isolated etcd. Whole-VM fencing is not per-volume revocation. If any required
domain is outside enrollment or any only surviving tail would be destroyed,
refuse the plan. Existing helpers do not yet establish these broker proofs.

**EM12 activation controller (`internal/emergency/activation`; decided
2026-12-13 under the owner's delegation; the owner may override).**

- Each phase above is one registry phase: `PLANNED` is the INTENT record
  (plan and approval checked, intent durable, mirror pending) and the others
  carry their own names. Each move is one registry CAS against the exact
  current record, so the registry is the attempt's durable step record. The
  step store keeps only what a step produced before its CAS (the verified
  LaunchEvidence objects, then each closure's Selection and `E_IMPORT`
  bodies). A stored output is never replaced, so a resumed attempt publishes
  byte-identical objects.
- `apply` checks that the approval names the plan's exact digest, action,
  transition, registry, cluster and policy, that the action is ACTIVATE, that
  `not_before <= now < not_after`, and that the plan's expected control is
  the current ENROLLED or EXIT_COMMITTED record. The signature and audit
  continuity are checked by the registry's approval verifier at the CAS. Loss
  activation (action 2) is refused by this controller; it needs its own
  loss-identity allocation. An identical retry finds its attempt and resumes
  it. A different plan while an attempt is open is refused.
- Exclusion evidence is collected only after the EXCLUDING record is durable
  (intent plus the coordination mirror, G5). The controller needs exactly one
  LaunchEvidence per proposed launch, bound to the plan bytes
  (`CheckLaunchEvidence`), to this registry and to the broker guard revision
  and digest that the CAS binds, and accepted by the verifier. Without an
  injected verifier the refusing production default applies (D11). The
  record entering SELECTING cites the evidence; that citation is the
  completion of EXCLUDING. Each step reads the broker guard once, checks
  the evidence against that value, reads it again before the CAS, and binds
  that same value in the CAS; if the guard moved inside the step, the step
  fails with `ErrExclusion` and writes no registry record, so no record is
  ever published under a guard other than the one its evidence is bound to.
  Attempt-local outputs of that step may already exist (stored launch
  evidence, step output and local sync, the installed mirror, or the
  activator call); they carry no authority, and the next step checks them
  against the current guard again (corrected in EM12 review round 2). Coverage
  continues after EXCLUDING: in SELECTING, LOCAL_DURABLE and ACTIVATING every
  step first requires each cited LaunchEvidence to be bound to the current
  guard. After any guard change the attempt waits; only a superseding plan
  with fresh evidence moves it. The old launches to exclude include the
  survivor's own previous launch (its old view).
- SELECTING runs `recovery/selection` over each scope closure's full
  all-origin survey. The plan's old launches join the survey's positively
  excluded lifetimes, because the cited evidence covers them. Every surveyed
  origin and grant origin must be a plan origin (D6), otherwise the survey is
  refused. Any blocked closure keeps the whole attempt at SELECTING with a
  `recovery/evidence` report, because the scope names exactly the closures to
  recover; recovering a narrower scope needs a superseding plan.
- A selected cut becomes one Selection (kind 3). Its histories are the plan's
  `Predecessors3` for the closure's volumes, its dependencies are the grant
  of every cut slot, its normal proofs are the imported choices and its
  fences are the cited LaunchEvidence. It also yields one `E_IMPORT` per slot
  with an exact durable choice, in slot order: the original is the choice
  (COMMIT adopted, DECLINE gives NO_EFFECT) and the dependencies are the grant
  and the origin's fragments. A closed-absence slot has no import. The
  designated node syncs these before the LOCAL_DURABLE record cites the
  Selections. ACTIVATING replays behind gates, and the EMERGENCY_ACTIVE record
  sets the designated node's new launch as `current`.
- Resume takes the plan and approval from the registry record, never from
  the caller, and every step waits once the approval window has closed (a
  finished attempt stays finished). A refused step writes nothing.
- Gap left to EW1: encoding the `E_IMPORT` bodies as journal 2.1 frames
  (header, sequence, tag-2 authority) and creating the per-closure
  EmergencyAuthority (kind 1) objects belong to the serving-path journal
  writer. The controller hands typed bodies to its local-durable interface.

## Local-only commit and visibility

Emergency serving changes the protection predicate deliberately: the designated
node must durably sync the complete ordered operation, commit/decision and all
transitive recovery dependencies locally before protected completion. No partner
receipt or second durable copy is promised. Local sync failure/ENOSPC gates
admission/completion and preserves uncertain operations; it cannot return success
from buffered receipt or backing-file apply. Loss of this node/storage can lose
every emergency change absent from verified external recovery sets, with no
finite loss-window or redundancy guarantee.

Preserve the normal exact-ID redo, contiguous distinct histories, request-claim
before resolution, immutable binding/coordinator and terminal result rules.
Emergency transactions still use prepare, one irreversible decision, all installs
and one closure visibility barrier; local durability of **every** participant and
decision dependency replaces the normal partner protection predicate. Local
durability of one participant cannot expose a partial transaction. No old
normal-mode outcome can be resolved by retroactively applying this new predicate.

Reads/stat/permission checks wait for selected committed/applied dependencies.
Sync barriers capture prior admission order and cover homes/decisions as Durability
requires; close is not fsync, guest-buffered stores are not daemon writes, and
fsync does not create an application transaction. Cache/mmap/alias and mount
publication requirements remain. A committed operation stays gated if visibility
cannot be completed. Emergency mode does not grant unsupported platform features.

**Local-only journal and survivor restart (EM14; decided 2026-12-13 under the
owner's delegation; the owner may override).** Implemented by
`internal/emergency/local` as a pre-zq3 simulation component.

- *Predicate.* A protected completion exists only after, in this order: the
  operation's frames and every object and retained normal frame they name are
  written and file- and directory-synced by the current launch; one E_PROTECT
  is built whose prefix is the head of every affected stream; the graph of the
  synced bytes alone plus that proof verifies (`VerifyEmergencyGraph`, so
  written-but-unsynced bytes count as missing); the proof is written and
  synced with its directory; and the protected witness is republished. A
  refusal before the proof is written writes nothing and does not gate.
- *Proof chain and witness.* The E_PROTECT `predecessor` field names the
  journal's previous proof, so all proofs of one designated journal form one
  chain across its volumes. The witness (proof count and chain head, with
  generation and designated node) lives on the independent control storage,
  not on the journal's storage. It is a local record, not a wire or replicated
  format, and it carries no right of the launch that wrote it.
- *Failure.* Any failed write, sync, rename or witness publication, ENOSPC
  included, gates the journal for the rest of the launch: admission, sync and
  completion return the gate error, no success is returned, and the bytes
  already written stay on disk. Only a restart clears the gate.
- *Restart.* The new launch needs the boot gate's `RECOVERING_EMERGENCY` for
  exactly the Control's current launch, the witness of the same generation and
  designated node, and every Selection (kind 3) the Control cites byte-exact
  on disk: that is the selected manifest. It then replays each stream from its
  first sequence along the proof chain. There is no applied-tree input. Fewer
  replayable proofs than the witness count, another proof at the witnessed
  head, a missing manifest or witness, an import of an uncited Selection, two
  frames at one position or a forked chain refuse and change nothing. A proof
  that is durable beyond the witness (a crash between proof sync and witness
  publication) is replayed and the witness is raised.
- *No inherited receipts.* The new launch re-syncs every file it accepts and
  the directories before it reports an outcome, appends only frames of its own
  incarnation, and treats every intact frame that no replayable proof covers
  as an uncertain operation: it is moved to `quarantine/` with torn files,
  reported, and never replayed, completed or deleted here. The new launch
  continues each stream after the last covered sequence. Resolving the
  quarantined request identities (retry, abort or loss choice) belongs to the
  request layer and is not decided here.
- *Activation.* The first launch's journal starts only on an empty journal
  disk with no witness. A journal disk that already holds a file while the
  witness is gone refuses: that is the authority-reconstruction incident
  above, never a fresh start over the old journal.
- *Not covered.* Segment files, structural frames 67/68 and rotation; one
  journal is bounded by the graph caps until checkpoints trim it. Exclusion of
  the survivor's own previous descriptors and mappings stays with the fence
  evidence of the fresh launch: this package does not fence a journal handle
  of an old launch that still runs, which could keep writing and republish
  the witness.
- *Reasons and alternatives.* The witness is on control storage because a
  frontier kept on the journal's own storage is rolled back together with a
  restored or truncated journal and so cannot show a shorter stream; a
  frontier in the Control record was rejected because it would need a registry
  CAS per operation. One chain across volumes (instead of one per stream)
  keeps the witness to one count and one head and orders cross-volume
  dependencies; the cost is that the journal's volumes cannot protect
  independently. The gate holds until restart (instead of retrying the failed
  sync) because after a failed sync the kernel may have dropped the dirty
  pages, so a later successful sync proves nothing about the earlier bytes;
  only a replay from disk does.

## Recovery-only admission of one named peer

Automatic join, failback, owner election, normal replica handshake and unsolicited
snapshot/journal requests are denied throughout emergency and pending exit. Close
old established sessions; checking only new connections is insufficient. Normal
registry/WireGuard membership, old UUID/epoch or a peer claiming a higher value
does not bypass the emergency override.

Manual `admit` durably grants a single named existing member recovery-only access
to explicitly enumerated complete closures under this generation. Bind cluster,
node and transport identity, new launch/incarnation, grant UUID/revision, permitted
source/destination and history, limits and plan. A fresh restricted launch must
boot with workload/etcd-old-cluster startup inhibited. Its old-launch revocation
remains permanent. A stale live-memory restore is never that launch. An arbitrary
fourth node is not enrolled or authorized by this workflow. Adding normal origin
membership requires its separate control-plane transition; adding a disruptive
fence target requires a separate user policy decision. Recovery-only admission
never supplies either authorization.

The receiver may authenticate, report/preserve old evidence and receive verified
checkpoints/journals into private gated staging. It may not originate mutations,
serve workload reads, advertise readiness, vote normal authority, ACK normal
client work or activate old etcd membership. A recovery grant is not a normal
synchronous role. Reconnect/restart must revalidate exact grant/current incarnation
and fence state; a changed incarnation needs reconciled grant authorization,
never a handshake edit. Revocation persists first, closes sessions and preserves
transfer pins until ownership/coverage is reconciled; a timeout never releases
them automatically.

Compare semantic histories and quarantine divergent old suffixes before installing
new state. Old normal or excluded emergency suffixes cannot flow back into the
survivor as fresh commits. Fetch a complete paired clean baseline and ordered
suffix when replay lacks a required graph or payload; verify hashes, identities,
lineage, object homes, anchors/floors, promises, decisions and closure manifests.
No skipped gap, zero payload or timestamp-based merge. Keep source and destination
transfer pins until verified durable replacement. Interrupted copy stays private
and resumes from verified durable coverage, never a guessed received maximum.
The survivor can continue emergency writes while bounded streaming catches up;
no receiver progress alone authorizes exit.

**EM15 recovery-only admission and revocation (`internal/emergency/admit`;
decided 2026-12-13 under the owner's delegation; the owner may override).**

- **Grant from the plan.** An admit plan (action 3) names the peer's new
  launch in `Peer` and keeps the emergency's generation, designated node and
  scope. Every Grant field comes from the plan and the current Control, so a
  repeated request publishes identical bytes: launch = `Peer`; scope = the
  plan scope (the unavailable list is carried for the budget check and gives
  no transfer right); source = the designated node; budget = the plan budget;
  transfer pins = the sorted set of every `Suffix` ref of the plan's
  predecessor histories; session revision = 1 + the highest session revision
  of any cited grant or revocation; grant and staging UUIDs = the first 16
  bytes of `SHA-256(label || 0x00 || plan object SHA-256)` with the labels
  `homelabfs.emergency.grant/1` and `homelabfs.emergency.staging/1`.
- **Peer rules.** The peer is an enrolled member other than the designated
  node. A launch that shares its incarnation or launch UUID with one of the
  plan's old launches, an earlier recovery-only grant or a revocation's
  excluded launch is refused, so a revoked launch is never granted again. A
  second peer is refused while one grant is unrevoked.
- **Admit steps.** Hold the transfer pins; publish the grant by registry CAS;
  list the grantee in the coordination mirror; install the session policy
  (EM13 `Install`). **Revoke steps.** A revoke plan (action 4) names the
  granted launch in `Peer`. Publish the Revocation by registry CAS first; then
  install the session policy, which closes the peer's sessions; then remove
  the peer from the mirror. Each step is idempotent. A crash or a lost reply
  is resumed by repeating the same request: the current record's plan ref
  shows that the publish happened, and the remaining steps run again. The
  approval window is checked only before the publish. A repeated revoke with
  another reason or evidence ref is refused.
- **Transfer pins.** Revocation, a closed session and elapsed time never
  release pins. They are released only by an explicit reconciliation that
  names the current Control and lists every held pin as covered by a verified
  durable replacement. The package reads the clock only for the approval
  window; a budget deadline acts only through a revocation.
- **Reconnect and restart.** The survivor rechecks on every reconnect that
  the grant is cited, unrevoked, recovery-only, of this registry and
  generation, sourced from the designated node, and granted to exactly the
  presenting node, incarnation and launch. A survivor restart holds the
  current grant's pins again and reinstalls the session policy from the
  durable record. The peer opens its session only when the EM13 boot decision
  for its launch is `BARRED` (this is the fence check: enrolled member, intact
  control lineage, guard present and not rolled back) and the same grant
  check passes for its own launch. Peer session state is RAM only. A changed
  incarnation fails both checks and needs a revoke and a new admit.
- **What the peer may do.** Receive and report only. Serving reads,
  originating, ACKing normal work, voting, advertising readiness and joining
  old etcd are refused by the peer object, and the EM13 authorizer refuses
  their frame kinds on the wire, including `Data` from the peer to the
  survivor.
- **Old suffixes first.** Nothing is staged before every old local stream is
  classified with the RC15 classifier (`recovery/rejoin.Classify`) against the
  selected history. A `CONFLICT` quarantines the session: nothing is moved or
  staged, and the peer may still report evidence. Otherwise each divergent
  suffix is preserved unchanged (`segment.QuarantineOriginSuffix`) before
  staging. The RC15 `Rejoin` state machine is not used, because it needs a
  normal3 successor authority that names roles; an emergency has none.
- **Private staging.** The paired baseline is the normal3 closure checkpoint
  (`BaselineRef` tag 3) and is staged by the RC21 receiver through the new
  `receiver.StageResync`, which stops at `STAGED` and never creates the
  install root, a copy anchor or the root pointer. A staging backend that
  reports a later phase is an error. Suffix frames go to
  `recovery-gated-v2/<cluster>/<staging>/suffix/<index>.frame`, written by
  temporary file, sync, rename and directory sync. A frame is accepted only
  at the index equal to the current coverage and only if its SHA-256 is the
  pinned one. Coverage is recomputed from the verified files at every open; a
  present file that fails its pin blocks the stage and is kept.
- **Not in EM15.** Installing staged state, verifying the staged suffix as a
  recovery graph (lineage, object homes, promises, decisions), the final
  barrier and exit are EM16. The LaunchEvidence a revocation cites is checked
  for kind only. Durable pin storage, the survivor-side sender and the wire
  codec of the transfer are not implemented; the sims call the objects
  directly. In the baseline sim the survivor is the sequencer of the normal3
  authority whose checkpoint is staged, and its `BASELINE_REQUIRED` policy is
  harness glue as in D04.

