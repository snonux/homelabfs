```text
Fill review for zq3-r40 (Fable 5.2, effort medium)
Verdict: GO AFTER B1 and B2 (two text-only fixes: one README sentence, one rule paragraph of the sheet; no executable line, pin, digest or fact is wrong)
BLOCKING:
  B1. README.md line 208 ("The T7alone branch, checked by hand"; public copy
      docs/lab/results/20261216-zq3-r40-filled-plan/README.md, byte-equal):
      "`T9` (+ 2310) is never GO after either STOP". False for a `T7early` STOP: between
      + 2004 and + 2310 `gbudget T9` says GO by its own gate. How to see it: my hand
      simulation with the fill's sh/guard-budget.py and session.sh's gbudget/budgetok on a
      journal launched 2005 s ago prints "T7early STOP then T7alone" and "T9 GO"
      (/home/paul/tmp/claude/zq3-r40-review/t7alone/run.sh). What is true (run plan, 145;
      the sheet's own comments at lines 141, 257, 5771, 6471, 6495 say it correctly): the
      STOP's `then` never names T9, because T9's latest start (+ 2310) lies before
      T7alone's (+ 2535) and T6late's (+ 2840). Consequence in the window: none for the
      commands (the sheet sends a `T7early` STOP to the T7alone block, never to T9); it is
      a false statement in the hand check of the one branch the dry run cannot reach.
  B2. run-sheet.md lines 667-698 (rule "A long line under a tool with a shorter per-call
      limit", the nohup form) against lines 647-657 and the run lines 6476, 6500 and 6611:
      the form says "Repeat only the last (poll) line until it prints `poll rc=0`" and
      "Never ... wrap it in a shorter `timeout`", and gives no end for a line whose tool
      timeout is a cap: T7's run line "570-750 s, never more" (line 6476 itself points to
      the nohup form) and T6's line "exactly 460 s, never more". Under the form nothing
      ends a hung T7 or T6 line: `rocky` has no bound of its own (ServerAlive does not end
      a hung remote command, session.sh's own comment at line 308). The operator's tool
      does have a shorter limit (zq3-r39 RUN-LOG lines 392, 3583: calls over 180 s go to
      the background), so both lines WILL run in this form. zq3-r39's operator kept the
      cap by hand ("under nohup with an outer timeout 600 = the sheet's tool timeout",
      RUN-LOG line 2712, 3584: `timeout -k 5 600`); the written form drops exactly that.
      Consequence in the window: the sheet's and README's cap claims ("a hung T6 line
      ends at + 3300 at the latest"; "a line cut at 750 s ... ends at 2825, 15 s before
      T6late's"; README R4; pins.json guard_budget_725.gate_order_145) do not hold; a
      hung T7 eats T6's slot and a hung T6 eats the 300 s Phase 11 reserve up to the
      guard's SIGTERM at + 3600. T6 at 400 s and T7 at 390/465 s are both never-run lines.
CONDITIONS before the run:
  1. Fix B1 in the private and public README (keep them byte-equal; text3 reads
     R3_README). Suggested: "`then` never names `T9` after either STOP (T9's own gate,
     + 2310, may still say GO after a `T7early` STOP; the sheet never goes there before
     T7 had its chance)". The README is not hashed anywhere.
  2. Fix B2 in the sheet's rule text (private and public, byte-equal; run-sheet.md is
     not hashed by pins.json, session.sh or the README: I checked). Suggested, as
     zq3-r39's operator did: for a line whose tool timeout is a cap (T7 run line 750 s,
     in block 8 and in the T7alone path; T6 line 460 s) the form's second line starts
     `nohup timeout -k 5 CAP bash -c ...` with CAP the line's cap (never shorter); `poll
     rc=0` with the wrapper's rc 124 (or 137) in bg-NAME.out is "the line was cut": T7:
     the "T7-cut wait" block, T6 unrun; T6: "T6 UNCERTAIN, never run it again". Then
     rerun f3-csh-lint, text3/text4, the step-8 gate, p10-dryrun and cmp; add the two
     cap claims' condition to README R1/R4 if the wording changes.
  3. A new run-day comparison (runday-compare.sh + runday-diff.py) rc 0 before Phase 0b.
     I contacted no host; the 18:34Z rc 0 is the worker's.
  4. Phase 5 by 21:25Z today or the run moves to tomorrow with fresh facts.
RUN-DAY items the operator must do or re-read:
  1. T7 and T6 lines in the nohup form: hold the cap (B2). Until the sheet says it: T7
     750 s and T6 460 s from the line's start, by an outer `timeout -k 5 CAP` on the
     wrapper, never by polling "until rc=0".
  2. Phase 3 `PM`: expected f1f26bd3… (83 entries), a prediction. The stop on another
     digest is the operator's own (no pass checks it): compare before the `build` line,
     never after. `build --expect-manifest-sha256 $PM` and the T7 request both take the
     measured value, so nothing runs unpinned, but an unexplained digest must stop the
     run there (Rocky still runs stock; no downtime).
  3. `gbudget T7early` STOP with `"then":"T7alone"`: run the "Phase-10 T7alone path"
     block (lines 6494-6501) in place of block 8, never both. Its gate file is
     t7alone-budget.json. A GO in T7alone's last seconds (latest start + 2535 =
     T7run's) can upload the request and then stop at `budgetok T7run`: T7 unrun with
     no container, and the "T6 after T7" line then errors (no t7-pod.json) = T6 unrun
     by the table. That is the fail-closed reading; record it as "T7 not started, T6
     unrun by the rule".
  4. The T7 run line prints no exit code (`| tee`, no PIPESTATUS). The run-log
     template asks for "(exit ..)": write "not shown by the line" or read it from the
     nohup wrapper; every decision is on `jf $E/t7-pod.json t7_pass` exactly `True`.
  5. Tool timeouts that moved (045): Phase 1 dispatch >= 900 s (about 8.5 min), Phase 3
     hold >= 600 s (480 s silent), T7 570-750 s, T6 exactly 460 s, pods wait >= 600 s,
     w35 wait >= 180 s. Plan the 21:25Z cutoff with the longer Phase 1 and Phase 3.
  6. The T7-cut wait (line 6514) only after a cut or interrupted T7 run line; an empty
     `pod_fixture_running=` (ssh failed) is "not ended", it loops on and never signals.
  7. The zq3-r39 review's items 1, 4, 6, 8 and 9 stand (sheet lines 3187-3219); any
     Rocky restart (PID 19070, boot 85d1853c) or f3 reboot means a new fill.
  8. Preserved failed resources: hfs-zq3-zq3-r38-w0, hfs-zq3-zq3-r39-w0 and -w1 stay;
     no sheet line names their storage.
NON-BLOCKING:
  N1. pins.json high_water_mark.now says "zq3-r39 passed T1-T4, T8-T10 and T11": T9 was
      classified as expected and T10 FENCED as expected, not "passed". The mark itself
      is stated right (T1-T4, T6, T8-T10, r36) in pins.json, README and sheet.
  N2. Sheet line 3040 (a text block, session.sh summary): "the signer ... rebuilt at
      1a9c605b"; it is reused from the r39 fill (session.sh and the README say so).
  N3. The T7alone edge in run-day item 3: `T7alone` and `T7run` share + 2535, so the
      lines between them (upload, sha, pgrant) have no margin. A note for r41 (as 145's
      note 3 for T6late).
  N4. `p10-dryrun.py` does not run the T7alone path or the T7-cut wait (known, README
      R5); a dry-run mode for `Phase-10 T7alone path` would retire the hand check.
  N5. Phase 10/11's `p10-admission.py … stdout.log` lines (6010, 6426, 7024) read
      ctrl-run stdout.log through the pinned token-safe helper. They are r38's lines,
      unchanged; no new or changed r40 line reads a stdout.log (the r39 review's N5).
  N6. README "Grep accounting" gives hit counts for the public files only; my hunt
      over the whole private fill found nothing more (check 4).
```

## Per-check results

1. **Digests: pass.** I hashed 5,262 files (the fill without `operator/` and
   `bundle/keys/`, both package copies, both stage tarballs' members) and looked up
   every 64-hex digest of `pins.json`, the sheet, the README, `session.sh` and `sh/*`.
   - `session.sh` (30) and `sh/*`: 0 unmatched. `hpin` and `okpin`: OK. The sheet's
     Phase 0 list: 15 lines, `sha256sum -c` OK.
   - Sheet: 9 unmatched: f1f26bd3 (the prediction), 5 host facts found in `facts/`,
     3 history values. README: 1 (f1f26bd3).
   - `pins.json`: 71 unmatched: 46 `refill_r40` old (r39) values, 10 host facts in
     `facts/`, the prediction and its history (4591e6a2, add5bdcc), 4 public keys, 2
     argv hashes (checked by `argv.py verify` in the requests run), the workstation
     ssh d4c70b09 (my `sha256sum /usr/bin/ssh` agrees).
   - 82 filename-keyed digests in `pins.json` all name a file with that basename.
   - The snapshot equals `git archive 8eca67b0 docs internal tools` file by file.
   - `git diff --stat 3a1d23e1 8eca67b0` over the named paths: 12 files
     (guard-budget.py, guest-lock-probe.py, p10-dryrun.py, pod_fixture.py,
     pod_workload.py, rehearsal.py, retained9p/README.md and five tests); each is in
     the README's table. No `*.go`, `go.mod`, `go.sum`, `internal/`, known_hosts or
     window file moved. `git diff 9f522ffb 8eca67b0 -- tools/ docs/lab/` is empty.
   - pod_fixture.py 56a76ffa, pod_workload.py 9415de7d (= `WORKLOAD_SHA256`),
     guard-budget.py 88336df7 (`sh/` copy byte-equal), p10-dryrun.py 3c59df08,
     rehearsal.py c9144ede, guest-lock-probe.py 07dcf759.
2. **Candidate staging: pass.** f3-stage.tar 0a9c52b1 (24 members) and
   rocky-stage.tar d40d390c (32 members) have r39's member set, modes and owners.
   - Daemon 597d6ad7, exporter 4be8a0b9, bzImage 067fae10, System.map, config, the
     three `modules.*` files and the five modules are the r39 package's bytes. The
     r40 package copy equals the r39 package in all 195 files; manifest 9cd7f951.
   - Moved against r39's tarballs: the argv record, volume-init, runtime config,
     kernel plan, pod_fixture.py, pod_workload.py, guest-lock-probe.py. Nothing else.
   - The kernel plan differs from r39's in `run_id` only; `stock_default_kernel` is
     `/boot/vmlinuz-5.14.0-741.35.1.el9_9.x86_64` = `STOCK`. The kernel and restore
     lines are r39's but for the run ID and plan hash (code diff of the two sheets).
3. **Helpers: pass.** `fill-helper-pins.py check`: "25 helpers, 4 pins, 0 findings",
   rc 0. `requests $D $D/controller/batch-plan.SYNTHETIC-shapecheck.json`: `"pass":
   true`, lock-m0.json, lock-m1-t8.json, pod-request.json.
4. **Sheet: pass, with B2.** `f3-csh-lint.py`: rc 0. `p10-dryrun.py run`: rc 0, pass
   true, 49 lines, no finding. `step8-sheet40.py`: rc 0, 6 restore places, 0 ungated.
   text4: 12 OK. text3 (`unshare -rn`): 15 OK.
   - The sheet differs from r39's (run IDs normalised) in 785 lines; I read all of
     them. The executable differences are: pins and hashes, PID/lstart, facts file
     names, session IDs, `480` in the two hold lines, the gate comments, and the new
     T7alone and T7-cut-wait blocks.
   - Leftover hunt over the whole private fill (zq3-r39, zq3r39, r39, r38, the r39
     run root, volume and session IDs, PID 71172, boot d77841a9, lstart, 124117Z,
     c702b66e, 3a1d23e1, 9f522ffb, every old digest of the change table, the old 045
     numbers 320/315/240/600/420/615/1624/1939): no hit in any `bash` block's
     command part. `text` blocks: lines 3040, 7416, 7429 (history, N2). No hit in
     `argv/`, `bootstrap/`, `bundle/*.json` (counted, not printed), `controller/`,
     `guard/`, `kernel/`, `pod/`, `run-inputs/`, `spec/`, `fdescfs-pins/`.
     `session.sh`, `sh/*`, `bin/sign_watch.py`, `build-stage.sh`: comments only.
     The staged files' hits are their own source comments. No module id 32 in a
     command.
   - `session.sh` differs from r39's in comments, `hpin` hashes, `KP`'s plan hash,
     `NG` (PID, birth) and `RPID`/`RLSTART` only.
5. **New and changed lines: pass, with B1, B2 and run-day items 2-4.**
   - z35: `audit_delta` returns None on rotation, truncation, `OSError`/`Refused`,
     a short read, more than 32 MiB or more than 256 kept lines; `run` then adds
     "audit: AVC evidence incomplete…" and exits 1 with `t7_pass` false; `preflight`
     adds "audit log rotated or overflowed: AVCs unknown" and exits 1. The sheet
     decides on `t7_pass` exactly `True` and on `preflight_pass` true (rc 1 or 2:
     no window), so both codes are read as before. The texts at lines 328-334,
     3220-3224, 4034 and 6582 agree with the code.
   - 045: T6 template overall 400/case 150, T8's 240/150; T6 line "exactly 460 s";
     T7 570-750 s (block 8 and T7alone); hold 480 on both hold lines and in
     `hold-check --seconds 480`; dispatch >= 900 s; budget table 1296/2004,
     765/2535, 460/2840, 990/2310; reserve + 3300. Sums: 3600-300-1296 = 2004,
     2004+750+71 = 2825, 2840+460 = 3300. `guard-budget.py`'s `STEP_SECONDS`,
     `CHARGED`, `EXTRA_SECONDS` and `ON_STOP` agree with every number.
   - 145, T7alone block (lines 6494-6501), against Run-sheet-passes.md lines
     356-359 and guard-budget.py: gate line `gbudget T7alone | tee
     $E/t7alone-budget.json`; upload behind `budgetok T7alone` with `test ! -e`;
     the sha, `sha` and `pgrant t7-request` lines equal block 8's; run line behind
     `budgetok T7run && pneed t7-request`. STOP comment: `T6late`, `phase11`, `T9`
     kept and not reachable. My simulation at + 1990, 2005, 2530, 2536, 2841 gave:
     GO/GO; STOP→T7alone and T7alone GO; the same; STOP→T6late with both
     `budgetok` lines refusing (no upload); STOP→phase11.
   - Rootfs digest: `predict-pod-manifest.py` on r39's real `p3-pod-manifest.json`
     and the snapshot's files gives f1f26bd3…, 83 entries (my run). Mismatch path:
     run-day item 2.
   - Evidence: every new line ends in `tee` or a file. No new line reads
     `stdout.log`.
6. **Safety: pass.** No `kill -9`, `pkill`, forced or lazy unmount, `podman
   rm/stop/kill`, `zfs` write, `dd`, `rm -r`, or `vm` power command in any `bash`
   block; Rocky stops and starts only through `vms.sh`; `rocky 'systemctl
   poweroff'` is the guest's normal poweroff (r39's line). iormesh: the read-only
   check and `vm list` only. f2 is not named. Rocky paths are `/root/hfs-zq3-zq3-r40-*`,
   `/var/tmp/hfs-zq3-zq3-r40`, `/boot` and `/etc/homelabfs`, all on `/` (46.56 GB
   free) or `/boot` (327 MB); `HOME=$P/home` is under `/var/tmp`. Nothing writes to
   Rocky `/home` (97 %, 5.2 GB free). `p3-absent` covers every r40 path. r38's and
   r39's containers live in their own run storage; no r40 line names it.
7. **Facts: pass.** The 18:09:37Z files show PID 19070, lstart `Wed Dec 16 14:42:11
   2026`, boot 85d1853c-1a7b-4f2c-861a-fb0a00cb828a, running kernel = grub default =
   `saved_entry` = 741.35.1, `next_entry` empty, dnf #81 of 2026-12-16 00:55, akeys
   48ca9084, hold scripts ab71de6c and 51584506, fdescfs 33 and fusefs 34, swap 0
   used, other-netns pid 766 (142 processes read), `/home` 97 %.
   They agree with `RPID`/`RLSTART`/`NG`, `LSTART` in `p5-recheck.py`, `ps -p 19070`
   in `p5-estimate.py`, the Phase 0b pre line (`… pre $E/p0b-pre.txt 19070`),
   `FACTS_TOP = (81, "2026-12-16 00:55")` in `n1-gate.py`, the sheet's N1 prose (766)
   and `runday-diff.py`'s nine verdicts. The worker's 18:34Z comparison: 0 CHECK.
8. **Secrets: pass.** In the worktree (df0c169b): `gitleaks git
   --log-opts="origin/main..origin/zq3-r40-fill1"`: rc 0, no leaks, 2 commits. The
   three new ignore entries are `pins.json` lines 548, 746 and 1402, each
   `observer_key_py_sha256`/`observer_key.py` b941600d….
9. **Tests: pass.** On the worktree (df0c169b, tools at 8eca67b0), 2G scopes, `python3 -B`:
   `tools/lab/retained9p` `-m unittest`: 639 tests OK (1 skipped), rc 0; `tools/lab`
   `unittest discover -p 'test_*.py'`: 688 tests OK (3 skipped), rc 0.
   budget-tests ALL-OK; gate-tests ALL-OK; t9-quiesced-tests ALL-OK. No scope was
   killed (no exit 137). The fill's file list, sizes and mtimes are unchanged after
   my runs; the worktree and the main checkout are clean.
10. **Obligations: all landed.** Candidate reuse with the manifest check; pin
    8eca67b0 with every moved tool accounted; z35's exit codes in T7 and Phase 3;
    045's limits and budget; 145's gates and the drop order; the carried r39 lines
    (T9 precondition, x35, w35's wait, v35, D-4); N1 (766); run-day items 2, 3 and 5
    in the lines' text; the nohup form for D-1/D-2 (incomplete for capped lines:
    B2); run ID, fresh volume 864d5558 and sessions 8bb5c73c/4c26d8e4 (equal in
    `generation.json`, `volume-init.json` and the sheet); the facts and disk check;
    README sections and the Current status line. The README lists the never-run
    lines (R1 T6 at 400 s, R5 T7alone, R3 w35's fence, R2 T7). The mark is stated as
    T1-T4, T6, T8-T10 (r36) with no overclaim (N1 is a history wording).

## Risk table for the never-run lines

| Line or part | What can go wrong | What happens then | Downtime at risk |
|---|---|---|---|
| T6 lock probe at 400 s (never on kernel 04b09fb2) | the probe hangs in a blocked m0 syscall past its own alarms | with a real 460 s tool timeout: cut at the cap, "T6 UNCERTAIN", T9 precondition next. In the nohup form as written: no end (B2), the reserve is eaten, guard SIGTERM at + 3600 | up to 300 s of Phase 11 reserve, then the guard-SIGTERM branch |
| T6 at `T6late`'s latest start (+ 2840) | 0 s between the cap and the reserve (accepted in 145) | Phase 11 starts at the reserve with no slack | none extra if the cap holds |
| T7 with z35's audit read | an AVC from the run, more than 256 AVC lines, rotation during the read | `t7_pass` false, exit 1, a complete verdict; T6 unrun; containers preserved | none extra; the mark does not move |
| T7 workload 390 s / `RUN_SECONDS` 465 | a workload waits behind recalls for most of 390 s | T7 still inside its 765 s charge; at the 750 s cap the line is cut, then the T7-cut wait | none extra; with B2 unfixed a hung line is not cut |
| T7alone path (hand-checked only) | a wrong line or name in the block | my simulation of its two gate lines passes; the other four lines equal block 8's, which the dry run runs | none; worst case T7 unrun |
| T7alone GO in its last seconds | upload done, `budgetok T7run` STOP | T7 unrun, T6 unrun by the table (fail closed; run-day item 3) | none |
| Predicted rootfs digest f1f26bd3 | Phase 3 measures another digest | the operator stops before `build` and explains it (no pass enforces it; run-day item 2); build and request pin the measured value either way | none (Rocky still runs stock) |
| Phase 1 dispatch 480 s hold, Phase 3 480 s hold | cut by a tool timeout under 900/600 s | rc not 0, no `p1-rehearsal`/hold pass, no window | none |
| T7-cut wait | `rocky` fails, `n` empty | loops 8 x 30 s, prints `pod_fixture_running=`, goes on; read-only | none |
| w35's fence outside T10 | a live session silent for 60 s in a recall | its mount blocks, the case fails, `Fenced` above 0 recorded (README R3) | the rest of the matrix |

## Not verified, and why

- **Hosts.** Nothing on f3 or Rocky: no ssh. The facts are the worker's 18:09:37Z
  files and its 18:34Z comparison; condition 3 covers this.
- **Rocky's real manifest digest**: only Phase 3 measures it. I reran the
  prediction from r39's measured manifest.
- **`bundle/runtime-config.json`'s content**: hashed (3cdd049c…) and grep-counted for
  IDs, never printed. Not opened or hashed: `operator/` (`ls -ld` only, empty-size
  directory, 0700), `bundle/keys/*`. No `stdout.log` was read. `scratch/secret-scan.py`
  was not run (it reads key material).
- **The T7alone block's four non-gate lines and the T7-cut wait on a real host**: read
  against block 8 and simulated for the gate lines only.
- **The nohup form with `timeout -k 5 CAP`** (my B2 suggestion): taken from zq3-r39's
  RUN-LOG, where it ran once with T7 ending normally; a cut under it has never run.
- **The Go binaries' reproducibility**: not rebuilt; prep, signer and init helper are
  byte-equal to the r39 fill's by hash.
- Scratch and outputs: /home/paul/tmp/claude/zq3-r40-review/. No git write, no
  sub-agent, no foreground sleep.


## Round 2 (after fixes 2ab23b4c)

Fill review round 2 for zq3-r40 (Fable 5.2, effort medium)
Verdict: GO-READY
BLOCKING: none
CONDITIONS before the run (unchanged from round 1): a new run-day comparison rc 0 before Phase 0b; Phase 5 by 21:25Z today, else tomorrow with fresh facts
NEW RUN-DAY item: in the capped nohup form, `poll rc=0` with NO `wrapper rc=` line in bg-NAME.out is not covered by the sheet's text. Treat it as a cut line (T7: the T7-cut wait, T6 unrun; T6: UNCERTAIN, never run again).
NON-BLOCKING: none new

B1, B2, N1 and N2 fixed; only README, pins.json and the sheet changed (df0c169b..2ab23b4c); private and public cmp equal. The capped form was exercised locally with stand-ins: a cut gives wrapper rc=124 (137 after -k 5 for a TERM-ignoring child), a normal end gives wrapper rc=0. timeout -k 5 signals only the local process group on the workstation; on Rocky nothing is signalled (no pty), and the containers run under conmon to their own 390 s workload deadline, so "never kill a container" holds (not tested on a host).
