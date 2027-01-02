# Runbook 05: the filter rules on the real WireGuard mesh

> **What:** the lab step of `o15`: pf rules that keep replication inside `wg0` on each storage host, loaded with a way back that
> comes by itself, and the two daemon keys behind them.
> **When:** once before the first replication between real hosts, and again when the mesh or `/etc/pf.conf` changes; for an agent that has only this repository.
> **Sections:** State; What it shows; What you need; Never; 1, the suite in VMs; 2, look only; 3, write the rules; 4, load with a timed way back;
> 5, check; 6, keep; 7, the daemon's keys; The way back; Evidence and report; What was tried in a VM.
> This summary is not normative; the text below decides.

Read [01, before every run](01-before-every-run.md) first: access, the look that a host is free, the scrub of evidence, the report. It is not repeated here.
Why the rules are needed is in [Security suite](../Security-suite.md#what-the-hosts-have-to-do); the short form for Paul is in
[Deployment readiness](../../Deployment-readiness.md#1-before-replication-filter-rules-on-each-storage-host).

## State

**Nothing of this has run on a real host.** The block rules held on three FreeBSD VMs on 2026-12-29. On 2026-12-31 the steps 3 to 6 and the way back were tried on one FreeBSD 15.1 VM.
That found a gap in the older texts: **on a host whose pf rules keep state, as f3's do, the block rules alone do not stop an open connection.** Its state lets the packets
out by any card, before any rule is read. Step 3 has the lines that close it. On 2027-01-01 they held on three VMs with a real tunnel and real daemons, in both forms of step 3; the [end](#what-was-tried-in-a-vm) has what was seen.

## What it shows

- For `o15`: that the rules can stand on the real mesh beside everything else the hosts do, and that they are loaded, in the right order and survive a boot.
- It does **not** show that they hold when the tunnel fails. That would mean to break the tunnel of a production host. The VMs show it instead.

## What you need

- **Paul's word for each host by name.** These are production hosts, and `/etc/pf.conf` is production configuration. Step 1 needs no word.
  Steps 2 and 3 need the host named by Paul: step 2 only reads, step 3 writes two files into `/root` and loads nothing. Steps 4 to 7 change a host: Paul does them, or an agent to whom Paul has said "load the rules on HOST". The standing approval in [AGENTS.md](../../../AGENTS.md) does not cover it.
- **f3 stays closed** while it carries `r2`, for step 2 as well, until Paul has decided. f2 is out. One host after the other, never two at once.
- Root on the host by a way that does **not** go through `wg0`: its LAN address or a console. Check it with `echo $SSH_CONNECTION` in the login shell, **before** `doas` or `su`, which clear it: four fields must appear (empty is no pass), and the third, the host's own address, must not be a tunnel address.
  A second login open beside it, and Paul reachable.
- `TUNNEL4`, and `TUNNEL6` if `wg0` has IPv6: the one network that holds the tunnel addresses of **all** nodes. **It is not the mask that `ifconfig wg0` shows:** on f3 that is a `/32`, the host's own address,
  and with it the rules of step 3 would match no peer and close nothing. Read the peers' addresses in step 2, and let Paul confirm the network and which peer is a storage node.

## Never

- Never take `wg0` down, destroy it or move a route on a production host, also not for a moment to try the rules. Use `tools/cloud/security-suite.sh`.
- Never run `wg show wg0 dump`, `wg showconf` or `cat` on a WireGuard configuration: they print private keys. `wg show wg0` alone hides them, but its public keys and endpoints stay out of the repository.
- Never `pfctl -F all` or `pfctl -d` on a host whose pf was on: the first drops everybody's connections and rules, the second its whole protection.
- Never write `/etc/pf.conf` before step 6. Until then a boot brings the old rules back.
- Never load without the timed way back running.

## 1. The suite in VMs, on the same commit

```sh
tools/cloud/security-suite.sh          # about 90 minutes without KVM; exit 0, all 10 parts HELD (so seen in one run on 2027-01-02)
```

Another exit code is explained in [runbook 02](02-three-nodes.md#stage-1-the-suites-with-kvm). Do not go on to a host then.

## 2. Look only

On the host as root. It changes nothing. Keep the output outside the repository: it has the addresses of the whole site.

```sh
ifconfig wg0; ifconfig -l                            # the own tunnel address; the other cards
wg show wg0 allowed-ips                              # each storage peer: one address, /32 (and one /128). All of them lie in TUNNEL4, TUNNEL6
netstat -rn | grep -v wg0                            # no tunnel address goes by another card, but the host's own one by lo0
pfctl -s info | head -1; sysrc pf_enable             # "Status: Enabled ..." and "pf_enable: YES"
sysrc -n pf_rules                                    # /etc/pf.conf
pfctl -nf /etc/pf.conf; echo $?                      # 0: the file can be loaded
pfctl -nvf /etc/pf.conf; pfctl -sr; pfctl -sn        # the file says what is loaded, rule by rule (below)
pfctl -a '*' -sr; pfctl -a '*' -sn                   # the same with the rules inside of anchors
pfctl -v -s Interfaces                               # a card with "(skip)" is not filtered at all
sysctl net.inet.ip.forwarding; ifconfig -g bridge    # does it forward, and which bridges does it have
head -20 /etc/pf.conf                                # does a tool write this file?
```

| What you see | What to do |
|---|---|
| pf is off, or `pf_enable` is not `YES` | **Stop.** To switch pf on is a change of its own: it also cuts open connections that have no state. Tell Paul |
| `(skip)` beside a card other than `lo0` | The rules would not hold on that card. **Stop** and tell Paul |
| No `(skip)` beside `lo0` | The line `set skip on lo0` of step 3 is new for this host and lifts every rule on `lo0`. Tell Paul before you go on |
| `pf_rules` names another file, `/etc/pf.conf` cannot be loaded, or its rules are not those that are loaded. Compare only the rules: macros, `set` and `table` stand in the first output alone, and names `__automatic_...` differ each time | **Stop.** The way back of step 4 would load something that did not run before, or nothing. Tell Paul |
| `nat-to`, `rdr-to`, `binat-to`, `route-to` or `reply-to` in a rule, or `nat pass`, `rdr pass`, `binat pass`, that can touch a tunnel address | **Stop.** Such a rule goes past the lines of step 3 or sends by a card of its own choice |
| `net.inet.ip.forwarding` is 1 | A mesh peer that reaches the LAN through this host without NAT is cut by the rules, and a quiet one is not seen by the listening below. Ask Paul whether there is one |
| A NAT rule in `pfctl -sn` into `wg0` | **Stop.** Whoever is behind it is this node for the others |
| A peer that is a storage node has a network instead of one address | **Stop.** The identity of a node rests on it |
| A bridge, a VM or a jail that has a tunnel address, or a route to one by another card | The rules would cut it. Find out what it is, and ask Paul |
| `/etc/pf.conf` is written by a tool | The rules have to go into that tool's source too, or its next run removes them. zrepl's configuration comes from [another repository](../../Lab-replication.md), so expect it here |

Then listen for one minute on each card but `wg0` and `lo0`, for traffic that the rules would cut:

```sh
timeout 60 tcpdump -p -n -c 20 -i CARD net TUNNEL4      # and once more with: net TUNNEL6
```

It must end with `0 packets captured`. Any packet there is either a use that the rules would break or a leak that exists already. **Stop** and find out which.

## 3. Write the rules, in a file beside the real one

```sh
cp -p /etc/pf.conf /root/pf.conf.before
cp -p /etc/pf.conf /root/pf.conf.hfs
pfctl -nf /root/pf.conf.before; echo $?              # 0: this file is the way back
```

Edit only `/root/pf.conf.hfs`. The lines go behind the tables, `set`, `nat` and `rdr` lines, and **before the first line `pass` or `block` with `quick` and before the first `anchor`**. `set skip on lo0` goes to the other `set` lines, if it is not there.
Leave the lines `inet6` out if `wg0` has no IPv6:

```
set skip on lo0
block drop quick on ! wg0 inet  from TUNNEL4 to any
block drop quick on ! wg0 inet  from any to TUNNEL4
block drop quick on ! wg0 inet6 from TUNNEL6 to any
block drop quick on ! wg0 inet6 from any to TUNNEL6
pass quick on wg0 inet  from TUNNEL4 to TUNNEL4 keep state (if-bound)
pass quick on wg0 inet6 from TUNNEL6 to TUNNEL6 keep state (if-bound)
```

**The two `pass` lines** bind the state of a connection to `wg0`. They are right only where the host lets everything in and out by `wg0` already, as f3 did (`pass in quick on wg0 all`, `pass out quick all`). On a host with narrower
rules for `wg0` they would open it: leave them out, and give each rule that passes traffic by `wg0`, in both directions, `keep state (if-bound)`, also where the words `keep state` are not written: pf adds them by itself. A rule without a card, such as `pass out quick all`,
needs a copy `on wg0` with `(if-bound)` before it.

```sh
diff /root/pf.conf.before /root/pf.conf.hfs          # only your lines
pfctl -nf /root/pf.conf.hfs; echo $?                 # 0, and no "syntax error". It loads nothing
```

Show Paul the `diff`. Go on only with the word for this host.

## 4. Load with a way back that comes by itself

The way back runs first. It waits ten minutes, then loads the old rules, unless a file says that all is well. It lives on when your login dies, and a boot brings the old rules back too.

```sh
cat > /root/pf-back.sh <<'S'
#!/bin/sh
sleep "$1"
[ -e /root/pf-keep ] && exit 0
if pfctl -f /root/pf.conf.before
then logger -t pf-back "the old pf rules are back"
else logger -t pf-back "THE OLD PF RULES DID NOT LOAD"
fi
S
rm -f /root/pf-keep
daemon -f -p /var/run/pf-back.pid sh /root/pf-back.sh 600
sleep 1; pgrep -F /var/run/pf-back.pid -lf sh        # must show "PID sh /root/pf-back.sh 600"; otherwise stop here
pfctl -f /root/pf.conf.hfs; echo $?                  # 0
```

An error of `pfctl -f` loads nothing: the old rules stay. Repair the file and begin again with step 3, after `pkill -F /var/run/pf-back.pid`.

## 5. Check, within the ten minutes

1. **A new login** from your workstation. The old one says nothing: its state lives on under the new rules. No new login: do nothing and wait; the old rules come back.
2. `pfctl -sr | head -8` shows your lines first among those with `quick`, and the `pass` lines end with `(if-bound)`.
3. `ping -c 3 PEER` to the tunnel address of each storage peer: no loss.
4. What the host does for others still works, by a **new** connection each. Ask Paul for the list. The mesh carries at least etcd or k3s traffic, NFS and zrepl on some hosts: look at each that this host has.
   `pfctl -s info` with a fast growing `state-mismatch` is a bad sign.
5. **New connections are bound to `wg0`.** `nc -z ADDRESS_OF_PEER PORT` to a port that is open there (22 often is), then at once `pfctl -ss | grep ADDRESS_OF_PEER`. The new line begins with `wg0`. If it begins with `all`,
   the state floats and the rules close nothing: a wrong `TUNNEL4`, or a rule that comes first. Let the way back run. Lines with `all` from before the load are the old connections.
   On a host with narrower rules look at an incoming connection too, one with `<-` that a peer opened after the load: it must begin with `wg0` as well.
6. `pfctl -vsr | grep -A1 '! wg0'`: `Evaluations` grows, `Packets` stays 0. Any packet was cut by your rules: find out what it was, with step 2's `tcpdump`, before you keep them.

All good: `touch /root/pf-keep`. The way back then ends by itself and changes nothing. Anything bad or unclear: let it run out, or load the old rules at once with `pfctl -f /root/pf.conf.before`.

A connection that was open **before** the load keeps its old state and is not bound to `wg0`. So the daemons of HomelabFS start after the load, or start again behind it, while the tunnel is whole.
If it was not, the system itself can still send the end of a connection that a daemon had: seen once, 3 packets without data, two minutes after the daemon had ended. Do not kill the states of other programs for it.
If `pfctl -ss` still shows lines that begin with `all` for the daemon's port after the daemon has ended, wait until they are gone before you start it. If they stay for an hour, ask Paul.

## 6. Keep

Not before the ten minutes are over and `pfctl -sr` still shows your lines:

```sh
cmp /etc/pf.conf /root/pf.conf.before && cp /root/pf.conf.hfs /etc/pf.conf
pfctl -nf /etc/pf.conf; echo $?; sysrc pf_enable     # 0 and YES
```

If `cmp` finds a difference, somebody changed the file meanwhile: **stop**, and begin again with step 3. If a tool writes the file, give Paul the lines for its source. Keep `/root/pf.conf.before`.
Look again after the host's next ordinary boot (`pfctl -sr | head -8`). Do not boot it for this.

Now the next host, from step 2.

## 7. The daemon's keys

They belong to the configuration of a daemon that replicates, so they wait until one is set up on this host. **No runbook sets one up on a production host**, and the distributed core stays off by default. Then:

```json
"all_origin_replication_interface": "wg0",
"all_origin_security_log": true
```

- The first is the [second line](../../Security.md#the-interface-of-the-replication) behind the filter. The daemon refuses to start unless `wg0` is up and has the replication address of the node, and it ends connections whose way leaves `wg0`.
  It replaces no rule: up to a tenth of a second can leave in clear before it notices.
- The second writes [what the node refused](../../Security.md#security-events-em22). In a quiet week it writes nothing. `transport-handshake-refused` after a restart is normal until the next authority.
- Good is: the daemon starts, gets READY, and its log has no line about the way of the replication.

## The way back

At any time later, with the same care, since this changes the filter too. Stop the daemons of HomelabFS on this host first: without the rules replication can leave in clear.

```sh
[ -e /root/pf.conf.original ] || cp -p /root/pf.conf.before /root/pf.conf.original      # the file from before all this stays
cp -p /etc/pf.conf /root/pf.conf.before      # the present rules: what the timer brings back
cp -p /etc/pf.conf /root/pf.conf.hfs         # take the lines out of THIS file; step 6 copies it
pfctl -nf /root/pf.conf.before; echo $?      # 0
pfctl -nf /root/pf.conf.hfs; echo $?         # 0
```

Then steps 4, 5 and 6 as they stand. In steps 5 and 6 your lines are now **gone**, and points 5 and 6 of step 5 do not apply. `pfctl -f` keeps the states, so nobody loses a connection by it.

## Evidence and report

- Into the repository: for each host, by its short name, the date, the commit of the suite, each check of step 5 with yes or no, and the rules with `TUNNEL4` and `TUNNEL6` as words. **No** output of step 2, no address, no public key.
- `docs/todo-notes/o15.md`: one dated line with the hosts that have the rules, and those that do not. `TODO.md`, `o15`: the lab step is done only when **every** storage host has them.
- If a rule had to differ on a host, change [Deployment readiness](../../Deployment-readiness.md#1-before-replication-filter-rules-on-each-storage-host) too.

## What was tried in a VM

On 2026-12-31, one FreeBSD 15.1 VM, emulated: a card named `wg0` and a second card, each a wire to one jail, which had the peer's tunnel address. Not a real tunnel. A program wrote a line each half second over an open TCP
connection; then the route to the peer moved to the second card. Counted for 8 seconds there, packets with data in clear:

| Rules | In clear | Lines that arrived |
|---|---|---|
| None of these; f3's way of rules, which keep state | 15 | all |
| The block rules alone, and no rule that keeps state (as in the suite) | 0 | none after the move |
| **The block rules, and f3's way of rules behind them** | **15** | **all: the block rules did nothing** |
| The same with the `pass` line and `(if-bound)` | 0 | none after the move |
| The same with `set state-policy if-bound` for the whole host instead | 0 | none after the move |

With `wg0` down and only a default route it was the same: 8 packets left by the uplink with the third set, none with the fourth. A connection from before the load went on in clear under the fourth set too.
The timed way back brought a login back that a rule `block drop all` had cut, after its 40 seconds, and did nothing once `/root/pf-keep` was there. Over IPv6 the third and the fourth set gave the same, 15 and 0.

**On 2027-01-01 on three VMs** with a real WireGuard mesh, real daemons and f3's manner of rules, by the parts `stateful` and `stateful-six` of the
[security suite](../Security-suite.md#the-parts) (run `20270101-r5`, commit `ea26baa2`). Packets in clear at n1, IPv4 / IPv6:

| Rules | Routes moved under load | `wg0` of n1 destroyed |
|---|---|---|
| The block lines alone (the control) | 237 / 350 with data | 126 / 62, of them 26 / 25 with data |
| With the two `pass` lines | 0 / 0 | 0 / 0 |
| Without them, the host's own `wg0` rules bound, and a copy `on wg0` of `pass out quick all` | 0 / 0 | 0 / 0 |

In the second and third set the block rules had stopped 35 to 147 packets each time, the sessions came back with the tunnel, and every open connection was bound to `wg0`. The timed way back was not part of it.

Run `20270102-r1` gave the same for the second and third set, and watched the way back to the tunnel too: 0 everywhere, with no packet missed by tcpdump. The control leaked 275 / 322 packets with data with the routes moved, and 80 / 48 without data once `wg0` was gone.
