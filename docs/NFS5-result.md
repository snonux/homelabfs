# NFS5 result: daemon configuration and listener admission (task 855)

> **What:** the result of NFS5 (task 855): the off-by-default `nfs_*`
> configuration keys and the `homelabfs nfs-serve` command that serves a
> disposable volume over NFSv3 from the real daemon, with its defaults,
> tests, default-path proof and gaps. **When:** before changing the NFS keys,
> `nfs-serve`, the `nfs` admin observation, or before running
> `tools/lab/nfs5-daemon.sh`. **Sections:** what was built; defaults chosen;
> default path unchanged; evidence; gaps; for the orchestrator.

Status: 2026-12-17, cloud container (`uname -n`: `vm`). Code and Go tests
only. No lab, no host, no kernel NFS client (the container has neither
`mount.nfs` nor iproute2). The kernel-client check is a script for a local
Linux machine (`tools/lab/nfs5-daemon.sh`). It passed every step on the
workstation (Linux 7.3.4, soft mount, network namespace) on 2026-12-17, and
again with the guard of task 665 before the merge.

## What was built

- **Keys** (`internal/daemoncli/nfskeys.go`, all off by default, read only
  by `nfs-serve`): `nfs_listen` (one `ADDR:PORT`), `nfs_client` (one
  address), `nfs_logical_bytes` (the explicit budget) and
  `nfs_max_connections` (optional). `loadConfig` and status admission refuse
  an incomplete or refused set; `serve` and `mount` refuse a configuration
  that sets any of them, before the volume is opened.
- **Command** `homelabfs nfs-serve --config FILE --disposable-validation`
  (`internal/daemoncli/nfsserve.go`). It opens the volume with
  `nfsServiceConfig` (e55's `nfsbudget`, nothing else), grants an
  `nfsfront.Authority` epoch 1 (single node), starts `nfsfront.Server` with
  the one client, the reserved-port rule and the connection limit, opens the
  per-volume admin socket, listens on the one address and prints one JSON
  ready line (`profile`, `listen`, `client`, `volume_id`, `generation`,
  `logical_bytes`). There is no FUSE mount on this path.
- **Clean shutdown** (SIGINT/SIGTERM, owner order of 655 and 755):
  `Server.Close` (calls in progress answered, every connection closed by its
  owner with a FIN, listener closed), then `Authority.Revoke`. Its nil result
  is the one "domain closed" condition (it is `Quiesced()` by design; no
  second check is added). Only then are the admin socket and the volume
  closed. If Revoke does not report closed, admission is blocked and the
  volume and admin socket stay open until process exit (fail closed,
  resources preserved). After `Server.Close` every bound connection has
  ended, so this branch is not reachable in the current code; it is kept as
  the safe default and is not covered by a test.
- **Status and metrics, read-only:** `nfsfront.Server.Stats` (open,
  accepted, refused, limited, calls, JUKEBOX replies, dropped replies;
  atomic counters, no lock a call needs) and the opt-in admin operation
  `nfs` (`admin.Config.NFS`, Read level, never audited, no control fields)
  with `homelabfs nfs-status --config FILE`. `domain_closed` is
  `Authority.Quiesced()`: the front end's cache domain only, never the
  guest's page cache ([Cache domain rule](NFS-guest-path.md#cache-domain-rule)).
  `status` is unchanged. Prometheus exposure is deferred.

## Defaults chosen (safest first; Paul's standing rule)

| Item | Default | Why |
|---|---|---|
| Off by default | `nfs-serve` refuses without all three required keys | Direction item 4 |
| Listen address | One IP on a private network (RFC 1918 or IPv6 ULA, no zone). Refused: `0.0.0.0`, `::`, loopback, link-local, multicast, `255.255.255.255`, public, CGNAT, IPv4-mapped, host names | AUTH_SYS trusts the client. Checked: a private address, one client, reserved ports. Not checked: that the address is on a host-only link (a LAN-facing private address passes) or that it is not a subnet's network or broadcast address; keeping the port off the LAN is the operator's duty |
| Listen port | 1024-65535, not 2049; no default | Never takes a host NFS server's port; fixed port for `port=`/`mountport=` |
| Client | Exactly one address, same family, not the listen address; no list or prefix | One allowed client |
| Source ports | Reserved (below 1024) always; no key relaxes it; the test-only switch defaults to off (fail closed) | Kernel clients use them; a pod cannot |
| Budget | `nfs_logical_bytes` required, `nfsbudget.New` (4-128 MiB, whole MiB) | No implicit budget |
| Connections | `nfs_max_connections` 1-16, default 4 | nfsfront's default, proven in NFS1-NFS4 |
| Timeouts, DRC, I/O size | nfsfront defaults (idle 6 min, record 30 s, DRC default, 64 KiB from the budget); no keys | Smallest scope |
| Trace | No key | Debug only (hfs-nfs1-dev keeps `--trace`) |
| `all_origin` | Excludes the NFS keys | The replicated path serves no filesystem yet |
| Authority | Epoch 1 at start, revoked at stop; no admin control to revoke or grant | Single node; transitions belong to the core work |
| Loopback | Tests only, through unexported package variables no file can set; both default to off | The plan names a host-only network |

## Default path unchanged

`TestNFSKeysAbsentChangeNothing` (modelled on `TestW1KeysAbsentChangeNothing`)
pins, with every NFS key absent: the configuration names no NFS key; the
accepted key list is main's plus the four new ones; `loadConfig` yields no NFS
settings; the serve path's body without the FUSE mount (`openLocal` and
`startAdmin`, as `serve` runs them) gives the 4 MiB budget, one socket (the
admin socket, no TCP listener), the same goroutine and open-file counts
while started as main's default path measured at run time in the same test
(main's `serviceConfig` through the volume lifecycle and `startAdmin` without
an nfs hook), the same files after close, the same three control-directory
entries, a `status` reply with exactly main's keys, and `nfs` denied and
audited as an unknown operation. Review round 1: the first version pinned
main `ef8d480`'s counts (+2 goroutines, +9 files) as constants and failed once
main grew (S3 gives +4/+11); the counts are now measured, not pinned. `TestNFSOffByDefault` pins the
admin side. `TestNoExistingCommandImportsNFSFront` now pins that only
`cmd/hfs-nfs1-dev` and `internal/daemoncli` import `nfsfront`; the commands
that import daemoncli for the controlled runtime link only nfsfront's package
initializer (`go tool nm`: 2 symbols, against 133 in `homelabfs`).

## Evidence

Red first: the new tests failed to build (`undefined: Stats`,
`failing.NFS undefined`, `c.NFSListen undefined`) before the code existed.

- `internal/nfsfront`: `TestStatsCountsAdmissionAndCalls`,
  `TestStatsCountsRefusedPeer`, `TestStatsCountsDroppedReply`.
- `internal/admin`: `TestNFSOffByDefault`, `TestNFSIsReadObservation`.
- `internal/daemoncli`: `TestNFSKeysRefused` (41 refused sets, also through
  status admission), `TestNFSKeysAccepted`, `TestNFSKeysCaseSensitive`,
  `TestNFSServeCommandSeparation`, `TestNFSServeEndToEnd` (an RPC client
  mounts, FSSTAT reports the 64 MiB budget, `status` unchanged, `nfs` and
  `nfs-status` report it, stop ends the connection with a FIN, closes the
  port and the socket, and a second lifetime serves again),
  `TestNFSServeRefusesOtherPeer`, `TestNFSServeRequiresReservedPorts`,
  `TestNFSServeConnectionLimit`, `TestNFSKeysAbsentChangeNothing`.
- Review round 1: `TestNFSReservedPortsFailClosed` (red first: the
  unreserved-port test switch defaulted to on) and
  `TestNFSServeFrontEndSeesFinalRefusal` (the front end nfs-serve builds
  gets the `*fsservice.Service` itself, so a blocked volume answers
  NFS3ERR_IO, not JUKEBOX, task 565; a wrapped service fails it).
  Final runs on the branch merged with main `2a5d6b6` (`vm`): `-race` over
  daemoncli, nfsfront and the other 81 non-9p packages pass, except
  `TestBehaviorThreeRootStorageAndReplay` ("root 4 not actually used"),
  which fails on main `2a5d6b6` itself, as root and as uid 65534; simtest
  and the 9p packages without `-race` pass; the NFS tests pass as uid 65534;
  `go vet` is clean; lint shows only the 7 errcheck hits above.
- Review round 2 (main `e8786fc` merged): `TestNFSKeysAbsentChangeNothing`
  took one open-file snapshot, which raced with main's background prefix
  check (15 of 100 `-race` runs failed); every snapshot now waits until the
  list is stable for 300 ms. `-race -count=100`: the test alone 100 of 100,
  all 13 NFS tests together 100 of 100. Mutants killed: the serve path
  leaks an open file; `startAdmin` leaks one; the unreserved-port switch
  defaults to on (now read at package init, so test order does not matter).
- Final runs (2026-12-17, `vm`): `-race` over every package outside the
  9p path (86 packages); the 9p packages (`controlledruntime`,
  `controlledvalidation`, `guestbridge`, `runtimeprep`, `viewcontrol`) once
  without `-race`, all pass; the changed packages as a non-root user (uid
  30033), all pass; `go vet ./...`; the doc checks. In the `-race` run my own
  `TestStatsCountsRefusedPeer` raced (it changed the client list while
  serving); fixed to dial from 127.0.0.2, then `internal/nfsfront` passed
  `-race` alone. `TestConnEndWriteDeadline` missed its 5 s wait once while
  the non-root run shared the CPU, and passed in that rerun.
- Found on the way, not caused here: `internal/normalnode`
  `TestR22ReplicaRestartCatchesUpWithoutGatingServing` has a test-only data
  race (`r22_replica_sim_test.go:34` writes `f.replicas` while the fixture's
  Dial reads it); it reproduced on main `ef8d480` in 2 of 30 `-race` runs.
  `golangci-lint` (v2.5.0 rebuilt with Go 1.26; the installed one is built
  with Go 1.25 and refuses the module) reports 7 unchecked `Close` errors in
  `nfsfront`'s `budget_exhaustion_test.go` and `deadline_test.go`, both
  unchanged here; none in the changed files.

## Gaps

- In the container, no real kernel client ran against `nfs-serve`;
  `tools/lab/nfs5-daemon.sh` is that check, and it passed on the workstation
  (see the status above). It uses 665's guard but, unlike the other NFS scripts, has
  no hung-server test (it needs `ip netns`, node-init and volume-init, which
  the stub server does not provide).
- 165's send-queue test has not run on FreeBSD yet (planned lab window):
  the clean close's unsent-bytes check is unproven there. It is an open gap
  for the guest gate (`b55`), not for this code.
- The fail-closed branch when Revoke does not close is not covered (see
  above). NFS11-F1 (a serving lifetime stops after about 500 small
  mutations) still bounds every `nfs-serve` lifetime.
- The volume root is mode 0700 owned by the daemon uid (as `volume-init`
  creates it); guest users other than that uid and root need a `chmod`
  through the mount first.
- No admin control revokes or grants the authority; no Prometheus metrics.

## For the orchestrator

On a Linux machine with `mount.nfs`, iproute2 and passwordless sudo (or as
root):

```sh
go build -o /tmp/homelabfs ./cmd/homelabfs
HFS_NFS5_BIN=/tmp/homelabfs tools/lab/nfs5-daemon.sh
```

It builds a veth pair (`192.168.251.1/30` on the host, `.2/30` in a new
network namespace; `HFS_NFS5_NET` changes the prefix), starts `nfs-serve` on
`.1` for client `.2`, checks that a mount from another address and one with
`noresvport` are refused and counted, mounts from the namespace, writes with
fsync, reads back with O_DIRECT, checks the 64 MiB statfs total and
`nfs-status`, unmounts at the first try, remounts, stops the daemon with
SIGTERM while mounted (exit 0, port closed) and unmounts at the first try.
It never forces an unmount and removes only what it created. Since review
round 2 it uses 665's guard (`tools/lab/nfs-guard.sh`): a private mount
namespace (the test mounts and the `/run/netns` entry exist only there),
the run directory under `HFS_NFS_RUN_BASE` (default `/var/tmp`), and a
watchdog that stops this run's daemon after `HFS_NFS_WATCHDOG` seconds
without progress (default 120).
