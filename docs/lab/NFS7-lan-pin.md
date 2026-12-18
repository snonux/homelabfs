# NFS7: Rocky's LAN name pin and the second NIC (W0 blockers B1-B3)

> **What:** the fix for the three blockers the NFS7 W0 fill found
> ([evidence](results/20261218-nfs7/README.md)): Rocky's LAN interface name
> pin before the second NIC (B1), the Rocky host key alias (B2), the
> per-job replication check (B3), and the orchestrator's conditions (console
> check, iormesh VMs, the lasting change on Rocky). **When:** with
> [the window plan](NFS7-window-plan.md) §6 W1, W1b, W3, W5b and §8, before
> a fresh W0 fill. **Sections:** B1 cause; the pin (W1); the proof (W1b);
> the slot model; failure path; end state and reminder; B2; B3; iormesh;
> tool mode. Not normative: the plan and the tools decide.

Task a55, 2026-12-18. Decisions follow Paul's standing rule (safest
sensible default) and are recorded in the plan's §9.

## B1 cause

vm-bhyve 1.7.5 puts every NIC of a VM in one PCI slot and counts the
function up: Rocky's `network0` is at `0:5:0`, so `network1` lands at
`0:5:1`, not at `0:6` (fbuf stays at `0:6:0`, the frozen 9p at `0:7:0`).
bhyve then marks slot 5 multi-function, and systemd's `net_id` names
function 0 `enp0s5f0`. Rocky's LAN connection is bound only by
`connection.interface-name=enp0s5` (no MAC), so after W5b Rocky would come
up without 10.20.0.123: no SSH, and W3's rollback would need a blind stop.

## The pin (W1, `nfs7-rocky.sh lan-pin`)

Before any NIC change, with Rocky running:

1. `/etc/systemd/network/10-hfs-lan.link` (mode 0644): `[Match]
   MACAddress=58:9c:fc:4c:38:84`, `[Link] Name=enp0s5`. Refused if another
   file is there or any `.link` file in `/etc`, `/run` or
   `/usr/lib/systemd/network` sorts before it.
2. The NetworkManager connection holding 10.20.0.123 on `enp0s5`: if it is
   bound by name only, `802-3-ethernet.mac-address` is set to the LAN MAC
   and `connection.interface-name` is cleared, so it follows the MAC
   whatever the name. The old values go to the journal (`intent lan-conn
   uuid=... if=... mac=none`). Already bound by this MAC: left as it is.
   Bound to another MAC, or a `match.interface-name`: refused.

Neither renames or reactivates anything until the next boot. The two
together mean the LAN keeps its address if either holds.

Rollback (`nfs7-rocky.sh lan-unpin`, recorded, not automatic): restore
the connection's `interface-name` and empty its MAC from the journal,
remove the `.link` file, then a clean Rocky reboot (`vms.sh stop-rocky`,
`start-rocky`). Refused while an interface with MAC `58:9c:fc:0a:55:02`
exists: without the pin systemd would rename the LAN NIC at the next boot.
Undo W3 first.

## The proof (W1b, before the NIC)

`nfs7-window.sh run --step W1b`: the read-only console check through f3
(below); W2's checks and a clean `vms.sh stop-rocky` (never forced);
`start-rocky` under §2's memory rule; SSH within 300 s; the W0 kernel; then
`nfs7-rocky.sh lan-check`: `enp0s5` carries the LAN MAC and 10.20.0.123,
udev's `ID_NET_LINK_FILE` is `/etc/systemd/network/10-hfs-lan.link`, the
connection is bound by MAC; `lsinitrd` lines naming `.link` or
`virtio_net` are recorded (an initramfs that names the NIC first would
show here). The driver refuses W2 until W1b passed and W5b until W1b's
outcome is `passed` in `state.json`.

W1b's dry run (review a55b round 1): the stop is only printed, so Rocky
still runs and the live snapshot still lists `rocky` under vmm. The dry run
therefore admits the start on a projection, `$E/W1b-admission-projected.txt`:
the live snapshot with `rocky` Stopped and its vmm context dropped, and
available memory = W0's recorded M0 (`W0-preflight/f3.txt`) + 12 GiB. Other
VMs, foreign VMs, daemons and swap are read live. Without a W0 record it
STOPs. Its messages say "Rocky is running and was not stopped", never
"stays stopped". The apply run admits on the live snapshot as before.

## The slot model (W0, W3, W5b)

`--expect-slot` is `SLOT:FUNCTION`; for Rocky it is `5:1`. `nfs7-net.sh`
derives network1 from network0 (same bus and slot, function + 1), refuses
a plan that disagrees, a bus:slot:function already used by Rocky's last
start, and any `-s` in `bhyve_options` on that slot. W5b reads the new
`bhyve devices:` line: `0:5:1` is `virtio-net`, no bus:slot:function
twice; then `lan-check --with-nic`: `enp0s5` still holds 10.20.0.123 and
an interface with MAC `58:9c:fc:0a:55:02` exists (`enp0s5f1` expected).

## Failure path

The console check runs read-only on f3 in W0 and again at the start of
W1b: the last `bhyve console:` line of `vm-bhyve.log`,
`ls -l /dev/nmdm-rocky.1B` (what `vm console rocky` opens), and the fbuf
VNC listener on 127.0.0.1:5900. W0 and W1b record that it was tried
(`$E/W1b-console.txt`, journal `console-check tried`) and STOP if the VNC
listener is not there: the nmdm console has no login on Rocky (r2, R2 in
[NFS7-r2-fixes](NFS7-r2-fixes.md)). Rocky's side records `/proc/cmdline`
and the getty units.

If Rocky runs but SSH fails after any step (three tries), the driver
writes `RESULT STOP <step> ROCKY-UNREACHABLE`, runs no rollback and never
stops Rocky. The operator follows the plan's §8 (B1 case).

## End state and reminder

The `.link` file and the MAC binding stay after the window with the NIC
and the switch (§9): removing them while `network1` exists would break
the LAN at the next boot. They are a lasting change on Rocky outside the
test's own files. **Reminder (like u35):** when HomelabFS is done, remove
them (W3 rollback at a planned Rocky stop, then `lan-unpin` and a clean
reboot) or keep them on purpose and record that.

## B2: Rocky host key

`docs/lab/rocky-known_hosts` pins `rocky,10.20.0.123`; the tools connect
to `root@rocky.lan`. Every Rocky ssh (`ROCKY` in `nfs7-window.sh`) now
carries `-o HostKeyAlias=rocky`, still with `StrictHostKeyChecking=yes`
and that file. Tested against a throwaway sshd: the pinned file (another
key) fails, a `rocky.lan`-only line fails, a `rocky` line passes.

## B3: replication check

`repl_done` reads the dump per job. `f3_to_f2_freebsd` must exist, its
replication `Status: done`, and no line in it may name an error, failure,
replication or planning. Other jobs must be free of errors, except one,
named exactly: job `local_zfs_snapshots`, `Status: ExecErr` with the only
failing row `zroot/ROOT/default ERROR:destroys failed`, each item
`zfs exited with error: exit status 1` with `cannot destroy
'zroot/ROOT/default@...': snapshot has dependent clones` (boot
environments). Any other error, in that job too, fails.

## iormesh VMs

`iom1`-`iom3` (2 GiB each) belong to the iormesh session: observed, never
touched. Any VM other than `rocky`, `freebsd` and `hfs-test0..2` that is
not `Stopped` STOPs W0 and every Rocky start admission; no tool stops one
(`vms.sh` stops only fixed names).

## Tool mode

The `nfs7-*.sh` files are executable in git (mode 100755); the plan runs
them as `tools/lab/nfs7-window.sh`. `bash tools/lab/...` still works.
