# Normal replication, commitment and visibility

> **What:** the all-origin normal replication, commitment and visibility
> contract: roles and authority, sessions, serial grants, the commit and
> publication handshake with its R01 schemas, committed reads and the daemon
> wiring (R10, R11, R20), async delivery (R12, R21), readiness gating (R22)
> and the W1 wiring. **When:** before touching internal/normalnode, the
> replication-serve path, async delivery or readiness; load only the part that
> holds your section. **Parts:** 5, in the table below; every old section link
> lands in the section map at the end. This summary is not normative; the text
> below decides.

<!-- kept text below, unchanged (task v55) -->

> **2026-12-17:** the guest path is now [local NFS](../NFS-guest-path.md). Where this
> document speaks of a guest 9p mount or cache, the
> [cache domain rule](../NFS-guest-path.md#cache-domain-rule) applies instead.


Status: coordinated all-origin design contract, task `cz3`, 2026-10-31.
**Distributed runtime remains unimplemented.** The [bounded all-origin model](../../spec/tla/AllOrigin-results.md)
checks its stated finite cases; it does not establish runtime or platform correctness. Existing
v1 fixed-owner models, codecs and golden bytes keep their original scope; they
do not implement or prove this contract. Disposable lab/canary volumes only.

[Durability](Durability.md) owns syscall promises; [Transactions](Transactions.md)
owns anchored identities, two-phase decisions and affinity. This document owns
normal ordering, origin durability, memory protection and publication. The
ordinary [normal 3.0 representation](Normal-format.md) provides separate codec
and source-storage foundations, without serving or publication authority. Its
wire/storage schemas are not defined by the semantic message names below,
except where the [R01 addendum](#message-schema-addendum-r01-gaps-g-01-and-g-13)
names them.
Do not encode them by weakening the v1 owner/reporter role rules in
[Journal format](Journal-format.md) or [Transport](Transport.md).

<!-- end of kept text -->

**Since then (2027-01-01):** the line "Distributed runtime remains unimplemented" above is history. Three daemons run this
contract, off by default and in VMs only ([the client path](../design/Core-client-io.md)). Not built: a client's write at
A itself, and an origin outside the replicas ([state](../reviews/REVIEW-mz3-first-pass.md)).

## Parts

Split on 2026-12-17 (task v55) from this file at commit `3f20c935`. The parts
hold the rest of the old text unchanged except rebased links; `python3
tools/docs/split_doc.py verify docs/spec/Replication-protocol.md` proves it.
Line numbers cited elsewhere refer to the old single file: find them in the
last column.

| Part | Sections | Old lines |
|---|---|---|
| [1. Roles, sessions, grants, commit and the R01 schemas](Replication-protocol/01-roles-grants-commit.md) | Roles and installed authority; Session establishment and reconnect; Identities, journals and complete coverage; Serial grants and conflict resolution; Commit and publication handshake | 25-447 |
| [2. Committed reads; R10, R11 and R20 daemon wiring](Replication-protocol/02-reads-and-daemon-wiring.md) | All-origin adapter (R10 part 2); Daemon wiring (R11, first slice); Daemon serve path (R11); 4r3 acceptance through the node wiring (R20) | 448-901 |
| [3. Claims, outside origins, retention and R12](Replication-protocol/03-claims-recovery-async-obligations.md) | Claims, unknown results and transaction composition; Outside origins, recovery and authority transitions; Retention, resources and model obligations | 902-1338 |
| [4. Async delivery wiring (R21) and readiness gating (R22)](Replication-protocol/04-async-wiring-and-readiness.md) | Async delivery wiring (R21); Readiness gating (R22) | 1339-1638 |
| [5. W1 wiring (first slice)](Replication-protocol/05-w1-wiring.md) | W1 wiring (first slice) | 1639-2125 |

## Section map

Every heading of the old single file under its old anchor, so links to
`#anchor` of this file keep working; follow the link to the part.

- <a id="roles-and-installed-authority"></a>[Roles and installed authority](Replication-protocol/01-roles-grants-commit.md#roles-and-installed-authority)
- <a id="session-establishment-and-reconnect"></a>[Session establishment and reconnect](Replication-protocol/01-roles-grants-commit.md#session-establishment-and-reconnect)
- <a id="identities-journals-and-complete-coverage"></a>[Identities, journals and complete coverage](Replication-protocol/01-roles-grants-commit.md#identities-journals-and-complete-coverage)
- <a id="serial-grants-and-conflict-resolution"></a>[Serial grants and conflict resolution](Replication-protocol/01-roles-grants-commit.md#serial-grants-and-conflict-resolution)
- <a id="commit-and-publication-handshake"></a>[Commit and publication handshake](Replication-protocol/01-roles-grants-commit.md#commit-and-publication-handshake)
  - <a id="message-schema-addendum-r01-gaps-g-01-and-g-13"></a>[Message schema addendum (R01, gaps G-01 and G-13)](Replication-protocol/01-roles-grants-commit.md#message-schema-addendum-r01-gaps-g-01-and-g-13)
- <a id="committed-reads-caches-and-barriers"></a>[Committed reads, caches and barriers](Replication-protocol/02-reads-and-daemon-wiring.md#committed-reads-caches-and-barriers)
  - <a id="all-origin-adapter-r10-part-2"></a>[All-origin adapter (R10 part 2)](Replication-protocol/02-reads-and-daemon-wiring.md#all-origin-adapter-r10-part-2)
  - <a id="daemon-wiring-r11-first-slice"></a>[Daemon wiring (R11, first slice)](Replication-protocol/02-reads-and-daemon-wiring.md#daemon-wiring-r11-first-slice)
  - <a id="daemon-serve-path-r11"></a>[Daemon serve path (R11)](Replication-protocol/02-reads-and-daemon-wiring.md#daemon-serve-path-r11)
  - <a id="4r3-acceptance-through-the-node-wiring-r20"></a>[4r3 acceptance through the node wiring (R20)](Replication-protocol/02-reads-and-daemon-wiring.md#4r3-acceptance-through-the-node-wiring-r20)
- <a id="claims-unknown-results-and-transaction-composition"></a>[Claims, unknown results and transaction composition](Replication-protocol/03-claims-recovery-async-obligations.md#claims-unknown-results-and-transaction-composition)
- <a id="outside-origins-recovery-and-authority-transitions"></a>[Outside origins, recovery and authority transitions](Replication-protocol/03-claims-recovery-async-obligations.md#outside-origins-recovery-and-authority-transitions)
- <a id="retention-resources-and-model-obligations"></a>[Retention, resources and model obligations](Replication-protocol/03-claims-recovery-async-obligations.md#retention-resources-and-model-obligations)
  - <a id="async-delivery-obligations-r12-addendum"></a>[Async delivery obligations (R12 addendum)](Replication-protocol/03-claims-recovery-async-obligations.md#async-delivery-obligations-r12-addendum)
  - <a id="async-delivery-wiring-r21"></a>[Async delivery wiring (R21)](Replication-protocol/04-async-wiring-and-readiness.md#async-delivery-wiring-r21)
  - <a id="readiness-gating-r22"></a>[Readiness gating (R22)](Replication-protocol/04-async-wiring-and-readiness.md#readiness-gating-r22)
  - <a id="w1-wiring-first-slice"></a>[W1 wiring (first slice)](Replication-protocol/05-w1-wiring.md#w1-wiring-first-slice)
    - <a id="first-start-formation-w1"></a>[First-start formation (W1)](Replication-protocol/05-w1-wiring.md#first-start-formation-w1)
    - <a id="authenticated-formation-w1-z45"></a>[Authenticated formation (W1, z45)](Replication-protocol/05-w1-wiring.md#authenticated-formation-w1-z45)
    - <a id="r22s-stale-status-window-closed"></a>[R22's stale-status window (closed)](Replication-protocol/05-w1-wiring.md#r22s-stale-status-window-closed)
    - <a id="promise-floor-and-transition-status"></a>[Promise floor and transition status](Replication-protocol/05-w1-wiring.md#promise-floor-and-transition-status)
    - <a id="default-path-proof"></a>[Default-path proof](Replication-protocol/05-w1-wiring.md#default-path-proof)
    - <a id="not-done-remaining-w1-work"></a>[Not done (remaining W1 work)](Replication-protocol/05-w1-wiring.md#not-done-remaining-w1-work)
