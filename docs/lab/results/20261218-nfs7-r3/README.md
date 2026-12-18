# NFS7 window r3 (run `nfs7-20261218-r3`, 2026-12-18): W0 PASS; window W1-W3 PASS, STOP at W4, rolled back

> **What:** the third W0 fill of the NFS7 window (task a55) on main
> `81f9be2d` and the window run on it: W1-W3 applied, STOP at W4's dry
> run, rollback. **When:** before fixing W4 and the next fill.
> **Sections:** the window; W0 outcome; observed facts; W1 and W1b dry
> runs (fill); the dry-run rule; artifacts; commands for W1-W9.
> Not normative: the plan and the tools decide.

[Window plan](../../NFS7-window-plan.md) · [LAN pin (B1-B3)](../../NFS7-lan-pin.md) ·
[r2 fixes (B4, R1, R2, W9)](../../NFS7-r2-fixes.md) · [fill r2](../20261218-nfs7-r2/README.md) ·
[plan.json](plan.json) · [W0 evidence](W0-preflight/) · [W1 dry run](W1.log) · [W1b dry run](dryrun/)

## The window (15:47-15:54Z, after review PASS of this fill)

Each step: (a) dry run on the real hosts, (b) comparison with §6 written
into `Wn.log`, (c) `--apply` only on a match, (d) result. Journal:
`journal`; outcomes: `state.json`.

| Step | Outcome | Key facts (log) |
|---|---|---|
| W1 | PASS | dry run matched; nfs-utils 2.5.4-45 + 9 baseos deps (dnf history 84); `rpcbind.socket`/`.service` disabled, nothing on port 111; `needs-restarting -r`: no reboot; `10-hfs-lan.link` installed, connection bound by MAC (`W1.log`) |
| W1b | PASS | dry run on the **real gate** (N5) matched; clean ACPI stop, admission 15002439096 B, start, SSH; kernel 741.35.1; `lan-check`: enp0s5 by `10-hfs-lan.link`, bound by MAC, nothing on 111. Observation: the initramfs (only `99-default.link`) names the NIC before switch-root; the real root's udev re-applies the `.link` (systemd 252, v240 rule: re-rename unless `NamePolicy=keep`) (`W1b.log`) |
| W2 | PASS | dry run matched; who empty, iormesh clean, clean stop in 4 s, no vmm context (`W2.log`, `W2-after.txt`) |
| W3 | PASS | dry run matched; switch `hfsnfs` 172.31.254.1/24, no ports; forwarding 0; byte copy SHA-256 = W0's; `rocky.conf` + exactly three `network1_*` keys; no pf change (`W3.log`, `W3/`) |
| W4 | **STOP (dry run)** | `FAIL …/bin/homelabfs missing (stage it first)`: **tool defect**: `w4` stages the binary only with `--apply`, but `nfs7-serve.sh volume-init` checks the staged binary and its SHA-256 before its dry-run branch, so W4's dry run cannot pass. Nothing applied in W4 (`W4.log`) |
| rollback | PASS | dry run matched W3's rollback and §2's restart; applied: `rocky.conf` restored (SHA-256 = W0), switch destroyed, Rocky started (admission 14989277824 B), no network1 in the bhyve line (`rollback.log`) |
| W5-W9 | not run | the window ended at W4 |

**End state (§2, §9):** Rocky running on 741.35.1 (W0's kernel), all four
FreeBSD VMs and iom1-3 stopped, swap 0, no run process, no NFS mount, no
`hfs-nfs7-<run>` run directory; forwarding 0, pf unchanged. Kept as §9
says: nfs-utils, rpcbind disabled with nothing on 111 (R1), the LAN pin;
keep directories with the byte copy and journals on f3 and Rocky. Not
present (rolled back): switch `hfsnfs`, Rocky's second NIC. Replication
done; GUIDs of `@zrepl_20261218_155317_000` equal on f3 and f2 for the
lab parent, hfs-test0..2 and rocky (`rollback-final/`, `replication.txt`).
**Next:** fix the W4 dry run (stage-check in a dry run, or skip the
staged-binary checks when not applying), review, and a fresh fill; W1's
changes are in place and its re-run is idempotent ("already installed").

**W0 outcome: PASS** (`W0.log`: `RESULT PASS W0`; `state.json` W0
`passed`, 15:38:08Z). The W1 dry run passes on the real gate; the W1b dry
run passes against a projected gate state (below). Next, after review of
this fill: W1 with `--apply`. Everything here was read-only: no VM was
started or stopped, nothing was written on f3, Rocky or f2; no key file,
`zrepl.yml`, `/keys`, token or `stdout.log` was read; `iom1-3`, the f2
sink, f0, f1, r0 and r1 were not touched; no NFS mount anywhere. Operator:
local lab agent, worktree pinned to `81f9be2d` (origin/main `7f54420e` adds
only a progress-report line), 15:37-15:45Z.

Deviations from fill r2 are in **bold**.

## Observed facts (§1 and W0's expectations)

| Fact | Observed (UTC 15:38) | Command / evidence | vs §1 / r2 |
|---|---|---|---|
| f3 OS | FreeBSD 15.1-RELEASE-p2 GENERIC amd64 | `uname -a` (`f3.txt`) | as §1, r2 |
| f3 RAM | `hw.physmem` 16879837184, page 4096 | `sysctl` | as §1, r2 |
| VMs | rocky Running (pid 53521, 12G, VNC 127.0.0.1:5900); freebsd, hfs-test0..2, iom1-3 Stopped | `vm list` | as r2 |
| vmm contexts | `rocky` only | `ls /dev/vmm` | as r2 |
| f3 swap | 0 of 2 GiB | `swapinfo -k` | as r2 |
| M0 (§2) | free 1672995 + inactive 696129 pages, ARC 5723694840 − c_min 527494912 → 14900131832 B = 13.88 GiB; M0 + 12 GiB = 25.88 ≥ 13 | `sysctl`, driver's `mem_available` | as r2 (14905502720) |
| f3 forwarding | 0 | `sysctl` | as r2 |
| Switches | `public`, `hfslab` 172.31.253.1/24; no `hfsnfs` | `vm switch list` | as r2 |
| 172.31.254.0/24 | absent on f3 and Rocky (addr, route, podman) | `w0_checks` | as r2 |
| Port 32049 | nothing listens | `sockstat -4l -p 32049` | as r2 |
| f3 pf | enabled 10 d 06 h, no anchors | `pfctl -s info; -s Anchors` | as r2 (§9: no f3 pf change) |
| rocky.conf | 9p `-s 0:7:0`; network0 virtio-net `public`, MAC 58:9c:fc:4c:38:84; no `network1_*`; SHA-256 `c101adf1…4c581` | `sysrc -f … -a`, `sha256 -q` | as r2 (same hash) |
| network1 slot | vm-bhyve 1.7.5; last start `0:4:0 nvme, 0:5:0 virtio-net, 0:6:0 fbuf`, 9p 0:7:0; "PASS slot check: network1 gets 0:5:1, free" | `f3-net.txt`, `vm-bhyve.log`, `pkg query` | as r2 |
| Console | `/dev/nmdm-rocky.1B` (no login: no `console=` on Rocky's command line, `serial-getty@ttyS0` inactive, `getty@tty1` active); **VNC 127.0.0.1:5900 listening; `console_ok` now counts only VNC (R2 fix)**; nobody holds the nmdm | `f3.txt` console section, `rocky-rechecks.txt`, `fstat` | **R2 fixed** |
| Rocky kernel | running and default `5.14.0-741.35.1.el9_9`; kernel-core .33.1, .34.1, .35.1 | `uname -r`, `grubby`, `rpm -q` | **§1 now names 741.35.1** (r2 deviation gone) |
| nfs-utils, rpcbind | nfs-utils, rpcbind and gssproxy not installed; nothing on port 111; preset `enable rpcbind.*` | `rpm -q`, `ss -Hlntu '( sport = :111 )'` | as r2; R1 handled by W1 now |
| Rocky network | `enp0s5` 10.20.0.123/24, default via 10.20.0.1; `wg0`; NM enp0s5, lo, wg0 | `ip`, `nmcli` | as r2 |
| B1 NM binding | connection `enp0s5` (7e548eda-…0e30): `interface-name=enp0s5`, MAC empty, no `match.interface-name`; `ID_NET_LINK_FILE=…/99-default.link`, scheme `rhel-9.0`; `/etc/systemd/network/` empty | `rocky-rechecks.txt` | as r2 (W1's lan-pin has work) |
| Rocky filter | firewalld only; public zone tcp 22, 9090 | `nft list ruleset` | as r2 |
| Rocky other | `ip_forward` 0; k3s inactive; podman `podman` only; no NFS mount; 11105 MiB available, swap 0; up 1 d 5:11; `who` empty (0 lines); no `/var/tmp/hfs-nfs7-*`; last `dnf history` ID 83 | `rocky.txt`, `rocky-rechecks.txt` | as r2 |
| iormesh | clean (rc 0); 12 eBPF programs, all systemd's | `rocky-iormesh-check.sh` | as r2 |
| B2 host key | strict ssh with `HostKeyAlias=rocky`: rc 0; without it: rc 255 | `b2-hostkey.txt` | as r2 |
| Replication | **push job `Status: done`, Last Run 17:33:52 EET (15:33:52Z), all six filesystems DONE, both pruning phases Done; `repl_done` rc 0** (local job's known `ExecErr` accepted) | `zrepl status --mode dump` (`f3.txt`), `b3-repl.txt`; recheck 15:39:39Z: same, `repl_done` rc 0, f2 answers ping (`repl-recheck.txt`) | **F1 resolved** (r2: planning-error, f2 down) |
| Run data dataset | `/var/tmp` = `zroot/var/tmp` (local snapshot job, not pushed) | `zfs list` | as r2 |
| Run dirs, daemons | none on f3 | `ls -d`, `ps` | as r2 |
| Tools | `nfs7-*.sh` mode 100755; **`nfs7-rocky.sh` `4dc51653…`, `nfs7-window.sh` `16cccae1…`** (B4, R1, R2, W9 fixes) | `artifacts.txt` | **changed since r2** |
| Evidence folder | `docs/lab/results/20261218-nfs7-r3/`: every command needs `--evidence` | | as r2 |

## W1 and W1b dry runs (real hosts, nothing applied)

**W1** (`W1.log`, 15:38:30Z, the real gate: W0 passed): `RESULT PASS W1`.
`prep-packages`: nfs-utils not installed; `dnf --assumeno` (metadata cache,
last check 1:54 h old) lists `nfs-utils 1:2.5.4-45.el9` and 9 hard
dependencies, all `baseos` (gssproxy, libev, libnfsidmap, libverto-libev,
python3-pyyaml, quota, quota-nls, rpcbind 1.2.6-7.el9_8.1,
sssd-nfs-idmap), no kernel, grub2, systemd, selinux-policy or dracut
package; printed `+ dnf -y install --setopt=install_weak_deps=False
nfs-utils` and **`+ systemctl disable --now rpcbind.socket
rpcbind.service`** (R1). `lan-pin`: the `.link` file (`[Match]
MACAddress=58:9c:fc:4c:38:84`, `[Link] Name=enp0s5`) and `+ nmcli
connection modify 7e548eda-… 802-3-ethernet.mac-address
58:9c:fc:4c:38:84 connection.interface-name ""`, both printed only.
**Against the plan (§6 W1, R1):** matches: BaseOS `nfs-utils-2.5.4-*.el9*`,
only hard dependencies, rpcbind disabled at once, the B1 pin as in
NFS7-lan-pin. The port-111 check (`no_portmapper`), `needs-restarting -r`,
`mount.nfs` and `is-enabled` run only with `--apply`; their inputs are
present today (`ss`, `needs-restarting`, nothing on 111).

**W1b** (`dryrun/W1b.log`, 15:38:39Z): **the driver still gates W1b on W1
applied, so this dry run used a scratch copy of the fill** (same
`plan.json`, binaries, `W0-preflight/`) whose `state.json` adds a projected
W1 `passed` (`dryrun/state-projection.json`). Only the gate saw it; every
remote command was the tool's own read-only one; this run's `state.json`
holds W0 only. Output: console check passed (`vnc 127.0.0.1:5900`);
replication idle; **`who` empty accepted (B4 fix, on the real Rocky)**;
iormesh clean (`dryrun/W1b-iormesh.txt`); `+ vms.sh --approved-action
stop-rocky`; "admission projected as after stop-rocky (… available = W0's
M0 14900131832 + 12 GiB)", "admission: available 27785033720 bytes";
`+ vms.sh --approved-action start-rocky`; `+ wait for ssh; nfs7-rocky.sh
lan-check`; `RESULT PASS W1b`. **Against the plan (§6 W1b,
NFS7-lan-pin "The proof"):** matches: console, W2's checks, printed stop,
projected admission, printed start. `lan-check` (with the **port-111
check** added by R1) runs only after the real start, so the dry run prints
it. Cosmetic as r2: the projection shows rocky as `Running Stopped`.

## The dry-run rule for the window (binding from W1 on)

Every W step first runs as a dry run on the real hosts (the same command
without `--apply`). The operator compares it with the plan's expected
output (§6; NFS7-lan-pin for W1, W1b, W5b; NFS7-r2-fixes for R1) and
records the comparison in the step's log. Only when they match is the
step applied with `--apply`; any difference stops the window with nothing
applied in that step, recorded and reviewed like a W0 STOP. W1's dry run
above is that check for W1. W1b's dry run must be repeated on the real
gate after W1 is applied (no projection then). W9 writes `W9-README.md`,
never this README.

## Artifacts

Built on the workstation from `81f9be2d`, reproducible (`go build -a`
twice, same hash; go1.27.4): `GOOS=freebsd GOARCH=amd64 CGO_ENABLED=0 go
build -trimpath -buildvcs=false ./cmd/homelabfs` →
`8877b60adefb92ea67a9c0e620f1da53d47f18fec011e0acc8cf25d971cc6433`;
`go test -c ./internal/nfsfront`, same flags →
`890bb3b3948bec70455298deccee354ac525d89cf1a72d6121faa9cde7cd255a`
(**both differ from r2**: main gained f65, d65, g65). The `.bin` copies
are not committed. `plan.json` SHA-256
`aa50eddc96d9de243e18e8d8ef50fc9e70d18a8018308d97c19e29d2fe79f1aa`,
`--expect-slot 5:1`, five `--repl` pairs (lab parent, hfs-test0..2, rocky
→ `zdata/sink/f3/zroot/bhyve/…`); tool hashes in `artifacts.txt`.

## Commands for W1-W9 (this fill, after review)

`SSH_AUTH_SOCK=/run/user/1001/gcr/ssh`, from a checkout whose tools match
`plan.json` (main `81f9be2d` or later with the same tool hashes):

```sh
RUN=nfs7-20261218-r3; E=$PWD/docs/lab/results/20261218-nfs7-r3; W=tools/lab/nfs7-window.sh
# each step: dry run, compare with the plan, then the same line with --apply
$W run --run $RUN --evidence $E --step W1  [--apply]  # nfs-utils, rpcbind off, LAN pin
$W run --run $RUN --evidence $E --step W1b [--apply]  # console, stop, start, lan-check (+ port 111)
$W run --run $RUN --evidence $E --step W2  [--apply]  # clean Rocky stop
$W run --run $RUN --evidence $E --step W3  [--apply]  # switch hfsnfs, network1 0:5:1
$W run --run $RUN --evidence $E --step W4  [--apply]  # 64 MiB disposable volume
$W run --run $RUN --evidence $E --step W5  [--apply]  # 165 send-queue, hfs-test0 alone
$W run --run $RUN --evidence $E --step W5b [--apply]  # admission, Rocky start, slots
$W run --run $RUN --evidence $E --step W5c [--apply]  # Rocky connection, nft table
$W run --run $RUN --evidence $E --step W6  [--apply]  # hard mounts: drills, admission
$W run --run $RUN --evidence $E --step W7  [--apply]  # restart while mounted
$W run --run $RUN --evidence $E --step W8  [--apply]  # 955 profile, 1 and 2 clients
$W cleanup --run $RUN --evidence $E [--apply]         # W9 (writes W9-README.md)
```

On any STOP: `$W rollback --run $RUN --evidence $E` (dry run, then
`--apply`), as §6 says; never a forced stop, never `umount -f`.
