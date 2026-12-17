# NFS7 lab window: the plan (task a55, phase 1, plan only)

> **Summary (not normative; the text below decides).** What: the plan for one
> lab window on f3 and Rocky: NFS7 preparation (private host-only network,
> filter rules, stock nfs-utils, disposable volume, start/stop/cleanup tools
> with dry run and rollback), then 165's send-queue test on one FreeBSD
> guest, then the hard-mount runs on rocky.lan, then 955's (NFS6) mount
> profile with one and two clients. When: before writing the a55 tools
> (phase 2), before reviewing them, and before the window opens.
> Sections: 0 status and scope; 1 facts the plan rests on; 2 memory and VM
> order; 3 replication; 4 tools to write (phase 2); 5 the guard for hard
> mounts; 6 the window step by step (W0-W9); 7 evidence; 8 rescue steps;
> 9 defaults chosen; 10 open questions.

Status: plan, 2026-12-17, cloud container (`uname -n`: `vm`). Nothing was
run against f3, Rocky, f2 or any guest. No script exists yet for the new
steps: section 4 lists what phase 2 writes. The orchestrator has this plan
reviewed before anything touches f3 or Rocky. Read with
[NFS-guest-path](../NFS-guest-path.md) (design, gates, safety limits),
[Lab-operations](../Lab-operations.md), [Lab-replication](../Lab-replication.md)
and [Test-automation](../Test-automation.md) (Local NFS runs, off-lab
rehearsal).

## 0. Scope and hard rules

In scope: one window, in this order: W1-W4 a55 preparation, W5 165's
send-queue test on `hfs-test0`, W6-W7 hard-mount runs on rocky.lan, W8 955's
profile, W9 cleanup and end state. Out of scope: the guest gate G1-G10
(`b55`), `kill -9` crash tests (G3), SELinux pods (G7), any production
object.

AGENTS.md's hard rules bind every step and are checked, not assumed:

- no production data, PVs, consumers or production NFS (f0's server,
  exports, stunnel, CARP, mount monitors are never used or touched);
- never force-kill Rocky (`vm stop` only, never `vm poweroff`, never
  `bhyvectl --destroy`); never run the three guests with Rocky (this plan is
  stricter: **no** lab guest runs while Rocky runs);
- never touch the received sink on f2 or any iormesh resource on Rocky;
- never read release tokens or key material (no `zrepl.yml`, no `/keys`);
- preserve failed resources (run directories, volumes, mounts and
  namespaces of a failed step stay until inspected);
- run only reviewed fills: the tools of section 4 and the filled plan
  (W0) are reviewed before the window.

## 1. Facts the plan rests on (re-observed in W0, never assumed)

| Fact | Recorded source | Re-observed by |
|---|---|---|
| f3: FreeBSD 15.1-RELEASE-p2, ~16 GiB RAM | PoC-f3-rocky, FreeBSD-test-lab | `uname -a`, `sysctl hw.physmem` |
| Rocky: vm-bhyve VM `rocky`, 12 GiB, config `/zroot/bhyve/rocky/rocky.conf`, one virtio-net on the LAN switch | FreeBSD-test-lab, PoC-f3-rocky | `vm info rocky`, `sysrc -f rocky.conf -a` |
| Rocky: stock kernel default, last pinned `5.14.0-741.33.1.el9_9` | Lab-operations (zq3-r31 end state) | `uname -r`, `grubby --default-kernel` |
| Lab guests `hfs-test0..2`, 2 GiB each, switch `hfslab` 172.31.253.1/24, no uplink | Lab-operations | `vm list`, `vm switch list` |
| Host IPv4 forwarding off | FreeBSD-lab-preparation | `sysctl net.inet.ip.forwarding` |
| f3→f2 zrepl push every 10 min, lab subtree and Rocky | Lab-replication | `doas zrepl status --mode dump` |
| `rocky.conf` still carries the frozen 9p `bhyve_options` (slot 0:7:0) | PoC-f3-rocky | `sysrc -f rocky.conf -n bhyve_options` |
| `nfs-serve` keys, admission rules, clean stop | NFS5-result | the built binary's `--help`, Go tests |

Infrastructure details not in this repository (interface names, vm-bhyve
`vm_dir`, pf state) come from the user's f3s skill and W0's read-only
output, not from this plan.

## 2. Memory and the order VMs start and stop in

f3 has about 16 GiB. The fixed rule is 4 GiB host and hypervisor headroom
(vms.sh `start-lab`), swap used 0.

| Phase | Running | Guest RAM | Admission (checked before the start) |
|---|---|---|---|
| A (W0-W2) | Rocky only (as found) | 12 GiB | as found; nothing starts |
| B (W3-W5) | `hfs-test0` only; Rocky stopped | 2 GiB | Rocky and `freebsd` stopped, `hfs-test1/2` stopped, free+inactive ≥ 6 GiB, swap 0 |
| C (W6-W9) | Rocky only, plus the `nfs-serve` process on f3 | 12 GiB + daemon | `hfs-test0..2` stopped, free+inactive ≥ 12 GiB + 4 GiB before `vm start rocky` (as vms.sh), swap 0; daemon RSS ≤ 512 MiB |

Order: A → `stop-rocky` (clean ACPI stop, bounded wait 120 s) → B
(`start-guest0`, W5, `stop-lab`) → `start-rocky` → C. Rocky is stopped
exactly once and only before any NFS mount exists; after W6 starts it is
never stopped in this window (a hard mount could block its shutdown). End
state = start state: Rocky running on the stock kernel, all four FreeBSD VMs
stopped, swap 0.

If Rocky is found stopped in W0, the window stops after W0 (default): the
plan's end state and W6-W8 assume a running Rocky, and a VM found stopped
stays stopped (FreeBSD-test-lab rule).

## 3. Replication (f3 → f2, every 10 minutes)

- W0 records `zrepl status --mode dump` (read-only): the job's last
  snapshot names and that the lab subtree and Rocky datasets are `DONE`.
  STOP if a transfer has failed or the job is not running; the window does
  not start on a broken copy.
- Every VM lifecycle step (`stop-rocky`, `start-guest0`, `stop-lab`,
  `start-rocky`) and the `rocky.conf` edit waits until no transfer is in
  progress (poll every 30 s, at most 10 min; then STOP before the step).
  Snapshots of running VMs are not quiesced; a stopped VM gives a clean
  disk image in the next snapshot.
- The window creates, destroys, holds, renames or rolls back no snapshot,
  changes no zrepl job and no snapshot ownership, and creates no dataset.
  Run data on f3 lives under `/var/tmp/hfs-nfs7-<run>/`; W0 records which
  dataset holds `/var/tmp` (`zfs list -H -o name /var/tmp`) and whether it
  is in the job (`zrepl status`). Volumes are capped at 64 MiB each
  (section 6, W6), so at most a few hundred MiB enter any snapshot.
- f2 is only read: W9 checks that the first snapshot after the window is
  `DONE` for the lab subtree and Rocky and that its GUIDs match on f2
  (`zfs get -H guid` on both sides). Nothing on f2 is mounted, booted or
  changed; the received sink is never touched.

## 4. Tools to write in phase 2 (reviewed before the window)

All are new files under `tools/lab/` except one new `vms.sh` action. Each
has a `--dry-run` that is the default and changes nothing, prints every
command it would run with its inputs, and runs only read-only checks. Each
apply writes its intent to a state file before acting and its result after,
so cleanup and rollback can resume. Each gets Python tests in the style of
`test_vms_sh.py` and `test_nfs_scripts.py` (fake `vm`, `sysrc`, `nmcli`,
`firewall-cmd`, `dnf`), and `shellcheck`.

| Tool | Runs on | Actions | Rollback |
|---|---|---|---|
| `vms.sh --approved-action start-guest0` | f3 (via ssh) | start `hfs-test0` only; refuse if Rocky, `freebsd` or `hfs-test1/2` run, free+inactive < 6 GiB, swap > 0, config memory ≠ 2G, a zq3 launch exists | `stop-lab` (existing) |
| `nfs7-net.sh` | f3 | `dry-run`, `switch-apply`, `nic-apply` (Rocky must be stopped), `rollback`, `status` | `rollback`: restore `rocky.conf` from the run's byte copy (Rocky stopped; else deferred and reported), `vm switch destroy hfsnfs` only if no member |
| `nfs7-rocky.sh` | Rocky (root, stdin) | `dry-run`, `prep` (nfs-utils, interface, firewall), `rollback`, `status` | runtime firewall rules removed, `nmcli connection delete hfsnfs`, `dnf history undo <id>` only for a transaction this run made |
| `nfs7-serve.sh` | f3 | `volume-init`, `start`, `fail` (watchdog's fail-for-good), `stop` (SIGTERM, clean), `status` (`nfs-status`), `cleanup` (removes only a passed run's volume) | `stop`; a failed lifetime's directory is kept |
| `nfs7-client.sh` + `nfs7-client.py` | Rocky (root, stdin) | namespace, run base, mounts, the W6-W8 workloads; prints one progress line per operation | normal `umount`; on failure the namespace and mount are kept (section 8) |
| `nfs7-window.sh` | workstation | `plan` (filled plan and its SHA-256), `preflight` (W0, read-only), `run --step Wn`, `rollback`, `cleanup`; the hard-mount watchdog (section 5) | calls the tools' rollbacks in reverse order |

Daemon prerequisite (Go, off by default, its own tests and review; phase 2
or a task the orchestrator splits off): `nfs-serve` gets a **fail-for-good**
control. On `SIGUSR1` it calls `fsservice.Service.BlockAdmission("watchdog")`,
so every volume call answers `NFS3ERR_IO` (the final-refusal path pinned by
`TestNFSServeFrontEndSeesFinalRefusal`), while the listener stays up. And a
**refuse-all** mode, `nfs-serve --refuse-all`, that opens no volume and
answers every volume procedure with `NFS3ERR_IO` (NULL and MNT still
answer), for a server that hung or cannot reopen its volume (NFS11-F1).
Why: section 5. Until both exist and pass their tests, W6-W8 do not run.

Off-lab rehearsal (n45 rule): every W6-W8 workload runs first on a Linux
machine through `nfs-guard.sh` with a **soft** mount (hard mounts are never
used on the laptop), the same `nfs_logical_bytes`, the same per-lifetime
operation counts and the same order; each rehearsal's result and test name
goes into the fill review. The fail-for-good path is rehearsed there too:
a soft-mounted write must get EIO within 5 s of `SIGUSR1`.

## 5. 665's guard, adapted to hard mounts on Rocky

The 665 guard (`nfs-guard.sh`) assumes a soft mount: stopping the server
makes the mount answer errors. **A hard mount does not:** when the server
stops, the Linux client retries without end and callers sit in state D;
only an answered error (`NFS3ERR_IO`) ends a hard-mount call. So for hard
mounts the watchdog keeps the server listening and makes it answer errors.

1. **Private mount namespace on Rocky.** `nfs7-client.sh` re-runs itself
   under `unshare --mount --propagation private`. A holder process
   (`sleep infinity`, PID recorded) keeps the namespace alive until every
   mount in it is unmounted normally. The namespace is never left to die
   with a mount inside it: that would detach the mount lazily and hide
   retrying RPCs from every later check.
2. **Run base `/var/tmp`.** `HFS_NFS_RUN_BASE=/var/tmp`, run directory
   `/var/tmp/hfs-nfs7-<run>/`, mount points `mnt-a` and `mnt-b` below it,
   checked with `nfs-guard.sh`'s run-base rule (symlinks resolved; only
   `/var/tmp` or `/run`).
3. **Watchdog** (in `nfs7-window.sh` on the workstation, with a dead-man
   copy on f3):
   - Progress is any of: a progress line from `nfs7-client.py`, a rise of
     `bytes_recv` in the run's per-op lines of `/proc/<holder>/mountstats`
     (read over the same ssh session every 10 s), or a rise of `calls` in
     `nfs-status` on f3.
   - After `HFS_NFS_WATCHDOG` = 120 s without progress (W8's SQLite step:
     300 s) it runs `nfs7-serve.sh fail`: `SIGUSR1` to this run's daemon,
     checked by PID and command line. Every hard-mount call then gets
     `NFS3ERR_IO`, the blocked step fails with EIO, dirty pages are
     dropped with an error, and `nfs7-client.sh` unmounts normally.
   - If no progress line or `nfs-status` reply follows within
     `HFS_NFS_WATCHDOG_GRACE` = 10 s, the daemon itself is hung:
     `SIGQUIT` (goroutine dump into the lifetime's `server.err`), then
     `SIGKILL` of that daemon only, then `nfs7-serve.sh start --refuse-all`
     on the same address and port. The client's retries get `NFS3ERR_IO`,
     and the normal unmount follows.
   - The f3 dead-man: `nfs7-serve.sh start` also starts a timer that needs
     a heartbeat file touched by the workstation driver over ssh every
     ≤ 30 s. If it is not touched for 120 s (the workstation or its link
     died), the timer runs the same `fail` path on f3 by itself.
   - Every signal prints a `WATCHDOG` line, kept in the run's
     `watchdog.log` on the workstation and on f3.
4. **No forced unmount.** The normal `umount` is the first and only try
   unless section 8's rescue step R2 has its own review. `umount -f` and
   `umount -l` are a failed step. The hard mount is never on the laptop.

Default timeouts for hard mounts: `timeo=600,retrans=2` (Linux defaults
for TCP). The watchdog, not the mount options, bounds a hang.

## 6. The window, step by step

Conventions. `<run>` = `nfs7-YYYYMMDD-rN` (fresh, refused if its
directory exists anywhere). `$E` = `docs/lab/results/YYYYMMDD-nfs7/` on the
workstation. Every step writes `$E/Wn.log` (commands, stdout, stderr, exit
status, UTC start and end) and appends its outcome to `$E/state.json`.
f3 commands run as `ssh -o BatchMode=yes f3 'doas -n ...'`; guest commands
via `-J paul@f3` with `docs/lab/f3-known_hosts`; Rocky as
`ssh -o StrictHostKeyChecking=yes -o UserKnownHostsFile=docs/lab/rocky-known_hosts root@rocky.lan 'bash -s' < script`
(scripts on stdin, never on Rocky's command line). Proposed fixed values
(section 9): switch `hfsnfs` (bridge `vm-hfsnfs`), f3 `172.31.254.1/24`,
Rocky `172.31.254.2/24`, port `32049`, Rocky NIC MAC `58:9c:fc:0a:55:02`.

Any STOP: the driver stops dependent work, runs the rollback of the steps
done so far in reverse order (only those listed as safe to roll back at
that point), restores the end state of section 2, keeps every failed
resource and writes `RESULT STOP <step> <reason>`.

### W0. Preflight (read-only) and fill

- Commands: `nfs7-window.sh plan --run <run>` (writes the filled plan and
  SHA-256 to `$E/plan.json`; the review checks this hash), then
  `nfs7-window.sh preflight`, which runs, read-only:
  - f3: `uname -a; vm list; vm switch list; swapinfo -k; sysctl hw.physmem
    vm.stats.vm.v_free_count vm.stats.vm.v_inactive_count hw.pagesize
    net.inet.ip.forwarding; ifconfig -a; netstat -rn -f inet; sockstat -4l;
    pfctl -s info; pfctl -s Anchors; sysrc -f /zroot/bhyve/rocky/rocky.conf -a;
    sha256 /zroot/bhyve/rocky/rocky.conf; zrepl status --mode dump;
    zfs list -H -o name /var/tmp; ls -d /var/tmp/hfs-nfs7-* 2>/dev/null`;
  - Rocky: `uname -r; grubby --default-kernel; rpm -q nfs-utils
    kernel-core; ip -br addr; ip route; nmcli -t connection show;
    firewall-cmd --state --get-active-zones; findmnt -t nfs,nfs4;
    free -m; tools/lab/rocky-iormesh-check.sh` (on stdin);
  - workstation: the `homelabfs` binary for FreeBSD and the
    `nfsfront.test` binary for FreeBSD built from the reviewed commit,
    their SHA-256 in `$E/artifacts.txt`.
- Expected: Rocky running its stock `el9` kernel and default equal to it;
  all four FreeBSD VMs stopped; swap 0; forwarding 0; no
  `172.31.254.0/24` route, address or switch anywhere; nothing listening
  on `32049`; no NFS mount on Rocky; iormesh check `clean`; replication
  `DONE`; `rocky.conf` has no `network1_*` key.
- STOP if: any expectation fails; the default kernel is not a stock `el9`
  kernel; an iormesh series is active; a prior `hfs-nfs7-*` directory
  exists that no record explains.
- Cleanup and rollback: nothing changed.
- Evidence: `$E/W0-preflight/{f3,rocky,workstation}.txt`, `plan.json`,
  `artifacts.txt`.

### W1. Rocky: stock nfs-utils (Rocky running, phase A)

- Commands: `nfs7-rocky.sh prep-packages` (dry run first, then apply):
  if `rpm -q nfs-utils` succeeds, record the version and do nothing.
  Otherwise `dnf --assumeno install --setopt=install_weak_deps=False
  nfs-utils` (dry run; the transaction list goes to the log), then the same
  with `-y`, recording `dnf history list --reverse | tail -1` as the
  transaction ID. Afterwards `systemctl is-enabled nfs-server rpcbind
  rpc-statd` is recorded; nothing is enabled or started by this step
  (`nolock` and fixed `port`/`mountport` need neither rpcbind nor statd).
- Expected: `nfs-utils-2.5.4-*.el9*` from the Rocky BaseOS repository;
  `mount.nfs` present; `nfs-server` disabled.
- STOP if: the transaction would install or update any `kernel*`,
  `grub2*`, `systemd*`, `selinux-policy*` or `dracut*` package, or anything
  outside nfs-utils and its hard dependencies; the package comes from a
  repository other than Rocky's own; the install would need a reboot
  (`needs-restarting -r` after the install).
- Rollback: `dnf history undo <id>` only for this run's transaction;
  otherwise nothing.
- Evidence: `$E/W1.log` with the dry-run and real transaction lists.

### W2. Rocky: clean stop (phase A → B)

- Pre: `rocky-iormesh-check.sh` again (`clean`), replication idle, no
  interactive users other than root's session (`who`).
- Command: `tools/lab/vms.sh --approved-action stop-rocky`.
- Expected: `rocky` `Stopped` within 120 s; `/dev/vmm/rocky` gone.
- STOP if: the bounded wait ends without `Stopped`. Rocky is never
  force-killed: the window stops here, Rocky is left as it is, the
  operator is told, and nothing later runs.
- Rollback: `vms.sh --approved-action start-rocky`.
- Evidence: `$E/W2.log` with `vm list` before and after.

### W3. f3: private switch and Rocky's second NIC (Rocky stopped)

Why a VM restart is needed: bhyve has no PCI hot-plug, so a new virtio-net
device appears only when the bhyve process starts again. The restart is
the stop of W2 and the start of W5b, which phase B needs anyway for the
memory rule; the kernel and the boot entry do not change.

- Commands (dry run, then apply):
  - `nfs7-net.sh switch-apply`: `vm switch create -a 172.31.254.1/24
    hfsnfs` (no `vm switch add`: no physical uplink, no NAT).
  - `nfs7-net.sh nic-apply`: byte copy `rocky.conf` to
    `/var/tmp/hfs-nfs7-<run>/rocky.conf.before` (mode 0600, SHA-256
    recorded), then `sysrc -f rocky.conf network1_type=virtio-net
    network1_switch=hfsnfs network1_mac=58:9c:fc:0a:55:02`. No other key
    changes; the frozen 9p `bhyve_options` stays as it is.
  - Filter on f3: if `pfctl -s info` shows pf enabled **and** the loaded
    ruleset already references an anchor this plan may use, load
    `/var/tmp/hfs-nfs7-<run>/pf.hfsnfs` into it: `pass in quick on
    vm-hfsnfs proto tcp from 172.31.254.2 port < 1024 to 172.31.254.1 port
    32049`; `block in quick on vm-hfsnfs`; `block in quick on !vm-hfsnfs
    to 172.31.254.0/24`. Otherwise no pf change in this window (default,
    section 9): f3's main ruleset is not edited by a lab tool.
- Expected: `vm switch list` shows `hfsnfs` with address and no ports;
  `ifconfig vm-hfsnfs` shows `inet 172.31.254.1`; `net.inet.ip.forwarding`
  still 0; `rocky.conf` differs from the copy only by the three keys
  (`diff`).
- STOP if: the switch or bridge name exists; any other key in
  `rocky.conf` changed; forwarding is not 0.
- Rollback (Rocky stopped): copy `rocky.conf.before` back, compare
  SHA-256; flush the pf anchor if loaded; `vm switch destroy hfsnfs`.
- Evidence: `$E/W3.log`, `rocky.conf` diff, `vm switch info hfsnfs`.

### W4. Disposable volume (f3)

- Commands: `nfs7-serve.sh volume-init --run <run> --name w6` creates
  `/var/tmp/hfs-nfs7-<run>/w6/` (mode 0700, owned by the daemon user):
  `homelabfs node-init --control .../control`, a config with
  `volume_dir`, `nfs_listen` `172.31.254.1:32049`, `nfs_client`
  `172.31.254.2`, `nfs_logical_bytes` 67108864 (64 MiB), then
  `homelabfs volume-init --config ... --disposable-validation`. W8's
  volumes are made the same way, one per sub-step (`w8-fsync`, ...).
- Expected: `volume-init` exits 0, the config is mode 0600.
- STOP if: the path exists, or the daemon refuses the keys.
- Cleanup: a passed run's volume directories are removed in W9; a failed
  one's stay.
- Evidence: configs (no secrets in them), `init.log`.

### W5. 165's send-queue test on `hfs-test0` (phase B)

The guest is `hfs-test0` (172.31.253.11), alone; Rocky is stopped (W2),
and `hfs-test1`/`hfs-test2` stay stopped. The three guests never run with
Rocky, and in this window no guest runs with Rocky at all.

- Commands:
  - workstation: `GOOS=freebsd GOARCH=amd64 CGO_ENABLED=0 go test -c -o
    $E/bin/nfsfront.test ./internal/nfsfront` at the reviewed commit;
    SHA-256 recorded.
  - `tools/lab/vms.sh --approved-action start-guest0`; wait for pinned SSH
    (`wait-lab-ready.py` style, at most 180 s).
  - guest: `mkdir -m 0755 /var/tmp/hfs-nfs7-<run>`; copy the binary;
    `./nfsfront.test -test.list '^TestSendQueue'` (must list
    `TestSendQueueCountsUnacknowledgedBytes`); then
    `./nfsfront.test -test.run '^TestSendQueue' -test.v -test.count=1
    -test.timeout=120s` once as root and once as `nobody`
    (`su -m nobody -c ...`); `uname -a`.
  - `tools/lab/vms.sh --approved-action stop-lab`.
- Expected: `--- PASS: TestSendQueueCountsUnacknowledgedBytes` and `PASS`
  both times, not `SKIP`.
- STOP if: FAIL or SKIP. FreeBSD's `FIONWRITE` is then not proven, and
  the daemon on f3 (FreeBSD) relies on it for the clean close; W6-W8 do
  not run, and the window goes to W5b and W9.
- Cleanup: on pass, remove the guest's run directory; on fail keep it.
- Evidence: `$E/W5/{test-root.txt,test-nobody.txt,uname.txt,sha256.txt}`.

### W5b. Rocky start with the private NIC (phase B → C)

- Commands: `tools/lab/vms.sh --approved-action start-rocky`; wait for
  pinned SSH (at most 300 s); `uname -r`; `ip -br link`.
- Expected: the same stock kernel as W0; a new interface with MAC
  `58:9c:fc:0a:55:02`, down, no address; the LAN interface unchanged.
- STOP if: Rocky does not come up in 300 s (no force-kill: wait, inspect
  `vm-bhyve.log` and the console read-only, then the rescue step R1); a
  different kernel booted.
- Rollback: only through R1 (Rocky stopped cleanly, `rocky.conf` back).

### W5c. Rocky: interface and filter rules

- Commands (`nfs7-rocky.sh prep-net`, dry run then apply):
  `nmcli connection add type ethernet ifname <new> con-name hfsnfs
  ipv4.method manual ipv4.addresses 172.31.254.2/24 ipv4.never-default yes
  ipv6.method disabled connection.autoconnect no` and `nmcli connection up
  hfsnfs`; runtime firewall only (no `--permanent`):
  `firewall-cmd --zone=drop --change-interface=<new>` (inbound dropped,
  replies to Rocky's own connections allowed) and `firewall-cmd --direct
  --add-rule ipv4 filter FORWARD 0 -o <new> -j DROP` (pods and forwarded
  traffic cannot reach f3's port; the kernel NFS client is local output).
- Expected: `ping -c 3 172.31.254.1` answers; `ip route get 172.31.254.1`
  uses the new interface; the default route unchanged; from f3, no route
  from the LAN to 172.31.254.0/24 exists (`netstat -rn`).
- STOP if: the address answers from any other interface; the default
  route changed.
- Rollback: `firewall-cmd --reload` is **not** used (it would drop other
  runtime rules); the two rules are removed one by one, then
  `nmcli connection delete hfsnfs`.
- Evidence: `$E/W5c.log`, `ip -br addr`, `firewall-cmd --list-all
  --zone=drop`, `firewall-cmd --direct --get-all-rules`.

### W6. Hard-mount runs on rocky.lan: watchdog drill and admission

Volume `w6`, one lifetime: `nfs7-serve.sh start --run <run> --name w6`
(wraps `homelabfs nfs-serve --config ... --disposable-validation`, starts
the dead-man, waits for the JSON ready line). Mount options for every
data mount (`HARD`):
`vers=3,proto=tcp,port=32049,mountport=32049,mountproto=tcp,nolock,hard,timeo=600,retrans=2`.

1. **Refusals** (`soft,retry=0,timeo=30,retrans=2`, they never succeed):
   a mount with `noresvport` must fail and `nfs-status` must count one more
   `refused`. Expected: mount exit ≠ 0 within 30 s.
2. **Watchdog drill, before anything else uses a hard mount:** mount
   `HARD` on `mnt-a`; `dd if=/dev/urandom of=mnt-a/drill bs=64k count=16
   conv=fsync` passes; start a writer loop (`dd ... oflag=sync` 1 s apart);
   `nfs7-serve.sh fail` (SIGUSR1). Expected: the writer gets EIO within
   10 s, `nfs-status` shows the volume blocked, `umount mnt-a` succeeds
   at the first try. Then `nfs7-serve.sh stop` (exit 0, port closed).
   STOP if: the writer does not get EIO in 10 s or the umount fails:
   section 8, no further hard mount in this window.
3. **Refuse-all drill:** `nfs7-serve.sh start --refuse-all`; mount `HARD`
   must fail or every read must get EIO; stop it. Same STOP.
4. **Basic run** (fresh lifetime on `w6`, as `nfs5-daemon.sh` on Linux):
   mount `HARD`; write 256 KiB with fsync; read back with `O_DIRECT`,
   SHA-256 equal; `stat -f` shows a 64 MiB total; `nfs-status` serving
   with this client; `umount` at the first try; mount again; with the
   mount idle, `nfs7-serve.sh stop` (SIGTERM, exit 0, port closed); `umount`
   at the first try (G8's clean-stop rule).
- STOP (any sub-step): a failed expectation, a watchdog trigger, an umount
  that does not succeed at the first try.
- Cleanup: on pass the namespace's holder ends after the last normal
  umount; volume `w6` is kept until W9.
- Evidence: `$E/W6/` per sub-step: client log, `mountstats` before the
  umount, `nfs-status` JSON, `server.out`/`server.err`, `watchdog.log`.

### W7. Hard-mount runs: restart while mounted

On volume `w6`, fresh lifetime: mount `HARD`; write and fsync 1 MiB; stop
the daemon cleanly while mounted and idle; start a new lifetime within
10 s; the next read on the old mount returns the same SHA-256 (the hard
mount waits, then continues: G8's first half); `umount` at the first try.
Expected wait recorded in seconds. STOP: data differs; wait > 60 s;
watchdog. Evidence `$E/W7/` as W6.

### W8. 955 (NFS6): the mount profile with one and two clients

Profiles (each sub-step runs once per profile, fresh volume and lifetime
per sub-step and profile; the lifetime count of operations stays under
400 because of NFS11-F1's ~500):

| Profile | Options added to `HARD` |
|---|---|
| P1 default | (none: `ac`, `acregmin=3`, `acregmax=60`, `lookupcache=all`) |
| P2 short | `actimeo=1,lookupcache=positive` |
| P3 none | `noac` |

"Two clients" = two mounts of the same export on Rocky, `mnt-a` and
`mnt-b`, the second with `nosharecache`, so each has its own caches. The
daemon admits one client address, and no guest runs with Rocky, so a
second host is not available; this measures the cache rule between two
client caches, not between two kernels.

| Sub-step | Clients | Workload (`nfs7-client.py`) | Expected | STOP |
|---|---|---|---|---|
| a fsync | 1, then 2 | 64 writes of 4 KiB, each `fsync`; latency per fsync; clean stop, new lifetime, read via `mnt-b` (`O_DIRECT`) | SHA-256 equal after restart; latencies recorded | data differs |
| b mmap | 1 | 4 MiB file, `MAP_SHARED`, write 1 byte per 4 KiB page, `msync(MS_SYNC)` (Python `mmap.flush()`), 8 rounds; time per msync; read back via `mnt-b` `O_DIRECT` | every round's content visible after its msync; time per round recorded (G5's later bound) | content differs, a round > 60 s |
| c locks | 1 | in `mnt-a` only: two processes, `flock` exclusive conflict (`LOCK_NB` gets `EWOULDBLOCK`), `fcntl` POSIX byte-range conflict, release, then the other takes it | conflicts seen inside one mount; no lock RPC sent (`nolock`) | a conflict not seen |
| d SQLite WAL | 1 | Python `sqlite3`, `journal_mode=WAL`, `synchronous=FULL`, 50 transactions of 10 rows, checkpoint, close; clean stop, new lifetime, `PRAGMA integrity_check` | `ok`, 500 rows | not `ok`, row count wrong |
| e rename | 1, then 2 | rename in one directory, across directories, over an existing file; on 2 clients: `mnt-a` renames, `mnt-b` measures until the new name resolves and the old gives `ENOENT` | names correct; delay measured | wrong content after rename |
| f staleness | 2 | `mnt-b` reads the file and keeps it cached; `mnt-a` writes new content, `fsync`, `close`; `mnt-b` polls (`open`/`read`/`close` and `stat`) every 50 ms up to 120 s; 20 repetitions | delay per repetition for data and size; close-to-open: a fresh `open` on `mnt-b` after `mnt-a`'s close sees new data | any poll > 120 s (beyond `acregmax`), old data after a fresh open in P3 |

- Locks are tested in one mount: with `nolock` the locks are local to one
  mount; across `mnt-a` and `mnt-b` (`nosharecache`) they do not conflict,
  which matches the plan's scope (no locks between hosts) and is recorded,
  not tested as a pass.
- Budget per volume 64 MiB: the largest is b (4 MiB plus one rewrite per
  round counted by the service) and d (WAL and checkpoint); each must have
  passed the off-lab rehearsal with the same counts.
- Cleanup per sub-step: normal umount of both mounts, clean stop, the
  volume is kept until W9.
- Evidence: `$E/W8/<profile>/<sub-step>/` with the client's JSON
  (timings, SHA-256, counts), `mountstats`, `nfs-status`, server logs;
  `$E/W8/summary.json` with the per-profile staleness table that 955 uses
  to fix the mount options.

### W9. Cleanup, end state, replication check

- Commands, in order: no NFS mount from `172.31.254.1` in any namespace on
  Rocky (`grep -l 172.31.254.1 /proc/*/mountinfo` is empty); every run
  daemon on f3 stopped (`nfs7-serve.sh status`); W5c rollback (rules,
  connection); remove passed volumes and the f3 and Rocky run directories
  of passed steps; keep `rocky.conf`'s second NIC and the `hfsnfs` switch
  (default, section 9) or roll them back at the next planned Rocky stop;
  `dnf` package kept (default); final `vm list`, `swapinfo -k`,
  `uname -r` on Rocky.
- Expected end state: Rocky running on the W0 kernel, all four FreeBSD VMs
  stopped, swap 0, no run process on f3, no NFS mount on Rocky; the next
  zrepl snapshot `DONE` with matching GUIDs on f2.
- STOP: a mount or daemon left: nothing is forced; it is kept, recorded,
  and section 8 decides.
- Evidence: `$E/W9-final/{f3,rocky}.txt`, `$E/replication.txt`,
  `$E/README.md` (the run record: steps passed, stopped, kept resources).

## 7. Evidence layout

`docs/lab/results/YYYYMMDD-nfs7/`: `plan.json` (filled plan, SHA-256),
`artifacts.txt` (commit, binary hashes), `state.json` (per step: intent,
result, UTC times), `W0-preflight/`, `W1.log` … `W9-final/`,
`watchdog.log`, `replication.txt`, `README.md`. No secrets, no key
material, no production data. Logs of failed steps are copied out before
any cleanup; the resources themselves stay on f3/Rocky until inspected.
As a run after 2026-12-17 it is live: its `README.md` gets one line in
`docs/Index.md` (through `doc_index.py`) in the same commit.

## 8. Rescue steps (each needs its own review before use)

- **R1, Rocky does not boot with the new NIC.** Wait for a clean
  `Stopped` (the boot may be stuck before ACPI works: wait, never
  `poweroff`); then restore `rocky.conf.before` and `vms.sh start-rocky`.
  If Rocky cannot be stopped cleanly, nothing more is done: the operator
  is told.
- **R2, a hard mount on Rocky cannot be unmounted normally** after the
  watchdog's fail and refuse-all paths. The mount and its namespace stay;
  Rocky keeps running and is not stopped; the run's processes in the
  namespace may get `SIGKILL` (NFS waits are killable) and one more normal
  `umount` is tried. A forced unmount (`umount -f`, never `-l`) of that one
  mount, inside that namespace, is written here only as the candidate
  rescue: **this plan does not authorize it**; it needs a separate review
  that names the mount and its evidence.
- **R3, a run daemon on f3 does not exit after SIGTERM.** `SIGQUIT` for
  the dump, then `SIGKILL` of that PID only (checked by command line).
  Its directory stays.

## 9. Defaults chosen (Paul's standing rule: safest sensible default)

| Item | Default | Why |
|---|---|---|
| Network | New vm-bhyve switch `hfsnfs`, `172.31.254.0/24`, f3 `.1`, Rocky `.2`, no uplink, no NAT; not the guests' `hfslab` | keeps Rocky off the guests' segment; W0 checks the subnet is unused |
| Rocky NIC | `network1` virtio-net, fixed locally administered MAC `58:9c:fc:0a:55:02` | stable interface name across boots |
| NIC and switch after the window | kept (the connection on Rocky is not autoconnect, rules are runtime only) | another restart only to remove them would add a Rocky outage; rollback is ready for the next stop |
| Reboot | one clean Rocky stop/start, needed by bhyve (no PCI hot-plug) and shared with phase B; no kernel or GRUB change | "no reboot unless shown to be needed" |
| Kernel | the stock `el9` default found in W0; anything else is a STOP | stock kernel only |
| nfs-utils | stock from Rocky's repository, no weak deps, no service enabled; kept after the window | `mount.nfs` only; `nolock` and fixed ports need no rpcbind |
| f3 filter | pf anchor only if one is already hooked in; no edit of f3's main ruleset, no global sysctl | f3's firewall is production configuration; isolation then rests on the bridge without uplink, forwarding 0, the single listen address and the daemon's one-client, reserved-port admission |
| Rocky filter | firewalld `drop` zone and one direct FORWARD drop, runtime only | pods cannot reach the port; a reboot clears them |
| Port | `32049` (not 2049, 1024-65535) | NFS5 rule; W0 checks it is free |
| Volume | one per step under `/var/tmp/hfs-nfs7-<run>/` on f3, 64 MiB, synthetic data | `nfsbudget` default; no new dataset |
| Lifetimes | fresh per sub-step, < 400 operations | NFS11-F1 (~500) |
| Guest for W5 | `hfs-test0` alone, Rocky stopped | memory; the guests never run with Rocky |
| W5 failure | STOP W6-W8 | the f3 daemon's clean close depends on FreeBSD `FIONWRITE` |
| Hard-mount watchdog | fail-for-good (`SIGUSR1` → `NFS3ERR_IO`) and refuse-all; W6-W8 blocked until they exist | a stopped server leaves a hard mount hanging |
| Two clients | two `nosharecache` mounts on Rocky | one admitted client address; no guest with Rocky |
| Workload user on Rocky | root inside the namespace | the volume root is 0700 for the daemon uid (NFS5 gap); permissions are G2 (`b55`) |
| Watchdog | 120 s (SQLite 300 s), grace 10 s, dead-man 120 s | 665's values |

## 10. Open questions (each with the default taken)

1. **Fail-for-good and refuse-all in `nfs-serve`** are new code. Default:
   written in a55 phase 2 off by default with tests (or split into its own
   task by the orchestrator); W6-W8 wait for it.
2. **f3 pf.** If pf is enabled without a usable anchor, should the conf
   repository (gonf) get a reviewed anchor hook? Default: no change in this
   window; recorded in the run record.
3. **Is Rocky a k3s node with pods?** The FORWARD drop covers pods either
   way. Default: applied regardless.
4. **Keep the NIC and switch** after the window. Default: keep (above).
5. **Forced unmount** is never pre-authorized (R2). Default: needs a
   separate review.
6. **Two clients on two hosts** are not possible in this window. Default:
   two caches on one host; a two-host measurement waits for a later plan.
