# Durable controlled view controller

> **What:** the durable controller of the frozen 9p bridge's client views:
> tickets, leases, recalls, participant fences and their protected ledger,
> with the reasons behind each rule from the zq3 runs. **When:** only when a
> task names internal/viewcontrol (the frozen 9p path, or its removal by d55);
> load only the part you need. **Parts:** 5, in the table below; every old
> section link lands in the section map at the end. This summary is not
> normative; the text below decides.

<!-- kept text below, unchanged (task v55) -->

> **Frozen since 2026-12-17:** the guest path is now [local NFS](../../docs/NFS-guest-path.md). This code stays
> unchanged as the way back and is removed after the NFS gate has passed (task `d55`).

`viewcontrol.Controller` implements bridge1.1 `ViewProtocolProvider`, `Views`,
`controlledvalidation.Admission` and the mandatory native service admission
boundary for an explicitly signed disposable local profile. It runs actual local
service/journal/claim ledgers. It grants no normal3 publication, partner receipt,
installed MM/PTE/TLB proof, daemon or mount activation.

Construction requires a real `fsservice.Service` with immutable
`RequireControlledViews: true`, one or more real `controlledvalidation.Provider`
instances over that exact service, operator/host/guest signatures over the full
inventory/bounds/baseline, and every method of the external `Facts` interface.
`Bounds.Sources` must be at least `MinSources(domains) = 2*domains + 4`.
Construction refuses a lower value with a named `fsapi.Invalid` error;
`source_floor.go` derives the floor from `sourceCapacity`. Admissions outside
a recall prune cuts that no lease or recall event pins (`source_pruning.go`).
Each domain's origin_journal must identify the actual admitted local journal
incarnation. Missing native/platform/source continuity facts refuse construction
or keep operations blocked. A new controller never resets a bridge endpoint:
there is still no host bridge transport restore API. Component ledger reopen
requires exact full-ledger continuity/positive exclusion; existing bridge objects
continue to point at their closed controller.

<!-- end of kept text -->

## Parts

Split on 2026-12-22 (task v55) from this file at commit `6540ad9d`. The parts
hold the rest of the old text unchanged except rebased links; `python3
tools/docs/split_doc.py verify internal/viewcontrol/README.md` proves it. Line
numbers cited elsewhere refer to the old single file: find them in the last
column.

| Part | Sections | Old lines |
|---|---|---|
| [1. Ticket families, ledger, cut store and sources](README/01-tickets-ledger-sources.md) | ticket families; the private ledger and per-domain fences; retained cut store (c45); source capture; acquisition and admission | 27-94 |
| [2. Recall scope, observation leases and view advance](README/02-recall-scope-observations-advance.md) | recall scope (784); unstopped observer fence (w35); scoped expected-target recalls (e84, wf4); recall-free observation release (je4); guest-requested view advance (xf4); own observation leases (vj4); read-only OPEN (z94) | 95-395 |
| [3. Reservations, polls and ACKs, bounds and recycling](README/03-reservations-acks-recycling.md) | dirty reservations, freeze and drain; STOPPED and unadopted exclusion; VIEW_POLL and VIEW_ACK answers; signed bounds; identity recycling (q64, f84); legacy and live family modes (uv4, vv4) | 396-633 |
| [4. Stalled recall participants and fenced sessions](README/04-stalled-participants-fences.md) | stalled recall participants (0a4): when, who, effect, runtime Facts, early DRAINED, permanence; retiring a fenced session (fh4); downgrade; limits | 634-840 |
| [5. Recall diagnostics, tests and source capacity](README/05-diagnostics-tests-source-capacity.md) | recall history (ce4); BLOCKED reasons (2h4); what the tests use and do not prove; Source capacity and pressure refinement, with shared lease holders (q84) | 841-955 |

## Section map

Every heading of the old single file under its old anchor, so links to
`#anchor` of this file keep working; follow the link to the part.

- <a id="source-capacity-and-pressure-refinement"></a>[Source capacity and pressure refinement](README/05-diagnostics-tests-source-capacity.md#source-capacity-and-pressure-refinement)
