# NFS7 window: fixes after window r5 (B6, NetworkManager on the private card)

> **Summary (not normative; the text below decides).** What: why window r5
> stopped after W5b (NetworkManager's default profile on the new private
> card) and the fixes: the card-only drop-in, W5b's boot check, `undo-w3`
> before fill r6 (its own run since B7, the r6-undo stop), r5's leftovers W0 accepts, and what W0 now reads of the
> later steps' assumptions (network, services, tools, /var/tmp). When:
> before fill r6 and its review. Sections: B6, what r5 showed; the fix
> (D1-D6); what W5c-W9 assume (checked by W0); §9 end state, rollback and
> reminder; tests and gaps.

Part of the [window plan](NFS7-window-plan.md) (task a55). The plan is at
its line limit, so this page explains the round after
[window r5](results/20261218-nfs7-r5/README.md). Earlier rounds:
[NFS7-lan-pin](NFS7-lan-pin.md), [NFS7-r2-fixes](NFS7-r2-fixes.md),
[NFS7-r3-fixes](NFS7-r3-fixes.md). The tools decide; this page says why.

## B6: what r5 showed

W1 to W5b passed. Rocky started with the second NIC at `0:5:1`, and
`lan-check --with-nic` passed (enp0s5 kept, enp0s5f1 present). Then:

- NetworkManager made its default profile `Wired connection 1` (DHCP,
  autoconnect) on enp0s5f1. It is stored in
  `/run/NetworkManager/system-connections/`, and NM makes it again at every
  boot while the card exists (`W5b-rocky-after.txt`, `W5b-rocky-followup.txt`).
  §6 expects the new NIC to be down.
- `NetworkManager-wait-online` waited for DHCP on that profile and failed
  after 60 s. `wg-quick@wg0` started about 62 s late.
- No `no-auto-default` was set anywhere on Rocky.

## The fix (decisions D1-D6, safest default)

- **D1, a drop-in for this card only.** New action `nfs7-rocky.sh nm-private`,
  run in W1 after `lan-pin`. It writes
  `/etc/NetworkManager/conf.d/90-hfs-nfs7-private.conf`:
  `[main]` with `no-auto-default+=mac:58:9c:fc:0a:55:02`. A global
  `no-auto-default=*` is never used. Rocky's LAN connection is not touched,
  and a test checks that its profile is unchanged.
  - The card is not set unmanaged, because W5c configures it through NM
    (connection `hfsnfs`).
  - There is a dry run first. The change is journaled (`nm-conf`), and a copy
    is kept in the run's keep directory.
- **D1, removing the auto-made profile.** If the card is present,
  `nm-private` deletes each connection on it whose file is under
  `/run/NetworkManager/system-connections/`, which is NM's default profile.
  It journals `nm-auto-del uuid=…` for each one.
  - Any other profile on the card is refused, except this run's `hfsnfs`.
  - There is no NM reload: NM notes a deleted default profile in its
    `no-auto-default.state`, and the drop-in covers later boots.
- **D2, rollback.** W3's `rollback` keeps the drop-in and says so. It also
  says that `nm-auto-del` has no undo: while the drop-in is in place, NM makes
  no default profile on that MAC.
  - `lan-unpin` removes the drop-in (journal `nm-unconf`). It is refused while
    the card is present, and it removes only content this run wrote.
- **D3, the W5b boot check.** New read-only `nfs7-rocky.sh boot-check`, run
  after `lan-check --with-nic`. While wait-online or wg0 is still
  activating, it waits up to `HFS_NFS7_BOOT_WAIT` (120 s). Then it requires:
  - no NM connection and no IPv4 address on the private card. The link may
    be UP: the card is not unmanaged, and in r5 NM raised it before it
    started any profile (`W5b-rocky-after.txt`: carrier connected, then
    `disconnected`). §6 W5b says the same; r5's "expects … down" no longer
    applies;
  - the card's MTU is 1500;
  - `NetworkManager-wait-online` is active with result success, and took
    less than 30 s from start to exit (the unit did not fail);
  - `wg-quick@wg0` is active, and was active less than 45 s after boot.

  If SSH to Rocky is lost at any point, the window stops and reports. Rocky is
  never forced.
- **D4, cleaning up before the next window (B6; B7 after the r6-undo dry
  run).** Driver action
  `nfs7-window.sh undo-w3 --run RUN --from nfs7-20261218-r5 [--apply]`, run
  before the next window's W0. Rationale: W0 stops on the `network1` keys
  and the switch, and adopting them would weaken W0's checks. Its tool calls
  name `--run r5`, so RUN gets no keep or run directory.
  - **Its own run (B7).** RUN is undo-w3's alone: one run name, one
    evidence folder. The committed
    [r6-undo dry run](results/20261219-nfs7-r6-undo/README.md) keeps run
    `nfs7-20261219-r6` and that folder (re-plan there: the tool hashes
    changed). The window after it takes `nfs7-20261219-r7` and its own
    folder. The driver refuses W0-W9 and `rollback` in a folder whose
    journal has `undo-w3`, and `undo-w3` in one with window steps. Both
    guards read the journal, which only an apply writes, so a mix is
    caught at the first apply of the other kind. `plan` has no guard: it
    is local and both kinds of run use it. `from_evidence` and W0's keep
    check both refuse a run named by two committed folders.
  - What is reviewed before `--apply` is RUN's `plan.json` (tool hashes) and
    the dry run's output. The dry run runs every read-only part for real.
    Steps, in this order:
    0. r5's evidence (`conf_sha`, kernel, `expect_slot`, W3 in its journal);
       the f3 snapshot; if Rocky runs, it must answer SSH;
    1. the pin check; then `nfs7-net.sh undo-check` (read-only, B7): f3 is
       as r5's W3 left it. That means two virtio-net in Rocky's last start,
       network0 and network1 at `5:1` and nothing else; `rocky.conf` the
       byte copy plus the three keys; the copy's SHA-256 recorded and real
       `c101adf1…4c581` (r5's W0); the switch and bridge present; the journal
       with switch-apply and nic-apply and no rollback. This is the
       rollback's read-only part, before the stop its own dry run needs.
       Anything else stops with its reason, before any change;
    2. W2's checks and a clean stop;
    3. r5's `nfs7-net.sh rollback` with `conf_sha` (printed in the dry run).
       The rollback itself first checks the byte copy against its recorded
       SHA-256 and `--conf-sha`, in its dry run too, before its refusal
       while Rocky runs (G1). It fails before `cp`, never after;
    4. §2's admission and `start-rocky`. The dry run reads the snapshot now
       and shows the projected admission: available = M0 read with Rocky
       running + 12 GiB, as W1b does from W0's M0 (G2);
    5. SSH, kernel, `lan-check` and `boot-check`.

  B7's defect: `nfs7-net.sh status` ran W0's slot check (exactly one
  virtio-net), whose `fail` exits the shell, so `|| true` could not catch it
  and every undo-w3 stopped. `status` is now a report that checks nothing.

  If the rollback fails, Rocky is started again as it was (or without
  network1, when only the switch destroy failed), and nothing more is done: SSH and `lan-check` are then the operator's to check. A STOP of `undo-w3` never runs the window's rollback chain.
  A start refused after a good rollback (§2's admission, or replication busy
  for the whole wait) leaves Rocky stopped with a STOP: the operator starts
  it with `vms.sh --approved-action start-rocky` once admitted.
- **D5, r5's leftovers that W0 keeps.**
  - r5's keep entry: accepted as for B5 (its journal ends `rocky-stopped`
    after W3's rollback by `undo-w3`).
  - f3 run directory `/var/tmp/hfs-nfs7-nfs7-20261218-r5`: accepted only if
    all of these hold:
    - there is a committed evidence folder for that run;
    - it is not the current run's directory;
    - it is a plain directory;
    - it holds only `bin/`, `bin.sha256`, `serve.journal`, and one directory
      per volume the evidence journal names (`intent vol w6`).

    It stays until the run's failed resources are reviewed (preserve failed
    resources).
  - Any other entry, and any run directory on Rocky, stops W0.
- **D6, what W6-W9 assume.** W0 now reads each assumption below read-only on
  Rocky, and the tools and /var/tmp rows on f3 too (review round 2,
  condition e: a sweep of every step script and the driver's own remote
  calls). A missing section stops W0 (fail closed).

## What W5c-W9 assume about Rocky and f3 (checked by W0)

| Assumption | Why it matters | W0 read (`nfs7-window.sh preflight`) |
|---|---|---|
| No interface with MAC `58:9c:fc:0a:55:02` | W3 adds the card; an existing one means an earlier W3 was not undone | `ip -o link show` |
| enp0s5 MTU 1500, no `ethernet.mtu` default in NM | the card and the f3 bridge are planned at 1500 | `ip -o link show`, `NetworkManager --print-config` |
| No NM connection on the card; no global `no-auto-default=*` | B6; LAN behaviour stays as it is | `nmcli -t connection show`, `--print-config` |
| `NetworkManager-wait-online` active/success this boot | network-online and wg0 wait on it | `systemctl show` |
| `wg-quick@wg0` and `firewalld` active | wg0 on time; W5c adds the card to the zone | `systemctl show` |
| `rpc-statd`, `rpcbind.socket`, `rpcbind.service` and `nfs-server` inactive; nothing on port 111 | mounts use `nolock` and fixed ports ([R1](NFS7-r2-fixes.md#r1-rpcbind)) | `systemctl show`, `ss -Hlntu` |
| nft has only `table inet firewalld` | W5c adds `inet hfsnfs7` beside it | `nft list tables` |
| firewalld default zone `public` | the card joins it | `firewall-cmd --get-default-zone` |
| `/usr/sbin/mount.nfs` executable once nfs-utils is installed; an `nfs` module for the running kernel | W6-W8 mount through it | `ls -l`, `modinfo -F filename nfs` |
| `/etc/hosts` names nothing in 172.31.254.0/24 | the plan uses addresses only (no DNS) | `grep -c` |
| default route on enp0s5; `ip_forward` 0; nothing in 172.31.254.0/24 | the private net stays private | `ip route`, `sysctl`, `ip addr` |
| Rocky has every command the steps run (`ROCKY_TOOLS` in `nfs7-window.sh`: `socat`, `ping`, `python3`, `unshare`, `nsenter`, `setsid`, `systemd-inhibit`, `timeout`, `dnf`, `nft`, `nmcli`, ...); f3 likewise (`F3_TOOLS`: `daemon`, `uuidgen`, `sha256`, `sockstat`, `vm`, `pfctl`, ...) | a missing one fails a later step, after W3 (r5 review round 2: no `nc` makes W5c report a drop counter that did not rise) | `command -v` for each (`== tools`) |
| `python3` imports every module of `nfs7-client.py` (`sqlite3`, `mmap`, `fcntl`, ...) | W6-W8 workloads | `python3 -c 'import ...'` (`== python modules`) |
| `/var/tmp` resolves to `/var/tmp` on both hosts, with at least 2 GiB free on f3 and 256 MiB on Rocky | run directories must lie under it (`nfs7-client.sh` run-base rule); f3 holds 19 volumes of 64 MiB (w6 and W8's 18: 1216 MiB) plus the binary and logs; Rocky only the run directory | `realpath`, `df` (`== var tmp`) |

## §9 end state, rollback and reminder

Added to §9's "After the window" list:
- the drop-in `90-hfs-nfs7-private.conf` is kept with the NIC;
- the auto-made profile removed by `nm-auto-del` is not restored.

Reminder (like u35): when HomelabFS is done, remove the NIC, then run
`lan-unpin --run <the run whose rocky.journal has nm-conf>` (r6 if its W1
applies), which removes the drop-in too, or keep both on purpose.

## Tests and gaps

`tools/lab/test_nfs7_r5.py` covers:
- `nm-private` and `boot-check` on fakes (each boot-check fault on its own,
  an IPv4 address on the card, the wait while wg0 activates);
- the window's own calls: W1's dry run and apply call `nm-private` after
  `lan-pin`, W5b's apply calls `boot-check` after `lan-check` and stops when
  it fails (review round 1, mutants M10, M11);
- each tool, the Python import, /var/tmp's real path and free space, and
  each of these sections missing, on both hosts (`W0Tools`, review round 2);
  the Rocky read's own lines also run in the test container and parse;
- W0 on r5's real end state (it STOPs with each reason) and on r6's start;
- each assumption fault;
- `undo-w3` dry run, apply, and failed rollback;
- B7 (`tools/lab/test_nfs7_r6undo.py`): f3 rebuilt from the r6-undo
  evidence, with the real `nfs7-net.sh`. The fake reproduces the evidence's
  read-only lines. undo-w3's dry run passes and reaches D4's steps in
  order. Each fault stops it with its reason and changes nothing: a third
  NIC, another slot or switch, another config SHA-256, too little memory,
  lost SSH, a pin, a journal that is not W3's. The apply restores the copy,
  and the lookups refuse two folders for one run;
- the whole chain (`tools/lab/test_nfs7_chain.py`, the observer's B7
  condition): from r5's recorded end, undo-w3 and then W0-W9 and the
  rollback, each step's dry run then its apply. Every command sent to a
  host is answered from `tools/lab/nfs7_recorded.py`: answers taken from
  committed recordings, for the host state they read. Every other command
  must be in the committed allowance `tools/lab/testdata/nfs7-unrecorded.txt`
  (host, state, step, kind: `apply`, `read-after-apply` or `read`, stdin and
  its SHA-256, exact command line). A fake answers it, reported as ASSUMED.
  The test fails on a command that is neither recorded nor listed, on a
  listed command that now has a recording or is no longer sent, and on a
  list longer than at the base revision (`HFS_NFS7_UNRECORDED_BASE`,
  default `origin/main`), as for `oversized-docs.txt`;
- the step walk from r6's start, with r5's run directory left alone.

Every real step that passes removes its entries from the allowance in its
evidence commit. Its logs' exact answers go into `nfs7_recorded.py` with
their source file and the state they read. The list is then regenerated
(`HFS_NFS7_WRITE_UNRECORDED=1`) and may only shrink. An answer is never
adapted by hand. A log that does not hold the exact output leaves the
command listed.

Fixtures come from r5's evidence. Answers r5 did not record are in
`fx.NOT_RECORDED`, built from recorded values:
- boot timings, links and MTU;
- unit states, NM config, zone and mount helper;
- r5's net and Rocky journals.

Not proven on the lab:
- `undo-w3` (B7's fix: its dry run is next, in the r6-undo folder);
- `undo-check` refuses a state where the rollback was already begun or
  Rocky was started without network1; such a state is the operator's;
- NM's `no-auto-default.state` behaviour after the profile is deleted;
- the 30 s and 45 s thresholds;
- a default profile with no device at that moment (between two DHCP
  attempts) is not seen by `nm-private` (it lists by DEVICE); not r6's path,
  since the card is absent at W1, and boot-check's wait-online limit still
  catches such a boot.
