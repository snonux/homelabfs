# CSI driver services

Part of [CSI](CSI.md), whose rules it implements. **Not in use:**
`internal/csidriver` (Linux only, task `va5`) is a library that no command
links; `TestNoCommandLinksTheDriver` checks that. It has never spoken to a
kubelet, a real host API backend or a real NFS server, only to stand-ins.

It holds the CSI Identity, Controller and Node services. The Node asks its host
through `csihostapi.Client` ([host API](CSI-host-api.md)) and mounts through
`internal/nodemount`. A caller must still supply the process, its socket, the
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
  `nfs`, any volume attribute except those that kubelet adds itself, inline
  ephemeral volumes.
- Secrets and publish context in a request are ignored: nothing uses them.
- Publishing needs `podInfoOnMount: true`; without the pod UID it is refused
  (`pod-info-missing`).
- A read-only pod mount of a staged RW view is a read-only bind. It is no RO
  view and gives no protection beyond that pod.

## Error codes

Every message starts with the fixed reason. What a request's fields say comes
before an unknown volume.

| Case | gRPC code |
|---|---|
| RWX; ROX and any RO or subtree view (D8); guest filter rules missing; not staged; a path of another view | `FAILED_PRECONDITION` |
| RWOP and any other mode; a refused PV field; a missing field | `INVALID_ARGUMENT` |
| Not ready, claim held elsewhere, an older mount or live superblock, host unreachable | `UNAVAILABLE` |
| Another call works on the same volume | `ABORTED` |
| The target is recorded with another pod or mode | `ALREADY_EXISTS` |
| Unknown volume or view | `NOT_FOUND` |
| Host, mount, umount or `statfs` did not end in time | `DEADLINE_EXCEEDED` |
| `umount-busy` and unknown errors | `INTERNAL` |

## Interrupted calls

Beyond the [K03 rules](CSI.md#generation-scoped-idempotent-publish-and-unpublish-k03),
the services must finish what another call left, because Kubernetes need not
repeat it:

- **Unstage stopped after the umount, then a new stage.** The mount of `s` has
  ended, so `s` cannot be mounted again. `NodeStageVolume` first ends it at the
  host and then takes a new one. The same holds for an `s` that the host is
  already ending.
- **Unpublish stopped after the umount, then a new publish of that target.**
  `NodePublishVolume` finishes the unpublish first.
- **A `Publish` request that arrives late**, after its target was unpublished,
  leaves a publication without a mount. `NodeUnstageVolume` retires it, once
  the staged mount is proven gone: then no bind mount of it can exist.
- **A `Stage` request that arrives late**: `Status` is read after `Unstage` and
  again at the next call for any volume. Only a stage of the own boot is ended.
- **No node record.** A path at which something is mounted that no record
  explains is refused and preserved. If the node's state directory is lost
  while mounts exist, somebody has to clean up by hand.

## The guest filter check

`guest-filter-missing` ([rule](CSI.md#keeping-pods-off-the-port)) comes from the
hook `NodeConfig.GuestFilter`, called at the start of every `NodeStageVolume`,
before the host is asked. It is required: `NewNode` refuses a configuration
without it. **The real check is not written.** It has to compare the guest's
rules with the reviewed NFS7 ones, and those are not settled for CSI workers.

## Metrics

`WaitMetrics.Observe` goes into `nodemount.Config.Observe`; `Families` gives the
counters `homelabfs_csi_umount_waits_total`, `…_attempts_total`,
`…_wait_seconds_total`, `…_overruns_total` and `…_defects_total`, by volume,
view and outcome. An effort that gave up and ended later counts once for each
outcome. Nothing serves them yet.

## Tests

`go test -race ./internal/csidriver/...` runs the services against
`internal/csidriver/fakehost`, a host over the real stage records and claims
that can lose requests and replies or deliver them late.
`TestCSINodeServiceOverTheLibrary` in `internal/nodemount` runs the Node over
the real mount library and a simulated kernel.

**csi-sanity** (csi-test v5.6.0, pinned in the module `tools/csi-sanity`, so that
its dependencies stay out of the root module) is off unless asked for, because it
downloads modules:

```sh
HFS_CSI_SANITY=1 go test -race -run '^TestCSISanity$' -v ./internal/csidriver
```

csi-sanity gets every volume from `CreateVolume`. The test therefore puts a small
stand-in before the Controller that returns one static view. The driver has no
such call and the stand-in does not advertise it. Result of 2026-12-22: 29
passed, 0 failed, 73 skipped, 1 pending:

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
