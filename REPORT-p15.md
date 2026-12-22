# Report p15: metrics and health in the daemon, first slice (drop at merge)

Branch `claude/homelab-fs-cloud-task-svnadz`, head before this report `c4a4ba6`.
Code commit `1392aad`; `7e53798` merges main with q15 and 9b5; `c177f45` is a
docs fix; `c4a4ba6` merges main `2979fa3` (fence store only).
Worker host (`uname -n`): `vm`.

## What changed

- **Key `metrics`**, off by default. With `all_origin` it needs
  `all_origin_admin`. Works in `serve`, `mount`, `nfs-serve`, `replication-serve`.
- **Admin operation `metrics`** (Read level, not audited, reply at most 1 MiB).
  One sampler goroutine publishes a snapshot every 5 s; a scrape reads only that.
  No network listener.
- **`homelabfs metrics --config FILE --textfile DIR`**: the textfile bridge.
- **`homelabfs health --config FILE [--probe live|ready]`**: JSON and exit code.
- **Emitted:** health families; the volume's admin state (single node); closure
  readiness (`replication-serve` with `all_origin_readiness`). An undefined
  closure status no longer claims phase, hold or operator state.
- **Alert rules:** `HomelabFSSnapshotStale` and `HomelabFSVolumeBlocked`, with
  promtool unit tests. Checked offline, installed nowhere.
- New code is in new files. Shared hunks: `config.go`, `cli.go`, `admin.go`,
  `w1keys.go`, `admin/server.go`, `admin/types.go`, `metrics/expose.go`,
  `metrics/collect_health.go`. `normalnode/node.go` and `cmd/homelabfs` untouched.
- Docs: `docs/spec/Observability-daemon-wiring.md` (new), short notes in
  Observability, Configuration and Administration.

## Proof

Red first, on unchanged code (the first test was a throwaway; its checks are now
in `internal/daemoncli/metrics_test.go`):

```
--- FAIL: TestRedMetricsKey
    loadConfig: configuration: unknown JSON key "metrics"; field names are case-sensitive
    metrics: unknown command "metrics"
    health: unknown command "health"
--- FAIL: TestRuleFileShape
    missing alert HomelabFSSnapshotStale
    missing alert HomelabFSVolumeBlocked
--- FAIL: TestEveryAlertHasAUnitTest (both alerts)
```

The other new tests were written with the code, not run red first. Ten
single-line mutations were tried instead; all are killed by a test now. Two
survived at first and led to a better test each.

| Check | Tree | Result |
| --- | --- | --- |
| `go build ./...`, `go vet ./...`, `GOOS=freebsd go build ./...` | `c4a4ba6` | pass |
| `go test ./...` | `7e53798` | pass |
| `go test -race`, every package depending on admin, metrics, normalnode or daemoncli, except the two below | `7e53798` | pass |
| `go test -race` admin, metrics, normalnode, daemoncli; plain fencebroker, emergency, labrunner, csidriver | `c4a4ba6` | pass |
| `go test -race` `replication/simtest`, `controlledruntime` (2374 s) | `1392aad` | pass, not repeated after the merges |
| new tests `-race -count=8` under load | `1392aad` | pass |
| promtool v0.305.0 `check rules`, `test rules`, `check metrics` | `7e53798` | pass |
| `golangci-lint` on the four changed packages | `7e53798` | 0 issues |
| `tools/docs` checks and their unit tests | `c4a4ba6` | pass |

`golangci-lint ./...` has 10 older issues in files this branch does not touch.
This report is not in `docs/Index.md`, so `doc_index.py check` fails until it is
dropped.

**Default path:** `TestMetricsKeyAbsentChangesNothing` compares both daemon
lifetimes: without the key no sampler, `metrics` denied and audited; the key adds
exactly one goroutine and no file, socket or listener. The existing
`TestNFSKeysAbsentChangeNothing` and `TestW1KeysAbsentChangeNothing` still pass.

## Crash points and failure cases

The feature writes no daemon state; the only file is the bridge's textfile.

Tested: stopped daemon; hung daemon (accepts nothing); crashed daemon with its
socket left behind; bridge interrupted in mid-scrape (writes nothing); state
reader stuck, with concurrent scrapes; failed collection; no snapshot yet; stale
or unknown snapshot age; volume blocked for good; no authority, closure without a
status, status forgotten, volume outside the authority; oversized, empty,
multi-line and foreign replies; restricted reader; a server with the accept-loss
frame path.

Not tested:

- A crash inside `WriteTextfile` (before or after the rename). It is SN13 code; a
  crash there can leave a `.homelabfs-*.tmp`, which node_exporter ignores and
  nothing removes.
- Shutdown while the sampler is stuck: close waits for it, as it does for the
  service itself.
- A full disk in the textfile directory; more than 16 parallel scrapes.
- FreeBSD at run time (compiled only), a real node_exporter or Prometheus, the lab.

## Decisions taken (safest default)

- No HTTP health endpoint: the spec decided against a listener.
- A sampler instead of reading at scrape time, because node state sits behind a
  lock that an install holds.
- `ready` needs a snapshot of at most 15 s; missing evidence is not ready. `live`
  is a successful scrape only.
- A failed scrape still replaces the textfile (`scrape_success 0`) and exits 1.
- Single-node `ready` uses the admin state `SERVING`, since it has no closure. It
  does not look at the NFS authority: a drill hold still reads ready.

## Left open

Rules on families nobody emits yet cannot fire, and no rule notices a node whose
textfile was never written.

Remaining slices, in order:

1. Retention, replica lag, queue and journal dataset families, after `fb5`. The
   retention loop must publish its last `retention.Input` and `Report`.
2. Placement and original request families, after W6's summary exchange and
   collector; `q15` slice 1 gives no closed round or per-kind total.
3. Frontier families, authority changes and phase entry time, once the daemon
   publishes `NormalFrontier` records and the phase entry.
4. Deployment, outside this scope: the periodic bridge run, the ZFS series names
   and the rule file in Prometheus.
