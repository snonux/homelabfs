# Report va5: CSI Identity, Controller and Node services

- **Branch:** `claude/homelab-fs-cloud-worker-8eye7g`, code commit `da88e41`
  (this report is a separate last commit, to be dropped at merge).
- **`uname -n`:** `vm`
- **State:** complete as a library. Nothing starts it. It has never spoken to a
  kubelet, a daemon backend, a real NFS server or the lab, only to stand-ins.

## What changed

- `internal/csidriver` (new, Linux only): the three CSI services, umount metrics,
  and `fakehost`, a test host over the real `csirecord` stage records and claims.
- `internal/csihostapi`: `Client` (own boot ID passed through, one connection per
  request, reset before returning, source ports 512-664) and `AsError`.
- `internal/nodemount`: `Manager.Clear` proves that no older mount of a view
  exists before its port is known; `Record.Holds` is exported.
- `tools/csi-sanity` (new module): pins csi-test v5.6.0.
- Docs: new `docs/spec/CSI-driver.md`; corrections in `CSI.md`,
  `CSI-host-api.md`, `Canary-volumes.md`, `Code-tour.md`, the index and
  `THIRD_PARTY_NOTICES.md`.
- Root dependency: only `github.com/container-storage-interface/spec v1.14.0`
  (generated gRPC types, Apache-2.0). gRPC and protobuf were there already.

## Spec gaps corrected in CSI.md

1. `VolumeCondition` was removed in CSI v1.13. Health is now
   `NodeGetVolumeHealth` (alpha); stats fail with the host's reason.
2. `Status` names no port, so step 2 cannot look for the view's port. Any
   unexplained mount or superblock of the host's address blocks staging, also
   one mounted by hand.
3. `guest-filter-missing`: named as the required hook `NodeConfig.GuestFilter`.
4. gRPC codes and the `volumeHandle` form are now stated.

## Proof

| Check | Result |
|---|---|
| `HFS_CSI_SANITY=1 go test -race -count=2` on csidriver, csihostapi, nodemount, csirecord, metrics | ok, all five, 66 s |
| csi-sanity v5.6.0 | 29 passed, 0 failed, 73 skipped, 1 pending |
| `go vet ./...`; `golangci-lint` on the three changed packages | clean; 0 issues |
| `CGO_ENABLED=0 go build ./...` for linux and freebsd | ok |
| Default path: all 9 `cmd/` binaries, built before and after with `-trimpath -buildvcs=false` for linux and freebsd | byte-identical |
| `TestNoCommandLinksTheDriver` | ok |
| `go mod verify`, `go mod tidy -diff` | clean |
| Docs: README size, doc size, index, links, unit tests | ok |
| Full race run | `go test -race` over `./...` on `da88e41`: **still running when this was written, no result yet** |

The skips and their reasons are listed in `docs/spec/CSI-driver.md`. 72 are
capabilities that the driver does not advertise. One is skipped by our test: it
needs `SINGLE_NODE_SINGLE_WRITER`, which is refused. csi-sanity gets its volumes
from `CreateVolume`, so the test puts a stand-in for that call before the real
Controller; the driver itself has no such call.

### Red first

**Honest limit:** most driver tests were written with or after the code and passed
on their first run. Red evidence for them comes from mutations, made afterwards.

- Client, with a stubbed exchange: `TestClientLifecycle`,
  `TestClientReservedSourcePort`, `TestClientConcurrency`,
  `TestClientResetsAbandonedCall` ("got csihostapi: unavailable:
  host-unreachable: Stage: not implemented, want deadline host-deadline") and
  `TestClientRefusesMalformedResponses` failed.
- csi-sanity found a real bug: 23 passed, 6 failed. A missing path or
  capability together with an unknown volume answered `NOT_FOUND`
  ("Expected <codes.Code>: 5 to equal 3"). Fixed, with a unit test.
- 26 mutations by `go test -overlay`, each caught by a failing test:

| Mutation | Failing test |
|---|---|
| stage without `Clear` | `TestNodeStageNotReady` |
| stage reused after its umount | `TestNodeOlderMount`, `TestNodeResumesAfterInterruptedUnmount` |
| stage that the host is ending not finished | `TestNodeStageWhileHostIsClosing` |
| RWX, ROX, other modes, mount options or attributes accepted (5) | `TestControllerValidates`, `TestNodeRefusals` |
| RO view confirmed | `TestControllerValidates` |
| `PUBLISH_UNPUBLISH_VOLUME` advertised | `TestControllerOnlyValidates` |
| another boot's stage taken as own | `TestNodeGuestReboot` |
| no later look; `Unstage` before the proof (2) | `TestNodeLateStage` |
| late publications kept | `TestNodeLatePublish` |
| interrupted unpublish not finished | `TestNodeResumesAfterInterruptedUnmount` |
| no pod UID check; volume checked before fields (2) | `TestNodeRefusals` |
| stage while not ready | `TestNodeStageNotReady`, `TestNodeStats` |
| guest filter ignored | `TestNodeStageNotReady` |
| two calls on one volume | `TestNodeConflicts` |
| second `statfs` | `TestNodeStatfsBlocks` |
| unknown error code becomes OK | `TestStatusOf` |
| `Clear` passes an unexplained mount, a superblock or an own record, or blocks on another view (4) | `TestClear` |

## Decisions taken (safest default, not asked)

- Driver name `csi.homelabfs.buetow.org`; handle `<volume UUID>/<view ID>`.
- RWX and ROX: `FAILED_PRECONDITION`; RWOP and other modes: `INVALID_ARGUMENT`.
  `SINGLE_NODE_MULTI_WRITER` is advertised so that RWOP is refused instead of
  arriving as plain RWO.
- Mount options, block, mount group, ephemeral volumes, every PV attribute and
  any `fsType` but empty or `nfs` are refused.
- Concurrent calls on one volume: `ABORTED`.
- The guest filter check has no default: without it `NewNode` fails.
- Mounts that no record explains are preserved, and only an empty target
  directory is removed.
- A read-only pod bind of a staged RW view is allowed.
- `Probe` does not depend on the host.

## Left open, as separate slices

1. The real guest filter check. It needs the settled NFS7 rules for CSI workers.
2. The driver's command, packaging (mount children outside the pod's cgroup),
   socket, certificates and `CSIDriver` object.
3. The daemon's host API backend (`sa5`).
4. A retention rule for retired node records.
5. An endpoint that serves the umount metrics.
6. Nested mountpoint attributes for P2 (K05); refused today.
7. `ClaimStatus` in the client, to name the holder in `claim-held`.
8. Recovery when the node's state directory is lost while a mount exists: refused
   and preserved today, cleaned up by hand.

`NodeUnstageVolume` can still answer `superblock-alive` for about 30 s after a late
page (from `ua5`); kubelet's retry then succeeds.

For the task (I cannot run `ask`): annotate va5 with the decisions, the open
slices and the race record above.
