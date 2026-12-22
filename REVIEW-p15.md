# Review p15 (independent; drop at merge)

Reviewed: code commit `1392aad`; the merged tip `4f97bf5` was tested too, and
the reviewed files outside `config.go` and docs are identical there.
`REPORT-p15.md` was read as claims only. No code was changed. The probes were
uncommitted Go tests in `internal/daemoncli`.

Review round 1 for p15

## Checks run

| Check | Tree | Result |
| --- | --- | --- |
| `go vet ./...` | both | pass |
| `GOOS=freebsd go build ./...` | `1392aad` | pass |
| `go test -race` admin, metrics, normalnode, daemoncli | both | pass |
| `golangci-lint` on the same four packages (daemoncli on the tip, without tests) | mixed | 0 issues |
| `check_doc_size.py`, `check_links.py --live` | tip | pass |
| `doc_index.py check` | tip | fails only for `REPORT-p15.md`, as the report says |
| `TestRuleFilePromtool` | tip | **skipped**: no promtool here, so the rule expressions were read, not executed |
| `crap-check.sh` | - | **not run**: the script is not on this host |
| `go test ./...` for all other packages | - | **not run** by me |

## BLOCKING

- **p15 B1. `ready` stays true while the volume is hung, and the stale-snapshot
  protection cannot fire on the single-node daemon.**
  `internal/daemoncli/metrics.go:75-88,110-115`, `internal/fsservice/status.go:26-40`,
  `internal/metrics/probe.go:49-55`.
  `Service.Status()` never waits for storage. It returns the status the worker
  published last. If the worker hangs, the sampler still succeeds every 5 s and
  gives the old state a new age.

  How to see it: open the volume with a `Segment.Failpoint` that blocks at
  `before-sync`, set `metrics`, dispatch one `Mkdir`, wait 17 s (longer than
  `SnapshotMaxAge`):

  ```
  health --probe ready -> exit 0 {"live":true,"ready":true}
  homelabfs_snapshot_age_seconds 0.003442739
  homelabfs_admin_state{admin_state="SERVING"} 1
  Service.Status(): SERVING, wait reason "local-journal-flush"
  ```

  The single-node reader takes only atomics and `pass.status`, a mutex never
  held over I/O. So under `serve`, `mount` and `nfs-serve` a stuck disk cannot
  age the snapshot, and no rule pages for it. These texts are therefore false
  for those daemons:
  - `docs/spec/Observability-daemon-wiring.md:20-24` ("a lock held over slow
    storage ... age grows; `HomelabFSSnapshotStale` pages");
  - the header comment of `internal/daemoncli/metrics.go:6-8`;
  - the `HomelabFSSnapshotStale` description in `homelabfs.rules.yml`.

  `TestMetricsSamplerStuckReader` does not show this, because it injects a
  blocking reader that the single-node daemon does not have.
  A fix needs evidence of worker progress (for example the age of the operation
  in progress, so that an idle worker is not called stale), a test with a really
  hung worker, and corrected text.

- **p15 B2. The textfile write can make a private file of the daemon's UID
  world-readable.** `internal/metrics/bridge.go:236`, reached through
  `internal/daemoncli/metrics.go:208`.
  `os.Chmod(tmp.Name(), 0o644)` works by name, follows symlinks and runs after
  the fsync and close. Anyone who can write in the textfile directory can swap
  the temporary file for a symlink during that window. The bridge must run as
  the daemon's UID, which is normally root, and `checkPath`
  (`internal/daemoncli/config.go:181`) checks neither owner nor mode.

  How to see it: a goroutine that replaces `.homelabfs-*.tmp` by a symlink to a
  0600 file outside the directory. The file became 0644 on the first run.

  Precondition: the directory is writable by another user, for example owned by
  the exporter's account. With a root-only directory there is no exposure. The
  line is older SN13 code, but this task is the first to run it. Fix: `tmp.Chmod`
  on the open file before the close; refusing a directory that others can write
  would also cover the rename.

## NON-BLOCKING

- **N1. `ready` is true while `nfs-serve` serves nobody.** After SIGUSR2 the
  probe answered `ready:true` while the `nfs` observation said
  `serving:false, domain_closed:true`, so every volume call gets JUKEBOX. By
  reading, the same holds before the listener opens and while the server closes.
  It follows the documented definition (admin state `SERVING`) and the report
  names it, but the report is dropped at merge and the wiring document does not
  say it. Best fixed together with B1; otherwise document it.
- **N2. `serving_ready` is not `Replication.Ready()`.** By reading, not probed:
  a node other than A with a SERVING closure and no session to A reads ready,
  while `readyLocked` refuses it. This follows Observability.md. The daemon
  already has the fact as `ServingAdmitted` (`readiness_admin.go`), so document
  the difference or use it.
- **N3. `MetricsObservation` drops the authority hash.**
  `internal/normalnode/metrics.go:38` uses `Status(closure)`, while serving uses
  `ServingReady(closure, hash)`. `Install` forgets old statuses and
  `ReportReadiness` refuses other hashes, so I found no daemon path to a wrong
  answer. Checking the hash would keep the two from drifting apart.
- **N4. Closing waits for a collection without a bound.** `metricsSampler.close`
  was still waiting after 5 s with a stuck collection. I found no new hang in the
  daemon: single-node collection cannot block, and in `replication-serve` the
  only installer is the dial loop, which `run` waits for before it closes the
  admin socket. The report says this; the wiring document does not.
- **N5. Silent clients.** 16 clients that send nothing delay the daemon's stop by
  at most the 2 s deadline (measured 1.95 s) and refuse other calls meanwhile.
  This is older behaviour, and only the daemon's UID or root can connect.
- **N6.** The task record has no `Red first:` annotation. The report has the
  output; copy it to the task before the report is dropped.

## Answers to the questions asked

| Question | Answer |
| --- | --- |
| Default path without the key | Unchanged: no sampler, no hook; `metrics` is denied and audited. `TestMetricsKeyAbsentChangesNothing` compares goroutines, files and the control directory. The two new command names exist, but refuse without the key. |
| Who may call `metrics` | Only the daemon's own UID, over the 0600 socket in a private directory, narrowed further by `Authorize` at Read level. Reads are not audited, like `status`. |
| Stuck lock, slow or hostile scraper | A scrape waits for no state lock, only for other scrapes being encoded. Startup takes the first sample before the loops run, so nothing contends. For stopping see N4 and N5. |
| Healthy or ready from missing or stale evidence | Missing evidence: no. No source, no age, another volume and garbage are all refused. **Stale evidence: yes, B1.** See also N1. |
| Sampler locks and order | Single node: `pass.status` only. `replication-serve`: `Replication.mu`, released, then `ReadinessGate.mu`. Elsewhere the order is `Replication.mu` then the gate, so there is no inversion. `drops` is guarded by the sampler's own mutex, taken only by scrapes. |
| Textfile write | Atomic (temporary file, fsync, rename, directory fsync); an interrupted run writes nothing. **Mode change is unsafe, B2.** |
| Labels and sizes | Labels are fixed enums, UUIDs and build strings; no free text. At most 16 origins, 2048 series and a 1 MiB reply. The request bound and all other reply bounds are unchanged. |
| Alert rules | Still only a repository file; nothing installs it, and the documents say so. |

## Verdict: BLOCKED

B1 and B2 are open.
