# NFS7 fill r8 (run `nfs7-20261223-r8`): W0 PASS, waiting for its review

[Window plan](../../NFS7-window-plan.md) · [the jail](../../NFS7-r8-jail.md) ·
[fill r7, blocked](../20261222-nfs7-r7/README.md) · [plan.json](plan.json) ·
[W0 evidence](W0-preflight/) · [W1 dry run](W1.log)

Task a55. Branch `a55-r8` at `9e4da1e7`. Everything so far was read-only: no VM
was started or stopped and nothing was written on f3, Rocky or f2.

## What is new since r7

- The server runs in a VNET jail on f3's private bridge, because f3's production
  pf rules drop everything Rocky sends to f3 itself. pf is not changed.
- W1a makes switch and jail and proves the path with a second, throw-away jail in
  Rocky's place **before Rocky is ever stopped**.
- Two reviews: round 1 blocked on B4 (`pflog0` in every new jail), round 2
  passed at `d59f8220`. Its notes P1 to P4, all on the undo path, are fixed at
  `9e4da1e7`.
- A side effect stays after the window: `if_epair` is loaded on f3 until its next
  reboot.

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
