# zq3-r35 filled run inputs (2026-12-14, refreshed 2026-12-15)

[Run sheet](run-sheet.md) · [Pins](pins.json) · [Phase 1 facts](facts/) ·
[Run plan](../../zq3-run-plan.md) · [Run-sheet passes](../../Run-sheet-passes.md) ·
[zq3-r34 fill](../20261213-zq3-r34-filled-plan/README.md) ·
[zq3-r34 record](../20261214-zq3-r34/README.md) ·
[R34-1](../../R34-1-release-eagain.md) · [r35 pre-mortem](../../r35-premortem.md) ·
[r35 candidate](../../../../tools/integration/artifacts/evidence/xz3-20261214-r35/README.md)

These are the run inputs for `zq3-r35`, the thirty-fifth attempt of zq3:
Phases 0 and 1 of the [run plan](../../zq3-run-plan.md) only, made on the
workstation from the **new pin commit
`1a3236fd5e61fe43852afee853970fd95ae507fc`** (`main` `5ecabfd8` plus the
r35 candidate pins).

**Refreshed on 2026-12-15** after dnf #80's kernel split and the
orchestrator's clean reboot of Rocky (05:30:52Z): the facts, Rocky's
stock kernel (now `741.35.1`), PID 27, lstart, boot ID and UEFI vars, and
the pins that carry them moved; the candidate did not. See
[Refresh 2026-12-15](#refresh-2026-12-15-dnf-80-kernel-split-rocky-reboot).
**The refresh needs its own review before the run.**

**High-water mark: T1-T4** (the furthest test passed and released), first
in zq3-r28 (2026-11-30) and again in zq3-r30 (2026-12-11). zq3-r31,
zq3-r33 and zq3-r34 did not move it. **To move it, zq3-r35 must pass and
release T6 or a later step** (T7, T9, T10, T11 or T8). Passing T1-T4 again
does not move it.

**zq3-r35 runs a new candidate, the r35 rebuild `9d4d5af8…`.** zq3-r34
(2026-12-14) passed and released T1. T2 `sync` passed and was correlated,
but its release failed with a guest `EAGAIN` at the payload `stat`
(R34-1, `release-dispatching-uncertain`), so T3 to T11 and T8 did not run.
Since then tasks 225 (R34-1 evidence), 825 (PM-8), 925 (PM-7), 725
(PM-4), 625 (PM-5), 425/c25 (PM-2) and 025 (rehearsal) merged on `main`.
**225 and 825 change the daemon**, so the candidate was rebuilt from
`5ecabfd8`. The guest kernel and the exporter are reused byte for byte.
**R34-1 is not fixed and its cause is unproven:** this run collects the
evidence that tells its candidates apart and stops at the first release
failure.

**Resume (z15) and delta review (125) do not apply.** Both require the
same candidate and the same `guest.py` (PM-9), and both changed (225,
825). So zq3-r35 starts at T1 and this fill needs a **full review**.

**No per-run GO.** Paul's standing approval of 2026-12-13 (`AGENTS.md`)
means the run needs only this fill's review to pass. The answers Paul
gave for zq3-r31, zq3-r33 and zq3-r34 stand and are not reopened:
- (a) the helper-refusal rule;
- (b) the memory rule on both Phase 0b paths, with Phase 6 the hard gate;
- (c) live family mode, `LiveFamilies` 92.

zq3-r34's answer (d), "the r32 candidate reused as built", does not apply:
this is a new candidate. The operator key is copied only after the review
passes.

**This is a fill for review. Nothing here ran on f3 or Rocky.** The only
host contact was read-only:
- the facts below, at 16:04:52Z, with one read-only run of the
  repository's iormesh check;
- the f2/zrepl reading at 16:05Z;
- one trial of the run-day comparison script at 20:03:18Z (the same
  batches as the facts, written to the private `scratch/`);
- at the 2026-12-15 refresh: the facts again at 05:32:44Z (with the
  iormesh check) and one run-day comparison at 05:43:37Z, both read-only
  (the Rocky reboot before them was the orchestrator's).

Nothing was written on a host. No VM was started, stopped or rebooted, and
no module, swap or mount changed. zq3-r34's leftover directories on f3
and Rocky were left alone. No key file was opened, no `operator/` content
was read, and no `stdout.log` with release tokens was read.

| | |
|---|---|
| Cases that run, in order | T1, T2, T3, T4, T6, T7, T9, T10, T11, T8. T7 only while `gbudget T7` says GO; on a STOP with `"then": "T9"`, T7 is unrun and T9 follows (725) |
| Deferred | T5 `mapped-pressure` (z64). T6b stays recorded as unsupported |
| Family mode | **live, `LiveFamilies` 92** (tx4), as in zq3-r33 and zq3-r34 |
| Candidate | **the r35 rebuild `9d4d5af8…`** (package `/home/paul/tmp/claude/hfs-xz3-20261214-r35/package`): new daemon `dd18f811…`, kernel `feefd6ba…` and exporter `4be8a0b9…` reused |
| Volume | **new**: volume `ab9bfced-…`, sessions hfs0 (m0) `9065e61a-…`, hfs1 (m1) `8ecaccd8-…`; never an earlier run's (lv4) |
| Run timing | **2026-12-15 (Phase 5 by 21:25 UTC) or later** (refreshed facts of 2026-12-15 05:32:44Z). A later day has at least one nightly dnf run between these facts and the run; the [run-day refresh](#run-day-refresh) is a quick scripted comparison |

## The r35 obligations: where each one is

| # | Obligation | Where |
|---|---|---|
| 1 | Phase 9: `ls -Zd $G/m0` and a read-only `getsebool virt_use_nfs`; the run stops if it is off (525) | Sheet, **Phase 9 block 1**: `p9-m0-label.txt`, `p9-virt-use-nfs.txt`, then `pgrant p9-virt-use-nfs` (exactly `virt_use_nfs --> on`). A STOP there stops before T1, Phase 11. Header bullet "SELinux (525, PM-3)" |
| 2 | The skipped rehearsal legs run before `stop-rocky` (025) | Sheet: the dispatch leg in **Phase 1 block 1** (after `pgrant p1-vms`); **Phase 3 blocks 2 to 5** (T8-form lock probe, pod preflight with the SELinux queries, the 320 s hold, the f3 host snapshot on scratch); the phase-probe leg in **Phase 4 block 6** (right after the enrol). `p5ok select` needs all six passes, so none can be skipped before `select` and `stop-rocky` |
| 3 | T9: record m0's Leases and Reservations at the post-CALL OBSERVE (925) | Sheet, **Phase 10 block 9**: the `jq` line after CALL writes `t9-post-call-counts.json` (the view controller's `Leases`, `Reservations`, `Tickets`, `Recall`, `Matches`, and m0's `Claims`). Evidence, never a gate |
| 4 | T10 step 3: a non-zero count is the expected PM-7 outcome only with the VIEW_WAIT line for m0 (925) | Sheet, **Phase 10 block 10**: `t10-view-wait.txt` greps guest `dmesg` for `9p-hfs: session 9065e61a-2439-431c-81b2-20ec1eb0a287 view control worker stopped.* at VIEW_WAIT`; the **T10 rule** after block 10, step 3: without that line (or for another session or step) the count is a finding |
| 5 | Release evidence for every release dispatch (225) | Sheet, **"Release evidence (225, R34-1)"** before T1, and **Phase 10 blocks 3 to 6** (T1-T4, the only release dispatches): (a) `tN-release-clock-before.txt` / `-after.txt` (workstation, guest `CLOCK_REALTIME` and uptime, f3 Unix ns); (b) `obs-CASE-pre-release` and `obs-CASE-post-release`; (c) the Recent-claims rule (no LOOKUP/GETATTR claim of the failed call: a kernel-local exit, PM-1 candidates 1/2; a claim: candidate 3), with `tN-release-claims.json`; (d) `tN-release-dmesg-after.txt`, cut around `last_failure.wall_ns`; (e) any release `EAGAIN` or failure is `release-dispatching-uncertain`, a finding and a stop, never retried; (f) **no kretprobe**: the kernel has no `KPROBE_EVENTS` (`CONFIG_KPROBES` is not set), and the kernel is not changed |
| 6 | a25: no `CONFIG_BPF_SYSCALL`, no `CONFIG_CGROUP_BPF`; T7's `podman run` may fail | Sheet, **"T7 on this guest kernel (425/c25, a25)"** before Phase 10 block 8, and [open risks](#open-risks) R3 below |
| 7 | PM-1's kernel log line is not in r35 | [Open risks](#open-risks) R2 below (a known gap); sheet header and release rule (f) |
| 8 | The high-water mark and what moves it | The top of this README and the sheet header |

**Obligation 6 in full.** The test kernel `6.1.190-hfs-xz3` (config
`1a4d2db1…`) has `# CONFIG_BPF_SYSCALL is not set` and no
`CONFIG_CGROUP_BPF` line. This fill does not change the kernel config. On
cgroup v2, crun applies a container's device rules through a cgroup BPF
program, so **T7's `podman run` may fail**. It would look like this:
`t7-pod.json` with `t7_pass` false and, in a workload's stderr or the pod
JSON's failure detail, a crun or systemd error such as `bpf_prog_load`,
`Function not implemented` or `Operation not permitted` naming `bpf` or
the devices cgroup, or `Failed to add conmon to systemd sandbox cgroup`.
**That is a T7 finding, not a harness stop.** The operator records T7 as
failed with the error excerpt, keeps what `pod_fixture.py` preserved,
changes nothing in the kernel, cgroups or SELinux, and goes on with T9 as
after any failed T7. The Phase 3 pod preflight runs on Rocky's stock
kernel, which has cgroup BPF, so it does not predict this.

## What changed since zq3-r34, and why

Every file was regenerated with the r34 method (`scratch/port35.py` for
the rename, then hand edits that each match exactly once). Every file
that names the run ID moved by the rename (`zq3-r34` → `zq3-r35`, the
guard root `hfs-20261214-zq3r35-fdq`, the fill paths). Beyond the rename:

| File | zq3-r34 → zq3-r35 | Why |
|---|---|---|
| candidate | `349e7ec8…` (daemon `b7b884b6…`) → **`9d4d5af8…`** (daemon **`dd18f811…`**) | 225 and 825 change the daemon. Window artifacts rebuilt with it: `controlledruntime.test` `9f9d5160…`, `fdescfs-namespace` `94546d77…`. Kernel `feefd6ba…` and exporter `4be8a0b9…` reused byte for byte |
| pin commit / tools snapshot | `207720b0` → **`1a3236fd`** | `main` `5ecabfd8` plus the candidate pins. Moved run inputs: `controller.py` `9057ad67…` → **`b851b326…`**; `guest.py` `1ff0884d…` → **`adb0ec3d…`** (225: stops at any release errno); `pod_fixture.py` `7c1e545f…` → **`cde57d9b…`** (425/c25); `host_snapshot.py` → `1fe47ca7…`; `rocky_kernel.py` → `346ad100…`. New: `rehearsal.py` `9760b7ce…` (025), `p10-dryrun.py` `49b2f902…` (625), `guard-budget.py` `5585c268…` (725) |
| `hfs-runtime-prep` / signer | `2fbe653d…` / `8d7b70bc…` → **`2198bcaa…` / `5c76e8d2…`** | rebuilt at the pin commit (go1.27.4, VCS-stamped), since the candidate moved; a second forced build gave the same bytes |
| `argv/bhyve-argv.json` | `227f6da1…` → **`d49bb223…`** (args `e2422c5e…`) | UEFI vars **`6e780fd3…`** (zq3-r34's restart of Rocky), the new sessions, the run ID paths |
| `kernel/rocky-kernel-plan.json` | `be58519b…` → **`9f7e3296…`** | the new candidate manifest and `run_id`; the kernel files and the stock default `741.34.1` are unchanged |
| `bundle/` (spec, runtime config, request template, volume-init) | spec → `91342617…`; config `8a2ebc80…` → `8395ba05…`; request template `c17aa241…` → `6d5b9adb…`; volume-init `2830f274…` → `2015cb80…` | a new volume, sessions and enrollment (lv4); the spec equals r34's renamed; `LiveFamilies` 92 |
| `session.sh` | `c0cbb4d7…` → **`8fc9bf5c…`** | `RPID` 79643, `RLSTART` `Mon Dec 14 06:56:27 2026`, `NG`, `KP`, `S` (`1a3236fd`), all 24 `hpin` lines, the watcher's pin; the header comment is rewritten whole (r34 review N1/N3) |
| `sh/guard-budget.py` | `7344c079…` → **`5585c268…`** | **725**: the committed `tools/lab/guard-budget.py` byte for byte (T7 charged with T9 and the 71 s gap; `T7run`) |
| `sh/p4-observer.py`, `sh/p10-requests.py` | `b0c1d2f6…` → `684d199d…`; `0065c9f9…` → `d881c603…` | the daemon `dd18f811…`; `fill-helper-pins.py refresh` rewrote the request template pins |
| `sh/p5-recheck.py`, `sh/p5-estimate.py` | `bef5019a…` → `1dfb08ba…`; `34101489…` → `1f900d66…` | Rocky's lstart and PID 79643 |
| `sh/n1-gate.py`, `sh/p0b-swap.py`, `sh/p1-f3.sh` | → `4249d994…`; `4babf04b…`; `e40020eb…` | comments and texts only; **`FACTS_TOP` stays `(79, "2026-12-13 00:55")`** |
| the other `sh/*` helpers | see `pins.json` | the rename only |
| templates: bootstrap / batch / guard argv / pod / lock-probe m0 / m1-T8 | `0e3871f0` → `8d25c70d`; `1998229c` → **`9415ad25`**; `4f8ae145` → `b056216b`; `8ae43108` → **`11208420`**; `0ab98996` → `aff7a344`; `b7b5ad6c` → `f178ec4c` | the candidate, sessions, kernel plan, config and template hashes; the batch template's `probe_sha256` is `guest.py` `adb0ec3d…`; the pod template pins `pod_fixture.py` `cde57d9b…` |
| filled bootstrap plan | `51ef86f8…` → `51af6d4a…` | as the templates |
| `fdescfs-pins/pins.json` | `7f58e505…` → `260b19a2…` | the committed r35 window pins (`dd18f811…`, `94546d77…`, `9f9d5160…`), renamed |
| stage tarballs f3 / Rocky | `33dda339…` / `a5a971cb…` → **`ac833b24…` / `2e414ea6…`** | the daemon, the window artifacts, the argv record, volume-init, runtime config (f3) and the kernel plan (Rocky) |
| `bin/sign_watch.py` | `737408db…` → `ec248418…` | the signer pin `5c76e8d2…`; the live-mode rule unchanged |
| `run-sheet.md` | see below | |
| `pins.json` | new | new values; `refill_r35` lists every moved hash; new sections for 225, 025, 625, 725, 925, 425/a25, 525 and the obligations |

**Unchanged against the zq3-r34 fill** (checked): the guest kernel
(bzImage `c95c5de8…`, config `1a4d2db1…`, `System.map` `0a848d37…`) and
the exporter; the init helper `8c02b98f…`; `observer_key.py` `b941600d…`
(`okpin`); `installed.py` `a9854c20…`; dnf #79, the stock kernel, the pod
runtime pins, python3.9 `f52d9acc…`, `authorized_keys` `48ca9084…`; f3's
boot (1796721150), its `ssh` `6a9e5573…`, swap (0 used), the Phase 4
library and system hashes; the iormesh check (clean).

**In the sheet** (`scratch/sheet/make-sheet35.py` with `hand35_a.py` to
`hand35_f.py`; each hand edit matches exactly once and the build refuses
overlaps), each change with the finding or task it answers:
- **header**: the R34-1 story, no per-run GO, the high-water mark, the
  new candidate's parts, one bullet each for 625, 025, 225, 725, 925,
  525 and a25 (R34-1; Direction; obligations 5-8);
- **rules and Phase 0**: "No per-run GO" replaces the GO block; the
  Phase 0 `sha256sum` list adds `rehearsal.py`, `p10-dryrun.py` and the
  new `controller.py`; Phase 0 block 1 runs `p10-dryrun.py run $D` behind
  `hpin` (625, PM-5);
- **Phase 1 block 1**: the rehearsal dispatch leg after `pgrant p1-vms`
  (025, obligation 2);
- **Phase 3 blocks 2 to 5**: the lock, pod preflight with SELinux, hold
  and host-snapshot legs (025, obligation 2; PM-3 evidence);
- **Phase 4 block 6**: the phase-probe leg after the enrol (025,
  obligation 2; also the first lab run of 825's keepalive path);
- **Phase 9 block 1**: `intent.json`'s `max_seconds` 3600 line after
  `gbudget phase9` (725); `ls -Zd $G/m0`, `getsebool virt_use_nfs` and
  `pgrant p9-virt-use-nfs` (525, PM-3, obligation 1);
- **Phase 10**: the release-evidence rule and lines in blocks 3 to 6
  (225, R34-1, obligation 5); the expected-sequence table and run-log
  lines now count two more OBSERVEs per case (T9 pre-arm `L+18`, T10
  `L+21`); `gbudget T7` with its exception and `budgetok T7run`, and the
  budget table rows (725, PM-4); the T7 history and the a25 paragraph
  (425/c25, obligation 6); the T9 counts `jq` line (925, obligation 3);
  the T10 counts `jq`, the VIEW_WAIT `dmesg` line and the T10 rule steps
  1-5 (925, PM-7, obligation 4);
- **facts everywhere**: N1, D1, Phases 1, 1a, 2, 4 and 5 (PID 79643,
  lstart, boot `fa5ae449…`, modules 28/29, UEFI vars `6e780fd3…`,
  `active_based` +0.38 GB), the Phase 8 plan pins;
- **run log**: lines for the rehearsal, release evidence, guard budget,
  Phase 9 SELinux, T7 and T9/T10;
- **"New for zq3-r35"**; the older "New for" sections, execution notes
  and kept decisions stay as history.

**Fixed from the zq3-r34 fill review:** N1/N3 (the `session.sh` header
comment and the operator-key text) and B1's `runday-diff.py` rules (kept
in the port).

## Refresh 2026-12-15 (dnf #80 kernel split, Rocky reboot)

**Why.** The run-day comparison at 05:29Z on 2026-12-15 (README step 3;
`runday-20261215/`) found dnf **#80** (2026-12-15 00:55 EET, 18
packages, **kernel packages only**): it installed
`5.14.0-741.35.1.el9_9` as the grub default while Rocky still ran
741.34.1, the N1 kernel split. Every other verdict was OK and every other
line expected or explained: f3 did not reboot, but its sshd, wg-quick,
node_exporter, dserver and uptimed have new PIDs (a service restart;
expected and noted, nothing pinned). Under Paul's standing approval the
orchestrator rebooted Rocky cleanly at 05:30:52Z (`systemctl reboot`
inside). Rocky came back at about 05:31Z: running kernel = grub default
= `741.35.1`, boot ID `fe834313-18da-4ed1-ae3f-f172e18b4fcc`, bhyve PID
27 (FreeBSD PIDs wrapped), systemd `running` with 0 failed units,
Enforcing, `authorized_keys` `48ca9084…` unchanged, no 9p or fuse mount,
the iormesh check clean. The table's rows for **the kernel split**, **a
Rocky restart** and the **dnf** row apply; this refresh follows them with
step 4's mechanics (each file from its generator, never a hand edit of a
pinned helper).

**What the refresh worker did on hosts:** read-only only. The facts were
taken again at **05:32:44Z** (`scratch/take-facts2.sh`, the fill's
batches, pinned host keys, f3's tcsh given `sh` scripts on stdin), with
the repository's iormesh check (rc 0, `iormesh-check: clean`, 150
processes read). They are new files in [facts/](facts/)
(`*-20261215T053244Z.*`); `facts/STAMP` names them, and the 2026-12-14
16:04:52Z files stay beside them as history (`STAMP.20261214T160452Z`).
One fresh run-day comparison followed (05:43:37Z, below). Nothing was
written on a host, no VM was started or stopped by the worker, no
module, swap or mount changed, no key file or `operator/` was opened.

**Facts that moved** (old -> new): Rocky bhyve PID 79643 -> **27**,
lstart `Mon Dec 14 06:56:27 2026` -> **`Tue Dec 15 05:30:56 2026`**,
boot ID `fa5ae449-…` -> **`fe834313-…`**, running kernel = grub default
= `saved_entry` 741.34.1 -> **741.35.1** (`next_entry` empty), dnf
newest #79 -> **#80**, stamp 2026-12-14 -> 2026-12-15, UEFI vars
`6e780fd3…` -> **`d37b2504…`**, f3 memory (free 2,144,936 pages,
inactive 629,997, active 151,026, wired 1,091,720, ARC 3,600,642,448
bytes; `active_based` +0.38 GB -> **+0.29 GB**, still above the Phase 6
bar), the launch facts' interface order (`… tap0 wg0`) and f3's service
PIDs. **Unchanged:** f3 boot 1796721150, f3 `ssh` `6a9e5573…`, both
modules loaded (fdescfs id 28, fusefs id 29), swap 0 used, the Phase 4
system and python3.12 library hashes, `rocky.conf` `c101adf1…`,
python3.9 `f52d9acc…`, the pod runtime hashes and NEVRAs,
`authorized_keys` `48ca9084…`, the iormesh check.

**The candidate is unchanged and was not rebuilt:** package `9d4d5af8…`,
daemon `dd18f811…`, kernel `feefd6ba…`, exporter `4be8a0b9…`; nor the
bundle, the other templates (batch `9415ad25…`, guard argv, pod
`11208420…`, lock probes), the window pins, the signer, the watcher, the
other 20 helpers or the pin commit `1a3236fd`.

**Every changed pin** (old -> new):

| Pin | Old | New |
|---|---|---|
| kernel plan (stock default 741.34.1 -> **741.35.1**) | `9f7e3296…` | **`6597760f…`** |
| argv record (UEFI vars `6e780fd3…` -> **`d37b2504…`**; args `e2422c5e…` unchanged) | `d49bb223…` | **`0757f30e…`** |
| bootstrap template (its `kernel.plan_sha256`) | `8d25c70d…` | **`2b5a924c…`** |
| filled bootstrap plan (F1 `6a9e5573…` unchanged) | `51af6d4a…` | **`df5f8979…`** |
| `sh/n1-gate.py` (`FACTS_TOP` (79, 2026-12-13 00:55) -> **(80, 2026-12-15 00:55)**) | `4249d994…` | **`b313b8ab…`** |
| `sh/p5-recheck.py` (`LSTART` -> `Tue Dec 15 05:30:56 2026`) | `1dfb08ba…` | **`dc5c0926…`** |
| `sh/p5-estimate.py` (`ps -p 27` in its docstring) | `1f900d66…` | **`4dc39f37…`** |
| `sh/p0b-swap.py` (the refreshed swap reading in its docstring) | `4babf04b…` | **`7054e2ad…`** |
| `session.sh` (`STOCK`, `RPID` 27, `RLSTART`, `NG`, `KP`, four `hpin` lines, header) | `8fc9bf5c…` | **`2c725be1…`** |
| f3 stage tarball (only the argv record moved inside) | `ac833b24…` | **`9f3a84fd…`** |
| Rocky stage tarball (only the kernel plan moved inside) | `2e414ea6…` | **`8eaafe4a…`** |
| `pins.json` | `2c66e9b4…` | **`d6c53360…`** (new section `refresh_20261215`) |

How each was made: `scratch/make-kernel-plan2.sh` (the fill's plan
script with stock `741.35.1`; files equal the r34 plan's; the r32
negative still refuses); `scratch/make-argv2.sh` (`argv.py generate` on
the new launch facts, then `argv.py verify` and `check-argv`, both pass);
`derive-templates.py` run again with its six outputs moved aside (only
the bootstrap template moved; the other five are byte-identical);
`scratch/check-plans.sh` (fills F1 and checks the plan; the controller
refusals as before); `scratch/refresh1215/refresh-helpers.py` (exact
edits to the four helpers); `fill-helper-pins.py refresh` (nothing to
refresh); `scratch/make-session35.py` (its constants and header moved
to the refreshed facts; it recomputes every `hpin` line and refuses a
stale value); `scratch/set-stage-pins.py` (moved exactly the argv and
kernel plan pins, 2 of 35) and the fill's own `build-stage.sh` (a second
tar run gave the same hashes; all 35 extracted files match; no parent
entry); `make-pins.py` (`scratch/refresh1215/edit-make-pins.py`: the
Rocky constants and texts, and the new section `refresh_20261215`);
`scratch/refresh1215/edit-sheet.py` for the sheet (below). Every
previous file is kept in `scratch/refresh1215/before/`.

**In the sheet:** the header (refreshed facts, run on 2026-12-15 or
later, `#80`, "#81 or later"), a new section "Refresh 2026-12-15", N1
(the #80 facts and the gate tests), and every run line and check from N1
on: Rocky PID 27 and its lstart (Phases 0b, 1, 4, 5, the run log),
boot `fe834313-…`, vars `d37b2504…`, the stock `741.35.1` (Phases 0, 1,
3, 5, 8 and 12, U1), the moved hashes (Phase 0 block 1, Phases 7, 8 and
11), the facts file names, the Phase 5 memory reading and the review
note. 741.34.1, #79, 79643 and `fa5ae449` remain only as history.

**Checks run again** (all on the workstation, memory-capped scopes; no
scope killed):
- **sheet text tests:** `text4-tests.py` 12 OK; `text3-tests.py` 15 OK
  (ported: the refresh day may be named, "#81 or later", PID 27), both
  without network on the published sheet and this README;
- **`f3-csh-lint.py run-sheet.md session.sh`:** rc 0;
- **step-8 gate** (`scratch/step8-sheet35.py snapshot/tools/lab
  run-sheet.md`): 16 tests OK, six restore places, none ungated;
- **`p10-dryrun.py run $D`:** rc 0, `"pass": true`, 43 lines, no finding;
- **guard budget:** `scratch/budget-tests.py` ALL-OK (33 cases);
  `test_guard_budget`, `test_p10_dryrun` and `test_sheet_pass_step8` in
  the tools snapshot: 52 tests OK;
- **N1 gate** (`scratch/gate-tests.py`, ported to #80 and moved on by one
  day): ALL-OK, 28 checks; the first r35 fill's gate (#79), the r32
  fill's (#78) and r29's (#75) report `dnf_unchanged` false on the real
  #80 facts;
- **helper pins:** `fill-helper-pins.py check` (`24 helpers, 4 pins, 0
  findings`) and `requests` (`"pass": true`, three requests);
- **fill tests:** `p0b-swap-tests.py` 31 OK (refreshed facts, PID 27),
  `r29-1-tests.py` 8 OK (refreshed facts and lstart), `r29-2-tests.py` 12
  OK, `r29-3-tests.py` 7 OK, `mem-floor-tests.py` 9 OK, `evpick-tests.py`
  11 OK; `helper-tests.sh` and `helpers-run.sh` as before, with the NG
  line passing `parse_args`/`check_request` for `27 'Tue Dec 15 05:30:56
  2026'` and `p5-recheck.py` refusing the first r35 fill's lstart;
- **run-day comparison:** `runday-diff.py` now expects #80, boot
  `fe834313-…` and PID 27 (and allows ps's right-aligned short PIDs in
  the facts batch's own processes); a fresh read-only
  `runday-compare.sh` at **05:43:37Z** into `runday-20261215-refresh/`
  gave **rc 0** (0 CHECK lines, all six verdicts OK). The 05:29Z
  comparison from before the reboot now gives rc 1 (boot ID and PID),
  as it should;
- **`cmp`** of the private and the public sheet: equal.

## Phase 1 facts of the first fill (2026-12-14 16:04:52Z, history)

Superseded for the run by the refreshed facts of 2026-12-15 05:32:44Z
(above); kept as the first fill's record.

Read-only, with pinned host keys: `docs/lab/f3-host-known_hosts` with
`HostKeyAlias f3`, `docs/lab/rocky-known_hosts`, and
`docs/lab/f3-known_hosts`. `StrictHostKeyChecking=yes`, no global
known_hosts, and f3's tcsh got `sh` scripts on stdin. The [public
facts](facts/) are the same set as zq3-r34's. The Rocky Phase 1 batch, the
raw iormesh listing and the stderr files stay private.

**f3:**
- boot `1796721150` (2026-12-08 09:12:30 UTC), unchanged;
- `rocky` Running with **bhyve PID 79643**, lstart **Mon Dec 14 06:56:27
  2026**; every other VM is Stopped (iom1-3, freebsd, hfs-test0-2): no
  iormesh VM was running. `/dev/vmm` = `rocky`;
- `fdescfs.ko` (**id 28**) and `fusefs.ko` (**id 29**) are loaded
  (zq3-r34's window loaded them after its Phase 1a unloaded ids 27 and 28),
  with no fuse or fdesc mount. Phase 1a unloads both;
- swap 0 of 2,097,152 KiB used: Phase 0b's skip;
- memory: free 2,567,385 pages, inactive 365,322, active 59,912, wired
  1,024,771; ARC 3,411,251,472 bytes (`c_min` 527,494,912). Free +
  inactive + reclaimable ARC is 2,719,245 pages above the 917,504-page
  floor (2,015,203 without ARC). `active_based` is **+0.38 GB** above the
  Phase 6 bar (`p5-estimate.py` on this reading);
- `zroot` 341 GB free. The zq3-r35 staging, window and guard-root paths
  are absent; zq3-r34's stay. f3 `/usr/bin/ssh` is `6a9e5573…`;
- **UEFI vars `6e780fd3…`** (zq3-r34's restart changed them);
- the five python3.12 library hashes and the system files equal the r34
  fill's.

**Rocky:**
- **boot ID `fa5ae449-399b-45a0-b2d6-03bb62142444`**, up 9 h 08 min
  (zq3-r34's Phase 12 `start-rocky` at 06:56Z);
- **running kernel = grub default = `saved_entry` =
  `5.14.0-741.34.1.el9_9`**, and `next_entry` is empty;
- Enforcing. There is no `hfs-xz3` boot file and no `/etc/homelabfs`.
  zq3-r34's leftovers stay as its evidence;
- `authorized_keys` `48ca9084…` (657 bytes, unchanged; mtime
  2026-12-14 08:54 EET from zq3-r34's Phase 11 observer removal);
  python3.9 `f52d9acc…`;
- stamp `2026-12-14` (written 00:55:04 EET); newest dnf transaction still
  **#79** (2026-12-13 00:55);
- the pod runtime hashes and NEVRAs equal zq3-r34's;
- **iormesh (`rocky-iormesh-check.sh`):** exit 0, `iormesh-check: clean`;
  143 processes read, one systemd unit's own network namespace (PID 769)
  recorded, 15 eBPF programs, all systemd's.

**f2 and zrepl (read-only, 16:05Z; nothing fixed):** f0, f1 and f2 answer
again (they were unreachable since 2026-12-13 22:15Z). The zrepl job
`f3_to_f2_freebsd` replicated the lab (`homelabfs-lab`, `hfs-test0-2`;
newest snapshot `zrepl_20261214_160306_000`) with replication `done`; it
reports `ExecErr` while pruning the non-lab `zroot/ROOT/default`
snapshots. UPS ONLINE, 100 %. The received sink was not touched.

## Run-day refresh

The facts are the refreshed ones of 2026-12-15 05:32Z. **The run is on
2026-12-15 (Phase 5 by 21:25 UTC) or later.** Rocky's `dnf-automatic`
runs every night at 22:55 UTC, so a run on a later day has at least one
nightly run between these facts and the run, and the newest transaction
may be #81 or later. Do not rely on the nightly run having found nothing: the run
day compares, quickly and by script.

**Every run follows this one order**, the same as in the
[run sheet](run-sheet.md):
1. **That day's dnf stamp:** the nightly run (22:55 UTC the evening
   before) has stamped the run day's local date.
2. **Phase 0.** Also `git diff --stat 1a3236fd5e61fe43852afee853970fd95ae507fc <main> -- tools/ internal/controlledruntime/probe docs/lab/f3-host-known_hosts docs/lab/rocky-known_hosts docs/lab/zq3-fdescfs-window`:
   it must be empty or show tests and docs only.
3. **Read-only facts, for comparison only,** against the fill's facts.
   Save them outside `$E`. They are never Phase 1 records, so no `p1begin`
   and no `memgate`.
4. **Any update or new fill that a difference needs, then its review**
   (below). With no difference, there is nothing to do here.
5. **Phase 0 again.**
6. **The fill's review has passed** (Paul's standing approval; no per-run
   GO). The operator key is copied only after it.
7. **Phase 0b** (the skip at 0 used, otherwise the one swap cycle,
   behind its own `p1begin`), **then a new Phase 1** (`p1begin` first), **then
   Phase 1a straight away.** A difference found here stops the run; start
   again at step 1.

**Step 3, the quick comparison (about 1 minute, read-only, workstation
bash):**

```bash
D=/home/paul/tmp/claude/hfs-xz3-20261214-r35/zq3-r35-fill
bash $D/scratch/runday-compare.sh $D/runday-$(date -u +%Y%m%d)        # same read-only batches as the facts, pinned keys; refuses an existing directory or one under evidence/ or facts/
python3 -I -B $D/scratch/runday-diff.py $D/runday-$(date -u +%Y%m%d); echo rc=$?
```

`runday-diff.py` prints each facts file as `SAME` or `CHANGED`. In a
changed file each line is `expected` (clocks, uptime, memory and disk
figures, the timer and journal lines, process counts, the stamp's mtime
and its bare date line, the launch facts' own collection processes and,
new for r35, zrepl's transient `zfs` processes and zombies) or `CHECK`.
Then it prints six verdicts: dnf newest is #80, the stamp is today's
local date, Rocky's boot ID (`fe834313-…`), bhyve PID 27 with its lstart,
module ids 28/29, swap 0 used. **rc 0 (no `CHECK` line, every verdict OK)
means no difference: go to step 5.** The fill's own trial at 20:03:18Z
gave rc 0; after the 2026-12-15 refresh, a fresh comparison at 05:43:37Z
gave rc 0 against the refreshed facts.
Read the `CHECK` lines against this table:

| Read again (step 3) | If it differs from the fill | Pins that change |
|---|---|---|
| `dnf history` newest transaction (#80 at the refreshed fill; #79 at the first fill) | **#81 or later: stop for the small reviewed update below**, even if nothing pinned changed | `sh/n1-gate.py` (`FACTS_TOP`) and the sheet's N1 lines; then `session.sh` (its `hpin`); then `session.sh`'s hash in the sheet and in `pins.json`; then the checks again. hpin refuses a stale pin |
| the upgrade stamp | it must read the run day's local date | none (Phase 1 requires that day's stamp) |
| running kernel against the grub default | **the kernel split** (the transaction installed a `kernel` package): under Paul's standing approval the orchestrator may reboot Rocky cleanly onto it; then a new fill and its review | the kernel plan (stock default), the argv record, `session.sh` (`STOCK`, `RPID`, `RLSTART`, `NG`), `p5-recheck.py`, `p0b-swap.py`, the stage tarballs |
| `python3.9` SHA256 (`f52d9acc…`) | a reviewed update | its pin in Phases 1, 3 and 4 and the observer's interpreter pin |
| `podman`, `crun`, `conmon`, `seccomp.json` (SHA256 and NEVRA) | a reviewed update | `pod/pod-request.TEMPLATE.json` (derived again), then `fill-helper-pins.py refresh` (never by hand), then `hpin`, `session.sh`'s pin, `pins.json` |
| Rocky's PID (27), start time (2026-12-15 05:30:56Z) and boot ID (`fe834313-…`) | a Rocky restart: a new fill and its review | as for the kernel split, without the kernel plan |
| `authorized_keys` hash (`48ca9084…`) | stop and ask Paul | its pin in Phases 1, 4, 5x and 12 |
| the iormesh check (Phase 0 block 2) | a finding line (exit 1): the run waits, and the orchestrator coordinates | none |

On f3 the same step reads the boot time, the VM list, the modules, swap,
memory, the UEFI vars and `ssh`:
- **an f3 reboot or changed UEFI vars (`d37b2504…` since the refresh):** a new fill and its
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

**Step 4, the small reviewed update when dnf #81 (or later) changed
nothing pinned.** Enter it only when all of these hold; anything else
follows the table:
- the `dnf newest transaction is #80` verdict says `DIFF` and every other
  verdict says `OK`;
- the only `CHECK` lines are in `rocky-upgrade` and `rocky-dnflast`: the
  new top dnf row(s) and the bottom row(s) they push out of the three-row
  list, and in `rocky-dnflast` the new transaction's `Transaction ID`,
  `Begin time` and package lines replacing #80's;
- none of the new transaction's package lines names a pinned package
  (`kernel*`, `python3*`, `podman`, `crun`, `conmon`,
  `containers-common`);
- the `needs-restarting` lines are unchanged (no `CHECK` line there).
1. Record `rocky 'dnf history info <ID>'` (read-only) beside the
   comparison.
2. In `$D/sh/n1-gate.py` set `FACTS_TOP = (<ID>, "<YYYY-MM-DD HH:MM>")`
   from the new top row, and its comment.
3. In `$D/scratch/make-session35.py` change the header text so that
   `session.sh`'s comment stays true (name `FACTS_TOP` for dnf #<ID>).
   Then `mv $D/session.sh $D/scratch/session.sh.before-<ID>` and
   `python3 -I -B $D/scratch/make-session35.py $D/session.sh`: it rebuilds
   `session.sh` with the new `n1-gate.py` hash in `hpin` and prints the
   new hash.
4. In `$D/run-sheet.md` replace the old `session.sh` hash (Phase 0
   block 1 and the session-setup summary) and the "#80" expectations
   (header list, N1, Phase 1's `p1-upgrade.json` line). In
   `$D/make-pins.py` update the #80 texts to #<ID>. Then
   `mv $D/pins.json $D/scratch/` and `python3 -I -B $D/make-pins.py
   $D/pins.json`.
5. Update the checkers to #<ID>: in `$D/scratch/runday-diff.py` the
   verdict's `"80"` and its label; in `$D/scratch/gate-tests.py` the
   default `top` row of `up()` and the "#80" labels. Run again:
   `scratch/gate-tests.py`, `fill-helper-pins.py check $D` and
   `requests`, `f3-csh-lint.py run-sheet.md session.sh`, `p10-dryrun.py
   run $D`, and the sheet's Phase 0 block 1. All must pass.
6. Publish the changed `run-sheet.md`, `pins.json` and this README with
   the diff, and get it reviewed before step 5 of the order.

A second Phase 1 needs `p1begin` and a new label. Never reuse passes, `EA`,
window plans, boot entry IDs or readings from an earlier attempt.

The N1 gate refuses a Phase 5 start sooner than 35 minutes after the nightly
run, and later than 21:25 UTC on the run day. Phase 2 does not start before
then either. **The sheet's fixed UTC cutoffs assume winter time (EET,
UTC+2).**

## Inputs

[pins.json](pins.json) holds the full hashes. The main ones:

| Input | SHA256 |
|---|---|
| Pin commit / tools snapshot | `1a3236fd5e61fe43852afee853970fd95ae507fc` |
| `controller.py` / `guest.py` / `pod_fixture.py` | `b851b32601c2b8a6bfae3c36c3a6e65f3459b1890bcdedeb89ddf99f7d0abbc6` / `adb0ec3d…` / `cde57d9b…` |
| `rehearsal.py` / `p10-dryrun.py` / `guard-budget.py` | `9760b7ce…` / `49b2f902…` / `5585c268…` |
| Candidate manifest | `9d4d5af8bd1924e223b16b9e269f1f3ea5cd6501abc565dfb5e9081b59476b08` (built from `5ecabfd8`) |
| Daemon / kernel build ID / exporter | `dd18f811d7bf1ab280588a4ec6497788e7e18ff0772f7d26a8eb0bea83770517` (new) / `feefd6ba…`, bzImage `c95c5de8…` (reused) / `4be8a0b9…` (reused) |
| `controlledruntime.test` / `fdescfs-namespace` | `9f9d5160…` / `94546d77…` |
| `hfs-runtime-prep` / signer | `2198bcaa…` / `5c76e8d2…` (go1.27.4 at `1a3236fd`) |
| Spec | `91342617…` (LiveFamilies 92) |
| Bundle: runtime config / request template / volume-init | `8395ba05…` / `6d5b9adb…` / `2015cb80…` |
| Argv record | `0757f30e752382380211662ee29ee75bb3689a07f0eae61a97bedd93c7807f75`, args `e2422c5e…` (UEFI vars `d37b2504…`; refreshed 2026-12-15) |
| Kernel plan | `6597760f2753979f27ec775bad1ceed3a51dc099e70065d48617d9e19746f288` (stock default `5.14.0-741.35.1.el9_9`; refreshed 2026-12-15) |
| Bootstrap template / filled plan | `2b5a924c…` / `df5f8979…` (refreshed 2026-12-15) |
| Batch template / guard argv / pod template | `9415ad25…` / `b056216b…` / `11208420…` |
| Lock-probe templates m0 / m1-T8 | `aff7a344…` / `f178ec4c…` |
| Window pins | `260b19a2…` |
| Staging tarballs f3 / Rocky | `9f3a84fd23038a30dcedca28ca448e117085547810e14089775e0adac290c90f` / `8eaafe4ad90ee048987b2edddbabe1329e5b69f4cddb8bc31bd830959fde6a82` (refreshed 2026-12-15) |
| `session.sh` / watcher | `2c725be15ff38cdf85671d89a1780efdd6f015841a7a7e66466fe783f11925d9` / `ec248418…` (`session.sh` refreshed 2026-12-15) |
| Rocky `authorized_keys` | `48ca9084…` (unchanged) |

The private keys, the runtime config and the tarballs are never
committed. The operator key path is
`/home/paul/tmp/claude/hfs-xz3-20261214-r35/zq3-r35-fill/operator/operator-signing-key`.
The bundle's request template names this path. The empty `0700`
directory exists and was never opened by the fill. The orchestrator
copies the key there only after this fill's review passes, and removes
the copy in Phase 12 block 3 and on every stop path after the copy.

## Checks

The checks of the first fill (2026-12-14), as they ran then. The
2026-12-15 refresh ran the affected ones again on the refreshed files;
see [Refresh 2026-12-15](#refresh-2026-12-15-dnf-80-kernel-split-rocky-reboot).

All checks ran on the workstation; the only host contact is named at the
top. Heavy steps ran in memory-capped scopes (`systemd-run --user --scope
-p MemoryMax=… -p MemorySwapMax=0`). No scope was killed.

- **Candidate** ([evidence](../../../../tools/integration/artifacts/evidence/xz3-20261214-r35/README.md)):
  the daemon built twice with equal bytes; `assemble.py` and `admit.py`
  admitted `9d4d5af8…`; `check_candidate.py` refused all 26 mutations;
  the kernel checks ran again under `5ecabfd8` and the kernel and exporter
  are reused byte for byte. The guest harness suites `view`,
  `view-pressure`, `capture`, `requests`, `dirty`, `controlled`,
  `object-check` and `controlled-provider` exit 0. **`controlled_received
  --scenario both` exits 0 in 2,943 s** (65 `--- PASS`, no failure; 6G
  scope under the shared harness lock, started 16:02:31Z).
- **Phase 10 dry run past T4 (625):** `p10-dryrun.py run $D`: `rc=0`,
  `"pass": true`, 43 lines, no finding. Its first run found that this
  fill's T10 VIEW_WAIT line used a fallback text the dry run had no
  synthetic answer for; the line now uses the sheet's usual `dmesg` form
  (`|| echo no-hfs-block`), and the T10 rule says what that text means.
- **`f3-csh-lint.py run-sheet.md session.sh`:** rc 0.
- **Guard budget (725):** `sh/guard-budget.py` equals the committed tool;
  `scratch/budget-tests.py` **ALL-OK, 33 cases** on zq3-r30's real
  journal: every step's latest start (Phase 9 3085 s, T1-T3 2234, T4
  2199, T6 3000, **T7 1624**, T7run 2685, T9 2310, T10 2910, T8 2760) is
  GO and one second later STOP; T7's STOP names `then` T9, and
  `phase11` past T9's own latest start; malformed journals refuse.
- **Step 8 gate** (`scratch/step8-sheet35.py`): the 16 tests of
  `test_sheet_pass_step8.py` on the sheet's Phase 11 block 3: OK; all six
  `$W restore` lines gated.
- **Sheet text tests** (ported to r35): `text4-tests.py` 12 OK;
  `text3-tests.py` 15 OK. Two r35 changes are allowed by name in them:
  T9's new counts line (925) and run-day step 6 (no per-run GO).
- **Helper pins (0y4):** `fill-helper-pins.py check` (`24 helpers, 4
  pins, 0 findings`) and `requests` (`"pass": true`, three requests).
- **Every `sh/*` helper that can run at fill time**
  (`scratch/helper-tests.sh`, `scratch/helpers-run.sh`), on zq3-r31's and
  **zq3-r34's** real records:
  - `p4-observer.py` passes both runs' records renamed with daemon
    `dd18f811…`; it refuses them renamed with their own daemons
    (`26d1f3a7…`, `b7b884b6…`) and unrenamed;
  - `p5-recheck.py` passes `Mon Dec 14 06:56:27 2026` and refuses
    zq3-r31's, the r32 fill's and zq3-r34's lstart; it refuses zq3-r29's
    boot;
  - `p5-estimate.py` reproduces zq3-r31's and zq3-r34's two estimates
    byte for byte; `p11-fence.py` reads both runs' Phase 11 and T2 inputs;
  - the NG line passes the native guard's `parse_args`/`check_request`
    with `79643 'Mon Dec 14 06:56:27 2026'`;
  - `p9-observe.py` and `p10-retained.py` refuse the superseded r31
    candidate and name the r35 rebuild.
- **N1 gate (`scratch/gate-tests.py`): ALL-OK, 27 cases.** The real
  16:04Z records give GO at 21:15Z and 21:25Z and STOP at 21:26Z; they
  STOP on the 15th; a fresh Phase 1 on the 15th or 16th with that day's
  stamp and #79 gives GO; 25 minutes after the upgrade STOP, 35 minutes
  GO; synthetic #80 and real #78 and #76 give `dnf_unchanged` false and
  the gate STOP.
- **Run-day comparison:** the trial at 20:03:18Z gave rc 0 after two new
  `expected` patterns (a 5-digit active page count, and zrepl's own
  `zfs release` process and a zombie in f3's process list). Before them it
  flagged exactly those 4 lines; every verdict was `OK`.
- **Fill tests (ported to r35):** `p0b-swap-tests.py` 31 OK;
  `mem-floor-tests.py` 9 OK; `evpick-tests.py` 11 OK; `r29-1-tests.py` 8
  OK, `r29-2-tests.py` 12 OK, `r29-3-tests.py` 7 OK.
- **Repository tests at `1a3236fd`:** `test_guard_budget`,
  `test_p10_dryrun` and the sheet-pass tests (`test_sheet_pass`,
  `_lines`, `_step8`) OK in the tools snapshot; `test_fill_delta` 27 OK
  in the git worktree (in the snapshot, which has no `.git`, its one
  `git diff` test cannot run). The retained9p suite, run from inside
  `tools/lab/retained9p` with `/usr/bin/python3 -m unittest`: **568 OK**
  (1 skipped). Go `-race` once, on the two daemon packages that 225 and
  825 changed (`internal/controlledvalidation`,
  `internal/controlledruntime`): `controlledvalidation` **ok** (108 s);
  `controlledruntime` **did not finish**: it hit `go test`'s default
  10-minute package timeout under `-race` (running
  `TestRuntimeAssemblyOlderReleaseBesideNewerLease` at 9 s), with no
  `DATA RACE` report and no failed test before it. The worker rule runs
  `-race` once, so it was not repeated with a longer `-timeout`; that
  package's race coverage is a gap for the reviewer.
- **Live family mode:** `scratch/family-mode-check.py` 0 findings;
  `scratch/watch-test.py` 9/9 PASS.
- **Plans and negatives:** the bootstrap template refuses and the filled
  plan passes; the r32 manifest and daemon, and r31's and r34's kernel
  plans, refuse; the guard argv equals `bootstrap.py`'s.
- **Fresh volume (lv4):** `make-pins.py` checks the volume and session
  IDs against zq3-r31's, the r32 fill's, zq3-r33's and zq3-r34's. They
  differ.
- **fill-delta:** `fill-delta.py` against the zq3-r34 fill says **FULL
  REVIEW REQUIRED** (exit 1), as expected for a new candidate.
- **Secrets:** `gitleaks` (see the commit), and a check that the public
  directory holds only the README, the sheet, `pins.json` and the public
  facts, with no private key block. `scratch/secret-scan.py` was **not
  run**: it reads the host private keys from the runtime config, and this
  fill opens no key material.

## Open risks

The risks of the r34 fill stand where zq3-r34 did not retire them
([r34 README](../20261213-zq3-r34-filled-plan/README.md#open-risks)):
cy4's probe retry has not run in the lab; sheet lines from T3 on have not
run on a real host since r30; no measured timeline past T4; iormesh;
`p10-retained.py` ran only to its designed refusals.

What is new:
- **R1 R34-1 is not fixed and its cause is unproven.** If a release fails
  again, the run stops there (a finding, never retried) and the
  high-water mark stays at T1-T4. The new evidence (225's `Holds`, the
  clock samples, the Recent claims, the `dmesg` cut) should tell
  [R34-1](../../R34-1-release-eagain.md)'s candidates apart. It does not
  fix anything.
- **R2 PM-1's guest kernel log line is not in r35 (known gap).** A silent
  `-EAGAIN` exit inside the guest kernel (candidates 1 and 2) leaves no
  kernel line, because the line needs a kernel patch and this run reuses
  the kernel. There is no kretprobe either (`CONFIG_KPROBES` is not set,
  so no `KPROBE_EVENTS`). A release failure without a matching Recent
  claim therefore points to a kernel-local exit but cannot say which one.
- **R3 a25: T7 on a kernel without cgroup BPF.** T7's `podman run` may
  fail on missing cgroup-BPF device rules (above). It is a T7 finding;
  T9 follows.
- **R4 the release evidence costs time.** Each case adds two OBSERVEs
  (55 s bound each) and about 10 s for the clock, `dmesg` and local lines.
  The committed step seconds do not include them: 120 s per case against
  the 90 s of slack in each T1-T4 row, so a case that started at its
  latest start and hit every bound would end up to 30 s into the 300 s
  reserve. Measured cases are far below their bounds (zq3-r34: T1 probe
  200.8 s, release 124.8 s). `gbudget` still decides every later step from
  the real clock.
- **R5 first run of the daemon `dd18f811…`** (225's `Holds` record, 825's
  keepalive): Phase 4 step 1a qualifies it for the first time, and the
  rehearsal's phase-probe leg runs the keepalive path first.
- **R6 the rehearsal legs and Phase 9's SELinux pass have not run in a
  full sheet.** **The dispatch leg's place differs from the doc:**
  [Run-sheet passes](../../Run-sheet-passes.md) puts it as the last block
  of Phase 1; this sheet runs it inside Phase 1 block 1, after `pgrant
  p1-vms` and before `memgate`. The leg takes about 6 minutes (the 320 s
  hold), and `p1ok` refuses a memory pass older than 900 s at Phase 1a;
  run after `memgate`, the leg would leave too little of that age. Its
  lines are the doc's, verbatim with r35's pins. The phase-probe leg sits
  right after the Phase 4 enrol, as the doc says. A refusal of any leg
  stops before `select`. **Reviewer: please confirm the dispatch-leg
  placement.**
- **R7 run timing.** It is a run on 2026-12-15 (Phase 5 by 21:25 UTC) or
  later; on a later day, step 3's script decides quickly, and a #81 that
  changed nothing pinned needs the small update and its review.
- **R8 Rocky's incarnation.** The refreshed fill pins PID 27, boot
  `fe834313-…` and UEFI vars `d37b2504…` (the first fill's 79643,
  `fa5ae449-…` and `6e780fd3…` are gone with the 05:30:52Z reboot). Any
  restart before the run needs a new fill.
- **R9 memory.** `active_based` was +0.29 GB at the refreshed facts
  (+0.38 GB at the first fill's), two minutes after Rocky's boot; the
  drain and Phase 6, the hard gate, decide.
- **R11 the refresh is not yet reviewed.** The first fill passed its
  review (GO after B1); this refresh changes Rocky facts and pins only and
  needs its own review before the run.
- **R10 f2 replication.** zrepl reports `ExecErr` while pruning non-lab
  snapshots; the lab itself replicated. Not fixed here.

## Reviewer checklist

1. The facts in `pins.json`, `session.sh`, `sh/p5-recheck.py`,
   `sh/p5-estimate.py` and the sheet agree with the refreshed
   [facts/](facts/) (`20261215T053244Z`): PID 27, lstart `Tue Dec 15
   05:30:56 2026`, boot `fe834313-…`, UEFI vars `d37b2504…`, stock
   `741.35.1`, module ids 28 and 29, dnf #80 of 2026-12-15 00:55, f3 boot
   1796721150; 741.34.1, #79 and 79643 appear only as history.
2. **The candidate is `9d4d5af8…`** (daemon `dd18f811…`, window artifacts
   `9f9d5160…`/`94546d77…`), the kernel and exporter are reused byte for
   byte, and the pin commit `1a3236fd` admits it.
3. Every moved hash in the table above is in `pins.json`'s `refill_r35`,
   and nothing else moved apart from the rename.
4. **Obligations 1-8** are where the table above says, and each line does
   what its obligation asks.
5. The release evidence (225): the sequence of lines in blocks 3 to 6,
   the moved sequence table (`L+18` for T9's pre-arm), the `RT`
   reassignment after each release, and that a failed release stops the
   matrix and is never retried.
6. The guard budget (725): `sh/guard-budget.py` equals the committed
   tool; `gbudget T7`, `budgetok T7run` and the STOP exception text.
7. The T10 rule (925) and the VIEW_WAIT line's session UUID (m0,
   `9065e61a-…`).
8. The 025 legs: their places (the dispatch leg before `memgate`, not as
   the last block of Phase 1; R6), the six passes, and `p5ok select`.
9. The "No per-run GO" text: the standing approval, answers (a)-(c), and
   (d) not applying.
10. The run-day refresh: `runday-compare.sh` runs only read-only
    commands, and `runday-diff.py`'s `expected` patterns (two new ones)
    hide no pinned value.
11. No key material or token is in the commit; `operator/` was never
    opened.
