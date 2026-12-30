# Ownership, fencing and takeover, part 5 of 10: RC04 generations and loss record; RC02 entry and record

> **What:** part 5 of 10 of [Ownership, fencing and takeover](../Takeover.md),
> lines 1908-2417 of the old single file, moved with rebased links
> (task v55) and corrected since; by `ad5` T2 on 2026-12-24: a new attempt
> takes over what the old one did, not its proofs; the broker's nonce has 32 bytes;
> the pair is evidence of `D1`.
> **When:** for recovery generations, request identity, the
> normal3 loss record, R08/R09 steps, RC16, and RC02 entry and controller
> record layout. **Sections:** Generation-scoped request identity; Loss
> namespace in normal3; Normal3 loss record; R08 and R09 simulation step
> lists; RC16 implementation decisions; Consistency with the dz3 model; and 3
> more. This summary is not normative; the text below decides.

<!-- moved text below, unchanged except rebased links (task v55) -->
### Generation-scoped request identity

*Decided 2026-12-12 under the owner's delegation; the owner may override.*
This answers `Emergency.md` (Loss identities) and task `qw3` for normal3.

Normal3 uses a **typed identity namespace**, the same idea as the emergency
`RequestID2`, in its own normal3 types:

- `NormalNamespace = Registry:uuid || Generation:uuid || Serial:u64 min=1`,
  where `Registry` is the coordination registry UUID and `Generation` is the
  fresh random recovery generation allocated by the same loss.
- `NormalRequestID = Tag:u8 enum=1:2`, then for tag 1 the existing untyped
  `RequestID`, for tag 2 `Cluster:uuid || Namespace:NormalNamespace ||
  ID:RequestID`.

**Uniqueness does not rest on etcd.** An etcd snapshot restore can roll back
the coordination counter ([Coordination](../Coordination.md)), so a serial alone
could be issued twice. Two mechanisms close that:

1. A namespace is compared as the whole triple. Its `Generation` is a fresh
   random UUID, the same one installed as the new recovery generation, so a
   restored registry that reissues serial n still yields a different
   namespace. Validation rejects a namespace whose `Generation` is not a
   recovery generation of that closure's lineage.
2. `L2` refuses (`registry-rollback`) unless the allocated serial exceeds
   `observed_max_serial`, the largest serial in the surveyed storage
   evidence. A rollback is therefore detected and blocks, rather than being
   relied on.

The serial is a cluster-wide counter in the coordination registry. It starts
at 0 (nothing allocated), grows only at `L2`, never wraps, and its exhaustion
blocks accept-loss. It orders namespaces for diagnosis only; acceptance never
compares serials.

**Identity namespace set.** Each closure holds a set of accepted namespaces
and a `tag1_allowed` flag in its storage-side durable state: the kind-19
record, every later transition manifest (RC02) and the promise store (RC07).
It survives checkpoints, snapshots and archives. An etcd restore cannot
change it, because storage promises outrank a restored registry. Initially
the set is empty and `tag1_allowed` is true. A loss replaces the set with
exactly the namespace it allocated and sets `tag1_allowed` false.

A request routed to a closure member is refused **before** session lookup or
path resolution, with a barred-identity status that is never recorded as a
grant, when it has tag 1 and `tag1_allowed` is false, or tag 2 with a
namespace (or cluster) that is not exactly in the set. Session registration
under a barred namespace is refused; absence of a claim never registers it.

When closures merge, the set is the union and `tag1_allowed` is the logical
AND. That is safe: each member only ever accepted IDs from its own set, so
no ID in the union occurs in the other member's lost history. It is
intentional that the merge bars tag-1 requests on a member that never had a
loss when the other member had one, because that member's lost history holds
tag-1 IDs that route to the merged closure. Those clients must re-register
under a namespace in the merged set. The set is capped at 64; a merge that
would exceed it is refused and the closures stay separate.

Emergency and normal namespaces are disjoint because their registries
differ. Nothing here reinterprets the emergency tag-2 namespace.

Until normal3 grants carry `NormalRequestID` (a request-document version that
belongs to the serving path, W2), loss **activation** stays unsupported and
gated, as `Emergency.md` requires. RC17 implements the namespace set, the
rejection mapping and the loss record in simulation only.

### Loss namespace in normal3

*Decided 2026-12-12 under the owner's delegation; the owner may override.*

The `gr3` row of the [task reconciliation](../../reviews/20261030-task-reconciliation.md)
says missing evidence "enters explicit loss namespace/unavailable state". In
normal3 that means: missing evidence leaves the closure `BLOCKED`
(unavailable) with an evidence report. Only an approved accept-loss creates a
new recovery generation and a new identity namespace. It does **not** mean the
emergency format's loss namespaces or protection tags, which normal3 still
does not reinterpret ([Normal-format](../Normal-format.md)).

### Normal3 loss record

*Decided 2026-12-12 under the owner's delegation; the owner may override.*

The v1 `LossRecovery` (`payload.go:283`) is unreadable by a normal3 reader.
Normal3 gets its own kind 19 `NormalLossRecovery`, specified exactly in
[Normal-format](../Normal-format.md#loss-recovery-record-rc04-addendum). It binds
the predecessor authorities, new generation, loss cut, baselines, excluded
suffixes, known uncertain grants, `unknown_outcomes`, the new identity namespace, preserved
copies, exclusion attestations and the evidence, plan, approval and
reservation digests. It never marks an excluded COMMIT as ABORT. Normal rejoin
and catch-up refuse any frame from an excluded suffix into the new lineage.

### R08 and R09 simulation step lists

These are the definitions RC16 and RC17 implement on the `simtest` world with
the RC13 transition harness. They are step lists, not executed evidence.

**R09: all nodes reboot, varied order, delayed original owner (RC16).**

1. World: N0–N2 with R = {N0, N1, N2} and one outside origin W (S = {N0, N1,
   N2, W}). Two closures, A = N0 for one and A = N1 for the other. The
   [sim broker](04-rc14-rc15-rc04-accept-loss.md#exclusion-after-a-cold-reboot) enrolls all four nodes and
   keeps a durable launch guard with host boot IDs.
2. Run a seeded workload with interleaved origins. W holds the only durable
   fragment of at least one committed slot. Leave at least one slot in each of
   the six boundary classes.
3. Crash all four nodes at once: RAM lost, disks intact, host boot ID changed.
4. For every permutation of the four restart orders (24), and for a variant
   where the original A restarts last after a bounded delay, restart the
   nodes.
5. While any report or exclusion is missing, assert: closure `RECOVERING` or
   `BLOCKED` with the right `wait_reason`; no grant, publication or
   `ServingReady`; the first two nodes up never serve; the node with the
   largest sequence is not chosen for that reason.
6. Once all reports and the sim broker's `host-boot-succession` exclusions
   of all four old launches are present, assert
   automatic recovery without approval, and that the selected-cut digest is
   identical across all permutations. `sim.CheckConcurrentHistory` passes and
   every acknowledged operation is preserved.
7. Variant: the guard registry is restored from an older copy. Assert
   `BLOCKED` with `exclusion-unproven`, even though every report is present.
8. Variant: W never returns within the bound. Assert `BLOCKED`
   (`missing-report`) and a report whose canonical bytes decode under
   `homelabfs.recovery-evidence/1` with W `MISSING` and `unknown_outcomes`
   true.

**R08: owner disk plus partner RAM lost before persistence (RC17).**

1. World: N0–N2, one closure, A = N0, B = N1, C = N2 an async replica. The
   sim broker enrolls N0–N2.
2. Commit K1 and K2 through C's durable delivery. Commit owner-origin K3
   (A durable, B RAM). Reply to K3's client.
3. Destroy A's disk and crash B before it persists K3, as a sim host
   restart: all three old launches end and the sim host boot ID changes.
4. Restart all three (A with an empty disk, as a new launch). Old N0, N1 and
   N2 launches are excluded by `host-boot-succession`, so exclusion is not
   what blocks.
5. Assert: old A's report `MISSING`, no equivalent possible, the closure
   `BLOCKED` with `missing-source`; C is not promoted and K3 is neither aborted
   nor dropped silently; the report offers `WAIT` and `ACCEPT_LOSS` with cut K2.
6. Run for a bounded virtual time. Assert it stays `BLOCKED`: no automatic
   route exists.
7. Negatives, each with no state change. From a Read-level peer or with an
   unknown operation: one `denied` audit event. From an admitted
   Recovery-level peer, `requested` then `rejected`: apply without an
   approval; with an approval for another plan digest; with wrong `--confirm`
   text; with a generic `--approved-run`; with a stale registry revision; with
   an emergency intent registered before `L1`.
   Holds after `L2`, each with `requested` then `rejected` naming the step,
   the reservation and `loss_hold` kept, and no preservation, fence, record or
   install: an emergency intent registered after `L2` (held before `L3` with
   `emergency-active`); a sim etcd rollback that reissues a serial not above
   `observed_max_serial` (held at `L2` with `registry-rollback`).
8. Approve the K2 plan. For each step `L1`–`L7`, run a seed that crashes the
   controller after that step's intent and another after its completion.
   Assert each resumes the same transition and never double-allocates a
   generation or serial.
9. Assert: preserved copies are byte-identical to their pre-loss hashes; the
   new generation differs from the old; kind 19 is durable on new A and B;
   K3's old request ID (tag 1) is refused with barred identity before path
   resolution; a tag-2 ID under the new namespace runs as a new request, and
   one with the same serial but another generation is refused; the
   history oracle shows K1, K2 in the new generation and K3 reported excluded,
   never aborted.
10. Variant: the old A disk reappears after `L7`. Assert it is quarantined as
    a returning former member and none of its excluded suffix is imported.

### RC16 implementation decisions

Status: implemented by task `xz4` (RC16), 2026-12-12, pre-zq3, in
`internal/recovery/fullrestart` (survey coordinator and `Exclude`),
`internal/recovery/evidence` (report builder) and
`internal/admin/evidence_codec.go` (Go type and canonical codec only; no admin
server operation emits the report, serving it is W2). Sim R09 is defined in
[Simulation](../Simulation.md#full-cluster-restart-scenario-r09-rc16). Nothing is
wired into the daemon or the serving path (W1). Each decision below is
**decided 2026-12-12 under the owner's delegation; the owner may override**.

- **RECOVERING versus BLOCKED.** The coordinator is clockless. A closure with
  missing reports, exclusions or bytes is `RECOVERING` until the caller's
  survey bound elapses (`Expire`), then `BLOCKED`. A contradiction blocks at
  once. Gaining evidence after the bound resumes the survey (step 5); the
  same final evidence selects the same cut.
- **No serving operation.** A booted node is `RECOVERING`; the coordinator has
  no grant, publication or `ServingReady` call. `SELECTED` hands the cut to
  `MATERIALIZING` (RC09/RC12); only the transition's install opens service.
- **Membership.** Each predecessor lists every launch of its S members; every
  admitted node needs at least one launch and every launch must be in S. A
  cold boot must be a new launch: a predecessor launch cannot boot again into
  the survey.
- **Order independence in code.** Contributions are keyed by the
  contributing launch. A later contribution from the same launch replaces
  the earlier one, and a node that boots again under a newer launch drops
  its earlier launch's contribution (only the current launch's disk counts).
  They are merged in launch order before RC11 `Select`. The frontier given
  to `Select` is the highest proven one handed in. A survey with any missing
  report or exclusion never calls `Select`.
- **Several predecessor authorities.** The survey runs against every
  predecessor authority of the closure (step 2). A contribution names the
  sequencer launch whose durable ledger proved its frontier (`Ledger`). The
  report lists each authority once per hash, each volume once in `selected`
  and each sequencer launch once in `issued`. A sequencer launch's
  `issued_through` and `continuous` come only from a frontier its own ledger
  proved; every other sequencer launch stays `null`.
- **Wait reasons.** RC11 blocks map as `unknown-frontier`,
  `missing-report` and `doubtful-disk` → `missing-report`, `unknown-source` → `missing-source`,
  `unknown-dependency` → `missing-dependency`, `unknown-choice` →
  `uncertain-result`, `contradiction` → `contradiction`. The report names the
  most significant one, in this order: `contradiction`, `registry-rollback`,
  `emergency-active`, `exclusion-unproven`, `missing-report`,
  `missing-source`, `missing-dependency`, `uncertain-result`. What waiting
  for reports cannot fix comes first. RC17 owns `emergency-active` and
  `registry-rollback`.
- **Exclusion routes.** `host-boot-succession` needs an enrolled guest, a
  continuous registry, the guarded launcher as the only path, and the
  launch's and the current host boot IDs both known and different.
  `guard-recorded-stop` needs the same registry facts and the supervisor's
  observed end of that exact launch. Their attestation is SHA-256 over the
  route, the launch and the boot IDs (`homelabfs/rc16-guard/...`), and they
  cover the guest's cache domains. `native-vm-stop-v1` needs an enrolled
  guest. `lifetime-exclusion` needs `cache_domains_covered`. A proof with
  route `none` (a reported reboot) is ignored.
- **Report contents.** `wait_reason` is always set (the report exists only
  while the closure is not selected). `lost_ram` is `true` for every
  excluded predecessor launch and `null` otherwise. `issued_through` and
  `continuous` are known only from the sequencer's own proven ledger
  frontier, in a complete survey. `promise`, the `selected` cuts, request
  identities and `origins[].ref` are `null`: they are not survey inputs yet
  (RC11's report and equivalent types carry no frame ref). A zero ref is
  encoded as `null`, never as a ref. `slots` lists each serial an RC11 block
  names, with its grant when known, class `unknown` and result
  `INDETERMINATE`. `contradictions` stays empty for RC11 contradictions,
  whose blocks carry no ref pair (a gap for RC17/W2).
- **Derived fields.** `unknown_outcomes` is true whenever the frontier, a
  report, an issued cut or any listed slot is unknown; the codec rejects a
  report that lists a slot or a `MISSING`/`UNKNOWN` origin with it false.
  `choices` are `WAIT` (items `report:<node>/<incarnation>` and
  `exclusion:<node>/<incarnation>`, sorted), one `RECOVER_SOURCE` per missing
  or unknown report, one `RESTORE_BASELINE` per baseline the SN10 restore
  validator accepted into gated resources (`Validated`), offered only when
  there is at least one exclusion, every exclusion has a positive route and
  every listed origin launch is excluded (so no serving launch remains;
  [SN10 implementation decisions](../Backup-policy.md#sn10-implementation-decisions)),
  then `ACCEPT_LOSS` only when the report is `BLOCKED`, has no
  `contradiction` or `exclusion-unproven`, and every member launch has a
  positive route. RC16 never supplies an accept-loss offer; RC17 computes it.
- **Codec shape.** Choice entries always carry all six keys `missing`,
  `launch`, `artifact`, `checkpoint`, `excluded_slots` and `accept_loss`;
  exactly the fields the action names are set (`RESTORE_BASELINE` sets the
  three keys `artifact`, `checkpoint` and `excluded_slots` together, every
  other action one key) and the rest are `[]` or `null`. SN10 added
  `checkpoint` and `excluded_slots` without a schema bump, so the canonical
  bytes and digest of a pre-SN10 report no longer round-trip. Arrays are sorted by the keys of the
  field table, with u64 values compared numerically, UUID and hex spellings
  bytewise, a stream by its fields in `OriginStream` order and a ref by
  stream, sequence, creator, kind and hash. Pins are sorted by category, then
  `id`, and usable entries by kind, ref, then holder. Pin categories are the RC05
  `PinCategories` names plus `checkpoint` and `offline-replica`; usable kinds
  are `checkpoint` and `source`. No HTML escaping. `kind` is a JSON integer:
  it is 16 bits, not a u64.

### Consistency with the dz3 model

[AllOrigin.tla](../../../spec/tla/AllOrigin.tla) maps onto this addendum as
follows. The survey predicate is `CompleteSurvey`: every node is `Covered`,
either in `reports` or excluded with a closed `frontier` and an
`EquivalentSource` for each of its chosen grants. That is the
report-or-verified-equivalent rule of step 2. `FenceOrigin` and the
`excluded` set stand for the exclusion routes; the model does not tell the
routes apart. `Report`/`RecoverReporter` are the sealed report and the
recovery-only reporter. `Activate` needs `CompleteSurvey` and
`ClosedChoices`, which is step 4's automatic route.
`AllOriginBlockedRecovery` is the blocked case of step 5. The model has no
all-node reboot, no restart-order nondeterminism, no loss generation and no
identity namespace. RC06 adds them; until then, order independence and the
`L0`–`L7` sequence rest on this text only.

No model or runtime check was run for this addendum.
## Crash-transition controller addendum (RC02)

Status: specification addendum, task `ez4` (RC02 of the recovery split),
2026-12-12, revised after review round 1; the `PARTNER` scoping was added by
task RC02b (see [Partner-trigger step scoping](06-rc02-steps-and-partner-trigger.md#partner-trigger-step-scoping-rc02b)). **Unimplemented.** It fixes, for `er3`, the durable controller
record, the step list that R10 enumerates, the closure-wide coordination key
codec, two new normal record kinds and the admin status fields. Every decision
below is **decided 2026-12-12 under the owner's delegation; the owner may
override.** It changes no existing normal 3.0/3.1 byte, no golden, no coord
key that exists today and no serving-path code. RC09 implements the controller,
RC10 the coordination reservation, RC12 the two codecs and RC13 the R10 crash
harness.

### Which v1 controller rules stay normative

The restart addendum calls the [v1 controller section](10-v1-controller-and-validation.md#durable-controller-state-and-resumable-steps)
normative for all-origin, while the appendix header calls the appendix
historical. Decision: the v1 section is normative **only** for the rules
listed here; everything else in it is historical.

| v1 rule (`Durable controller state and resumable steps`) | All-origin status |
| --- | --- |
| Alive / RecoveryReady / ServingReady | Normative, mapped by the [readiness table](01-recovery-unit-and-restart.md#restart-phases-and-readiness-mapping-g-05). |
| Field list of the controller record | Normative as a list of facts. Their location is fixed by the [field map](#controller-record-field-map) below. |
| Resumable state outside payload; no dependence on a HomelabFS mount; replicated journal evidence beats a local progress file | Normative. |
| State list RECOVERING … SERVING | Historical. The phases are the seven [transition phases](01-recovery-unit-and-restart.md#all-origin-transition-state-machine); the v1 names map onto them as in the readiness section. |
| WAITING(reason), NEEDS_OPERATOR(reason), QUARANTINED; WAITING retries automatically; no deadline turns missing data into success | Normative. |
| Step rule: intent before side effect, same recovery identity on retry, completion only from verified evidence, a lost reply is uncertainty, no compensation by an old promise, a successor carries forward what was done, not what was proved ([rule](08-rc01-close-and-notes.md#t2-proof-per-attempt)), epochs never reused | Normative. The [step list](06-rc02-steps-and-partner-trigger.md#transition-step-list-r10) is its exact all-origin form. |
| Bounded transport attempts, queues and backoff; the exposed status list | Normative. The admin fields are in [Administration](../Administration.md#transition-status-fields-rc02). |

| v1 step row (`Recovery.md` steps) | All-origin status |
| --- | --- |
| 1. Stop admissions; obtain authority | Normative as `DISCOVERED`, except "register by predecessor CAS": it is the [closure reservation](../Coordination.md#closure-reservation-rc02-addendum), not the per-volume `Allocate`. |
| 2. Persist promises and preserve tails | **Historical**: the old-configuration storage majority and PROMISE/TAIL_REPORT. Kept: a promise is persisted before the reply, and partial completion is not activation. Replaced by `CLOSING` plus `SURVEYING`; where a participant persists the promise is RC01's decision. |
| 3. Revoke old read/cache paths | Normative as the domain closes of `CLOSING` and the exclusion step of `SURVEYING`. |
| 4. Select authoritative history | **Historical**: RECOVERY_SELECT and the "intersecting fenced majority". Kept: holes, lost continuity or incompatible histories stop selection, and no newest timestamp or largest position decides. Replaced by `SELECTING` and the [slot rules](01-recovery-unit-and-restart.md#all-origin-transition-state-machine). |
| 5. Persist recovered pair | Normative as `MATERIALIZING`: both prospective A and distinct B hold the complete selected graph durably, verified by actual-incarnation receipts. |
| 6. Apply and activate | Normative as `INSTALLING`, except the v1 CONFIGURATION record: it is the [transition manifest](../Normal-format.md#transition-kinds-17-and-18-rc02-addendum) (kind 18) plus the successor `NormalAuthority` object. |
| 7. Catch up remainder | Normative as background `CATCHING_UP` after `SERVING`. Release of replaced pins belongs to `8r3`/RC05. |

The v1 promise rules (`Promise and history-selection rules`) are outside this
decision; RC01 fixes their all-origin form.

Options considered: (1) the whole v1 section is normative. Rejected: rows 2
and 4 encode storage-majority evidence that all-origin forbids. (2) The whole
section is historical. Rejected: the step rule and holds are the only written
crash rule and R19 already relies on them. (3) **Chosen:** a row-by-row split.

### Entry into the transition

The controller is a role of a node daemon, not a separate process. It starts
for a closure when a node holds that closure in `WAITING(sequencer-transition)`
or `WAITING(partner-transition)` ([Recovery](../../Recovery.md#failure-policy)),
or on a cold all-node start that cannot prove a continuous A (`gr3`).

- **Who.** Any admitted node in the closure's current S may try. The closure
  reservation (step `D2`) serializes them: exactly one attempt holds the
  reservation, and the others stay in their WAITING hold and watch the
  `reservations/<volume>` keys.
- **Nothing reaches a participant before the reservation.** `D1` only reads; its
  status query of the candidates for the pair changes nothing at them.
  The first step that sends a participant anything to act on is `D3`, after `D2`
  committed, so an attempt that loses the reserve race has sent nothing and
  simply ends (SUPERSEDED in its own log). The gate that must hold before the
  reservation is not a controller action, and its scope depends on the entry
  hold, as in the [restart scope](01-recovery-unit-and-restart.md#restart-scope-for-7r3-g-12):
  - `WAITING(sequencer-transition)` and a cold start (`COLD`): **all** closure
    gates (grants, publication, completions) are closed locally by each node
    when it enters the hold; on a cold start nothing is open yet. `D3` extends
    that full gate to every reachable participant under the reservation.
  - `WAITING(partner-transition)`: only owner-origin completions are gated,
    plus every later slot when the head slot is unretained, by the
    [head-slot rule](03-fr3-promotion-and-admission.md#losing-b-while-a-stays-continuous). A keeps granting,
    selecting and publishing W+A slots, before the reservation and through
    the `PARTNER` attempt's steps up to `M4`. A stops grants of all origins
    only at step `I6` (`install.quiesce`), the profile's `INSTALLING`. This is safe
    because A is continuous: W+A slots need only W durable plus A RAM, and a
    loss of A's continuity abandons the profile for the crash path
    (`SEQUENCER`), which closes all gates.
- **Losing after the reservation.** An attempt X can still be superseded after
  `D3` (by a larger closure, by a successor controller after X's node
  failed, or, for a `PLACEMENT`/`ADMIT` attempt past its `I6`, by the
  operator's re-install attempt of the placement crash table). Its effects are safe to leave and are adopted, never undone:
  - `D3` gates and `D4` flush requests are **closure-scoped and monotonic** at
    the participant: the participant keys a gate by (closure members, reason)
    and a flush by its own ledger position, not by the attempt. Closing an
    already closed gate or flushing an already flushed ledger is a no-op that
    returns the same acknowledgement. No step after `D3` ever reopens a gate
    except `V1` of the attempt that installs the manifest.
  - The superseding attempt Y runs its own `D3` and `D4` under its own
    idempotency keys. A participant answers them from the state X left, so Y
    adopts X's gates and flushed frames through ordinary evidence.
  - Of later X effects, promise floors stay and frames (forwarded report,
    materialized frame) are evidence Y carries forward, as the step rule
    requires. X's closes and attestations close nothing for Y
    ([a proof belongs to one attempt](08-rc01-close-and-notes.md#t2-proof-per-attempt);
    before 2026-12-24 a close was listed here as evidence too). X's promise is
    below Y's (Y's reservation allocated higher epochs and terms), so a
    participant that has Y's promise refuses every later X request.
- **Trigger.** The attempt header records `SEQUENCER` (1), `PARTNER` (2) or
  `COLD` (3). `SEQUENCER` and `COLD` run the step list below as written.
  `PARTNER` runs the scoped step set of
  [Partner-trigger step scoping](06-rc02-steps-and-partner-trigger.md#partner-trigger-step-scoping-rc02b) (RC02b),
  which follows RC03's [partner replacement profile](03-fr3-promotion-and-admission.md#losing-b-while-a-stays-continuous):
  A keeps its sequencer rights and domains, only A's owner-origin ledger is
  sealed, and no guest is stopped. If A loses continuity at any point, the
  `PARTNER` attempt is abandoned (SUPERSEDED) for a `SEQUENCER` attempt that
  supersedes it and uses the full step list. (The earlier fail-closed
  `WAITING(partner-steps)` hold is withdrawn.)
- **Folding a 7r3 attempt.** A restart machine that went to WAITING keeps its
  exclusion attestation and scans as evidence. The controller lists them as
  inputs of `D1` and `S3`; they are re-verified, never trusted as current
  ([restart scope](01-recovery-unit-and-restart.md#restart-scope-for-7r3-g-12), "continuous A").
- **A returning old A** that finds a newer activation pointer is not an entry:
  it rejoins as a replica (`fr3`/RC15) and never resumes as A.

### Controller record layout

The record lives in the controller node's private control root, outside every
payload, journal and replica directory, in its own tree:

```text
<control_dir>/transition-v1/<cluster>/attempts/<attempt>/r<ordinal20>.hfsntrx
<control_dir>/transition-v1/<cluster>/volumes/<volume>/r<ordinal20>.hfsntrx
```

`<attempt>` is the attempt UUID (the recovery UUID of the v1 list). The
`attempts/` log is the step record of one attempt. The `volumes/` log is the
per-volume entry the v1 section asks for: each record names the attempt that
currently owns the volume on this node. Both logs follow the `OriginSource`
file rules: mode 0600, single link, private 0700 parents
with no symlink, the file and its directory synced before the step continues,
contiguous ordinals from 1, no rewrite, no deletion. A record is written and synced
as `<name>.tmp` and then renamed. Whoever writes holds the lock of the log's
directory from the look for the name to the end of the write, so also a second
store over the same root never replaces a record: it is refused. A left `.tmp` is
no record, and the next record of its number replaces it. Any other name, a hole or
a bad record fails closed and preserves the files. A log holds at most 4096
records; reaching the cap is `NEEDS_OPERATOR(step-log-full)`. Retries reuse
the existing intent and add no record. Only `C3` may write a further INTENT, for
each request to the broker ([rule](08-rc01-close-and-notes.md#t2-bytes-first)). Holds are deduplicated per step: a
HOLD is written only if no HOLD with the same (`Hold`, `Reason`) was written
for this step (and instance) in this attempt, whatever happened in between.
RESUME is written at most once per step, immediately before its COMPLETE, and
only if the step wrote a HOLD. A reason that alternates or a participant that
flaps (`report:<L1>`, `report:<L2>`, `report:<L1>`, …) therefore adds nothing
after the first occurrence of each pair. A step writes at most its INTENT
(`C3`: and one more per broker request), one HOLD per distinct (`Hold`, `Reason`), one RESUME and its COMPLETE. The distinct
reasons a step can produce are bounded by its inputs (the closure's
participants, domains and launches), and the 4096-record cap stays as the
backstop. The log does not say which hold is current: after a restart the
controller re-runs the step's check and derives the current hold (and the admin
`wait_reason`) from that, never from the last HOLD record.

Each file holds one record. All integers are big-endian; a UUID is 16 bytes;
a `Launch` is node then incarnation (32 bytes); a `Hash` is 32 bytes.

| Offset | Size | Field | Rule |
| ---: | ---: | --- | --- |
| 0 | 8 | magic | `HFSNTRX\0` |
| 8 | 2 | major | 1 |
| 10 | 2 | minor | 0 |
| 12 | 4 | reserved | 0 |
| 16 | 4 | total length | 24 + body + 4; at most 1 MiB |
| 20 | 4 | body length | |
| 24 | body | body | below |
| end − 4 | 4 | CRC32C | Castagnoli, over every preceding byte |

The body uses the [normal canonical field rules](../Normal-format.md#canonical-field-encoding)
(declaration order is byte order, pointers are present:u8 then value, arrays
are count:u32 then elements, strings are length:u32 then bytes):

`TransitionRecord = Cluster uuid || Attempt uuid || Ordinal u64 min=1 ||
Previous *Hash || Controller Launch || Type u8 enum=1:7 || Step u16 ||
Instance *uuid || Hold u8 max=3 || Reason string max=128 || Header
*AttemptHeader || Evidence []Evidence max=4096 sort`.

- `Ordinal` equals the file ordinal. `Previous` is absent exactly at ordinal
  1; otherwise it is present and is the SHA-256 of the exact bytes of record
  `Ordinal-1` in the same log. (A pointer, because an all-zero hash is a
  value, never an absence marker.)
- `Type`: ATTEMPT=1, INTENT=2, COMPLETE=3, HOLD=4, RESUME=5, SUPERSEDED=6,
  FINISHED=7. In an `attempts/` log, ordinal 1 is the only ATTEMPT and the only
  record with `Header`. A `volumes/` log holds only INTENT records with
  `Step == 0` (this attempt now owns the volume) and SUPERSEDED records.
- `Step` is 0 for ATTEMPT, SUPERSEDED, FINISHED and for every record of a
  `volumes/` log (whose INTENT records also use 0). Every other record in an
  `attempts/` log carries a step code from the
  [step list](06-rc02-steps-and-partner-trigger.md#transition-step-list-r10); any other value is rejected.
- `Instance` is present exactly for the per-participant steps, and is the
  node UUID of that participant (exception: an `I7` with no instance,
  [RC02b](06-rc02-steps-and-partner-trigger.md#partner-trigger-step-scoping-rc02b)). For `C3` it is the node that hosts the
  domains being closed (its frontend barrier set and, under
  `native-vm-stop-v1`, its enrolled guest); one instance closes all of that
  node's domains. For `M2`/`M3` it is the prospective A or B node.
- `Hold`: 0 none, 1 WAITING, 2 NEEDS_OPERATOR, 3 QUARANTINED. A HOLD record
  must have `Hold` 1 to 3 and a nonempty `Reason` of printable ASCII (the
  admin `wait_reason` text, for example `report:<launch>`); every other type
  must have `Hold` 0 and an empty `Reason`. Anything else is rejected. RESUME
  clears the hold.
- `AttemptHeader = Trigger u8 enum=1:3 || Members []uuid min=1 max=32 sort ||
  Predecessors []Hash min=1 max=32 sort || Supersedes []uuid max=32 sort`.
  `Members` are the discovered volumes, `Predecessors` the
  `NormalAuthorityHash` of each predecessor authority, `Supersedes` every
  earlier attempt whose reservation this one replaces (one per merged closure;
  the [supersession rule](../Coordination.md#closure-reservation-rc02-addendum)
  is checked against this set).
- `Evidence = Class u8 enum=1:7 || Digest Hash || Locator bytes max=1024`,
  sorted by class then digest:

| Class | Digest | Locator |
| ---: | --- | --- |
| 1 normal frame | the ref's SHA-256 | the canonical `NormalRef` bytes |
| 2 authority object | `NormalAuthorityHash` | empty |
| 3 exclusion attestation (`HFSNEXA`) | SHA-256 of the exact bytes | empty |
| 4 fence attestation (`native-vm-stop-v1`) | SHA-256 of the signed bytes | the 32-byte broker request nonce ([rule](08-rc01-close-and-notes.md#t2-bytes-first); 16 bytes before 2026-12-24) |
| 5 etcd value | SHA-256 of the exact value bytes | key bytes, then revision u64 |
| 6 participant acknowledgement | SHA-256 of the exact control body | the acknowledging `Launch` |
| 7 stored bytes, in an INTENT only | SHA-256 of the bytes that the step sends ([bytes first](08-rc01-close-and-notes.md#t2-bytes-first)) | empty |

Class 7 is no evidence. An INTENT has nothing else in this list, and none has it but
those of `C1` and `C2` (T19), of `C3` (T10), whose first may name none, and, when it is built, of `I8`.

The ATTEMPT record of a takeover names the pair that the attempt began with, each launch as class 6 with the digest of its own
32 bytes, as it has acknowledged nothing yet (2026-12-29). It is only for `C4`, which needs every old launch.

The record holds **digests and locators, never facts**. After a restart the
controller re-reads every referenced byte string from journals, participants,
etcd or the broker and re-verifies it; a digest whose bytes cannot be found is
missing evidence, never completion. The log is a resume aid and a diagnostic.
A superseding attempt on another node does not need it: it rebuilds from etcd
(`transitions/<attempt>`), participants' promises and journal evidence.
RC09 pins the codec with a hand-assembled golden vector.

#### Controller record field map

| v1 field ([v1 controller section](10-v1-controller-and-validation.md#durable-controller-state-and-resumable-steps)) | Where it lives |
| --- | --- |
| Recovery UUID | `Attempt`; etcd `transitions/<attempt>`. |
| Predecessor vectors, closure/predecessor manifests | `AttemptHeader.Members`/`Predecessors`; the authority objects as class-2 evidence of `D1`. |
| Allocation identity | etcd attempt record with its reserved per-member histories, class-5 evidence of `D2`; the successor grants, class-5 evidence of `I4`. |
| Intended roles | Class-6 evidence of `D1`, confirmed by that of `M1` (the code has only `M1`'s); final in the transition manifest fields `Sequencer` and `Partner`. |
| Highest promises | Participants' durable promises (RC01); acknowledgements as class-6 evidence of `C1`. |
| Source/checkpoint and selected-cut vectors, acceptances/dependencies | Journal frames: the `NormalRecovery` of `M2`/`M3` (class 1). |
| Fence references | Class-3 and class-4 evidence of `C3` and `S3`. |
| Pins/retention obligations | Inside `NormalRecovery`/`OriginCloseReport`; never only local. |
| Durable transfer/apply progress | Class-1/6 evidence of `M2`–`M4`. |
| Visibility generation, activation authorization | Transition manifest `Frontend`; etcd `activations/<volume>` as class-5 evidence of `I4`. |
| State/step completion and wait reason | INTENT/COMPLETE/HOLD records. |

