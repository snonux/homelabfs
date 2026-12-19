# NFS7 window r5 (run `nfs7-20261218-r5`, 2026-12-18): W0 PASS; W1-W5b applied, STOP after W5b

> **What:** the fifth W0 fill of the NFS7 window (task a55) on main
> `2a6c335d` (B5 merged) and the window run on it: W1-W5b applied, STOP
> after W5b (NetworkManager's default profile on the new NIC). **When:**
> before the morning review. **Sections:** the window; outcome; the keep read;
> observed facts; W1 dry run; artifacts; next. Not normative: the plan
> and the tools decide.

[Window plan](../../NFS7-window-plan.md) · [fill r4](../20261218-nfs7-r4/README.md) ·
[window r3](../20261218-nfs7-r3/README.md) · [plan.json](plan.json) ·
[W0 evidence](W0-preflight/) · [W1 dry run](W1.log)

## The window (19:48-19:54Z, after review PASS of this fill)

Each step: dry run on the real hosts, comparison with §6 in `Wn.log`,
`--apply` only on a match. Journal: `journal`; outcomes: `state.json`.

| Step | Outcome | Key facts (log) |
|---|---|---|
| W1 | PASS | nothing to do: nfs-utils from r3, LAN pin in place; `needs-restarting`: no reboot; nothing on 111 (`W1.log`) |
| W1b | PASS | clean stop, admission 15087665448 B, start; kernel 741.35.1; `lan-check`: enp0s5 by `10-hfs-lan.link`, bound by MAC, nothing on 111 (`W1b.log`) |
| W2 | PASS | who empty, iormesh clean, clean ACPI stop; no vmm context (`W2.log`, `W2-after.txt`) |
| W3 | PASS | switch `hfsnfs` 172.31.254.1/24, no ports, forwarding 0; `rocky.conf` + the three `network1_*` keys; second copy SHA-256 = W0's, taken by the tool (`W3.log`, `W3/`) |
| W4 | PASS | the r3 fix printed the binary check; volume `w6` on f3 (64 MiB), `volume-init` exit 0; staged homelabfs `f8b64f88…` = plan (`W4.log`, `W4/volume.txt`) |
| W5 | PASS | hfs-test0 alone, Rocky stopped; `nfsfront.test` `a20cee31…` = plan; `--- PASS: TestSendQueueCountsUnacknowledgedBytes` and `PASS` as root and as nobody, no SKIP; guest stopped (`W5.log`, `W5/`) |
| W5b | **tool PASS, operator STOP** | MATCH: `0:5:1 virtio-net`, no slot twice; kernel = W0; journal `eth0→enp0s5f0`, then `enp0s5f0→enp0s5` (the `.link` held, and the r3 fix was not needed); network1 = `enp0s5f1`. **DIFFERENCE:** §6 expects the new NIC "down". NetworkManager made its default **"Wired connection 1"** (in `/run`, autoconnect, DHCP) on `enp0s5f1`, which loops on DHCP. **NetworkManager-wait-online failed after 60 s, so `wg-quick@wg0` started about 62 s late** (it is up now). This repeats at every Rocky boot while network1 exists (`W5b.log`, `W5b-rocky-after.txt`, `W5b-rocky-followup.txt`) |
| rollback | done | dry run matched the driver and §9: no lifetime and no mount; W3's rollback was skipped because Rocky runs, so the NIC and switch stay. Applying it changed nothing on the hosts (`rollback.log`) |
| W5c-W9 | not run | no hard mount was ever made |

**End state against §9:**
- Matches: Rocky running on 741.35.1 (W0's kernel); all four FreeBSD VMs
  and iom1-3 stopped; swap 0; no run process on f3; nothing on 32049; no
  NFS mount; no nft table but firewalld's; rpcbind disabled and nothing on
  111; LAN pin kept; NIC `enp0s5f1` and switch `hfsnfs` kept, as §9 says
  for after the window; the byte copy kept in f3's keep directory.
- Differs from a W9 end state, because W9 did not run: volume `w6` and
  the run directory `f3:/var/tmp/hfs-nfs7-nfs7-20261218-r5` are kept
  (preserved).
- Not in §9: NetworkManager's "Wired connection 1" is active on
  `enp0s5f1` (DHCP loop on the isolated switch). It lives in `/run`, so
  it disappears at the next reboot, but NetworkManager makes it again at
  every boot.
- Replication is done, and the GUIDs of `@zrepl_20261218_195318_000`
  are equal on f3 and f2 for all five datasets (`final/`,
  `replication.txt`).

**For the morning (not done tonight, no fix round):** choose one of these:

1. Have W5c (or W3) stop NetworkManager from making a default profile on
   that MAC, for example a `[device]` or `no-auto-default` entry for
   58:9c:fc:0a:55:02, or the `hfsnfs` profile made before the NIC
   appears. Then re-check that wait-online passes and wg0 starts on time.
2. Undo W3 at a planned Rocky stop.

**W0 outcome: PASS** (`W0.log`: `RESULT PASS W0`; `state.json` W0
`passed` at 19:40:28Z). **W1 dry run: `RESULT PASS W1`, with nothing left
to install or pin.** Stopped here for review; W1 is not applied.
Everything was read-only. No VM was started or stopped, and nothing was
written on f3, Rocky or f2. No key material was read. iom1-3, f0, f1,
r0-r2 and the f2 sink were not touched. No NFS mount. Operator: local lab
agent, worktree at `2a6c335d`, 19:40-19:41Z. Deviations from r4 are in
**bold**.

## The B5 keep read (first time on real hosts; raw in `f3.txt` and `rocky.txt`)

**`== run dirs` is empty on both hosts. `== keep` lists only
`nfs7-20261218-r3`, which `keep_ok` accepted** (r4 stopped here):

- f3: `D nfs7-20261218-r3` holds `net.journal`, `rocky.conf.before` and
  `rocky.conf.before.sha256`. The journal has 10 lines, ending with
  `rollback-conf` and `rollback-switch` rc 0. So switch-apply and
  nic-apply were undone.
- Rocky (**first real read**): `D nfs7-20261218-r3` holds
  `10-hfs-lan.link`, `dnf-assumeno.txt` and `rocky.journal`. The journal
  has 8 lines: prep-packages (`before_id=83` → `dnf_id=84`),
  rpcbind-off, lan-link and lan-conn (`uuid=7e548eda… if=enp0s5
  mac=none`), each rc 0. These are W1 changes, which §9 keeps.
- Evidence match: `docs/lab/results/20261218-nfs7-r3/plan.json` names
  run r3, and its `state.json` has no pinned step.

## Observed facts (UTC 19:40)

Commands: each fact comes from the `== <name>` section of `W0-preflight/f3.txt` or `rocky.txt`, which `f3_preflight` and `rocky_preflight` in `nfs7-window.sh` write (the §6 W0 command list), plus `r5-rechecks.txt` and `repl-recheck.txt`. The changes from window r3 (nfs-utils, rpcbind off, LAN pin) are marked in r4's README against r3.

| Fact | Observed | vs r4 |
|---|---|---|
| f3 | FreeBSD 15.1-RELEASE-p2, physmem 16879837184, swap 0, forwarding 0, pf with no anchors | as r4 |
| VMs | rocky Running (pid 16481); freebsd, hfs-test0..2 and iom1-3 Stopped; vmm `rocky` only | as r4 |
| Free memory before the window (M0) | free 1886955 + inactive 420558 pages, ARC above c_min 5240942968 → **14692516216 B = 13.68 GiB**; M0 + 12 GiB ≥ 13 | **13.68 GiB (r4: 13.44)** |
| Network on f3 | `public`, `hfslab`; no `hfsnfs`; no 172.31.254.0/24; nothing on 32049; no run daemon | as r4 |
| rocky.conf | SHA-256 `c101adf1…4c581`; 9p 0:7:0; no `network1_*` | as r4 |
| Slots | last start 15:52:53Z: 0:4:0 nvme, 0:5:0 virtio-net, 0:6:0 fbuf; slot check "network1 gets 0:5:1, free" | as r4 |
| Console | VNC 127.0.0.1:5900 listening; nmdm recorded | as r4 |
| Rocky kernel | running and default `5.14.0-741.35.1.el9_9`; up 3:47 | as r4 |
| nfs-utils, rpcbind | nfs-utils 2.5.4-45 and rpcbind installed; rpcbind.socket, rpcbind.service and nfs-server disabled; nothing on 111 (`r5-rechecks.txt`) | as r4 |
| LAN pin | `10-hfs-lan.link` in place, `ID_NET_LINK_FILE` points to it; connection 7e548eda bound by MAC, `if=none` | as r4 |
| Rocky network | enp0s5 10.20.0.123/24; lo, wg0; NetworkManager UUIDs as in r4; no second NIC; ip_forward 0; k3s inactive; no NFS mount; who empty; swap 0 | as r4 |
| iormesh | clean | as r4 |
| Keep directories | r3's on f3 and Rocky, **accepted by W0 (B5)** | **r4: STOP** |
| Replication | push `Status: done`, Last Run 19:33:21Z, all six DONE; `repl_done` rc 0; recheck at 19:40:47Z the same (`repl-recheck.txt`) | as r4 |
| Tools | **`nfs7-window.sh` `c809851f…` (B5)**; the other tools as r4 | **changed** |

## W1 dry run (real gate: W0 passed)

`W1.log`, 19:40:36Z, `RESULT PASS W1`:

- `nfs-utils-2.5.4-45.el9.x86_64`, then "nfs-utils already installed;
  nothing to do". No dnf transaction and no rpcbind line, because
  `rpcbind_off` runs only when this transaction installs rpcbind.
- `LAN: 10.20.0.123 on enp0s5 (58:9c:fc:4c:38:84), connection 7e548eda…
  if=none mac=58:9c:fc:4c:38:84`.
- "/etc/systemd/network/10-hfs-lan.link already in place".
- "connection … already bound by MAC".
- No `+` command is printed.

**Compared with the plan (§6 W1):** matches. When `rpm -q nfs-utils`
succeeds, W1 records it and does nothing, and the LAN pin is already
there. With `--apply`, W1 will still run `rpm -q`, check `mount.nfs` and
`needs-restarting -r`, record `is-enabled`, and check that nothing
listens on port 111. Each of those holds today.

## Artifacts

Built from `2a6c335d` with the same flags as before. Results are equal to
r4: `homelabfs` `f8b64f8872c08653220117c3720353bed8a72af56d67a89a2e3f1819217d0edd`
(`go build -a` twice, same hash) and `nfsfront.test`
`a20cee31ac3a834a81e537a67c71f7e83d93bc6c783299834668e0399bfa942a`. The
`go env` values are in `artifacts.txt`. `plan.json` SHA-256 is
`eacae7a42fca650d2334207e28234c4597591c188c355e1bf442394f3a892adc`, with
`--expect-slot 5:1` and the same five `--repl` pairs.

## Rules for the window (review N1, N4)

Every W step first runs as a dry run on the real hosts. Its output is compared with §6 in the step's log, and the step is applied with `--apply` only on a match. Any difference, failed check or STOP ends the window with nothing applied in that step; it is recorded and reviewed like a W0 STOP. Then `$W rollback $A` runs as a dry run, is compared, and is applied as §6 says. Rocky stops only through `vms.sh stop-rocky` (`vm stop`): never forced, never `vm poweroff`, never `umount -f` or `-l`. No guest runs with Rocky: W5 runs `hfs-test0` alone with Rocky stopped. iom1-3, f0, f1, r0-r2 and the f2 sink are never touched. Failed resources are kept.

## Next (after review)

Run the window as in r3. For each step: a dry run on the real hosts, a
comparison with §6 written into `Wn.log`, then `--apply` only on a match.
All commands take `--run nfs7-20261218-r5 --evidence
$PWD/docs/lab/results/20261218-nfs7-r5`:

```sh
W=tools/lab/nfs7-window.sh; A="--run nfs7-20261218-r5 --evidence $PWD/docs/lab/results/20261218-nfs7-r5"
$W run $A --step W1 [--apply]; $W run $A --step W1b [--apply]; $W run $A --step W2 [--apply]
$W run $A --step W3 [--apply]; $W run $A --step W4 [--apply]; $W run $A --step W5 [--apply]
$W run $A --step W5b [--apply]; $W run $A --step W5c [--apply]; $W run $A --step W6 [--apply]
$W run $A --step W7 [--apply]; $W run $A --step W8 [--apply]; $W cleanup $A [--apply]
```
