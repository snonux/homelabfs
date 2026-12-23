# CSI driver services

> **What:** the CSI services in `internal/csidriver`: capabilities, PV form, codes, recovery.
> **When:** you change them, or look up a code or what follows an interrupted call.
> **Sections:** advertised, static PV, paths, error codes (none final while something is
> left), interrupted calls, state directory, guest filter, why `umount -i`, metrics, tests.

Part of [CSI](CSI.md), whose rules it implements. **Not in use:**
`internal/csidriver` (Linux only, task `va5`) is a library that only the command
[`homelabfs-csi`](CSI-deployment.md#state-of-the-command) links; `TestNoCommandLinksTheDriver` checks that. It has never spoken to a
kubelet, only to stand-ins; `TestDriverWalks` runs it over the daemon's real backend, in one
process, and [`csi-nfs.sh`](../Test-automation.md#local-nfs-runs-task-665) over the real daemon and a Linux NFS mount (`xa5`).

It holds the CSI Identity, Controller and Node services. The Node asks its host
through `csihostapi.Client` ([host API](CSI-host-api.md)) and mounts through
`internal/nodemount`. The command supplies the process, its socket, the
certificates and the configuration.

## What it advertises

CSI spec v1.14.0. Driver name `csi.homelabfs.buetow.org`.

| Service | Capabilities | Deliberately absent |
|---|---|---|
| Identity | `CONTROLLER_SERVICE` | Topology. `Probe` does not ask the host: restarting the driver would not repair it |
| Controller | `SINGLE_NODE_MULTI_WRITER`; `ValidateVolumeCapabilities` works | `CREATE_DELETE_VOLUME`, `PUBLISH_UNPUBLISH_VOLUME` and everything else: `UNIMPLEMENTED` |
| Node | `STAGE_UNSTAGE_VOLUME`, `GET_VOLUME_STATS`, `GET_VOLUME_HEALTH` (alpha in CSI), `SINGLE_NODE_MULTI_WRITER` | Expansion, mount group |

`SINGLE_NODE_MULTI_WRITER` is advertised so that Kubernetes sends its exact
mode: without it RWOP would arrive as plain RWO and be granted as something
weaker than it says. With it, RWOP is refused.

## The static PV

- **`volumeHandle`** is `<volume UUID>/<view ID>`, UUID in lower case, for
  example `6f1c…/music-writer`. Another spelling is `NOT_FOUND`.
- **Refused**, by the Controller's validation and again by the Node:
  mount options, block access, a mount group, an `fsType` other than empty or
  `nfs`, any volume attribute except the five that kubelet adds itself
  (`csi.storage.k8s.io/` with `pod.name`, `pod.namespace`, `pod.uid`,
  `serviceAccount.name`, `ephemeral`), inline ephemeral volumes. Service account
  tokens are not requested, so they are refused too.
- **Paths** with control characters or over 4,000 bytes are refused before the
  host is asked, and so is every path [outside kubelet's places](#paths).
- Secrets and publish context in a request are ignored: nothing uses them.
- Publishing needs `podInfoOnMount: true`; without the pod UID it is refused
  (`pod-info-missing`).
- A read-only pod mount of a staged RW view is a read-only bind. It is no RO
  view and gives no protection beyond that pod.
- A [read-only view](CSI-views.md#read-only-views) needs `ReadOnlyMany`, and no other view
  takes it. The driver learns the kind from `Status` and mounts such a view `ro` for every pod.

## Paths

The caller of the socket is not trusted with the guest's paths: the registrar's
container has the socket too. `NodeConfig.KubeletDir` is kubelet's root directory. Stage,
unstage, publish and unpublish take only

- staging paths below `plugins/kubernetes.io/csi/`, where kubelet stages every CSI volume. The
  rest of `plugins/` is refused: the registrar can write the driver's own directory there;
- targets of kubelet's own form `pods/<pod UID>/volumes/kubernetes.io~csi/<name>/mount`, with
  one component for each. For a publish the UID must be the request's `pod.uid`; an
  unpublish carries none.

The path is checked first and mounted later, by name, so this form is what keeps a pod from
changing it in between: only kubelet writes on that way
([what rests on that](../Security.md#pods-and-the-csi-services)). A pod's `emptyDir` also
lies below `pods/`, and the pod can swap directories there for links.

The way from there to the path's parent must have no symbolic link and cross no other
mount, or the call answers `INVALID_ARGUMENT` (`staging-path`, `target-path`). The path
itself is not looked at, because a dead mount there could block.

- **Unpublish removes a directory only if a mount record of this view names it as a target.**
  Any other one stays, and the call succeeds: kubelet removes its own.
- `NewNode` fails while a mount that may exist is in no such place: no call could name it
  to end it. Change the directory only when nothing is mounted.

## Error codes

Every message starts with the fixed reason. What a request's fields say comes
before an unknown volume.

| Case | gRPC code |
|---|---|
| RWX; ROX for a view that can write, RWO for a read-only one, any subtree view (D8); guest filter rules missing; not staged; a path of another view | `FAILED_PRECONDITION` |
| RWOP and any other mode; a refused PV field; a missing field; a path that is [not kubelet's](#paths) | `INVALID_ARGUMENT` |
| Not ready, claim held elsewhere, an older mount or live superblock, host unreachable | `UNAVAILABLE` |
| Another call works on the same volume | `ABORTED` |
| The target is recorded with another mode | `ALREADY_EXISTS` |
| Unknown volume or view | `NOT_FOUND` |
| Host, mount, umount or `statfs` did not end in time | `DEADLINE_EXCEEDED` |
| `umount-busy`, `intent-write` and unknown errors | `INTERNAL` |

### No final code while something may be left

If a stage of the view may exist at the host, or a mount of it in the guest,
`NodeStageVolume` answers **only `UNAVAILABLE` or `DEADLINE_EXCEEDED`**. Any other
code of the table becomes `UNAVAILABLE`; the message keeps its reason. This starts
just before the first `Stage` request is sent and ends when a look at the host
found nothing and no `Stage` is unanswered. It covers `mount-failed`,
`target-directory`, `record-write`, `malformed-response`, `umount-busy`, and on a
repeat also `guest-filter-missing`, `view-enforcement-missing` and `call-running`
(CSI says `ABORTED` there: a deliberate deviation). `NodePublishVolume` does the
same for its target from its first `Publish` request on, or if a record of the
view is there. Refused request fields stay final: such a request asked for
nothing. Unstage and unpublish keep their codes; kubelet repeats them anyway.

The reason is kubelet (read in Kubernetes v1.35.0):

- `isFinalError` in `pkg/volume/csi/csi_client.go:711`: only `Canceled`,
  `DeadlineExceeded`, `Unavailable`, `ResourceExhausted` and `Aborted` are not
  final.
- `markDeviceErrorState` in
  `pkg/volume/util/operationexecutor/operation_generator.go:673`: after a final
  error an uncertain device counts as not mounted. `markVolumeErrorState` (`:702`)
  does so for a pod's volume.
- `unmountDetachDevices` in
  `pkg/kubelet/volumemanager/reconciler/reconciler_common.go:283`: only a device
  that may be mounted gets a `NodeUnstageVolume`.

So a final code after the claim was taken would leave a claim that nobody ends.

**Limit:** which targets were asked for is not kept across a driver restart. A
publish whose first try lost its answer can then get a final code. What is left
is a publication without a mount, and `NodeUnstageVolume` ends it.

## Interrupted calls

Beyond the [K03 rules](CSI.md#generation-scoped-idempotent-publish-and-unpublish-k03),
the services must finish what another call left, because Kubernetes need not
repeat it:

- **A stage or publication without a live record here** is ended first, and a new
  one is taken ([rule](CSI-host-api.md)). The exception is a bind mount that is
  live here while the host does not list it: a pod may use it, so
  `NodePublishVolume` answers `older-mount` and leaves it to
  `NodeUnpublishVolume`.
- **Unstage stopped after the umount, then a new stage.** The mount of `s` has
  ended, so `s` cannot be mounted again. `NodeStageVolume` first ends it at the
  host and then takes a new one. The same holds for an `s` that the host is
  already ending.
- **Unpublish stopped after the umount, then a new publish of that target.**
  `NodePublishVolume` finishes the unpublish first.
- **A `Publish` request that arrives late**, after its target was unpublished,
  leaves a publication without a mount. `NodeUnstageVolume` retires it, once
  the staged mount is proven gone: then no bind mount of it can exist.
- **A `Stage` request that arrives late** is looked for at every contact, that is
  at each stage, unstage, publish, unpublish, stats or health call for any volume
  ([rule and limit](CSI-host-api.md)). A look that fails is made again at the next
  contact. While the host does not answer at all, only the first call waits for a
  look (at most 5 s); the looks go on once the host has answered something. With
  [several host APIs](CSI.md#multi-volume-pods-k05-gv3-p2) (`Hosts`) that holds for each alone:
  they are looked at side by side, and a silent one again after a minute, because its volume can
  be unstaged and then no call would ever ask it. After a look at another volume's API that took
  over 1 s, answered or not, calls look at none but their own for a minute. A
  view that the guest cannot clear does not stop the looks at others. One that
  the host refuses (`view-not-allowed`) is dropped if this boot never asked for it.
- **A `statfs` that still runs** would make a umount busy. The umount waits for it
  up to 5 s, then answers `DEADLINE_EXCEEDED` (`statfs-running`). No new one
  starts while a call works on the volume.
- **No node record.** A path at which something is mounted that no record
  explains is refused and preserved. If the node's state directory is lost
  while mounts exist, somebody has to clean up by hand.

## State directory

`NodeConfig.StateDir` holds one small JSON file per view that this node ever
asked for, `<volume UUID>.<view>.json`, with the boot ID and authority of the last
request, and whether it was answered. It is written durably before that request is
sent; if that fails, nothing is asked (`intent-write`). It is written again after
the answer: then a restarted driver looks for the view once, not until the daemon
has restarted too. If that second write fails, it only looks longer. Files are never deleted: the allowlist bounds
their number, and one of an earlier boot is ignored. The directory must belong to
the driver's user and be writable by nobody else. It must survive driver restarts
and must not be the mount library's. `NewNode` fails on a file it cannot read,
since that may be the only trace of a claim.

## The guest filter check

`guest-filter-missing` ([rule](CSI.md#keeping-pods-off-the-port)) comes from the
hook `NodeConfig.GuestFilter`, called at the start of every `NodeStageVolume` and
`NodePublishVolume`, before that call asks the host for anything new. Unpublish and unstage
do not ask it: they end only what the records name, and an unmount must stay possible
without the rules. It is required: `NewNode` refuses a configuration
without it. The command `homelabfs-csi` (`internal/csicommand/filter.go`) finds the
one interface on the host's network and reads the guest's rules with
`/usr/sbin/nft -j`. The table `inet homelabfs_csi` must be exactly the
[specified one](CSI-deployment.md#the-guests-filter-rules), apart from handles and
counter values, and no other table may have an earlier forward, input, output or
postrouting chain. `net.ipv4.ip_unprivileged_port_start` must be 1024 or more. A missing
table, an extra, missing or moved rule, a dormant table, an unknown form of listing, two
such interfaces, IPv6, or a failing `nft` refuses the call.

It installs nothing, and rules removed later do not end a mount
([what remains](../Security.md#pods-and-the-csi-services)). No Rocky guest's `nft` has
been read by it.

## Why `umount -i`

The driver unmounts stages and pod targets with `umount -i TARGET` (task `kc5`). Without
`-i`, `umount` runs the helper `umount.nfs`, which asks the server's TCP port 111 for the
mount service. The [filter rules](CSI-deployment.md#the-guests-filter-rules) drop that, so it
waits 10 s and then makes the same call. Measured on Linux 6.8 with util-linux 2.39.3 and
nfs-utils 2.6.4, under `strace` (which adds about 0.6 s) and with port 111 dropped; Rocky 9 has 2.37.4 and 2.5.4, whose
source was read.

| | `umount` | `umount -i` |
|---|---|---|
| Kernel call | `umount2(TARGET, 0)`, no other flag | The same |
| Idle stage | 11.9 s | 0.8 s |
| Pod target | 1.6 s | 0.7 s |
| Stage in use | Exit 16, "device is busy", after 11.8 s | Exit 32, "target is busy", after 0.7 s; the mount stays |
| Hung server, nothing unwritten | Unmounted, after the same 10 s | Unmounted at once |
| `/run/mount/utab` | The mount's line is removed | The same: `umount` does it |

- **Checks.** All of the library's stay: the record's mount and only that at the target,
  the host's answer before each attempt, and after it no copy in another mount namespace
  and no superblock. `umount.nfs` checks only that the type is NFS.
- **The MNT protocol's UMNT call** is left out. HomelabFS keeps no list of mounts and
  answers it without an effect. For a stage it was not even sent, because port 111 did not
  answer, and the helper ignores that; for a pod target it was sent to the export's port.
- **Hung server.** `umount` looks at the target before it would start a helper, so what can
  block there, or in `umount2` with unwritten pages on a hard mount, is the same. The rule
  against a silent export stays for that reason.
- **Helpers.** `-i` skips every `umount.TYPE` and `helper=` option. NFSv3 with `nolock` has
  no lock service to end. Mounting still needs `mount.nfs`.
- **SELinux.** Read from Rocky 9's policy (`selinux-policy-targeted` 38.1.86), not run
  there: systemd starts the installed driver as `unconfined_service_t`. `umount` and
  `umount.nfs` have the same label (`mount_exec_t`), and running them does not change that
  domain, which may unmount `nfs_t`. So `-i` needs no right that the default did not need,
  and no connection to port 111. An audit log from Rocky is still to be seen, with gate G7.
- **The retry window stays 15 s**, once a second. A client let go 3.2 to 3.4 s after a
  killed server ([NFS3 result](../NFS3-result.md#42-corrected-local-results-orchestrator-with-the-fix)).
  With the helper a second attempt would end only after about 22 s, an overrun although the client
  was long free; now up to 16 attempts fit. Shortening it would only turn a slow client into a failure.

`TestUmountArgvIsPinned` pins the command, and `TestRealUmountCommand` runs it with the
real `umount`.

## Metrics

`WaitMetrics.Observe` goes into `nodemount.Config.Observe`; `Families` gives the
counters `homelabfs_csi_umount_waits_total`, `…_attempts_total`,
`…_wait_seconds_total`, `…_overruns_total` and `…_defects_total`, by volume,
view and outcome. An effort that gave up and ended later counts once for each
outcome. They start from zero with each driver. The command adds the gauge
`homelabfs_csi_credentials_expiry_timestamp_seconds`, the Unix time at which the node's
certificate or its host's CA ends, whichever is first. The alert
`HomelabFSCSICredentialsExpire` ([rule file](../ops/alerts/homelabfs.rules.yml), installed
nowhere) warns 14 days before and pages 2 days before. It cannot fire for a guest whose
file was never written.

**Off by default in the command**; the [node manifest](CSI-deployment.md#what-the-command-must-provide)
turns it on. With `--metrics-dir=DIR` the node service writes them to
`DIR/homelabfs-csi-<worker>.prom`, every 30 s and once when it stops, for the
textfile collector of node_exporter: there is
[no listener](Observability.md#exposition-and-listener-gap-10-decision). DIR is on the
guest, belongs to root and can be written by nobody else, or the driver does not
start. A write that fails later is logged and stops nothing.

## Tests

`go test -race ./internal/csidriver/...` runs the services against
`internal/csidriver/fakehost`, a host over the real stage records and claims
that can lose requests and replies or deliver them late.
`TestCSINodeServiceOverTheLibrary` in `internal/nodemount` runs the Node over
the real mount library and a simulated kernel. `TestCSINodeServiceLateRequest` in
`internal/csihostapi` pauses requests inside the real server, over mTLS, until
their caller has gone on.

**Random walks** (`internal/csidriver/walk`, after the review of `va5`):
`TestNodeRandomWalks` runs over the stand-in guest, `TestCSINodeRandomWalks` in
`internal/nodemount` over the real library. Two workers share the claims. The
walk models what kubelet believes, by the source above, and mixes calls with
lost, unanswered and late requests of all four kinds, a `Stage` that runs across
an authority change, guest faults, restarts of driver and daemon, and guest
reboots. It checks after every step: no mount without
a record and the claim; no success without a mount; no stage that kubelet has
forgotten. At the end, once faults stop, no mount and no claim may be left. `TestDriverWalks` in
`internal/csihost` runs the same walks over the daemon's real backend, one view per volume, with
a stand-in for the observer of VM processes (`guest_vm`). Seeds
are fixed, and each test stops after about 20 s. `HFS_CSI_WALKS=20000` searches
longer, without that limit.

**csi-sanity** (csi-test v5.6.0, pinned in the module `tools/csi-sanity`, so that
its dependencies stay out of the root module) is off unless asked for, because it
downloads modules:

```sh
HFS_CSI_SANITY=1 go test -race -run '^TestCSISanity$' -v ./internal/csidriver
```

csi-sanity gets every volume from `CreateVolume`. The test therefore puts a small
stand-in before the Controller that returns one static view. The driver has no
such call and the stand-in does not advertise it. csi-sanity names every target
`<directory>/target` and has no option for that, so the test gives it kubelet's directory,
turns `target` into `mount` before the driver sees the request, and lets csi-sanity look at
the real path (`--csi.checkpathcmd`). The driver itself makes no exception for it. Result of
2026-12-23: 29 passed, 0 failed, 73 skipped, 1 pending:

| Skipped | Tests | Reason |
|---|---|---|
| `CreateVolume`, `DeleteVolume` | 16 | Not advertised: no provisioning |
| `ControllerPublishVolume`, `ControllerUnpublishVolume`, controller lifecycle | 10 | Not advertised: the worker's node service decides |
| `ListVolumes`, `GetCapacity` | 4 | Not advertised |
| `CreateSnapshot`, `DeleteSnapshot`, `GetSnapshot`, `ListSnapshots` | 19 | Not advertised |
| Group controller | 6 | Service absent |
| `ControllerExpandVolume`, `NodeExpandVolume` | 7 | Not advertised |
| `ControllerModifyVolume` | 6 | Not advertised |
| `ControllerGetVolumeHealth`, `ControllerListVolumeHealth`, `NodeGetStorageHealth` | 4 | Not advertised |
| A second target for a volume mounted `SINGLE_NODE_SINGLE_WRITER` | 1 | The test skips it itself: this mode is refused |

The pending one (`ListVolumes` pagination) is disabled in csi-sanity itself.
