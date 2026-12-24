# NFS guest gate r9, 2026-12-23: G1 to G10 passed

Run `nfs7-20261223-r9` of the [run sheet](../../Guest-gate-run.md) on f3 (server, in a
jail) and Rocky (client): stock kernel `5.14.0-741.35.1.el9_9`, hard NFS mounts, NFS6
profile `p2`. 76 attempts, 76 passed, none failed, none inconclusive. This is the gate
that replaces zq3 ([NFS guest path](../../../NFS-guest-path.md#guest-gate-replaces-zq3)).

| Gate | Attempts | Measured |
|---|---|---|
| G1 mount | 3 | mount, read, write and unmount |
| G2 ids | 2 | owners, groups, permission errors |
| G3 server killed | 5 | 150 of 150 acknowledged writes read back in each; slowest write 3.1 s, over the restart |
| G4 names, objects, payload, journal | 5 | the volume filled to `ENOSPC`: 2,867 empty files, 64 files, 52 rounds |
| G5 mmap | 3 | slowest `msync` 257 ms; the limit was 822 ms |
| G6 locks | 3 | flock and POSIX locks between processes |
| G7 pods | 2 | two pods, SELinux enforcing |
| G8 restart with open files | 3 | 150 of 150 read back; slowest write 3.1 s |
| G8 unmount after a clean stop | 20 | first try in every attempt, gone after at most 0.05 s |
| G8 unmount after a kill | 20 | first try in every attempt, gone after at most 0.06 s; NFS1-F1 did not appear |
| G9 SQLite WAL | 6 | integrity check passed; restart between, during, and by a kill |
| G10 authority revoked, server stopped | 4 | no write acknowledged after the end, no access below the mount point |

- Every read-back after a restart came from the server, not from Rocky's page cache.
- Server: commit `772ac14a` (full race suite passed before). Tools: `5d9b9bce`. Both
  hashes were rebuilt by the fill's reviewer; `plan.sha256` starts with `f681b0a9`.
- First attempt 12:19, last verdict 13:57 local time. `cleanup --apply` passed at 13:59.
- Rocky was not stopped. Left on the hosts, as the sheet says: the switch, Rocky's second
  card and `nfs-utils`, and `/var/tmp/hfs-nfs7-*` with logs.

## Deviations

- The dry run before G1 ended with 1: `bin.sha256` exists only after the first volume was
  made. The hash was compared by hand on f3. The dry run after G1 passed (noted on `vc5`).
- At 12:30, between G1 and the real run, the laptop that drives the test ran out of memory
  because of another program. No attempt was open.

## Limits

One client, one server on one host, no power cut (`o55`), and the test volume of 64 MiB.
A comparison with kernel 7.3.4 is a reading of two reports. What the gate does not cover
is in [Guest-gate](../../Guest-gate.md).

## Files

`GATE/ATTEMPT/` has the raw evidence with its `SHA256SUMS`. Check it again with
`python3 tools/lab/guestgate_eval.py evaluate` and this folder. Left out: both programs, and
the copies of the 14 tools, which are those of `5d9b9bce`. Replaced in `guestgate.log`:
hardware addresses (`MAC`).
