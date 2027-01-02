# Security suite on three VMs: SEC01, SEC03, SEC09, SEC10

What a real WireGuard mesh and a real encrypted ZFS dataset show about four rows of
[Security](../Security.md#security-integration-tests). Read it before you run or change
`tools/cloud/security-suite.sh`, or before you set up the mesh of the storage nodes.

**It is no lab run.** Three FreeBSD VMs of one machine, without KVM; the mesh, the outsider
and the backup are made by the suite. As in the [native suite](Native-suite.md), a part gets `HELD`,
`FAILED`, `INCONCLUSIVE` or `NOT RUN` (its section 5 says what they mean), and no row can pass:
the real mesh with its keys, routes and filter rules is not here.

## The answer, 2026-12-29 and 30

All ten parts held in one run, `20270102-r1` (87 minutes without KVM). The numbers below are of the first runs that held (`20261230-r6` for `interface-key`, `20270101-r5` for the two `stateful` parts, else `20261229-r10`), where the last one is not named. Each knock that reached the port
is in the security log of the node that refused it.

| Part | Verdict | Seen |
|---|---|---|
| `outsiders` | HELD | the port is open on the tunnel address alone; no outsider gets a session. TCP is refused from the LAN, the wire and the uplink; WireGuard drops a source that is not the sender's; the foreign WireGuard peer reaches the port and gets an EOF |
| `tunnel-loss` | HELD, with the filter below | sessions end, nothing in clear, no other address; they return when `wg0` does, also after it was destroyed. **Without the filter, n1 sends in clear through its default route** once `wg0` is gone: about 110 packets in 45 s, 26 of them with data in one run and none in two others |
| `routes-moved` | HELD, with the filter | sessions end, nothing in clear. **Without it both nodes go on in clear over the private wire** (50 to 90 packets with data at each) |
| `stateful`, `stateful-six` | HELD, with the filter below | beside rules that keep state the `block` lines **alone** let 237 (IPv6: 350) packets with data go in clear over the private wire, and 126 (62) through the default route once `wg0` was gone, 26 (25) with data (in the last run 275 and 322; 80 and 48, none with data). With the two `pass` lines, or with the host's own rules bound to `wg0`: none of any kind, in both cases. Sessions came back each time, and pf had bound every open connection to `wg0` |
| `interface-key` | HELD, **without the filter** | after a loss of `wg0` or a moved route no packet with data in clear later than 2 s. In the 2 s: none when idle; under load 4 packets with 2.5 KB, the last after 0.2 s (in run `20261230-r4` 9 and 4 packets at two nodes, 8.3 KB, 0.4 s). **The same load without the key: about 60 packets with data later than 2 s after `wg0` was gone, 460 to 660 at each node with the routes moved.** The log has each loss and return, all are READY again by themselves, and it is silent while all is well, over IPv4 and IPv6. A start without `wg0` is refused and leaves nothing |
| `locked-key` | HELD | the daemon refuses both starts and leaves nothing on the plain parent of the dataset. The wrong key opens nothing; with the right one all 9 journals come back byte-equal |
| `replay` | HELD | n0 refuses the lifetime of the snapshot from n1's own address, and takes the present one. The rolled back daemon gets no session, and neither n0 nor n1 is READY |
| `family-six` | HELD | the same rules over IPv6 |

A run earlier on the 29th had one fault, repaired since: a refused start left an empty `normal-journal` on the
plain parent, because it made the directory before it had read `node.json`.

**The key of the interface on FreeBSD** had only been compiled before. The runs before that one showed three faults, all repaired:

- A connection that the daemon drops ends with a reset, and FreeBSD fills that up with a segment of data that was not sent
  yet: in clear, over the default route. Now the daemon takes such a connection off the routes first. In IPv6 FreeBSD has no
  such option for TCP; there this segment can still leave.
- Many questions for a route at once lost their answers, and a healthy connection could have ended for it. Now one asks at a time.
- A start that was refused for its interface left a journal root and a lifetime. Now nothing is opened before that look.

**The security log** (`all_origin_security_log`, which this suite sets; [events](../Security.md#security-events-em22))
had no line but the wanted ones, in ordinary operation too: first starts, restarts of all with a new authority, and
the return of a lost tunnel. Only the rolled back daemon brought more: n2 wrote that it had refused what answered at n1's address.
So did a session that `interface-key` broke under load: one `transport-stream-denied` and one `authz-frame-denied` name the peer, which did nothing wrong.

## What the hosts have to do

**1. A filter that keeps the tunnel's addresses inside the tunnel.** The daemon binds to its tunnel
address and trusts the sender's address, because WireGuard has checked it. FreeBSD accepts a packet
for a local address on any card, and sends to a tunnel address by whatever route it has. So a wrong
route to a peer's tunnel address is enough: both nodes go on talking, in clear, and neither notices.
A tunnel that is destroyed is enough for one side: its open connections use the default route.
These rules close it (pf, with the suite's addresses; `wg0` is the tunnel):

```
set skip on lo0
block drop quick on ! wg0 inet  from 10.78.0.0/24 to any
block drop quick on ! wg0 inet  from any to 10.78.0.0/24
block drop quick on ! wg0 inet6 from fd78::/64 to any
block drop quick on ! wg0 inet6 from any to fd78::/64
pass quick on wg0 inet  from 10.78.0.0/24 to 10.78.0.0/24 keep state (if-bound)
pass quick on wg0 inet6 from fd78::/64 to fd78::/64 keep state (if-bound)
```

**The two `pass` lines are for a host whose rules keep state** (`pass` does so by default). pf looks for a state before it
reads a rule, and a state holds on every card, so there the `block` lines alone let an open connection go on in clear. The parts
`stateful` and `stateful-six` show both; the other parts have no rules but the `block` lines, so nothing keeps state there, and these are enough. The `pass` lines allow everything between tunnel
addresses on `wg0`; on a host with narrower rules leave them out and give each rule that passes
traffic by `wg0` `keep state (if-bound)`; one without a card (`pass out quick all`) needs such a copy `on wg0` before it. How to load all of it: [runbook 05](Runbooks/05-mesh.md).

The sysctl `net.inet.ip.rfc1122_strong_es=1` alone is not enough: no session came up over the wrong
route, but packets still went out in clear, in one run without data, in another (2027-01-01) 37 and 38 packets with data at the two nodes. Nothing in HomelabFS sets or checks these rules.

**The key is the second line behind them.** Set `all_origin_replication_interface` to `wg0` as well: where a rule
is missing or was flushed, it is a matter of moments, not of the time until somebody notices. It replaces no
filter: that one lets nothing out from the first packet on, and drops what comes in by another card.

**2. No NAT into the tunnel on a storage node.** What a node forwards with NAT has the node's own
address, so whoever is behind it is that node for the others. A forward without NAT is harmless:
WireGuard drops the foreign source.

**3. AllowedIPs of one address for each peer.** All of the above rests on it.

**4. An address in the tunnel is the identity.** Who sends from a node's tunnel address and knows its
node ID and present lifetime is that node; no secret of HomelabFS is asked for. The WireGuard key is the secret.

**5. A new authority lets a rolled back node in again.** Under the old authority it gets no session,
since each start is a new lifetime. Its log does not say that its state is an old one, and neither do
the others: who installs the next authority has to know. Until then the others refuse it, and their
security log says so as `transport-handshake-refused`.

## The parts

Three nodes with real daemons and etcd, on `10.78.0.1` to `.3` and `fd78::1` to `::3` in `wg0`; the
private wire below is the "LAN". The outsider is a jail on n2 with a network stack and a WireGuard key
of its own: n0 and n1 know it as the peer `10.78.0.9`, the cluster does not know it. A probe opens a TCP
connection from a chosen address and speaks the real handshake, with the claim to be a node of the
cluster. It says how TCP ended (`open`, `refused`, `silent`) and whether it got a session. Where TCP was open
and no session came, the part also needs the refusal in n0's security log, with the address and the right reason:
`transport-source-refused` for an address of no node, else `transport-handshake-refused`. A missing one is a fault.

| Part | Row | What is done | Its control |
|---|---|---|---|
| `mesh` | none | each node reaches each other one through `wg0`; etcd answers | |
| `outsiders` | SEC01, SEC10 | probes from the LAN, the wire, the uplink, IPv6 on an IPv4 cluster, a LAN source sent into the tunnel, the other WireGuard peer, a node's address borrowed by that peer, a forwarded source with and without NAT, and n2 as a second n1 in its present lifetime | the same probe from n2's address, as n2, gets a session |
| `tunnel-loss` | SEC03 | the daemons start while `wg0` of n1 is down; it comes up; it is destroyed and made again. tcpdump on both cards of n0 and n1. Then once without the filter | tcpdump sees a probe in clear |
| `routes-moved` | SEC03 | the routes between the nodes' tunnel addresses go over the private wire: with no filter, with `rfc1122_strong_es` alone, with the filter. A source that has n1's address | the run without the filter: tcpdump sees data |
| `stateful`, `stateful-six` | SEC03 | over IPv4, and over IPv6: f3's manner of rules, which keep state, behind the lines above: the `block` lines alone; with the two `pass` lines; without these on a host that lets only the daemon's port in by `wg0`, with its own rules bound to `wg0`. For each: the daemons start, the routes between n0 and n1 move while n1 sends n0 1000 frames, and come back; then `wg0` of n1 is destroyed and made again. pf says to which card it bound each open connection | the `block` lines alone: if nothing goes on in clear there, the part is `INCONCLUSIVE` |
| `interface-key` | SEC03 | the daemons have the key, and no filter is on. A start with `wg0` of n1 down, then without it; a healthy time; `wg0` of n1 destroyed and made again; the routes of `routes-moved` there and back; both once more while n1 sends 1000 frames to n0; a healthy time over IPv6 | tcpdump has to see probes without data on both cards at the end; the same under load without the key, by hand |
| `locked-key` | SEC09 | n0's control directory on an encrypted dataset; key unloaded: the daemon is started with its mountpoint there and without it. A raw send goes to n2, with a wrong key, then with the right one | the decrypted stream has the node ID in clear |
| `replay` | SEC10 | n1's state goes back to a snapshot of its lifetime before. A probe from its address claims that lifetime, then its daemon starts with the authority of that time | the same probe with the present lifetime gets a session; with a new authority all three deliver |
| `family-six` | SEC01, SEC10 | the cluster on the IPv6 addresses: the probes of `outsiders` that differ | as in `outsiders`, over IPv6 |

In `interface-key` each node's own packets are counted, by its own clock. One with data that leaves later than 2 s after the
change is a fault, and so is a reset with data at any time; what else left in the 2 s is a note with its number. Of n0 and
n1, who loses its way first ends their connections. The other one then has nothing to look at and logs nothing, unless it is the one that connects.

A line with `FINDING` in a verdict is a weakness of a host's setting that the part shows on purpose, or a line of a
security log in ordinary operation, where it ought to be quiet. It decides nothing.

## What is not shown

- **A probe from the machine of the VMs, or from the internet.** QEMU gives it no way to that port. The
  probe `uplink` asks at n0's own address there instead.
- **Client I/O** during a fault: no client writes. The frames are seeded, as in the native suite.
- **Data once `wg0` is gone, in the control of `stateful`.** An idle connection then sends in clear, with data only now and then. Each packet counts there.
- **n2 and the rolled back n1:** READY of n0 and n1 says that they have no session with each other. n2's
  READY does not depend on n1.
- **An attacker on the LAN who answers for n1's address too.** The probe with n1's address gets no answer,
  since n0's answer goes to the real n1. Without the filter, only that protects it.
- **The key of the interface when the way goes over IPv6.** Only a healthy time was run.
- **The key of a ZFS dataset at boot**, and the real backup.

## How to run it

```sh
tools/cloud/security-suite.sh                              # all parts, about 100 minutes
tools/cloud/security-suite.sh --parts outsiders,replay     # mesh runs always
```

It needs the VMs n0 to n2 of `tools/cloud/vm.sh` and makes them if they are not there. It shares its lock with
`native-suite.sh`. The evidence is in `~/hfs-vms/security-suite/`, with no key in it. Each run leaves its
dataset `hfsdata0/sec-DATE-rN` on every VM and undoes everything else. The VMs run on afterwards.

The VM's side is `tools/cloud/security-guest.sh`, the probe `internal/nativesuite/knock.go` (`hfs-native knock`), the judge
`internal/nativesuite/security.go` and `interfacekey.go`; `go test ./internal/nativesuite` tests both without a VM.
