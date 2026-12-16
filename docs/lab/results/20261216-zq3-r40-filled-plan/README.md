# zq3-r40 filled run inputs (2026-12-16)

[Run sheet](run-sheet.md) · [Pins](pins.json) · [Phase 1 facts](facts/) ·
[Run plan](../../zq3-run-plan.md) · [Run-sheet passes](../../Run-sheet-passes.md) ·
[zq3-r39 fill](../20261216-zq3-r39-filled-plan/README.md) ·
[zq3-r39 record](../20261216-zq3-r39/README.md) ·
[r39 candidate](../../../../tools/integration/artifacts/evidence/xz3-20261216-r39/README.md)

These are the run inputs for `zq3-r40`, the fortieth attempt of zq3:
Phases 0 and 1 of the [run plan](../../zq3-run-plan.md) only, made on the
workstation from the **pin commit
`8eca67b0f011900d992393ed1a06acb7171823da`** (`main` after z35, 045 and
145; 145 is merged there as the `--no-ff` merge of `9f522ffb`).

**zq3-r40 is the zq3-r39 fill refreshed on the SAME candidate.** zq3-r39
(2026-12-16, the r39 candidate) passed T1-T4 and T8, T9 reached its
expected classification, T10 FENCED as expected, and T11 counted for the
first time ("K04 (host-exchange, weaker)"). T7 ran and failed only on
its audit evidence (R39-1: "AVC evidence incomplete (rotated, unreadable
or oversized)", a harness defect); R38-1 and R38-2 did not recur. T6 was
unrun after the failed T7. The high-water mark did not move.

The tools moved since the r39 pin `3a1d23e1`:
- **z35:** `pod_fixture.py` reads the audit delta from the mark in
  256 KiB chunks, at most 32 MiB, and keeps at most 256 AVC lines. An
  unreadable log after the mark is now `t7_pass` false with exit 1, no
  longer a refusal (exit 2); a failed Phase 3 preflight is
  `preflight_pass` false with exit 1.
- **045:** T6's lock probe gets overall 400 s (case 150; T8 stays
  240/150), so T6's line is exactly 460 s. T7's `RUN_SECONDS` is 465 and
  the workload deadline 390 s (`pod_workload.py` `9415de7d…`), so T7's
  run line has a tool timeout of 570-750 s. The rehearsal's dispatch and
  Phase 3 holds are 480 s.
- **145:** the guard gates follow the stated priority. `gbudget T7early`
  charges T7 765 + 71 + T6late 460 (latest start + 2004 s). Its STOP
  offers **`T7alone`** (T7 alone, + 2535 s), then `T6late` (T6 alone,
  + 2840 s), then T9 (+ 2310 s), then Phase 11. A slow run therefore
  drops T9-T11 first, then T6, then T7.

The candidate is **the r39 rebuild `9cd7f951…`, reused byte for byte**
(daemon `597d6ad7…`, qualified on f3 in zq3-r39's step 1a; guest kernel
`04b09fb2…`; exporter `4be8a0b9…`). The package is a reflink copy in
`/home/paul/tmp/claude/hfs-xz3-20261216-r40/package`, checked file by
file against its manifest. `hfs-runtime-prep`, the signer and the init
helper are the r39 fill's bytes. `8eca67b0` has the same Go tree as
`1a9c605b`, so nothing was rebuilt.

**145's gate is met.** This fill was first pinned to `9f522ffb` (145's
branch head) while 145 was in review. 145 passed its cloud review round
2 and is merged into `main` as `8eca67b0`. `git diff 9f522ffb 8eca67b0
-- tools/ docs/lab/` is empty (the merge adds only
`docs/Progress-report.md`), so every pinned file has identical bytes.
The fill was re-pinned to `8eca67b0`: the snapshot equals `git archive
8eca67b0`, the templates and stage tarballs were regenerated and are
byte-identical, and every check below ran again against the re-pinned
fill.

**High-water mark: T1-T4, T6, T8-T10** (zq3-r36). The mark is per run
(`docs/Direction.md`). zq3-r39 reached T1-T4, T8, T9, T10 and T11
(weaker), but not T6. **To move it, zq3-r40 must reach, in this one run,
r36's set (T1-T4, T6, T8-T10) and one step more:** T7 passed, or T11
counted ("K04 (host-exchange, weaker)"). T6 runs only after a T7 that
passed or never started, so a failed T7 again leaves T6 unrun. The
order stays t25's T7-early order: **T1-T4, T7, T6, T9, T10, T11, T8**.

**No per-run GO.** Paul's standing approval of 2026-12-13 (`AGENTS.md`)
means the run needs only this fill's review. The answers given for
zq3-r31, zq3-r33 and zq3-r34 stand and are not reopened:
- (a) the helper-refusal rule;
- (b) the memory rule on both Phase 0b paths, with Phase 6 the hard gate;
- (c) live family mode, `LiveFamilies` 92.

The operator key is copied only after the review passes.

**This is a fill for review. Nothing here ran on f3 or Rocky.** The only
host contact was read-only, through f3 with the pinned host keys:
- the facts at 2026-12-16 18:09:37Z (`facts/STAMP` `20261216T180937Z`),
  including:
  - one read-only run of the repository's iormesh check (clean, exit 0);
  - a read-only Rocky disk check (`facts/rocky-disk-…`);
  - the package-update hold scripts' SHA256 (Rocky `ab71de6c…`, f3
    `51584506…`, as expected) and podman's container lists (none in the
    default storage; zq3-r38's preserved w0 and zq3-r39's preserved w0
    and w1 are listed by name only from their own run storage);
- one run-day comparison (`scratch/runday-compare.sh`), rc 0 against
  these facts.

Nothing was written on a host. No VM was started, stopped or rebooted,
and no module, swap or mount changed. The staged files of zq3-r35 to
zq3-r39 and the preserved T7 containers (`hfs-zq3-zq3-r38-w0`,
`hfs-zq3-zq3-r39-w0`, `hfs-zq3-zq3-r39-w1`) were left alone. No key file
was opened, no `operator/` content was read, and no `stdout.log` with
release tokens was read.

| | |
|---|---|
| Cases that run, in order | T1, T2, T3, T4, **T7, T6**, T9, T10, T11, T8 (t25). T7 while `gbudget T7early` says GO, or after its STOP while `gbudget T7alone` says GO (145); T6 only after `t7_pass` exactly `True` or a T7 that never started, and only while `gbudget T6late` says GO; T9 only while `gbudget T9` says GO and behind its precondition (R38-3) |
| Deferred | T5 `mapped-pressure` (z64). T6b stays recorded as unsupported |
| Family mode | **live, `LiveFamilies` 92** (tx4) |
| Candidate | **the r39 rebuild `9cd7f951…`, reused** (daemon `597d6ad7…`, kernel `04b09fb2…`, exporter `4be8a0b9…`) |
| Volume | **new**: volume `864d5558-…`, sessions hfs0 (m0) `8bb5c73c-…`, hfs1 (m1) `4c26d8e4-…`; never an earlier run's (lv4) |
| Run timing | **2026-12-16 (Phase 5 by 21:25 UTC) or later** (facts of 2026-12-16 18:09:37Z). A later day has at least one nightly dnf run between these facts and the run; the [run-day refresh](#run-day-refresh) is a quick scripted comparison |

## What changed since zq3-r39

**Pin commit `3a1d23e1` → `8eca67b0`.** Every `tools/` change between
them, and what the fill did with it:

| Change | Files | In this fill |
|---|---|---|
| z35 (R39-1): bounded audit read | `pod_fixture.py` `c79847c5…` → `56a76ffa…` (with 045) | staged on Rocky; the sheet's T7 and Phase 3 text name the new exit codes; the pod template pins the new fixture |
| 045: T6/T7 timing | `pod_workload.py` `c714370f…` → `9415de7d…`; `guest-lock-probe.py` → `07dcf759…`; `rehearsal.py` `9760b7ce…` → `c9144ede…`; `guard-budget.py`; `p10-dryrun.py` | the T6 lock template has overall 400 s; T6's line is exactly 460 s and T7's run line 570-750 s; the rehearsal holds are 480 s (tool timeouts ≥ 900 s and ≥ 600 s); the pod rootfs digest is predicted anew (below) |
| 145: gate order | `guard-budget.py` → `88336df7…`; `p10-dryrun.py` `45950bd0…` → `3c59df08…`; `docs/lab/Run-sheet-passes.md`, `zq3-run-plan.md` | `sh/guard-budget.py` is a byte copy; block 8 is gated by `T7early`, the new "Phase-10 T7alone path" block by `T7alone`, block 7 by `T6late` alone; the budget table, the stop rules and the run log follow 145 |
| tests and docs | `test_pod_fixture.py`, `test_rehearsal.py`, `test_guard_budget.py`, `test_guest_lock_probe.py`, `test_build_fdescfs_window_artifacts.py`, `retained9p/README.md`, `Guest-lock-probe.md`, the r39 evidence README | run in the repository tests below; nothing staged |

`controller.py`, `guest.py`, `correlate.py`, `rocky_kernel.py`,
`host_snapshot.py`, `sheet-pass.py` and `fill-helper-pins.py` did not
move. `pins.json`'s `refill_r40.tools_against_r39_pin` holds every
old → new pair, and `make-pins.py` refuses any other set of moved tools.

**Facts (2026-12-16 18:09:37Z), against the zq3-r39 fill (12:41:17Z):**

| Fact | zq3-r39 fill | zq3-r40 fill |
|---|---|---|
| Rocky bhyve PID / lstart | 71172 / Wed Dec 16 08:43:08 2026 | **19070 / Wed Dec 16 14:42:11 2026** (zq3-r39's Phase 12) |
| Rocky boot ID | `d77841a9-…` | **`85d1853c-1a7b-4f2c-861a-fb0a00cb828a`** |
| UEFI vars | `c702b66e…` | **`715d4bee…`** (so a new argv record) |
| f3 modules | fdescfs 32, fusefs 33 | **fdescfs 33, fusefs 34** (zq3-r39's Phase 4) |
| dnf newest | #81 | #81 (unchanged; needs-restarting rc 0) |
| `authorized_keys` | `48ca9084…` | `48ca9084…` (mtime 14:41Z, bytes equal) |
| python3.9 / podman | `f52d9acc…` / `8ff437b3…` 5.8.5-6 | unchanged |
| other-netns PID (iormesh check, N1) | 772 | **766** (the PID is per Rocky boot; 142 processes read) |
| f3 swap / boot | 0 used / 1796721150 | unchanged |
| Rocky disk | / 46.6 GB free | / **46.56 GB free** (xfs); /home 5.2 GB free (97 %, no run path on it); /boot 327 MB free |

**Fill files, old → new** (all in `pins.json`'s
`refill_r40.moved_against_r39_fill`):

| File | zq3-r39 | zq3-r40 |
|---|---|---|
| argv record | `5847dbef…` | `254f9ba3…` (UEFI vars) |
| kernel plan | `0e0b9c84…` | `5c27b24a…` (run ID only; equal otherwise) |
| bootstrap template / filled plan | `3934477f…` / `9d56bed2…` | `b200ca98…` / `13ec0bdb…` |
| batch template / guard argv / pod template | `b8963315…` / `80a56a3b…` / `2d035f37…` | `ad7e4ffb…` / `35bb768b…` / `e6fb044a…` |
| lock-probe templates m0 / m1-T8 | `9e42acb7…` / `b68f145d…` | `17f463ef…` (overall 400) / `ab1c84ae…` |
| window pins | `54e1c6a9…` | `53b7675e…` (run ID only) |
| stage tarballs f3 / Rocky | `ccfa7dac…` / `e28a736f…` | `0a9c52b1…` / `d40d390c…` |
| `session.sh` / watcher | `03508988…` / `65b971a5…` | `51681cb0…` / `9df69f85…` (comments and paths) |
| bundle (generation / runtime config) | `10f4173f…` / `277ffd43…` | `fea530ba…` / `3cdd049c…` (fresh volume and sessions) |

`hfs-runtime-prep` (`602877ae…`), the signer (`91c8b49b…`) and the init
helper are byte-equal to the r39 fill's (`refill_r40.reused_byte_for_byte`).

**The pod rootfs digest is predicted, not measured.** zq3-r36's to
zq3-r39's Phase 3 measured `4591e6a2…` (83 entries). The manifest holds
the workload's digest twice (`workload_sha256` and the
`/hfs/pod_workload.py` entry with its size), so 045's workload moves it
although no Rocky file changed. `scratch/predict-pod-manifest.py`
re-digests zq3-r39's measured manifest with the new fixture's own code
and the snapshot's workload: **expected
`f1f26bd352d32d2d3bfa8dc098c8ec1c5e8f6a4ac99469714a83e70081552d40`, 83
entries.** Another digest on the run day is explained against zq3-r39's
entries before the build, as the sheet says.

**The zq3-r39 fill review's items:**
- **N1** (the other-netns PID): the sheet's iormesh text names this
  fill's PID 766 from these facts and says the PID is per Rocky boot.
- **Run-day items 2, 3 and 5** are in the sheet's text: the T9
  precondition's pods wait line carries its tool timeout (at least
  600 s), the w35 wait line its own (at least 180 s, right after the
  post-CALL OBSERVE and its `jq` line), and a cut or interrupted T7 run
  line is followed by the bounded, read-only "Phase-10 T7-cut wait"
  block before the T9 precondition.
- **D-1 and D-2** (memgate and the Phase 8 block 2a lines) use the
  nohup-and-poll form the sheet's rules give.

**Decisions taken under "always assume the default"** (recorded on
zq3):
- The package is a reflink copy of the r39 run root's, verified against
  its manifest; the window build is read in the r39 run root, not copied.
- `hfs-runtime-prep`, the signer and the init helper are reused, not
  rebuilt (same Go tree).
- The pod rootfs digest is the fill's prediction (above), not a
  measurement.
- Long sheet lines whose tool timeout could exceed the operator's shell
  limit use the nohup-and-poll form.
- The T7alone path is a separate sheet block, never mixed with block 8.

### The T7alone branch, checked by hand

`p10-dryrun.py` runs only the blocks named `Phase-10 block N`, so it
does not exercise the "Phase-10 T7alone path" block (145's review
noted this). The fill checked that block's lines by hand against
`docs/lab/Run-sheet-passes.md` and `tools/lab/guard-budget.py`
(`88336df7…`):
- **Run-sheet-passes.md** (the T7-early order paragraph): "`budgetok
  T7alone` when `gbudget T7early` said STOP with `then` `T7alone`",
  and "`budgetok T7run` on the run line". The block's request upload
  carries `budgetok T7alone`, and its run line keeps `budgetok T7run &&
  pneed t7-request`. The sha256, `sha` and `pgrant t7-request` lines are
  block 8's, unchanged. Block 8's own upload keeps `budgetok T7early`.
- **guard-budget.py:** `STEP_SECONDS["T7alone"]` 765, `CHARGED` T7alone
  alone, no extra seconds, so the latest start is 3600 - 300 - 765 =
  **+ 2535** (the sheet's comment and its budget table row say + 2535,
  42:15). `ON_STOP` is `T7early → T7alone → T6late → T9`. The gate's
  `then` after a `T7early` STOP is `T7alone` up to + 2535, then
  `T6late` up to + 2840, then `phase11`. After a `T7alone` STOP it is
  `T6late` or `phase11`. `then` never names `T9` after either STOP
  (T9's own gate, + 2310, may still say GO after a `T7early` STOP; the
  sheet never goes there before T7 had its chance); the block's comment
  says so, like block 8's.
- **The line cap:** a T7 started at + 2535 with a 750 s run line ends at
  + 3285, before the reserve at + 3300 (zq3-run-plan.md's table).
- **The gate file** is `$E/t7alone-budget.json`, apart from block 8's
  `$E/t7-budget.json`. The upload refuses an existing request file
  (`test ! -e`), so the two blocks can never both upload.
- `budgetok` reruns `gbudget` at the moment of the line
  (`session.sh`), so a `T7alone` GO that has gone stale fails closed.
- `scratch/budget-tests.py` runs the chains on the real tool: T7early
  STOP at + 2005 and + 2535 names `T7alone`, at + 2536 and + 2840
  `T6late`, at + 2841 `phase11`; T7alone STOP at + 2536 names `T6late`,
  at + 2841 `phase11`; T6late at + 2825 (a worst-case T7 from + 2004:
  + 750 + 71) is GO.

One sheet text was changed by the check: the T7alone gate comment now
marks `"then":"T9"` as kept in the tool but not reachable in practice,
as block 8's comment does.

### Fill review round 1 (GO AFTER B1 and B2), fixed

- **B1:** the T7alone hand check said T9 is never GO after either STOP;
  it now says `then` never names T9 (T9's own gate may still say GO
  after a `T7early` STOP).
- **B2:** the sheet's nohup form gave a capped line no end; the rules
  now give the capped form (`nohup timeout -k 5 CAP bash -c …` with a
  `wrapper rc=` line; CAP 750 for T7's run line in block 8 and the
  T7alone path, 460 for T6's line) and say what a cut means.
- **N1:** `pins.json`'s `high_water_mark.now` says T9 classified and T10
  FENCED as expected for zq3-r39, not "passed". **N2:** the sheet's
  `hpin` summary says the signer is the r39 fill's, reused. Neither
  text is covered by a pinned hash.

### Correctness notes from the fill's own checks

- The carried `make-pins.py` pinned the zq3-r36 prediction file in this
  fill's `scratch/`, which now holds the r40 prediction; it now reads the
  r36 fill's own file for the r36 history and this fill's for the new
  digest (`pm_r40`).
- Fill tests carried from zq3-r39 still named the 12:41Z facts files and
  PID 71172 (`p0b-swap-tests.py`, `r29-1-tests.py`, `r29-3-tests.py`,
  `text3-tests.py`, `helper-tests.sh`) and failed on the missing files;
  they now use the 18:09Z facts, PID 19070 and its lstart, and pass.
- `budget-tests.py` carried r39's numbers (T7 615, T6 300, T7early
  charged with T9); it now tests 145's tool (T7early 1296 s / + 2004,
  T7alone 765 / + 2535, T6late 460 / + 2840, the stop chains) and passes.
- `text3-tests.py`'s block 9 test compares the block with zq3-r28's; 145
  changed the comment of block 9's `gbudget T9` line ("dropped by
  priority (145)"), so the test now names that line as changed and
  checks that its command part equals r28's.
- The sheet's history kept r39's tool hashes (`c714370f…`,
  `c79847c5…`, `45950bd0…`, `9760b7ce…`) where a global substitution
  had moved them; they are restored as history.

## Checks

All checks ran on the workstation; the only host contact is named above.
Heavy steps ran in memory-capped scopes (`systemd-run --user --scope -p
MemoryMax=2G -p MemorySwapMax=0`, Python), with MemAvailable checked at
8 GiB or more first (about 26 GB). No scope was killed. All ran again
after the re-pin to `8eca67b0`.

- **Re-pin:** the snapshot equals `git archive 8eca67b0 docs internal
  tools`; `derive-templates.py` gives six byte-equal outputs; the stage
  rebuild gives identical tar hashes and trees; `verify-stage.sh` rc 0
  (35 pinned files match, paths equal zq3-r39's renamed).
- **Phase 10 dry run** (`p10-dryrun.py run $D`): `rc=0`, `"pass": true`,
  **49 lines**, no finding. The first line is `gbudget T7early`. It does
  not run the T7alone path (checked by hand, above).
- **`f3-csh-lint.py run-sheet.md session.sh`:** rc 0.
- **Step 8 gate** (`scratch/step8-sheet40.py`): the 16 tests of
  `test_sheet_pass_step8.py` on the sheet's Phase 11 block 3 pass, and
  all six `$W restore` lines are gated.
- **Sheet text tests** under `unshare -rn` in a 2G scope:
  `text4-tests.py` 12 tests OK; `text3-tests.py` 15 tests OK with
  `R3_README` this published README.
- **Helper pins (0y4):**
  - `fill-helper-pins.py refresh`: three template pins rewritten;
  - `check`: `25 helpers, 4 pins, 0 findings`;
  - `requests`: `"pass": true`.
- **Helpers** (`scratch/helper-tests.sh`, `scratch/helpers-run.sh`):
  every "must pass" passes and every "must refuse" refuses, on zq3-r31's
  and zq3-r34's real records. New negative: the r39 fill's lstart
  refuses.
- **T9 precondition helper** (`scratch/t9-quiesced-tests.py`): ALL-OK,
  12 cases (new: zq3-r39's real pre-ARM and post-quiesce OBSERVEs, exit
  0 each).
- **Guard budget** (`scratch/budget-tests.py`): ALL-OK, 55 checks.
- **N1 gate** (`scratch/gate-tests.py`): ALL-OK.
- **Lock-probe templates** (`scratch/lock-probe-check.py`): both filled
  templates pass the committed `guest-lock-probe.py`; case 151 refuses;
  m0 overall 400, m1 240.
- **Fill tests**, under `unshare -rn`: `p0b-swap-tests.py` (31),
  `mem-floor-tests.py`, `evpick-tests.py`, `r29-1-tests.py` (8),
  `r29-2-tests.py` (12) and `r29-3-tests.py` (7) all pass.
- **Live family mode:** `scratch/family-mode-check.py` 0 findings;
  the watcher test 9/9 PASS.
- **Plans and negatives** (`scratch/check-plans.sh`,
  `scratch/pod-negatives.py`, `scratch/boot-fdattr-negatives.py`):
  - the unfilled bootstrap template refuses and the filled plan passes;
  - every older candidate refuses at `controller.py check`;
  - pod: the template is accepted; v35's `c79847c5…`, h25's
    `682cdfcb…` and older fixture pins refuse; `check_runtime` accepts
    this fill's, zq3-r39's and zq3-r38's templates on the #81 facts and
    refuses zq3-r37's;
  - bootstrap fd_attr negatives refuse, zq3-r39's kernel plan (the same
    candidate, another run ID) among them;
  - the guard argv equals `bootstrap.py`'s.
- **Window pins** (`scratch/window-pins.sh`): equal to zq3-r39's renamed
  pins; this run's artifacts fill; the r38, r35, r32 and older sets and
  the modules-loaded state refuse.
- **Hash lists:** the 27 `hpin` entries of `session.sh` and `okpin`
  check OK, and the 15 `sha256sum` lines of the sheet's Phase 0 list
  check OK.
- **Run-day comparison:** `runday-compare.sh`, then `runday-diff.py`:
  **rc 0**, 0 `CHECK` lines, every verdict OK (#81, today's stamp, boot
  `85d1853c-…`, PID 19070 with its lstart, modules 33/34, both hold
  hashes, no zq3-r40 container, swap 0).
- **Repository tests at `8eca67b0`**: [below](#repository-tests).
- **Fresh volume (lv4):** `make-pins.py` checks the volume and session
  IDs against every earlier run's, zq3-r39's included.
- **Private and public sheet and README:** `cmp` equal.
- **Secrets:** `gitleaks` on the branch (see the commit). The public
  directory holds only this README, the sheet, `pins.json` and the
  public facts. `scratch/secret-scan.py` was **not run**: it reads the
  host private keys from the runtime config, and this fill opens no key
  material.

### Repository tests

Run in the worktree at `8eca67b0` (clean), each in a 2G scope, with
`python3 -B`:
- `tools/lab/retained9p`: `python3 -B -m unittest`: 639 tests, OK (1
  skipped), rc 0 (`scratch/ut-retained9p.out`);
- `tools/lab`: `python3 -B -m unittest discover -s . -p 'test_*.py'`:
  688 tests, OK (3 skipped), rc 0 (`scratch/ut-toolslab.out`).

## Open risks

The risks of the zq3-r39 fill stand where zq3-r39 did not retire them
([r39 README](../20261216-zq3-r39-filled-plan/README.md#open-risks)).
zq3-r39 retired its R1 (the daemon ran: step 1a, READY, `usable`) and
R2 (m0 held no lease before T9).

What is new or moves to the front:
- **R1, T6's lock work has not run since zq3-r36, and never on this
  kernel.** zq3-r37 stopped at T1, and T6 was unrun in zq3-r38 and
  zq3-r39 (after T7). The guest kernel `04b09fb2…` booted in zq3-r38
  and zq3-r39, but T6's lock probe never ran on it, and 045's 400 s
  overall budget has never run on the lab. T6's line is exactly 460 s
  with 0 s of margin to the reserve when it starts at + 2840.
- **R2, T7's guest steps.** z35 fixes R39-1's evidence read, but only
  zq3-r39 ran T7 to its end on the guest. A T7 failure leaves T6 unrun,
  which keeps the mark where it is. The steps no stock preflight
  covers (the m0 bind mount, the `sit0` rule on the booted kernel, w1's
  joins, crun's device/BPF setup on the guest kernel) passed once in
  zq3-r39; a repeat is not proven. 045's longer workload (390 s) and run
  line (up to 750 s) have never run.
- **R3, w35's fence is unexercised in a failure.** In zq3-r39 the T9
  precondition was met and T10's quiesce left no lease, so w35's fence
  of a silent observation-lease holder never fired outside T10's
  expected FENCED. A `fenced` recall row or `Fenced` above 0 outside
  T9/T10 is a finding (x35's rows record it).
- **R4, the matrix budget margin is thin.** On the r39 timeline T7early
  has 744 s of spare (r36's: 542 s), T6late 1374 s, T9 359 s (r36: 158
  s); the matrix would end around + 2172 (r36: + 2374). The line caps
  leave 15 s between a worst-case T7 from T7early's latest start and
  T6late's latest start, and 0 s at T6's end. Both caps hold only if
  the line is cut at its cap: in the nohup form the wrapper carries
  `timeout -k 5 CAP` (the sheet's rules, review B2). The gates decide at run
  time; a slow run drops T9-T11 first, then T6, then T7.
- **R5, the T7alone branch never ran.** Checked by hand only (above);
  the dry run does not reach it.
- **R6, the pod rootfs digest is a prediction.** If Phase 3 measures
  another digest, it is explained against zq3-r39's entries before the
  build; a dnf transaction that replaced a rootfs file would explain it.
- **R6b, a hung T6 or T7 line in the nohup form.** Since review B2 the
  sheet's capped nohup form ends T7's run line at 750 s and T6's line at
  460 s (`wrapper rc=124` or `137`: T7 cut, run the T7-cut wait, T6
  unrun; T6 cut, T6 UNCERTAIN, never run again). Without that wrapper a
  hung line would eat T6's slot or the Phase 11 reserve.
- **R7, R37-1 may repeat.** Unchanged: an `eagain-exit` line names a
  guest `EAGAIN`; a release failure stops the matrix (225); no
  `stdout.log`, and `wall_ns` is not the error time.
- **R8, run timing and Rocky's incarnation.** The run is on 2026-12-16
  (Phase 5 by 21:25 UTC) or later. Any Rocky restart (a new PID 19070,
  lstart or boot) or an f3 reboot before the run needs a new fill.

## Reviewer checklist

1. The facts in `pins.json`, `session.sh`, `sh/p5-recheck.py`,
   `sh/p1-f3.sh`, `sh/n1-gate.py`, `sh/p0b-swap.py`'s callers and the
   sheet agree with [facts/](facts/) (`20261216T180937Z`): PID 19070,
   lstart `Wed Dec 16 14:42:11 2026`, boot `85d1853c-…`; UEFI vars
   `715d4bee…`; modules fdescfs 33, fusefs 34; dnf #81; f3 boot
   1796721150.
2. **The candidate is `9cd7f951…`, reused** (daemon `597d6ad7…`, kernel
   `04b09fb2…`/`067fae10…`, exporter `4be8a0b9…`); the kernel plan equals
   zq3-r39's but for the run ID.
3. **145:** block 8's `gbudget T7early` comment and its `then` rules, the
   "Phase-10 T7alone path" block (checked by hand above), block 7's
   `gbudget T6late` (T6 alone, + 2840), T9's gate and "dropped by
   priority (145)", the budget table and the stop rules.
4. **045:** T6's lock template (overall 400), T6's line exactly 460 s,
   T7's run line 570-750 s, the 480 s rehearsal holds and their tool
   timeouts, the PM expectation `f1f26bd3…`.
5. **z35:** the T7 and Phase 3 text name the new exit codes (an
   unreadable audit log after the mark is `t7_pass` false, exit 1).
6. **The zq3-r39 review's items:** N1, run-day items 2, 3 and 5, D-1 and
   D-2's nohup form.
7. **Pin commit `8eca67b0`:** every `tools/` change since `3a1d23e1` is
   in the table above; `9f522ffb` → `8eca67b0` moves no pinned file.
8. Every moved hash is in `pins.json`'s `refill_r40`.
9. The grep accounting below.
10. The run-day refresh expects #81, boot `85d1853c-…`, PID 19070 and
    modules 33/34.
11. No key material or token is in the commit, and `operator/` was never
    opened.

## Grep accounting

The published sheet, `pins.json` and this README (all three also the
private fill's, which equal them) were searched for `zq3-r39`, `zq3-r38`,
`zq3-r37`, zq3-r39's volume and session IDs (`34ca8a6a`, `5b9613a3`,
`675fb88b`), the guard-root word `zq3r39`, the r39 run root
`hfs-xz3-20261216-r39`, the provisional pin `9f522ffb`, the word
"provisional", and the old values:
- the r39 pin `3a1d23e1`; PID 71172, boot `d77841a9`, UEFI vars
  `c702b66e`;
- the r39 tool hashes `c79847c5` (pod_fixture), `c714370f`
  (pod_workload), `45950bd0` (p10-dryrun), `9760b7ce` (rehearsal),
  `9c53b72d` (guard-budget);
- the old fill hashes `5847dbef`, `0e0b9c84`, `3934477f`, `9d56bed2`,
  `b8963315`, `80a56a3b`, `2d035f37`, `9e42acb7`, `b68f145d`,
  `54e1c6a9`, `ccfa7dac`, `e28a736f`, `03508988`, `65b971a5` and
  `036d7ec2`.

Hit counts in the sheet / `pins.json` (this README's hits are its change
tables, the T7alone check and this section):
- `zq3-r39` 157 / 57, `zq3-r38` 56 / 18, `zq3-r37` 30 / 7;
- `3a1d23e1` 4 / 2, `9f522ffb` 3 / 1, `71172` 2 / 1, `d77841a9` 2 / 1,
  `c702b66e` 1 / 2, `zq3r39` 1 / 1;
- `c79847c5`, `c714370f`, `45950bd0` and `9760b7ce` 1 each in the sheet
  (history restored); `9c53b72d` 1 / 2;
- every old fill hash 0 in the sheet and 1 or 2 in `pins.json`
  (`refill_r40`'s old → new pairs and the helper-pin refresh lines);
- `34ca8a6a` 0 / 1 (`pins.json`'s list of volumes never reused);
  `5b9613a3`, `675fb88b`, `hfs-xz3-20261216-r39` and "provisional" 0.

Every hit is history:
- **the sheet:** "New for zq3-r40" names the r39 pin and 145's reviewed
  head `9f522ffb` (equal bytes, lines 13, 2112 and 3487); "New for
  zq3-r39" (now history) names `3a1d23e1`, the run ID `zq3-r39`, its
  guard root and Rocky incarnation (lines 2176-2205); the r39 evidence
  link `xz3-20261216-r39` (the candidate's own); the r39 fill's facts
  (line 2929) and the UEFI vars history (line 5022); the run-day items
  of the zq3-r39 and zq3-r38 fill reviews; R38-1 to R38-3 and R39-1;
- **`pins.json`:** `refill_r40`'s old → new pairs and the r39 pin, the
  facts history, the volume list, the candidate's `superseded` and
  refusal texts;
- **this README:** the change tables (old → new) and the text above.

**Executable lines carry no old path, ID or hash:** the old run ID,
guard root, volume, PID, boot and fill hashes occur in no code block
line outside comments. A stale value would also be refused by:
- `p10-dryrun.py`;
- `fill-helper-pins.py check`;
- the `hpin` and Phase 0 hash lists (`sha256sum -c`, all OK);
- the stage verification;
- the candidate, kernel-plan and window negatives.

## Run-day refresh

The facts are of 2026-12-16 18:09Z. **The run is on 2026-12-16 (Phase 5
by 21:25 UTC) or later.** Rocky's `dnf-automatic` runs every night at
22:55 UTC (the t35 hold keeps `kernel*`, `podman*` and `crun*`). A run
on a later day has at least one nightly run between these facts and the
run, and the newest transaction may then be #82 or later. Do not rely on
the nightly run having found nothing: the run day compares, quickly and
by script.

**Run-day notes for zq3-r40:**
- **145's gates:** record every `gbudget` verdict and its `then`. A
  `T7early` STOP with `then` `T7alone` runs the "Phase-10 T7alone path"
  block in place of block 8, never both. A T9 STOP after T7 and T6 is
  the priority working: record T9, T10 and T11 "dropped by priority
  (145)", then T8 by its own budget line and Phase 11.
- **045's line limits:** T7's run line gets a tool timeout of 570-750 s,
  never more; T6's line exactly 460 s. A cut or interrupted T7 run line
  is followed by the bounded "Phase-10 T7-cut wait" block before the T9
  precondition.
- **z35:** an unreadable audit log after the mark is `t7_pass` false
  (exit 1), a T7 finding, not a harness refusal.
- The zq3-r39 run-day notes stand: the T9 precondition (never kill,
  `podman rm -f` or unmount to meet it), w35's wait of at least 70 s
  before T9's re-read, timings only from token-safe monotonic output
  (never ctrl-run `stdout.log`), every `eagain-exit` line is a finding,
  T11 is reported on its basis, Phase 11 step 4b's `dmesg` must start at
  `[    0.000000]`. The run-day items of the zq3-r39 and zq3-r38 fill
  reviews are in the sheet's run-day section.

**Every run follows this one order**, the same as in the
[run sheet](run-sheet.md):
1. **That day's dnf stamp:** the nightly run (22:55 UTC the evening
   before) has stamped the run day's local date.
2. **Phase 0.** Also `git diff --stat 8eca67b0f011900d992393ed1a06acb7171823da <main> -- tools/ internal/controlledruntime/probe docs/lab/f3-host-known_hosts docs/lab/rocky-known_hosts docs/lab/zq3-fdescfs-window`:
   it must be empty or show tests and docs only.
3. **Read-only facts, for comparison only,** against the fill's facts.
   Save them outside `$E`. They are never Phase 1 records, so no `p1begin`
   and no `memgate`.
4. **Any update or new fill that a difference needs, then its review**
   (below). With no difference, there is nothing to do here.
5. **Phase 0 again.**
6. **The fill's review has passed** (145's gate is met; Paul's standing
   approval; no per-run GO). The operator key is copied only after it.
7. **Phase 0b** (the skip at 0 used, otherwise the one swap cycle,
   behind its own `p1begin`), **then a new Phase 1** (`p1begin` first), **then
   Phase 1a straight away.** A difference found here stops the run; start
   again at step 1.

**Step 3, the quick comparison (about 1 minute, read-only, workstation
bash):**

```bash
D=/home/paul/tmp/claude/hfs-xz3-20261216-r40/zq3-r40-fill
bash $D/scratch/runday-compare.sh $D/runday-$(date -u +%Y%m%d)        # same read-only batches as the facts, pinned keys; refuses an existing directory or one under evidence/ or facts/
python3 -I -B $D/scratch/runday-diff.py $D/runday-$(date -u +%Y%m%d); echo rc=$?
```

`runday-diff.py` prints each facts file as `SAME` or `CHANGED`. In a
changed file each line is either `expected` or `CHECK`. These count as
`expected`:
- clocks, uptime, memory and disk figures;
- the timer and journal lines;
- process counts and the other-netns PID;
- the stamp's mtime and its bare date line;
- the launch facts' own collection processes;
- zrepl's transient `zfs` processes and zombies.

Then it prints nine verdicts:
- dnf newest is #81;
- the stamp is today's local date;
- Rocky's boot ID is `85d1853c-…`;
- bhyve PID 19070 has its lstart (`Wed Dec 16 14:42:11 2026`);
- the module ids are 33/34 (fdescfs 33, fusefs 34);
- the Rocky and f3 hold scripts are `ab71de6c…` and `51584506…`;
- no zq3-r40 container is in Rocky's default podman storage;
- swap is 0 used.

**rc 0 (no `CHECK` line, every verdict OK) means no difference: go to
step 5.** The fill's own trial gave rc 0. Read the `CHECK` lines against
this table:

| Read again (step 3) | If it differs from the fill | Pins that change |
|---|---|---|
| `dnf history` newest transaction (#81) | **#82 or later: stop for the small reviewed update below**, even if nothing pinned changed | `sh/n1-gate.py` (`FACTS_TOP`) and the sheet's N1 lines; then `session.sh` (its `hpin`); then `session.sh`'s hash in the sheet and in `pins.json`; then the checks again. hpin refuses a stale pin |
| the upgrade stamp | it must read the run day's local date | none (Phase 1 requires that day's stamp) |
| running kernel against the grub default | **the kernel split** (the transaction installed a `kernel` package): under Paul's standing approval the orchestrator may reboot Rocky cleanly onto it; then a new fill and its review | the kernel plan (stock default), the argv record, `session.sh` (`STOCK`, `RPID`, `RLSTART`, `NG`), `p5-recheck.py`, `p0b-swap.py`, the stage tarballs |
| `python3.9` SHA256 (`f52d9acc…`) | a reviewed update | its pin in Phases 1, 3 and 4 and the observer's interpreter pin; the pod rootfs digest is then not the predicted one |
| `podman`, `crun`, `conmon`, `seccomp.json` (SHA256 and NEVRA; podman `8ff437b3…`, 5.8.5-6) | a reviewed update | `pod/pod-request.TEMPLATE.json` (derived again), then `fill-helper-pins.py refresh` (never by hand), then `hpin`, `session.sh`'s pin, `pins.json` |
| Rocky's PID (19070), start time (2026-12-16 14:42:11Z) and boot ID (`85d1853c-…`) | a Rocky restart: a new fill and its review | as for the kernel split, without the kernel plan |
| `authorized_keys` hash (`48ca9084…`) | stop: the safest default (no run), recorded on zq3 | its pin in Phases 1, 4, 5x and 12 |
| `needs-restarting` (rc 0 at the facts) | another service or a kernel: a reviewed update | none (recorded) |
| the iormesh check (Phase 0 block 2) | a finding line (exit 1): the run waits, and the orchestrator coordinates | none |

On f3 the same step reads the boot time, the VM list, the modules, swap,
memory, the UEFI vars and `ssh`:
- **an f3 reboot or changed UEFI vars (`715d4bee…`):** a new fill and its
  review. Changed UEFI vars also need a new argv record. After an f3
  reboot both modules are gone, which changes D1 and Phase 1a;
- **a changed pod runtime or f3 `ssh`:** update the affected template or
  plan and its pins, then get it reviewed;
- **changed tools or workstation `ssh`:** follow the sheet's plan-revision
  or refill rule, then get it reviewed;
- **a module state other than both loaded, or swap in use after Phase
  0b:** the stops in Phase 1 apply;
- **iormesh VMs on f3, or an iormesh run inside Rocky:** the run waits and
  the orchestrator coordinates. The sheet never touches them.

**Step 4, the small reviewed update when dnf #82 (or later) changed
nothing pinned.** Enter it only when all of these hold; anything else
follows the table:
- the `dnf newest transaction is #81` verdict says `DIFF` and every other
  verdict says `OK`;
- the only `CHECK` lines are in `rocky-upgrade` and `rocky-dnflast`:
  - the new top dnf row(s) and the bottom row(s) they push out of the
    three-row list;
  - in `rocky-dnflast`, the new transaction's `Transaction ID`,
    `Begin time` and package lines replacing #81's;
- none of the new transaction's package lines names a pinned package
  (`kernel*`, `python3*`, `podman`, `crun`, `conmon`,
  `containers-common`);
- the `needs-restarting` lines are unchanged (no `CHECK` line there).

Then:
1. Record `rocky 'dnf history info <ID>'` (read-only) beside the
   comparison.
2. In `$D/sh/n1-gate.py` set `FACTS_TOP = (<ID>, "<YYYY-MM-DD HH:MM>")`
   from the new top row, and its comment.
3. In `$D/scratch/make-session40.py`, change the header text so that
   `session.sh`'s comment stays true (name `FACTS_TOP` for dnf #<ID>).
   Then:
   - `mv $D/session.sh $D/scratch/session.sh.before-<ID>`;
   - `python3 -I -B $D/scratch/make-session40.py $D/session.sh`. It
     rebuilds `session.sh` with the new `n1-gate.py` hash in `hpin` and
     prints the new hash.
4. In `$D/run-sheet.md`, replace:
   - the old `session.sh` hash (Phase 0 block 1 and the session-setup
     summary);
   - the "#81" expectations (header list, N1, Phase 1's
     `p1-upgrade.json` line).

   In `$D/make-pins.py`, update the #81 texts to #<ID>. Then
   `mv $D/pins.json $D/scratch/` and `python3 -I -B $D/make-pins.py
   $D/pins.json`.
5. Update the checkers to #<ID>:
   - in `$D/scratch/runday-diff.py`, the verdict's `"81"` and its label;
   - in `$D/scratch/gate-tests.py`, the default `top` row of `up()` and
     the "#81" labels.

   Then run these again; all must pass:
   - `scratch/gate-tests.py`;
   - `fill-helper-pins.py check $D` and `requests`;
   - `f3-csh-lint.py run-sheet.md session.sh`;
   - `p10-dryrun.py run $D`;
   - the sheet's Phase 0 block 1.
6. Publish the changed `run-sheet.md`, `pins.json` and this README with
   the diff, and get it reviewed before step 5 of the order.

A second Phase 1 needs `p1begin` and a new label. Never reuse passes, `EA`,
window plans, boot entry IDs or readings from an earlier attempt.

The N1 gate refuses a Phase 5 start sooner than 35 minutes after the
nightly run, and later than 21:25 UTC on the run day. Phase 2 does not
start before then either. **The sheet's fixed UTC cutoffs assume winter
time (EET, UTC+2).**

## Inputs

[pins.json](pins.json) holds the full hashes. The main ones:

| Input | SHA256 |
|---|---|
| Pin commit / tools snapshot | `8eca67b0f011900d992393ed1a06acb7171823da` |
| `controller.py` / `guest.py` / `correlate.py` / `pod_fixture.py` / `pod_workload.py` | `6d979a9c…` / `bdfd9ffe…` / `31421d12…` / **`56a76ffaca1ce0b922af13b9796cc9343012d9cc2c539d1331d36338a7173bc3`** / **`9415de7d72bee192462b623f9272496e54f6d4e7994a874bd6787a77a699f69f`** |
| `rehearsal.py` / `p10-dryrun.py` / `guard-budget.py` / `guest-lock-probe.py` | `c9144ede…` / `3c59df08d2f0a359917a30e81a6da31bf04992b826f3e94bfd36e9da3e2240cb` / **`88336df7c945a255afcc83e12bfe22111999424140b0bb35de76411b89595bef`** / `07dcf759…` |
| Candidate manifest | `9cd7f9511f3c48b450f07751624fc377ffbff3ccb6c2334b3471a9ed4f55b716` (reused) |
| Daemon / kernel / exporter | `597d6ad7161cbbf820f43504c7fe846c614eb1f00b0db58bee6ee24eca835fcd` / build ID `04b09fb2…`, bzImage `067fae10…` / `4be8a0b9…` |
| `controlledruntime.test` / `fdescfs-namespace` | `a6d29576…` / `3dd8f2cf…` |
| `hfs-runtime-prep` / signer | `602877ae…` / `91c8b49bd69331262958977791e8f226ae38b0d9845578cd1acf7a2d29e1bd42` (the r39 fill's) |
| Spec / generation | `94ed718d…` (LiveFamilies 92) / `fea530ba…` |
| Bundle: runtime config / request template / volume-init | `3cdd049c…` / `d30345c0…` / `6c031763…` |
| Argv record | `254f9ba3fdfaead8e956b6ec9be268497af7873ce621c73f6207ed092362855a`, args `0b9a26b6…` (UEFI vars `715d4bee…`) |
| Kernel plan | `5c27b24ac0edb75ea36c64b3891697183c3a19c403c904763710208aa00e4912` (stock default `5.14.0-741.35.1.el9_9`) |
| Bootstrap template / filled plan | `b200ca98…` / `13ec0bdb…` |
| Batch template / guard argv / pod template | `ad7e4ffb…` / `35bb768b…` / `e6fb044a…` |
| Lock-probe templates m0 / m1-T8 | `17f463ef…` / `ab1c84ae…` |
| Window pins | `53b7675e…` |
| Staging tarballs f3 / Rocky | `0a9c52b18304d3044edc72164c70a7708c00c48ededc849022e34986a0cc3efa` / `d40d390ca6bbf2498d83f8c67856321843da9a09719afa1ba26b7b26cf9a402e` |
| `session.sh` / watcher / T9 helper | `51681cb0ee82987df7091bdd4e948f3384f8e1ae6118c6b7f50d08a16827e473` / `9df69f85…` / `e1e00c13…` |
| Pod rootfs manifest (expected, predicted) | `f1f26bd352d32d2d3bfa8dc098c8ec1c5e8f6a4ac99469714a83e70081552d40` (83 entries) |
| Rocky `authorized_keys` | `48ca9084…` (unchanged) |

The private keys, the runtime config and the tarballs are never
committed. The operator key path is
`/home/paul/tmp/claude/hfs-xz3-20261216-r40/zq3-r40-fill/operator/operator-signing-key`.
The bundle's request template names this path. The `0700` directory was
never opened by the fill. The orchestrator copies the key there only
after this fill's review passes, and removes the copy in Phase 12 block 3
and on every stop path after the copy.
