# NFS7 window, W0 fill r4 (run `nfs7-20261218-r4`, 2026-12-18): STOP

> **What:** the fourth W0 fill of the NFS7 window (task a55) on main
> `55fa9741`, after window r3 (W1-W3 applied, STOP at W4, rolled back).
> **When:** before fixing W0's run-directory check and the next fill.
> **Sections:** outcome; the blocker; observed facts; artifacts; next.
> Not normative: the plan and the tools decide.

[Window plan](../../NFS7-window-plan.md) · [r3 fixes](../../NFS7-r3-fixes.md) ·
[window r3](../20261218-nfs7-r3/README.md) · [plan.json](plan.json) ·
[W0 evidence](W0-preflight/)

**W0 outcome: STOP (fail closed); one failed check.** W1's dry run was
not run: the coordinator's order was "if W0 passes", and the driver's gate
refuses W1 after a failed W0. Everything was read-only: no VM was started
or stopped; nothing was written on f3, Rocky or f2. No key material was
read. iom1-3, f0, f1, r0-r2 and the f2 sink were not touched. No NFS
mount. Operator: local lab agent, worktree at `55fa9741`, 18:08-18:10Z.
Deviations from r3 are in **bold**.

## The blocker (B5): W0 refuses r3's keep directory

`W0.log`: `W0: an hfs-nfs7-* directory exists that no record explains`.
The run-dirs read is `ls -d /var/tmp/hfs-nfs7-*` on f3, and it now finds
**`/var/tmp/hfs-nfs7-keep`**. That directory was made by window r3, and the
plan keeps it on purpose (§9; W9 keeps the byte copy). It holds only
`nfs7-20261218-r3/`: `rocky.conf.before` (SHA-256 `c101adf1…4c581`, W0's),
its `.sha256` and `net.journal`, whose last lines are r3's
`rollback-conf` and `rollback-switch` rc 0 (`r4-rechecks.txt`). The
same tree exists on Rocky (`nfs7-20261218-r3/`: `rocky.journal`,
`dnf-assumeno.txt`, `10-hfs-lan.link`), but Rocky's preflight does not
check run directories. A record explains the directory (window r3), but the check cannot see
records. Every other W0 check passed. Default taken: STOP; **nothing
removed** (failed and kept resources are preserved, and §9 keeps the keep
directories). Fix to review: the check should accept
`/var/tmp/hfs-nfs7-keep` when it holds only directories of earlier runs
recorded under `docs/lab/results/` (here `nfs7-20261218-r3`), and still
STOP on any `hfs-nfs7-<run>` run directory or an unknown entry. The fix
changes `nfs7-window.sh`'s hash, so the next fill is r5.

## Observed facts (UTC 18:09)

| Fact | Observed | Command / evidence | vs r3 |
|---|---|---|---|
| f3 | FreeBSD 15.1-RELEASE-p2, `hw.physmem` 16879837184, swap 0, forwarding 0, pf enabled with no anchors | `f3.txt` | as r3 |
| VMs | rocky Running (**pid 16481**, started by r3's rollback 15:52:53Z); freebsd, hfs-test0..2, iom1-3 Stopped; vmm `rocky` only | `vm list`, `ls /dev/vmm` | **pid changed (r3: 53521)** |
| M0 (§2) | free 1880573 + inactive 363587 pages, ARC 5764931432 − c_min 527494912 → **14429515880 B = 13.44 GiB**; M0 + 12 GiB ≥ 13 | driver's `mem_available` | **lower (r3: 13.88 GiB)**, still passes |
| Switches | `public`, `hfslab`; **no `hfsnfs`** (r3 rolled it back); no 172.31.254.0/24 on f3 or Rocky; nothing on 32049 | `vm switch list`, `ifconfig`, `netstat`, `sockstat` | as r3's W0 |
| rocky.conf | SHA-256 `c101adf1…4c581` (= r3's W0), 9p 0:7:0, no `network1_*` | `sysrc -a`, `sha256 -q` | as r3's W0 |
| Last Rocky start | **2026-12-18 15:52:53Z**: `0:4:0 nvme, 0:5:0 virtio-net, 0:6:0 fbuf`, 9p 0:7:0; no second NIC; network1 slot 0:5:1 free | `vm-bhyve.log`, `f3-net.txt` | **new start (r3's rollback)**, same slots |
| Console | VNC 127.0.0.1:5900 listening (bhyve 16481); `/dev/nmdm-rocky.1B` recorded | console section | as r3 |
| Rocky kernel | running and default `5.14.0-741.35.1.el9_9`; up 2:16 | `uname -r`, `grubby`, `uptime` | as r3 |
| nfs-utils, rpcbind | **nfs-utils 2.5.4-45 and rpcbind 1.2.6-7.el9_8.1 installed** (r3's W1, dnf 84); rpcbind.socket, rpcbind.service and nfs-server disabled; **nothing on port 111** | `rpm -q`, `systemctl is-enabled`, `ss` | **changed by r3's W1, as expected** |
| LAN pin | **`/etc/systemd/network/10-hfs-lan.link` (MAC 58:9c:fc:4c:38:84 → enp0s5) in place; `ID_NET_LINK_FILE` points to it; connection enp0s5 bound by MAC, `interface-name` empty** | `r4-rechecks.txt` | **changed by r3's W1, as expected** |
| Rocky network | enp0s5 10.20.0.123/24, default via 10.20.0.1; only lo, enp0s5 and wg0, no second NIC; **NM UUIDs of `lo` and `wg0` differ from r3** (`52213bbb…`, `8df3e071…`; r3 `76e28e4d…`, `74f84261…`): they are runtime connections that NM makes again at each boot (two reboots in r3); enp0s5's `7e548eda…` is unchanged | `nmcli`, `ip` | **deviation, explained** |
| Rocky other | ip_forward 0; k3s inactive; no NFS mount; who empty; 11173 MiB available, swap 0; firewalld only | `rocky.txt` | as r3 |
| iormesh | clean | `rocky-iormesh.txt` | as r3 |
| Keep directories | **f3 and Rocky: `/var/tmp/hfs-nfs7-keep/nfs7-20261218-r3/`** (contents above) | `r4-rechecks.txt` | **new, from r3; B5** |
| Replication | push job `Status: done`, Last Run 18:03:21Z, all six DONE, Pruning Done; `repl_done` rc 0; recheck 18:09:42Z same | `f3.txt`, `repl-recheck.txt` | as r3 |
| Tools | **`nfs7-rocky.sh` `da1db222…`, `nfs7-serve.sh` `4250321f…`, `nfs7-client.sh` `e134bea4…`, `nfs7-window.sh` `e1ed9c18…`** (r3 fixes); vms.sh, nfs7-net.sh, nfs7-client.py unchanged | `artifacts.txt` | **changed** |

## Artifacts

Built from `55fa9741` with `GOOS=freebsd GOARCH=amd64 CGO_ENABLED=0`, `-trimpath
-buildvcs=false`; `go build -a` twice gave the same hash. Results:
`homelabfs` **`f8b64f8872c08653220117c3720353bed8a72af56d67a89a2e3f1819217d0edd`**,
`nfsfront.test`
**`a20cee31ac3a834a81e537a67c71f7e83d93bc6c783299834668e0399bfa942a`**.
Both differ from r3 because main gained k55 S5 part 1. The `go env`
values are in `artifacts.txt`: GOAMD64=v1, GOFLAGS empty,
GOVERSION=go1.27.4-X:nodwarf5, GOTOOLCHAIN=local. `plan.json` SHA-256 is
`aae19581abc5f6dbf9e72855a8233ac530044b58da4934c0c23a18891c56be40`, with
`--expect-slot 5:1` and the same five `--repl` pairs.

## Next

1. Fix B5 in W0's run-dirs check and review it.
2. Make a fresh fill r5 with `--evidence docs/lab/results/20261218-nfs7-r5`.
   Its W0 must pass.
3. Run the W1 dry run on the real gate. It should report nfs-utils
   already installed, the `.link` file already in place and the
   connection already bound by MAC.
4. Review, then the window as in r3: dry run, comparison, apply.
