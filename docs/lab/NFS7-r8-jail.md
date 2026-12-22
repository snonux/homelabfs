# NFS7 fill r8: the server in a jail on f3 (blocker B3)

> **Summary (not normative; the text below decides).** What: why the
> disposable `homelabfs nfs-serve` runs in a VNET jail on f3, how
> `tools/lab/nfs7-jail.sh` makes, proves and removes it, and which FreeBSD
> behaviour is only assumed until the lab shows it. When: before changing or
> reviewing `nfs7-jail.sh`, `nfs7-serve.sh` or steps W0, W1a, W3 and W9 of the
> [window plan](NFS7-window-plan.md).
> Sections: the fault; the setup; the jail's root; isolation; W0 facts; the
> self-test; where the step sits; the server tools in the jail; end state,
> rollback, undo-w3; what is assumed; decisions.

Status: written and tested against models only. Nothing here has run on f3.

## The fault

f3's pf has `block drop in log all`, passes only on `re0`, `vm-public`,
`tap` and `wg0`, and skips only `lo0`. Everything Rocky sends to
172.31.254.1 on bridge `vm-hfsnfs` was dropped. `/etc/pf.conf` is production
configuration of four hosts: it is not changed, reloaded or given an anchor.

## The setup

```text
Rocky enp0s5f1 .2 -- tap --+
                           +-- bridge vm-hfsnfs (no address on f3)
f3: hfsnfs7h -- epair -----+
        |
jail hfsnfs7: hfsnfs7j 172.31.254.1/24, homelabfs nfs-serve :32049
```

pf filters what enters f3's own IP stack. A frame that is only bridged is
not shown to it: `bridge_pfil()` in `sys/net/if_bridge.c` (releng/15.1)
returns at once while `net.link.bridge.pfil_member`, `pfil_bridge` and `ipfw`
are 0, which W0 reads and `verify` reads again. No sysctl is set.

- `nfs7-net.sh switch-apply` makes the switch without an address.
- `nfs7-jail.sh apply` loads `if_epair` if needed, makes one epair, renames
  its ends, switches transmit checksum offload off (epair(4); a frame with an
  unfinished checksum must not reach Rocky's tap), joins `hfsnfs7h` to the
  bridge and gives the jail `hfsnfs7j`, MAC `58:9c:fc:0a:55:01`. There is no
  jail.conf and nothing under `/etc`.
- A jail or interface with one of these names that the run's journal does
  not name is refused and left alone. No other bridge or interface is touched.
- Journal: `/var/tmp/hfs-nfs7-keep/<run>/jail.journal`. An `apply` cut short
  after any command can be resumed or rolled back, with one exception: if
  `ifconfig epair create` itself was cut, its name is unknown, so the tool
  stops and names what it sees; a person destroys the right one.

## The jail's root

`path=/var/tmp/hfs-nfs7-<run>`, the run's own directory: the narrowest path
that works. homelabfs is a static binary and needs no `/dev`, `/etc` or
library (shown with chroot on Linux). One relative link in the root,
`var/tmp/hfs-nfs7-<run> -> ../..`, makes the host's path of the binary and of
`--config` valid inside too, so f3's `ps` shows the path the pid checks look
for. homelabfs refuses links in the config's directories, so those are
written as the jail sees them (`/w6/control`).

Root in the jail can read and write the run directory and nothing else of
f3: no other path, no device node, no mounts, no child jails
(`children.max=0`). That includes the staged `bin/nfs7-serve.sh`, which f3's
dead-man runs as root outside the jail. A hostile daemon could therefore
change what f3's root runs. This is accepted: the daemon is our reviewed
binary, it ran as root on f3 without any jail before, and the jail is here
for the network, not as a security boundary. Jail escape is out of scope.

The tester jail has `path=/`: it runs only f3's own `ping` and `nc`, as fixed
commands, for seconds.

## Isolation

- **From the LAN or wg0:** f3 has no 172.31.254.x address and no route to it,
  and forwarding is 0. The weak host model, by which f3 would have accepted a
  LAN packet for its own 172.31.254.1, no longer applies.
- **From the jail:** its stack has only `lo0`, `hfsnfs7j` and pf's idle
  `pflog0` (below), with no default route. It reaches Rocky's private address
  and nothing else.
- **To f3 itself:** a frame sent to the bridge's or `hfsnfs7h`'s MAC, and
  every broadcast, enters f3's stack, where pf drops it as before.
- **Other guests:** the bridge has no uplink; only Rocky's second NIC joins.
- **Who may call:** the daemon admits 172.31.254.2 from a reserved port only;
  Rocky's own nftables table limits what leaves Rocky (W5c).

### What the kernel puts into a new stack

Every `VNET_SYSINIT` in `sys/` of the 15.1-RELEASE source was listed and
checked against every interface cloner and every `if_attach()` in the network
code (blocker B4). Four create an interface in every new network stack; the
others attach a cloner with no first unit, or make none:

| Interface | Source | On f3 |
|---|---|---|
| `lo0` | `net/if_loop.c` | always (GENERIC) |
| `pflog0` | `netpfil/pf/if_pflog.c` | **yes**: pflog is loaded, f3 itself has `pflog0` (r7's W0) |
| `pfsync0` | `netpfil/pf/if_pfsync.c` | no: own module, f3's list has no `pfsync0` |
| `enc0` | `net/if_enc.c` | no: own module, not in GENERIC, f3's list has no `enc0` |

f3's own stack ran the same initialisers, so its list shows which are loaded.
`verify` accepts `pflog0` if it is there and refuses every other name.
`pflog0` is harmless: it logs for a pf enabled in the same stack, and a new
stack's pf is loaded but not enabled (`pfattach_vnet()`; only `DIOCSTART`
hooks it in).

No initialiser makes a process that belongs to the jail. pf adds an interrupt
thread "pf send" to f3's `intr` process for each stack (on f3: yes), pfsync the
same, `ip_mroute` a kernel task thread (neither is loaded). Kernel processes
have the credentials of process 0, so `ps -J` never shows them and `rollback`
does not trip over them. devd is told of interfaces in f3's own stack only.

## W0 facts

W0 stops unless its read of f3 shows: `kern.features.vimage` 1; `if_epair`
in `/boot/kernel` or loaded; `net.link.bridge.pfil_member`, `pfil_bridge` and
`ipfw` 0; no jail or interface named `hfsnfs7*` and no `epair*`; no
172.31.254.x address; no pf Ethernet rules (they do see bridged frames);
`ifconfig_DEFAULT` empty (devd would configure a new epair with it);
`freebsd-version -k` equal to `uname -r` (else `kldload` would take the
`if_epair.ko` of a kernel that is installed but not running). A line
that is missing or a read that failed stops it too. pf's state, anchors and
rules stay recorded; that they were read is checked, their content is not
judged.

## The self-test

`nfs7-jail.sh self-test --bin-sha SHA`, on f3, Rocky running. The staged
`nfs7-serve.sh` makes volume `selftest` and serves it in the jail, with the
real daemon. A second VNET jail `hfsnfs7t` on the same bridge takes Rocky's
private address and MAC (the server's ARP entry then stays right for Rocky):

1. `netstat -j` sees the listener, the way `nfs7-serve.sh` looks for it.
2. `ping` 172.31.254.1.
3. An NFSv3 NULL call from port 905 gets the exact 28-byte answer.
4. The same from port 40905 gets none, and `refused_connections` rises.
5. pf's IPv4 packet counters of bridge and epairs did not move.
6. Control: a broadcast ping raises pf's block counter, so step 5 can fail.

The tester is removed on a pass, a failure, a lost ssh or a signal, and the
server stopped after it. With ssh lost the output pipe is closed, so these
last lines go to `/var/tmp/hfs-nfs7-keep/<run>/self-test-end.log` and are
shown from there. After a `SIGKILL` of the script `rollback` does it.
The volume is removed on a pass and kept on a failure. If the tester cannot
be removed the step fails: Rocky must not get an address that is in use.

## Where the step sits

W1a, after W1 and before W1b, the first stop of Rocky. `vm switch create`
only makes a bridge and writes vm-bhyve's own configuration (vm-bhyve 1.7.5,
`lib/vm-switch-standard`); it needs no stopped VM. Only Rocky's own NIC keys
(W3) do. W1b refuses to run unless W1a passed. W3 and W5b run `verify` again,
W5b because Rocky's tap has then joined the bridge.

## The server tools in the jail

| Place in `nfs7-serve.sh` | Now |
|---|---|
| start, refuse-all, volume-init, node-init, nfs-status | through `jexec hfsnfs7`; refused if the jail is absent or has another root |
| port in use, port closed after a stop | `netstat -j hfsnfs7`; a failed read counts as in use (`sockstat` on f3 shows only f3's stack) |
| pid checks, `fail`, `hold`, `hung`, `stop` | unchanged: `jexec` keeps the pid, f3 sees and signals the process |
| status socket | in the volume's directory; read through `jexec` |
| dead-man | runs on f3; if the jail is gone it says so once in `watchdog.log` and keeps looking, and starts refuse-all once the jail is back |
| cleanup | waits up to 20 s for the dead-man, which else would loop without its volume |

## End state, rollback, undo-w3

W9 and every rollback remove the jail and epair before the switch, only
while the pin of section 5a is clear and no process runs in the jail. The end
state keeps the switch (without an address) and Rocky's NIC. A later run
makes its own jail. `if_epair` stays loaded until f3's next reboot: unloading
a VNET module on a production host risks a panic and gains nothing.

A failed jail rollback does not leave Rocky stopped. The driver notes it,
keeps the switch, has `nfs7-net.sh rollback --keep-switch` put `rocky.conf`
back to W0's bytes (which name no private switch), starts Rocky under the
usual memory rule and still ends with 1. A failed switch destroy is handled
the same way. Rocky stays stopped only if the pin holds, if `rocky.conf` is not
proven to be W0's, or if the memory rule refuses (it does while a server of
the run still lives). The next `rollback` removes the switch with Rocky
running, since `rocky.conf` is W0's; if NIC or switch stay, it says so, names
the manual command and ends with 1. `jail -R` is used, not `-r`: it reads no `/etc/jail.conf`.

`undo-w3` is unchanged, and refuses while an `hfsnfs7*` interface is on the
bridge. W0 of a later run accepts this run's `jail.journal` only if it ends
with the finished rollback.

## What is assumed

`tools/lab/nfs7_jailmodel.py` models f3's jails, epairs, bridge and pf for the
tests. No line of it is a recording. Each assumption has a check that stops
the window before Rocky does; `test_nfs7_jail.py` breaks the modelled ones one
by one and expects that. **All are unproven until W1a ran on f3.**

| Key | Assumed behaviour | Source | Lab check: the line that fails |
|---|---|---|---|
| `vimage` | GENERIC has VIMAGE and if_epair is a module | read on f3; sys/amd64/conf/GENERIC | nfs7-window.sh: "kern.features.vimage 1" |
| `bridge-pfil` | pf does not see bridged frames while pfil_member, pfil_bridge and ipfw are 0 | sys/net/if_bridge.c bridge_pfil(), if_bridge(4) | nfs7-jail.sh: "pf counted no IPv4 packet on" |
| `pf-counters` | pf counts a packet it blocks on the interface it came in on, In4/Block, and `pfctl -vv -s Interfaces` prints it | sbin/pfctl/pfctl_table.c print_iface(), sys/netpfil/pf/pf.c | nfs7-jail.sh: "control: a broadcast ping raises pf's block counter" |
| `bridge-broadcast` | a bridge hands a broadcast from a member to the host stack too | sys/net/if_bridge.c bridge_input() | nfs7-jail.sh: "control: a broadcast ping raises pf's block counter" |
| `epair-create` | `ifconfig epair create` prints epairNa; the ends can be renamed | epair(4), ifconfig(8) | nfs7-jail.sh: "not epairNa" |
| `epair-txcsum` | -txcsum -txcsum6 on one end holds for both ends | epair(4), sys/net/if_epair.c | nfs7-jail.sh: "has transmit checksum offload off" |
| `epair-vnet` | an end moved with `vnet JAIL` leaves f3 and keeps its name and MAC | ifconfig(8), sys/net/if.c if_vmove() | nfs7-jail.sh: "has its own network stack: lo0 and" |
| `jail-pflog` | a new stack gets `lo0` and, while pflog is loaded as on f3, `pflog0`; nothing else f3 has loaded makes one | sys/netpfil/pf/if_pflog.c vnet_pflog_init(), sys/net/if_loop.c vnet_loif_init(); r7's `f3.txt` | nfs7-jail.sh: "pf's own pflog0 aside" |
| `jail-R` | `jail -R` removes a jail by its name and reads no jail.conf | usr.sbin/jail/jail.c main(), state.c start_state(), jail(8) | nfs7-jail.sh: "is still there after $GONE_S s" |
| `epair-mac` | the MAC set before the move is there after it | share/examples/jails/jib | nfs7-jail.sh: "has MAC $JMAC" |
| `epair-destroy` | destroying one renamed end destroys both | epair(4), sys/net/if_clone.c if_clone_destroy() | nfs7-jail.sh: "is still there after $GONE_S s" |
| `ifconfig-j` | `ifconfig -j` needs no ifconfig in the jail | ifconfig(8), sbin/ifconfig/ifconfig.c | nfs7-jail.sh: "has $JADDR/24" |
| `jail-reserved-port` | root in a jail may bind a port below 1024 by default | jail(8) allow.reserved_ports, sys/kern/kern_jail.c | nfs7-jail.sh: "NULL call from port $RESERVED is answered" |
| `jail-root-link` | the relative link in the root resolves inside the jail | jail(8) path, symlink(7); shown with chroot on Linux | nfs7-jail.sh: "the daemon refused nothing so far" |
| `jexec-static` | the static homelabfs runs with no /dev, /etc or library in the root | shown with chroot on Linux | nfs7-serve.sh: "did not declare fail_for_good" |
| `jexec-pid` | jexec keeps the PID and the open files; f3 sees and signals the process | usr.sbin/jexec/jexec.c, ps(1) -J | nfs7-serve.sh: "exit status" |
| `netstat-j` | `netstat -j JAIL -an -p tcp` needs no file in the jail | netstat(1), usr.bin/netstat/main.c | nfs7-jail.sh: "netstat sees the daemon listen on port" |
| `ps-header` | `ps -J JAIL` prints its header and exits 1 when nothing runs there | bin/ps/ps.c | nfs7-jail.sh: "cannot read the processes of jail" |
| `nc-source` | nc -s and -p bind the source address and port; without an answer nc ends | nc(1) | nfs7-jail.sh: "NULL call from port $UNRESERVED gets no answer" |

Read from source and checked by W0 or by a later step only: `vm switch create`
without `-a` leaves the bridge without an address and `vm switch list` prints
`-` for it (`switch-apply`, W0); devd leaves a new epair alone when rc.conf
does not name it (`verify`: no IPv4 address); `pfctl -s ethernet` lists
Ethernet rules (W0); `freebsd-version -k` prints the installed kernel in the
form of `uname -r` (W0: another form stops it). Not covered by W1a at all: real NFS traffic between
Rocky's virtio NIC and the epair. W5c's ping and W6.1-W6.2 are the first to
show it, and they come after Rocky's stop.

## Decisions

Taken without asking (standing approval, safest default):

- `selftest` uses the real daemon rather than refuse-all: only it counts a
  refused connection.
- W6.3's limits allow 2 s per ssh call (`HFS_NFS7_SSH_S`): the watchdog's
  `fail` at most 140 s after the hold, the writer's EIO at most 147 s, the cap
  150 s. Only the watchdog's own `fail` passes, never the cap.
- `--pf-anchor` is gone from `nfs7-net.sh`: no path to a pf change is left.
- An existing `epair*` on f3 stops W0, although it would be someone else's
  and harmless: f3 has none today, so one is a surprise worth a look.
