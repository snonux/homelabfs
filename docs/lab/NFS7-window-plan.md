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
> mounts; 5a the mount pin; 6 the window step by step (W0-W9, W1a, W1b); 7
> evidence; 8 rescue steps (R2, B1); 9 defaults chosen; 10 open questions.

Status: round 6 (2026-12-18): fill r1 stopped on B1-B3
([evidence](results/20261218-nfs7/README.md); fixed: [NFS7-lan-pin](NFS7-lan-pin.md)); B1-B3 pass on the real hosts.
Fill r2 stopped on f2 down and B4 ([r2](results/20261218-nfs7-r2/README.md)); B4, R1, R2 and the W9
record fixed ([NFS7-r2-fixes](NFS7-r2-fixes.md)); fill r3: W0 passed, W1-W3 applied, STOP at W4's dry run, rolled back ([r3](results/20261218-nfs7-r3/README.md)); dry runs fixed ([NFS7-r3-fixes](NFS7-r3-fixes.md)); fill r4 W0 stopped on r3's keep dir ([r4](results/20261218-nfs7-r4/README.md)), B5 fixed ([NFS7-r3-fixes](NFS7-r3-fixes.md#b5-fill-r4-w0-and-the-keep-directory)); window r5: W1-W5b applied, STOP after W5b ([r5](results/20261218-nfs7-r5/README.md)), B6 fixed, W0 reads Rocky's assumptions, `undo-w3` ([NFS7-r5-fixes](NFS7-r5-fixes.md)). Fill r8 (B3: f3's pf drops all traffic to f3's own address): the server runs in a jail, proven in W1a ([NFS7-r8-jail](NFS7-r8-jail.md)). **Window r8 (2026-12-23): W0 to W9 passed ([r8](results/20261223-nfs7-r8/README.md)).** Read with [NFS-guest-path](../NFS-guest-path.md), [Lab-operations](../Lab-operations.md),
[Lab-replication](../Lab-replication.md), [Test-automation](../Test-automation.md).

## 0. Scope and hard rules

In scope: one window: W1-W4 a55 preparation, W5 165's send-queue test on
`hfs-test0`, W6-W7 hard-mount runs on rocky.lan, W8 955's profile, W9
cleanup. Out of scope: the guest gate G1-G10 (`b55`), `kill -9` (G3),
SELinux pods (G7), any production object. AGENTS.md's hard rules bind
every step and are checked, not assumed: no production data, PVs,
consumers or production NFS (f0 is never used or touched); never
force-kill Rocky (`vm stop` only; never `vm poweroff` or `bhyvectl
--destroy`); never the three guests with Rocky (stricter here: **no** lab
guest while Rocky runs); never the received sink or iormesh resources;
never key material (no `zrepl.yml`, no `/keys`); failed resources are
preserved; only reviewed fills run (the tools of §4 and W0's filled plan).

## 1. Facts the plan rests on (re-observed in W0, never assumed)

| Fact | Recorded source | Re-observed by |
|---|---|---|
| f3: FreeBSD 15.1-RELEASE-p2, ~16 GiB RAM | PoC-f3-rocky, FreeBSD-test-lab | `uname -a`, `sysctl hw.physmem` |
| Rocky: vm-bhyve VM `rocky`, 12 GiB, config `/zroot/bhyve/rocky/rocky.conf`, one virtio-net on the LAN switch | FreeBSD-test-lab, PoC-f3-rocky | `vm info rocky`, `sysrc -f rocky.conf -a` |
| Rocky: stock kernel default, running `5.14.0-741.35.1.el9_9` (W0 r1-r3; 741.33.1 was zq3-r31's pin) | W0 r1-r3 | `uname -r`, `grubby --default-kernel` |
| Lab guests `hfs-test0..2`, 2 GiB each, switch `hfslab` 172.31.253.1/24, no uplink | Lab-operations | `vm list`, `vm switch list` |
| f3→f2 zrepl push every 10 min, lab subtree and Rocky | Lab-replication | `doas zrepl status --mode dump` |
| `rocky.conf` still carries the frozen 9p `bhyve_options` (slot 0:7:0) | PoC-f3-rocky | `sysrc -f rocky.conf -n bhyve_options` |
| vm-bhyve 1.7.5 gives `network1` `0:5:1` (network0's slot, next function); Rocky's LAN bound by name. iormesh VMs `iom1-3`: observed, never touched; one running STOPs W0 and admission | W0 (B1) | `vm-run`, `nmcli`, `vm list` |

Interface names, vm-bhyve `vm_dir` and pf state come from the f3s skill and
W0's read-only output, not from this plan.

## 2. Memory and the order VMs start and stop in

f3 has about 16 GiB. "Available" below is
`(v_free_count + v_inactive_count) × pagesize + max(0, arcstats.size − arcstats.c_min)`:
free and inactive pages plus the ARC above its floor, which ZFS gives back
under pressure. Counting only free+inactive cannot reach 16 GiB on a
16 GiB host (review round 1, blocker 3).

| Phase | Running | Guest RAM | Admission (checked right before the start) | Enforced by |
|---|---|---|---|---|
| A (W0-W2) | Rocky only (as found) | 12 GiB | nothing starts; W0 records available `M0` with Rocky running and STOPs unless `M0 + 12 GiB ≥ 13 GiB` (else the Rocky restart in W5b could not be admitted, so Rocky is never stopped) | `nfs7-window.sh preflight` |
| B (W3-W5) | `hfs-test0` only; Rocky stopped | 2 GiB | Rocky, `freebsd`, `hfs-test1/2` stopped, no other vmm context, swap 0, available ≥ 6 GiB (2 GiB guest + 4 GiB host) | `vms.sh start-guest0` |
| C (W5b-W9) | Rocky only, plus the run daemon on f3 | 12 GiB + daemon | all four FreeBSD VMs and every foreign VM (`iom1-3`) stopped, no other vmm context or `hfs-zq3-*` launch, swap 0, no run daemon yet, available ≥ 13 GiB (12 GiB + 1 GiB margin); during C the daemon's RSS ≤ 512 MiB and swap stays 0 (read on every watchdog poll; a breach or no reading: `fail` and STOP) | `nfs7-window.sh` before it calls `vms.sh start-rocky` (vms.sh itself checks only that the guests are stopped; it is not changed) |

If W5b's check fails, it is re-read every 30 s for 5 min (ARC shrinks
slowly). Still failing: STOP with Rocky stopped and the operator told;
this needs memory used by something unexpected, since W0 proved the
budget with Rocky running.

Order: A (W1a: f3's switch, jail and self-test, Rocky untouched; W1b: `stop-rocky`, `start-rocky`, the LAN pin proof) →
`stop-rocky` (clean ACPI stop, bounded wait 120 s) → B (`start-guest0`,
W5, `stop-lab`) → `start-rocky` → C. Rocky is stopped twice, both times
before any NIC change or NFS mount exists; after W6 starts it is
never stopped in this window (a hard mount could block its shutdown). End
state = start state: Rocky running on the stock kernel, all four FreeBSD VMs
stopped, swap 0, plus §9's lasting changes (NIC, switch, nfs-utils, LAN
pin). While the mount pin of §5a holds, the end state yields to it.

Rocky found stopped in W0: the window stops after W0 (default); a VM found
stopped stays stopped.

## 3. Replication (f3 → f2, every 10 minutes)

- W0 records `zrepl status --mode dump` (read-only); STOP unless the lab
  subtree and Rocky are `DONE` and the job runs.
- Each VM lifecycle step and the `rocky.conf` edit waits until no transfer
  is in progress (poll 30 s, at most 10 min, then STOP before the step).
- No snapshot is created, destroyed, held, renamed or rolled back; no
  zrepl job, snapshot ownership or dataset changes. Run data lives under
  `/var/tmp/hfs-nfs7-<run>/` on f3 (W0 records its dataset and whether the
  job covers it); volumes are 64 MiB each.
- f2 is only read: W9 checks the first snapshot after the window is `DONE`
  with matching GUIDs (`zfs get -H guid`). The sink is never touched.

## 4. Tools to write in phase 2 (reviewed before the window)

New files under `tools/lab/` plus one `vms.sh` action. Each defaults to a
`--dry-run` that prints every command with its inputs and runs only
read-only checks; each apply journals intent before and result after, so
cleanup and rollback can resume. Tests as `test_vms_sh.py` and
`test_nfs_scripts.py` (fake `vm`, `sysrc`, `nmcli`, `nft`, `dnf`), plus
`shellcheck`.

| Tool | Runs on | Actions | Rollback |
|---|---|---|---|
| `vms.sh --approved-action start-guest0` | f3 (via ssh) | start `hfs-test0` only; refuse if Rocky, `freebsd` or `hfs-test1/2` run, available (§2) < 6 GiB, swap > 0, config memory ≠ 2G, a zq3 launch exists | `stop-lab` (existing) |
| `nfs7-net.sh` | f3 | `dry-run` (includes the PCI slot check of W0), `switch-apply`, `nic-apply` (Rocky must be stopped), `rollback`, `status` | `rollback` (W3; `--keep-switch`: only `rocky.conf`): refused while the pin of §5a holds; else, unless `rocky.conf` is W0's by `--conf-sha`, Rocky stopped, restore it from the byte copy and compare SHA-256, then `vm switch destroy hfsnfs` only if it has no member |
| `nfs7-jail.sh` | f3 | `dry-run`, `apply` (epair, VNET jail `hfsnfs7` with 172.31.254.1), `verify`, `self-test` (a second jail in Rocky's place), `rollback`, `status` | `rollback` before `nfs7-net.sh`'s: refused while the pin holds or a process runs in the jail |
| `nfs7-rocky.sh` | Rocky (root, stdin) | `dry-run`, `prep-packages`, `prep-net` (connection, nftables table), `rollback`, `status`, `pin-check` (§5a) | refused while the pin holds; else `nft delete table inet hfsnfs7`, `nmcli connection delete hfsnfs`, `dnf history undo <id>` only for a transaction this run made |
| `nfs7-serve.sh` | f3, daemon in the jail | `volume-init`, `start`, `start --refuse-all`, `fail`, `stop` (SIGTERM, clean), `status` (`nfs-status`), `cleanup` (removes only a passed run's volume) | `stop` refused while the pin holds unless a refuse-all server takes the port in the same step; a failed lifetime's directory is kept |
| `nfs7-client.sh` + `nfs7-client.py` | Rocky (root, stdin) | namespace, run base, mounts, the W6-W8 workloads; one progress line per **completed** operation (returned, with its result) | normal `umount`; on failure the namespace and mount are kept (§5a, §8) |
| `nfs7-window.sh` | workstation | `plan` (filled plan and its SHA-256), `preflight` (W0, read-only), `run --step Wn`, `rollback`, `cleanup`; the memory rule of §2; the hard-mount watchdog (§5) | calls the tools' rollbacks in reverse order, each subject to §5a |

**Precondition for W6-W8: task 865** (merged; Go, off by default).
`nfs-serve` has: **fail-for-good** (`SIGUSR1`:
`BlockAdmission("watchdog")`, every volume call answers `NFS3ERR_IO` while
the listener stays up, and it wins over the revoked front end's JUKEBOX);
**refuse-all** (`--refuse-all`: no volume opened, every volume procedure
`NFS3ERR_IO`, NULL and MNT still answer); a **drill-only hold** (`SIGUSR2`:
authority revoked, volume calls answer JUKEBOX); the JSON ready line
declares them (`"fail_for_good"`, `"drill_hold"`, `"refuse_all"`), and
`nfs7-serve.sh fail` and `hold` refuse a lifetime that did not.

Off-lab rehearsal (n45 rule), `tools/lab/nfs7-rehearse.sh`: every W6-W8
workload first on Linux through `nfs-guard.sh`, **soft** mounts only,
`nfs-serve` in a veth namespace as `nfs5-daemon.sh`, the same sizes,
mutation counts and order; also fail-for-good (EIO within 5 s of
`SIGUSR1`), refuse-all and the JUKEBOX drill (no progress counted, `fail`
after `HFS_NFS_WATCHDOG`, then EIO). Its result goes to the fill review
(2026-12-18: all steps pass).

## 5. 665's guard, adapted to hard mounts on Rocky

The 665 guard (`nfs-guard.sh`) assumes a soft mount: stopping the server
makes the mount answer errors. **A hard mount does not:** when the server
stops, the Linux client retries without end and callers sit in state D;
only an answered error (`NFS3ERR_IO`) ends a hard-mount call, and a
JUKEBOX answer is retried without end too (task 565). So for hard mounts
the watchdog keeps the server listening and makes it answer errors.

1. **Private mount namespace on Rocky.** `nfs7-client.sh` re-runs itself
   under `unshare --mount --propagation private`. A holder process
   (`sleep infinity`, PID recorded) keeps the namespace alive until every
   mount in it is unmounted normally. The namespace is never left to die
   with a mount inside it: that would detach the mount lazily and hide
   retrying RPCs from every later check. The namespace hides the mount,
   not its superblock: a global `sync(2)` or dirty-page throttling on
   Rocky can wait on it until the watchdog acts (at most about 130 s:
   120 s plus 10 s grace), or longer while the pin of §5a holds.
2. **Run base `/var/tmp`.** `HFS_NFS_RUN_BASE=/var/tmp`, run directory
   `/var/tmp/hfs-nfs7-<run>/`, mount points `mnt-a` and `mnt-b` below it,
   checked with `nfs-guard.sh`'s run-base rule (symlinks resolved; only
   `/var/tmp` or `/run`).
3. **Watchdog** (in `nfs7-window.sh` on the workstation, with a dead-man
   copy on f3):
   - **Progress, for a hard mount, is only:** a progress line from
     `nfs7-client.py` for a completed operation, or a rise of the
     lifetime's non-JUKEBOX replies in `nfs-status` (`calls` minus
     `jukebox` minus `dropped`). `bytes_recv` in `mountstats` and raw
     `calls` are **not** progress: a server that answers JUKEBOX raises both
     on every retry while the client never completes (review round 1,
     blocker 1). `mountstats` is still logged as evidence.
   - After `HFS_NFS_WATCHDOG` = 120 s without progress (W8-d SQLite:
     300 s) it runs `nfs7-serve.sh fail`: `SIGUSR1` to this run's daemon,
     checked by PID and command line. Every hard-mount call then gets
     `NFS3ERR_IO`, the blocked step fails with EIO, dirty pages are
     dropped with an error, and `nfs7-client.sh` unmounts normally.
   - **Wall-clock cap per step**, whatever the progress: W6 each sub-step
     120 s, W6.3 150 s (a drill's counted from its planned action); W7 300 s; W8-a, b,
     c, e 600 s each; W8-d 900 s; W8-f 3,000 s (20 × 120 s plus margin). At
     the cap the watchdog runs `fail` the same way; the step has failed.
   - If no completed operation and no rise of non-JUKEBOX replies follows
     within `HFS_NFS_WATCHDOG_GRACE` = 10 s of a `fail` (planned or not),
     the daemon itself is hung: `SIGQUIT` (goroutine dump into the
     lifetime's `server.err`); no `SIGKILL` (task a55): a daemon that
     survives `SIGQUIT` stays PINNED for §8. Otherwise `nfs7-serve.sh start
     --refuse-all` on the same address and port in the same step. The
     client's retries get `NFS3ERR_IO`, and the normal unmount follows.
   - **No daemon process at all** (it exited or crashed, or W7's restart
     failed in its gap) while a mount exists: straight to
     `start --refuse-all`, no waiting.
   - The f3 dead-man (new in this plan, not one of 665's values):
     `nfs7-serve.sh start` also starts a timer that needs a heartbeat file
     touched by the workstation driver over ssh every ≤ 30 s. If it is not
     touched for 120 s (the workstation or its link died), the timer runs
     the same `fail` path on f3 by itself, and `start --refuse-all` if the
     daemon is gone.
   - Every signal prints a `WATCHDOG` line, kept in the run's
     `watchdog.log` on the workstation and on f3.
4. **No forced unmount.** The normal `umount` is the first and only try
   unless section 8's rescue step R2 has its own review. `umount -f` and
   `umount -l` are a failed step. The hard mount is never on the laptop.

Default timeouts for hard mounts: `timeo=600,retrans=2` (Linux defaults
for TCP). The watchdog, not the mount options, bounds a hang.

## 5a. The mount pin

**Pin condition:** any NFS mount whose source is `172.31.254.1`, in any
mount namespace on Rocky (`nfs7-rocky.sh pin-check` reads every
`/proc/<pid>/mountinfo`, not only the holder's; a zombie, State Z or X, holds no namespace, but if its main thread ended while another lives, the live threads' `task/<tid>/mountinfo` count; any other table it cannot read fails closed, exit 2, naming the PID and why; pc5). While it holds, nothing
may remove: a server answering on `172.31.254.1:32049` (the run daemon or
a refuse-all one; never neither, but for W6.5's ≤ 30 s G8 window and W7's
restart, each followed by refuse-all if no server comes back); the jail
`hfsnfs7` and its epair; the `hfsnfs` switch; Rocky's second NIC in `rocky.conf`; the `hfsnfs` connection; the
`inet hfsnfs7` table; the namespace's holder. Losing any leaves the mount
unanswerable for good: `sync(2)` and a clean Rocky shutdown would block,
inviting the forbidden force-kill. Every rollback and cleanup runs
`pin-check` first and is refused while the pin holds; §2's end state yields.

While the pin holds, Rocky is not stopped or rebooted by anyone:

- the holder also holds `systemd-inhibit --what=shutdown --mode=block
  --who=hfs-nfs7 --why="NFS7 hard mount pinned"`, so `systemctl reboot`
  (a dnf kernel split reboot included) is refused unless overridden;
- `/var/tmp/hfs-nfs7-PINNED` on Rocky and f3 names the run and the mount;
- `$E/PINNED.md` holds the `PINNED` line, and the orchestrator's report tells
  the other sessions (iormesh, Rocky kernel reboots) that Rocky must not be
  rebooted until the pin is released; an f3 reboot ends Rocky and the
  refuse-all server too.

The pin is released only by a normal unmount (after `fail` or refuse-all)
or through R2; then the ordinary rollbacks run.

## 6. The window, step by step

`<run>` = `nfs7-YYYYMMDD-rN` (fresh). `$E` =
`docs/lab/results/YYYYMMDD-nfs7/` on the workstation; each step writes
`$E/Wn.log` (commands, output, exit status, UTC times) and its outcome to
`$E/state.json`. f3: `ssh -o BatchMode=yes f3 'doas -n ...'`; guests via
`-J paul@f3` with `docs/lab/f3-known_hosts`; Rocky: `ssh -o
StrictHostKeyChecking=yes -o UserKnownHostsFile=docs/lab/rocky-known_hosts
-o HostKeyAlias=rocky root@rocky.lan 'bash -s' < script` (never on Rocky's
command line). Driver: `tools/lab/nfs7-window.sh` (executable). Fixed
values (§9): switch `hfsnfs` (bridge `vm-hfsnfs`), jail `172.31.254.1/24`,
Rocky `172.31.254.2/24`, port `32049`, NIC MAC `58:9c:fc:0a:55:02`.

Any STOP: the driver stops dependent work, runs `pin-check`, then the rollback of the steps done
so far in reverse order (only those listed as safe to roll back at that point, and none of those
§5a pins while the pin holds), restores the end state of section 2 as far as the pin allows, keeps
every failed resource and writes `RESULT STOP <step> <reason>` (`RESULT STOP PINNED ...` while the
pin holds). Every end of a driver action but `plan` has its own last `RESULT` line, `rollback` and usage errors included: a passing apply
ends `RESULT PASS <step>`, a passing dry run `RESULT DRY RUN <step>: nothing was done` (bc5; W0 only reads), a failed, refused or broken one
says so (a dry run adds `(dry run: nothing was done)`), and one cut off by INT, TERM or HUP, also from the terminal's group, says `not finished`, which parts are behind it, cut off and not started, whether Rocky may be stopped, and the next command; nothing is rolled back then. One driver at a time (vc5): every apply but W0 takes the lock of `fence-owed.sh` (`~/.hfs-fence.lock`, which guest gates, fence and power cut runs take too; also in a read-only home), reads the step gate under it and names itself and its log there; a second one, `rollback` included, ends `RESULT REFUSED <step>: another driver holds ...` before anything is done. While another run owes (a fence finish, a window's rollback, a gate's cleanup, as `fence-window.sh owed` names them) a step that opens is refused and names it. What a run owes is what its journal shows done and not undone (`journal_debt` in fence-owed.sh, review round 2 of vc5-zc5): Rocky stopped by this run and not started since, a start of it cut off, an intent without its result, a switch, export, volume, guest or staging (W1a, W3, W4, W5c to W8) with no passed rollback, W9 or undo-w3 after it; a journal that cannot be read owes. Every step end, `owed`, the gates and the power cut's finish read it; only when it is nothing does the line say `owes nothing`, and `owed` prints one way out, each run to its end by `test_nfs7_way_out.py`: `OWES CLOSE-LINE` while a journal line cannot be read (cut by a full disk: a person reads it and the lines around it, decides, then `close-line --line N --apply` notes that), `OWES UNDO-W3` for a cut undo-w3, `OWES ROLLBACK` while this run stopped Rocky or began its start, `OWES CLEANUP` (W9) when Rocky runs with W3's NIC, each with `cd CHECKOUT &&` and its command; with no journal to read, no command: a person finds the folder. A refused step changes nothing in the lock. A rollback that passed marks every passed step but W0 `rolled back` (a PINNED one marks none): a window goes on under a new run. A rollback starts Rocky only if this run's journal shows it stopped it and has not started it since; else it says that somebody else stopped Rocky and leaves it. `rollback`, `cleanup` and `undo-w3` only undo: they go on when the file cannot be written or another run owes; dry runs and W0 take none. No stop or start of Rocky without its journal line, synced (a full disk, a power cut); a rollback that finds Rocky Stopped without one does not start it and ends `RESULT STOP`. A `vm list` without Rocky is unknown, never "runs": the rollback, W9 and undo-w3 then change nothing of Rocky and end 1; so do the rollback and W9 while a stop of this run without its result, younger than 300 s, may still come (review round 4, J1, J2). W9 looks at Rocky first while the journal shows this run's stop or a cut start: Stopped, it changes nothing and ends 1 (it never starts a VM). Who starts a Rocky that somebody else stopped, a person decides (`vms.sh --approved-action start-rocky`); undo-w3 and fence finish leave it too. After Ctrl-C or `kill PID` wait for that `RESULT` line before the next command. Each tool's passing dry run ends the same way, with its action, nfs7-rocky.sh's too since pc5 changed its pin-check
(r5's recorded pin-check answer is now the history of nfs7-rocky.sh 2b423fa7, not this tool's). A passing dry run exits 0 here and in these tools, unlike fence-window.sh and guestgate.sh (exit 3): their callers test the exit status.

### W0. Preflight (read-only) and fill

- Commands: `nfs7-window.sh plan --run <run>` (filled plan and SHA-256 in
  `$E/plan.json`; the review checks this hash), then
  `nfs7-window.sh preflight`, read-only, refused once a step was applied (W0's conf_sha and M0 stay W0's):
  - f3: `uname -a; vm list; vm switch list; ls /dev/vmm; swapinfo -k;
    sysctl hw.physmem hw.pagesize vm.stats.vm.v_free_count
    vm.stats.vm.v_inactive_count kstat.zfs.misc.arcstats.size
    kstat.zfs.misc.arcstats.c_min net.inet.ip.forwarding; ifconfig -a;
    netstat -rn -f inet; sockstat -4l; pfctl -s info, Anchors, rules, ethernet;
    the jail facts ([list](NFS7-r8-jail.md#w0-facts));
    sysrc -f /zroot/bhyve/rocky/rocky.conf -a; sha256 .../rocky.conf;
    tail -n 200 /zroot/bhyve/rocky/vm-bhyve.log; zrepl status --mode dump;
    zfs list -H -o name /var/tmp; ls -d /var/tmp/hfs-nfs7-*`;
  - Rocky (stdin): `uname -r; grubby --default-kernel; rpm -q nfs-utils
    kernel-core; ip -br addr; ip route; nmcli -t connection show;
    nft list ruleset; sysctl net.ipv4.ip_forward; systemctl is-active k3s
    k3s-agent; podman network ls` (if present)`; findmnt -t nfs,nfs4;
    free -m`, and `rocky-iormesh-check.sh`;
  - workstation: the FreeBSD `homelabfs` (with 865) and `nfsfront.test`
    binaries built from the reviewed commit, SHA-256 in `$E/artifacts.txt`.
- **PCI slots:** from the last bhyve start in `vm-bhyve.log`, every `-s`
  bus:slot:function Rocky uses (9p at `0:7:0`), and the one vm-bhyve gives
  `network1`: network0's slot, next function (`--expect-slot 5:1`). STOP if
  it is in use, its slot is in `bhyve_options`, or it is unknown.
- **Console** (read-only, recorded): `ls -l /dev/nmdm-rocky.1B` (no login),
  VNC listening on f3 127.0.0.1:5900; STOP without VNC (§8's rescue path).
- Expected: Rocky running its stock `el9` kernel, default equal to it; all
  four FreeBSD VMs stopped; swap 0; forwarding 0 on f3; available `M0`
  with `M0 + 12 GiB ≥ 13 GiB` (§2); no `172.31.254.0/24` route, address,
  switch or container network anywhere (it lies inside the Docker/Podman
  default pools 172.17-172.31, so `podman network ls` is read too);
  nothing on port `32049`; no NFS mount on Rocky; iormesh `clean`;
  no foreign VM running; replication `DONE` per job ([B3](NFS7-lan-pin.md#b3-replication-check));
  `rocky.conf` has no `network1_*` key.
- STOP if any expectation fails, or an `hfs-nfs7-*` directory exists that
  no record explains. Nothing changed, nothing to roll back.
- Evidence: `$E/W0-preflight/{f3,rocky,workstation}.txt`, `plan.json`,
  `artifacts.txt`.

### W1. Rocky: stock nfs-utils (Rocky running, phase A)

- Commands: `nfs7-rocky.sh prep-packages` (dry run, then apply): if
  `rpm -q nfs-utils` succeeds, record it and do nothing. Otherwise
  `dnf --assumeno install --setopt=install_weak_deps=False nfs-utils`
  (transaction list logged), then with `-y`, recording the `dnf history`
  ID; rpcbind, if installed now, `systemctl disable --now` at once ([R1](NFS7-r2-fixes.md#r1-rpcbind));
  `is-enabled` recorded; nothing else enabled or started (`nolock`, fixed ports).
- Expected: `nfs-utils-2.5.4-*.el9*` (BaseOS); `mount.nfs`; `nfs-server` and rpcbind disabled; nothing on port 111.
- STOP if the transaction would install or update any `kernel*`, `grub2*`,
  `systemd*`, `selinux-policy*` or `dracut*` package, or anything beyond
  nfs-utils and its hard dependencies; a repository other than Rocky's
  own; `needs-restarting -r` asks for a reboot.
- Then (B1) `nfs7-rocky.sh lan-pin`: `10-hfs-lan.link` names MAC
  `58:9c:fc:4c:38:84` `enp0s5`; a name-only LAN connection is bound by that
  MAC ([detail](NFS7-lan-pin.md#the-pin-w1-nfs7-rockysh-lan-pin)). Then (B6) `nfs7-rocky.sh nm-private`: drop-in `90-hfs-nfs7-private.conf`, no NM default profile for MAC `58:9c:fc:0a:55:02` ([D1](NFS7-r5-fixes.md)).
- Rollback: `dnf history undo <id>` (this run's only); `lan-unpin` and a
  clean reboot once network1 is gone. Evidence: `$E/W1.log`.

### W1a. f3: switch, jail and self-test (Rocky running, untouched)

- Commands (dry run, then apply): `nfs7-net.sh switch-apply` (`vm switch
  create hfsnfs`: no address, uplink or NAT; it persists in vm-bhyve's
  configuration); stage `homelabfs` and `nfs7-serve.sh` in
  `/var/tmp/hfs-nfs7-<run>/bin`; `nfs7-jail.sh apply`; `nfs7-jail.sh
  self-test`: volume `selftest` is served in the jail and called from a
  throw-away jail with Rocky's address ([checks](NFS7-r8-jail.md#the-self-test)).
- Expected: `PASS self-test`; tester jail, server and volume gone. STOP on any
  BAD line: Rocky was never stopped. **Rollback:** jail and epair, then the switch.

### W1b. Rocky: reboot proof of the LAN pin (before any NIC change)

- Console check; W2's checks and `stop-rocky`; §2's admission,
  `start-rocky`; SSH in 300 s; W0 kernel; `lan-check` (enp0s5 named by
  the `.link`, 10.20.0.123, bound by MAC, nothing on port 111). W1b needs W1a, W2 and W5b need W1b `passed`.
  STOP on any failure (no console: Rocky is not stopped; no SSH: §8).

### W2. Rocky: clean stop (phase A → B)

- One driver step, in this order, with no pause between: replication idle;
  `who` empty: nobody logged in (the tools' ssh has no tty; B4);
  `rocky-iormesh-check.sh` `clean`; `vms.sh --approved-action stop-rocky`.
  A series started by the iormesh session after the check is still
  possible: there is no coordination with it; the orchestrator tells that
  session the window's time before it opens.
- Expected: `rocky` `Stopped` within 120 s; `/dev/vmm/rocky` gone.
- STOP if the bounded wait ends without `Stopped`. Never force-killed: the
  window stops, Rocky is left as it is, the operator is told.
- Rollback: `vms.sh --approved-action start-rocky` (§2). Evidence: `$E/W2.log`, `vm list` before and after.

### W3. f3: Rocky's second NIC (Rocky stopped)

bhyve has no PCI hot-plug: the NIC appears at W5b's start; kernel and boot entry do not change.

- Commands (dry run, then apply):
  - `nfs7-jail.sh verify`: switch and jail are as W1a left them.
  - `nfs7-net.sh nic-apply`: byte copy `rocky.conf` to
    `/var/tmp/hfs-nfs7-keep/<run>/rocky.conf.before` (mode 0600, outside
    the run directory, kept until the NIC and switch are rolled back; a
    second copy and its SHA-256 in `$E/W3/`, taken by W3 ([r3](NFS7-r3-fixes.md))), then `sysrc -f rocky.conf
    network1_type=virtio-net network1_switch=hfsnfs
    network1_mac=58:9c:fc:0a:55:02`. No other key changes; the frozen
    `bhyve_options` stays.
- Expected: forwarding still 0; `rocky.conf` differs from the copy only by
  the three keys (`diff`). STOP if another key changed or forwarding is not 0.
- **Rollback (complete, reviewed with this plan, no separate review):**
  with Rocky `Stopped` (it is here; after W5b see there), copy
  `rocky.conf.before` back and compare its SHA-256 with W0's; `nfs7-jail.sh
  rollback`; `vm switch destroy hfsnfs`; then
  `vms.sh --approved-action start-rocky` after the §2 memory check, also when jail or
  switch cannot go ([r8](NFS7-r8-jail.md)). Refused while the pin of §5a holds.
- Evidence: `$E/W3/` (log, diff, copy, SHA-256, `vm switch info hfsnfs`).

### W4. Disposable volume (f3)

- Commands (W1a's staged binary): `nfs7-serve.sh volume-init --run <run> --name w6`:
  `/var/tmp/hfs-nfs7-<run>/w6/` (mode 0700, daemon user),
  `homelabfs node-init`, a config (mode 0600) with `volume_dir`,
  `nfs_listen` `172.31.254.1:32049`, `nfs_client` `172.31.254.2`,
  `nfs_logical_bytes` 67108864 (64 MiB), then `homelabfs volume-init
  --config ... --disposable-validation`. W8's volumes are made the same
  way, one per sub-step and profile.
- Expected: exit 0. STOP if the path exists or the keys are refused.
- Cleanup in W9 (passed volumes only). Evidence: configs, `init.log`.

### W5. 165's send-queue test on `hfs-test0` (phase B)

The guest is `hfs-test0` (172.31.253.11), alone; Rocky is stopped (W2),
`hfs-test1`/`hfs-test2` stay stopped. The three guests never run with
Rocky, and in this window no guest runs with Rocky at all.

- Commands: `vms.sh --approved-action start-guest0` (a start that does not return can be [a waiting launch guard](Fence-store.md#a-launch-that-does-not-end) (off today): do not start Rocky, look there first); pinned SSH within
  180 s; on the guest `mkdir -m 0755 /var/tmp/hfs-nfs7-<run>`, copy
  `nfsfront.test` with mode 0755; `./nfsfront.test -test.list
  '^TestSendQueue'` must list `TestSendQueueCountsUnacknowledgedBytes`;
  `./nfsfront.test -test.run '^TestSendQueue' -test.v -test.count=1
  -test.timeout=120s` as root and as `nobody` (`su -m nobody -c ...`);
  `uname -a`; then `vms.sh --approved-action stop-lab`.
- Expected: `--- PASS: TestSendQueueCountsUnacknowledgedBytes` and `PASS`
  both times, not `SKIP`.
- STOP if FAIL or SKIP: FreeBSD's `FIONWRITE` is then unproven, and the
  daemon on f3 relies on it for the clean close; W6-W8 do not run; the
  window goes to W5b, then W9.
- Cleanup: on pass, remove the guest's run directory. Evidence:
  `$E/W5/{test-root,test-nobody,uname,sha256}.txt`.

### W5b. Rocky start with the private NIC (phase B → C)

- Commands: the §2 memory check, then `vms.sh --approved-action
  start-rocky`; the new bhyve line in `vm-bhyve.log` (slots); pinned SSH
  within 300 s; `uname -r`; `ip -br link`; `lan-check --with-nic`; `boot-check` (B6); `nfs7-jail.sh verify`.
- Expected: `0:5:1` virtio-net, no bus:slot:function twice; the W0
  kernel; `enp0s5` still holds 10.20.0.123; a new interface with MAC
  `58:9c:fc:0a:55:02` (`enp0s5f1`): no NM connection and no IPv4 on the private card, link may be up (B6: NM raises it).
- STOP if bhyve does not start (slot clash), Rocky is not up in 300 s,
  another kernel booted, or `lan-check` or `boot-check` fails. No SSH: §8's B1 case. Else
  **W3's rollback**: `Stopped` (bhyve exited, or `stop-rocky`), restore the
  byte copy, `start-rocky`. Never forced; a stuck stop: wait, read the log
  and console, tell the operator.

### W5c. Rocky: interface and filter rules

- Commands (`nfs7-rocky.sh prep-net`, dry run then apply):
  `nmcli connection add type ethernet ifname <new> con-name hfsnfs
  ipv4.method manual ipv4.addresses 172.31.254.2/24 ipv4.never-default yes
  ipv6.method disabled connection.autoconnect no`; `nmcli connection up
  hfsnfs`. Filter: its own nftables table, runtime only, firewalld left
  as it is (`nft -f`, file kept in `$E/W5c/hfsnfs7.nft`):

  ```text
  table inet hfsnfs7 {
    chain forw { type filter hook forward priority -300; policy accept;
      ip daddr 172.31.254.0/24 counter drop; oifname "<new>" counter drop; }
    chain in { type filter hook input priority -300; policy accept;
      iifname "<new>" ct state established,related accept
      iifname "<new>" counter drop; }
    chain out { type filter hook output priority -300; policy accept;
      oifname "<new>" ip daddr 172.31.254.1 tcp sport 1-1023 tcp dport 32049 accept
      oifname "<new>" ip daddr 172.31.254.1 icmp type echo-request accept
      oifname "<new>" counter drop; }
  }
  ```

  A drop in any base chain is final, so a k3s/flannel ACCEPT in the
  iptables-nft FORWARD chain (priority 0) cannot let pod traffic past
  `forw`: a root container with a reserved source port behind MASQUERADE is
  dropped before it leaves. Processes in Rocky's own network namespace
  (host-network pods included) are trusted like the guest kernel
  (AUTH_SYS); `out` still lets only reserved source ports to port 32049
  leave.
- Expected: `nft -a list chains` shows no other forward, input or output
  base chain with a priority below -300 (else STOP); `ping -c 3
  172.31.254.1` answers; `ip route get 172.31.254.1` uses the new
  interface; default route unchanged; a probe from an unreserved port
  (`socat`, source port 40000, 3 s) fails and the `out` drop
  counter rises (the table is reached). No network-namespace probe of the
  forward path: a named namespace on Rocky would trip the iormesh check;
  priority -300 is the proof, and W0's `ip_forward` and k3s state are
  recorded.
- Rollback (refused while the pin holds): `nft delete table inet hfsnfs7`;
  `nmcli connection delete hfsnfs`.
- Evidence: `$E/W5c/` (`ip -br addr`, `nft list table inet hfsnfs7` with
  counters, before and after the probe).

### W6. Hard-mount runs on rocky.lan: drills and admission

Precondition: 865 merged into the reviewed commit, and its off-lab
rehearsal (§4) passed. Volume `w6`: `nfs7-serve.sh start --run <run>
--name w6` (wraps `homelabfs nfs-serve --config ... --disposable-validation`,
starts the dead-man, waits for the ready line and checks it declares
fail-for-good). `HARD` =
`vers=3,proto=tcp,port=32049,mountport=32049,mountproto=tcp,nolock,hard,timeo=600,retrans=2`.

1. **Refusal** (`soft,retry=0,timeo=30,retrans=2`, never succeeds): a mount
   with `noresvport` fails within 40 s, W5c's `out` drop counter rises and
   `nfs-status` counts no `refused`. f3's own refusal: off the lab (NFS5).
2. **Fail drill**, before any other hard-mount use: mount `HARD` on
   `mnt-a`; `dd if=/dev/urandom of=mnt-a/drill bs=64k count=16
   conv=fsync` passes; a writer loop (`dd ... oflag=sync`, 1 s apart);
   `nfs7-serve.sh fail`. Expected: EIO within 10 s, `nfs-status` blocked,
   `umount mnt-a` at the first try; `nfs7-serve.sh stop` (exit 0).
3. **JUKEBOX drill:** new lifetime, mount `HARD`, the writer loop, then
   `nfs7-serve.sh hold` (865's drill hold). Expected: `nfs-status` shows
   JUKEBOX replies rising and the writer completes nothing; the watchdog
   counts no progress and runs `fail` after 120 s (`WATCHDOG` line, at
   most 140 s after the hold); the writer gets EIO; `umount` at the first
   try; stop.
4. **Refuse-all drill:** `nfs7-serve.sh start --refuse-all`; a `HARD`
   mount fails, or every read gets EIO and the umount works at the first
   try; stop.
5. **Basic run** (new lifetime on `w6`, as `nfs5-daemon.sh` on Linux):
   mount `HARD`; write 256 KiB with fsync; `O_DIRECT` read back, SHA-256
   equal; `stat -f` total 64 MiB; `nfs-status` serving this client;
   `umount` at the first try; mount again; with the mount idle,
   `nfs7-serve.sh stop` (exit 0, port closed); `umount` at the first try
   (G8's clean-stop rule).
- STOP (any sub-step): a failed expectation, a cap reached, an unplanned
  watchdog action, an umount not at the first try. A failed drill (2-4)
  means no further hard mount in this window; any mount left is pinned
  (§5a).
- Evidence: `$E/W6/<n>/`: client log, `mountstats`, `nfs-status` JSON,
  `server.out`/`server.err`, `watchdog.log`.

### W7. Hard-mount runs: restart while mounted

On `w6`, new lifetime: mount `HARD`; write and fsync 1 MiB; clean stop
while mounted and idle; start a new lifetime within 10 s (if it fails,
§5.3's no-daemon rule starts refuse-all at once); the next read on the old
mount, `O_DIRECT`, returns the same SHA-256 (it waits, seconds recorded, then
continues: G8's first half) and raises READ in `mountstats`; `umount` first try.
STOP: data differs, no READ, wait > 60 s, a watchdog action. Evidence `$E/W7/`.

### W8. 955 (NFS6): the mount profile with one and two clients

Fresh volume and lifetime per sub-step and profile; each lifetime stays
under 400 **mutations**. NFS11-F1 (a lifetime stopped after about 500
small mutations) is fixed by `m55` ([NFS11 result](../NFS11-result.md));
the limit is kept as a margin, and reads and polls do not count.

| Profile | Options added to `HARD` |
|---|---|
| P1 default | none (`acregmin=3`, `acregmax=60`, `lookupcache=all`) |
| P2 short | `actimeo=1,lookupcache=positive` |
| P3 none | `noac` |

"Two clients" = `mnt-a` and `mnt-b` of the same export on Rocky, the
second with `nosharecache`: two caches on one host and one kernel, not two
hosts (one admitted client address; no guest with Rocky). `summary.json`
carries `"clients": "two caches, one host"` so 955 does not read it as a
cross-host result.

| Sub-step | Clients | Workload (`nfs7-client.py`) | Expected | STOP |
|---|---|---|---|---|
| a fsync | 1, then 2 | 64 writes of 4 KiB, each `fsync`, latency each; clean stop, new lifetime, `O_DIRECT` read via `mnt-b` | SHA-256 equal after restart | data differs |
| b mmap | 1 | 4 MiB file, `MAP_SHARED`, 1 byte per 4 KiB page, `msync(MS_SYNC)` (`mmap.flush()`), 8 rounds, time each; `O_DIRECT` read via `mnt-b`. **Exception to the 400: 577 real mutations** (576 WRITEs of 64 KiB, measured in [NFS6](../NFS6-result.md#6-findings) F2; the client counts 105 for 1 MiB I/O); accepted because `m55` fixed NFS11-F1 and all three profiles passed it off the lab | each round visible after its msync; times recorded (G5's later bound) | content differs, a round > 60 s |
| c locks | 1 | in `mnt-a` only, two processes: `flock` exclusive conflict (`LOCK_NB` → `EWOULDBLOCK`), `fcntl` byte-range conflict, release, the other takes it | conflicts seen; no lock RPC (`nolock`) | a conflict not seen |
| d SQLite WAL | 1 | `sqlite3`, `journal_mode=WAL`, `synchronous=FULL`, 50 transactions of 10 rows, checkpoint, close; clean stop, new lifetime, `PRAGMA integrity_check` | `ok`, 500 rows | not `ok`, wrong count |
| e rename | 1, then 2 | rename in a directory, across directories, over an existing file; `mnt-a` renames, `mnt-b` times until the new name resolves and the old gives `ENOENT` | names right; delay measured | wrong content |
| f staleness | 2 | `mnt-b` caches the file; `mnt-a` writes, `fsync`, `close`; `mnt-b` polls (`open`/`read`/`close`, `stat`) every 50 ms up to 120 s; 20 times | delay per repetition (data, size); a fresh `open` after `mnt-a`'s close sees new data | a poll > 120 s; old data after a fresh open in P3 |

Locks are tested inside one mount: with `nolock` they are local to a mount,
and across `mnt-a`/`mnt-b` they do not conflict (recorded, not a pass).
Budgets: b and d are the largest; each passed the off-lab rehearsal with
the same counts. Per sub-step: normal umount of both mounts, clean stop,
volume kept until W9. Evidence: `$E/W8/<profile>/<sub-step>/` (client
JSON, `mountstats`, `nfs-status`, server logs) and `$E/W8/summary.json`.

### W9. Cleanup, end state, replication check

- First `nfs7-rocky.sh pin-check`. **Pinned:** the window ends in the pinned state of §5a (server, switch,
  NIC, connection and table stay; inhibitor and marker files in place; `RESULT STOP PINNED`); only unpinned
  cleanups run. **Not pinned:** every run daemon on f3 stopped (a failed stop marks its volume failed, kept by every later W9; W9 ends 1);
  `nfs7-rocky.sh rollback` (table, connection); `nfs7-jail.sh rollback`; passed volumes and the run
  directories of passed steps removed on f3 and Rocky; the NIC, switch and nfs-utils kept (§9), with
  `/var/tmp/hfs-nfs7-keep/<run>/` (the byte copy) kept until W3's rollback runs at a later planned Rocky stop.
- Final `vm list`, `swapinfo -k`, Rocky `uname -r`; after the next zrepl
  snapshot, `DONE` and matching GUIDs on f2 (§3).
- Expected end state (not pinned): Rocky running on the W0 kernel, all four FreeBSD VMs stopped, swap 0, no
  run process on f3, no NFS mount on Rocky; rpcbind installed but disabled, nothing on port 111 (R1).
- Evidence: `$E/W9-final/{f3,rocky}.txt`, `$E/replication.txt`,
  `$E/W9-README.md` (steps, kept and pinned resources; never over an existing file).

## 7. Evidence layout

`docs/lab/results/YYYYMMDD-nfs7/`: `plan.json`, `artifacts.txt`,
`state.json`, `W0-preflight/` … `W9-final/`, `watchdog.log`,
`replication.txt`, `README.md` (one `docs/Index.md` line, as a live run).
No secrets, key material or production data. Failed steps' logs are copied
out before any cleanup; the resources stay until inspected.

## 8. Rescue step R2 (needs its own review)

Round 1's R1 is now W3's rollback and R3 is part of §5.3, both reviewed
with this plan. **R2:** a hard mount that does not unmount normally after
`fail` and refuse-all stays pinned (§5a); Rocky keeps running; the run's
processes in the namespace may get `SIGKILL` (NFS waits are killable) and
one more normal `umount` is tried. A forced unmount (`umount -f`, never
`-l`) of that one mount is only the candidate: **this plan does not
authorize it**; it needs a separate review naming the mount and evidence.

**B1 case: Rocky runs, SSH fails** (any step): `RESULT STOP <step>
ROCKY-UNREACHABLE`, no rollback, never forced. Rescue through Rocky's VNC console:
`ssh -L 5900:127.0.0.1:5900 f3`, VNC client on `localhost:5900` (`vm console rocky` has no login,
[R2](NFS7-r2-fixes.md#r2-the-rescue-path-is-vnc-not-the-serial-console)). Undo `lan-unpin`'s changes by hand and reboot
(before network1), or bring the LAN connection up by hand, then W3's rollback at a clean stop.
No login: clean `vm stop rocky`, restore the byte copy, start. Each action is recorded.

## 9. Defaults chosen (Paul's standing rule: safest sensible default)

| Item | Default | Why |
|---|---|---|
| Network | new switch `hfsnfs`, `172.31.254.0/24`, f3 `.1`, Rocky `.2`, no uplink or NAT; `.1` is the jail's, f3 has no address there; not the guests' `hfslab` | Rocky stays off the guests' segment; W0 checks the subnet |
| After the window | NIC, switch, nfs-utils, LAN pin, NM drop-in `90-hfs-nfs7-private.conf` kept (NM's removed default profile not restored); connection not autoconnect, table runtime only; byte copy kept | removing them costs another Rocky outage; W3's rollback and `lan-unpin` (also removes the drop-in) are ready. The driver's `rollback` then ends with 1 and names the manual command (Rocky stopped, or `rocky.conf` W0's): `nfs7-net.sh rollback --run RUN --pin-clear --conf-sha SHA --apply`, SHA = `conf_sha` in W0's `facts.json`. Reminder (like u35): when HomelabFS is done, remove the LAN pin and drop-in or keep them on purpose ([NFS7-r5-fixes](NFS7-r5-fixes.md)) |
| B1 LAN pin | W1 `.link` by MAC and connection bound by MAC; W1b reboot proof before the NIC; slot `0:5` function 1 | systemd renames the LAN NIC once slot 5 is multi-function |
| B2, B3, iormesh, tool mode | `HostKeyAlias=rocky`; replication per job, one named known error; foreign VMs STOP, never stopped; tools mode 100755 | [NFS7-lan-pin](NFS7-lan-pin.md) |
| rpcbind (R1) | W1 disables and stops the rpcbind nfs-utils pulls in (preset enables it); kept disabled | the client needs none (`vers=3`, fixed ports, `nolock`): [R1](NFS7-r2-fixes.md#r1-rpcbind) |
| Reboot | one clean Rocky stop/start (no PCI hot-plug), shared with phase B; no kernel or GRUB change | "no reboot unless shown to be needed" |
| f3 filter | no pf change; the server in a jail, so pf never sees the traffic; the daemon's own source checks and Rocky's `out` chain filter | pf.conf is production configuration of four hosts ([NFS7-r8-jail](NFS7-r8-jail.md)) |
| Rocky filter | own nftables table at priority -300, runtime only | final drop before k3s rules |
| Port, volume | `32049`; 64 MiB per volume under `/var/tmp/hfs-nfs7-<run>/`, synthetic data | NFS5 rule, `nfsbudget` default; no new dataset |
| Lifetimes | fresh per sub-step, < 400 mutations (W8-b: 577, see W8) | margin to NFS11-F1 (fixed by `m55`) |
| W5 | `hfs-test0` alone, Rocky stopped; a failure stops W6-W8 | memory; FreeBSD `FIONWRITE` |
| Hard mounts | 865's fail-for-good, refuse-all and drill hold; progress = completed operations or non-JUKEBOX replies; caps per step | §5 |
| Workload user | root inside the namespace | volume root 0700 (NFS5 gap); permissions are G2 (`b55`) |
| Watchdog | 120 s (SQLite 300 s), grace 10 s: 665's values; dead-man 120 s: new here | |
| Memory | "available" counts ARC above `c_min`; Rocky start needs 13 GiB, enforced by `nfs7-window.sh` | §2 |

## 10. Open questions (each with the default taken)

1. **865's scope:** settled; 865 has the drill hold and the precedence (§4).
2. **f3 pf:** settled in fill r8: no change, not even an anchor; the jail (§9).
3. **k3s on Rocky, keeping NIC and switch, forced unmount, two hosts:**
   the table covers pods either way; kept; never pre-authorized (R2); two
   caches on one host, marked in `summary.json`.
