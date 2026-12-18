# NFS7 window: fixes after W0 fill r2 (B4, R1, R2, W9 record)

Part of the [window plan](NFS7-window-plan.md) (task a55). The plan is at
its line limit; this page holds the detail of the round after
[fill r2](results/20261218-nfs7-r2/README.md), which stopped on f2 being
down (F1, not a tool fault) and on B4. B1-B3 are in
[NFS7-lan-pin](NFS7-lan-pin.md). The tools decide; this page says why.

## B4: `who` is empty over the tools' ssh

`rocky_stop` (W1b, W2) refuses to stop Rocky while someone is logged in.
The tools reach Rocky by `ssh ... cmd` without a terminal, so they have no
line in `who`, and r2 recorded it empty on the real Rocky
(`W0-preflight/b4-who.txt`). The old check (`! grep -qv '^root '` on a
here-string) read that empty output as one empty line and stopped every
clean stop. Now: blank lines are dropped; **empty output means nobody is
logged in** and the stop goes on. **Any line stops**: another user, or root
on a tty (never the tools' own, which have none). The fakes answer `who`
with r2's recorded (empty) output; the two refusal lines are listed as
unrecorded in `nfs7_fixtures.NOT_RECORDED`.

## R1: rpcbind

r2's W1 dry run (`dryrun/W1.log`) installs `rpcbind 1.2.6-7.el9_8.1` as a
hard dependency of nfs-utils, and Rocky's `90-default.preset` says
`enable rpcbind.*` (`W0-preflight/w1-prereq.txt`), so after W1 it would be
enabled and, after W1b's reboot, listen on port 111.

The client needs no local rpcbind: every mount uses
`vers=3,proto=tcp,port=32049,mountport=32049,mountproto=tcp,nolock`
(`nfs7-client.sh`). With both ports given, `mount.nfs` asks no portmapper;
with `nolock` there is no lock manager and no `rpc.statd`, which is the
only client part that registers with rpcbind. So the default (§9) holds:

- **W1** (`nfs7-rocky.sh prep-packages`): right after the install, when
  this run's transaction installed rpcbind, `systemctl disable --now
  rpcbind.socket rpcbind.service`, journaled (`intent`/`result
  rpcbind-off`). A rpcbind that was there before W1 is left as it is.
  Then nothing may listen on port 111 (`ss -Hlntu '( sport = :111 )'`).
- **W1b and W5b** (`lan-check`, after each reboot): nothing listens on
  port 111, or the step stops.
- **Rollback:** with `--packages`, `dnf history undo` of the run's own
  transaction removes rpcbind with nfs-utils. Without it, nfs-utils is
  kept (§9) and rpcbind stays disabled.
- **End state:** rpcbind installed and disabled, nothing on port 111.

Had the mount options needed a local rpcbind, the default would have been
to stop the window and record why; they do not.

## R2: the rescue path is VNC, not the serial console

Rocky's kernel command line has no `console=ttyS0` and no serial getty
runs (`getty@tty1` only), so `vm console rocky` (the nmdm device
`/dev/nmdm-rocky.1B`) opens a line with no login. The rescue path of §8 is
bhyve's fbuf VNC on f3 `127.0.0.1:5900`:

```sh
ssh -L 5900:127.0.0.1:5900 f3     # then a VNC client on localhost:5900
```

W0 and W1b's console check (read-only: `sockstat -4l -p 5900`) now pass
only when that listener is there; the nmdm line is still recorded, not
counted. The lost-SSH stop (`ROCKY-UNREACHABLE`) prints the tunnel.

## W9's record and the pinned marker

`cleanup --apply` wrote `$E/README.md`, which with `--evidence` on the
fill's folder would overwrite the fill's README. W9 now writes
`$E/W9-README.md`, or `W9-README.N.md` if that exists: never over an
existing file. The pinned marker (§5a) no longer rewrites the README
either: it goes to `$E/PINNED.md`.
