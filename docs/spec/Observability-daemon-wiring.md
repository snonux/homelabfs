# Observability in the daemon: the metrics key (W5, task p15)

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
There is no network listener with or without it.

- The admin operation `metrics` is Read level, authorized like `status`, not
  audited and without control fields. Its reply is the one exception to the
  16 KiB frame: at most 1 MiB plus the newline.
- One sampler goroutine reads the daemon's state every 5 s and publishes an
  immutable snapshot. A scrape reads only that snapshot, so it never takes a
  journal, closure or view lock. If the state cannot be read (a lock held over
  slow storage), scrapes still answer and `homelabfs_snapshot_age_seconds`
  grows; `HomelabFSSnapshotStale` pages.
- `homelabfs metrics --config FILE --textfile DIR` is the textfile bridge. DIR
  must exist, contain no symlink component and not overlap the control, volume
  or mount directory. A failed or rejected scrape still replaces the node's file
  (`homelabfs_scrape_success 0`, no daemon samples) and exits 1. An interrupted
  one writes nothing. Running it every 30 s is the host operator's job; nothing
  here installs that.
- `homelabfs health --config FILE [--probe live|ready]` prints
  `{"live":..,"ready":..,"reason":..}` and exits 1 when the probed condition
  does not hold. `live` (the default) is a successful scrape and nothing else.
  `ready` is `serving_ready` of the volume's closure; the single-node daemon has
  no closure, so there it is the volume's admin state `SERVING`. A snapshot older
  than 15 s, or no source, is not ready. **Never kill a daemon because `ready` is
  false** ([Recovery](../Recovery.md)). Neither opens a gate.

## What the daemon emits

| Families | Source | `serve`, `mount`, `nfs-serve` | `replication-serve` |
| --- | --- | --- | --- |
| health | build, sampler | yes | yes |
| `homelabfs_admin_state` | `fsservice.Status` | yes | from the closure status |
| other readiness families | `recovery.Status` of the installed closure | absent | with `all_origin_readiness` |
| frontier, retention and lag, placement | none wired | absent | absent |

With `all_origin_readiness`, a node without an installed authority that names
the volume, and a closure that reported nothing, read `recovery_ready` and
`serving_ready` 0; phase, hold and operator families are then absent, because an
unknown status claims none. Without that key readiness is absent, not 0.
`homelabfs_restart_phase_seconds` stays absent: the status has no entry time.

**Alerts on absent families cannot fire.** Until the remaining slices land, the
retention, lag, admission, journal dataset, frontier and placement rules are
silent, which does not mean healthy. No rule notices a node whose textfile was
never written: the stale-file rule needs a first run.

## Alert rules

Two rules are new in [homelabfs.rules.yml](../ops/alerts/homelabfs.rules.yml):

| Rule | Expression | Default |
| --- | --- | --- |
| `HomelabFSSnapshotStale` | `homelabfs_snapshot_age_seconds > 60` | 5m (page) |
| `HomelabFSVolumeBlocked` | `homelabfs_admin_state{admin_state="BLOCKED"} == 1` unless `homelabfs_operator_needed == 1` | 0m (page) |

The file is checked offline only (`TestRuleFilePromtool` runs promtool when it is
on PATH or in `HOMELABFS_PROMTOOL`). It is installed in no Prometheus.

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
