# Stage 2: live f3s end-to-end smoke tests

[Stage 1 native integration](Integration-tests.md) · [Approval and automation](Test-automation.md) · [Deployment compatibility](Deployment-tests.md)

> **2026-12-17, aligned by task `c55`:** the guest path is now a local NFS
> mount from the HomelabFS daemon on the guest's own FreeBSD host, with the
> stock Rocky kernel ([plan](NFS-guest-path.md)). 9p, the custom kernel and
> zq3 ended then and their code is removed (tag `last-9p`); zq3 was superseded, not
> passed (best run r40). Text marked
> *Historical (9p)* describes the removed path and stays as record. What has run on the lab is in the
> [README](../README.md) status.

The [Stage 2 runner](Live-smoke-runner.md) implements local planning, a pinned
deployment-adapter protocol, bounded Rocky probes, evidence validation and
failure preservation. Deployed management/inspection APIs and their adapter
remain required inputs; no live execution is implied. The replica checks (L07, L08
and replica readiness in L01) cannot pass today, because a volume served over NFS has
no replicas yet ([what is missing](Live-smoke-runner.md#remaining-slices-of-the-adapter-cw3)).

## Entry conditions

Stage 1 must pass for the candidate release. Deploy validated HomelabFS artifacts for dedicated canary volumes on the selected FreeBSD f3s hosts under a separately authorized installation plan. Preserve production workloads, PVs and NFS services; only synthetic canary data is allowed. Then prepare a live smoke plan and obtain **explicit approval for Stage 2**. Deployment finishing does not start tests automatically. Run this stage through scripts, with no LLM in the execution loop.

Test from each participating Rocky VM using its actual deployed kernel, transport, permissions, and mount configuration:

```text
Rocky test process → stock-kernel NFSv3 mount → host-only network → HomelabFS daemon on the same host (NFS front end) → ZFS + configured replicas
```

*Historical (9p):* the path was `Rocky test process → deployed 9p mount → bhyve →
host HomelabFS FUSE → ZFS + configured replicas`.

This complements the native integration suite: it catches wrong packages, unsupported guest kernels, misconfigured exports, credential issues, and publication/readiness mistakes on the real infrastructure. It does not replace the lab's fault-injection tests.

## Isolation and preflight

Provision dedicated run-owned smoke volumes using the real HomelabFS management path. Do not place temporary files in an application's existing volume. Give each participating host a local-primary test volume so normal test I/O follows the intended locality model. Use unique run IDs, quotas, numeric test users/groups, and bounded byte/operation/time limits declared in the approved plan.

Before writing, scripts verify mount identity end to end, expected volume ID and epoch, ServingReady at the guest's colocated host ([CSI decision D3](spec/CSI.md#decisions)), replica readiness, installed versions, kernel capabilities, and space/headroom. A directory existing or `mountpoint` returning true is not sufficient. Fail before writes if the guest path could reach a raw backing tree, empty fallback directory, incorrect volume, or a host that is not ServingReady.

The runner stores its oracle and report outside the smoke volumes. No default reboot, forced unmount, daemon kill, network partition, physical-host shutdown, emergency-mode change, or production-volume ownership transfer is part of live smoke testing.

## Scripted smoke matrix

| ID | Check | Expected result |
|---|---|---|
| L01 | Inventory each real FreeBSD host and Rocky guest; verify the expected NFS path ([what the mount must be](Live-smoke-runner.md#the-nfs-mount-check)) | Approved versions and identities match; another server, export or version, a soft mount and an unavailable mount block testing |
| L02 | Create, write, fsync, reopen, read and checksum in each dedicated local-primary volume | Correct bytes; bounded completion time; no premature readiness |
| L03 | mkdir/rmdir, rename replacement, truncate, hard link, unlink-open | Required filesystem semantics preserved through the deployed path |
| L04 | UID/GID, mode changes, permitted and denied access using the selected test identities | Credentials and permissions preserved; unauthorized access denied |
| L05 | Two test processes contend on flock/fcntl; writable mmap plus flush/sync | Supported lock domain (one guest, `nolock` on the NFS path) and mmap behavior hold on the actual guest mount |
| L06 | Small SQLite DELETE/WAL transactions with FULL sync, close/reopen and integrity check | Committed state and integrity checks pass; no production database touched |
| L07 | Observe received/durable/applied positions for smoke-volume writes and wait for async catch-up | Sync acceptance follows the contract; every configured replica reaches the expected checkpoint within the test budget |
| L08 | Verify replica state through a supported inspection/checkpoint mechanism | Expected content and metadata at a common committed point; do not mount passive replicas for ordinary stale reads |
| L09 | Run a small bounded mix of independent file I/O on the smoke volumes and inspect health metrics | No errors, unexpected cluster degradation, unbounded lag, or resource growth; not a saturating benchmark |
| L10 | Remove run-owned smoke objects/volumes through supported APIs and verify cleanup | No smoke residue; production volume state and service health remain unaffected |

For L07/L08, define the necessary administrative observability API during implementation. Missing replication evidence is a test failure or explicit unsupported gate, not permission to assume replicas are current. Poll with deadlines rather than arbitrary sleeps.

The Stage 2 baseline profile targets real Rocky guests through adapter-managed probes; the controller and pinned deployment adapter run locally. It does not depend on changing any application deployment. Kubernetes smoke profiles are unsupported and rejected by the runner. A future optional profile would need to run a disposable pod using only a smoke PVC, verify the published path, and remove its own resources before it could claim Kubernetes publication coverage.

## Completion and escalation

Scripts capture a per-guest/per-volume result, versions, checksums, operation history, replication positions, health before/after, and cleanup status. Success requires all selected checks and cleanup to pass. A failure stops acceptance of that canary profile and preserves evidence; do not automatically repair live storage or restart workloads.

The NFS path gives up the recall of guest caches: another node can briefly read
old data, for about 1 s with the deployed mount options
([NFS6 result](NFS6-result.md)). Smoke checks across guests must not
assume immediate visibility.

Automatic failover under node crashes, stale-mount recovery, emergency mode, and destructive Kubernetes lifecycle scenarios belong to Stage 1 where applicable or to separately approved isolated deployment exercises. Routine live smoke tests demonstrate that the deployed end-to-end path works without proving every failure mode. A planned owner transfer on a smoke volume can be added later as an explicit profile, not silently included in the baseline.

Passing this suite demonstrates only the selected canary profile. Report isolated
[deployment exercises](Deployment-tests.md#deployment-and-physical-host-acceptance)
separately, including untested physical failure properties. Production migration
and NFS retirement are outside this project regardless of test results.

No live deployment or smoke execution is performed by this plan. See [Packaging and rollout](Packaging-and-rollout.md) for distribution of the artifacts that both stages validate.
