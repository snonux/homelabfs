# zq3-r32 filled run inputs (2026-12-12)

[Run sheet](run-sheet.md) · [Pins](pins.json) · [Phase 1 facts](facts/) ·
[Run plan](../../zq3-run-plan.md) · [Run-sheet passes](../../Run-sheet-passes.md) ·
[zq3-r31 fill](../20261211-zq3-r31-filled-plan/README.md) ·
[zq3-r31 record](../20261212-zq3-r31/README.md) ·
[r32 candidate](../../../../tools/integration/artifacts/evidence/xz3-20261212-r32/README.md)

These are the run inputs for `zq3-r32`, the thirty-second attempt of zq3:
Phases 0 and 1 of the [run plan](../../zq3-run-plan.md) only, made on the
workstation from the pin commit `968128c6f7ea3082f200bae31cab16f860de3534` (on `main` `e3440e6`). The tools
snapshot is the pin commit itself. **The candidate's baseline is
`e3440e6`** (the cy4 merge); no unmerged branch is in it.

**There is no GO for zq3-r32 yet.** Paul gives or refuses it after this
fill's review, typed by him. His questions are
[below](#questions-for-pauls-go). The operator key is copied only after
that GO.

**This is a fill for review. Nothing here ran on f3 or Rocky.** The only
host contact was one set of read-only observations (the facts below,
which include one read-only run of the repository's iormesh check). No
VM state changed, nothing was written on a host, nothing was mounted on
Rocky, and no key file and no `operator/` directory was opened. A
separate reviewer checks this fill, and a separate operator runs it.

**Purpose of the run:** the whole matrix on a candidate whose daemon
records why a guest phase probe fails and retries one that did not
complete (by4, cy4: finding R31-1), in live family mode (tx4).
zq3-r31 passed T1, then T2 failed when one failed guest phase probe
fenced the guest admission for the rest of the run (R31-1).

| | |
|---|---|
| Cases that run, in order | T1, T2, T3, T4, T6, T7, T9, T10, T11, T8 |
| Deferred | T5 `mapped-pressure` (z64): it runs zero times. T6b stays recorded as unsupported |
| Family mode | **live, `LiveFamilies` 92** (tx4), the first lab run in it. The watcher refuses to sign an enrollment without the bound and Phase 8 checks it, so the run stops rather than run legacy |
| Volume | new: the bundle was generated for this fill (new sessions and volume ID), and the sheet refuses an existing staging prefix (lv4) |
| Run timing | for a run on 2026-12-12 (Phase 5 by 21:25 UTC) or later; on a later day at least one nightly dnf run of Rocky lies between these facts and the run ([Run-day refresh](#run-day-refresh)) |

## Candidate

Package `/home/paul/tmp/claude/hfs-xz3-20261212-r32/package`, built on
2026-12-12 from `main` `e3440e6f1fe8027ffccb6d9e35484411b204498e`, which
is also its repository baseline (no `inputs/repository-changes.patch`).

| Part | SHA256 | Since the r31 candidate `b30c2d27…` |
|---|---|---|
| Manifest | `349e7ec8dea9d819f05281211c2ec392346173a285d9b17f88c75fb4d98f8ef9` | new |
| CGO daemon `freebsd/hfs-controlled-runtime` | `b7b884b6aec0cfcc6b4a28b7c257b439f5187258205bc5ba1a45ddaf1fdcfda7` | **rebuilt twice from `e3440e6`, both builds equal; new bytes** (r31: `26d1f3a7…`): qx4, by4, cy4, tx4/1x4 |
| Guest kernel `linux/bzImage` (`6.1.190-hfs-xz3`) | `c95c5de8c4eaad627ac8811c22bb2c35fdaf1b7de38b462638fb5f0c3f00aa15` | **reused byte for byte**: nothing it is built from changed since `bf7cfd2` |
| `linux/vmlinux` (GNU build ID `feefd6ba43170c214290cd563bbc877e7b45edf3`) | `5d5eca9ce3dcdcff728c3d51cea0ebedc2fd4a5a7c7b1c46355ca2738a54f321` | reused |
| `linux/System.map` | `0a848d3733293de9a7891b7130484b7fe17070539f7d76f785d2b99b7de90f6d` | reused |
| `linux/Module.symvers` | `32929a84469157139d1e151c3fdc3b62e00409c7f812a6b22f120e829ac62564` | reused |
| `linux/config` | `1a4d2db111827e261349060b23a5e763da6f2bcf0d2b904898c2a16f50f4efb5` | reused (one-shot tick, 1y4); the five modules too |
| Native exporter `freebsd/bhyve` | `4be8a0b9f4c61ed204f8ed7b306f5d6196ec19e4e3e6b2ecff5d3c9a5d51448e` | reused byte for byte (no owned lib9p input changed) |
| Window test `controlledruntime.test` | `0d59d8715a8359f8c0692c8b7894bf45a675b4f79a60a14b30ba5fee74b2cf94` | rebuilt with the daemon (r31 `f4def3d3…`) |
| Window helper `fdescfs-namespace` | `5fc9aff8db61ddf3dd9b57552c7fa364326aaae26ff8c9570c6e89ceea12e5f7` | rebuilt; only DWARF differs, stripped it is still `7872b1b4…` |

**What is reused and why.** `git diff bf7cfd2 e3440e6` is empty over
`tools/integration/linux9p` outside `tests/` and `README.md`, over
`kernel.config` and every `tools/integration/artifacts/*.py` recipe, over
`tools/integration/lib9p`, and over `go.mod`/`go.sum`. So the kernel and
the exporter would be rebuilt from the same inputs; the r15 method reuses
them byte for byte. Before the reuse, `kernel-recheck.sh` reran the
kernel checks under the `e3440e6` tooling: `package.py check` and a full
`admit.py` of `b30c2d27`, `compare_kernel.py` of r31's two kernel builds
(its record equals the packaged `linux/clean-repro.json` byte for byte)
and the ABI negative controls (four refused; record byte-identical).
`stage-package.py` copied all 18 `linux/` files and 88 native files, each
checked against `b30c2d27`'s manifest. Details:
[candidate evidence](../../../../tools/integration/artifacts/evidence/xz3-20261212-r32/README.md),
with `reuse.json` and `kernel-recheck.json`.

- **Two forced daemon builds and the window build's cross-check gave the
  same daemon bytes.** The two window builds were byte-identical.
- `assemble.py` admitted the manifest, the independent `admit.py` passed,
  and `check_candidate.py` refused every mutation (26 controls, each refused for the expected reason).
- **The guest suites ran on the r32 tree before this fill was called
  ready**, `controlled_received --scenario both` included ([Checks](#checks)).
- The probe `installed.py` is new (`a9854c20…`, by4). The daemon embeds
  it, so `observer_key.py`'s `PROBE_SHA256` (new pin `b941600d…` in
  `okpin`) and the staged `installed.py` moved with it. `guest.py` changed
  too (the batch template's `probe_sha256` is `1ff0884d…`).

## What this fill does about R31-1 to R31-5

| Finding of zq3-r31 | What answers it here | What observes it here (no new gate) |
|---|---|---|
| **R31-1** a failed guest phase probe fenced the guest admission for good; its stderr was discarded, so the cause is unknown | The daemon carries by4 (exit status, a bounded stderr excerpt and a `GUEST_PROBE:<reason>` class for a failed probe; `installed.py` retries an unstable double read; guest.py writes a terminal line after a failed close) and cy4 (a probe that did not complete is retried once inside the caller's remaining deadline). The fail-closed rule stays: a failed retry still fences | Phase 9: the admission's `probe_retries` and `last_probe_retry` (`p9-probe-retries.txt`). Phase 11 step 1d: every `GUEST_PROBE` class in the saved evidence (`p11-guest-probe.classes`) and each OBSERVE's `fenced`, `refresh_error`, `probe_retries`, `last_probe_retry` (`p11-probe-retries.txt`). The fill ran that line on zq3-r31's evidence: it shows `obs-sync-fail.json` with `fenced` true, `refresh_error` UNAVAILABLE |
| **R31-2** the OBSERVE's admission fence and `p11-fence.py`'s transport fence were read as one | Nothing in the code: they are two fences | Phase 11 step 1d prints the admission fields next to the transport fence line |
| **R31-3** two expected guest retry lines during T1's release | nothing to change | the run-log lines for 3q4/5q4 and 2f4 stay |
| **R31-4** the Phase 9 pattern `LSM: initializing` cannot match Linux 6.1.190 | Phase 9 greps `LSM: Security Framework initializing`, and its expected text says why | the Phase 9 run-log line |
| **R31-5** zrepl timeout and an unclaimed f3 `pkg upgrade` (outside the run) | out of scope for the sheet; not touched | none |

## What changed since the zq3-r31 sheet

Each row names the finding or task it answers. The sheet's own section
"New for zq3-r32" has the operator's view of the same list.

| Change in the sheet | Answers |
|---|---|
| Candidate `349e7ec8…`: new daemon `b7b884b6…` (first qualification in Phase 4 step 1a); kernel `feefd6ba…` and exporter reused | R31-1 (by4, cy4), qx4, tx4 |
| **Live family mode:** Phase 0 block 1 requires `Views.LiveFamilies` 92 in the bundle's runtime config; the watcher `4fe9c8ac…` signs `sign-enroll` only for a proposal whose `Bounds` end with `"LiveFamilies": 92`; Phase 8 block 4 opens with two required `jq` lines on `work/proposal.json` and `work/signer-enrollment/enrollment.json`; Phase 8's expectations describe live mode | tx4; the brief's "stop rather than run legacy" |
| **Observation lines (no gate):** Phase 9's probe-retry line; Phase 11 step 1d's `GUEST_PROBE` classes and admission fields; run-log lines for live family rows (at most 93 per session), sessions that reached 93 rows (a sweep ran), Exited markers, family-bound refusals, and the probe retries | R31-1, R31-2, tx4/qx4 |
| **Phase 9's LSM pattern** is `LSM: Security Framework initializing` | R31-4 |
| **The GO record is now open questions** (Phase 0, "PAUL: final GO"): (a) helper-refusal rule, (b) GO condition 3 on both Phase 0b paths with Phase 6 as the hard gate, (c) live mode, (d) the candidate, (e) a run-day review. Where the zq3-r31 sheet said "confirmed by Paul", the r32 sheet says that the rule applies only once he confirms it again, and gives the fallback | brief: "mark which need Paul's confirmation" |
| Observer stage probe `installed.py` `a9854c20…` and `okpin` `b941600d…` | by4 |
| Phase 1a's two unloads with ids 26 and 27 (left by zq3-r31) | fact |
| N1 lines: the fill-day stamp 2026-12-12 and #78; a run on the fill day itself has no nightly run in between | fact |
| Rocky PID 9454 and lstart `Sat Dec 12 06:28:27 2026` in `NG`, `p5-recheck.py`, `p5-estimate`'s RSS line, `p0b-swap.py` and the pass functions; UEFI vars `6dab53c8…`; f3 boot time 1796721150 unchanged | facts |
| Phase 5's memory paragraph has this fill's reading | facts |
| Execution notes from the zq3-r31 run, and its fill-review note under its own run number | R31-1 to R31-5 |

**Not changed:** the helper-refusal rule's text and table, GO condition
3's text, the pass functions (lq4), the T6 and T8 command lines (9r4),
the Phase 11 archive functions (br4) and `evpick` (1u4), step 8 as a
required step (2y4, pu4), the restore refusal table (3y4, 4y4), the tick
and clock lines (fv4, 1y4), the key-copy removal on every stop path, the
au4 memory rule, the dnf stop, the guard, the budgets (Phase 9 215 s, T4
1101 s) and every case's command lines.

## Questions for Paul's GO

zq3-r31's answers of 2026-12-11 21:19 UTC are the proposal. None carries
over without his confirmation; the sheet gives each one's fallback.

1. **(a) The helper-refusal rule** ("A pinned helper refuses inside the
   window", with its per-step table): keep it? If not, a refusal of the
   third kind means Phase 11 at once.
2. **(b) GO condition 3, the memory rule:** a Phase 5 re-estimate that is
   short of the bar does not stop the run, after the Phase 0b cycle and
   after its skip alike; Phase 6 stays the hard gate. Keep it? If not,
   zq3-r29's rule applies (a short re-estimate stops before `select`).
3. **(c) Live family mode, `LiveFamilies` 92:** the first lab run in it.
   Confirm that this run uses it (the sheet cannot run legacy).
4. **(d) The candidate as built** (`349e7ec8…`): a new daemon whose probe
   retry has never run in the lab, on zq3-r31's kernel and exporter.
5. **(e) A fresh review of a run-day update**, if the run day needs one.

## Phase 1 facts (2026-12-12 10:05:31Z)

Read-only, with pinned host keys (`docs/lab/f3-host-known_hosts` with
`HostKeyAlias f3`, and `docs/lab/f3-known_hosts` for the guests),
`StrictHostKeyChecking=yes`, no global known_hosts, one bounded batch per
file; f3's tcsh got `sh` scripts on stdin. Nothing was written on f3 or
Rocky. **The peer session iormesh-fb could not be told beforehand:** the
message tool had no reachable agent of that name, so the observations
went ahead under the standing approval for read-only verification. The
iormesh check below found no series running. The
[public facts](facts/) are zq3-r31's set; the Rocky Phase 1 batch, the
raw iormesh listing and the stderr files stay private.

**f3:**
- boot `1796721150` (2026-12-08 09:12:30 UTC), unchanged; `rocky`
  Running (PID 9454); every other VM Stopped; `/dev/vmm` = `rocky`;
- **`fdescfs.ko` (id 26) and `fusefs.ko` (id 27) are loaded**, left by
  zq3-r31, with no fuse or fdesc mount: Phase 1a unloads both;
- **swap 0 of 2,097,152 KiB used**: Phase 0b's skip;
- memory: free 2,739,316 pages, inactive 320,597, active 69,061, wired
  887,110; ARC 2,841,463,800 bytes (`c_min` 527,494,912). Free is above
  the 262,144-page floor; free + inactive + reclaimable ARC is far above
  the 917,504 floor (the sheet's header has the figures);
- `zroot` 341 GB free; the r32 staging, window and guard-root paths are
  absent; f3 `/usr/bin/ssh` `6a9e5573…`, unchanged;
- **UEFI vars `6dab53c8…`** (`f14ad925…` at the zq3-r31 fill; Rocky has
  booted since); `rocky.conf` unchanged;
- the five python3.12 library hashes and the system files equal zq3-r31's.

**Rocky:**
- **PID 9454, lstart `Sat Dec 12 06:28:27 2026` UTC**, boot ID
  `bdc47857-…`: zq3-r31's Phase 12 started it; up 3 h 37 min at the facts;
- **running kernel = grub default = `saved_entry` =
  `5.14.0-741.33.1.el9_9`**, `next_entry` empty;
- Enforcing; no `hfs-xz3` boot file or `/etc/homelabfs`;
  `authorized_keys` `48ca9084…` (657 bytes, two keys, mtime
  2026-12-12 06:27:20Z); python3.9 `f52d9acc…`, as at the zq3-r31 fill;
- stamp `2026-12-12` (written 00:55:05 EET); newest dnf transaction still
  **#78** (2026-12-11 00:55 EET). The pod runtime hashes and NEVRAs equal
  zq3-r31's, so the pod pins did not move;
- **iormesh (`rocky-iormesh-check.sh`):** exit 0, `iormesh-check: clean`.
  No `/opt/iormesh-*` directory, no iormesh process (142 processes read),
  no named network namespace (one systemd unit's own namespace, PID 772,
  recorded), and the 15 loaded eBPF programs are systemd's.

## Run-day refresh

The facts above are of 2026-12-12 10:05Z, after that night's dnf run.
**Rocky's `dnf-automatic` runs every night at 22:55 UTC.** A run on
2026-12-12 meets no nightly run if Phase 5 starts by 21:25 UTC; a run on
a later day meets at least one, so its dnf-dependent facts may be stale.
This section says exactly what is read again and which pins a difference
changes.

**Every run follows this one order**, the same as in the
[run sheet](run-sheet.md):
1. **That day's dnf stamp:** the nightly run (22:55 UTC the evening
   before) has stamped the run day's local date.
2. **Phase 0.** Also `git diff --stat 968128c6f7ea3082f200bae31cab16f860de3534 <main>` over the tools: it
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
| `dnf history` newest transaction (#78 at the fill) | **#79 or later: stop for a reviewed update**, even if nothing pinned changed | `sh/n1-gate.py` (`FACTS_TOP`) and the sheet's N1 lines; then that helper's line in `session.sh`'s `hpin`; then `session.sh`'s hash in the sheet's Phase 0 list and in `pins.json`; then `fill-helper-pins.py check` and `requests` and the gate tests again. hpin refuses a stale pin |
| the upgrade stamp | on a later day it differs: it must read the run day's local date | none (Phase 1 requires that day's stamp) |
| running kernel against the grub default | **the kernel split** (the transaction installed a `kernel` package): Paul must approve a reboot of Rocky. Then a new fill and its review | the kernel plan (stock default), the argv record, `session.sh` (`STOCK`, `RPID`, `RLSTART`, `NG`), `p5-recheck.py`, `p0b-swap.py`, the stage tarballs |
| `python3.9` SHA256 (`f52d9acc…`) | a reviewed update | its pin in Phases 1, 3 and 4 and the observer's interpreter pin; the pod rootfs digest is then no longer expected to be zq3-r31's |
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
| Candidate manifest | `349e7ec8dea9d819f05281211c2ec392346173a285d9b17f88c75fb4d98f8ef9` |
| `hfs-runtime-prep` / signer | `2fbe653d…` / `8d7b70bc…` (go1.27.4 at `968128c6f7ea3082f200bae31cab16f860de3534`, `vcs.modified=false`; two builds of each were identical) |
| `controller.py` / `rocky_kernel.py` / `correlate.py` | `bf88ff5a…` / `e957068f…` / `8e685ac8…` |
| `guest.py` (the batch `probe_sha256`) / `observer_key.py` / probe `installed.py` | `1ff0884d…` / `b941600d…` / `a9854c20…` (all three changed by by4) |
| `argv.py` (exporter pin) | `361999e4…`, unchanged |
| Spec | `9a946323…` (the committed zq3 spec, renamed; LiveFamilies 92, tx4) |
| Bundle: runtime config / request template / volume-init | `10149a2d…` / `a26d5531…` / `454580a7…`; sessions hfs0 `f6439681-…`, hfs1 `e3b62e18-…`; volume `4f9674c9-…` |
| Argv record | `cc4d6087…`, args `78af0d6f…` (UEFI vars `6dab53c8…`) |
| Kernel plan | `275c6028…` (stock default `741.33.1`) |
| Bootstrap template / filled plan | `c5b58aa7…` / `96bae26d…` |
| Batch template / synthetic check copy (not a pin) | `b479371e…` / `9fba5b9c…` |
| Guard argv | `085082e7…` |
| Pod template | `91dff792…` (runtime pins equal zq3-r31's) |
| Lock-probe templates m0 / m1-T8 | `9606eead…` / `7e2bb9f1…` (`guest-lock-probe.py` `5c594ab9…`) |
| Window pins | `fc1dbfdd…` |
| Tools snapshot `$S` | `git archive` of the pin commit (`repo_commit` in pins) |
| `sheet-pass.py` / `f3-csh-lint.py` / `guest-tick-rate.sh` | `506c67d0…` / `f3ef59e3…` / `eba8b9d8…` |
| `fill-helper-pins.py` / `rocky-iormesh-check.sh` / `fdescfs-window.py` | `3f847f3e…` / `bdf7f0c1…` / `a19bd9ec…` |
| `native-test-guard.py` | `ab646cf9…`, unchanged |
| Staging tarballs f3 / Rocky | `8c568de3…` / `57e6d57b…` |
| `session.sh` / watcher | `7dff134b…` / `4fe9c8ac…` |
| `p10-requests.py` (pins refreshed by `fill-helper-pins.py refresh`) / `p1-f3.sh` | `641fae25…` / `93597839…` |
| `p0b-swap.py` / `p0b-cycle.sh` | `6ea4c0e0…` / `be218238…` |
| Rocky `authorized_keys` (R29-3) / its facts excerpt | `48ca9084…` / `b529754e…` |
| `n1-gate.py` / `p4-observer.py` / `p5-recheck.py` / `guard-budget.py` | `a2c35d89…` / `413914c7…` / `75b663b0…` / `372b9e66…` |

The private keys, the runtime config and the tarballs are never committed.

## Signing and run-time fills

As in the [zq3-r31 fill](../20261211-zq3-r31-filled-plan/README.md#signing-and-run-time-fills),
with these values:
- the watcher `4fe9c8ac…` signs only the two exact commands in
  `pins.json` (`bootstrap.signer_enroll` and `signer_bind`), only with
  the signer `8d7b70bc…`, and **`sign-enroll` only for a live-mode
  proposal** (its `Bounds` end with `"LiveFamilies": 92`; new, tx4);
- the operator key path is
  `/home/paul/tmp/claude/hfs-xz3-20261212-r32/zq3-r32-fill/operator/operator-signing-key`.
  The fill never opened that directory or any key. The orchestrator
  copies the key only after the fill review and Paul's GO, uses it only
  through `sign_watch.py`, and **removes the copy in Phase 12 block 3**
  and on every stop path after the copy.

The run-time fills are zq3-r31's, with stock `741.33.1`, dnf #78, the two
module ids to unload (26 and 27), the 06:28:27Z incarnation, and daemon
`b7b884b6…` in F3a (**required**). F1 (`6a9e5573…`) and F24 (`hfs_fdattr`)
are filled. `PM` is expected to be zq3-r31's `add5bdcc…` and is recorded,
not required.

## Checks

All ran on the workstation, with no host contact, under memory-capped
scopes (Python 2G, Go 6G, kernel 4G). No scope was killed.

- **Helper pins (0y4), on this fill, after `pins.json` and the sheet
  existed.** `fill-helper-pins.py refresh` had rewritten
  `sh/p10-requests.py`'s three template pins before `hpin` was computed;
  a second `refresh` said there was nothing to refresh. Then:

  ```
  $ python3 -I -B tools/lab/fill-helper-pins.py check FILL
  fill-helper-pins: 24 helpers, 4 pins, 0 findings
rc=0
  $ python3 -I -B tools/lab/fill-helper-pins.py requests FILL FILL/controller/batch-plan.SYNTHETIC-shapecheck.json
  {"m0_mount_id": 1, "m1_mount_id": 2, "pass": true, "scratch": "/home/paul/tmp/claude/fill-helper-pins-requests-qqtgrm8s", "written": ["lock-m0.json", "lock-m1-t8.json", "pod-request.json"]}
rc=0
  ```

  The sheet's own Phase 0 block 1 ran as written (`scratch/p0-run.sh`):
  every line passed, including these two, the new `jq` line on the
  runtime config (`true`, rc 0), the lint, `hpin`, `okpin` and the
  eleven-file `sha256sum` list.
- **Live family mode (tx4):** `scratch/family-mode-check.py FILL` exits 0:
  the committed spec, the fill's spec and the bundle's runtime config hold
  `Views.LiveFamilies` 92; the staged runtime config is byte-identical to
  the bundle's; no other JSON file of the fill holds the key; the watcher
  pins `LIVE_FAMILIES = 92`. **Watcher:** `scratch/watch-test.py` 9/9
  PASS: a live 92 proposal gets both signatures; a legacy proposal, 91,
  `"92"`, `true`, the bound not last, another proposal path and a repeat
  are refused; the real signer pin refuses a fake binary. **Phase 8's
  two `jq` lines** print `true` (rc 0) on the committed bootstrap fixture
  (`tools/lab/retained9p/testdata/bootstrap/`) and `false` (rc 1) on
  zq3-r31's legacy `proposal.json` and signed `enrollment.json`.
- **Observation lines:** Phase 9's probe-retry line and Phase 11 step
  1d's admission loop ran on zq3-r31's evidence (read-only): every
  OBSERVE shows `probe_retries` 0; `obs-sync-fail.json` shows `fenced`
  true with `refresh_error` UNAVAILABLE (R31-1). The `GUEST_PROBE` grep
  prints only `end` there (that candidate had no such class).
- **Every `sh/*` helper was run at fill time where that is possible**
  (`scratch/helper-tests.sh`, `scratch/helpers-run.sh` and the tests
  below), on zq3-r31's real records: `p4-observer.py` passes zq3-r31's
  process-observer records renamed to this run with the daemon
  `b7b884b6…` and refuses them with their own daemon `26d1f3a7…`;
  `p5-recheck.py` refuses zq3-r31's lstart and passes the new one;
  `p5-estimate.py` reproduces both of zq3-r31's estimates byte for byte;
  `p11-fence.py` reads zq3-r31's evidence and its T2 failure as
  `fenced` false (the transport fence; R31-2); `recalls.py`,
  `guest-lock-probe` checks, `n1-gate.py`, `p9-ready.py` (refuses
  zq3-r31's socket path), `p10-admission.py` and `fill_plan` (refuses the
  template) behave as designed. `p1-f3.sh` and `p4-libs.sh` ran on f3
  read-only as part of the facts; `p5-uma-stat.sh` and `p0b-cycle.sh`:
  `sh -n`. `p10-retained.py`: designed refusals only (it needs a live
  retained case).
- **Fill tests (ported to r32):** `gate-tests.py` ALL-OK (the fill-day
  records pass on 2026-12-12 until 21:25Z and refuse on the 13th; #79,
  #75 and #77 records and zq3-r29's gate refuse); `budget-tests.py`
  ALL-OK; `p0b-swap-tests.py` 30 OK (this fill's reading takes the skip);
  `text3-tests.py` and `text4-tests.py` OK; `r29-1-tests.py`,
  `r29-2-tests.py`, `r29-3-tests.py` OK; `evpick-tests.py` OK;
  `mem-floor-tests.py` OK.
- **Repository sheet-pass tests:** `tools/lab/test_sheet_pass`,
  `test_sheet_pass_lines` and `test_sheet_pass_step8`: 80 OK.
- **Step 8 gate (pu4, 2y4):** `scratch/step8-sheet32.py` ran
  `tools/lab/test_sheet_pass_step8.py` on this sheet's Phase 11 block 3:
  **16 OK**; all six restore lines in the sheet are gated.
- **csh lint (cu4):** `f3-csh-lint.py run-sheet.md session.sh` exits 0
  with no finding.
- **Tools at the pin commit:** `tools/lab/retained9p` 465 OK,
  `tools/lab` 595 OK (3 skipped), `tools/lab/directlaunch` 26 OK,
  `tools/integration/artifacts` 64 OK, `test_fdescfs_window_plan` 16 OK,
  and `go test -p 1 ./internal/runtimeprep/... ./cmd/hfs-runtime-prep/...`
  ok (in a clone of the pin commit).
- **Plans and negatives:** `argv.py verify` and `check-argv` pass on the
  record. The kernel plan passes; the r31 package (`b30c2d27`) refuses
  (rc 2, "use the r32 rebuild (349e7ec8)"). The bootstrap template
  refuses and the filled plan passes; the r31 manifest and kernel plan
  and the r31 daemon `26d1f3a7` refuse. The batch template refuses as
  designed and the synthetic copy passes; `b30c2d27` (r31), `3b349df5`
  (r30) and older candidates refuse. Guard argv equals `bootstrap.py`'s;
  the pod template passes and its malformed variants refuse.
- **Fresh volume (lv4):** `make-pins.py` stops if the bundle's volume ID
  or a session ID equals zq3-r31's. They differ (volume `4f9674c9-…`).
- **Window (synthetic fills):** zq3-r8's real facts with the r32 hashes
  fill; the same facts with zq3-r31's, zq3-r30's and every older
  artifact set refuse (`pinned artifact differs or missing`); this
  fill's real f3 state (both modules loaded) refuses (`fdescfs module
  present; plan is for absent`), which is why Phase 1a unloads both.
- **Staging:** the two tarballs were built twice with equal hashes; 35
  files matched their expected hashes, every entry 0/0, no parent entry.
- **Tools and builds:** the signer and `hfs-runtime-prep` were each built
  twice from the pin commit with identical results (`vcs.modified=false`).
- **Guest harness suites on the r32 tree** (candidate evidence): `view`,
  `view-pressure`, `capture`, `requests`, `dirty`, `controlled`,
  `object-check` and `controlled-provider` all exit 0.
  - **`controlled_received --scenario both` on the r32 tree: exit 0** on
    its first and only run (one copy, 3,030 s, in a 6G scope under the
    shared harness lock): 33 Go test packages ok, 65 tests passed, none
    failed or skipped. Start rule: 1-minute load 1.67 and 1.10 on two
    readings 60 s apart, 25.5 GiB available; no other `go test` ran at
    its start or end. Among them 5y4's live-bound cases at L = 8: the
    concurrent one peaked at 9 rows (14 families created, 5 dropped in 3
    sweeps), the replay one at 9 rows (10 created, 1 dropped).
- **Secrets:** `scratch/secret-scan.py` on the public directory with this
  fill's host keys: no hit. `gitleaks git --log-opts="origin/main..HEAD" --redact` on the pin commit:
  two `generic-api-key` hits, both in the candidate's `reuse.json` (lines
  94 and 95), both SHA-256 digests of package files (`freebsd/libvmmapi.a`,
  `freebsd/libvmmapi_pie.a`) that earlier evidence on `main` already
  lists. The branch scan (`origin/main..origin/zq3-r32-fill1`) gives five
  hits: these two plus `pins.json` lines 421, 589 and 878, each the
  SHA-256 of the public `tools/lab/retained9p/observer_key.py`
  (`b941600d…`); the fill review recomputed all five.

## Open risks

- **R1 the first lab run in live family mode.** The host's family
  retirement (qx4, tx4/1x4) and the guest's live count (rx4) have unit and
  harness tests only. A family-bound refusal (`ErrFamilyBound`, a guest
  `-EPROTO` on a new ticket) or a session stuck at 93 rows would be a
  finding; the observation lines record both. The zq3 matrix may never
  reach 93 families per session, in which case no sweep runs and the run
  says nothing about sweeps.
- **R2 cy4's probe retry has never run in the lab.** It runs only when a
  probe fails without an observation. If R31-1's cause recurs, the retry
  either recovers (`probe_retries` ≥ 1) or fails again (a `:RETRY` class
  and the same permanent fence as in zq3-r31). Both are findings, not
  stops; by4's stderr excerpt should name the cause either way.
- **R3 the daemon `b7b884b6…` has never run on f3.** Phase 4 step 1a
  qualifies it before Rocky stops; a failure there stops the run with
  Rocky running.
- **R4 Rocky's incarnation may change before the run.** The fill pins PID
  9454, boot `bdc47857-…` and UEFI vars `6dab53c8…`. The iormesh session
  works inside Rocky. Any restart needs a new fill.
- **R5 the dnf facts** hold for a run on 2026-12-12 (Phase 5 by 21:25 UTC);
  on a later day a new transaction means the reviewed N1 update, and a
  new stock kernel a reboot of Rocky with Paul's approval and a new fill.
- **R6 sheet lines that have never run on a real host:** T6's and T8's
  `guest-lock-probe.py` lines with their status, verdict and check files;
  everything in T3/T4 on this candidate, T7 and T9 to T11; Phase 5 block
  4a; the Phase 8 live-mode lines; Phase 11 step 1d; the failure-path
  restore blocks. T6 last ran in zq3-r28, where it blocked (R28-1).
- **R7 there is no measured timeline past T4.** zq3-r30 measured T1 to T4
  on the slow tick; zq3-r31 measured T1 on the one-shot tick (probe
  193.5 s, release 176.4 s). `gbudget` alone decides whether each later
  case may start.
- **R8 the GO questions** (above) change what the operator does in two
  places if Paul rejects (a) or (b); the sheet's fallback sentences apply
  and no line changes.
- **R9 iormesh.** The window stops Rocky. The check is read-only and only
  reports; the agreement with the iormesh session is the orchestrator's.
  The fill could not announce its read-only observations to iormesh-fb.
- **R10 f3's memory.** `active_based` was a little above the bar at the
  facts (the sheet's Phase 5 has the figure), with Rocky up 3 h 37 min.
  The run day's reading will differ. Phase 6 decides after Rocky has
  stopped; a failed bar is a clean stop with its own restore block.
- **R11 `p10-retained.py` could only be run to its designed refusals at
  fill time** (it needs a live retained case). Its code is zq3-r31's
  (only the run ID differs).

## Reviewer checklist

1. **No GO yet** is stated in the sheet's header, its Phase 0, "New for
   zq3-r32" and here; Phase 0's GO paragraph lists questions (a) to (e),
   each with its fallback.
2. **Candidate:** the manifest and part hashes above equal `pins.json`
   and the [candidate evidence](../../../../tools/integration/artifacts/evidence/xz3-20261212-r32/README.md);
   the baseline is `e3440e6`; `controller.py` and `rocky_kernel.py` admit
   only `349e7ec8…` and refuse `b30c2d27…`.
3. **Pin commit `968128c6f7ea3082f200bae31cab16f860de3534`:** only pins, their tests and docs changed
   against `e3440e6`; no Go source changed.
4. **Live mode:** the spec, the bundle's runtime config and the staged
   runtime config hold `LiveFamilies` 92 and nothing else of the fill
   holds the key (`scratch/family-mode-check.py`); the watcher's
   `live_mode_refusal` and `watch-test.py`'s nine cases; Phase 0's `jq`
   line and Phase 8 block 4's two `jq` lines say stop on anything but
   `true`.
5. **Observation lines** add no gate: Phase 9's probe-retry line and
   Phase 11 step 1d only print and save.
6. **Helper pins:** `python3 -I -B tools/lab/fill-helper-pins.py check
   FILL` and `requests FILL PLAN` exit 0; `p4-observer.py` pins
   `b7b884b6…`; `p5-recheck.py` the new lstart.
7. **The kept rules** (helper refusal, GO condition 3 on both paths with
   Phase 6 hard, key-copy removal on every stop path, clock and tick
   lines, step 8 gate) are unchanged in text apart from the GO wording.
8. **Phase 9:** the LSM pattern is `LSM: Security Framework initializing`.
9. **Phase 1a:** both `kldunload` lines are behind `p1ok`, ids 26 and 27.
10. **Facts:** Rocky PID, lstart, stock kernel, dnf #78, UEFI vars, f3
    boot time and the module ids in `pins.json`, `session.sh` and the
    helpers agree with [facts/](facts/).
11. **Run-day refresh:** the table above matches the sheet's header
    rules.
12. **No key material** in the commit; `operator/` was never opened.
