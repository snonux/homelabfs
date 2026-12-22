# Review round 2 for a55 fill r8

> **What:** second independent review of fill r8, report only. **When:** before
> the merge and the fill. **Sections:** Checks, BLOCKING, Round 1 findings,
> The rollback, NON-BLOCKING, Model and fixtures, Verdict.

Reviewed: `origin/a55-r8` at `d59f8220`, the fix for round 1
(`REVIEW-a55-r8.md` on `a55-r8-review-1`). Only B4, N1 to N6, N8 and what the
fix changed. No lab host was contacted and no code was changed. "Source" is
the FreeBSD 15.1-RELEASE source set (`src.txz`, SHA-256 as in its MANIFEST).

**Verdict: PASS.** B4 is fixed, and I found nothing else in the source that
would make that check fail on f3. In every combination I ran, the driver
starts Rocky when `rocky.conf` is reported as W0's, and only then. Four notes
remain. P1 and P2 are small and worth fixing before the window.

## Checks

| Check | Result |
|---|---|
| Whole `tools/lab` suite, 4 shards, SIGINT default | 74 units, 1145 tests, 26 skipped; 72 units rc=0, 2 failed |
| The two failed units (`test_nfs7_rehearse`, `test_nfs7_tools`) | their lint tests failed on shellcheck's SC2015 note, because shellcheck is installed here; with `SHELLCHECK_OPTS='-e SC2015'` both units pass (31 and 80 tests) |
| `shellcheck` 0.9.0, the three changed scripts | SC2015 notes only (5) |
| `check_readme_size`, `check_doc_size --base origin/main`, `doc_index check`, `check_links --live`, `tools/docs` unittest (62) | OK, before this file was added |
| 20 guards of the fix removed one at a time | 17 caught, 3 survived (P4) |
| `rollback_all` and `conf_back`, text unchanged, against a stubbed f3 | 900 combinations, one deviation (P3) |
| Unrecorded list | only tool hashes changed; same entries |

This file is not in `docs/Index.md` (that needs an edit of `doc_index.py`), so
`doc_index check` fails with it. As in round 1: drop or index it at the merge.

## BLOCKING

None.

## Round 1 findings

| Finding | State |
|---|---|
| B4 `pflog0` | fixed |
| N1 Rocky left stopped | fixed; rests P1 to P3 |
| N2 lost ssh, server left | fixed; one narrow rest (below) |
| N3 no test for a lost ssh | fixed: removing PIPE from the trap now fails two tests |
| N4 installed and running kernel | fixed |
| N5 `jail -R` | fixed |
| N6 `watchdog.log` | fixed, with `self-test-end.log` |
| N8 two untested guards | fixed: both removals now fail a test |

### B4: can the check fail again on f3?

I see no reason in the source. I listed every `VNET_SYSINIT` in `sys/`, every
`if_clone_simple()` with its number of first units, and every
`ifc_create_ifp()`. Only four put an interface into a new network stack:

- `lo0` (`net/if_loop.c:152`), always.
- `pflog0` (`netpfil/pf/if_pflog.c:118`), loaded on f3.
- `pfsync0` (`netpfil/pf/if_pfsync.c:3344`, the only cloner with a first unit).
- `enc0` (`net/if_enc.c:387`).

f3's own stack ran the same initialisers, and its list has no `pfsync0` or
`enc0`. wg, tuntap, bridge, vlan, gif, epair, ipfw and carp add none. The
table in `NFS7-r8-jail.md` is right. If someone loads pfsync or enc before the
window, W1a stops, before Rocky does.

- `ifconfig -l` separates names by single spaces and leaves none at the end
  (`sbin/ifconfig/ifconfig_netlink.c:480-490`), so no empty name can appear.
- A failed or empty `ifconfig` gives an empty list, which is BAD. A list of
  `pflog0` alone is BAD too.
- `only_ends` is used for the server's jail only. The self-test's tester jail
  gets no such check. It needs none: a `pflog0` there changes nothing.

### jail -R, kernel check, self_end

- **`jail -R NAME`:** with `Rflag` set, `jail.c` skips `load_config`. Right.
- **`freebsd-version -k`** reads the version from the installed kernel file,
  and `uname -r` gives `kern.osrelease`. Both have the form `15.1-RELEASE-p2`.
  A failed or empty read stops W0. Right.
- **`true >>"$end" || end=/dev/null`:** in FreeBSD's sh `true` is not a special
  builtin (`bin/sh/builtins.def`), so a failed open does not end the shell.
- **Probes of `self_end`**, each with ssh lost:

| Case | Tester | Server |
|---|---|---|
| keep directory missing | gone | stopped |
| log cannot be opened | gone | stopped |
| keep directory on a full disk | gone | stopped |
| full disk, and the volume lock held | gone | **left**; a later `rollback` stopped it |

The last case needs three faults at once, with Rocky running. I would leave it.

## The rollback, combination by combination

Jail rollback, W3 rollback and `--keep-switch` each ok, failed (rc 1, 2, 255)
or pinned (3); also "conf restored, but the switch stays"; Rocky stopped or
running; W1a and W3 journaled or not.

| Rocky | Outcome | Result |
|---|---|---|
| stopped | jail and W3 rollback ok | switch gone, Rocky starts, rc 0 |
| stopped | jail fails, or only the switch stays | `rocky.conf` back, switch stays, Rocky starts, rc 1 |
| stopped | `rocky.conf` not proven | Rocky stays stopped, rc 1 |
| stopped | pinned at any of the three | nothing more is removed or started, rc 3 |
| running | jail fails | switch and NIC stay, rc 1 |
| running, W3 journaled | jail ok | W3 skipped as before, rc 0 (P2) |

**Can Rocky start with the switch left behind?** Yes. W0's `rocky.conf` names
only the switch `public`, and the memory rule looks at VMs, daemons and swap.
That rule refuses while a run's daemon lives, but no daemon runs between W2
and W5b.

**Can the next W0 cope?** It stops, correctly: `switch-apply not undone`. How to
clear it is P2.

## NON-BLOCKING

- **P1. `nfs7-net.sh` judges `rocky.conf` by the byte copy, not by itself.**
  Two cases, both reproduced with the fakes. Both need something else to go
  wrong first, so I do not block on them:
  - The copy is missing although W3 added the NIC (someone removed the keep
    directory). `rollback` prints "rocky.conf was not changed by this run",
    destroys the switch and exits 0. The driver then starts Rocky on a
    `rocky.conf` that still has the `network1` keys.
  - W3's `cp` failed and left an empty copy. `rocky.conf` is still W0's, but
    `rollback` and `--keep-switch` both exit 1, and Rocky stays stopped.

  One change fixes both: when `--conf-sha` is given, compare `rocky.conf` with
  it first. Equal: done. No copy and not equal: FAIL.
- **P2. After a failed jail rollback in W3 to W5, the driver cannot remove the
  switch, and reports success.** Steps: jail rollback fails, Rocky is started,
  rc 1. The cause is fixed and `rollback --apply` runs again. The jail goes, but
  W3 is journaled and Rocky runs, so the driver prints "W3 rollback skipped:
  Rocky runs; NIC and switch stay" and exits 0. There is no NIC any more, and
  the switch is still there. The next W0 refuses the run, and `undo-w3` refuses
  too, because it expects two network cards.
  By hand it works with Rocky running, since `rocky.conf` already equals the
  copy: `nfs7-net.sh rollback --run RUN --pin-clear --conf-sha SHA --apply`
  (tried with the fakes). Let the driver do that when `rocky.conf` is W0's, or
  at least put the command into the message and the plan.
- **P3. One pin is reported as an ordinary failure.** With Rocky running and W3
  not journaled, `net_rollback || return 1` turns exit 3 into 1 and does not
  call `mark_pinned`. Nothing is removed. The pin would have to appear in the
  seconds after two earlier checks, and before W6 there is no mount.
- **P4. Three guards can go without a failing test:** the two exit-3 branches in
  `conf_back`, and PIPE in `self_end`'s ignore list. My 900 combinations cover
  the first two. The third hardly matters now that the lines go to a file.

## Model and fixtures

The changes follow the source; they were not made to get a test green. The
model puts `lo0` and `pflog0` into every new stack by default, as f3 should.
The tests also cover a host without pflog and five wrong lists, among them
`enc0`, `pfsync0` and a second pflog. `jail -r` now fails in the model.
The kernel fixture takes its value from f3's recorded `uname`; that
`freebsd-version -k` prints the same is marked ASSUMED, and W0 shows it. All of
this stays unproven until W1a has run on f3.

## Verdict

**PASS.** W0 and W1a may be filled and run. I recommend P1 and P2 before W1b.
