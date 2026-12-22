# Review of a55 fill r8: the server in a jail

> **What:** independent review, report only, of the r8 tools and plan
> (`origin/a55-r8`, `0f66f848`). **When:** before r8 is merged or filled.
> **Sections:** Checks, BLOCKING, NON-BLOCKING, FreeBSD table, Verdict.

No lab host was contacted and no code was changed. "Source" means FreeBSD
`releng/15.1` from cgit.freebsd.org, or the vm-bhyve 1.7.5 package from
pkg.freebsd.org.

**Result: BLOCKED on one point (B4).** `pflog0` appears in every VNET jail on
f3, and `verify` accepts only `lo0` and the epair. So W1a cannot pass. It fails
safely: Rocky has not been stopped, and the rollback works. Otherwise the
design holds: I found no step that harms f3 or a running Rocky.

## Checks

| Check | Result |
|---|---|
| Whole `tools/lab` suite, 4 parallel shards, SIGINT default, `iproute2` installed | 71 units, all rc=0; 1134 tests, 29 skipped |
| `check_readme_size`, `check_doc_size --base origin/main`, `doc_index check`, `check_links --live` | OK on `0f66f848`. With this file added, `doc_index check` fails: it is not in the index |
| `tools/docs` unittest | 62 OK |
| `shellcheck` 0.9.0 on the six `nfs7-*.sh` | only SC2015 notes (info) |
| B4 reproduced: the model's `ifconfig -j JAIL -l` also prints `pflog0` | W1a STOPs, rollback rc 0 (below) |
| Guards removed one at a time, in copies | 28 removed, 25 caught by the tests I ran for them, 3 survived (N3, N8) |
| Own probe: self-test with its output pipe closed (a lost ssh) | tester and server gone |
| Own probe: the same with the volume lock held | tester gone, **server left** (N2) |
| Own probe: `nfs7-jail.sh rollback` fails after W4, Rocky stopped | rc 1, **Rocky not started** (N1) |

Not run: Go tests (no Go file changed), anything on a real FreeBSD.

This file is not in `docs/Index.md`: that needs an edit of
`tools/docs/doc_index.py`, and this review changes no code. Like the r7
review, drop it at the merge or add it to the index there.

## BLOCKING

### B4. W1a cannot pass: `pflog0` is in every VNET jail on f3

`verify` demands that the jail holds exactly `lo0` and `hfsnfs7j`
(`tools/lab/nfs7-jail.sh`, `only_ends`, compared with `"$2 lo0 "`).

In `sys/netpfil/pf/if_pflog.c`, `vnet_pflog_init` is a `VNET_SYSINIT`
(line 321). It calls `pflogattach(1)`, which creates unit 0. With pflog loaded,
**each new network stack therefore gets its own `pflog0`**. f3 has it loaded:
line 60 of `docs/lab/results/20261222-nfs7-r7/W0-preflight/f3.txt` is
`pflog0: flags=1000141<UP,RUNNING,PROMISC,LOWER_UP>`.

Steps:

1. W0 passes. It reads f3's interfaces but does not judge `pflog0`.
2. W1a: `switch-apply`, staging, then `nfs7-jail.sh apply --apply`.
3. `ifconfig -j hfsnfs7 -l` prints `lo0`, `pflog0` and `hfsnfs7j`.
4. `BAD: jail hfsnfs7 has its own network stack: lo0 and hfsnfs7j only`, then
   `FAIL the jail is not as planned`, and `RESULT STOP W1a`.

Every repeat ends the same way. The self-test, W3 and W5b call the same
`verify`. I got exactly this output from `test_nfs7_stepdry` after adding
`pflog0` to the model's jail list. The rollback then removed everything.

The fakes hid it: `nfs7_jailmodel.py` prints only `lo0` and the epair. Neither
the assumption table in `NFS7-r8-jail.md` nor the worker's report names pflog.

**How sure this is:** source plus f3's own record; not seen on f3 in a jail.

**To fix:** accept `pflog0` as well, and still refuse any other interface. Let
the model print it, with one test with and one without it, and add a row to
the assumption table. `pflog0` in the jail is harmless: pf is not enabled in a
new network stack. `if_enc.c` would do the same with `enc0`, but f3 has none.

## NON-BLOCKING

Worth fixing in the same round:

- **N1. A failed jail rollback leaves Rocky stopped.** `rollback_all` runs
  `jail_rollback || return 1` before `rocky_start`. If removing the *lab* jail
  fails between W2 and W5b (a lost ssh, an epair end that stays), the
  *production* VM stays down until someone acts. My probe shows no attempt to
  start it. I do not block on it: nothing runs in the jail in those steps, so I
  have no likely cause, and a repeated `rollback` resumes. Better: note the
  failure, keep the switch, start Rocky, and still end with rc 1. Rocky's NIC
  needs the switch only if `rocky.conf` still has the network1 keys.
- **N2. A lost ssh can leave the self-test's server running.** `self_end`
  ignores PIPE, and `nfs7-serve.sh stop` inherits that. If the dead-man holds
  the volume lock at that moment, `say "waiting for the lock..."` fails on the
  closed pipe and `set -e` ends the stop. The tester is gone by then, and
  `rollback` stops the server later. In the same case `result tester-remove`
  is missing from the journal although the tester is gone.
- **N3. No test covers a lost ssh.** With PIPE removed from the self-test's
  trap, the three self-test tests I ran for it still pass. The doc claims this case.
- **N4. W0 does not compare the installed with the running kernel.** `kldload
  if_epair` takes the module from `/boot/kernel`. After an update without a
  reboot, that is a newer build than the running kernel. Add
  `freebsd-version -k` equal to `uname -r` to the jail facts.
- **N5. `jail -r NAME` reads `/etc/jail.conf` if that file exists**
  (`usr.sbin/jail/jail.c`, the `JF_STOP` branch). `jail -R` does not. W0 does
  not record whether the file exists.
- **N6. A later W0 refuses f3's run directory once `watchdog.log` is in it.**
  `KEEP_PY` does not list the file, and every `fail` or `hold` in W6 writes it.
  Fails closed; older than r8.
- **N7. NFS between Rocky's virtio NIC and the epair is first seen in W5c and
  W6**, after two Rocky stops. The doc says so. I see no way to test it earlier
  without stopping Rocky.

- **N8. Two guards in `nfs7-serve.sh` can go without a failing test**
  (`test_nfs7_tools.Serve`). One is `cleanup`'s wait for the dead-man:
  `test_cleanup_waits_for_the_dead_man` passes without it, probably because the
  dead-man has already ended when `cleanup` starts. The other is `launch`'s own
  check for the jail, which `jexec` backs up by failing without one.

### The five questions

1. **Harm to f3 or Rocky.** None found while Rocky runs. W1 changes packages
   and network configuration on the running Rocky, as in earlier fills; W1a
   changes nothing on Rocky, and W1b is the first stop. On f3 only the run's
   own new names are touched; foreign names are refused, and an interrupted `epair
   create` is reported, not guessed at. No pf, sysctl or `/etc` change in
   `nfs7-jail.sh`. The new epair makes devd run `/etc/pccard_ether`, as every
   new tap does; without `ifconfig_DEFAULT`, which W0 checks, it configures
   nothing. `vm switch create` writes vm-bhyve's own configuration, so the
   switch returns at boot; the plan says so. Rollback order is right (tester,
   jail, epair, then switch), apart from N1.
2. **FreeBSD behaviour.** One item is wrong (B4); see the table.
3. **The self-test** proves what it claims. pf's counters are read by
   interface, and the broadcast control shows that they can rise. The daemon
   counts a refusal before it closes the connection. The tester's removal is
   checked by name for jail and both ends. No stale entries remain: removing a
   bridge member flushes its addresses, and the server's ARP entry for .2
   already holds Rocky's MAC.
4. **The server in the jail.** `jexec` does not fork, so the PID, USR1, USR2,
   QUIT and the dead-man's checks work as before. `rm -rf` is limited to the
   volume (name checked by pattern) and its lock. The tools have no `kill -9`
   drill; the plan puts it out of scope (G3). G8's 30 s and W7's 10 s are not
   affected by `jexec`. A missing jail is reported once, and refuse-all starts
   when it is back (tested).
5. **Tests and limits.** 25 of 28 removed guards made a test fail, among them every
   guard on W0, W1a, W3, W5b, the pin, foreign names and W6.3. The other three
   are N3 and N8. The unrecorded list grows
   from 511 to 521: the 10 new entries are all `nfs7-jail.sh`'s, capped by name
   and number. W6.3's limits are right for ssh calls of up to 2 s:
   120 + 2 x (5 + 4) + 2 = 140; 140 + 2 + 5 = 147 (the check allows 1 s more);
   cap 140 + 10 = 150. Slower ssh gives a false STOP, not harm.

## FreeBSD table

"Seen" is the first step that would show an error. All of W0 and W1a come
before Rocky's first stop.

| Command or behaviour | Source | Verdict | Seen |
|---|---|---|---|
| Interfaces in a new VNET jail | `sys/netpfil/pf/if_pflog.c:321`, `sys/net/if_loop.c:154` | **WRONG** (B4) | W1a, which always stops |
| `kern.features.vimage`; VIMAGE in GENERIC | `sys/net/vnet.c:80`, `sys/amd64/conf/GENERIC:31` | right | W0 |
| `kldstat -q -m if_epair`, `kldload if_epair` | `sys/net/if_epair.c`, `sys/kern/kern_linker.c` | right (N4) | W1a |
| `ifconfig epair create` prints `epairNa`; `name` renames | `if_epair.c` `epair_clone_create`, `sys/net/if.c` | right | W1a |
| `-txcsum -txcsum6` holds for both ends | `if_epair.c:481-513` | right | W1a |
| Destroying one renamed end destroys both | `if_epair.c:862` | right | W1a |
| `vnet JAIL`, `-vnet JAIL`; MAC kept, address dropped | `sys/net/if.c` `if_vmove_loan`, `if_vmove_reclaim` | right | W1a |
| `ifconfig -j`, `-l`, `-g epair` | `sbin/ifconfig/ifconfig.c` `args_parse`, `main` | right | W1a |
| `inet6 ifdisabled -auto_linklocal` | `sbin/ifconfig/af_inet6.c:718-723` | right | W1a |
| `addm`, `deletem`; no delay without STP; address flush | `sys/net/if_bridge.c:1247` | right | W1a |
| Bridged frames skip pf while the three sysctls are 0 | `if_bridge.c:3963` | right | W0, W1a |
| `net.link.bridge.pfil_member`, `pfil_bridge`, `ipfw` | `if_bridge.c:467,485,782` | right | W0 |
| A broadcast also enters f3's stack | `if_bridge.c:2849` `bridge_input` | right | W1a (control) |
| A blocked packet counts on its interface | `sys/netpfil/pf/pf.c:10754` | right | W1a (control) |
| `pfctl -vv -s Interfaces` format | `sbin/pfctl/pfctl_table.c` | right | W1a |
| `pfctl -s ethernet`, `info`, `Anchors`, `rules` | `sbin/pfctl/pfctl.c` | right | W0 |
| `jail -c` with name, path, `vnet persist children.max=0` | `usr.sbin/jail/jail.c` | right | W1a |
| `jail -r NAME` | `usr.sbin/jail/jail.c` | right (N5) | W1a |
| Reserved ports allowed, raw sockets only with `allow.raw_sockets` | `sys/kern/kern_jail.c:255,4510,4531` | right | W1a |
| `jexec`: no fork; PID and open files kept | `usr.sbin/jexec/jexec.c` | right | W1a |
| `jls -j NAME jid`, `path`; `jls name` | `usr.sbin/jls/jls.c` | right | W0, W1a |
| `netstat -j JAIL -an -p tcp` | `usr.bin/netstat/main.c:450`, `inet.c` | right | W1a |
| `ps -J JAIL`: header, exit 1 when empty | `bin/ps/ps.c` | right | W1a: with a process only; empty: first rollback |
| `nc -n -w 3 -s -p` ends without an answer | `contrib/netcat/netcat.c` | right | W1a |
| `ping -n -c -t`; broadcast from a raw socket | `sbin/ping/ping.c`, `sys/netinet/raw_ip.c:463` | right | W1a |
| `od -An -v -tx1` | `usr.bin/hexdump/odsyntax.c` | right | W1a |
| `daemon -f -r -p -P -o`; TERM passed on | `usr.sbin/daemon/daemon.c` | right | `-f -p`: W1a; `-r -P -o`: W6 |
| `sockstat -4l -p 32049` (W0 only) | `usr.bin/sockstat/main.c` | right | W0 (recorded) |
| `sysrc -n` of an unset name: stderr, empty stdout | `usr.sbin/sysrc/sysrc:874` | right | W0 |
| `stat -c` | runs on Rocky only (GNU); f3's tools use no `stat` | right | W6 |
| `vm switch create` without `-a`: bridge up, no address, `-` in the list | vm-bhyve `vm-switch-standard` | right | W1a |
| devd on a new epair | `sbin/devd/devd.conf`, `libexec/rc/pccard_ether`, `network.subr` | right | W0 |
| Static homelabfs without `/dev`, `/etc` | build uses `CGO_ENABLED=0`; config paths checked without links | only the lab | W1a |
| No address of f3 leaks: pf really idle for the epair | follows from the rows above | only the lab | W1a |
| virtio NIC to epair with real NFS | none | only the lab | W5c, after Rocky's stop (N7) |

## Verdict

**BLOCKED** on B4. Once `verify` accepts `pflog0`, with the model and tests
to match, a short second round on that change is enough. N1 should go into the
same change.
