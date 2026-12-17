# Fixed-owner replication model

> **What:** the TLA+ models: what each checks, its bounds, fairness and
> recorded verification, from the fixed-owner model to the all-origin
> commitment model (dz3). **When:** before running, citing or changing a
> model; load only that model's part. **Parts:** 6, in the table below; every
> old section link lands in the section map at the end. This summary is not
> normative; the text below decides.

<!-- kept text below, unchanged (task v55) -->

This is the `fq3` bounded normal-mode model of
[Replication-protocol.md](../../docs/spec/Replication-protocol.md), with the
successful-return contract from [Durability.md](../../docs/spec/Durability.md).
It models one volume and three fixed roles: owner A, synchronous partner B,
asynchronous replica C. It is neither HomelabFS implementation evidence nor a
proof for arbitrary bounds. No lab, SSH, FUSE or VM operation is involved.

Run from the repository root with Java and Mage installed:

```sh
mage tla
mage tlaNegative
```

The runner executes real exhaustive TLC checks sequentially, checks the process
exit status, and leaves logs/metadata below `.cache/tla/`. Each checker uses one
worker and a 2 GiB maximum JVM heap. It does not turn a timeout into success.
The initial safety and partner-restart liveness runs used 512 MiB; TLC warned
that the latter's complete temporal graph was low on memory. The runner's 2 GiB
cap addresses that measured limitation, with one checker at a time.
`-lncheck final` runs temporal cycle checking on the completed graph, avoiding
repeated cycle checks on partially explored graphs; it does not disable liveness.
Negative checks succeed only when TLC reports the expected `Safety` invariant
violation and exit code 12; normal checks require exit code zero. A negative
counterexample is an intentional model mutation, not a defect found in the
written protocol.

`tla2tools.jar` version 1.8.0 comes from the
[official tagged GitHub release](https://github.com/tlaplus/tlaplus/releases/tag/v1.8.0).
The runner checks SHA-256
`fc6878c603f0fdc18b9fe3e5bf51860cb90ab5b1154e3c371660c036d6bdd63e`
on both downloads and cache hits. Its bytes also match the release's published
SHA-1 `bdfd4b754eee174f0bcdeaaffb96fa4d04bfbda8` (checked when pinning).
The cache, jar, logs and checker state are gitignored. A mismatching existing
jar fails closed for inspection; the runner never silently executes it.

<!-- end of kept text -->

## Parts

Split on 2026-12-17 (task v55) from this file at commit `ef4ac25b`. The parts
hold the rest of the old text unchanged except rebased links; `python3
tools/docs/split_doc.py verify spec/tla/README.md` proves it. Line numbers
cited elsewhere refer to the old single file: find them in the last column.

| Part | Sections | Old lines |
|---|---|---|
| [1. Fixed-owner replication model](models/01-fixed-owner.md) | Recorded verification; State and checked contracts; Bounds and fairness; Negative schedules and explicit limits | 39-245 |
| [2. Ownership transfer and takeover during transactions](models/02-ownership-transfer-and-takeover.md) | Bounded ownership transfer model; Bounded takeover during transaction recovery | 246-634 |
| [3. Cross-volume transactions model](models/03-cross-volume-transactions.md) | Bounds and composition; Decision evidence, faults and observation; Checked obligations and remaining limits; Conditional progress; Mutation and reachability controls; Recorded transaction verification; Same-file coverage refinement | 635-924 |
| [4. Emergency activation and exit (nx3), EM10 and EM19](models/04-emergency.md) | State, faults and assumptions; Invariants, mutations and witnesses; Recorded emergency verification; All-origin entry and exit (EmergencyAllOrigin.tla, EM10); Placement transition with a fourth node (Placement.tla, EM19) | 925-1305 |
| [5. Coordination, checkpoints (qx3) and handles (px3)](models/05-coordination-checkpoints-handles.md) | Coordination allocation model; Immutable local checkpoints (qx3); Handle lifetime and reclamation model (px3) | 1306-1753 |
| [6. Transport incarnation and all-origin commitment (dz3)](models/06-transport-and-all-origin.md) | Transport Endpoint incarnation model; Successor all-origin commitment model (dz3) | 1754-2182 |

## Section map

Every heading of the old single file under its old anchor, so links to
`#anchor` of this file keep working; follow the link to the part.

- <a id="recorded-verification"></a>[Recorded verification](models/01-fixed-owner.md#recorded-verification)
- <a id="state-and-checked-contracts"></a>[State and checked contracts](models/01-fixed-owner.md#state-and-checked-contracts)
- <a id="bounds-and-fairness"></a>[Bounds and fairness](models/01-fixed-owner.md#bounds-and-fairness)
- <a id="negative-schedules-and-explicit-limits"></a>[Negative schedules and explicit limits](models/01-fixed-owner.md#negative-schedules-and-explicit-limits)
- <a id="bounded-ownership-transfer-model"></a>[Bounded ownership transfer model](models/02-ownership-transfer-and-takeover.md#bounded-ownership-transfer-model)
  - <a id="takeover-verification-and-counterexamples"></a>[Takeover verification and counterexamples](models/02-ownership-transfer-and-takeover.md#takeover-verification-and-counterexamples)
- <a id="bounded-takeover-during-transaction-recovery"></a>[Bounded takeover during transaction recovery](models/02-ownership-transfer-and-takeover.md#bounded-takeover-during-transaction-recovery)
  - <a id="recorded-composition-verification"></a>[Recorded composition verification](models/02-ownership-transfer-and-takeover.md#recorded-composition-verification)
- <a id="bounded-cross-volume-transactions"></a>[Bounded cross-volume transactions](models/03-cross-volume-transactions.md#bounded-cross-volume-transactions)
  - <a id="bounds-and-composition"></a>[Bounds and composition](models/03-cross-volume-transactions.md#bounds-and-composition)
  - <a id="decision-evidence-faults-and-observation"></a>[Decision evidence, faults and observation](models/03-cross-volume-transactions.md#decision-evidence-faults-and-observation)
  - <a id="checked-obligations-and-remaining-limits"></a>[Checked obligations and remaining limits](models/03-cross-volume-transactions.md#checked-obligations-and-remaining-limits)
  - <a id="conditional-progress"></a>[Conditional progress](models/03-cross-volume-transactions.md#conditional-progress)
  - <a id="mutation-and-reachability-controls"></a>[Mutation and reachability controls](models/03-cross-volume-transactions.md#mutation-and-reachability-controls)
  - <a id="recorded-transaction-verification"></a>[Recorded transaction verification](models/03-cross-volume-transactions.md#recorded-transaction-verification)
  - <a id="same-file-coverage-refinement"></a>[Same-file coverage refinement](models/03-cross-volume-transactions.md#same-file-coverage-refinement)
- <a id="emergency-activation-and-exit-nx3"></a>[Emergency activation and exit (nx3)](models/04-emergency.md#emergency-activation-and-exit-nx3)
  - <a id="state-faults-and-assumptions"></a>[State, faults and assumptions](models/04-emergency.md#state-faults-and-assumptions)
  - <a id="invariants-mutations-and-witnesses"></a>[Invariants, mutations and witnesses](models/04-emergency.md#invariants-mutations-and-witnesses)
  - <a id="recorded-emergency-verification"></a>[Recorded emergency verification](models/04-emergency.md#recorded-emergency-verification)
  - <a id="all-origin-entry-and-exit-emergencyallorigintla-em10"></a>[All-origin entry and exit (EmergencyAllOrigin.tla, EM10)](models/04-emergency.md#all-origin-entry-and-exit-emergencyallorigintla-em10)
  - <a id="placement-transition-with-a-fourth-node-placementtla-em19"></a>[Placement transition with a fourth node (Placement.tla, EM19)](models/04-emergency.md#placement-transition-with-a-fourth-node-placementtla-em19)
- <a id="coordination-allocation-model"></a>[Coordination allocation model](models/05-coordination-checkpoints-handles.md#coordination-allocation-model)
  - <a id="recorded-coordination-verification"></a>[Recorded coordination verification](models/05-coordination-checkpoints-handles.md#recorded-coordination-verification)
- <a id="immutable-local-checkpoints-qx3"></a>[Immutable local checkpoints (qx3)](models/05-coordination-checkpoints-handles.md#immutable-local-checkpoints-qx3)
  - <a id="confirmed-implementation-finding"></a>[Confirmed implementation finding](models/05-coordination-checkpoints-handles.md#confirmed-implementation-finding)
- <a id="handle-lifetime-and-reclamation-model-px3"></a>[Handle lifetime and reclamation model (px3)](models/05-coordination-checkpoints-handles.md#handle-lifetime-and-reclamation-model-px3)
  - <a id="recorded-handle-verification"></a>[Recorded handle verification](models/05-coordination-checkpoints-handles.md#recorded-handle-verification)
- <a id="transport-endpoint-incarnation-model"></a>[Transport Endpoint incarnation model](models/06-transport-and-all-origin.md#transport-endpoint-incarnation-model)
  - <a id="recorded-transport-verification"></a>[Recorded transport verification](models/06-transport-and-all-origin.md#recorded-transport-verification)
- <a id="successor-all-origin-commitment-model-dz3"></a>[Successor all-origin commitment model (dz3)](models/06-transport-and-all-origin.md#successor-all-origin-commitment-model-dz3)
  - <a id="rc06-extension-kz4-pair-choice-partner-replacement-return-cold-boot-loss"></a>[RC06 extension (kz4): pair choice, partner replacement, return, cold boot, loss](models/06-transport-and-all-origin.md#rc06-extension-kz4-pair-choice-partner-replacement-return-cold-boot-loss)
