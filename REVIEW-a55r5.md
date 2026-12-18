```text
Review round 1 for task a55, fill r5 (a55-w0-fill-r5 at a6d87eca)
Base: origin/main 2a6c335d (merge base). One commit, evidence and docs only
  (results/20261218-nfs7-r5/*, one plan status line, one Index line, one
  doc_index.py entry). Reviewer: cloud, uname -n = vm; nothing run against
  the lab. No `ask` CLI or crap-check here (no code changed).

Checks run:
- Doc checks: check_readme_size OK (107 lines / 5462 B); check_doc_size OK
  (175 live docs; plan 600 lines / 39629 B, not over); check_links --live
  OK; doc_index.py check OK (182 lines, 18616 B); pytest tools/docs 62 passed.
- Tool hashes at a6d87eca (vms.sh, nfs7-net/rocky/serve/client/window.sh,
  nfs7-client.py) = artifacts.txt = plan.json; nfs7-window.sh c809851f (B5).
  sha256(plan.json) = plan.sha256 = eacae7a4…2adc.
- M0: (1886955+420558)*4096 + (5768437880-527494912) = 14692516216 B
  = 13.68 GiB; +12 GiB >= 13 GiB.
- W0: W0.log RESULT PASS W0, plus a pointer to W0-preflight/ (r3's N4 fixed);
  state.json W0 passed 19:40:28Z, nothing else recorded.
- B5 keep read (raw f3.txt 637-652, rocky.txt 389-): both "run dirs"
  sections empty; "keep" lists only D nfs7-20261218-r3.
  f3 net.journal: switch-apply, nic-copy, nic-apply, then rollback-conf
  and rollback-switch, all rc 0 (the UNDO map in KEEP_PY is satisfied).
  Rocky rocky.journal: prep-packages (83 -> 84), rpcbind-off, lan-link,
  lan-conn, all rc 0: W1 changes, which §9 keeps and have no UNDO entry.
  docs/lab/results/20261218-nfs7-r3/{plan.json (run r3), state.json} are
  committed on main; state.json has W0-W3 passed, nothing pinned. Accepted
  for the right reasons per keep_ok/KEEP_PY (empty-section fix B5; journal
  complete; committed evidence, no pinned step).
- Replication: repl-recheck.txt 19:40:47Z, push job done, Last Run
  21:33:21 EET = 19:33:21Z, all six filesystems DONE, repl_done rc 0.
- W1 dry run (W1.log, real gate W0 passed): rpm -q finds nfs-utils
  2.5.4-45.el9, "already installed; nothing to do"; .link already in
  place; connection 7e548eda already bound by MAC (if=none,
  mac=58:9c:fc:4c:38:84); no "+" command printed, nothing applied.
  r5-rechecks.txt: rpcbind.socket/.service and nfs-server disabled,
  0 listeners on 111, ID_NET_LINK_FILE = 10-hfs-lan.link, who empty.
  nfs7-rocky.sh prep_packages with --apply and nfs-utils present: journals
  "installed-before", then rpm -q, mount.nfs, needs-restarting -r,
  is-enabled, no_portmapper; no dnf and no rpcbind_off call, so the
  rpcbind step is idempotent (already off, not touched). Matches §6 W1
  for an already-applied W1.
- No key material in the evidence (grep). No test, golden, Takeover or
  wiring touched.

BLOCKING: none

NON-BLOCKING (fix in the README before W1 --apply if convenient; none of
them makes W1 unsafe or its evidence unverifiable):
N1. Hard rules missing from the README. It says what this fill did not
    touch but, unlike r3, does not restate the rules for the window: on
    any STOP `$W rollback $A` (dry run, then --apply); never a forced
    stop or force-kill of Rocky; never `umount -f`; never the three guests
    with Rocky (W5 runs hfs-test0 alone); sink, iormesh and f0 untouched.
    Plan §0 still binds, so this is a README gap, not a safety gap.
N2. The facts table has no command column (r3 had one). Every fact is
    traceable to a "== section" of f3.txt / rocky.txt whose commands are
    in nfs7-window.sh f3_preflight/rocky_preflight, so it is verifiable;
    a "Command" column or a one-line pointer would meet "every §1 fact
    with its command" literally.
N3. Deviations are marked against r4 only. r4's README marks those
    against r3, so the chain holds; the r3 window changes (W1 applied:
    nfs-utils, rpcbind, LAN pin) show as "as r4" here.
N4. The dry-run-compare-apply rule is present only as one sentence in
    "Next"; r3's fuller wording (any difference stops the step with
    nothing applied, recorded and reviewed like a W0 STOP) is clearer.
N5. Rocky uptime "**up 3:47**" is bold but the row says "as r4".
N6. The "installed-before" journal line has no matching intent line;
    harmless for KEEP_PY as far as I read, but worth a glance when B5 is
    next touched.

Verdict: PASS
```
