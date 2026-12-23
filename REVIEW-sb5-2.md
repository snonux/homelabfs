# Review round 2 for sb5

Reviewed: `sb5-csi-command`, head `3c360bf`. Report only; no reviewed file was changed.
Everything ran in one Linux container: no Rocky, no kubelet, no real NFS mount, no lab host.

**Result: PASS.** B1 is fixed. One part of N1 is left (R1): a race that needs both the
driver's socket and a pod. The merges need the four small steps at the end.

## Round 1 findings

| Finding | State | How checked |
|---|---|---|
| B1 guest reaches the host through a Service | fixed | My packet test, below |
| N1 any path; unpublish removes any empty directory | fixed, but for R1 | My steps again: stage and publish elsewhere answer `INVALID_ARGUMENT`; both empty directories stay |
| N2 IPVS | documented as not supported | Reading only; this kernel has no IPVS |
| N3 `ip_unprivileged_port_start` | fixed | `TestGuestFilterPackets`, `TestGuestFilterFails` |
| N4 `nosuid`, `nodev` | fixed | `TestRealBindOptions`, real mount and kernel: a bind has both even if the staged mount has neither, and keeps them over a read-only remount. For the NFS mount only the arguments and the check are tested |
| N5 filter at publish | fixed | Publish without rules: `guest-filter-missing` |
| N6 certificate end | fixed | Borders, below |
| N7 bus error leaves the driver running | fixed | `TestLaunchFails`; `TestSystemd` with the real systemd |
| N8 stale sentence in Security.md | fixed | Read |

## Packet test

Rules taken from `docs/spec/CSI-deployment.md`; private network namespaces; kube-proxy's
translation written by hand. Without the filter all six callers reached the host.

| Caller | With the rules |
|---|---|
| Guest, uid 65534, directly / through the Service | blocked / **blocked** (round 1: reached) |
| Guest, root, reserved port, directly | reached, as intended |
| Guest, root, reserved port, through the Service | blocked |
| Pod, root, reserved port, directly / through the Service | blocked / blocked |
| Uid 65534 and root through the Service, with the Service routed out of the host-only interface | blocked |
| Uid 65534 and a pod, with a masquerade rule that maps to ports below 1024 | blocked |

## BLOCKING

none

## NON-BLOCKING

**R1. The path check and the mount are two steps, and a pod can change the path in
between** (`internal/csidriver/paths.go:52`, `internal/nodemount/system.go:100`,
`mountArgv` in `internal/nodemount/mount.go:55`). `checkPlace` closes the directory it
checked; later the library and `mount` follow the path again by name. A target may lie
anywhere below `pods/`, so also in a pod's disk-backed `emptyDir`, whose directories the
pod's user can swap for links.

Shown with the real driver, library, `mount` and kernel in a private mount namespace.
A tmpfs stood for the NFS mount, and uid 65534 did the swapping:

- Blind swapping, once a millisecond: after 4,780 publishes (19 s) one mount was in a
  directory outside kubelet's. The driver answered `mount-failed`.
- One swap right before the mount: the same. The next unpublish, with the directory put back,
  answered success; the mount outside stayed.
- No race needed: the pod renames the parent of a published target. Unpublish answers
  success and the bind mount stays.

After the last two, unstage was refused with `mounted-elsewhere`, so the claim is not
released while a mount is left. But that volume then needs an administrator.

Why it does not block: it takes the root-only socket (kubelet or the registrar's
container) and a pod together, much less than N1, which I did not count as blocking
either. The command is off by default. Fix it before the first real node:

- Take only kubelet's own form, `pods/<uid>/volumes/kubernetes.io~csi/<name>/mount`, with the
  `<uid>` of the request. No pod can write there, so all three cases end.
- Until then, name the race in Security.md, "What remains". The text there now reads as
  if the check held until the mount.

**R2. An `nfs:` volume in a pod's specification** makes the guest's root mount from a
reserved port, which the rules let through. By reading only: the canary namespaces enforce
`restricted`, which forbids it, but other namespaces may not, and a PersistentVolume can
even name the port. Security.md names only root and `hostNetwork` pods; one more line would
do.

**R3. No alert uses the new expiry gauge**, and without `--metrics-dir`, which no manifest
has, it is not written. The daily log line is then the only warning.

## Attacks that failed

- **Other mounts:** a target inside the volume itself, or below a bind mount of the same file
  system, is refused at publish and at unpublish. A foreign mount named as the target is
  preserved (`unknown-mount`).
- **`--kubelet-dir` with links:** kubelet's directory, or `pods`, replaced by a link after the
  start: stage, unstage and publish are refused. A link at the start is refused by `openDir`
  (read). `/`, relative paths and overlaps with the credentials or state are refused.
- **Unpublish and unstage without the filter check:** neither removed nor unmounted anything
  that the view's records do not name; a path of another view answers `path-conflict`.
- **Staging root:** the rest of `plugins/`, where the registrar can write, is refused.
- **Rules removed right after the check of a publish:** the publish goes on. That cannot be
  avoided by checking, and Security.md says it.
- **Certificate end:** a warning from exactly 14 days before, daily; an error from the end on,
  daily; correct for an end in the past, in one second and in 200 years.

## Trial merges

Made in throwaway worktrees and not pushed.

- **`origin/main` (`0dd9b32`):** one conflict, `docs/Index.md`; `doc_index.py write` resolves it. The
  key `metrics` (p15) does not touch the CSI command: other binary, other file names.
  Tests of the CSI packages, `metrics`, `admin` and `daemoncli`, vet, FreeBSD build and
  documentation checks pass.
- **`origin/ta5-export-supervisor` (`b33d3ed`):** one conflict, the open points at the end of
  `docs/spec/CSI.md`. Keep sb5's line about the image and drop both others: the supervisor
  answers "Who keeps a refuse-all server up", and sb5 has the filter check. Tests of the CSI
  packages, `csirecord`, `admin` and `daemoncli`, and vet pass. For these I took sb5's whole
  `CSI.md`, so the merged text itself was not checked.
- **All three together:** `main` and `ta5` also conflict with each other in
  `internal/daemoncli/cli.go` and `config.go` (usage text, key list: keep both). I did not
  resolve or test that. **`docs/Index.md` gets 201 lines and its check fails at 200.** This
  count has no review report in it, so whoever merges last has to save a line.

Before the merge of sb5: resolve the index, take the `CSI.md` lines above, save one index
line, and drop this report with its line in `tools/docs/doc_index.py`.

## Report card

Review round 2 for sb5

Checks run:

- `go test -race` of `csicommand`, `csidriver`, `deploy/csi`, `metrics`: ok.
- `go test` of `nodemount`, `csihostapi`: ok.
- `TestSystemd` with `HFS_CSI_SYSTEMD=1`: pass.
- `TestGuestFilterPackets` and my own packet test: pass.
- `go vet`, `golangci-lint`: no findings. FreeBSD build: ok.
- `govulncheck`: no vulnerability that the command calls.
- `doc_index.py check`, `check_doc_size.py --base origin/main`: ok.
- `crap-check.sh`: not available here.
- My probes for paths, links, races, filter and expiry: results above; none is committed.

BLOCKING: none

NON-BLOCKING: R1, R2, R3

Verdict: PASS
