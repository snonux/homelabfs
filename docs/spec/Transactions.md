# Cross-volume transactions

> **What:** the cross-volume transaction contract (unimplemented): placement,
> the application API, identity, ordering, transitions, recovery, durability,
> and the SN20 byte schemas and SN23 phase machine. **When:** before touching
> internal/transactions, internal/origintxn or txconformance; load only the
> part you need. **Parts:** 5, in the table below; every old section link
> lands in the section map at the end. This summary is not normative; the text
> below decides.

<!-- kept text below, unchanged (task v55) -->

> **2026-12-17:** the guest path is now [local NFS](../NFS-guest-path.md). Where this
> document speaks of a guest 9p mount or cache, the
> [cache domain rule](../NFS-guest-path.md#cache-domain-rule) applies instead.


Status: all-origin transaction and object-home contract, `hz3`, 2026-10-31.
**Unimplemented.** This specification composes the
[normal protocol](Replication-protocol.md), [committed views](View-barriers.md),
and [all-origin recovery](Takeover.md#all-origin-transition-state-machine).
The fixed-owner v1 implementation/models retain their historical scope; neither
they nor the loopback probe implement this contract. Scope remains disposable
lab/canary volumes. The separate [bounded composition model](../../spec/tla/OriginTransactions-results.md)
records the exact explored inputs and assumptions, rather than extending old
fixed-owner evidence to the new pipeline. Byte schemas, phase rules and the
engine decision are in the
[SN20 addendum](#byte-schemas-and-phase-rules-sn20-addendum) (2026-12-13).

Paul selected per-volume FUSE mounts and cross-volume transaction support before
affected implementation. The interface is an explicit application API. Ordinary
POSIX rename/link across mounts still fails with `EXDEV`, without effects. An
application must deliberately call this API; copy-then-delete is not its
implementation. This design supports regular-file, symlink and directory rename,
and regular-file hard links, across independent volume groups.

<!-- end of kept text -->

**Since then (2027-01-01):** transactions within one volume, asked for at A, are built, off by default
([the key](Transactions/17-the-key.md)). Those over two volumes and from another node are not (`8w3`).

## Parts

Split on 2026-12-17 (task v55) from this file at commit `ef4ac25b`. The parts
hold the rest of the old text unchanged except rebased links; `python3
tools/docs/split_doc.py verify docs/spec/Transactions.md` proves it. Line
numbers cited elsewhere refer to the old single file: find them in the last
column.

| Part | Sections | Old lines |
|---|---|---|
| [1. Placement, API, identity and ordering](Transactions/01-placement-api-identity-ordering.md) | Placement and the unit of availability; Application interface; Object identity, directories and hard-link lifetime; Ordering, records and protection | 27-370 |
| [2. Transitions, recovery, durability and failures](Transactions/02-transitions-recovery-durability.md) | State transitions and visibility; Decision recovery and fencing; Durability, retention and snapshots; Failure cases and verification obligations | 371-625 |
| [3. SN20 byte schemas and the SN23 phase machine](Transactions/03-sn20-schemas-sn23-phases.md) | Byte schemas and phase rules (SN20 addendum); Phase machine (SN23 addendum) | 626-961 |
| [4. Decisions on the request wire](Transactions/04-request-wire-decisions.md) | Origin and operations; unknown refusals; expected parents; missing messages; the switch to features 7 (r15) | new |
| [5. One order for ordinary and phase grants](Transactions/05-one-order.md) | The place, head and visible cut, waiting, deadlock, half-given order, M, the cut into 4a to 4d (r15 slice 4) | new |
| [6. The joining of the one order](Transactions/06-one-order-joining.md) | B's word, certificates on the wire, no word or no answer, the parts of 4d (r15 slice 4d) | new |
| [7. Which cuts count](Transactions/07-one-order-visible-cuts.md) | A's published log, the marks of a cut, power cuts, a view that stays reserved, its tests, the conditions of the reviews of 4d-4d, 4d-4e and 4d-4f, of which N1, V1 and T1 are open (r15 slices 4d-4e and 4d-4f) | new |
| [8. B's ordinary role for A's own writes](Transactions/08-one-order-own-writes.md) | what B takes of an own write of A and answers, one order with the phase role, what the role outlives, power cuts, the cut into three parts (r15 slice 4d-4g) | new |
| [9. The recovery over a write of A's own](Transactions/09-one-order-own-writes-recovery.md) | text only: how a successor decides an own slot of A, a seal as one cut of B (Q1), who keeps B's copy of a released slot (P3) |
| [10. The recovery of a mixed chain](Transactions/10-one-order-mixed-chain.md) | text only: how a successor decides an ordinary slot of another origin, the successor's view and one baseline, what a checkpoint of a chain with phase slots carries, and the steps of slice 5 |
| [11. A recovery that starts at a checkpoint](Transactions/11-start-at-a-checkpoint.md) | what such a checkpoint carries, who vouches for it, the images, what is refused and what is not built (r15 slice 5e) |
| [12. A checkpoint while A runs](Transactions/12-a-checkpoint-while-a-runs.md) | the history up to a slot of a living authority, the digest as a chain, who proves, what the format cannot hold, the steps to a trim, and a start inside an authority (r15 slice 6) |
| [13. What goes behind an agreed start](Transactions/13-what-goes-behind-a-start.md) | when old starts, old evidence of takeovers and the journals of authorities that are over go, and what a recovery reads of those (r15 slice 6e3) |
| [14. A start for a node that lacks it](Transactions/14-a-start-for-another-node.md) | how a node with a new disk or store gets the evidence of a takeover and a start, and where that ends (r15 slice 6e4) |
| [15. The memory below an agreed start](Transactions/15-memory-below-a-start.md) | what A's view and the memory roles forget, a contradiction, when a start is due, what still grows (r15 slice 6f) |
| [16. The takeover of a daemon](Transactions/16-the-takeover-of-a-daemon.md) | how the controller of a takeover ends an authority with transactions: B's memory in its journal, a lost A, the evidence at both nodes, the steps (r15 slice 7) |
| [17. The key](Transactions/17-the-key.md) | what `all_origin_transactions` turns on, brings and excludes, and which conditions fell away (r15 slice 8) |
| [18. One node away](Transactions/18-one-node-away.md) | A and B go on over starts of their own, what waits for all nodes, the recovery, the bound (r15) |
| [19. The disk of the lost node](Transactions/19-the-disk-of-the-lost-node.md) | the journals of the lost node as a file, for a second node that was started again: a cold start with transactions (r15) |
| [20. The trim in a daemon](Transactions/20-the-trim-in-a-daemon.md) | what the daemons survey, how much of the journals is left, what bounds the rest (r15) |
| [21. The command](Transactions/21-the-command.md) | `homelabfs transaction` at A: numbers that make asking again safe, one session for all, the answers (r15) |
| [22. The room of removed files](Transactions/22-removed-files.md) | files that end with their last name beside transactions: the authority, the IDs of new objects, the images of a start (r15) |
| [23. No end of the ledger](Transactions/23-no-end-of-the-ledger.md) | proposal: what ends a volume after 32,768 changes, and the five steps that lift it (r15) |
| [24. A snapshot set with transactions](Transactions/24-a-set-with-transactions.md) | built, off by default: the set takes an agreed start, and the volume goes back to it (or3) |

## Section map

Every heading of the old single file under its old anchor, so links to
`#anchor` of this file keep working; follow the link to the part.

- <a id="placement-and-the-unit-of-availability"></a>[Placement and the unit of availability](Transactions/01-placement-api-identity-ordering.md#placement-and-the-unit-of-availability)
- <a id="application-interface"></a>[Application interface](Transactions/01-placement-api-identity-ordering.md#application-interface)
- <a id="object-identity-directories-and-hard-link-lifetime"></a>[Object identity, directories and hard-link lifetime](Transactions/01-placement-api-identity-ordering.md#object-identity-directories-and-hard-link-lifetime)
- <a id="ordering-records-and-protection"></a>[Ordering, records and protection](Transactions/01-placement-api-identity-ordering.md#ordering-records-and-protection)
- <a id="state-transitions-and-visibility"></a>[State transitions and visibility](Transactions/02-transitions-recovery-durability.md#state-transitions-and-visibility)
- <a id="decision-recovery-and-fencing"></a>[Decision recovery and fencing](Transactions/02-transitions-recovery-durability.md#decision-recovery-and-fencing)
- <a id="durability-retention-and-snapshots"></a>[Durability, retention and snapshots](Transactions/02-transitions-recovery-durability.md#durability-retention-and-snapshots)
- <a id="failure-cases-and-verification-obligations"></a>[Failure cases and verification obligations](Transactions/02-transitions-recovery-durability.md#failure-cases-and-verification-obligations)
- <a id="byte-schemas-and-phase-rules-sn20-addendum"></a>[Byte schemas and phase rules (SN20 addendum)](Transactions/03-sn20-schemas-sn23-phases.md#byte-schemas-and-phase-rules-sn20-addendum)
  - <a id="record-to-kind-map"></a>[Record-to-kind map](Transactions/03-sn20-schemas-sn23-phases.md#record-to-kind-map)
  - <a id="the-phase-rule"></a>[The phase rule](Transactions/03-sn20-schemas-sn23-phases.md#the-phase-rule)
  - <a id="phase-names-gap-13"></a>[Phase names (Gap 13)](Transactions/03-sn20-schemas-sn23-phases.md#phase-names-gap-13)
  - <a id="engine-decision-gap-12"></a>[Engine decision (Gap 12)](Transactions/03-sn20-schemas-sn23-phases.md#engine-decision-gap-12)
  - <a id="anchor-retirement-gap-14"></a>[Anchor retirement (Gap 14)](Transactions/03-sn20-schemas-sn23-phases.md#anchor-retirement-gap-14)
  - <a id="mapping-to-origintransactionstla"></a>[Mapping to OriginTransactions.tla](Transactions/03-sn20-schemas-sn23-phases.md#mapping-to-origintransactionstla)
  - <a id="open-choices"></a>[Open choices](Transactions/03-sn20-schemas-sn23-phases.md#open-choices)
- <a id="phase-machine-sn23-addendum"></a>[Phase machine (SN23 addendum)](Transactions/03-sn20-schemas-sn23-phases.md#phase-machine-sn23-addendum)
