# How late ZFS counts synced writes in its free space (2026-12-24, FreeBSD VM)

For the write floor (`hb5-floor`, task 8l5): a node asks its own disk before a write. If the
answer comes late, the node can pass its own floor.

**Where:** a throwaway FreeBSD 15.1-RELEASE-p8 VM on a workstation, one virtio disk, ZFS, `compression=off`,
`vfs.zfs.txg.timeout` 5. Not f3, no HomelabFS data. **How:** `near.sh`; each append is synced (`fsync`), then `df -k`
is compared with what was really written. `near.txt` is its whole output.

| Case | 0 to 4 MiB left | 4 to 8 MiB left | 8 to 16 MiB left | More |
|---|---|---|---|---|
| Quota 24 MiB, appends of 130 KiB | 104 KiB late | 115 | 121 | 132 |
| Quota 24 MiB, appends of 32 KiB | 16 | 19 | 25 | 256 |
| The same, two writers | 14 | 16 | 22 | 255 |
| Quota 12 MiB, appends of 4 KiB | 0 | 0 | 4 | - |
| A small pool without a quota that fills up, 130 KiB | 0 | 14 | 29 | 2206 |
| Quota 6 GiB, far from the end, 130 KiB | - | - | - | 40042 |

Each number is the most of all looks, in KiB. Near the end it is about one append.

**Not measured:** other releases and file systems, a large pool that others fill at the same time, a snapshot between
look and write, unsynced writes beside, and the floor itself with three daemons.
