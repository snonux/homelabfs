# NFS7 window r8 (run `nfs7-20261223-r8`): W0 to W9 PASS

[Window plan](../../NFS7-window-plan.md) · [the jail](../../NFS7-r8-jail.md) ·
[fill r7, blocked](../20261222-nfs7-r7/README.md) · [plan.json](plan.json) ·
[W0 evidence](W0-preflight/) · [W1 dry run](W1.log)

Task a55, window 2026-12-22 22:25Z to 22:59Z, tools of `9e4da1e7`. First hard NFS
mounts of HomelabFS from Rocky (stock kernel `5.14.0-741.35.1`) to the daemon in a
jail on f3. Disposable volumes only. The guest gate G1-G10 (`b55`) is **not** part of
this and has not run.

## Results

| Step | Result |
|---|---|
| W1a | Jail and switch made; the self-test passed before Rocky was stopped. f3's pf rules, routes and other bridges unchanged ([before](operator/f3-before-w1a.txt), [after](operator/f3-after-w1a.txt)) |
| W1b, W2-W5b | Rocky stopped cleanly twice, back both times on the same kernel and address. `TestSendQueueCountsUnacknowledgedBytes` passed on FreeBSD as root and as nobody |
| W5c | Rocky reaches the server on the private card (r7 stopped here) |
| W6 fail drill | Writer gets EIO, umount at the first try |
| W6 JUKEBOX drill | Watchdog acts after 124 s without progress; writer gets EIO after 133 s in the call; umount at the first try |
| W6 refuse-all, basic run | Hard mount refused; 256 KiB written and read back with `O_DIRECT` |
| W7 restart while mounted | The old mount goes on at once, umount at the first try |
| W8, three profiles | All sub-steps passed |

| W8, measured | P1 default | P2 `actimeo=1,lookupcache=positive` | P3 `noac` |
|---|---|---|---|
| 4 KiB write + fsync, median / max | 5.0 / 6.6 ms | 4.0 / 6.4 ms | the write itself is synchronous |
| msync of 4 MiB, 1 byte per page, max | 278 ms | 274 ms | 240 ms |
| Other mount sees a rename, max | **60.0 s** | 1.0 s | 0 s |
| Other mount sees data after close and a fresh open, 20 times | at once | at once | at once |
| `O_DIRECT` read-back after a restart (5 READs, 256 KiB) | equal | equal | equal |
| SQLite WAL, 500 rows, checked after a restart | ok | ok | ok |

This confirms P2, the choice of [NFS6](../../../NFS6-result.md), with hard mounts on
Rocky.

## What this does not show

- **W7 did not read back from the server.** Its read was answered by Rocky's page
  cache (mountstats: READ 0; only GETATTR and ACCESS reached the new server). It
  proves the reconnect and the handles. The data after a restart is proven by W8 a
  and d. `b55` must read with `O_DIRECT` and require READ > 0.
- "Two clients" were two mounts on one host and one kernel, not two guests.
- One run of each step; stops were clean, no `kill -9` and no power loss.
- Refusal of an unreserved port on f3 was seen from the tester jail (W1a), not from
  Rocky, whose own filter drops it first.

## End state

Rocky running, no NFS mount, all other VMs stopped, swap 0, no process of the run
on f3 ([f3](operator/f3-end.txt), [W9](W9-README.2.md)); snapshot GUIDs equal on f2
([replication](replication.txt)). Kept as planned: Rocky's second card and the
switch `hfsnfs`, the LAN pin and `90-hfs-nfs7-private.conf`; `if_epair` stays loaded
until f3 reboots. Undo at a later Rocky stop: W3's rollback, with the copy in
`f3:/var/tmp/hfs-nfs7-keep/nfs7-20261223-r8`.

## What is new since r7

- The server runs in a VNET jail on f3's private bridge, because f3's production
  pf rules drop everything Rocky sends to f3 itself. pf is not changed.
- W1a makes switch and jail and proves the path with a second, throw-away jail in
  Rocky's place **before Rocky is ever stopped**.
- Two reviews: round 1 blocked on B4 (`pflog0` in every new jail), round 2
  passed at `d59f8220`. Its notes P1 to P4, all on the undo path, are fixed at
  `9e4da1e7`.

## Evidence before the window

| Check | Result |
|---|---|
| Whole `tools/lab` suite on the workstation, `9e4da1e7` | 1148 tests, 0 failed, 26 skipped |
| [Rehearsal](rehearsal/pass-d59f8220.txt) of W6 to W8 on the workstation, soft mounts, `d59f8220` | `RESULT ALL STEPS PASS` ([summary](rehearsal/summary.json)) |
| W0, 2026-12-22 22:12Z, read-only | PASS |
| W1 dry run | PASS, one change planned: `90-hfs-nfs7-private.conf` |

`9e4da1e7` changes only `rollback_all`, `conf_w0` and `nfs7-net.sh rollback`,
none of which the rehearsal runs. Rehearsed off the lab is not run on the lab: the
jail, the bridge and every FreeBSD fact are first proven by W1a.

W0's facts: Rocky running on `5.14.0-741.35.1.el9_9`, `rocky.conf`
`c101adf1…4c581` as in r7, all other VMs stopped, f3's swap unused, installed and
running kernel both `15.1-RELEASE-p2`, no jail and no epair on f3, no Ethernet
rules in pf, bridge filtering off.

## Artifacts

`plan.json` SHA-256
`6771e66c638898c87c191cd31f1d91746382c849614dfebfed09d8625c0b6b4d`; hashes in
[artifacts.txt](artifacts.txt). Both binaries are byte for byte those of r7, built
from `6678aa75`, which is also what the rehearsals ran (the Linux build). Later
changes on main are not in them. Against r7, `nfs7-jail.sh` is new and
`nfs7-net.sh`, `nfs7-serve.sh` and `nfs7-window.sh` changed.

## Rules for the window

As in r7: each step is dry-run on the real hosts, compared with section 6 of the
plan and applied only on a match; any difference ends the window. Rocky stops only
by `vm stop`. No new step starts above 95 % of the weekly usage.
