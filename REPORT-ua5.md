# Report ua5: node mount library

> **What:** worker summary of task ua5. **When:** at review and merge; drop this
> commit at merge. **Sections:** Result; Finding; Proof; Decisions; Open.

- Branch `claude/homelab-nfs-guest-path-tyqkbr`, commit `bc1c3812` (this report is a separate last commit).
- Host (`uname -n`): `vm`

## Result

The task is complete as one slice. `internal/nodemount` (Linux only, no CSI or
Kubernetes code, imported by nothing) has `Open`, `Stage`, `Publish`, `Unmount`,
`Lookup` and `Records`.

| Done when | How | Test |
|---|---|---|
| Normal umount only, argv pinned | Only `umount TARGET` | `TestUmountArgvIsPinned` |
| One 15 s window per mount and restart, surviving a driver restart | Durable before the first attempt, on `CLOCK_BOOTTIME`, keyed by export authority | `TestWindow*`, `TestReturnedAuthorityGetsNoWindow` |
| Blocked children joined, never killed or doubled | Each child holds an inherited `flock`; the next driver finds it by that, not by PID | `TestBlocked*`, `TestChildSurvivesTheDriver` |
| Every wait recorded | Record, log and `Config.Observe` (metric hook); 0 s waits too | `TestZeroWaitIsRecorded` and others |
| Identity mismatch refused | Type, source, port, options, device, root inode; then unmounted by the same rule | `TestIdentityMismatchIsRefusedAndUnmounted` |
| All mount namespaces checked | `mountinfo` of every task; an unreadable one is an error | `TestAllMountsReadsEveryTask`, real run |

Also changed: `docs/spec/CSI.md`, one paragraph in `docs/Test-automation.md`, one
sentence in `docs/Code-tour.md`. The default daemon path is unchanged:
`go list -deps ./cmd/...` does not contain the package.

## Finding: umount can succeed before the data is written

On Linux 6.8 a page dirtied through a mapping after the last close was still
unwritten when `umount` returned 0 and no namespace listed the mount. The WRITE
reached the server only after that. By the old text of CSI.md the host could then
revoke the export and lose the page. Success for a staged mount now also needs the
superblock gone from `/proc/fs/nfsfs/volumes` (`superblock-alive` until then).
CSI.md is corrected. **NFS8 (`b55`) should repeat this on Rocky's 5.14 kernel.**

Second correction: the source `<address>:/` is the same for all views of a host, so
the checks compare source and port.

## Proof

- Red first: the tests were run against stubbed `Stage`, `Publish` and
  `Unmount`: 37 tests failed, for example
  `TestUmountArgvIsPinned: not implemented`. This run was made after the first
  implementation was written, so it shows that the tests can fail, not that they came first.
  Two later changes were test-first:
  - `TestIdentityMismatchIsRefusedAndUnmounted/root_inode`: `target-conflict: ... was recorded with other parameters`
  - `TestSuperblockThatOutlivesTheUmountBlocksSuccess`: `error <nil>, want unavailable superblock-alive`
- Mutations: 24 of 24 caught (lazy flag, window reopened, no bound, child killed
  with the driver, no lock, skipped namespace, superblock or inode check, ...).
- `go test -race -count=1 ./internal/nodemount`: `ok 4.307s`; the window, join and
  child tests five more times under `-race`: `ok 13.162s`.
- `golangci-lint run ./internal/nodemount/`: `0 issues.`; `go build ./...` for Linux and
  FreeBSD, `go vet` of the package for both: clean.
- `tools/docs`: doc size, index, links, README size and 62 unit tests: OK.
- `TestRealNFSMount` and `TestPlacement`: PASS as root in a disposable QEMU VM (Ubuntu
  kernel 6.8.0-163, nfs-utils 2.6.4), once with a soft mount and once with the
  library's hard options. This container's own kernel has no NFS client, so there
  `TestRealNFSMount` skips. Steps:

```
PASS a wrong root inode is refused and unmounted
PASS staged, verified, written
PASS busy without a server restart: one attempt
PASS busy after a server kill and a driver restart: 4 attempts, 3.7 s
PASS published read-only, data survived the kill, unpublished
PASS a copy in another mount namespace blocks success
PASS a blocked mount is joined across two driver restarts: one child
PASS a page written after the umount returned: success only then
```

Not proven on a real mount: a umount that itself blocks (none did in the VM).
That path is covered by the fake and by real child processes. The busy step above
was caused by a file the test held open, not by NFS1-F1.

## Decisions

- The library refuses to start outside the guest's root mount and network
  namespaces and initial PID namespace.
- The real test mounts soft by default, as the local NFS rule requires. Hard is
  opt-in, for a disposable VM only.
- Bind mounts for pod targets are included: the umount rule and the
  check on the target cover them, and they share the code.
- After a failed or refused mount that is gone, the same `s` may be tried again.
- An unreadable record or mount table stops the operation.
- No cache options yet: `955` decides them. A mount that shows any is refused.

## Open

1. Packaging must keep mount children out of the pod's cgroup, or stopping the pod
   kills them. The library cannot prevent that. (CSI.md, Open)
2. The front end does not report its root `fileid`; the host API needs it.
3. Cache options from `955` go into `fixedOptions` and the option check.
4. Retired records are never deleted; a retention rule is needed.
5. The driver must connect `Config.Observe` to a metric.
6. Rocky 5.14 and SELinux are untested (`b55`).

Overlap: none in code. `955` may also edit the "Local NFS runs" section of
`docs/Test-automation.md`; sibling CSI tasks may edit `docs/spec/CSI.md`.
