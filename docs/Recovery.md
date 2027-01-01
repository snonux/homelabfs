# HomelabFS failure handling and recovery

> **What:** The all-origin failure handling and recovery design: operating
> states, takeover sequence and policy. **When:** For the recovery overview;
> Takeover.md holds the rules. **Sections:** Recovery inventory and operating
> states; Takeover sequence; Failure policy; Bootstrap, checkpoints and safe
> publication; Evidence and remaining acceptance. This summary is not
> normative; the text below decides.

Status: all-origin recovery contract, `gz3`, 2026-10-31. **Built in part since (2027-01-01), off by default, in VMs only:** a
takeover by a person's command, a cold start, nodes that come back ([Takeover](spec/Takeover.md)). No takeover starts by itself.
Use [normal replication](spec/Replication-protocol.md), [Durability](spec/Durability.md)
and the [all-origin takeover state machine](spec/Takeover.md#all-origin-transition-state-machine)
together. Fixed-owner v1 model/codec results and local loopback checks establish
none of the distributed behavior here. Scope remains synthetic disposable
lab/canary volumes; production migration and NFS retirement are separate work.

Ordinary failures should recover automatically when authority, positive exclusion
and complete history permit. Waiting for a needed source is a recoverable waiting
state, not permission to select a stale copy. Manual decisions apply to emergency
activation/admission/exit, intentional loss/rollback, irreconcilable authority or
history, and unsupported fencing. The [integration plan](Integration-tests.md)
describes planned acceptance.

## Recovery inventory and operating states

Recover a complete dependency closure, including affinity/partial joins,
transactions, anchored claims/results, foreign homes and live handles, checkpoints
and snapshot/transfer pins. Preserve all members until transitive discovery is
complete. Persist the attempt identity, predecessor authority, nondecreasing
promises, exact selected/source/dependency manifests, step progress, exclusion
proofs and missing evidence. Serialize overlapping closures and resume the same
attempt after controller restart. New etcd allocation authorizes transition only.

Inventory the complete admitted origin set S and authority lineage, independently
of replica placement R. Every admitted node may originate every volume. A remote
origin W, including W outside R, durably holds its own complete operation fragment;
A retains and serves the complete committed RAM view ahead of its own disk/apply.
Owner-origin work uses A durable plus distinct B RAM. There is no fixed-partner
requirement on W+A remote completion and no placement-majority recovery proof.

Keep `Alive`, `RecoveryReady` and `ServingReady` distinct. RecoveryReady permits
bounded authenticated recovery traffic with workload access closed. ServingReady
requires one exact authority and recovered view for the full closure. CSI and
workload publication consume that final predicate. Expose source vectors, missing
slots/choices/results/dependencies, wait reason, continuity/fence state, bytes and
progress; a long recovery must not cause liveness kills that destroy useful RAM.
The [R17 addendum](spec/Takeover.md#restart-phases-and-readiness-mapping-g-05)
maps these three conditions onto every all-origin and restart phase, and onto
the admin states `RECOVERING`, `SERVING` and `BLOCKED`.

## Takeover sequence

The [detailed specification](spec/Takeover.md#all-origin-transition-state-machine)
defines the following seven resumable phases:

1. Discover/gate the entire closure and allocate a serialized transition against
   exact predecessors. Preserve all owned volatile obligations before a voluntary
   process or VM stop; promises and attempt records survive interruption.
2. Positively close old sequencer, all origin-choice, used partner and every
   reader/writer/cache domain, including descriptors, aliases, mmap and dirty
   buffers. Persist nondecreasing promises before close acknowledgements.
   Deadlines, etcd lease expiry and daemon gating are not positive exclusion.
3. Obtain durable sealed reports from every old S member and used A/B ledger,
   serialized after its last possible append/sync/choice. A no-work report is
   explicitly empty/closed. Replace a missing report only with positive exclusion
   **and** independently verified complete durable choice/result/dependency
   coverage **and** proof of the complete issued-grant frontier. A selected
   maximum, two replica disks, fresh epoch or fencing alone cannot supply it.
4. Reconcile the ordered slot/predecessor chain across all source streams.
   Preserve selected COMMITs; conservatively adopt exact durable COMMITs whose
   selection or result is unknown. Resolve ordinary NO_EFFECT only from exact
   durable DECLINE or complete sealed proof of closed absence
   ([only if the seal does not end too early](spec/Takeover/01-recovery-unit-and-restart.md#t2-short-seal)). Preserve protected
   transaction decisions and unknown results; never abort on timeout/cancel.
   Missing evidence or contradictory bytes gates the whole dependent closure.
5. For crash recovery, durably materialize the full selected graph, payload bases,
   claims/results, closed frontier and source/retention obligations on prospective
   A and distinct B. Verify both current-incarnation durable receipts. Rebuild or
   apply a complete logical view behind gates; applied maxima are insufficient.
6. Install the exact new authority/actual incarnations and source manifest;
   verify old-domain exclusion, fresh handle/view generation and positive frontend
   cache barriers before publication. Only then open observations and new grants.
7. Recover remaining placement replicas from exact source replay or a pinned
   verified checkpoint plus suffix. Preserve offline and backup obligations;
   returning nodes remain recovering until reconciled, without automatic failback.

The prospective pair A'/B' is chosen at step 1 from nodes in the installed R of
every closure member; an explicit preference recorded in the allocation
(reserved, test-only for now) wins, otherwise the former B is preferred as A'.
The replaced A can
only become B' after its old frames are classified. A returning former A or B
classifies each old frame as required source, covered, divergent suffix or
conflict, and can become A again only through `kz3` demand handoff after
tenure and cooldown. See [Promotion, partner replacement and returning owner](spec/Takeover.md#promotion-partner-replacement-and-returning-owner-fr3).

A close is not instantaneous remote crash knowledge. An origin not yet closed may
still durably choose an already granted operation; late acceptances and PUBLISHED
replies survive a sequencer crash. The survey must cover those phases, not infer
absence from new empty RAM. Unknown status remains PENDING/INDETERMINATE; same-ID
retry uses immutable claims/results before path resolution. Reusing an uncertain
ID as a fresh append/create is forbidden.

Cooperative preferred-owner handoff uses complete closed-origin/source evidence,
positive cooperative domain closure and transfer of the full committed projection,
claims/results/handles and pins. Already verified durable fragments can remain at
origins, so the new owner can serve before local persistence/apply. It does not
need a routine VM stop when cooperation proves closure. A failed RAM transfer or
crash uses the stronger durable A/B gate above. Demand policy remains separate
work; handoff never moves one member out of an affinity closure.

## Failure policy

| Situation | Required behavior |
| --- | --- |
| B fails while A and remote W are healthy | Gate new owner-origin grants. A's unchosen owner-origin head slot is durably DECLINEd by A; an owner-origin head slot that B had not retained (DECLINE, COMMIT without B's CHOICE, or result without B's RESULT) blocks every later slot until B' retains it. Otherwise W+A operations and reads at A continue under unchanged installed authority; A's guest is not restarted. B' (from the installed R of every closure member) is installed by the [partner replacement profile](spec/Takeover.md#losing-b-while-a-stays-continuous), which resolves the head slot and pauses all grants only from its quiesce step `I6` to `V1` ([RC02b step scoping](spec/Takeover.md#partner-trigger-step-scoping-rc02b); longer while an outstanding W slot waits for its choice or close, from entry when the head slot is unretained, or for a whole attempt after a superseded attempt passed `I6`). |
| A crashes with interleaved origin fragments | Collect all S and used ledgers or proven equivalents, including outside R. Recover the exact ordered chain; A's old disk need not contain its published suffix. |
| One origin or replica restarts with surviving disk and continuously valid A | `7r3` path ([addendum](spec/Takeover.md#origin-only-and-replica-only-reconciliation)). Positively exclude its old lifetime/cache rights first; only a read of its old journal completed after full exclusion feeds reconciliation (a read taken on a hint miss is discarded and repeated). Reconcile issued grants/choices/results/source pins: the successor's `LifetimeReport` must match A's ledger, and A writes a durable `LifetimeSeal`. Then explicitly install the new incarnation, which continues the same journal stream under its new launch. Old frames are never rewritten. A new UUID or shorter disk does not establish readiness. The two record kinds are an R02 codec dependency. |
| Torn final frame at sequence n in an old origin stream | Treat it as no durable choice only if no acceptance A retains for that stream, in any phase that carries it, has `DurableThrough >= n` (the target sequence does not decide this). A then lists the frame in the seal, and the successor renames the partial file unchanged into the `origin-v3/torn-evidence/` tree, outside the stream directory, and continues the stream. Otherwise quarantine ([G-04](spec/Takeover.md#old-journal-stream-continuation-and-torn-tails-g-04-stream-route)). |
| A or B restarts | The closure waits (`WAITING(sequencer-transition)` or `WAITING(partner-transition)`) for the full transition (`er3`/`fr3`). `7r3` cannot readmit a new A or B incarnation. |
| Transport reconnect without restart | Reconcile exact retained ledger/source/session continuity. Socket loss releases no candidate, source or result obligation. |
| Offline origin lacks report or equivalent complete frontier/coverage | Wait, even if no selected write from it is known. A potentially unique unresolved choice cannot be excluded by silence. A fully covered dead origin may retire after protected release. |
| A RAM is lost and W's unique durable fragment is also lost | If no verified durable equivalent remains, the affected chosen/replied history is unavailable under the accepted durability gap. Report it explicitly and preserve evidence; wait/recover data or request separate whole-closure loss recovery. |
| All daemons reboot, disks intact | Survey every origin and lineage, resolve durable choices and results, then durably recover A/B. Largest sequence or first two available placement disks cannot choose history. |
| Required transaction/home/anchor or result bytes missing | Gate the full dependency closure. Matching payload bytes alone do not establish replay/identity or atomic visibility. |
| Corrupt or conflicting history | Quarantine and preserve all copies; verify surviving coverage or use explicit loss recovery. Never merge by timestamp. |
| Journal sync error, disk/memory pressure or stalled delivery | No invented success/rollback. Preserve uncertain work and throttle before recovery/result reserves are exhausted. |
| Authority or cache exclusion cannot be proven | Keep workload gates closed. Coordination recovery alone never revokes old cached access. |
| Replica older than retained journal suffix | Install an authenticated pinned closure checkpoint plus complete suffix in fresh private roots; preserve old/failed resources. |

The accepted loss window includes a delayed pre-crash memory receipt delivered
before the origin learns of RAM loss. It certifies retention when emitted, not
current remote physical memory. There is no finite RPO or unconditional single-
or multi-failure availability claim. A normal remote operation needs distinct
W durable + A RAM, whereas full recovery can wait on many admitted sources.

## Bootstrap, checkpoints and safe publication

Boot independent roots first: management/guards and keys, guest OS/local ZFS,
durable identity/promises/emergency policy, and isolated coordination. Reconcile
authority and full source/dependency coverage before serving. A verified complete
checkpoint plus required suffix may replace genesis; its authenticity, exact cut,
closure and permanent identity evidence are mandatory. Existing `fsservice.New`
is genesis-only and must never have its source trimmed; successor bootstrap is
an unimplemented integration gate, not inferred from the local checkpoint codec.

Verify actual mount/session and volume identity before any workload path, share
or CSI publication. A directory, daemon heartbeat or old mountpoint is insufficient;
a missing FUSE or NFS mount must never expose writable raw/empty backing paths.
Nonowners route reads to A's committed logical cut, never their stale local tree.
The [checkpoint contract](spec/Checkpoints.md) and [journal storage](Journal-storage.md)
keep all-origin durable sources and immutable claims/results/IDs, homes, transaction
and snapshot pins until verified replacements and protected releases exist.

The approved disruptive fence remains only enrolled `hfs-test0`–`hfs-test2`,
graceful ACPI stop within 120 seconds, positive exact-launch stop proof and durable
restart inhibition. It excludes force/reset, f3 host, Rocky/9p and production.
Additional targets/mechanisms require a separate user decision. Cooperative
barriers also remain unimplemented. See the exact [policy](spec/Takeover.md#approved-isolated-fence-policy-native-vm-stop-v1).

Coordinated shutdown must durably drain the complete all-origin graph before
stopping any holder, then cold start through these same recovery gates; see
[power lifecycle](spec/Power-lifecycle.md). Existing f3sctl/NFS/CARP/monitor/UPS
policy stays outside scope. [Emergency mode](Emergency-mode.md) is an explicitly
authorized local-only exception with independent durable generation/admission,
not an automatic downgrade, normal ServingGrant or permission to forget sources.

## Evidence and remaining acceptance

When blocked, report exact closure/authority, known selected and issued cuts,
per-source durable coverage, missing/uncertain slots/results, old-domain fence
coverage, retained snapshots/pins and possible recovery choices/loss. Preserve
copies before changing history. Loss/rollback uses an explicitly authorized new
recovery generation, never rewritten old COMMITs, and permanently excludes old
uncertain anchored IDs from fresh execution. The
[RC04 addendum](spec/Takeover.md#full-cluster-restart-evidence-report-and-accept-loss-rc04-gr3)
specifies full-cluster restart, cold-reboot exclusion routes, the canonical
evidence report (`homelabfs.recovery-evidence/1`), the `hfsctl recovery
accept-loss` plan/approval/audit sequence, the identity namespace set and the normal3
kind-19 loss record. All of it is unimplemented.

The [AllOrigin results](../spec/tla/AllOrigin-results.md) include six seeded
recovery component graphs; they do not prove full ordinary-to-recovery composition
or checkpoint/trim/runtime/kernel correctness. The [boundary mapping](spec/Takeover.md#loss-restart-and-composition-boundaries)
records incoming phase classes and remaining proof/refinement obligations. Lab/test
execution follows [test automation](Test-automation.md) (reviewed fills, the
hard rules; no per-run approval since 2026-12-13); this contract
records no new runtime or VM evidence.
