# HomelabFS

<img align="right" src="docs/homelabfs-logo.png" alt="HomelabFS logo: three rose-colored angular paths interlock around a central hexagonal volume, forming a geometric knot that represents replication." width="180" height="180">

**Validation phase — the single-node local core is implemented and was tested from a VM over 9p (zq3, best run r40). The way into the VM now moves to a local NFS mount, served by the daemon itself; its first lab window with hard mounts passed (2026-12-23). Parts of the distributed protocol exist, switched off by default and never run on the lab.**

HomelabFS is a planned distributed filesystem for the f3s homelab: local ZFS
storage on FreeBSD hosts, with replication and workload failover written in
Go. Each workload owns an independent volume. Any admitted node may accept
reads and writes for any volume; a preferred owner holds committed changes in
memory and is periodically moved toward the host with the most requests
([ownership policy](docs/Cluster-and-ownership.md#periodic-ownership-reconsolidation)).
This project implements and validates it on disposable lab and canary volumes
only. Production migration and NFS retirement belong to a separate future
project. Read [why HomelabFS exists](docs/Motivation-and-goals.md).

## Status

As of 2026-12-23: the guest path moved from 9p to a
[local NFS mount](docs/NFS-guest-path.md) with the stock Rocky kernel (Paul,
2026-12-17); the 9p code is removed (tag `last-9p`). **NFS guest gate
(G1-G10): [passed on the lab](docs/lab/results/20261223-guest-gate-r9/README.md) on
2026-12-23, single node, no canary yet.** The NFS front end (`internal/nfsfront`,
served by the daemon's off-by-default `nfs-serve` command) works off the lab, on
a loopback Linux kernel client: NFS1 ended in GO (7 of 7 runs), NFS2 passed 23 of 23 steps;
NFS4 handles, STALE, JUKEBOX and revocation fencing pass their kernel-client
script ([result](docs/NFS4-result.md)). **zq3, closed:** high-water mark
T1-T4, T6-T10 and T11 (weaker) in
[r40](docs/lab/results/20261216-zq3-r40/README.md) (2026-12-16); T5 never
passed. **Storage core:** the design is decided
([Storage core](docs/design/Storage-core.md)); steps S2 (lazy plan),
S3 (block checksums, verify on read) and S4 (file list in the index) are
implemented; S5 (store reuse at restart) and S6 (journal trim) are partly built
and switched off. **Distributed core:** no part
runs in the default daemon; behind the off-by-default `all_origin` switch,
sessions, READY, the session carrier, authenticated first-start formation
(z45), asynchronous delivery (R21) and readiness gating (R22) are wired, and
three writing nodes work in simulation (R20); none of it has run on the lab.
The [progress report](docs/Progress-report.md) has the detail and the
estimate; older status entries are in the
[status log](docs/Status-log.md) (history).

## Architecture

![HomelabFS architecture](docs/HomelabFS-architecture.svg)

The default deployment has three storage nodes and three replicas per volume.
A normal write is acknowledged once the originating node has journaled it
durably and a second host holds it in memory (the preferred owner, or the
owner's partner for an owner-origin write); delivery to the remaining replica
is asynchronous but mandatory. Normal operation needs two ready replicas;
emergency mode lets one designated node serve after the others are fenced.
etcd is planned for ownership and configuration only, off the I/O path. The
[architecture overview](docs/Architecture.md) has the full design; the
[code tour](docs/Code-tour.md) maps it to packages.

## Access path

Rocky Linux Kubernetes workers run in bhyve VMs on the FreeBSD storage hosts:

```text
Pod persistent volume
  → Rocky kernel NFSv3 client (stock kernel)
  → host-only network
  → NFS front end in the FreeBSD HomelabFS daemon
  → local ZFS and peer replication
```

This path is [being built](docs/NFS-guest-path.md); it replaced virtio-9p on
2026-12-17. The guest never accesses the raw backing directory.

## Build quick start

With Go 1.26.x and [Mage](https://magefile.org) installed:

```sh
mage build   # Linux and FreeBSD amd64 daemons under bin/
mage vet     # static checks; mage lint when golangci-lint is installed
mage test    # root-module unit tests
python3 tools/docs/check_readme_size.py   # docs checks, see Test automation
```

Lab and smoke controllers, the behavior runner and CI are described in the
[code tour](docs/Code-tour.md) and [test automation](docs/Test-automation.md).
Lab work follows [AGENTS.md](AGENTS.md) and
[lab operations](docs/Lab-operations.md).

## Documentation

All Markdown is listed in the [documentation index](docs/Index.md), by
audience and topic, with a size class per document. Load only what a task
needs.

- **Get started:** [motivation](docs/Motivation-and-goals.md),
  [direction](docs/Direction.md), [progress report](docs/Progress-report.md).
- **Use:** [before use on real machines](docs/Deployment-readiness.md#before-use-on-the-real-machines),
  [NFS guest path](docs/NFS-guest-path.md),
  [Kubernetes canaries](docs/Kubernetes-and-migration.md),
  [filesystem semantics](docs/Filesystem-semantics.md).
- **Understand:** [architecture](docs/Architecture.md),
  [replication](docs/Replication.md), [recovery](docs/Recovery.md),
  [emergency mode](docs/Emergency-mode.md), [security](docs/Security.md),
  [storage core](docs/design/Storage-core.md).
- **Build and test:** [code tour](docs/Code-tour.md),
  [test automation](docs/Test-automation.md),
  [lab operations](docs/Lab-operations.md),
  [integration tests](docs/Integration-tests.md).

## License

HomelabFS is licensed under the [BSD 3-Clause License](LICENSE). See [third-party notices](THIRD_PARTY_NOTICES.md) for dependency licenses.
