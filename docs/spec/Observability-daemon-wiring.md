# Observability in the daemon: the metrics key (W5, task p15)

> **What:** which metrics and alerts the daemon wires today, behind one key.
> **When:** before you turn metrics on, change a family or an alert, or ask why
> a volume warns. **Sections:** turning it on, what the daemon emits, what
> it says of its use and its host, alert rules, when a volume fills its history, remaining slices. The summary is not
> normative.

Part of [Observability](Observability.md), which stays normative for families,
labels, the bridge merge and the alerts. This part says what the daemon wires
today, off by default. Decisions here are defaults taken under Paul's standing
rule (fail closed, smallest scope).

## Turning it on

`"metrics": true` in the daemon's configuration ([Configuration](Configuration.md)).
With `all_origin` it needs `all_origin_admin`, whose socket answers it; `serve`,
`mount` and `nfs-serve` answer on the per-volume socket. `nfs-serve
--refuse-all` has no admin socket, so its scrape fails. Without the key there is
no sampler and `metrics` stays an unrecognized operation, denied and audited.
There is no network listener with or without it. One thing is kept with the key
absent: the worker's progress mark, one clock read and two atomic stores per
operation, which nothing then reads. So is the sum of the used bytes.

- The admin operation `metrics` is Read level, authorized like `status`, not
  audited and without control fields. Its reply is the one exception to the
  16 KiB frame: at most 1 MiB plus the newline.
- One sampler goroutine reads the daemon's state every 5 s and publishes an
  immutable snapshot. A scrape reads that snapshot and one atomic, the start of
  the worker's operation, so it never takes a journal, closure or view lock.
- Two ages say whether the answer means anything; `HomelabFSSnapshotStale` pages
  for either:
  - `homelabfs_snapshot_age_seconds` grows when the sampler is stuck, for
    example behind `replication-serve`'s replication lock. The single-node
    daemons' sampler takes only locks that are never held over I/O.
  - `homelabfs_operation_age_seconds` grows while the volume's worker is in one
    operation, and is 0 while it is idle. Under `serve`, `mount` and `nfs-serve`
    this is the only sign of a hung disk: the service's status never waits for
    storage, so the snapshot stays fresh and keeps saying `SERVING`. A hang in a
    background check shows only once an operation waits for it.
- Stopping the daemon waits, without a bound, for a sample in progress. No
  known path makes one hang; a stuck sampler would delay the stop, never a scrape.
- `homelabfs metrics --config FILE --textfile DIR` is the textfile bridge. DIR
  must exist, contain no symlink component and not overlap the control, volume
  or mount directory, nor the `dir` of an `nfs_csi` file. It must belong to the caller or root and be writable by
  its owner only (a sticky directory is refused too): the bridge runs as the
  daemon's UID, normally root, and whoever can write there could replace its
  files. An exporter with another account needs read access only. A failed or rejected scrape still replaces the node's file
  (`homelabfs_scrape_success 0`, no daemon samples) and exits 1. An interrupted
  one writes nothing. Running it every 30 s is the host operator's job; nothing
  here installs that.
- `homelabfs health --config FILE [--probe live|ready]` prints
  `{"live":..,"ready":..,"reason":..}` and exits 1 when the probed condition
  does not hold. `live` (the default) is a successful scrape and nothing else.
  `ready` is `serving_ready` and `serving_admitted` of the volume's closure; the
  single-node daemon has no closure, so there it is the volume's admin state
  `SERVING`. Not ready either: a snapshot older than 15 s, a worker in one
  operation for more than 15 s, no source for the state or an age, and under
  `nfs-serve` a held or closed domain or no open listener. All but the operation
  age are sampled, so they show up to 5 s late. For `serve` and `mount`, `ready`
  says nothing about the mount itself. **Never kill a daemon because `ready` is
  false** ([Recovery](../Recovery.md)). Neither opens a gate.
- What `ready` cannot see: a hang before the worker's queue, for example inside
  the NFS front end, leaves the worker idle and `ready` true. Operations that
  each take just under 15 s stay ready too, however long the queue behind them.
- With [`nfs_csi`](Configuration.md#nfs-csi) the front end serves only while the
  claim is current as well. So a volume that is not staged, or whose claim is not
  verified yet, is live and not ready; no rule pages for that. The host API's own
  readiness (whether a Stage may be sent) is another condition: it is true for an
  unstaged volume. `metrics` opens no socket beside the host API's.

## What the daemon emits

| Families | Source | `serve`, `mount`, `nfs-serve` | `replication-serve` |
| --- | --- | --- | --- |
| health | build, sampler | yes | yes |
| `homelabfs_operation_age_seconds` | `Service.OperationAge` | yes | absent (no volume worker) |
| `homelabfs_frontend_serving` | listener, `nfsfront.Authority`, with `nfs_csi` the claim gate | `nfs-serve` only | absent |
| `homelabfs_csi_guest_refused` | the last CSI `Stage` | `nfs-serve` with `guest_vm` only | absent |
| `homelabfs_admin_state` | `fsservice.Status` | yes | from the closure status |
| history use, unreclaimable orphans (`ec5`) | `fsservice.Status.History`, also `history` in the admin status | yes | absent (no volume worker) |
| `homelabfs_used_bytes`, `homelabfs_disk_bytes`, `homelabfs_history_disk_bytes`, `homelabfs_disk_age_seconds` | [below](#what-the-daemon-says-of-its-use-and-its-host) | yes | absent (no volume worker) |
| other readiness families | `recovery.Status` of the installed closure | absent | with `all_origin_readiness` |
| `homelabfs_journals_left` | `Node.MetricsObservation` | absent | with `all_origin_retention`, while a round runs |
| frontier, retention and lag, placement | none wired | absent | absent |

With `all_origin_readiness`, a node without an installed authority that names
the volume, and a closure that reported nothing, read `recovery_ready`,
`serving_ready` and `serving_admitted` 0; phase, hold and operator families are then absent, because an
unknown status claims none. Without that key readiness is absent, not 0.
`homelabfs_restart_phase_seconds` stays absent: the status has no entry time.

**Alerts on absent families cannot fire.** Until the remaining slices land, the
retention (except `HomelabFSJournalsLeftLow`), lag, admission, journal dataset, frontier and placement rules are
silent, which does not mean healthy. No rule notices a node whose textfile was
never written: the stale-file rule needs a first run.

## What the daemon says of its use and its host

Members of `nfs-status`, at its top level and in `host`; the first four also as
`homelabfs_` families. A member that is not known is **absent, never 0**. No
question scans the volume or waits for the worker or a disk.

| Member | Meaning |
| --- | --- |
| `used_bytes` | What counts against `logical_bytes`, as in `df` on the guest: the sizes of all files, with holes, and of removed files until they are reclaimed. Current: copied before each answer to a command. |
| `disk_bytes` | Blocks that the volume's directory takes, without the history: the present workspace, those of earlier starts (each start without `trim` leaves one, unless [`remove_old_workspaces`](Durability/06-old-workspaces.md) is on) and the reservations. |
| `history_disk_bytes` | Blocks that the journal's history takes. It grows with every write, also when `used_bytes` does not. |
| `disk_age_seconds` | How long ago the look for these two began. |
| `reserve_bytes` | How much must be free on that disk for a command that grows the volume, besides what the command itself takes; below it such a command gets `NO_SPACE` ([the reserve](Durability/05-full-dataset.md)). As of the last command. What is left to grow is `host.fs_free_bytes` less this, as old as that one is. No metric. |
| `old_workspaces_removed`, `old_workspaces_kept` | How many workspaces of earlier starts this daemon removed, and how many stay beside its own, with the reason in the log ([rule](Durability/06-old-workspaces.md)). No metric. |
| `host.boot_id` | The kernel's random ID of this boot, 32 hexadecimal digits. Another one: the host was started again. |
| `host.daemon_uptime_seconds` | How long this daemon runs, not the host. |
| `host.daemon_memory_bytes` | What the daemon's Go runtime holds now. |
| `host.daemon_memory_peak_bytes` | The most memory the kernel saw this process use. It never falls. |
| `host.fs_total_bytes`, `host.fs_free_bytes` | The file system of the journal, as this daemon may use it. On ZFS the total is what the data set uses and may still use: a quota limits it, and so does what others take from the pool. Which of them does, the daemon does not know. |
| `host.fs_age_seconds` | How long ago the file system was asked. |

- **The disk is asked in the background**, by two goroutines, so a long look at the
  directories delays no question to the file system: that one comes every 10 s, the
  look every minute. The look reads the names and sizes of the files
  of the present workspace and the journal, never their contents, and takes at most
  a hundredth of the time, so after one of over 1.8 s `disk_age_seconds` can pass 180; earlier
  workspaces are read once, and again when some were removed. If a question hangs or is
  refused, the last answer stays and its age grows: check the age. A young answer
  does not prove a healthy disk: a suspended ZFS pool answers from memory (seen 2027-01-01 with `df`).
- **After an unclean stop** `used_bytes` is exact: a start counts it from what it recovered,
  so it is the sum of the recovered files. It can differ from the last answer
  before the stop by commands that were not acknowledged. The disk numbers
  are not carried over: they are absent until the first look, and the
  workspace that the stop left behind then counts in `disk_bytes`.
- Disk numbers are blocks, so compression makes them smaller than the data. ZFS
  brings them up to date some seconds after a write; snapshots and copies are in none.
- A blocked volume keeps its last `used_bytes`.
- **Nothing here judges.** The daemon says nothing about other services, the pool's
  health or the rest of the host's memory. Compare two answers: the same `boot_id`
  and a grown uptime are the same run of host and daemon.
- They are there under `nfs-serve`, and with `metrics` on; else nothing looks at the disk.
- `replication-serve` has them in `nfs-status` with [a lab mount and `all_origin_admin`](../design/Lab-mount.md#what-a-node-says-of-its-export). There
  `history_disk_bytes` is `normal-journal` in the control directory and `disk_bytes` the rest of that directory. `used_bytes` is only at node A, with
  catalog and receipts, so it is no number of `df`. The reserve and the old workspaces are not there.

## Alert rules

The rules for these families in [homelabfs.rules.yml](../ops/alerts/homelabfs.rules.yml):

| Rule | Expression | Default |
| --- | --- | --- |
| `HomelabFSSnapshotStale` | `homelabfs_snapshot_age_seconds > 60` or `homelabfs_operation_age_seconds > 60` | 5m (page) |
| `HomelabFSVolumeBlocked` | `homelabfs_admin_state{admin_state="BLOCKED"} == 1` unless `homelabfs_operator_needed == 1` | 0m (page) |
| `HomelabFSHistoryFilling` | `homelabfs_history_use / homelabfs_history_growth_limit` above 0.8 (warn) or 0.95 (page) | 0m |
| `HomelabFSOrphansUnreclaimable` | `homelabfs_unreclaimable_orphans > 0` | 1h (warn) |

Operations of 15 to 60 s, also many in a row, make the volume not ready but page
nobody. That gap is a choice of thresholds, left for later calibration.

The file is checked offline only (`TestRuleFilePromtool` runs promtool when it is
on PATH or in `HOMELABFS_PROMTOOL`). It is installed in no Prometheus.
The rules of the NFS export supervisor and its own textfile: [Alarms](CSI-supervisor.md#alarms).

## When a volume fills its history

`HomelabFSHistoryFilling` names the limit. At 100 % of its growth limit every
write and create gets `NO_SPACE`; removes go on until the limit itself, at least
256 of them on an [NFS volume](../NFS-guest-path.md). The key [`trim`](Configuration.md#trim) lets the journal drop what a checkpoint
covers; it is off by default and has passed no lab window. Without it deleting
files uses up more history and a restart gives nothing back. What to do depends on the limit:

- `bytes`, `segments`: raise `nfs_logical_bytes` (at most 128 MiB) and restart;
  both limits grow with it. Keep it: a start refuses a history over its limits.
  At 128 MiB already, copy to a new volume as below.
- `operations`, `frames`: no key changes them. **Copy the data to a new volume
  and retire this one.** The copy always works: a full volume can be read
  completely, as often as needed and also after restarts
  ([xc5](Durability/04-reads-of-a-full-history.md)). Plan it before the 80 %
  warning all the same. While there is room, the first read of each file after a
  start uses 2 operations of the history that writes need, so a copy, a backup
  or a `grep` of many small files can itself fill the volume for its writers. With
  `nfs_unpinned_reads` (off by default) reads use none.
- `reservations`: files the daemon could not remove. Check that disk, restart.

A fast writer fills a volume between two scrapes, and with few segments the last
one can take the use from 92 % to 100 %: then the page comes when writes already
fail. `NO_SPACE` with a low use here has another cause: logical bytes, 4,096
objects, names, pins or lookups.
`HomelabFSOrphansUnreclaimable` is no danger to data: those removed files keep
their space because the history has no room for their reclaim, and a binary from
before `2c5` does not start such a volume. A start with a larger history limit
reclaims them (`ac5`), and so does a start after a trim. Where neither is
possible and the space matters, copy to a new volume too.

## Remaining slices, in order

1. Retention, replica lag, queue and journal dataset families, after `fb5`
   configures delivery and retention in `replication-serve`. The retention loop
   must publish its last `retention.Input` and `Report`; `RetentionObservation`
   has neither.
2. Placement and original request families, after the summary exchange and
   collector of [W6](Preferred-owner-W6-wiring.md#not-done): its counters exist,
   but give no closed round and no cumulative per-kind total yet.
3. Frontier families, `homelabfs_authority_changes_total` and the phase entry
   time, once the daemon publishes `NormalFrontier` records and phase entry.
4. Deployment, outside this project's scope: the periodic bridge run and the
   rule file in Prometheus, with the ZFS series names mapped.
