# Report 955 (NFS6): Linux NFS mount profile

**State: script ready, not measured; 955 stays open.** This machine's kernel
(6.18.44-fc) has no NFS client, so nothing could be measured here.

- Branch `claude/nfs6-mount-profile-b9h7rw`, work up to commit `613b4fc`; this
  report is a separate last commit.
- `uname -n`: `vm`

## Run this on a real Linux machine (not a lab host)

    go build -o /var/tmp/homelabfs-955 ./cmd/homelabfs
    HFS_NFS6_BIN=/var/tmp/homelabfs-955 tools/lab/nfs6-profile.sh

Needs root or passwordless sudo, nfs-utils, iproute2 and python3. Then put
`evidence/table.md` from the printed run directory into section 4 of
`docs/NFS6-result.md` and apply the decision rule in its section 2.

## What changed

- `tools/lab/nfs6-profile.sh`: real `nfs-serve`, three profiles, one and two
  clients, 7 steps each, inside `nfs-guard.sh` plus an overall deadline.
- `tools/lab/nfs6-client.py`: staleness per kind of look, late dirty pages,
  locks between clients; the other workloads are `nfs7-client.py`'s, unchanged.
- `tools/lab/test_nfs6_client.py`: 17 offline tests.
- `docs/NFS6-result.md` (indexed), and links in NFS-guest-path and
  Test-automation. No product code changed, so the default path is unchanged.

## Proof

| Command | Output |
|---|---|
| in `tools/lab`: `python3 -B -m unittest test_nfs6_client` | Ran 17 tests, OK |
| `... test_nfs_scripts` | Ran 26 tests, OK |
| `... test_nfs_guard` | Ran 28 tests, OK (skipped=1) |
| in `tools/docs`: `python3 -B -m unittest` | Ran 62 tests, OK |
| README size, doc size, index and link checks | OK |
| `shellcheck -S warning` on the script | clean |

`-race` does not apply: no Go code changed.

Red first:

- the test file before the client existed: `FileNotFoundError ... nfs6-client.py`;
- the write + fsync row: `KeyError: 'write + fsync of 4 KiB, ms'`.

**Trial of the script, not a result.** One run per profile in an emulated QEMU
VM (no KVM, Ubuntu's stock 6.8.0-163 kernel, real daemon,
`HFS_NFS6_TIMEO=600`): 21 of 21 steps passed. An earlier trial failed at
`fsync` (NFS6-F1 below, now handled by the script) and at `mmap` (`EIO`, 3 s
soft timeout too short for the emulated machine). The trial's behaviour agreed
with the document's expectations; its numbers are deliberately not in the
result document. The small write + fsync report change came after the trial and
is tested offline only.

## Decisions taken

- Provisional profile P2: `hard`, `nolock`, fixed ports, `actimeo=1`,
  `lookupcache=positive`. The rule for keeping it was fixed before measuring.
- Soft mounts only in the script: hard mounts are not allowed on a
  workstation. `hard` is left to the NFS7 window, W6-W8.
- The second client is a second mount with `nosharecache`, because the daemon
  admits one client address.

## Findings

- **NFS6-F1:** after `kill -9`, `nfs-serve` refuses to start until the stale
  admin socket is removed. This is the documented rule, but a `hard` guest
  mount waits until a person does it, and NFS8's G3, G8 and G9 need the step.
- **NFS6-F2:** `nfs7-client.py mmap` assumes 1 MiB I/O; the daemon uses
  64 KiB. W8-b counts 105 mutations and makes about 580. For `a55`.

## Left open

1. The measurement on a real Linux machine, then the final profile choice.
2. `hard` behaviour (NFS7 window) and Rocky's stock kernel (NFS8).
3. A decision on NFS6-F1 before NFS8, and on NFS6-F2 in `a55`.
