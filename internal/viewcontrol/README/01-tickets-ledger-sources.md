# Durable controlled view controller, part 1 of 5: Ticket families, ledger, cut store and sources

> **What:** part 1 of 5 of [Durable controlled view controller](../README.md),
> lines 27-94 of the old single file, moved unchanged except rebased links
> (task v55). **When:** for ticket numbering, what the ledger retains, its
> schemas and fences, how a source cut is captured and what a permit rechecks.
> **Sections:** ticket families; the private ledger and per-domain fences;
> retained cut store (c45); source capture; acquisition and admission. This
> summary is not normative; the text below decides.

<!-- moved text below, unchanged except rebased links (task v55) -->
The separately signed acquisition and control Ticket families are aligned with
Domains in `Enrollment.TicketFamilies`. Each full original Credentials/context
has independent monotone counters/floors in each lane. ACQUIRE/RESERVE/RENEW use
Acquisition; FREEZE/RELEASE use Control. QUERY/CANCEL address the original family;
RETIRE closes that family's exact terminal reply ids. RENEW still travels the
existing control transport lane but cannot spend preowned freeze/close capacity.
Pre-admission refusal retains an uncertain original number/request at the caller;
it is retried or resolved under that exact identity, never skipped or reused.

The controller's exclusive private bbolt ledger retains complete original
admissions, immutable initial replies, separately protected current/cancellation
outcomes, lease versions, actual sealed source snapshots, reservations and
frozen calls, events/ack digests/manifests and permanent floors. Query may grant a
previously pending acquisition without changing its original PENDING replay.
Revoked grants never regain host authority when their old reply is replayed.
The physical fence is kept **per domain**, exactly as the guest kernel keeps it
per mount: every domain starts at fence 1, and a recall advances the fence of
each domain that received its events once all exact REOPENED acknowledgements
are in. A domain outside that recall keeps its fence, so a mount that joins
after another mount's recall is still issued fence 1 (zq3-r6 R6-1: one
controller-wide fence stamped 2 there and the guest refused the mount with
EKEYREJECTED). Leases, the unadopted-exclusion statement's old fence and the
physical observation checks all use the acknowledging domain's own fence. The
ledger records this as schema `LedgerSchema` (4 since task c45, 2 before);
an older ledger with one controller-wide `Fence` is refused on reopen
(Permission), never migrated, because its fence cannot be split per domain.
A ledger holding a fenced session (task 0a4, below) is schema
`LedgerSchemaFenced` (5 since c45, 3 before).

Retained cut store (task c45, `cut_store.go`,
[docs/lab/C45-retained-cut-store.md](../../../docs/lab/C45-retained-cut-store.md)).
Each retained source cut is stored once, under its `sourceKey`, in the nested
`cuts` bucket. The ledger value names each cut in `Cuts` (key plus `cutRef`:
journal, through, visibility, applied and state length; the key fixes the
state hash), so a save rewrites kilobytes, not every retained payload. A
save writes new cuts, deletes dropped ones and writes the value in one bbolt
transaction (failpoint `cuts-staged` sits between the cut writes and the
value); reopen refuses a missing, extra or mismatching cut (Stale) and every
pre-c45 ledger (schemas 2 and 3, Permission); `LedgerBytes` bounds the value
plus every stored cut; the restart digest covers the cuts through the
references, and `SuspendRestart` also compares the stored cuts byte for
byte. Per-lineage
revision high-water survives compaction, preventing content-id reuse even when a
released unchanged cut is reacquired in the same physical fence.

Every source capture flushes/reverifies actual complete original journal frames on
the serialized service worker (incrementally since te4: verified bytes are
rehashed, only appended frames decoded, any change reruns full verification), and captures complete canonical catalog plus exact
payload bytes. It binds stream epoch/incarnation/tail frame hash, actual installed
storage position, signed enrollment/policy/source identity and serving generation.
A journal tail may contain structural/lifetime records: it is never inferred to
be a mutation applied to the store. Source proof cannot be supplied by a caller
hash or normal-shaped certificate. A supplied acquire target is an expectation;
a stale/pruned expectation drives a bounded stopped install and then BLOCKED for
that old expectation. A fresh request uses the installed current cut. Returned
lease targets always pass the actual source verifier. READ/GETATTR preserve atime
and source cut, so parked fetch/acquire retries cannot create their own cut loop.

Acquisition and ordinary observation/mutation admission run outside shared
execution locks. Contention returns promptly. A fully acquired permit rechecks
its exact source cut on the worker immediately before planning/apply, including
recovery and native lock retries. Same-domain dirty pages are not excluded from
conflicts (see "Own observation leases" below for the one same-context
exemption). PAGE aliases use physical home/allocation/range; DOMAIN/metadata/EOF/
namespace dependencies conservatively recall all affected enrolled observations.
Compatible disjoint page grants preserve all existing provenance. Optional
fresh admissions cannot spend preowned freeze/release/permanent-identity credit.

