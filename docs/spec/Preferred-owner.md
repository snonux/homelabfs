# Periodic preferred ownership and cooperative handoff

> **What:** periodic preferred ownership and cooperative handoff: measurement,
> decision rule, the resumable transition, and the SN14 placement wire
> addendum. **When:** before touching internal/placement or the handoff path.
> **Parts:** 2, in the table below; every old section link lands in the
> section map at the end. This summary is not normative; the text below
> decides.

<!-- kept text below, unchanged (task v55) -->

> **2026-12-17:** the guest path is now [local NFS](../NFS-guest-path.md). Where this
> document speaks of a guest 9p mount or cache, the
> [cache domain rule](../NFS-guest-path.md#cache-domain-rule) applies instead.


Status: `kz3` specification, 2026-10-31. **Not wired:** counters, policy,
export/import and the handoff controller exist as Go and sim code only (SN15,
SN16 and SN17 addenda). The separate
[bounded model](../../spec/tla/PreferredOwner-results.md) has its own finite
scope. The [9p credential/trust design](../lab/Retained-9p-authorization.md) was
selected separately on 2026-10-31. This specification provides no kernel cache
mechanism, installation/publication authority or change to the narrow
[approved native fence policy](Takeover.md#approved-isolated-fence-policy-native-vm-stop-v1).
The numbers, the wire encodings and the names D9/D10 are pinned in the
[SN14 addendum](#placement-wire-numbers-and-d9d10-sn14-addendum) (spec only,
2026-12-13).

The preferred owner A orders and projects the complete committed state in RAM.
Every admitted normal origin O can read/write every volume subject to installed
authority, permissions and readiness. For remote O, M=A supplies the memory copy;
for O=A, M is a distinct configured B. The durable fragment remains at O.
Preference changes locality, never the right to originate operations.

<!-- end of kept text -->

Wired since, off by default: the request counters at frontend admission
([W6 wiring](Preferred-owner-W6-wiring.md), task q15), the summary exchange,
the collector and the policy as a proposal nobody acts on. The transfer path
and the handoff controller are still not wired.

## Parts

Split on 2026-12-17 (task v55) from this file at commit `ef4ac25b`. The parts
hold the rest of the old text unchanged except rebased links; `python3
tools/docs/split_doc.py verify docs/spec/Preferred-owner.md` proves it. Line
numbers cited elsewhere refer to the old single file: find them in the last
column.

| Part | Sections | Old lines |
|---|---|---|
| [1. Measurement, decision rule and handoff](Preferred-owner/01-measurement-decision-handoff.md) | Original request measurement; Decision rule and limits; One resumable cooperative transition per closure; Verification boundary | 26-220 |
| [2. SN14: placement wire, numbers and D9/D10](Preferred-owner/02-sn14-placement-wire.md) | D9 and D10; Numbers; Verified continuous counters; Summary, collector and round; Control-root attempt record; Transfer messages; Verification boundary of this addendum; Sequencer view export and import (SN16 addendum); Handoff controller and sim (SN17 addendum) | 221-680 |

## Section map

Every heading of the old single file under its old anchor, so links to
`#anchor` of this file keep working; follow the link to the part.

- <a id="original-request-measurement"></a>[Original request measurement](Preferred-owner/01-measurement-decision-handoff.md#original-request-measurement)
- <a id="decision-rule-and-limits"></a>[Decision rule and limits](Preferred-owner/01-measurement-decision-handoff.md#decision-rule-and-limits)
- <a id="one-resumable-cooperative-transition-per-closure"></a>[One resumable cooperative transition per closure](Preferred-owner/01-measurement-decision-handoff.md#one-resumable-cooperative-transition-per-closure)
- <a id="verification-boundary"></a>[Verification boundary](Preferred-owner/01-measurement-decision-handoff.md#verification-boundary)
- <a id="placement-wire-numbers-and-d9d10-sn14-addendum"></a>[Placement wire, numbers and D9/D10 (SN14 addendum)](Preferred-owner/02-sn14-placement-wire.md#placement-wire-numbers-and-d9d10-sn14-addendum)
  - <a id="d9-and-d10"></a>[D9 and D10](Preferred-owner/02-sn14-placement-wire.md#d9-and-d10)
  - <a id="numbers"></a>[Numbers](Preferred-owner/02-sn14-placement-wire.md#numbers)
  - <a id="verified-continuous-counters"></a>[Verified continuous counters](Preferred-owner/02-sn14-placement-wire.md#verified-continuous-counters)
  - <a id="summary-collector-and-round"></a>[Summary, collector and round](Preferred-owner/02-sn14-placement-wire.md#summary-collector-and-round)
  - <a id="control-root-attempt-record"></a>[Control-root attempt record](Preferred-owner/02-sn14-placement-wire.md#control-root-attempt-record)
  - <a id="transfer-messages"></a>[Transfer messages](Preferred-owner/02-sn14-placement-wire.md#transfer-messages)
  - <a id="verification-boundary-of-this-addendum"></a>[Verification boundary of this addendum](Preferred-owner/02-sn14-placement-wire.md#verification-boundary-of-this-addendum)
  - <a id="sequencer-view-export-and-import-sn16-addendum"></a>[Sequencer view export and import (SN16 addendum)](Preferred-owner/02-sn14-placement-wire.md#sequencer-view-export-and-import-sn16-addendum)
  - <a id="handoff-controller-and-sim-sn17-addendum"></a>[Handoff controller and sim (SN17 addendum)](Preferred-owner/02-sn14-placement-wire.md#handoff-controller-and-sim-sn17-addendum)
