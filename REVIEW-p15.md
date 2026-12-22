# Review p15 (independent; drop at merge)

Reviewed: code commit `1392aad`. In progress, first findings.

Review round 1 for p15

## BLOCKING

- **B1. `ready` is true while the volume is hung, and the stale-snapshot
  protection cannot fire on the single-node daemon.**
  `internal/daemoncli/metrics.go:75-88`, `internal/fsservice/status.go:26-40`,
  `internal/metrics/probe.go:49-55`, `docs/spec/Observability-daemon-wiring.md:20-24`.
  `Service.Status()` never waits for storage: it returns the last status the
  worker published. If the worker hangs in an fsync, the sampler keeps
  succeeding every 5 s and stamps the old state with a new age.
  Probe: worker blocked at the journal's `before-sync` for 17 s (longer than
  `SnapshotMaxAge`), then:

  ```
  health --probe ready -> exit 0 {"live":true,"ready":true}
  homelabfs_snapshot_age_seconds 0.003442739
  homelabfs_admin_state{admin_state="SERVING"} 1
  status: SERVING, wait reason "local-journal-flush"
  ```

- **B2. The textfile write can make any file of the daemon's UID world-readable.**
  `internal/metrics/bridge.go:236` (older code, first made reachable by
  `runMetrics`). `os.Chmod(tmp.Name(), 0o644)` follows a symlink, after the
  file was closed. Whoever can write in the textfile directory can replace the
  temporary file by a symlink during the fsync. Probe: a goroutine doing that
  turned a 0600 file outside the directory into 0644 on the first run.

Verdict so far: BLOCKED
