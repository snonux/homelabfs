# REPORT a55: fill r8 preparation (worker report, drop at merge)

> **What:** the cloud worker's summary for task a55, fill r8: B3 solved with a
> VNET jail on f3. **When:** at the review and merge of the branch.
> **Sections:** result, changes, proof, decisions, open, unproven behaviour.

Branch `claude/homelab-fs-cloud-worker-7bueds`, code commit `0f66f84`, this
report in the commit after it. `uname -n`: `vm`.

**Result:** all seven card items are done, in one change, no slices left.
Nothing ran on the lab; no plan.json, evidence or fill was made. Rocky is not
stopped before the new step W1a has shown the path works on f3.

## What changed

- **`nfs7-jail.sh` (new):** `dry-run`, `apply`, `verify`, `self-test`,
  `rollback`, `status`. Jail `hfsnfs7` holds 172.31.254.1 on an epair that is
  a member of `vm-hfsnfs`. Runtime only: nothing in `/etc`, no pf command
  that changes anything, no sysctl set. Foreign names are refused.
- **`nfs7-net.sh`:** the switch has no address; the pf anchor code is gone.
- **`nfs7-serve.sh`:** the daemon runs through `jexec`; the port check is
  `netstat -j` and fails closed; the dead-man reports a jail that is gone;
  `cleanup` waits for the dead-man.
- **`nfs7-window.sh`:** new step W1a between W1 and W1b (switch, stage, jail,
  self-test); W1b needs it; W3 and W5b verify the jail again; W0 evaluates the
  jail facts; jail rollback before the switch in every rollback and in W9.
- **N1 to N3:** the tests asked for, W6.3's limits for 2 s per ssh call
  (`fail` 140 s, EIO 147 s, cap 150 s), the renamed test.
- **Docs:** new `docs/lab/NFS7-r8-jail.md`; plan sections 2, 4, 5, 5a, 6, 9
  and 10; Index; Test-automation.
- **Unrecorded list:** 511 to 521. The 10 new entries are `nfs7-jail.sh`'s
  only, allowed by name and number in `test_the_list_only_shrinks`; all others
  still count against main's 511.

## Proof

Whole `tools/lab` suite, 63 units in 4 parallel shards
(`python3 -m unittest FILE`, `test_nfs7_jail` one test at a time):

```text
63 of 63 rc=0, 1134 tests, 29 skipped
```

SIGINT was set to its default (`env --default-signal=INT`): before this
change, with it ignored by my runner, four lock-probe files failed here, and
`test_nfs_scripts` failed until `iproute2` was installed in the container.

Docs: `check_readme_size`, `check_doc_size --base origin/main`,
`doc_index check`, `check_links` (4 touched files) OK; `tools/docs` unittest
62 OK. `shellcheck -e SC2015` clean for the four changed scripts.

Red first, the new tests on the old scripts (640025d):

```text
W1a       FAILED (failures=4)  REFUSED unknown step W1a
W6Checks  FAILED (failures=1)  cap=140 / W6.3: fail came 140 s after the hold
Preflight FAILED               each false jail fact: 'rc=1' not found in 'rc=0'
Gate      FAILED (failures=1)  REFUSED unknown step W1a
```

Each guard removed on its own, in a copy; every one made a test fail: W6.1's
f3 count; W6.3's limit (removed, and put back to 135 s); the fail-only rule;
`uniq`; the read of pf's rules; W0's jail facts; W1b needs W1a; W5b's verify; a
switch with an address; the probe sent from outside the tester jail; the trap
that removes the tester. W6.1's count and the fail-only rule were already in
the code; only their tests are new.

Not run: Go tests (no Go file changed); `split_doc.py verify` (needs history
this shallow clone lacks, fails the same on the base); the suite with
shellcheck on `PATH` (the lint tests then fail on SC2015 notes, on the base
too, with the version installed here).

## Decisions taken

1. **Jail root** = the run directory. Root in the jail can change that
   directory, including the staged `nfs7-serve.sh` that f3's dead-man runs as
   root. Accepted: the daemon ran as root on f3 before, and the jail is for the
   network, not a security boundary.
2. **Tester root** = `/`, for f3's own `ping` and `nc` only, for seconds. It
   uses Rocky's private MAC so that the server's ARP entry stays right.
3. **Self-test on the real daemon**, not refuse-all, on a disposable volume
   that is removed on a pass and kept on a failure.
4. **`if_epair` stays loaded** after the rollback until f3's next reboot:
   unloading a VNET module risks a panic on a production host.
5. **An `epair create` that was itself cut short** is not guessed at: the
   tool stops and names what it sees.
6. **W0 also stops** on any existing `epair*`, on pf Ethernet rules, and on a
   set `ifconfig_DEFAULT`.

## Open

- A review, then the fill (plan.json, W0) by someone with the lab.
- W1a does not cover NFS between Rocky's virtio NIC and the epair. W5c's
  ping and W6.1-W6.2 show it first, after Rocky's stop.

## FreeBSD behaviour that remains unproven

All from man pages or source (releng/15.1), none seen on f3. Each has a lab
check in W0 or W1a; sources and checks are in `docs/lab/NFS7-r8-jail.md`.

- `vimage`: GENERIC has VIMAGE and if_epair is a module.
- `bridge-pfil`: pf does not see bridged frames while pfil_member, pfil_bridge and ipfw are 0.
- `pf-counters`: pf counts a packet it blocks on the interface it came in on, In4/Block, and `pfctl -vv -s Interfaces` prints it.
- `bridge-broadcast`: a bridge hands a broadcast from a member to the host stack too.
- `epair-create`: `ifconfig epair create` prints epairNa; the ends can be renamed.
- `epair-txcsum`: -txcsum -txcsum6 on one end holds for both ends.
- `epair-vnet`: an end moved with `vnet JAIL` leaves f3 and keeps its name and MAC.
- `epair-mac`: the MAC set before the move is there after it.
- `epair-destroy`: destroying one renamed end destroys both.
- `ifconfig-j`: `ifconfig -j` needs no ifconfig in the jail.
- `jail-reserved-port`: root in a jail may bind a port below 1024 by default.
- `jail-root-link`: the relative link in the root resolves inside the jail.
- `jexec-static`: the static homelabfs runs with no /dev, /etc or library in the root.
- `jexec-pid`: jexec keeps the PID and the open files; f3 sees and signals the process.
- `netstat-j`: `netstat -j JAIL -an -p tcp` needs no file in the jail.
- `ps-header`: `ps -J JAIL` prints its header and exits 1 when nothing runs there.
- `nc-source`: nc -s and -p bind the source address and port; without an answer nc ends.
- `vm switch create` without `-a` gives a bridge without an address, and
  `vm switch list` prints `-` for it.
- devd leaves a new epair alone when rc.conf does not name it.
- `pfctl -s ethernet` lists Ethernet rules.
- Rocky's tap and the epair on one bridge pass real NFS traffic, checksums
  included (no check before W5c).
