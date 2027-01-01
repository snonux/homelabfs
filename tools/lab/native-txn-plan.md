# Native multi-mount transaction lab plan (SN25, not executed)

Status: plan and driver skeleton only, 2026-12-13. **Nothing here has run.**
Outdated since 2026-12-31: the guest path is NFS, and task u15 runs these cases beside real
NFS mounts of one volume with `tools/cloud/transactions.sh`. Kept as history.

The FUSE and VM runs are the W8 gate of the layer-3 plan. The plan is not
approved: running it needs the owner's explicit approval of a disruptive VM
window (AGENTS.md). The standing approval for routine verification batches does
not cover a new native scenario. No 9p: the Rocky/9p probe is separate and is
not part of this matrix.

## Preconditions (all open)

1. Multi-mount process identity is implemented. Today two mounts cannot share
   POSIX process ownership (`docs/spec/FUSE-adapter.md:24-30`).
2. The alias and mmap coherence gate (`docs/spec/Transactions.md:272-280`) has
   a verified adapter contract, or the profile refuses transaction admission
   with a capability error.
3. An all-origin transaction engine (SN23) and closure takeover (SN24) serve
   `fsapi.TransactionService` in the daemon. This needs the zq3 gate.
4. A native `txconformance.Target` adapter maps `AliasOps` onto real mounts
   and `Faults` onto approved lab scripts. `Snapshot` reads the service's
   admin view.
5. `go test ./internal/txconformance` passes at the commit under test.

## Topology

- `hfs-test0`, `hfs-test1` and `hfs-test2` (FreeBSD, 2 GiB each). Each guest
  runs its own FUSE daemon on its own ZFS pool.
- Three disposable run-owned canary volumes: the anchor `A`, the source `V1`
  and the destination `V2`. Each is mounted twice on one guest (two mounts,
  hence two kernel caches), and `V2` is also mounted on a second guest.
- No production data, no production PV, and never alongside the 12 GiB Rocky
  VM.

## Stages

| Stage | What | Evidence |
|---|---|---|
| P0 | Inspect actual VM state (`doas -n vm list`, `swapinfo -h`) and pin host keys from `docs/lab/f3-known_hosts` | preflight receipt |
| P1 | Create fresh run-owned canary volumes and seed `txconformance.DefaultFixture()` | seed snapshot, digests |
| P2 | `CrossMountPOSIX` between the two mounts of `V1`, and between `V1` and `V2` | EXDEV JSON |
| P3 | Families `rename`, `hardlink`, `negatives` and `duplicates` through the native target | case JSON, oracle log |
| P4 | `delayed-apply`, using the daemon's hold failpoint | case JSON |
| P5 | `closure-recovery`: crash after decision by normal daemon stop and restart. Never kill -9 Rocky; never force an unmount | case JSON, journal positions |
| P6 | `cache`: open mmap in a helper on mount 1, write through mount 2, then restart the daemon | case JSON |
| P7 | Normal unmount; remove only data from passing runs; preserve failures | cleanup receipt |

Every stage is bounded by the guard in `tools/lab/native-test-guard.py`. A
failed stage stops the run and preserves its resources.

## Driver

`tools/lab/native-txn-plan.py` prints this stage list as JSON (`--plan`).
`--check` verifies that every case family has a stage. The Go test
`TestLabPlanCoversEveryFamily` keeps the driver's family list equal to
`txconformance.Cases()`. Any other invocation, including
`--approved-run`, refuses to run and exits 2 until the preconditions above
are met and the driver is extended.
