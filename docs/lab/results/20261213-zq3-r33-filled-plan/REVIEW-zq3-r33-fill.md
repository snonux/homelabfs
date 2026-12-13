zq3-r33 fill review round 1: GO-READY

Reviewer: fresh, independent (Claude), 2026-12-13 about 19:27Z to 19:35Z.
Reviewed: fill branch `zq3-r33-fill` at `264fcf89`, and the private fill
tree `/home/paul/tmp/claude/hfs-xz3-20261213-r33/zq3-r33-fill/`. I
compared both against the zq3-r32 fill and checked them against the
runday-20261213 facts and reboot records. I contacted no host. I opened
no key file and no `operator/` content (that directory is empty, mode
0700). I edited nothing in the fill.

## BLOCKING

None.

## NON-BLOCKING

1. **One execution-note code block still names zq3-r32 paths.**
   `run-sheet.md:603` reads
   `f3 "doas -n rm -- /var/tmp/hfs-validation-xz3/zq3-r32/observer/id_ed25519 …"`
   (block "Execution-notes-from-the-zq3-r5-run-2026-11-09 block 1").
   The prose at `:612` and `:629` also names
   `/var/tmp/hfs-fdescfs-windows/zq3-r32/restoration-summary.json`. The
   r32 sheet had renamed these to its own run (`zq3-r32`). The r33 fill
   kept r32's execution notes unchanged, which its README states. The
   lines that actually run are correct: Phase 11 at `:3690` and the
   abort path at `:5414` both use `zq3-r33`. The note tells the operator
   to run "exactly this line", though, so an operator who copies from the
   note would try to delete a key path that does not exist (a visible
   error, not a silent leftover).
   - To see it: `grep -n 'zq3-r32/observer\|fdescfs-windows/zq3-r32' run-sheet.md`.
   - Fix (optional): when the sheet is next touched, rename these three
     to `zq3-r33`. Otherwise the operator takes the line from Phase 11
     step 9, never from the note.
2. A few comments use origin labels (`# r32:` in Phase 5 block lines
   232/233 of the code listing, `1b. ce4 recall history (r32; …)`, the
   `sign_watch.py` comment "built for zq3-r32"). These are history, as
   the README says, and do not affect behaviour.
3. In the n1-gate, `--now 2026-12-13T21:25:00Z` returns GO and 21:26Z
   returns STOP. "By 21:25Z" therefore includes 21:25:00. This is
   consistent with the sheet.

## What I checked (all run by me)

**1. Scope (r32 → r33, private and public).** I made rename-normalized
copies of both trees: `r32→r33`, `20261212→20261213`, excluding facts,
scratch, operator, keys and tarballs. Then I diffed them file by file.
- `snapshot/` is byte-identical to r32's, and so are
  `bin/hfs-runtime-prep`, `bin/hfs-retained9p-operator`, `init-helper/`
  and the kernel stage's System.map and `rocky_kernel.py`.
- **Remaining executable diffs:**
  - `session.sh`: `STOCK`, `RPID`, `RLSTART`, `NG` (only PID and
    birth changed), `KP`, and the 24+1 hpin hashes;
  - the helpers: `n1-gate.py` `FACTS_TOP`, the `p5-recheck.py` LSTART,
    the `p5-estimate.py` PID, and the three template pins in
    `p10-requests.py`. Everything else is comments.
- **Kernel plan:** only `run_id` and `stock_default_kernel` differ.
- **Argv record:** the vars-copy path, sessions, nmdm, vm name,
  `facts_sha256` and `launch_logged`.
- **Templates and bootstrap plan:** sessions, kernel plan, config and
  template hashes; the pod and lock-probe templates have no semantic
  diff.
- **Bundle:** new volume, sessions and keys (lv4, as in r32's method).
- **Stage tarballs:** I extracted both and compared member hashes. f3
  has 17 files, of which exactly argv record, volume-init and runtime
  config changed. Rocky has 18 files, of which only the kernel plan
  changed. Modes and owners are equal, and the tar command lines are
  equal after the rename.
- **Sheet code blocks** (694 lines each): every diff is a re-pin (PID
  4180, lstart, 741.34.1, argv `809859f0…`, bootstrap `66de2346…`, batch
  `dedc68c7…`, volume-init `3714b1c6…`, facts file names, #79), the GO
  (b) line now citing Paul's answer, or the note at 1 above.
- **Old-value sweep** over every sheet code block, the non-comment
  `session.sh`, `sh/`, `bin/` and every template: no 9454, 06:28:27,
  741.33.1, 6dab53c8, bdc47857, 275c6028, cc4d6087, 78af0d6f, 7dff134b,
  8c568de3/57e6d57b, a2c35d89, 75b663b0 or old session or volume IDs.
- **Public copy:** README, run-sheet, pins.json and all 12 facts files
  are byte-equal to the private ones. The top-level README gets one
  status bullet.

**2. Pins.**
- **Rocky's kernel:** stock 741.34.1. The reboot-post record shows the
  running kernel `5.14.0-741.34.1.el9_9.x86_64`, `saved_entry=…-741.34.1`,
  `next_entry=` empty, and boot `537a185a-0ba0-4259-83ab-b5f9a4ea4d1a`.
  The 19:02:56Z facts agree (grub, boot ID, `journalctl --list-boots`).
- **Rocky's bhyve process:** f3 facts show
  `4180 Sun Dec 13 18:59:19 2026 bhyve: rocky` and `Running (4180)`.
  The f3 boottime is unchanged (1796721150).
- **UEFI vars:** `7bf64947…` in the launch facts. The argv record's
  `vars_source_sha256` matches it, and its `facts_sha256` `1ecfd5cc…`
  is that facts file. The staged argv record is equal.
- **dnf:** `FACTS_TOP = (79, "2026-12-13 00:55")` matches the
  dnf-history in the facts.
- **hpin:** every `sh/*` helper and `bin/sign_watch.py` hash, as I
  computed it, appears in `session.sh`.
- **Hashes:** `session.sh` `3d15db59…` matches the Phase 0 list and
  `pins.json`. The stage tarballs `bd2ccd67…`/`4cf5cc6b…` and the
  kernel plan `b23f1918…` match the files. The kernel plan staged in the
  Rocky tree is equal. All 18 bundle, template, plan, spec and stage
  hashes appear in `pins.json`.
- **Operator key path:** the request template's `OperatorKey` is
  `…/hfs-xz3-20261213-r33/zq3-r33-fill/operator/operator-signing-key`,
  and the sheet and README name the same path.

**3. Re-runs.**
- **Phase 0 block 1:** I extracted it verbatim and ran it under
  `source session.sh` in bash.
  - argv verify and check-argv: `verified: true`, args `598f9983…`;
  - bootstrap check: plan `66de2346…`;
  - check-retained9p: four cases, mapped-pressure deferred,
    fd_attr true;
  - `/usr/bin/ssh` `d4c70b09…`;
  - hpin, okpin and all 11 `sha256sum -c` lines OK;
  - f3-csh-lint `rc=0`;
  - `fill-helper-pins.py check`: 24 helpers, 4 pins, 0 findings,
    `rc=0`;
  - `requests`: `"pass": true` with `lock-m0.json`,
    `lock-m1-t8.json` and `pod-request.json`, `rc=0`;
  - `LiveFamilies == 92`: true, `rc=0`.
- **n1-gate:**
  - `phase1` on the fill's upgrade facts gives #79,
    `dnf_unchanged: true`, rc 0;
  - a synthetic #80 gives rc 3, and #78 as the newest gives rc 3;
  - `gate` gives GO at 19:30Z, 21:24Z and 21:25Z, and STOP at 21:26Z,
    at 22:00Z, and less than 35 minutes after 00:55 local.
- **p5-recheck:** lstart `Sun Dec 13 18:59:19 2026` passes (rc 0). The
  old `Sat Dec 12 06:28:27 2026` gives `rocky_lstart_equal: false`,
  rc 1. BOOTTIME equals the f3 facts.

**4. Stop conditions and recovery.**
- **Phase 12:** `check --expect stock $KP`, with `KP` the new plan
  (stock default 741.34.1). The prose says the custom 6.1.190-hfs-xz3
  is never the default, U2 removes it, and U1/U3 are unchanged.
- **Operator key removal:** Phase 12 block 3 and the Recovery rule "on
  every stop path" are present. The count and text of the block 3
  references are unchanged from r32.
- **dnf:** the dnf stop (#80 or later, rc 3) is present.
- **Guard:** the NG guard line differs from r32 only in PID and birth.
  `guard-argv.json` is renamed only.
- **iormesh:** Phase 0 block 2, the Phase 5 recheck, the Phase 12 VM
  record and "never touch /opt/iormesh-*" are unchanged. The facts
  iormesh check is clean (rc 0).

**5. Tools note.** I ran
`git diff --stat 968128c origin/main -- tools/ internal/controlledruntime/probe docs/lab/f3-host-known_hosts docs/lab/rocky-known_hosts docs/lab/zq3-fdescfs-window`
with `origin/main` = `d7139ed`. It shows exactly
`tools/lab/native-txn-plan.md` (57) and `tools/lab/native-txn-plan.py`
(89), 146 insertions.
- No `session.sh`, `sh/`, `bin/`, template, bundle, argv or kernel file
  names them. They appear only in the pins note and the sheet/README
  prose, and the snapshot (equal to r32's) does not contain them.
- The sheet's Phase 0 paragraph (`run-sheet.md:2476-2483`) accepts
  exactly these two files and makes any other path a plan revision.

**6. Secrets.**
- `gitleaks git --log-opts=main..origin/zq3-r33-fill` finds 3
  `generic-api-key` hits, `pins.json:421`, `:589` and `:979`. All three
  are `b941600d…`, the SHA-256 of the snapshot's `observer_key.py`
  (I recomputed it). r32's pins.json on main has the same value 3 times.
- Every 64-hex value added in the branch diff traces to a non-key fill
  file or to a historical committed fill.
- The public facts carry `authorized_keys` hashes and fingerprints only.
- No `operator/` content, private key, runtime config or tarball is
  committed. The only "PRIVATE"-type strings are the sheet's prose about
  the key format.
