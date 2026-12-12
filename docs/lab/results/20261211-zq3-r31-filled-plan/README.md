# zq3-r31 filled run inputs (2026-12-11)

[Run sheet](run-sheet.md) · [Pins](pins.json) · [Phase 1 facts](facts/) ·
[Run plan](../../zq3-run-plan.md) · [Run-sheet passes](../../Run-sheet-passes.md) ·
[zq3-r30 fill](../20261211-zq3-r30-filled-plan/README.md) ·
[zq3-r30 record](../20261211-zq3-r30/README.md) ·
[r31 candidate](../../../../tools/integration/artifacts/evidence/xz3-20261211-r31/README.md)

These are the run inputs for `zq3-r31`, the thirty-first attempt of zq3:
Phases 0 and 1 of the [run plan](../../zq3-run-plan.md) only, made on the
workstation from the pin commit `6302d385f4f44a06b3ccab555303878cf2589d2d` (on `main` `bf7cfd2`). The tools
snapshot is the pin commit itself. **The candidate's baseline is
`bf7cfd2`**; no unmerged branch is in it. **qx4 is not part of this run:**
`bf7cfd2` is `main` before qx4 (vv4 S3 on the host, with the N3 fix) was
merged as `a67be66` later on 2026-12-11. That merge changes daemon
source, so a candidate built from it would have another daemon; it
changes nothing under `tools/`, so the tools snapshot is unaffected.

**The run took place on 2026-12-12: [zq3-r31 record](../20261212-zq3-r31/README.md).**
T1 passed; T2 `sync` failed on a refused VIEW_ACK (R31-1), so T3 to T11
and T8 did not run; the guest tick rate measured 1.0000. See the
[addendum after the run](#addendum-after-the-run-2026-12-12). The text
below is the fill as it was reviewed and updated for the run day.

**Paul gave the GO for zq3-r31 on 2026-12-11 21:19 UTC**, after this
fill's review. It confirmed both proposals of the sheet and extended
one of them ([below](#proposals-confirmed-by-pauls-go)). The sheet and
this README were then brought up to date for the run day
([Run-day update](#run-day-update)); a fresh reviewer reviews that
update before the run.

**This is a fill for review. Nothing here ran on f3 or Rocky.** The only
host contact was one set of read-only observations (the facts below,
which include one read-only run of the repository's iormesh check). No
VM state changed, nothing was written on a host, and no key file and no
`operator/` directory was opened. A separate reviewer checks this fill,
and a separate operator runs it.

**Purpose of the run:** the whole matrix, on a guest kernel whose jiffies
follow the clock (1y4, finding R30-3). zq3-r30 passed T1 to T4 and then
lost T6 to T11 to a fill defect (R30-1).

| | |
|---|---|
| Cases that run, in order | T1, T2, T3, T4, T6, T7, T9, T10, T11, T8 |
| Deferred | T5 `mapped-pressure` (z64): it runs zero times. T6b stays recorded as unsupported |
| Family mode | legacy: nothing in this fill sets the optional live-family bound (check "family mode" below) |
| Volume | new: the bundle was generated for this fill, and the sheet refuses an existing staging prefix (lv4) |
| Run timing | this fill is for a run on 2026-12-12 or later, so at least one nightly dnf run of Rocky lies between these facts and the run ([Run-day refresh](#run-day-refresh)) |

## Run-day update

**Paul's GO (2026-12-11 21:19 UTC),** after this fill's review, as the
orchestrator relayed it: **(a)** the rule for a pinned helper that
refuses inside the window: yes; **(b)** GO condition 3 (the memory
rule): yes, a short Phase 5 re-estimate does not stop the run and Phase 6
stays the hard gate, **extended to the swap-skip path**; **(c)** a fresh
reviewer agent reviews this update before the run; **(d)** the candidate
as built (`b30c2d27…`). The GO is used at step 6 of the run-day order,
after (c)'s review and a clean second Phase 0.

**What changed in the sheet** (no command line of a host changed; pins
unchanged):
- **GO condition 3** applies after either Phase 0b path: Phase 5 step 1c,
  Checklist A, the header and the run-log line. A `True` re-estimate is
  recorded with its shortfall; only a missing or malformed value stops
  before `select`. The `p0b-cycled|p0b-skipped` line stays as a record.
- **Both proposals are marked "confirmed by Paul 2026-12-11 21:19 UTC"**
  (header, rules, "New for zq3-r31", Phase 0, Phase 8 block 4's note,
  Phase 5); their fallback text is dropped, and the doc's own wording in
  the helper-refusal rule is marked as history.
- **Phase 1a:** the `p1a-unloaded` grant is behind `p1ok &&` again, as in
  zq3-r30; the run-log template names the three `p1ok` lines (the
  r30-worded "p1ok GO at Phase 1a's grant" line is corrected).
- **Phase 12 block 3 (the operator key copy removal) is named on every
  stop path after the key copy:** Phase 0b, Phase 1, Phase 1a, Phases 2
  and 3, Phase 4 (step 0, the memory stop, step 1a, the window failure),
  Phase 5 (the nightly-gate abort, step 1, Checklists A and B, a failed
  `stop-rocky`), Phase 6, Phase 7, the Phase 11 restore-refusal rows and
  every other stop in Phases 8 to 11, U3; plus one rule in Recovery.
- **Clock lines:** T4's block writes `tick-wall-after-t5-p10.txt` and
  Phase 11 step 1c writes `tick-wall-after-t5-p11.txt`, so a Phase 10
  clock line whose guest line never ran cannot make step 1c's clock line
  refuse under `set -C`. Phase 8 checks six absent names. The sheet and
  the run-log template say which clock reading pairs with which guest
  sample (`-p11` if step 1c ran its two lines, otherwise `-p10`). Step
  1c's two "ONLY if" comments name the `test -e` check line, and a new
  sentence after T4's block says what an empty `tick-rate-after-t5.txt`
  means (the line ran but got no sample: a finding, no rerun).

**Run-day facts** (read-only, 2026-12-11 23:10:04Z, after Rocky's
nightly dnf run; same commands, pinned host keys and snapshot as the
fill's facts batch; saved outside `$E`; public copies in
[facts/](facts/) with the stamp `20261211T231004Z`):

| Fact | Fill (15:16:13Z) | Run-day read (23:10:04Z) |
|---|---|---|
| Rocky dnf newest transaction | #78 (2026-12-11 00:55, 40 packages) | **#78, unchanged**: the nightly run at 22:55 UTC found nothing to update (it ran with `f3s-dtail` disabled, as its journal says) |
| Rocky upgrade stamp | 2026-12-11 | the run day's date (2026-12-12, the earliest planned run day), written 00:55:05 EET |
| Rocky running kernel / grub default / `saved_entry` / `next_entry` | `741.33.1` / same / same / empty | unchanged; `needs-restarting -r` rc 0 |
| Rocky bhyve PID / lstart / boot ID | 20270 / 13:51:50Z / `c714e3c6-…` | unchanged |
| Rocky `python3.9`, pod runtime (hashes and NEVRAs) | `f52d9acc…`, zq3-r30's | unchanged (the pod-runtime file is byte-identical) |
| Rocky `authorized_keys` | `48ca9084…`, 657 bytes, two keys | unchanged (byte-identical file) |
| iormesh check | rc 0, clean | rc 0, `iormesh-check: clean` (142 processes read) |
| f3 boot | 1796721150 | unchanged |
| f3 modules | `fdescfs.ko` id 25, `fusefs.ko` id 26, no fuse/fdesc mount | unchanged (byte-identical file) |
| f3 swap | 0 of 2,097,152 KiB used | unchanged: Phase 0b's skip stays the expected path |
| f3 VMs, `/dev/vmm` | `rocky` Running (20270), all others Stopped; `rocky` | unchanged |
| f3 UEFI vars | `f14ad925…` | unchanged |
| f3 `ssh`, Phase 4 step 0 system and python3.12 library hashes | `6a9e5573…`, zq3-r30's | unchanged (byte-identical files) |
| f3 memory (pages) | free 2,738,697, inactive 121,808, active 268,806, wired 887,955; ARC 2,853,333,240 bytes | free 2,637,898, inactive 408,623, active 66,629, wired 902,903; ARC 2,852,656,408 bytes (`c_min` unchanged): free + inactive + reclaimable ARC 2,696,683 pages above the 917,504 floor; a record only |

Only the time, memory, disk and process-list fields differ. Two notes,
neither a fact of the table: the launch facts list the interfaces in
another order (`tap0` before `wg0`; only the set counts), and f3's
`sshd` listener, `node_exporter`, `dserver`, `wg-quick` and `uptimed`
run with new PIDs since the fill (f3 did not reboot). **So nothing needs
the dnf #79 re-pin or a new fill:** `sh/n1-gate.py`, `session.sh` and
`pins.json` are unchanged. On the new records `n1-gate.py phase1`
reports `dnf_unchanged: true` with the new stamp (rc 0); `gate` at
23:10Z said STOP only because it was less than 35 minutes after the
00:55 local run, as designed.

**Checks of this update** (workstation, 2G scopes): `fill-helper-pins.py
check` (24 helpers, 4 pins, 0 findings) and `requests` (pass) with both
the snapshot's and `main`'s copy; `f3-csh-lint.py` on the sheet and
`session.sh` rc 0; the step-8 test on the sheet 16 OK, six restore lines,
all gated; `test_sheet_pass_lines` and `test_sheet_pass` 64 OK; the
fill's gate tests 24 OK and budget tests 32 OK; and the fill's sheet tests
on this sheet: Phase 0b and 1a 29 OK, the text tests 15 and 12 OK, R29-1
to R29-3 8, 12 and 7 OK, `evpick` 11 OK. The independent reviewer checked
the non-dnf sheet changes (part 1): OK, no blocker; its three wording
notes and the empty-file sentence are in this update. **The review of the
whole update (part 2) comes before the run.**

## Candidate

Package `/home/paul/tmp/claude/hfs-xz3-20261211-r31/package`, built on
2026-12-11 from `main` `bf7cfd28af69b52c5dd5f767adf7d9e68061a3e6`, which
is also its repository baseline (no `inputs/repository-changes.patch`).

| Part | SHA256 | Since the r30 candidate `3b349df5…` |
|---|---|---|
| Manifest | `b30c2d27948951655c1c0540ca2f4eced7e50ab1a6a1c75e6a1f6b3974bda291` | new |
| Guest kernel `linux/bzImage` (`6.1.190-hfs-xz3`) | `c95c5de8c4eaad627ac8811c22bb2c35fdaf1b7de38b462638fb5f0c3f00aa15` | rebuilt: 1y4's config (a one-shot tick), rx4 and zx4 (patches 0003, 0004, 0005) |
| `linux/vmlinux` (GNU build ID `feefd6ba43170c214290cd563bbc877e7b45edf3`) | `5d5eca9ce3dcdcff728c3d51cea0ebedc2fd4a5a7c7b1c46355ca2738a54f321` | r30 build ID `d121fed2…` |
| `linux/System.map` | `0a848d3733293de9a7891b7130484b7fe17070539f7d76f785d2b99b7de90f6d` | changed |
| `linux/Module.symvers` | `32929a84469157139d1e151c3fdc3b62e00409c7f812a6b22f120e829ac62564` | three exports added (`hrtimer_resolution`, `get_cpu_idle_time_us`, `get_cpu_iowait_time_us`), none removed; 4,629 CRCs changed with the config |
| `linux/config` | `1a4d2db111827e261349060b23a5e763da6f2bcf0d2b904898c2a16f50f4efb5` | changed (`692ed3fa…` from r21 to r30); the five modules have new bytes too |
| CGO daemon `freebsd/hfs-controlled-runtime` | `26d1f3a7b1fd1206611b0eb96b17f4d45470e0652ede07db67a886c63a19c5f5` | rebuilt twice from `bf7cfd2`: **the same bytes as r30's**, which zq3-r30 ran |
| Native exporter `freebsd/bhyve` | `4be8a0b9f4c61ed204f8ed7b306f5d6196ec19e4e3e6b2ecff5d3c9a5d51448e` | reused byte for byte (no owned lib9p input changed) |
| Window test `controlledruntime.test` | `f4def3d3690e2993121e48c3e4acea00e04ae477cb7dd58d9e87acf950c6b6d7` | rebuilt with the daemon (its tests changed) |
| Window helper `fdescfs-namespace` | `ac0c3bbb9cfe2d5ad53c4a01fb7396aa9de8a4247562e6ef945e90ef594ca5b8` | rebuilt; stripped it is still `7872b1b4…` |

- **The resolved kernel config has a one-shot tick:**
  `CONFIG_TICK_ONESHOT=y`, `CONFIG_NO_HZ_IDLE=y`,
  `CONFIG_HIGH_RES_TIMERS=y`, `CONFIG_HZ=250`, and `CONFIG_HZ_PERIODIC`
  is not set. `kernel.py` checks this (`TICK_REQUIRED`) and refuses a
  periodic config. The config fragment is `ae1cd44e…`.
- **Two kernel builds at the same O path were byte-identical**
  (`compare_kernel.py`), and the ABI negative controls refused. No stage
  hit a bound and no build needed a resume.
- **Two forced daemon builds and the window build's cross-check gave the
  same daemon bytes.** The two window builds were byte-identical.
- `assemble.py` admitted the manifest, the independent `admit.py` passed,
  and `check_candidate.py` refused every mutation (26 controls, each refused for the expected reason).
- **The guest suites ran on the r31 tree before this fill was called
  ready** ([Checks](#checks)).
- The details are in the
  [candidate evidence](../../../../tools/integration/artifacts/evidence/xz3-20261211-r31/README.md).

## What this fill does about R30-1 to R30-4

| Finding of zq3-r30 | What prevents it here | What observes it here |
|---|---|---|
| **R30-1** a pinned helper (`sh/p10-requests.py`) carried the previous run's template pins and refused in Phase 8, with Rocky already stopped | The fill order of [Run-sheet passes](../../Run-sheet-passes.md#helper-pins-before-the-window-0y4-r30-1): templates first, then the helpers, then `fill-helper-pins.py refresh` (it rewrote that helper's three pins, which were still zq3-r29's), then `hpin` and `pins.json`. `fill-helper-pins.py check` and `requests` pass on this fill ([Checks](#checks)). Every `sh/*` helper that can run without the lab was run at fill time | Phase 0 block 1 runs `check` and `requests` again behind `hpin`, before the GO is used. If a helper still refuses inside the window, the new rule and its per-case table say which steps may still run (confirmed by Paul's GO, below) |
| **R30-2** the runtime exited 0 with its native mount still listed | Nothing prevents it: this is the designed stop (2y4). The sheet now words Phase 11 step 8's native unmount as a **required** step, and every window restore still needs the pass `p11-unmounted` (pu4) | Step 8's check and recheck files. Since 3y4/4y4 the restore tool also reads the mount table before its one shot; Phase 11 has a table of its refusal messages and what the operator does for each |
| **R30-3** the guest's tick counter ran at 0.68 to 0.95 of its nominal rate | The guest kernel is built with a one-shot tick (1y4), so jiffies follow the clocksource | The three tick-rate lines (fv4) stay. A workstation `date +%s.%N` line now runs right before each guest line. Expected: `verdict=ok`, ratio 0.98 to 1.02, tick devices `mode=1` with `hrtimer_interrupt`. A `slow` verdict is a finding, not a stop |
| **R30-4** observations at Rocky's next stock boot (boot list, the LSM line, `tmpfiles-clean`) | Nothing in this fill changes them; they are not caused by the run's inputs | The sheet says where each is read after the run: Phase 12's `journalctl --list-boots` line, the `LSM: initializing` line at Phase 9, and `p11-guest-tmpfiles.txt`. None is a gate |

## What changed since the zq3-r30 sheet

Each row names the finding or task it answers. The sheet's own section
"New for zq3-r31" has the operator's view of the same list.

| Change in the sheet | Answers |
|---|---|
| Candidate `b30c2d27…`: new kernel `feefd6ba…`; the daemon `26d1f3a7…` and the exporter keep their bytes. Phase 4 step 1a qualifies the daemon again, as in every run | R30-3 (1y4), rx4, zx4 |
| **Phase 0 block 1 ends with the two `fill-helper-pins.py` lines** of Run-sheet passes (`check`, and `requests` on the synthetic batch plan), behind `hpin`; its `sha256sum -c` list also pins `fill-helper-pins.py`, `rocky-iormesh-check.sh` and `fdescfs-window.py` | R30-1, 0y4 |
| **The rule "A pinned helper refuses inside the window"** with its per-case table, verbatim from Run-sheet passes, in "Rules that apply throughout". Phase 8 block 4, T9 and T10 refer to it. It names the third kind of refusal that the zq3-r30 sheet had no rule for | R30-1, 0y4; r30 record (sheet gap) |
| **The iormesh check is the repository's `rocky-iormesh-check.sh`** (pinned) in Phase 0 block 2 and in Phase 5 block 5. The private `sh/p0-iormesh.sh` is gone, so `hpin` lists twenty-four helpers and the sheet's helper count says so | 0y4; r30 fill review (helper count) |
| **Phase 1a unloads both modules again** (`fdescfs.ko` id 25, `fusefs.ko` id 26, left by zq3-r30): zq3-r29's lines, each `kldunload` behind `p1ok`, the pass `p1a-unloaded` from the `kldstat` taken afterwards. D1, Phase 1's expectations and the run-log template say "both loaded" | fact; r30 fill review (run-log template) |
| **Phase 5 step 1c, the re-estimate after the drain (GO condition 3)**: block 4a takes it into `p5-mem-2.txt` and `p5-estimate-2.json`, the names zq3-r30's operator used. A short one stops nothing after either Phase 0b path (Paul's GO, below); Phase 6 stays the hard gate | r30 record; coordinator |
| **Phase 11 step 8 is worded as required.** The restore's `pneed p11-unmounted` gate is unchanged, and the repository's step-8 tests pass on this sheet | R30-2, 2y4, pu4 |
| **Phase 11 has a table of `fdescfs-window.py restore` refusals** (`a19bd9ec…`): a message that ends with `nothing dispatched` has not spent the one shot; each row says what the operator does | 3y4, 4y4 |
| **Tick rate:** the three lines are unchanged; one local `date +%s.%N` line before each guest line (`tick-wall-before-t1.txt`; `tick-wall-after-t5-p10.txt` in T4's block or `tick-wall-after-t5-p11.txt` in Phase 11 step 1c, since the run-day update); Phase 8 requires all six evidence names absent; the expected verdict is `ok` | R30-3, 1y4, fv4 |
| **Phase 12 block 3 removes the operator key copy** (`rm` of the one file, by whoever placed it, then a listing that must not show it) | r30 record (sheet gap) |
| **T6 and T8:** each `guest-lock-probe.py` block names the request file it needs and says the lines have never run on a real host; T9's and T10's "run T8" apply only if T8's request exists | r30 record (never-run lines), R30-1's table |
| "retainwait CASE" paragraph: its heading no longer carries a review-round tag | r30 fill review |
| N1 gate still expects dnf **#78**; Rocky PID 20270 and lstart `13:51:50` in `NG`, `p5-recheck.py`, `p0b-swap.py` and the pass functions; f3 boot time 1796721150; UEFI vars `f14ad925…` | facts |
| Phase 0b is expected to take its **skip** (swap 0 used at the facts) | fact |
| The Phase 3 pod digest is **expected to be zq3-r30's `add5bdcc…`** if no dnf transaction replaces a rootfs file before the run; recorded, not required | fact |
| Execution notes from the zq3-r30 run | R30-1 to R30-4 |

**Not changed:** the pass functions (lq4), the T6 and T8 command lines
(9r4), the Phase 11 archive functions (br4) and `evpick` (1u4), the au4
memory rule, the dnf stop, the guard, the budgets (Phase 9 215 s, T4
1101 s, recomputed: the worst-case sum is still 6719 s) and every case's
command lines.

## Proposals confirmed by Paul's GO

The fill marked both as "to be confirmed by Paul at the GO". The sheet
now marks both "confirmed by Paul 2026-12-11 21:19 UTC" and has dropped
their fallback text, which can no longer apply.

1. **A pinned helper refuses inside the window: confirmed.** The rule
   lets the steps that need neither the helper nor its output still run,
   by the table in the sheet. **This widens what the zq3-r30 sheet
   allowed** (that sheet stopped the matrix).
2. **GO condition 3: confirmed and extended to the swap-skip path.** A
   Phase 5 re-estimate that is short of the bar does not stop the run,
   whether Phase 0b cycled swap or took its skip, and Phase 6 stays the
   hard gate. The fill had left the skip path to zq3-r29's rule (a short
   re-estimate stops before `select`); Paul's extension removed that
   case.

## Phase 1 facts (2026-12-11 15:16:13Z)

Read-only, with pinned host keys (`docs/lab/f3-known_hosts`),
`StrictHostKeyChecking=yes`, no global known_hosts, one bounded batch per
file. Nothing was written on f3 or Rocky. No peer session held f3 for a
window at that time. The [public facts](facts/) are zq3-r30's set, with
the iormesh reading now the output of the repository's check; the Rocky
Phase 1 batch, the raw iormesh listing and the stderr files stay private.

**f3:**
- boot `1796721150` (2026-12-08 09:12:30 UTC), unchanged since zq3-r30;
  `rocky` Running (PID 20270); every other VM Stopped;
- **`fdescfs.ko` (id 25) and `fusefs.ko` (id 26) are loaded**, left by
  zq3-r30, with no fuse or fdesc mount: Phase 1a unloads both;
- **swap 0 of 2,097,152 KiB used**: Phase 0b's skip;
- memory: free 2,738,697 pages, inactive 121,808, active 268,806, wired
  887,955; ARC 2,853,333,240 bytes (`c_min` 527,494,912). Free is above
  the 262,144-page floor; free + inactive + reclaimable ARC is 2,510,832
  pages above the 917,504 floor (1,943,001 above it without the ARC);
- the r31 staging, window and guard-root paths are absent; f3
  `/usr/bin/ssh` `6a9e5573…`, unchanged;
- **UEFI vars `f14ad925…`** (`33cdc3e8…` at the zq3-r30 fill; Rocky has
  booted since); `rocky.conf` unchanged;
- the five python3.12 library hashes equal zq3-r30's (file hash
  `4a3141d6…`).

**Rocky:**
- **PID 20270, lstart `Fri Dec 11 13:51:50 2026` UTC**, boot ID
  `c714e3c6-…`: zq3-r30's Phase 12 started it;
- **running kernel = grub default = `saved_entry` =
  `5.14.0-741.33.1.el9_9`**, `next_entry` empty, `boot_indeterminate=0`,
  `needs-restarting -r` rc 0;
- Enforcing; no `hfs-xz3` boot file or `/etc/homelabfs`;
  `authorized_keys` `48ca9084…` (657 bytes, two keys); python3.9
  `f52d9acc…`, as at the zq3-r30 fill;
- stamp `2026-12-11`; newest dnf transaction **#78** (2026-12-11 00:55
  EET), as at the zq3-r30 fill. The pod runtime hashes and NEVRAs equal
  zq3-r30's, so the pod pins did not move;
- **iormesh (`rocky-iormesh-check.sh`, its first run on the real
  Rocky):** exit 0, `iormesh-check: clean`. No `/opt/iormesh-*`
  directory, no iormesh process (144 processes read), no named network
  namespace, and the 15 loaded eBPF programs are systemd's. The script
  parsed every listing as written, so there is no finding against it.

## Run-day refresh

The facts above are of 2026-12-11 15:16Z. **Rocky's `dnf-automatic` runs
every night at 22:55 UTC**, the next time on 2026-12-11, before any
possible run day. So the dnf-dependent facts of this fill are expected to
be stale on the run day, and this section says exactly what is read again
and which pins a difference changes.

**Every run follows this one order**, the same as in the
[run sheet](run-sheet.md):
1. **That day's dnf stamp:** the nightly run (22:55 UTC the evening
   before) has stamped the run day's local date.
2. **Phase 0.** Also `git diff --stat 6302d385f4f44a06b3ccab555303878cf2589d2d <main>` over the tools: it
   must be empty, or show tests and docs only.
3. **Read-only facts, for comparison only,** against the fill's facts.
   Save them outside `$E`. They are never Phase 1 records, so no `p1begin`
   and no `memgate`.
4. **Any update or new fill that a difference needs, then its review**
   (below). With no difference, there is nothing to do here.
5. **Phase 0 again.**
6. **Paul's GO.** The operator key is copied only after it.
7. **Phase 0b** (the skip at 0 used, otherwise the one swap cycle,
   behind its own `p1begin`), **then a new Phase 1** (`p1begin` first), **then
   Phase 1a straight away.** A difference found here stops the run; start
   again at step 1.

**What the run day must read again on Rocky, and what each result
changes:**

| Read again (step 3) | If it differs from the fill | Pins that change |
|---|---|---|
| `dnf history` newest transaction (#78 at the fill) | **#79 or later: stop for a reviewed update**, even if nothing pinned changed. Likely for this fill | `sh/n1-gate.py` (`FACTS_TOP`) and the sheet's N1 lines; then that helper's line in `session.sh`'s `hpin`; then `session.sh`'s hash in the sheet's Phase 0 list and in `pins.json`; then `fill-helper-pins.py check` and `requests` and the gate tests again. hpin refuses a stale pin |
| the upgrade stamp | always differs: it must read the run day's local date | none (Phase 1 requires that day's stamp) |
| running kernel against the grub default | **the kernel split** (the transaction installed a `kernel` package): Paul must approve a reboot of Rocky. Then a new fill and its review | the kernel plan (stock default), the argv record, `session.sh` (`STOCK`, `RPID`, `RLSTART`, `NG`), `p5-recheck.py`, `p0b-swap.py`, the stage tarballs |
| `python3.9` SHA256 (`f52d9acc…`) | a reviewed update | its pin in Phases 1, 3 and 4 and the observer's interpreter pin; the pod rootfs digest is then no longer expected to be zq3-r30's |
| `podman`, `crun`, `conmon`, `seccomp.json` (SHA256 and NEVRA) | a reviewed update | `pod/pod-request.TEMPLATE.json` (derived again), then `fill-helper-pins.py refresh` (`sh/p10-requests.py` pins that template; never by hand), then `hpin`, `session.sh`'s pin, `pins.json` |
| Rocky's PID, start time and boot ID | a Rocky restart: a new fill and its review | as for the kernel split, without the kernel plan |
| `authorized_keys` hash (`48ca9084…`) | stop and ask Paul | its pin in Phases 1, 4, 5x and 12 |
| the iormesh check | a finding line (exit 1): the run waits, and the orchestrator coordinates | none |

On f3 the same step reads the boot time, the VM list, the modules, swap,
memory, the UEFI vars and `ssh`:
- **an f3 reboot or changed UEFI vars:** a new fill and its review.
  Changed UEFI vars also need a new argv record. After an f3 reboot both
  modules are gone, which changes D1 and Phase 1a;
- **a changed pod runtime or f3 `ssh`:** update the affected template or
  plan and its pins, then get it reviewed;
- **changed tools or workstation `ssh`:** follow the sheet's plan-revision
  or refill rule, then get it reviewed;
- **a module state other than both loaded, or swap in use after Phase
  0b:** the stops in Phase 1 apply;
- **iormesh VMs on f3, or an iormesh run inside Rocky:** the run waits and
  the orchestrator coordinates. The sheet never touches them.

A second Phase 1 needs `p1begin` and a new label. Never reuse passes, `EA`,
window plans, boot entry IDs or readings from an earlier attempt.

The N1 gate refuses a Phase 5 start sooner than 35 minutes after the nightly
run. Phase 2 does not start before then either. **The sheet's fixed UTC
cutoffs assume winter time (EET, UTC+2).**

## Inputs

[pins.json](pins.json) holds the full hashes. The main ones:

| Input | SHA256 |
|---|---|
| Candidate manifest | `b30c2d27948951655c1c0540ca2f4eced7e50ab1a6a1c75e6a1f6b3974bda291` |
| `hfs-runtime-prep` / signer | `6fc99be2…` / `7d1e05f1…` (go1.27.4 at `6302d385f4f44a06b3ccab555303878cf2589d2d`, `vcs.modified=false`; two builds of each were identical) |
| `controller.py` / `rocky_kernel.py` / `correlate.py` | `5fef82fb…` / `db87a2e0…` / `8e685ac8…` |
| `guest.py` (the batch `probe_sha256`) | `e436ae72…`, unchanged |
| `argv.py` (exporter pin) | `361999e4…`, unchanged |
| Spec | `edd79c71…` (zq3-r30's, renamed; legacy family mode) |
| Bundle: runtime config / request template / volume-init | `f623d33e…` / `3d420d5d…` / `b5046ac5…`; sessions hfs0 `fc575e67-…`, hfs1 `8f8a9ac1-…`; volume `6b2e977a-…` |
| Argv record | `ffbd539b…`, args `1819cc09…` (UEFI vars `f14ad925…`) |
| Kernel plan | `79d28321…` (stock default `741.33.1`) |
| Bootstrap template / filled plan | `82a754b6…` / `e64fd9ff…` |
| Batch template / synthetic check copy (not a pin) | `212625f9…` / `787bf21c…` |
| Guard argv | `00d0c6a7…` |
| Pod template | `f94b02d9…` (runtime pins equal zq3-r30's) |
| Lock-probe templates m0 / m1-T8 | `0cf96221…` / `06064473…` (`guest-lock-probe.py` `5c594ab9…`) |
| Window pins | `a27eb29a…` |
| Tools snapshot `$S` | `git archive` of the pin commit (`repo_commit` in pins) |
| `sheet-pass.py` / `f3-csh-lint.py` / `guest-tick-rate.sh` | `506c67d0…` / `f3ef59e3…` / `eba8b9d8…` |
| `fill-helper-pins.py` / `rocky-iormesh-check.sh` / `fdescfs-window.py` | `3f847f3e…` / `bdf7f0c1…` / `a19bd9ec…` |
| `native-test-guard.py` | `ab646cf9…`, unchanged |
| Staging tarballs f3 / Rocky | `8afda451…` / `7cf2b9b7…` |
| `session.sh` / watcher | `414ddb4e…` / `6cc0cc26…` |
| `p10-requests.py` (pins refreshed, R30-1) / `p1-f3.sh` | `db2db898…` / `95f1f8db…` |
| `p0b-swap.py` / `p0b-cycle.sh` | `e0a12d01…` / `1ef094eb…` |
| Rocky `authorized_keys` (R29-3) / its facts excerpt | `48ca9084…` / `1702ff54…` |
| `n1-gate.py` / `p4-observer.py` / `p5-recheck.py` / `guard-budget.py` | `97046250…` / `a34a6d96…` / `5e5069ed…` / `2d1bef2c…` |

The private keys, the runtime config and the tarballs are never committed.

## Signing and run-time fills

As in the [zq3-r30 fill](../20261211-zq3-r30-filled-plan/README.md#signing-and-run-time-fills),
with these values:
- the watcher `6cc0cc26…` signs only the two exact commands in
  `pins.json` (`bootstrap.signer_enroll` and `signer_bind`), and only with
  the signer `7d1e05f1…`;
- the operator key path is
  `/home/paul/tmp/claude/hfs-xz3-20261211-r31/zq3-r31-fill/operator/operator-signing-key`.
  The fill never opened that directory or any key. The operator copies
  the key only after the fill review and the run GO, uses it only through
  `sign_watch.py`, and **removes the copy in Phase 12 block 3** (new in
  this sheet), after Phase 12's checks or, since the run-day update, on
  every stop path after the copy (each abort text names the block, and
  the sheet's Recovery section has the rule).

The run-time fills are zq3-r30's, with stock `741.33.1`, dnf #78, the two
module ids to unload (25 and 26), the 13:51:50Z incarnation, and daemon
`26d1f3a7…` in F3a (**required**). F1 (`6a9e5573…`) and F24 (`hfs_fdattr`)
are filled. `PM` is expected to be zq3-r30's `add5bdcc…` and is recorded,
not required.

## Checks

All ran on the workstation, with no host contact, under memory-capped
scopes (Python 2G, Go 6G, kernel 4G). No scope was killed.

- **Helper pins (0y4, R30-1), on this fill, after `pins.json` and the
  sheet existed.** `fill-helper-pins.py refresh` had rewritten
  `sh/p10-requests.py`'s three pins before `hpin` was computed
  (`pins.json`, `helper_pins_0y4.refresh`). Then:

  ```
  $ python3 -I -B tools/lab/fill-helper-pins.py check FILL
  fill-helper-pins: 24 helpers, 4 pins, 0 findings
rc=0
  $ python3 -I -B tools/lab/fill-helper-pins.py requests FILL FILL/controller/batch-plan.SYNTHETIC-shapecheck.json
  {"m0_mount_id": 1, "m1_mount_id": 2, "pass": true, "scratch": "/home/paul/tmp/claude/fill-helper-pins-requests-n9tigtpe", "written": ["lock-m0.json", "lock-m1-t8.json", "pod-request.json"]}
rc=0
  ```

  The sheet's own Phase 0 block 1 ran as written (`scratch/p0-run.sh`):
  every line passed, including these two, the lint, `hpin`, `okpin` and
  the eleven-file `sha256sum` list.
- **Every `sh/*` helper was run at fill time where that is possible**
  (`scratch/helper-tests.sh`, `scratch/helpers-run.sh` and the tests
  below), on zq3-r30's real records:
  - **run to a pass on real inputs (19):** `n1-gate.py`,
    `p4-observer.py`, `p5-estimate.py` (both of zq3-r30's estimates, byte
    for byte), `p5-recheck.py`, `p6-admission.py` (byte for byte),
    `p9-ready.py`, `p9-observe.py`, `p9-timing.py` (byte for byte),
    `p10-argv.py`, `p10-requests.py` (the dry run above),
    `p10-admission.py`, `p10-baseline.py` (four baselines), `p10-seq.py`,
    `p11-fence.py`, `recalls.py`, `guard-budget.py`, `mem-floor.py`,
    `gate-pass.py`, `p0b-swap.py`;
  - **run to its designed refusals only (1):** `p10-retained.py`. It
    needs a run directory with a case awaiting correlation. On zq3-r30's
    finished run it refuses for that reason, and unrenamed for the
    superseded candidate. Its code is zq3-r30's (only the run ID
    differs), where it judged four real cases (open risk R10);
  - **cannot run on the workstation (4): they run on f3 only**
    (FreeBSD `sysctl`, `kldstat`, `vm`, `doas`, `swapctl`, `vmstat -z`).
    `p1-f3.sh` and `p4-libs.sh`: the facts batch sent the same command
    lines to f3 read-only, so they did run there. `p5-uma-stat.sh`:
    `sh -n` only; it is zq3-r30's file byte for byte apart from the run
    ID, and ran in zq3-r30. `p0b-cycle.sh`: `sh -n`, and it ran under
    tcsh with stub `doas`, `swapoff` and `swapon` in the Phase 0b tests;
    it is zq3-r30's file, where it ran for real.
- **Family mode:** `scratch/family-mode-check.py` exits 0. It read 101
  text files of the fill (spec, bundle JSON, plans, templates, requests,
  helpers, `session.sh`, `pins.json`, facts, staged files) and walked
  every JSON file's keys: the bound's field name occurs in none. The
  sheet holds it on two lines, both saying that nothing sets it. In the
  run's tools (`tools/lab` of the snapshot) it occurs on three lines, all
  comments (`controller.py`, `rocky_kernel.py`). Not scanned: binaries,
  the snapshot's Go source, docs and test suites (the repository defines
  the field there), and `keys/` and `operator/` (never opened).
- **The iormesh check on the real Rocky** (read-only, 15:16Z): exit 0,
  `iormesh-check: clean`
  ([output](facts/rocky-iormesh-check-20261211T151613Z.txt)). Every
  listing was parsed as written; no finding against the script.
- **Tools at the pin commit:** `tools/lab/retained9p` 461 OK,
  `tools/lab/directlaunch` 26 OK, `tools/lab` 595 OK (3 skipped),
  `tools/integration/artifacts` 64 OK, and
  `go test -p 1 ./internal/runtimeprep/... ./cmd/hfs-runtime-prep/...` ok.
- **Step 8 gate (pu4, 2y4):** `scratch/step8-sheet31.py` ran the
  repository's `tools/lab/test_sheet_pass_step8.py` on this sheet's
  Phase 11 block 3: **16 OK**. All six restore lines in the sheet are
  gated.
- **csh lint (cu4):** `f3-csh-lint.py run-sheet.md session.sh` exits 0
  with no finding.
- **Plans and negatives:** `argv.py verify` and `check-argv` pass on the
  record. The kernel plan passes; the r30 package (`3b349df5`) refuses
  (rc 2, "use the r31 rebuild"). The bootstrap template refuses and the
  filled plan passes; the r30 manifest and kernel plan, a missing
  manifest and seven older daemons refuse. The batch template refuses as
  designed and the synthetic copy passes; `3b349df5` (r30), `f4669d5f`
  (r29) and older candidates refuse. Guard argv equals `bootstrap.py`'s;
  the pod template passes and its seven malformed variants refuse.
- **Fresh volume (lv4):** `make-pins.py` stops if the bundle's volume ID
  or a session ID equals zq3-r30's. They differ.
- **Window (synthetic fills):** zq3-r8's real facts with the r31 hashes
  and the new controller fill; the r30 hashes (the same daemon, another
  helper) refuse, as do the r29 to r20 and xc4 hashes and facts with
  both modules loaded (f3's state before Phase 1a).
- **Staging:** `build-stage.sh` built both tarballs; all 35 extracted
  hashes matched their pins; a second `tar` run gave the same bytes.
  Against zq3-r30, sixteen sources changed:
  - **f3:** the two window artifacts, `fdescfs-window.py`, the argv
    record, volume-init and the runtime config (the daemon and the
    exporter did not);
  - **Rocky:** bzImage, System.map, config, the five modules, the kernel
    plan and `rocky_kernel.py`.
- **N1 gate:** 24 fixed-time checks, all as expected. With #78 still the
  newest transaction, a fresh Phase 1 on the day after the fill with that
  day's stamp is GO; a synthetic #79 gives `dnf_unchanged` false (`phase1` rc 3,
  `gate` STOP), as do a #75 and a #77 record; the fill day's records are
  refused on the next day; zq3-r29's own gate reports false on the #78 facts.
- **Guard budget:** 32 cases on zq3-r30's real journal, all as expected:
  its real Phase 9, T1 and T4 checks stay GO, Phase 9 is 215 s and T4
  1101 s, and every step is GO at its latest start and STOP one second
  later.
- **Helpers on real records** (`scratch/helper-tests.sh`): zq3-r30's
  process-observer record, renamed, passes (the same daemon bytes);
  unrenamed, and zq3-r29's with its daemon `1ff46ea3…`, refuse. The fence
  on zq3-r30's Phase 11 evidence and on zq3-r29's T2 owner snapshot
  (`fenced: false`), recalls (6 on zq3-r30's OBSERVEs), READY and batch
  fill (refuse the r30 run), admission (zq3-r30's T1 and T2 without
  failure; zq3-r29's failed T2 with its ETIMEDOUT line), `p5-recheck`
  (zq3-r30's inputs refuse for Rocky's start time only, and pass with
  this fill's), the lock-probe templates and the `NG` line. The watcher
  signed only the two exact requests with a fake signer, and the real pin
  refused the fake one.
- **Phase 0b and Phase 1a** (`scratch/p0b-swap-tests.py`, 29 OK): on this
  sheet. Each of Phase 1a's two `kldunload` lines is refused after a
  failed swapoff, swapon or post check, without Phase 0b, and with a
  forged or stale skip; both run after a complete cycle or a valid skip.
  This fill's own reading (0 KiB used) passes the pre-check as a skip.
- **`mem-floor.py`** 9 OK; **`evpick`** 11 OK.
- **zq3-r29's finding tests on this sheet** (private, no network, 2G
  scopes): R29-1 (library pins) 8 OK; R29-2 (tcsh and the lint) 12 OK;
  R29-3 (the two-key file through enrolment and both removals) 7 OK.
- **zq3-r28's text tests on this sheet and this README**
  (`text3-tests.py` 15 OK, `text4-tests.py` 12 OK). Four expectations
  were changed because this sheet changes them on purpose: step 1c
  stands where zq3-r30's optional GO condition stood; T9's refused-ARM
  path runs T8 only if T8's request exists; the iormesh line sends the
  repository's script; and the header may name the day after the fill as
  the earliest run day.
- **Guest harness suites on the r31 tree** (6G scopes, under the shared
  harness lock): `view`, `view-pressure`, `capture`, `requests`, `dirty`,
  `controlled`, `object-check` and `controlled-provider` all exit 0.
- **`controlled_received --scenario both` on the r31 tree:** exit 0
  on its first and only run (one copy, 2,874 s, in a 6G scope under the
  shared harness lock). Start rule: 1-minute load 1.90 and 1.20 on two
  readings 60 s apart, 25.6 GiB available; no other `go test` ran at its
  start or end. The fill's own unit tests and two small Go builds ran
  beside it for a few minutes, and it passed with them.
- **Secret scan** of the public directory and `gitleaks` on the branch:
  no host session private key is in the public directory or in the
  candidate evidence (`scratch/secret-scan.py`: both keys and their
  seeds, each as hex and base64; no private key block). **The scan was
  repaired for this fill:** it took the key fields for byte lists, but
  the bundle writes them as base64 strings, so the earlier fills' scans
  searched for no key. The repaired scan was also run on the zq3-r30
  fill and record with that fill's keys: no hit. `gitleaks` on the
  branch reports four `generic-api-key` hits, each a SHA-256 digest of a
  public file: `observer_key.py` (twice in `pins.json`) and
  `freebsd/libvmmapi.a` and `freebsd/libvmmapi_pie.a` (in the candidate's
  `reuse.json`).

## Open risks

- **R1 the dnf facts will be stale on the run day.** The next nightly
  run is before any possible run day, and the last three nights each
  wrote a transaction. Expect at least the reviewed N1 update of
  [Run-day refresh](#run-day-refresh); a new stock kernel means a reboot
  of Rocky with Paul's approval and a new fill.
- **R2 Rocky's incarnation may change before the run.** The fill pins PID
  20270, boot `c714e3c6-…` and UEFI vars `f14ad925…`. The iormesh
  session works inside Rocky. Any restart needs a new fill.
- **R3 the kernel `feefd6ba…` has never booted.** Phase 8 is its first
  boot, with a tick mode that no zq3 run has used. Guest waits counted in
  jiffies now end after their nominal time, so they end sooner than in
  zq3-r30. No budget or timeout of the sheet was changed for that. A wait
  that now ends at its written bound where zq3-r30 saw it pass is a
  finding to record.
- **R4 sheet lines that have never run on a real host:** T6's and T8's
  `guest-lock-probe.py` lines with their status, verdict and check
  files; everything in T7 and T9 to T11; Phase 5 block 4a; the three
  `date` lines; Phase 12 block 3; the failure-path restore blocks. T6
  last ran in zq3-r28, where it blocked (R28-1).
- **R5 there is no measured timeline past T4.** zq3-r30 measured T1 to T4
  (probes 192, 115, 137 and 48 s; releases 122, 85, 83 and 61 s; Phase 11
  began 1,182 s after the launch). `gbudget` alone decides whether each
  later case may start.
- **R6 the two confirmed proposals** (above) change what the operator
  does in two places: after a helper refusal of the third kind, and
  after a short Phase 5 re-estimate on either Phase 0b path. Phase 6's
  bar stays the hard memory gate; a failed bar is a clean stop through
  U3.
- **R7 iormesh.** The window stops Rocky. The check is read-only and only
  reports; the agreement with the iormesh session is the orchestrator's.
- **R8 f3's memory.** `active_based` was 0.38 GB above the bar at the
  facts, with Rocky up for only 85 minutes. The run day's reading will
  differ. Phase 6 decides after Rocky has stopped; a failed bar is a
  clean stop with its own restore block.
- **R9 the restore tool is new** (`a19bd9ec…`). Its pre-check ran only
  in the repository's tests. If it refuses in Phase 11, the sheet's
  table applies and nothing is forced.
- **R10 `p10-retained.py` could only be run to its designed refusals at
  fill time** (it needs a live retained case). Its code is zq3-r30's,
  where it judged four real cases.

## Reviewer checklist

1. **Paul's GO of 2026-12-11 21:19 UTC** and its four answers are
   stated in the sheet's header, its Phase 0 and here.
2. **Candidate:** the manifest and part hashes above equal `pins.json`
   and the [candidate evidence](../../../../tools/integration/artifacts/evidence/xz3-20261211-r31/README.md);
   the baseline is `bf7cfd2`; `controller.py` and `rocky_kernel.py` admit
   only `b30c2d27…` and refuse `3b349df5…`.
3. **Pin commit `6302d385f4f44a06b3ccab555303878cf2589d2d`:** only pins, their tests and docs changed
   against `bf7cfd2`; no Go source changed.
4. **Helper pins (R30-1):** `python3 -I -B tools/lab/fill-helper-pins.py
   check FILL` and `requests FILL PLAN` exit 0; the sheet's Phase 0 block
   1 holds the doc's two lines; the helper count sentence says
   twenty-four.
5. **The helper-refusal rule** equals the doc's text, says that it widens
   what zq3-r30 allowed, and is marked confirmed by Paul 2026-12-11
   21:19 UTC.
6. **GO condition 3** is marked confirmed by Paul 2026-12-11 21:19 UTC
   and applies after either Phase 0b path (Phase 5 step 1c, Checklist A,
   the header, the run-log line); only a missing or malformed value
   stops before `select`.
7. **Phase 1a:** both `kldunload` lines and the `p1a-unloaded` grant are
   behind `p1ok`; the grant reads the `kldstat` taken afterwards; the
   run-log template matches.
8. **Phase 11:** step 8 is required; every `$W restore` line starts with
   `pneed p11-unmounted && `; the refusal table matches
   `fdescfs-window.py`'s messages.
9. **Tick rate:** the three lines equal
   [Run-sheet passes](../../Run-sheet-passes.md#guest-tick-rate-fv4)
   byte for byte; the three `date` lines are local and each writes its
   own file; no step depends on a verdict.
10. **iormesh:** the Phase 0 and Phase 5 lines send
    `rocky-iormesh-check.sh` from the snapshot; nothing touches
    `/opt/iormesh-*`.
11. **Family mode:** `scratch/family-mode-check.py` exits 0; the sheet
    and this README hold the field's name only in sentences that say it
    is unset.
12. **Facts:** Rocky PID, lstart, stock kernel, dnf #78, UEFI vars, f3
    boot time and the module ids in `pins.json`, `session.sh` and the
    helpers agree with [facts/](facts/).
13. **Run-day refresh:** the table above matches the sheet's header
    rules.
14. **No key material** in the commit; `operator/` was never opened.

## Addendum after the run (2026-12-12)

Added with the [run record](../20261212-zq3-r31/README.md); the sheet,
pins and facts are unchanged.

- **The run was partial.** T1 `credentials` passed, was correlated and
  released. T2 `sync` failed as `dispatching-uncertain` (R31-1): the host
  refused both DRAINED VIEW_ACKs of the run's only ALL-scope recall. T3,
  T4, T6, T7, T9, T10, T11 and T8 did not run. Rocky was down from
  06:11:42Z to 06:28:27Z.
- **The fill's lines that ran worked as written.** Phase 0's helper-pin
  lines, the iormesh check, Phase 0b's skip path, Phase 1a's unloads with
  three `p1ok` lines, the six-absent-file check, the tick-rate and clock
  lines (`-p11` written, `-p10` correctly not), step 8 and the key copy
  removal. The helper-refusal rule and GO condition 3 / rule (b) were not
  exercised: no helper refused and both Phase 5 estimates reached the
  bar, so neither GO answer (a) nor (b) was needed.
- **R31-1's follow-up** is filed as tasks by4 (diagnostics, an
  `installed.py` retry, a guest.py terminal line; the fail-closed rule is
  kept) and cy4 (parked for Paul: whether a probe that did not run should
  still fence permanently).
- **The new kernel's ticks follow the clock:** ratio 1.0000, 1.0001 and
  1.0000, every tick device `mode=1` with `hrtimer_interrupt`.
- **One sheet defect:** the Phase 9 pattern `LSM: initializing` cannot
  match Linux 6.1.190, which prints `LSM: Security Framework
  initializing` (R31-4).
- **Do not reuse this fill.** Rocky's boot, PID and start time changed,
  and f3's modules are loaded again as `fdescfs.ko` id 26 and `fusefs.ko`
  id 27.
