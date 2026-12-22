# Review round 1 for va5

> **What:** Independent review of `origin/va5-merge` (`79e3cd45`; code commit
> `da88e416` merged with main and `eb5`). **When:** Before merging va5; drop this
> file at the merge. **Sections:** Checks; BLOCKING; NON-BLOCKING; What holds;
> Verdict.

Report only: no code was changed. My probes ran through `go test -overlay` from
a scratch directory. The worker's report was treated as claims.

## Checks

| Check | Result |
|---|---|
| `go test -race` of csidriver, csihostapi, csirecord, nodemount, metrics (the first four have no importers but each other and `fakehost`) | ok, all |
| csi-sanity v5.6.0, command of `docs/spec/CSI-driver.md`, with `-race` | 29 passed, 0 failed, 73 skipped, 1 pending: as documented |
| `CGO_ENABLED=0 go build ./...`, linux and freebsd | ok |
| `go vet ./...`, linux | clean |
| `GOOS=freebsd go vet ./...` | fails in `internal/runtimeprep/guestfloor_test.go:39` (`undefined: exampleSpec`). **Also on origin/main**; not from va5 |
| `golangci-lint run` on the four packages | 0 issues |
| README size, doc size (`--base origin/main`), index, links `--live`, 62 unit tests | ok (before this file was added) |
| `go mod verify`, `go mod tidy -diff` | clean |
| All 9 `cmd/` binaries of main and va5, linux and freebsd, `-trimpath -buildvcs=false` | byte-identical, all 18 |
| Random walks of the Node over `fakehost`: two workers, lost requests and replies, driver and daemon restarts, failed mounts, busy umounts; 12,000 walks of 30 steps | no violation |
| The same with late `Stage` | 2,285 walks end with a claim nobody ends (B2) |
| The same with late `Stage`, `Publish`, `Unstage`, `Unpublish` | also 23 walks with a mount and no claim (B1) |
| 3,000 walks of 25 steps over the **real** `nodemount.Manager` and the fake kernel, with blocked mounts and late pages | no violation without late requests; with them 3 walks show B1 |
| B1 over the real `Client` and `Server` | reproduced |
| `Clear` while another view is mounted during its scan, and behind eb5's `Retiring` (also after a driver restart) | right |
| 29 own mutants | 21 killed, 8 survived (N1) |
| kubelet behaviour for B3 | read in the source of Kubernetes v1.35.0 |

**Not run:** `go test ./...` of the whole repository; `crap-check.sh` (not on this
machine); anything against a real kubelet, NFS server, Rocky kernel or lab host. `TestRealNFSMount` and `TestPlacement` of `nodemount` skipped themselves here.
The guest reboot was tested only with the worker's tests and by reading.

## BLOCKING

### B1. The claim is released while the view is still mounted

`internal/csidriver/node.go:155-171` (`stage`) and `:354` (`end`).

`end` sends `Unstage(s)` also for a stage of which the node has no record. If that
request has no answer, its outcome is unknown and it can still run. The next
`NodeStageVolume` finds the same `s` still `staged`, gets the same `s` from the
host and mounts it. Then the old `Unstage(s)` runs. It names the current
generation, so the host revokes the export, retires `s` and **frees the claim
while the guest has `s` mounted**.

Steps with `fakehost` (`r`, `x`: rigs of r0 and r1 on one claim store):

```go
r.host.Fail(csihostapi.OpStage, fakehost.Reply)   // s=1 taken, reply lost
_ = r.stage(viewA)                                // UNAVAILABLE
r.host.Fail(csihostapi.OpUnstage, fakehost.Late)
_ = r.unstage(viewA)                              // UNAVAILABLE, kubelet repeats or a new pod comes
r.ok(r.stage(viewA))                              // OK, mounted under s=1
r.ok(r.publish(viewA, "pod-1"), r.unpublish(viewA, "pod-1")) // optional: a pod wrote
r.host.Deliver()                                  // the old Unstage(1)
x.stage(viewA)                                    // OK: r1 holds the claim; r0 still has the mount
```

Seen: r0's claim is empty, r0's mount is there, and r1 stages and mounts.

- **Not only a fake.** With the real client and server: the server has read
  `Unstage`, the backend has not reached the records yet, the client gives up and
  resets, a new `Stage` answers generation 1, then the `Unstage` goes on. Claim:
  worker `""`. The server never stops a request because the caller left.
- `lookAgain` makes it likelier: it gives up after 5 s, the server after 30 s.
  There no `NodeUnstageVolume` has to fail: a late
  `Stage` is enough, and the call that looks again even succeeds.
- **Effect.** It breaks "releases the claim only after the umount" and question 1
  of this review. r0's export is revoked, so r0 cannot write to the volume beside
  r1. But a page that r0's guest still has to write (the late page of `ua5`) is
  refused and lost. A pod on r0 stays in `not-staged` (`FAILED_PRECONDITION`),
  because kubelet does not stage a device again that it holds for mounted. If a
  publication is recorded at that moment, the host refuses with
  `live-publications`; that is the only guard.
- **Same fault for publications** (`:249-257`): `Publish` reply lost, `Unpublish(g)`
  late, `NodePublishVolume` binds under the same `g`, the late `Unpublish(g)`
  removes it. The host then lists no publication while the bind is live, which
  also removes the guard above. A repeated publish answers `older-mount`.

Suggested: never mount a host stage, or bind a host publication, that this node
has no record of. End it first and take a new generation; the late request is
then a no-op. I tried this for the stage in scratch: the package's own tests and
12,000 walks with every kind of late request pass. The publication half was not
tried. The rule belongs in `CSI-host-api.md`, which names only the late `Stage`.

### B2. A late `Stage` after an unstage that found nothing is never looked at

`internal/csidriver/node.go:324-339` (`end`).

`CSI-host-api.md` demands `Status` after an unstage "and again at its next contact,
because the late `Stage` can come after the first look". `end` sets the reminder
only after it sent an `Unstage`. If the first `Status` shows no stage, which is the
plain case of a `Stage` still on its way, it clears the reminder.

```go
r.host.Fail(csihostapi.OpStage, fakehost.Late)
_ = r.stage(viewA)      // UNAVAILABLE
r.ok(r.unstage(viewA))  // Status: no stage. OK
r.host.Deliver()        // the Stage takes the claim
for range 5 { r.ok(r.stage(viewB), r.unstage(viewB)) } // ten more contacts
x.stage(viewA)          // UNAVAILABLE claim-held, for ever
```

A slow claim store is enough: `csirecord.Store.takeClaim` reads the claim before it
records anything, so `Status` shows nothing meanwhile. Kubelet does call
`NodeUnstageVolume` after `UNAVAILABLE`. The volume then stays blocked for every
other worker until somebody stages or unstages this view on r0 again.

The reminder is also only in memory. The worker's own "next contact" case fails the
same way if the driver restarts between the unstage and the delivery. The case
"driver restart" in `TestNodeLateStage` delivers before the unstage and so does not
show it. `CSI-driver.md` ("Status is read after `Unstage` and again at the next
call for any volume") is false for both.

Safe for exclusivity, but it is a stated rule for the node service, and the claim
is lost for the other workers. Remembering the view after every successful
`NodeUnstageVolume` fixes the first part (tried in scratch: passes). For the
restart, `NewNode` could start from the views in `Records()`; a view whose
stage never got a record needs something more, or a stated limit.

### B3. `NodeStageVolume` answers final codes while it holds the claim

`internal/csidriver/node.go:132-133`, `volume.go:130-167`.

For kubelet every code but `CANCELLED`, `DEADLINE_EXCEEDED`, `UNAVAILABLE`,
`RESOURCE_EXHAUSTED` and `ABORTED` is final: the volume is certainly not staged
(`isFinalError`, `pkg/volume/csi/csi_client.go:711`). It then leaves or marks the
device unmounted (`markDeviceErrorState`, `operation_generator.go:673`), and when
the pod goes it calls `NodeUnstageVolume` only for a device that may be mounted
(`reconciler_common.go:283`). So no unstage follows.

After the host's `Stage` succeeded, these are final and leave `s` and the claim:

| Reason | Code | Left behind |
|---|---|---|
| `mount-failed`, `mount-not-started`, `record-write` | `INTERNAL` | claim |
| `target-directory`, for example a kubelet root behind a symlink | `FAILED_PRECONDITION` | claim |
| `identity-mismatch` whose umount is busy | `FAILED_PRECONDITION` | claim **and mount** |
| `malformed-response`, `records-failed` from `Stage` | `INTERNAL` | perhaps the claim |

Steps: `r.guest.mount = errMount; r.stage(viewA)` gives `INTERNAL`. The pod is deleted
and scheduled on r1, which is what one does when mounts fail on r0. Kubelet on r0
calls nothing. `x.stage(viewA)` answers `claim-held` for ever; nothing in the driver
remembers r0's stage, and `end` would skip it because of the failed record.

Two more ways into the same state:

- A final refusal on a **repeat** (`guest-filter-missing`, `view-enforcement-missing`)
  makes kubelet forget a device that an earlier `UNAVAILABLE` or
  `DEADLINE_EXCEEDED` had marked uncertain.
- An older mount that stays answers `INTERNAL umount-busy` from
  `NodeStageVolume`. `CSI.md` step 2 says `UNAVAILABLE`, and so does the table in
  `CSI-driver.md` ("an older mount"). `TestNodeOlderMount` pins the wrong code.

Suggested: from the moment a stage may exist, `NodeStageVolume` answers only
`UNAVAILABLE` or `DEADLINE_EXCEEDED`, with the reason kept, or it ends the stage
before it returns a final code. The refusals that need no host (mode, mount options,
attributes, path) can stay final. `NodePublishVolume` is less exposed: the
later unstage retires what it leaves, unless the bind itself is still there.

## NON-BLOCKING

- **N1. Surviving mutants**, each a gap in the tests, not a fault in the code:
  `Clear` without its second `read` (its comment names the race; nothing tests it);
  `Clear` that lets an own `Retiring` record pass; `publish` without the check of the
  staged generation or phase (the host and the library refuse later); a failed record
  counted as reuse, so without `Clear`; a failed `end` that forgets its reminder; client
  source ports 665-1023; `Client.Status` that accepts another view's stage.
- **N2.** A failed publish whose stage then ended blocks the same target under the next
  stage: `NodePublishVolume` answers `older-mount` until `NodeUnpublishVolume` is called
  (`node.go:242` handles `Retiring` and `Unmounted`, not `Failed`). It needs the same pod
  UID again, so it is unlikely.
- **N3.** `checkContext` accepts any key below `csi.storage.k8s.io/`, also from the PV.
  `CSI-driver.md` says only those that kubelet adds. A PV can even supply `pod.uid` if
  `podInfoOnMount` is off. Harmless today; list the known keys or correct the text.
- **N4.** Paths that `nodemount` refuses (control characters, more than 4,000 bytes) pass
  `checkPath` here, so the claim is taken first. Check them before the host is asked.
- **N5.** The driver's `statfs` is not coordinated with an unmount. One that runs at that
  moment makes the umount busy, and after a clean server stop that counts as a G8 defect.
- **N6.** While the host does not answer, a pending reminder adds up to 5 s to every call.
- **N7.** `GOOS=freebsd go vet` is broken on main in `internal/runtimeprep`; worth a task.

## What holds

1. **Exclusivity without late requests.** Lost requests, lost replies, repeats, driver and
   daemon restarts, blocked mounts, busy umounts and late pages gave no mount without the
   claim, no success without a mount and no unstage with one, over the fake and over the
   real library. No order gave two workers that can both write: the host revokes first.
2. **Rules for the node service.** Own boot ID in every request, never the one from
   `Status`; a stage of another boot is not ended. One connection per request, reset before
   the call returns (the mutant with a normal close is caught). Reserved source ports
   512-664. Only the second look is incomplete (B2).
3. **`Clear`.** I found no false success: own records in any live phase, unrecorded mounts in
   any namespace, a mount that shows no port, and leftover superblocks all refuse. A view
   mounted or unmounted during the scan is handled. It fits `Retiring`: a mount that an
   `Unmount` waits for still holds, so `Clear` refuses until it has ended, also after a
   driver restart, and other views go on. A foreign mount of the same server, or a lost
   state directory with a live mount, blocks every new stage until it is cleaned up by
   hand. That is documented and the safe side.
4. **Refusals.** RWX, ROX, RWOP and the other modes, block, mount options, `fsType`, mount
   group, attributes, non-canonical handles and unclean paths are refused before the host
   is asked. A symlinked parent or target is refused by the library, and only an empty
   directory is removed. A bad pod UID is refused by the host's form check.
5. **Spec corrections.** `VolumeCondition` is indeed gone in CSI v1.13.0 (I did not
   look at which earlier version still had it); v1.14.0 has `NodeGetVolumeHealth` as alpha.
   `FAILED_PRECONDITION` for RWX and ROX fits "Exceeds capabilities". The addition to step 2
   is stricter than before. No safety rule is weakened in the text; the code
   departs from it in B1 to B3.
6. **Dependency.** Only `container-storage-interface/spec v1.14.0` enters the root module;
   Apache-2.0 matches its licence file and the notice. csi-test stays in its own module.
7. **Off.** No command links the driver, and every binary, the storage daemon
   included, is byte-identical to main's.

## Verdict

BLOCKED (B1, B2, B3)
