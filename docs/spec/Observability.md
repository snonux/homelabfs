# Observability: metrics, readiness and alerts

> **What:** Metrics, readiness and alerts (SN12/SN13): exposition, naming,
> frontiers, lag and alert rules. **When:** Before adding a metric, readiness
> rule or alert. **Sections:** Principles; Exposition and listener (Gap 10,
> decision); Naming, units and labels; Scrape health; Liveness and readiness;
> History use; The five frontiers and origin durable sources; Retention,
> replica lag and capacity; Volume use; Original request counts and D10 placement counters;
> and 4 more.
> This summary is not normative; the text below decides.

Status: specification, task `515` (SN12 of the layer-3 split, parent `qr3`),
2026-12-13. Every decision below is decided 2026-12-13 under the owner's
delegation; the owner may override. **SN13 (task k15) implemented** the pure
collectors, the exposition encoder and parser, the bridge merge and the alert
rule file (`internal/metrics`, `docs/ops/alerts/homelabfs.rules.yml`; see
[SN13 implementation notes](#sn13-implementation-notes)); the request counters
belong to SN15. **W5 (task p15)** wired the admin `metrics` operation, the
`homelabfs metrics` bridge and the health probe, off by default and with only
part of the families: [daemon wiring](Observability-daemon-wiring.md).

## Principles

- **Observations, not authority.** No metric opens a gate, releases a
  segment, confirms a placement decision or proves durability. Readiness
  metrics project `recovery.Status.Readiness()`; they do not replace it. CSI and
  workload publication keep consuming ServingReady itself
  ([Takeover](Takeover.md#restart-phases-and-readiness-mapping-g-05)).
- **Unknown is never zero.** Prometheus has no null. An unknown value is
  emitted as an **absent sample** plus a companion `..._known` gauge with value
  `0` for the same label set. A missing checkpoint, a missing survey, an
  unknown cut (`NormalFrontier` explicit absence,
  [Normal format](Normal-format.md#sources-recovery-and-local-storage-seam))
  or a frontier from another authority all produce `known=0`, never a `0`
  position or `0` lag. This carries `Administration.md:143-155` ("No replica
  source, lag estimate, remaining bytes ... is fabricated") into metrics.
- **Off the I/O path.** Collection reads immutable published snapshots (as
  admin status does, `Administration.md:148-153`). A scrape never takes a
  journal, closure or view lock and never waits for filesystem work.
- **Exact identities stay in admin status.** Metric values are float64
  monitoring aids. Positions above 2^53 lose precision; the exact refs remain in
  the normal3 observation codec and `VolumeStatus`.

## Exposition and listener (Gap 10, decision)

Decided 2026-12-13 under the owner's delegation; the owner may override.
**The owner's explicit answer is still outstanding**; this section records the
delegated decision and the alternatives so the owner can confirm or reverse it.

**Decision: no new network listener.** The daemon exposes metrics only through
its existing same-UID per-volume admin socket
(`<control_dir>/admin-<volume_id>.sock`, `Administration.md:14-26`):

1. A new **read-level** admin operation `metrics` (no control or target
   fields, like `status`) returns the Prometheus text exposition format 0.0.4
   for that volume only. **Every series in a reply carries the `volume` label
   of the socket asked**, including the daemon-health families
   (`homelabfs_up`, `homelabfs_build_info`,
   `homelabfs_metrics_dropped_series_total`); a reply has no label-less
   series, so replies from different volume sockets never share a series. The request keeps the
   16 KiB frame bound and the existing strict JSON request schema. The reply is
   one JSON object `{"version":1,"exposition":"<text>"}` bounded at **1 MiB**
   (a deliberate exception to the admin1.0 16 KiB frame bound,
   `Administration.md:54-55`, for this reply only; owner-open, and
   Administration.md gets the matching annotation when SN13/W wire it);
   a collector that would exceed the bound or the series budget (below) drops
   whole families in the fixed order of "Series budget" (placement and request
   counters first; SN13 resolved the earlier "request counters last" wording
   this way, decided 2026-12-13 under the owner's delegation, the owner may
   override) and increments
   `homelabfs_metrics_dropped_series_total`. The 16-connection limit and
   two-second deadline (`Administration.md:62-63`) still apply; a scrape that
   misses the deadline is a failed scrape, not a partial one.
2. A separate same-UID CLI bridge, `homelabfs metrics --config FILE
   --textfile DIR`, calls `metrics` on each volume socket of the node that
   FILE configures and writes **one merged file per node**,
   `DIR/homelabfs-<node_id>.prom`, for the host's existing node_exporter
   textfile collector (bridge merge rules below). It writes a temporary file
   in DIR, fsyncs it, renames it over the target and fsyncs DIR. It is run
   periodically (cron or FreeBSD `periodic`, 30-second target interval) by the
   host's operator configuration, not by the daemon.
3. Network exposure, TLS and authentication remain those of the host's
   existing node_exporter deployment; HomelabFS adds no port, no TLS identity
   and no unauthenticated endpoint. Go profiling (`net/http/pprof`) stays off
   in serving builds; `Performance.md:39` "keep profiling endpoints
   restricted" means a local, explicitly enabled debug build only.

**Bridge merge rules** (round-1 review fix, decided 2026-12-13 under the
owner's delegation; the owner may override). The Prometheus text format
allows one `# HELP` and one `# TYPE` line per family name and one sample per
(name, label set); a second TYPE line for the same name makes the parser
reject the file, and node_exporter's textfile collector then drops all of it.

- **One file per node.** One normal daemon lifetime holds a control directory
  (`Static-cluster.md:105-107`), and the bridge config names exactly that
  node, so the node UUID makes the file name unique on the host. Two runs for
  the same node replace the same file atomically, never interleave it.
- **`node` label on every written series** (round-2 review fix, option (a);
  decided 2026-12-13 under the owner's delegation, the owner may override).
  node_exporter's textfile collector exposes every `*.prom` file in DIR as one
  scrape, so two node files on one host must never contain the same series
  name and label set. Two nodes that hold replicas of the same volume (R has
  3 members, `Static-cluster.md:80`) would otherwise both write
  `homelabfs_up{volume="v"}`, and the round-2 review reproduced the collision:
  the collector drops one of the duplicates, which can be the failing node's
  `up=0`/`scrape_success=0`, so the failure alert is masked. The bridge
  therefore adds `node="<node UUID from its config>"` to every sample it
  writes, including its own two families, and rejects a daemon reply in which
  any sample already carries a `node` label. With `node` distinct per file and
  `volume` distinct per reply inside a file, no two samples in DIR share a
  label set. The daemon itself never emits `node`.
- **Merge by family.** The bridge parses each reply strictly and groups samples
  by family name. It writes each family once: one `# HELP`, one `# TYPE`, then
  the union of the samples of every accepted reply, sorted by label set.
- **Disjoint by construction, checked anyway.** The bridge rejects a reply in
  which any sample lacks `volume` or carries a `volume` other than the socket's
  volume, or whose HELP/TYPE text for a family differs from the first accepted
  reply's. A rejected or failed reply contributes no samples; the other
  volumes are still written.
- **Bridge-owned families.** The bridge itself emits
  `homelabfs_scrape_success{node,volume}` (0 for a failed or rejected reply)
  and `homelabfs_bridge_last_run_timestamp_seconds{node}` (one per file). No
  daemon reply may contain these two names; a reply that does is rejected.
- **Golden test (SN13).** (1) Two replies with shared families merge into a
  file with one HELP/TYPE per family that the `expfmt` text parser (or
  `promtool check metrics`) accepts. (2) Two node files in one DIR, node A
  serving volumes v1 and v2 and node B serving v1 with a failed reply, are
  collected together as the textfile collector does (parse every `*.prom`,
  re-emit through one pedantic registry, gather): gathering succeeds with no
  "collected before with the same name and label values" error, and node B's
  `homelabfs_up` is absent and `homelabfs_scrape_success{node="B",volume="v1"}`
  is 0. (3) A reply with a foreign `volume`, a label-less sample, a `node`
  label or a conflicting TYPE is rejected while the other volume's samples
  remain.

Options considered for this fix:

| Option | Result |
| --- | --- |
| **One merged file per node, every series labelled with `volume` by the daemon and `node` by the bridge (chosen)** | Valid exposition for any number of volumes and any number of node files in one DIR; the per-volume daemon replies stay independent; neither the file name nor a series can collide on a host. |
| (round 2, option b) One HomelabFS node per textfile DIR, the bridge refuses a DIR holding another `homelabfs-*.prom` | Avoids the `node` label but forbids a supported layout (several nodes, for example lab guests or a fourth node, reporting through one node_exporter) and turns a configuration slip into missing metrics; option (a) costs one label bounded by the nodes per DIR. |
| One file per volume, `homelabfs-<volume_id>.prom` | Valid per file, but every file repeats HELP/TYPE for shared families; whether node_exporter merges equal families across files depends on its version, so correctness would rest on an external behaviour HomelabFS does not pin. |
| Process-wide families fetched once from one socket, unlabelled | Needs a designated socket and still breaks when one daemon serves several volumes and another socket answers first; per-volume labelling is simpler and has no special case. |

Without the daemon's `metrics` key, admin1.0 denies and audits `metrics` like any
unrecognized operation (`Administration.md:3-7`).

Rejected alternatives (owner may choose instead):

| Option | Why not chosen |
| --- | --- |
| Restricted HTTP `/metrics` listener in the daemon | A new network surface needs its own TLS identity, allowlist and revocation (Security), and a second admission path into the process. The orchestrator preference (2026-12-13) is no new listener. |
| Bigger replies on the 16 KiB status frame | The status frame bound is part of the admin1.0 contract; a separate operation keeps status unchanged. |
| Push to a remote gateway | Adds an outbound dependency and a credential on every host for advisory data. |

The exposition encoder is hand-written in SN13 (no direct `client_golang`
dependency): the format is small, cardinality must be enforced before
encoding, and `prometheus/client_golang` stays an indirect etcd dependency.

## Naming, units and labels

All families use the prefix `homelabfs_`, base units (`_bytes`, `_seconds`,
`_total` for counters) and snake_case. Positions are dimensionless counts named
`_sequence` (origin-stream sequence) or `_serial` (ordered-slot serial).

| Label | Values | Cardinality bound |
| --- | --- | --- |
| `volume` | volume UUID from the installed registry snapshot; present on every daemon series | ≤ configured volumes served by this daemon (the registry allows 0–4096, `Static-cluster.md:70-71`; today one per daemon) |
| `node` | node UUID from the bridge config; added by the bridge to every written series, never emitted by the daemon | 1 per file; per textfile DIR ≤ the HomelabFS nodes whose bridges write into it (each a registry node, at most 4096, `Static-cluster.md:70-71`; in the lab one per guest) |
| `origin` | node UUID of an origin stream's creator, or a request's original host | ∈ S, the closure's installed admitted set; ≤ 16 per volume (see below) |
| `replica` | node UUID of a replica | ∈ R, exactly 3 per volume (`Static-cluster.md:80`) |
| `frontier` | `receipt`, `durable`, `commit`, `visible`, `installed`, `checkpoint` | 6 |
| `state` | R12 lag state, see below | 8 |
| `cause` | `checkpoint_blocked`, `offline`, `released` | 3 |
| `category` | retention category name (`retention.Category.String()`, `internal/retention/types.go:19-35`) | 15 |
| `level` | `admit`, `throttle`, `pause` | 3 |
| `condition` | `alive`, `recovery_ready`, `serving_ready`, `serving_admitted` | 4 |
| `admin_state` | `RECOVERING`, `SERVING`, `BLOCKED` | 3 |
| `limit` | `operations`, `frames`, `bytes`, `segments`, `reservations` | 5 |
| `phase` | restart phase name (`recovery.Phase.String()`) | 7 |
| `hold` | `running`, `waiting`, `needs_operator`, `quarantined` | 4 |
| `kind` | request kind, see request counters | 8 |
| `field` | `total`, `used`, `reserve`, `max_record`, `throttle_margin` (journal dataset capacity) | 5 |
| `from`, `to` | frontier names of a gap pair (`commit`→`visible`, `visible`→`installed`, `installed`→`checkpoint`) | 3 pairs |
| `unknown` | `true`, `false` | 2 |
| `version`, `goversion`, `normal_publication` | build identity of the daemon (`normal_publication` ∈ `true`, `false`) | 1 value each per daemon |
| `reason` | fixed enum per family, documented with it | ≤ 16 per family |

Forbidden labels: incarnation, journal UUID, epoch, generation, configuration,
authority hash, path, file name, operation ID, client PID/UID, free-text wait
reasons and error strings. These are unbounded over time or sensitive; they
stay in admin status and audit. Streams of the same `(volume, origin)` across
incarnations, journals and epochs are **aggregated** under one `origin` label
by the rule stated with each family (sum for bytes/frames, worst state count
for states, minimum for positions that bound release).

**Host bound.** `origin` is bounded by S, which a fourth node can extend
(`docs/reviews/20261030-task-reconciliation.md:50`). The collector admits at
most 16 distinct `origin` values per volume, in registry order; any further
origin is folded into `origin="_overflow"` and increments
`homelabfs_metrics_dropped_series_total{reason="origin_cap"}`. Today S has 3–4
members.

**Series budget.** At most 2048 series per volume reply.
Exceeding the budget drops families in the fixed order of this document's
sections, last section first, and counts every dropped series in
`homelabfs_metrics_dropped_series_total{reason="series_budget"}`. A dropped
family is absent, not zero.

## Scrape health

| Family | Type | Labels | Meaning |
| --- | --- | --- | --- |
| `homelabfs_build_info` | gauge (1) | `volume`, `version`, `goversion`, `normal_publication` | Build identity of the daemon serving the volume; `normal_publication` is `"false"` until the normal gate opens. |
| `homelabfs_scrape_success` | gauge 0/1 | `node`, `volume` | Bridge-owned: 1 when the volume's `metrics` call succeeded within the deadline and the reply passed the merge checks. |
| `homelabfs_bridge_last_run_timestamp_seconds` | gauge | `node` | Bridge-owned: Unix time the file was written; one per node file. |
| `homelabfs_snapshot_age_seconds` | gauge | `volume` | Age of the published snapshot the exposition was built from. |
| `homelabfs_operation_age_seconds` | gauge | `volume` | Time the volume's worker has been in its present operation, 0 when idle (`fsservice.Service.OperationAge`, read at the scrape); absent without a volume worker (p15). |
| `homelabfs_frontend_serving` | gauge 0/1 | `volume` | `nfs-serve` only: 1 while the listener is open and the authority admits volume calls; 0 before, during a hold, with a closed domain and while closing (p15). With `nfs_csi` also 0 without a current claim, so while unstaged. |
| `homelabfs_csi_guest_refused` | gauge 0/1 | `volume` | Only with `guest_vm`: 1 from a CSI `Stage` that was refused because its guest was [not proved](CSI-records.md#the-named-vm-is-the-nfs-client-cc5), until one is proved. It stays 1 if nobody asks again. |
| `homelabfs_metrics_dropped_series_total` | counter | `volume`, `reason` (`origin_cap`, `series_budget`, `reply_bound`) | Series not emitted from that volume's reply because of a bound. |

## Liveness and readiness

Source: one `recovery.Status` per closure, projected with
`Status.Readiness()` (`internal/recovery/phase.go:73-100`). A volume belongs to
exactly one closure, so per-volume values are its closure's row
(`Takeover.md:298-300`). The mapping is the R17 table
(`Takeover.md:289-296`) and is not re-derived here.

| Family | Type | Labels | Source |
| --- | --- | --- | --- |
| `homelabfs_up` | gauge (1) | `volume` | Liveness of the daemon serving the volume: emitted whenever that socket's exposition is produced. Waiting is never a liveness failure (`Readiness.Alive` is always true); a liveness probe keys only on a successful scrape. |
| `homelabfs_readiness` | gauge 0/1 | `volume`, `condition` | `condition="alive"` ← `Readiness.Alive`; `"recovery_ready"` ← `Readiness.RecoveryReady`; `"serving_ready"` ← `Readiness.ServingReady`; `"serving_admitted"` ← `Replication.Ready`, which also needs the READY session serving depends on (p15). |
| `homelabfs_admin_state` | gauge 0/1 | `volume`, `admin_state` | One-hot of `Readiness.Admin`; without a closure status, of the volume's own `VolumeStatus.State` (p15). |
| `homelabfs_restart_phase` | gauge 0/1 | `volume`, `phase` | One-hot of `Status.Phase`. |
| `homelabfs_restart_hold` | gauge 0/1 | `volume`, `hold` | One-hot of `Status.Hold`. |
| `homelabfs_restart_phase_seconds` | gauge | `volume` | Time since the current phase or hold was entered (controller monotonic time). `recovery.Status` carries no entry time today; W1 must add it to the published snapshot (SN13 takes it as an optional input), and the family is absent until then. |
| `homelabfs_operator_needed` | gauge 0/1 | `volume` | 1 exactly when the hold is `NEEDS_OPERATOR` or `QUARANTINED` (`Administration.md:172`). |

`Readiness.WaitReason` is free text (`quarantined:<object>`, `report:<launch>`)
and is not a label; the alert links to `homelabfs status`, which shows it.

Kubernetes or supervisor probes, if any are added later, use: liveness ←
`homelabfs_up` (scrape success), never a readiness value; readiness ←
`serving_ready` and `serving_admitted` (`homelabfs health` adds the ages and
the front end: [daemon wiring](Observability-daemon-wiring.md)). Killing a process because `recovery_ready` or `serving_ready`
is 0 destroys useful RAM and is forbidden (`docs/Recovery.md:34-42`).

## History use

Source: `VolumeStatus.History` of the volume's own row (task `ec5`), absent
without a volume worker. The [tiers](Durability/02-journal-verification-and-limits.md)
say what stops where; what to do is in
[daemon wiring](Observability-daemon-wiring.md#when-a-volume-fills-its-history).
On a blocked volume the use can be up to one segment and two frames low (the
append that failed); nothing is admitted there, and the next start is exact.

| Family | Type | Labels | Meaning |
| --- | --- | --- | --- |
| `homelabfs_history_use` | gauge | `volume`, `limit` | What admission counts against the limit: what is there plus the releases and reclaims still owed. |
| `homelabfs_history_growth_limit` | gauge | `volume`, `limit` | Use at which growing commands stop; one that would pass it is refused. |
| `homelabfs_history_limit` | gauge | `volume`, `limit` | The limit a restart enforces. For `bytes` the smaller of the apply and the journal limit. |
| `homelabfs_history_first_limit` | gauge 0/1 | `volume`, `limit` | One-hot: the largest use / growth limit, so the first one reached if the volume keeps filling in the same proportions. |
| `homelabfs_unreclaimable_orphans` | gauge | `volume` | Removed files for whose reclaim the history had no room when last tried. Only files with more releases than one frame cites (4,096, or what a segment holds): the room of their shortened reclaim is not reserved. Orphans that wait for a pin or reference are not counted. |
| `homelabfs_unreclaimable_orphan_bytes` | gauge | `volume` | Their logical sizes. |

## The five frontiers and origin durable sources

Source: the node's `NormalFrontier` per origin stream
(`internal/journal/record/normal_types.go:159-167`) and its selected view.
`Administration.md:132-155` has no fields for them (its `sync_position` and
`async_position` are `null`); these families are the metric form, and W-tasks
add matching additive admin fields when they wire the frontier. The names map
1:1 to the qr3 terms:

| qr3 frontier | `frontier` label | `NormalFrontier` field | Position kind | Meaning |
| --- | --- | --- | --- | --- |
| receipt | `receipt` | `Received` | origin sequence | Frames held in this node's RAM for that stream. Never durability. |
| durable | `durable` | `Durable` | origin sequence | Frames durable on this node's disk for that stream. |
| commit | `commit` | `Selected` | slot serial | Highest selected (committed) ordered slot this node knows. |
| logical-visible | `visible` | `Visible` | slot serial | Highest slot whose effects this node's committed RAM view exposes. |
| disk-applied | `installed` | `Installed` | slot serial | Highest slot installed into the backing store. |
| (extra) | `checkpoint` | `Checkpoint` | slot serial | Last durable applied checkpoint cut. |

| Family | Type | Labels | Aggregation |
| --- | --- | --- | --- |
| `homelabfs_frontier_sequence` | gauge | `volume`, `origin`, `frontier` ∈ {`receipt`,`durable`} | Value for the origin's **open** stream on this node. Older retained streams of the same origin appear only in the retention families. |
| `homelabfs_frontier_serial` | gauge | `volume`, `frontier` ∈ {`commit`,`visible`,`installed`,`checkpoint`} | Slot serial under the node's current verified authority and sequencer. These cuts are per volume (one selected sequence per closure), but each `NormalFrontier` record repeats them per stream. Aggregation: the **minimum** serial over the node's frontier records for the volume whose cut is known and shares the current authority and sequencer; records with another authority or an absent cut are ignored, and if none remains the value is absent with `known=0`. The minimum is the conservative choice: it never reports a slot as committed, visible or installed that some record has not reached. |
| `homelabfs_frontier_known` | gauge 0/1 | `volume`, `frontier`, and `origin` for receipt/durable | 0 when the cut is an explicit absence, or the ref belongs to another authority/sequencer than the node's current one. |
| `homelabfs_frontier_gap_slots` | gauge | `volume`, `from`, `to` (pairs: `commit→visible`, `visible→installed`, `installed→checkpoint`) | Serial difference, emitted only when both cuts are known **and** share `OrderedSlot.Authority` and `Sequencer` (`normal_types.go:54-58`). Otherwise absent. |
| `homelabfs_frontier_gap_sequence` | gauge | `volume`, `origin` | `receipt − durable` for the open stream: RAM-only frames at risk on this node. |
| `homelabfs_authority_changes_total` | counter | `volume` | Times the node's verified (authority, sequencer) pair changed; serial gauges reset across it. |
| `homelabfs_source_coverage_sequence` | gauge | `volume`, `origin` | Origin durable sources: from `NormalFrontier.Sources` (`SourceCoverage.Through`, `normal_types.go:151-157`), the minimum `Through` over that origin's covered (stream, holder) entries, so the weakest holder of a stream bounds it (SN13 note). |
| `homelabfs_source_coverage_streams` | gauge | `volume`, `origin` | Number of distinct `SourceCoverage` entries (stream, holder) for that origin. |
| `homelabfs_source_acceptances` | gauge | `volume` | Count of retained memory acceptances (`NormalFrontier.Acceptances`). |

Per-stream frontiers are deliberately not a scalar maximum across origins:
R12 D6 forbids scalar lag (`Replication-protocol.md:741`).

## Retention, replica lag and capacity

Sources: `retention.Report`, `StreamReport`, `ReplicaBacklog`, `Position`,
`Backpressure` (`internal/retention/types.go:131-208`) and the input's
`Capacity`, `Queues` and `Pins` (`types.go:99-126`);
`delivery.Lag` and its states and causes
(`internal/replication/delivery/obligations.go:90-102,104-113,124-141`,
`base.go:69-70`).

| Family | Type | Labels | Source / aggregation |
| --- | --- | --- | --- |
| `homelabfs_retention_oldest_sequence` | gauge | `volume`, `origin` | Minimum `StreamReport.Oldest` over the origin's streams. |
| `homelabfs_retention_oldest_age_seconds` | gauge | `volume`, `origin` | Maximum `StreamReport.OldestAge`. |
| `homelabfs_retention_retained_bytes` | gauge | `volume`, `origin` | Sum of `RetainedBytes`. |
| `homelabfs_retention_reclaimable_bytes` | gauge | `volume`, `origin` | Sum of `ReclaimableBytes`. |
| `homelabfs_retention_blocked_streams` | gauge | `volume`, `origin` | Count of streams with `Blocked`. |
| `homelabfs_retention_reasons` | gauge | `volume`, `category`, `unknown` (`"true"`/`"false"`) | Count of `Report.Reasons` by category; `unknown="true"` is blocking evidence. Holder IDs and details are not labels. |
| `homelabfs_retention_pins` | gauge | `volume`, `category` | From `retention.Input.Pins` (the report does not carry pins): active pins per category (covers "active transfer pins": `category="transfer"`). |
| `homelabfs_replica_backlog_bytes` | gauge | `volume`, `replica` | `ReplicaBacklog.BytesBehind` summed over the replica's incarnations. |
| `homelabfs_replica_lag_frames` | gauge | `volume`, `replica`, `origin` | Sum of `Lag.FramesBehind` over the origin's streams. |
| `homelabfs_replica_lag_bytes` | gauge | `volume`, `replica`, `origin` | Sum of `Lag.BytesBehind`. |
| `homelabfs_replica_lag_streams` | gauge | `volume`, `replica`, `origin`, `state` | Count of (replica, stream) entries per state. `state` ∈ `unknown`, `behind`, `current`, `hole`, `conflict`, `lost`, `unavailable`, `resync`. `resync` is in R12 D6 (`Replication-protocol.md:746-747`) but not yet in the Go enum; it is emitted once D8 code adds it. Only `current` for every stream is zero lag; UNKNOWN is never caught up. |
| `homelabfs_replica_lag_causes` | gauge | `volume`, `replica`, `origin`, `cause` | Count of entries carrying the cause: `checkpoint_blocked` (`CauseCheckpointBlocked`), `offline` (`CauseOffline`), `released` (`CauseReleased`). |
| `homelabfs_replica_survey_known` | gauge 0/1 | `volume` | 0 when `delivery.Input.Survey` is absent: UNAVAILABLE cannot be derived and the survey-derived causes are unknown. |
| `homelabfs_admission_level` | gauge 0/1 | `volume`, `level` | One-hot of `Backpressure.Level`. |
| `homelabfs_admission_reasons` | gauge | `volume`, `reason` | Count of backpressure causes by the branch that raised them in `internal/retention/backpressure.go:17-59`: `capacity_unknown`, `reserve_exhausted`, `reserve_near`, `queue_missing`, `queue_duplicate`, `queue_invalid`, `queue_over_limit`, `queue_full`, `queue_high_water`. `Backpressure.Reasons` is free text today; SN13 must not parse it. A typed reason code beside the text is a prerequisite (a small retention change outside SN12); until then this family is absent. |
| `homelabfs_sender_queue_bytes` | gauge | `volume`, `replica` | `Queue.Bytes`; `homelabfs_sender_queue_limit_bytes` carries `Limit`. |
| `homelabfs_journal_dataset_bytes` | gauge | `volume`, `field` ∈ {`total`,`used`,`reserve`,`max_record`,`throttle_margin`} | `retention.Input.Capacity`, from the daemon's own statfs of the journal dataset and its configuration. |
| `homelabfs_journals_left` | gauge | `volume`, `limit` ∈ {`streams`,`checkpoint_room`} | `normalnode.JournalsLeft`: how many more journals fit before trims (`streams`) or new work (`checkpoint_room`, only with retention) stop ([bounds](Checkpoints-W3-cleanup.md#how-many-journals-an-epoch-has-room-for)). |

**Pool free space and snapshot-held space (no HomelabFS source).** ZFS
snapshots and pool accounting are external (`docs/Journal-storage.md:133`).
HomelabFS does not shell out to `zfs`/`zpool` and does not fabricate these
values. The alert rules consume the host's existing ZFS exporter series (the
f3s monitoring stack's choice; the rule file names them as parameters). If no
such exporter runs on a host, the corresponding alert rule is absent there,
and SN13's rule file states the dependency. Decided under the delegation; the
owner may instead approve a read-only `zfs get -Hp usedbysnapshots,available`
collector in the bridge.

## Volume use

Families `homelabfs_used_bytes`, `homelabfs_disk_bytes`,
`homelabfs_history_disk_bytes` and `homelabfs_disk_age_seconds`, gauges with the
label `volume`: the members of the same name of `nfs-status`
([meaning](Observability-daemon-wiring.md#what-the-daemon-says-of-its-use-and-its-host)).
Absent while unknown.

## Original request counts and D10 placement counters

**Naming note.** The reconciliation review's D9/D10 (`nr3`, `qr3`, `sr3` rows,
`docs/reviews/20261030-task-reconciliation.md:50,54,63`) are the
preferred-owner placement policy and handoff acceptance. They are unrelated to
R12's D6–D9 (`Replication-protocol.md:741,862`), where D9 is the holder survey
that `Journal-storage.md:113` cites. SN14 pins the placement D9/D10 in
Preferred-owner.md.

Source: the SN15 counters (`internal/placement/count`, merged; per-kind totals see the SN13 notes),
under the counting rules of `Preferred-owner.md:16-62`: one unit per original
daemon-visible request at first authenticated frontend admission; no count for
replication, receipts, journal/apply/catch-up, control, recall/drain or
synthetic work; retries and forwarding never count again; guest/kernel cache
hits and invisible mmap stores are unobservable and not counted
(`Preferred-owner.md:29-42`). These are the qr3 "D10 thin placement counters":
the same counters feed placement and metrics, so D10 needs no monitoring stack.

| Family | Type | Labels | Meaning |
| --- | --- | --- | --- |
| `homelabfs_original_requests_total` | counter | `volume`, `origin`, `kind` | Original requests counted at this daemon's frontend. `origin` is the authenticated original host (always this host for local admission). `kind` ∈ `read`, `lookup`, `getattr`, `readdir`, `access`, `mutation`, `transaction`, `sync` (`Preferred-owner.md:29-30`). A multi-volume request increments each participant volume once (`:44-50`). Resets on restart (standard counter semantics). |
| `homelabfs_placement_window_requests` | gauge | `volume`, `origin` | Requests in the last **closed** five-minute window, from the summary of that window (`:54`). Absent when the window is incomplete. |
| `homelabfs_placement_window_complete` | gauge 0/1 | `volume`, `origin` | 1 when that origin's current-window summary is complete (`:91-93`). |
| `homelabfs_placement_incomplete_total` | counter | `volume`, `reason` ∈ {`counter_saturated`, `missing_identity`, `dedup_budget`, `late_report`, `stale_report`, `restart`, `clock_tolerance`} | Windows marked incomplete (`:25-27,60-62,67-72`). |
| `homelabfs_placement_dedup_entries` | gauge | `volume` | Live deduplication identities; `homelabfs_placement_dedup_limit` carries the credit bound (SN14 pins the number). |
| `homelabfs_placement_summaries_rejected_total` | counter | `volume`, `reason` ∈ {`old_incarnation`, `changed_manifest`, `replayed`, `future`, `malformed`} | Rejected summaries at the collector (`:67-68`). |
| `homelabfs_placement_confirmations` | gauge | `volume` | Successive confirming rounds for the current candidate (0–3, `:87`). |
| `homelabfs_placement_preferred_owner` | gauge 0/1 | `volume`, `origin` | One-hot of the installed preferred owner A. |

Closure totals use the union of measurement identities (`:47-50`), so
`sum by (origin) (homelabfs_original_requests_total)` over member volumes may
exceed the closure's true count for transactions; the closure figure is the
summary value, not a PromQL sum. Metrics remain advisory and separate from the
correctness claims/results/source inventory (`:73-75`).

## Alert rules

`docs/Journal-storage.md:113` lists what to alert on. Each item maps to one or
more SN13 rules. Thresholds are parameters, not measured SLOs; they come from
the approved [acceptance profiles](Acceptance-profiles.md) once calibrated
(`Performance.md:89-96`), and the defaults below apply only to disposable lab
and canary runs.

| Journal-storage.md:113 item | Rule | Expression (sketch) | Default `for` / threshold |
| --- | --- | --- | --- |
| oldest retained sequence/age | `HomelabFSRetentionOldestAge` | `max by (volume, origin) (homelabfs_retention_oldest_age_seconds) > $oldest_age` | 15m / 24h |
| bytes awaiting each replica (R12 lag vector) | `HomelabFSReplicaBacklog` | `homelabfs_replica_backlog_bytes > $backlog_bytes` | 15m / profile |
| … HOLE, CONFLICT, LOST | `HomelabFSReplicaLagBadState` | `homelabfs_replica_lag_streams{state=~"hole|conflict|lost"} > 0` | 0m (page) |
| … UNAVAILABLE with OFFLINE/RELEASED cause | `HomelabFSReplicaUnavailable` | `homelabfs_replica_lag_streams{state="unavailable"} > 0`, cause split from `homelabfs_replica_lag_causes{cause=~"offline|released"}` | 10m |
| … UNKNOWN | `HomelabFSReplicaLagUnknown` | `homelabfs_replica_lag_streams{state="unknown"} > 0` or `homelabfs_replica_survey_known == 0` | 30m |
| … CHECKPOINT_BLOCKED | `HomelabFSCheckpointBlocked` | `homelabfs_replica_lag_causes{cause="checkpoint_blocked"} > 0` | 10m |
| reclaimable bytes | `HomelabFSReclaimStalled` | reclaimable bytes > 0 and not decreasing over 1h while `homelabfs_admission_level{level!="admit"} == 1` | 1h |
| blocked cleanup reason | `HomelabFSRetentionBlocked` | `homelabfs_retention_blocked_streams > 0` or `homelabfs_retention_reasons{unknown="true"} > 0` | 30m |
| active transfer pins | `HomelabFSTransferPinStuck` | `homelabfs_retention_pins{category="transfer"} > 0` | 6h |
| dataset free space | `HomelabFSJournalDatasetLow` | Same formula as `internal/retention/backpressure.go:20-23`, from `homelabfs_journal_dataset_bytes` by `field`: page when `total − used − reserve < max_record` (admission pauses), warn when `total − used − reserve − max_record < throttle_margin` (admission throttles), and early-warn below 2 × `throttle_margin`. It does not depend on `homelabfs_admission_reasons`, which is absent until the typed reason code exists. | 5m |
| room for more journals (hc5) | `HomelabFSJournalsLeftLow` | `homelabfs_journals_left < 16`; page at 0 | 5m |
| pool free space | `HomelabFSPoolLow` | external ZFS exporter series (see above) | 5m / 15% |
| snapshot-held space | `HomelabFSSnapshotHeld` | external ZFS exporter series | 1h / profile |
| pause admission before exhaustion | `HomelabFSAdmissionPaused` | `homelabfs_admission_level{level="pause"} == 1` | 0m (page); `throttle` at 10m (warn) |

Readiness, frontier and placement rules (not in `Journal-storage.md:113`):

| Rule | Expression (sketch) | Default |
| --- | --- | --- |
| `HomelabFSScrapeFailed` | `homelabfs_scrape_success == 0` or textfile older than 3 intervals | 5m |
| `HomelabFSOperatorNeeded` | `homelabfs_operator_needed == 1` | 0m (page) |
| `HomelabFSNotServing` | `homelabfs_readiness{condition="serving_ready"} == 0` while `recovery_ready == 1` | 30m (warn; recovery may be long and is not a liveness failure) |
| `HomelabFSRecoveryNotReady` | `homelabfs_readiness{condition="recovery_ready"} == 0` | 15m |
| `HomelabFSRamOnlyFrames` | `homelabfs_frontier_gap_sequence > $ram_frames` | 5m / profile |
| `HomelabFSApplyBehind` | `homelabfs_frontier_gap_slots{from="visible",to="installed"} > $apply_slots` | 15m / profile |
| `HomelabFSFrontierUnknown` | `homelabfs_frontier_known == 0` while `serving_ready == 1` | 10m |
| `HomelabFSPlacementIncomplete` | `increase(homelabfs_placement_incomplete_total[30m]) > 0` | warn only; placement is advisory |
| `HomelabFSMetricsDropped` | `increase(homelabfs_metrics_dropped_series_total[1h]) > 0` | warn |
| `HomelabFSHistoryFilling` | `homelabfs_history_use / homelabfs_history_growth_limit` above 0.8 (warn) or 0.95 (page) | 0m |
| `HomelabFSOrphansUnreclaimable` | `homelabfs_unreclaimable_orphans > 0` | 1h (warn) |
| `HomelabFSCSICredentialsExpire` | `homelabfs_csi_credentials_expiry_timestamp_seconds - time()` below 14 days (warn) or 2 days (page); from the [CSI node service](CSI-driver.md#metrics), not the daemon | 15m |
| `HomelabFSCSIGuestRefused` | `homelabfs_csi_guest_refused == 1`; what to do: [runbook](CSI-records.md#runbook) | 10m (warn) |

No rule restarts, fences or kills anything; alerts notify. Installing the rule
file into the f3s Prometheus is outside SN13 and outside this project's
lab-only scope until the owner approves it.

## SN13 implementation notes

Decided 2026-12-13 under the owner's delegation; the owner may override. These
settle points the sections above left open; `internal/metrics` implements them.

- **Drop order.** The section order is health, readiness, history use,
  frontiers, retention, placement. Health families (`homelabfs_build_info`,
  `homelabfs_up`, `homelabfs_snapshot_age_seconds`,
  `homelabfs_operation_age_seconds`, `homelabfs_frontend_serving`,
  `homelabfs_metrics_dropped_series_total`) are never dropped; the others are
  dropped whole, last catalog family first. `reply_bound` drops follow the
  same order; if the health families alone exceed the bound the scrape fails.
  The dropped-series counter state is kept by the caller per volume.
- **Origin cap counting.** Origins outside the installed S rank after S in
  UUID byte order. `origin_cap` counts, per family, the source series folded
  into an `_overflow` series minus the one series that remains.
- **Lag totals with UNKNOWN.** `homelabfs_replica_lag_frames` and
  `homelabfs_replica_lag_bytes` are absent for a (replica, origin) group with
  any UNKNOWN entry (also after folding into `_overflow`); the
  `homelabfs_replica_lag_streams{state="unknown"}` count carries it.
- **Source coverage.** Per (stream, holder) the highest `Through` over the
  node's records counts; the origin's value is the minimum over those
  entries, so with two holders of one stream the weaker holder bounds it
  (conservative: coverage on every listed holder).
- **Bridge faults.** `Merge` reports each rejection with a typed fault:
  failed call, malformed text, a family of the bridge or of the
  [export supervisor](CSI-supervisor.md#alarms), HELP/TYPE conflict,
  missing or foreign `volume`, a `node` label, or no `homelabfs_up` sample for
  the socket's volume (an empty reply is rejected; every daemon reply carries
  `homelabfs_up`).
- **Reply bound.** The 1 MiB bound is measured on the JSON reply envelope
  (`EncodeAdminReply`), not the bare text, since escaping makes the envelope
  larger.
- **Placement window input.** `PlacementSource.Window` must be exactly the
  accepted summaries named by `Round.Summaries`; `count.Summary` carries no
  frame hash, so the collector cannot re-check it (caller contract).
- **Pins.** `homelabfs_retention_pins` reports a category only when it was
  surveyed (`retention.Input.Surveyed`, possibly 0) or holds pins; an
  unsurveyed empty category is unknown and absent.
- **Frontier receipt/durable.** `homelabfs_frontier_known{frontier=~"receipt|durable"}`
  is 0 when the node holds no `NormalFrontier` record for the origin's open
  stream; the caller names the open streams.
- **Request kinds.** The SN15 counter counts per closure and bucket, not per
  kind, so `homelabfs_original_requests_total` takes cumulative per-(origin,
  kind) totals from the frontend admission wiring (W-tasks) at the same
  counting point. `homelabfs_placement_incomplete_total` and
  `homelabfs_placement_summaries_rejected_total` likewise take cumulative
  per-reason counts; the window families read the last closed `count.Round`
  and its accepted summaries (a host's window is complete only with no round
  cause, one summary, no INCOMPLETE continuity and no flagged bucket).
- **Bridge golden test.** HomelabFS has no direct `client_golang`
  dependency, so the textfile-collector reproduction parses every `*.prom`
  file with the package's strict parser, merges families by name and fails
  on a repeated (name, label set) or a type conflict; `promtool check metrics`
  checks both golden files when promtool is available.
- **Rules.** `HomelabFSJournalDatasetLow` is three rules of one name with
  severities `page`, `warn` and `info` (pause, throttle, 2 × margin), and the
  throttle row of `HomelabFSAdmissionPaused` is its own rule
  `HomelabFSAdmissionThrottled`. The ZFS series `zfs_pool_free_bytes`,
  `zfs_pool_size_bytes` and `zfs_dataset_used_by_snapshots_bytes` are
  parameter names to map to the f3s exporter before installation.
  `docs/ops/alerts/homelabfs.rules.test.yml` holds the promtool unit tests;
  without promtool a Go shape test checks the file.

## Not covered

- Per-request latency histograms (`Performance.md:43`): deferred to the first
  real benchmark task; bucket boundaries need measured data. SN13 adds none.
- Guest/kernel cache hits and CPU mmap stores: unobservable to the daemon;
  no metric claims them.
- Admission pool internals (`internal/admission`) beyond the backpressure
  level: SN13 may add `homelabfs_admission_reserved_bytes{volume,pool}` with
  `pool` from the fixed pool enum; not required here.
- SN14's placement counter names may refine the placement section; SN15
  folds them in without changing labels.

## Owner decisions

| Question | Delegated decision (2026-12-13; the owner may override) | Owner answer |
| --- | --- | --- |
| Metrics listener (Gap 10) | Read-level admin-socket `metrics` operation plus a node_exporter textfile bridge; no new network listener. | **Open** |
| Pool free / snapshot-held space source | Host's external ZFS exporter; no `zfs` calls from HomelabFS. | **Open** |
| Exposition library | Hand-written encoder; no direct `client_golang` dependency. | **Open** |
| Default alert thresholds | Lab/canary defaults above, replaced by calibrated acceptance profiles. | **Open** |
