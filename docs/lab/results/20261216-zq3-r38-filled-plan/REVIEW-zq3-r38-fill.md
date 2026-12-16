Fill review for zq3-r38 (Fable 5.2, effort medium)
Verdict: GO AFTER B1 is fixed (a one-line sheet correction; no pin, helper, tarball or executable step changes)
BLOCKING: B1, run-sheet.md:6138-6139 (private and public copy): the new u25 read line `jq -c '{classification, armed_domain_blocked, errno_findings}' $E/t9.json` reads a key that does not exist at the top level. The pinned correlate.py (90ded43f) writes it as `effect_seen.armed_domain_blocked`. How to see it: `p10-dryrun.py run FILL --keep`, then run the sheet's jq on the kept `evidence/t9.json`: it prints `"armed_domain_blocked":null`, while `.effect_seen.armed_domain_blocked` is `true`. Consequence in the window: no gate and no host action depends on it, but the sheet says "`armed_domain_blocked` true expected; false is a finding", so the operator gets `null` on every run, and either records a false u25 finding against T9 or improvises a command. Fix: `jq -c '{classification, armed_domain_blocked: .effect_seen.armed_domain_blocked, armed_domain_errno: .effect_seen.armed_domain_errno, errno_findings}' $E/t9.json`. The sheet is not hash-pinned (its SHA is in neither pins.json, README nor session.sh), so the fix moves no pin. p10-dryrun does not cover this line (it is prose, not a block line).
CONDITIONS before the run:
1. Fix B1 in both sheet copies, commit, and have the one-line diff looked at (a small second round is enough; nothing else needs a re-review).
2. Run-day comparison (`scratch/runday-compare.sh` to a new directory, then `runday-diff.py`) must end `0 CHECK line(s), 0 verdict difference(s)`; I could only replay the saved 07:19Z output (rc 0). Rocky PID 52670/lstart, boot d511a499, dnf #81, akeys 48ca9084, UEFI vars 2f0ec42d, f3 modules 31/32 and swap 0 are host facts I could not re-read.
RUN-DAY items the operator must do or re-read:
- First run of kernel 04b09fb2 and daemon 8c936d1e: Phase 3 install, Phase 4 step 1a (`p4-observer.py` must show sha256 8c936d1e…), Phase 8 first boot, Phase 9 `6.1.190-hfs-xz3`, Enforcing, two mounts. Any miss stops before T1 as written.
- Every `eagain-exit` line is a finding (op, site, number), also when the step passed. Expect that `-internal` sites (retried fault, mount bootstrap and executor steps) may print in a healthy run: record them, do not stop for them, do not waive them. Each site is rate-limited to 10 lines per 5 s, so a count is a lower bound.
- A block grep that prints `no-hfs-block` also prints it if the remote `dmesg` itself failed. Phase 11 step 4b's cross-check (saved dmesg non-empty, starts at `[    0.000000]`) is the only cover; if the ring wrapped, say "unknown", not "clean".
- T7 (block 8): give the tool a timeout of 420 to 600 s. The line's own comment still says `>= 420 s`; the text and D1 say 420-600. T6 runs only after `jf $E/t7-pod.json t7_pass` prints exactly `True`, or if T7 never started. A failed T7 leaves its containers and `/var/tmp/hfs-zq3-zq3-r38/pod` in place: preserve, do not kill; Phase 11's normal `umount` may then be busy: stop and preserve, never force.
- T11: a pass wording is only "K04 (host-exchange, weaker)" (`k04_basis` `host-exchange`) or K04 observed (`data-probe`); `k04_basis` null with `unproven`/`other`/`vacuous` is "T11 not observed". The capture line must run after `host_snapshot.py --label after` and its sha goes to `$CR k04` (as written).
- Timing of a failure: only from a token-safe tool (`p10-admission.py`, `transport.json`); otherwise "unknown". Never open a `ctrl-run/*/stdout.log`. Two older prose lines (sheet 5669 and 5685-5690) still name "the case's `stdout.log`" as the source for an errno and for `monotonic_ns`: read these as "through `p10-admission.py`", never the file itself (N1 below).
- Rocky: normal stop/start only; after the run `check --expect stock` and grub default 741.35.1. Nothing goes to Rocky `/home` (97 % full).
NON-BLOCKING:
- N1, sheet 5669, 5685, 5690 (carried from r36/r37): "from … the case's `stdout.log`" and "with the case's `stdout.log` `monotonic_ns`" conflict in wording with the r35 rule six lines of text later ("Never open a ctrl-run `stdout.log`"). `p10-admission.py` gives the failure errno and event offsets token-safely; say so in those three places.
- N2, sheet ~2973: "e25's `guest.py` and 735's `rocky_kernel.py` (the staged sources that moved)": `guest.py` is in neither stage tarball (the fill README says so correctly).
- N3, fill README tools table: `tools/lab/retained9p/README.md` moved between fe4079d5 and dcbeb0c8 and is not listed (docs only, not pinned); `controller.py` is attributed to 735 only, e25 (7b625bad) also changed it.
- N4, T7 run line comment `# tool timeout >= 420 s` against the 420-600 s rule.
- N5, README D6 wording gives "K04 (host-exchange, weaker)" for any `k04_refusal_observed` true; with `data-probe` the wording is K04 observed (the sheet text is right).
- N6, stale carried prose in the live region ("exporter runs for the fourth time", "f52d9acc as in zq3-r31 to zq3-r34"); no executable effect.
- N7, `text3`/`text4` default to `draft.md`; it is byte-equal to run-sheet.md today, but after the B1 fix it will not be unless regenerated. Run them with `R1_SHEET=run-sheet.md`.
- N8, README grep accounting covers the public files only (I ran it over the private fill: no executable hit).
- N9, the block grep cannot tell "dmesg failed" from "no line" (see run-day item); a `set -o pipefail`-free fix would be `dmesg > file || echo dmesg-failed`.

## Per-check results

1. Digests: PASS. 7702 local files hashed; pins.json holds 356 full digests, 275 match local files; the other 81 are host facts, public keys, derived argv hashes and named r37 old values. `moved_against_r37_fill` 46 of 46 and `tools_against_r37_pin` 9 of 9 correct. hpin list 26 of 26, Phase 0 list 15 of 15, all 24 `sh/*` in hpin, session.sh 1cccb21f. Snapshot `tools/`, `zq3-fdescfs-window`, probe equal `git archive dcbeb0c8`. `git diff --stat fe4079d5 dcbeb0c8` on the given paths: 16 files, all accounted except N3. `git diff --stat dcbeb0c8 origin/main -- tools/lab`: empty (the wider diff is 3 `tools/integration` files, c35). prep 414c3ec2 and signer 93634006: `go version -m` shows vcs.revision 43fbbcf5, modified=false, go1.27.4, two equal builds; `go list -deps` confirms both link `internal/normalnode` and `internal/daemoncli`, which 435 changed (12 files) after 43fbbcf5, so the reasoning for a rebuild holds. Staged daemon = package daemon = 8c936d1e (build ID 47da2993).
2. Candidate staging: PASS. manifest 8a8770b9; f3-stage.tar de8f6933 (24 members), rocky-stage.tar 9e822cb7 (32 members); names, modes and owners equal r37's after the rename; the 17 moved members are byte-equal to the r38 package or the snapshot (bzImage 067fae10, vmlinux build ID 04b09fb2 and five module build IDs by readelf, kernel plan 28eee72d, rocky_kernel.py ff0c29cd admitting only 8a8770b9). vmlinux holds the `eagain-exit` and both `did not settle before` format strings. Kernel lines (`$K install/check/select/remove`, `vms.sh stop-rocky/start-rocky`) equal the r31 pattern (35 lines each). Restore: one-shot `next_entry`, default never changed, Phase 12 `check --expect stock`, stock `/boot/vmlinuz-5.14.0-741.35.1.el9_9.x86_64`. `/boot` 327 MB free.
3. Helpers: PASS. `fill-helper-pins.py check`: 24 helpers, 4 pins, 0 findings, rc 0; `requests`: rc 0, pass true.
4. Sheet: PASS except B1. f3-csh-lint rc 0; p10-dryrun rc 0, pass true, 44 lines, findings [], first line `gbudget T7early`, order block 8, 7, 9, 10, 11, 12, capture line and `--guest-blocks … --guest-blocks-sha256` on k04, `k04_basis` host-exchange; step-8 16 OK with all six restore places gated; text3 15 OK, text4 12 OK. Leftover hunt over the whole private fill (70 fenced blocks, history region 686-2595, session.sh, sh/*, templates): no executable line with zq3-r37, r37 IDs, PID 32615, boot 2b65781e or an old digest. Code-line diff r37 to r38 (50 hunks): only renames, pin/PID/lstart/session moves, #80 to #81, six grep extensions, the capture line and k04 flags, four run-log lines.
5. New lines: z25 PASS (six greps at 5126, 5550, 6333, 6335, 6482, 6487 carry `|eagain-exit|did not settle before`, end `|| echo no-hfs-block`, are tee'd, gate nothing; patterns match the patch's printk strings; no site name contains "blocked", so T11's three-pattern capture stays clean). w25 PASS (6291 after 6290 `--label after`, before k04 at 6292). T11 text PASS (035 wording exact; the sheet's T11 jq works on the dry-run record). T9: text matches u25, but its read line is B1. Timing note: the new text never sends anyone to stdout.log; N1 is older text that does by wording.
6. T7: block 8 is r37's reviewed text with the rename. Pod template pins podman 8ff437b3 (`podman-6:5.8.5-6.el9_9`), crun 659867c7, conmon 1ac2a8db, seccomp 7dd44119 = facts and run-day files; Phase 3 preflights this podman on stock before the window. Kernel config has every POD_REQUIRED option (BPF_SYSCALL, CGROUP_BPF, CGROUP_DEVICE new). Evidence under `/var/tmp/hfs-zq3-zq3-r38/pod/evidence`; `pod_fixture.py` never kills, cleans up only after a pass; T6-after-T7 check is fail-closed. Not run by anyone: see the risk table.
7. Safety: PASS. No `kill -9`, `umount -f/-l`, `vm poweroff/destroy`, `zfs destroy`, `dd of=`, `--force` in any executable live line; iormesh appears only as read-only checks and run-log lines; no f2 line; Rocky paths are `/root/hfs-zq3-zq3-r38-*`, `/var/tmp/hfs-zq3-zq3-r38`, `/boot`, `/etc/homelabfs` (all on `/`, 44 GB free), none on `/home`.
8. Facts: PASS offline. Facts files, session.sh (`RPID=52670`, `RLSTART`, `NG`), `p5-recheck.py` LSTART, `p5-estimate`, `n1-gate` (81, 2026-12-16 00:55), `p4-observer` 8c936d1e, Phase 0b line 3205 and the argv record (vars 2f0ec42d) agree. Saved run-day output replays to 0 CHECK lines.
9. Secrets: PASS. gitleaks over `origin/main..origin/zq3-r38-fill1`: 2 commits, no leaks, rc 0. The three new ignore entries (pins.json 532, 725, 1329) are `observer_key.py`'s SHA-256 b941600d…, which I recomputed.
10. Tests: budget-tests 44 OK, gate-tests 31 OK; retained9p unittests 602 OK (1 skipped), rc 0; tools/lab unittests: 670 OK (3 skipped), rc 0; worktree clean afterwards, no new file in the fill. No exit 137.
11. Obligations: landed, each seen in the sheet, README or pins: new candidate pins and first-run wording; u25, w25, 035, z25, r35 lines; fresh volume and session IDs; rebuilt prep/signer; facts; c35 gate cleared; open risks R1-R10; reviewer checklist. High-water mark stated as T1-T4, T6, T8-T10 in the sheet header, fill README, pins.json and repository README; T11 appears only as a target. No statement says the new kernel or daemon has run.

## Risk table for the never-run lines

| Line | What is new | What can go wrong | What the sheet does |
|---|---|---|---|
| Phase 3 `$K install` | kernel 04b09fb2, dracut initramfs | install refuses or `/boot` short | runs on stock, before `stop-rocky`; stop, nothing to restore but `remove` |
| Phase 8 first boot | 3 new config options, patches 0003/0004 | no boot, no SSH, SELinux not enforcing | normal stop, boot stock, Phase 12; never forced |
| Phase 9 and all block greps | `eagain-exit` printk | `-internal` lines in a healthy run flood the findings list; rate limit hides some | finding only, no gate; counts are lower bounds |
| Phase 4 step 1a | daemon 8c936d1e | observer record refused or wrong sha | fail closed before any guest step |
| Phase 5-8 READY | daemon with R10/R11 wiring linked | behaviour change with wiring off | config has no R10/R11 section (shape equals r37's 149 paths); READY, `usable`, OBSERVE gates as before |
| T7 pod run | first load of a cgroup device BPF program; systemd cgroup manager on the minimal kernel; podman 5.8.5-6 | crun or systemd fails at container start; w1 `--network=container:` fails; mount check in the pod | `t7_pass` not True: T6 skipped, evidence kept, containers left |
| T7 aftermath | containers may hold m0 | Phase 11 `umount $G/m0` busy | stop and preserve; guest shutdown is the normal stop |
| T7 time | 315 s run inside the 420-600 s tool bound | tool timeout shorter than the run | `gbudget T7early` gates the start; operator sets the bound (N4) |
| T6 after T7 | order new since r37, never executed | T6 on a mount a pod damaged | exact `True` check, fail closed |

## Not verified, and why

- Any host state today (needs f3/Rocky; no ssh allowed): condition 2 covers it.
- `argv.py verify` and `check-argv`: they read the private runtime config with receipt keys; I did not run them. I hashed `bundle/runtime-config.json` and listed its key paths only.
- The fill's own `helper-tests`, `check-plans` negatives and `secret-scan.py`: read as claims in the README, not re-run.
- A loaded run of c35's fixed test (stated as a gap by c35; not a fill matter).
- `origin` was not re-fetched (`git fetch` needs the SSH agent; one attempt at the start failed and changed nothing). Local `origin/zq3-r38-fill1` = f60ed143 = worktree HEAD; `origin/main` = 9d15811c.
- Handling note: I opened nothing under `operator/` (empty), no `*.key`, no `stdout.log`. One slip: a `grep -c` for the digest 48ca9084… on `facts/rocky-akeys-20261216T065118Z.txt` (a facts file whose name matches `*key*`); it printed only the count 1, no content. The digest was already confirmed from `rocky-phase1` and pins.json.
- Nothing outside `/home/paul/tmp/claude/zq3-r38-review/` was changed.

---

# Round 2

Fill review round 2 for zq3-r38 (Fable 5.2, effort medium)
Verdict: GO-READY
BLOCKING: none

Reviewed: commit 25038e84 only (parent f60ed143; 2 files, +34 -6), branch zq3-r38-fill1.

1. B1: FIXED. The sheet's new jq (run-sheet.md:6142), run on the kept
   `/home/paul/tmp/claude/p10-dryrun-rjuc0yhf/fill/evidence/t9.json` and on my
   own `p10-dryrun.py run FILL --keep` (`.../zq3-r38-review/tmp/p10-dryrun-a2xjztad`),
   prints in both:
   `{"classification":"dropped-reply-effect-committed-and-visible","armed_domain_blocked":true,"armed_domain_errno":112,"errno_findings":[...]}`.
   `armed_domain_blocked` is `true`, no longer `null`.
2. N1, N4: correct. `diff run-sheet.pre-b1.md run-sheet.md` has exactly 5 hunks:
   5668 (N1), 5685 (N1), 5690 (N1), 6009 (N4), 6139 (B1). 5668, 5685, 5690 and
   6139 are prose (6139 is a read line in backticks, not a block line). 6009 is
   a block line, but only the trailing `# tool timeout ...` comment changed;
   the command text is byte-equal. The three N1 places now name
   `p10-admission.py`'s token-safe record and say never to open `stdout.log`;
   the helper does report `failure` (error, detail, errno) and stage offsets.
3. Copies: private and public `run-sheet.md` and `README.md` are byte-equal
   (`cmp`), and the worktree equals the commit. In the private fill only these
   two files are newer than the pre-fix copy.
4. Pins: neither the old sheet SHA (a55032ce...) nor the new (4e45bada...) nor
   the README's SHA appears anywhere in the fill or the worktree. Nothing else
   had to move.
5. Checks, all rerun on the private fill:
   - `f3-csh-lint.py run-sheet.md session.sh`: rc 0.
   - `p10-dryrun.py run`: rc 0, pass true, 44 lines, findings [].
   - `scratch/step8-sheet38.py`: 16 OK, restore places 6, ungated 0.
   - `text3`: 15 OK; `text4`: 12 OK (`R1_SHEET=<private>/run-sheet.md`, under
     `unshare -rn` in a 2G scope; without `unshare` they refuse, as designed).
   No file in the fill or the worktree changed from my runs.

NON-BLOCKING (no action needed before the run):
- `scratch/sheet/draft.md` now differs from `run-sheet.md` (from line 5668), as
  round 1's N7 predicted: always run text3/text4 with `R1_SHEET` set.
- N1 at 5685: `p10-admission.py` gives offsets in ms from the case start, not
  guest clock times, so matching them to a guest dmesg line is approximate.
  The new "record the gap as unknown" fallback covers it.
- Round 1's N2, N3, N5, N6, N8, N9 are unchanged and stay run-day reading (the
  README says so).

Still open from round 1 (not part of this commit): condition 2, the run-day
comparison must end `0 CHECK line(s), 0 verdict difference(s)`; the host facts
were not re-read (no ssh).

Handling: no ssh, no git writes, nothing under `operator/`, no key file and no
`stdout.log` opened. Wrote only under `/home/paul/tmp/claude/zq3-r38-review/`
(`REPORT-r2.md`, `r2-*.out`, `r2-p10.json`, `tmp/p10-dryrun-a2xjztad`).
