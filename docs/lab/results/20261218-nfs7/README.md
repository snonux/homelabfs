# NFS7 window, W0 fill (run `nfs7-20261218-r1`, 2026-12-18): STOP

[Window plan](../../NFS7-window-plan.md) · [plan.json](plan.json) ·
[W0 evidence](W0-preflight/) · [Lab operations](../../../Lab-operations.md) ·
[Lab replication](../../../Lab-replication.md)

**W0 outcome: STOP (fail closed). W1-W9 must not run on this fill.**
Three blockers (B1-B3 below) need a tool and plan change, review, and a
fresh fill (the tools' SHA-256 values in `plan.json` change with them).
Everything here was read-only: no VM was started or stopped, nothing was
written on f3, Rocky or f2, no key file, `zrepl.yml`, `/keys`, release
token or `stdout.log` was read, iormesh resources (`iom1-3`, Rocky's
`/opt/iormesh-*`) and the f2 sink were only listed, never touched.
Operator: local lab agent, main `69960a22`.

## Blockers

- **B1 (W3/W5b): `network1` shares Rocky's LAN slot, and the LAN NIC would
  be renamed.** vm-bhyve 1.7.5 (`/usr/local/lib/vm-bhyve/vm-run`
  `vm::bhyve_device_networking`, `vm-switch-standard` provision) puts every
  NIC in **one** slot and counts the PCI *function* up (`_func+1`), then
  moves to the next slot once. So `network1` gets **0:5:1**, not 0:6 as
  the plan and `nfs7-net.sh` assume ("network0 + 1"); fbuf stays at 0:6
  and 9p at 0:7:0 (no clash). But bhyve sets the multi-function bit on a
  slot with more than one function (`pci_emul_is_mfdev` /
  `pci_emul_hdrtype_fixup`, FreeBSD `usr.sbin/bhyve/pci_emul.c`), and
  systemd's `net_id` then names function 0 `enp0s5f0`. Rocky's LAN
  connection `enp0s5` is bound by `connection.interface-name=enp0s5`
  (no MAC; naming scheme `rhel-9.0`, default `99-default.link`, no
  `net.ifnames` on the command line). After W5b Rocky would come up
  without its LAN address 10.20.0.123: no SSH, W5b fails, W3's rollback
  needs a blind ACPI stop. Tool effect today: `nfs7-net.sh dry-run` fails
  closed with either value (`--expect-slot 5`: "filled plan says 0:5,
  network0 + 1 is 0:6"; `6`: "0:6 is already used by Rocky", fbuf), and
  `slot_after` cannot express `0:5:1`. Smallest fix to review (default,
  not done): in W1 (Rocky running) a runtime-safe `/etc/systemd/network/`
  `.link` file pinning MAC `58:9c:fc:4c:38:84` to `Name=enp0s5` (and
  `58:9c:fc:0a:55:02` to a fixed name), with rollback; the slot model
  becomes "0:5 function 1"; W5b checks `enp0s5` keeps 10.20.0.123.
- **B2 (every Rocky step): the pinned host key does not match the name
  the tools use.** `docs/lab/rocky-known_hosts` pins `rocky,10.20.0.123`;
  the tools connect to `root@rocky.lan` with strict checking, so
  `preflight` stopped: "No ED25519 host key is known for rocky.lan"
  (`W0-preflight/rocky.txt`). `rocky.lan` resolves to 10.20.0.123. The
  Rocky facts below were read with the same pin file and
  `-o HostKeyAlias=rocky` (strict, same key). Fix: `HostKeyAlias=rocky`
  in `nfs7-window.sh`'s `ROCKY` (or a `rocky.lan` pin line).
- **B3 (W0): `repl_done` gives a false STOP.** It greps the whole
  `zrepl status` dump for `error`; f3's *local* snapshot job
  `local_zfs_snapshots` has a standing prune `ExecErr` on
  `zroot/ROOT/default` ("destroys failed", unrelated to the lab), so
  `repl_done` FAILs although the push job shows `Status: done`
  (`W0-preflight/zrepl-full-0737.txt`, checked by sourcing the driver).
  Fix: read only the `f3_to_f2_freebsd` job's section.

## Observed facts (each with the command; deviations from §1 marked **DEV**)

| Fact | Observed (UTC) | Command / evidence | §1 |
|---|---|---|---|
| f3 OS | FreeBSD 15.1-RELEASE-p2 GENERIC amd64 | `uname -a` (`f3.txt`) | as §1 |
| f3 RAM | `hw.physmem` 16879837184 (15.7 GiB), page 4096 | `sysctl` (`f3.txt`) | as §1 |
| VMs | rocky Running (pid 53521, 12G, uefi); freebsd, hfs-test0..2 Stopped; **iom1, iom2, iom3** (iormesh, 2G each) Stopped | `vm list` (07:26, 07:29) | **DEV**: iom1-3 not in §1; stopped; `vms.sh start-guest0` refuses any other vmm context, so a running iom VM blocks phase B |
| vmm contexts | `rocky` only | `ls /dev/vmm` | ok |
| f3 swap | 0 used of 2 GiB | `swapinfo -k` | ok |
| M0 (§2) | free 1684037 + inactive 532297 pages, ARC 5702167744 − c_min 527494912 → **14252776896 B = 13.27 GiB**; M0 + 12 GiB = 25.27 ≥ 13 | `sysctl` (`f3.txt`) | ok |
| f3 forwarding | 0 | `sysctl net.inet.ip.forwarding` | ok |
| Switches | `public` (manual, vm-public), `hfslab` 172.31.253.1/24; no `hfsnfs` | `vm switch list` | ok |
| 172.31.254.0/24 | absent on f3 (switches, ifconfig, routes) and Rocky (addr, route, podman) | grep of `f3.txt`, `rocky-alias.txt` | ok |
| Port 32049 | nothing listens | `sockstat -4l -p 32049` | ok |
| f3 pf | enabled 9 d 22 h; **no anchors** (`pfctl -s Anchors` empty) | `pfctl -s info; -s Anchors` | per §9 default: no f3 pf change; isolation rests on the daemon's one-client, reserved-port check |
| rocky.conf | `bhyve_options: -s 0:7:0,virtio-9p,...`; network0 virtio-net on `public`, MAC 58:9c:fc:4c:38:84; no `network1_*`; SHA-256 `c101adf1…4c581` | `sysrc -f … -a`, `sha256` | as §1 |
| Rocky last start | 2026-12-17 10:27Z: `-s 0:4:0 nvme -s 0:5:0 virtio-net -s 0:6:0 fbuf` + 9p `0:7:0` | `vm-bhyve.log` | ok |
| network1 slot | **0:5:1** (vm-bhyve 1.7.5 code) | `vm-run`, `vm-switch-standard` | **DEV** (B1) |
| Rocky kernel | running and default `5.14.0-741.35.1.el9_9`; kernel-core 741.33.1, .34.1, .35.1 installed | `uname -r`, `grubby --default-kernel`, `rpm -q` | **DEV** (expected): §1 says last pinned 741.33.1; stock default equals running, as W0 requires |
| nfs-utils | **not installed**; available `1:2.5.4-45.el9` (baseos, dnf cache) | `rpm -q nfs-utils`; `dnf -C list available nfs-utils` | W1 installs it |
| Rocky network | `enp0s5` 10.20.0.123/24 UP, default via 10.20.0.1; `wg0` 192.168.2.123/32; NM connections enp0s5, lo, wg0 | `ip -br addr`, `ip route`, `nmcli` | see B1 |
| Rocky filter | firewalld active (`table inet firewalld` only) | `nft list ruleset`, `systemctl is-active firewalld` | note for W5c: own table at -300, firewalld not touched |
| Rocky other | `ip_forward` 0; k3s and k3s-agent inactive; podman network `podman` only; no NFS mount; 11697 MiB total, 11108 available, swap 0 used; up 21 h | `rocky-alias.txt`, `rocky-extra.txt` | ok |
| iormesh | clean (rc 0): no directory, process, netns; 12 eBPF programs, all systemd's | `rocky-iormesh-check.sh` (`rocky-iormesh.txt`) | ok |
| Replication | 07:29Z: push job **planning-error**, receiver 192.168.2.132:8888 i/o timeout; f2 copy last at 2026-12-17 20:33Z (~11 h stale); f2 had booted at 07:28Z. 07:33Z run caught up; 07:36Z `Status: done`, all 6 filesystems DONE; GUIDs of `@zrepl_20261218_073316_000` match on f3 and f2 for the lab parent, hfs-test0..2 and rocky | `zrepl status --mode dump`; `zfs get guid` (`f3.txt`, `zrepl-0733.txt`, `zrepl-recheck.txt`, `guids-0733.txt`) | **DEV**: outage found; recovered; re-check right before W1 |
| Run data dataset | `/var/tmp` = `zroot/var/tmp`: in f3's local snapshot job, **not** in the f2 push | `zfs list -H -o name /var/tmp`; zrepl dump | recorded (§3) |
| Run dirs, daemons | no `/var/tmp/hfs-nfs7-*`; no nfs-serve or hfs-zq3 process | `ls -d`, `ps` | ok |
| Tools | `nfs7-*.sh` are mode 100644 in git: run as `bash tools/lab/nfs7-window.sh`; `nfs7-net.sh` prints Rocky's state as `(53521)` (last field) | `git ls-files -s` | **DEV** (cosmetic) |

## Artifacts

Built on the workstation from `69960a22`, reproducible (a second
`go build -a` gave the same hash): `GOOS=freebsd GOARCH=amd64
CGO_ENABLED=0 go build -trimpath -buildvcs=false ./cmd/homelabfs` →
`4279709f84f4d6d65dde16ffab61ecb8e938bfc16616a17ddbc6c747a9a2b686`;
`go test -c` of `./internal/nfsfront`, same flags →
`ccbbb7025549e9f6af98865892ba5a4e9819fd1be3215b96b55f5208182fbe84`.
The copies `homelabfs.bin` and `nfsfront.test.bin` are not committed
(`.gitignore`); rebuild them with these commands. `plan.json` (SHA-256
`3ca34094…316a6`) was made with `--expect-slot 5` and five `--repl` pairs
(lab parent, hfs-test0..2, rocky → `zdata/sink/f3/zroot/bhyve/…`).

## Context for the review

- Laptop rehearsal 2026-12-18 (`tools/lab/nfs7-rehearse.sh`): run 1 found
  the refuse-all bug (`nfs-serve --refuse-all` exited with "no final
  refusal reporter"), fixed on main (`a94ac6f8`, `ed379ca2`, merged
  `69960a22`); run 2 on the fixed binary: **RESULT ALL STEPS PASS**,
  nothing left mounted. 865 (fail-for-good, drill hold, refuse-all) is
  merged.
- W5 is 165's FreeBSD send-queue test (`TestSendQueue*`,
  `TestSendQueueCountsUnacknowledgedBytes` on `hfs-test0` alone, Rocky
  stopped). W8 is 955's (NFS6) mount profile, one and two clients (two
  caches on one host).

## Next (after B1-B3 are fixed, reviewed, and W0 is re-filled and passes)

`RUN=nfs7-YYYYMMDD-rN` (fresh), `W=bash tools/lab/nfs7-window.sh`,
`SSH_AUTH_SOCK=/run/user/1001/gcr/ssh`. Each step first as a dry run,
then with `--apply`; any STOP ends the window per §6:

```sh
$W plan --run $RUN --bin BIN --nfsfront-test NFT --expect-slot <fixed model> --repl ... # re-fill
$W preflight --run $RUN                                   # W0 must pass
$W run --run $RUN --step W1  [--apply]   # stock nfs-utils on Rocky (+ B1 link pin)
$W run --run $RUN --step W2  [--apply]   # clean Rocky stop (vm stop, 120 s)
$W run --run $RUN --step W3  [--apply]   # switch hfsnfs, network1 keys
$W run --run $RUN --step W4  [--apply]   # 64 MiB disposable volume
$W run --run $RUN --step W5  [--apply]   # 165 send-queue test, hfs-test0 alone
$W run --run $RUN --step W5b [--apply]   # memory check, Rocky start, slots, MAC
$W run --run $RUN --step W5c [--apply]   # Rocky connection and nft table
$W run --run $RUN --step W6  [--apply]   # hard mounts: drills, admission
$W run --run $RUN --step W7  [--apply]   # restart while mounted
$W run --run $RUN --step W8  [--apply]   # 955 profile, 1 and 2 clients
$W cleanup --run $RUN [--apply]          # W9: end state, replication GUIDs
```

The driver refuses W1 today: `state.json` records W0 `failed`.
