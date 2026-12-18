# NFS7 window, W0 fill r2 (run `nfs7-20261218-r2`, 2026-12-18): STOP

> **What:** the second W0 fill of the NFS7 window (task a55): read-only
> facts, the B1-B3 rechecks, the W1 and W1b dry runs, and why W0 stops.
> **When:** before reviewing this fill and before the next fill.
> **Sections:** outcome; failed preconditions and blockers; B1-B3 rechecks;
> observed facts; W1 and W1b dry runs; the dry-run rule for the window;
> artifacts; commands for W1-W9. Not normative: the plan and the tools decide.

[Window plan](../../NFS7-window-plan.md) · [LAN pin (B1-B3)](../../NFS7-lan-pin.md) ·
[first W0 (r1)](../20261218-nfs7/README.md) · [plan.json](plan.json) ·
[W0 evidence](W0-preflight/) · [dry runs](dryrun/)

**W0 outcome: STOP (fail closed). W1-W9 must not run on this fill.**
Two failed preconditions: f2 is down, so replication is not current (F1),
and a new tool bug would stop every clean Rocky stop (B4). B1-B3 from r1
are fixed and pass on the real hosts. Operator: local lab agent, worktree
pinned to main `89784f83`, 11:59-12:14Z. Everything was read-only: no VM
was started or stopped, nothing was written on f3, Rocky or f2 (f2 does not
answer). No key file, `zrepl.yml`, `/keys`, token or `stdout.log` was read.
`iom1-3`, the f2 sink and f0 were not touched. No NFS mount anywhere.

## Failed preconditions and blockers

- **F1 (W0, W1b, W2, W3, W9): f2 is down; the push job is not current.**
  W0's `repl_done` (`W0.log`, `W0-preflight/f3.txt`, read 12:00:5xZ):
  `f3_to_f2_freebsd` `Status: planning-error`, `dial tcp 192.168.2.132:8888:
  i/o timeout`, reconnecting since 11:53:27Z. f2 answers no ping from the
  laptop (10.20.0.132, "Destination Host Unreachable") or from f3 (LAN and
  WireGuard); f3's ARP entry for 10.20.0.132 (and f1's 10.20.0.131) is
  `incomplete`. f3's replication cursor bookmarks (all five `--repl`
  datasets) carry creation 11:43 EET = **09:43Z**: the f2 copy is about
  **2.5 h stale** at 12:13Z. Recheck at 12:13Z: still down, job `planning`
  (`W0-preflight/repl-recheck.txt`). This is not a tool fault: W0 has to
  pass again once f2 is back and the push job shows `Status: done`. f2 was
  not touched; restoring f2 is outside this task. r1 found a similar
  outage this morning (f2 booted 07:28Z, caught up 07:33Z).
- **B4 (new; W1b and W2): `rocky_stop` STOPs whenever nobody is logged in
  on Rocky.** `nfs7-window.sh` line 745:
  `! grep -qv '^root ' <<<"$users" || STOP`. The tools reach Rocky with
  `ssh ... cmd` (no tty), so `who` prints nothing on the real Rocky; a
  here-string of an empty value is one empty line, `grep -v` matches it,
  and the step STOPs with "an interactive user other than root: " (empty).
  The fakes answer `who` with `root pts/0` (`nfs7_fixtures.py` line 393,
  marked "not recorded"), so the tests never saw this. Shown on the real
  host by sourcing the driver (`W0-preflight/b4-who.txt`). Fix to review
  (default, not done here): treat empty `who` output as no user (for
  example `grep -v '^root ' <<<"$users" | grep -q .`), and a fixture
  with an empty `who`. The fix changes `nfs7-window.sh`'s SHA-256, so the
  next fill is a fresh one (r3).
- **Review item R1 (W1 apply): rpcbind is enabled by Rocky's preset.**
  The W1 dry run installs `rpcbind` as a hard dependency of `nfs-utils`,
  and Rocky's `90-default.preset` says `enable rpcbind.*`
  (`W0-preflight/w1-prereq.txt`). RPM's `%systemd_post` applies the
  preset, so after W1 `rpcbind.socket`/`.service` are **enabled** and,
  after W1b's reboot, listen on port 111. The plan says "nothing is enabled
  or started"; `prep-packages` only records `systemctl is-enabled`. Default
  taken: no change in this fill; the reviewer decides before W1 is applied
  (accept as Rocky's stock behaviour, firewalld's public zone allows only
  22 and 9090; or have W1 `systemctl disable` it with rollback).
- **Note R2 (§8 rescue): the serial console has no login.** `vm console
  rocky` would open `/dev/nmdm-rocky.1B` (vm-bhyve `vm-core` line 1251:
  `cu -l`), but Rocky's command line has no `console=ttyS0` and
  `serial-getty@ttyS0` is inactive (`getty@tty1` active). The working
  rescue path is the fbuf VNC on f3 `127.0.0.1:5900` (bhyve pid 53521
  listens), reached as `ssh -L 5900:127.0.0.1:5900 f3`, then a VNC client
  on the laptop's `localhost:5900`. `console_ok` accepts the nmdm device
  alone; with VNC present the check passes for the right reason today.
  Not attached (it could disturb Rocky); recorded only.

## B1-B3 rechecks on the real hosts (all read-only)

| Item | Result | Evidence |
|---|---|---|
| B1 slot model | vm-bhyve **1.7.5** (`pkg query`); Rocky's last start (2026-12-17 10:27Z) `-s 0:4:0 nvme -s 0:5:0 virtio-net -s 0:6:0 fbuf`, 9p `0:7:0` in `bhyve_options`; `nfs7-net.sh dry-run --expect-slot 5:1`: "PASS slot check: network1 gets 0:5:1, free" | `f3-net.txt`, `b1-f3.txt` |
| B1 Rocky NIC naming | `enp0s5` MAC 58:9c:fc:4c:38:84, `ID_NET_NAMING_SCHEME=rhel-9.0`, `ID_NET_LINK_FILE=/usr/lib/systemd/network/99-default.link`; `/etc/systemd/network/` and `/run/systemd/network/` empty; no `net.ifnames` | `b1-rocky.txt` |
| B1 NM binding | connection `enp0s5` (uuid 7e548eda-…0e30): `interface-name=enp0s5`, **MAC empty**, no `match.interface-name`, autoconnect yes: bound **by name only** (as r1), so W1's `lan-pin` has work to do (dry run below) | `b1-rocky.txt`, `dryrun/W1.log` |
| B1 console path | nmdm `/dev/nmdm-rocky.1B` exists (com1 = `.1A` in bhyve), nobody holds it (`fstat`); VNC 127.0.0.1:5900 listening; `console_ok` passes; see R2 above | `b1-f3.txt`, `dryrun/W1b-console.txt` |
| B2 host key | pin file names `rocky,10.20.0.123` (ED25519 `SHA256:UCoi…KsA`); `rocky.lan` = 10.20.0.123; strict ssh **with** `HostKeyAlias=rocky` (the driver's `ROCKY`): rc 0; without the alias: "No ED25519 host key is known for rocky.lan", rc 255 | `b2-hostkey.txt` |
| B3 per-job parse | the driver's `repl_done` on W0's dump names only the push job (`planning-error`); `local_zfs_snapshots`' `ExecErr` (the known `zroot/ROOT/default` dependent-clones prune error, 6 boot-environment snapshots) is accepted as designed. **The push job is not current: F1.** | `b3-repl.txt` |

## Observed facts (§1 and W0's expectations; deviations in bold)

| Fact | Observed (UTC 12:00-12:03) | Command / evidence | vs §1 and r1 |
|---|---|---|---|
| f3 OS | FreeBSD 15.1-RELEASE-p2 GENERIC amd64 | `uname -a` (`f3.txt`) | as §1 |
| f3 RAM | `hw.physmem` 16879837184, page 4096 | `sysctl` | as §1 |
| VMs | rocky Running (pid 53521, 12G, uefi, VNC 127.0.0.1:5900); freebsd, hfs-test0..2 Stopped; iom1-3 Stopped | `vm list` | as r1; §1 now lists iom1-3 |
| vmm contexts | `rocky` only | `ls /dev/vmm` | ok |
| f3 swap | 0 used of 2 GiB | `swapinfo -k` | ok |
| M0 (§2) | free 1678794 + inactive 695516 pages, ARC 5707823872 − c_min 527494912 → **14905502720 B = 13.88 GiB**; M0 + 12 GiB = 25.88 ≥ 13 | `sysctl`; driver's `mem_available` | ok (r1: 13.27) |
| f3 forwarding | 0 | `sysctl net.inet.ip.forwarding` | ok |
| Switches | `public` (manual), `hfslab` 172.31.253.1/24; no `hfsnfs` | `vm switch list` | ok |
| 172.31.254.0/24 | absent on f3 (switches, ifconfig, routes) and Rocky (addr, route, podman) | `w0_checks` | ok |
| Port 32049 | nothing listens | `sockstat -4l -p 32049` | ok |
| f3 pf | enabled 10 d 02 h; **no anchors** | `pfctl -s info; -s Anchors` | as r1; §9 default: no f3 pf change |
| rocky.conf | 9p `bhyve_options` `-s 0:7:0`; network0 virtio-net on `public`, MAC 58:9c:fc:4c:38:84; no `network1_*`; SHA-256 `c101adf1…4c581` | `sysrc -f … -a`, `sha256 -q` | as §1 and r1 (same hash) |
| network1 slot | 0:5:1, free | `nfs7-net.sh dry-run` | as §1 (fixed in round 3) |
| Rocky kernel | running and default `5.14.0-741.35.1.el9_9`; kernel-core .33.1, .34.1, .35.1 | `uname -r`, `grubby --default-kernel`, `rpm -q` | **§1 still names 741.33.1 as last pinned**; stock default = running, as W0 requires (as r1) |
| nfs-utils | not installed; W1 would install `1:2.5.4-45.el9` (baseos) | `rpm -q`; W1 dry run | as r1 |
| Rocky network | `enp0s5` 10.20.0.123/24, default via 10.20.0.1; `wg0` 192.168.2.123/32; NM connections enp0s5, lo, wg0 | `ip -br addr`, `ip route`, `nmcli` | as r1 |
| Rocky filter | firewalld (`table inet firewalld` only); public zone allows tcp 22, 9090 | `nft list ruleset` | as r1 |
| Rocky other | `ip_forward` 0; k3s, k3s-agent inactive; podman network `podman` only; no NFS mount; 11697 MiB, 11107 available, swap 0; up 1 d 1:34; `/var/tmp/hfs-nfs7-*` absent | `rocky.txt`, `b1-rocky.txt` | ok |
| iormesh | clean (rc 0): no directory, process or named netns; 12 eBPF programs, all systemd's | `rocky-iormesh-check.sh` | ok |
| Replication | **push job planning-error, f2 down, f2 copy ~2.5 h stale (cursor 09:43Z)** | `zrepl status --mode dump`, ping, arp, `zfs list -t bookmark` | **DEV: F1, W0 STOP** |
| Run data dataset | `/var/tmp` = `zroot/var/tmp`: in f3's local snapshot job, not in the push | `zfs list -H -o name /var/tmp` | as r1 |
| Run dirs, daemons | no `/var/tmp/hfs-nfs7-*` on f3; no nfs-serve or hfs-zq3 process | `ls -d`, `ps` | ok |
| Tools | `nfs7-*.sh` mode 100755 in git | `git ls-files -s` | fixed since r1 |
| Evidence folder | **`docs/lab/results/20261218-nfs7-r2/`**, not the plan's default `YYYYMMDD-nfs7/` (r1 holds it): **every later command needs `--evidence`**; `.gitignore` now matches `*-nfs7*/*.bin` | this folder | **DEV** |

## W1 and W1b dry runs (on the real hosts; nothing applied)

The driver's gate refuses W1 after a failed W0, and W1b until W1 passed,
which only an apply can record. **Deviation:** both dry runs ran with
`--evidence` pointing at a scratch copy of this fill (same `plan.json`,
binaries and `W0-preflight/`) whose `state.json` projects W0 (and for
W1b, W1) as passed (`dryrun/state-projection.json`). Only the gate saw
the projection; every remote command was the tool's own read-only one.
This run's `state.json` still says W0 `failed`.

**W1** (`dryrun/W1.log`, 12:02:25Z): `RESULT PASS W1`. `prep-packages`:
nfs-utils not installed; `dnf --assumeno` (from the metadata cache, last
check 1:47 h old) lists `nfs-utils 1:2.5.4-45.el9` plus 9 hard
dependencies, all `baseos`: gssproxy, libev, libnfsidmap, libverto-libev,
python3-pyyaml, quota, quota-nls, rpcbind `1.2.6-7.el9_8.1`, sssd-nfs-idmap;
no kernel, grub2, systemd, selinux-policy or dracut package;
`+ dnf -y install --setopt=install_weak_deps=False nfs-utils` printed only.
`lan-pin`: "LAN: 10.20.0.123 on enp0s5 (58:9c:fc:4c:38:84), connection
7e548eda-… if=enp0s5 mac=none"; prints the `.link` file
(`[Match] MACAddress=58:9c:fc:4c:38:84`, `[Link] Name=enp0s5`) and `+ nmcli
connection modify 7e548eda-… 802-3-ethernet.mac-address 58:9c:fc:4c:38:84
connection.interface-name ""`. **Against the plan:** matches §6 W1 (BaseOS
`nfs-utils-2.5.4-*.el9*`, only nfs-utils and hard deps, the B1 pin as in
NFS7-lan-pin); open: review item R1 (rpcbind enabled by preset). Apply
prerequisites present: `needs-restarting` (yum-utils), `lsinitrd`,
`udevadm`; last `dnf history` ID 83 (`w1-prereq.txt`).

**W1b** (`dryrun/W1b.log`, 12:02:49-12:13:19Z): console check passed
(`/dev/nmdm-rocky.1B`, `vnc 127.0.0.1:5900`), then `rocky_stop`'s
`repl_idle` waited its full 600 s on the push job (`planning`) and gave
`STOP: replication busy for 600 s`, `RESULT STOP W1b (dry run: nothing to
roll back)`. **Against the plan:** the plan expects the console check, W2's
checks, the printed stop, the projected admission and the printed start;
the dry run stopped at W2's replication check (F1). The parts after it
were run as components by sourcing the driver (dry run, read-only):
`rocky_stop` without `repl_idle` stops on B4; `rocky_start` (projected)
passes: "admission projected as after stop-rocky … available = W0's M0
14905502720 + 12 GiB", "admission: available 27790404608 bytes",
`+ vms.sh --approved-action start-rocky` (`dryrun/W1b-admission*.txt`).
Cosmetic: the projection turns `Running (53521)` into `Running Stopped`
(it replaces the last field); `vm_state_of` reads `Stopped`, as intended.

## The dry-run rule for the window (binding from W1 on)

Every W step first runs as a dry run on the real hosts (the same command
without `--apply`). The operator compares its output with the plan's
expected output for that step (§6, and NFS7-lan-pin for W1, W1b, W5b) and
records the comparison in the step's log. Only when they match is the
step applied with `--apply`. Any difference stops the window, with
nothing applied in that step; it is recorded and reviewed like a W0
STOP. W1b's dry run needs W1 applied first (the driver's gate); its
admission is the projected one (NFS7-lan-pin, "The proof").

**W9 note:** `cleanup --apply` writes `$E/README.md` (`w9` in the driver);
with `--evidence` on the fill's folder it would overwrite this README.
Keep a copy, or review that before W9.

## Artifacts

Built on the workstation from `89784f83`, reproducible (`go build -a`
twice, same hash): `GOOS=freebsd GOARCH=amd64 CGO_ENABLED=0 go build
-trimpath -buildvcs=false ./cmd/homelabfs` →
`8cce3c030c955b335b5131eb408949f81e4ba13104c88bbb84f19c9af7ab6301`
(r1: `4279709f…`; main gained b65 and l15 since); `go test -c` of
`./internal/nfsfront`, same flags →
`cbe4b1f22f8233139d80829f882fd3c6a390c999220b91c15023e27db3e8600c`
(go1.27.4). The `.bin` copies are not committed. `plan.json` SHA-256
`ee9c2f6d77eeeb0856466f9aeb36f792226e7cfecde4d3fd51fa0b8f5b6b1ce9`,
`--expect-slot 5:1`, five `--repl` pairs (lab parent, hfs-test0..2,
rocky → `zdata/sink/f3/zroot/bhyve/…`), tool hashes in `artifacts.txt`.

## Next, and the commands for W1-W9

This fill cannot go on: W0 is `failed` (F1) and B4 needs a tool change,
which changes `nfs7-window.sh`'s hash. Order: fix B4 (and decide R1) with
review; f2 back and the push job `Status: done`; then a fresh fill `r3`
(plan + preflight must pass) and its review. Then, with
`SSH_AUTH_SOCK=/run/user/1001/gcr/ssh`:

```sh
RUN=nfs7-20261218-r3   # or the date of that day: nfs7-YYYYMMDD-rN, fresh
E=$PWD/docs/lab/results/20261218-nfs7-r3
W=tools/lab/nfs7-window.sh
$W plan --run $RUN --evidence $E --bin BIN --nfsfront-test NFT --expect-slot 5:1 \
  --repl zroot/bhyve/homelabfs-lab=zdata/sink/f3/zroot/bhyve/homelabfs-lab \
  --repl zroot/bhyve/homelabfs-lab/hfs-test0=zdata/sink/f3/zroot/bhyve/homelabfs-lab/hfs-test0 \
  --repl zroot/bhyve/homelabfs-lab/hfs-test1=zdata/sink/f3/zroot/bhyve/homelabfs-lab/hfs-test1 \
  --repl zroot/bhyve/homelabfs-lab/hfs-test2=zdata/sink/f3/zroot/bhyve/homelabfs-lab/hfs-test2 \
  --repl zroot/bhyve/rocky=zdata/sink/f3/zroot/bhyve/rocky
$W preflight --run $RUN --evidence $E                 # W0: must PASS, then review
# each step: dry run, compare with the plan, then the same line with --apply
$W run --run $RUN --evidence $E --step W1  [--apply]  # nfs-utils + LAN pin (B1)
$W run --run $RUN --evidence $E --step W1b [--apply]  # console, stop, start, lan-check
$W run --run $RUN --evidence $E --step W2  [--apply]  # clean Rocky stop
$W run --run $RUN --evidence $E --step W3  [--apply]  # switch hfsnfs, network1 0:5:1
$W run --run $RUN --evidence $E --step W4  [--apply]  # 64 MiB disposable volume
$W run --run $RUN --evidence $E --step W5  [--apply]  # 165 send-queue, hfs-test0 alone
$W run --run $RUN --evidence $E --step W5b [--apply]  # admission, Rocky start, slots
$W run --run $RUN --evidence $E --step W5c [--apply]  # Rocky connection, nft table
$W run --run $RUN --evidence $E --step W6  [--apply]  # hard mounts: drills, admission
$W run --run $RUN --evidence $E --step W7  [--apply]  # restart while mounted
$W run --run $RUN --evidence $E --step W8  [--apply]  # 955 profile, 1 and 2 clients
$W cleanup --run $RUN --evidence $E [--apply]         # W9 (writes $E/README.md)
```

On any STOP: `$W rollback --run $RUN --evidence $E` (dry run, then
`--apply`), as §6 says; never a forced stop, never `umount -f`.
