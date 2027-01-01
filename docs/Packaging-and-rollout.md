# Kernel, module, and daemon distribution

[Architecture](Architecture.md) · [PoC runbook](PoC-runbook.md)

> **What:** how the FreeBSD package is built, started, upgraded and tested, and the rules for
> releases (summary; the text below decides). **When:** before building, installing or publishing it.
> **Sections:** FreeBSD daemon build (boot order, upgrade and removal, the test in VMs), agreed
> direction, repository, kernel gate, artifact contract, rollout, bootstrap, status.

> **2026-12-17, aligned by task `c55`:** the guest path is now a local NFS
> mount from the HomelabFS daemon on the guest's own FreeBSD host, with the
> stock Rocky kernel ([plan](NFS-guest-path.md)). 9p, the custom kernel and
> zq3 ended then and their code is removed (tag `last-9p`); zq3 was superseded, not
> passed (best run r40). Text marked
> *Historical (9p)* describes the removed path and stays as record. What has run on the lab is in the
> [README](../README.md) status.

On the NFS path no custom kernel or kernel module is built or distributed: the
guest keeps its stock Rocky kernel and stock `nfs-utils`. The artifact this
project distributes is the FreeBSD HomelabFS daemon, which contains the NFS
front end (`nfs-serve`, off by default). Kernel and 9p module packaging below is *historical (9p)*. Whether
pkgrepo carries anything for Rocky on the NFS path, and how the stock kernel and
`nfs-utils` versions are pinned, is open, see [NFS-guest-path.md](NFS-guest-path.md).

## FreeBSD daemon build

From a clean checkout, run `mage freeBSDPackage` with Python 3, Go and an
already built pkg 2.10. The builder uses `/usr/local/sbin/pkg` or the absolute path
in `HFS_PKG`. It never invokes a bootstrap or install step. The only target is
`FreeBSD:15:amd64`. The target builds the daemon once, stages a lab package with
`pkg create` and prints its SHA-256 and path under `bin/freebsd-amd64/`. An
existing candidate is never replaced. Pin the Go and pkg toolchains for repeats.

The [manifest](../deploy/freebsd/manifest.json) records the ABI and capability
limits. The version suffix identifies the commit time and revision. The package
includes the full revision, Go build settings, linked dependencies and module
licenses and notices in `share/doc/homelabfs`. Keep the archive, checksum, build
log and source with its dependency locks offline. This unsigned build has no
installation scripts, configuration, keys or repository step. It makes no
claim of normal serving, all-origin readiness or owner RAM bootstrap.

### Boot order and refusal

The [rc service](../deploy/freebsd/homelabfs) defaults to `homelabfs_enable=NO`.
It calls the existing [export supervisor](spec/CSI-supervisor.md) as a helper,
using its `homelabfs_supervise_*` settings and disposable-validation mode.
It requires a separate site program at `/usr/local/libexec/homelabfs-boot-check`.
None is supplied. Missing checks or nonzero exits refuse readiness.

1. `zfs-unlocked` must verify the intended local pool and mounted datasets.
2. `identity-policy` must verify durable identity, promises and emergency policy.
3. `authority` must confirm reconciled authority and complete source coverage.
4. Start the supervisor, or check its process for `status`.
5. `mount-session-volume` must verify the live mount, session and volume for
   this supervisor and configuration. It is called one second after the supervisor
   started, so it must wait for the daemon itself, with a limit. At a boot the
   services after this one wait too. Failure leaves the supervisor for
   inspection. Stop still goes through its staged-volume protection.

Keep bhyve autostart and publication disabled. RC ordering alone cannot inhibit
a guest after a failed check. A future launcher must independently enforce
[the recovery rules](Recovery.md#bootstrap-checkpoints-and-safe-publication)
at publication time. A PID, directory or previous successful check cannot
release a guest.

`stop` also works on a service that `rc.conf` does not enable, as after `onestart`.
A host shutdown stops it in the same way and waits for it, so set
[both limits](spec/CSI-supervisor.md#the-service-files) on every host that starts it.

A second service, [`homelabfs_launch`](../deploy/freebsd/homelabfs_launch), is for the guests of a
[fence host](spec/Takeover/11-broker-process.md#how-a-guest-learns-its-launch): it writes which launch of the guest this is, into the file that `homelabfs_launch_out` names, which it deletes first at each boot. It is off (`homelabfs_launch_enable=NO`) and starts nothing.

Test the services with `python3 -B deploy/freebsd/test_package.py`
and `shellcheck deploy/freebsd/homelabfs deploy/freebsd/homelabfs_launch`. The unit tests substitute rc.subr and
the helpers. Guest publication remains unvalidated.

### Upgrade and removal

The package has no installation scripts: `pkg upgrade` and `pkg delete` neither stop
nor start anything. The site's check, `rc.conf`, configuration and volume stay.

- **In order:** unmount and unstage, `service homelabfs onestop`, `pkg upgrade`,
  `service homelabfs onestart`. Only this also replaces the supervisor.
- **With a mount:** after `pkg upgrade` the old programs go on. The new daemon starts with
  `/usr/local/libexec/homelabfs_supervise onereload`; first
  [look at the claim](spec/CSI-records.md#lost-claim-answers). The supervisor stays the
  old one until the next stop and start. A package from before 2026-12-27 cannot do this: its
  supervisor finds no program after the upgrade, and the guest gets `NFS3ERR_IO`.
- **Three nodes:** one after the other and with one takeover, [in this order](Upgrade.md). The package does not do it by itself.
- **Removal:** stop first. After `pkg delete` the export still runs, but its script is
  gone; install the same version again and stop it.
- Keep pkg's `HANDLE_RC_SCRIPTS` at its default, NO. With YES pkg itself stops the
  service at an upgrade, and starts only an enabled one again.

### The test in VMs

[`tools/cloud/package-vm.sh`](../tools/cloud/package-vm.sh) does all of the above with
real packages from a local repository, on a FreeBSD VM and with Rocky's kernel as the
NFS client. It also covers each refusal, reboots with the service enabled and not, a
check that fails at the boot, and a power cut below a mounted volume. The site's checks
and the claim store in it are made for the test.

## Agreed direction

*Historical (9p)* for kernels and modules.

Serve the required validated kernel or kernel-module RPMs through **pkgrepo.f3s.buetow.org**. Build once per supported target, test once as a release candidate, then install the same immutable artifacts on multiple nodes. Do not compile kernels or DKMS modules independently on every f3s workload node.

The current PoC uses prebuilt ELRepo kernel-lt RPMs. No custom kernel/module build has passed: the exact Rocky stock-source 9p build failed. For an ELRepo-based release, obtain and verify upstream RPMs once and publish the validated artifacts internally; recompilation is unnecessary. If we later port 9p modules or build a kernel, produce versioned RPMs centrally and use the same distribution flow. The supported canary artifact choice is still open.

## Fit with the existing f3s repository

The f3s skill describes an nginx service in the k3s `infra` namespace, serving package files from the current NFS-backed PV on f0. Rocky clients use:

```text
https://pkgrepo.f3s.buetow.org/rockylinux/9/x86_64/
```

The corresponding current backing path is `/data/nfs/k3svolumes/pkgrepo/rockylinux/9/x86_64/`, containing RPMs and DNF `repodata`. FreeBSD packages use the existing `/freebsd/FreeBSD:15:amd64/latest/` repository. Reuse the f3s packaging orchestration in `conf/packages/Makefile` and the established repository layout, adding a kernel/module packaging workflow rather than treating these as single-binary Go RPMs.

These details come from the f3s skill's package-repository architecture and client-setup references. They describe the existing infrastructure, not a HomelabFS publication already performed. Current Rocky custom-repository examples disable RPM signature checking; signing and client trust enforcement are pending in the wider f3s package plan. Kernel distribution should integrate with that work and must not silently claim the current repository already enforces signatures.

## Canary kernel decision gate

*Historical (9p)* where it names 9p modules or the ELRepo PoC. On the NFS
path the gate admits a stock kernel and `nfs-utils` set; see the NFS section of
the [kernel policy](spec/Kernel-policy.md#nfs-guest-path-2026-12-17).

The [canary kernel policy](spec/Kernel-policy.md) defines the artifact matrix,
target admission records, trust enforcement, pinning and offline rollback gates.
It admits no future target until complete artifacts and matching evidence exist.

On 2026-10-28 all three production r-nodes ran `5.14.0-687.60.1.el9_8.x86_64` and lacked `9pnet_virtio`; see [dated inspection](Deployment-readiness.md#observed-baseline-2026-10-28). The ELRepo PoC is not validation of the selected canary target. Specify the supported artifact matrix, enforced signature trust, pinning, security-update owner, revalidation triggers, offline rollback and fail-closed unsupported boots before the real-daemon guest compatibility gate. Validate SELinux and pod credential behavior with that artifact set. Kernel policy is an early task; publication and rolling installation remain separately gated operations.

## Artifact and compatibility contract

- Identify each release by OS major version, architecture, complete kernel release/ABI, configuration, patches, and package version. "Compile once" means once for each supported combination, not one module binary for every future kernel.
- For a full kernel, retain all matching runtime packages and dependencies: the tested ELRepo set includes `kernel-lt`, `kernel-lt-core`, `kernel-lt-modules`, and `kernel-lt-modules-extra`. Build/development packages belong on builders when needed, not every consumer.
- *Historical (9p):* for a module release, package the required 9p modules and enforce the tested kernel relationship. Do not assume the distribution's stable kABI covers all internal filesystem interfaces. Fail closed on unsupported kernels; do not force-load modules with mismatched symbols or versions.
- Record source URLs/checksums, source RPMs, patches, build environment, Go dependency locks where relevant, config, build logs, package checksums/signatures, and test results. Preserve upstream signatures when mirroring; sign custom RPMs with the established package-signing workflow. Private keys do not belong in Git, nginx, or the package PV.
- Also distribute the eventual FreeBSD HomelabFS daemon as a native package. The current passthrough binary is a PoC, not a production daemon release.

## Release and rollout procedure to implement

1. Build or import one candidate artifact set on a designated builder, verify provenance, and retain it in staging.
2. Prepare native HomelabFS integration in the disposable FreeBSD lab. Validate guest compatibility separately when those artifacts change: on the NFS path with the guest gate G1-G10 (passed once, [r9](lab/results/20261223-guest-gate-r9/README.md)); historically guest-kernel/9p compatibility. Re-run relevant tests for kernel/library updates; an unchanged package name is not compatibility evidence.
3. Publish immutable artifacts with generated DNF metadata and checksums through the existing package service. Promote only validated versions; retain a known-good rollback set. Verify client download and signature behavior before rollout.
4. Under a separately reviewed canary installation plan, install the pinned validated version on one eligible guest, retain its old kernel, and select a controlled test boot. (On the NFS path, which guest kernel this step installs or retains, and the rollback, are open, see [NFS-guest-path.md](NFS-guest-path.md) (NFS7).) Confirm health and rollback before any additional canary targets. A fleet-wide production kernel rollout is not implied. Do not reboot enough nodes together to violate storage or Kubernetes quorum.
5. After deployment, prepare a separate [live smoke run](Live-smoke-tests.md) from the real Rocky VMs using dedicated synthetic canary volumes. Deployment completion does not trigger tests automatically.
6. Run separate [isolated deployment exercises](Deployment-tests.md#deployment-and-physical-host-acceptance) for guest fencing, power lifecycle and restore. Report missing physical-host evidence separately. Revalidate bounded canary capacity for every run; no production workload migration is included.
7. Automate this through the f3s configuration repository after the package and signing flow is ready. Avoid silently advancing the storage kernel through an untested general upgrade. Track upstream security fixes and rebuild/revalidate centrally when required.

Version compatibility for rolling installation (which reader accepts which format, negotiation, whole-unit upgrade, no downgrade) is specified in [Versioning](spec/Versioning.md).

## Bootstrap and recovery

The package service stays on its existing Kubernetes/NFS storage in this project. Installation and recovery must not require a healthy HomelabFS cluster to retrieve its own kernel, modules, or daemon. Retain the validated RPM/package set, public trust material, and recovery instructions on an independent administrative host or offline recovery store. Pre-stage artifacts before node maintenance. Moving the package-service PV and retiring NFS belong to a different future project.

## Status

The FreeBSD lab package passed its [test in VMs](#the-test-in-vms) on 2026-12-27, without KVM.
It is installed on no host and not published.
The daemon's `nfs-serve` passed the guest gate on 2026-12-23. That run did
not validate the package. Lab work on f3 is suspended while it carries production.

Both test stages follow the [approval and automation contract](Test-automation.md): since 2026-12-13 a run needs no per-run approval; reviewed fills and the hard rules of [AGENTS.md](../AGENTS.md) stay. CI builds and plans only.
