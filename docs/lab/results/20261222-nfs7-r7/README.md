# NFS7 fill r7 (run `nfs7-20261222-r7`, 2026-12-22): W0 PASS, not yet run

[Window plan](../../NFS7-window-plan.md) · [window r5](../20261218-nfs7-r5/README.md) ·
[r6 undo](../20261219-nfs7-r6-undo/README.md) · [plan.json](plan.json) ·
[W0 evidence](W0-preflight/) · [W1 dry run](W1.log)

Task a55. Base: main `6678aa75` (n65 merged: volume lock and dead-man fixes in
`nfs7-serve.sh`) plus one tool change made for this fill, below. Everything so
far was read-only: no VM was started or stopped and nothing was written on f3,
Rocky or f2.

## Round 1 stopped, and the change

W0 first stopped at 18:49Z ([round1-stop](round1-stop/)): Rocky has no `nc`,
which W5c's drop-counter probe used. No package was installed. The probe in
`nfs7-rocky.sh` (`prep_net_verify`) now uses `socat`, which Rocky has: same
source port 40000, same 3 s connect timeout, exit 0 only when connected (tried
on the workstation against an open and a closed port). A probe that fails for
another reason cannot pass the step, because the `out` drop counter must rise.
`ROCKY_TOOLS` in `nfs7-window.sh` asks for `socat` instead of `nc`. In
`nfs7-unrecorded.txt` only two hashes changed: `nfs7-rocky.sh` and the W0
heredoc that carries the tool list. The three recorded answers of
`nfs7-rocky.sh` (pin-check, lan-check, boot-check) still count, because
`nfs7_recorded.py` proves that the script is unchanged outside
`prep_net_verify`, which none of them runs.

## Round 2: W0 PASS (18:50Z)

| Fact | Observed |
|---|---|
| VMs | rocky Running (pid 6387); freebsd, iom1-3, hfs-test0..2 Stopped |
| f3 memory | free 3220734 + inactive 114912 pages, ARC 109941488 B above c_min; swap 0; forwarding 0 |
| rocky.conf | SHA-256 `c101adf1…4c581`, as in r5; no `network1_*` |
| Slots | network1 gets `0:5:1`, free |
| Rocky | running and default kernel `5.14.0-741.35.1.el9_9`; nfs-utils 2.5.4-45; LAN pin in place; no NFS mount |
| iormesh | clean |
| Keep directories | r3 and r5 on both hosts, accepted; f3 keeps r5's run directory |
| Replication | done, last run 18:46:07Z, all six DONE |

f3 had been powered off and was started at about 17:45Z today; Rocky started
with it.

**W1 dry run** ([W1.log](W1.log)): `RESULT PASS W1`. nfs-utils and the LAN pin
are there. One change is planned: `90-hfs-nfs7-private.conf`, which stops
NetworkManager's default profile on the private card (fix B6 of r5).

## Artifacts

`plan.json` SHA-256
`bfe1ab76c80bc5d60824351c402c8b149612a6a70054d09b9cf5796228c88f18`; build flags
and hashes in [artifacts.txt](artifacts.txt). `homelabfs` was built twice with
the same hash. It and `nfsfront.test` differ from r5 because main moved on.

## Decisions carried into the window

- W8-b makes about 577 real mutations; this is a stated exception (plan §6).
- NFS6-F1 (a killed daemon leaves its admin socket, and the next one refuses to
  start) does not occur here: every restart in W6-W8 follows a SIGTERM stop, and
  after SIGQUIT only a refuse-all server starts, which makes no admin socket.
- Every step: dry run on the real hosts, comparison with §6, `--apply` only on a
  match; any difference ends the window. Rocky stops only by `vm stop`.
