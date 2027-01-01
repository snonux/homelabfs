# Code tour, build and CI

Moved from the README's *Architecture* section (README.md lines
827-888 at commit `0be4d13a`, 2026-12-17, task s55); only relative links were
rebased. The design is in [Architecture](Architecture.md); test stages and
approvals are in [Test automation](Test-automation.md).

> Edited since the move (tasks `t55`, `u55`, `0l5`), so `status_log.py verify`
> no longer finds it byte-identical; the marker below stays for that tool. Task `d55` removed the
> retained-9p bridge packages and the guest kernel series (tag `last-9p`); the
> guest path is [local NFS](NFS-guest-path.md): the front end is
> `internal/nfsfront`, served by the daemon's off-by-default `nfs-serve`.

## Packages, build and CI

<!-- moved text below, unchanged except rebased links -->
The root Go module contains the daemon scaffold and implemented local packages:
[`internal/fsapi`](../internal/fsapi) supplies shared filesystem types and lifetime
primitives, [`internal/journal/record`](../internal/journal/record/README.md) supplies
the versioned journal codec, [`internal/journal/segment`](spec/Journal-segments.md)
persists verified streams, [`internal/storage`](spec/Storage-implementation.md)
supplies stable-ID backing primitives, and [`internal/apply`](spec/Apply-engine.md)
rebuilds an explicitly authorized genesis history into fresh roots.
[`internal/fsservice`](spec/Filesystem-service.md) implements a bounded local
filesystem service with journal-first mutations, gated reads, Unix permissions and
local handles/advisory locks; normal commit authority remains external.
The packages below `internal/checkpoint` supply the
[closure checkpoint](spec/Checkpoints-W3-producer.md) (verification, artifacts, store),
and [`internal/fuseadapter`](spec/FUSE-adapter.md) supplies a restricted
disposable direct-I/O frontend. Their validation profiles supply local evidence only.
`internal/transport` implements bounded authenticated peer sessions, `internal/coord`
isolates ownership allocation and admission policy storage with etcd and
simulation backends, `internal/cluster` validates static membership, placement
and node lifetimes, `internal/transactions` validates commit decisions against
the journal ledger, and `internal/normalnode` owns durable normal-node startup
ordering with the `internal/normalpublic` wire codec; none of them grant
serving authority. `internal/replication/delivery` derives async delivery
obligations and lag from durable evidence (R14); `internal/normalnode` uses it
behind `all_origin`; `internal/recovery` is the restart reconciliation of a
closure (R19). The distributed core is partly wired, off by default
(`all_origin`) and never run on the lab ([Direction](Direction.md)): sessions,
READY, the session carrier, authenticated formation (z45), asynchronous delivery
(R21) and readiness gating (R22). `internal/logicalview`
holds the bounded committed [owner RAM views](spec/Logical-views.md).
`internal/guestmount` reads and judges a guest's mount table and links nothing. `internal/nodemount` (Linux only, [CSI](spec/CSI.md)) mounts, checks and unmounts
the guest's NFS mounts; `internal/csirecord` keeps the host's stage records and
claims, and `internal/csihostapi` is the host's mTLS publication API over a
backend interface, with its client. `internal/csidriver`
([CSI driver](spec/CSI-driver.md)) holds the CSI services over that client and
`internal/nodemount`. The daemon links `csirecord` and `csihostapi`, off by default
([`nfs_csi`](spec/Configuration.md#nfs-csi)); `cmd/homelabfs-csi`, over
`internal/csicommand`, links `csidriver` and `nodemount` and is
[not in use](spec/CSI-deployment.md#state-of-the-command). `internal/failpoint` provides named
fault injection, `internal/vfs` supplies rooted local I/O and a deterministic
crash simulator, and `internal/labrunner` provides the external plan-bound test
controller. The [local daemon CLI](spec/Configuration.md) implements node/volume
initialization, inspection and restricted foreground FUSE validation with its
controlled self-client, and the off-by-default `nfs-serve`. Without `all_origin`
there is no replication or recovery between nodes; starting `homelabfs` without arguments returns a usage error.
The separate `tools/poc/` loopback module is a compatibility probe, not the
distributed core.

With Go 1.26.x and Mage installed, `mage build` writes Linux/amd64 and
FreeBSD/amd64 daemon binaries under `bin/`. Build the controllers separately with
`go build -o bin/hfs-lab ./cmd/hfs-lab` and
`go build -o bin/hfs-smoke-driver ./cmd/hfs-smoke-driver` (the driver's adapter,
`./cmd/hfs-smoke-adapter`, has its SSH transport and the reads of preflight and L01 so far); see the
[lab runner](Lab-runner.md), its [power-off and start in order](Power-cycle-harness.md), [one node away](One-node-away.md) and [Stage 2 smoke runner](Live-smoke-runner.md)
for their implemented boundaries and missing drivers/adapters. `mage behaviorBuild`
builds the fourth binary, `hfs-behavior`, for Linux/amd64 and FreeBSD/amd64 under
`bin/`; see the [portable behavior runner](Portable-behavior.md) for its
disposable single-node checks and limits.

`mage vet` and `mage lint` provide root-module static checks (lint reports a skip
if golangci-lint is absent). `mage test` runs the root-module unit tests;
`mage fuzzShort` discovers and runs the journal codec's four fuzz targets and
the transport frame decoder target for five seconds each with one worker.
Paul's standing approval of 2026-12-13 ([AGENTS.md](../AGENTS.md)) covers
test and lab runs; its hard rules stay. The [CI workflow](../.github/workflows/ci.yml) runs on manual dispatch
and pushes to `codex/linux-fuse-ci-20261029`. It runs vet, unit tests and both
cross builds, plus a runner/root [Linux FUSE matrix](Linux-fuse-ci.md)
against actual kernel mounts on disposable runners. The root job also runs
the controlled daemon behavior command. CI never starts the lab.
Local unit tests and the Linux kernel probes recorded in the
[FUSE binding decision](adr/0001-fuse-library.md) do not establish native
FreeBSD adapter readiness, distributed integration or live smoke success; those
validation gates remain open.
