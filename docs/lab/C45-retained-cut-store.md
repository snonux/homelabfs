# Retained cut store (task c45)

> **History since 2026-12-17:** the guest path is now [local NFS](../NFS-guest-path.md).
> 9p, the custom kernel and zq3 are frozen. Start no new work from this document.
> Task `d55` removed the code from `main`; find it at the tag `last-9p`.


Status: implemented 2026-12-17 in a cloud container (`uname -n`: `vm`,
4 CPUs, 15 GiB, root on ext4 mounted `nobarrier`). Two commits: the cut store
(`internal/viewcontrol`, and the Facts reader in
`internal/controlledruntime`), then the timing fields
(`internal/guestbridge`, `internal/controlledruntime`, the recall history in
`internal/viewcontrol`), then the review-round-1 fixes. The separate
DURABILITY review of the cut store PASSED (2026-12-17); the code review is
in round 2. **No lab use** until a new candidate is built. **Every time in this note is a cloud-container rig
time, not a lab time.**

Inputs: b45 Part A ([T5-speed-profile.md](T5-speed-profile.md), the
profile, the proposed fix and the restart binding) and Part B
([T5-lab-timing.md](T5-lab-timing.md), the timing fields).

## Short answer

- Each retained source cut is now stored **once**, as its own bbolt value
  under its `sourceKey`, in a nested `cuts` bucket. The ledger value
  (`state`) names each cut by key with its metadata (`Cuts`), and no
  longer carries any cut's payload. A save writes kilobytes, plus each new
  cut once.
- The new cut, the deletion of a dropped cut and the ledger value that
  names exactly the remaining cuts are written in **one bbolt transaction**.
  The number of saves, their order and their failpoints are unchanged; one
  failpoint is added inside the transaction (`cuts-staged`).
- `LedgerBytes` still bounds the ledger **with** its cuts: the value plus
  every stored cut value. That count is never smaller than the pre-c45
  value with the cuts inline.
- `LedgerSchema` goes from 2 to 4 (`LedgerSchemaFenced` from 3 to 5). A
  pre-c45 ledger is **refused** with `Permission`, not migrated. A pre-c45
  binary refuses a c45 ledger in turn.
- The restart digest covers the cuts: the ledger value binds every field of
  every cut (key plus reference), and `SuspendRestart` also compares the
  stored cuts byte for byte.
- Figures (cloud container, **not a lab time**), `TestT5SpeedProfile`,
  16 pages, same host, same session: see "Before and after" below.
- Part B's timing fields, with the additions from task e45's trace
  ([Recall-phase-trace.md](Recall-phase-trace.md): save
  split, publication and read-out, probes per Prepare, retries, cell
  arrival and guest cell number, both receive times), are added to the
  recall history and to OBSERVE as additive, omitted-while-zero
  diagnostics, in a second commit.

## Design

### Layout

`viewcontrol-v1.db`, bucket `homelabfs-private-viewcontrol/1` (unchanged):

| Key | Value |
|---|---|
| `state` | the ledger JSON. Since c45 it has no `Sources`; it has `Cuts`: `{sourceKey: {Journal, Through, Visibility, Applied, StateBytes}}` |
| bucket `cuts` | one value per retained cut: `sourceKey` → the cut's JSON (`fsservice.ControlledViewSource`, the same encoding the ledger used inline) |

`sourceKey` is `digest(Through) + hash(State)` (unchanged), so the key fixes
`Through` and the payload's SHA-256. The reference fixes every other field
(`Journal`, `Visibility`, `Applied`) and the payload length. Key plus
reference therefore fix every field of a cut.

In memory nothing changes for the controller's logic: `ledger.Sources` is
still the map of retained cuts. It is tagged `json:"-"`, and
`encodeLedger` derives `Cuts` from it whenever the ledger is encoded
(`rawState`, `save`, the Facts calls). `Controller.stored` records which
cuts are committed and their stored lengths.

### Save

`save()` (`controller.go`) now:

1. encodes the ledger value (`rawState`, small);
2. `pendingCuts`: encodes each retained cut that is **not** stored yet
   (once; a stored cut is immutable because its key fixes its content),
   lists the stored cuts the state no longer retains, and counts the value
   plus every retained cut's stored length;
3. refuses `NoSpace` if that count exceeds `LedgerBytes` (poisoning the
   controller, as before; nothing is written);
4. in **one** `db.Update`: puts the new cuts, deletes the dropped cuts,
   runs failpoint `cuts-staged` (only when a cut changed), puts the ledger
   value;
5. after the commit records the change in `stored`, then runs
   `state-protected` as before.

The saves themselves (where `save()` is called, how often, in what order,
before which reply) are unchanged. No save is merged or skipped.

### Load

`loadLedger` decodes the value, checks `Version`, schema and enrollment hash
(`Permission` otherwise, before any cut is read), then `loadCuts`:

- the `cuts` bucket must exist, and the value must have `Cuts`;
- every stored cut must be named in `Cuts`, decode, be at most
  `SourceBytes`, match its key (`sourceKey`) and its reference (`refOf`);
- every name in `Cuts` must be stored;

any failure is `Stale`. Then the value plus all stored cut bytes must fit
`LedgerBytes` (`NoSpace`). `validateLedger` re-checks the key binding as
before.

### Other readers

| Reader | Change |
|---|---|
| `restart.go` `SuspendRestart` | compares `rawState()` with the stored value (unchanged) **and** every stored cut with the in-memory cut, byte for byte (`storedCutsMatch`), and the key sets |
| `restart.go` `CheckCut` / `Restart.digest` | unchanged code; the digest is `hash(value)`, and the value now binds every cut field (see the durability argument) |
| `controller.go` `RestoreCurrentSources` | unchanged: it reads `state.Sources`, which `loadCuts` filled from the bucket; a replaced cut must be `sameSource` as before, so its key, reference and stored bytes stay valid |
| `recall.go` `ValidateDrain`, `CheckFrozenBinding`, `CheckEarmarkClosure`; `view_processes.go` | unchanged code; they decode the `state` value, which is now small. None reads `Sources` |
| `evidence.go` `LedgerEvidence` | `Bytes` is the value plus every stored cut (what `LedgerBytes` bounds, the pre-c45 meaning); `Matches` also requires the stored cut set to equal the retained one; `Digest` is still the hash `SuspendRestart` compares |
| `facts_sources.go` `VerifyRetainedSources` | reads `Cuts` from the JSON it is given and requires the controller's own cuts (from the context, as before) to have exactly those keys and references; then verifies each cut with the service (`VerifyControlledSource`, which hashes the payload against its live seal), as before |
| `controlledruntime/facts.go` `Facts.ledger`, `CheckRecovery` | `factsLedger.Sources` became `Cuts` (only its count is read: an initial ledger must have none) |
| `rawState()` callers (`receipt_source.go`, `terminal.go`, `admission.go`, the `CheckPhysical` callers) | unchanged code; the JSON they pass is the small value |

**How the cuts cross the Facts interface** (b45 review round 2): `Facts`
still gets only a `json.RawMessage` and no bbolt handle. The cuts do not
cross it as bytes. They cross as before through the private context that
`factsContext` attaches (`retainedSources`: the locked controller's own cut
map, which exported JSON cannot create), and the JSON now carries their
keys and references, which `VerifyRetainedSources` matches against that map.
So `Facts` still checks "all retained sources, in exact agreement with the
complete ledger", without decoding megabytes per call.

### Tests that read the bbolt `state` value

`reply_paths_test.go` (recall events), `domain_fence_test.go` (rewrites a
schema-1 value; still refused with `Permission`), `release_crash_test.go`
(compares raw values), `family_retirement_helpers_test.go` (raw value) and
`controlledruntime/family_ledger_test.go` (family rows) read fields other
than `Sources` and pass unchanged. `controller_test.go`'s primitive Facts
counted `Sources` in an initial ledger; it now counts `Cuts`.
`recycling_helpers_test.go`'s peak ledger size now uses `countedBytes`
(value plus cuts), so its `LedgerBytes` check is as strict as before.

## Durability argument

Each condition from the task, how it holds, and the test that proves it.
"Rig" is the package's real-controller test rig (real bbolt file, real
service, real providers and bridges).

1. **Crash at each failpoint between writing a retained copy and its
   reference.** The copy and the reference are in the same bbolt
   transaction. bbolt commits it atomically (data pages fsynced, then the
   meta page), so there is no crash point between them in the product;
   the only in-transaction point is `cuts-staged`, after the cut writes
   and before the value.
   - `TestCutStoreCrashBeforeLedgerValue`: crash at `cuts-staged` (the
     failpoint returns an error, the transaction rolls back). The disk keeps
     the old value byte for byte and exactly the old cuts; the new cut is
     not stored; the reopened controller loads every protected cut.
   - `TestCutStoreCrashAfterCommit`: crash at `state-protected` (after the
     commit, before the reply). The new cut and its reference are both
     durable, the pruned cuts and their references both gone; reopen
     loads the new cut.
   - `TestCutStoreFileRollback`: the whole ledger file is restored to
     its state before a cut-changing save (a commit that never reached the
     disk); the old value and old cuts reopen together.
   - `TestCutStoreEverySaveCommitsCutsWithTheirReferences`: across 12 real
     mutations, the disk is checked right after **every** committed save:
     the value names exactly the stored cuts, each matching its key and
     reference, and the value holds no payload. A save that changes no cut
     stages none.
2. **Delete a copy only when nothing refers to it.** A cut is deleted only
   by the save whose value no longer names it, in the same transaction. The
   decision which cuts to retain is unchanged (`pruneSources`,
   `dropUnpinnedSources`, both outside a recall or for unpinned cuts only).
   - `TestCutStorePruneOnlyDeletesWithReference`: a prune that crashes at
     `cuts-staged` keeps the cut and its reference; the reopened ledger is
     consistent.
   - The per-save check of condition 1 also shows that no stored cut
     outlives its reference and no reference outlives its cut.
3. **An old-schema ledger is migrated or refused cleanly, never misread.**
   Refused: the safest default (recorded below).
   - `TestCutStoreRefusesPreC45Ledger`: a value in the pre-c45 layout
     (cuts inline in `Sources`, no `Cuts`) at schema 2, at schema 3, and at
     schema 2 beside a `cuts` bucket: each is refused with `Permission`
     before any cut is read.
   - `TestCutStoreRefusesDamagedCuts`: a schema-4 ledger with the `cuts`
     bucket missing, a cut missing, an unreferenced cut, a cut whose payload
     changed, or a cut whose metadata changed: each is refused with
     `Stale`.
   - The other direction: a pre-c45 binary accepts only schemas 2 and 3, so
     it refuses schema 4 and 5 ledgers instead of reading a value without
     `Sources`.
   - The existing `TestLedgerSchemaOneRefusedOnReopen`
     (`domain_fence_test.go`, a schema-1 value) still refuses with
     `Permission`.
4. **Accounting and bounds unchanged.** `LedgerBytes` bounds the value plus
   every stored cut value, at save and at load; the signed floor
   (`validBounds`, `3 × SourceBytes × Sources`) is unchanged.
   - `TestCutStoreCountsCutsAgainstLedgerBytes`: the counted bytes equal
     the stored value plus every stored cut, and are never below the
     pre-c45 value with the same cuts inline; a save whose value alone would
     fit but whose value plus cuts would not is refused with `NoSpace`,
     poisons the controller and writes nothing.
   - The existing lifetime-bound tests (`recycling_helpers_test.go` peaks)
     check the peak counted bytes against `LedgerBytes`.
5. **Before and after figures for 64 KiB and 4 MiB from the same rig.**
   Below.
6. **The nobarrier-fsync caveat.** Kept, below.

**Restart binding** (b45 Part A review):

- `Restart.digest = hash(value)`. The value names every cut by key
  (`Through` and payload hash) and reference (all other fields and the
  payload length), so `hash(value)` changes when any retained cut changes,
  appears or disappears. `loadCuts` guarantees the reopened controller's
  in-memory cuts are exactly the stored ones (key and reference checked);
  the reopened controller's `rawState()`, which `CheckRecovery` passes to
  `CheckCut`, is derived from them.
- `SuspendRestart` compares the stored value with `rawState()` (unchanged)
  and, new, the stored cuts with the in-memory cuts byte for byte and by
  key set, so the digest it hands out names exactly what Reopen will load.
- `TestRestartDigestCoversCuts`: `CheckCut` accepts the exact suspended
  value and refuses one whose cut differs in `Applied`, `Through`,
  `Visibility`, `Journal` or payload, or that has a cut removed or added.
- `TestRestartRefusesAlteredStoredCut`: after `SuspendRestart`, with
  recovery granted for exactly the suspended digest and current source
  restoration on (as `Restart.Reopen` does): the unaltered ledger reopens;
  a stored cut altered alone is refused on load; a cut altered together
  with its reference passes loading but is refused by the restart, and
  `CheckCut` refuses the altered value.
- `TestSuspendRestartComparesStoredCuts`: a cut changed in memory without
  changing its key or reference (so the value still matches) makes
  `SuspendRestart` refuse.

**Mutants** (each applied alone, the c45 tests run, then reverted; all
killed):

| Mutant | Killed by |
|---|---|
| M1 cuts committed in a separate transaction before the value | EverySave…, CrashBeforeLedgerValue, PruneOnly… |
| M2 dropped cuts never deleted | CountsCuts…, EverySave…, CrashBeforeLedgerValue, CrashAfterCommit |
| M3 load skips the reference check | RefusesDamagedCuts/metadata changed |
| M4 reference omits `Applied` | RefusesDamagedCuts/metadata changed, RestartDigestCoversCuts |
| M5 count only the ledger value | CountsCutsAgainstLedgerBytes |
| M6 `SuspendRestart` skips the stored cut compare | SuspendRestartComparesStoredCuts |
| M7 schema not bumped | RefusesPreC45Ledger |
| M8 load ignores unreferenced cuts | RefusesDamagedCuts/unreferenced cut |

**Durability review (PASS) notes, folded in.** The separate durability
review (`REVIEW-c45.md` on `claude/review-c45-durability-9f3rj3`) found
all eight conditions met and four mutants that survived only for lack of
a test; each is now killed:

| Reviewer mutant | Now killed by |
|---|---|
| X7 reopen bounds only the value, not value + cuts | `TestCutStoreReopenCountsCutsAgainstLedgerBytes` (value padded to fit alone, value + cuts one byte over: `NoSpace`) |
| X11 runtime `CheckRecovery` ignores `Cuts` | `TestRecoveryRefusesRetainedCuts` (controlledruntime; the empty-ledger condition is now `factsLedger.initialEmpty`) |
| X6 `LedgerEvidence.Matches` ignores the cut set | `TestLedgerEvidenceMatchesCoversCutLengths`, `TestSuspendRestartRefusesExtraStoredCut` |
| X16 `storedCutsMatch` skips the count | `TestSuspendRestartRefusesExtraStoredCut` (an extra stored cut at SUSPEND: `Stale`) |

Also from its notes: `TestRestartRefusesAlteredStoredCut` now requires
`Stale` for a cut changed alone (`loadCuts`) and `Unavailable` for a cut
changed with its reference (the recovery hash; `CheckCut` itself is
asserted separately), and `TestCutStoreRefusesDamagedCuts` gains a
same-length byte flip of `State`, which only the key binding catches (X2,
equivalent because `validateLedger` re-checks the key).

## Schema: refusal, not migration

`LedgerSchema` 2 → 4 and `LedgerSchemaFenced` 3 → 5 (3 was taken by the
fenced pre-c45 layout, so the new pair skips it). `ValidLedgerSchema` and
the runtime Facts use the constants, so both accept only 4 (no fence) and
5 (fence).

Decision (Paul's rule of 2026-12-15, safest default, recorded): **refuse,
do not migrate.** A migration would rewrite the protected ledger and its
cuts on open, a new write path with its own crash points, for ledgers that
only disposable lab volumes hold; those enroll fresh with each candidate.
The existing rule for older layouts (`loadLedger`, schema 1) is the same.
The refusal is `fsapi.Permission`, before any cut is read, so a pre-c45
ledger is never half-read as a c45 one.

## Timing fields (Part B)

All are diagnostics: outside the protected ledger, in no reply or receipt,
read by no decision. All are omitted while zero (except the row indexes),
and they are in their own OBSERVE section, `controller.recall_timings`
(see "Two sections" below), so a consumer that does not know them sees the
old recall records, plus one `seq` field per record.

| Where | Field | Meaning |
|---|---|---|
| `recall_timings` entry, `acks` row (`ack`: index of the record's ACK row) | `save_us` | the ACK's own ledger save (the whole `save()` call) |
| | `save_encode_us` | of that save: encoding the ledger value and working out the cut changes |
| | `save_write_us` | of that save: bbolt writing the dirty pages and the meta page, with both fdatasyncs (bbolt `TxStats` write time); the rest of `save_us` is building the transaction |
| | `save_bytes` | of that save: the ledger value plus every cut it put |
| | `arrive_us` | the transport stored the first chunk of the native cell that carried the accepted ACK (`Transport.Write`, `allocateCell`) |
| | `accept_us` | the transport accepted the complete cell and queued its job (`acceptCell`) |
| | `start_us` | the lane worker first began the job (`runJob`, before `beginJob`'s commit) |
| | `retries` | executions re-run after the first (`WouldBlock` and the other retried classes) |
| | `cell`, `poll_index` | a mapped (minor 4) cell's guest cell number and VIEW_WAIT repost index |
| | `recv_us` | `Service.Execute` entered for the execution that accepted the ACK: the "bridge receive time before Prepare" |
| | `prepare_us` | the verification `Prepare` of that execution |
| | `probe` | `PROBE` or `REUSE`: whether `refreshFor` probed the guest or reused the observation for the ACK's own admission |
| | `probes` | guest phase probes that `Prepare` ran (a queued refresh that found a newer observation runs none) |
| | `refresh_wait_us` | time that `Prepare` waited for the admission's refresh lock (behind another request's probe) |
| | `probe_at_us`, `probe_us` | the probe's start (offset from the recall start) and duration (the whole `Refresh` call, a wait for an in-flight probe included) |
| | `published_us` | the transport published the response (`publishResponse`) |
| | `read_us` | the reader (the exporter) covered the response's last unread byte (`coverLocked`) |
| `recall_timings` entry, `phases` row (`phase`: index of the record's phase row) | `save_us`, `save_encode_us`, `save_write_us`, `save_bytes` | the advance save that entered the phase, split as for an ACK |
| `recall_timings` entry | `polls`, `polls_dropped` | when each participant's VIEW_POLL first took each event (domain, phase, sequence, `at_us`); at most 32 rows |
| OBSERVE, admission | `probes`, `probe_us` | phase probes the admission ran since it was constructed (the OBSERVE's own included) and their total time |

How they are carried: `guestbridge.RequestTiming` is created per native
cell when its first chunk arrives (`allocateCell`), filled by the transport
(accept, guest cell), the lane worker (start, attempts; it puts the timing
in the execution's context), `Service.Execute` (receipt; a request without a
transport gets a fresh timing there), `checkExecution` (Prepare),
`Producer.refreshFor` (probe decision) and `Admission.refreshSince` (probe
count, refresh-lock wait), and copied by the controller into the ACK row
(`recordAck`). Publication and read-out happen after the ACK is recorded:
the transport stores them atomically in the same `RequestTiming`, which the
row keeps, and the timings section resolves them each time it is copied
(OBSERVE). Every request time is counted back in real time from the
acceptance, so it is recorded only on the real controller clock (models
that set `Config.Clock` get the durations and counts only). A BLOCKED
ACK's row carries the timing of its accepting resend (a new cell). The
transport times exist only for a transport cell: a direct
`Service.Execute` has no `arrive_us`, `accept_us`, `start_us`,
`published_us` or `read_us`. A restored cell (bridge restart) has no
timing. The arrival and guest cell number are recorded for the cells that
carried an accepted ACK, the cells the recall latency is made of; other
native cells are not recorded (no new ring).

`save_write_us` is the bbolt write time, so it does not separate the page
writes from their fdatasyncs; on the lab disk the fdatasyncs are most of
it. Splitting them would need instrumenting bbolt.

The guest kernel timestamps of event arrival and ACK send (optional in the
task) are not added: they need a guest patch and a new kernel build.

**Format pins checked:** no golden file covers the recall history or the
admission evidence. `tools/lab/retained9p/test_correlate.py` builds a
history and an admission fixture by hand and reads keys by name; the
bootstrap gate ignores the history (`bootstrap.py`: "diagnostics; the gate
ignores it"). `controlledruntime/lifecycle_evidence_test.go` builds rows by
field name. No pin needed an update for the timing fields. One encoding pin
did change, for the ledger, not for timing: `TestLegacyEnrollmentByteIdentical`
pins `legacyLedgerHash`, the hash of a fixed legacy-mode ledger's protected
encoding. It now hashes `encodeLedger` (the value `save` writes) and its
value changed on purpose: the encoding differs only in `"Sources":{}` →
`"Cuts":{}` and `"Schema":2` → `"Schema":4` (checked by re-encoding the
fixture on main and on this change).

### Two sections and their bounds (review round 1, B1)

The first version of this commit put the timing fields into the recall
records. With every field set a DOMAIN record grew about 3x (1.3 → 3.8 KB),
so the records section, bounded at `RecallEvidenceBytes` (32 KiB), kept
only about 8 DOMAIN or 3 three-domain recalls. That broke two readers:
d45, which needs timings from many recalls, and `correlate.py`'s
`new_recalls` gate, which refuses a case when the retained OBSERVE lacks
any recall since the baseline OBSERVE plus the anchor record (a T1 with 8
DOMAIN recalls in the case needs 9 records). The fix is the reviewer's
option (b):

- **Records** (`controller.recalls`, `History`, `RecallEvidenceBytes`
  unchanged): the pre-c45 shape (phases with `at_us`/`issue_us`, ACKs
  with `at_us`/`blocked`/`blocked_us`/`check_us`, fenced) plus one new
  field, `seq`: the record's start number in this controller (1 for the
  first recall; `total` is the newest one's), so a gap is visible without
  arithmetic. `TestRecallRecordsKeepPreC45Capacity` fills the ring with
  every field set and requires at least as many records as the pre-c45
  encoding kept: 20 DOMAIN, 13 two-domain and 10 three-domain records, the
  same as before (the `seq` fits in the slack). The correlator's anchor
  has the same headroom as before c45.
- **Timings** (`controller.recall_timings`, `Controller.Timings`): one
  entry per ring record, named by `id` and `seq`, with compact rows that
  point at the record's phase and ACK rows by index, and the polls. Its own
  bound is `RecallTimingBytes` (64 KiB), the newest entries, oldest first, with its
  own `omitted` count and `oldest_seq` (the seq of its oldest entry, 0 when
  it holds none). At 3 domains with every field set an entry is about
  7.9 KB, so 64 KiB holds the newest 8 three-domain recalls
  (`TestRecallTimingsFitTheirBound`). d45 reads at most that many recalls'
  timings per OBSERVE; the records section still names every recall.
- **The whole outcome stays within `lifecycleOutcomeBytes` (124 KiB).**
  `attachTimings` encodes the complete OBSERVE reply (or the RESTART view)
  without the timings section, then asks the controller for at most what
  is left (`lifecycleOutcomeBytes` minus that size and the key), capped at
  64 KiB. A reply that is already near the bound gets a smaller section or
  none; the section never makes an OBSERVE oversized or a RESTART
  `EFFECT_UNREPORTABLE`. `TestAttachTimingsKeepsOutcomeBound` pads the
  other sections up to and past the bound and checks this; the lifecycle
  test checks the section through a real OBSERVE reply.
- **Correlator and bootstrap:** both read the records by key and ignore
  unknown keys. `test_correlate.py` gains a case with `seq` on every record
  and a full `recall_timings` section that correlates and releases
  unchanged; `test_correlate` and `test_bootstrap` pass (174 tests).

The in-memory ring is unchanged: at most 64 records, about 1.2 MiB with
every field set.

## Before and after

**Cloud container, not a lab time.** `TestT5SpeedProfile`, 16 pages,
`HFS_T5_PROFILE=1 HFS_T5_PAGES=16 HFS_T5_PAYLOAD=65536|4194304`, same host
(`vm`, 4 CPUs), same session, 2026-12-17. "Before" is origin/main
(`6edf34b`) in a second worktree, "after" is the cut-store commit alone.
Both test binaries were built first and run interleaved (before, after,
per size, two rounds) on an otherwise idle container. The before figures
are slower than b45's (980 and 115 ms per page) on a different, noisier
host, which is why both sides were measured here.

| 16 pages | 64 KiB before | 64 KiB after | 4 MiB before | 4 MiB after |
|---|---|---|---|---|
| wall per page, round 1 / 2 | 229.0 / 238.7 ms | 214.8 / 196.9 ms | 2029.0 / 1802.3 ms | 987.5 / 944.2 ms |
| process CPU / wall (round 2) | 1.30x | 1.24x | 1.20x | 1.05x |
| saves (per page) | 176 (11.00) | 176 (11.00) | 176 (11.00) | 176 (11.00) |
| ledger value per save, mean (max) | 442,575 B (819,871) | 228,522 B (347,780) | 13,079,124 B (28,345,030) | 228,522 B (347,781) |
| counted against `LedgerBytes` (value + stored cuts), mean (max) | same as value | 445,030 B (825,218) | same as value | 13,081,570 B (28,350,362) |
| bytes saved, total | 77.9 MB | 40.2 MB | 2301.9 MB | 40.2 MB |
| process `wchar` | 94.4 MB | 62.8 MB | 2317.6 MB | 433.8 MB |
| bbolt pages allocated per save | 453,469 B | 273,640 B | 13,084,951 B | 2,381,544 B |
| bbolt write+fdatasync per save | 1.0 ms (5% of wall) | 0.8 ms (5%) | 8.9 ms (5%) | 2.1 ms (2%) |
| ledger encode per save (sampled) | 3.7 ms (17%) | 1.7 ms (9%) | 22.9 ms (14%) | 1.5 ms (2%) |
| host time per VIEW_ACK / per recall, round 1 | 30.0 / 150.0 ms | 24.9 / 124.3 ms | 474.0 / 2369.9 ms | 138.7 / 693.7 ms |
| host time per VIEW_ACK / per recall, round 2 | 31.7 / 158.4 ms | 22.2 / 110.8 ms | 385.0 / 1924.8 ms | 138.9 / 694.4 ms |

Reading:

- The ledger value no longer depends on the payload: 228.5 KB on average
  at both sizes (the rest of the ledger: tickets, families, reservations,
  references). At 4 MiB a save writes 57 times fewer bytes in total
  (2301.9 → 40.2 MB); the cut pages are written once, when the cut is
  retained (`wchar` 2317.6 → 433.8 MB, mostly those cuts and the payload
  writes themselves).
- What `LedgerBytes` counts is never smaller than before: about 0.05%
  larger from the reference fields (13,081,570 vs 13,079,124 B mean at
  4 MiB). Every bound and refusal is at least as strict as before c45.
- The page cost at 4 MiB roughly halves (about 1.9 s → 0.97 s per page)
  and a recall's host time drops about 3x (2.1 s → 0.69 s). The saves are
  no longer the cost: encode plus write is now about 4% of wall. The rest
  is in the requests themselves (DRAIN_WRITE 331 ms, VIEW_POLL 322 ms,
  VIEW_ACQUIRE 204 ms per call at 4 MiB): copying and hashing the 4 MiB
  payloads and cuts, outside the ledger save. That is not part of c45.
- At 64 KiB the saves were already small; the gain is about 10-15% and
  within the noise of two rounds.

**`nobarrier` caveat (kept from b45):** this container's root is ext4
mounted `nobarrier`, so an fdatasync here does not wait for the disk. On
the b45 rig fdatasync was about 6% of wall; on the lab disk (f3, ZFS
inside the guests) it may be much more. c45 keeps the number of saves
(176) and so the number of commits and their fdatasyncs: on a disk where
each fdatasync costs milliseconds, that per-save floor stays. What c45
removes is the bytes per save (the multi-MB page writes before each
sync), not the syncs.

## Decisions taken (Paul's rule of 2026-12-15: safest default, recorded)

- **Refuse pre-c45 ledgers, no migration** (see above).
- **Cut values keep the pre-c45 JSON encoding** (base64 payload), so a cut
  value is byte-identical to its former inline form. Raw bytes would save
  about 25% more but add a second encoding; not taken.
- **One added failpoint (`cuts-staged`), only when a cut changes**, so the
  existing failpoint sequence of every save without a cut change is
  unchanged.
- **`VerifyRetainedSources` does not re-hash each cut against its key per
  call.** The controller's cut map is private and keyed at retention
  (`remember`) and at load (`loadCuts`, `validateLedger`); the service check
  that follows hashes each payload against its live seal anyway.
- **`LedgerEvidence.Bytes` includes the cuts**, keeping its pre-c45
  meaning ("what `LedgerBytes` bounds").
- **Optional item 3 of the proposal (cache each cut's `hash(State)`) is not
  done**: it is a CPU optimisation, not needed for the durability change.
- **Guest kernel timestamps are not added** (optional; needs a guest
  patch).
- **Two commits**: the durability change first, the timing fields second,
  so the durability review can read the first alone.
- **Branch**: this cloud session may push only `claude/` branches, so the
  work is on `claude/c45-retained-cut-store-v34uls`, not
  `c45-retained-cut-store`.

## Checks

All in the cloud container (`uname -n`: `vm`), 2026-12-17.

- The c45 tests (`cut_store_test.go`, `cut_store_refusal_test.go`) pass,
  and every mutant above makes them fail.
- Plain `go test -count=1 -timeout 55m` of the changed packages and every
  package that depends on them (`viewcontrol`, `controlledruntime`,
  `guestbridge`, `controlledvalidation`, `daemoncli`, `fuseadapter`,
  `retained9plab`, `runtimeprep` and the four `cmd` packages), under
  `ulimit -v 24000000`, on the cut-store commit alone: all ok, 501 s.
- `go vet` of the changed packages clean; `gofmt` clean.
- Timing fields (second commit): `request_timing_test.go`,
  `recall_timing_test.go` and the probe/ACK timing asserts in
  `controlledruntime` pass; plain `go test -count=1 -timeout 55m ./...`
  (76 packages) ok on the tree of that commit.
- First `-race` run, on commit `3bfc53b` (before review round 1):
  `go test -race -count=1 -timeout 55m` of the same 12 packages (8 with
  tests), under `ulimit -v 32000000`: all ok, no data race reported,
  wall 1599 s.
- Review round 1 and the durability notes: plain run of the same 12
  packages on `b53d426` all ok (470 s); `test_correlate` and
  `test_bootstrap` 174 tests OK; every non-equivalent mutant the two reviews left
  surviving (B2, B3, the e45 extras, X6, X7, X11, X16) now KILLED (X2, X8 and X9 were equivalent).
- **Final `-race` run**, once, on the final code commit `bd4e036`: same
  command, packages and cap: all ok, no data race reported, wall 1476 s
  (controlledruntime 1468 s, viewcontrol 1085 s, guestbridge 287 s). (A
  `-race` run started on `b53d426` was stopped unfinished when the
  durability notes arrived, since `b53d426` was no longer final.)
- `golangci-lint` not run: the installed binary is built with go1.25 and
  the module needs go1.26 (as in b45).
