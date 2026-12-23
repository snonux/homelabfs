# Gap report: qr3 (metrics, health, alerts) and lz3 (placement and handoff)

Not for merge, so it has no line in `docs/Index.md`. Read against origin/main
`8b6fb3d6` (2026-12-23) and `docs/Direction.md`. By reading only: no test,
build, promtool or lab run. Test names say what exists, not that it passed here.

**Result**

- **qr3 can be closed.** The surface (admin operation, bridge, health probes,
  rule file) is done and the health and readiness families are filled. Most
  other families wait for a part that the daemon does not run; they belong to
  the task that wires that part.
- One small rest is worth doing, as its own task: **journal use against its
  limits in `nfs-serve`**. That journal only grows, and nothing shows how full
  it is before the volume answers `NoSpace`.
- **lz3 cannot run.** The daemon measures, collects and evaluates, but it can
  never propose and has no handoff action at all. Nothing in lz3 is worth
  building now. Keep it open and blocked.

Short names: "single node" is `serve`, `mount` and `nfs-serve`; "all-origin" is
`replication-serve`, which serves no filesystem. Paths are below `internal/`
unless they start with `docs/`.

## A. qr3, goal by goal

"Fact held" means that the daemon has the value and no metric shows it.

| Goal | State | Evidence, or what is missing |
| --- | --- | --- |
| Metrics from the admin socket or a restricted listener | **Done** (admin socket; by decision no listener) | `daemoncli/metrics.go:76`, sampler `:126`, bridge `:201`; `TestMetricsEndToEnd`, `TestMetricsKeyAbsentChangesNothing` |
| Per-volume state | **Done** | `metrics/collect_health.go:50` (closure), `:82` (single node); `TestReadinessProjection`, `TestAdminStateWithoutRecoveryStatus` |
| Wait reasons | **Done** as phase, hold and `operator_needed`; the free text is deliberately no label (`docs/spec/Observability.md:238`) and is in admin `status` | `metrics/collect_health.go:50`; `TestUndefinedStatusClaimsNoPhaseOrHold` |
| Time in the present phase | **Fact held**, not kept | The readiness gate sees each report but stores no entry time (`normalnode/readiness.go:46`); family exists, absent |
| Positions, single node | **Fact held** | Source and applied position, backing slots: `fsservice/status.go:11`; admin `status` only, no family |
| Journal use, single node | **Fact held** | `segment/writer.go:433`, read only by `fsservice/journal_budget.go:91`; no family, no admin field |
| Async lag in bytes and operations | **Part not wired** | Collector `metrics/collect_retention.go:21`; loop `normalnode/delivery.go:89`; all-origin sets no `Delivery` (`daemoncli/w1keys.go:140`). Waits for `fb5` |
| Async lag in time | **Part not wired, and no fact** | Journal files carry no time (`normalnode/retention.go:370`). `fb5` alone does not give it |
| Retained bytes and oldest position | **Part not wired** | Retention loop computes them and discards them (`normalnode/retention.go:297`, `:304`). Waits for `fb5` |
| Blocked-cleanup reason, transfer pins | **Part not wired** | Same loop and collector. Waits for `fb5`; transfer pins also need a transfer (part B) |
| Pool free space | **External by decision** | ZFS exporter, `docs/spec/Observability.md:309`; rules take its series names |
| Journal dataset free space | **Missing** | The daemon makes no such measurement; listed with `fb5` in `docs/spec/Observability-daemon-wiring.md:105` |
| Queue use | **Part not wired** | Sender queue belongs to delivery. Waits for `fb5` |
| Credit use | **Fact held**, no value yet | Role budget built in `daemoncli/replserve.go:206`, `admission/budget.go:104`; without writes it says little |
| Latency histograms: local sync, partner receipt, commit | **Missing, deferred by decision** | `docs/spec/Observability.md:461`: buckets need the first real benchmark. Only local sync happens in a daemon today |
| Frontiers receipt, durable, commit, visible, applied, separately | **Part not wired** | Collector `metrics/collect_frontier.go`, families separate. No daemon part produces `NormalFrontier`, and all-origin accepts no write (`daemoncli/replserve.go:225`), so there is no cut |
| Original requests by host and volume | **Part not wired** | Counting wrapper `normalnode/placement.go:227` has no caller outside tests; the counters keep no running total by kind (`metrics/input.go:119`) |
| Placement rounds | **Partly held** since the second q15 merge | See below |
| Liveness, recovery readiness, serving readiness separate | **Done** | `metrics/probe.go`, `daemoncli/metrics.go:256`; `TestProbe`, `TestMetricsHungWorker`, `TestMetricsHeldFrontEnd` |
| Alert rules in the repository only | **Done** | 27 rules in `docs/ops/alerts/homelabfs.rules.yml`; `TestRuleFileShape`, `TestRuleFilePromtool`, `TestEveryAlertHasAUnitTest` |

The named tests are in `daemoncli/metrics_test.go`, `metrics_hang_test.go`, and
in `metrics/` (`collect_test.go`, `probe_test.go`, `rules_test.go`).

### Which alerts can fire today

- All daemons: `ScrapeFailed`, `SnapshotStale`, `VolumeBlocked`, `MetricsDropped`.
- All-origin with `all_origin_readiness`: also `OperatorNeeded`, `NotServing`,
  `RecoveryNotReady`.
- `PoolLow` and `SnapshotHeld` need the external exporter.
- The other rules (retention, lag, admission, journal dataset, frontier,
  placement) are silent because their series are absent. Silent is not healthy.

### Placement families: do not wire them now

The collector now holds closed rounds, confirmations, the owner, the number of
tracked identities and a total of rejected summaries. Two things are missing:
the accepted summaries are not kept, and rejections and incomplete windows have
no count per reason. `metrics/collect_placement.go:24` writes 0 for every reason
once a source is set, so wiring it now would report **false zeros**. No request
reaches the counters either. The admin operation `placement` shows the rounds.

One sentence is out of date: `docs/spec/Observability-daemon-wiring.md:109`
says that the counters "give no closed round". The missing totals are still true.

### Smallest rest

1. **Journal use in `nfs-serve`** (worth doing now). Frames, bytes and segments
   held, and the limit of each.
   - Why: no daemon turns journal trim on (`Storage.Trim` is set only in
     `nfsfront/nfsdev/budget.go:51`; `storage/types.go:71` forbids it outside
     tests before `o55`). At 7/8 of a limit, writes and creates get `NoSpace`
     (`fsservice/journal_budget.go:49`, `:113`). A long NFS run can end there,
     while every present metric says `SERVING`.
   - Size: `nfsbudget/budget.go:44` and `:50` give a journal of 4 times the
     logical budget (256 MiB by default) and 16384 applied operations. So
     growing commands stop at about 224 MiB written or 14336 operations in the
     whole life of the volume, overwrites and deletes included.
   - Care: `Writer.Usage` takes the lock that `Append` and `Flush` hold over
     I/O. The sampler must not call it. The worker can publish the values with
     its status (`fsservice/status.go:61`), as it does the positions.
   - The replay limits (`Apply.MaxFrames`, `Apply.MaxBytes`) and the applied
     operations are limits too; the first one reached counts.
   - No alert rule is needed for the first step.
2. Positions and backing slots could go in the same change, since they are in
   the sampled status already. Optional.
3. Correct the outdated sentence above, in whichever change comes next.

Not worth doing now: phase entry time (no daemon path gets past waiting),
credit use, histograms, placement families.

### Closing qr3

Move the open families to the tasks that wire their sources, then close:

| Families | Goes to |
| --- | --- |
| Retention, lag in bytes and frames, queue, pins, journal dataset | `fb5` (the loop must publish its last input and report) |
| Frontiers, authority changes, phase entry time | The task that lets all-origin accept writes and publish frontiers |
| Original requests, placement | The task that puts a replicated volume behind a front end |
| Lag in time, latency histograms | Nobody yet: state them as deferred |

## B. lz3: what a running loop needs

### B1. Facts for a decision

All-origin with the key `all_origin_placement`
(`docs/spec/Preferred-owner-W6-wiring.md`); off by default.

| Fact | Daemon supplies it? | Waits for |
| --- | --- | --- |
| Request counts per origin | **Counters yes, requests no**: nothing calls `PlacementFrontend` | A replicated volume behind a front end. `nfsfront` can be wrapped; `fuseadapter.Config.Service` (`adapter.go:50`) cannot |
| Closed, complete rounds from all of S | **Yes** | `normalnode/placement_exchange.go`; `TestPlacementExchangeBetweenDaemons` |
| Installed authority, owner, S and R | **Yes** | - |
| Controller time and time since activation | **Yes**: monotonic; a restart waits the full tenure again | - |
| Target is in every R; target is admitted | **Yes** (`normalnode/placement_policy.go:91`) | - |
| Target has verified source and baseline | **No** | A report from each host; that needs checkpoints (`fb5`) |
| Platform barriers of the target | **No** | G-08 |
| Compatible launch and configuration | **No** | No open task found; a host would have to report it |
| Target can reserve space, records, pins, queues | **No** | A report from each host; reserves tied to the transfer image |
| A distinct partner B' with reserve | **No** | Same report, from B' |
| Closure not blocked: serving-ready | **Partly**: blocks while an attached readiness gate is not serving-ready, and no daemon path reaches `SERVING` | Recovery chain up to `205` |
| Closure not blocked: pending reconfiguration, unknown continuity, partial discovery | **No** | Transition controller in the daemon |
| An attempt is active, or when the last one ended | **No**; none can exist today, so "none" is true | Handoff controller |

The five missing target facts stay false, so every target is ineligible and the
policy **can never propose** in the daemon. That is the intended safe state
(`TestPlacementPolicyUnprovenIsIneligible`). What runs is measure, collect and
evaluate, shown by the admin operation `placement`.

### B2. Actions of a handoff

`placement/handoff` has the controller, its log, the evidence store and 20
failpoints, tested with fake actions. No daemon package imports it. Its
configuration (`handoff/controller.go:68`) needs these parts:

| Action | Exists as library | Daemon supplies it? | Waits for |
| --- | --- | --- | --- |
| Start on a proposal | Policy decision | **No**: nothing acts on it | B1 |
| Attempt log and evidence on disk | Yes | **No**: not opened | The controller wiring |
| Reserve: etcd transaction | `handoff/coordinate.go:55`, `coord/closure.go:235` | **No**: the daemon's etcd client may only read (`coord/types.go:15`, `closure.go:239`) | A controller-level client and a decision on where the controller runs |
| Reserve: stop front-end admission, recall and drain views | Partly: the snapshot gate stops and drains A's admission (`normalnode/snapshot_gate.go:181`), for snapshots only | **No** | A replicated front end; G-08 for mounts |
| Close: every participant closes the old authority | `handoff/close.go:35`, `recovery/fence` | **No** close service or messages | That service; mounted domains are refused until G-08 (`fence/closer.go:215`) |
| Transfer: A exports, A' imports | `sequencer/transfer.go:58`, `transfer_import.go:60`, in memory | **No**: control kinds 21 and 22 and record kinds 20 and 21 have no codec, and there is no carrier | W6 slice 1; the image needs a closure checkpoint from real role state (`fb5`) |
| Transfer with open transactions | Refused | **No** | `8w3` |
| Install: the new authority replaces the old | In memory (`normalnode/transition_participant.go:176`) | **No**: the authority file takes a first install only (`normalnode/installer.go:31`) | Replacement of an installed authority (R17/R19) |
| Install: activate in etcd | `coord/closure.go:444` | **No**: controller level only, as for reserve | As for reserve |
| Reopen: acknowledged views, new routing, `SERVING` | Interface only | **No** | G-08, a replicated front end, `205` |
| Reconcile and cancel before close | Interface, controller rules | **No** | Close service, etcd access |
| Fall through to crash recovery after close | Interface only | **No** | `fb5` -> `gb5` -> `hb5` plus `ib5` -> `205`; fence executor `s15` |

A handoff that has closed the old authority and cannot finish needs crash
recovery. So even with every other part, a loop must not act before `205`.

### B3. What could be built now without a stand-in

| Piece | Facts are there? | Advice |
| --- | --- | --- |
| Counter checkpoint (`HFSNPCC`): keep the count chain over a graceful stop | **Yes**: own counters and the graceful stop are in the daemon | Not now. Without it a restart only makes rounds incomplete, which is safe, and there are no requests to count |
| Codecs for control 21, 22 and record 20, 21 | **Yes**: the Go types exist | Not now. Direction item 5 says no new codec work, and nothing could send a real image |
| Opening the attempt log at start, to report a left-over attempt | **Yes**, but always empty | No value before a controller exists |
| Target facts, handoff actions | **No** | Each needs a missing part above; building it now means a stand-in |

### Advice for lz3

Keep it open, marked blocked, with this order of need:

1. `fb5`, then the chain to `205`: checkpoints, `SERVING`, crash recovery.
2. A replicated volume behind a front end. NFS is the nearer one, because
   `nfsfront` can be wrapped. This also gives real counts.
3. Replacement of an installed authority (R17/R19).
4. W6 slice 1 (transfer path), then slice 2 (controller).
5. G-08, for mounted domains. Whether an NFS-served domain may close without
   it is not settled by what was read here.

Until 1 and 2 are done, the exchange that is merged is enough.

## Not checked

- Whether `fb5`, `gb5`, `hb5`, `ib5`, `s15`, `8w3` or `o55` changed outside this
  repository; the task database was not read.
- The load of a planned NFS run against the journal limits, so not how soon
  `NoSpace` would come.
