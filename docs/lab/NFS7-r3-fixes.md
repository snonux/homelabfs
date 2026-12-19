# NFS7 window: fixes after window r3 (dry runs, W3's copy, W5b naming)

Part of the [window plan](NFS7-window-plan.md) (task a55). The plan is at
its line limit, so this page explains the round after
[window r3](results/20261218-nfs7-r3/README.md). In r3, W1-W3 passed and were
applied, then the window stopped at W4's dry run and was rolled back. Earlier
rounds: [NFS7-lan-pin](NFS7-lan-pin.md), [NFS7-r2-fixes](NFS7-r2-fixes.md).
The tools decide; this page says why.

## The dry-run rule: check only what exists before the apply

r3's W4 dry run printed the staging of homelabfs and then failed with
`FAIL …/bin/homelabfs missing (stage it first)`. The driver stages the
binary only with `--apply`, but `nfs7-serve.sh volume-init` checked the
staged file and its SHA-256 before it reached its own dry-run branch. So the
dry run could never pass on the real hosts. The rule now: **a dry run prints
each check on something that only an `--apply` of the same step makes, as
`+ check: … (made with --apply; checked then)`, and skips it. With
`--apply`, the check runs as before and fails closed.** Checks on state that
exists before the step still run in the dry run.

An audit of W4-W9 and the rollback found the same fault in these places:

| Step | Dry-run dependency on an apply | Now in a dry run |
|---|---|---|
| W4 | `volume-init`: staged `bin/homelabfs` and its SHA-256 (staged by `stage_f3` with `--apply`) | printed |
| W6, W7, W8 | `nfs7-client.sh ns-up`: Rocky's run directory and the staged `nfs7-client.py` with its SHA-256 (`stage_rocky`'s apply) | printed |
| W6, W7, W8 | `mount`, `refusal-probe`, `workload`, `umount`: the namespace holder (`ns-up --apply`) | the holder check is printed; whatever reads the namespace is skipped |
| W6.5 | `stop --g8`: the dead-man running (`start --apply`) | printed |
| W8 | `start` of a `w8-*` volume: its `config.json` (`volume-init --apply` in the same sub-step) | printed, with the binary check |

The binary that W4 staged exists before W6-W8, so their dry runs check it.
`volume-init` and `start` skip the binary check only while `bin/homelabfs`
is not staged yet (REVIEW-a55b round 6: a changed binary passed W8's dry run;
`test_nfs7_stepdry` now appends a line to it and requires
`bin/homelabfs does not match --bin-sha`).
| W5b | nothing failed, but the dry run did not say what it skips | prints the slot check, ssh wait, kernel, links and `lan-check --with-nic` |

These had no such dependency: W5 (`vms.sh --dry-run start-guest0` reads
VM states that exist before the step), W5c (`prep-net` needs the NIC that
W5b's apply made), W9 and the rollback (they stop, mark and clean what
earlier applies made, and print the changes).

**The fakes now keep the real state.** The window fake ssh used to answer
every serve and client call with exit 0, so no test saw r3's fault. In
"real" mode (`test_nfs7_stepdry.py`) the real `nfs7-serve.sh` and
`nfs7-client.sh` run in a fake f3 root and a fake Rocky root, and staging
writes into those roots, so a dry run sees only what earlier applies left.
The state before W4 is r3's: no run directory on f3 (`W3/state.txt`). W0-W5c
run with `--apply` through the real driver. The tools' own applies make the
state that W6, W7 and W8 leave: staging, `volume-init`, `start`, `stop` and
`mark`. The only exception is the namespace holder, which those steps end
with `ns-down`. Each step's dry run must pass, call only read-only commands
and leave both roots unchanged. The rollback's dry run is checked the same
way after W4, W5c and W8.

## W3 takes the second copy

The plan wants a second copy of `rocky.conf.before`, with its SHA-256, in
`$E/W3/`. In r3 the operator took it by hand. Now W3's apply takes it, after
`nic-apply`. It reads `f3:/var/tmp/hfs-nfs7-keep/<run>/rocky.conf.before`
with `doas -n cat`, which only reads. The copy's SHA-256 must be W0's
`conf_sha`, or W3 stops, keeps the read copy in a temporary file and rolls
back. An existing `W3/rocky.conf.before` is never overwritten: if it
differs, W3 stops. The dry run prints the copy. The fake answers with r3's
recorded copy, and only after W3's `nic-apply`.

## W5b: the LAN NIC is first named enp0s5f0, then renamed

Once slot 5 has two functions, Rocky's initramfs (only `99-default.link`)
names the LAN NIC `enp0s5f0`. Then the real root's udev renames it to
`enp0s5` by `10-hfs-lan.link`: Rocky has systemd 252, `Name=` and no
`NamePolicy=keep` (r3 `W1b.log`). `lan-check --with-nic` passes on that
sequence: 10.20.0.123 is on `enp0s5`, `ID_NET_LINK_FILE` is
`/etc/systemd/network/10-hfs-lan.link` (`ID_NET_NAME_PATH` is now
`enp0s5f0`), the connection is bound by MAC, and network1 is `enp0s5f1`.
It **fails closed** in each of these cases:

- the LAN NIC kept `enp0s5f0`, so 10.20.0.123 is not on `enp0s5`;
- another `.link` file named it;
- network1's MAC is on more than one interface, or on `enp0s5`. This check
  is new.

The tests use fixtures derived from recorded values
(`nfs7_fixtures.NOT_RECORDED`: `udevadm (W5b)`, `… (C, f0)`).

## B5 (fill r4): W0 and the keep directory

Fill r4's W0 [stopped](results/20261218-nfs7-r4/README.md) with `W0: an
hfs-nfs7-* directory exists that no record explains`. The run-dirs read
(`ls -d /var/tmp/hfs-nfs7-*`) found `/var/tmp/hfs-nfs7-keep`. Window r3
made that directory, and section 9 keeps it on purpose. It holds only
`nfs7-20261218-r3/` on f3 and on Rocky. Nothing was removed.

Now W0 reads two sections on both hosts. **`run dirs`** lists every
`hfs-nfs7-*` directory except the keep directory itself, and any entry stops
W0, on Rocky too. **`keep`** has one line per entry: `D` for a run's
directory, `F` for a plain file in one, `X` for anything else (a file at the
top, a symlink, a deeper directory), and `J` for each line of the run's
journal (`net.journal` on f3, `rocky.journal` on Rocky). W0 passes only if
every entry is a **finished earlier run**:

- **The name** matches `nfs7-YYYYMMDD-rN` and is not the current RUN.
- **The files** are only the ones that host's tools keep. On f3:
  `net.journal`, `rocky.conf.before` and its `.sha256`. On Rocky:
  `rocky.journal`, `dnf-assumeno.txt`, `10-hfs-lan.link` and `hfsnfs7.nft`.
- **The journal is finished.** Every `intent X` has a later `result X
  rc=0`, and no result has another rc. Each change is undone after its last
  apply:
  - on f3, `switch-apply` by `rollback-switch`, `nic-apply` by
    `rollback-conf`, and `pf-load` by `pf-flush`;
  - on Rocky, `prep-net-conn` by `rollback-conn` and `prep-net-nft` by
    `rollback-nft`.
  W1's `prep-packages`, `rpcbind-off`, `lan-link` and `lan-conn` count as
  finished, because section 9 keeps them.
- **The evidence.** A committed folder `docs/lab/results/*/` has a
  `plan.json` whose `run` is that name, beside a committed `state.json` with
  no `pinned` step. Default taken: `state.json` holds no run name (it maps
  steps to outcomes), so the run is named by the `plan.json` that the driver
  writes into the same folder.

Anything else stops W0 and prints why: a missing section, an unknown entry,
an unfinished journal, or a run without evidence. r4's real reads pass. The
test hosts use r4's `f3.txt` and `rocky.txt` plus keep sections built from
r4's recorded recheck. Rocky's `rocky.journal` content was not recorded, so
its lines are in `NOT_RECORDED`, taken from r3's `W1.log`.

**The keep directory is never cleaned by the tools.** W3's copy reads only
`keep/<RUN>/`, and `nfs7-net.sh` and `nfs7-rocky.sh` write only their own
run's subdirectory. No tool removes anything under it. `test_nfs7_keep.py`
checks this: with r3's keep in place, both tools' applies and rollbacks
(`switch-apply`, `nic-apply`, `rollback`; `prep-packages`, `prep-net`,
`rollback --packages`) leave it byte-identical. W9 removes only this run's
passed volumes on f3, and the keep directory stays for the operator.
