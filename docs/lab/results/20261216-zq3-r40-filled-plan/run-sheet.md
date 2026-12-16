# zq3-r40 run sheet (filled 2026-12-16)

[Summary](README.md) · [Pins](pins.json) · [Run plan](../../zq3-run-plan.md) ·
[Phase 1 facts](facts/) · [zq3-r39 fill](../20261216-zq3-r39-filled-plan/run-sheet.md) ·
[zq3-r39 record](../20261216-zq3-r39/README.md) ·
[zq3-r38 record](../20261216-zq3-r38/README.md) ·
[r39 candidate](../../../../tools/integration/artifacts/evidence/xz3-20261216-r39/README.md) ·
[R38-3](../../R38-3-recall-blocked-domain.md) · [R34-1](../../R34-1-release-eagain.md) ·
[r35 pre-mortem](../../r35-premortem.md) · [Run-sheet passes](../../Run-sheet-passes.md)

Ordered commands for run `zq3-r40`, the fortieth attempt of zq3, with
the values filled on 2026-12-16 from the pin commit `8eca67b0` (`main`
after z35, 045 and 145; 145's reviewed head `9f522ffb` has the same
`tools/` and `docs/lab` bytes). **zq3-r40 is the zq3-r39 fill refreshed
on the same r39 candidate `9cd7f951…`** (task y35, from `1a9c605b`;
nothing rebuilt: daemon `597d6ad7…`, guest kernel `04b09fb2…`, exporter
`4be8a0b9…`; the package is a reflink copy in the zq3-r40 run root,
checked file by file against its manifest). zq3-r39 reached READY with
this daemon, passed T1-T4 and T8, reached T9's expected classification,
T10 FENCED and counted T11 for the first time ("K04 (host-exchange,
weaker)"); **T7 ran to its end and failed only on its audit evidence**
(R39-1: the run's own SSH logins grew the audit log by 451,878 bytes in
195 s, over the fixture's 256 KiB raw bound; a harness defect), so T6
was unrun ([zq3-r39 record](../20261216-zq3-r39/README.md)). The order
stays **T1-T4, T7, T6, T9, T10, T11, T8** (t25). What moved:
`pod_fixture.py` (z35: the audit read keeps only AVC denial lines, at
most 256 of them, from a delta of at most 32 MiB read in 256 KiB chunks;
an unreadable log after the mark is now a complete `t7_pass` false,
exit 1, not a refusal; 045: `RUN_SECONDS` 465 and the new workload
pin), `pod_workload.py` (045: the workload deadline 390 s, so **a new
pod rootfs digest**), `guest-lock-probe.py` (045: the T6 probe's overall
maximum 400 s, its request 400 s), `rehearsal.py` (045: the Phase 1 and
Phase 3 holds 480 s), **`guard-budget.py` (145: `T7early` charges T7, the
71 s gap and T6, latest start + 2004 s; its STOP offers `T7alone`, T7
alone, + 2535 s, then `T6late`; `T6late` charges T6 alone, + 2840 s;
`T9` keeps its own gate, + 2310 s: a slow run drops T9-T11 first, then
T6, and T7 last)**, the tool timeouts that go with them (T7 line 570 to
750 s, T6 line 460 s never more), the zq3-r39 review's run-day items
and N1 in the text, written forms for the zq3-r39 run log's deviations
D-1 to D-3, the run ID and its paths, a fresh volume and sessions, and
the read-only facts of **2026-12-16 18:09:37Z**: zq3-r39's Phase 12
started Rocky again on the stock `5.14.0-741.35.1.el9_9` (bhyve PID
19070, lstart 2026-12-16 14:42:11Z, boot `85d1853c-…`, new UEFI vars),
dnf is still at #81, and f3's modules are loaded as fdescfs id 33 and
fusefs id 34 ("New for zq3-r40" below). **145's gate is met:** 145
passed its review round 2 and is merged (`main` `8eca67b0`); this fill
is pinned to that merge, and the run's gate is this fill's own review.
The run is on 2026-12-16 (Phase 5 by 21:25 UTC) or a later day ("Run
timing" below).

**No per-run GO (Paul's standing approval of 2026-12-13, AGENTS.md: "you
never ever need my GOs and approvals").** The run needs only this fill's
review: **nothing in this sheet may run before the review has passed**,
except the read-only Phase 0 block and the run day's comparison facts.
Wherever this sheet says "Paul's GO", "final GO" or "the GO", read: this
fill's review has passed (Paul's standing approval, AGENTS.md), recorded
on zq3. The answers Paul gave for zq3-r31, zq3-r33 and zq3-r34 stand and
are not reopened: (a) the helper-refusal rule, (b) the memory rule on
both Phase 0b paths with Phase 6 the hard gate, (c) live mode
`LiveFamilies` 92. The zq3-r34 answer (d), the r32 candidate reused as
built, does not apply: this is the r39 rebuild, reused from zq3-r39
(zq3-r35 to zq3-r39 asked nothing new). The AGENTS.md hard rules
(no production data, never force-kill Rocky, never run the three guests
with Rocky, never touch the received sink or iormesh, never read release
tokens or key material, preserve failed resources) bind every line.

**High-water mark: T1-T4, T6, T8-T10** (zq3-r36, 2026-12-15: T1-T4,
T6 and T8 passed, T9 was classified as expected and T10 FENCED as
expected; w25 found its T11 vacuous, so T11 no longer counts; T5 is
deferred; the mark is per run, docs/Direction.md). zq3-r38 and
zq3-r39 moved nothing: zq3-r39 reached T1-T4, T8, T9, T10 and T11
(weaker) but not T6, which was unrun after its failed T7. **To move it,
zq3-r40 must reach, in this one run, r36's set (T1-T4, T6, T8-T10) and
one step more:** T7 passed, or T11 counted ("K04 (host-exchange,
weaker)", with `k04_refusal_observed` true on that basis). T6 runs only
after a T7 that passed or never started, so a failed T7 again leaves T6
unrun; passing the other steps again does not move it.

**zq3-r39** (2026-12-16, the r39 candidate) reached READY (37 s after
the launch) and `usable` in live mode with the new daemon `597d6ad7…`
(Phase 4 step 1a passed). **T1-T4 passed and were released** (R37-1 did
not recur), **T7 ran to its end** (both containers `container_t`, w1
joined w0, `sit0` accepted with `IPV6_SIT=y`: R38-1 and R38-2 fixed) and
**failed only on "audit: AVC evidence incomplete (rotated, unreadable or
oversized)"** (R39-1, harness; z35 fixed the bound), so **T6 was unrun**;
the T9 precondition held (no T7 container running, a quiesced pre-ARM
OBSERVE with `Leases` 0), **T9 reached
`dropped-reply-effect-committed-and-visible`** (m1's re-read succeeded:
R38-3 did not recur), **T10 FENCED**, **T11 counted for the first time
as "K04 (host-exchange, weaker)"**, and **T8 passed**. w35's fence did
not fire (no recall waited on a silent participant). No product defect
was found. **zq3-r38** (2026-12-16, the r38 candidate) reached READY and `usable`
in live mode: the r38 kernel booted Enforcing with both mounts, and the
daemon `8c936d1e…` passed Phase 4 step 1a. **T1-T4 passed and were
released** (R37-1 did not recur; no `eagain-exit` line in any capture,
the whole boot included) and **T8 passed**. **T7 ran for the first time
and failed** in about 6 s on two harness points: podman refused w1's
`--ipc=container:` join of a w0 started with `--ipc=private` (R38-1),
and w0's network namespace had a `sit0` link (R38-2); T6 was unrun
after it. **T9 came out `inconsistent`:** m0 was blocked as designed
(`armed_domain_blocked` true, `EACCES`), but m1's re-read started 5.3 s
after the CALL, met an ALL-scope `EXPECTED_TARGET` recall that waited
for the blocked m0, and timed out (errno 110) (R38-3). T10's RESTART was
refused (`Leases` 2, `Recall` true) and T11 was unrun. Its pre-ARM
OBSERVE already showed `Leases` 1 (zq3-r36's showed 0), and w0 had been
left in place after T7's failure: a w0 still using m0 is the likely
source of m0's leases, which the record cannot rule out. **zq3-r37**
stopped at T1 on a guest `EAGAIN` with no kernel line (R37-1);
**zq3-r36** ran the whole matrix but T7 (R36-1) and found R36-2, which
u25 fixed in the correlator. zq3-r35 ran no case (Phase 3 stop, R35-1).
zq3-r34 ran on 2026-12-14 and was partial. T1 passed, was correlated and
was released. T2 `sync` ran and was correlated, but **its release failed
after 32.9 s with a guest `EAGAIN` at the payload `stat`** (R34-1,
`release-dispatching-uncertain`): SSH stayed up (y15's `transport.json`:
`exited`, returncode 1, `ssh_error_exit` false), and the sheet forbade a
second release. T3 to T11 and T8 did not run. [R34-1](../../R34-1-release-eagain.md)
names three candidates (1: a lease acquisition that returns `-EAGAIN`
inside the guest kernel; 2: the earmarked allocation fence; 3: a host
CALL/TERMINAL `WouldBlock`, including the `Reserve` hold) and proves none.
**R34-1 and R37-1 are not fixed in this candidate;** their cause is
unproven. This run collects the evidence that tells the candidates
apart (225, below, and z25's `eagain-exit` line) and stops at the first
release failure, never retrying it.

**Purpose of this run:** the whole matrix on the r39 candidate again,
**with T7 on z35's fixture and then T6 in the same run** (T6 has not run
since zq3-r36 and never on this kernel), under 045's raised T6 and T7
limits and 145's guard priority (a slow run drops T9-T11 before T6, and
T6 before T7). Kept from zq3-r39: the T9 precondition (no T7 container
running, a quiesced pre-ARM OBSERVE) and w35's re-read wait, x35's lease
summaries, z25's guest log lines read at every block grep, release
evidence around every release dispatch (225), the 025 rehearsal legs run
before `stop-rocky`, the post-T4 lines dry-run at the fill and in Phase
0 (625), the pod fixture without swap pins (425/c25), v35's
two-container preflight, the T10 rule (925) and Phase 9's SELinux label
and boolean (525).
**Cases that run, in this order (t25, the T7-early order):** T1, T2,
T3, T4, **T7, T6**, T9, T10, T11, T8. T7 while `gbudget T7early` says GO,
or, after its STOP with `"then": "T7alone"`, while `gbudget T7alone`
says GO (a STOP otherwise names `"then"` T6late or phase11; the chain
keeps T9 too, which it cannot name in practice); T6 only after a T7 that
passed (`t7_pass` exactly `True`) or never started, and only while
`gbudget T6late` says GO (a STOP names phase11, or T9 in theory); **T9
only after the "T9 precondition" block and only with its `t9-quiesced`
pass** (else T9, T10 and T11 are unrun for that reason, then T8 and Phase
11), and only while `gbudget T9` says GO (a STOP after T7 and T6:
"dropped by priority (145)"). **Deferred, not run:** T5
`mapped-pressure` (z64; it runs zero times). T6b stays recorded as
unsupported. **Never run on a real host so far:** **T7 has never
passed** (zq3-r39's T7 ran to its end and failed on its audit bound),
z35's chunked audit read, the T6 probe at its 400 s budget, the
`T7alone` path and **T6's lock work on this kernel** (T6 last ran in
zq3-r36, on the r31 kernel `feefd6ba…`). T6's and T8's
`guest-lock-probe.py` lines (9r4) passed in zq3-r36; T8's again in
zq3-r38 and zq3-r39.

This run's candidate is **the r39 rebuild `9cd7f951…`** (task y35,
from `1a9c605b`, also its repository baseline; no unmerged branch is in
it; [evidence](../../../../tools/integration/artifacts/evidence/xz3-20261216-r39/README.md)).
**Its daemon ran on the lab once, in zq3-r39** (Phase 4 step 1a,
READY, `usable` and the whole matrix but T6); nothing of it was rebuilt
for zq3-r40. Its parts:
- **the CGO daemon** `597d6ad7…` (**qualified on f3 in zq3-r39**):
  rebuilt twice from `1a9c605b`, both builds equal (GNU build ID
  `e0cee6d5…`, 12,304,048 bytes). On top of the r38 daemon `8c936d1e…`
  (qualified on f3 in zq3-r38) it adds **w35** (R38-3: a participant that
  stays silent in RECALL for 60 s while all it holds are observation
  leases is fenced, and those leases are revoked in the same write; a
  PAGE or OBJECT lease still blocks the recall), **x35** (OBSERVE's ledger
  evidence carries `LeaseKinds`, `LeaseRows` (at most 8 rows: `Domain`,
  `Kind`, `Mode`, `Targeted`, `Active`) and `LeasesOmitted`, token-free),
  **435**'s R11 daemon serve path and the normalnode lint fix, **435 off by
  default**: this run's runtime config enables none of the R10/R11
  wiring. Phase 4 step 1a qualifies it again, as every run does
  (`--runtime-sha256`, the `usable` gate; zq3-r39 passed it);
- **the probe `installed.py`** `a9854c20…` (by4, unchanged): the daemon
  embeds it, and `observer_key.py` (`b941600d…`, pinned in `okpin`) and
  the batch template's `probe_sha256` (`guest.py` `bdfd9ffe…`, 225 with
  e25's one `payload_index` order) pin it;
- **the window artifacts, rebuilt with it from `1a9c605b`:**
  `controlledruntime.test` `a6d29576…`, `fdescfs-namespace` `3dd8f2cf…`
  (DWARF only; stripped it equals r38's), inspector = the daemon. The
  window controller `fdescfs-window.py` (`a19bd9ec…`) is unchanged;
- **the guest kernel, reused byte for byte (booted in zq3-r38 and zq3-r39):**
  `6.1.190-hfs-xz3`, bzImage `067fae10…`, GNU build ID `04b09fb2…`, from
  the r38 package (`kernel-recheck.json` in the evidence: the r35 kernel
  checks rerun under the `1a9c605b` tooling). It has **a25**'s config
  (`CONFIG_BPF_SYSCALL`, `CONFIG_CGROUP_BPF`, `CONFIG_CGROUP_DEVICE`) and
  **z25**'s patches 0003 and 0004 (an `eagain-exit` line for every silent
  `-EAGAIN` exit of the 9p-hfs client; `did not settle before` for a
  recall that does not end in time). Its resolved config also has
  `CONFIG_IPV6_SIT=y` (the fragment's `CONFIG_IPV6` pulls it in by
  default), so every new network namespace gets a down `sit0` device
  (R38-2); v35's fixture accepts it only under the run plan's conditions
  (Phase 10, T7). The release string is unchanged, so the BLS entry ID is
  the same as zq3-r38's and zq3-r39's; **Phase 3 still checks the build ID**
  (`04b09fb2…`) before the window and Phase 9 checks the booted one. Its
  config still has no `CONFIG_KPROBES` (so no `KPROBE_EVENTS`),
  `CONFIG_SWAP` or `CONFIG_DEBUG_FS` (release evidence (f));
- **the native exporter, unchanged bytes** `4be8a0b9…` (br4), reused byte
  for byte. It ran in zq3-r29 attempt 4, zq3-r30 to zq3-r34 and zq3-r36
  to zq3-r39;
- **family mode is LIVE, `LiveFamilies` 92 (tx4), as in zq3-r33 and
  zq3-r34.** The spec signs it, the bundle's runtime config carries it
  (Phase 0 checks it), the daemon writes it as the last key of the
  proposal's `Bounds`, and the signed enrollment copies it. **The run
  never runs legacy:** the watcher refuses to sign an enrollment whose
  proposal lacks the bound (Phase 8), and two lines after READY check the
  proposal and the signed enrollment and stop before T1 without it;
- **a fresh volume and enrollment (lv4):** `SourceBytes` (6 MiB) is a
  budget for the volume's **lifetime**, not for its live tree. So this run
  never reuses a volume: the bundle was generated anew (new sessions, a
  new volume ID, never an earlier run's), the staging
  prefix `/var/tmp/hfs-validation-xz3/zq3-r40` must be absent in Phase 2
  (pass `p2-absent`), and Phase 7 initialises the volume there (`status`
  exactly `initialised`, pass `p7-volume`). **T5 runs zero times;**
- **`hfs_fdattr` stays enabled**; every mountinfo row must show the option
  once, right after `cache=mmap`;
- **helper pins are checked before the window (0y4, R30-1):** Phase 0 runs
  `fill-helper-pins.py check` and `fill-helper-pins.py requests` behind
  `hpin`. A finding there means the run does not start. The fill ran both
  (25 helpers, 0 findings; README) and ran every `sh/*` helper it can
  without the lab;
- **the Phase 10 dry run past T4 (625, PM-5):** Phase 0 block 1 runs
  `p10-dryrun.py run $D` behind `hpin`: every post-T4 line of this sheet
  on synthetic state, with no host. `rc=0`, `"pass": true` and no finding
  are required (the fill's own run: README);
- **the pre-window rehearsal legs (025):** the dispatch leg (Phase 1), the
  T8-form lock probe, the pod preflight with the SELinux queries, the
  480 s hold (045) and the f3 host snapshot (Phase 3), and the guest phase probe
  (Phase 4) all run while Rocky still runs its stock kernel, **before
  `stop-rocky`**; `p5ok select` needs all six passes. The rehearsal of
  2026-12-14 08:41Z had to skip the pod preflight, the host snapshot and
  the phase probe (they need a fill's staging); this sheet runs them;
- **release evidence around every release dispatch (225, R34-1):** an
  OBSERVE right before and right after each release, a guest/host clock
  sample on each side, a guest `dmesg` cut bracketing the failure's
  `wall_ns`, and a written rule for reading them (Phase 10, "Release
  evidence"). **Any release `EAGAIN` or other release failure is a stop
  and a finding (`release-dispatching-uncertain`), never retried.** No
  kretprobe: the test kernel has no `KPROBE_EVENTS`. **PM-1's guest
  kernel log line is in this kernel (z25's `eagain-exit`):** a guest
  `EAGAIN` should now come with an `eagain-exit` line in the `dmesg` cut;
  none is itself a finding to record (Phase 10, "Guest log findings").
  **Timing rule (R37-1):** a gap between a recall and the failure is read
  from the reply's monotonic time only where a reviewed, token-safe tool
  outputs it, otherwise it is recorded as unknown; never open a
  `stdout.log` for it, and `last_failure.wall_ns` is not the error time
  (it came after the fd cleanup: 8.4 s in zq3-r37);
- **the guard budget (725, PM-4; t25, R36-1; 045's charges; 145's
  priority):** `gbudget T7early` charges T7 (765 s), the 71 s gap and
  `T6late` (460 s): latest start launch + 2004 s, so a worst-case T7
  still leaves T6 its own GO. Its STOP names `then` **`T7alone`** (T7
  alone, 765 s, latest start + 2535 s: a T7 that no longer fits with T6
  still runs before T6 and T9), else `T6late`, else `T9`, else phase11
  (`ON_STOP`). `gbudget T6late` charges T6 alone (latest start
  + 2840 s); its STOP names phase11 (or T9, which it cannot name in
  practice: T9's latest start, + 2310 s, lies before both). `T7run`
  (765 s) gates the started T7's run line. `T9` keeps its own 990 s gate
  (+ 2310 s), so **a slow run drops T9-T11 first, then T6, and T7 last**
  (run plan, 145). T9's re-read wait (at most 71 s, w35) and the
  precondition lines come out of T9's 405 s slack, and the T9
  precondition's pod wait (at most about 285 s, only after a T7 that left
  a container running) runs before `gbudget T9`, which then charges it
  (Phase 10, "Guard budget"). The guard stays 3600 s; Phase 9 checks the
  guard's `intent.json` says `"max_seconds": 3600`;
- **T9 and T10 (925, PM-7):** T9 records m0's view-controller counts at
  its post-CALL OBSERVE; T10's rule classifies a refused RESTART by m0's
  guest `dmesg` (Phase 10, T10);
- **the T9 precondition (since zq3-r39, R38-3; the default taken under
  Paul's "always assume the default"):** right before T9's ARM, (a) no T7
  container may be running (the "T9 precondition" block reads Rocky's
  `podman ps` on this run's names and the `conmon` processes, token-free;
  one bounded wait of at most 8 × 30 s for a normal exit, never a kill,
  `podman rm -f` or unmount), and (b) the pre-ARM OBSERVE must pass
  `correlate.py`'s own `quiesced()` (view-controller `Leases` 0,
  `Reservations` 0, `Recall` false, `Matches` true: the rule T10 applies
  before RESTART), through the new helper `sh/p10-t9-quiesced.py` and its
  pass `t9-quiesced`, which the ARM command needs. **If either is not
  met, T9 is not armed:** T9, T10 and T11 are unrun for that reason, T8
  runs (if its request exists) and then Phase 11. zq3-r38's pre-ARM
  OBSERVE showed `Leases` 1 with w0 left in place; zq3-r36's and
  zq3-r39's showed 0 (zq3-r39: both parts met, T9 armed);
- **x35's lease summary (evidence, never a gate):** the run plan's two
  token-free `jq` lines print `LeaseKinds`, `LeaseRows` and
  `LeasesOmitted` from the pre-ARM OBSERVE (before the ARM) and from
  T10's post-quiesce OBSERVE (before the RESTART command); they read only
  OBSERVE JSON, never a `stdout.log`;
- **T9's re-read at least 70 s after the CALL returns (w35):** a wait line
  between the post-CALL OBSERVE and the re-read waits out the rest of the
  70 s (measured from `t9-call.json`'s write time, which `stat` rounds down
  to the second, so the line waits for 71 s past it) and records the times
  in `t9-reread-wait.txt`. With a quiesced pre-ARM OBSERVE m0 holds no
  lease when it is blocked, so m1's re-read is expected to need no
  recall wait and **T10 is expected to reach its RESTART** (FENCED). If
  m0 held only observation leases anyway, w35 fences it after 60 s and the
  ALL-scope recall ends COMPLETED with a `fenced` row for m0; T10's
  post-quiesce OBSERVE then shows `Recall` false and `Fenced` 1, with
  m0's inactive rows keeping `Leases` above 0, so the RESTART is refused
  for that one reason (PM-7: T10 and T11 unrun, not a finding). An OPEN
  ALL-scope recall that waits more than 60 s for a silent domain is
  still a finding;
- **zq3-r39's run-log deviations (D-1 to D-3) and run-day items:**
  D-1 and D-2 came from the operator's tool, which moves a call over
  180 s to the background: `memgate p1` ran under an outer `timeout 170`
  and the two Phase 8 wait lines with 160 s and 165 s bounds. The lines
  are unchanged; "Rules that apply throughout" now gives a written
  `nohup`-and-poll form that runs a long line unchanged with polls of at
  most 160 s each. D-3 (`jf $E/t10-restart.json outcome` after a
  FENCED RESTART, a KeyError): the RESTART status line now says the
  `outcome` line runs only after `EFFECT_UNREPORTABLE`. The zq3-r39
  review's run-day items 2, 3 and 5 are in the lines' own text (the
  pods wait line's tool timeout at least 600 s; the w35 wait line's at
  least 180 s, right after the post-CALL OBSERVE and its `jq` line; a
  cut T7 run line: confirm `t7-pod.json` is complete or wait for
  `pod_fixture.py` itself to end before block 9). zq3-r38's D-1 to D-5
  fixes stay (three lines print `rc=` themselves, the re-read keeps its
  `tee`, the RESTART argv line prints `RST=none` after a refused
  command);
- **SELinux (525, PM-3):** Phase 9 lists `ls -Zd $G/m0` and reads
  `getsebool virt_use_nfs` (read-only); `virt_use_nfs --> on` is
  required, off stops before T1;
- **T7 with z35's fixture (R39-1) and 045's limits:** `pod_fixture.py`
  `56a76ffa…` reads the audit delta from the mark whole, in 256 KiB
  chunks, and keeps only AVC denial lines (`avc:` and `denied`); it fails
  closed (T7 `t7_pass` false, "AVC evidence incomplete") on rotation,
  truncation, a read error, a delta over 32 MiB or more than 256 kept
  lines. **New exit code:** an unreadable audit log after the mark now
  gives a complete `t7-pod.json` with `t7_pass` false (exit 1) instead of
  a refusal without a verdict (exit 2), and Phase 3's `preflight` writes
  `preflight_pass` false (exit 1) instead of refusing; every line that
  reads those results treats both the same as before (anything but
  `t7_pass` exactly `True`: T6 unrun; anything but `preflight_pass` true:
  no window). 045: the workload deadline is 390 s and `RUN_SECONDS` 465
  (the T7 run line's tool timeout 570 to 750 s, never more), so the pod
  rootfs digest moves (`pod_workload.py` `9415de7d…` is in it twice).
  Kept from v35: w0 `--ipc=shareable`, **Phase 3's 025 preflight starts
  both of T7's containers** (`…-preflight-w0` and `-w1`, no m0 bind) on
  stock Rocky before `stop-rocky`, and `lo` plus a down `sit0` only when
  the booted kernel's `/proc/config.gz` says `CONFIG_IPV6_SIT` is `y` or
  `m` (recorded in the "T6 after T7" block). zq3-r39's T7 used all of
  this on the guest kernel (w0 and w1 `container_t`, w1 joined w0,
  `sit0` accepted, cgroup limits as pinned); **a T7 failure is still a
  T7 finding, not a harness stop** (Phase 10, T7). Not tried before T7
  itself: the hfs m0 bind mount in a container with z35's audit read at
  the end, and the 390 s deadline (zq3-r39's workloads lived about
  190 s);
- **a pinned helper that refuses inside the window (0y4):** the rule and
  its table are in "Rules that apply throughout". Paul confirmed it for
  zq3-r31, zq3-r33 and zq3-r34 (answer (a)), and it stands;
- **guest tick rate (fv4, 1y4):** the three advisory lines and the
  workstation clock lines stay as in zq3-r31 to zq3-r34. **Expected:
  `verdict=ok`**, `ratio` between 0.98 and 1.02. A `slow` verdict is a
  finding, not a stop. Budgets: Phase 9 215 s, T4 1101 s;
- **R31-4:** Phase 9 greps for `LSM: Security Framework initializing`,
  the line Linux 6.1.190 prints at every boot;
- **observation points (no gates):** the admission's `probe_retries` and
  `last_probe_retry` (Phase 9 and Phase 11), every `GUEST_PROBE` class
  in the saved evidence (Phase 11), 225's `Holds` in every OBSERVE, and,
  after the run, from read-only copies of the view ledger in the archives
  the sheet already takes, the live family rows per session, whether a
  sweep dropped rows, the providers' Exited markers and the failure paths
  (run-log template). None of them stops or changes a step;
- **Phase 11 step 8 is a required step (2y4, R30-2)**, the window restore
  runs only with `p11-unmounted` (pu4) and refuses by itself while the
  mount table is not back to normal (3y4): as in zq3-r31, zq3-r33 and
  zq3-r34, where it ran as written;
- **the iormesh check is the repository's `rocky-iormesh-check.sh`**
  (`bdf7f0c1…`) in Phase 0 and right before Phase 5's `select`. The fill
  ran it read-only at the 2026-12-16 18:09Z facts, in Rocky's current
  boot: `iormesh-check: clean`, exit 0
  (`facts/rocky-iormesh-check-20261216T180937Z.txt`; clean at the zq3-r35
  fill's facts and in zq3-r35's Phase 0 too);
- **f3 strings are csh-safe (cu4, R29-2):** `f3-csh-lint.py` is clean on
  this sheet and `session.sh` (README);
- **passes (lq4), T6 and T8 (9r4), Phase 11 archives (br4):** as in
  zq3-r31;
- **the controller at the pin commit `8eca67b0` (y15, 225):**
  `check-retained9p.sh` runs `controller.py` (`6d979a9c…`) from the tools
  snapshot on the workstation. Its guest and jump SSH use
  `ServerAliveInterval=10` and `ServerAliveCountMax=6` (y15): a pause
  under 60 s survives. Beside each dispatch's `stdout.log` and
  `stderr.log` (the case folder, `release/`, each `lifecycle-STEP/`) it
  writes a token-free `transport.json`, which since 225 also carries
  `last_failure` (the failing call's `syscall`, `role`,
  `record_consumed`, `payload_index`, `errno` and `wall_ns`, the guest's
  `CLOCK_REALTIME` at the failure) and `last_failed_reply`. A lost
  transport is still uncertain and never replayed. Phase 10 block 2
  copies a failing case's or release's `transport.json` into `$E`: read
  that, never `stdout.log` (release tokens). **225's guest.py
  (`bdfd9ffe…`) stops a release at the first `EAGAIN`** and reports it;
  the batch template's `probe_sha256` pins it;
- **Rocky runs the stock `5.14.0-741.35.1.el9_9`** (dnf #80) = grub
  default = `saved_entry`, `next_entry` empty (facts `20261216T180937Z`;
  bhyve PID 19070, started 2026-12-16 14:42:11Z by zq3-r39's Phase 12
  restore, boot `85d1853c-…`; zq3-r39's U2 removed its test kernel).
  The newest dnf transaction is **#81** (2026-12-16 00:55 EET: dbus,
  gnupg2, python3-urllib3, unbound-libs, **podman and podman-docker
  5.8.5-5 → 5.8.5-6**; no kernel, python3.9, crun, conmon or
  containers-common). `needs-restarting -r` says rc 0 (as at the zq3-r39
  fill; zq3-r38's Phase 12 boot picked up #81's dbus);
  an rc 1 on the run day is recorded, not a stop (the window reboots
  Rocky; Phase 12 boots it again on the stock kernel);
  **The custom kernel never becomes Rocky's default:** Phase 5 sets only
  the one-shot `next_entry`, Phase 12 boots and checks the stock kernel,
  and U2 removes the test kernel;
- **f3 has not rebooted since 2026-12-08** (kern.boottime 1796721150).
  **`fdescfs.ko` (id 33) and `fusefs.ko` (id 34) are loaded**: zq3-r39's
  Phase 1a unloaded zq3-r38's pair (fdescfs 32, fusefs 33), its Phase 4
  loaded both again, and the run left them loaded; no fuse or fdesc
  mount. So **Phase 1a unloads both again**
  (a normal `kldunload` of each, behind `p1ok`, class A5), as zq3-r31 and
  zq3-r33 to zq3-r39 did, and **every stop between Phase 1a and Phase 4's
  `setup` reloads them** ("f3 modules on an early stop", after Phase 1a);
- **memory (Phase 4's native guard, a separate rule from Phase 5/6's;
  au4):** free must be at least 262,144 pages (1 GiB; this floor protects
  Rocky and never counts the ARC), and free + inactive + reclaimable ZFS
  ARC (`arcstats.size − c_min`, never negative) at least 917,504 pages
  (3.5 GiB). `memgate` checks both in Phase 1 and right before Phase 4's
  first guarded step. **While it is short, the run cannot start**, and
  nothing frees memory or lowers a floor to pass it. **Facts margin:**
  free 2,325,744 pages (floor 262,144: met); free + inactive 2,699,587
  pages plus 898,012 pages of reclaimable ARC (3.68 GB of a
  4.21 GB ARC, `c_min` 0.53 GB) = 3,597,599, **2,680,095 pages above
  the 917,504 floor** (1,782,083 above it without the ARC; 18:09Z facts);
- **f3 swap: 0 used at the facts** (since zq3-r30's Phase 0b cycle;
  zq3-r31 and zq3-r33 to zq3-r39 took the skip; 0 at the zq3-r32 to zq3-r40 fills). So **Phase 0b is expected to take its skip**;
  if swap is in use on the run day it takes its one cycle through
  `sh/p0b-cycle.sh`. If swapoff fails, STOP: no retry, nothing forced.
  Phase 1a's `p1ok` refuses unless Phase 0b completed. **It is class A,
  covered by Paul's standing approval once this fill's review passed**
  (Phase 0);
- **the Phase 5 re-estimate (GO condition 3, the memory rule):** as Paul
  confirmed and extended it for zq3-r31 and confirmed it again for zq3-r33
  and zq3-r34 (answer (b), which stands), a Phase 5 re-estimate that is short of
  the bar does not stop the run on either Phase 0b path, and Phase 6
  stays the hard gate (Phase 5, step 1c);
- **f3's python3.12 libraries** equal zq3-r31's to zq3-r34's facts (R29-1): Phase 4
  step 0 checks all five hashes byte for byte (pass `p4-libs`) against
  `facts/f3-p4-python-libs-20261216T180937Z.sha256` (equal to the zq3-r35 to zq3-r39 fills' files);
- **Rocky's root key file** is the two-key file `48ca9084…` (R29-3: RSA
  `paul@computer` and ED25519 `paul@zen`, 657 bytes; the `zen` key stays).
  Phase 1, Phase 4 step 5's enrolment (`--expect-sha256`), Phase 5x and
  Phase 12 expect it. No line writes a copy or backup of the key file;
  Paul's backups `authorized_keys.bak-zen-20261206` and
  `.bak-zen2-20261206` are never read or touched. Facts:
  `facts/rocky-akeys-20261216T180937Z.txt` (hash equal to the zq3-r39 fill's; zq3-r39's
  Phase 12 rewrote the file with the same bytes, so only its mtime moved,
  to 2026-12-16 14:41Z);
- **python3.9 on Rocky** is `f52d9acc…`, as in zq3-r31 to zq3-r39: Phases 1, 3 and 4
  pin it. The pod rootfs digest is expected to be **`f1f26bd3…`** (83
  entries), **predicted by the fill from zq3-r39's Phase 3 manifest**
  (`4591e6a2…`, measured in zq3-r36's to zq3-r39's Phase 3) with 045's
  workload (`9415de7d…`, 23,364 bytes) in its two places
  (`workload_sha256` and the `/hfs/pod_workload.py` entry), if no dnf
  transaction changes its inputs before the run; it is recorded, not
  required (Phase 3);
- **iormesh inside Rocky:** another of Paul's agent sessions runs root
  test series in the Rocky guest, staged under `/opt/iormesh-<task>`,
  with eBPF programs and network namespaces during a series. The window
  stops Rocky. So Phase 0 and Phase 5 have the read-only check above, and
  **the orchestrator agrees the window with the iormesh session before
  the run starts** (Phase 0, "iormesh in Rocky"). This sheet never
  reads, writes or removes anything under `/opt/iormesh-*`;
- **iormesh and other VMs:** the run starts only while every VM other than
  `rocky` is Stopped and `/dev/vmm` holds only `rocky`. This sheet never
  starts or stops one: if one runs at Phase 1 or Phase 5 step 1, stop the
  run and coordinate;
- **every wait is a bounded foreground loop (R22-2, R23-2)**, gate waits
  included: never a Monitor, timer or task-notification wakeup;
- **the operator key copy** is placed only after this fill's review has
  passed and removed by Phase 12 block 3 after the run and on every stop
  path after the copy;
- **kept findings:** gn4, 9n4, hp4 (`view retire 0` expected; `-11` a
  finding only with a failed charge; **any other `view retire` errno a
  finding**; `charge still failed after the retry` always one), R25-1
  again, and the R25-2 owner-snapshot retry.

**Run timing: this fill is for a run on 2026-12-16 or later** (145's
gate is met: merged as `8eca67b0`; README). The facts are of 2026-12-16
18:09:37Z (`20261216T180937Z`), after that day's nightly dnf run (stamp
2026-12-16; it wrote #81, podman 5.8.5-6, no kernel) and after zq3-r39's
run and restore (Rocky started again 2026-12-16 14:42:11Z). A run on
2026-12-16 whose Phase 5 starts by 21:25 UTC has no nightly dnf run
between these facts and the run; step 3 below then finds no difference
(the same day's stamp). A run on a later day has Rocky's nightly dnf run
of 2026-12-16 22:55 UTC, and one more for each later day, between these
facts and the run: the stamp then reads the run day's date, and each
night that finds an update writes a new transaction. The
[README](README.md#run-day-refresh) gives the quick comparison commands,
what each kind of difference changes and the small reviewed update for a
new transaction that changed nothing pinned. **Every run follows this
one order**:
1. **That day's dnf stamp:** the nightly run (22:55 UTC the evening
   before) has stamped the run day's local date.
2. **Phase 0.**
3. **Read-only facts, for comparison only,** against the fill's facts.
   Save them outside `$E`. They are never Phase 1 records, so no `p1begin`
   and no `memgate`.
4. **Any update or new fill that a difference needs, then its review**
   (rules below). With no difference, there is nothing to do here.
5. **Phase 0 again.**
6. **The fill's review has passed** (Paul's standing approval; no per-run
   GO). The operator key is copied only after it.
7. **Phase 0b** (the skip at 0 used, otherwise the one swap cycle,
   behind its own `p1begin`), **then a
   new Phase 1** (`p1begin` first), **then Phase 1a straight away.** A
   difference found here stops the run; start again at step 1. Phase 0b
   runs once per run: a later Phase 1 keeps its outcome, `p1ok` checks it
   (`p0b-swap.py done`), and the `p1-vms` pass reads swap again.

**A second Phase 1 needs `p1begin` and a new label** (`memgate p1b 8`).
Never reuse passes, `EA`, window plans, boot entry IDs or readings from an
earlier attempt. An old pass stops counting only after `p1begin` starts a
new attempt.

Phase 5 starts no later than **21:25 UTC** and the run ends before the
next **22:55 UTC dnf run** (cutoffs: no new case or step after 22:15
UTC, the fallback at 22:35 UTC, the guest poweroff before 22:45 UTC). The
N1 gate refuses a Phase 5 start sooner than 35 minutes after the dnf run;
do not start Phase 2 before then either. **The fixed UTC times in this
sheet assume winter time (EET, UTC+2).** In summer time (EEST, UTC+3) they
would be an hour too late, so Phase 1's EET check stops the run, and the
sheet needs a reviewed update. What a difference means:
- none (the newest dnf transaction is still `#81`, and the
  pod runtime, kernel facts, Rocky PID/boot, UEFI vars, f3 boot and f3
  `ssh` are unchanged): the sheet runs as filled, with new Phase 1
  records. That needs every nightly run between the fill and the run to
  have found nothing to update;
- **a new transaction (#82 or later): STOP before Phase 1a for a reviewed
  update**, also if it changed nothing pinned (`phase1` exits 3 and the
  gate says STOP). The 2026-12-15 nightly run wrote #81 (2026-12-16
  00:55 EET, eight packages, podman 5.8.5-6 among them); this fill pins
  it, with podman's new hash and NEVRA in the pod template (#80 of
  2026-12-15 was the kernel split before the zq3-r35 refresh). If nothing pinned changed, the update is
  (README, "Run-day refresh", step 3): `sh/n1-gate.py`'s expected transaction (`FACTS_TOP`) and the
  sheet's N1 lines; then n1-gate.py's hash in `session.sh`'s `hpin`; then
  `session.sh`'s pin in the Phase 0 `sha256sum` list and in `pins.json`
  (hpin refuses a stale pin, so a missed step fails closed); then Phase
  0's two `fill-helper-pins.py` lines again. If it changed something
  pinned, the next rules apply as well;
- **a new stock kernel as the grub default** (the transaction installed a
  `kernel` package): Rocky then runs a kernel that is no longer its
  default, **the N1 kernel split: STOP.** Under Paul's standing approval
  of 2026-12-13 the orchestrator may reboot Rocky cleanly onto the new
  stock kernel (nothing more is asked). After it comes a new fill (stock default in the
  kernel plan, UEFI vars, argv record, bundle and sessions, Rocky
  PID/lstart in `NG`, the Phase 5 helpers and the pass functions' `RPID`,
  `RLSTART` and `STOCK`) and its review;
- **a changed `python3.9`, `podman`, `crun`, `conmon` or `seccomp.json`**
  (SHA256 or NEVRA): python3.9's pin in Phases 1, 3 and 4, or the pod
  template's runtime pins with the template's own pin and
  `sh/p10-requests.py`'s (refreshed with `fill-helper-pins.py refresh`,
  never by hand), then `hpin`, `session.sh`'s pin and `pins.json`, and a
  review;
- **any Rocky restart (new PID or boot ID), f3 reboot or changed UEFI
  vars: a new fill and its review.** Changed UEFI vars also need a new
  argv record. An f3 reboot also unloads both modules, which changes D1
  and Phase 1a;
- **a changed f3 `ssh`:** F1 in the bootstrap plan and its pins, then a
  review;
- **changed tools or workstation `ssh`:** follow this sheet's rules (a
  plan revision for tools, Phase 0; a refill for `ssh`, execution notes),
  then get it reviewed;
- **swap or modules:** the stops in Phase 1 apply unchanged (swap in use
  after Phase 0b: stop; a module state other than both loaded: stop);
- **every VM other than `rocky` Stopped and `/dev/vmm` = `rocky`**: if one
  runs, the run waits and the orchestrator coordinates; the sheet never
  touches them;
- **an iormesh series active inside Rocky** (Phase 0's check): the run
  waits and the orchestrator coordinates; the sheet never touches it.

**Rocky upgrades itself once a day** ([N1](#n1-rockys-nightly-upgrade)): a
`dnf -y upgrade` runs at 00:55 Rocky-local = 22:55 UTC (Rocky's clock is
Europe/Sofia, EET, UTC+2; zq3-r12's run-time revision R1). The run must
start after that day's run has stamped and finish before the next one
(**22:55 UTC on the run day**); the gate before Phase 5 enforces it (latest
Phase 5 start 21:25 UTC on the run day; the gate computes the dates from
its own clock). Phase 1 rechecks the stamp, the dnf history (newest
transaction **`#81`** at this fill), the pod-runtime NEVRAs
and SHA256s and the kernel facts, and any difference stops the run (rules
above).

**The guard's 3600 s bound runs from the Phase 8 launch** (zq3-r13's
lesson: an operator pause of about 55 minutes after READY left no time for
the matrix). Phase 9 starts within 5 minutes of READY, READY to Phase 11
runs in one continuous session, and `gbudget` checks before Phase 9 and
before every step that needs the live runtime that it still fits before the
bound ([Phase 10](#phase-10-gate-matrix-b-inside-the-window-about-20-30-min)).

**Every session line runs in bash** (zq3-r13's zsh slip): the operator's
login shell is zsh, which does not split `session.sh`'s `$O` into words, so
each line runs through a bash wrapper that sources `session.sh` and
`vars.env` first; `session.sh` refuses to load in any other shell.

**How to read the code blocks (zq3-r18's operator slips; zq3-r19 to zq3-r27 ran with them and had none).** Nothing in this
sheet is referenced by sheet line number: never run a line "by number".
Every code block starts with a `# ==== BEGIN <block> ====` comment line and
ends with a `# ==== END <block> ====` comment line; only the lines between
them are commands (the markers themselves are harmless comments). Text
outside a code block is never a command. A ```` ```text ```` block is a
summary or a template, never run. When a wrapper runs a range of lines,
check that the range starts right after a BEGIN marker and stops at or
before the END marker of the same block.

**T5 `mapped-pressure` stays deferred** (z64 mechanism). q64/f84 fixed the
view-lifetime wall, but T5 is not yet re-planned or sized, so the batch plan
declares the deferral and runs the other four cases. zq3 acceptance
therefore stays incomplete by design.
**This sheet grants no authority.**
Class **A** steps are critical and run only after this filled plan's review
has passed (A1-A8 of the run plan, including the Phase 1a unload, and
Phase 0b's one swap cycle, Paul's decision of 2026-12-05); Paul's standing
approval of 2026-12-13 (AGENTS.md) replaces the per-run final GO.
Class **B** steps are routine bounded verification under the 2026-11-02
standing approval, but only inside an approved A window. `PAUL` marks a point
where Paul himself must act. Durations are estimates.

Generic failure rule (every phase): stop dependent work, collect evidence, never
force anything (no `vm poweroff`, no `kill -9`, no forced unmount, no recursive
delete through a mount), preserve failed resources, report. Values written
`<…>` or held in a shell variable set by an earlier line are run-time fills
(see [README](README.md#signing-and-run-time-fills)); everything else is exact.

## Rules that apply throughout

- **Tool timeouts for long lines (review round 1, M1).** The executing agent's
  shell tool kills a command after 120 s by default. Run Phase 8's
  `bootstrap.py run | sign_watch.py | tee` line in the background (the
  shell tool's background mode) and **at once** run Phase 8 block 2a, which
  polls `p8-bootstrap.jsonl` for `READY` (or the driver's end) and then
  `summary.json` with bounded loops that read files and so cannot match
  themselves (each wait line with a tool timeout of at least 600 s): up to
  120 s to READY plus at most about 100 s for `usable`. **Never wait for
  the background task's completion notification** (R22-2: it arrived
  about 20 minutes after the driver had exited, and Phase 9 started late).
  A killed driver leaves an open journal intent (`uncertain`, never replayed)
  while the guard and runtime keep running, so the window is lost.
  `gbudget` lines are local and fast. Every
  `rockyt` line (its own bound is 270 s) and the `vms.sh stop-rocky` /
  `start-rocky` lines in Phases 5 and 12 (and U3's `start-rocky`) run with a
  tool timeout of at least 300 s, so their own bounds (and `rc=124`) are what
  end them. **be4 raised the guest deadlines, so the rule is now:**
  - every `$CTL` controller line (`probe`, `next`, `release`,
    `lifecycle`): **at least 300 s** (each dispatch is bounded by
    min(240 + 15, 255) = 255 s, a lifecycle step by 195 s);
  - the T6 guest lock-probe line: **exactly 460 s, never more** (045:
    its request's overall budget is 400 s, the probe's maximum; 460 s
    equals the `T6late` charge, so a hung T6 line ends at + 3300, the
    reserve's start, at the latest); the T8 line, whose request keeps
    240 s: **at least 300 s**;
  - T7's `pod_fixture.py run` line: **at least 570 s and at most 750 s**
    (045: its own `RUN_SECONDS = 465` plus setup and teardown; less
    would kill the ssh mid-run and leave containers and an uncertain T7;
    more than 750 s would let a hung T7 eat T6's slot: a line cut at
    750 s after `T7early`'s latest start ends at 2004 + 750 + 71 = 2825,
    15 s before `T6late`'s, r37 review D1 at 145's gates);
  - Phase 1's 025 dispatch leg: **at least 900 s** (045: a 480 s hold;
    worst case guest leg 255 + 480 + 15 = 750 s); Phase 3's hold through
    `rocky`: **at least 600 s** (480 s silent);
  - the T9 precondition's pods wait line: **at least 600 s** (8 × 30 s
    plus eight ssh checks; a stalled `rocky` can take about 125 s per
    check; zq3-r39 review run-day item 2); the w35 re-read wait line:
    **at least 180 s** (it sleeps up to 71 s; item 3);
  - Phase 3's kernel `install` and pod `build`, and any other line that can
    take more than a minute: at least 300 s (zq3-r10 review round 1).
- **A long line under a tool with a shorter per-call limit (zq3-r39's
  D-1 and D-2).** Never shorten a line's own bound or wrap it in a
  shorter `timeout` to fit the tool (zq3-r39's operator ran `memgate p1`
  under `timeout 170` and the Phase 8 wait lines with 160 s and 165 s
  bounds because the tool moved any call over 180 s to the background).
  If the tool cannot give a line the tool timeout this sheet names, run
  the line unchanged in this form (a template, never run as written:
  NAME is a new name per line, never reused; the line goes between the
  two `EOF_LINE` markers byte for byte; nothing is waited on but the
  file and the PID):

```text
# ==== BEGIN Rules nohup-form (text: not a command, never run) ====
cat > $E/bg-NAME.sh <<'EOF_LINE'
<the sheet line, byte for byte>
EOF_LINE
nohup bash -c 'source "$1/session.sh" && { test ! -e "$1/vars.env" || source "$1/vars.env"; } && source "$2"' sh "$D" "$E/bg-NAME.sh" > $E/bg-NAME.out 2>&1 < /dev/null & echo $! > $E/bg-NAME.pid
timeout 160 sh -c 'while kill -0 "$1" 2>/dev/null; do sleep 5; done' sh "$(cat $E/bg-NAME.pid)"; echo "poll rc=$?"; tail -n 5 $E/bg-NAME.out
# ==== END Rules nohup-form ====
```

  Repeat only the last (poll) line until it prints `poll rc=0` (the line
  ended; rc 124: still running, poll again). Then read the whole
  `$E/bg-NAME.out`: it holds everything the line printed, its own `rc=`
  included, and the line is judged exactly as written. The poll reads
  only the PID file and the clock (never `pgrep -f`, never a
  notification), and each poll stays under 160 s. A line that needs
  `vars.env` values set by an earlier line gets them, because the form
  sources `vars.env` as the wrapper does. zq3-r39's operator ran the
  rehearsal dispatch, the hold, probes, releases, T7, lifecycle steps,
  unmounts, the child wait and `rockywait` in an equivalent form without
  a finding.
- **A capped line in the nohup form (zq3-r40 review B2).** The poll
  never ends a line, and `rocky` has no bound of its own, so a line
  whose tool timeout is a cap keeps that cap on the wrapper: T7's run
  line (block 8 and the "Phase-10 T7alone path", CAP 750) and T6's
  lock-probe line (block 7, CAP 460). For these the form's second line
  is this one instead (CAP is the line's cap, never shorter; zq3-r39's
  operator held T7's cap the same way):

```text
# ==== BEGIN Rules nohup-form capped (text: not a command, never run) ====
{ nohup timeout -k 5 CAP bash -c 'source "$1/session.sh" && { test ! -e "$1/vars.env" || source "$1/vars.env"; } && source "$2"' sh "$D" "$E/bg-NAME.sh" < /dev/null; echo "wrapper rc=$?"; } > $E/bg-NAME.out 2>&1 & echo $! > $E/bg-NAME.pid
# ==== END Rules nohup-form capped ====
```

  The first line (`cat > $E/bg-NAME.sh …`) and the poll line stay as
  above. After `poll rc=0`, `wrapper rc=124` or `wrapper rc=137` in
  `$E/bg-NAME.out` means **the line was cut** by its cap: for T7, run
  the "Phase-10 T7-cut wait" block, and T6 is unrun ("T6 after T7");
  for T6, record **T6 UNCERTAIN and never run it again**, then the T9
  precondition. Any other `wrapper rc` is the line's own end, judged as
  written.
- **Bash only (zq3-r13's zsh slip).** The operator's login shell is zsh.
  `session.sh`'s functions need bash: zsh does not split the unquoted `$O`,
  so ssh receives every option as one word and fails at option parsing.
  Run every line below in bash, through a wrapper that sources the session
  and the persisted variables first, for example `bash -c 'source
  /home/paul/tmp/claude/hfs-xz3-20261216-r40/zq3-r40-fill/session.sh && source
  /home/paul/tmp/claude/hfs-xz3-20261216-r40/zq3-r40-fill/vars.env && <line>'` (or one
  interactive bash session). `session.sh` refuses to load in another shell.
- **No pause between READY and the matrix (zq3-r13).** The guard stops the
  runtime 3600 s after the Phase 8 launch, whatever the operator does.
  Phase 9 starts within 5 minutes of READY, READY to Phase 11 runs in one
  continuous session that cannot time out at login, and `gbudget STEP`
  decides before Phase 9 and before each budgeted step (Phase 10 table).
- **Never arm a Monitor, timer or notification wakeup for any wait
  (R23-2).** Every wait in this sheet, gate waits included (an N1 bound
  such as the earliest GO time before Phase 1, Phase 8's READY and
  `summary.json` waits, Phase 11's guard-gone and child-gone waits,
  `rockywait`), is a bounded loop in the foreground that reads a file or
  the clock, for example `timeout 540 sh -c 'until <check>; do sleep 5;
  done'`, repeated as needed, each line with a tool timeout of at least
  600 s. Never `until ! pgrep -f …` (it can match its own command line),
  never a background Monitor, timer, `sleep` in the background or a task's
  completion notification as the signal to go on. zq3-r23's operator
  armed a monitor for the 23:30Z N1 bound and resumed only when the
  orchestrator prompted it, about 50 minutes late; zq3-r22's waited
  about 20 minutes for the driver's completion notification (R22-2).
- **f3's login shell is csh.** Every `f3 '…'`/`f3 "…"` string below avoids
  `2>/dev/null` (csh reads `2` as an argument), `VAR=value cmd` prefixes (use
  `env VAR=value cmd`) and quotes nested more than one level. Anything more
  complex goes to `sh` on stdin: `f3 sh -s < FILE`, `printf … | f3 doas -n sh -s`,
  or the proven `f3 "doas -n sh -c 'umask 277; test ! -e X && cat > X'" < FILE`.
  **R29-2:** an inline `2>&1` in an f3 string became tcsh's `2 >& 1` and
  left f3 without swap (zq3-r29 attempt 2). cu4's lint
  (`$S/tools/lab/f3-csh-lint.py`) checks every `f3`, `tf3`, `f3m`, `f3o`
  and `f3a` string in this sheet and `session.sh` for `2>`, `&>`, `$(…)`,
  `<<`, sh control flow, `VAR=value` prefixes, `export`, `{ …; }`, `>|`,
  unquoted globs and `!`; it exits 0 on this fill (README). Never edit an
  f3 string by hand on the run day.
- **Native guard stage names are single use.** `native-test-guard.py` creates
  `checks/<stage>` exclusively and keeps it on refusal; a retry takes a new
  name (for example `unsupported-before-2`), and the refused directory stays as
  evidence. No `--` follows `--stage NAME`: the guard's `argparse.REMAINDER`
  keeps a leading `--` under Python 3.12 and would exec it (zq3-r1 R1).
- **One command per line, never batched** (zq3-r2 R2-6). Run each line of a
  block on its own, read its output, then run the next. A line marked
  "only if …" is a decision: write the check's result into the run log
  (`$E/RUN-LOG.md`) before running or skipping it. A local `VAR=$(…); echo
  "$VAR"` line counts as one line, and so does the `obs` helper (Phase 10): it
  prepares locally and makes exactly one f3 call. **Never chain a
  follow-up after a bounded command** (the zq3-r11 slip): a `rockyt`
  unmount and the probe after it are separate lines, and the next line runs
  only after the previous line's `rc` was read and recorded.
- **Guest 9p mount checks count mountinfo lines (zq3-r7 R7-3, h64).** The
  guest's `findmnt -t 9p` exits 0 even when nothing matches, so `findmnt -t
  9p || echo no-9p` never prints `no-9p`. Every guest mount check in this
  sheet therefore uses `grep ' 9p ' /proc/self/mountinfo; grep -c ' 9p '
  /proc/self/mountinfo`: the matching lines, then their count (`0` means no
  9p mount).
- **SSH banner timeouts (zq3-r2 R2-5).** A single ProxyCommand SSH to the
  test guest may fail with "Connection timed out during banner exchange".
  Never retry blindly: first prove that nothing ran, with a read-only check
  of the step's own effect (for example `sha256sum /root/.ssh/authorized_keys`
  still `$EA` before retrying the observer removal, the mountinfo count before
  retrying an unmount, the `rocky_kernel.py` state journal before retrying a
  kernel step). Record the timeout and the check in the run log, then retry
  once. A second failure, or a check that shows the step partly ran, stops:
  inspect. A native guard retry still takes a new stage name. A lifecycle
  command (OBSERVE, ARM, RESTART) is never retried with the same sequence:
  a lost reply may have consumed it.
- **f3 unreachable (zq3-r3 R3-2): pause.** If f3 stops answering (connect or
  banner timeouts, or ping RTT far above the usual ~2 ms), pause the run at
  the current line. Record the time and `ping -c 10 10.20.0.133` in the run
  log, and resume only after the RTT stays under 100 ms for a minute. Then
  retry the interrupted SSH call at most once, and only after a read-only check
  proved that nothing ran (rule above). Nothing on the hosts is changed to
  "help" while paused. The Phase 4 window plan expires 55 minutes after
  `F3_NOW`: a longer pause before qualify means the `-resume` refill (Phase 4).
- **A failed 9p mount needs a guest reboot (r54 analysis).** A mount that
  fails after a successful enroll leaves its controlled identity claimed
  ("consumed") for the rest of that guest boot, so a second mount attempt in
  the same boot returns `EACCES`. Never retry a mount, never hand-run `mount
  -t 9p` after a failure: preserve evidence and go to Phase 11. Another
  attempt needs a new guest boot, which means a new run (new run ID, new
  sessions and a fresh fill).

### A pinned helper refuses inside the window (0y4, R30-1)

The zq3-r30 sheet named two kinds of refusal in Phase 8 block 4: a wrong
argument on the line (correct it and run the line again) and a mismatch in
the run's evidence (a finding: Phase 11). R30-1 was a third kind, and that
sheet had no rule for it. The rule below is verbatim from
[Run-sheet passes](../../Run-sheet-passes.md#a-pinned-helper-refuses-inside-the-window).
It applies to every `hpin`-pinned helper and to every phase after
`stop-rocky`; Phase 8 block 4, T9 and T10 refer to it.

- **The third kind: the helper's own content is wrong.** The helper
  refuses a file of the fill (`$D/…`, not `$E/…`), or fails in its own
  code, although the line is as the sheet has it. That is a fill defect.
  Record it as a finding with the helper's whole output.
- **Never work around it.** Do not edit the helper (`hpin` would refuse it
  anyway), do not bring in a corrected copy, do not write its output by
  hand, and do not run it again in the hope of another answer. A helper
  fix is a new fill, a review and a new GO.
- **What it writes is missing, so every step that reads it is unrun.**
  Unrun is neither failed nor uncertain. Do not start such a step's lines
  at all: T6's line claims its files before it reads `lock-m0.json`, so a
  start without that file ends as `rc=21`, uncertain, which stops the
  whole matrix and can never be run again.
- **Steps that need neither the helper nor its output may still run**, in
  the sheet's order and exactly as written, each behind its own `gbudget`
  and passes. When the last of them is done, go to Phase 11 on the branch
  that matches the runtime's state.
- **An unrun step stays unrun on every later path.** Where another rule
  of the sheet says "run T8", it means a T8 whose request exists. In the
  zq3-r30 sheet the T9 `REFUSED` path ("run T8, then Phase 11") and the
  T10 unrun or `REFUSED` path ("run T8 first") both skip T8 when
  `lock-m1-t8.json` is missing, and go straight to Phase 11.
- **In doubt, the step depends.** If the table below does not name the
  helper, or the operator is not sure, nothing more runs: Phase 11.
- **A helper that is itself a gate** (`n1-gate.py`, `guard-budget.py`,
  `p9-observe.py`, `p10-baseline.py`, `p10-retained.py`, `mem-floor.py`,
  `p0b-swap.py`, `p5-recheck.py`) stops what it gates, as before. Before
  `stop-rocky` that means: do not stop Rocky. After the launch it means
  Phase 11.

**What each step needs from `p10-requests.py`**, read from the zq3-r30
sheet's lines (Phase 8 block 4, Phase 9, Phase 10 blocks 3 to 12):

| Step | Reads | Needs an output of `p10-requests.py` | After that helper refused |
|---|---|---|---|
| Phase 9 | `U`, `L` and `obs-seq.log` (`p9-ready.py`, `seqinit`), the bootstrap run | no | runs |
| T1 to T4 | the batch plan and `B`, the OBSERVEs, the controller's state | no | run |
| T5 | deferred | no | unrun, as before |
| T7 | **`$E/pod-request.json`**; ordered before T6 (t25's T7-early order) | yes | **unrun** (as with `PM=skip`, which also leaves T7 unrun; T6late or T9 follows) |
| T6 | **`$E/lock-m0.json`** | yes | **unrun; never start its line** |
| T9 | `syscall_batch_success` (every planned case released), `RT` from T4's `retainwait`, `B`, `p10-argv.py` | no | may run |
| T10 | the `t9-armed` pass and T9's OBSERVEs | no | may run after T9 |
| T11 | a FENCED T10, the guard's receipt, Phase 7's `k04-baseline.json` | no | may run after a FENCED T10 |
| T8 | **`$E/lock-m1-t8.json`**; m1 still mounted | yes | **unrun: none of block 12's lines runs, the unmount included**; Phase 11 unmounts m1 |

T6's uncertain rule ("do not start T9, T10, T11 or T8") is about a T6
that started and has no verdict. A T6 that was never started has claimed
nothing and left the guest as T4 left it, so that rule does not apply.

**Judged by this table, zq3-r30's operator could have run T9, T10 and
T11.** None of their lines reads one of the three files, and at 13:50Z the
guard had used 1,182 s of its 3,600 s. The r30 sheet did not say so, and
an operator must not guess, so stopping before T6 was right under that
sheet. Running Phase 9 and T1 to T4 after the refusal matches this rule.
With the Phase 0 lines above, a refusal of this kind should no longer
reach the window at all.

**This rule widens what the zq3-r30 sheet allowed**: that sheet named no
step that may run after such a refusal. *History (the doc's wording,
before this run's GO):* the rule binds no run until a reviewed fill
carries it in its sheet, and Paul could reject it at that fill's GO;
until then a refusal of the third kind meant Phase 11. That no longer
applies here (next paragraph).

**Paul confirmed this rule for zq3-r31 on 2026-12-11 21:19 UTC** (its
GO answer (a)), for zq3-r33 (GO of 2026-12-13 18:07 UTC) and for zq3-r34
(advance GO of 2026-12-13 20:14Z, answer (a)); no helper refused in any
of those runs, so it was not used. **The answer stands for zq3-r40**
(Paul's standing approval of 2026-12-13 replaces the per-run GO; this
fill's review must pass first, Phase 0): it applies as written above,
with its table. Before the review has passed nothing runs at all. With Phase 0's two `fill-helper-pins.py` lines, such a
refusal should no longer reach the window at all.

## Execution notes (carried over from zq3-r3 to zq3-r40)

- **D1-a (Phase 1a) is needed again in zq3-r16**, as in zq3-r3 to zq3-r7
  and zq3-r9 to zq3-r15. zq3-r13's window loaded `fdescfs.ko` and
  `fusefs.ko` in the current f3 boot, and its restore kept them loaded (the
  reviewed plan). The 11:31Z facts list both (ids 30 and 31) with no fuse
  or fdesc mount. The window plan filler
  requires both absent, so Phase 1a unloads them with a normal `kldunload`
  (fusefs first, then fdescfs, **never `-f`**). A refused unload ("Device
  busy" or any error) stops the run before anything is staged: a plan
  revision decides (D1-b, a reviewed tool change, or D1-c, an f3 reboot, are
  not run-time options).
- **Every abort after Phase 4 step 5 also removes the observer key**: on
  Rocky, with `observer_key.py remove --expect-sha256 $EA` while Rocky (or the
  test guest on Rocky's disk) answers, and on f3 with the plain single command
  of Phase 11 step 9 (literal paths, its own line; see the zq3-r5 notes
  below). Phase 12's `48ca9084…` check must hold on every path (R29-3: the
  two-key file with Paul's `paul@zen` key, never the old one-key `e08542dc…`).
- The guard's exit status is read from `$R/guard/receipt.json` and
  `stop-uncertain.json`, not from the operator shell.
- **Phase 8 retry after a host-preflight failure (zq3-r3 attempt 1).** If the
  driver stops at `host-preflight` and its journal holds only that step's
  intent and failure (no `launch` intent), nothing ran on f3: after the pause
  rule above, keep the failed output as evidence with
  `mv $D/bootstrap-run $D/bootstrap-run.preflight-timeout-1` and
  `mv $E/p8-bootstrap.jsonl $E/p8-bootstrap.preflight-timeout-1.jsonl`, then
  rerun the Phase 8 command once (the watcher only signs below
  `$D/bootstrap-run`). Any later stop is never rerun.

## Execution notes from the zq3-r4 review round 1 (2026-11-09)

These overrode the lines they name in the zq3-r4 sheet. This sheet also writes
them into those lines (Phase 10 T8 and T10, Phase 11 before step 0 and steps
2 and 7), so the notes and the lines agree:

- **Guard SIGTERM (Phase 11 RESTARTED/serving branch):** find the guard with
  `f3 'pgrep -U root -lf runtime-guard.py'`. The remote csh wrapper of the
  guard's SSH session also carries the guard argv (zq3-r2 R2-2), so a plain
  `pgrep -lf` lists two processes. Signal only the root python process.
- **Guest unmounts are bounded locally:** use `rockyt "umount
  $G/m0"` and `rockyt "umount $G/m1"` (session.sh `rockyt`: `timeout 270`
  around the real ssh; `timeout` cannot run the `rocky` function), with T8's
  unmount bounded the same way. SSH keepalives do not end a blocked `umount`,
  because sshd keeps answering. A timeout means a blocked 9p session (the
  expected FENCED state): record it, never use `-f`/`-l`, and continue to the
  poweroff. Every `rockyt … | tee` line ends with `; echo
  rc=${PIPESTATUS[0]}`, which prints rockyt's own exit status (124 = bound
  expired), not tee's (zq3-r6 execution note).
- **T10 abort paths:** if `correlate.py command --operation restart`
  refuses, or `t10-restart.json` reports `REFUSED`, treat the runtime as
  still serving. Run T8 first, as the ARM-refused path does, then Phase 11
  through its guard-SIGTERM branch.
- **Missing exporter:** if the guard receipt's `exporter` is null, step 7 is
  `host.py cleanup --record … --record-sha256 … --no-child`, not
  `--child-pid`.
- **Phase 0 recheck:** also `sha256sum /usr/bin/ssh` on the workstation. The
  batch template pins it (`d4c70b09…` since the Fedora 45 workstation upgrade; `16cb2c6a…`
  through zq3-r20); an openssh update since the fill
  would make the batch fill refuse after READY, so stop and refill if it
  differs.

## Execution notes from the zq3-r5 run (2026-11-09)

- **f3 observer key deletion is one plain command.** In zq3-r5 the agent's
  safety check refused the f3 key deletion when it was wrapped in a `bash -c`
  script, and the deletion was left to Paul. Phase 11 step 9 (and every
  abort path that removes the key) therefore runs exactly this line on its own,
  with literal paths and no variables, no script and no loop:

  ```bash
  # ==== BEGIN Execution-notes-from-the-zq3-r5-run-2026-11-09 block 1 (run each line on its own) ====
  f3 "doas -n rm -- /var/tmp/hfs-validation-xz3/zq3-r40/observer/id_ed25519 /var/tmp/hfs-validation-xz3/zq3-r40/observer/id_ed25519.pub"
  # ==== END Execution-notes-from-the-zq3-r5-run-2026-11-09 block 1 ====
  ```

- **The window restore's outcome is `restoration-summary.json`, not an exit
  code.** `fdescfs-window.py restore` prints nothing on success (zq3-r5's
  `p11-window-restore.txt` is empty). An `rc` reported through `| tee` or any
  other output filter is the filter's status, not the restore's. Phase 11
  step 10 therefore reads
  `/var/tmp/hfs-fdescfs-windows/zq3-r40/restoration-summary.json`: the restore
  succeeded only if it exists with `"mount_restored": true`.
- **Rocky's first boot after `start-rocky` rebooted itself after about
  5 minutes** in zq3-r1 to zq3-r6. The zq3-r6 record explains it (R6-3): a
  test boot without SELinux leaves `/.autorelabel`, so the next stock boot
  relabels and reboots once. zq3-r7, the first run whose test kernel had
  SELinux, needed no relabel reboot (one vm-bhyve run, SSH after 26 s), and
  neither did zq3-r8 to zq3-r13 (SSH after about 10-20 s each).

## Execution notes from the zq3-r6 run (2026-11-10)

These notes are written into the lines they name:

- **`rockyt … | tee`:** the line ends with `; echo rc=${PIPESTATUS[0]}`, which
  prints rockyt's own exit status (124 = bound expired), not tee's (Phase 10
  T8, Phase 11 step 2).
- **Window restore:** judged only by
  `/var/tmp/hfs-fdescfs-windows/zq3-r40/restoration-summary.json` (Phase 11
  step 10), as in the zq3-r5 notes. zq3-r6 to zq3-r13 all restored with
  `"mount_restored": true`.
- **f3 observer key deletion:** the plain literal-path line of Phase 11
  step 9, which the agent safety check accepted in zq3-r6 to zq3-r13.

## Execution notes from the zq3-r7 run (2026-11-10, task h64)

zq3-r7 ran end to end. Both mounts came up, READY arrived with every step
`ok` and SELinux was enforcing. T1 then failed at admission (R7-1) and the
mount roots refused root (R7-2). Its errata are written into the lines they
name:

- **Guest mount checks count ` 9p ` mountinfo lines** (R7-3; rules above):
  in Phase 9, T8 and Phase 11 step 2.
- **Phase 11 step 6 waits for `child-gone` only.** The run's vmm context
  stays until step 7's `host.py cleanup` destroys it, so step 6 no longer
  waits for `no-vmm` (zq3-r6 effectively did the same).
- **R7-1 (no mount options in mountinfo)** is fixed by g64 in this kernel
  (hfs `.show_options`, exact `cache=mmap`). Phase 9 now requires the exact
  tuple `rw,cache=mmap,msize=65536,trans=virtio,version=9P2000.L.hfs1.4`,
  which `guest.py` `check_tuple` and `pod_fixture.py` require.
- **R7-2 (the source-capacity bound)** is fixed by i64 (Sources 10 in the zq3
  spec, with a derived floor in validation) and by m64 (the guest-side
  floor). j64 resolves a definite admission refusal instead of leaving it
  unresolved, and m64 logs every guest fault block. k64 adds the post-READY
  `usable` bootstrap step: both roots must still answer an `lstat` after the
  guest's 30 s QUERY window has passed.

## Execution notes from the zq3-r8 run (2026-11-14)

zq3-r8 ([record](../20261114-zq3-r8/README.md)) reached READY with both
mounts and the exact g64 tuple, then the k64 `usable` gate failed at its first
probe (R8-1): m1's root `lstat` did not return, and the guest blocked both
sessions on unanswered QUERYs (a PROCESS_EXIT on m0, a GETATTR on m1). The
cause was the y64 daemon's recalls, which parked every CALL and ran a
synchronous SSH observation per VIEW_ACK on the shared control worker. Phase
11 and Phase 12 ran cleanly through the guard-SIGTERM branch. Kept from the
zq3-r8 sheet, and written into the lines they name:
- **h64 errata:** guest 9p checks count ` 9p ` lines in
  `/proc/self/mountinfo` (Phase 9, T8, Phase 11 step 2); Phase 11 step 6
  waits for `child-gone` only.
- **T5 deferral (z64):** the batch template carries `deferred:
  [{case: "mapped-pressure", reason: …}]` and the other four cases in
  canonical order. The reason is updated: q64's lifetime wall is fixed
  (q64/f84 merged), but T5 is not yet re-planned or sized.
- **Phase 1 checks that `10.20.0.133` is on `vm-public`** (the observer key's
  `from="10.20.0.133"`); zq3-r8 to zq3-r13 confirmed it, and so do the
  11:31Z facts.
- **Persisted variables:** append every `VAR=` result to `vars.env` (see
  Session setup; `L` is new).
- **Phase 11 step 4b** saves the full guest `dmesg`.
- **m64 block-line rule:** before T9, any guest `hfs … blocked` line is a
  finding. T9 (m0) and a FENCED T10/T11 (m1) block sessions on purpose, so
  from T9 on only block lines for an unexpected session or operation are
  findings. **Since zq3-r11 (z84):** a `failed provider stop` block line
  logged by a normal unmount (T8, or Phase 11 step 2 of a session that was
  not already blocked) is always a finding. **Since zq3-r12 (1a4):** a
  `view control worker stopped` or `initial attributes timed out behind a
  recall` line is a finding at any point; every block-line capture greps
  for both.
- **Phase 9 gates** on the exact mount tuple
  `rw,cache=mmap,msize=65536,trans=virtio,version=9P2000.L.hfs1.4`, exactly
  two 9p mountinfo lines, SELinux enforcing and no `hfs … blocked` line.

## Execution notes from the zq3-r9 run (2026-11-14)

zq3-r9 ([record](../20261114-zq3-r9/README.md)) fixed R8-1: Phase 1a
unloaded both modules (rc 0 each), Phase 4 step 1a qualified the l84 daemon,
READY arrived with every step `ok` and both signatures by the watcher, and the
b84 `usable` gate's first probe and its `baseline` OBSERVE (sequence 1) were
clean. The gate's **final probe** then hung on both roots (R9-1): each
root's GETATTR was answered ADMITTED but its claim stayed
`RESERVED/UNPREPARED`, because the first admission was refused behind a
recall and every guest QUERY resume was refused (only DESCRIPTION_RELEASE and
FORGET could resume). The guest blocked both sessions on QUERY timeouts
(`blocked by QUERY timeout on GETATTR (-110)`). The trigger was most likely
the guest's memory pressure pass releasing the in-flight observation's lease.
Phase 11 (guard-SIGTERM branch) and Phase 12 ran cleanly; Phase 9 and the
984 timing never ran, so no timing sample exists yet. Kept, and written into
the lines they name:
- **Phase 1a (D1-a)** again: zq3-r9's window left both modules loaded.
- **Phase 4 step 1a** again: new daemon bytes (zq3-r9: `868dc045…`).
- **The tool-timeout rule** and **`printf %q` for `vars.env`** (zq3-r9
  review round 1), the Phase 9-10 helpers (`p9-ready.py`, `p9-observe.py`,
  `p9-timing.py`, `p10-*.py`), the L sequence shift and OBSERVE evidence
  `/2`.
- **T5 deferred** with the r9 reason (unchanged).
- The guard-SIGTERM branch of Phase 11 in its mandated order, which zq3-r9
  ran cleanly: live owner snapshots before the SIGTERM, one SIGTERM, evidence
  tars, `rockyt` unmounts with `rc` capture, observer removal, AVC and full
  `dmesg` capture, poweroff, `child-gone`, host cleanup, native unmount, the
  plain literal f3 key deletion and the restore judged by
  `restoration-summary.json`.

## Execution notes from the zq3-r10 run (2026-11-15)

zq3-r10 ([record](../20261115-zq3-r10/README.md)) was the first run past
the b84 `usable` gate: Phase 1a unloaded both modules (rc 0 each), Phase 4
step 1a qualified the r84 daemon, READY and `usable` passed (L = 2), and
Phase 9 passed with both providers `Open 0` and the exact g64 tuple. The 984
timing gave its first samples: SSH no-op median 0.198 s, OBSERVE net
0.605 s and 0.434 s, far below the 2.4 s model bound. Two failures followed:
- **R10-1:** T1 `credentials` hit guest.py's 10 s admission alarm. The
  alarm stayed pending during the uninterruptible hfs wait and raised
  `Deadline` right after `os.open` returned, before the fd was registered,
  so the fd leaked to process exit. In `do_exit` the PROCESS_EXIT work was
  queued first, so the final release met a pending allocation, failed
  locally with `-EAGAIN` and blocked m0 (`blocked by DESCRIPTION_RELEASE
  failure on DESCRIPTION_RELEASE (-11)`). The DESCRIPTION_RELEASE never
  reached the host. Case `dispatching-uncertain`; T2-T4, T6, T7, T9-T11
  unrun.
- **R10-2:** T8's normal unmount of m1 (rc 0) logged `blocked by failed
  provider stop on STOP (-16)`: the unmount stop check ran before
  `kill_anon_super` and refused a once-reopened LIVE view. Functionally
  harmless, but every clean unmount of a once-reopened mount logged it.

T8 held. Phase 11 (guard-SIGTERM branch, in the mandated order) and Phase 12
ran cleanly; the test kernel was removed (U2). Kept, and written into the
lines they name:
- **Phase 1a (D1-a)** again: zq3-r10's window left both modules loaded.
- **Phase 4 step 1a** again: new daemon bytes (`bf86d805…`).
- **The extended tool-timeout rule** of the zq3-r10 review round 1
  (controller lines, T6/T7/T8, Phase 3, U3 at least 300 s; Phase 8 in the
  background), **`printf %q` for `vars.env`**, the `observe-p9-2.json`
  rerun name, the Phase 9-10 helpers, the L shift, OBSERVE evidence `/2`,
  the `tf3` timing and the `obs-timing.tsv` capture check.
- **T5 deferred** with the r9 reason (unchanged).
- The live owner snapshots before and after any guest block line, as
  zq3-r10 took them for T1 (`t1-owner-live.tar`, `t1-owner-after.tar`).

## Execution notes from the zq3-r11 run (2026-11-18)

zq3-r11 ([record](../20261118-zq3-r11/README.md)) passed the b84 `usable`
gate and Phase 9 again (L = 2; Phase 1a unloaded both modules, Phase 4
step 1a qualified the b94 daemon, Phase 6 margin 0.50 GB after the drain).
The 984 timing gave OBSERVE net 0.466 s and 0.483 s. zq3-r10's R10-1 and
R10-2 did not recur. Two new failures followed:
- **R11-1:** T1 `credentials`: the m0 root `open-root` at guest 103.6 s,
  then nothing until guest.py's 10 s alarm fired at 147.2 s (the OPEN took
  43.6 s); the guest blocked m0 (`blocked by QUERY timeout on OPEN (-110)`)
  and the probe ended `dispatching-uncertain` after 44.7 s. Cause: the
  read-only root OPEN under the caller's own observation lease started an
  all-domain recall (z94), the host answered m0's early DRAINED with STALE,
  the guest stopped its view worker (`error -116`) and the recall waited in
  WAIT_DRAINED forever. Fixed by y94 (host) in this candidate; z94 is not
  fixed.
- **R11-2:** T8's normal `umount` of m1 stayed in D in `hfs_view_enter` (the
  stat of the mount point) until `rockyt`'s 150 s bound (`rc=124`); T8
  unrun, and the guest poweroff later took about 530 s. Fixed on the guest
  side by 1a4 (the view wait is bounded at 30 s); 0a4 (the host never drops
  a participant that stops acknowledging) is not fixed.
- **Operator slip:** the T8 command was chained, so the lock probe started
  after the unmount had timed out. It only stats and changed nothing, but
  from now on **never chain a follow-up command after a bounded unmount
  that timed out**: each unmount or probe runs on its own line, and its
  `rc` is checked before the next line (rules above, T8, Phase 11 step 2).

Phase 11 (guard-SIGTERM branch, in the mandated order) and Phase 12 ran
cleanly: Rocky started at 09:01:00 UTC (PID `3146`), no relabel reboot, the
test kernel removed (U2). Kept, and written into the lines they name:
- **Phase 1a (D1-a)** again: zq3-r11's window left both modules loaded.
- **Phase 4 step 1a** again: new daemon bytes (`e0981a0a…`).
- The extended tool-timeout rule, `printf %q` for `vars.env`, the Phase 9-10
  helpers, the L shift, OBSERVE evidence `/2`, the `tf3` timing with the
  `obs-timing.tsv` capture check, the T5 reason and the Phase 11
  guard-SIGTERM order.
- `p10-admission.py` (it showed exactly where T1 stalled) and the case
  failure capture with live owner snapshots (`t1-owner-live.tar`,
  `t1-owner-after.tar`).
- The block-line captures before and after every normal unmount (T8, Phase 11
  step 2).

## Execution notes from the zq3-r12 run (2026-11-18)

zq3-r12 ([record](../20261118-zq3-r12/README.md)) stopped in Phase 8,
before READY. Phase 1 found that Rocky runs on Europe/Sofia (run-time
revision R1, now in [N1](#n1-rockys-nightly-upgrade)), Phase 1a unloaded
both modules, Phase 4 step 1a qualified the 5a4 daemon `e0981a0a…`, the
Phase 5 gate printed GO, step 1b drained and Phase 6 passed (margin
0.50 GB). Admission, both signatures by the watcher and mount-0 with the
exact g64 tuple worked; then:
- **R12-1:** mount-1 `uncertain` ("mount did not return before its
  deadline; left running"). At guest uptime 23.5 s both sessions were
  `blocked by uncertain control result on VIEW_WAIT (-71)`, and both 1a4
  worker lines read `(event -, ack -, host status -, …)`. Offline analysis:
  not a 1a4 regression. The host runtime's guest transport fenced itself (a
  retried mapped cell fenced the whole transport), the exporter turned the
  failed fetches into ERROR packets and the guest mapped them to `-EPROTO`.
  `runtime.stderr` and `exporter.stderr` were empty: the reason was never
  logged. Fixed by nc4 in this candidate (the retry reuses its recorded
  base; every fence records its reason). Mount-1 hung for 30 s instead of
  failing at once because the guest's `hfs_transport` retry loops ignore
  `session->blocked` (oc4, not fixed).
- **Operator slip:** the Phase 12 SSH wait loop ran `bash -c "rocky true"`.
  Session functions are not exported, so it found no `rocky` and waited
  10 minutes for nothing (Rocky was up). From now on **never call a session
  function (`f3`, `rocky`, `rockyt`, `tf3`, `obs`, `rockywait`) inside `bash
  -c`**: wait loops run in the session shell itself (`rockywait`, Phase 12),
  or a wrapper sources `session.sh` first.

Phase 11 (guard-SIGTERM branch, in the mandated order) and Phase 12 ran
cleanly: m0 unmounted in about 1 s, the guest poweroff took about 11 s, no
AVC, no relabel reboot; Rocky restarted at 17:24:06 UTC (PID `53482`), U2
done. Kept, and written into the lines they name:
- **Phase 1a (D1-a)** again: zq3-r12's window left both modules loaded.
- **Phase 4 step 1a** again: new daemon bytes (`c959b708…`).
- **R1:** N1, the Phase 1 time-zone expectation and the Phase 5 gate
  compute in `Europe/Sofia`; the gate is now `sh/n1-gate.py`, with a stamp
  rule added.
- Everything kept from zq3-r11 (above), the e94 pod `/2` request and the
  R11 checks.

## Execution notes from the zq3-r13 run (2026-11-19)

zq3-r13 ([record](../20261119-zq3-r13/README.md)) passed Phases 0 to 9:
Phase 1a unloaded both modules (rc 0 each), Phase 4 step 1a qualified the
nc4 daemon `c959b708…` (uid/gid 0, groups `[0,0,5]`, pid 23653), the Phase 5
gate printed GO, step 1b drained about 0.12 GB and Phase 6 passed (margin
0.49 GB). Phase 8 reached READY 37.0 s after launch with **both** mounts and
the exact g64 tuple, both signatures by the watcher and the `usable` gate
(L = 2): **R12-1 did not recur**. Phase 9 passed (OBSERVE L+1 = 3, both
providers `Open 0`; 984 timing: SSH no-op median 0.21 s, OBSERVE net
0.651 s). Then:
- **Operator pause:** the executing session paused about 55 minutes
  between READY (07:15Z) and Phase 9 (08:10Z), an agent login timeout. The
  guard's 3600 s bound runs from the Phase 8 launch (07:14:35Z) and ended at
  08:14:35Z, so T1-T11 were recorded unrun and Phase 11 took the
  guard-SIGTERM branch at once. From now on **Phase 9 starts within
  5 minutes of READY**, READY to Phase 11 runs in **one continuous session
  that cannot time out at login**, and **`gbudget`** (session.sh, over
  `sh/guard-budget.py`) prints the remaining guard seconds and decides GO or
  STOP before Phase 9 and before each budgeted step (Phase 10 table). A STOP
  goes to Phase 11 through its guard-SIGTERM branch.
- **R13-1:** after the runtime stopped, m1 (blocked) unmounted in 1 s, but
  m0's `umount` (its session not blocked) stayed in D (wchan
  `hfs_control`) beyond `rockyt`'s 270 s bound (`rc=124`), and the guest
  poweroff took about 7.5 minutes. The exporter's endpoint check failed and
  sent no reply, virtio dropped bhyve's empty completion, and the guest's
  9p wait was unbounded. Fixed by **oc4** (bounded 30 s reply wait,
  `transport_failed` stops later retries, teardown included) and **pc4**
  (the exporter always replies; ERROR 5 UNAVAILABLE) in this candidate.
  **R13-1 check:** Phase 11 step 2 (and T8) record each unmount's seconds
  and `rc`; after a host stop an unmount should return within about 30-60 s,
  and `rc=124` is a finding.
- **Operator slip (zsh):** Phase 11 step 9's first attempt ran from a zsh
  shell and failed at ssh option parsing (zsh passes the unquoted `$O` as
  one word), so nothing ran on f3; the files were checked present and the
  line was retried through the bash wrapper (`rc 0`). From now on **every
  session line runs in bash**: a wrapper sources `session.sh` and `vars.env`
  first (Session setup), and `session.sh` refuses to load in another shell.

Phase 11 (guard-SIGTERM branch, in the mandated order) and Phase 12 ran
cleanly otherwise: no transport fence (`p11-fence.json` `fenced: false`),
no AVC, the window restored (`mount_restored: true`), Rocky restarted at
08:24:51 UTC (PID `46923`), no relabel reboot, U2 done. Kept, and written
into the lines they name:
- **Phase 1a (D1-a)** again: zq3-r13's window left both modules loaded.
- **Phase 4 step 1a** stays required, although the daemon `c959b708…` is
  unchanged and passed it in zq3-r13: it is cheap and qualifies the bytes
  actually staged for this run.
- Everything kept from zq3-r12 (above): N1 and `sh/n1-gate.py`, the early
  Phase 1 gate, the in-run cutoff, `p11-fence.py`, `rockywait`, the e94 pod
  `/2` request and every finding rule.

## Execution notes from the zq3-r14 run (2026-11-19)

zq3-r14 ([record](../20261119-zq3-r14/README.md)) passed Phases 0 to 9
again: Phase 1a unloaded both modules (Refs 1/1, `rc 0` each), Phase 4
step 1a qualified the xc4 daemon `c959b708…` (uid/gid 0, groups `[0,0,5]`,
pid 80757), the Phase 5 gate printed GO (12:33Z and 12:36Z), step 1b
drained about 0.28 GB and Phase 6 passed (margin 0.41 GB). Phase 8 reached
READY 32 s after launch with both mounts and the exact g64 tuple, both
signatures by the watcher and `usable` (L = 2). Phase 9 started about 80 s
after READY, inside the new 5-minute budget, and passed (OBSERVE L+1 = 3;
984: SSH no-op median 0.329 s, OBSERVE net median 0.493 s). Then:
- **R14-1:** T1 (`credentials`) failed during guest admission. The m0 root
  OPEN (`open-root[0]`, 1.6 s after `identity-checked`) returned only about
  14.1 s later, behind three recalls (most likely one m0-only scoped recall
  from the root lstat's lease release and two all-domain recalls, at least
  one from the read-only OPEN conflicting with its own READ observation
  lease, z94). guest.py's 10 s admission alarm had fired, so the probe
  ended `Deadline` (`admission_ms` null, `deadline_hit` true, `etimedout`
  false) and the controller recorded `dispatching-uncertain` (18.2 s).
  T2-T11 were unrun (no retry). The host was not stuck: all three recalls
  and claims 7-12 completed, no fence, no block line, no `ETIMEDOUT`.
  Fixed by **z94** (this candidate's daemon) and **be4** (the guest
  deadlines above). Each recall cost about 4-5 s on the lab, mostly the
  per-ACK SSH observation (about 0.5 s per ACK, five ACK phases).
- **R13-1 is fixed:** in the Phase 11 guard-SIGTERM branch both sessions
  logged `blocked by uncertain control result on VIEW_WAIT (-112), exporter
  ERROR 5` and `view control worker stopped, error -112, exporter ERROR 5,
  at VIEW_WAIT` when the guard stopped the runtime (the designed oc4/pc4
  path), both `umount`s returned `rc 0` in 1 s, and the guest poweroff took
  seconds (zq3-r13: about 7.5 minutes).
- **Operator slip (child wait):** after the poweroff, the operator's own
  wait helper for the bhyve child first used the previous run's stale
  `hfs-zq3-r13` pattern; the child was then checked directly with
  `[h]fs-zq3-r14` and was already gone. From now on the step 6 line is run
  exactly as written in this sheet, with this run's pattern
  `[h]fs-zq3-r16` (zq3-r15 followed this); a hand-written wait helper must name the current run ID (`zq3-r28`) and be
  checked against the sheet before use, and a `child-gone` from a pattern
  that names another run counts for nothing.

Phase 11 and Phase 12 were otherwise clean: `fenced: false`, no AVC, the
window restored (`mount_restored: true`), Rocky restarted at 12:41:44 UTC
(PID 84753, boot `b4d9ee31-…`), no relabel reboot, U2 done. Kept, and
written into the lines they name: Phase 1a (zq3-r14's window left both
modules loaded again), Phase 4 step 1a (**required**, new daemon bytes),
the guard budget (now with the be4 budgets), bash only, the R13-1 unmount
timing in Phase 11 step 2 and T8, and every finding rule.

## Execution notes from the zq3-r15 run (2026-11-19)

zq3-r15 ([record](../20261119-zq3-r15/README.md)) passed Phases 0 to 9:
Phase 1a unloaded both modules (Refs 1/1, `rc 0` each), Phase 4 step 1a
qualified the **z94 daemon `8668e5f0…`** (uid/gid 0, groups `[0,0,5]`,
pid 7065; the bytes r16 reuses), Phase 3's pod rootfs manifest was the
predicted `34a71569…`, the Phase 5 gate printed GO (16:27Z and 16:29Z),
step 1b drained about 0.14 GB and Phase 6 passed (margin 0.42 GB). Phase 8
reached READY 33 s after launch with both mounts and the exact g64 tuple,
both signatures by the watcher and `usable` (L = 2). Phase 9 (budget GO,
3511 s left) passed (OBSERVE L+1 = 3; 984: SSH no-op median 0.219 s,
OBSERVE net median 0.483 s). Then:
- **R15-1:** T1 (`credentials`) failed during guest admission. z94 worked:
  the m0 root OPEN succeeded in 7.4 s (zq3-r14: 14.1 s) and the be4 alarm
  did not fire (`deadline_hit` false). But the following `os.fstat` of the
  root fd (`stat-root[0]`) failed after 7.9 s with `ESTALE` (errno 116).
  The provider ledger's freed pages show the fstat's GETATTR was never
  numbered or sent: `hfs_mmap_begin` (patch 0004) took its DOMAIN READ
  lease with VIEW_ACQUIRE, which stayed PENDING while a recall ran; the
  recall reinstalled the same cut and the host granted the lease, but the
  view revision had moved, so the post-acquire stamp re-check returned
  `-ESTALE` without a log line. The controller recorded
  `dispatching-uncertain` (24.1 s); T2-T11 were unrun (no retry). No
  fence, no block line during T1, `runtime.stderr` empty. Fixed by **ie4**
  (the r16 guest kernel): the observation acquires again.
- **R13-1 stays fixed:** after the guard stop both sessions blocked
  (m0 `VIEW_WAIT (-116), exporter ERROR 4`, m1 `VIEW_WAIT (-112), exporter
  ERROR 5`) and both `umount`s returned `rc 0` in 1 s.
- The child-wait line was used exactly as written (pattern
  `[h]fs-zq3-r15`); the bhyve child was gone at the second check.

Phase 11 and Phase 12 were otherwise clean: `fenced: false`, no AVC, the
window restored (`mount_restored: true`, `fusefs.ko` kept loaded by the
reviewed plan), Rocky restarted at 16:33:55 UTC (PID 11069, boot
`53cec809-…`), no relabel reboot, U2 done. Kept, and written into the lines
they name: Phase 1a (zq3-r15's window left both modules loaded again),
Phase 4 step 1a (**required**, although the daemon bytes are unchanged),
the be4 guard budget, bash only, the R13-1 unmount timing in Phase 11
step 2 and T8, and every finding rule.

## Execution notes from the zq3-r16 run (2026-11-20)

zq3-r16 ([record](../20261120-zq3-r16/README.md)) passed Phases 0 to 9:
Phase 1a unloaded both modules (Refs 1/1, `rc 0` each), Phase 4 step 1a
qualified the z94 daemon `8668e5f0…` again (uid/gid 0, groups `[0,0,5]`,
pid 74605), Phase 3's pod rootfs manifest was the predicted `34a71569…`,
the Phase 5 gate printed GO (04:58Z and 05:01Z), step 1b drained about
0.12 GB and Phase 6 passed (margin 0.41 GB). Phase 8 reached READY 32 s
after launch with both mounts (mountinfo 436 and 454) and the exact g64
tuple, both signatures by the watcher and `usable` (L = 2). Phase 9 (budget
GO, 3510 s left) passed (OBSERVE L+1 = 3; 984: SSH no-op median 0.232 s,
OBSERVE net median 0.675 s). Then:
- **ie4 worked:** m0's root OPEN and the following `fstat` succeeded and
  m0 was admitted (`root-admitted[0]` 4.6 s after `identity-checked`);
  m1's re-check logged the ie4 line (`observation re-check failed (view
  moved past the granted lease); acquiring again before releasing it`).
- **R16-1:** m1's root OPEN (`open-root[1]`) failed 8.3 s later with
  `EAGAIN` (errno 11, `BlockingIOError`). Its ie4 re-acquire (ticket #3)
  was answered BLOCKED on its first exchange because the control capacity
  was full: 1 (the request) + 3 unretired release tickets + 4 holders of
  m0's shared T1 lease + 1 reserved credit of the held lease = 9 against
  `ControlTickets` 8, shared by both mounts. The OPEN never reached the
  host. The controller recorded `dispatching-uncertain` (16.7 s); T2-T11
  were unrun (no retry). No fence, no block line during T1,
  `runtime.stderr` empty. Fixed by **qe4** (`ControlTickets` 24, this
  bundle) and **re4** (this candidate's guest kernel: release the held
  lease and retry after retirement progress; re-send refused retirements).
- **R13-1 stays fixed:** after the guard stop both sessions blocked
  (`VIEW_WAIT (-112), exporter ERROR 5`) and both `umount`s returned `rc 0`
  at once (0 s).
- The child-wait line was used exactly as written (pattern
  `[h]fs-zq3-r16`).

Phase 11 and Phase 12 were otherwise clean: `fenced: false`, no AVC, the
window restored (`mount_restored: true`, `fusefs.ko` kept loaded by the
reviewed plan), Rocky restarted at 05:05:29 UTC (PID 78540, boot
`302a5df1-…`), no relabel reboot, U2 done. Kept, and written into the lines
they name: Phase 1a (zq3-r16's window left both modules loaded again),
Phase 4 step 1a (**required**, now for new daemon bytes), the be4 guard
budget, bash only, the R13-1 unmount timing in Phase 11 step 2 and T8, and
every finding rule.

## Execution notes from the zq3-r17 run (2026-11-20)

zq3-r17 ([record](../20261120-zq3-r17/README.md)) passed Phases 0 to 9:
Phase 1a unloaded both modules (Refs 1/1, `rc 0` each), Phase 4 step 1a
qualified the qe4/te4 daemon `85900893…` (uid/gid 0, groups `[0,0,5]`, pid
42431), Phase 3's pod rootfs manifest was the predicted `34a71569…`, the
Phase 5 gate printed GO (15:31Z and 15:33Z), the active-based estimate left
only 17 MB of margin, step 1b drained about 0.43 GB and Phase 6 passed
(margin 0.38 GB). Phase 8 reached READY 31 s after launch with both mounts
(mountinfo 391 and 408) and the exact g64 tuple, both signatures by the
watcher and `usable` (L = 2). Phase 9 (budget GO, 3512 s left) passed
(OBSERVE L+1 = 3; 984: SSH no-op median 0.215 s, OBSERVE net median
0.832 s). Then:
- **R16-1 is gone:** no `VIEW_ACQUIRE` was answered BLOCKED, so re4's
  back-off never ran; m0 was admitted (`root-admitted[0]` 11.8 s after
  `identity-checked`) and m1's root OPEN succeeded (its re-check logged the
  ie4 line and acquired again).
- **R17-1:** m1's root `fstat` (`stat-root[1]`, 25.2 s after
  `identity-checked`) failed 5.9 s later with `OSError` errno 129
  (`EKEYREJECTED`). The guest blocked m1's session: `blocked by uncertain
  view ticket on VIEW_QUERY (-129), exporter ERROR -`. The host's verified
  GRANTED VIEW_QUERY reply for acquisition #5 (lease fence 6) reached the
  guest while its own REOPEN/REOPENED ACK of the recall was unsettled, so
  the guest refused it at receipt and blocked the session. The controller
  recorded `dispatching-uncertain`; T2-T11 were unrun (no retry). No fence,
  `runtime.stderr` empty. Fixed by **2f4** (this candidate's guest kernel:
  wait for the fence raise and query again; passed grants are only
  released). Admission was slow (about 10-12 s per root, mostly recalls);
  **je4** and **e84** (this candidate's daemon) cut those recalls.
- **R13-1 stays fixed:** after the guard stop m0 blocked (`VIEW_WAIT
  (-112), exporter ERROR 5`) and both `umount`s returned `rc 0`.
- The child-wait line was used exactly as written (pattern
  `[h]fs-zq3-r17`).

Phase 11 and Phase 12 were otherwise clean: `fenced: false`, no AVC, the
window restored, Rocky restarted at 15:37:52 UTC (PID 46196, boot
`1d9d3252-…`), no relabel reboot, U2 done. Kept, and written into the lines
they name: Phase 1a (zq3-r17's window left both modules loaded again),
Phase 4 step 1a (**required**, now for new daemon bytes), the be4 guard
budget, bash only, the R13-1 unmount timing in Phase 11 step 2 and T8, and
every finding rule; new: an `EKEYREJECTED` from a probe syscall is a
finding too.

## Execution notes from the zq3-r18 run (2026-11-21)

zq3-r18 ([record](../20261121-zq3-r18/README.md)) passed Phases 0 to 9:
the pre-run swap clearing (`swapoff -a`, `swapon -a`, 0 used), Phase 1a
(Refs 1/1, `rc 0` each), Phase 4 step 1a for the je4/ce4/e84 daemon
`086d7cde…` (uid/gid 0, groups `[0,0,5]`, pid 54156), the predicted pod
manifest `34a71569…`, the Phase 5 gate GO (11:45Z, 11:49Z), a drain
(`active_based` margin −1.25 GB, because Rocky's pages sat in laundry after
the swap clearing; the drain freed about 0.53 GB) and Phase 6 (margin
0.26 GB). Phase 8 reached READY 38.3 s after launch with both mounts
(mountinfo 391 and 410), both signatures by the watcher and `usable`
(L = 2). Phase 9 passed (budget GO, 3492 s left). Then:
- **T1 admitted both mounts in 7.27 s** (zq3-r17: 10-12 s per root;
  `deadline_hit` false, `etimedout` false).
- **R18-1:** the case leaf's `mkdir` took 18.0 s, then the case's
  `fchown` of a regular file failed with `OSError` errno 95
  (`EOPNOTSUPP`) at +73.2 s and the probe ended `dispatching-uncertain`
  after 76.0 s. Every chown/fchown of a regular file carries
  `ATTR_KILL_*` bits, and the 2f4 kernel's `hfs_setattr` refused them
  before any RPC. The guest also logged two `d_set_d_op` WARNINGs
  (`fs/dcache.c:1924/1925` from `hfs_namespace` ← `vfs_mkdir`) and four
  `observation VIEW_ACQUIRE BLOCKED by the host … retiring, then retrying`
  lines for m0. No block line, no fence, `runtime.stderr` empty. Fixed by
  **vf4** (this candidate's kernel). T2-T11 unrun.
- **Recalls (ce4):** T1's history held 7 recalls: two bootstrap DOMAIN
  `VIEW_RELEASE` recalls, then in T1 one `CALL_CONFLICT/MKDIR` scope ALL
  (13.1 s), and four `EXPECTED_TARGET/VIEW_ACQUIRE` recalls (ALL 9.7 s,
  DOMAIN 6.3 s, ALL 9.5 s, ALL 7.5 s), all COMPLETED. **wf4** (this
  candidate's daemon) scopes such expected-target recalls to the requesting
  domain when no peer holds a lease or reservation, so expect most of them
  `DOMAIN` (about 6 s) instead of `ALL` (7.5-13 s).
- **The review-round-1 failure OBSERVE could not run as written:** the
  case-failure block's `obs obs-$CASE-baseline obs-$CASE-fail` line was
  refused, because `correlate.py command` will not build a command for a
  controller run that recorded an error ("run state differs or recorded an
  error; inspect, never correlate"). As a recorded, read-only deviation the
  operator took one direct OBSERVE at sequence 5 (L+3) in the Phase 9 form,
  which captured T1's recall history. **This sheet uses that direct form**
  (yf4 rule, run plan "Case failure OBSERVE"; Phase 10's case-failure
  block).
- **The largest-total selection worked:** Phase 11 step 1b chose the
  seven-recall history.
- **Typo:** the zq3-r18 sheet's Phase 1 boot-ID line had a wrong suffix;
  the facts and `pins.json` were right. This sheet copies the boot ID
  exactly from the facts file (`rocky-phase1-20261122T163703Z.txt`).
- **Operator slips, none of which changed anything on a host** (this sheet
  marks every code block's first and last line and refers to no sheet line
  number):
  - a wrapper line-range bug left one Phase 4 step 0 local file with only
    the library hashes, so it was rebuilt in order;
  - a code-fence line and a prose line were run "by number" (bash syntax
    errors, nothing ran);
  - the `--no-child` cleanup line ran first and was refused by design (this
    sheet labels it "ONLY if the exporter is None" and puts the
    `--child-pid` line first);
  - a wait loop matched its own echoed command text (this sheet's step 6
    line matches the exact line `child-gone` with `grep -x`).

Phase 11 and Phase 12 were otherwise clean: guard SIGTERM, `fenced:
false`, both unmounts `rc 0` in 1 s (R13-1 stays fixed), no AVC, the window
restored, Rocky restarted at 11:58:43 UTC (PID 59685, boot
`c1dc3905-234b-4f83-91a9-4cb5e87b729f`), no relabel reboot, U2 done; iom1
and iom2 were restarted after Phase 12 (that restart is gone from this
sheet: iom1-3 now stay Stopped). Kept, and written into the lines they
name: Phase 1a (zq3-r18's window left both modules loaded again), Phase 4
step 1a (**required**, now for new daemon bytes), the be4 guard budget,
bash only, the R13-1 unmount timing in Phase 11 step 2 and T8, and every
finding rule; new: an `EOPNOTSUPP` from a probe syscall is a finding too,
and so is any guest `WARNING`/`BUG` line.

## Execution notes from the zq3-r19 run (2026-11-21)

zq3-r19 ([record](../20261121-zq3-r19/README.md)) passed Phases 0b to 9:
the Phase 0b swap clearing (Paul's approval; 852,220 KiB → 0), Phase 1a
(fusefs id 36, fdescfs id 35, `rc 0` each), Phase 4 step 1a for the wf4
daemon `bb4ad73c…` (uid/gid 0, groups `[0,0,5]`, pid 88454), the predicted
pod manifest `34a71569…`, the nightly gate GO (16:11Z, 16:14Z), a drain
(`active_based` margin −1.28 GB from 0.99 GB of laundry after the swap
clearing; the drain freed 0.78 GB) and Phase 6 (margin 0.37 GB). Phase 8
reached READY 33 s after launch (mounts 395 and 444, both signatures by the
watcher, `usable`, L = 2); Phase 9 passed (budget GO, 3494 s left). Then:
- **R18-1 is fixed (vf4):** yf4's named events show `fchown(group,
  41002:42002)` errno 0, then `fchmod 0640` and the 12-byte `pwrite`; no
  guest `WARNING`/`BUG` line at all.
- **R19-1:** the `credentials_groups` access child (uid 41001, groups
  `[42001, 42002, 42003]`) opened `group` read-only and got
  `BlockingIOError` errno 11 (`EAGAIN`); the parent refused the case
  ("supplementary group access") and the probe ended
  `dispatching-uncertain` after 96.0 s (admission 8.14 s). The guest log
  showed bursts of `observation VIEW_ACQUIRE BLOCKED by the host (attempt
  N); retiring, then retrying after 52/100/200 ms` for m0 and, at 207.45 s,
  `VIEW_ACQUIRE BLOCKED, retry limit reached after 4 attempts (-EAGAIN)`
  (four attempts in about 0.43 s): the re4 back-off counted a busy local
  retirement round against its BLOCKED cap. Fixed by **1h4** (this
  candidate's kernel). T2-T11 unrun.
- **Recalls (ce4, wf4):** the history held 10 recalls: two bootstrap DOMAIN
  `VIEW_RELEASE`, then in T1 `CALL_CONFLICT/MKDIR` ALL 13.1 s, five
  `EXPECTED_TARGET/VIEW_ACQUIRE` recalls, **all DOMAIN** (5.2-6.7 s), one
  `RELEASE` DOMAIN 7.0 s and `CALL_CONFLICT/CREATE` ALL 14.7 s. **xf4**
  (this candidate's 3h4 daemon and 4h4 kernel) replaces the expected-target
  recalls after the guest's own changes with view advances: the model
  replay (094/2a4, `TestZQ3T1CredentialsReplay`) has only the 7
  CALL_CONFLICT recalls and about 37 advance grants, about 1 min 26 s
  modelled (about 2.5 min measured).
- **The case-failure block ran exactly as written** (`N=5`, the direct
  OBSERVE at sequence 5 was OBSERVED, `fenced` false, `runtime.stderr`
  empty, owner live/after tars, full guest dmesg); `recalls.py` picked the
  ten-recall history.
- **Operator flow:** no slip recorded; the BEGIN/END markers, the step 6
  `grep -qx child-gone` loop and the step 7 order worked.

Phase 11 and Phase 12 were clean: guard SIGTERM, `fenced: false`, block
lines only after the guard stop (the R13-1 pattern), both unmounts `rc 0`
in 0 s, no AVC, dmesg without `WARNING`/`BUG`, the window restored, Rocky
restarted (PID 93547, no relabel), U2 done, iom1-3 still Stopped. Since
then Rocky was rebooted once more for the N1 kernel split (above: PID
30974, 16:36:05Z on 2026-11-22). Kept, and written into the lines they
name: Phase 1a (zq3-r19's window left both modules loaded again), Phase 4
step 1a (**required**, then for `c04c519f…`), the be4 guard budget, bash
only, the R13-1 unmount timing, the yf4 case-failure OBSERVE and every
finding rule.

## Execution notes from the zq3-r20 run (2026-11-22)

zq3-r20 ([record](../20261122-zq3-r20/README.md)) passed Phases 0 to 9
after Rocky's approved maintenance reboot into `741.24.1` (16:36Z; the N1
kernel split): Phase 1a (fdescfs id 36, fusefs id 37, `rc 0` each), the
predicted pod manifest `34a71569…` (dnf #66 did not change the rootfs),
Phase 4 step 1a for the 3h4 daemon `c04c519f…` (uid/gid 0, groups
`[0,0,5]`, pid 35139), the nightly gate GO (17:10Z, 17:13Z), the Phase 5
estimate margin +0.26 GB with a drain (free +0.18 GB), Phase 6 margin
0.37 GB, READY (launch 17:13:51Z, mounts 391 and 408, both signatures by
the watcher, `usable` with L = 2) and Phase 9 (OBSERVE net median 0.56 s).
Then:
- **1h4 worked:** five times in T1 the guest logged `observation re-check
  failed (VIEW_ACQUIRE BLOCKED for the target before a reinstall);
  acquiring again at once`; no `EAGAIN`, no `retry limit reached`.
- **R20-1:** T1 (`credentials`) ended `dispatching-uncertain` after
  103.1 s (admission 7.6 s). mkdir, open-leaf, fchmod 0777, create `group`,
  fchown 41002:42002, fchmod 0640 and the 12-byte pwrite all returned 0;
  then the access child (uid 41001, groups `[42001,42002,42003]`) failed
  `EACCES` and the case was refused ("supplementary group access"). The
  host's `revalidatePath` required search permission on every ancestor of
  the leaf, and the 0700 root (uid 0) refused it. Fixed by **sj4** (this
  candidate's daemon).
- **xf4's advance never fired:** `advances` 0; the guest never sent
  `"advance"` because its cacheless test counted every registered inode
  (the mount root lives as long as the mount). Fixed by **tj4** and **wj4
  item 1** (this candidate's kernel). T1 still paid five EXPECTED_TARGET
  recalls (DOMAIN, 4.4-6.0 s) and two CALL_CONFLICT recalls (MKDIR ALL
  26.6 s, SETATTR ALL 11.6 s); **vj4** (this candidate's daemon) removes
  the CALL_CONFLICT ones against the requester's own leases.
- No guest `WARNING`/`BUG`, no hfs block line during the case, no fence,
  `runtime.stderr` empty, no AVC. T2-T11 unrun.

Phase 11 and Phase 12 were clean: guard SIGTERM 17:18:25Z (gone
17:18:35Z), `fenced: false`, both unmounts `rc 0` within 1 s, the window
restored, Rocky started on stock `741.24.1` at 17:19:43Z (PID 40425, boot
`9a3774b8-…`), no relabel, U2 done, iom1-3 still Stopped. Kept, and written
into the lines they name: Phase 1a (zq3-r20's window left both modules
loaded again), Phase 4 step 1a (**required**, now for `c7b89648…`), the be4
guard budget, bash only, the R13-1 unmount timing, the yf4 case-failure
OBSERVE and every finding rule; new: an `EACCES` from a probe syscall below
the root is a finding (R20-1 again, against sj4).

## Execution notes from the zq3-r21 run (2026-11-26)

zq3-r21 ([record](../20261126-zq3-r21/README.md)) passed Phases 0 to 9
after Rocky's approved maintenance reboot into `741.27.1` (06:46Z; the N1
kernel split again): Phase 1a (fusefs id 38, fdescfs id 37, `rc 0` each),
the predicted pod manifest `34a71569…`, Phase 4 step 1a for the daemon
`c7b89648…` (uid/gid 0, groups `[0,0,5]`, pid 89245), the nightly gate GO
(07:00Z, 07:03Z), the Phase 5 estimate margin +0.14 GB with a drain (about
0.23 GB freed), Phase 6 margin 0.29 GB, READY (launch 07:04:58Z, READY
07:05:32Z, mounts 391 and 408, both signatures by the watcher, `usable`
with L = 2) and Phase 9 (OBSERVE net median 0.474 s). The exporter
`8cadae40…` launched cleanly, and both mountinfo rows showed `hfs_fdattr`
once, right after `cache=mmap`. Then:
- **R20-1 is fixed (sj4):** the access child (uid 41001) read `group`
  below the 0700 root; the second child got `EACCES` as designed.
- **The xf4 advance and vj4 work:** `recalls.py` reported `advances` 8 and
  `self_admissions` 8, only the 2 bootstrap `RELEASE/VIEW_RELEASE` (DOMAIN)
  recalls, and no CALL_CONFLICT or EXPECTED_TARGET recall. T1 admission
  took 8.6 s.
- **R21-1:** T1 (`credentials`) ended `dispatching-uncertain` after 44.1 s.
  `create-exclusive group-tail` and its `fchown` returned 0, then
  `fchmod(group-tail, 0640)` returned `ENOSPC` about 0.2 ms after it was
  invoked, and both sessions blocked with `-28` (a DESCRIPTION_RELEASE on
  m0, a PROCESS_EXIT on m1; the view workers stopped with `-112`). The
  host recorded no refusal, fence or stderr. The guest's shared ordinary
  byte budget (512 MiB) was full of retained but retirable owners, and
  `hfs_call` failed on its completion package without retiring. Fixed by
  **6m4** (this candidate's kernel).
- No guest `WARNING`/`BUG`, no AVC, no fence, `runtime.stderr` empty.
  T2-T11 unrun.

Phase 11 and Phase 12 were clean: guard SIGTERM 07:08:09Z (gone
07:08:12Z), `fenced: false`, both unmounts `rc 0` within 1 s, the window
restored, Rocky started on stock `741.27.1` at 07:09:18Z (PID 93782, boot
`c7fd367a-…`), no relabel, U2 done, iom1-3 still Stopped. Kept, and written
into the lines they name: Phase 1a (zq3-r21's window left both modules
loaded again, now ids 38 and 39), Phase 4 step 1a (runs in every run; the
daemon `c7b89648…` is the same bytes), the be4 guard budget, bash only, the
R13-1 unmount timing, the yf4 case-failure OBSERVE and every finding rule;
new: an `ENOSPC` from a probe syscall is a finding (R21-1 again, against
6m4), with the guest's `blocked by … (-28)` lines.

## Execution notes from the zq3-r22 run (2026-11-26)

zq3-r22 ([record](../20261126-zq3-r22/README.md)) passed Phases 0 to 9
with no dnf run and no Rocky reboot since its fill: Phase 1a (fusefs id
39, fdescfs id 38, `rc 0` each), the predicted pod manifest `34a71569…`
(82 entries), Phase 4 step 1a for the daemon `c7b89648…` again (uid/gid 0,
groups `[0,0,5]`, pid 39889), the nightly gate GO (14:21Z, 14:25Z), the
Phase 5 estimate margin +0.15 GB with a drain (about 0.20 GB freed), Phase
6 margin 0.28 GB, READY (launch 14:26:46Z, READY 14:27:19Z, mounts 391 and
408, both signatures by the watcher, `usable` with L = 2) and Phase 9
(OBSERVE net median 0.447 s). The exporter `8cadae40…` launched cleanly,
and both mountinfo rows showed `hfs_fdattr` once, right after
`cache=mmap`. Then:
- **R20-1 stays fixed (sj4):** access child 1 (uid 41001) read `group`
  below the 0700 root; child 2 got `EACCES` as designed.
- **xf4 and vj4 still work:** `recalls.py` reported `advances` 7 and
  `self_admissions` 6, only the 2 bootstrap `RELEASE/VIEW_RELEASE`
  (DOMAIN) recalls. T1 admission took 10.0 s.
- **R22-1:** T1 (`credentials`) ended `dispatching-uncertain` after
  73.9 s. `create-exclusive(group-tail)` returned `ENOSPC` 33.26 s after it
  was invoked; m0 blocked `by uncertain control result on VIEW_RETIRE
  (-110)` and m1 `by process-exit failure on PROCESS_EXIT (-28)`, both view
  workers stopped with `-112`. The host had no CREATE claim; m0 kept 7
  retirable TERMINAL claims. Root cause (km4): the host refused access
  child 1's `VIEW_RETIRE` with a bare `WouldBlock` while child 2's and the
  T1 process's observation leases were active, and the transport retried
  that cell without ever answering it; m0's single cleanup worker waited
  out its 30 s bound holding the retirement mutex, so the CREATE's 6m4
  retry could not retire. Fixed by **km4** (this candidate's daemon: such a
  refusal is answered `BLOCKED`); the guest now logs each 6m4 round.
- No guest `WARNING`/`BUG`, no AVC, no fence, `runtime.stderr` and
  `exporter.stderr` empty. T2-T11 unrun.

**R22-2 (operator):** the driver ran in the background as required, reached
READY at 14:27:19Z and exited at 14:28:04Z, but the operator waited for the
background task's completion notification instead of watching
`p8-bootstrap.jsonl`. It arrived at 14:47:11Z, so Phase 9 started at
14:47:23Z (`late_after_ready: true`; the guard budget still gave GO) and
Rocky's downtime grew by about 20 minutes to 25 min 42 s. Fixed in this
sheet: Phase 8 block 2a polls the driver log with a bounded loop and the
after-READY lines start at once.

Phase 11 and Phase 12 were clean: guard SIGTERM 14:49:53Z (gone
14:49:56Z), `fenced: false`, both unmounts `rc 0` in 0 s, the window
restored, Rocky started on stock `741.27.1` at 14:51:23Z (PID 50982, boot
`99de7fb2-…`), no relabel, U2 done, iom1-3 still Stopped. Kept, and
written into the lines they name: Phase 1a (zq3-r22's window left both
modules loaded again, now ids 39 and 40), Phase 4 step 1a (runs in every
run, and is required for the new daemon `43238fe9…`), the be4 guard
budget, bash only, the R13-1 unmount timing, the yf4 case-failure OBSERVE
and every finding rule; new: a guest `blocked by uncertain control result
on VIEW_RETIRE` line is R22-1 again (a finding against km4), and the km4
`retired under charge pressure` lines are recorded.

## Execution notes from the zq3-r23 run (2026-11-27)

zq3-r23 ([record](../20261127-zq3-r23/README.md)) passed Phases 0 to 9
after a record-only run-day refresh (dnf #69): Phase 1a (fusefs id 40,
fdescfs id 39, `rc 0` each), the predicted pod manifest `34a71569…` (82
entries), Phase 4 step 1a for the new km4 daemon `43238fe9…` (uid/gid 0,
groups `[0,0,5]`, pid 5973), the nightly gate GO (00:16Z, 00:19Z), the
Phase 5 estimate margin +0.09 GB with a drain (about 0.24 GB freed), Phase
6 margin 0.26 GB, READY (launch 00:20:38Z, READY 00:21:10Z, mounts 391 and
408, both signatures by the watcher, `usable` with L = 2) and Phase 9
(OBSERVE net median 0.442 s, 72 s after READY: block 2a fixed R22-2). The
exporter `8cadae40…` launched cleanly, and both mountinfo rows showed
`hfs_fdattr` once, right after `cache=mmap`. Then:
- **R22-1 is fixed (km4):** T1's `create-exclusive(group-tail)` returned 0
  in 5.8 s, then its `fchown`, `fchmod` and `pwrite` returned 0; no
  `VIEW_RETIRE (-110)` line and no block line during T1.
- **R20-1 stays fixed (sj4)**, and **xf4 and vj4 still work:**
  `recalls.py` reported `advances` 9 and `self_admissions` 9, only the 2
  bootstrap `RELEASE/VIEW_RELEASE` (DOMAIN) recalls. T1 admission took
  8.1 s.
- **R23-1:** T1 (`credentials`) ended `dispatching-uncertain` after 54.4 s.
  Access child 3 (uid 41001 with all 1024 groups) failed `ENOSPC` opening
  `group-tail`. The guest logged three km4 lines for m0: a round that freed
  1 request and retried, a round that freed 5 and retried, and 62 µs later
  `own retire -11 freed 4 requests, 0 of 1 other sessions freed 0; nothing
  freed, the charge fails`. Root cause (9n4): the second round's
  `hfs_retire` waited for the session's retirement mutex while the first
  round freed the bytes, then found nothing retirable (`-EAGAIN`), and
  `hfs_retire_shared` failed the charge. Fixed by **9n4** (this candidate's
  kernel: such a charge retries once; the line names the lane and its
  usage). The host recorded no refusal, fence or stderr; m0's ledger was
  fully retired. guest.py now names a child's syscall (9n4).
- No guest `WARNING`/`BUG`, no AVC, no fence, `runtime.stderr` and
  `exporter.stderr` empty. T2-T11 unrun.

**R23-2 (operator):** to respect the N1 gate (no GO before 23:30Z), the
operator armed a monitor that fired at 23:27Z, then waited for that
notification instead of polling in the foreground, and resumed only when
the orchestrator prompted it at 00:15Z, about 50 minutes late. No host had
changed since Phase 0 and Phase 1 was taken fresh, so Rocky's downtime did
not grow. Fixed in this sheet: a rule that every wait, gate waits included,
is a bounded loop in the foreground, never a Monitor, timer or
notification wakeup.

Phase 11 and Phase 12 were clean: guard SIGTERM 00:24:10Z (gone
00:24:16Z), `fenced: false`, both unmounts `rc 0` in 0 s, the window
restored, Rocky started on stock `741.27.1` at 00:25:44Z (PID 10896, boot
`f39e32c7-…`), no relabel, U2 done, iom1-3 still Stopped; Rocky was down
5 min 47 s. Kept, and written into the lines they name: Phase 1a
(zq3-r23's window left both modules loaded again, now ids 40 and 41),
Phase 4 step 1a (runs in every run; the daemon `43238fe9…` is the same
bytes), Phase 8 block 2a, the be4 guard budget, bash only, the R13-1
unmount timing, the yf4 case-failure OBSERVE and every finding rule; new:
the R23-2 wait rule, the 9n4 lines with their lane usage (a `nothing
freed, the charge fails` outcome is a finding), and the child's named
syscall on any child failure.

## Execution notes from the zq3-r24 run (2026-11-27)

zq3-r24 ([record](../20261127-zq3-r24/README.md)) passed Phases 0 to 9 on
its fill day with no refresh: Phase 1a (fusefs id 41, fdescfs id 40,
`rc 0` each), the predicted pod manifest `34a71569…` (82 entries), Phase 4
step 1a for the km4 daemon `43238fe9…` again (uid/gid 0, groups
`[0,0,5]`, pid 42987), the nightly gate GO (06:43Z, 06:48Z), the Phase 5
estimate margin +0.17 GB with a drain (about 0.16 GB freed), Phase 6
margin 0.26 GB, READY (launch 06:49:30Z, READY 06:50:16Z, mounts 391 and
408, both signatures by the watcher, `usable` with L = 2) and Phase 9 (63 s
after READY: block 2a kept R22-2 fixed; every wait a bounded foreground
loop, so R23-2 did not recur). The exporter `8cadae40…` launched cleanly,
and both mountinfo rows showed `hfs_fdattr` once, right after
`cache=mmap`. Then:
- **T1, as far as zq3-r23 got:** admission 8.26 s; `create-exclusive
  (group-tail)` returned 0 in 4.76 s, then its `fchown`, `fchmod` and
  `pwrite` returned 0; child 2's `EACCES` was named (`"syscall": "open"`);
  no `VIEW_RETIRE (-110)` line and no block line during T1. `recalls.py`:
  `advances` 9, `self_admissions` 10, only the 2 bootstrap
  `RELEASE/VIEW_RELEASE` (DOMAIN) recalls.
- **R24-1 (R23-1 again):** T1 (`credentials`) ended
  `dispatching-uncertain` after 55.1 s. Access child 3 (uid 41001 with all
  1024 groups) failed `ENOSPC` opening `group-tail` (`"syscall": "open"`,
  the parent's `(child open errno 28)`). The one km4/9n4 line: `own retire
  0 freed 1 requests, 0 of 1 other sessions freed 0, control lane used
  526456646 of 536870912 bytes, 368 of 512 slots; retrying the charge
  once`; the retry failed and logged nothing. The host's view controller
  held 8 leases and 22 tickets at the failure OBSERVE (zq3-r23: 0 and 0).
  Root cause (task gn4): the control lane was full of 13 released but
  unretired VIEW_RELEASE tickets; requests cannot free control bytes; the
  failing charge was child 3's release ticket, charged after the grant,
  which stranded a host lease, and the domain-wide `checkRetire` then
  refused every VIEW_RETIRE of m0. Fixed by **gn4** (this candidate's
  kernel and daemon).
- **R24-2 (environment, record only):** slow SSH round trips during Phase
  9 (ssh-noop median 2.016 s), so the 984 net OBSERVE times were
  uninformative; Rocky's first Phase 12 SSH try timed out once.
- No guest `WARNING`/`BUG`, no AVC, no fence, `runtime.stderr` and
  `exporter.stderr` empty. T2-T11 unrun.

Phase 11 and Phase 12 were clean: guard SIGTERM 06:53:27Z (gone
06:53:33Z), `fenced: false`, both unmounts `rc 0` within 2 s, the window
restored, Rocky started on stock `741.27.1` at 06:55:27Z (PID 47896, boot
`971d3010-…`), no relabel, U2 done, iom1-3 still Stopped; Rocky was down
6 min 46 s. Kept, and written into the lines they name: Phase 1a
(zq3-r24's window left both modules loaded again, now ids 41 and 42),
Phase 4 step 1a (now **required** for new bytes: the daemon is
`43414d7f…`), Phase 8 block 2a, the R23-2 wait rule, the be4 guard budget,
bash only, the R13-1 unmount timing, the yf4 case-failure OBSERVE and every
finding rule including 9n4's; new: the gn4 lines (`view retire <errno>`
in the round line, `charge still failed after the retry`) and the view
controller's `Leases`/`Tickets` around T1.

## Execution notes from the zq3-r25 run (2026-11-27)

zq3-r25 ([record](../20261127-zq3-r25/README.md)) passed Phases 0 to 9 on
its fill day with no refresh: Phase 1a (fusefs id 42, fdescfs id 41,
`rc 0` each), the predicted pod manifest `34a71569…` (82 entries), Phase 4
step 1a for the new gn4 daemon `43414d7f…` on its first f3 run (uid/gid 0,
groups `[0,0,5]`, pid 91766), the nightly gate GO (15:37Z, 15:41Z), the
Phase 5 estimate margin +0.17 GB with a drain (about 0.16 GB freed), Phase
6 margin 0.25 GB, READY (launch 15:42:33Z, READY 15:43:06Z, mounts 391 and
408, both signatures by the watcher, `usable` with L = 2) and Phase 9
(about 70 s after READY: block 2a kept R22-2 fixed; every wait a bounded
foreground loop, so R23-2 did not recur). The exporter `8cadae40…`
launched cleanly, and both mountinfo rows showed `hfs_fdattr` once, right
after `cache=mmap`. Then:
- **T1 got past everything zq3-r23 and zq3-r24 reached:** admission
  7.30 s; every probe syscall returned 0 or its designed refusal,
  including **the 1024-group access child's read of `group-tail`** (the
  R23-1/R24-1 point), the `setgid`/`sticky` directory steps and the s64
  fd-based calls. `recalls.py`: `advances` 30, `self_admissions` 14, 4
  `RELEASE/VIEW_RELEASE` (DOMAIN) recalls (2 bootstrap, 2 on m0 during T1),
  no CALL_CONFLICT.
- **R25-1 (R24-1 again on the control lane):** T1 (`credentials`) ended
  `dispatching-uncertain` after 183.1 s: guest.py's retention inventory
  `lstat` of `setgid/created` failed `ENOSPC` (the parent's own call, so no
  `"syscall"` field). The gn4 lines: four `retired under charge pressure`
  rounds, three with `view retire -11` and one with `view retire 0` (its
  charge then succeeded); the last round was on the **control lane at
  526509074 of 536870912 bytes, 371 of 512 slots**, followed by `charge
  still failed after the retry: error -28`. The host's view controller
  held 0 leases and 0 tickets at the failure OBSERVE (zq3-r24: 8 and 22).
  Root cause (task hp4): 13 answered VIEW_RELEASE tickets of the T1
  process held the lane; every VIEW_RETIRE of them met the process's next
  observation lease, and gn4's per-credential host rule answered BLOCKED.
  Fixed by **hp4** (this candidate's daemon: per-ticket rule).
- **R25-2 (operator, record only):** the case-failure block's second owner
  snapshot came back truncated (tar printed `(null)`, rc 1); one read-only
  retry (`credentials-owner-after-2.tar`) succeeded, and the truncated file
  was renamed to `.partial` so Phase 11 step 1a's `*owner*.tar` glob no
  longer read it. The shell tool moved the T1 `probe` line to the
  background after 180 s; its result was read from the line's own output
  file, and no wait depended on the notice.
- No guest `WARNING`/`BUG`, no AVC, no fence, `runtime.stderr` and
  `exporter.stderr` empty. T2-T11 unrun.

Phase 11 and Phase 12 were clean: guard SIGTERM 15:48:52Z (gone
15:48:57Z), `fenced: false`, both unmounts `rc 0` within 1 s, the window
restored, Rocky started on stock `741.27.1` at 15:50:35Z (PID 97712, boot
`5f26abab-…`), no relabel, U2 done, iom1-3 still Stopped; Rocky was down
8 min 48 s. Kept, and written into the lines they name: Phase 1a
(zq3-r25's window left both modules loaded again, now ids 42 and 43),
Phase 4 step 1a (**required** again for new bytes: the daemon is
`024528a4…`), Phase 8 block 2a, the R23-2 wait rule, the be4 guard budget,
bash only, the R13-1 unmount timing, the yf4 case-failure OBSERVE and every
finding rule including gn4's and 9n4's; new: hp4's expectation (a control
lane `view retire -11` in T1 followed by `charge still failed after the
retry` is R25-1 again), any `view retire` errno other than 0 or -11 a
finding, and the R25-2 owner-snapshot retry.

## Execution notes from the zq3-r26 run (2026-11-28)

zq3-r26 ([record](../20261128-zq3-r26/README.md)) passed Phases 0 to 9 on
its fill day with no refresh: Phase 1a (fusefs id 43, fdescfs id 42,
`rc 0` each), the predicted pod manifest `34a71569…` (82 entries), Phase 4
step 1a for the new hp4 daemon `024528a4…` on its first f3 run (uid/gid 0,
groups `[0,0,5]`, pid 92299), the nightly gate GO (10:24Z, 10:28Z), the
Phase 5 estimate margin +0.18 GB with a drain (about 0.14 GB freed), Phase
6 margin 0.25 GB, READY (launch 10:29:36Z, READY 10:30:09Z, mounts 434 and
454, both signatures by the watcher, `usable` with L = 2) and Phase 9
(about 72 s after READY: block 2a kept R22-2 fixed; every wait a bounded
foreground loop, so R23-2 did not recur). The exporter `8cadae40…`
launched cleanly, and both mountinfo rows showed `hfs_fdattr` once, right
after `cache=mmap`. Then:
- **T1 got past everything zq3-r25 reached:** admission 6.63 s; every
  probe syscall returned 0 or its designed refusal (the 1024-group access
  child's read of `group-tail`, the `setgid`/`sticky` steps, the s64
  fd-based calls), and **every retention `lstat` passed** (R25-1 fixed by
  hp4). No `retired under charge pressure` line, no `charge still failed
  after the retry` line and no ENOSPC anywhere. `recalls.py`: `advances`
  33, `self_admissions` 4, 4 `RELEASE/VIEW_RELEASE` (DOMAIN) recalls (2
  bootstrap, 2 on m0 during T1), no CALL_CONFLICT.
- **R26-1 (new):** the inventory's last call, `os.listdir` of the leaf
  (the first READDIR through an hfs mount in any zq3 run), failed `EACCES`
  after 180 s of T1; m0 logged `blocked by malformed READDIR page on
  READDIR (-71), exporter ERROR -` (printk 315.13 s) and its view worker
  stopped. The host completed claim #166 (READDIR, `TERMINAL`), with no
  fence and empty stderr. The view controller held Leases 1 and Tickets 4
  at the failure OBSERVE (m0's blocked session). Root cause (task zp4,
  from the forwarder's retained reply): the Result carried four well-formed
  entries but `"attributes": null`; `hfs_iterate` decodes the listed
  directory's attributes first, so the guest correctly refused the page.
  Fixed by **zp4** (this candidate's daemon).
- **R26-2 (operator, record only):** the shell tool moved the T1 `probe`
  line to the background after 180 s again; its result was read from the
  line's own output file. The second owner snapshot was complete, so
  R25-2's retry was not needed.
- No guest `WARNING`/`BUG`, no AVC, no fence, `runtime.stderr` and
  `exporter.stderr` empty. T2-T11 unrun.

Phase 11 and Phase 12 were clean: guard SIGTERM 10:36:29Z (gone
10:36:31Z), `fenced: false`, both unmounts `rc 0` in 0 s, the window
restored, Rocky started on stock `741.27.1` at 10:38:08Z (PID 98423, boot
`38450180-…`), no relabel, U2 done, iom1-3 still Stopped; Rocky was down
9 min 19 s. Kept, and written into the lines they name: Phase 1a
(zq3-r26's window left both modules loaded again, now ids 43 and 44),
Phase 4 step 1a (**required** again for new bytes: the daemon is
`3e7dc2a2…`), Phase 8 block 2a, the R23-2 wait rule, the be4 guard budget,
bash only, the R13-1 unmount timing, the yf4 case-failure OBSERVE and every
finding rule including gn4's, 9n4's and hp4's; new: zp4's expectation (the
inventory `listdir` passes; a `malformed READDIR page` line or a
host-refused READDIR is a finding) and the R25-2 owner-snapshot check as
block 2b, with a truncated retry renamed `.partial` too.

## Execution notes from the zq3-r27 run (2026-11-28)

zq3-r27 ([record](../20261128-zq3-r27/README.md)) passed Phases 0 to 9 on
its fill day: Phase 1a, the predicted pod manifest `34a71569…`, Phase 4
step 1a for the zp4 daemon `3e7dc2a2…` (pid 38073), Phase 5 margin
+0.10 GB with a drain (about 0.22 GB freed), Phase 6 margin 0.24 GB
(15,008,633,984 bytes), READY 34 s after the launch (mounts 391 and 408,
L = 2) and Phase 9 66 s after READY. Then:
- **T1's whole guest probe passed for the first time**, the inventory
  `listdir` included (R26-1 fixed): admission 8.91 s, 193.6 s in all, no
  charge-pressure round, Leases/Tickets 0/0, both ledgers `Open 0`.
- **R27-1:** `correlate.py case` refused the case because four completed
  in-case recalls on m0 had raised its fence from 1 to 5. Fixed by **2q4**
  in `correlate.py` (below). T1 was not released and T2-T11 did not run.
- **R27-2:** one `EXPECTED_TARGET/VIEW_ACQUIRE` recall (5.1 s) after an
  advance refused across a reinstall dropped advance from the retry. Fixed
  by **3q4** and **5q4** in this candidate's kernel.
- **R27-3 (operator, record only):** the shell tool moved the T1 `probe`
  line to the background after 180 s again, and the workstation harness
  refused block 2b's two compound retry lines. They were not needed; they
  are single simple commands now.

Phase 11 (guard SIGTERM 17:43:03Z) and Phase 12 were clean: both unmounts
`rc 0` in 1 s, the window restored, Rocky on stock `741.27.1` at 17:44:45Z
(PID 44050, boot `17c39c99-…`), U2 done; Rocky was down 9 min 13 s. Rocky
was rebooted once since, at 15:29Z on 2026-11-29 (header).

## Execution notes from the zq3-r28 run (2026-11-30)

zq3-r28 ([record](../20261130-zq3-r28/README.md)) ran under Paul's GO with
five conditions, all met. Phases 0 to 9 passed: dnf #70, Phase 1a unloaded
fusefs 45 and fdescfs 44, Phase 4 step 1a qualified the daemon `6d8719af…`
(pid 42362), `unsupported-before` passed and was not skipped, the Phase 5
re-estimate after the one drain was `short_of_bar False` (+301,177,880
bytes), Phase 6's margin was +229,523,976 bytes, READY came 34 s after the
launch (mounts 391 and 408, L = 2) and Phase 9 74 s after READY. Then:
- **T1 to T4 passed, were accepted by the full correlator and were
  released**, all for the first time. Every `basewait` and `retainwait`
  passed on its first OBSERVE; OBSERVEs used sequences 3 to 12 with no gap.
- **R28-1:** during T6, 18 `retired under charge pressure` lines on m0's
  ordinary lane, then `charge still failed after the retry: error -28` at
  501 of 512 slots, and m0 `blocked by DESCRIPTION_RELEASE failure on
  DESCRIPTION_RELEASE (-28)`. 8r4 returns a closed package's unused slots;
  kt4/et4 prepay every cleanup; at4 bounds guest PATH tokens.
- **R28-2:** the lock probe crashed on a close error and lost its report;
  the `| tee` line's exit 0 said nothing. 9r4: the probe always tries to
  write its report, and `check-lock-report.py` decides.
- **R28-3/R28-4:** one `EXPECTED_TARGET` recall in T3 (not R27-2) and one
  `CALL_CONFLICT/UNLINK` recall in T3's release, recorded as findings. ar4
  found both to be expected host behaviour (xf4 condition 4; a peer
  observation, likely Rocky's `systemd-tmpfiles-clean.timer` at guest 900
  to 960 s); its rules are in Phase 10 and the tmpfiles journal is a new
  Phase 11 evidence line. Stopping that timer in the test boot was not
  adopted: it would change Rocky's runtime state. That is the coordinator's
  recommendation; Paul decides with the GO.
- **R28-5:** after the guard's SIGTERM m1 blocked with `-71, exporter
  ERROR 2` instead of `-112, exporter ERROR 5`. br4: the exporter answers
  `UNAVAILABLE` for an inner endpoint refusal.
- **R28-6:** `f3-evidence.tar` ended with `tar: (null)` and exit 1, cut at
  a record boundary, without `launch/`. br4's `evtar`/`evcheck`/`evretry`
  (Phase 11 step 1).

Phase 11 (guard SIGTERM 08:56:27Z) and Phase 12 were clean: both unmounts
`rc 0` in 0 s, the window restored, Rocky on stock `741.28.1` at 08:58:23Z
(PID 53863, boot `993b0fd5-…`), U2 done; Rocky was down 23 min 50 s.

## Execution notes from the zq3-r29 run (2026-12-06)

zq3-r29 ([record](../20261206-zq3-r29/README.md)) took four attempts on
2026-12-06:
- **Attempt 1 (R29-1):** stopped at run-day step 3, with no host change.
  f3's package update of 2026-12-02 had changed `libpython3.12.so.1.0` and
  `libintl.so.8.4.6`, which the fill's facts did not hash. Since fill2,
  Phase 4 step 0 checks the five library hashes (pass `p4-libs`).
- **Attempt 2 (R29-2):** Phase 0b's inline cycle line broke under f3's
  login shell, tcsh (`2>&1` was read as the argument `2` plus `>& 1`):
  swapoff removed the device and swapon never ran, so f3 had no swap for
  about 90 s. Paul approved the restore. Since fill3 the cycle is
  `sh/p0b-cycle.sh` on `doas -n sh -s`'s stdin, Phase 0b skips at 0 used,
  and cu4's `f3-csh-lint.py` checks every f3 string.
- **Attempt 3 (R29-3):** stopped at run-day step 3, with no host change.
  Paul had added his `paul@zen` key to Rocky's `authorized_keys`
  (`e08542dc…` to `48ca9084…`). fill4 re-pinned the two-key file.
- **Attempt 4:** the full window. Phase 0b took the skip. Phases 1 to 9
  passed: dnf #75, Phase 1a unloaded fusefs and fdescfs, Phase 4 step 1a
  qualified the daemon `1ff46ea3…`, the Phase 5 re-estimate after the one
  drain was `short_of_bar False` (+238,443,072 bytes), Phase 6's margin
  was +138,780,344 bytes, READY came 34 s after the launch (L = 2) and
  Phase 9 followed 65 s after READY. Then:
  - **T1 passed, was correlated and was released**, the first zq3 case
    ever released (probe 185.7 s, release 115.8 s; 4 DOMAIN-scope RELEASE
    recalls, 35 advances, 6 self-admissions).
  - **R29-4: T2 `sync` failed.** `msync(MS_SYNC)` returned ETIMEDOUT after
    about 40 s; the guest then logged `blocked by QUERY timeout on
    DRAIN_WRITE (-110)` for m0's session and `… on DESCRIPTION_RELEASE
    (-110)` for m1's. On the host an ALL-scope `RELEASE/VIEW_RELEASE`
    recall stayed OPEN in DRAIN. Cause (ou4): a bound DRAIN_WRITE that the
    host had parked on would-block was never resumed. ou4 resumes it under
    QUERY; it is in this candidate's daemon. T3, T4, T6 to T11 and T8 did
    not run.
  - **The 30 s guest windows took 39 to 43 s** (ev4: inferred, the guest's
    jiffies ran at about 75 % of `CONFIG_HZ`). fv4's three lines measure
    it in this run.
  - **R29-5:** in Phase 11 the operator went from step 8's check, which
    listed the native mount, straight to steps 9 and 10. The window
    restore unmounted its own fdescfs, refused with `normal mount restore
    incomplete; retain resources` and wrote no `restoration-summary.json`;
    it cannot be dispatched a second time. The step 8 lines then ran (rc
    0, `no-native-mount`). pu4's pass now gates every restore.

Phase 11 (guard SIGTERM 18:56Z) and Phase 12 were otherwise clean: both
unmounts `rc 0` in 0 s, Rocky on stock `741.29.1` at 18:58:33Z (PID 86397,
boot `3410d5e1-…`), U2 done; Rocky was down about 15.5 minutes. The
`LSM: initializing` dmesg line was missing at Phase 9 (recorded, not a
stop). `fdescfs.ko` and `fusefs.ko` stayed loaded until f3's reboot of
2026-12-08.

## Execution notes from the zq3-r30 run (2026-12-11)

zq3-r30 ([record](../20261211-zq3-r30/README.md)) ran once, on
2026-12-11, on candidate `3b349df5…`:
- **Phases 0 to 7 passed.** Phase 0b took its cycle path for the first
  time (`sh/p0b-cycle.sh`, about 1 s, rc 0, swap 0 afterwards). Phase 1a
  had nothing to unload. Phase 4 step 1a qualified the daemon
  `26d1f3a7…`. The Phase 5 re-estimate after the one drain was short of
  the bar by 471,912,648 bytes; on Paul's word for that run it did not
  stop the run, and Phase 6 passed with +413,060,848 bytes (the estimate
  does not count the laundry pages a swap cycle leaves behind).
- **R30-1 (fill defect): `sh/p10-requests.py` refused in Phase 8 block
  4**, with Rocky already stopped: `pinned input changed:
  …/run-inputs/lock-probe-m0.TEMPLATE.json`. The helper still carried
  zq3-r29's three template pins; the fill's refresh script had left it
  out, and no fill-time test ran it. T6, T7 and T8 had no request.
- **The deviation:** the sheet had no rule for such a refusal. The
  operator ran Phase 9 and T1 to T4, which need none of the three files,
  then went to Phase 11, and recorded that as a deviation.
- **T1 to T4 passed, were correlated and were released**, T2 `sync` among
  them: `msync(MS_SYNC)` returned 0 and the ALL-scope release recall
  completed (ou4; R29-4 did not recur). T6, T7, T9, T10, T11 and T8 did
  not run.
- **R30-2:** after the guard's SIGTERM the runtime exited 0 with an empty
  stderr, and its native FUSE mount was still listed about a minute
  later. 2y4 read the shutdown path: the runtime fences and exits and no
  code in it unmounts, so this is the designed stop. Step 8's unmount ran
  (rc 0), the recheck granted `p11-unmounted`, and the window restore
  wrote its summary.
- **R30-3: the guest's ticks were slow.** fv4's three lines read
  `ratio=0.8490` before T1, `0.9484` after T4 and `0.6776` for the 991 s
  between them, all `verdict=slow` (periodic tick, clocksource `hpet`,
  tick devices `lapic` with `tick_handle_periodic`). 1y4's kernel config
  is in this run's candidate.
- **R30-4, minor:** after the return `journalctl --list-boots` listed
  only the new boot; `LSM: initializing` was missing from the test
  kernel's dmesg again (SELinux initialised and was Enforcing); the
  guest's `systemd-tmpfiles-clean` ran during T3 (2.4 s of CPU; T3 and T4
  passed; the timer was not touched).
- **Ran for the first time and worked as written:** Phase 0b's cycle,
  Phase 1a without an unload, the read-only iormesh block, the three
  tick-rate lines, and step 8's gate before the restore.
- **Sheet gaps the record names:** no step removed the operator key copy
  (this sheet's Phase 12 has one), and no rule covered a helper refusal
  that is neither a wrong argument nor an evidence mismatch (this sheet's
  rules have one).

Phase 11 and Phase 12 were clean: Rocky came back on stock `741.33.1` at
13:51:50Z (PID 20270, boot `c714e3c6-…`), U2 done. `fdescfs.ko` (id 25)
and `fusefs.ko` (id 26) stay loaded on f3 until it reboots.

## Execution notes from the zq3-r31 run (2026-12-12)

zq3-r31 ([record](../20261212-zq3-r31/README.md)) ran once, on
2026-12-12, on candidate `b30c2d27…`, in legacy family mode:
- **Phases 0 to 9 passed as written.** Phase 0's `fill-helper-pins.py`
  lines (24 helpers, 4 pins, 0 findings), the iormesh check (clean, three
  times), Phase 0b's skip path, Phase 1a's two unloads (ids 25 and 26 at
  its fill) and Phase 4 step 1a (daemon `26d1f3a7…`) all passed. The
  Phase 5 estimates reached the bar; GO condition 3 was not needed.
- **T1 passed**, was correlated and was released (probe 193.5 s,
  release 176.4 s).
- **R31-1: T2 `sync` failed.** In the ALL-scope recall the first refused
  VIEW_ACK has class `UNCLASSIFIED:*fmt.wrapError` in the transport
  ledger; the code points to a failed guest phase probe, which fenced the
  guest admission permanently, after which every VIEW_ACK, poll and query
  got `UNAVAILABLE`. The guest saw `-71, exporter ERROR 1` and
  `MS_SYNC` EPROTO; guest.py wrote no terminal line (a failed close).
  The probe's stderr was discarded. by4 and cy4, in this run's daemon,
  answer it. T3 to T11 did not run.
- **R31-2:** the failure OBSERVE's `fenced` (the guest admission) and
  `p11-fence.py`'s `fenced` (the transport) are two different fences;
  they did not disagree. This sheet's Phase 11 step 1d prints the
  admission's fields beside the transport fence line.
- **R31-3:** two expected guest retry lines during T1's release (3q4,
  2f4); no sign that they caused R31-1.
- **R31-4:** the Phase 9 pattern `LSM: initializing` cannot match Linux
  6.1.190 without `lsm.debug`; the boot line is `LSM: Security Framework
  initializing`. This sheet greps for that.
- **R31-5 (outside the run):** a zrepl f3→f2 connect timeout at 05:02Z
  and an unclaimed f3 `pkg upgrade` on 2026-12-11 22:15Z (node_exporter,
  zrepl). Not touched by this sheet.
- **The guest tick rate is fixed:** 1.0000 before T1, 1.0001 in Phase 11
  and 1.0000 for the join, all `verdict=ok`; the workstation clock agreed
  with the guest's to 0.13 s.
- **Deviations D-1 to D-4** (an appended `echo rc`, background wrappers
  for lines past 180 s, extra read-only reads, and `kldunload` judged by
  the `kldstat` line): no sheet line was changed, skipped or retried.

Phase 11 and Phase 12 were clean: step 8 listed and unmounted the native
mount, the restore wrote `mount_restored` true, the key copy was removed,
and Rocky came back on stock `741.33.1` at 06:28:27Z (PID 9454, boot
`bdc47857-…`), U2 done. `fdescfs.ko` (id 26) and `fusefs.ko` (id 27)
stay loaded on f3 until it reboots.

## New for zq3-r40

- **Why this fill:** zq3-r39 (2026-12-16, the r39 candidate) passed
  T1-T4 and T8, reached T9's expected classification, T10 FENCED and
  counted T11 for the first time as "K04 (host-exchange, weaker)"; T7 ran
  to its end and failed only on its audit evidence (R39-1: the run's own
  SSH logins grew the audit log by 451,878 bytes, over the fixture's
  256 KiB raw bound; a harness defect), so T6 was unrun
  ([zq3-r39 record](../20261216-zq3-r39/README.md)). The **high-water
  mark stays T1-T4, T6, T8-T10** (zq3-r36); to move it this run must pass
  T7 (and then T6) in the same run as the rest.
- **The same candidate, reused:** the r39 rebuild `9cd7f951…` (daemon
  `597d6ad7…`, qualified in zq3-r39; guest kernel `04b09fb2…`; exporter
  `4be8a0b9…`). Nothing was rebuilt: the package is a reflink copy under
  the zq3-r40 run root, checked file by file against its manifest.
- **New pin commit `8eca67b0`** (`main` after z35, 045 and 145; 145's
  head `9f522ffb` has the same `tools/` and `docs/lab` bytes). Against
  `3a1d23e1` the tools that this sheet runs or stages moved:
  `pod_fixture.py` (z35: the AVC evidence is bounded by 256 kept lines in
  a delta of at most 32 MiB, read in 256 KiB chunks; 045:
  `WORKLOAD_SHA256` `9415de7d…`, `RUN_SECONDS` 465), `pod_workload.py`
  (045: workload deadline 390 s), `guest-lock-probe.py` (045: overall
  maximum 400 s), `rehearsal.py` (045: 480 s hold), `guard-budget.py`
  (045's charges, 145's gate order) and `p10-dryrun.py` (finding text).
- **z35's exit codes:** an unreadable audit log after the mark now gives
  a complete `t7-pod.json` with `t7_pass` false (exit 1), and Phase 3's
  preflight a `preflight.json` with `preflight_pass` false (exit 1),
  instead of a refusal (exit 2).
- **045's limits:** T7 line tool timeout 570-750 s (was 420-600), T6
  line 460 s never more (was at least 300), the T6 request's overall
  budget 400 s, Phase 1's dispatch hold 480 s (tool timeout at least
  900 s), Phase 3's hold through `rocky` 480 s (tool timeout at least
  600 s), and the new pod rootfs digest (the workload's hash is in it
  twice).
- **145's guard priority:** `T7early` charges T7, the 71 s gap and T6
  (latest start + 2004 s), its STOP offers **`T7alone`** (T7 alone,
  + 2535 s) and then `T6late`; `T6late` charges T6 alone (+ 2840 s);
  `T9` keeps its own gate (+ 2310 s). A slow run drops T9-T11 first, then
  T6, and T7 last.
- **The zq3-r39 review's run-day items 2, 3 and 5 and N1 are in the
  sheet text**, and the zq3-r39 run log's deviations D-1 to D-3 have
  written forms (long lines in a `nohup` form with bounded polls).
- **New run ID `zq3-r40`, guard root `hfs-20261216-zq3r40-fdq`, a fresh
  volume and sessions (lv4).** zq3-r39's staged files and its preserved
  T7 containers stay on f3 and Rocky as evidence; nothing here reads,
  moves or removes them.
- **Facts of 2026-12-16 18:09:37Z** (read-only): zq3-r39's Phase 12
  started Rocky again (bhyve PID 19070, lstart `Wed Dec 16 14:42:11
  2026`, boot `85d1853c-…`), still on the stock 741.35.1; dnf still
  **#81**; `needs-restarting -r` rc 0; the hold scripts hash as recorded;
  new UEFI vars, so a new argv record. f3's modules are **fdescfs id 33
  and fusefs id 34**, swap 0 used. Rocky's `/home` is 97 % full; nothing
  of this run goes there.

## New for zq3-r39 (the zq3-r39 fill's list; zq3-r39 ran on 2026-12-16: T1-T4, T8 passed, T9 classified, T10 FENCED, T11 counted (weaker); T7 failed on its audit evidence (R39-1), T6 unrun)

- **Why this fill:** zq3-r38 (2026-12-16, the r38 candidate) passed
  T1-T4 and T8; T7 ran for the first time and failed on two harness
  points (R38-1: w1's `--ipc=container:` join of a non-shareable w0;
  R38-2: a `sit0` link in w0's network namespace), T6 was unrun, T9 came
  out `inconsistent` (R38-3: m1's re-read, 5.3 s after the CALL, timed
  out behind an ALL-scope recall that waited for the blocked m0, which
  held two leases with w0 left in place), and T10/T11 were unrun
  ([zq3-r38 record](../20261216-zq3-r38/README.md)). The **high-water
  mark stays T1-T4, T6, T8-T10**.
- **New candidate: the r39 rebuild `9cd7f951…`** (task y35, from
  `1a9c605b`, [evidence](../../../../tools/integration/artifacts/evidence/xz3-20261216-r39/README.md)).
  **Only the CGO daemon has new bytes** (`597d6ad7…`, GNU build ID
  `e0cee6d5…`, 12,304,048 bytes): w35 (a participant silent in RECALL
  for 60 s that holds only observation leases is fenced and those leases
  revoked), x35 (`LeaseKinds`, `LeaseRows`, `LeasesOmitted` in OBSERVE's
  ledger evidence), 435's R11 serve path (off by default) and the
  normalnode lint fix. The window artifacts were rebuilt with it
  (`controlledruntime.test` `a6d29576…`, `fdescfs-namespace`
  `3dd8f2cf…`). The guest kernel (`04b09fb2…`, booted in zq3-r38) and
  the exporter `4be8a0b9…` are reused byte for byte. **The daemon has not
  run on the lab yet:** Phase 4 step 1a qualifies it.
- **y35's gate is cleared:** the candidate's `controlled_received
  --scenario both` passed 33 of 33 (rc 0, 2876 s) and y35's cloud review
  passed; y35 is merged (`main` `7c474215`).
- **New pin commit `3a1d23e1`** (y35's head: `main` `1a9c605b` plus the
  r39 pins). Against `dcbeb0c8` the tools that this sheet runs or stages
  moved: `pod_fixture.py` (v35), `correlate.py` (x35), `controller.py`
  and `rocky_kernel.py` (y35: admit `9cd7f951`, refuse `8a8770b9`), the
  window pins and build record and `build-fdescfs-window-artifacts.sh`
  (y35).
- **T7 (v35):** w0 `--ipc=shareable`; Phase 3's preflight starts both of
  T7's containers on stock Rocky before `stop-rocky`; `sit0` accepted
  only with the booted kernel's `IPV6_SIT` (recorded after T7 in
  `t7-sit.json`).
- **T9 precondition (R38-3, the default taken):** no T7 container
  running (a new non-dry-run block before block 9, one bounded wait) and
  a pre-ARM OBSERVE that passes `correlate.py`'s `quiesced()` (the new
  helper `sh/p10-t9-quiesced.py`, 25 helpers now, and the pass
  `t9-quiesced` before the ARM command); otherwise T9, T10 and T11 are
  unrun for that reason.
- **x35 lease summaries** before T9's ARM and after T10's quiesce, and
  **w35's re-read wait** (at least 70 s after the CALL, inside T9's
  slack); T10 is expected to reach its RESTART with the precondition met.
- **zq3-r38's run-log deviations fixed in the sheet:** D-1 to D-3 (three
  lines print `rc=` themselves), D-4 (the re-read keeps its `tee`), D-5
  (the RESTART argv line no longer fails on an empty command file).
- **New run ID `zq3-r39`, guard root `hfs-20261216-zq3r39-fdq`, a fresh
  volume and sessions (lv4); `hfs-runtime-prep` and the signer rebuilt at
  `1a9c605b`** (the daemon's own source; two builds equal). zq3-r38's
  staged files and its preserved T7 container stay on f3 and Rocky as
  evidence; nothing here reads, moves or removes them.
- **Facts of 2026-12-16 12:41:17Z** (read-only): zq3-r38's Phase 12
  started Rocky again (bhyve PID 71172, lstart `Wed Dec 16 08:43:08
  2026`, boot `d77841a9-…`), still on the stock 741.35.1; dnf still
  **#81**; `needs-restarting -r` rc 0; the package-update hold scripts
  hash as recorded (Rocky `ab71de6c…`, f3 `51584506…`); new UEFI vars,
  so a new argv record. f3's modules are **fdescfs id 32 and fusefs id
  33**, swap 0 used. Rocky's `/home` is 97 % full; nothing of this run
  goes there.

## New for zq3-r38 (the zq3-r38 fill's list; zq3-r38 ran on 2026-12-16: T1-T4 and T8 passed, T7 failed (R38-1, R38-2), T9 inconsistent (R38-3))

- **Why this fill:** zq3-r37 (2026-12-15) reached READY and `usable` in
  live mode, then **T1 `credentials` failed** with a guest `EAGAIN`
  (errno 11) on `create-exclusive` of `group-tail` after 49.1 s, with no
  guest kernel line, no fence and no host trace (R37-1,
  [zq3-r37 record](../20261215-zq3-r37/README.md)); the matrix stopped
  there and T7 still never ran. w25 then found zq3-r36's T11 vacuous, so
  the **high-water mark is T1-T4, T6, T8-T10**.
- **New candidate: the r38 rebuild `8a8770b9…`** (task 735, from
  `43fbbcf5`, [evidence](../../../../tools/integration/artifacts/evidence/xz3-20261215-r38/README.md)).
  The guest kernel has new bytes (bzImage `067fae10…`, GNU build ID
  `04b09fb2…`, same release `6.1.190-hfs-xz3`): a25's config adds
  `BPF_SYSCALL`, `CGROUP_BPF` and `CGROUP_DEVICE` (crun's cgroup v2 device
  rules for T7; zq3-r37 review D2), and z25's patches 0003/0004 print
  `9p-hfs: session <uuid> eagain-exit op=<OP> site=<site> number=<n>
  (-EAGAIN)` on every exit that handed `-EAGAIN` to a syscall silently
  (PM-1; R34-1, R37-1) and two `-ETIMEDOUT` lines. The CGO daemon has new
  bytes (`8c936d1e…`, GNU build ID `47da2993…`, 12,256,872 bytes: e25 and
  the off-by-default R10/R11 wiring), and so do the window artifacts built
  with it (`controlledruntime.test` `9fdfc487…`, `fdescfs-namespace`
  `ec321122…`). The exporter `4be8a0b9…` and `installed.py` `a9854c20…`
  are unchanged. **Neither the kernel nor the daemon has run on the lab
  yet:** Phase 4 step 1a qualifies the daemon on f3, and Phase 3's
  install and Phase 8/9's boot are the kernel's first.
- **The candidate is admitted, and the c35 gate is cleared:** its
  `controlled_received --scenario both` run failed once in scenario `et4`
  on z25's `et4_test.inc` assertion (task c35, a test-only bound). c35's
  clean rerun passed (33 of 33, rc 0, 2026-12-16 07:12Z) and c35 is
  merged (`main` `9d15811c`): the candidate `8a8770b9` is fill-ready.
- **New pin commit `dcbeb0c8`** (`main` after e25, u25, w25, 035, a25,
  z25, 735 and d35). Against `fe4079d5` the tools that this sheet runs or
  stages moved: `guest.py` (e25), `correlate.py` (u25, w25, 035),
  `p10-dryrun.py` (w25, 035), `controller.py` (e25), `rocky_kernel.py`
  (735: admits `8a8770b9`, refuses `9d4d5af8`) and the window build
  record and pins (735). d35 touched only `tools/integration`.
- **T9 expectation (u25, R36-2 fixed in the correlator):** mkdir `EPROTO`
  in m0, m0's re-read `EACCES` or `EHOSTDOWN`, `armed_domain_blocked`
  true and `errno_findings` empty; a non-empty `errno_findings` is a
  finding, never waived.
- **T11 (w25, 035):** a guest block capture after `host_snapshot.py
  --label after` goes into `$CR k04` (`--guest-blocks`); after a FENCED
  T10 the expected record is `k04_basis` `host-exchange`, recorded as
  **"K04 (host-exchange, weaker)"**.
- **Guest log (z25):** every block grep but T11's capture also matches
  `eagain-exit` and `did not settle before`; every `eagain-exit` line is
  a finding with its `op`, `site` and `number`.
- **New run ID `zq3-r38`, guard root `hfs-20261216-zq3r38-fdq`, a fresh
  volume and sessions (lv4); `hfs-runtime-prep` and the signer rebuilt at
  `43fbbcf5`** (the daemon's own source; two builds equal). zq3-r37's
  staged files stay on f3 and Rocky as evidence; nothing here reads,
  moves or removes them.
- **Facts of 2026-12-16 06:51:18Z** (read-only): zq3-r37's Phase 12
  started Rocky again (bhyve PID 52670, lstart `Tue Dec 15 11:44:20
  2026`, boot `d511a499-…`), still on the stock 741.35.1; **dnf #81**
  (2026-12-16 00:55 EET: dbus, gnupg2, python3-urllib3, unbound-libs,
  **podman 5.8.5-6**, podman-docker) moved the pod template's podman
  pins; `needs-restarting -r` reports dbus (no reboot needed for the run:
  Phase 5 stops Rocky and Phase 12 starts it). New UEFI vars, so a new
  argv record. f3's modules are **fdescfs id 31 and fusefs id 32**, swap
  0 used.

## New for zq3-r37 (the zq3-r37 fill's list; zq3-r37 ran on 2026-12-15 and stopped at T1, R37-1)

- **Why this fill:** zq3-r36 (2026-12-15) ran the whole matrix except T7
  and T5: T1-T4, T6, T8 and T11 passed (T11 with the w25 caveat: its EACCES refusals may have been the blocked guest's own, so whether T11's probe reached the host is unproven), T9 was classified and T10 FENCED
  ([zq3-r36 record](../20261215-zq3-r36/README.md)). **T7 never ran:**
  `gbudget T7` said STOP 35 s past its latest start (+ 1624 s) after a
  192 s T6 (R36-1). The high-water mark is now **T1-T4, T6, T8-T11**.
  t25 (merged, `fe4079d5`) added the **T7-early order**: T1-T4, **T7, T6**,
  T9, T10, T11, T8, with the gates `gbudget T7early` (latest start
  + 1624 s, as T7) and `gbudget T6late` (T6 + 71 + T9 with T10, latest
  start + 1939 s). zq3-r37 is the zq3-r36 fill refreshed with that order,
  so T7 runs first after T4.
- **T6 after T7 fails closed (t25 round 1):** T6 runs only after
  `jf $E/t7-pod.json t7_pass` printed exactly `True` (containers and pod
  payload removed) or after a T7 that never started (`gbudget T7early`
  STOP, or `PM=skip`). After any other T7 outcome (`t7_pass` false,
  including `pod_fixture.py`'s own wait timeout "resources preserved",
  uncertain, a missing or incomplete `t7-pod.json`, a tool timeout) T6
  is unrun and T9 follows: a preserved container may still hold m0.
- **Candidate: unchanged and not rebuilt.** The r35 rebuild `9d4d5af8…`
  (daemon `dd18f811…`, kernel `feefd6ba…`, exporter `4be8a0b9…`), still
  in the r35 run root. `hfs-runtime-prep`, the signer and the init
  helper are the r35 fill's bytes (built at `1a3236fd`); they are not
  rebuilt from `fe4079d5`, whose xy4 Go they would link.
- **New pin commit `fe4079d5`** (`main` after t25 and xy4). Against
  `2eb1b46d` the tools diff is t25's alone: `guard-budget.py`
  (`9c53b72d…`, copied byte for byte to `sh/`), `p10-dryrun.py`
  (`982962b1…`), their tests and the dry run's testdata stub. xy4 adds
  Go under `internal/normalnode`, `internal/daemoncli` and
  `internal/replication` behind the off-by-default `all_origin` key;
  no staged binary is rebuilt.
- **New run ID `zq3-r37`, guard root `hfs-20261215-zq3r37-fdq`, a fresh
  volume and sessions (lv4).** zq3-r36's staged files stay on f3
  (`/var/tmp/hfs-validation-xz3/zq3-r36`, `/var/tmp/hfs-20261215-zq3r36-fdq`)
  and Rocky (`/root/hfs-zq3-zq3-r36-*`, `/var/tmp/hfs-zq3-zq3-r36`) as
  evidence; nothing here reads, moves or removes them.
- **Facts of 2026-12-15 10:34:15Z** (read-only): zq3-r36's Phase 12
  started Rocky again (bhyve PID 32615, lstart `Tue Dec 15 09:07:44
  2026`, boot `2b65781e-…`), still on the stock 741.35.1, dnf #80,
  `authorized_keys` `48ca9084…` (rewritten by the restore, same bytes);
  the UEFI vars moved with the boot (`71a10bde…`), so the argv record
  moved. f3's modules are **fdescfs id 30 and fusefs id 31** (zq3-r36's
  Phase 4 loaded them; the run left them loaded), swap 0 used.
- **R36-2 is known, not new:** T9's m0 reread gives errno 71 at the CALL
  and then `EACCES` (not `EHOSTDOWN`), and the correlator's
  `armed_domain_blocked` is false; task u25 has not changed it. This
  sheet keeps zq3-r36's T9 lines.
- **Open (README):** T7 is new on the lab: w1's `--network=container:`
  argv, the staged `/etc/mtab` link's label under enforcing SELinux, and
  crun's cgroup BPF device rules on this kernel (a25) are first seen in T7
  itself.

## New for zq3-r36 (the zq3-r36 fill's list; zq3-r36 ran on 2026-12-15, all but T7 and T5)

- **Why this fill:** zq3-r35 (2026-12-15) stopped in Phase 3, before
  `select` and `stop-rocky`: the 025 pod preflight ran T7's own `podman
  run` argv once and podman exited 127, because `pod_fixture.py` put
  every option after `--rootfs PATH` and crun tried to exec `--read-only`
  (R35-1, a harness defect; [zq3-r35 record](../20261215-zq3-r35/README.md)).
  No case ran, Rocky was never stopped, and the high-water mark stays
  T1-T4. h25 fixed the argv on `main`; zq3-r36 is the zq3-r35 fill
  refreshed and fixed.
- **Candidate: unchanged and not rebuilt.** The r35 rebuild `9d4d5af8…`
  (daemon `dd18f811…`, kernel `feefd6ba…`, exporter `4be8a0b9…`), still
  in the r35 run root. `hfs-runtime-prep`, the signer and the init
  helper are the r35 fill's bytes.
- **New pin commit `2eb1b46d`** (`main` after h25 and f25). Against
  `1a3236fd` the tools diff is `pod_fixture.py`, its two tests and the
  retained9p README (h25); f25 changes Go only under
  `internal/replication` (and `internal/transport`), which no command
  links. `pod_fixture.py` `682cdfcb…`: `POD/rootfs` is the first
  positional, right before `python3.9`, for w0, w1 and the preflight; w0
  has no `--dns=none`; the rootfs manifest stages `/etc/mtab` ->
  `/proc/mounts`. So the pod rootfs digest moves: **expected
  `4591e6a2…` (83 entries)**, predicted offline from zq3-r35's Phase 3
  manifest `add5bdcc…` (82 entries) plus that one entry
  (`scratch/predict-pod-manifest.py`); Phase 3 computes the real one.
- **New run ID `zq3-r36`, guard root `hfs-20261215-zq3r36-fdq`, a fresh
  volume and sessions (lv4).** zq3-r35's staged files stay on f3
  (`/var/tmp/hfs-validation-xz3/zq3-r35`, `/var/tmp/hfs-20261214-zq3r35-fdq`)
  and Rocky (`/root/hfs-zq3-zq3-r35-*`, `/var/tmp/hfs-zq3-zq3-r35`) as
  evidence; nothing here reads, moves or removes them.
- **Facts of 2026-12-15 07:33:18Z** (read-only): Rocky unchanged since
  the zq3-r35 refresh (PID 27, lstart `Tue Dec 15 05:30:56 2026`, boot
  `fe834313-…`, stock 741.35.1, dnf #80, `authorized_keys` `48ca9084…`,
  UEFI vars `d37b2504…`); f3's modules **fusefs id 29 and fdescfs id
  30** (the orchestrator loaded them again after zq3-r35's Phase 3 stop
  path left them unloaded), swap 0 used.
- **f3 modules on an early stop:** a new block after Phase 1a reloads
  both modules the way the sheet normally loads them; every stop path
  between Phase 1a and Phase 4's `setup` runs it before Phase 12 block 3
  (zq3-r35 left them unloaded).
- **Fixed sheet text:** Phase 10's R10-2 check names this run's m1
  session (zq3-r35's sheet still named zq3-r34's `caafea66-…`, the R30-1
  class); Phase 3's SELinux query is expected to say `unavailable`
  (`seinfo` is not installed on Rocky), and Phase 9's `ls -Zd` and
  `getsebool` lines carry PM-3's evidence.
- **The r35 reviewers' run-day items, now in the sheet:** R5 (a failed
  post-release OBSERVE: the release-evidence rule), R6 (T7's upload line
  names the `p9-virt-use-nfs` pass; a `pneed` there would fail
  `p10-dryrun.py`, which seeds no Phase 9 pass), R7 (read every `gbudget` verdict) and
  R8 (a second Phase 1 attempt uses `-2` names for the dispatch leg).
- **Open:** Phase 3's pod preflight runs only w0's argv; w1's
  `--network=container:` argv and the staged `/etc/mtab` link's label
  under enforcing SELinux are first seen in T7 itself (README, open
  risks).

## Refresh 2026-12-15 of the zq3-r35 fill (dnf #80 kernel split, Rocky reboot; history)

The run-day comparison of 2026-12-15 05:29Z found dnf **#80**
(2026-12-15 00:55 EET, 18 packages, kernel packages only): it made
`5.14.0-741.35.1.el9_9` the grub default while Rocky ran 741.34.1, the
N1 kernel split. Everything else compared OK or expected; f3 did not
reboot, but its sshd, wg-quick, node_exporter, dserver and uptimed have
new PIDs (a service restart, expected and noted). Under Paul's standing
approval the orchestrator rebooted Rocky cleanly at 05:30:52Z
(`systemctl reboot` inside). Rocky came back on 741.35.1 = grub default,
bhyve PID 27 (lstart 05:30:56Z), boot `fe834313-…`, systemd `running`
with 0 failed units, Enforcing, `authorized_keys` `48ca9084…`
unchanged, no 9p or fuse mount, the iormesh check clean. The facts were
taken again, read-only, at 05:32:44Z (`20261215T053244Z`); the
README's "Refresh 2026-12-15" lists every moved pin. In this sheet:
- **Rocky's incarnation:** PID `27`, lstart `Tue Dec 15 05:30:56 2026`,
  boot `fe834313-18da-4ed1-ae3f-f172e18b4fcc`, UEFI vars `d37b2504…`
  (Phases 0b, 1, 4, 5 and 7 and the run log);
- **the stock kernel `5.14.0-741.35.1.el9_9`** wherever a line or check
  expects the stock default (N1, Phases 0, 1, 3, 5, 8 and 12; the kernel
  plan `6597760f…`); 741.34.1 is history only;
- **dnf #80** in the header, N1 and Phase 1 (`FACTS_TOP` of
  `sh/n1-gate.py`);
- **re-pinned:** the argv record `0757f30e…` (args `e2422c5e…`
  unchanged), the bootstrap template `2b5a924c…` and the filled plan
  `df5f8979…`, `session.sh` `2c725be1…`, `sh/n1-gate.py`,
  `sh/p5-recheck.py`, `sh/p5-estimate.py` and `sh/p0b-swap.py` (in
  `hpin`), the stage tarballs `9f3a84fd…` / `8eaafe4a…` and `pins.json`
  (`refresh_20261215`);
- **unchanged:** the candidate `9d4d5af8…` (daemon `dd18f811…`, kernel
  `feefd6ba…`, exporter `4be8a0b9…`), the bundle, the other templates,
  the window pins, the signer and watcher, f3's boot, modules (ids 28
  and 29), swap (0 used), `ssh` and Phase 4 hashes, python3.9, the pod
  runtime and `authorized_keys`.

## New for zq3-r35 (the zq3-r35 fill's list; zq3-r35 stopped in Phase 3 on 2026-12-15, R35-1)

- **Why this fill:** zq3-r34 (2026-12-14) passed and released T1; T2
  `sync` ran and was correlated, but its release failed with a guest
  `EAGAIN` at the payload `stat` (R34-1, `release-dispatching-uncertain`),
  so T3 to T11 and T8 did not run and the high-water mark stayed T1-T4
  (zq3-r28, zq3-r30). Tasks 225, 825, 925, 725, 625, 425/c25 and 025
  merged on `main` `5ecabfd8`. 225 and 825 change the daemon, so this run
  has a new candidate (the r35 rebuild `9d4d5af8…`, daemon `dd18f811…`)
  and a new pin commit `1a3236fd`. **z15's resume and 125's delta review
  do not apply** (PM-9: the candidate and `guest.py` changed): the run
  starts at T1 and this fill gets a full review.
- **No per-run GO:** Paul's standing approval of 2026-12-13 (AGENTS.md)
  replaces the GO; the run needs this fill's review. Header, rules,
  Phase 0 ("RUN DECISION"), Phase 0b, Phase 5 and the run log say so;
  answers (a) to (c) of earlier runs stand, zq3-r34's (d) does not apply.
- **225 (R34-1 evidence):** the daemon records `Reserve` holds in OBSERVE
  `ClaimEvidence.Holds`; `guest.py` (`adb0ec3d…`) stops a release at the
  first `EAGAIN` and reports `last_failure` with `wall_ns`;
  `controller.py` (`b851b326…`) carries `last_failure` and
  `last_failed_reply` in `transport.json`. The sheet adds the release
  evidence lines around every release (T1 to T4: an OBSERVE before and
  after, a clock sample before and after, the guest `dmesg`, m0's claims)
  and the rule for reading them at a failure; block 2 copies the
  release's `transport.json`. No kretprobe (no `KPROBE_EVENTS`), and
  PM-1's guest kernel line is a known gap (it needs a kernel patch).
- **825 (PM-8):** the daemon's guest phase-probe SSH keepalive is 5 s × 2
  inside its 10 s bound. Nothing in the sheet changes for it.
- **025 (rehearsal):** the six legs run before `stop-rocky`: the dispatch
  leg in Phase 1 block 1 (before `memgate p1 8`, not at the end of Phase
  1 as the doc says, so that `p1ok`'s 900 s memory-pass age still holds
  at Phase 1a after the leg's 6 minutes), the T8-form lock probe, pod
  preflight with SELinux queries, 320 s hold and f3 host snapshot in
  Phase 3 blocks 2 to 5, and the phase probe in Phase 4 block 6;
  `session.sh`'s `p5ok select` needs all six passes.
- **625 (PM-5):** Phase 0 block 1 runs `p10-dryrun.py run $D` (two lines)
  and pins `p10-dryrun.py`; the fill ran it (README).
- **725 (PM-4):** `sh/guard-budget.py` is the committed tool byte for
  byte (`5585c268…`): `gbudget T7` charges T7 with T9 and the 71 s gap
  (latest start + 1624 s) and names what follows a STOP (`then`); the
  started T7's run line uses `budgetok T7run`. Phase 9 reads the guard's
  `intent.json` for `"max_seconds": 3600`. The budget table, the order
  line, block 8 and the run log follow.
- **925 (PM-7):** T9 records the view controller's counts at its
  post-CALL OBSERVE; T10 records the post-quiesce counts and greps m0's
  guest `dmesg` for its VIEW_WAIT worker stop; the T10 rule (steps 1 to
  5) classifies a refused RESTART by that line.
- **525 (PM-3):** Phase 9 lists `ls -Zd $G/m0` and requires
  `getsebool virt_use_nfs` on (pass `p9-virt-use-nfs`); off stops before
  T1.
- **425/c25 (PM-2) and a25:** `pod_fixture.py` `cde57d9b…` without swap
  pins (the pod template's `fixture_sha256`); T7's text says how a
  missing cgroup BPF shows and that it is a T7 finding, not a stop.
- **Re-pinned from the 16:04:52Z facts (superseded: first by the 2026-12-15 refresh above, then by
  zq3-r36's pins):** the argv record `d49bb223…`
  (UEFI vars `6e780fd3…`, new sessions), the kernel plan `9f7e3296…`
  (the r35 manifest; the files equal the r34 plan's), `session.sh`
  `8fc9bf5c…` (`RPID` 79643, `RLSTART` `Mon Dec 14 06:56:27 2026`, `NG`,
  `KP`, the six rehearsal passes in `p5ok select`, every `hpin` line), all
  24 `sh/*` helpers (comments; `sh/p5-recheck.py`, `sh/p5-estimate.py`,
  `sh/p0b-swap.py`, `sh/n1-gate.py` and `sh/p1-f3.sh` with the new Rocky
  and f3 facts, `FACTS_TOP` still #79; `sh/p10-requests.py` with its
  template pins; `sh/guard-budget.py` as above), `bin/sign_watch.py`
  `ec248418…` (the signer pin `5c76e8d2…`), the templates and the filled
  bootstrap plan `51af6d4a…`, the window pins `260b19a2…`, the stage
  tarballs (the new daemon and window artifacts, 225's `guest.py`, 425's
  `pod_fixture.py`, the new `host_snapshot.py`, argv record, volume-init,
  runtime config and kernel plan), the N1 lines and `pins.json`.
- **New volume and sessions (lv4):** volume `ab9bfced-…`, sessions hfs0
  (m0) `9065e61a-…`, hfs1 (m1) `8ecaccd8-…`, never zq3-r31's, the r32
  fill's, zq3-r33's or zq3-r34's; the staging prefix
  `/var/tmp/hfs-validation-xz3/zq3-r35` is absent on f3.
- **Unchanged against the r34 fill (superseded: by the 2026-12-15 refresh above and by zq3-r36):** dnf #79 (stamp now 2026-12-14, no
  new transaction), the stock kernel 741.34.1 as the grub default, the
  pod runtime pins, python3.9 `f52d9acc…`, `authorized_keys` `48ca9084…`
  (only its mtime moved, by zq3-r34's Phase 11 removal), f3's boot
  1796721150, f3 `ssh` `6a9e5573…`, both modules loaded (now ids 28 and
  29, loaded by zq3-r34's window), swap 0 used, the iormesh check clean,
  `okpin` and `observer_key.py` `b941600d…`, `installed.py` `a9854c20…`,
  the guest kernel `feefd6ba…` and the exporter `4be8a0b9…`.
- **zq3-r34's leftovers stay as evidence:** `/root/hfs-zq3-zq3-r34-*` and
  `/var/tmp/hfs-zq3-zq3-r34` on Rocky, and zq3-r34's staging, window and
  guard-root directories on f3. Nothing in this sheet reads, moves or
  removes them; the absence checks name zq3-r35 paths only.
- **Expectations:** READY in live mode, then T1, T2, T3, T4, T6, T7 (or
  T7 yielded to T9), T9, T10, T11, T8 within the guard budgets; T5
  deferred. A release failure stops the matrix with its evidence (225).
  T10 may stop with non-zero counts (PM-7, the rule in T10). **The
  high-water mark moves only if T6 or a later step passes and is
  released.**

## New for zq3-r34 (the zq3-r34 fill's list; zq3-r34 ran on 2026-12-14)

- **Why this fill:** zq3-r33 (2026-12-13) passed T1; T2 `sync` ended
  `dispatching-uncertain` (R33-1) when the controller's guest SSH, at
  `ServerAliveInterval=3` and `ServerAliveCountMax=1`, timed out. Task
  y15 (merged on `main` `207720b0`) changed `controller.py` (below). That
  is a tools change, so by this sheet's plan-revision rule the pin commit
  and the tools snapshot move to `207720b0` and the fill is redone on it.
  Rocky also runs a new incarnation since zq3-r33's Phase 12 (bhyve PID
  18064, lstart 20:05:19Z, boot `209010c8-…`).
- **Paul's advance GO for zq3-r34 (typed 2026-12-13 20:14Z, recorded on zq3):** (a) the helper-refusal rule yes; (b) the memory rule yes on
  both Phase 0b paths, Phase 6 the hard gate; (c) live mode
  `LiveFamilies` 92; (d) the r32 candidate `349e7ec8…` reused as built;
  (e) a fresh review of this fill. It takes effect when that review
  passes (Paul's standing approval of 2026-12-13: nothing more is asked).
- **y15 in the controller (`controller.py` `bf88ff5a…` → `9057ad67…`):**
  guest and jump SSH keepalive 10 s × 6 (a pause under 60 s survives; a
  dead server is declared lost after about 70 s, at most half of the
  shortest dispatch bound, 195 s); a token-free `transport.json`
  (`homelabfs-retained9p-transport/1`) beside every dispatch's
  `stdout.log` and `stderr.log` on every outcome (exit, lost transport,
  timeout, stream cap): `outcome`, `error`, `returncode`, `signal`,
  `killed_by_controller`, `ssh_error_exit`, `seconds_dispatch_to_end`,
  `seconds_silent_before_end`, a redacted `stderr_last_line`, stream
  `bytes`, `stdout_events`, `last_progress` (allowlisted fields only),
  `guest_seconds_first_to_last_event` and the keepalive values. A lost
  transport is still uncertain and never replayed; `plan`, `check`,
  `correlate`, `release` and every bound are unchanged (the batch
  template and the synthetic plan pass `controller.py check` at
  `207720b0`). Phase 10 block 2 now copies a failing case's
  `transport.json` into `$E` (`t-fail-transport.json`), Phase 0's list
  pins `controller.py`, and the run log records the transport outcome.
- **What else moved at `207720b0`:** in the tools paths the diff
  `968128c..207720b0` holds only `controller.py`, its new test
  `test_controller_transport.py`, `test_preparation.py`, the retained9p
  README and the two SN25 files `tools/lab/native-txn-plan.md` and `.py`
  (no line, helper or pin names them). No staged file changed, so the
  candidate and every package or window artifact pin are reused.
  `hfs-runtime-prep` and the signer stay the `968128c` builds
  (`2fbe653d…`, `8d7b70bc…`): `207720b0` changes Go source in their
  dependency closure, so a rebuild there would no longer be built from
  the daemon's source (README).
- **Re-pinned from the 21:08:28Z facts:** the argv record `227f6da1…`
  (UEFI vars `7d3441fc…`, new sessions), the kernel plan `be58519b…`
  (the files equal the r33 plan's; only `run_id` differs), `session.sh`
  `c0cbb4d7…` (`RPID` 18064, `RLSTART` `Sun Dec 13 20:05:19 2026`, `NG`,
  `KP`, every `hpin` line), `sh/p5-recheck.py` (the new lstart),
  `sh/p5-estimate.py`, `sh/p0b-swap.py`, `sh/n1-gate.py` and
  `sh/p1-f3.sh` (texts and comments; `FACTS_TOP` stays #79),
  `sh/p10-requests.py` (its three template pins), `bin/sign_watch.py`
  `737408db…` (comment only; the signer pin is unchanged), the templates
  and the filled bootstrap plan `51ef86f8…`, the window pins `7f58e505…`,
  the stage tarballs (argv record, volume-init, runtime config and
  kernel plan changed; every other staged file has its r33 bytes), the N1
  lines and the gate tests, and `pins.json`.
- **New volume and sessions (lv4):** volume `42e7228e-…`, sessions hfs0
  `555ac350-…`, hfs1 `caafea66-…`, never zq3-r31's, the r32 fill's or
  zq3-r33's; the staging prefix `/var/tmp/hfs-validation-xz3/zq3-r34` is
  absent on f3.
- **Unchanged against the r33 fill:** dnf #79 (stamp 2026-12-13), the
  stock kernel 741.34.1 as the grub default, the pod runtime pins,
  python3.9 `f52d9acc…`, `authorized_keys` `48ca9084…` (only its mtime
  moved, by zq3-r33's Phase 11 removal), f3's boot 1796721150, f3 `ssh`
  `6a9e5573…`, both modules loaded (now ids 27 and 28, loaded by
  zq3-r33's window), swap 0 used, the iormesh check clean, `okpin`, the
  watcher's live-mode rule.
- **zq3-r33's leftovers stay as evidence:** `/root/hfs-zq3-zq3-r33-*` and
  `/var/tmp/hfs-zq3-zq3-r33` on Rocky, and zq3-r33's staging, window and
  guard-root directories on f3. Nothing in this sheet reads, moves or
  removes them; the absence checks name zq3-r34 paths only.
- **Fixed from the zq3-r33 fill review (non-blocking items):** the zq3-r5
  execution note's key-deletion line and its restore-summary paths now
  name zq3-r34; the `r32` origin labels in Phase 5 block 2, Phase 6,
  Phase 10 and Phase 12 now say "since the zq3-r32 fill"; the watcher's
  comment no longer says "built for zq3-r32".
- **Expectations:** READY in live mode as in zq3-r33, then the full
  matrix T1, T2, T3, T4, T6, T7, T9, T10, T11, T8 within the guard
  budgets; T5 deferred. If T2 is uncertain again, `t-fail-transport.json`
  says whether the transport was lost (`ssh_error_exit`, the silence
  before the end) or the dispatch bound ended first.

## New for zq3-r33 (the zq3-r33 fill's list; zq3-r33 ran on 2026-12-13)

- **Why this fill:** the zq3-r32 fill held for 2026-12-12 only. The r32
  run-day refresh of 2026-12-13 found dnf **#79** (2026-12-13 00:55 EET,
  18 packages): it installed the stock kernel `5.14.0-741.34.1.el9_9` and
  removed `741.29.1`, the kernel split row of the r32 README's run-day
  table. Paul approved a reboot; at 18:59:15Z Rocky ran `systemctl reboot`
  and came back on 741.34.1 (bhyve PID 4180, lstart 18:59:19Z, boot
  `537a185a-…`, Enforcing, no failed unit). Everything else the refresh
  read matched the r32 fill.
- **Paul's GO of 2026-12-13 18:07 UTC** (conditions as recommended):
  (a) the helper-refusal rule yes; (b) the memory rule yes on both Phase
  0b paths, Phase 6 the hard gate; (c) live mode `LiveFamilies` 92; (d)
  the r32 candidate `349e7ec8…` reused as built, not rebuilt; (e) a fresh
  reviewer reviews this fill. It is used only after that review passes
  and Paul confirms that it covers zq3-r33.
- **Re-pinned from the 19:02:56Z facts:** the argv record `809859f0…`
  (UEFI vars `7bf64947…`, new sessions), the kernel plan `b23f1918…`
  (stock default `741.34.1`; the files equal the r32 plan's), `session.sh`
  (`STOCK`, `RPID` 4180, `RLSTART` `Sun Dec 13 18:59:19 2026`, `NG`, `KP`,
  every `hpin` line), `sh/n1-gate.py` (`FACTS_TOP` #79),
  `sh/p5-recheck.py` (the new lstart), `sh/p5-estimate.py` and
  `sh/p0b-swap.py` (texts), the stage tarballs (argv record, volume-init,
  runtime config and kernel plan changed; every other staged file has
  its r32 bytes), the N1 lines and the gate tests, and `pins.json`.
- **New volume and sessions (lv4):** the bundle was generated anew for
  zq3-r33 (volume `cb8d6709-…`, sessions hfs0 `0565586e-…`, hfs1
  `85d68aea-…`), never the r32 fill's or zq3-r31's; the staging prefix
  `/var/tmp/hfs-validation-xz3/zq3-r33` is absent on f3.
- **Unchanged against the r32 fill:** the candidate and every package or
  window artifact pin, the pin commit `968128c` and the tools snapshot,
  the signer `8d7b70bc…` and `hfs-runtime-prep` `2fbe653d…` (rebuilt at
  `968128c` twice, same bytes), `okpin`, the watcher's live-mode rule,
  the pod runtime pins, python3.9 `f52d9acc…`, `authorized_keys`
  `48ca9084…`, f3's boot 1796721150, f3 `ssh` `6a9e5573…`, both modules
  loaded (ids 26 and 27), swap 0 used, the iormesh check clean.
- **Tools note (Phase 0, not a plan revision):** `main` has moved past the
  pin commit by two NEW files that nothing in this fill names,
  `tools/lab/native-txn-plan.md` and `tools/lab/native-txn-plan.py` (SN25,
  commit `62993122`). Phase 0's tools diff shows exactly these two
  (146 insertions) and is accepted as such; any other path makes it a
  plan revision.
- **Expectations:** as for zq3-r32 (its list below): READY in live mode,
  the full matrix T1, T2, T3, T4, T6, T7, T9, T10, T11, T8 within the
  guard budgets; T5 deferred. This is the first lab run in live family
  mode and of cy4's probe retry.

## New for zq3-r32 (the zq3-r32 fill's list; zq3-r32 did not run, and it holds for zq3-r33)

- **No GO yet** (at the r32 fill; Paul's GO of 2026-12-13 18:07Z answered these questions, see above). Paul gives or refuses the GO after this fill's review.
  Phase 0, "PAUL: final GO", lists his questions: (a) the helper-refusal
  rule, (b) GO condition 3 on both Phase 0b paths with Phase 6 as the
  hard gate, (c) live family mode, (d) the candidate as built, (e) a
  review of any run-day update. zq3-r31's answers are the proposal; none
  carries over without his confirmation.
- **Candidate `349e7ec8…`** (package
  `/home/paul/tmp/claude/hfs-xz3-20261212-r32/package`,
  [evidence](../../../../tools/integration/artifacts/evidence/xz3-20261212-r32/README.md)),
  built from `e3440e6`:
  - **daemon** `b7b884b6…`, new (qx4, by4, cy4, tx4/1x4); Phase 4 step 1a
    qualifies it for the first time;
  - **guest kernel** `feefd6ba…`, bzImage `c95c5de8…`: zq3-r31's bytes,
    reused after the kernel checks were rerun;
  - **native exporter** `4be8a0b9…`: reused byte for byte;
  - the probe `installed.py` `a9854c20…` (by4), staged by Phase 3's
    observer stage; `observer_key.py` `b941600d…` pins it (`okpin`).
- **Live family mode (tx4).** Phase 0 checks the bundle's runtime config
  (`Views.LiveFamilies` 92). The watcher (`4fe9c8ac…`) signs an enrollment
  only for a proposal whose `Bounds` end with `"LiveFamilies": 92`; the
  fill's `watch-test.py` shows it signing live 92 and refusing legacy,
  91, `"92"`, `true`, the bound not last, another proposal path and a
  repeat. Phase 8 block 4 opens with two `jq` lines on the proposal and
  the signed enrollment, each required, before any case.
- **R31-4:** Phase 9's grep pattern is `LSM: Security Framework
  initializing`.
- **Observation points (evidence only; none is a gate).** Phase 9 prints
  the admission's `probe_retries` and `last_probe_retry`
  (`p9-probe-retries.txt`). Phase 11 step 1d lists every `GUEST_PROBE`
  class in the saved evidence (`p11-guest-probe.classes`) and each
  OBSERVE's admission fields (`p11-probe-retries.txt`). After the run,
  the live family rows per session (at most 93) at each checkpoint,
  whether more families were created than rows remain (a sweep dropped
  rows), the providers' Exited markers and the failure paths (`NO_SPACE`
  cells, PENDING exits) are read from read-only copies of the view ledger
  in the case owner snapshots and `f3-evidence.tar`, as
  `internal/runtimeprep/README.md` ("Live mode in the lab") lists; the
  run-log template has the lines. A passing run keeps only one ledger
  checkpoint (f3-evidence.tar) and family keys are digests, so whether a
  sweep happened is "not determinable from one checkpoint" unless a
  failure path took owner snapshots; the record must not claim "no sweep".
- **Facts (`20261212T100531Z`, read-only):** Rocky PID 9454 (started
  2026-12-12 06:28:27Z, boot `bdc47857-…`) on the stock 741.33.1 = grub
  default = `saved_entry`; dnf newest #78 (2026-12-11 00:55); stamp
  2026-12-12; python3.9 `f52d9acc…`, the pod runtime, `authorized_keys`
  `48ca9084…` and f3 `ssh` `6a9e5573…` unchanged since zq3-r31; UEFI vars
  `6dab53c8…`; f3 boot 1796721150 (2026-12-08), **`fdescfs.ko` (id 26)
  and `fusefs.ko` (id 27) loaded**, no fuse or fdesc mount; every VM but
  `rocky` Stopped; f3 memory 2,707,342 pages above the native guard's
  3.5 GiB floor; swap 0 used (Phase 0b's skip); no `/opt/iormesh-*`
  directory, no iormesh process, no named network namespace, 15 eBPF
  programs, all systemd's.
- **Run ID `zq3-r32`**, native guard root
  `/var/tmp/hfs-20261212-zq3r32-fdq`, private fill
  `/home/paul/tmp/claude/hfs-xz3-20261212-r32/zq3-r32-fill`, evidence
  directory `$D/evidence` (a fresh run ID, so no `evidence-fillN`).
- **Expectations:** through Phase 9 as in zq3-r31, with Phase 1a's two
  unloads and Phase 0b's skip; READY in live mode; T1 passes again; T2's
  ALL-scope recall completes (by4's `installed.py` retry and cy4's probe
  retry; a recovered retry shows in `probe_retries`), then T3, T4, T6
  with a verdict, T7, T9, T10, T11 and T8 within the guard budgets (T7
  and T9 to T11 have never run for real; T6 last ran in zq3-r28). T5
  stays deferred. **This is the first lab run in live family mode, and
  cy4's retry path has never run in the lab.**

## Decisions kept from the zq3-r7 to zq3-r31 run-sheet reviews

- **`rc` capture after `rockyt`:** see the zq3-r6 notes.
- **SELinux denials:** Phase 11 step 4a captures the guest's AVC records
  before the poweroff (`p11-guest-avc.txt`). Denials are a finding; on their
  own they are not a failure. zq3-r7 to zq3-r13 logged none.
- **Relabel detection:** Phase 12's `/.autorelabel` check runs at the first
  SSH answer, after any relabel reboot has already happened. The vm-bhyve log
  (a second "starting bhyve" run) is therefore the evidence that decides
  whether a relabel happened.
- **SELinux gates** in Phases 1, 9 and 12 (unchanged).
- **zq3-r8 review round 1:** the persisted-variable list (with `L`), the
  block-line rule and Phase 11 step 4b (above).
- **zq3-r9 review round 1:** the tool-timeout rule (rules above), `printf
  %q` quoting for `vars.env` (Session setup), the Phase 11 timing summary
  shown as reference text in Phase 9, the `usable` timing stated as a
  deadline, and no `set -o pipefail` in the Phase 8 Prepare block.
- **zq3-r10 review round 1:** the tool-timeout rule also covers every `$CTL`
  controller line, the T6/T8 lock-probe lines, T7's `pod_fixture.py run`,
  Phase 3's kernel install and pod build, and U3's `start-rocky` (at least
  300 s); a Phase 9 OBSERVE rerun writes `observe-p9-2.json`.

- **zq3-r11 review round 1:** T7 was skipped (`pod_fixture.py` pinned the
  pre-EL9.9 podman/crun NEVRAs); e94 moved those pins into the request, so
  T7 runs again here. A slow admission can still end `dispatching-uncertain`
  instead of a clean `Deadline` (the controller's 75 s dispatch bound);
  both are findings. Phase 11 step 2 captures the guest block lines right
  before and after the unmounts, and the failure block uses `$CASE`.
- **zq3-r11 execution:** never chain a follow-up after a bounded unmount
  that timed out (rules above).
- **zq3-r12 review round 1:** `p10-admission.py` flags `etimedout` in
  replies and observations, and Phase 11 scans the releases and T6-T11
  (kept); the nightly gate (now `sh/n1-gate.py`); `rockyt` 270 s with
  `rc=124` a finding; Phase 11 step 6 waits 90 × 10 s.
- **zq3-r12 execution:** run-time revision R1 (Rocky's clock is
  Europe/Sofia; N1) and never call a session function inside `bash -c`
  (`rockywait`, Phase 12).
- **zq3-r13 review round 1:** `p11-fence.py` decodes JSON-string fields
  (the `stdout` of `bootstrap-run/calls/*.json`), the in-run cutoff (no new
  case or step after 22:15 UTC on the run day, Phase 11 step 5 before
  22:45 UTC, the 22:35 UTC fallback), the case-failure block takes its live
  owner snapshot first, `rockywait` lines get a tool timeout of at least
  900 s, and the early Phase 1 gate.
- **zq3-r13 execution:** no pause between READY and the matrix (Phase 9
  within 5 minutes of READY, `gbudget` before each budgeted step), every
  session line in bash (the zsh slip), and the R13-1 unmount timing in
  Phase 11 step 2 and T8.
- **zq3-r14 execution:** the child-wait line is used exactly as
  written, with this run's pattern (the stale-pattern slip); the be4 bounds
  replace the 10 s / 60 s / 75 s alarms, and the guard budget and the
  tool-timeout rule follow them.
- **zq3-r15 review round 1:** tool-timeout comments on every `$CTL`,
  lock-probe (>= 300 s) and T7 pod run (>= 420 s) line (kept).
- **zq3-r15 execution:** R15-1 (an `ESTALE` from a probe syscall is a
  finding; ie4 was the r16 fix) and the ie4 log lines are recorded
  as findings; nothing in the procedure changed.
- **zq3-r16 execution:** R16-1 (an `EAGAIN` from a probe syscall is a
  finding; qe4's `ControlTickets` 24 and re4's guest retry are this
  candidate's fix) and the ie4/re4 log lines are recorded as findings;
  nothing in the procedure changed.
- **zq3-r17 execution:** R17-1 (an `EKEYREJECTED` from a probe syscall is a
  finding; 2f4 was the r18 fix); nothing in the procedure changed.
- **zq3-r18 execution:** R18-1 (an `EOPNOTSUPP` from a probe syscall is a
  finding; vf4 is this candidate's fix); the case-failure OBSERVE is the
  yf4 direct form; code blocks carry BEGIN/END marker lines and nothing is
  referenced by sheet line number; the `--no-child` cleanup line is labelled
  "ONLY if the exporter is None" and the child wait matches `child-gone`
  with `grep -x`; the boot ID is copied from the facts file.
- **zq3-r19 execution:** R19-1 (an `EAGAIN` from the guest's BLOCKED retry
  limit; 1h4 is this candidate's fix); nothing in the procedure changed.
  New for zq3-r20: no Phase 0b (swap 0 at the facts), the advance count and
  recalls by trigger from `recalls.py`, and the 1h4/4h4 guest log lines as
  findings.
- **zq3-r20 execution:** R20-1 (an `EACCES` from a non-owner's walk below
  the 0700 root; sj4 is this candidate's fix) and the never-sent xf4
  advance (tj4/wj4); nothing in the procedure changed. New for zq3-r21:
  `hfs_fdattr` mounts and the T3 peer-rename guard, the `self_admissions`
  count from `recalls.py`, the refilled podman pins, the new workstation
  ssh pin, and iormesh VMs are never stopped or started by the sheet.
- **zq3-r21 execution:** R21-1 (an `ENOSPC` from a probe syscall after the
  guest's shared byte budget filled with retirable owners; 6m4 is this
  candidate's fix); nothing in the procedure changed. New for zq3-r22: no
  dnf run and no Rocky reboot between the run and the fill (Rocky runs
  zq3-r21's Phase 12 incarnation), the 6m4 log lines and `ENOSPC` as
  findings.
- **zq3-r22 execution:** R22-1 (an `ENOSPC` from T1's `create` after
  m0's cleanup worker blocked on an unanswered `VIEW_RETIRE`; km4 is this
  candidate's fix) and R22-2 (the operator waited for a task notification
  instead of the driver log). New for zq3-r23: Phase 8 block 2a (a bounded
  poll of `p8-bootstrap.jsonl` for READY, then `summary.json`; never a
  notification), Phase 4 step 1a required for the new daemon, the km4 log
  lines and a `VIEW_RETIRE (-110)` block as findings, and the run-day
  refresh of Phase 0/1 (the fill day's window had passed).
- **zq3-r23 execution:** R23-1 (the 1024-group access child's `open`
  failed `ENOSPC` after a km4 round that waited out a concurrent round
  found nothing left and failed its charge; 9n4 is this candidate's fix)
  and R23-2 (the operator waited for a monitor notification before the N1
  bound instead of a foreground loop). New for zq3-r24: the wait rule
  (never a Monitor, timer or notification wakeup for any wait; bounded
  foreground loops only), the 9n4 log lines with their lane usage (`a
  concurrent round freed requests` expected, `nothing freed` a finding),
  the child's named syscall, and a run that may happen on the fill day
  (facts taken after that day's nightly dnf).
- **zq3-r24 execution:** R24-1 (R23-1 again: the 1024-group access
  child's `open` failed `ENOSPC` with m0's control lane 98% full of
  released but unretired VIEW_RELEASE tickets; one km4 round freed one
  ordinary-lane request and the retry failed silently; gn4 is this
  candidate's fix in kernel and daemon) and R24-2 (slow SSH round trips,
  record only). New for zq3-r25: Phase 4 step 1a qualifies new daemon
  bytes again, the gn4 log lines (`view retire <errno>` in the round line;
  `charge still failed after the retry` always a finding, on the control
  lane in T1 R24-1 again), the view controller's `Leases`/`Tickets`
  around T1, and a run that may happen on the fill day (facts taken after
  that day's nightly dnf).
- **zq3-r25 execution:** R25-1 (R24-1 again on the control lane: every
  T1 probe syscall passed, the 1024-group child included, and then the
  retention inventory's `lstat` failed `ENOSPC` with m0's control lane
  98.1% full of 13 answered VIEW_RELEASE tickets whose VIEW_RETIREs gn4's
  per-credential host rule answered BLOCKED; hp4 is this candidate's fix
  in the daemon) and R25-2 (a truncated owner snapshot retried once, a
  probe line moved to the background by the tool; record only). New for
  zq3-r26: Phase 4 step 1a qualifies new daemon bytes again, hp4's
  expectation (a control-lane `view retire -11` in T1 followed by `charge
  still failed after the retry` is R25-1 again), any `view retire` errno
  other than 0 or -11 a finding, the owner-snapshot retry, the corrected
  run-day N1 wording, and a run that may happen on the fill day (facts
  taken after that day's nightly dnf).
- **zq3-r26 execution:** R26-1 (with hp4, T1 passed every probe syscall
  and every retention `lstat`; the inventory's `listdir` of the leaf then
  failed `EACCES` because m0 blocked on a `malformed READDIR page`: the
  host's READDIR Result carried `"attributes": null`; zp4 is this
  candidate's fix in the daemon) and R26-2 (a probe line moved to the
  background by the tool; record only). New for zq3-r27: Phase 4 step 1a
  qualifies new daemon bytes again, zp4's expectation (the inventory
  `listdir` passes; a `malformed READDIR page` line or a host-refused
  READDIR is a finding, and the sheet says how the latter shows), the
  R25-2 owner-snapshot check as Phase 10 block 2b with a truncated retry
  renamed `.partial` too (the zq3-r26 fill review), and a run that may
  happen on the fill day (facts taken after that day's nightly dnf).
- **zq3-r27 execution:** R27-1 (the correlator refused a passed T1 because
  in-case recalls raised m0's fence; 2q4 is the tool fix), R27-2 (one
  `EXPECTED_TARGET` recall; 3q4/5q4 are this candidate's kernel fix) and
  R27-3 (block 2b's compound lines were refused by the operator's harness;
  now simple commands). New for zq3-r28: `basewait` before every case,
  `nextseq` for the failure OBSERVE, the TERMINAL/IO READDIR wording
  (1q4/7q4), the two expected advance lines, and the stock `741.28.1`.
- **zq3-r28 execution:** R28-1 (m0 blocked in T6 after an ordinary-lane
  charge failed at 501 of 512 slots; 8r4, kt4/et4 and at4 are this
  candidate's guest fix, jt4 the host's), R28-2 (the lock probe lost its
  report; 9r4), R28-5 and R28-6 (br4). Kept from the zq3-r28 reviews:
  `basewait`, `retainwait`, `caseok`, `memgate`/`p1ok`/`p4ok`, `seqinit`,
  `obsfile`, Checklists A and B and the `unsupported-before` read. New for
  zq3-r29: the lq4 passes on every host change they name, the 9r4 T6 and
  T8 lines, the br4 archive step, and the et4 charge-line rules.
- **zq3-r29 execution:** R29-1 (two f3 library hashes; the `p4-libs`
  pass), R29-2 (the tcsh-broken swap cycle; `sh/p0b-cycle.sh`, the skip at
  0 used and cu4's lint), R29-3 (Rocky's two-key `authorized_keys`),
  R29-4 (T2's msync timeout behind a recall stuck in DRAIN; ou4 is this
  candidate's daemon fix) and R29-5 (the skipped step 8; pu4's
  `p11-unmounted` pass). Kept from the zq3-r29 reviews: Phase 0b with its
  pre-check, skip, once marker and post-check, `p0b-swap.py done` in
  `p1ok`, the executable dnf stop (`dnf_unchanged`), the au4 memory rule
  and `evpick`. New for zq3-r30: the pu4 gate on every restore, fv4's
  three tick-rate lines and their two budget changes, Phase 1a without an
  unload, the Phase 0 iormesh check and the lv4 fresh-volume statement.
- **zq3-r30 execution:** R30-1 (a pinned helper with the previous run's
  template pins; `fill-helper-pins.py` in the fill and in Phase 0, and
  the rule for a helper that refuses inside the window), R30-2 (the
  runtime's exit 0 with its mount listed is the designed stop; step 8 is
  a required step), R30-3 (slow guest ticks; 1y4's kernel config and the
  workstation clock beside the tick-rate lines) and R30-4 (minor
  observations, recorded again). Kept from the zq3-r30 fill review: the
  iormesh check exits 1 on a finding and looks at each process's `cwd`
  and `exe` (`rocky-iormesh-check.sh`), the run-log template names a
  module as loaded only where the facts and Phase 1a say so, and the
  helper count in the session summary equals `hpin`'s list. New for
  zq3-r31: Phase 1a's unload lines again, GO condition 3 (Phase 5 step
  1c; confirmed by Paul 2026-12-11 21:19 UTC, extended to the swap-skip
  path) and the operator-key removal line in Phase 12.
- **zq3-r31 execution:** R31-1 (a failed guest phase probe fenced the
  admission for good; by4's diagnostics and cy4's one retry in this
  daemon, and the observation lines for `probe_retries`,
  `last_probe_retry` and `GUEST_PROBE` classes), R31-2 (the admission
  fence beside the transport fence in Phase 11), R31-4 (the LSM pattern)
  and R31-5 (outside the run). Kept from zq3-r31's sheet: the
  helper-refusal rule, GO condition 3 on both Phase 0b paths with Phase
  6 as the hard gate (both GO questions again), the key-copy removal on
  every stop path, the clock and tick lines and step 8 as a required
  step. New for zq3-r32: live family mode with its Phase 0 and Phase 8
  checks and the watcher's refusal.

## N1: Rocky's nightly upgrade

Rocky runs a daily `dnf -y upgrade` (zq3-r12's run-time revision R1).
Its time zone is `Europe/Sofia (EET, +0200)`.
`unattended-upgrade-rocky.timer` fires hourly at :55 local, but
`/usr/local/sbin/unattended-upgrade-rocky daily` runs `dnf upgrade` only
once per local calendar day, at the first tick after local midnight (00:55
EET = **22:55 UTC**). It stamps `/var/lib/unattended-upgrade/last-daily`
with the local date and never reboots Rocky ("reboot deferred: standalone
rocky requires explicit maintenance approval"). The test guest that boots
Rocky's disk also starts the timer (`OnBootSec=10min`), but the stamp
already holds today's local date, so it only logs the deferred reboot.

The facts (2026-12-16 18:09:37Z = 20:09:37 EET,
`rocky-upgrade-20261216T180937Z.txt`): stamp `2026-12-16`, written
00:55:10 EET by the 2026-12-15 22:55 UTC nightly run, which wrote
**#81** (2026-12-16 00:55, 8 packages: dbus, dbus-common, dbus-libs,
gnupg2, python3-urllib3, unbound-libs, **podman and podman-docker
5.8.5-5 → 5.8.5-6**; `rocky-dnflast-20261216T180937Z.txt`), as at the
zq3-r38 and zq3-r39 fills. #81 installed no kernel: Rocky runs the stock
`5.14.0-741.35.1.el9_9` that #80 (the kernel split of 2026-12-15)
brought, started by zq3-r39's Phase 12 at 2026-12-16 14:42:11Z, and this
fill pins that incarnation (bhyve PID 19070, lstart 2026-12-16
14:42:11Z, boot `85d1853c-…`) = grub default = `saved_entry` = the
kernel plan's stock default. `needs-restarting -r` says rc 0. python3.9
is `f52d9acc…`, as at the zq3-r31 to zq3-r39 fills, and Phases 1, 3 and
4 pin it. podman is `8ff437b3…`, `podman-6:5.8.5-6.el9_9.x86_64`, as at
the zq3-r38 and zq3-r39 fills (it was `8d94a8fb…`, 5.8.5-5, at the
zq3-r21 to zq3-r37 fills); crun, conmon and seccomp.json hash as before,
so the pod template's runtime pins equal zq3-r39's. **The
package-update hold** (Paul, since 2026-12-16 08:48Z)
is in place on both hosts: Rocky's `unattended-upgrade-rocky`
(`ab71de6c…`) passes `--exclude=kernel*,podman*,crun*` to its daily
`dnf upgrade`, and f3's `unattended-upgrade-freebsd` (`51584506…`) is
the held script (`rocky-hold-` and `f3-hold-20261216T180937Z.txt`); the
run-day comparison checks both hashes. The zq3-r39 fill's facts
(2026-12-16 12:41:17Z: PID 71172, boot `d77841a9-…`) are history in the
zq3-r39 fill. Expect the `OnBootSec` tick after this run's Phase 12.

**These dnf facts are of 2026-12-16, 18:09Z.** A run on 2026-12-16 whose
Phase 5 starts by 21:25 UTC sees the same stamp and #81, and Phase 1's
fresh records must say so. A run on a later day has at least one nightly
run (2026-12-16 22:55 UTC) between the facts and the run: the stamp then
reads the run day's local date, which Phase 1 requires, and the newest
transaction may be #82 or later. The header's list says what each
difference means, and the [README](README.md#run-day-refresh) gives the
quick comparison and names every file and pin that an update touches.
Nothing in this sheet treats these dnf facts as a later run day's.

**Run-day order.** Every run follows the header's order, from that
day's dnf stamp to a new Phase 1.

**The run must start after that day's run has stamped and finish before
the next one**, 00:55 EET on the next local day = **22:55 UTC on the run
day**. If it does not, the
upgrade can replace the kernel, python3.9, podman or crun:
- Phase 1 records the stamp and the dnf history (`p1-upgrade.txt`,
  `n1-gate.py phase1`). **Unless `dnf_unchanged` is exactly `true`, the
  run stops before Phase 1a**, whatever else matches: `phase1` exits 3
  for a newest transaction other than #81 and 2 for a malformed record,
  `gate` refuses `false`, a missing or malformed field and a saved
  `p1-upgrade.json` that differs from the record, and Phase 1a's
  grant runs only behind `p1ok`, which runs `gate`. Record
  `dnf history info <ID>`;
- the run starts again at step 1 of the header's order. Its step 4 makes
  the new fill or update for each difference (never an edit of a request),
  or the helper, hpin and pin update if nothing pinned changed, and gets
  it reviewed. Only then do steps 5 to 7 follow.

**Go/no-go gate before Phase 5.** Phase 5 step 0 runs `sh/n1-gate.py gate`
locally, before anything stops Rocky. It computes in `Europe/Sofia`. R1's
three rules are unchanged, zq3-r13 added the stamp rule and zq3-r28 the
transaction rule. It stops the run if:
- the recorded `dnf_unchanged` is missing, malformed or not `true`, the
  upgrade record is unusable, or the two disagree (above);
- Phase 1 (`p1-rocky.txt`) ran before the last 00:55 Rocky-local upgrade;
- it is less than 35 minutes after 00:55 Rocky-local (the upgrade may still
  run);
- it is later than 23:25 Rocky-local = **21:25 UTC** (00:55 minus the 90
  minutes Phases 5-12 may take), so the **latest Phase 5 start is 21:25 UTC
  on the run day**;
- the Phase 1 stamp is not the local date of the last 00:55 (that day's
  run had not stamped at Phase 1, so it may still be pending; added in
  zq3-r13).

The fill tested the exact helper at fixed times (`--now`, which the
run never passes; the fill's tests on this fill's real
records, `scratch/gate-tests.py`, ALL-OK, 31 checks, README). On the run
day 2026-12-16: 12:30Z GO, the real 18:09Z Phase 1 and upgrade records
GO at 21:15Z and 21:25Z and STOP at 21:26Z, 21:20Z GO, 21:25Z GO, 21:30Z
STOP, 22:56Z STOP, 23:10Z STOP. On later days: the 16th's Phase 1
(synthetic or real) STOP on the 17th; the 17th with a fresh Phase 1,
that day's stamp and #81 still the newest transaction GO, and the same
two days after the fill; the 17th at 21:26Z STOP; a stale stamp STOP; a
fresh Phase 1 at 23:20Z (25 minutes after the upgrade) STOP and at
23:30Z (35 minutes after) GO; and 01:00Z (2 h after the upgrade) GO.
`phase1` reports `dnf_unchanged` true (exit 0) for the real #81 facts
and false (exit 3) for a synthetic #82, an #80 record (the zq3-r35 to
zq3-r37 fills' expectation), a #79 and a #78 record, and `gate` says
STOP for each of those four (the #82 one judged on the 17th with that
day's Phase 1: this is what the run day sees if the nightly upgrade
changed a package, and the reviewed update in the header's run-day
order is the way on); the zq3-r37 fill's own gate (which expects #80),
the first r35 fill's (#79), the zq3-r32 fill's (#78) and zq3-r29's
(#75) report it false for the real #81 facts. A missing, false,
non-boolean, duplicated or malformed saved field, a saved record that
differs, and missing files are refused too (README).
The 35-minute rule tests the gate's own clock, not the Phase 1 time: the
gate refuses a Phase 5 start sooner, so Phase 2 does not start before
then either. If the run slips to a later day, nothing here is retyped:
the gate computes the last and next 00:55 local and 23:25 local from its
own clock and the in-run Phase 1 files, and the in-run cutoff times below
(22:15, 22:35 and 22:45 UTC) apply on that run day. On `STOP` before
`select`, nothing is selected and Rocky still runs: the
run aborts cleanly (observer key removed on Rocky and f3, U2, window
restored) and is rescheduled from step 1 of the header's order. After
`select`, Phase 5's Checklist B failure steps apply.

`pod_fixture.py` itself refuses at `check_runtime` if podman or crun changed
between Phase 1 and T7 (SHA256 or `runtime_nevra` differs): then T7 is
unrun, never edited around.

## Session setup (workstation, bash)

```bash
# ==== BEGIN Session-setup-workstation-bash block 1 (run each line on its own) ====
source /home/paul/tmp/claude/hfs-xz3-20261216-r40/zq3-r40-fill/session.sh
# ==== END Session-setup-workstation-bash block 1 ====
```

`session.sh` (`51681cb0…`, [pins](pins.json) `fill_helpers`) defines, adapted
from the zq3-r34 fill's (a summary, not runnable as written; bash only):

```text
# ==== BEGIN Session-setup-workstation-bash block 2 (text: not a command, never run) ====
D=/home/paul/tmp/claude/hfs-xz3-20261216-r40/zq3-r40-fill   # private 0700 fill dir
S=$D/snapshot                                # git archive of the pin commit 8eca67b0 (docs internal tools)
R=/var/tmp/hfs-validation-xz3/zq3-r40        # f3 staging prefix (parent exists, holds zq3-r1 to zq3-r31 and zq3-r33 to zq3-r39)
G=/var/tmp/hfs-zq3-zq3-r40                   # Rocky run directory (m0, m1)
E=$D/evidence; umask 077; mkdir -p "$E"   # a fresh run ID, so a fresh directory (zq3-r34's evidence directory stays in its own fill, untouched)
O='-F /dev/null -T -oBatchMode=yes -oStrictHostKeyChecking=yes -oGlobalKnownHostsFile=/dev/null -oUpdateHostKeys=no -oControlMaster=no -oControlPath=none -oConnectTimeout=5 -oServerAliveInterval=15 -oServerAliveCountMax=8 -oClearAllForwardings=yes -oForwardAgent=no'
F3KH="-oUserKnownHostsFile=$S/docs/lab/f3-host-known_hosts -oHostKeyAlias=f3"
RKKH="-oUserKnownHostsFile=$S/docs/lab/rocky-known_hosts -oHostKeyAlias=rocky"
f3()    { /usr/bin/ssh $O $F3KH -- paul@10.20.0.133 "$@"; }
rocky() { /usr/bin/ssh $O $RKKH -oProxyCommand="/usr/bin/ssh $O $F3KH -W 10.20.0.123:22 -- paul@10.20.0.133" -- root@10.20.0.123 "$@"; }
okpin() { …observer_key.py b941600d… check… }   # before every stdin invocation of observer_key.py (new pin: by4 changed observer_key.py; its forced command pins installed.py a9854c20)
rockyt(){ …rocky with a local `timeout 270` around the real ssh, </dev/null; exit 124 = bound expired (read it with `; echo rc=${PIPESTATUS[0]}`)… }
hpin()  { …sha256sum -c of bin/sign_watch.py (9df69f85…), the signer bin/hfs-retained9p-operator (91c8b49b…, the r39 fill's, built at 1a9c605b with go1.27.4, the daemon's source; reused) and the twenty-five `sh/*` helpers (zq3-r31's twenty-four and zq3-r39's `p10-t9-quiesced.py`; `p4-observer.py` pins the daemon 597d6ad7, qualified on f3 in zq3-r39; `guard-budget.py` is 145's committed tool, `88336df7…`, with T7early, T7alone and T6late)… }
rockywait() { …Phase 12/U3: `rocky true` every 10 s until it answers, at most TRIES (default 36) tries; run it in bash that sourced session.sh (the bash-only wrapper is fine), never in a bare bash -c that did not source it… }
K='/usr/bin/python3.9 -I -B /root/hfs-zq3-zq3-r40-kernel-stage/rocky_kernel.py'
KP='--plan /root/hfs-zq3-zq3-r40-kernel-stage/rocky-kernel-plan.json --plan-sha256 5c27b24ac0edb75ea36c64b3891697183c3a19c403c904763710208aa00e4912 --state /root/hfs-zq3-zq3-r40-kernel-state'
NG="doas -n /usr/local/bin/python3.12 -B /var/tmp/hfs-20261216-zq3r40-fdq/native-test-guard.py --root /var/tmp/hfs-20261216-zq3r40-fdq --local-reserved-bytes 4294967296 --profile host --rocky-pid 19070 --rocky-birth 'Wed Dec 16 14:42:11 2026' --rocky-config-sha256 c101adf10d58d8e021faaa1c3dd98ccb7777c2b78b7931f478e71b526814c581 --max-seconds 60"
gbudget() { …Phases 9-10: sh/guard-budget.py over $D/bootstrap-run/journal.jsonl; `gbudget` prints the remaining guard seconds, `gbudget STEP` one JSON line with "decision" GO|STOP (exit 1 on STOP)… }
sha()   { …SHA256 of one local file… }
jf()    { …one field of a recorded JSON file: jf FILE KEY…… }
tf3()   { …tf3 LABEL SEQUENCE F3-ARGS: one f3 call, its wall time appended to $E/obs-timing.tsv (984 measurement); an observe first records its sequence durably in $E/obs-seq.log (rc 4 and nothing sent if it is not above every recorded one), then runs under 50 s + 5 s (f3o)… }
obs()   { …Phase 10: obs PREV NEW [LAST], the next OBSERVE through correlate.py command, p10-argv.py and one timed f3 call (its reply saved by obsfile)… }
seqinit()  { …Phase 8, once: create $E/obs-seq.log with L; never replaces it, refuses once OBSERVE evidence exists… }
obsfile()  { …obsfile NAME SEQ F3-COMMAND: one OBSERVE; NAME.json only after exit 0, else NAME.failed; a used name is never used again… }
nextseq()  { …one above the highest sequence in $E/obs-seq.log, recorded before each send, so a killed, hung or lost call counts; OBSERVE only, not ARM or RESTART… }
freshobs() { …one OBSERVE at nextseq into a new file… }
p1begin()  { …Phase 1: a new attempt ID; removes the old attempt and both memory passes first… }
memgate()  { …Phases 1 and 4: memgate LABEL READINGS, the native guard's memory floors from bounded read-only readings; removes the old pass first, writes one for this attempt… }
p1ok()     { …Phase 1a: this attempt's memory pass (at most 900 s old), n1-gate.py's GO, this attempt's p1-vms pass and Phase 0b's outcome (p0b-swap.py done), or it stops… }
p4ok()     { …Phase 4: this attempt's Phase 4 memory pass, or the line does nothing… }
caseok()   { …Phase 10: caseok CASE, the baseline that basewait accepted for this case, or no dispatch… }
retainwait() { …Phase 10: retainwait CASE, at most two fresh retained OBSERVEs while the newest recall is OPEN; sets RT (cleared first)… }
basewait() { …Phase 10: basewait CASE, the 2q4 baseline check with at most two fresh OBSERVEs, 10 s apart; sets BL and writes the case pass (the old pass, BL and RT are cleared first)… }
ownersnap(), ownercheck(), ownerretry() { …Phase 10 block 2b (R25-2, R27-3)… }
sp(), pgrant(), pneed(), gateok(), budgetok(), rcsave(), p5pass(), p5ok() { …lq4 passes, verbatim from docs/lab/Run-sheet-passes.md, with this fill's RPID, RLSTART and STOCK; p5ok's select) list also needs the six 025 rehearsal passes (p1-rehearsal, p3-rehearsal-lock, p3-rehearsal-pod, p3-rehearsal-hold, p3-rehearsal-snapshot, p4-rehearsal)… }
f3a(), evtar(), evcheck(), evretry() { …br4 Phase 11 archives, verbatim from docs/lab/Run-sheet-passes.md as merged with 1u4: evretry trusts only a recorded complete check; an evcheck STOP (rc 2, or the ck timeout's 124 or 137) leaves NAME.tar or NAME-2.tar unchecked… }
evpick()   { …Phase 11 step 1a: evpick NAME prints $E/NAME.tar, else $E/NAME-2.tar, only if that copy is a regular file and sheet-pass.py finds its NAME.check.json complete: true for exactly that path; otherwise prints nothing, says `unchecked` on stderr and returns 1… }
# ==== END Session-setup-workstation-bash block 2 ====
```

The guard's `--rocky-birth` is the UTC `lstart` (the guard runs `ps` with
`TZ=UTC`). Run every phase in this one shell session: later phases reuse `K`,
`KP`, `NG` and the variables set by earlier lines (`PM`, `F3_NOW`, `WP`, `W`,
`EA`, `P`, `B`, `U`, **`L`**, `C`, `CTL`, `CR`, `OUT`, **`BL`** (set by
`basewait`), **`RT`** (set by `retainwait`), `XP`, `ARM`, `RST`, `T0` and the guard PID `<GUARD_PID>`). When lines run one at a time through a
wrapper (as in zq3-r7 to zq3-r13), append every `VAR=value` line's result to
the run's `vars.env` immediately with shell quoting, because `C` and `W`
contain spaces and `$`-references: `printf '%s=%q\n' L "$L" >> $D/vars.env`
(and so on for each variable),
and never rely on `set -o pipefail` persisting between lines: read exit codes
with `PIPESTATUS` as written. If the shell is lost, source `session.sh` again
and recompute each variable from its line, or reload it from `vars.env`:
every value comes from a file in `$E` or `$D`.

**Session functions are not exported** (zq3-r12's Phase 12 slip): `f3`,
`rocky`, `rockyt`, `tf3`, `obs`, `rockywait` and `gbudget` exist only in a
bash shell that sourced `session.sh`. Never call them inside `bash -c`,
`timeout … bash -c` or `sh -c` without sourcing first: there they fail with
"command not found", and a loop around them silently waits for nothing.

**Bash only (zq3-r13's zsh slip).** The operator's login shell is zsh. In
zsh the unquoted `$O` stays one word, so every ssh call fails at option
parsing (zq3-r13's first Phase 11 step 9 attempt; nothing ran). `session.sh`
now refuses to load outside bash (`session.sh: bash only …`, return 1).
Every line of this sheet therefore runs in bash: either one interactive
bash session that sourced the file, or, when each line runs through a tool
wrapper, a wrapper that sources both files first:

```text
# ==== BEGIN Session-setup-workstation-bash block 3 (text: not a command, never run) ====
bash -c 'source /home/paul/tmp/claude/hfs-xz3-20261216-r40/zq3-r40-fill/session.sh && { test ! -e /home/paul/tmp/claude/hfs-xz3-20261216-r40/zq3-r40-fill/vars.env || source /home/paul/tmp/claude/hfs-xz3-20261216-r40/zq3-r40-fill/vars.env; } && <the sheet line>'
# ==== END Session-setup-workstation-bash block 3 ====
```

(`vars.env` holds the `printf %q` lines, so sourcing it restores `PM`,
`F3_NOW`, `WP`, `W`, `EA`, `P`, `B`, `U`, `L`, `C`, `CTL`, `CR`, `OUT`,
`XP`, `ARM`, `RST`, `T0` and the guard PID.) A wait loop such as
`rockywait 36` runs the same way.

## D1: f3 module state (decided: D1-a, Phase 1a)

The 2026-12-16 18:09Z facts show `fdescfs.ko` (id 33) and `fusefs.ko` (id 34) loaded
on f3: zq3-r39's Phase 1a unloaded zq3-r38's pair (fdescfs 32, fusefs
33), its Phase 4 loaded both again, and the run left them loaded
(f3 has not rebooted since 2026-12-08 09:12:30 UTC), with no
fuse or fdesc mount and `/dev/fd` on devfs. The window plan filler
`fdescfs-window-plan.py` requires both absent (`fdescfs_module: absent`,
`modules_forbidden: [fdescfs.ko, fusefs.ko]`). So Phase 1a unloads both,
as every run but zq3-r8 and zq3-r30 did.

The fill checked this locally with the window pins (the r39 window
build from `1a9c605b`, pinned by y35 at the pin commit; renamed to
zq3-r40; `scratch/window-synthetic.out`):
- zq3-r8's real Phase 4 facts (modules absent after the reboot, paths renamed
  to zq3-r40, the three artifact hashes the r39 ones: the daemon
  `597d6ad7…`, the helper `3dd8f2cf…` and the test binary `a6d29576…`,
  all built from `1a9c605b`) **fill**;
- the same facts with zq3-r38's (r38) artifact hashes (`8c936d1e…`,
  `ec321122…`, `9fdfc487…`) **refuse** (`pinned artifact differs or
  missing`);
- the same facts with zq3-r35's to zq3-r37's (r35) artifact hashes
  (`dd18f811…`, `94546d77…`, `9f9d5160…`) **refuse** (`pinned artifact
  differs or missing`);
- the same facts with zq3-r33's and zq3-r34's (r32) artifact hashes
  (`b7b884b6…`, `5fc9aff8…`, `0d59d871…`) **refuse** (`pinned artifact
  differs or missing`);
- the same facts with zq3-r31's artifact hashes (`26d1f3a7…`,
  `ac0c3bbb…`, `f4def3d3…`) **refuse** (`pinned artifact differs or
  missing`);
- the same facts with zq3-r30's artifact hashes (`26d1f3a7…`,
  `a8deca4e…`, `e0516ce1…`) **refuse** (`pinned artifact differs or
  missing`);
- the same facts with zq3-r29's artifact hashes (`1ff46ea3…`,
  `6be45a09…`, `7489e8f2…`) **refuse** (`pinned artifact differs or
  missing`);
- the same facts with zq3-r28's artifact hashes (`6d8719af…`,
  `3b77c39c…`, `899753f8…`) **refuse** (`pinned artifact differs or
  missing`);
- the same facts with zq3-r27's artifact hashes (`3e7dc2a2…`,
  `972428f0…`, `0ca744a0…`) **refuse** (`pinned artifact differs or
  missing`);
- the same facts with zq3-r26's artifact hashes (`024528a4…`,
  `e47d07f2…`, `b0d563df…`) **refuse** (`pinned artifact differs or
  missing`);
- the same facts with zq3-r25's artifact hashes (`43414d7f…`,
  `2202e6b5…`, `29e9e160…`) **refuse** (`pinned artifact differs or
  missing`);
- the same facts with zq3-r24's artifact hashes (= zq3-r23's:
  `43238fe9…`, `6d54858c…`, `d58fedc4…`) **refuse** (`pinned
  artifact differs or missing`);
- the same facts with zq3-r22's artifact hashes (= zq3-r21's)
  **refuse** (`pinned artifact differs or missing`);
- the same facts with the r20 artifact hashes zq3-r20 staged, or
  with the xc4 ones, **refuse** (`pinned artifact differs or missing`);
- post-restore facts with both modules loaded, the state on f3 now,
  **refuse** (`fdescfs module present; plan is for absent`).

zq3-r3 to zq3-r7, zq3-r9 to zq3-r29, zq3-r31 and zq3-r33 to zq3-r39 all ran D1-a (a normal
`kldunload` of both, never refused), so this sheet runs it again as Phase
1a. zq3-r8 (after an f3 reboot) and zq3-r30 (after zq3-r29's reboot)
needed none. **If Phase 1 finds a
module state other than both loaded** (for example neither, after another
f3 reboot), **the run stops for a new fill** (a reboot also changes f3's
boot time). D1-b (a reviewed tool change) and D1-c (an f3 reboot) remain
plan revisions, not options at run time. Phase 4 loads `fdescfs` in
`setup` and `fusefs` in step 4, and both stay loaded after this run. A
stop between Phase 1a and Phase 4's `setup` reloads both ("f3 modules on
an early stop", after Phase 1a). A stop after `setup` and before Phase 4
block 5's fusefs `kldload` takes block 7, which leaves fusefs unloaded:
after block 7 on that path, run "f3 modules on an early stop" too (it
loads only a missing module), and record the final `kldstat`.

## Run-day items from the zq3-r39 and zq3-r38 fill reviews (carried into zq3-r40)

The zq3-r39 fill review's RUN-DAY items (`REVIEW-zq3-r39-fill.md` in the
[zq3-r39 fill](../20261216-zq3-r39-filled-plan/REVIEW-zq3-r39-fill.md)),
the zq3-r38 fill review's and the earlier reviews' items that still
apply, binding for the operator, as they apply to this sheet:

- **The T9 precondition on every path (r39 review item 1):** run the "T9
  precondition pods" block before block 9 on every way into T9 (after
  T6's block, after the "T6 after T7" check with T6 unrun, after a
  `gbudget` STOP whose `then` is `T9`). Part (a) has no pass: only (b)
  is gated (`pneed t9-quiesced`).
- **Tool timeouts that the lines now carry (r39 review items 2 and 3):**
  the pods wait line at least 600 s (a default 120 s would cut it, and it
  runs at most once); the w35 wait line at least 180 s, run right after
  the post-CALL OBSERVE and its `jq` line.
- **After (b) fails (rc 3 or 2; item 4):** run no further line of block
  9; the ARM argv and send lines have no pass of their own, and
  `f3 "doas -n $ARM"` with an empty `ARM` must never run.
- **A T7 run line cut by its tool timeout (item 5):** part (a) counts
  containers, `conmon` and attached `podman run` clients, not
  `pod_fixture.py run` itself, which can still unlink its payload on m0
  for a few seconds after the containers exit. Before block 9, confirm
  `t7-pod.json` is complete (`jq -e .t7_pass $E/t7-pod.json` prints
  `true` or `false`) or wait, with a bounded foreground loop, until no
  `pod_fixture.py run` of this run is left on Rocky (block 8's note).
- **The "(a) not met" branch (item 6):** Phase 11 then runs with a T7
  container that may still hold m0 in its own mount namespace: step 2's
  "count 0" does not prove m0 released, `rockyt umount` rc=124 is
  "record, continue", the guest poweroff ends the container through
  systemd, and step 6's bound (15 min, "gone=no: stop, no forced
  power-off") is the stop. Nothing in that branch forces anything.
- **The daemon `597d6ad7…` (item 7):** Phase 4 step 1a must show sha256
  `597d6ad7…`; a failure is a finding against it, never a swap to
  another daemon. It passed in zq3-r39.
- **Timing and restarts (item 8):** Phase 5 by 21:25 UTC on the run day;
  any Rocky restart (PID 19070, boot `85d1853c-…`) or f3 reboot means a
  new fill.
- **gitleaks (item 9):** run it in a checkout that has the branch's
  `.gitleaksignore`.
- **z35's exit codes:** a T7 run line or a Phase 3 preflight that exits
  1 now also covers an unreadable audit log after the mark (a complete
  verdict with `t7_pass` or `preflight_pass` false); exit 2 is still a
  refusal without a verdict. The sheet reads both the same as before:
  T6 unrun, no window.
- **145's `T7alone`:** after `gbudget T7early` prints STOP with `"then":
  "T7alone"`, run the "Phase-10 T7alone path" block (not block 8): its
  first line is `gbudget T7alone`. `p10-dryrun.py` does not exercise that
  block (it runs only `Phase-10 block N` blocks); the fill checked its
  lines by hand against `Run-sheet-passes.md` and `guard-budget.py`
  (README).
- **Every `eagain-exit` line is a finding** (op, site, number), also when
  the step passed. `-internal` sites (retried fault, mount bootstrap and
  executor steps) may print in a healthy run: record them, do not stop
  for them, do not waive them. Each site is rate-limited to 10 lines per
  5 s, so a count is a lower bound. zq3-r38 and zq3-r39 printed none in
  their whole boots.
- **A block grep that prints `no-hfs-block` also prints it if the remote
  `dmesg` itself failed** (r38 review N9). Phase 11 step 4b's cross-check
  (the saved `dmesg` is not empty and starts at `[    0.000000]`) is the
  only cover; if the ring wrapped, say "unknown", not "clean".
- **D1 (T7's tool timeout):** the T7 `pod_fixture.py run` line's tool
  timeout is **570 to 750 s, never more** (045). T7 is charged 765 s; a
  longer wait after a `T7early` GO at + 2004 s would put `gbudget T6late`
  past its latest start (+ 2840 s) and cost T6.
- **T6's tool timeout:** exactly 460 s, never more (045; Guest-lock-probe,
  "Run sheet lines").
- **T7 after v35 (R38-1, R38-2):** Phase 3's preflight must show both
  containers (`podman` in `rh-pod-preflight.json` is `{w0, w1}`) and
  `preflight_pass` true; a refusal of w1's join there stops the run
  before `stop-rocky`. In T7, a `sit0 not accepted: …` failure names its
  reason: a T7 finding, never a kernel or network change. The "T6 after
  T7" block records the verdict's `IPV6_SIT` value and `accepted_links`.
- **D3 (podman/crun stderr stays on Rocky):** `t7-pod.json` holds only
  the failures list. The stderr is in
  `/var/tmp/hfs-zq3-zq3-r40/pod/evidence/{w0,w1}.stderr` and
  `verdict.json`: read it read-only after Phase 12, on stock Rocky;
  never improvise a line in the window.
- **D4 (after `t7_pass` True):** also run `jf $E/t7-pod.json cleanup`.
  `t7_pass` is set before the cleanup: True together with a
  `cleanup.error` means the containers or the payload were not removed,
  a finding. T6 may still run.
- **D5 (a T7 run line ended by tool timeout or interruption, or a failed
  T7 that left w0):** it may leave `pod_fixture.py` and its containers
  running (workload deadline 390 s). **The "T9 precondition" block checks
  it** (no T7 container running, one bounded wait of at most 8 × 30 s,
  never a kill, `podman rm -f` or unmount) and block 9 arms only behind
  `t9-quiesced`.
- **D6 (T11):** record the errnos and report T11 on its basis (w25/035:
  "K04 (host-exchange, weaker)" only with `k04_basis` `host-exchange`
  and `k04_refusal_observed` true; K04 observed with `data-probe`;
  `k04_basis` null with `unproven`, `other` or `vacuous` is "T11 not
  observed"). The guest block capture (`t11-guest-blocks.txt`) is the
  w25 flag's input and runs after `host_snapshot.py --label after`:
  Phase 10, T11.
- **Timing of a failure (R37-1; r38 review N1):** a gap between a recall
  and a guest errno is read only from a token-safe tool
  (`p10-admission.py`, `transport.json`); otherwise it is recorded as
  unknown. Never open a ctrl-run `stdout.log` for it; where older prose
  below names "the case's `stdout.log`" as the source of an errno or of
  `monotonic_ns`, read it as "through `p10-admission.py`".
  `transport.json`'s `last_failure.wall_ns` comes after the fd cleanup
  (8.4 s after the error in zq3-r37), so it is not the error time.
- **Rocky:** normal stop and start only; after the run `check --expect
  stock` and grub default 741.35.1. Nothing goes to Rocky's `/home` (97 %
  full at the facts; this run stages under `/root` and `/var/tmp` on `/`,
  which had 46.6 GB free).
- **The zq3-r36 fill review's R1-R8, as they still apply:**
  - R1: Phase 3's `PM` is expected to be `f1f26bd3…` (83 entries,
    predicted from zq3-r39's measured `4591e6a2…` with 045's workload);
    anything else: stop before the `build` line and explain it against
    zq3-r39's entries (Rocky still runs then, so the stop is clean);
  - R2: Phase-1a block 2 is for stop paths only (in a passing run Phase
    4 block 2 would refuse "fdescfs module present"); judge by the final
    `kldstat`, since `| tee` hides `kldload`'s exit status;
  - R3: a `p1ok` without GO on the second unload, after the first unload
    ran, is also a Phase-1a block 2 path, then Phase 12 block 3;
  - R4: Phase 9 must print `pass p9-virt-use-nfs` before T1;
  - R5: an `rh-selinux.json` verdict of `unavailable` is expected
    (`seinfo` is not installed);
  - R6: the hfs m0 bind mount in a container and the `/etc/mtab` link's
    label on m0's 9p under enforcing SELinux ran in zq3-r39's T7 (which
    failed only on its audit bound);
  - R7: a failed post-release OBSERVE keeps `RT`; read every `gbudget`
    verdict, including `then` on a `T7early`, `T7alone` or `T6late`
    STOP; a second Phase 1 uses the `-2` names;
  - R8: the run-day comparison (README, step 3) must give rc 0 before
    Phase 0b, and Phase 5 must pass by 21:25Z; any Rocky restart or f3
    reboot means a new fill.
- **New for zq3-r40 (145's gate, met):** 145 passed its review round 2
  and is merged (`main` `8eca67b0`); this fill is pinned to that merge,
  and the gate is this fill's review.

## Phase 0: local preparation (B, done; rerun about 5 min)

Done on 2026-12-16 by the fill (the zq3-r35 to zq3-r39 fills' method):
- `hfs-runtime-prep` and the signer: **reused from the zq3-r39 fill**
  (built at `1a9c605b`, the r39 daemon's own source, with go1.27.4; two
  builds equal; byte copies, `vcs.revision` `1a9c605b`, `modified`
  false). `git diff 1a9c605b 8eca67b0` is empty over `*.go`, `go.mod`
  and `go.sum`, so a build at the pin commit would be the same Go tree
  (see the [README](README.md));
- the bundle (the committed spec, renamed to zq3-r40, whose exporter pin
  is the br4 exporter `4be8a0b9…`; `ControlTickets` 24; **`LiveFamilies`
  92: live family mode, tx4**; **new sessions and a new volume ID**,
  lv4);
- the argv record (from the 2026-12-16 18:09Z launch facts, new UEFI vars
  after zq3-r39's Phase 12, exporter `4be8a0b9…`);
- the kernel plan (r39 candidate `9cd7f951…`: kernel `04b09fb2…`,
  bzImage `067fae10…`, the r38 kernel reused; stock default
  `741.35.1.el9_9`; refilled by `rocky_kernel.py` at `8eca67b0` from the
  reflink copy of the r39 package; only `run_id` differs from the
  zq3-r39 plan; the r38, r35 and r32 manifests refuse);
- the templates, derived from zq3-r39's (T5 still deferred, r9 reason;
  be4 request `seconds` 240, plan `seconds` 255; **the T6 lock-probe
  request's budgets 400/150 (045)**, T8's 240/150; **`fd_attr` on in the
  batch template and the bootstrap plan**; the workstation ssh
  `d4c70b09…`; the e94 pod template `/2` with the runtime pins equal to
  zq3-r39's (podman `8ff437b3…`, `podman-6:5.8.5-6.el9_9.x86_64` from
  dnf #81; crun, conmon and seccomp.json) and the new `pod_fixture.py`
  pin `56a76ffa…` (z35 and 045); the batch template's `probe_sha256` is
  e25's `guest.py` `bdfd9ffe…`, unchanged) and the filled bootstrap plan
  (F1);
- the staging trees and tarballs (the daemon `597d6ad7…`, the window
  artifacts, by4's `installed.py` `a9854c20…`, `rocky_kernel.py`,
  kernel plan, argv record, volume-init and runtime config; **the r38
  bzImage, System.map, config and modules** (reused bytes), the br4
  exporter, `argv.py` and `fdescfs-window.py`, unchanged; 045's
  `guest-lock-probe.py` `07dcf759…`, z35's and 045's `pod_fixture.py`
  `56a76ffa…` and 045's `pod_workload.py` `9415de7d…` (the staged
  sources that moved since zq3-r39) and 025's `host_snapshot.py`);
- the signing watcher `bin/sign_watch.py`, which refuses `sign-enroll`
  unless the proposal's `Bounds` end with `"LiveFamilies": 92` (tx4: the
  run stops rather than run legacy);
- the window pins (the committed pins at `8eca67b0`, unchanged since
  `3a1d23e1`: y35's r39 window artifacts from `1a9c605b`, renamed; the
  r38 and r35 artifacts refuse);
- `sh/guard-budget.py`, a byte copy of 145's `tools/lab/guard-budget.py`
  `88336df7…` (`T7early` → `T7alone` → `T6late`);
- the init helper (zq3-r1's reproduced `8c02b98f…`).

Local tests passed at `8eca67b0` (see [README](README.md#checks)), among
them the retained9p unit tests, `test_guard_budget.py`,
`test_p10_dryrun.py` and the fill's own `p10-dryrun.py run`.
**Run day:** the fill's facts are of 2026-12-16 18:09Z. On 2026-12-16
itself (Phase 5 by 21:25 UTC) no nightly dnf run lies between them and
the run; on a later day at least one does (header, "Run timing"). This
block runs **twice** in the header's order: as step 2, once that day's
dnf run has stamped (00:55 EET), and as step 5, after any update or new
fill and its review. The run (with a new Phase 1) follows the second one.
The header lists what a difference means:

```bash
# ==== BEGIN Phase-0 block 1 (run each line on its own) ====
cd $S/tools/lab/directlaunch && python3 -I -B argv.py verify --record $D/argv/bhyve-argv.json \
  --record-sha256 254f9ba3fdfaead8e956b6ec9be268497af7873ce621c73f6207ed092362855a --runtime-config $D/bundle/runtime-config.json; echo rc=$?   # D-1: rc=0 required
$D/bin/hfs-runtime-prep check-argv --bundle $D/bundle --record $D/argv/bhyve-argv.json \
  --record-sha256 254f9ba3fdfaead8e956b6ec9be268497af7873ce621c73f6207ed092362855a
python3 -I -B $S/tools/lab/retained9p/bootstrap.py check --plan $D/bootstrap/bootstrap-plan.json \
  --plan-sha256 13ec0bdb8e735ea4901efa00bf90174155c9255fdbc843e6c19d6aef47ac2f08
$S/tools/lab/check-retained9p.sh check --plan $D/controller/batch-plan.SYNTHETIC-shapecheck.json   # cases_planned: the four, deferred: mapped-pressure
sha256sum /usr/bin/ssh                                   # d4c70b09… (Fedora 45; the batch template and the bootstrap plan pin it)
hpin && okpin && sha256sum -c <<'EOF'
0a9c52b18304d3044edc72164c70a7708c00c48ededc849022e34986a0cc3efa  /home/paul/tmp/claude/hfs-xz3-20261216-r40/zq3-r40-fill/stage/f3-stage.tar
d40d390ca6bbf2498d83f8c67856321843da9a09719afa1ba26b7b26cf9a402e  /home/paul/tmp/claude/hfs-xz3-20261216-r40/zq3-r40-fill/stage/rocky-stage.tar
5c27b24ac0edb75ea36c64b3891697183c3a19c403c904763710208aa00e4912  /home/paul/tmp/claude/hfs-xz3-20261216-r40/zq3-r40-fill/kernel/rocky-kernel-plan.json
ad7e4ffbd3e225878d314268e058023e668ed7bea16bde31edc8ab5e9666ef03  /home/paul/tmp/claude/hfs-xz3-20261216-r40/zq3-r40-fill/controller/batch-plan.TEMPLATE.json
53b7675eaac5d72013a3ee56fbe118f41c542ab8ac4c5bab21eec7a2a7a415ad  /home/paul/tmp/claude/hfs-xz3-20261216-r40/zq3-r40-fill/fdescfs-pins/pins.json
51681cb0ee82987df7091bdd4e948f3384f8e1ae6118c6b7f50d08a16827e473  /home/paul/tmp/claude/hfs-xz3-20261216-r40/zq3-r40-fill/session.sh
4a3141d664c9dc8f11733562825e5e637ebd0712930eef86238f55a14f80d38e  /home/paul/tmp/claude/hfs-xz3-20261216-r40/zq3-r40-fill/facts/f3-p4-python-libs-20261216T180937Z.sha256
eba8b9d8cf15643fa68a39f279013edd963778eb79b8689bccf03dbd58150f88  /home/paul/tmp/claude/hfs-xz3-20261216-r40/zq3-r40-fill/snapshot/tools/lab/guest-tick-rate.sh
3f847f3ee8381e0ad628ade9b1ebdd3bfdfc9cec3cd77318505f1b4aec4b8663  /home/paul/tmp/claude/hfs-xz3-20261216-r40/zq3-r40-fill/snapshot/tools/lab/fill-helper-pins.py
bdf7f0c132a420423829eec16ad0d28b985a5e19ee041b34827292ee4e8d24ac  /home/paul/tmp/claude/hfs-xz3-20261216-r40/zq3-r40-fill/snapshot/tools/lab/rocky-iormesh-check.sh
a19bd9ec35edeb5ad8787ce3b2394c1d3770bb030b99bcddc8a1e0be4738325b  /home/paul/tmp/claude/hfs-xz3-20261216-r40/zq3-r40-fill/snapshot/tools/lab/fdescfs-window.py
6d979a9c26c98442f4b4c7ad23761ab9d4c03c32500e9360a96166d8993c194a  /home/paul/tmp/claude/hfs-xz3-20261216-r40/zq3-r40-fill/snapshot/tools/lab/retained9p/controller.py
3c59df08d2f0a359917a30e81a6da31bf04992b826f3e94bfd36e9da3e2240cb  /home/paul/tmp/claude/hfs-xz3-20261216-r40/zq3-r40-fill/snapshot/tools/lab/p10-dryrun.py
31421d12d7c1f21783738ec4d4348f1b025ab1faf3a21af6f36b4c97f0a61c46  /home/paul/tmp/claude/hfs-xz3-20261216-r40/zq3-r40-fill/snapshot/tools/lab/retained9p/correlate.py
c9144edea14c51e2bf3b6276f948f6b2f35428cb86cc23706d197d757aff34b9  /home/paul/tmp/claude/hfs-xz3-20261216-r40/zq3-r40-fill/snapshot/tools/lab/retained9p/rehearsal.py
EOF
python3 -I -B $S/tools/lab/f3-csh-lint.py $D/run-sheet.md $D/session.sh; echo rc=$?   # cu4: rc=0 and no finding line required; anything else: stop, a reviewed update
hpin && python3 -I -B $S/tools/lab/fill-helper-pins.py check $D; echo rc=$?   # 0y4 (R30-1): rc=0 and no finding line required; a finding: stop, no GO; the fill is fixed and reviewed again
hpin && python3 -I -B $S/tools/lab/fill-helper-pins.py requests $D $D/controller/batch-plan.SYNTHETIC-shapecheck.json; echo rc=$?   # the helper's own dry run: rc=0 and "pass": true with the three request names required; a refusal here is the one Phase 8 would print
jq -e '.Views.LiveFamilies == 92' $D/bundle/runtime-config.json; echo rc=$?   # tx4: live family mode; "true" and rc=0 required; anything else: stop, no GO (the run never runs legacy)
hpin && python3 -I -B $S/tools/lab/p10-dryrun.py run $D > $E/p0-p10-dryrun.json; echo rc=$?   # 625 (PM-5): rc=0 required; rc=1 (findings) or rc=2 (cannot set up): stop, no GO; the fill is fixed and reviewed again
jq -c '{pass, run_id, lines, findings, scratch}' $E/p0-p10-dryrun.json   # "pass":true, "findings":[] and the sheet's post-T4 line count (the fill's run: README) required
cd $D
# ==== END Phase-0 block 1 ====
```

**The two helper-pin lines (0y4, R30-1)** are verbatim from
[Run-sheet passes](../../Run-sheet-passes.md#helper-pins-before-the-window-0y4-r30-1)
and run behind `hpin`, so a helper that differs from its pin is never read
or run. `check` compares every digest that a helper under `$D/sh` carries
with this fill's own files and `pins.json`, the helpers with `hpin`'s
list, and the helper count in this sheet with the number of helpers.
`requests` runs `sh/p10-requests.py` itself on the synthetic batch plan,
in a scratch directory that it removes: the dry run of Phase 8 block 4's
last line. **Both must print `rc=0`**; `requests` must also print
`"pass": true` and the three request names (`lock-m0.json`,
`lock-m1-t8.json`, `pod-request.json`). Phase 0 has no pass yet, so these
lines stop by being read: **on any other `rc` or a finding line there is
no GO; the fill is fixed and reviewed again.** They contact nothing. What
they do not cover is in the doc: facts that a helper carries in another
form than a 64-hex digest (Rocky's PID and start time, the dnf
transaction, f3's boot time), which the fill's own tests cover (README).

**The Phase 10 dry run (625, PM-5)** is verbatim from
[Run-sheet passes](../../Run-sheet-passes.md#phase-10-dry-run-past-t4-625-r35-pre-mortem-pm-5):
`p10-dryrun.py run $D` runs every Phase 10 line from the first block with
`gbudget T7early` (t25's T7-early order; the tool also accepts the table
order's `gbudget T6`) to the end of Phase 10 on a scratch copy of this fill, with
a stand-in for every host (it writes nothing in `$D` and contacts
nothing). It stops by being read, like the 0y4 lines: **`rc=0`,
`"pass": true` and `"findings": []` are required; anything else: the
run does not start, the fill is fixed and reviewed again.** A failed dry
run keeps its scratch directory (named in the report) for inspection.
It cannot show the real daemon's replies, timing, Rocky's podman or
SELinux: those belong to the 025 legs (Phases 1, 3 and 4).

**iormesh in Rocky.** Another of Paul's agent sessions runs root test
series inside the Rocky guest, one at a time, staged under
`/opt/iormesh-<task>`; a series loads eBPF programs and creates network
namespaces and removes them afterwards. Phase 5 stops Rocky, which would
kill a series in the middle. So, each time this block runs:

```bash
# ==== BEGIN Phase-0 block 2 (run each line on its own) ====
hpin && rocky 'bash -s' < $S/tools/lab/rocky-iormesh-check.sh | tee $D/p0-iormesh-$(date -u +%Y%m%dT%H%M%SZ).txt; echo rc=${PIPESTATUS[0]}   # read-only; rc=0 and a last line "iormesh-check: clean" required; rc=1: a FINDING line names it, do not go on to GO (Phase 0) or select (Phase 5): report and coordinate; any other rc: Rocky gave no answer, not checked
# ==== END Phase-0 block 2 ====
```

- **The line is verbatim from
  [Run-sheet passes](../../Run-sheet-passes.md#the-iormesh-check-0y4-fill-review).**
  The script (`bdf7f0c1…`, pinned in block 1's list) comes from the
  tools snapshot and is sent on stdin; it only lists, and its output is
  saved outside `$E` (not a Phase 1 record).
- **Expect `rc=0` and the last line `iormesh-check: clean`.** At the
  facts (`facts/rocky-iormesh-check-20261216T180937Z.txt`; zq3-r31's
  fill and run ran it four times, each clean): `no-iormesh-directory`,
  `no-iormesh-process`, `no-process-in-an-iormesh-directory (142
  processes read at the facts)`, `named=0 run-netns-entries=0`, one `other-netns`
  line (PID 766, `net:[4026532197]`, at the 2026-12-16 18:09Z facts; 772
  at the zq3-r39 fill's, so the PID moves between Rocky boots and only the
  line's presence is expected; recorded and not judged: a systemd unit
  with its own network namespace), and 15 eBPF programs, all systemd's (5 each of
  `sd_devices`, `sd_fw_egress`, `sd_fw_ingress`). **Read the whole
  output, not only the last line.**
- **`rc=1`:** each `FINDING:` line names what was found (a process with
  `iormesh` in its command line, a process whose `cwd` or `exe` is below
  `/opt/iormesh-*` or `/run/iormesh`, a named network namespace, an eBPF
  program that is not systemd's, or a listing that failed and so was not
  checked). An iormesh series may be running. Do not start the run
  (or, in Phase 5, `select`): report it and wait for the orchestrator.
- **Any other `rc`:** Rocky gave no answer, so nothing was checked. Do
  not go on; run the line again only after `rocky true` answers.
- An `/opt/iormesh-*` directory with no process in it is recorded and is
  no finding.
- **In every case the orchestrator agrees the window with the iormesh
  session before the run starts** (the Rocky stop time, about 90
  minutes, and that Rocky comes back on its stock kernel with a new boot),
  and tells it when Phase 12 has passed. Record both messages in the run
  log. Phase 5 repeats the line right before `select` (block 5).
- **Never read, write or remove anything under `/opt/iormesh-*`**, never
  stop an iormesh process, unload its eBPF programs or delete its
  namespaces. The check line is all this sheet does there.

The tools snapshot `$S` is the pin commit `8eca67b0` (`main` after z35,
045 and 145's merge; 145's reviewed head `9f522ffb` has the same
`tools/` and `docs/lab` bytes; the snapshot differs from it only in
`docs/Progress-report.md`); no refresh is planned. Since the zq3-r39
pin `3a1d23e1` these tools moved: `retained9p/pod_fixture.py` (z35's
audit read, 045's `RUN_SECONDS` 465 and workload pin; `56a76ffa…`),
`retained9p/pod_workload.py` (045: deadline 390 s; `9415de7d…`),
`guest-lock-probe.py` (045: overall maximum 400 s; `07dcf759…`),
`retained9p/rehearsal.py` (045: 480 s hold), `guard-budget.py` (045's
charges, 145's `T7early`/`T7alone`/`T6late`), `p10-dryrun.py` (145's
finding text only), their tests and READMEs (and
`test_build_fdescfs_window_artifacts.py`, a test only). It holds 0y4's
`fill-helper-pins.py` and `rocky-iormesh-check.sh`, 3y4/4y4's
`fdescfs-window.py`, 225's `retained9p/controller.py` (`6d979a9c…`),
625's `p10-dryrun.py` (`3c59df08…`; it was `45950bd0…` at the zq3-r39
pin, w25 and 035's form) and 025's `retained9p/rehearsal.py`
(`c9144ede…`; `9760b7ce…` at the zq3-r39 pin) (all six in this block's
list, with x35's `retained9p/correlate.py` `31421d12…`, unchanged), fv4's
`tools/lab/guest-tick-rate.sh` (`eba8b9d8cf15643fa68a39f279013edd963778eb79b8689bccf03dbd58150f88`,
which this block's list checks), 145's `guard-budget.py` (`88336df7…`,
copied byte for byte to `sh/guard-budget.py`, pinned by `hpin`) and cu4's
`f3-csh-lint.py`. If main moves before the run, `git diff --stat
8eca67b0 $FINAL -- tools/ internal/controlledruntime/probe
docs/lab/f3-host-known_hosts docs/lab/rocky-known_hosts
docs/lab/zq3-fdescfs-window` must be empty (or touch only tests and
docs); otherwise the changed pins make this a plan revision. If a fill
step is interrupted, a leftover `NEW.next` file makes reruns refuse with
"File exists": inspect it, then remove it by hand before retrying.

**Operator key (before Phase 8):** Paul has a standing approval for the
key copy. The orchestrator copies it only after this fill's review has
passed, and only `sign_watch.py` uses it. It goes to
`/home/paul/tmp/claude/hfs-xz3-20261216-r40/zq3-r40-fill/operator/operator-signing-key` (the
empty `0700` directory exists): a copy (one link), owned by `paul`, mode
`0600`, unencrypted Ed25519 PKCS#8 PEM or a 64-hex seed without newline,
matching public key `2f6d909c…`. The bundle's request template records
exactly this path; nothing in the fill reads it. A different path means
regenerating the bundle (new sessions, new argv record). **Whoever placed
the copy removes it after the run** (Phase 12 block 3, as zq3-r33 and
zq3-r34 did), **and on every stop path after the copy**
("Operator key copy on every stop path", Recovery).

**No per-run GO for zq3-r40.** Paul's standing approval of 2026-12-13
(AGENTS.md: "you never ever need my GOs and approvals to start on the
tasks") covers the run once this fill's review has passed. The
orchestrator records the review verdict and the decision to run on zq3.
Nothing below this point runs before the review has passed, and the run
starts only after Phase 0 has run again (step 5 of the header's order).

**RUN DECISION (replaces "PAUL: final GO")** (step 6 of the header's
order, after the second Phase 0 and before Phase 0b and the new Phase 1)
on this sheet and [pins](pins.json) (A1-A8, including the Phase 1a
unload, Phase 0b (skip if swap is at 0 used, which the facts make the
expected path; otherwise one cycle) and T7 (A8); T5 is deferred; N1: the
run starts and ends before Rocky's next nightly upgrade). **Paul's earlier
answers that stand (not reopened by this fill):**
- **(a) the rule for a pinned helper that refuses inside the window**
  (rules): **yes**, as for zq3-r31, zq3-r33 and zq3-r34;
- **(b) GO condition 3, the memory rule** (Phase 5 step 1c): **yes**: a
  Phase 5 re-estimate that is short of the bar does not stop the run,
  after the Phase 0b swap cycle and after its skip alike; Phase 6 stays
  the hard gate;
- **(c) live family mode** (tx4, LiveFamilies 92): **yes**, as in
  zq3-r33 and zq3-r34. The watcher refuses to sign an enrollment without
  the bound, and Phase 8 checks the proposal and the signed enrollment,
  so the run stops rather than run legacy;
- **(d)** zq3-r34's "the r32 candidate reused as built" **does not
  apply**: zq3-r40 runs the r39 rebuild `9cd7f951…` again, as zq3-r39
  did (daemon `597d6ad7…`, kernel `04b09fb2…`, exporter `4be8a0b9…`),
  which this fill pins;
- **(e)** a fresh reviewer reviews this fill (z15's resume is not taken,
  run plan R36-1: the run starts at T1);
- **(f) 145's gate (met):** 145 passed its review round 2 and is merged
  (`main` `8eca67b0`); this fill is pinned to that merge (y35's gate for
  the candidate was cleared before zq3-r39).

A difference at step 7 still stops the run.

The other conditions are zq3-r31's: run-day steps 1 to 5 first and any
difference stops; Checklists A and B; block 8 rules out block 9; no extra
Rocky reboot, no freeing memory, no lower limits, and one Phase 0b cycle
at most. Paul delegated both signatures (A7) to Claude through the
watcher in Phase 8. **The run does not cover** another Rocky reboot
beyond this sheet's own stop, start and U3 steps, freeing memory to pass
the Phase 1/4 memory check, or lowering any limit. Phase 5 step 1b's
reviewed drain (and its one Phase 6 repeat) stays allowed as its own
step, for the Phase 6 bar only.

## Phase 0b: skip at 0 used, otherwise cycle f3's swap once (A, Paul's decision of 2026-12-05; about 2 min)

**f3 swap was 0 KiB used at the 2026-12-16 18:09Z facts** (and at 2026-12-14 16:04Z)
(`/dev/ada0p3`, 2,097,152 KiB; 0 since zq3-r30's Phase 0b cycle, and
zq3-r31's and zq3-r33's to zq3-r39's Phase 0b took the skip), and Phase
1 stops on any swap in use. Paul decided (2026-12-05, via the coordinator)
that a run cycles swap once, as zq3-r19's Phase 0b did. **So the skip is
the expected path in this run.** If swap is in use on the run day, the
block takes its cycle, which ran to its end in zq3-r30 (about 1 s, rc 0,
swap 0 afterwards; zq3-r29's attempt 2 had broken on the old inline
line, R29-2). The block **skips the cycle
when the pre-check reading shows at least one device and 0 KiB used**
(Paul's rule was one cycle, no retry) and runs it exactly once only if
swap is in use. **It is class A:
it runs only inside the run window, after this fill's review has passed,
right before Phase 1** (step 7 of the header's order). Before that
nothing here runs. Each line on its own:

```bash
# ==== BEGIN Phase-0b block 1 (run each line on its own) ====
hpin
p1begin   # an attempt for this block's passes only; Phase 1 starts its own; p1-attempt-started required
f3 'doas -n vm list; echo == vmm; doas -n ls /dev/vmm; swapinfo -k; sysctl -i -e hw.pagesize vm.stats.vm.v_free_count vm.stats.vm.v_inactive_count kstat.zfs.misc.arcstats.size kstat.zfs.misc.arcstats.c_min' > $E/p0b-pre.txt; echo rc=$?   # rc=0 required
hpin && python3 -I -B $D/sh/p0b-swap.py pre $E/p0b-pre.txt 19070 | tee $E/p0b-pre.json; echo rc=${PIPESTATUS[0]}   # hpin first: a changed helper never runs; rc=0 and "pass": true required; 3 or 2: STOP, nothing changed
pgrant p0b-pre fields $E/p0b-pre.json pass=true
pneed p0b-pre && sp check "$E" fields $E/p0b-pre.json skip=true && pgrant p0b-skip fields $E/p0b-pre.json pass=true skip=true swap_used_kib=0   # the skip: "pass p0b-skip" means a device and 0 KiB used; skip the cycle and its rc line. "... skip is not true" here means swap is in use: run the cycle line
hpin && pneed p0b-pre && sp check "$E" fields $E/p0b-pre.json cycle=true && sp once "$E" swap-cycle && rcsave p0b-swap f3 doas -n sh -s < $D/sh/p0b-cycle.sh   # A, only if swap is in use ("... cycle is not true" after a skip: nothing ran); R29-2: tcsh only sees "doas -n sh -s", sh runs the hpin-pinned script (swapoff -a, then always swapon -a, stderr kept); tool timeout >= 600 s; rc=0 and the last line "p0b-cycle: swapoff=0 swapon=0" required; anything else: STOP (no retry: the once marker refuses a second run)
pgrant p0b-swap-rc rc $E/p0b-swap.rc   # after the cycle only
f3 'swapinfo -k' > $E/p0b-post.txt; echo rc=$?   # both paths: a fresh table for the record
python3 -I -B $D/sh/p0b-swap.py post $E/p0b-post.txt | tee $E/p0b-post.json; echo rc=${PIPESTATUS[0]}   # rc=0: at least one swap device, every row Used 0
pgrant p0b-post fields $E/p0b-post.json pass=true
# ==== END Phase-0b block 1 ====
```

- **Pre-check (`sh/p0b-swap.py pre`, hpin-pinned and run only behind
  `hpin`):** `rocky` is `Running (19070)` and every other VM `Stopped`
  (iom1-3 and the hfs-test guests included); `/dev/vmm` holds exactly
  `rocky`; the `swapinfo -k` table parses, with at least one device; the
  memory reading parses with `mem-floor.py`'s strict rule; and **free
  pages alone** cover the swap in use **plus 1 GiB** (the native guard's
  hard free floor), so paging it back in never squeezes Rocky. Neither
  inactive pages nor the ZFS ARC count here: au4 keeps the 1 GiB floor
  ARC-free (review round 1). At the facts: 8.95 GB free against
  0 KiB + 1 GiB = 1.07 GB. It also reports `swap_devices` and two
  exclusive decisions: `"skip": true` (pass, at least one device, 0 KiB
  used) or `"cycle": true` (pass, swap in use). A failed pre-check is
  neither, so nothing below runs.
- **The skip (zq3-r29 fill3 review round 1, option (i)):** at 0 KiB used with a
  device, `pgrant p0b-skip` records the skip as a pass on this attempt's
  reading (`pass=true skip=true swap_used_kib=0`) and the cycle line
  refuses (`cycle` is not true): no swapoff, no swapon, no once marker. A
  reading with swap in use, or without a device, never yields the skip.
- **The cycle (R29-2 fix)** runs only if swap is in use, behind `hpin`,
  `pneed p0b-pre`, the reading's `"cycle": true` and the once marker
  `once-swap-cycle`, through `rcsave`, exactly once. f3's login shell is
  tcsh, and zq3-r29's attempt 2 lost swap to an inline `2>&1` (tcsh read
  it as the argument `2` plus `>& 1`). So the only string tcsh now parses
  is `doas -n sh -s`; `sh` reads the hpin-pinned `sh/p0b-cycle.sh` on
  stdin. The script runs `swapoff -a`, then **always** `swapon -a`, also
  after a failed or partial swapoff, because swap must never be left
  off. It sends stderr to stdout, so `rcsave` keeps both in
  `p0b-swap.txt`. Its last line is `p0b-cycle: swapoff=N swapon=M`, and it
  exits 0 only if both are 0 (`p0b-swap.rc`).
- **If swapoff fails, STOP:** no retry, nothing forced; record the output
  and ask Paul. swapon has already run once, so f3 keeps its swap devices.
  **After any failed cycle, first take and read `p0b-post.txt`** (the
  post lines below): does it list a device, and is every row at 0 used?
  Report that reading with the stop. **If swapon failed** (`swapon` not 0
  in that line, or `p0b-post.txt` without a device), f3 may have no swap:
  STOP and ask Paul to approve `f3 'doas -n swapon -a'` as the follow-up,
  so f3 is not left without swap. If swapoff failed with EBUSY (the device
  stayed in use), the device was never removed and that swapon will also
  fail, harmlessly ("already in use"); `p0b-post.txt` then shows the
  device. Nothing in this sheet runs it on its own. **The operator key
  copy exists by now (placed after the GO): every Phase 0b STOP ends
  with Phase 12 block 3** (the key copy removal, Recovery: "Operator key
  copy on every stop path").
- **Post-check:** `p0b-swap.rc` is exactly `0` (`p0b-swap-rc`), and
  `swapinfo -k` lists at least one device, every row with Used 0
  (`p0b-post`). Anything else: STOP before Phase 1, then Phase 12 block
  3 (the key copy removal).
- **The STOP is executable (review round 1):** Phase 1a's `p1ok` runs
  `p0b-swap.py done "$E"`, which passes on either path. **The cycle:**
  the once marker, `p0b-pre.json` `"pass": true` and `"cycle": true`,
  `p0b-swap.rc` exactly `0`, `p0b-swap.txt` ending with
  `p0b-cycle: swapoff=0 swapon=0` (R29-2), and a `p0b-post.txt` written
  after it with a device and no swap used. **The skip:** no once
  marker; `pass-p0b-pre` and `pass-p0b-skip` from the same attempt, both
  on the current `p0b-pre.json` (its sha256), the skip granted after the
  pre pass with `pass=true skip=true swap_used_kib=0`; and that reading
  itself shows at least one device and 0 KiB used. A skip from an earlier
  attempt (the pre-check ran and was granted again since), a rewritten
  reading, swap in use or no device all refuse. A failed swapoff, a failed
  swapon, a failed post check or a Phase 0b that neither cycled nor
  skipped all refuse Phase 1a,
  so nothing is staged and Rocky keeps running. `p1ok` also needs Phase
  1's own `p1-vms` pass on a fresh `vm list; swapinfo -k` (`sheet-pass.py`
  refuses a table without a device, and so do Phase 5's `vms`
  and Phase 6's `idle`).
- **Side effect of a cycle (zq3-r18, zq3-r19, zq3-r30):** the paged-in
  memory lands in laundry, which Phase 5's `active_based` estimate does
  not count, so it may read short (zq3-r30: short by 0.47 GB after the
  drain, Phase 6 passed by 0.41 GB). The UMA drain (step 1b) and the
  Phase 6 bar decide; Phase 5 step 1c says what a short re-estimate
  means.

- **Evidence directory (the R29-2 rule, kept).** This run has a new
  run ID and a new fill, so `E=$D/evidence` is a fresh directory, and the
  once marker and the `rcsave` names are new in it. **If an attempt of
  this run stops after Phase 0b's cycle and a fill revision must repeat
  Phase 0b:** the old directory stays as evidence (never delete, move or
  reuse its files), and the revision's `session.sh` takes a new one
  (`evidence-fill2`, …). That is allowed only while the old one holds no
  once marker other than `once-swap-cycle` and no state past Phase 0b (no
  Phase 1 pass, nothing staged). It never bypasses another once-guard.

Phase 1 then starts a new attempt (`p1begin`), so these passes are not
reused there. **Phase 1's zero-swap rule is unchanged**: its `swapinfo`
line must show 0 used, or the run stops before Phase 1a. Phase 6 still
requires swap unused, because `runtime-guard.py` admits no swap use.

## Phase 1: re-verify the Phase 1 facts (B, about 5 min)

The refreshed 2026-12-16 18:09Z facts ([facts/](facts/), `20261216T180937Z`) are the baseline
unless a reviewed new fill replaced them. This is step 7 of the header's
order: a **new** Phase 1 after the fill's review passed, never the comparison facts of
step 3. Every check below compares against the fill's facts. Phase 1a
follows straight away:

```bash
# ==== BEGIN Phase-1 block 1 (run each line on its own) ====
hpin
p1begin   # a new Phase 1 attempt: removes the old attempt and both memory passes; p1-attempt-started required, anything else: stop
f3 doas -n /usr/local/bin/python3.12 -I -B - facts < $S/tools/lab/directlaunch/host.py > $E/p1-launch-facts.json
python3 -I -c 'import json,sys; d=json.load(open(sys.argv[1])); f=d["files"]; print([f[p]["sha256"] for p in ("/zroot/bhyve/rocky/rocky.conf", "/usr/local/lib/vm-bhyve/vm-run", "/usr/local/share/uefi-firmware/BHYVE_UEFI.fd", "/zroot/bhyve/rocky/uefi-vars.fd")], f["/usr/local/share/uefi-firmware/BHYVE_UEFI.fd"]["link"], d["bridge_members"], d["vmm"], d["interfaces"])' $E/p1-launch-facts.json
f3 sh -s < $D/sh/p1-f3.sh > $E/p1-f3.txt
f3 'doas -n vm list; swapinfo -k' > $E/p1-vms-swap.txt; echo rc=$?   # review round 1: p1ok needs the next pass
pgrant p1-vms vms $E/p1-vms-swap.txt $RPID   # rocky Running (19070), every other VM Stopped, at least one swap device, each Used 0; no pass: STOP before Phase 1a
# 025 rehearsal, dispatch leg (Run-sheet passes, verbatim with this fill's pins; here before memgate so that p1ok's 900 s memory-pass age still holds at Phase 1a; Rocky running stock, the hfs-test guests stopped; tool timeout >= 900 s, 045; a shorter tool: the nohup form in the rules)
python3 -I -B $S/tools/lab/retained9p/rehearsal.py dispatch --template $D/controller/batch-plan.TEMPLATE.json --template-sha256 ad7e4ffbd3e225878d314268e058023e668ed7bea16bde31edc8ab5e9666ef03 --output $E/p1-rehearsal > $E/p1-rehearsal.json; echo rc=$?   # about 8.5 min (480 s hold; 045); tool timeout >= 900 s (worst case: guest leg 255 s + hold 480 + 15 s = 750 s); rc=0 and "verdict": "pass" required; rc 1 (fail) or 2 (refuse): stop, no window; read failed_checks and transport.json, never stdout.log
pgrant p1-rehearsal fields $E/p1-rehearsal.json verdict='"pass"' window_blocked=false   # r35 review R8: a second Phase 1 attempt runs this leg and grant with p1-rehearsal-2 in place of p1-rehearsal in all three names (--output, its .json, the grant's file), never the first names again
memgate p1 8   # the native guard's memory floors, at most 8 readings 30 s apart (520 s at most, tool timeout >= 600 s; never under a shorter outer timeout: a tool with a shorter limit uses the nohup form in the rules, zq3-r39 D-1); mem-ok required; mem-short or anything else: STOP, before Phase 1a
rocky 'date -u; timedatectl; cat /proc/sys/kernel/random/boot_id; uname -r; grubby --default-kernel; grub2-editenv - list; getenforce; sha256sum /root/.ssh/authorized_keys /usr/bin/python3.9; df -B1 /boot /; ls /boot | grep -c hfs-xz3; ls -d /etc/homelabfs /root/hfs-zq3-zq3-r40-* /var/tmp/hfs-zq3-zq3-r40 2>&1; ls -l /.autorelabel 2>&1; grep -E "^SELINUX(TYPE)?=" /etc/selinux/config' > $E/p1-rocky.txt
rocky 'echo "== stamp"; cat /var/lib/unattended-upgrade/last-daily; echo "== dnf-history"; dnf history list | head -n 3; echo "== timer"; systemctl list-timers --all --no-pager unattended-upgrade-rocky.timer | sed -n 2p' > $E/p1-upgrade.txt
python3 -I -B $D/sh/n1-gate.py phase1 $E/p1-upgrade.txt | tee $E/p1-upgrade.json; echo rc=${PIPESTATUS[0]}   # rc=0 required: stamp = today (Europe/Sofia), dnf_unchanged: true (newest #81); rc=3 (a new transaction) or rc=2: STOP, before Phase 1a
python3 -I -B $D/sh/n1-gate.py gate $E/p1-rocky.txt $E/p1-upgrade.txt $E/p1-upgrade.json | tee $E/p1-nightly-gate.txt; echo rc=${PIPESTATUS[0]}   # early go/no-go (review round 1): GO and rc=0 required; STOP stops here, before Phase 1a
rocky "sha256sum /usr/bin/podman /usr/bin/crun /usr/bin/conmon /usr/share/containers/seccomp.json; rpm -qf --qf '%{NEVRA}\n' -- /usr/bin/podman /usr/bin/crun" > $E/p1-pod-runtime.txt
python3 -I -c 'import json,sys; t=json.load(open(sys.argv[1])); w=open(sys.argv[2]).read().split(); h=dict(zip(w[1:8:2], w[0:8:2])); now=[h[p] for p in ("/usr/bin/podman", "/usr/bin/crun", "/usr/bin/conmon", "/usr/share/containers/seccomp.json")] + w[8:]; pin=[t["runtime_sha256"][n] for n in ("podman", "crun", "conmon", "seccomp")] + [t["runtime_nevra"][n] for n in ("podman", "crun")]; print("pod-runtime-unchanged:", now == pin)' $D/pod/pod-request.TEMPLATE.json $E/p1-pod-runtime.txt
# ==== END Phase-1 block 1 ====
```

Continue only if all of these hold:

- **f3:**
  - kern.boottime is `{ sec = 1796721150, usec = 836058 } Tue Dec  8
    11:12:30 2026` (f3 prints local time, UTC+2: 09:12:30 UTC; unchanged
    since zq3-r29's reboot);
  - Rocky's bhyve PID is `19070` with UTC lstart `Wed Dec 16 14:42:11 2026`;
  - freebsd/hfs-test0..2 **and every iormesh VM** (iom1, iom2, iom3 and
    the iormesh k3s test VM if `vm list` shows one) are Stopped and
    `/dev/vmm` = `rocky` (all Stopped at the fill's facts; the iormesh
    session messages before starting one). **If any iormesh VM runs, stop
    the run here**
    (nothing has changed yet) and coordinate with the iormesh session
    through Paul or the orchestrator: the window is scheduled while they are
    stopped. This sheet never stops or starts one;
  - swap: the `swapinfo` line shows **0 used** (18:09Z facts: 0 used;
    Phase 0b comes first: its skip at 0 used, or its cycle). Swap in use here: stop before Phase 1a, with
    nothing changed, and ask Paul (Phase 6 requires swap unused, because
    `runtime-guard.py` admits no swap use);
  - **memory: `memgate p1 8` ended with `mem-ok`** (`sh/mem-floor.py`:
    one `sysctl -i -e` reading, strictly parsed; `hw.pagesize` exactly
    4096, free at least 262,144 pages (1 GiB; never counting the ARC),
    and free + inactive + reclaimable ZFS ARC (`size − c_min`, au4) at
    least 917,504 (3.5 GiB): the native guard's Phase 4
    floors). Each reading is one read-only call with a 25 s
    limit and is kept in its own `mem-p1-N.txt`. A short one waits 30 s
    and is read again, at most 8 readings in all. **`mem-short` means
    the run cannot start now:** stop before Phase 1a, with nothing
    changed. `mem-refused`, `mem-reading-failed` and `mem-exists` stop
    too. Never free memory to pass it, never lower a floor, and never
    repeat the readings in the same Phase 1. A later attempt is a new
    Phase 1, started on the orchestrator's word. It runs the whole
    block again, `p1begin` included, with a new label
    (`memgate p1b 8`), so every reading is kept;
  - **the Phase 1 pass (review round 2):** `p1begin` starts an attempt
    with a fresh ID. `memgate` removes the old pass before it checks
    its arguments, reads once per attempt, and leaves
    `p1-mem-pass.json` with the attempt, the reading's name and hash,
    and the time. `p1ok` checks all of it, runs `mem-floor.py` on that
    reading again, and refuses a time in the future. The reading may
    be at most **900 s** old, about twice the estimates for Phase 1
    (5 min) and 1a (2 min). Phase 1's files must also be in the
    block's order. **An old pass stops counting only after `p1begin`
    starts a new attempt**, so `p1begin` comes first. A refusal between the two `kldunload` lines
    stops like a refused unload;
  - **`fdescfs.ko` and `fusefs.ko` are both in `kldstat`** (18:09Z: fdescfs
    id 33, fusefs id 34, loaded by zq3-r39's Phase 4 and left loaded),
    `no-fuse-fdesc-mounts`, and `/dev/fd` is on devfs. Phase 1a unloads them;
  - `/var/tmp/hfs-validation-xz3` and `/var/tmp/hfs-fdescfs-windows` are both
    `drwx------ root wheel`, and all three zq3-r40 paths are `absent`;
  - the route section shows `interface: vm-public`, and `ifconfig vm-public`
    lists `inet 10.20.0.133` with members `tap0` and `re0`. Record it. If
    `10.20.0.133` is not on `vm-public`, stop: the observer key's
    `from="10.20.0.133"` would no longer match f3's source address;
  - the PoC share is present and f3 `/usr/bin/ssh` is `6a9e5573…`.
- **Launch facts:** `rocky.conf` `c101adf1…`, vm-run `43753bc8…`, firmware
  `6b48e967…` (link `../edk2-bhyve/BHYVE_UEFI.fd`), **vars `715d4bee…`**,
  bridge members `re0 tap0` (no `tap100`).
- **Rocky:**
  - boot ID `85d1853c-1a7b-4f2c-861a-fb0a00cb828a`;
  - **the running kernel equals the grub default**, and both equal the
    kernel plan's stock default `5.14.0-741.35.1.el9_9.x86_64`
    (`grubby --default-kernel` prints
    `/boot/vmlinuz-5.14.0-741.35.1.el9_9.x86_64`, `saved_entry` names the
    same kernel), `next_entry=` empty (N1; zq3-r11's S1 showed how a
    nightly upgrade without a reboot splits them). A mismatch, or a boot ID
    other than the one above (for example after the nightly 00:55 `dnf -y
    upgrade` and a reboot), stops here;
  - `timedatectl` shows `Time zone: Europe/Sofia (EET, +0200)` and
    `System clock synchronized: yes`, so its daily `dnf -y upgrade` runs
    at 00:55 EET = 22:55 UTC (N1, R1). Another time zone stops here: the
    Phase 5 nightly gate computes in `Europe/Sofia`;
  - **`p1-upgrade.json`**: `stamp` is the run day's local date
    (Europe/Sofia: that day's run has stamped) and
    `dnf_unchanged: true` (newest transaction #81 of 2026-12-16 00:55, as at
    the fill's facts), with `rc=0`. **Anything else stops here, before
    Phase 1a**: `dnf_unchanged: false` (`rc=3`, a dnf run since the
    facts), or no line at all (`rc=2`). Record `rocky 'dnf history info
    <ID>'` in the run log, then start again at step 1 of the header's order
    (a kernel split also needs a clean Rocky reboot, under Paul's standing
    approval, and a new fill). An
    older stamp means today's run has not happened yet: wait for it (the
    Phase 5 gate refuses that Phase 1 anyway), then start again at step 1;
  - **`p1-nightly-gate.txt`: `nightly-gate: GO` and `rc=0`** (review round
    1: the Phase 5 gate run early, so a run that would span the upgrade
    stops before Phase 1a changes anything). `STOP` stops here with nothing
    changed on any host; Phase 5 step 0 still runs the gate again;
  - `Enforcing`, and `/etc/selinux/config` has `SELINUX=enforcing`;
  - **`/.autorelabel` absent** (`ls` reports "No such file or directory");
  - `authorized_keys` `48ca9084…` (R29-3: 657 bytes, two keys, RSA
    `paul@computer` and ED25519 `paul@zen`, as at the fill's facts) and
    python3.9 `f52d9acc…`;
  - **`pod-runtime-unchanged: True`**: podman `8ff437b3…`
    (`podman-6:5.8.5-6.el9_9.x86_64`, dnf #81), crun `659867c7…`
    (`crun-1.29.1-1.el9.x86_64`), conmon `1ac2a8db…` and seccomp.json
    `7dd44119…` equal the pod template's pins (N1). `False` stops here: a
    nightly upgrade replaced them, and T7 would refuse; update the pod
    template and its pins, then get it reviewed (header);
  - no `hfs-xz3` file in `/boot` (zq3-r39's U2 removed its test kernel), and
    `/etc/homelabfs` and every zq3-r40 path are absent. The r1 to r31 and r33 to r39 leftovers
    (`/root/hfs-zq3-zq3-r{1..31}-*`, `/root/hfs-zq3-zq3-r{33..39}-*`,
    `/var/tmp/hfs-zq3-zq3-r{1..31}` and `/var/tmp/hfs-zq3-zq3-r{33..39}`)
    stay as evidence (zq3-r38's failed T7 left its container
    `hfs-zq3-zq3-r38-w0` in `/var/tmp/hfs-zq3-zq3-r38/pod`, and zq3-r39's
    `hfs-zq3-zq3-r39-w0` and `-w1` in `/var/tmp/hfs-zq3-zq3-r39/pod`, all
    preserved and never removed; no process of them runs at the facts).

`boot_indeterminate=0` and `boot_success=0` are what the facts show, as
at the zq3-r30 to zq3-r40 fills (zq3-r7 to zq3-r29 saw `boot_indeterminate=7`; it is
not a start counter). Record the value; only
`saved_entry` and an empty `next_entry` are checked. The interface order
in the launch facts may differ (18:09Z: `re0 lo0 vm-public pflog0
vm-hfslab tap0 wg0`, as the r33 fill read; 2026-12-14 16:04Z and the r34
fill read `… wg0 tap0`); only the set and the bridge members count. The f3
run directories now include zq3-r30's, zq3-r31's, zq3-r33's and zq3-r34's
(`/var/tmp/hfs-20261211-zq3r30-fdq`, `/var/tmp/hfs-20261211-zq3r31-fdq`,
`/var/tmp/hfs-20261213-zq3r33-fdq`, `/var/tmp/hfs-20261213-zq3r34-fdq` and their window and staging
directories), the xd4 native build root
`/var/tmp/hfs-xz3-20261119-r14-r1`, the r21 native build root
`/var/tmp/hfs-xz3-20261125-r21-r1` and the r29 native build roots
`/var/tmp/hfs-xz3-20261205-r29-r1` to `-r3` (this run's exporter is r3's,
reused; r1 and r2 were refused by the guard; evidence; leave them).

**Every stop in Phase 1 ends with Phase 12 block 3** (the operator key
copy removal; the copy was placed after the GO, before Phase 0b): a stop
here changes nothing on a host, and block 3 runs on the workstation only.
A later attempt on the orchestrator's word needs a new copy, placed by
the same rules.

**`/.autorelabel` present: stop** before Phase 1a, with nothing changed. The
test kernel's boot under the exporter would find it, relabel and reboot the
guest in the middle of Phase 8. Report it: it means a boot without SELinux
happened since 18:09Z on 2026-12-16. **A fusefs or fdescfs mount, or a module state other
than both loaded: stop** (a new fill decides, D1). Any other difference also
stops and revises the plan. A changed vars hash means a new argv record.
Another f3 boot or Rocky restart means a new boot time, PID and lstart for
`NG`, `p5-recheck.py` and the sheet: **stop for a new fill and its
review** (header), never continue with this sheet. An f3 boot would also
unload both modules, which changes D1 and Phase 1a; that is part of the
refill, not a reason to skip Phase 1a here.

## Phase 1a: unload the modules zq3-r39's window left loaded (A5, D1-a, about 2 min)

Right after Phase 1, before anything is staged. Each line on its own:

```bash
# ==== BEGIN Phase-1a block 1 (run each line on its own) ====
f3 'kldstat -v -n fusefs; kldstat -v -n fdescfs; mount -p | grep -E "fusefs|fdescfs" || echo no-fuse-fdesc-mounts' > $E/p1a-modules-before-unload.txt
p1ok && f3 "doas -n kldunload fusefs"      # p1ok: this attempt's Phase 1 memory pass is valid (at most 900 s old), n1-gate.py says GO (dnf_unchanged true), this attempt's p1-vms pass holds and Phase 0b completed (p0b-swap.py done); without its GO line nothing ran: stop. Normal unload; "Device busy" or any error: stop, never -f
p1ok && f3 "doas -n kldunload fdescfs"     # same
f3 'kldstat' > $E/p1a-modules-after-unload.txt   # neither fusefs.ko nor fdescfs.ko listed
p1ok && pgrant p1a-unloaded no-modules $E/p1a-modules-after-unload.txt fusefs.ko fdescfs.ko   # p1ok again (zq3-r31's form): the grant needs this attempt's GO line too; without its GO line and "pass p1a-unloaded": stop
# ==== END Phase-1a block 1 ====
```

These are zq3-r31's and zq3-r33's to zq3-r39's lines (zq3-r29's form;
zq3-r30 had nothing to unload). Expect `Refs 1` for both files
(`fdescfs.ko` id 33, `fusefs.ko` id 34 at the facts) and
`no-fuse-fdesc-mounts` before the unload. After it, `kldstat` lists
`kernel`, `zfs.ko`, `if_bridge.ko`, `vmm.ko`, `nmdm.ko`, … with ids 1 to
24, as after zq3-r31's and zq3-r33's to zq3-r39's Phase 1a and the zq3-r3
to zq3-r7 and zq3-r9 to zq3-r29 D1-a. Record both outputs in the run log. A refused unload stops
here: nothing is staged, Rocky runs, nothing else changed (report; a plan
revision decides), **then Phase-1a block 2 below** (it loads only what
is unloaded) **and Phase 12 block 3** (the operator key copy removal).
**A `p1ok` that prints no GO line ran nothing: stop** (and Phase 12
block 3). If the first unload ran and the second refuses, stop the same
way: block 2 loads `fusefs.ko` again. The pass `p1a-unloaded` is granted only
from the `kldstat` taken after both unloads, and only behind a third
`p1ok` (zq3-r30's and zq3-r31's grant lines had it too), so a Phase 1 pass that expired
or was replaced between the unloads and the grant gives no pass. Phase
2's extraction needs it.
Then Phase 4 loads `fdescfs` in `setup` and `fusefs` in step 4.

### f3 modules on an early stop (zq3-r36's block; never in a passing run)

zq3-r35's Phase 3 stop left both modules unloaded, because their reload
belongs to Phase 4 (`setup` loads `fdescfs`, step 4 loads `fusefs`) and
the window stays loaded after the run. **Every stop path that ends after
Phase 1a ran (or ran part of its unloads) and before Phase 4's `setup`
ran** (a refused unload in Phase 1a, a Phase 2 failure, a Phase 3
failure, a Phase 4 stop in steps 0 to 1a) **runs this block once, after
its U2 (where a kernel was installed) and before Phase 12 block 3.** It
loads only a module that is not loaded, with the sheet's own form (Phase
4 step 4's `kldstat -q -n … || doas -n kldload …`), never `-f`, and
records `kldstat`. Nothing else on f3 needs the modules while no window
is open, so a refused load is recorded and reported, never retried or
forced; the stop goes on to Phase 12 block 3. A stop after `setup` takes
the Phase 4 block 7 path instead (unchanged).

```bash
# ==== BEGIN Phase-1a block 2 (early stop only, never in a passing run; run each line on its own) ====
f3 'kldstat -q -n fusefs || doas -n kldload /boot/kernel/fusefs.ko; kldstat -q -n fdescfs || doas -n kldload /boot/kernel/fdescfs.ko; kldstat' | tee $E/estop-f3-modules.txt   # both fusefs.ko and fdescfs.ko listed afterwards (the pre-run state); a refused load: record it, never -f, go on to Phase 12 block 3
# ==== END Phase-1a block 2 ====
```

## Phase 2: stage on f3 (A2, about 3 min)

The parent `/var/tmp/hfs-validation-xz3` already exists (it holds zq3-r1 to
zq3-r31), so this checks it instead of requiring it absent. **lv4:** `$R`
itself must be absent (`p2-absent`): this run's volume is created new
under it in Phase 7 and has never held a file, so nothing of an earlier
run is charged to its `SourceBytes`. `paul` cannot look
inside a root `0700` directory, so absence is tested through `doas`. The
tarball has no entry for the parent, so extraction never rewrites its mode or
owner.

```bash
# ==== BEGIN Phase-2 block 1 (run each line on its own) ====
f3 "doas -n stat -f '%Sp %Su %Sg %N' /var/tmp/hfs-validation-xz3 /var/tmp/hfs-fdescfs-windows"   # both drwx------ root wheel
f3 "doas -n test ! -e $R && doas -n test ! -e /var/tmp/hfs-20261216-zq3r40-fdq && echo absent" > $E/p2-absent.txt   # must print absent
pgrant p2-absent lines $E/p2-absent.txt absent
pneed p1a-unloaded p2-absent && f3 doas -n tar -x -p --same-owner -f - -C /var/tmp < $D/stage/f3-stage.tar
f3 doas -n sha256 -r $(tr '\n' ' ' < $D/stage/f3-paths.txt) > $E/p2-f3.sha256r
pgrant p2-hash same $E/p2-f3.sha256r $D/stage/f3-expected.sha256r
f3 doas -n stat -f "'%Sp %Su %Sg %l %N'" $(tr '\n' ' ' < $D/stage/f3-paths.txt) > $E/p2-f3.stat
pgrant p2-stat same $E/p2-f3.stat $D/stage/f3-expected.stat
f3 doas -n stat -f "'%Sp %Su %Sg %N'" /var/tmp/hfs-validation-xz3 $R $R/bin $R/records $R/runtime $R/runtime/handoff $R/observer /var/tmp/hfs-20261216-zq3r40-fdq > $E/p2-dirs.txt
# ==== END Phase-2 block 1 ====
```

Expect empty diffs and every directory `drwx------ root wheel`. Stages the
daemon `597d6ad7…` (go1.27.4, rebuilt twice from `1a9c605b`: w35's
recall fence, x35's lease summary, 435 off by default and the
normalnode lint fix on top of the r38 daemon; **qualified on f3 in
zq3-r39; Phase 4 step 1a qualifies it again**), the native exporter bhyve
`4be8a0b9…` (br4's `UNAVAILABLE` answer on top of s64 `_args`, the hh4
ABANDON forwarder and 9h4; built on f3 for r29, unchanged bytes, it ran
in zq3-r29 to zq3-r34 and zq3-r36 to zq3-r39),
`controlledruntime.test` (`a6d29576…`) and `fdescfs-namespace`
(`3dd8f2cf…`, both rebuilt from `1a9c605b`), the G3 `homelabfs` helper (`0500`), the controllers (the window
controller `fdescfs-window.py` is 3y4/4y4's `a19bd9ec…`) and
`host.py`/`argv.py` (`361999e4…`, exporter pin `4be8a0b9…`)/`host_snapshot.py`/
`runtime-volume-init.py` and `runtime-guard.py` (`fece96b3…`, unchanged)
(`0400`), the argv record, the volume-init plan, the private runtime config
(holds host receipt keys; its `Exporter.SHA256` is `4be8a0b9…`, and Phase
8's `host-preflight` re-hashes this staged copy against the bootstrap
plan's `prep.config_sha256`, ol4) and the Rocky pin file; the native guard
(`ab646cf9…`, au4: its 3.5 GiB sanity floor counts reclaimable ZFS ARC) and `runner_process.py` go to
`/var/tmp/hfs-20261216-zq3r40-fdq`. `bhyve-slirp-helper` is not staged (the
argv has no slirp device). Failure: preserve, stop, then Phase-1a block 2
(f3 modules on an early stop), then Phase 12 block 3 (the operator key
copy removal).

## Phase 3: Rocky staging, kernel install, observer stage, pod rootfs (A3, A8; about 12 min)

One command per line. **The first line must print nothing. Any `EXISTS`
line stops the run before the extraction line:** nothing more is staged.
Every Phase 3 stop ends with U2 where a kernel was installed (the failure
line below the pod lines), then Phase-1a block 2 (f3 modules on an early
stop; zq3-r35's Phase 3 stop had no such line and left both modules
unloaded) and then Phase 12 block 3 (the operator key copy removal).

```bash
# ==== BEGIN Phase-3 block 1 (run each line on its own) ====
rocky 'for d in /root/hfs-zq3-zq3-r40-kernel-stage /root/hfs-zq3-zq3-r40-kernel-state /root/hfs-zq3-zq3-r40-incoming /root/hfs-zq3-zq3-r40-pod /root/hfs-zq3-zq3-r40-tools /var/tmp/hfs-zq3-zq3-r40 /etc/homelabfs; do test ! -e $d || echo EXISTS $d; done; echo checked' > $E/p3-absent.txt
pgrant p3-absent lines $E/p3-absent.txt checked
pneed p2-hash p2-stat p3-absent && rocky 'tar -x -p --same-owner -f - -C /root' < $D/stage/rocky-stage.tar
rocky "sha256sum $(tr '\n' ' ' < $D/stage/rocky-paths.txt)" > $E/p3-rocky.sha256sum
pgrant p3-hash same $E/p3-rocky.sha256sum $D/stage/rocky-expected.sha256sum
pneed p3-hash && rocky "$K install $KP --stage /root/hfs-zq3-zq3-r40-kernel-stage" | tee $E/p3-kernel-install.json
rocky "$K check --expect stock $KP; grub2-editenv - list; grubby --default-kernel; ls -Z /boot/*hfs-xz3*" > $E/p3-kernel-check.txt
pneed p3-hash && okpin && rocky '/usr/bin/python3.9 -I -B - stage --run-id zq3-r40 --observer /root/hfs-zq3-zq3-r40-incoming/observer.py --observer-sha256 2e1449dd153b83d5a110ce439e0d0754125412a20f8d15d07f7ad4122a3098aa --probe /root/hfs-zq3-zq3-r40-incoming/installed.py --python /usr/bin/python3.9 --python-sha256 f52d9accf11772abe1bc01c42e8cee395cebbd7d80a428128016d9f08582ae1a' < $S/tools/lab/retained9p/observer_key.py | tee $E/p3-observer-stage.json
rocky 'TZ=UTC LC_ALL=C /usr/bin/python3.9 -I -B /root/hfs-zq3-zq3-r40-pod/pod_fixture.py manifest' > $E/p3-pod-manifest.json
PM=$(jf $E/p3-pod-manifest.json manifest_sha256); echo "$PM"   # expected: f1f26bd352d32d2d3bfa8dc098c8ec1c5e8f6a4ac99469714a83e70081552d40 (83 entries, predicted from zq3-r39's measured 4591e6a2 with 045's workload 9415de7d) if no dnf transaction since #81 replaced a rootfs file (python3.9 f52d9acc); another digest: explain it against zq3-r39's entries before build, then:
pneed p3-hash && rocky "TZ=UTC LC_ALL=C /usr/bin/python3.9 -I -B /root/hfs-zq3-zq3-r40-pod/pod_fixture.py build --run-id zq3-r40 --expect-manifest-sha256 $PM" | tee $E/p3-pod-build.json
# ==== END Phase-3 block 1 ====
```

**The 025 rehearsal legs of Phase 3** (verbatim from
[Run-sheet passes](../../Run-sheet-passes.md#pre-window-dispatch-rehearsal-025)
with this fill's pins; Rocky still runs its stock kernel, nothing here stops it).
**Block 3 runs v35's preflight** (`pod_fixture.py` `56a76ffa…`): **both
of T7's containers**, `hfs-zq3-zq3-r40-preflight-w0` and `-w1`, with T7's
own argv (h25's order: `POD/rootfs` is the first positional, right before
the command; no `--dns=none`; `/etc/mtab` staged; w0 now
`--ipc=shareable`) but no m0 bind. w0 prints its marker and waits, w1
joins w0's network, IPC, UTS and PID namespaces and prints its marker,
then w0 is released and both are removed (`podman rm --ignore`, w1
first); one 120 s bound covers the pair. zq3-r38's preflight ran w0
only and passed, and T7 then failed on w1's IPC join (R38-1); zq3-r39's
preflight ran both and passed, and its T7 joined them on the guest
kernel: **this block is where that join is tried first.** A failure here (for
example podman's "non-shareable IPC" for w1) leaves
`p3-rehearsal-pod` ungranted: no `stop-rocky`, no downtime (the Phase 3
failure path below). The pass's fields are unchanged (`preflight_pass`,
`t7_pod_touched`, `container_removed`, which now means both); record
`jq -c '.podman' $E/rh-pod-preflight.json` (`{w0, w1}`) in the run log.
They need the pod build above (`PM`) and Phase 2's `$R/bin`. Each line on
its own; a failed leg leaves its pass ungranted, so `p5ok select` refuses
and Rocky is never stopped (the Phase 3 failure path: U2, then Phase 12
block 3; Phase-1a block 2 between them):

```bash
# ==== BEGIN Phase-3 block 2 (025 rehearsal, T8-form lock probe; run each line on its own) ====
python3 -I -B $S/tools/lab/retained9p/rehearsal.py lock-request --template $D/controller/batch-plan.TEMPLATE.json --template-sha256 ad7e4ffbd3e225878d314268e058023e668ed7bea16bde31edc8ab5e9666ef03 --output $E/rh-lock-m1.json > $E/rh-lock-request.json; echo rc=$?   # rc=0
if n="$E/rh-t8-lock" && mkdir "$n.claim" && (set -C; for x in json status verdict check; do if [ -e "$n.$x" ] || ! : > "$n.$x"; then exit 1; fi; done); then st=0; rocky "/usr/bin/python3.9 -I -B /root/hfs-zq3-zq3-r40-tools/guest-lock-probe.py" < "$E/rh-lock-m1.json" >| "$n.json" || st=$?; if echo "$st" >| "$n.status" && { rc=0; python3 -I -B "$S/tools/lab/check-lock-report.py" "$n.json" "$n.status" >| "$n.verdict" || rc=$?; echo "rc=$rc" >| "$n.check"; } && [ -f "$n.verdict" ] && [ ! -L "$n.verdict" ] && v=$(head -c 16384 "$n.verdict") && case $rc in 0) [[ $v == "{"*"\"verdict\": \"pass\"}" ]];; 10) [[ $v == "{"*"\"verdict\": \"fail\"}" ]];; *) true;; esac; then printf "%s\nrc=%s\n" "$v" "$rc"; else echo "rehearsal lock probe UNCERTAIN: its results were not saved or do not agree; never run it again"; fi; else echo "rehearsal lock probe NOT STARTED, no verdict: could not claim its files; never run it again"; fi   # T8's own line, own prefix; about 1 s; expected rc=10 (the probe refuses: no 9p mount on stock Rocky); tool timeout >= 300 s
python3 -I -B $S/tools/lab/retained9p/rehearsal.py lock-check --prefix $E/rh-t8-lock > $E/rh-lock-check.json; echo rc=$?   # rc=0 and "verdict": "pass": rc 10, exactly T8's refusal, all ten checks not run, no crash
pgrant p3-rehearsal-lock fields $E/rh-lock-check.json verdict='"pass"' window_blocked=false
# ==== END Phase-3 block 2 ====
```

```bash
# ==== BEGIN Phase-3 block 3 (025 rehearsal, pod preflight and SELinux queries; run each line on its own) ====
python3 -I -B $S/tools/lab/retained9p/rehearsal.py pod-request --template $D/pod/pod-request.TEMPLATE.json --template-sha256 e6fb044a8e95a8fe1efe8f17ef134673c99e39a7b236a467aa50826f07a3daf4 --manifest-sha256 $PM --output $E/rh-pod-request.json > $E/rh-pod-request-written.json; echo rc=$?   # rc=0; m0 gets the rehearsal ID 1 (never bound; the preflight binds no m0)
rocky 'test ! -e /root/hfs-zq3-zq3-r40-pod/preflight-request.json && (umask 077; cat > /root/hfs-zq3-zq3-r40-pod/preflight-request.json)' < $E/rh-pod-request.json
rocky 'sha256sum /root/hfs-zq3-zq3-r40-pod/preflight-request.json' > $E/rh-pod-request.sha256sum   # must equal the next line
sha $E/rh-pod-request.json
pgrant p3-rehearsal-pod-request lines $E/rh-pod-request.sha256sum "$(sha $E/rh-pod-request.json)  /root/hfs-zq3-zq3-r40-pod/preflight-request.json"
pneed p3-rehearsal-pod-request && rocky 'TZ=UTC LC_ALL=C /usr/bin/python3.9 -I -B /root/hfs-zq3-zq3-r40-pod/pod_fixture.py preflight --request /root/hfs-zq3-zq3-r40-pod/preflight-request.json' > $E/rh-pod-preflight.json; echo rc=$?   # v35: both containers (w0, then w1 joining it), at most 120 s for the pair; tool timeout >= 300 s; rc=0 and "preflight_pass": true required; rc 1 (preflight_pass false; since z35 also an unreadable audit log after the mark, "audit log rotated or overflowed: AVCs unknown") or 2 (a refusal): no window, read failures/detail (never podman rm -f by hand)
pgrant p3-rehearsal-pod fields $E/rh-pod-preflight.json preflight_pass=true t7_pod_touched=false container_removed=true
rocky 'TZ=UTC LC_ALL=C /usr/bin/python3.9 -I -B /root/hfs-zq3-zq3-r40-pod/pod_fixture.py selinux' > $E/rh-selinux.json; echo rc=$?   # read-only, evidence (PM-3), never a pass and never a policy change; expected verdict "unavailable": seinfo is not installed on Rocky (zq3-r35 to zq3-r39 got exactly that); Phase 9's ls -Zd and getsebool lines need no seinfo and carry PM-3's evidence
# ==== END Phase-3 block 3 ====
```

```bash
# ==== BEGIN Phase-3 block 4 (025 rehearsal, hold through rocky; run each line on its own) ====
python3 -I -B $S/tools/lab/retained9p/rehearsal.py hold-source --output $E/rh-hold.py > $E/rh-hold-source.json; echo rc=$?   # rc=0
rocky "/usr/bin/python3.9 -I -B - 480" < $E/rh-hold.py > $E/rh-hold-rocky.json; echo rc=$?   # 480 s silent through session.sh's rocky (ServerAlive 15 s x 8), longer than T7's RUN_SECONDS 465 and T6's probe 400 s (045); tool timeout >= 600 s (a shorter tool: the nohup form in the rules); rc=0
python3 -I -B $S/tools/lab/retained9p/rehearsal.py hold-check --file $E/rh-hold-rocky.json --seconds 480 > $E/rh-hold-check.json; echo rc=$?   # rc=0 and "verdict": "pass"
pgrant p3-rehearsal-hold fields $E/rh-hold-check.json verdict='"pass"' window_blocked=false
# ==== END Phase-3 block 4 ====
```

```bash
# ==== BEGIN Phase-3 block 5 (025 rehearsal, f3 host snapshot on scratch; run each line on its own) ====
f3 "doas -n mkdir -m 700 $R/rehearsal-snapshot"   # fails if it exists: never reused
f3 "doas -n /usr/local/bin/python3.12 -I -B $R/bin/host_snapshot.py --run-id zq3-r40 --path $R/rehearsal-snapshot --label rehearsal" > $E/rh-snapshot.json; echo rc=$?   # rc=0
python3 -I -B $S/tools/lab/retained9p/rehearsal.py snapshot-check --file $E/rh-snapshot.json --path $R/rehearsal-snapshot > $E/rh-snapshot-check.json; echo rc=$?   # rc=0 and "verdict": "pass": label rehearsal, empty directory, no mountpoint
pgrant p3-rehearsal-snapshot fields $E/rh-snapshot-check.json verdict='"pass"' window_blocked=false
# ==== END Phase-3 block 5 ====
```

The rules of these legs are the doc's: the T8-form line is T8's own 9r4
line with its own prefix and request (m1 with the rehearsal mount ID 2),
so `t6-lock` and `t8-lock-refusal` stay unclaimed; the pod preflight
copies the rootfs to its own `$G/pod-preflight` and never touches T7's
tree (Phase 8 still writes T7's `pod-request.json` with the real m0 ID);
the SELinux query is evidence for Phase 9's 525 lines, never a pass
(expected `unavailable`, no `seinfo` on Rocky, as in zq3-r35 to zq3-r39); a
new Phase 1 attempt does not repeat these legs (their passes belong to
this Phase 3). What they change: on Rocky only
`/root/hfs-zq3-zq3-r40-pod/preflight-request.json` and
`$G/pod-preflight`; on f3 only the empty `$R/rehearsal-snapshot`.

(Rocky's shell is bash, so `VAR=value` prefixes are fine there.) Expect:
install reports one new BLS entry (`<BLS_ENTRY_ID>`) for **the r38
kernel, reused byte for byte and installed twice before, in zq3-r38's
and zq3-r39's Phase 3, whose U2 removed it again** (bzImage `067fae10…`, build ID
`04b09fb2…`: 1y4's config with a25's BPF, cgroup BPF and cgroup device
options, rx4's and zx4's patches and z25's patches 0003 and 0004;
System.map `43454b69…`; config fragment `b4f3a5a0…` (a25 on top of 1y4's
`NO_HZ_IDLE` and `HIGH_RES_TIMERS`; it was `ae1cd44e…` from r31 to r37
and `692ed3fa…` from r21 to r30), SELinux still in `CONFIG_LSM`;
release `6.1.190-hfs-xz3` and the five modules named as in zq3-r13 to
zq3-r39, all five the bytes zq3-r38 and zq3-r39 installed; `rocky_kernel.py`
`52a64439…` (y35's pins) checks every file against the plan),
whose BLS entry was
`b26c0ac534534d7fb81b3e0698558bc3-6.1.190-hfs-xz3`; the same release gives
the same entry ID), default still the
plan's stock kernel `5.14.0-741.35.1.el9_9.x86_64` (N1), `saved_entry`
unchanged, `next_entry` empty (`install` never uses `--make-default`: the
custom kernel never becomes Rocky's default);
observer stage writes `$G/observer.py` and `$G/installed-probe.py` (`0400`;
the probe is by4's `installed.py` `a9854c20…`, the bytes the new daemon
embeds and `observer_key.py`'s `PROBE_SHA256`; it was `c824b183…` up to
zq3-r31)
and creates `$G/m0`, `$G/m1`. zq3-r12 to zq3-r14 got `523485cc…` (82
entries); be4's `pod_workload.py` (`c714370f`, 23,325 bytes) changed it,
and zq3-r15 to zq3-r28 got the predicted
**`34a71569f126ebeaa838a26788e75e1144b4d927228a4c9461940eb1fb2f46c4`**;
zq3-r29, with its new python3.9, got `691da17e…`, and zq3-r30 and
zq3-r31, with the next one (`f52d9acc…`), got `add5bdcc…` (their records).
pl4 changed `pod_fixture.py` (`7c1e545f…`: the closure skips the exact
`/etc/ld.so.cache` mapping, and a merged-usr `/X` alias row attests a
`/usr/X` path only where no `/usr` row exists); its commits pin that
Rocky's closure gives the same table and manifest. 425/c25 changed
`pod_fixture.py` again (`cde57d9b…`: no `--memory-swap`, a missing
`memory.swap.max` accepted with no swap, and the 025 `preflight` and
`selinux` modes); the manifest's file set is unchanged, since
`pod_fixture.py` itself is not in the rootfs. `pod_workload.py` is
unchanged, and `/usr/bin/python3.9` (in the rootfs as the closure's
interpreter) is `f52d9acc…`, as in zq3-r31 to zq3-r39.
h25 changed `pod_fixture.py` once more (`682cdfcb…`: the argv order,
no `--dns=none`) and **added one fixture entry to the manifest,
`/etc/mtab` -> `/proc/mounts`**, so the digest moves although no rootfs
file changed. zq3-r35's Phase 3 (dnf #80) got `add5bdcc…` with
82 entries; zq3-r36's fill predicted `4591e6a2…` with 83 entries, and
**zq3-r36's to zq3-r39's Phase 3 measured exactly that** (dnf #80 and
#81; #81 replaced no rootfs file). v35 changed `pod_fixture.py` again
(`c79847c5…`: w0's shareable IPC, the two-container preflight, the
`sit0` rule); it added no manifest entry and `pod_fixture.py` is not in
the rootfs, so the digest did not move then (zq3-r39 measured
`4591e6a2…` again). **z35 and 045 changed
`pod_fixture.py` again** (`56a76ffa…`: the AVC-bounded audit read; 045's
`WORKLOAD_SHA256` and `RUN_SECONDS`), and **045 changed
`pod_workload.py`** (`9415de7d…`, 23,364 bytes: the workload deadline
390 s). The manifest holds the workload's digest twice
(`workload_sha256` and the `/hfs/pod_workload.py` entry, with its
size), so the digest moves although no Rocky file changed. **Expected:
`f1f26bd352d32d2d3bfa8dc098c8ec1c5e8f6a4ac99469714a83e70081552d40` with
83 entries**, predicted by the fill (`scratch/predict-pod-manifest.py`:
zq3-r39's Phase 3 manifest re-digests to `4591e6a2…` with the new
fixture's own code, its fixture entries equal the new fixture's apart
from the workload's hash and size, and those three values come from the
snapshot's files), if no dnf transaction between the fill and the run
replaced a file of the rootfs. Only Rocky's own run of `pod_fixture.py manifest` (Phase 3)
gives the real digest. The rootfs is built from Rocky's own installed
files, so a different digest is not a failure, but it must be explained
(compare the entries with zq3-r39's `p3-pod-manifest.json`: only files that a dnf transaction since #81 replaced, and the workload entry, may
differ) before
`build`; record it. `PM` feeds the pod request in Phase 8. If Paul declines A8, skip
both pod lines and use `PM=skip` (T7 unrun).

**T7 runs (e94).** It has never passed: zq3-r11 skipped it because
`pod_fixture.py` hard-coded the pre-EL9.9 podman/crun NEVRAs, zq3-r12
stopped in Phase 8, zq3-r13's matrix went unrun (operator pause) and
zq3-r14 to zq3-r27 stopped at T1 (R14-1 to R27-1), zq3-r28 at T6,
zq3-r29 at T2, zq3-r30 had no request for it (R30-1), and zq3-r31,
zq3-r33 and zq3-r34 stopped at T2 (R31-1, R33-1, R34-1), zq3-r35 at
Phase 3 (R35-1), zq3-r36's guard budget cut it (R36-1), zq3-r37
stopped at T1 (R37-1), zq3-r38 ran it for the first time and it
failed in its harness after about 6 s (R38-1, R38-2; v35), and zq3-r39
ran it to its end and it failed only on its audit bound (R39-1; z35). e94
moved those pins into the request: the pod template
(`homelabfs-retained9p-pod/2`)
pins `runtime_nevra` `podman-6:5.8.5-6.el9_9.x86_64` (dnf #81) and
`crun-1.29.1-1.el9.x86_64` and the four `runtime_sha256` values, all from
this fill's 2026-12-16 18:09:37Z facts, and `check_runtime` requires `rpm -qf` and the hashes
to match them exactly. So both pod lines above run (A8), and `PM` is the
reviewed manifest digest, persisted in `vars.env`. `PM=skip` only if Paul
declines A8 (T7 then unrun). Failure: stop before Phase 5 and run U2
(`$K remove $KP`) while Rocky still runs, then Phase-1a block 2 (f3
modules on an early stop), then Phase 12 block 3 (the operator key copy
removal).

## Phase 4: f3 window, fusefs, observer key (A5, A6; B for facts/tests; about 10 min)

Step 0, read-only facts (B). Both modules are absent since Phase 1a unloaded
them (its `p1a-modules-after-unload.txt`). Library
pins are by `realpath` (g54, zq3-r1 R4): `/usr/local/lib/libintl.so.8` is a
symlink to `libintl.so.8.4.6` and the controller hashes with `O_NOFOLLOW`.
`sh/p4-libs.sh` skips the four base libraries already in the first list (the
filler refuses duplicate paths):

```bash
# ==== BEGIN Phase-4 block 1 (run each line on its own) ====
hpin
f3 doas -n sha256 -r /usr/local/bin/python3.12 /boot/kernel/kernel /sbin/mount /sbin/kldload /sbin/kldstat /sbin/sysctl /bin/freebsd-version /bin/hostname \
  $R/bin/hfs-controlled-runtime $R/bin/fdescfs-namespace $R/bin/controlledruntime.test $R/bin/fdescfs-window.py \
  /boot/kernel/fdescfs.ko /boot/kernel/fusefs.ko /libexec/ld-elf.so.1 /lib/libc.so.7 /lib/libthr.so.3 /lib/libsys.so.7 > $E/p4-host.sha256
f3 'ldd /usr/local/bin/python3.12' > $E/p4-python-ldd.txt
f3 sh -s < $D/sh/p4-libs.sh > $E/p4-python-libs.sha256
cat $E/p4-python-libs.sha256 >> $E/p4-host.sha256
pgrant p4-libs same $E/p4-python-libs.sha256 $D/facts/f3-p4-python-libs-20261216T180937Z.sha256   # R29-1 (local, read-only): pass p4-libs required (blocks 2 and 3 need it); no pass: a python3.12 library changed after the 2026-12-16 18:09Z facts: stop, a fact change to review
f3 "stat -f '%Sp %Su %Sg %N' /usr/local/bin/python3.12 /usr/local/bin /usr/local /usr /" > $E/p4-python-stat.txt
f3 "doas -n /usr/local/bin/python3.12 -I -B $R/bin/fdescfs-window.py facts --inspector $R/bin/hfs-controlled-runtime; date -u +%s" > $E/p4-facts-and-now.txt
f3 'sha256 -r /usr/bin/ssh' > $E/p4-f3-ssh.sha256r
pgrant p4-f1 same $E/p4-f3-ssh.sha256r $D/facts/f3-usr-bin-ssh-20261216T180937Z.sha256
f3 'env TZ=UTC ps -p 19070 -o lstart=; doas -n ls /dev/vmm; kldstat' > $E/p4-rocky-pin.txt
pgrant p4-rocky-pin rocky-pin $E/p4-rocky-pin.txt "$RLSTART"
# ==== END Phase-4 block 1 ====
```

Expect `p4-python-libs.sha256` to list exactly the real paths
`/usr/local/lib/libpython3.12.so.1.0`, `/usr/local/lib/libintl.so.8.4.6`,
`/usr/lib/libdl.so.1`, `/lib/libutil.so.10`, `/lib/libm.so.5` (the closure of
zq3-r1 to zq3-r13), with exactly the hashes in
`facts/f3-p4-python-libs-20261216T180937Z.sha256` (the `p4-libs` pass above;
the plan upload in block 2 and the first guard in block 3 need it).
**R29-1:** f3's package update of
2026-12-02 22:17Z (`python312-3.12.16_1`, `gettext-runtime-1.0_2`)
changed two of them, and this fill read all five and the system files
itself (`facts/f3-p4-python-libs-20261216T180937Z.sha256`,
`facts/f3-p4-system-20261216T180937Z.sha256`; equal to zq3-r30's and
zq3-r31's facts and to zq3-r29's run-day values): `libpython3.12.so.1.0` is
`6f9804558285460218c7977296833bf2de6bf741639855492513aae034d16d11`
(zq3-r8 to zq3-r28: `6fc7b9b073e45288924c7b65c56a5727fbf4568d9ac3547462d68b877bc46bb4`)
and `libintl.so.8.4.6` is
`3217a619ed232d5fcfe1d40e270d90a6e2f3ccbf5fb0ac3b2459bed83d3c89dc`
(zq3-r28: `d6d41808860173ae6d227935cd7bcfe130927a8a0c5746577f53164a20274339`).
Every other step 0 hash equals zq3-r28's (`python3.12` `a66eb370…`, the
kernel, both modules and the base libraries). No pinned built artifact
links either library, and the window plan takes live hashes (README), so
this is a record change. Any other library or another changed hash is a
fact change to review),
`F1-unchanged` (otherwise stop: the filled bootstrap plan pins `6a9e5573…`,
and refilling F1 is a plan revision; every stop in step 0 takes step 1a's
failure path, U2 and Phase 12 block 3 included), and `Wed Dec 16 14:42:11 2026` with
`/dev/vmm` = `rocky` and neither module in `kldstat`.

Split the facts and fill the window plan on the workstation (B) with the r39
window pins (`53b7675e…`: the committed pins at `8eca67b0`, with `zq3-r1` →
`zq3-r40`; daemon `597d6ad7…`, helper `3dd8f2cf…`, test `a6d29576…`), then
review the printed SHA256. A refusal here (for example `fdescfs module
present`) means a module was loaded after Phase 1a: stop, nothing on f3 has
changed since except the Phase 1a unload.
The plan expires 55 minutes after `F3_NOW`; setup and qualify must run before
that (restore ignores expiry):

```bash
# ==== BEGIN Phase-4 block 2 (run each line on its own) ====
head -n 1 $E/p4-facts-and-now.txt > $E/p4-facts.json
F3_NOW=$(tail -n 1 $E/p4-facts-and-now.txt)
python3 -I -B $S/tools/lab/fdescfs-window-plan.py --pins $D/fdescfs-pins/pins.json \
  --facts $E/p4-facts.json --host-sha256 $E/p4-host.sha256 --expires $(( F3_NOW + 3300 )) --host-now $F3_NOW \
  --out $D/fdescfs-plan          # prints the window plan SHA256
WP=$(sha $D/fdescfs-plan/plan.json); echo "$WP"     # must equal the printed SHA256
pneed p4-f1 p4-rocky-pin p4-libs && f3 "doas -n sh -c 'umask 277; test ! -e $R/records/fdescfs-plan.json && cat > $R/records/fdescfs-plan.json'" < $D/fdescfs-plan/plan.json
f3 doas -n sha256 -r $R/records/fdescfs-plan.json > $E/p4-plan.sha256r      # must equal $WP
pgrant p4-plan lines $E/p4-plan.sha256r "$WP $R/records/fdescfs-plan.json"
# ==== END Phase-4 block 2 ====
```

F1 (bootstrap `observer.ssh_sha256`) was filled from the 18:09Z
fact (`6a9e5573…`, as at the zq3-r35 fill; `fill_plan.py bootstrap`, plan `13ec0bdb…`, `bootstrap.py check`
passed); the `F1-unchanged` line above is its recheck. Nothing to fill here.

Step 1, negative before setup (B; a skip counts as unrun). No `--` before the
command; a retry takes a new stage name and keeps the refused one.

**Pass rule (review round 3).** `unsupported-before` passes only if both
hold:
- `p4-unsupported-before.txt` has `"error": null` and `"exit": 0`;
- **the test passed instead of being skipped.** Block 3's second line must
  print the saved file's size, then exactly `native-unsupported-test: PASS`
  and `rc=0`. Run it right after the guard line, before block 4.

The guard's line alone cannot show a pass: a skipped test, a wrong test
name, a duplicate pass and an early exit 0 also exit 0. So the second line
reads the guard's own `stdout` file for this stage (a root-only directory,
so `doas`). It reads only that file, and checks the copy that it just
saved. The whole file must be exactly these three lines, with a newline
after each. Only the time may differ: seconds, with two decimals.
1. `=== RUN   TestDescriptorExecNativeUnsupported` (three spaces)
2. `--- PASS: TestDescriptorExecNativeUnsupported (0.02s)`
3. `PASS`

What else that line can print:
- **`rc=1` alone:** the saved file already exists. Nothing was read, and
  an old file is never checked;
- **an SSH or `cat` error and another `rc`, or `rc=1` after a `cat`
  error:** the file is missing or cannot be read, or the read failed.
  Nothing was checked, even if the saved part looks complete;
- **`0` as the size, then `native-unsupported-test: STOP`:** the file is
  empty;
- **another size, then `STOP`:** a skip, a failure, a missing, wrong,
  duplicate or conflicting result, or a cut-off or malformed file.

**Anything but a pass on both points stops Phase 4:** take step 1a's
failure path. Keep the stage directory and the saved files; never delete
or overwrite one. Do not read a second time, because a failed read keeps
its file and uses up the name. **Since lq4 the later lines check this
themselves:** the two `pgrant` lines after the read grant
`p4-unsupported-run` and `p4-unsupported-test` only for a pass, and the
`process-observer` guard and `select` need both.

**Repeats.** The guard creates each stage directory once, so a stage name
is never reused:
- **a guard retry** (only where this sheet allows one) runs as `p4ok &&`,
  never with `memgate` again. Both lines use `unsupported-before-2`
  wherever they say `unsupported-before`, so every remote and saved name
  is new. Both points of the rule apply to the new files only;
- **a `-resume` belongs to the same attempt.** It needs this attempt's own
  pass and never repeats this step: after `setup`, the test would be
  skipped;
- **a new Phase 1 attempt never uses an earlier result.** If the zq3-r40
  guard root already exists, Phases 1 and 2 stop the attempt;
- **if a repeat cannot have a new stage name,** stop Phase 4 and take step
  1a's failure path. Another try needs a new fill and its review, with a
  new run ID and guard root.

The o54
host profile needs free ≥ 1 GiB and free + inactive + reclaimable ARC
≥ 3.5 GiB (au4). So the
line first takes **one** reading with the same helper (`memgate p4 1`, 58 s
at most; `mem-p4-1.txt`), and the guard runs only behind its `mem-ok`.
**`mem-short` or any other end: stop here** (the stop path is below the
block). Never read again here, free memory or lower a floor.

**Phase 4 pass (review round 2).** `memgate p4` first removes the old
pass. Only `mem-ok` writes a new `p4-mem-pass.json`, for this Phase 1
attempt and this reading, and each attempt has one reading. **Every
later Phase 4 line that runs a guard or changes a host starts with
`p4ok &&`**, so after any other end it does nothing. That includes
every line added by hand for a retry or a `-resume` below. Read-only
checks and cleanup (U2, window restore, observer key removal) never
need the `p4ok` pass. **The window restore needs its own pass,
`p11-unmounted` (pu4):** wherever it runs, step 8's four lines come first
and the restore line starts with `pneed p11-unmounted &&`. It has no age limit: a resume may run until its 55 min
plan expires, and a limit could stop it half way, after `setup`. The
native guard also checks memory at each start:

```bash
# ==== BEGIN Phase-4 block 3 (run each line on its own) ====
pneed p4-f1 p4-rocky-pin p4-libs p4-plan && memgate p4 1 && f3 "$NG --stage unsupported-before $R/bin/controlledruntime.test '-test.run=^TestDescriptorExecNativeUnsupported\$' -test.count=1 -test.timeout=60s -test.v" | tee $E/p4-unsupported-before.txt
test ! -e $E/p4-unsupported-before.stdout && f3 "doas -n cat /var/tmp/hfs-20261216-zq3r40-fdq/checks/unsupported-before/stdout" > $E/p4-unsupported-before.stdout && wc -c $E/p4-unsupported-before.stdout && gawk 'BEGIN { RS = "^$" } { ok = /^=== RUN   TestDescriptorExecNativeUnsupported\n--- PASS: TestDescriptorExecNativeUnsupported \([0-9]+\.[0-9][0-9]s\)\nPASS\n$/ } END { print "native-unsupported-test:", (ok ? "PASS" : "STOP"); exit !ok }' $E/p4-unsupported-before.stdout; echo rc=$?   # read-only; native-unsupported-test: PASS and rc=0 required, or stop Phase 4
pgrant p4-unsupported-run fields $E/p4-unsupported-before.txt error=null exit=0
pgrant p4-unsupported-test gotest $E/p4-unsupported-before.stdout TestDescriptorExecNativeUnsupported
# ==== END Phase-4 block 3 ====
```

**Memory stop in step 1:** take step 1a's failure path below (stop before
Phase 5, U2, Phase-1a block 2 (f3 modules on an early stop), Phase 12
block 3 (the operator key copy removal), record and report). It covers everything that exists by now:
Rocky runs its stock kernel and `next_entry` is empty, so U2 removes the
unselected test kernel (`rocky_kernel.py remove` needs only those, not a
`select`). The observer directory, the pod rootfs and the staged trees on
Rocky and f3 stay as evidence, as after every run. No window, observer
key, guard check directory or `next_entry` exists yet, and both modules
are absent since Phase 1a.

Step 1a (B, **required**): process observer qualification of the exact
daemon bytes. The r39 package carries the daemon `597d6ad7…`
(go1.27.4, rebuilt twice from `1a9c605b`), **which zq3-r39 qualified
on f3; this step qualifies it again** (zq3-r39 qualified `597d6ad7…`, zq3-r38 the r38
daemon `8c936d1e…`, zq3-r36 and zq3-r37 the r35 daemon `dd18f811…`, zq3-r33 and zq3-r34 the r32
daemon `b7b884b6…`, zq3-r30 and zq3-r31 `26d1f3a7…`); every run
qualifies its daemon. The check needs
`--check-process-observer` on this run's staged copy under the
bounded host guard (the run plan's daemon row; xz3-20261216-r39 README).
These lines must pass before anything else changes on the host.

The staged daemon runs its read-only qualification once:
- under the native guard's host profile (Rocky pinned, 60 s, 512 MiB);
- as root through `doas`, the credentials `runtime-guard.py` later starts it
  with;
- before setup, while `/dev/fd` is still devfs, which this check does not
  need (the f44 run passed on devfs too).

It reads no config, starts no child and mounts nothing. Each line on its own:

```bash
# ==== BEGIN Phase-4 block 4 (run each line on its own) ====
p4ok && pneed p4-unsupported-run p4-unsupported-test && f3 "$NG --stage process-observer $R/bin/hfs-controlled-runtime --check-process-observer" | tee $E/p4-process-observer-guard.json
f3 "doas -n cat /var/tmp/hfs-20261216-zq3r40-fdq/checks/process-observer/stdout" > $E/p4-process-observer.json
f3 "doas -n cat /var/tmp/hfs-20261216-zq3r40-fdq/checks/process-observer/stderr" > $E/p4-process-observer.stderr
python3 -I -B $D/sh/p4-observer.py $E/p4-process-observer-guard.json $E/p4-process-observer.json $E/p4-process-observer.stderr | tee $E/p4-process-observer-check.json
pgrant p4-observer fields $E/p4-process-observer-check.json pass=true
# ==== END Phase-4 block 4 ====
```

Pass criteria (`p4-observer.py`, `"pass": true`, exit 0):
- the guard ran exactly `$R/bin/hfs-controlled-runtime
  --check-process-observer`, with `error` null and child exit 0;
- stderr is empty;
- stdout is one `homelabfs-process-observer/1` record with `platform`
  `freebsd/amd64`, `executable` the staged path, **`sha256` `597d6ad7…`** and
  `publication` null;
- `uid` 0 and `gid` 0 (the gid among `groups`), a positive `pid`, an
  `incarnation` `freebsd:<pid>:…` and a positive `text_vnode`.

zq3-r5 to zq3-r31 passed exactly these criteria as root (uid/gid 0,
groups `[0, 0, 5]`; zq3-r30 and zq3-r31 for `26d1f3a7…`, zq3-r33 and
zq3-r34 for `b7b884b6…`; zq3-r36 and zq3-r37 for `dd18f811…`; zq3-r38 for `8c936d1e…`; zq3-r39 for `597d6ad7…`). zq3-r34's real records, renamed to zq3-r40 and
to this daemon, **pass** this check; renamed but with their own daemon
`b7b884b6…`, with the r35 daemon `dd18f811…` or with the r38 daemon `8c936d1e…`, they fail on the `sha256` only, and unrenamed also on the
staged path and the guard argv (README, helper tests).

**Failure: stop before Phase 5**, so Rocky is never stopped. Nothing is
selected yet, the window is not set up and no observer key exists. Keep
`checks/process-observer` on f3 as evidence, run U2 (`rocky "$K remove
$KP"`) while Rocky runs, then Phase-1a block 2 (f3 modules on an early
stop: both are absent since Phase 1a), then Phase 12 block 3 (the
operator key copy removal), record and report: the daemon is not
qualified on this f3 boot, and no runtime may start with it. Only a guard refusal before the child
started (receipt `exit` null, `error` naming a guard bound such as the
free-page floor) may be retried, once, as `--stage process-observer-2`, behind
`p4ok &&`, after recording the cause. A child exit other than 0 or a record mismatch is never
retried.

Steps 2-4 (A5): setup, qualify (under the guard), fusefs. The root-private
parent `/var/tmp/hfs-fdescfs-windows` exists (`root wheel` `0700`, with
`zq3-r1`, `zq3-r1.refused-setup-1`, `zq3-r2` to `zq3-r13`); it is checked
here, never created. `setup` refuses an existing run directory:

```bash
# ==== BEGIN Phase-4 block 5 (run each line on its own) ====
f3 "doas -n stat -f '%Sp %Su %Sg %N' /var/tmp/hfs-fdescfs-windows"   # drwx------ root wheel /var/tmp/hfs-fdescfs-windows
f3 "doas -n test ! -e /var/tmp/hfs-fdescfs-windows/zq3-r40 && echo absent" > $E/p4-window-absent.txt   # must print absent
pgrant p4-window-absent lines $E/p4-window-absent.txt absent
W="$R/bin/fdescfs-window.py --inspector $R/bin/hfs-controlled-runtime --plan $R/records/fdescfs-plan.json --plan-sha256 $WP --directory /var/tmp/hfs-fdescfs-windows/zq3-r40"
p4ok && pneed p4-observer p4-plan p4-window-absent && rcsave p4-window-setup f3 "doas -n /usr/local/bin/python3.12 -I -B $W setup"
pgrant p4-setup rc $E/p4-window-setup.rc
p4ok && pneed p4-setup && f3 "$NG --stage qualify /usr/local/bin/python3.12 -I -B $W qualify" | tee $E/p4-window-qualify.txt
pgrant p4-qualify fields $E/p4-window-qualify.txt error=null exit=0
f3 "doas -n $R/bin/hfs-controlled-runtime --check-descriptor-exec" | tee $E/p4-check-descriptor-exec.txt   # must report fdescfs, supported
pgrant p4-descriptor fields $E/p4-check-descriptor-exec.txt mount_type='"fdescfs"' supported=true
p4ok && pneed p4-setup p4-qualify p4-descriptor && f3 'kldstat; kldstat -q -n fusefs || doas -n kldload /boot/kernel/fusefs.ko; kldstat' | tee $E/p4-fusefs.txt
# ==== END Phase-4 block 5 ====
```

Disclosed: fdescfs and fusefs stay loaded until f3 reboots (or a later
approved unload). If setup or qualify refuses and a reviewed fix follows,
resume as zq3-r1 did: keep the refused window directory under a new name
(`zq3-r40.refused-setup-1`, via `printf … | f3 doas -n sh -s`), and rerun
step 0 and the window plan fill with `-resume` names (`p4-*-resume.*`, `--out
$D/fdescfs-plan-resume`, remote `$R/records/fdescfs-plan-resume.json`, `WP`
and `W` pointing at it). The rename (`p4ok && printf … | f3 doas -n sh
-s`), the new plan's write and every rerun guard or host change start
with `p4ok &&`; `memgate p4` is not run again. The plan's expiry also forces this refill after a
pause of more than 55 minutes.

Step 5 (A6), run-only observer key:

```bash
# ==== BEGIN Phase-4 block 6 (run each line on its own) ====
p4ok && pneed p4-setup p4-qualify p4-descriptor && f3 "doas -n test ! -e $R/observer/id_ed25519 && doas -n ssh-keygen -q -t ed25519 -N '' -C hfs-zq3-zq3-r40-observer -f $R/observer/id_ed25519"
f3 doas -n cat $R/observer/id_ed25519.pub > $E/observer-id_ed25519.pub
p4ok && pneed p4-setup p4-qualify p4-descriptor && rocky '(umask 077; cat > /root/hfs-zq3-zq3-r40-incoming/id_ed25519.pub)' < $E/observer-id_ed25519.pub
p4ok && pneed p4-setup p4-qualify p4-descriptor && okpin && rocky '/usr/bin/python3.9 -I -B - enrol --run-id zq3-r40 --public-key /root/hfs-zq3-zq3-r40-incoming/id_ed25519.pub --observer-sha256 2e1449dd153b83d5a110ce439e0d0754125412a20f8d15d07f7ad4122a3098aa --python /usr/bin/python3.9 --python-sha256 f52d9accf11772abe1bc01c42e8cee395cebbd7d80a428128016d9f08582ae1a --expect-sha256 48ca90841690aedffaaaceed6ecf8aabf3bc611264c944e8c10f1d4cb7d3a5f7' < $S/tools/lab/retained9p/observer_key.py | tee $E/p4-observer-enrol.json   # R29-3: the live two-key file (paul@zen kept); observer_key.py refuses any other hash and appends one line
EA=$(jf $E/p4-observer-enrol.json after_sha256); echo "$EA"   # authorized_keys after enrolment; needed in Phase 11
# 025 rehearsal, phase-probe leg (Run-sheet passes, verbatim with this fill's pins; right after the enrol line, before Phase 5; about 10 s; tool timeout >= 300 s)
p4ok && f3 "doas -n sh -c 'umask 277; test ! -e $R/rehearsal-installed.py && cat > $R/rehearsal-installed.py'" < $S/internal/controlledruntime/probe/installed.py
p4ok && f3 "doas -n /usr/local/bin/python3.12 -I -B - phase-probe --ssh /usr/bin/ssh --ssh-sha256 6a9e5573eda7dfaef1addf1b199872fe41af2027ef19430d4aa7e0a7919a369b --known-hosts $R/observer/rocky-known_hosts --known-hosts-sha256 d7b158e84b5778bde292b1764c77cde8ae841b1f442a9557148c02c943c50ba5 --identity $R/observer/id_ed25519 --probe $R/rehearsal-installed.py --probe-sha256 a9854c20c36c68fa80d661afb91d7c3b94496718b396ce04776072bd5a8d84f8 --output $R/rehearsal-probe" < $S/tools/lab/retained9p/rehearsal.py > $E/p4-rehearsal.json; echo rc=$?   # rc=0 and "verdict": "pass" required; otherwise the Phase 5x abort (observer key removed on Rocky and f3), no window
pgrant p4-rehearsal fields $E/p4-rehearsal.json verdict='"pass"' window_blocked=false
# ==== END Phase-4 block 6 ====
```

The private key never leaves f3. Failure (U2 and the key removal need no
pass; the window restore needs `p11-unmounted`, pu4): nothing unloaded; U2
the unselected kernel; restore the window with the block below, and only
if `setup` ran (otherwise there is no window: skip the block); remove the
observer key if it was enrolled (execution notes); then Phase 12 block 3
(the operator key copy removal), last.

```bash
# ==== BEGIN Phase-4 block 7 (failure path only, never in a passing run; run each line on its own) ====
# 8. native FUSE mount: check, unmount if listed, then always recheck; the recheck grants p11-unmounted (pu4, R29-5). Before the launch nothing is mounted: both print no-native-mount and the unmount line is skipped
f3 "mount -p | grep -E '[[:space:]]$R/runtime/mnt[[:space:]]' || echo no-native-mount" | tee $E/p11-native-check.txt
f3 "doas -n umount $R/runtime/mnt"; echo rc=$?   # only if step 8's check listed it; busy or error (rc not 0): stop and preserve
f3 "mount -p | grep -E '[[:space:]]$R/runtime/mnt[[:space:]]' || echo no-native-mount" > $E/p11-native-recheck.txt; cat $E/p11-native-recheck.txt   # always, after the unmount, or after a check that printed no-native-mount
pgrant p11-unmounted lines $E/p11-native-recheck.txt no-native-mount   # "pass p11-unmounted" required before the restore; a STOP: the mount is still listed (or f3 gave no answer): run step 8's unmount, then the recheck and this line again
# 10. window restore: only with p11-unmounted; it prints nothing on success and can be dispatched only once per run
pneed p11-unmounted && f3 "doas -n /usr/local/bin/python3.12 -I -B $W restore" | tee $E/p11-window-restore.txt
f3 "doas -n cat /var/tmp/hfs-fdescfs-windows/zq3-r40/restoration-summary.json" | tee $E/p11-restoration-summary.json   # the restore's real outcome: "mount_restored": true
# ==== END Phase-4 block 7 ====
```

## Phase 5: pre-stop rechecks, memory, one-shot select and stop Rocky (A1, A3; about 6 min)

Step 0, **nightly-upgrade gate** (B, N1; R1's rules in `sh/n1-gate.py` plus
the stamp rule), before anything else in Phase 5 and so before Rocky is
stopped:

```bash
# ==== BEGIN Phase-5 block 1 (run each line on its own) ====
python3 -I -B $D/sh/n1-gate.py gate $E/p1-rocky.txt $E/p1-upgrade.txt $E/p1-upgrade.json | tee $E/p5-nightly-gate.txt; echo rc=${PIPESTATUS[0]}
# ==== END Phase-5 block 1 ====
```

It prints `nightly-gate: GO` and `rc=0` only if Phase 1 (`p1-rocky.txt`)
ran after the last 00:55 Rocky-local upgrade, it is at least 35 minutes after
that upgrade, it is not later than 23:25 Rocky-local = 21:25 UTC (00:55
minus 90 minutes, the budget from Phase 5 to the end of Phase 12; the
latest GO is 21:25 UTC on the run day), and the Phase 1 stamp
(`p1-upgrade.txt`) is the local date of the last 00:55 (that day's run had
stamped), and Phase 1's recorded `dnf_unchanged` is `true` and still
matches its record. The gate only admits the start: from Phase 8 on, the in-run
cutoff applies (no new case or step after 22:15 UTC on the run day; Phase
11 step 5's guest poweroff before 22:45 UTC; see the top of Phase 8), and
so does the guard budget (Phase 10).
**`STOP` (`rc=1`; the `rc`
is the check's own, not `tee`'s): do not proceed.** Abort cleanly while Rocky still runs its stock kernel: nothing
is selected yet. Each on its own line: remove the observer key on Rocky
(`okpin && rocky "/usr/bin/python3.9 -I -B - remove --run-id zq3-r40
--expect-sha256 $EA" < $S/tools/lab/retained9p/observer_key.py | tee
$E/p5-abort-observer-remove.json`), then on f3 with Phase 11 step 9's plain
literal line; U2 (`rocky "$K remove $KP"`); restore the window with the
block below (step 8's lines first, then the gated `$W restore` line and
the `restoration-summary.json` line; pu4); then, last, Phase 12 block 3
(the operator key copy removal).
Record the gate output and the abort in the run log. A new attempt
starts at step 1 of the header's order.

```bash
# ==== BEGIN Phase-5 block 1a (nightly-gate abort only, never in a passing run; run each line on its own) ====
# 8. native FUSE mount: check, unmount if listed, then always recheck; the recheck grants p11-unmounted (pu4, R29-5). Before the launch nothing is mounted: both print no-native-mount and the unmount line is skipped
f3 "mount -p | grep -E '[[:space:]]$R/runtime/mnt[[:space:]]' || echo no-native-mount" | tee $E/p11-native-check.txt
f3 "doas -n umount $R/runtime/mnt"; echo rc=$?   # only if step 8's check listed it; busy or error (rc not 0): stop and preserve
f3 "mount -p | grep -E '[[:space:]]$R/runtime/mnt[[:space:]]' || echo no-native-mount" > $E/p11-native-recheck.txt; cat $E/p11-native-recheck.txt   # always, after the unmount, or after a check that printed no-native-mount
pgrant p11-unmounted lines $E/p11-native-recheck.txt no-native-mount   # "pass p11-unmounted" required before the restore; a STOP: the mount is still listed (or f3 gave no answer): run step 8's unmount, then the recheck and this line again
# 10. window restore: only with p11-unmounted; it prints nothing on success and can be dispatched only once per run
pneed p11-unmounted && f3 "doas -n /usr/local/bin/python3.12 -I -B $W restore" | tee $E/p11-window-restore.txt
f3 "doas -n cat /var/tmp/hfs-fdescfs-windows/zq3-r40/restoration-summary.json" | tee $E/p11-restoration-summary.json   # the restore's real outcome: "mount_restored": true
# ==== END Phase-5 block 1a ====
```

Step 1, pre-stop rechecks (B, g54, zq3-r1 R5). In zq3-r1 an external f3
power-off during a pause restarted Rocky and dropped the window, and select
and stop then ran on the new instance. These compare with the Phase 1 facts:

```bash
# ==== BEGIN Phase-5 block 2 (run each line on its own) ====
hpin
f3 'sysctl -n kern.boottime' > $E/p5-boottime.txt              # expect: { sec = 1796721150, usec = 836058 } Tue Dec  8 11:12:30 2026
f3 'env TZ=UTC ps -p 19070 -o lstart=' > $E/p5-rocky-lstart.txt  # expect: Wed Dec 16 14:42:11 2026
f3 "doas -n /usr/local/bin/python3.12 -I -B $R/bin/fdescfs-window.py facts --inspector $R/bin/hfs-controlled-runtime" > $E/p5-facts.json
f3 doas -n cat /var/tmp/hfs-fdescfs-windows/zq3-r40/owned.json > $E/p5-owned.json
python3 -I -B $D/sh/p5-recheck.py $E/p5-boottime.txt $E/p5-rocky-lstart.txt $E/p5-facts.json $E/p5-owned.json | tee $E/p5-recheck.json
f3 'doas -n vm list; swapinfo -k' | tee $E/p5-iom-swap.txt     # every VM but rocky (iom1-3, any iormesh k3s VM) must show Stopped; swap 0 used (Phase 0b skipped at 0 used or cycled it before Phase 1; Phase 6 decides)
f3 'doas -n ls /dev/vmm' | tee $E/p5-vmm.txt     # must list exactly rocky (catches a VM vm-bhyve does not manage)
p5pass 1 p5
# ==== END Phase-5 block 2 ====
```

Since the zq3-r32 fill: if any iormesh VM (iom1-3 or a k3s test VM) is not `Stopped`, or
`/dev/vmm` lists anything besides `rocky` (a bhyve VM that vm-bhyve does
not manage, such as an iormesh one, would not show in `vm list`), this is a
failed recheck: stop before step 2 (nothing is selected yet; abort as for a
failed step 1 below) and coordinate with the iormesh session; never stop or
start it from this sheet (the memory bar assumes them all stopped).

`p5-recheck.py` passes (exit 0, `"pass": true`) only if the boot time (also
the `boot` field of `facts`) and the UTC lstart equal the values above, and
the parsed `descriptor` of `facts` equals the parsed `owned.json` (a
supported `fdescfs` report with the owned FSID).

Step 1a, memory pre-estimate (B) and the disk-level reference:

```bash
# ==== BEGIN Phase-5 block 3 (run each line on its own) ====
f3 'doas -n vm list; swapinfo; zfs list -t snapshot -o name,guid -s creation zroot/bhyve/rocky | tail -1' > $E/p5-prestop.txt
f3 'sysctl -n hw.pagesize vm.stats.vm.v_free_count vm.stats.vm.v_inactive_count vm.stats.vm.v_active_count vm.stats.vm.v_laundry_count vm.stats.vm.v_wire_count kstat.zfs.misc.arcstats.size kstat.zfs.misc.arcstats.c_min; ps -p 19070 -o rss=' > $E/p5-mem.txt
python3 -I -B $D/sh/p5-estimate.py $E/p5-mem.txt | tee $E/p5-estimate.json
# ==== END Phase-5 block 3 ====
```

`p5-estimate.py` prints two estimates of what Phase 6 will measure. The
zq3-r2 sheet's `rss_based` one, free + inactive + (ARC − `c_min`) + Rocky's
bhyve RSS, is **pessimistic**: on f3 Rocky's guest memory shows as Active
pages, not in the bhyve RSS. The better estimate is `active_based` = free +
inactive + (ARC − `c_min`) + Active. It is an upper bound, because
v_active_count also holds the host's own Active pages. zq3-r3 measured
`active_based` 15.14 GB here (margin 0.38 GB), zq3-r4 15.19 GB (margin
0.43 GB), zq3-r5 15.23 GB (margin 0.46 GB), zq3-r6 15.22 GB (margin
0.45 GB), zq3-r7 15.23 GB (margin 0.47 GB), zq3-r8 15.22 GB (margin
0.45 GB), zq3-r9 15.24 GB (margin 0.48 GB), zq3-r10 15.27 GB (margin
0.51 GB), zq3-r11 15.14 GB (margin 0.37 GB), zq3-r12 15.22 GB
(margin 0.45 GB) and zq3-r13 15.21 GB (margin 0.45 GB); all eleven
drained (zq3-r14: 0.22 GB margin, step 1b freed about 0.28 GB,
Phase 6 margin 0.41 GB; zq3-r15: 0.35 GB margin, step 1b freed about
0.14 GB, Phase 6 margin 0.42 GB; zq3-r16: 0.37 GB margin, step 1b freed
about 0.12 GB, Phase 6 margin 0.41 GB; zq3-r17: only 0.017 GB margin, step
1b freed about 0.43 GB, Phase 6 margin 0.38 GB; zq3-r18: margin −1.25 GB
after its swap clearing put Rocky's pages in laundry (1.09 GB), step 1b
freed about 0.53 GB, Phase 6 margin 0.26 GB; zq3-r19: margin −1.28 GB
after its swap clearing (0.99 GB laundry), step 1b freed about 0.78 GB,
Phase 6 margin 0.37 GB; zq3-r20, with no swap clearing: margin
+0.26 GB, step 1b freed about 0.18 GB, Phase 6 margin 0.37 GB; zq3-r21:
margin +0.14 GB, step 1b freed about 0.23 GB, Phase 6 margin 0.29 GB;
zq3-r22: margin +0.15 GB, step 1b freed about 0.20 GB, Phase 6 margin
0.28 GB; zq3-r23: margin +0.09 GB, step 1b freed about 0.24 GB, Phase 6
margin 0.26 GB; zq3-r24: margin +0.17 GB, step 1b freed about 0.16 GB,
Phase 6 margin 0.26 GB; zq3-r25: margin +0.17 GB, step 1b freed about
0.16 GB, Phase 6 margin 0.25 GB; zq3-r26: margin +0.18 GB, step 1b freed
about 0.14 GB, Phase 6 margin 0.25 GB; zq3-r27: margin +0.10 GB, step 1b
freed about 0.22 GB, Phase 6 margin 0.24 GB; zq3-r29's attempt 4:
drained once, the re-estimate after it +0.24 GB, Phase 6 margin
0.14 GB; zq3-r30, after its Phase 0b swap cycle: drained once, the
re-estimate after it −0.47 GB, Phase 6 margin 0.41 GB; zq3-r31, after
its Phase 0b skip: see its record; zq3-r33 and zq3-r34, after their
skips: see their records). At 18:09Z on 2026-12-16 (f3 up almost 8 days,
Rocky up 3 h 27 min since zq3-r39's restore, iom1-3 stopped)
free was 9.53 GB, inactive 1.53 GB, active 0.42 GB, wired 4.97 GB, ARC
4.21 GB (`c_min` 0.53 GB) and no swap in use.
These are recorded facts only: the iormesh session runs its VMs on f3 at
times, so Phase 5 measures afresh. **`active_based` was +0.29 GB at the
zq3-r35 refresh's facts** (not recomputed at this fill) (15,057,875,600 bytes against the bar's 14,763,950,080;
`p5-estimate.py` on the facts' reading, with laundry and Rocky's RSS set
to 0: `active_based` uses neither). So `short_of_bar` is false and
`drain_recommended` true: expect the one drain. The run's reading will
differ from this one.

**What a negative estimate does here:** nothing stops at this point.
`p5-estimate.py` always exits 0 and prints `"short_of_bar": true` and
`"drain_recommended": true`. So step 1b drains once, and step 1c then
takes one more estimate and says what a short one means (GO condition
3). Steps 2-3 then select the test kernel and stop Rocky. **Phase 6 is
the only check of the bar that a pass enforces, after Rocky has
stopped.** As step 1b already drained, Phase 6 does not drain again. **If
its bar fails, the recovery is U3**: the test kernel boots once under the
normal config, then Rocky reboots to stock. zq3-r18 and zq3-r19 started
at −1.25 and −1.28 GB, drained and passed Phase 6 by 0.26 and 0.37 GB,
after a swap clearing; zq3-r30 read −0.47 GB after its swap cycle and
drain and passed Phase 6 by 0.41 GB. This is separate from the
Phase 1/4 memory check: passing that says nothing about this bar.

**Drain decision.** Read it before step 1b:

```bash
# ==== BEGIN Phase-5 block 3a (local; run each line on its own) ====
jf $E/p5-estimate.json drain_recommended   # True: run block 4 once; False: do not run block 4; record either in the run log; anything else: stop
# ==== END Phase-5 block 3a ====
```

It must print exactly `True` or `False`. Any error or other output means
the value is missing: the run stops, with the step 1 failure path below.

Step 1b, drain the UMA caches (A1, from zq3-r2 R2-1), **only if**
`p5-estimate.json` shows `"drain_recommended": true`, which means
`active_based` is short of the Phase 6 bar or within 1 GiB of it. Record the
decision in the run log either way. Each line on its own:

```bash
# ==== BEGIN Phase-5 block 4 (run each line on its own) ====
f3 sh -s < $D/sh/p5-uma-stat.sh > $E/p5-uma-before.txt
p5ok drain && printf 'sysctl debug.uma_reclaim=2\n' | f3 doas -n sh -s | tee $E/p5-uma-reclaim.txt
f3 sh -s < $D/sh/p5-uma-stat.sh > $E/p5-uma-after.txt
# ==== END Phase-5 block 4 ====
```

`p5-uma-stat.sh` records pagesize, free, wired, inactive and active pages
and `uma_free_bytes` (item size × free items over `vmstat -z`). Expect free
pages to rise and wired pages and `uma_free_bytes` to fall. In zq3-r2 free
rose by 2.2 GB; in zq3-r3 the drain freed about 0.23 GB, in zq3-r4 about
0.18 GB, in zq3-r5 about 0.15 GB, in zq3-r6 about 0.17 GB, in zq3-r7 about
0.15 GB, in zq3-r8 about 0.19 GB, in zq3-r9 about 0.16 GB, in zq3-r10
about 0.13 GB, in zq3-r11 about 0.20 GB, in zq3-r12 about 0.12 GB and in zq3-r13 about 0.12 GB. The drain is the same
reclaim the pagedaemon runs under pressure, done now so that free pages are on
hand for Phase 6. **Never cap `vfs.zfs.arc_max`:** in zq3-r2 the freed ARC
stayed in UMA caches, so free pages did not rise, and the cap was reverted at
once.

**Failure in step 1** (any recheck differs): stop before step 2. Nothing is
selected, so `next_entry` is still empty (confirm with `grub2-editenv - list`
once Rocky answers; the `rocky_kernel.py` state journal shows no select) and
U1 is not needed. Remove the observer key (execution notes). **Both cases
end with Phase 12 block 3** (the operator key copy removal), after
everything below. Two cases (run plan, Phase 5):

- f3 booted since Phase 1 (boot time differs): the window mount and modules
  are gone. Record the retained window directory by hand (`fdescfs-window.py`
  has no action for a vanished mount): `f3 "doas -n ls -la
  /var/tmp/hfs-fdescfs-windows/zq3-r40"` and
  `f3 "doas -n tar -c -f - -C /var/tmp/hfs-fdescfs-windows zq3-r40" >
  $E/f3-window-evidence-vanished.tar`. Rocky has AUTO yes, so it normally runs
  again: then U2. If it is down, check the PoC share (`f3 'ls -ld
  /var/tmp/homelabfs-9p-poc/share'`, risk R6), start it normally
  (`$S/tools/lab/vms.sh --approved-action start-rocky`), then U2.
- Otherwise (same boot, Rocky runs, a PID/lstart or mount mismatch): inspect
  and stop; U2, then restore the window only if `facts` still shows the
  owned FSID: block 8's step 5 lines below, in order (the `facts` read,
  the two `mount_id` lines, step 8's four lines, then the gated `$W
  restore` line and the summary line; pu4). Never the restore line alone.

**Step 1c, the re-estimate after the drain (B, read-only; GO condition
3).** Run this block only if block 4 ran (a drain). If block 3a printed
`False`, skip it and write "no drain, no re-estimate" in the run log.

```bash
# ==== BEGIN Phase-5 block 4a (step 1c; only after block 4 ran; run each line on its own) ====
f3 'sysctl -n hw.pagesize vm.stats.vm.v_free_count vm.stats.vm.v_inactive_count vm.stats.vm.v_active_count vm.stats.vm.v_laundry_count vm.stats.vm.v_wire_count kstat.zfs.misc.arcstats.size kstat.zfs.misc.arcstats.c_min; ps -p 19070 -o rss=' > $E/p5-mem-2.txt
python3 -I -B $D/sh/p5-estimate.py $E/p5-mem-2.txt | tee $E/p5-estimate-2.json
jf $E/p5-estimate-2.json short_of_bar   # False: go on; True: go on (Paul's answer (b), which stands; the rule below); anything else: stop (step 1 failure path)
test -e $E/p0b-swap.rc && echo p0b-cycled || echo p0b-skipped   # local: which path Phase 0b took in this run; recorded only, the rule below no longer depends on it
# ==== END Phase-5 block 4a ====
```

These are block 3's two lines again, into new files (zq3-r30's and
zq3-r31's operators used the same names), and two local reads. Nothing here changes a host.
Write `active_based`, its margin against the bar and both printed values
into the run log.

**The rule: Paul confirmed it for zq3-r31 on 2026-12-11 21:19 UTC and
extended it to the swap-skip path** (its GO answer (b): the memory rule
yes, a short Phase 5 re-estimate does not stop the run, Phase 6 stays the
hard gate), **confirmed it for zq3-r33 (GO of 2026-12-13 18:07 UTC) and
for zq3-r34 (advance GO, answer (b)); the answer stands for zq3-r40
under the standing approval, once this fill's review passes.** It started
as zq3-r30's practice, which Paul allowed for that run only ("if we use
swap is fine as long as it is not OOMing"):

- **`False`:** the estimate reaches the bar. Go on to steps 2-3.
- **`True`, after either Phase 0b path (`p0b-cycled` or
  `p0b-skipped`):** **the run goes on; Phase 6 is the hard gate.** A
  re-estimate that is short of the bar does not stop the run. After a
  cycle the reason is known: the cycle pages memory back in as laundry,
  and `active_based` does not count laundry pages, so it reads low
  (zq3-r30 was short by 471,912,648 bytes here and passed Phase 6 by
  413,060,848). After the skip no swap cycle explains a shortfall, and
  Paul's extension lets the run go on all the same. Record the shortfall
  and the printed path. If Phase 6's bar then fails, the recovery is U3,
  as before.

**Paul's answer (b) was yes** (zq3-r34's advance GO of 2026-12-13
20:14Z; it stands), so zq3-r29's rule (a `True` stops before `select`)
does not apply to zq3-r40. Before this fill's review has passed nothing
in this sheet runs at all.

Never drain a second time here, never free memory in another way, and
never lower the bar.

Steps 2-3, select and stop (review round 3).

**`tee` hides exit codes.** A line that ends in `| tee FILE` exits 0 even
when its command fails, so **a failed `select` line exits 0**. Judge a
saved result only by its contents; an empty, missing, incomplete or
malformed one fails. An `rc=` counts only where the line prints
`${PIPESTATUS[0]}`, or `$?` with no pipe. **Since lq4 a failed check also
stops the later host change by itself:** the drain needs `p5ok drain`,
`select` needs `p5ok select` (Checklist A's passes) and `stop-rocky`
needs `p5ok stop` (Checklist B's); each runs at most once. The checklists
stay operator checks as well. Write each result in the run log before the
next line.

**Stop rules:**
- run `select` only after everything in Checklist A holds, and **never
  run it again in the same run**;
- **run `stop-rocky` only after every check in Checklist B passes**, even
  though `select` prints a `next_action` that says to stop Rocky
  immediately.

**Checklist A, before `select`:**
- **`unsupported-before` passed, not skipped:** the guard's file has
  `"error": null` and `"exit": 0`. The run log shows that this attempt's
  block 3 read printed `native-unsupported-test: PASS` and `rc=0`, and
  its saved `p4-unsupported-before.stdout` still holds exactly the three
  lines in the Phase 4 rule (a retry has its own two files);
- every check from Phases 0 to 4 passed, as the run log shows. That
  includes both points of `unsupported-before`'s rule, and step 1a (`p4-process-observer-check.json` with `"pass": true`);
- `p5-nightly-gate.txt` says `nightly-gate: GO`, **and** its line printed
  `rc=0`;
- `p5-recheck.json` is one JSON object in which all six fields are `true`:
  `boottime_equal`, `facts_boot_equal`, `rocky_lstart_equal`,
  `descriptor_equals_owned`, `owned_supported_fdescfs` and `pass`;
- `p5-iom-swap.txt` has both tables. `rocky` is `Running (19070)`, every
  other VM is `Stopped`, and each swap device shows `Used` 0;
- `p5-vmm.txt` holds exactly one line, `rocky`;
- block 3a printed `True` and block 4 ran once, or it printed `False` and
  the run log says that no drain was needed;
- **step 1c allows it (GO condition 3, GO question (b)):** no drain
  was needed; or block 4a's `short_of_bar` line printed `False`, or
  `True` (Paul's answer (b), which stands; after either Phase 0b
  path; a `True` is recorded with its shortfall, and Phase 6 stays the
  hard gate). A missing or
  malformed value (any other output), stops before `select` (step 1's
  failure path);
- **no iormesh series is active in Rocky** (block 5's first line: Phase
  0's read-only check again, `rc=0` and a last line `iormesh-check:
  clean`), and the run log holds the iormesh session's agreement to this
  window.

**Right before `select`**, repeat the gate, the rechecks and the VM checks
into new files:

```bash
# ==== BEGIN Phase-5 block 5 (Checklist A, repeated; run each line on its own) ====
hpin && rocky 'bash -s' < $S/tools/lab/rocky-iormesh-check.sh | tee $D/p5-iormesh-$(date -u +%Y%m%dT%H%M%SZ).txt; echo rc=${PIPESTATUS[0]}   # read-only; rc=0 and a last line "iormesh-check: clean" required; rc=1: a FINDING line names it, do not go on to GO (Phase 0) or select (Phase 5): report and coordinate; any other rc: Rocky gave no answer, not checked
pgrant p5-drain drain $E/p5-estimate.json $E/p5-uma-before.txt $E/p5-uma-reclaim.txt $E/p5-uma-after.txt
python3 -I -B $D/sh/n1-gate.py gate $E/p1-rocky.txt $E/p1-upgrade.txt $E/p1-upgrade.json | tee $E/p5a-nightly-gate.txt; echo rc=${PIPESTATUS[0]}   # nightly-gate: GO and rc=0
f3 'sysctl -n kern.boottime' > $E/p5a-boottime.txt
f3 'env TZ=UTC ps -p 19070 -o lstart=' > $E/p5a-rocky-lstart.txt
f3 "doas -n /usr/local/bin/python3.12 -I -B $R/bin/fdescfs-window.py facts --inspector $R/bin/hfs-controlled-runtime" > $E/p5a-facts.json
f3 doas -n cat /var/tmp/hfs-fdescfs-windows/zq3-r40/owned.json > $E/p5a-owned.json
python3 -I -B $D/sh/p5-recheck.py $E/p5a-boottime.txt $E/p5a-rocky-lstart.txt $E/p5a-facts.json $E/p5a-owned.json | tee $E/p5a-recheck.json   # all six fields true
f3 'doas -n vm list; swapinfo -k' | tee $E/p5a-iom-swap.txt   # rocky Running (19070), every other VM Stopped, swap used 0
f3 'doas -n ls /dev/vmm' | tee $E/p5a-vmm.txt   # exactly rocky
p5pass A p5a
# ==== END Phase-5 block 5 ====
```

Each result must pass by the same rules as above. If anything then delays
`select`, repeat the whole block with new names (`p5a2-…`).

**If A fails, do not run `select`.** Use the failure path of the check or
phase that failed. For Phase 5, that is step 0's `STOP` path (nightly
gate) or "Failure in step 1" (everything else). After Phase 4 step 5, the
observer key is also removed on Rocky and f3 (execution notes). Every
such path ends with Phase 12 block 3 (the operator key copy removal).

```bash
# ==== BEGIN Phase-5 block 6 (select, once; only after Checklist A) ====
p5ok select && rocky "$K select $KP" | tee $E/p5-select.json        # exits 0 even if select fails (tee): go on to Checklist B, never straight to stop-rocky
# ==== END Phase-5 block 6 ====
```

**Checklist B, after `select` and right before `stop-rocky`:**

```bash
# ==== BEGIN Phase-5 block 7 (Checklist B; run each line on its own) ====
jf $E/p5-select.json step                     # exactly: select
jf $E/p5-select.json state next_entry         # exactly the same as the next line, and not empty
jf $E/p3-kernel-install.json entry_id         # this run's test kernel entry
jf $E/p5-select.json state default_kernel     # exactly: /boot/vmlinuz-5.14.0-741.35.1.el9_9.x86_64
jf $E/p5-select.json state saved_entry        # exactly the stock entry after saved_entry= in p3-kernel-check.txt, and not empty
python3 -I -B $D/sh/n1-gate.py gate $E/p1-rocky.txt $E/p1-upgrade.txt $E/p1-upgrade.json | tee $E/p5b-nightly-gate.txt; echo rc=${PIPESTATUS[0]}   # nightly-gate: GO and rc=0
f3 'env TZ=UTC ps -p 19070 -o lstart=' > $E/p5b-rocky-lstart.txt   # exactly: Wed Dec 16 14:42:11 2026
f3 'doas -n vm list; swapinfo -k' | tee $E/p5b-iom-swap.txt   # rocky Running (19070), every other VM Stopped, swap used 0
f3 'doas -n ls /dev/vmm' | tee $E/p5b-vmm.txt   # exactly rocky
p5pass B p5b
# ==== END Phase-5 block 7 ====
```

Every line must give exactly what its comment says. A `jf` error fails B.
The last four follow Checklist A's rules, and `p5b-rocky-lstart.txt` must
hold exactly that start time. **If there is a pause** before `stop-rocky`,
repeat those four with new names (`p5b2-…`).

**If any check in B fails, do not run `stop-rocky`:**
1. **If Rocky, f3 or the window changed unexpectedly, stop and inspect
   before anything else.** `next_entry` may still be set: record that. If
   Rocky has already stopped, the path for that state is U3, under its own
   conditions (Recovery). **"Failure in step 1" never applies after
   `select`:** it assumes an empty `next_entry`. After an f3 reboot, Rocky
   may have started the test kernel by itself; U1 and U2 never run on it.
2. **Otherwise, and only while Rocky runs its stock kernel, run U1.** The
   line before U1 must show `"release": "5.14.0-741.35.1.el9_9.x86_64"`;
   its `"ok"` may be `false` only because `next_entry` is set. After U1
   (`rc=0`), `p5x-after-u1.txt` must show:
   - `"ok": true` and `"problems": []`;
   - an empty `next_entry`, in the JSON and in the GRUB list (or no
     `next_entry` line there);
   - `default_kernel` and the last `grubby` line exactly
     `/boot/vmlinuz-5.14.0-741.35.1.el9_9.x86_64`;
   - `saved_entry` equal to the stock entry in `p3-kernel-check.txt`, in
     the JSON and in the GRUB list.

   **Anything else: stop and inspect. Do not run U2.**
3. **Remove the observer key**, from Rocky with `EA`
   (`"restored_pre_run": true`), then from f3 (only `rocky-known_hosts`
   left).
4. **Run U2.** Its output must be one JSON object with `"step": "remove"`.
5. **Read window `facts` into a new file. Restore the window only if both
   `mount_id` lines print the same non-empty value: this run's FSID.**
   Then run step 8's four lines (5a; pu4): the restore line needs their
   `p11-unmounted` pass and does nothing without it. Then
   the summary must have `"mount_restored": true`. With any other FSID, or
   none, run no restore line: keep everything and stop.
6. **Check Rocky's key file:** `authorized_keys` is back to
   `48ca90841690aedffaaaceed6ecf8aabf3bc611264c944e8c10f1d4cb7d3a5f7` (R29-3: the two-key file with Paul's
   `paul@zen` key; never the old one-key `e08542dc…`).
   Record `vm list`. The orchestrator then tells the iormesh session.
7. **Run Phase 12 block 3** (the operator key copy removal), last. Also
   on the "stop and inspect" paths of items 1 and 2: the copy is not
   needed for any inspection, so it is removed at once.

A line that does not pass stops these steps there. Keep everything and
report:

```bash
# ==== BEGIN Phase-5 block 8 (ONLY if Checklist B failed and step 1 above does not apply; run each line on its own) ====
# 2. U1, only on the stock kernel
rocky "$K check --expect stock $KP; grub2-editenv - list; grubby --default-kernel; ls -Z /boot/*hfs-xz3*" > $E/p5x-before-u1.txt
rocky "$K cancel $KP" > $E/p5x-cancel.json; echo rc=$?   # U1, only if the line above shows the stock release; rc=0 required
rocky "$K check --expect stock $KP; grub2-editenv - list; grubby --default-kernel; ls -Z /boot/*hfs-xz3*" > $E/p5x-after-u1.txt   # every step 2 check must pass, or no line below runs
# 3. observer key: Rocky first, then f3 (the literal line of Phase 11 step 9)
okpin && rocky "/usr/bin/python3.9 -I -B - remove --run-id zq3-r40 --expect-sha256 $EA" < $S/tools/lab/retained9p/observer_key.py | tee $E/p5x-observer-remove.json   # "restored_pre_run": true
f3 "doas -n rm -- /var/tmp/hfs-validation-xz3/zq3-r40/observer/id_ed25519 /var/tmp/hfs-validation-xz3/zq3-r40/observer/id_ed25519.pub"
f3 "doas -n ls -la $R/observer"   # only rocky-known_hosts left
# 4. U2
rocky "$K remove $KP" | tee $E/p5x-kernel-remove.json   # "step": "remove"
# 5. window
f3 "doas -n /usr/local/bin/python3.12 -I -B $R/bin/fdescfs-window.py facts --inspector $R/bin/hfs-controlled-runtime" > $E/p5x-facts.json
jf $E/p5x-facts.json descriptor mount_id
jf $E/p5-owned.json mount_id
# 5a. only if the two lines above print the same non-empty FSID: step 8's lines (pu4, R29-5; nothing is mounted before the launch, so both print no-native-mount and the unmount line is skipped), then the gated restore
f3 "mount -p | grep -E '[[:space:]]$R/runtime/mnt[[:space:]]' || echo no-native-mount" | tee $E/p11-native-check.txt
f3 "doas -n umount $R/runtime/mnt"; echo rc=$?   # only if step 8's check listed it; busy or error (rc not 0): stop and preserve
f3 "mount -p | grep -E '[[:space:]]$R/runtime/mnt[[:space:]]' || echo no-native-mount" > $E/p11-native-recheck.txt; cat $E/p11-native-recheck.txt   # always, after the unmount, or after a check that printed no-native-mount
pgrant p11-unmounted lines $E/p11-native-recheck.txt no-native-mount   # "pass p11-unmounted" required before the restore; a STOP: the mount is still listed (or f3 gave no answer): run step 8's unmount, then the recheck and this line again
pneed p11-unmounted && f3 "doas -n /usr/local/bin/python3.12 -I -B $W restore" | tee $E/p5x-window-restore.txt   # only with the same non-empty FSID above and "pass p11-unmounted"; pneed: STOP: nothing was dispatched, run step 8's lines in order first
f3 "doas -n cat /var/tmp/hfs-fdescfs-windows/zq3-r40/restoration-summary.json" | tee $E/p5x-restoration-summary.json   # "mount_restored": true
# 6. key file and VMs
rocky "$K check --expect stock $KP; getenforce; sha256sum /root/.ssh/authorized_keys; free -m" > $E/p5x-rocky-check.txt
f3 'doas -n vm list' | tee $E/p5x-iom.txt
# ==== END Phase-5 block 8 ====
```

**Stop Rocky, only after every check in B passes:**

```bash
# ==== BEGIN Phase-5 block 9 (stop; only after every check in block 7 passed) ====
p5ok stop && $S/tools/lab/vms.sh --approved-action stop-rocky      # clean vm stop, waits up to 120 s, never forces
f3 'doas -n vm list; ps -ax | grep "[b]hyve: rocky" || echo no-rocky-process; test -e /dev/vmm && doas -n ls /dev/vmm || echo no-vmm; ifconfig -l' > $E/p5-stopped.txt
pgrant p5-stopped stopped $E/p5-stopped.txt
# ==== END Phase-5 block 9 ====
```

`stop-rocky` passed only if it exited 0 (its line has no `tee`) and the
last line shows `rocky` as `Stopped`, `no-rocky-process` and `no-vmm`.
Then Phase 6 follows.

**If `stop-rocky` fails or its result is unclear, check Rocky's state
first** with block 9's last line (a repeat takes a new name). Never force
a stop or run `stop-rocky` again:
- **Rocky is stopped** (`Stopped`, `no-rocky-process` and `no-vmm`):
  `next_entry` is still set, and recovery is U3 under its own conditions
  (below);
- **`stop-rocky` clearly failed before sending a stop**, and Rocky still
  runs its stock kernel with the pinned PID and start time: the Checklist
  B failure steps above;
- **anything else**, such as a stop that was or may have been sent while
  Rocky is not clearly stopped: stop and inspect. U1 and U2 must not run
  while Rocky may be shutting down.

On each of these three paths, Phase 12 block 3 (the operator key copy
removal) runs too: at once on the "stop and inspect" path, otherwise
last, after U3 or the Checklist B failure steps.

## Phase 6: post-stop admission (B, 1 min)

```bash
# ==== BEGIN Phase-6 block 1 (run each line on its own) ====
hpin
f3 'swapinfo; doas -n vm list; test -e /dev/vmm && doas -n ls /dev/vmm || echo no-vmm; mount -p | grep /dev/fd' > $E/p6-admission.txt
pgrant p6-idle idle $E/p6-admission.txt
f3 'sysctl -n hw.pagesize vm.stats.vm.v_free_count vm.stats.vm.v_inactive_count kstat.zfs.misc.arcstats.size kstat.zfs.misc.arcstats.c_min' > $E/p6-mem.txt
python3 -I -B $D/sh/p6-admission.py $E/p6-mem.txt | tee $E/p6-bar.json
pgrant p6-bar fields $E/p6-bar.json pass=true
f3 "doas -n $R/bin/hfs-controlled-runtime --check-descriptor-exec" > $E/p6-descriptor.json
python3 -I -c 'import json,sys; a, b = (json.load(open(p)) for p in sys.argv[1:]); print("descriptor-equals-owned:", a == b); sys.exit(a != b)' $E/p6-descriptor.json $E/p5-owned.json
pgrant p6-descriptor same-json $E/p6-descriptor.json $E/p5-owned.json
# ==== END Phase-6 block 1 ====
```

The bar (g54) is the enforced guard ceilings plus a 3 GiB host reserve:

| Part | Bytes |
|---|---|
| bhyve RSS ceiling, 6 GiB + 512 MiB | 6,979,321,856 |
| runtime RSS ceiling, 4 GiB + 256 MiB | 4,563,402,752 |
| host reserve, 3 GiB | 3,221,225,472 |
| **bar, 13.75 GiB** | **14,763,950,080** (= 3,604,480 pages of 4096) |

Required: reclaimable = (free + inactive) × 4096 + (ARC − `arcstats.c_min`) ≥
14,763,950,080 (`p6-bar.json` `"pass": true`); **swap unused** (the
`swapinfo` line in `p6-admission.txt` shows 0 used; since the zq3-r32 fill, Phase 0b skips at
0 used or cycles swap once before Phase 1, see below); all VMs stopped (iom1,
iom2 and iom3 included)
and `no-vmm`; `/dev/fd` still the owned fdescfs mount
(`descriptor-equals-owned: True`). For reference, zq3-r3 measured
15,303,398,240 bytes here after its Phase 5 drain, zq3-r4 15,305,552,288
(margin 0.54 GB each), zq3-r5 15,294,364,056 (margin 0.53 GB), zq3-r6
15,329,786,840 (margin 0.57 GB), zq3-r7 about 15.33 GB (margin 0.57 GB) and
zq3-r8 15,283,237,008 (margin 0.52 GB), zq3-r9 15,342,496,000 (margin
0.58 GB), zq3-r10 15,338,803,152 (margin 0.57 GB), zq3-r11
15,264,448,296 (margin 0.50 GB), zq3-r12 15,267,994,272 (margin
0.50 GB), zq3-r13 15,251,768,616 (margin 0.49 GB), zq3-r20
15,135,932,016 (margin 0.37 GB), zq3-r21 15,056,814,296 (margin
0.29 GB), zq3-r22 15,043,770,824 (margin 0.28 GB), zq3-r23
15,022,441,720 (margin 0.26 GB), zq3-r24 15,021,433,264 (margin
0.26 GB), zq3-r25 15,016,175,000 (margin 0.25 GB), zq3-r26
15,010,293,552 (margin 0.25 GB) and zq3-r27 15,008,633,984 (margin
0.24 GB).
**Swap rule (since the zq3-r32 fill).** `runtime-guard.py` samples `swapinfo -k` and treats any
swap use above `--swap-limit-bytes` 0 as a breach (one SIGTERM), so a launch
with swap in use would end at the first sample. If the swapped pages were
Rocky's bhyve, stopping Rocky freed them and the line shows 0. If swap is
still in use here: do not launch. Restore the window (the block at the
end of this phase: step 8's lines, then the gated restore; pu4),
remove the observer key (Phase 11 step 9's literal line on f3; on Rocky after
U3), then U3, then Phase 12 block 3 (the operator key copy removal), and
ask Paul: Phase 0b ran before Phase 1 (its skip or its one cycle), and
this sheet never clears swap here.

`c_min` is the effective ARC floor that `runtime-guard.py` also subtracts
(about 527 MB on f3); `vfs.zfs.arc_min` 0 only means "default floor".

**Only if** the bar fails and step 1b did not run in Phase 5: run the three
step 1b lines once with `p6-uma-*` names, then repeat the `p6-mem` and
`p6-bar` lines as `p6-mem-2.txt`/`p6-bar-2.json`. Do this at most once. If
the bar still fails, restore the window (the block below: step 8's lines,
then the gated `$W restore` and the summary line; pu4), remove the observer
key (Phase 11 step 9's literal line on f3; on Rocky after U3), then U3,
then Phase 12 block 3 (the operator key copy removal). Every other Phase
6 stop (a failed bar after a Phase 5 drain, a failed `idle` or
descriptor pass) also ends with Phase 12 block 3, after its own
recovery.

```bash
# ==== BEGIN Phase-6 block 2 (swap-rule or bar failure only, never in a passing run; run each line on its own) ====
# 8. native FUSE mount: check, unmount if listed, then always recheck; the recheck grants p11-unmounted (pu4, R29-5). Before the launch nothing is mounted: both print no-native-mount and the unmount line is skipped
f3 "mount -p | grep -E '[[:space:]]$R/runtime/mnt[[:space:]]' || echo no-native-mount" | tee $E/p11-native-check.txt
f3 "doas -n umount $R/runtime/mnt"; echo rc=$?   # only if step 8's check listed it; busy or error (rc not 0): stop and preserve
f3 "mount -p | grep -E '[[:space:]]$R/runtime/mnt[[:space:]]' || echo no-native-mount" > $E/p11-native-recheck.txt; cat $E/p11-native-recheck.txt   # always, after the unmount, or after a check that printed no-native-mount
pgrant p11-unmounted lines $E/p11-native-recheck.txt no-native-mount   # "pass p11-unmounted" required before the restore; a STOP: the mount is still listed (or f3 gave no answer): run step 8's unmount, then the recheck and this line again
# 10. window restore: only with p11-unmounted; it prints nothing on success and can be dispatched only once per run
pneed p11-unmounted && f3 "doas -n /usr/local/bin/python3.12 -I -B $W restore" | tee $E/p11-window-restore.txt
f3 "doas -n cat /var/tmp/hfs-fdescfs-windows/zq3-r40/restoration-summary.json" | tee $E/p11-restoration-summary.json   # the restore's real outcome: "mount_restored": true
# ==== END Phase-6 block 2 ====
```

## Phase 7: host setup (A4, about 3 min)

```bash
# ==== BEGIN Phase-7 block 1 (run each line on its own) ====
pneed p5-stopped p6-idle p6-bar p6-descriptor && f3 "doas -n /usr/local/bin/python3.12 -I -B $R/bin/host.py setup --record $R/records/bhyve-argv.json --record-sha256 254f9ba3fdfaead8e956b6ec9be268497af7873ce621c73f6207ed092362855a" | tee $E/p7-host-setup.json
pgrant p7-setup fields $E/p7-host-setup.json vmm_absent_before=true nmdm_absent_before=true
pneed p7-setup && f3 "doas -n /usr/local/bin/python3.12 -I -B $R/bin/runtime-volume-init.py --plan $R/records/volume-init.json --plan-sha256 6c0317637408b700b3f1303fd4e844f69e0c8c72ff00839fb57f66bbc36d1640 --record $R/records/volume-init-result.json" | tee $E/p7-volume-init.json
pgrant p7-volume fields $E/p7-volume-init.json status='"initialised"'
f3 "doas -n /usr/local/bin/python3.12 -I -B $R/bin/host_snapshot.py --run-id zq3-r40 --path $R/runtime/mnt --label baseline" > $E/k04-baseline.json; echo rc=$?   # D-2: rc=0 required
# ==== END Phase-7 block 1 ====
```

If `host.py setup` refuses only because the UEFI vars hash drifted from
`715d4bee…` (any Rocky boot since 18:09Z on 2026-12-16 changes it; it
was `c702b66e…` at the zq3-r39 fill, `2f0ec42d…` at the zq3-r38 fill, `71a10bde…` at the zq3-r37 fill, `d37b2504…` at the zq3-r36 fill and the zq3-r35 refresh, `6e780fd3…` at the first r35
fill and `7d3441fc…` at the zq3-r34 fill, and Rocky's last start was
zq3-r39's Phase 12 restore at 2026-12-16 14:42:11 UTC): stop;
regenerating the argv record from fresh facts (same sessions,
same args) is a plan revision for review, never an on-the-spot edit. Failure
with no child started: `host.py cleanup --record … --record-sha256 …
--no-child`, restore the window with the block below (step 8's lines
first; pu4), then U3, then Phase 12 block 3 (the operator key copy
removal). The UEFI-vars stop above ends with Phase 12 block 3 as well,
after its recovery. `k04-baseline.json` is T11's
required baseline (the empty mount point before the runtime starts).

```bash
# ==== BEGIN Phase-7 block 2 (host-setup failure only, never in a passing run; run each line on its own) ====
# 8. native FUSE mount: check, unmount if listed, then always recheck; the recheck grants p11-unmounted (pu4, R29-5). Before the launch nothing is mounted: both print no-native-mount and the unmount line is skipped
f3 "mount -p | grep -E '[[:space:]]$R/runtime/mnt[[:space:]]' || echo no-native-mount" | tee $E/p11-native-check.txt
f3 "doas -n umount $R/runtime/mnt"; echo rc=$?   # only if step 8's check listed it; busy or error (rc not 0): stop and preserve
f3 "mount -p | grep -E '[[:space:]]$R/runtime/mnt[[:space:]]' || echo no-native-mount" > $E/p11-native-recheck.txt; cat $E/p11-native-recheck.txt   # always, after the unmount, or after a check that printed no-native-mount
pgrant p11-unmounted lines $E/p11-native-recheck.txt no-native-mount   # "pass p11-unmounted" required before the restore; a STOP: the mount is still listed (or f3 gave no answer): run step 8's unmount, then the recheck and this line again
# 10. window restore: only with p11-unmounted; it prints nothing on success and can be dispatched only once per run
pneed p11-unmounted && f3 "doas -n /usr/local/bin/python3.12 -I -B $W restore" | tee $E/p11-window-restore.txt
f3 "doas -n cat /var/tmp/hfs-fdescfs-windows/zq3-r40/restoration-summary.json" | tee $E/p11-restoration-summary.json   # the restore's real outcome: "mount_restored": true
# ==== END Phase-7 block 2 ====
```

## Phase 8: runtime launch and bootstrap (A3, A4, A7; at most 120 s to READY plus about 100 s for `usable`, about 7 min with prep)

**In-run cutoff (zq3-r13 review round 1).** No new case or lifecycle step
(T1-T11, T8 included) starts after **22:15 UTC on the run day** (the
next 00:55 EET minus 40 minutes). At 22:15 UTC go straight to Phase 11 (the
guard-SIGTERM branch while the runtime serves), so that Phase 11 step 5's
guest poweroff is done **before 22:45 UTC**: Rocky's daily `dnf upgrade` at
22:55 UTC must never run against Rocky's disk while the test guest boots it
(the guest starts the same timer, and its stamp is the previous local day
after midnight). If step 5 has not run by 22:35 UTC, run step 3 (observer
removal) and step 5 at once, record the skipped evidence steps (4a, 4b) in
the run log, and continue with step 6.

Signing is delegated to Claude (A7, Paul's decision). The driver's stdout goes
through the watcher `bin/sign_watch.py` (`9df69f85…`), which is zq3-r31's
watcher (it signed both requests in zq3-r12 to zq3-r31) with `D`, the
comments and the signer pin changed, and **one new refusal (tx4)**. It
copies every line through. For an `operator_action` line it runs the
signer only if:
- the printed command is exactly one of the two commands below;
- for `sign-enroll`: the request's `Proposal` is
  `$D/bootstrap-run/work/proposal.json` and that proposal's `Bounds` end
  with `"LiveFamilies": 92` (an integer, the last key). A legacy proposal
  (no `LiveFamilies`), any other value or position, or another proposal
  path is refused, so **the run stops rather than run legacy**: the
  driver times out unsigned (the fill's `watch-test.py`, README);
- the request file's SHA256 equals the printed `request_sha256`;
- the signer still hashes to `91c8b49b…`;
- that action has not run before (each runs at most once).

Anything else is logged as `"watcher": "refused"` and left unsigned, so the
driver times out (fails closed). The signer pin lives in two places, `hpin`
(`session.sh`) and the watcher's `SIGNER_SHA256`. The signer is
the zq3-r39 fill's build at `1a9c605b` with go1.27.4, the daemon's source,
reused byte for byte (README); its VCS stamp is part of the binary, so the zq3-r38 signer `93634006…`
and the zq3-r35 to zq3-r37 signer `5c76e8d2…` do not match.
Prepare:

```bash
# ==== BEGIN Phase-8 block 1 (run each line on its own) ====
hpin
stat -c '%a %U %h %s' $D/operator/operator-signing-key   # 600 paul 1 <size>; placed by the orchestrator after this fill's review passed (Paul's standing approval; no per-run GO)
test ! -e $D/bootstrap-run && echo output-absent
ls $E/tick-rate-before-t1.txt $E/tick-rate-after-t5.txt $E/tick-rate-t1-t5.txt $E/tick-wall-before-t1.txt $E/tick-wall-after-t5-p10.txt $E/tick-wall-after-t5-p11.txt 2>&1 | grep -c 'No such file'   # fv4, 1y4: must print 6 (none of the six exists; `set -C` never overwrites one); another count: stop and inspect before the launch
P=$D/bootstrap/bootstrap-plan.json
# ==== END Phase-8 block 1 ====
```

(`set -o pipefail` is not listed: it does not persist between wrapper lines.
The driver's outcome is read from its journal and `summary.json`, not from
the pipeline's exit status; in zq3-r8 to zq3-r12 the wrapper ran the Phase 8 line with
`set -o pipefail;` prefixed and recorded `${PIPESTATUS[*]}` as evidence.)

Run, **in the background** (the shell tool's background mode; never in
the foreground and never waiting for its completion notification, R22-2),
then go straight to block 2a:

```bash
# ==== BEGIN Phase-8 block 2 (run each line on its own) ====
pneed p7-setup p7-volume && hpin && python3 -I -B $S/tools/lab/retained9p/bootstrap.py run --plan $P \
  --plan-sha256 13ec0bdb8e735ea4901efa00bf90174155c9255fdbc843e6c19d6aef47ac2f08 --output $D/bootstrap-run \
  | python3 -I -B $D/bin/sign_watch.py | tee $E/p8-bootstrap.jsonl
# ==== END Phase-8 block 2 ====
```

**Block 2a, right after starting block 2 (R22-2): poll the driver's log,
never a notification.** Each wait line greps or tests a file, so it can
never match its own command line (no `pgrep -f`), and each has its own
bound; give each line a tool timeout of at least 600 s. The first line
returns as soon as `READY` is in `p8-bootstrap.jsonl` (the `ready` step's
record) or the driver has ended without it (`summary.json` written); the
second waits for the driver's end (`usable` takes at most about 100 s
after READY). Then run the after-READY lines below at once:

```bash
# ==== BEGIN Phase-8 block 2a (run each line on its own) ====
timeout 540 sh -c 'until grep -q READY "$1" || test -s "$2"; do sleep 5; done' sh $E/p8-bootstrap.jsonl $D/bootstrap-run/summary.json; echo "ready-wait rc=$?"   # rc 0: READY or the driver ended; rc 124: neither in 540 s, inspect the journal (never relaunch); never a shorter bound (zq3-r39 D-2): a shorter tool uses the nohup form in the rules
date -u +%Y-%m-%dT%H:%M:%SZ | tee $E/p8-ready-seen.txt
timeout 300 sh -c 'until test -s "$1"; do sleep 5; done' sh $D/bootstrap-run/summary.json; echo "summary-wait rc=$?"   # rc 0: the driver exited; rc 124: usable still running after 300 s, inspect; never a shorter bound (zq3-r39 D-2)
cat $D/bootstrap-run/summary.json   # outcome ready: the after-READY lines at once; anything else: the failure paths below
# ==== END Phase-8 block 2a ====
```

The plan is re-derived from zq3-r34's (the template that ran through
READY, `usable`, T1 and T2's case in live mode). It pins:
- `runtime-guard.py` `fece96b3…` (unchanged);
- the daemon `597d6ad7…` (go1.27.4, rebuilt twice from `1a9c605b`; new bytes; `runtime.sha256`, also the guard's
  `--runtime-sha256` below; Phase 4 step 1a of this run qualifies it first; the `usable` gate's
  `host-observe` runs it in client mode);
- the zq3-r40 kernel plan `5c27b24a…` (kernel `04b09fb2…`, stock default
  `741.35.1`) and `rocky_kernel.py` `52a64439…`;
- `bootstrap_remote.py` `5155ff08…` (`remote_sha256`; the b84 `guest-stat`
  and `host-observe` actions, and since bl4 the `--fd-attr` mount option
  with its mountinfo rule);
- `hfs-runtime-prep` `602877ae…` (this fill's build at `1a9c605b` with go1.27.4). It
  fills the enrollment and bind requests with the zq3-r40 bundle's guest
  budget, which is unchanged (reservations 1024, received 256, 512/512 MiB).
  The family bound is not in that budget: the runtime config carries
  `Views.LiveFamilies` 92, the daemon writes it last into the proposal's
  `Bounds`, and the signed enrollment copies the proposal (tx4);
- **`hfs_fdattr` (bl4/nl4, as in zq3-r21 to zq3-r31):** `fd_attr_candidate_sha256` `9cd7f951…`
  (the `controller.FD_ATTR` entry), `fd_attr_candidate_manifest` (the
  package's `manifest.json`, read under that digest: its daemon must be
  `runtime.sha256` and its `freebsd/bhyve` the workstation runtime config's
  `Exporter.SHA256` `4be8a0b9…`) and `fd_attr_kernel_plan` (this fill's
  workstation copy of the kernel plan, read under `kernel.plan_sha256`, its
  `manifest_sha256` that same candidate). `load_plan` checks all three
  before any contact; `host-preflight` re-hashes the staged f3
  `runtime-config.json` against `prep.config_sha256` on every run (ol4).
  Both mounts then pass `--fd-attr on` and mount with
  `trans=virtio,version=9P2000.L.hfs1.4,cache=mmap,hfs_fdattr,msize=65536`.

The driver itself is `bootstrap.py` `b8714120…` (journal `/3`, unchanged
since zq3-r9; unchanged since the zq3-r21 fill, which added the bl4/nl4
fd_attr checks and the ol4 config re-hash).
The driver launches, under the outer guard, exactly:

```
/usr/local/bin/doas -n /usr/local/bin/python3.12 -I -B /var/tmp/hfs-validation-xz3/zq3-r40/bin/runtime-guard.py --run-dir /var/tmp/hfs-validation-xz3/zq3-r40/guard --runtime-sha256 597d6ad7161cbbf820f43504c7fe846c614eb1f00b0db58bee6ee24eca835fcd --vm-name hfs-zq3-r40 --disk-root /var/tmp/hfs-validation-xz3/zq3-r40 --disk-root /var/tmp/hfs-fdescfs-windows/zq3-r40 --skip-path /var/tmp/hfs-validation-xz3/zq3-r40/runtime/mnt -- /var/tmp/hfs-validation-xz3/zq3-r40/bin/hfs-controlled-runtime --config /var/tmp/hfs-validation-xz3/zq3-r40/runtime/runtime-config.json --disposable-validation
```

The guard runs with its defaults, which are the plan ceilings:
- 3600 s;
- runtime RSS 4 GiB + 256 MiB, bhyve RSS 6 GiB + 512 MiB;
- disk 4 GiB, 8 GiB free disk, no swap, 512 MiB available memory;
- one SIGTERM on breach.

Unlike the native guard, `runtime-guard.py` drops its own leading `--`. It
excludes its own lineage from `foreign-bhyve` (p54, zq3-r2 R2-2) and accepts
exactly `RUNTIME --config CONFIG --disposable-validation` (q54, R2-3).

The two signer commands the watcher accepts (the driver prints them as
`"operator_action": "sign-enroll"` and `"sign-bind"`):

```
/home/paul/tmp/claude/hfs-xz3-20261216-r40/zq3-r40-fill/bin/hfs-retained9p-operator enroll --request /home/paul/tmp/claude/hfs-xz3-20261216-r40/zq3-r40-fill/bootstrap-run/work/enroll-request.json --output /home/paul/tmp/claude/hfs-xz3-20261216-r40/zq3-r40-fill/bootstrap-run/work/signer-enrollment
/home/paul/tmp/claude/hfs-xz3-20261216-r40/zq3-r40-fill/bin/hfs-retained9p-operator bind --request /home/paul/tmp/claude/hfs-xz3-20261216-r40/zq3-r40-fill/bootstrap-run/work/bind-request.json --output /home/paul/tmp/claude/hfs-xz3-20261216-r40/zq3-r40-fill/bootstrap-run/work/signer-binding
```

Expected order:
1. host-preflight, launch, proposal;
2. guest-ready (test kernel; GRUB consumed `next_entry`);
3. admission (manifest SHA256, boot ID, provider nonce, `virtioN` names);
4. enroll-request, then **sign-enroll** (`"watcher": "signed"`, exit 0);
5. provision, enrollment-handoff, awaiting-bind, bind-request;
6. **sign-bind** (signed, exit 0), then bind;
7. mount-0, mount-1, READY;
8. **usable** (k64 + b84).

`usable` ends at most about 100 s after mount-1 (its deadline: 40 + 30 + 30 s;
a healthy gate ends after about 45-55 s; zq3-r10's, zq3-r11's and
zq3-r13's gates passed all five phases with L = 2; zq3-r12 never reached
it). Its phases (journal `/3`):
1. `first`: an `lstat` of both roots right away (a root already refused
   fails fast);
2. `settle`: wait until 40 s after mount-1 ended (the guest's 30 s QUERY
   window plus 10 s), then check that READY is still the runtime's last
   record;
3. `baseline`: OBSERVE until neither provider ledger holds an open claim;
4. `final`: a second `lstat` of both roots;
5. `claims`: OBSERVE every 5 s, for at most 30 s after the final probe, until
   each provider shows a TERMINAL GETATTR and a TERMINAL PROCESS_EXIT
   numbered after the baseline and nothing open.

Each OBSERVE runs the pinned runtime once on f3 in client mode
(`host-observe`), takes a fresh guest SSH observation and consumes one
lifecycle sequence. `summary.json` records the last one as
`observe_sequence_last` (L, at least 2), on success and on failure; Phase 9
starts at L+1. The `lstat`s write nothing into the mounts, but each adds
GETATTR and PROCESS_EXIT claims to the provider ledgers before T1.
`summary.json` says `ready` only if `usable` passed too.

What zq3-r31 and zq3-r33 to zq3-r39 got and what the r39 candidate
brings:
- **zq3-r39 ran this candidate** (daemon `597d6ad7…`, this kernel) in
  live family mode: READY 37 s after the launch, both signatures by the
  watcher, `usable`, T1-T4, T8, T9 (as expected), T10 (FENCED) and T11
  (weaker) passed or were classified, T7 failed on its audit bound
  (R39-1) and T6 was unrun. READY and `usable` are expected as there.
- **the r39 candidate changed only the daemon (`597d6ad7…`) against r38:**
  w35's fence of a silent observer in a recall (60 s), x35's
  `LeaseKinds`/`LeaseRows`/`LeasesOmitted` in OBSERVE's ledger evidence,
  and 435's R11 serve path, off by default. The kernel `04b09fb2…` is
  r38's (zq3-r38 booted it: READY about 34 s after the launch, both
  signatures by the watcher, `usable`, T1-T4 passed). The answers, the
  mount tuple, the HELLO and the enrollment format are unchanged, so
  READY and `usable` are expected as in zq3-r38; OBSERVE replies carry
  `Holds` only where a `Reserve` was refused, and the lease summary only
  while a lease row exists. **A READY or `usable` failure here is a
  finding against the new daemon**, recorded with its evidence; nothing
  is retried beyond the sheet's own rules.
- zq3-r38 ran the r38 candidate (daemon `8c936d1e…`, this kernel) in live
  family mode: READY, `usable`, T1-T4 and T8 passed, T7 failed in its
  harness (R38-1, R38-2), T9 was `inconsistent` (R38-3), T10 and T11
  unrun.
- zq3-r36 and zq3-r37 ran the r35 candidate (daemon `dd18f811…`, the r31
  kernel) in live family mode: READY, both signatures by the watcher,
  `usable`; zq3-r36 ran the matrix but T7, zq3-r37 stopped at T1 on a
  guest `EAGAIN` (R37-1).
- zq3-r34 ran the r32 candidate in live family mode: READY, both
  signatures by the watcher, `usable`, T1 passed and released, T2's case
  passed and was correlated, and T2's release failed with `EAGAIN`
  (R34-1). Its guest ticks read 1.0000.
- zq3-r33 ran the r32 candidate in live family mode: READY 32 s after the
  launch, both signatures by the watcher, the proposal and the signed
  enrollment with `LiveFamilies` 92, and T1 passed; T2 ended
  `dispatching-uncertain` on a lost guest SSH session (R33-1), with no
  fence, no `GUEST_PROBE` class and `probe_retries` 0 everywhere. Its
  guest ticks read 1.0001, 0.9999 and 1.0000.
- zq3-r31 reached READY with both mounts (the g64 tuple with
  `hfs_fdattr` once, right after `cache=mmap`), both signatures by the
  watcher and the `usable` gate; the exporter `4be8a0b9…` launched
  cleanly, as in zq3-r29 and zq3-r30. Its guest ticks read 1.0000.
- **r32 changed the daemon and the family mode;** the kernel and the
  exporter were zq3-r31's bytes. The r32 daemon `b7b884b6…` added qx4 (vv4 S3
  on the host, with N3's `mergeExited`), by4 (a failed guest phase probe
  keeps its exit status, a bounded stderr excerpt and a `GUEST_PROBE:<reason>`
  class; `installed.py` retries an unstable `admission_v1` double read),
  cy4 (a probe that did not complete an observation is retried once
  inside the caller's remaining deadline; a recovered retry counts in
  the admission's `probe_retries` and `last_probe_retry`) and tx4/1x4's
  live-family retirement, on top of ou4, rt4, 8u4, tv4, mv4, sv4, uv4,
  jt4's and kt4's rules, 1q4/7q4, zp4 and hp4. **cy4's retry path has
  not run in the lab yet** (zq3-r33 and zq3-r34: no probe failed).
- **Live family mode (tx4), as in zq3-r33 and zq3-r34.** The proposal and
  the signed enrollment carry `LiveFamilies` 92 as the last `Bounds` key;
  the guest (rx4, in the kernel since zq3-r31) counts at most 92 live
  view-ticket families per session, and the host keeps at most 93 rows
  per session, dropping the rows of exited processes lazily when a new
  family would exceed that (the sweep). In legacy mode (zq3-r31 and
  earlier) neither side counted or dropped. The mount tuple and the HELLO
  are unchanged; the enrollments differ from zq3-r31's by the bound. The
  after-READY lines check both files and stop before T1 without it.
- The kernel `04b09fb2…` keeps its one-shot tick (1y4): every `N * HZ`
  guest deadline lasts N seconds, as in zq3-r31. zx4 only splits one
  guest function. dt4's, bu4's, bt4's, ct4's and sv4's rules, 8r4's, kt4/et4's
  and at4's rules and 3q4/5q4's advance retry
  and its two lines stay. Every other guest
  rule and line stays (gn4, 9n4, km4, 6m4, s64, hh4, dh4, 5f4, kn1, wj4,
  tj4, 1h4, 4h4, vf4, 2f4, re4, ie4, and the `malformed READDIR page`
  block label). The exporter `4be8a0b9…` is zq3-r29's to zq3-r31's (br4). Both mounts carry
  `hfs_fdattr`. The `usable` gate's observations may be
  served by advances (the OBSERVE's
  `controller.recalls.advances` counts them); a guest `WARNING`/`BUG` line
  there is a finding to record.
  The oc4 behaviour stays in the new kernel: an exporter
  ERROR now reaches the guest as its own errno (ERROR 5 `-EHOSTDOWN`,
  ERROR 4 `-ESTALE`, others `-EPROTO`), block and worker-stop lines print
  `exporter ERROR <n>`, retries and polls stop once a session is blocked,
  every hfs 9p reply wait ends after 30 s (`ETIMEDOUT`), and the exporter
  answers ERROR 5 UNAVAILABLE when its host transport or endpoint check
  fails instead of sending no reply.
- **The exporter `4be8a0b9…` runs for the fourth time** (br4; it
  launched cleanly in zq3-r29's attempt 4, zq3-r30 and zq3-r31, its
  predecessor `8cadae40…` ran cleanly in zq3-r21 to zq3-r28, and
  `2fd7e32f…` in zq3-r14 to zq3-r20). A launch or admission refusal, an exporter exit,
  or any line in `guard/exporter.stderr` is a finding against br4, s64, hh4 or
  9h4 (collect it with the failure evidence below); 9h4's controlled C
  bootstrap now waits out backend-mutex contention (`EAGAIN`, up to 10 s
  per call) instead of fencing itself.
- **R12-1 check (kept):** a guest `blocked by uncertain control result`
  line, a worker stop, or a `guestbridge: transport failed at` line in
  `runtime.stderr` is a transport-fence finding; collect the fence record
  (below). With oc4 the guest line names the exporter's reason: `(-112),
  exporter ERROR 5` means the exporter saw the host transport down (the
  fence), `(-71), exporter ERROR -` a guest-side protocol error.
- oc4 side effect to watch: a mount in flight on a blocked session now
  stops at once (`-EHOSTDOWN`) instead of retrying for about 30 s, so a
  failed mount should fail fast rather than end `uncertain` at
  guest-mount's 30 s bound.
- 1a4 side effect to watch here: a probe that meets a view stuck in a recall
  fails with `ETIMEDOUT` after 30 s instead of hanging. In the `usable`
  gate that fails the gate (a finding, never retried); a `view control
  worker stopped` line in the guest log names the session, phase, host
  status and (since oc4) the exporter's ERROR reason.
- x84 side effect, as before: a guest request that meets a pending
  allocation of its session waits (FIFO, at most about 30 s) for the fence
  instead of failing at once; the gate's own deadline still bounds it.
- o84 side effect still to watch: each parked claim re-runs `Admit`
  (`c.mu.TryLock`) on every guest QUERY, about 100 Hz. A claim that parks
  for long can therefore contend with other admissions; it shows as slow
  OBSERVEs (the 984 timing, Phase 9 on) or as a claim still open at the end
  of the `claims` window. Record either (zq3-r10, zq3-r11, zq3-r13 to zq3-r27: none;
  zq3-r12: not reached).

**Expected:**
- both mounts complete, and each mount step's `mountinfo` shows
  `hfs_fdattr` exactly once, right after `cache=mmap` (bl4; expected super
  options `rw,cache=mmap,hfs_fdattr,msize=65536,trans=virtio,version=9P2000.L.hfs1.4`;
  otherwise `bootstrap_remote.py guest-mount` exits 2 `changed` with the
  mount kept, and the batch fill refuses);
- READY arrives well inside the 120 s bootstrap deadline;
- `usable` is `ok`: both roots answer both probes, the `baseline` OBSERVE
  shows no open claim, and the `claims` phase sees a TERMINAL GETATTR and
  PROCESS_EXIT on each provider after the baseline, and the `final` probe
  returns on both roots (zq3-r10, zq3-r11 and zq3-r13 to zq3-r27: passed, L = 2; zq3-r12: not reached). The summary says
  `ready` with every step `ok` and an integer `observe_sequence_last`;
- the guest logs no `hfs … blocked` line and no `QUERY timeout` during the
  gate (zq3-r9's R9-1 lines were `blocked by QUERY timeout on GETATTR
  (-110)`; zq3-r10, zq3-r11 and zq3-r13 to zq3-r27 logged none here), no `blocked by
  uncertain control result` line (R12-1), no `view control worker stopped`
  line and no `ETIMEDOUT`; `runtime.stderr` stays empty (no fence line). A request that meets a pending
  allocation waits for the fence (x84, at most about 30 s) and one that
  meets a view stuck in a recall fails `ETIMEDOUT` after 30 s (1a4), so a
  slower or failed gate is possible: the deadline above still bounds it,
  and a gate near its deadline is a finding to record;
- `guard/exporter.stderr` stays empty and the exporter keeps running (its
  predecessors did in zq3-r14 to zq3-r28, and it did in zq3-r29 to zq3-r31).

The driver never reads the key.

Failure, a watcher refusal or `uncertain`: nothing is replayed. Inspect
`$D/bootstrap-run/journal.jsonl` and `$E/p8-bootstrap.jsonl`, and collect
the failure evidence read-only, as in zq3-r3:
- `p8-fail-guest.txt`: `uname -r`, the boot ID, `dmesg | grep -E
  "9p|virtio|hfs"` and the virtio driver list;
- `p8-guest-dmesg.txt`: the full guest `dmesg`, if anything oopsed;
- `p8-fail-host.txt` and `p8-fail-exporter.txt`;
- the transport fence record (nc4, block below): `p8-runtime-stderr.txt`
  and `p8-fence.json`.

Then go to Phase 11. **A mount failure is never retried in the same guest
boot** (rules above). The runtime then either stays in
`AWAITING_GUEST_BIND` until it exits at its 120 s bootstrap deadline, or
reaches READY on the mounts that did complete and keeps serving; then
Phase 11 goes through its guard-SIGTERM branch. A failed mount should return
an error instead of oopsing: an `ENOSPC` in the guest log would point at
the guest budget (R21-1, R22-1, R23-1, R24-1 or R25-1 again, a finding against 6m4/km4/9n4/gn4/hp4; record the
`retired under charge pressure` lines with their `view retire` errno and lane usage, and any
`charge still failed after the retry` line), an oops at a new kernel defect. If no guest kernel ran
(no GRUB output), `next_entry` is unconsumed: U3 after the child is
positively gone.

**`usable` failed** (summary `failed`, `stopped_at: usable`, with a
`usable_note`). The runtime reached READY, but the gate failed. The note says
which kind of failure it was:
- **a mount root failed an `lstat`** (the k64 note: "a mount root failed the
  usable gate"): the journal's `usable` result names the probe (`first` or
  `final`), each root's outcome and the errno;
- **a claim did not reach TERMINAL** (the b84 `USABLE_CLAIMS_FAILED` note: "a
  provider claim did not reach TERMINAL in time"): the result's `claims` names
  each open claim per mount (number, opcode, status, stage); probe `baseline`
  or `claims`. This is the R8-1 pattern: a stranded GETATTR or PROCESS_EXIT
  blocks its session once the guest's 30 s QUERY window ends;
- **OBSERVE could not be read** (the `USABLE_OBSERVE_FAILED` note: "the usable
  gate could not read the provider claims"): refused, incomplete (a failed
  refresh fences the Admission), not SERVING, without the b84 claim summary,
  or never answered; the journal's `usable` error names the cause.

In every case the runtime, both mounts and any stuck `lstat` child were left
as they are. Nothing is retried or remounted, no further OBSERVE is sent
by hand, and the batch fill is not attempted: `fill_plan.py` refuses such a
run. Record `observe_sequence_last` from `summary.json` (any later OBSERVE,
for example a Phase 11 inspection Paul approves, needs a larger sequence).
Collect read-only, while the runtime runs:
- the live owner snapshot (below), the inspection source for the claim
  ledgers, as in zq3-r8 to zq3-r12 (take one before and one after any guest
  block line, as zq3-r9 to zq3-r12 did: `p8-owner-live.tar`,
  `p8-owner-after.tar`);
- the guest `dmesg | grep -E "9p|hfs|SELinux"`, where m64 logs each fault
  block as an `hfs … blocked` line;
- the mountinfo lines.

Then go to Phase 11 through its guard-SIGTERM branch (one SIGTERM to the
guard; never a retry). A claims failure is a finding against 784, 884 and
d84 (R8-1 again). A `final` probe that hangs with an open GETATTR claim
`RESERVED/UNPREPARED` and guest `QUERY timeout` block lines is R9-1 again, a
finding against o84 and p84. An lstat failure with no open claim is a new
finding.

**If a mount fails or blocks** (guest-mount's 30 s bound gives `uncertain`,
or a mount step fails while the runtime still runs), or `usable` fails, take
the live owner snapshot from a second shell (`source
/home/paul/tmp/claude/hfs-xz3-20261216-r40/zq3-r40-fill/session.sh`), as zq3-r4 to zq3-r12
did, read-only and while the runtime runs. A mount-1 `EKEYREJECTED` or a
guest `view control worker stopped, error -110` would be a regression of
d64: record the guest's mount process state (`ps -o
pid,stat,wchan:32,cmd -C mount`) with the read-only failure evidence above.
Then the nc4 fence record, each on its own line:

```bash
# ==== BEGIN Phase-8 block 3 (run each line on its own) ====
f3 "doas -n tar -c -f - --exclude control.sock -C $R runtime/owner" > $E/p8-owner-live.tar
f3 "doas -n cat $R/guard/runtime.stderr" > $E/p8-runtime-stderr.txt   # nc4: a fence logs `guestbridge: transport failed at …` here
python3 -I -B $D/sh/p11-fence.py $E/p8-runtime-stderr.txt $E/p8-owner-live.tar $D/bootstrap-run/journal.jsonl $(ls $D/bootstrap-run/calls/*.json) | tee $E/p8-fence.json
# ==== END Phase-8 block 3 ====
```

`p8-fence.json` `"fenced": true` names the fence: `Site` (the code location
that fenced the transport; for a failed protection, the step that called
it, such as `commitWrite`), `Cells`, `Class`, `Error` and `Time`, from
`runtime.stderr`, the `failure` row in `runtime/owner/transport/transport.db`
and any OBSERVE the `usable` gate took after it (`transport.failure` in its
`host-observe` call). The three should agree; write them into the run log.
`"fenced": false` with a guest `-71`/`uncertain control result` block line
would mean nc4 missed a fence path: a finding. Either way nothing is
retried; go to Phase 11 (guard-SIGTERM branch while the runtime serves).

**After READY and `usable` (B, at once, with no pause; the guard's 3600 s
bound runs from the launch).** zq3-r13 paused about 55 minutes here and
lost the whole matrix, and zq3-r22 started Phase 9 about 20 minutes after
READY because the operator waited for a task notification (R22-2); zq3-r14
started Phase 9 about 80 s after READY, zq3-r15 about 55 s, zq3-r23
72 s, zq3-r24 63 s, zq3-r25 about 70 s, zq3-r26 72 s and zq3-r27 66 s (block 2a): run
these lines and Phase 9 straight on, so that Phase 9 starts within 5
minutes of READY. Fill the controller batch plan (F6/F7) from the run's
recorded evidence, check it independently, and fill the READY binding and
the T6/T7/T8 guest requests. The filler takes:
- the boot ID, provider nonce and manifest SHA256 from the journal's
  `guest-ready` and `admission` results, cross-checked with
  `work/enroll-request.json`;
- the m0/m1 mount IDs from the first field of each mount step's
  `mountinfo`.

It refuses unless the run is READY with every step `ok` (including
`usable`), every value agrees and the plan passes the controller's own
validation. It never overwrites an existing plan. **The two `jq` lines
first (tx4, local, read-only):** both must print `true` with `rc=0`. The
watcher refused to sign a proposal without the bound, so a READY run
should never fail them; if one does (`false`, `null` or an error), the
run is not in live mode: record it as a finding and go to Phase 11
through its guard-SIGTERM branch, runtime serving, before any case.
The fill ran both on the committed bootstrap fixture (`true`, rc 0) and
on zq3-r31's legacy files (`false`, rc 1; README). The template's T5
deferral passes through unchanged. One line each:

```bash
# ==== BEGIN Phase-8 block 4 (run each line on its own) ====
jq -e '.Bounds.LiveFamilies == 92' $D/bootstrap-run/work/proposal.json; echo rc=$?   # tx4: the daemon's proposal in live mode; "true" and rc=0 required; anything else: stop before T1, Phase 11 (runtime serving, guard-SIGTERM branch)
jq -e '.Authorization.Enrollment.Bounds.LiveFamilies == 92' $D/bootstrap-run/work/signer-enrollment/enrollment.json; echo rc=$?   # tx4: the signed enrollment carries the same bound; "true" and rc=0 required; anything else: stop as above
python3 -I -B $S/tools/lab/retained9p/fill_plan.py batch --template $D/controller/batch-plan.TEMPLATE.json \
  --template-sha256 ad7e4ffbd3e225878d314268e058023e668ed7bea16bde31edc8ab5e9666ef03 \
  --bootstrap-run $D/bootstrap-run --bootstrap-plan-sha256 13ec0bdb8e735ea4901efa00bf90174155c9255fdbc843e6c19d6aef47ac2f08 \
  --output $D/controller/batch-plan.json | tee $E/p8-batch-fill.json
B=$(jf $E/p8-batch-fill.json sha256); echo "$B"
$S/tools/lab/check-retained9p.sh check --plan $D/controller/batch-plan.json | tee $E/p8-batch-check.json   # plan_sha256 must equal $B
python3 -I -B $D/sh/p9-ready.py $D/bootstrap-run | tee $E/p9-ready.json
U=$(python3 -I -B $D/sh/p9-ready.py --runtime $D/bootstrap-run); echo "$U"
L=$(python3 -I -B $D/sh/p9-ready.py --observe-last $D/bootstrap-run); echo "$L"   # observe_sequence_last: Phase 9 uses L+1; append it to vars.env before the next line
seqinit   # once: create obs-seq.log with L as its first entry; "obs-seq.log starts at L" required. STOP: no OBSERVE can be sent, Phase 11 (runtime serving)
python3 -I -B $D/sh/p10-requests.py $D/controller/batch-plan.json $B $PM $E | tee $E/p8-requests.json
# ==== END Phase-8 block 4 ====
```

Both `p8-batch-fill.json` and `p8-batch-check.json` must show
`"cases_planned": ["credentials", "sync", "metadata", "namespace"]` and
`deferred` with exactly the `mapped-pressure` entry and its q64/f84 re-plan
reason.
Anything else is a refusal-level mismatch: stop, runtime serving.

`p9-ready.py` checks:
- `summary.json` (`ready`, and an integer `observe_sequence_last` of at
  least 2);
- the journal header `homelabfs-zq3-bootstrap-journal/3`;
- the journal's one `ok` `usable` result, whose own `observe_sequence_last`
  equals the summary's;
- the journal's READY record (`CONTROLLED_LOCAL`, two domains, publication
  null, control socket `$R/runtime/owner/control.sock`).

It prints the runtime UUID, cut, epoch, `observe_sequence_last` (L) and
`phase9_sequence` (L+1). Persist `U` and `L` in `vars.env` before `seqinit`.

**`seqinit` (review round 2)** creates `obs-seq.log` once, with L as its
first entry. It never replaces a log, and it refuses once OBSERVE
evidence exists. From then on `tf3` needs a complete, valid log and
never creates one. A missing, empty or damaged log stops every later
OBSERVE before anything is sent (go to Phase 11, which needs no
OBSERVE); never repair or recreate it. The log covers **OBSERVE
only**, not ARM or RESTART. A refused `seqinit` with an empty `L` may
run once more after `L` is persisted. `p10-requests.py` writes:
- `$E/lock-m0.json` (T6);
- `$E/lock-m1-t8.json` (T8);
- unless `PM=skip`, `$E/pod-request.json` (T7).

The mount IDs come from the checked batch plan. If any of these lines
refuses, nothing was written and the runtime keeps serving under the
guard's bounds. A wrong argument (path, pin) may be corrected and the line
rerun. A mismatch in the evidence itself is a run finding: never hand-edit
a plan or request around it; go to Phase 11 (inspection first, runtime
still serving). **A refusal of the third kind** (the helper refuses a file
of the fill, `$D/…`, or fails in its own code, although the line is as
written here; R30-1) **follows the rule "A pinned helper refuses inside
the window"** (rules; Paul's answer (a), which stands: T6, T7
and T8 are unrun and never started, Phase 9, T1 to T4 and then T9 to
T11 may run as written, and Phase 11 follows. Phase 0's `requests` line ran this very helper on the synthetic
plan, so this refusal is not expected.

## Phase 9: READY admission, mount tuple and the SELinux gate (B, 2 min)

**In-run cutoff:** after 22:15 UTC on the run day do not start Phase 9; go
to Phase 11 (top of Phase 8).

**Guard budget (zq3-r13):** Phase 9 starts within 5 minutes of READY, and
its first line is the budget check (Phase 10 explains `gbudget` and its
table). `"decision": "GO"` and `rc=0` are required. `"late_after_ready":
true` (more than 5 minutes after READY) is an operator finding to record;
the budget still decides. Write `launch_utc` and `guard_end_utc` into the
run log. `STOP` (`rc=1`): Phase 9 and T1-T11 unrun (guard budget), Phase 11
through its guard-SIGTERM branch at once.

```bash
# ==== BEGIN Phase-9 block 1 (run each line on its own) ====
gbudget phase9 | tee $E/p9-budget.json; echo rc=${PIPESTATUS[0]}   # guard budget: GO and rc=0 required; STOP: Phase 9 and T1-T11 unrun, Phase 11 (guard-SIGTERM branch)
f3 "doas -n grep -o '\"max_seconds\": [0-9]*' $R/guard/intent.json" | tee $E/p9-guard-max-seconds.txt   # 725: exactly "max_seconds": 3600 (the guard the budget assumes); anything else: record it, and judge every step by hand against the printed value (never a reason to stop the guard)
C="$R/bin/hfs-controlled-runtime --control $R/runtime/owner/control.sock"
tf3 ssh-noop 0 'doas -n true'      # 984 baseline 1 of 3: SSH + doas wall time (each on its own line)
tf3 ssh-noop 0 'doas -n true'      # 2 of 3
tf3 ssh-noop 0 'doas -n true'      # 3 of 3
budgetok phase9 && obsfile observe-p9 $((L+1)) "doas -n $C --operation observe --runtime $U --sequence $((L+1))"   # observe-p9.json exists only after exit 0; a failed reply is kept as observe-p9.failed
cat $E/obs-timing.tsv              # 984 capture check: three ssh-noop lines and one observe line (sequence L+1), each ending in rc 0
python3 -I -B $D/sh/p9-observe.py $E/observe-p9.json $E/p9-ready.json $D/controller/batch-plan.json $B | tee $E/p9-observe-check.json
pgrant p9-observe fields $E/p9-observe-check.json pass=true
jq -c '[.evidence.admissions[]? | {fenced, refresh_error, probe_retries: (.probe_retries // 0), last_probe_retry: (.last_probe_retry // "")}]' $E/observe-p9.json | tee $E/p9-probe-retries.txt   # cy4/by4 observation, no gate: probe_retries 0 and last_probe_retry "" expected; anything else: record it (a recovered retry, its GUEST_PROBE class)
rocky "grep ' 9p ' /proc/self/mountinfo; grep -c ' 9p ' /proc/self/mountinfo" | tee $E/p9-mountinfo.txt
rocky 'getenforce; cat /sys/fs/selinux/enforce; uname -r; dmesg | grep -E "LSM: Security Framework initializing|SELinux: +Initializing"; dmesg | grep -E "hfs.*blocked|view control worker stopped|timed out behind a recall|eagain-exit|did not settle before" || echo no-hfs-block' | tee $E/p9-guest.txt
rocky "ls -Zd $G/m0" | tee $E/p9-m0-label.txt   # 525 (PM-3): the 9p root's SELinux label (nfs_t expected, the rehearsal's finding); record it, never relabel
rocky 'getsebool virt_use_nfs' | tee $E/p9-virt-use-nfs.txt   # 525: read-only; exactly "virt_use_nfs --> on" required
pgrant p9-virt-use-nfs lines $E/p9-virt-use-nfs.txt 'virt_use_nfs --> on'   # 525: "pass p9-virt-use-nfs" required; a STOP (off, or no answer): T1-T11 unrun, Phase 11 through its guard-SIGTERM branch at once; never setsebool
# fv4 (advisory, no gate): the guest's tick rate on the idle guest, after the READY admission and before T1's baseline OBSERVE; about 32 s; tool timeout >= 90 s; record rc and the line, then go on whatever they say; never rerun it under the same name
# 1y4: the workstation's clock right before the tick-rate line (local, no host contact); record the printed value; never rerun it under the same name
(set -C; date +%s.%N > $E/tick-wall-before-t1.txt); echo rc=$?; cat $E/tick-wall-before-t1.txt
(set -C; rocky "/bin/sh -s -- -s times -i 30" < $S/tools/lab/guest-tick-rate.sh > $E/tick-rate-before-t1.txt); echo rc=$?; head -c 4096 $E/tick-rate-before-t1.txt
# ==== END Phase-9 block 1 ====
```

**The tick-rate line (fv4) is the block's last line and never a gate.**
Run it only after every check below passed (it is the last thing before
T1), and the clock line right before it. `rc=0` and one
`guest-tick-rate/1` line with `source=times` and `hz=250` are expected.
If either line was interrupted, record it and go on: do not run it again
(the file exists).

**Expected on this candidate (1y4): `verdict=ok`.** Check these in the
saved file and write them into the run log:
- `ratio` between 0.98 and 1.02 (zq3-r31 on this kernel: 1.0000 here,
  1.0001 in Phase 11 and 1.0000 for the join; zq3-r30, on the periodic
  tick: 0.8490, 0.9484 and 0.6776);
- the `# kernel` line with `CONFIG_TICK_ONESHOT=y`, `CONFIG_HZ_PERIODIC=n`,
  `CONFIG_NO_HZ_IDLE=y`, `CONFIG_HIGH_RES_TIMERS=y` and `CONFIG_HZ=250`.
  The tool prints `CONFIG_NO_HZ_FULL=n CONFIG_NO_HZ=n` between them, so
  check the fields one by one;
- each `# tick-device cpu=N` line with `mode=1` and
  `handler=hrtimer_interrupt` (device `lapic`);
- `cpu0_ticks_per_s` and `loc0_per_s` may now differ from `ticks_per_s`
  (an idle CPU stops its tick): they are no check any more.

**A `slow` verdict is a finding (R-numbered), not a stop**, and so is
`rc=1` (no sample), another `source`, or `mode=0` with
`tick_handle_periodic` (the guest never switched to the one-shot tick:
the config did not take effect under bhyve). Record it and go on with
T1; no line of this sheet depends on the verdict.

**The clock line (1y4).** `ok` only says that jiffies follow the guest's
own clock. Whether that clock follows real time shows in the
`tick-wall-*.txt` files: after the run, `t0_ns` of the second tick-rate
file minus `t0_ns` of the first, in seconds, must match the difference of
the two paired workstation times within a few seconds (each line's ssh
start delay). The pairs: this block's `tick-wall-before-t1.txt` with
`tick-rate-before-t1.txt`; `tick-rate-after-t5.txt` with the clock file
written right before the line that wrote it, `tick-wall-after-t5-p11.txt`
if Phase 11 step 1c ran its two lines, otherwise
`tick-wall-after-t5-p10.txt` (T4's block). A larger difference means the guest's clock itself drifts: a
separate finding, decided after the run, never a stop.

The three `ssh-noop` lines and the OBSERVE line each make exactly one f3
call; `tf3` only adds a line to `$E/obs-timing.tsv` (984 measurement, below).
The `cat` line is local: if the file lacks any of the four lines, record it
(the timing summary would miss them), but it never stops the run.

`p9-observe.py` applies the committed correlator's own checks to this first
post-bootstrap OBSERVE:
- `OBSERVED`, sequence **L+1** (`observe_sequence_last` + 1 from
  `p9-ready.json`), evidence `homelabfs-controlled-evidence/2`, `complete`,
  stage `SERVING` and publication null;
- no RESTART or lost-reply section;
- runtime, cut and epoch equal to READY's;
- exactly one unfenced admission with the batch plan's boot ID, provider
  nonce and both sessions;
- a SERVING service identity with an applied position;
- provider ledgers for both sessions, the view controller ledger and the
  transport high-water.

It also prints each provider's claim counts (`Allocated`, `Retired`,
`Open`) without gating on them. An `Open` count above 0 right after the
`usable` gate's `claims` phase is a finding to record in the run log.

**The probe-retry line (cy4, by4; observation, no gate)** prints the
admission's `fenced`, `refresh_error`, `probe_retries` and
`last_probe_retry` from this OBSERVE. Expected: `fenced` false, no
`refresh_error`, `probe_retries` 0 and `last_probe_retry` empty. A
recovered retry (`probe_retries` ≥ 1, `last_probe_retry` a
`GUEST_PROBE:<reason>` class) is the first sighting of cy4's retry path:
record it; `p9-observe.py` already decides the pass. The fill ran the
line on zq3-r31's `observe-p9.json` (`probe_retries` 0, `""`).

A refused OBSERVE consumes nothing (the runtime refuses a sequence that is
not above the last accepted one): if it says the sequence is stale, check
`L` against `summary.json` and rerun the line once with the right value,
as `obsfile observe-p9-2 …` (the refused reply stays in
`observe-p9.failed`; a used name is never used again) and recording
that `obs-timing.tsv` then has one extra row. The right value is above the
stale one, which `obs-seq.log` already holds; `tf3` sends nothing (rc 4)
for a number that is not. A
lost reply may have consumed `L+1`: then the T1 baseline below uses `L+3`
instead of `L+2` (record it), never `L+1` again.

Expect `"pass": true`. The guest must show:
- **exactly two 9p mountinfo lines** (count `2`): `hfs0` on `$G/m0` and
  `hfs1` on `$G/m1`, each with
  `rw,cache=mmap,hfs_fdattr,msize=65536,trans=virtio,version=9P2000.L.hfs1.4`
  (g64 + bl4: `guest.py` `check_tuple` requires the base options and
  `hfs_fdattr` exactly once right after `cache=mmap`, because every batch
  request carries `"fd_attr": true`; `pod_fixture.py` checks the base
  options as a subset and accepts it);
- **`getenforce` printing `Enforcing`** and `/sys/fs/selinux/enforce` `1`.
  `guest.py` admits every case and lifecycle step only with enforce = 1, and
  `pod_fixture.py` needs SELinux for T7;
- `6.1.190-hfs-xz3`;
- an `LSM: Security Framework initializing` line and a `SELinux:  Initializing.`
  line from the kernel (R31-4: Linux 6.1.190 prints that LSM line at every
  boot; the old pattern `LSM: initializing` needs `lsm.debug` and never
  matched in zq3-r29 to zq3-r31);
- `no-hfs-block`. m64 logs every guest fault block, and a clean session logs
  nothing. The same grep catches 1a4's `view control worker stopped` and
  `initial attributes timed out behind a recall` lines and z25's
  `eagain-exit` and `did not settle before` lines (below).

**Guest log findings (z25; this kernel prints them).** Every block grep of
this sheet (Phase 9, block 2 after a failed step, T8 before and after its
unmount, Phase 11 before and after the unmount) matches the run plan's
pattern `hfs.*blocked|view control worker stopped|timed out behind a
recall|eagain-exit|did not settle before`; T11's capture keeps w25's
three patterns (its correlator input). Read each output so:
- **every `eagain-exit` line is a finding**, even if its step passed: no
  planned case expects one. Record the whole line (`9p-hfs: session <uuid>
  eagain-exit op=<OP> site=<site> number=<n> (-EAGAIN)`: session, `op`,
  `site`, `number`) next to the step that was running. Each `site` has
  its own rate limit (10 lines per 5 s): a site's count is a lower bound;
- **a guest `EAGAIN` with such a line** is attributed from it (name the
  site in the finding); **a guest `EAGAIN` with no such line** is a
  finding of its own: z25's audit missed an exit;
- **`did not settle before its request could be stamped (-ETIMEDOUT)`**
  and **`registration timed out behind a recall (-ETIMEDOUT)`**: a syscall
  waited 30 s for a recall; each is a finding (the second means the host
  committed a result the guest did not adopt);
- sites ending in `-internal` (worker exchanges, the executor's one-shot
  `DRAIN_WRITE`, a page fault's lease exchange, the mount bootstrap) are
  findings too, reported as internal;
- the old rule stands: `no-hfs-block` is a clean guest log, and any other
  output at a step that expects none is a finding.
The run log template has a line for them. **Timing (R37-1):** a gap
between a recall and a guest errno uses the reply's monotonic time only
where a reviewed, token-safe tool outputs it; otherwise it is recorded as
unknown. Never open a ctrl-run `stdout.log` for it, and
`last_failure.wall_ns` (after the fd cleanup, 8.4 s after the error in
zq3-r37) is not the error time.

**Any miss stops before T1:**
- a mount count other than 2, or a different option tuple: a finding
  against g64 (a tuple without `hfs_fdattr` right after `cache=mmap`: one
  against bl4/s64); T1-T8 would refuse at admission, as in zq3-r7;
- `Permissive`, `Disabled` or a missing `/sys/fs/selinux`;
- an `hfs … blocked` line: a session the guest already blocked, as in R7-2;
- a failed OBSERVE check.

Record it as a finding and go to Phase 11 through its guard-SIGTERM branch,
with the runtime still serving. Nothing is relabelled, set, remounted or
retried around it. A missing `LSM`/`SELinux:` dmesg line with `Enforcing`
and enforce `1` is recorded, not a stop: the ring buffer may have wrapped.

**984 measurement (B, read-only, evidence only).** The offline 984 workload
model says the lab passes only if one fresh guest SSH observation costs less
than about 2.4 s. zq3-r10 gave the first samples on f3 (SSH no-op median
0.198 s; OBSERVE net 0.605 s and 0.434 s), zq3-r11 two more (0.466 s and
0.483 s; zq3-r12 stopped before Phase 9), zq3-r13 one (0.651 s; SSH
no-op median 0.21 s) and zq3-r14 two (median 0.493 s, max 0.521 s; zq3-r15: median 0.483 s, max 0.491 s; SSH
no-op median 0.329 s; zq3-r20: net median 0.56 s; zq3-r21: SSH no-op
median 0.223 s, net median 0.474 s, max 0.546 s; zq3-r22: SSH no-op
median 0.222 s, net median 0.447 s, max 0.596 s; zq3-r23: SSH no-op
median 0.206 s, net median 0.442 s, max 0.62 s; zq3-r24: SSH no-op
median 2.016 s, so the net times were uninformative, R24-2; zq3-r25: SSH
no-op median 0.216 s, net median 0.498 s, max 0.546 s; zq3-r26: SSH no-op
median 0.19 s, net median 0.495 s, max 0.614 s; zq3-r27: SSH no-op
median 0.218 s, net median 0.533 s, max 0.802 s); this run adds more, and the line
after the Phase 9 OBSERVE checks that they were captured. Each OBSERVE takes a
fresh guest observation (the runtime refreshes the guest Admission for it),
so its wall time is an upper bound for that cost. `tf3` records the wall
time of the Phase 9 OBSERVE, the T1 baseline and every `obs` OBSERVE in
Phase 10 in `$E/obs-timing.tsv`, next to the three `ssh-noop` lines above
(the SSH + doas overhead each line also pays). It is summarised twice: the
T4 block ends with `p9-timing.py … | tee $E/p10-timing-after-t4.json`, and
Phase 11 starts with the final summary, whichever step the matrix stopped
at:

```text
# ==== BEGIN Phase-9 block 2 (text: not a command, never run) ====
python3 -I -B $D/sh/p9-timing.py $E/obs-timing.tsv | tee $E/p10-timing-final.json   # runs in Phase 11, shown here for reference
# ==== END Phase-9 block 2 ====
```

`p9-timing.py` prints the ssh-noop median, each OBSERVE's wall and net
seconds (wall minus the ssh-noop median), their median and maximum, and
`net_max_below_984_bound` against 2.4 s. Write the median and the maximum
into the run log (see the [run log template](#run-log-template)). The number
never stops the run, but a net time near or above 2.4 s is a finding for
984. The `usable` gate's own OBSERVEs are not timed individually (its
journal records only the step); `summary.json` gives their count
(`observe_sequence_last`).

## Phase 10: gate matrix (B inside the window, about 20-30 min)

**In-run cutoff:** no new case or lifecycle step after 22:15 UTC on
the run day; the remaining steps are recorded unrun and Phase 11 starts at
once, with its step 5 poweroff before 22:45 UTC (top of Phase 8).

Order **T1-T4, T7, T6, T9, T10, T11, T8** (t25, R36-1: the T7-early
order); T5 is **unrun (deferred, re-plan pending)**.
**T7 while `gbudget T7early` says GO, or after its STOP with `"then":
"T7alone"` while `gbudget T7alone` says GO (145):** a `T7early` STOP with
`"then": "T7alone"` runs the "Phase-10 T7alone path" block instead of
block 8 (T7 alone still fits; T6 then gets its own `T6late` gate); a
STOP of `T7early` or `T7alone` with `"then": "T6late"` leaves T7 unrun
(guard budget) and T6's block follows; with `"then": "phase11"` T7 and
the rest are unrun and Phase 11 follows; `"then": "T9"` (kept in the
tool, not reachable in practice: T9's latest start lies before both)
leaves T7 and T6 unrun and the T9 precondition follows.
**T6 only after a T7 that passed or never started** (the "T6 after T7"
check below; it fails closed), **and only while `gbudget T6late` says
GO:** on a STOP with `"then": "phase11"` Phase 11 follows (`"then":
"T9"`, kept and not reachable in practice: T6 unrun, the T9
precondition follows). **T9 only while `gbudget T9` says GO;** its STOP
after T7 and T6 is the priority working as designed: record T9, T10 and
T11 "dropped by priority (145)", then T8 by its own budget line and
Phase 11.
Stop dependent steps on the first failure (dependencies are named per step). Results are pass, fail, unsupported, unrun
or uncertain; none of the correlator records is acceptance. Two clocks run:
the guard's 3600 s from the Phase 8 launch (the guard budget below), and
the controller's 3600 s from `probe` (later commands refuse and preserve).
Set once:

```bash
# ==== BEGIN Phase-10 block 1 (run each line on its own) ====
CTL=$S/tools/lab/check-retained9p.sh
CR=$S/tools/lab/retained9p/correlate.py
OUT=$D/ctrl-run
# ==== END Phase-10 block 1 ====
```

**Guard budget (zq3-r13 lesson; B, local).** The guard stops the runtime
3600 s after the Phase 8 launch, whatever the operator does. Before each
step below that needs the live runtime, its first line is `gbudget STEP`
(`session.sh` over `sh/guard-budget.py`; it takes the guard start from the
journal's `launch` intent, a little before the real start, so it errs on the
safe side). Each step starts only if `"decision": "GO"` (`rc=0`): now is no
later than launch + 3600 s − (the step's worst-case seconds + a 300 s
Phase 11 reserve). **be4:** the step seconds are the run plan's be4 worst
cases (each lifecycle step 195 s, T7's run 465 s since 045), not zq3-r14's 300 s
per case. **T1-T4 (since the zq3-r32 fill):** only enforced limits plus 90 s of slack.
A dispatch is 255 s plus up to 4 s to end its ssh. An OBSERVE is 50 s
plus 5 s to the kill: the daemon may use 5 + 30 + 5 s and ssh 5 s to
connect. `retainwait` is 3 × 11 + 2 × 10 + 2 × 55 = 163 s.
`basewait` is 11 s more for its pass (174 s), and `caseok` is 11 s. The reserve keeps time for what still needs the serving runtime
after a step: the case-failure capture block (live owner snapshot,
`runtime.stderr`, fence record) and Phase 11's `pgrep -U root` and one
SIGTERM. `gbudget` alone prints the remaining guard seconds at any time.

| Step | Worst-case s (be4) | Latest start (launch +) | zq3-r14 budget |
|---|---|---|---|
| Phase 9 | 215 (no guest.py dispatch 180 + fv4's tick-rate line 35) | 3085 s (51:25) | 180 |
| T1, T2, T3 (each: baseline OBSERVE 55 + `basewait` 174 + `caseok` 11 + probe 259 + retained OBSERVE 55 + `retainwait` 163 + release 259 + slack 90) | 1066 | 2234 s (37:14) | 300 |
| T4 (the same 1066 + fv4's tick-rate line after the release 35) | 1101 | 2199 s (36:39) | 300 |
| T7early gate (145: T7 765 + the largest measured gap 71 + T6late 460, so a worst-case T7 still leaves T6 its own GO) | 1296 | 2004 s (33:24) | 420 |
| T7alone gate (145 review round 1: T7 765 alone, offered only by a `T7early` STOP; T6 then gets its own gate) | 765 | 2535 s (42:15) | 420 |
| T7run (the started T7's `pod_fixture.py run` line: `RUN_SECONDS` 465, plus setup and teardown; 045) | 765 | 2535 s (42:15) | 420 |
| T6late gate (145: T6 460 (lock probe overall 400 + SSH and operator 60; 045) alone, nothing has to follow it) | 460 | 2840 s (47:20) | 180 |
| T9 (with T10, so the pair stays together: three steps of 195 + ARM, OBSERVEs, RESTART, slack 405; since zq3-r39: w35's re-read wait, at most 71 s, and the precondition helper, about 1 s, come out of that slack, which leaves about 333 s) | 990 | 2310 s (38:30) | 540 |
| T10 (one step 195 + OBSERVE, RESTART, slack 195) | 390 | 2910 s (48:30) | 240 |
| T8 while the runtime still serves (T10 not FENCED; `rockyt` 270 + one dispatch 255 + 15) | 540 | 2760 s (46:00) | 360 |
| T11, and T8 after a FENCED T10 | none: the runtime and guard have already ended | in-run cutoff only |

The launch time is in the journal (`gbudget phase9` prints it as
`launch_utc`, with `guard_end_utc` and each step's `latest_start_utc`);
write the launch time and the guard end into the run log at Phase 9.
**The worst cases do not all fit** (Phase 9 215 + T1-T4 4299 + T6 460 + T7
765 + T9 with T10 990 + reserve 300 = 7029 s > 3600 s; the T9
precondition adds its pod check, about 5 s, and only after a T7 that
left a container running its one bounded wait of at most 8 × 30 s plus
eight checks, about 285 s, before `gbudget T9`, which charges it: 7319 s
at worst); the be4 review
kept the 3600 s guard and accepts early stops on slow runs, and 145
decides which steps a slow run drops: T9-T11 first, then T6, and T7
last. Every step
still ends at least 300 s before the guard's bound. A case started just
before the 22:15 UTC cutoff ends by 22:33:21 (T4's 1101 s), before the 22:35 fallback,
so the 22:35 and 22:45 steps and Phase 12 keep their times. **The
measured timelines past T4 are zq3-r36's and zq3-r39's**
([run plan, 145](../../zq3-run-plan.md#guard-priority-t7-and-t6-before-t9-t11-145)):
zq3-r39's T1-T4 ended at about + 1255 s and its T7 line started at
+ 1260 (195 s); zq3-r36's T1-T4 ran from + 184 to + 1447 s, T6 192 s,
T9 with T10 92 s. With them `gbudget T7early` runs at about + 1260 s
(zq3-r39) or + 1461 s (zq3-r36): GO with 744 s or 542 s to spare;
`gbudget T6late` at about + 1466 or + 1667 s: 1374 s or 1172 s to spare;
`gbudget T9` at about + 1950 or + 2152 s (with a worst pods wait): 359 s
or 158 s to spare; the matrix ends by about + 2172 or + 2374 s. **The
line caps against the next gate:** a T7 line cut at its 750 s cap after
`T7early`'s latest start ends at 2004 + 750 + 71 = 2825, 15 s before
`T6late`'s latest start; a T6 line cut at its 460 s cap after `T6late`'s
latest start ends at 3300, the reserve's start (0 s, accepted: no gate
follows T6late). Older figures: T1's probe took 183,
180 and 194 s in zq3-r25 to zq3-r27 (the admission alone 7.3, 6.6 and
8.9 s) and 186 s in zq3-r29's attempt 4 (release 116 s). zq3-r30
measured T1 to T4 on the slow tick: probes 192, 115, 137 and 48 s,
releases 122, 85, 83 and 61 s, and Phase 11 began 1,182 s after the
launch. zq3-r31, on the one-shot tick: T1's probe 193.5 s, its release
176.4 s; T2 failed after about 100 s (R31-1). zq3-r34: T1's probe
200.8 s, its release 124.8 s, a 71 s gap to T2 (the largest measured,
which 725 charges between T7 and T9); T2's `next` 124.1 s; T2's release
failed after 32.9 s (R34-1). The measured table is in the
[run plan](../../zq3-run-plan.md#guard-budget-for-a-full-matrix-725-r35-pre-mortem-pm-4)
(725), and the 145 section for zq3-r39's T7 (195 s). So
whether the whole matrix fits is unknown, and `gbudget` alone decides
what still starts. **`STOP` (`rc=1`): do not start the step.** Record it and every
remaining step as unrun (guard budget), then go to Phase 11 through its
guard-SIGTERM branch while the runtime still serves (a T9 that would start
after 38:30 is unrun with T10 and T11; T8 then also runs only if its own
budget line says GO). **The three exceptions are `gbudget T7early`,
`gbudget T7alone` and `gbudget T6late` (725, t25, 145):** their STOP
prints `"then"`. For `T7early`: with `"then": "T7alone"` run the
"Phase-10 T7alone path" block (its own first line is `gbudget T7alone`);
with `"then": "T6late"` record T7 unrun (guard budget) and go to T6's
block (T7 never started, so T6 may run; its own `gbudget T6late` line
decides); with `"then": "T9"` record T7 and T6 unrun and go straight to
the T9 precondition block (then block 9, whose own `gbudget T9` line
decides). For `T7alone`: `"then"` is `T6late`, `T9` or `phase11`, read
as for `T7early`. For `T6late`: with `"then": "T9"` record T6 unrun and
go to the T9 precondition block. With `"then": "phase11"` the rule above
applies. A `gbudget` refusal (`rc=2`: no `/3` journal or not
exactly one `launch` intent) means a wrong path or a broken run: record
it, and judge the time from the journal's `launch` line by hand.

**Lifecycle sequences (shifted by L).** Every OBSERVE, ARM and RESTART needs
a sequence strictly above the last accepted one. The b84 `usable` gate used
1 to L (`observe_sequence_last`), Phase 9 used L+1 and the T1 baseline uses
L+2 (both computed from `L`: `correlate.py command` needs the controller run,
which `probe` creates). Every later command comes from `correlate.py
command`, whose sequence is the latest reply's plus one: through `obs` for
OBSERVE, directly for ARM and RESTART. Expected sequences if nothing is lost
(four cases, T5 deferred; since zq3-r36 each case also takes 225's two
release-evidence OBSERVEs, the pre-release one through `obs` and the
post-release one from `nextseq`, so every row after T1's retained OBSERVE
moved; the zq3-r8 column is the old table, history only):

| Step | Sequence | zq3-r8 sheet (L = 0) |
|---|---|---|
| `usable` gate OBSERVEs | 1 … L | none |
| Phase 9 OBSERVE | L+1 | 1 |
| T1-T4 baseline, retained, pre-release, post-release | (L+2 … L+5), (L+6 … L+9), (L+10 … L+13), (L+14 … L+17) | 2/3 … 8/9 |
| T9 pre-arm, ARM, post-CALL | L+18, L+19, L+20 | 10, 11, 12 |
| T10 post-quiesce, RESTART | L+21, L+22 | 13, 14 |

`obs` prints each reply's sequence; compare it with the table and record a
difference. Each `basewait` or `retainwait` retry takes one extra sequence
and moves every later row of the table up by one. A number is also used
up once `tf3` has recorded it, even if the call was never sent or was
killed. Gaps are fine: the daemon only refuses a number that is not above
the last accepted one, and neither `controller.py` nor `correlate.py`
needs consecutive numbers. A refused or lost command is never resent with the same
sequence (rules above).

**T5 `mapped-pressure`: unrun (deferred).** The batch plan declares it in
`deferred` with its reason, so `next` after T4's release refuses ("a
remaining case") and no T5 line exists. q64/f84 fixed the view-lifetime wall
that first deferred it (retired view tickets recycled, ACK archive and recall
UUIDs pruned), but T5 is not yet re-planned or sized for the full 4 MiB
canary. Record it in the run log and the result as "T5 unrun (deferred,
re-plan pending)", never as passed. zq3 acceptance stays incomplete.

**Per case (T1-T4).** Baseline OBSERVE right before the dispatch,
**`basewait CASE`** (2q4: no recall in flight at the baseline), the case
(`probe` for the first, `next` afterwards), the retained OBSERVE while its
payload is in the guest, **`retainwait CASE`** (below), `correlate.py
case`, then `release`. **Dispatch only after `baseline-ready`, and
correlate only after `retained-ready`.** Each dispatch line starts with
`caseok CASE &&` (review round 2). `basewait` first removes the old
`case-pass.json` and clears `BL` and `RT`, before it checks anything.
When it accepts a baseline, it writes a new pass with the case, the
file's name, its SHA256 and its sequence. `caseok` refuses, and sends
nothing, unless `BL` and the pass name this case's baseline, the file
is unchanged and still the newest OBSERVE in `obs-seq.log`, and
`p10-baseline.py` passes again. On any other `basewait` end
(`baseline-timeout`: a recall still in flight after two fresh OBSERVEs;
`baseline-unusable`, `observe-exists`, `observe-failed` or
`observe-no-sequence`) `BL` is empty: the case and the rest of the matrix are unrun, record the lines
as a finding and go to Phase 11 with the runtime serving. The correlator
refuses unless both OBSERVEs are complete and SERVING on the same runtime,
cut and epoch, the applied position advanced, and (from the second case on)
the baseline follows the previous case's release in the same incarnation.
**Domain rule (2q4, R27-1):** each admitted domain keeps its phase, and its
fence must change by exactly the recalls that completed on it (as a
participant) between the two OBSERVEs, with `REOPENED` at both ends if it
moved. A recall OPEN at the baseline, or one in between (one still OPEN at
the retained OBSERVE included) that did not complete unfenced, refuses, and
so does a history that does not hold every recall in between.
**`retainwait CASE`** (from zq3-r28's review round 1) waits out only that last case.
`sh/p10-retained.py` judges the baseline and every retained OBSERVE so far
with the correlator's own functions:
- **it waits** only if exactly the newest recall is OPEN and unfenced and
  every other new one is COMPLETED and unfenced. The OPEN recall's
  participants are not judged on phase and fence yet; every other domain
  is. It waits 10 s in the foreground and takes a fresh OBSERVE, at most
  twice (`-retained-2`, `-retained-3`; all are kept, none overwritten);
- **it stops on anything else**: an ABANDONED or fenced recall, an unknown
  outcome, or missing or malformed evidence. It also stops if any
  retained OBSERVE, the first included, fails a check that does not
  depend on the OPEN recall, or undoes something an earlier one showed.
  **The first must already show the applied position ahead of the
  baseline**, so background activity during the wait can never stand in
  for the case's own effect;
- **`retained-ready` sets `RT`** to the last retained OBSERVE, and only
  once no new recall is OPEN there. It accepts nothing: the unchanged,
  full `correlate.py case` still judges `$BL` and `$RT`, and any refusal
  still stops the matrix;
- **any other end leaves `RT` empty:** no `correlate.py` and no `release`.
  The payload stays in the guest, T1-T4 are incomplete, and the run goes
  to Phase 11 with the runtime serving.

`RT` is also the previous OBSERVE of the next case's baseline and of T9's
`t9-pre-arm`, because its sequence is the last one accepted. `basewait`
clears it once the next baseline has used it. **Record both journal
positions** (the first and the last retained OBSERVE in
`retainwait-CASE.jsonl`, with `applied_moved_during_wait`): a later
OBSERVE also covers what ran in the background during the wait.

Expect `probe`/`next` to end with the case `payload-retained-awaiting-correlation`
and `release` with it `released` (each prints the controller state, which
repeats `cases_planned` and `deferred`). A correlator refusal leaves the
payload retained: stop (T1-T4 incomplete), Phase 11 with the runtime
serving.

**R11-1 check (y94; z94 merged since zq3-r15; 0a4 is in this candidate's daemon).** zq3-r11's T1 failed in
admission: the m0 root OPEN parked for 43.6 s behind an all-domain recall
that its own observation lease started (z94), the host answered m0's early
DRAINED STALE, the guest stopped its view worker (`error -116`) and blocked
m0 (`blocked by QUERY timeout on OPEN (-110)`), and the probe ended
`dispatching-uncertain` after 44.7 s. With y94 the early DRAINED is answered
BLOCKED and accepted once m1's INSTALLED_DRAIN arrives, so the recall
completes and each case should be admitted and pass. z94 removed the
recalls a read-only OPEN started, but lease releases still start them (je4),
so expect recalls during admission: they show as a gap at
`open-root` → `stat-root` in `p10-admission.py` (evidence, not a stop).
Each case's `ctrl-run/$CASE/stdout.log` carries the y84 `admission-step`
events; `p10-admission.py` summarises them after T4 (below) and flags
`deadline_hit` and `etimedout` (errno 110 in the failure, in any `reply` event
or in any `errno`/`*_errno` observation field). **If a case fails or is
uncertain**, before
Phase 11 run, each on its own line (the second shows whether a block line, a
`view control worker stopped` line, an `initial attributes timed out
behind a recall` line or z25's `eagain-exit` or `did not settle before`
line appeared; "Guest log findings", Phase 9):

```bash
# ==== BEGIN Phase-10 block 2 (run each line on its own) ====
CASE=credentials; printf '%s=%q\n' CASE "$CASE" >> $D/vars.env   # the failing case's name: credentials (T1), sync (T2), metadata (T3) or namespace (T4)
python3 -I -B $D/sh/p10-admission.py $OUT/$CASE/stdout.log | tee $E/p10-admission-$CASE.json
jq -S . $OUT/$CASE/transport.json | tee $E/t-fail-transport.json; echo rc=${PIPESTATUS[0]}   # y15 (R33-1): the dispatch's token-free transport record; rc=0: read it (outcome, returncode, ssh_error_exit, seconds_silent_before_end, stderr_last_line, last_progress); any other rc: the file is missing or unreadable, record it and go on (never a stop); never read stdout.log for this (release tokens)
jq -S . $OUT/$CASE/release/transport.json | tee $E/t-fail-release-transport.json; echo rc=${PIPESTATUS[0]}   # 225: only after a failed release (the case passed and was correlated); rc=0: read last_failure (syscall, role, record_consumed, payload_index, errno, wall_ns) and last_failed_reply (Release evidence, rule 1); after a failed case the file does not exist: skip this line
jq -c '{last_failure, last_failed_reply, outcome, returncode, ssh_error_exit}' $E/t-fail-release-transport.json   # 225: only after the line above printed rc=0; the release failure's call and its guest time
rocky 'dmesg | grep -E "hfs.*blocked|view control worker stopped|timed out behind a recall|eagain-exit|did not settle before" || echo no-hfs-block' | tee $E/t-fail-guest-block.txt
f3 "doas -n tar -c -f - --exclude control.sock -C $R runtime/owner" > $E/$CASE-owner-live.tar   # live owner snapshot first (holds transport.db)
f3 "doas -n cat $R/guard/runtime.stderr" > $E/t-fail-runtime-stderr.txt
N=$(nextseq); echo "$N"; printf '%s=%q\n' N "$N" >> $D/vars.env   # the failure OBSERVE sequence: one above the highest OBSERVE sequence sent so far (session.sh nextseq over obs-seq.log, which tf3 writes before each send, so retries and killed or lost calls count); the log covers OBSERVE only, so after an ARM or RESTART the daemon can refuse N; never edit N: after a refused sequence, run this line again
obsfile obs-$CASE-fail "$N" "doas -n $C --operation observe --runtime $U --sequence $N"   # yf4 direct form, never the obs helper (correlate.py refuses after a failed case). Only after a REFUSED reply: run the N line again, then this line once more as obsfile obs-$CASE-fail-2 (the first reply stays in obs-$CASE-fail.failed). A failed or killed OBSERVE (runtime gone, rc 124 or 137) is recorded, never retried
python3 -I -B $D/sh/p11-fence.py $E/t-fail-runtime-stderr.txt $E/$CASE-owner-live.tar $(ls $E/observe-p9*.json $E/obs-*.json) | tee $E/t-fail-fence.json   # nc4 fence record: "fenced" false expected
python3 -I -B $D/sh/recalls.py $E/recalls-t1.json $(ls -tr $E/observe-p9.json $E/obs-credentials-*.json 2>/dev/null) | tee $E/recalls-t1.txt   # ce4: recall timing after T1 (pass or fail); findings, never a gate   # only when CASE=credentials (T1); other cases: Phase 11 step 1b covers them
# ==== END Phase-10 block 2 ====
```

(the block takes the live owner snapshot `$E/$CASE-owner-live.tar` first and
feeds it to `p11-fence.py`, review round 1; its fresh OBSERVE is the yf4
direct form (zq3-r19 ran it as written): zq3-r18 found that the `obs` helper refuses after a failed
case, so the `obsfile` line takes `N` from `nextseq`, and its own
run-log line records the value used), and then
take the second snapshot after the block lines, as zq3-r10 and zq3-r11 did
for T1, **with its R25-2 check in block 2b** (the zq3-r26 fill review: the
check and the retry are now commands, and the dry run runs them). The
block records the snapshot's `rc` in `$E/$CASE-owner-after.rc` and lists
the archive with `tar -tf`; if either failed (zq3-r25's printed `(null)`,
rc 1, and the archive was short), it renames the truncated file to
`$E/$CASE-owner-after.truncated-tar-null.partial` and takes **one**
read-only retry as `$E/$CASE-owner-after-2.tar`; a retry that fails the
same check is renamed `$E/$CASE-owner-after-2.truncated-tar-null.partial`
too, recorded and never retried again. So Phase 11 step 1a's
`*owner*.tar` glob only reads complete archives. Each line is
self-contained (the wrapper runs each in its own bash) and prints what it
did; record the printed lines in the run log (R27-3: every line is now one
simple command, a session.sh function):

```bash
# ==== BEGIN Phase-10 block 2b (R25-2 owner snapshot; run each line on its own, after block 2) ====
ownersnap owner-after    # second owner snapshot, after the block lines (as zq3-r10 and zq3-r11 did for T1); prints its rc and keeps it in $E/$CASE-owner-after.rc
ownercheck owner-after   # R25-2 check: rc 0 and a readable archive, else it is renamed .partial (never read by Phase 11 step 1a)
ownerretry               # the ONE read-only retry, only if the line above renamed the first; otherwise prints no-retry-needed
ownercheck owner-after-2   # a truncated retry is renamed .partial too: recorded, never retried again; prints no-retry-taken without a retry
ls $E | grep owner   # what Phase 11 step 1a's *owner*.tar glob will see (only complete archives end in .tar)
# ==== END Phase-10 block 2b ====
```

Record as findings, never retry:
- `deadline_hit` with `admission_ms` null: admission took over guest.py's
  150 s admission alarm (be4; one hfs syscall can take about 90-120 s; the
  Deadline ends the request only when the syscall returns);
- a long admission that still passed (`admission_ms` well above zq3-r14's
  roughly 17 s, or one gap of several seconds): a finding to record with
  the recall it lines up with (fence or domain-sequence steps in the
  owner snapshots/OBSERVEs); with z94 the root OPEN should start none, and
  with ie4 a recall during an observation should cost a re-acquire, not an
  `ESTALE`, with re4 and qe4 a host BLOCKED should cost a release and a
  retry after retirement progress, not an `EAGAIN`, and with 2f4 a grant
  that beats the guest's fence raise should cost a re-query, not an
  `EKEYREJECTED`, with 1h4 a busy retirement round should be waited for
  (`local retirement mutex busy`) and an expected-target BLOCKED
  re-checked, not an `EAGAIN`, and with 4h4/3h4 (and now tj4/wj4) an
  observation after the guest's own change should get an advance, not a
  recall, and with vj4 a creating CALL should be admitted past its own
  observation leases (`self_admissions`), not start a CALL_CONFLICT recall,
  and with 6m4 a call or view ticket whose charge fails should retire every
  session of the provider and retry once, not fail `ENOSPC`, and with km4 a
  child's `VIEW_RETIRE` refused while another process holds a lease should
  come back `BLOCKED` (offered again later), not block m0 on `VIEW_RETIRE
  (-110)`, and with 9n4 a charge whose own km4 round freed nothing while a
  concurrent round freed requests should retry once (`a concurrent round
  freed requests, retrying the charge once`: expected, recorded, never a
  finding on its own), not fail `ENOSPC`; record every `retired under
  charge pressure` line with its lane usage (`<lane> lane used X of Y
  bytes, S of L slots; <outcome>`); a `nothing freed, the charge fails`
  outcome is a finding (with that usage and the errno it causes); and
  with gn4 a child's VIEW_ACQUIRE should find its release ticket already
  charged (a full control lane refuses the acquisition before any host
  lease, so no host lease is stranded), and a charge-pressure round should
  also retire released view tickets: the round line carries `view retire
  <errno>` after the request count. **`view retire 0`** (a family's floor
  advanced, so the round returned control-lane bytes) followed by no
  further line is gn4 at work: expected, recorded, never a finding on its
  own. **`view retire -11`** means nothing was retirable or every
  VIEW_RETIRE came back BLOCKED: record it; it is a finding only if the
  charge then fails. **Any other `view retire` errno** is a finding:
  record it with its round line. **`charge still failed after the retry:
  error <e>, <lane> lane used X of Y bytes, S of L slots; the charge
  fails`** is always a finding (the retry did not fit). **et4 (kt4, run
  plan):** every grant (`open`, `creat`, a path walk, `mkdir`, `symlink`, a
  new process's first operation) prepays its cleanup units, so a grant
  that cannot charge them fails `ENOSPC` with that line or with `claim
  window full: <n> requests + <u> units of 48`. Such a line at a grant is
  expected only right after a case that fills the lane or the window on
  purpose, and **no case in this sheet does**: in every case either line
  is a finding (record the opcode, the lane usage and the failing
  syscall), and so is any `DESCRIPTION_RELEASE failure`, `FORGET failure`
  or `process-exit failure` block line. Record per case, from the
  OBSERVEs, each domain's unretired claims against the host window (52 per
  domain; the guest holds at most 48) and the `processes` count against
  `MaxClaims` 128 (jt4 recycles it at an OK `PROCESS_EXIT`). With hp4 the host
  refuses a VIEW_RETIRE range only while one of its tickets is the
  GRANTED acquisition of a still active lease, so a process's answered
  releases retire beside its next observation lease and the round's
  `view retire` should return 0 on a full control lane: **a `view retire
  -11` on the control lane during T1 followed by `charge still failed
  after the retry` is still a finding, R25-1 again** (a finding against
  hp4: record the round line, the lane usage, the failing call, which in
  zq3-r25 was guest.py's retention `lstat`, and the host's view
  controller `Leases`/`Tickets` at the failure OBSERVE, which were 8 and
  22 in zq3-r24, 0 and 0 in zq3-r25, 1 and 4 in zq3-r26 from m0's
  blocked session, and 0 and 0 in zq3-r27); during T1's access children it is R24-1 again; on
  the ordinary lane it is R21-1/R23-1 again; zq3-r26 and zq3-r27 ran
  no charge-pressure round at all;
- **READDIR (zp4, 1q4/7q4):** T1's retention inventory ends with
  `os.listdir` of the leaf (a 9p READDIR), and it is **expected to pass**
  (zq3-r27 passed it). **Any guest `blocked by malformed READDIR page on
  READDIR (-71)` line is a finding: R26-1 again** (record it with the
  failing call and m0's last provider claim). **So is a READDIR page the
  host refused** (missing or foreign directory attributes, a wrong entry
  count, order or name, or a wrong entry object or attribute): the claim
  ends **TERMINAL with code IO in the same CALL**, QUERY answers the guest
  `TERMINAL/IO`, the guest's `listdir` fails with an error at once, and
  `Open` returns to 0. Look for a terminal READDIR with code IO, not a
  pending claim. Record its number, status, code and the guest's errno
  from the failure OBSERVE, the owner snapshots and `p10-admission.py`'s
  token-safe failure record (never open the case's ctrl-run `stdout.log`:
  it holds release tokens; r35);
- **advance retry (3q4/5q4):** these two guest lines (rate-limited, after
  `9p-hfs: session <uuid> `) are **expected**; record each with its time:
  `observation VIEW_ACQUIRE advance not adopted (view reinstalled since the capture); releasing that lease and acquiring again with advance`
  and
  `observation VIEW_ACQUIRE advance not adopted (view left LIVE since the capture); releasing that lease and acquiring again with advance`.
  `recalls.py` gives each recall's trigger, scope and phase durations.
  **An `EXPECTED_TARGET` recall** (ar4; cases and releases alike), in
  this order:
  1. after an `advance not adopted (view reinstalled since the capture)`
     or `(view left LIVE since the capture)` line of the same session, it
     is **R27-2 again**, a finding against 3q4/5q4 (record the line, the
     recall and `controller.recalls.blocked`);
  2. otherwise with scope `ALL`, it is **expected** (xf4 condition 4: the
     host could not advance). Record the step it fell in, by matching the
     guest time of that session's 1h4 `BLOCKED for the target before a
     reinstall` line with the failure offsets `p10-admission.py` reports
     (token-safe; never the case's `stdout.log`; if no token-safe time
     exists, record the gap as unknown);
  3. otherwise (scope `DOMAIN`), it is a finding against xf4 (tj4/wj4),
     reported for a look (a DOMAIN fallback can be legitimate, but the
     sheet cannot tell);
- the failing syscall: yf4's `guest.py` names it in the failure record
  (`p10-admission.py`'s `failure`; never open the case's `stdout.log`); write it into
  the run log with its errno (an `EOPNOTSUPP` is R18-1 again, a finding
  against vf4; an `EAGAIN` with a guest `retry limit reached` line is
  R19-1 again, a finding against 1h4; an `EACCES` for a non-owner below
  the 0700 root is R20-1 again, a finding against sj4; an `ENOSPC` (with
  guest `blocked by … (-28)` lines, or after a `nothing freed, the charge
  fails` or a `charge still failed after the retry` line) is R21-1,
  R22-1, R23-1, R24-1 or R25-1 again, a finding against 6m4, km4, 9n4, gn4
  and hp4; an `EACCES` from the inventory's `listdir` after a `malformed
  READDIR page` block line is R26-1 again, a finding against zp4; an
  error from it with a terminal READDIR claim of code IO (no block line)
  is a host-refused page, a finding,
  and a guest `blocked by uncertain control result on
  VIEW_RETIRE (-110)` line is R22-1 again, a finding against km4; since
  9n4 a forked child's failure names its syscall too (`"syscall"` in the
  child's reply, `(child <syscall> errno <n>)` in the parent's refusal):
  write both into the run log;
  an errno from an fd-based call (`fstat`, `fchmod`, `fchown`) is a finding against s64);
- `etimedout` true (`etimedout_at` names the event and field): a syscall
  waited 30 s for a view stuck in a recall (1a4) and failed `ETIMEDOUT`,
  whether the step failed on it or recorded it as an observation;
- a `view control worker stopped` line: the guest stopped a view worker;
  the line names the session, the worker step, the host event and ACK
  phase and the host status (an `ack DRAINED, host status STALE` pair would
  be R11-1 again, a finding against y94);
- a case that ends `dispatching-uncertain` or with a dispatch error: the
  controller's dispatch bound (request + 15 = 255 s) ended before the
  guest did, or the guest SSH session was lost (be4: safe and accepted,
  payload and evidence kept, never replayed). `t-fail-transport.json`
  (y15) says which: `outcome` `timeout` with `killed_by_controller` true
  is the bound; `ssh_error_exit` true (OpenSSH's 255) with a
  `stderr_last_line` such as `Timeout, server … not responding.` is a
  lost transport, which the keepalive (10 s × 6) declares only after about
  70 s of silence (`seconds_silent_before_end`). Write `outcome`,
  `returncode`, `ssh_error_exit`, `seconds_dispatch_to_end`,
  `seconds_silent_before_end` and `last_progress` into the run log (R33-1
  check);
- `t-fail-fence.json` `"fenced": true`: a host transport fence (R12-1
  check above); write its `Site`, `Cells`, `Class`, `Error` and `Time`
  into the run log.

A `DESCRIPTION_RELEASE … (-11)` block line again is a finding against x84.

**R12-1 check (nc4; with oc4 and pc4 the guest names the reason).** A case
(or any later step) that meets a host transport fence shows a guest
`blocked by …` line and a `guestbridge: transport failed at` line in
`runtime.stderr`. Since oc4 the guest line carries the exporter's reason:
`(-112), exporter ERROR 5` (UNAVAILABLE: the exporter found the host
transport down), where zq3-r12 saw `uncertain control result … (-71)`. The case-failure block above captures the
fence record (`t-fail-fence.json`): a fence is a finding against nc4 (its
`Site` names where); the runtime cannot recover from it (the transport
answers Unavailable from then on), so the matrix stops there and Phase 11
runs through its guard-SIGTERM branch.

**Release evidence (225, R34-1; every release in T1 to T4).** R34-1 is
not fixed in this candidate (nor R37-1, the same class outside a
release). zq3-r34's T2 release failed with `EAGAIN` at
the payload `stat`, and nothing then could tell its three candidates
apart ([R34-1](../../R34-1-release-eagain.md)). So each case's block
wraps its release line in these lines, in this order:
1. **(b) the OBSERVE right before** (`obs $RT obs-CASE-pre-release`):
   225's `Holds` baseline for m0's provider;
2. **(a) a clock sample** (`tN-release-clock-before.txt`): the
   workstation's clock, the guest's `CLOCK_REALTIME` and uptime, the
   workstation's clock, f3's Unix time in ns, the workstation's clock.
   `last_failure.wall_ns` is the guest's `CLOCK_REALTIME`, while
   `Holds.LastMs` is f3's Unix time in ms: the guest−f3 offset is the
   guest reading minus the f3 reading, each placed by the workstation
   readings around it (the uncertainty is the time between them);
3. **the release line**, unchanged;
4. **(a) the same clock sample right after** (`-clock-after.txt`);
5. **(d) the whole guest `dmesg`** with the guest's clock and uptime
   (`tN-release-dmesg-after.txt`);
6. **(b) the OBSERVE right after**, in block 2's direct form (`N` from
   `nextseq`, then `obsfile obs-CASE-post-release`), so it also runs after
   a failed release; and m0's `Holds` and `Recent` claims from it
   (`tN-release-claims.json`);
7. `RT=obs-CASE-post-release`, so that the next case's baseline (or T9's
   pre-arm) uses the newest accepted sequence. The correlator needs only a
   later baseline in the same runtime, cut and epoch, so the two extra
   OBSERVEs per case do not change the chain.

**A failed post-release OBSERVE (r35 review R5, N1).** If step 6's
OBSERVE after a `released` release fails, is refused or is killed by its
bound, **do not run step 7's `RT=` line**: `RT` keeps the pre-release
OBSERVE (step 1), which is the newest accepted sequence. Record the
failure as a finding with its file and go on with the next case's own
baseline OBSERVE (its `obs $RT …` line), as the budget allows. After a
failed release the matrix stops anyway (below).

**Rule at a release failure (225 (c), (e)).** Any release that does not
end `released` (an `EAGAIN` or any other error, `release-dispatching-uncertain`)
**stops the matrix and is a finding; it is never retried** (`guest.py`
stops at the first errno, and the controller refuses a second release).
Run lines 4 to 6 above as written (they follow the release line anyway),
then block 2 with `CASE` set to the case, whose release lines read the
release's `transport.json`. Then, from the saved files only:
1. **The failing call:** `last_failure` in
   `$E/t-fail-release-transport.json` (`syscall`, `role`,
   `record_consumed`, `payload_index`, `errno`, `wall_ns`) and
   `last_failed_reply`. Never read `stdout.log` (release tokens).
2. **Host or guest:** in the post-release OBSERVE (the failure OBSERVE),
   look at m0's provider `.ledger.Claims.Recent` for the `LOOKUP` or
   `GETATTR` of the failed call (its path step, near the end of the list,
   at a time near `wall_ns`). **No such claim: the call never reached the
   host, a kernel-local exit (R34-1 candidates 1 or 2). A claim: candidate
   3** (a host CALL/TERMINAL `WouldBlock`); `Holds` with a `Count` above
   the pre-release OBSERVE's and `LastMs` at `wall_ns` (after the offset
   of point 3) confirm the `Reserve` hold. Write the verdict and the
   numbers into the run log.
3. **The clock:** the guest−f3 offset from both samples; convert
   `Holds.LastMs` to guest time with it.
4. **(d) The `dmesg` cut:** the lines of `tN-release-dmesg-after.txt`
   whose uptime stamp lies between the before sample's uptime and the
   after sample's (`wall_ns` maps to uptime as `wall_ns`/10⁹ − (guest
   date − uptime) of either sample). Record every `9p-hfs` line in it, or
   "no guest line".
5. **(f) No kretprobe:** the test kernel has no `KPROBE_EVENTS`
   (`CONFIG_KPROBES` is not set). **PM-1's guest kernel line is in this
   kernel (z25):** the `dmesg` cut of point 4 should hold an `eagain-exit`
   line naming the op and site of a guest `EAGAIN` (candidate 1 or 2
   then reads from its `site`); none is a finding of its own ("Guest log
   findings", Phase 9).
6. **Timing (R37-1):** a gap between a recall and the failure uses the
   reply's monotonic time only where a reviewed, token-safe tool outputs
   it; otherwise the gap is recorded as unknown. Never open a ctrl-run
   `stdout.log` for it. `last_failure.wall_ns` comes after the fd cleanup
   (8.4 s after the error in zq3-r37), so it is not the error time.

The lines add up to two OBSERVEs (55 s each at worst) and about 10 s per
case, beyond the 90 s of slack that `guard-budget.py`'s T1-T4 rows keep;
the committed budget is not changed for them (README, open risks).

T1, `credentials`:

```bash
# ==== BEGIN Phase-10 block 3 (run each line on its own) ====
gbudget T1 | tee $E/t1-budget.json; echo rc=${PIPESTATUS[0]}   # guard budget: GO and rc=0 required; STOP: T1 and the rest unrun, Phase 11 (guard-SIGTERM branch)
budgetok T1 && pneed p9-observe && obsfile obs-credentials-baseline $((L+2)) "doas -n $C --operation observe --runtime $U --sequence $((L+2))"
basewait credentials   # 2q4: no recall in flight at the baseline; baseline-ready required; anything else: the case is not dispatched (unrun), Phase 11; tool timeout >= 300 s
pneed p9-observe && caseok credentials && $CTL probe --plan $D/controller/batch-plan.json --sha256 $B --output $OUT | tee $E/t1-probe.json  # tool timeout >= 300 s
obs $BL obs-credentials-retained
retainwait credentials   # a recall still OPEN at the retained OBSERVE: wait, at most two fresh OBSERVEs; run the next line only if this prints retained-ready; anything else: no correlate.py, no release, the payload stays, Phase 11; tool timeout >= 300 s
python3 -I -B $CR case --output $OUT --sha256 $B --case credentials --baseline $E/$BL.json --baseline-sha256 $(sha $E/$BL.json) --retained $E/$RT.json --retained-sha256 $(sha $E/$RT.json) --record $E/corr-credentials.json
obs $RT obs-credentials-pre-release   # 225 (b): the OBSERVE right before the release (225's Holds baseline); a refusal or failure: no release, the payload stays, Phase 11
(set -C; { date +%s.%N; rocky 'date +%s.%N; cat /proc/uptime'; date +%s.%N; f3 '/usr/local/bin/python3.12 -I -c "import time; print(time.time_ns())"'; date +%s.%N; } > $E/t1-release-clock-before.txt); echo rc=$?   # 225 (a): workstation, guest (CLOCK_REALTIME, then uptime), workstation, f3 (Unix ns), workstation; evidence only, never a gate; rc not 0: record it, go on
$CTL release --output $OUT --sha256 $B --correlation $E/corr-credentials.json --correlation-sha256 $(sha $E/corr-credentials.json) | tee $E/t1-release.json  # tool timeout >= 300 s; 225 (e): released, or a STOP: any EAGAIN or other release failure is release-dispatching-uncertain, a finding, never retried (block 2, then Phase 11)
(set -C; { date +%s.%N; rocky 'date +%s.%N; cat /proc/uptime'; date +%s.%N; f3 '/usr/local/bin/python3.12 -I -c "import time; print(time.time_ns())"'; date +%s.%N; } > $E/t1-release-clock-after.txt); echo rc=$?   # 225 (a): the same sample right after the release, whatever it printed
rocky 'date +%s.%N; cat /proc/uptime; dmesg' > $E/t1-release-dmesg-after.txt; echo rc=$?   # 225 (d): the whole guest dmesg with its clock, cut after the run around last_failure.wall_ns (Release evidence, rule 4); evidence only
N=$(nextseq); echo "$N"; printf '%s=%q\n' N "$N" >> $D/vars.env   # 225 (b): the post-release OBSERVE's sequence (as block 2's N line; never edit N)
obsfile obs-credentials-post-release "$N" "doas -n $C --operation observe --runtime $U --sequence $N"   # 225 (b): the OBSERVE right after the release, in the direct form, so it also runs after a failed release; after a release failure it is the failure OBSERVE of rule 3; a failed or killed OBSERVE is recorded, never retried
jq -c '{seq: .sequence, m0: [.evidence.providers[]? | select(.session=="8bb5c73c-ddee-4f80-9574-73ec4324bde0") | .ledger.Claims | {Open, Pending, Holds, Recent}]}' $E/obs-credentials-post-release.json | tee $E/t1-release-claims.json   # 225 (b, c): m0's Holds and Recent claims after the release; evidence, never a gate
RT=obs-credentials-post-release; printf '%s=%q\n' RT "$RT" >> $D/vars.env   # 225: the next OBSERVE (the next baseline, or T9's pre-arm) follows the newest accepted sequence; only after a released case (a failed release stops the matrix)
python3 -I -B $D/sh/recalls.py $E/recalls-t1.json $(ls -tr $E/observe-p9.json $E/obs-credentials-*.json 2>/dev/null) | tee $E/recalls-t1.txt   # ce4: recall timing, ONLY if T1 passed (after a failure the case-failure block runs this line, after its fresh OBSERVE); findings, never a gate
# ==== END Phase-10 block 3 ====
```

ce4 (since the zq3-r32 fill): the `recalls.py` line runs once after T1 whether T1 passed or
failed (after a failure, as the last line of the case-failure block). It
reads the one of those OBSERVEs whose `controller.recalls` has the largest
`total` (after a failure that is the block's fresh `obs-$CASE-fail`) and
prints one line per recall (trigger kind and opcode, requesting domain,
scope `ALL`/`DOMAIN`, outcome, phase durations, ACK waits); its first line
carries `advances`, vj4's `self_admissions` (new in r21; `null` while 0)
and `by_trigger`. Record the recall count, the recalls by trigger, the
advance and self-admission counts, scopes and the longest phase and ACK
wait in the run log next to T1's admission timing. The model replay
(`TestZQ3T1CredentialsReplay`, vj4 with advance) has 0 CALL_CONFLICT, 0
EXPECTED_TARGET and at most 2 RELEASE (DOMAIN) recalls, 7-10 self
admissions and 35-37 advances (T1 modelled 22 s, measured about 1.5 min).
An EXPECTED_TARGET recall follows ar4's ordered rules (Phase 10, the
advance-retry bullet). **A CALL_CONFLICT recall is expected** when the
other session logs an `attribute re-check failed` line, or 4h4's
`observation re-check failed (view moved past the granted lease)` line,
between the recall's start and 1 s after its end: record it as a peer
conflict with its likely source (a cross-domain step, or something outside
the probe such as Rocky's tmpfiles timer). 1h4's `observation re-check
failed (VIEW_ACQUIRE BLOCKED for the target before a reinstall)` does
**not** qualify. Without a qualifying line it is a finding against vj4
(this rule can only over-report). `advances` 0 or null stays a finding
against xf4 (tj4/wj4) (zq3-r20 read 0; zq3-r21 read 8 advances, 8 self
admissions and only the 2 RELEASE recalls, zq3-r22 7 and 6, zq3-r23 9 and 9, zq3-r24 9 and 10, zq3-r25 30 and 14 with 4 RELEASE recalls over a 183 s T1, zq3-r26 33 and 4 with 4 RELEASE recalls over a 180 s T1, zq3-r27 34 and 11 with 5 RELEASE recalls and one EXPECTED_TARGET recall (R27-2) over a 194 s T1).
`history_found: false` is a finding (pre-ce4 bytes or no OBSERVE), never a
stop.

T2, `sync`:

```bash
# ==== BEGIN Phase-10 block 4 (run each line on its own) ====
gbudget T2 | tee $E/t2-budget.json; echo rc=${PIPESTATUS[0]}   # guard budget: GO and rc=0 required; STOP: T2 and the rest unrun, Phase 11 (guard-SIGTERM branch)
budgetok T2 && obs $RT obs-sync-baseline
basewait sync   # 2q4: no recall in flight at the baseline; baseline-ready required; anything else: the case is not dispatched (unrun), Phase 11; tool timeout >= 300 s
caseok sync && $CTL next --output $OUT --sha256 $B | tee $E/t2-next.json  # tool timeout >= 300 s
obs $BL obs-sync-retained
retainwait sync   # a recall still OPEN at the retained OBSERVE: wait, at most two fresh OBSERVEs; run the next line only if this prints retained-ready; anything else: no correlate.py, no release, the payload stays, Phase 11; tool timeout >= 300 s
python3 -I -B $CR case --output $OUT --sha256 $B --case sync --baseline $E/$BL.json --baseline-sha256 $(sha $E/$BL.json) --retained $E/$RT.json --retained-sha256 $(sha $E/$RT.json) --record $E/corr-sync.json
obs $RT obs-sync-pre-release   # 225 (b): the OBSERVE right before the release (225's Holds baseline); a refusal or failure: no release, the payload stays, Phase 11
(set -C; { date +%s.%N; rocky 'date +%s.%N; cat /proc/uptime'; date +%s.%N; f3 '/usr/local/bin/python3.12 -I -c "import time; print(time.time_ns())"'; date +%s.%N; } > $E/t2-release-clock-before.txt); echo rc=$?   # 225 (a): workstation, guest (CLOCK_REALTIME, then uptime), workstation, f3 (Unix ns), workstation; evidence only, never a gate; rc not 0: record it, go on
$CTL release --output $OUT --sha256 $B --correlation $E/corr-sync.json --correlation-sha256 $(sha $E/corr-sync.json) | tee $E/t2-release.json  # tool timeout >= 300 s; 225 (e): released, or a STOP: any EAGAIN or other release failure is release-dispatching-uncertain, a finding, never retried (block 2, then Phase 11)
(set -C; { date +%s.%N; rocky 'date +%s.%N; cat /proc/uptime'; date +%s.%N; f3 '/usr/local/bin/python3.12 -I -c "import time; print(time.time_ns())"'; date +%s.%N; } > $E/t2-release-clock-after.txt); echo rc=$?   # 225 (a): the same sample right after the release, whatever it printed
rocky 'date +%s.%N; cat /proc/uptime; dmesg' > $E/t2-release-dmesg-after.txt; echo rc=$?   # 225 (d): the whole guest dmesg with its clock, cut after the run around last_failure.wall_ns (Release evidence, rule 4); evidence only
N=$(nextseq); echo "$N"; printf '%s=%q\n' N "$N" >> $D/vars.env   # 225 (b): the post-release OBSERVE's sequence (as block 2's N line; never edit N)
obsfile obs-sync-post-release "$N" "doas -n $C --operation observe --runtime $U --sequence $N"   # 225 (b): the OBSERVE right after the release, in the direct form, so it also runs after a failed release; after a release failure it is the failure OBSERVE of rule 3; a failed or killed OBSERVE is recorded, never retried
jq -c '{seq: .sequence, m0: [.evidence.providers[]? | select(.session=="8bb5c73c-ddee-4f80-9574-73ec4324bde0") | .ledger.Claims | {Open, Pending, Holds, Recent}]}' $E/obs-sync-post-release.json | tee $E/t2-release-claims.json   # 225 (b, c): m0's Holds and Recent claims after the release; evidence, never a gate
RT=obs-sync-post-release; printf '%s=%q\n' RT "$RT" >> $D/vars.env   # 225: the next OBSERVE (the next baseline, or T9's pre-arm) follows the newest accepted sequence; only after a released case (a failed release stops the matrix)
# ==== END Phase-10 block 4 ====
```

T3, `metadata`:

```bash
# ==== BEGIN Phase-10 block 5 (run each line on its own) ====
gbudget T3 | tee $E/t3-budget.json; echo rc=${PIPESTATUS[0]}   # guard budget: GO and rc=0 required; STOP: T3 and the rest unrun, Phase 11 (guard-SIGTERM branch)
budgetok T3 && obs $RT obs-metadata-baseline
basewait metadata   # 2q4: no recall in flight at the baseline; baseline-ready required; anything else: the case is not dispatched (unrun), Phase 11; tool timeout >= 300 s
caseok metadata && $CTL next --output $OUT --sha256 $B | tee $E/t3-next.json  # tool timeout >= 300 s
obs $BL obs-metadata-retained
retainwait metadata   # a recall still OPEN at the retained OBSERVE: wait, at most two fresh OBSERVEs; run the next line only if this prints retained-ready; anything else: no correlate.py, no release, the payload stays, Phase 11; tool timeout >= 300 s
python3 -I -B $CR case --output $OUT --sha256 $B --case metadata --baseline $E/$BL.json --baseline-sha256 $(sha $E/$BL.json) --retained $E/$RT.json --retained-sha256 $(sha $E/$RT.json) --record $E/corr-metadata.json
obs $RT obs-metadata-pre-release   # 225 (b): the OBSERVE right before the release (225's Holds baseline); a refusal or failure: no release, the payload stays, Phase 11
(set -C; { date +%s.%N; rocky 'date +%s.%N; cat /proc/uptime'; date +%s.%N; f3 '/usr/local/bin/python3.12 -I -c "import time; print(time.time_ns())"'; date +%s.%N; } > $E/t3-release-clock-before.txt); echo rc=$?   # 225 (a): workstation, guest (CLOCK_REALTIME, then uptime), workstation, f3 (Unix ns), workstation; evidence only, never a gate; rc not 0: record it, go on
$CTL release --output $OUT --sha256 $B --correlation $E/corr-metadata.json --correlation-sha256 $(sha $E/corr-metadata.json) | tee $E/t3-release.json  # tool timeout >= 300 s; 225 (e): released, or a STOP: any EAGAIN or other release failure is release-dispatching-uncertain, a finding, never retried (block 2, then Phase 11)
(set -C; { date +%s.%N; rocky 'date +%s.%N; cat /proc/uptime'; date +%s.%N; f3 '/usr/local/bin/python3.12 -I -c "import time; print(time.time_ns())"'; date +%s.%N; } > $E/t3-release-clock-after.txt); echo rc=$?   # 225 (a): the same sample right after the release, whatever it printed
rocky 'date +%s.%N; cat /proc/uptime; dmesg' > $E/t3-release-dmesg-after.txt; echo rc=$?   # 225 (d): the whole guest dmesg with its clock, cut after the run around last_failure.wall_ns (Release evidence, rule 4); evidence only
N=$(nextseq); echo "$N"; printf '%s=%q\n' N "$N" >> $D/vars.env   # 225 (b): the post-release OBSERVE's sequence (as block 2's N line; never edit N)
obsfile obs-metadata-post-release "$N" "doas -n $C --operation observe --runtime $U --sequence $N"   # 225 (b): the OBSERVE right after the release, in the direct form, so it also runs after a failed release; after a release failure it is the failure OBSERVE of rule 3; a failed or killed OBSERVE is recorded, never retried
jq -c '{seq: .sequence, m0: [.evidence.providers[]? | select(.session=="8bb5c73c-ddee-4f80-9574-73ec4324bde0") | .ledger.Claims | {Open, Pending, Holds, Recent}]}' $E/obs-metadata-post-release.json | tee $E/t3-release-claims.json   # 225 (b, c): m0's Holds and Recent claims after the release; evidence, never a gate
RT=obs-metadata-post-release; printf '%s=%q\n' RT "$RT" >> $D/vars.env   # 225: the next OBSERVE (the next baseline, or T9's pre-arm) follows the newest accepted sequence; only after a released case (a failed release stops the matrix)
# ==== END Phase-10 block 5 ====
```

T3 with `hfs_fdattr` (bl4, s64; every batch request carries `"fd_attr":
true`): the `metadata` case adds the VM-only guard of the s64 rename
fallback. It keeps `peer-original` open on m0, renames it to
`peer-renamed` through m1 (the other session), then requires `stat` of the
old name through m0 to fail `ENOENT` (never the renamed file's
attributes), `fstat` of the fd to describe the same file, and the new name
to be it; `peer-renamed` stays as payload and is released with the rest.
This is the first VM run of the fallback (`test_fd_attr.py` checks only
the case logic on one local directory). A `stat(old name)` that succeeds,
or an `fstat` that fails (`ESTALE`, `EOPNOTSUPP`, `EACCES`) or describes
another file, is a finding against s64: record the named syscall and the
guest log lines around it.

T4, `namespace`:

```bash
# ==== BEGIN Phase-10 block 6 (run each line on its own) ====
gbudget T4 | tee $E/t4-budget.json; echo rc=${PIPESTATUS[0]}   # guard budget: GO and rc=0 required; STOP: T4 and the rest unrun, Phase 11 (guard-SIGTERM branch)
budgetok T4 && obs $RT obs-namespace-baseline
basewait namespace   # 2q4: no recall in flight at the baseline; baseline-ready required; anything else: the case is not dispatched (unrun), Phase 11; tool timeout >= 300 s
caseok namespace && $CTL next --output $OUT --sha256 $B | tee $E/t4-next.json  # tool timeout >= 300 s
obs $BL obs-namespace-retained
retainwait namespace   # a recall still OPEN at the retained OBSERVE: wait, at most two fresh OBSERVEs; run the next line only if this prints retained-ready; anything else: no correlate.py, no release, the payload stays, Phase 11; tool timeout >= 300 s
python3 -I -B $CR case --output $OUT --sha256 $B --case namespace --baseline $E/$BL.json --baseline-sha256 $(sha $E/$BL.json) --retained $E/$RT.json --retained-sha256 $(sha $E/$RT.json) --record $E/corr-namespace.json
obs $RT obs-namespace-pre-release   # 225 (b): the OBSERVE right before the release (225's Holds baseline); a refusal or failure: no release, the payload stays, Phase 11
(set -C; { date +%s.%N; rocky 'date +%s.%N; cat /proc/uptime'; date +%s.%N; f3 '/usr/local/bin/python3.12 -I -c "import time; print(time.time_ns())"'; date +%s.%N; } > $E/t4-release-clock-before.txt); echo rc=$?   # 225 (a): workstation, guest (CLOCK_REALTIME, then uptime), workstation, f3 (Unix ns), workstation; evidence only, never a gate; rc not 0: record it, go on
$CTL release --output $OUT --sha256 $B --correlation $E/corr-namespace.json --correlation-sha256 $(sha $E/corr-namespace.json) | tee $E/t4-release.json  # tool timeout >= 300 s; 225 (e): released, or a STOP: any EAGAIN or other release failure is release-dispatching-uncertain, a finding, never retried (block 2, then Phase 11)
(set -C; { date +%s.%N; rocky 'date +%s.%N; cat /proc/uptime'; date +%s.%N; f3 '/usr/local/bin/python3.12 -I -c "import time; print(time.time_ns())"'; date +%s.%N; } > $E/t4-release-clock-after.txt); echo rc=$?   # 225 (a): the same sample right after the release, whatever it printed
rocky 'date +%s.%N; cat /proc/uptime; dmesg' > $E/t4-release-dmesg-after.txt; echo rc=$?   # 225 (d): the whole guest dmesg with its clock, cut after the run around last_failure.wall_ns (Release evidence, rule 4); evidence only
N=$(nextseq); echo "$N"; printf '%s=%q\n' N "$N" >> $D/vars.env   # 225 (b): the post-release OBSERVE's sequence (as block 2's N line; never edit N)
obsfile obs-namespace-post-release "$N" "doas -n $C --operation observe --runtime $U --sequence $N"   # 225 (b): the OBSERVE right after the release, in the direct form, so it also runs after a failed release; after a release failure it is the failure OBSERVE of rule 3; a failed or killed OBSERVE is recorded, never retried
jq -c '{seq: .sequence, m0: [.evidence.providers[]? | select(.session=="8bb5c73c-ddee-4f80-9574-73ec4324bde0") | .ledger.Claims | {Open, Pending, Holds, Recent}]}' $E/obs-namespace-post-release.json | tee $E/t4-release-claims.json   # 225 (b, c): m0's Holds and Recent claims after the release; evidence, never a gate
RT=obs-namespace-post-release; printf '%s=%q\n' RT "$RT" >> $D/vars.env   # 225: the next OBSERVE (the next baseline, or T9's pre-arm) follows the newest accepted sequence; only after a released case (a failed release stops the matrix)
$CTL status --output $OUT > $E/t4-status.json  # tool timeout >= 300 s
jf $E/t4-status.json syscall_batch_success      # must print True (every PLANNED case released)
jf $E/t4-status.json cases_planned              # ['credentials', 'sync', 'metadata', 'namespace']
jf $E/t4-status.json deferred                   # the mapped-pressure entry with its re-plan reason
python3 -I -B $D/sh/p9-timing.py $E/obs-timing.tsv | tee $E/p10-timing-after-t4.json   # 984 measurement, evidence only
python3 -I -B $D/sh/p10-admission.py $OUT/credentials/stdout.log $OUT/sync/stdout.log $OUT/metadata/stdout.log $OUT/namespace/stdout.log | tee $E/p10-admission-steps.jsonl   # y84 admission-step timings, evidence only
# fv4 (advisory, no gate): the guest's tick rate after T4's release (T5 is deferred), before T6; about 32 s, inside T4's budget; tool timeout >= 90 s; record rc and the line, then go on whatever they say; never rerun it under the same name
# 1y4: the workstation's clock right before the tick-rate line (local, no host contact); record the printed value; never rerun it under the same name
(set -C; date +%s.%N > $E/tick-wall-after-t5-p10.txt); echo rc=$?; cat $E/tick-wall-after-t5-p10.txt
(set -C; rocky "/bin/sh -s -- -s times -i 30" < $S/tools/lab/guest-tick-rate.sh > $E/tick-rate-after-t5.txt); echo rc=$?; head -c 4096 $E/tick-rate-after-t5.txt
# ==== END Phase-10 block 6 ====
```

**The second tick-rate line (fv4)** keeps the doc's file name
`tick-rate-after-t5.txt`, although T5 is deferred: it runs after the
release of the last of T1 to T5 that ran, with its clock line right
before it (`tick-wall-after-t5-p10.txt`; Phase 11 step 1c's clock line
writes `-p11`, its own name, so the two never clash). It is no gate (as in Phase 9): `verdict=ok` and the same
fields are expected, and `slow` is a finding, not a stop.
**If the matrix stops before T4's release** (a failed or unrun case, a
guard budget STOP), this line does not run here: Phase 11's step 1c runs
it once, before the guest unmounts.
**An empty `tick-rate-after-t5.txt`** (or one without a
`guest-tick-rate/1` line) means this line started but the guest gave no
sample (`rocky` failed, the `rc=` it printed is not 0): `set -C` created
the file before `rocky` ran. Phase 11 step 1c's check then prints
`tick-second-line-done` and does not run the line again. Record "second
tick-rate line ran, no sample (rc ..)" as a finding, not a stop; the join
in step 1c then has no second sample, so record its `rc` and output as
they are and judge no clock pair.

Write each case's `admission_ms` and its largest gap into the run log
(`p10-admission-steps.jsonl`: one line per case, `deadline_hit` and
`etimedout` false expected). A gap of several seconds at `open-root` →
`stat-root` is a root open parked behind recalls (z94 still starts them); it
is evidence, not a stop.

Mid-release failure (run plan): the guest consumes the retention record
before its first unlink; if an unlink, a `stat` (zq3-r34's R34-1) or the
deadline then fails, the controller stays at
`release-dispatching-uncertain` with `error`. Never re-release or replay:
the release evidence lines and their rule (225, above T1) run, root
inspects the leaf against `released-CASE.json`, keeps leftovers and
evidence, T1-T4 incomplete, Phase 11.

T7 (A8, skip if `PM=skip`): two workloads in the ordinary pod profile
bind-sharing m0. The request file must not exist on Rocky yet:

```bash
# ==== BEGIN Phase-10 block 8 (run each line on its own) ====
gbudget T7early | tee $E/t7-budget.json; echo rc=${PIPESTATUS[0]}   # 145: charges T7, the 71 s gap and T6late (latest start + 2004 s); GO and rc=0: run the next lines; STOP: none of this block's lines runs; "then":"T7alone": the "Phase-10 T7alone path" block below, in place of this one; "then":"T6late": T7 unrun (guard budget), go to T6's block (gbudget T6late decides); "then":"phase11": T7 and the rest unrun, Phase 11 (guard-SIGTERM branch); "then":"T9" (not reachable in practice): T7 and T6 unrun, the T9 precondition block
budgetok T7early && rocky 'test ! -e /root/hfs-zq3-zq3-r40-pod/request.json && (umask 077; cat > /root/hfs-zq3-zq3-r40-pod/request.json)' < $E/pod-request.json   # r35 review R6: only after Phase 9 printed "pass p9-virt-use-nfs" (its STOP leaves T1-T11 unrun); no pneed here, because p10-dryrun.py seeds no Phase 9 pass and would fail on one
rocky 'sha256sum /root/hfs-zq3-zq3-r40-pod/request.json' > $E/t7-request.sha256sum   # must equal the next line
sha $E/pod-request.json
pgrant t7-request lines $E/t7-request.sha256sum "$(sha $E/pod-request.json)  /root/hfs-zq3-zq3-r40-pod/request.json"
budgetok T7run && pneed t7-request && rocky 'TZ=UTC LC_ALL=C /usr/bin/python3.9 -I -B /root/hfs-zq3-zq3-r40-pod/pod_fixture.py run --request /root/hfs-zq3-zq3-r40-pod/request.json' | tee $E/t7-pod.json  # tool timeout 570-750 s, never more (D1, 045); a shorter tool: the nohup form in the rules
# ==== END Phase-10 block 8 ====
```

**The T7alone path (145 review round 1; only after `gbudget T7early`
printed STOP with `"then": "T7alone"`, never after a GO, and never
together with block 8).** T7 no longer fits with a worst-case T6 behind
it, but T7 alone still fits (latest start + 2535 s): run this block in
place of block 8. Its lines are block 8's with the gate's name
`T7alone` on the first two (`docs/lab/Run-sheet-passes.md`: "`budgetok
T7alone` when `gbudget T7early` said STOP with `then` `T7alone`";
`budgetok T7run` stays on the run line). T7 has then started, so the
"T6 after T7" check below applies as after a GO; on its STOP the `then`
rule above applies (`T6late` or `phase11`). `p10-dryrun.py` does not run
this block (it runs only the `Phase-10 block N` blocks); the fill
checked its lines by hand (README).

```bash
# ==== BEGIN Phase-10 T7alone path (run each line on its own; only after gbudget T7early printed STOP with "then":"T7alone"; not in the dry run) ====
gbudget T7alone | tee $E/t7alone-budget.json; echo rc=${PIPESTATUS[0]}   # 145: charges T7 alone (765 s, latest start + 2535 s); GO and rc=0: run the next lines; STOP: none of this block's lines runs; "then":"T6late": T7 unrun (guard budget), go to T6's block (gbudget T6late decides); "then":"phase11": T7 and the rest unrun, Phase 11 (guard-SIGTERM branch); "then":"T9" (kept in the tool, not reachable in practice: T9's latest start + 2310 s lies before T7alone's + 2535 s): T7 and T6 unrun, the T9 precondition block
budgetok T7alone && rocky 'test ! -e /root/hfs-zq3-zq3-r40-pod/request.json && (umask 077; cat > /root/hfs-zq3-zq3-r40-pod/request.json)' < $E/pod-request.json   # as block 8's upload, behind T7alone's GO
rocky 'sha256sum /root/hfs-zq3-zq3-r40-pod/request.json' > $E/t7-request.sha256sum   # must equal the next line
sha $E/pod-request.json
pgrant t7-request lines $E/t7-request.sha256sum "$(sha $E/pod-request.json)  /root/hfs-zq3-zq3-r40-pod/request.json"
budgetok T7run && pneed t7-request && rocky 'TZ=UTC LC_ALL=C /usr/bin/python3.9 -I -B /root/hfs-zq3-zq3-r40-pod/pod_fixture.py run --request /root/hfs-zq3-zq3-r40-pod/request.json' | tee $E/t7-pod.json  # tool timeout 570-750 s, never more (D1, 045)
# ==== END Phase-10 T7alone path ====
```

**A T7 run line cut by its tool timeout or interrupted (r39 review
run-day item 5).** The T9 precondition's part (a) counts containers,
`conmon` and attached `podman run` clients, not `pod_fixture.py run`
itself, which can still unlink its payload on m0 for a few seconds after
the containers exit. Before the T9 precondition, run this one bounded
read-only wait (tool timeout at least 300 s; it never signals or
removes anything) and record what it prints:

```bash
# ==== BEGIN Phase-10 T7-cut wait (run only after a cut or interrupted T7 run line; not a gate file; not in the dry run: it needs Rocky) ====
for i in 1 2 3 4 5 6 7 8; do n=$(rocky 'pgrep -fc "[p]od_fixture.py run --request /root/hfs-zq3-zq3-r40-pod/request.json"'); echo "pod_fixture_running=$n"; if [ "$n" = 0 ]; then echo t7-fixture-ended; break; fi; sleep 30; done   # tool timeout >= 300 s; t7-fixture-ended: the fixture process has ended; otherwise record it and go on (T6 is unrun after a cut line anyway)
# ==== END Phase-10 T7-cut wait ====
```

T6 stays unrun after a cut line ("T6 after T7" below); the T9
precondition follows.

Pass only with `t7_pass: true` (which also removes the two exited containers
and the pod payload normally); a failure or `uncertain` preserves both. An
SELinux denial of `container_t` on the 9p label is a T7 failure, never
relabelled or disabled. **After any T7 result other than `t7_pass: true`,
T6 is unrun** ("T6 after T7" below) and the T9 precondition follows. The request is `homelabfs-retained9p-pod/2` with the
e94 `runtime_nevra` pins (`p10-requests.py` only fills `PM` and m0's mount
ID). A refusal at `check_runtime` (`SHA256 differs from its pin` or
`package identity differs from its runtime_nevra pin`) means Rocky's
packages changed since the facts (N1): T7 unrun, never edit the request.
T7 has never passed: zq3-r1 to zq3-r10 stopped before it, zq3-r11
skipped it, zq3-r12 stopped in Phase 8, zq3-r13's matrix went unrun,
zq3-r14 to zq3-r35 stopped before it, zq3-r36's guard budget cut it
(R36-1), zq3-r37 stopped at T1 (R37-1), and zq3-r38 ran it for the first
time: w0 started (its own namespaces, `container_t`, cgroup limits: crun's
cgroup v2 device setup worked on this kernel), then podman refused w1's
`--ipc=container:` join of a non-shareable w0 (R38-1) and w0's network
namespace showed `sit0` (R38-2); w0 was left in place. zq3-r39 ran it
to its end (195 s): both containers started as `container_t`, w1 joined
w0, `sit0` was accepted, and it failed only on "audit: AVC evidence
incomplete" (R39-1; z35 now bounds the AVC lines, not the raw delta);
its containers are preserved. **Tool timeout for the
`pod_fixture.py run` line: 570 to 750 s** (045: `RUN_SECONDS` 465; r37
review D1 at 145's gates). The run line is gated by
`budgetok T7run` (T7 alone, 765 s), so the joint T7+T6 charge of
`T7early` never cuts a T7 that its first line admitted (725, 145).

**T7 with v35's fixture on this guest kernel (425/c25, a25, v35).**
`pod_fixture.py` `56a76ffa…` no longer passes `--memory-swap` and accepts
a missing `memory.swap.max` when `/proc/swaps` is empty (the kernel has
no `CONFIG_SWAP`; PM-2). **This kernel has a25's `CONFIG_BPF_SYSCALL`,
`CONFIG_CGROUP_BPF` and `CONFIG_CGROUP_DEVICE`** (zq3-r35 to zq3-r37's
kernel had none of them); zq3-r38's w0 started on it, so crun's device
rules load. **v35:** w0 runs with `--ipc=shareable`, so w1's
`--ipc=container:w0` join is allowed (Phase 3's preflight tried it on
the stock kernel); the guest's resolved config has `CONFIG_IPV6_SIT=y`,
and the fixture accepts `lo` plus `sit0` only if the booted kernel's
`/proc/config.gz` says `IPV6_SIT` is `y` or `m`, `sit0` is not up and
the namespace's outside view (`if_inet6`, `fib_trie`) shows no address
but loopback (recorded in `accepted_links`); any other link set, an up
`sit0` or an address fails as before. **Not tried before T7 itself:** the
hfs m0 bind mount in a container on the r38 kernel, the r38 kernel's
`/proc/config.gz`, `if_inet6` and `fib_trie` as the fixture reads them,
and w1's joins on that kernel. A failure of any of these, or a crun or
systemd error such as `bpf_prog_load`, `Function not implemented`,
`Operation not permitted` naming `bpf` or the devices cgroup, `Failed to
add conmon to systemd sandbox cgroup` or `sit0 not accepted: …`, shows
as `t7-pod.json` with `t7_pass` false and the failure detail. **That is a
T7 finding, not a harness stop:** record T7 failed with the error excerpt,
keep what `pod_fixture.py` preserved, never change the kernel, cgroup,
network or SELinux settings, and go on as after any failed T7 (T6 unrun,
then the T9 precondition). The podman and crun stderr stays on
Rocky (run-day item D3); after a `t7_pass` True, also read `jf
$E/t7-pod.json cleanup` (D4).

**T6 after T7 (t25, R36-1; it fails closed).** T6 runs only after a T7
that passed or never started: `pod_fixture.py` removes both containers
and the pod payload only on `t7_pass: true`; after any other result a
preserved container may still hold m0. **If T7 never started**
(`gbudget T7early`, or `gbudget T7alone` on the T7alone path, printed STOP
with `"then": "T6late"`, or `PM=skip`, so no line of block 8 or of the
T7alone path after its gate ran), skip this line: T6's own `gbudget
T6late` line decides. After a T7 run line that was cut (z35: an exit 1
with `t7_pass` false is a complete verdict, an exit 2 a refusal; both
mean T6 unrun), run the "T7-cut wait" above first. **Otherwise** run these two lines after block 8
and read what they print (the second is v35's evidence, never a gate):

```bash
# ==== BEGIN Phase-10 T6-after-T7 check (run each line on its own and read it; not a gate file) ====
jf $E/t7-pod.json t7_pass   # T6 may start only if this prints exactly True; anything else (False, an error, nothing): T6 unrun, go straight to the T9 precondition
jq -c '{t7_pass, ipv6_sit: .baseline.kernel_config.IPV6_SIT, accepted_links, failures}' $E/t7-pod.json | tee $E/t7-sit.json   # v35 (R38-2): the booted kernel's IPV6_SIT ("y" or "m" expected) and the roles whose sit0 was accepted; evidence for the run log, never a gate
# ==== END Phase-10 T6-after-T7 check ====
```

| T7 outcome | The line prints | T6 |
|---|---|---|
| passed, containers removed | exactly `True` | may run: block 7, whose `gbudget T6late` line decides |
| `t7_pass` false (including `pod_fixture.py`'s own wait timeout, "uncertain: timed out waiting for both workloads to exit; resources preserved") | `False` | **unrun** (a container may hold m0); the T9 precondition next |
| `uncertain`, a refusal, a tool timeout of the run line, an interrupted line | anything but `True` | **unrun**; the T9 precondition next |
| a missing, empty or incomplete `t7-pod.json` (the upload or request pass failed, the run line never wrote it) | an error | **unrun**; the T9 precondition next |

No helper encodes this rule: the operator reads the line (run plan
R36-1). Record its output in the run log. The Phase 10 dry run (625) does
not run this block (its stand-in `pod_fixture.py run` writes no
`t7_pass`); its name keeps it out of the dry run's Phase-10 blocks.

T6, same-mount locks on m0 (t25's T7-early order: it follows T7, only when the "T6 after T7" check above allows it):

```bash
# ==== BEGIN Phase-10 block 7 (run each line on its own) ====
gbudget T6late | tee $E/t6-budget.json; echo rc=${PIPESTATUS[0]}   # 145: charges T6 alone (latest start + 2840 s); GO and rc=0 required; STOP with "then":"phase11": T6 and the rest unrun, Phase 11 (guard-SIGTERM branch); STOP with "then":"T9" (not reachable in practice): T6 unrun, the T9 precondition block
budgetok T6late && if n="$E/t6-lock" && mkdir "$n.claim" && (set -C; for x in json status verdict check; do if [ -e "$n.$x" ] || ! : > "$n.$x"; then exit 1; fi; done); then st=0; rocky "/usr/bin/python3.9 -I -B /root/hfs-zq3-zq3-r40-tools/guest-lock-probe.py" < "$E/lock-m0.json" >| "$n.json" || st=$?; if echo "$st" >| "$n.status" && { rc=0; python3 -I -B "$S/tools/lab/check-lock-report.py" "$n.json" "$n.status" >| "$n.verdict" || rc=$?; echo "rc=$rc" >| "$n.check"; } && [ -f "$n.verdict" ] && [ ! -L "$n.verdict" ] && v=$(head -c 16384 "$n.verdict") && case $rc in 0) [[ $v == "{"*"\"verdict\": \"pass\"}" ]];; 10) [[ $v == "{"*"\"verdict\": \"fail\"}" ]];; *) true;; esac; then printf "%s\nrc=%s\n" "$v" "$rc"; else echo "T6 UNCERTAIN: its results were not saved or do not agree; never run it again"; fi; else echo "T6 NOT STARTED, no verdict: could not claim its files; never run it again"; fi   # tool timeout exactly 460 s, never more (045: the probe's 400 s + 60 = the T6late charge)
# ==== END Phase-10 block 7 ====
```

**Before the line: `ls -l $E/lock-m0.json` must list the request**
(Phase 8 block 4 wrote it). If it is missing, T6 is **unrun**: never
start the line below (it claims its files before it reads the request,
so a start without the request ends as `rc=21`, uncertain, which stops
the whole matrix), and follow the rule "A pinned helper refuses inside
the window" (rules).

**This line ran on a real host in its 9r4 form once** (zq3-r36: `rc=0`,
pass; zq3-r28 ran the older form, and zq3-r29 to zq3-r35, zq3-r37 and
zq3-r38 and zq3-r39 (T6 unrun after their failed T7s) did not reach T6; it has
never run on this kernel, `04b09fb2…`, nor at 045's 400 s budget). The table below is the whole rule for it: a
result that the table does not name is uncertain. Nothing about the line
is repaired during the window.

The T6 line is 9r4's ([lock probe](../../Guest-lock-probe.md#run-sheet-lines-9r4));
give it a tool timeout of exactly 460 s, never more (045; the request's
overall budget is 400 s). Put everything it prints in the
run log. **T6's verdict is the `rc=` that the first run printed, and
`t6-lock.check` must hold exactly that line.** If the run log has none, or
they differ, T6 is uncertain.

| Printed | T6 | Next |
|---|---|---|
| `rc=0` | pass | T9 |
| `rc=10` | fail: an exact, valid exit-10 report; record its `error` | it does not block T9 |
| `rc=20` | **uncertain:** a probe crash, a close error, a cut-down report, or an exit 10 with a worker that was not reaped or did not answer a command | stop, see below |
| `rc=21` | **uncertain:** the report or status is missing, empty, cut off, invalid or contradictory | stop, see below |
| another `rc` | **uncertain:** the checker itself failed | stop, see below |
| `T6 UNCERTAIN` | **uncertain:** results not saved, or the saved verdict disagrees with `rc` | stop, see below |
| `T6 NOT STARTED` | **not a verdict:** the first run's valid verdict still counts; otherwise uncertain | if uncertain, stop |
| nothing, or the line was interrupted | **uncertain** | stop, see below |

**Never run T6 again**, for any of these results, and never delete or
rename its files to get a new start. Do not run the checker by hand.
**Uncertain is not a failed result:** do not start T9, T10, T11 or T8;
record them as unrun, run the case-failure evidence lines that apply
(label `t6`), then Phase 11 on the branch that matches the runtime's state.
T6b (across m0/m1): recorded **unsupported**, not run.

**T9 precondition (since zq3-r39, R38-3; the default taken under
Paul's "always assume the default", recorded on zq3).** Every way into
T9 passes through this block first: after T6's block, after the "T6
after T7" check with T6 unrun, and after a `gbudget T7early`,
`T7alone` or `T6late` STOP with `"then": "T9"`. zq3-r38 armed T9 with w0 left in
place after its failed T7, on a pre-ARM OBSERVE that already showed
`Leases` 1 (zq3-r36's showed 0); m0 then held two leases when T9
blocked it, and m1's re-read timed out behind an ALL-scope recall that
waited for m0 (R38-3). So T9 arms only when both hold, immediately
before its ARM:
- **(a) no T7 container is running** (this block: Rocky's `podman ps` on
  this run's pod storage and container names, and the `conmon`
  processes that carry this run's names; token-free, read-only; it is
  not in the dry run, because it needs Rocky);
- **(b) the pre-ARM OBSERVE passes `correlate.py`'s own `quiesced()`**
  (view-controller `Leases` 0, `Reservations` 0, `Recall` false,
  `Matches` true: the rule T10 applies before RESTART), checked in block
  9 by `sh/p10-t9-quiesced.py` right after that OBSERVE; the ARM
  command line needs its pass `t9-quiesced`.

```bash
# ==== BEGIN Phase-10 T9-precondition pods (run the first line on its own and read it; the second only as the table below says; not in the dry run: it needs Rocky) ====
rocky 'P=/var/tmp/hfs-zq3-zq3-r40/pod; if test -d $P/storage; then n=$(env -i PATH=/usr/sbin:/usr/bin LC_ALL=C TZ=UTC HOME=$P/home XDG_CONFIG_HOME=$P/home TMPDIR=$P/tmp CONTAINERS_CONF=$P/containers.conf CONTAINERS_STORAGE_CONF=$P/storage.conf CONTAINERS_REGISTRIES_CONF=$P/registries.conf /usr/bin/podman --root $P/storage --runroot $P/runroot --storage-driver vfs --events-backend file --tmpdir $P/tmp ps --filter name=hfs-zq3-zq3-r40- --format "{{.Names}}") && echo "running=$(printf "%s" "$n" | grep -c .)" || echo podman-failed; else echo running=0; fi; echo "conmon=$(pgrep -fc "[c]onmon .*hfs-zq3-zq3-r40-")"' | tee $E/t9-pods-1.txt   # (a): exactly two lines, running=0 and conmon=0, required; read-only, token-free
for i in 2 3 4 5 6 7 8 9; do sleep 30; rocky 'P=/var/tmp/hfs-zq3-zq3-r40/pod; if test -d $P/storage; then n=$(env -i PATH=/usr/sbin:/usr/bin LC_ALL=C TZ=UTC HOME=$P/home XDG_CONFIG_HOME=$P/home TMPDIR=$P/tmp CONTAINERS_CONF=$P/containers.conf CONTAINERS_STORAGE_CONF=$P/storage.conf CONTAINERS_REGISTRIES_CONF=$P/registries.conf /usr/bin/podman --root $P/storage --runroot $P/runroot --storage-driver vfs --events-backend file --tmpdir $P/tmp ps --filter name=hfs-zq3-zq3-r40- --format "{{.Names}}") && echo "running=$(printf "%s" "$n" | grep -c .)" || echo podman-failed; else echo running=0; fi; echo "conmon=$(pgrep -fc "[c]onmon .*hfs-zq3-zq3-r40-")"' > $E/t9-pods-$i.txt; cat $E/t9-pods-$i.txt; if [ "$(cat $E/t9-pods-$i.txt)" = "$(printf 'running=0\nconmon=0')" ]; then echo t9-pods-met; break; fi; done   # the one bounded wait (at most 8 x 30 s and eight checks, about 285 s) for a normal exit; tool timeout >= 600 s (a stalled rocky can take about 125 s per check; r39 review item 2); never a kill, podman stop or rm, or unmount
# ==== END Phase-10 T9-precondition pods ====
```

| The first line prints | (a) | Next |
|---|---|---|
| exactly `running=0` and `conmon=0` | met | block 9 (its `gbudget T9` line decides) |
| `running=` or `conmon=` above 0 (a T7 container still runs: its workload ends by itself within 390 s of its start, D5) | not yet | the wait line, once |
| `podman-failed`, anything else, nothing | unknown, so not met | the wait line, once |

**The wait line runs at most once.** It prints `t9-pods-met` as soon as a
check gives exactly the two lines: then block 9. If it ends without
`t9-pods-met`, **(a) is not met: do not run block 9.** Record "T9, T10 and
T11 unrun: T9 precondition (a) not met, a T7 container still running"
with every `t9-pods-N.txt`, run T8 (only if its request
`$E/lock-m1-t8.json` exists; its own budget line decides), then Phase 11
with the runtime serving (guard-SIGTERM branch). Never stop, kill or
remove a container, never unmount m0 and never touch the pod storage to
meet the precondition: a running T7 container is preserved evidence (D3).
The wait is charged by `gbudget T9`, the first line of block 9.

**(b) in block 9:** the `p10-t9-quiesced.py` line prints one JSON line.
`rc=0` with `"quiesced": true`: `pgrant t9-quiesced` passes and the ARM
follows. **`rc=3` (`"quiesced": false`) or `rc=2` (`"unusable"`): do not
arm.** The `pgrant` line then prints `pgrant: STOP: no pass t9-quiesced`
and the ARM command line `pneed: STOP`, so nothing is sent; **run no
further line of block 9.** Record "T9, T10 and T11 unrun: T9
precondition (b) not met" with the printed counts, `t9-precondition.json`
and `t9-pre-arm-leases.json` (x35's rows: a Targeted DOMAIN READ row is
an observation lease, a PAGE or OBJECT row names a mapping), keep
`$E/t9-pre-arm.json`, then T8 (only if its request exists) and Phase 11
with the runtime serving. (b) is not retried: a fresh OBSERVE would need
a different ARM baseline, and nothing in this sheet may release a lease
by hand. **Which result counts for T9:** with both parts met, T9's
result is block 9's record (below); with either part not met, T9 is
recorded as unrun for that reason, which is neither a pass nor a
finding against the candidate (it is a run-procedure outcome, R38-3).

T9, v24 lost reply with the d44 MKDIR filter (the daemon `597d6ad7…`
keeps it). It runs after the four released cases: the controller's lifecycle
steps need `syscall_batch_success`, which with the deferral means every
planned case released.

**T9's errnos (u25, R36-2 fixed in the correlator).** In zq3-r36 m0's
CALL got errno 71 and its re-read `EACCES` (not `EHOSTDOWN`), and the old
correlator printed `armed_domain_blocked` false (R36-2). u25's
`correlate.py` (pinned in this snapshot) accepts either errno. **Expected
in `$E/t9.json`:** the CALL's mkdir fails `EPROTO` (71) in m0, m0's
re-read fails `EACCES` (13) or `EHOSTDOWN` (112), **`armed_domain_blocked`
true and `errno_findings` empty.** A non-empty `errno_findings` is a
finding, recorded with its errnos and never waived; `armed_domain_blocked`
false is a finding too. Read them after block 9 with `jq -c
'{classification, armed_domain_blocked: .effect_seen.armed_domain_blocked, armed_domain_errno: .effect_seen.armed_domain_errno, errno_findings}' $E/t9.json`
(`correlate.py` writes `armed_domain_blocked` under `effect_seen`, not at
the top level; fill review B1)
(read-only; record the output). Anything else about T9 is judged as
written below.

**ARM check (review round 3).** After the ARM line,
`jf $E/t9-armed.json status` must print exactly `ARMED`. Then run CALL at
once, with nothing else in between. On **any other result**, do not run
CALL or any later T9, T10 or T11 step:
- **clearly refused** (it prints exactly `REFUSED`): a refused ARM took no
  effect but may have consumed its sequence. Record T9 failed and T10/T11
  unrun (their expected outcomes depend on T9), run T8 (only a T8 whose
  request `$E/lock-m1-t8.json` exists; otherwise T8 is unrun and none of
  its lines runs), then Phase 11 with the runtime serving;
- **unclear** (an error, an empty, missing or malformed file, or any other
  status): the fixture may be armed. Never send the ARM again. Record T9
  uncertain and T10, T11 and T8 unrun, and go straight to Phase 11 with
  the runtime serving.

Since lq4, `pgrant t9-armed` grants its pass only for exactly `ARMED`, and
the CALL, the reread and T10's quiesce need it (`pneed t9-armed`).
**Timing:** no timer runs between ARM and CALL. The fixture stays armed
until its MKDIR filter matches, a restart expires it or the runtime ends,
and the correlator sets no time limit between them. The `guest.py` note
asks for the ARM "immediately before" CALL, but no code enforces it. The
real limits are the guard's 3600 s from launch (`gbudget T9` keeps 405 s
of slack), the controller's 3600 s from `probe`, and the 22:15 UTC cutoff
for a new step. A longer gap still has a cost:
another MKDIR on m0 could fire the fixture first, and other journal
activity could change the classification. `jf` only reads a local file:

```bash
# ==== BEGIN Phase-10 block 9 (run each line on its own) ====
gbudget T9 | tee $E/t9-budget.json; echo rc=${PIPESTATUS[0]}   # guard budget: GO and rc=0 required; STOP: T9, T10 and T11 unrun ("dropped by priority (145)" after T7 and T6), T8 by its own budget line, Phase 11 (guard-SIGTERM branch)
budgetok T9 && obs $RT t9-pre-arm
jq -c '{seq: .sequence, leases: (.evidence.controller.ledger | {Leases, LeaseKinds, LeasesOmitted, rows: [.LeaseRows[]? | {Domain, Kind, Mode, Targeted, Active}]})}' $E/t9-pre-arm.json | tee $E/t9-pre-arm-leases.json   # x35: lease kinds before T9's ARM; evidence, never a gate
python3 -I -B $D/sh/p10-t9-quiesced.py $E/t9-pre-arm.json | tee $E/t9-precondition.json; echo rc=${PIPESTATUS[0]}   # T9 precondition (b), since zq3-r39: rc=0 and "quiesced": true required; rc=3 (not quiesced) or rc=2: no ARM, run no further line of this block (T9, T10, T11 unrun; T8, then Phase 11)
pgrant t9-quiesced fields $E/t9-precondition.json quiesced=true
pneed t9-quiesced && python3 -I -B $CR command --operation arm-lost-reply --lost-intent MKDIR --output $OUT --sha256 $B --observe $E/t9-pre-arm.json --observe-sha256 $(sha $E/t9-pre-arm.json) --runtime-binary $R/bin/hfs-controlled-runtime --control $R/runtime/owner/control.sock > $E/cmd-t9-arm.json; echo rc=$?   # D-3: rc=0 required; anything else: no ARM, no later T9, T10 or T11 line
ARM=$(python3 -I -B $D/sh/p10-argv.py --operation arm-lost-reply $E/cmd-t9-arm.json); echo "$ARM"
f3 "doas -n $ARM" > $E/t9-armed.json
jf $E/t9-armed.json status    # exactly ARMED: run CALL at once; anything else: no CALL and no later T9, T10 or T11 line (rule above)
pgrant t9-armed fields $E/t9-armed.json status='"ARMED"'
pneed t9-armed && $CTL lifecycle --output $OUT --sha256 $B --step lost-reply-call | tee $E/t9-call.json  # tool timeout >= 300 s
obs t9-pre-arm t9-post-call t9-armed
jq -c '{seq: .sequence, view: (.evidence.controller.ledger | {Leases, Reservations, Tickets, Recall, Matches}), m0: [.evidence.providers[]? | select(.session=="8bb5c73c-ddee-4f80-9574-73ec4324bde0") | .ledger.Claims | {Open, Entries, Pending, Holds}]}' $E/t9-post-call.json | tee $E/t9-post-call-counts.json   # 925 (PM-7): the view controller's Leases and Reservations (and m0's claims) at T9's post-CALL OBSERVE; evidence for T10's rule, never a gate
c=$(stat -c %Y $E/t9-call.json) && w=$((c + 71 - $(date +%s))) && { [ $w -le 0 ] || sleep $w; } && printf 'call_end=%s reread_start=%s waited_s=%s\n' "$(date -u -d @$c +%FT%TZ)" "$(date -u +%FT%TZ)" "$((w > 0 ? w : 0))" | tee $E/t9-reread-wait.txt   # tool timeout >= 180 s; run it right after the post-CALL OBSERVE and its jq line (r39 review item 3); w35: the re-read starts at least 70 s after the CALL returned (t9-call.json's write time, which stat rounds down to the second, hence 71; w35's fence needs 60 s); at most 71 s, from T9's slack
pneed t9-armed && test -s $E/t9-reread-wait.txt && $CTL lifecycle --output $OUT --sha256 $B --step lost-reply-reread | tee $E/t9-reread.json  # tool timeout >= 300 s; run as written, with its tee (D-4)
python3 -I -B $CR lost-reply --output $OUT --sha256 $B --before $E/t9-pre-arm.json --before-sha256 $(sha $E/t9-pre-arm.json) --armed $E/t9-armed.json --armed-sha256 $(sha $E/t9-armed.json) --after $E/t9-post-call.json --after-sha256 $(sha $E/t9-post-call.json) --record $E/t9.json
# ==== END Phase-10 block 9 ====
```

The record's `classification` is expected to be
`dropped-reply-effect-committed-and-visible` (`armed_intent` and
`dropped_opcode` MKDIR, the mkdir fails `EPROTO` in m0, m1 sees the
directory, m0's re-read refused `EACCES` or `EHOSTDOWN` with
`armed_domain_blocked` true and `errno_findings` empty (u25, above); since
oc4 its block line also carries `exporter ERROR <n>`: record it); never a
pass. With hh4 the blocked m0 session
ABANDONs its stranded never-prepared claims (the host returns their credit
as gaps), and with dh4 its DRAIN_WRITE and GAP_RESOLVE are exempt from the
poll halt: record what the guest and
host log (block lines, `runtime.stderr`, the next OBSERVE's claims). A controller step that fails or is
uncertain records `error`, after which every controller command refuses:
then go to Phase 11 (runtime serving).

**The re-read after w35 (R38-3).** zq3-r38's re-read started 5.3 s
after the CALL and m1 timed out (errno 110) behind an ALL-scope
`EXPECTED_TARGET/VIEW_ACQUIRE` recall that waited for the blocked m0.
The wait line before the re-read now starts it at least 70 s after the
CALL returned (`t9-reread-wait.txt` records both times). With the
precondition met, m0 is expected to hold no lease when it is blocked, so
m1's re-read needs no recall of m0 and `classification` is expected as
above. If m0 held only observation leases anyway, w35 fences it after
60 s in RECALL and revokes them: the recall ends COMPLETED with a
`fenced` row for m0 and m1 gets no errno 110. **An OPEN ALL-scope recall
that waited more than 60 s for a silent domain, or an `ETIMEDOUT` on m1,
is a finding** (the domain held a non-observation lease or an open
reservation); record x35's rows (`t9-pre-arm-leases.json`,
`t10-post-quiesce-leases.json`) with it. A step deadline ends the step as
failed and uncertain; it is never recorded as an errno or a refusal.

T10, daemon restart via u24 (last step that needs the live runtime):

```bash
# ==== BEGIN Phase-10 block 10 (run each line on its own) ====
gbudget T10 | tee $E/t10-budget.json; echo rc=${PIPESTATUS[0]}   # guard budget: GO and rc=0 required; STOP: T10 and T11 unrun, T8 by its own budget line, Phase 11 (guard-SIGTERM branch)
budgetok T10 && pneed t9-armed && $CTL lifecycle --output $OUT --sha256 $B --step quiesce | tee $E/t10-quiesce.json  # tool timeout >= 300 s
obs t9-post-call t10-post-quiesce
jq -c '{seq: .sequence, view: (.evidence.controller.ledger | {Leases, Reservations, Tickets, Recall, Matches, Fenced})}' $E/t10-post-quiesce.json | tee $E/t10-post-quiesce-counts.json   # 925: the counts the RESTART precondition reads (Fenced: w35's fence count); evidence, never a gate
jq -c '{seq: .sequence, leases: (.evidence.controller.ledger | {Leases, LeaseKinds, LeasesOmitted, rows: [.LeaseRows[]? | {Domain, Kind, Mode, Targeted, Active}]})}' $E/t10-post-quiesce.json | tee $E/t10-post-quiesce-leases.json   # x35: lease kinds after T10's quiesce; evidence, never a gate
python3 -I -B $CR command --operation restart --output $OUT --sha256 $B --observe $E/t10-post-quiesce.json --observe-sha256 $(sha $E/t10-post-quiesce.json) --runtime-binary $R/bin/hfs-controlled-runtime --control $R/runtime/owner/control.sock > $E/cmd-t10-restart.json
rocky 'dmesg | grep -E "9p-hfs: session 8bb5c73c-ddee-4f80-9574-73ec4324bde0 view control worker stopped.* at VIEW_WAIT" || echo no-hfs-block' | tee $E/t10-view-wait.txt   # 925: m0's view worker stopped at VIEW_WAIT (the PM-7 signature), or no-hfs-block when that line is absent (the sheet's usual dmesg form); read-only; it classifies a refused RESTART (rule below), never a gate
RST=$(test -s $E/cmd-t10-restart.json && python3 -I -B $D/sh/p10-argv.py --operation restart $E/cmd-t10-restart.json); echo "RST=${RST:-none (the RESTART command above refused and wrote nothing: do not run the next line; T10 and T11 unrun)}"   # D-5: no traceback on an empty command file
f3 "doas -n $RST" > $E/t10-restart.json
jf $E/t10-restart.json status    # RESTARTED, FENCED or EFFECT_UNREPORTABLE (then, and only then: jf $E/t10-restart.json outcome; after RESTARTED or FENCED the file has no outcome field, zq3-r39 D-3)
# ==== END Phase-10 block 10 ====
```

`correlate.py command --operation restart` refuses (writes
nothing, prints the counts) unless the last controller step was the quiesce
and the OBSERVE is later than every case-bound OBSERVE and shows
view-controller `Leases` and `Reservations` 0, no `Recall` and `Matches`
true: then T10 is **unrun**, the runtime keeps serving and T11 is unrun. The
same holds if `t10-restart.json` reports `REFUSED`. In both cases run T8
first (only a T8 whose request `$E/lock-m1-t8.json` exists, as on the
ARM-refused path), then Phase 11 through its guard-SIGTERM
branch (execution notes). RESTARTED or FENCED are both recorded;
FENCED (fencing, then runtime exit) is Paul's accepted behaviour and the
expected outcome after T9 (the blocked guest never re-reads the dropped
response). **With the T9 precondition met, T10 is expected to reach its
RESTART:** m0 held no lease when T9 blocked it, so the quiesce leaves
`Leases` and `Reservations` 0 (zq3-r36: FENCED). zq3-r26's blocked m0
still held 1 lease and 4 tickets, and zq3-r38's held 2 with `Recall`
true (R38-3). **If m0 held only observation leases anyway, w35 fences
it:** the post-quiesce OBSERVE then shows `Recall` false and `Fenced` 1,
and m0's inactive lease rows keep `Leases` above 0, so the RESTART is
refused for that one reason: the PM-7 outcome below, T10 and T11 unrun,
not a finding. If `Leases` or `Reservations` is not 0, the stop above
applies: no RESTART, and T10 and T11 are unrun. After a refused RESTART
command the `RST=` line prints `RST=none …` (D-5): do not run the
`f3 "doas -n $RST"` line or the `jf` line after it. RESTARTED leaves the runtime serving: T11 unrun. The exporter
`4be8a0b9…` carries 564 (and e64, p64, w64), pc4, 9h4, s64 `_args`, the
hh4 ABANDON forwarder and br4's `UNAVAILABLE` answer, so a "busy" recovery reply or a lost REFUSED in T10
is a new finding, not zq3-r7's known race. (zq3-r8 to zq3-r34 never
reached T10, so this exporter path is still unexercised on f3.) After a FENCED T10 the runtime exits and the exporter
answers every later guest exchange with ERROR 5 UNAVAILABLE (pc4): guest
lines with `(-112), exporter ERROR 5` after the RESTART are the expected
consequence, not a new failure; record them.
**T10 rule when the counts are not 0 (925, PM-7; the
[run plan](../../zq3-run-plan.md)'s steps 1 to 5, with this run's stricter
signature):**
1. `correlate.py command --operation restart` refuses and writes
   nothing. That is the stop: no RESTART, **T10 and T11 unrun**. Never
   run the client's `--operation restart` by hand, repeat the quiesce,
   unmount m0, reboot the guest or retire a session to get the counts to
   0.
2. Record the refused counts as printed and keep
   `$E/t10-post-quiesce.json` (`t10-post-quiesce-counts.json`) with T9's
   records (`t9-post-call-counts.json`), and `t10-view-wait.txt`. Then
   run T8 (only if `$E/lock-m1-t8.json` exists) and Phase 11 through its
   guard-SIGTERM branch, as on any refused T10.
3. **A non-zero count is the expected PM-7 outcome only if
   `t10-view-wait.txt` holds the line `9p-hfs: session 8bb5c73c-ddee-4f80-9574-73ec4324bde0
   view control worker stopped ... at VIEW_WAIT`** (m0's session, patch
   0004's line): a lease held when T9 blocked m0, retained by the guest's
   view cleanup worker after its VIEW_WAIT failed. It is then not a
   harness or procedure defect. **If the file says `no-hfs-block` (here:
   no such line; the line keeps the sheet's usual `dmesg` form) or names
   another session or step, the non-zero count is a finding**;
   so is a failed VIEW_RELEASE or VIEW_RETIRE (`unexpected lease release
   status`) or a run-owned process that pinned an inode on m0, whatever
   the file says. The high-water mark does not move past the tests the
   run released before T10.
4. T10 cannot be resumed on its own (z15): a later run repeats T9 before
   T10.
5. Making T10 runnable in that case is a guest design question for
   Paul (should `hfs_mmap_cleanup` still release and retire its leases
   through the exempt VIEW_RELEASE and VIEW_RETIRE after VIEW_WAIT failed
   on a blocked session?), not a run-time workaround.

**After a transport fence (nc4):** a RESTART rebuilds the guest transport
from its ledger, and the guestbridge restore refuses a ledger that carries
a `failure` row (`fsapi.Unavailable`, by design: a fenced cut is never
restored). If a fence happened before T10 (the matrix would normally have
stopped already), a refused restart or an `EFFECT_UNREPORTABLE` outcome is
the expected consequence: record it next to the fence record, never retry
or work around it.

T11, K04 host side (**only if** T10 is FENCED). Wait for the runtime to exit
and the guard to write its receipt (repeat the first line every 10 s, at most
30 times, until it prints the receipt):

```bash
# ==== BEGIN Phase-10 block 11 (run each line on its own) ====
f3 "doas -n test -e $R/guard/receipt.json && doas -n cat $R/guard/receipt.json || echo no-receipt"
f3 "doas -n cat $R/guard/receipt.json" > $E/p10-guard-receipt.json
jf $E/p10-guard-receipt.json runtime_running_at_guard_exit    # must print False
f3 "doas -n /usr/local/bin/python3.12 -I -B $R/bin/host_snapshot.py --run-id zq3-r40 --path $R/runtime/mnt --label before" > $E/k04-before.json
$CTL lifecycle --output $OUT --sha256 $B --step after-loss | tee $E/t11-after-loss.json  # tool timeout >= 300 s
f3 "doas -n /usr/local/bin/python3.12 -I -B $R/bin/host_snapshot.py --run-id zq3-r40 --path $R/runtime/mnt --label after" > $E/k04-after.json
rocky 'dmesg | grep -E "hfs.*blocked|view control worker stopped|timed out behind a recall" || echo no-hfs-block' | tee $E/t11-guest-blocks.txt   # w25: the guest block capture, verbatim from the run plan (its three patterns: the correlator's input); read-only
python3 -I -B $CR k04 --output $OUT --sha256 $B --baseline $E/k04-baseline.json --baseline-sha256 $(sha $E/k04-baseline.json) --before $E/k04-before.json --before-sha256 $(sha $E/k04-before.json) --after $E/k04-after.json --after-sha256 $(sha $E/k04-after.json) --guest-blocks $E/t11-guest-blocks.txt --guest-blocks-sha256 $(sha $E/t11-guest-blocks.txt) --record $E/t11.json   # w25/035: K04 observed only with k04_basis host-exchange or data-probe (text below)
# ==== END Phase-10 block 11 ====
```

No receipt after 30 tries (5 minutes): T11 unrun; Phase 11 (inspect the guard
first, no signal without Paul's decision). The after-loss step probes the
unarmed m1 (lstat, list, exclusive create, never retried). **Do not run
anything between the RESTART and T11** (035). The guest block capture
(`t11-guest-blocks.txt`, w25's line, verbatim from the run plan) goes
into `$CR k04` with its hash (`--guest-blocks`).

**T11 expectation (035, the run plan's T11 row).** After a FENCED T10:
`k04_refusal_observed` true with **`k04_basis` `host-exchange`**,
`host_exchange.operation` as logged (`VIEW_WAIT` in zq3-r36) and
`probe.validity` `vacuous`, which is expected and not a finding. Record
it as **"K04 (host-exchange, weaker)"**: it observes a refused VIEW_WAIT
(the host side answered UNAVAILABLE after the loss) plus an unchanged raw
directory, not a refused guest write reaching the host. `k04_basis`
`data-probe` (a capture with no m1 block line and every guest attempt
refused) also counts, as K04 observed. **`k04_basis` null** (`unproven`,
`other` or `vacuous`), or a basis with a host check failing
(`k04_refusal_observed` false), **is T11 not observed, never a pass.**
Read it with `jq -c '{k04_refusal_observed, k04_basis, host_exchange,
validity: .probe.validity, block_lines: .probe.block_lines}' $E/t11.json`
(read-only; record the output). The record also repeats the plan's
`deferred` list (T5). The recorded answer for remount is "VM restart
required".

T8, K04 guest side, last (needs no live runtime; m1 must still be mounted).
**One line at a time, and read each line's result before the next** (the
zq3-r11 slip): the lock probe and the `ls` run **only if** the unmount line
printed `rc=0`. While the runtime still serves (T10 not FENCED), T8 starts
only after its own `gbudget T8` line printed GO; after a FENCED T10 skip
that line (no guard budget applies). On `rc=124` (the 270 s bound) or any other `rc`, record the
`rc`, capture the guest state with the two lines after the block, mark T8
unrun and go to Phase 11; never start the probe behind a stuck unmount.

```bash
# ==== BEGIN Phase-10 block 12 (run each line on its own) ====
gbudget T8 | tee $E/t8-budget.json; echo rc=${PIPESTATUS[0]}   # only while the runtime still serves (T10 not FENCED): GO and rc=0 required; STOP: T8 unrun, Phase 11 (guard-SIGTERM branch)
rocky "grep ' 9p ' /proc/self/mountinfo; grep -c ' 9p ' /proc/self/mountinfo" | tee $E/t8-before.txt   # m1 must be listed
rocky 'dmesg | grep -E "hfs.*blocked|view control worker stopped|timed out behind a recall|eagain-exit|did not settle before" || echo no-hfs-block' | tee $E/t8-block-before.txt
T0=$(date +%s); rockyt "umount $G/m1" | tee $E/t8-umount.txt; echo rc=${PIPESTATUS[0]} seconds=$(( $(date +%s) - T0 ))   # normal only; read rc before the next line: anything but rc=0 means T8 unrun
rocky 'dmesg | grep -E "hfs.*blocked|view control worker stopped|timed out behind a recall|eagain-exit|did not settle before" || echo no-hfs-block' | tee $E/t8-block-after.txt   # R10-2/1a4 check: no new line
if n="$E/t8-lock-refusal" && mkdir "$n.claim" && (set -C; for x in json status verdict check; do if [ -e "$n.$x" ] || ! : > "$n.$x"; then exit 1; fi; done); then st=0; rocky "/usr/bin/python3.9 -I -B /root/hfs-zq3-zq3-r40-tools/guest-lock-probe.py" < "$E/lock-m1-t8.json" >| "$n.json" || st=$?; if echo "$st" >| "$n.status" && { rc=0; python3 -I -B "$S/tools/lab/check-lock-report.py" "$n.json" "$n.status" >| "$n.verdict" || rc=$?; echo "rc=$rc" >| "$n.check"; } && [ -f "$n.verdict" ] && [ ! -L "$n.verdict" ] && v=$(head -c 16384 "$n.verdict") && case $rc in 0) [[ $v == "{"*"\"verdict\": \"pass\"}" ]];; 10) [[ $v == "{"*"\"verdict\": \"fail\"}" ]];; *) true;; esac; then printf "%s\nrc=%s\n" "$v" "$rc"; else echo "T8 probe UNCERTAIN: its results were not saved or do not agree; never run it again"; fi; else echo "T8 probe NOT STARTED, no verdict: could not claim its files; never run it again"; fi   # only if the unmount printed rc=0; tool timeout >= 300 s
rocky "ls -A $G/m1" | tee $E/t8-ls.txt          # only if the unmount printed rc=0; must print nothing
# ==== END Phase-10 block 12 ====
```

**Before this block: `ls -l $E/lock-m1-t8.json` must list the request.**
If it is missing, T8 is unrun: none of this block's lines runs, the
unmount included, and Phase 11 unmounts m1 (rules). The probe line ran
in its 9r4 form in zq3-r36, zq3-r38 and zq3-r39 (each the exact refusal, rc 10);
T6's note applies.

The probe line is 9r4's T8 line; run it **only if** the unmount printed
`rc=0` (tool timeout at least 300 s). T8 holds only if m1 was listed
before, the unmount succeeded, the probe's first run printed `rc=10` with a
saved verdict whose `error` is exactly `Refused: exact mountpoint, 9p
source and mount ID required` and with all ten checks in `checks_not_run`,
`t8-lock-refusal.check` holds that `rc=10`, and the directory is empty.
Any other result makes T8 uncertain, with T6's stop and no-rerun rules; a
`T8 probe NOT STARTED` line keeps the first run's verdict.

**If the unmount did not print `rc=0`** (R11-2 again?), capture, each on its
own line, then go to Phase 11:

```text
# ==== BEGIN Phase-10 block 13 (text: not a command, never run) ====
rocky 'ps -eo pid,stat,wchan:32,cmd | grep -E "[u]mount|[g]uest-lock|[p]ython3"' | tee $E/t8-hang-guest.txt
f3 "doas -n tar -c -f - --exclude control.sock -C $R runtime/owner" > $E/t8-owner-hang.tar
# ==== END Phase-10 block 13 ====
```

With 1a4 the stat in front of the unmount fails with `ETIMEDOUT` after its
30 s view wait instead of hanging, and one worst-case getattr (about
90-120 s) plus the unmount's own 30 s view wait fits the 270 s bound, so
`rc=124` should not happen. Since oc4 every hfs 9p reply wait also ends
after 30 s (`ETIMEDOUT`) and marks the session `transport_failed`, so even
a host that stopped answering cannot hold the unmount beyond about one
more deadline (R13-1). If `rc=124` happens anyway, record it as a finding
(the capture above shows where the unmount waits: a `D`-state `umount`
still in `hfs_view_enter` after 270 s would point at 1a4, one in
`hfs_control` or the 9p client at oc4, anything else at another wait).
Record the printed `seconds` either way.

**R10-2 check (z84):** compare `t8-block-after.txt` with
`t8-block-before.txt`. In zq3-r10 T8's unmount added `session … blocked by
failed provider stop on STOP (-16)` for m1. With z84 the unmount should add
**no** line (it may take up to about 2 s longer for the settle). A new
`failed provider stop` line for m1's session (`4c26d8e4-…`, this run's hfs1) is a finding
against z84, and a new `view control worker stopped` or `timed out behind a
recall` line one against 1a4/y94; neither changes T8's own result. If T10
was FENCED, m1's session may already carry a block line from T10/T11 (on
purpose); only a new line counts.

Not run: PTE/TLB/busy-pin/GUP exclusion and funded drains (G14), distributed
writers (ov3/pv3).

## Phase 11: cleanup (within A1/A4/A5/A6; about 5-15 min)

**The order below is mandatory. Run one command per line and never batch
them** (zq3-r2 R2-6: a batched cleanup skipped the native unmount, and the
window restore then refused). Write each result into the run log before
running the next line.

If Phase 9 ran (at least one timed OBSERVE), first write the final 984
summary (local, read-only; it never changes the cleanup):

```bash
# ==== BEGIN Phase-11 block 1 (run each line on its own) ====
python3 -I -B $D/sh/p9-timing.py $E/obs-timing.tsv | tee $E/p10-timing-final.json
python3 -I -B $D/sh/p10-admission.py $(ls $OUT/*/release/stdout.log $OUT/lifecycle-*/stdout.log $E/t6-lock.json $E/t7-pod.json $E/t8-lock-refusal.json 2>/dev/null) | tee $E/p11-etimedout-scan.jsonl   # releases, T6-T11: etimedout per file
# ==== END Phase-11 block 1 ====
```

The second line (review round 1) scans every release log, the T9-T11
lifecycle step logs and the T6, T7 and T8 probe reports that exist for
errno 110: lifecycle steps record an `OSError` errno as an observation and
continue, and the probes report errnos in their JSON. Any `"etimedout":
true` line is a finding (write `etimedout_at` into the run log); it changes
nothing in the cleanup.

Before step 1, settle the runtime's state from the guard and journal evidence
(`f3 'pgrep -U root -lf runtime-guard.py'`, `$D/bootstrap-run/journal.jsonl`):

- **Runtime exited at its bootstrap deadline** (no READY; as in zq3-r2 to
  zq3-r5: the runtime exits 1 with `context deadline exceeded` after 120 s,
  and the guard ends with it). The guest still runs under the exporter bhyve
  child, and the runtime has left its `fusefs.homelabfs` mount at
  `$R/runtime/mnt` (R2-6). Follow steps 0-10. Step 6 waits for the bhyve
  child, which ends when the guest powers off, and step 8 will find the native
  mount.
- **Runtime still serving**: READY was reached and the matrix stopped before
  a FENCED T10 (a failed or refused step, a Phase 9 SELinux or OBSERVE miss,
  T10 unrun, or T10 RESTARTED, r1 finding F5; a failed `usable` step (any
  of its three failure kinds), a Phase 9 mount-tuple miss or a guard budget
  STOP (Phases 9-10) also lands here; zq3-r6 to zq3-r27 took this branch). The step 6 `child-gone` check also matches the guard's
  `--vm-name hfs-zq3-r40`, and `vms.sh start-rocky` refuses while the guard
  lives. Before step 0, end it with one SIGTERM to the guard. The guard then
  makes its own bounded stop: one SIGTERM to the runtime, 30 s grace, up to
  300 s observation. Wait for the guard to exit:

  ```bash
  # ==== BEGIN Phase-11 block 2 (run each line on its own) ====
  f3 'pgrep -U root -lf runtime-guard.py'         # exactly one root python guard; note <GUARD_PID> (the csh wrapper is paul's)
  f3 "doas -n kill -TERM <GUARD_PID>"
  f3 'pgrep -U root -lf runtime-guard.py || echo guard-gone'   # repeat every 10 s until guard-gone (at most the 330 s bound)
  # ==== END Phase-11 block 2 ====
  ```

  Then `receipt.json` with the runtime gone: continue. `stop-uncertain.json`
  (runtime still running): stop and preserve; no further signal without
  Paul's decision.
- **FENCED** (T10, expected) or READY ended by the guard at its bound: the
  runtime has exited; follow steps 0-10.

Steps, in this order:

```bash
# ==== BEGIN Phase-11 block 3 (run each line on its own) ====
# 0. guard receipt: the exporter (bhyve child) PID for step 7
f3 "doas -n cat $R/guard/receipt.json" > $E/p11-guard-receipt.json
jf $E/p11-guard-receipt.json runtime_running_at_guard_exit   # must print False
jf $E/p11-guard-receipt.json exporter    # prints None when no child was ever seen: then step 7 uses --no-child and XP stays unset
XP=$(jf $E/p11-guard-receipt.json exporter pid); echo "$XP"     # only when the line above did not print None
# 1. evidence tars (private; runtime-config.json is not included)
evtar f3-evidence --exclude control.sock -C $R launch guard records runtime/owner
evcheck f3-evidence launch guard records runtime/owner
evretry f3-evidence
evcheck f3-evidence-2 launch guard records runtime/owner
evtar f3-window-evidence -C /var/tmp/hfs-fdescfs-windows zq3-r40
evcheck f3-window-evidence zq3-r40
evretry f3-window-evidence
evcheck f3-window-evidence-2 zq3-r40
ls $E | grep -E '^f3-(window-)?evidence'
# 1a. transport fence record (nc4; read-only): runtime stderr, the transport.db failure row (in f3-evidence.tar and the owner snapshots), Transport.Failure in every OBSERVE taken
f3 "doas -n cat $R/guard/runtime.stderr" > $E/p11-runtime-stderr.txt
evpick f3-evidence > $E/p11-fence-archive.txt; echo rc=$?   # prints the complete copy (f3-evidence.tar or f3-evidence-2.tar); rc=1 and an empty file: record fence archive: unchecked, continue
python3 -I -B $D/sh/p11-fence.py $E/p11-runtime-stderr.txt $(evpick f3-evidence 2>/dev/null) $(ls $E/*owner*.tar $E/observe-p9*.json $E/obs-*.json $E/t9-*.json $E/t10-*.json $D/bootstrap-run/calls/*.json 2>/dev/null) | tee $E/p11-fence.json   # "fenced": false expected
# 1b. ce4 recall history (since the zq3-r32 fill; read-only, findings only): the OBSERVE whose controller.recalls has the largest total (review round 1: a RESTARTED T10 starts an empty history)
python3 -I -B $D/sh/recalls.py $E/recalls-p11.json $(ls -tr $E/observe-p9*.json $E/obs-*.json $E/t9-*.json $E/t10-*.json 2>/dev/null) | tee $E/recalls-p11.txt
# 1d. by4/cy4 and live-mode observations (local, read-only, no gate): every GUEST_PROBE class in the saved evidence (owner snapshots and f3-evidence hold transport.db uncompressed) and each OBSERVE's admission fields; "none" and probe_retries 0 expected, anything else is recorded
(grep -aoh -E 'GUEST_PROBE:[A-Z]+(:RETRY)?' $E/*.tar $E/*.json $E/*.txt 2>/dev/null | sort | uniq -c; echo end) > $E/p11-guest-probe.classes; cat $E/p11-guest-probe.classes   # only "end": no probe failed or retried
for f in $(ls -tr $E/observe-p9*.json $E/obs-*.json $E/t9-*.json $E/t10-*.json 2>/dev/null); do printf '%s ' "${f##*/}"; jq -c '[.evidence.admissions[]? | {fenced, refresh_error, probe_retries: (.probe_retries // 0), last_probe_retry: (.last_probe_retry // "")}]' "$f" 2>&1; done > $E/p11-probe-retries.txt; cat $E/p11-probe-retries.txt   # one line per OBSERVE file; a failed reply prints [] or a jq error, recorded only
# 1c. fv4 guest tick rate (advisory, no gate; no rc or verdict here changes a later step)
test -e $E/tick-rate-after-t5.txt && echo tick-second-line-done || echo tick-second-line-missing   # missing: the matrix stopped before T4's release; then run the next line once, unless it is after 22:30 UTC or the guest does not answer (record "second tick-rate line unrun" and skip it and the join)
(set -C; date +%s.%N > $E/tick-wall-after-t5-p11.txt); echo rc=$?; cat $E/tick-wall-after-t5-p11.txt   # ONLY if the `test -e` check line above printed tick-second-line-missing: the workstation's clock right before the next line (1y4; local); its own file, so it never clashes with Phase 10's -p10 reading
(set -C; rocky "/bin/sh -s -- -s times -i 30" < $S/tools/lab/guest-tick-rate.sh > $E/tick-rate-after-t5.txt); echo rc=$?; head -c 4096 $E/tick-rate-after-t5.txt   # ONLY if step 1c's `test -e` check line (two lines above) printed tick-second-line-missing; about 32 s; tool timeout >= 90 s
(set -C; /bin/sh $S/tools/lab/guest-tick-rate.sh -c $E/tick-rate-before-t1.txt $E/tick-rate-after-t5.txt > $E/tick-rate-t1-t5.txt); echo rc=$?; cat $E/tick-rate-t1-t5.txt   # local join: the rate from the first line's first sample to the second line's last; record ratio and verdict (1y4: ok expected, ratio 0.98 to 1.02; slow is a finding, decided after the run, never a stop)
# 2. guest 9p mounts: list, then unmount each listed one on its own line, reading its rc before the next line (block lines captured before and after)
rocky 'dmesg | grep -E "hfs.*blocked|view control worker stopped|timed out behind a recall|eagain-exit|did not settle before" || echo no-hfs-block' | tee $E/p11-block-before-umount.txt
rocky "grep ' 9p ' /proc/self/mountinfo; grep -c ' 9p ' /proc/self/mountinfo"
T0=$(date +%s); rockyt "umount $G/m0" | tee $E/p11-umount-m0.txt; echo rc=${PIPESTATUS[0]} seconds=$(( $(date +%s) - T0 ))   # only if m0 is listed; R13-1 check: expect about 30-60 s at most; rc=124 (timeout): record, continue
T0=$(date +%s); rockyt "umount $G/m1" | tee $E/p11-umount-m1.txt; echo rc=${PIPESTATUS[0]} seconds=$(( $(date +%s) - T0 ))   # only if m1 is listed; same
rocky "grep ' 9p ' /proc/self/mountinfo; grep -c ' 9p ' /proc/self/mountinfo"   # count 0 expected; see below if not
rocky 'dmesg | grep -E "hfs.*blocked|view control worker stopped|timed out behind a recall|eagain-exit|did not settle before" || echo no-hfs-block' | tee $E/p11-block-after-umount.txt   # a new line here after a NORMAL unmount is an R10-2 (z84) or 1a4 finding
# 3. observer removal (banner timeout: check authorized_keys is still $EA before the one retry)
okpin && rocky "/usr/bin/python3.9 -I -B - remove --run-id zq3-r40 --expect-sha256 $EA" < $S/tools/lab/retained9p/observer_key.py | tee $E/p11-observer-remove.json   # restored_pre_run: true
# 4. grub check
rocky "grub2-editenv - list"                     # next_entry empty; if set: rocky "$K cancel $KP" (U1) on its own line
# 4a. SELinux denials in the guest (evidence only; "<no matches>" with rc=1 is the good case)
rockyt "ausearch -m AVC,USER_AVC,SELINUX_ERR -ts boot -i; dmesg | grep -i -e avc: -e selinux" > $E/p11-guest-avc.txt 2>&1; echo rc=$?
# 4b. full guest kernel log (evidence only: keeps the m64 `9p-hfs: session … blocked` lines; w25 cross-check: it must be non-empty and start at [    0.000000], else the ring wrapped and T11's capture saying no-hfs-block is unproven, record it so)
rockyt "dmesg" > $E/p11-guest-dmesg.txt 2>&1; echo rc=$?
rockyt "journalctl -b -o short-monotonic --no-pager -u systemd-tmpfiles-clean.service" > $E/p11-guest-tmpfiles.txt 2>&1; echo rc=$?   # ar4: evidence only; a run near guest 900-960 s is a peer observation from outside the probe
# 5. guest poweroff
rocky 'systemctl poweroff'
# 6. wait for the child: this one bounded loop (pattern [h]fs-zq3-r40, never another run's; zq3-r14 slip) checks every 10 s, at most 90 times (15 min), matching the EXACT line child-gone with grep -x (zq3-r18 slip); tool timeout >= 1200 s; h64: the vmm context stays until step 7
gone=no; for i in $(seq 90); do if f3 'ps -ax -ww | grep "[h]fs-zq3-r40" || echo child-gone' | grep -qx child-gone; then gone=yes; break; fi; sleep 10; done; echo "child-wait gone=$gone tries=$i $(date -u +%H:%M:%SZ)"   # gone=yes required; gone=no: stop, no forced power-off
# 7. host cleanup (tap, VM context, vars copy): run exactly ONE of the next two lines; the --child-pid line is the normal case
f3 "doas -n /usr/local/bin/python3.12 -I -B $R/bin/host.py cleanup --record $R/records/bhyve-argv.json --record-sha256 254f9ba3fdfaead8e956b6ec9be268497af7873ce621c73f6207ed092362855a --child-pid $XP" | tee $E/p11-host-cleanup.json   # NORMAL: when step 0 set XP to a PID
f3 "doas -n /usr/local/bin/python3.12 -I -B $R/bin/host.py cleanup --record $R/records/bhyve-argv.json --record-sha256 254f9ba3fdfaead8e956b6ec9be268497af7873ce621c73f6207ed092362855a --no-child" | tee $E/p11-host-cleanup.json   # ONLY if the exporter is None (step 0 printed None and XP is unset); never as a first try (zq3-r18 slip)
# 8. native FUSE mount, a REQUIRED step (2y4, R30-2): check, unmount, then always recheck; the recheck grants p11-unmounted (pu4, R29-5)
f3 "mount -p | grep -E '[[:space:]]$R/runtime/mnt[[:space:]]' || echo no-native-mount" | tee $E/p11-native-check.txt   # EXPECTED: the mount is listed (the runtime never unmounts, also not on its exit 0 after SIGTERM); no-native-mount is expected only if the runtime never mounted
f3 "doas -n umount $R/runtime/mnt"; echo rc=$?   # REQUIRED whenever the check listed the mount, which is the normal case after a launch; skip it only after a check that printed no-native-mount; normal unmount only, never -f; busy or error (rc not 0): stop and preserve
f3 "mount -p | grep -E '[[:space:]]$R/runtime/mnt[[:space:]]' || echo no-native-mount" > $E/p11-native-recheck.txt; cat $E/p11-native-recheck.txt   # always, after the unmount, or after a check that printed no-native-mount
pgrant p11-unmounted lines $E/p11-native-recheck.txt no-native-mount   # "pass p11-unmounted" required before step 10; a STOP: the mount is still listed (or f3 gave no answer): run step 8's unmount, then the recheck and this line again
# 9. observer key on f3: this exact plain line, literal paths, never inside a script (zq3-r5); in bash, never zsh (zq3-r13)
f3 "doas -n rm -- /var/tmp/hfs-validation-xz3/zq3-r40/observer/id_ed25519 /var/tmp/hfs-validation-xz3/zq3-r40/observer/id_ed25519.pub"
f3 "doas -n ls -la $R/observer"                  # only rocky-known_hosts left
# 10. window restore, always last; it runs only with this attempt's p11-unmounted pass, and prints nothing on success
pneed p11-unmounted && f3 "doas -n /usr/local/bin/python3.12 -I -B $W restore" | tee $E/p11-window-restore.txt
f3 "doas -n cat /var/tmp/hfs-fdescfs-windows/zq3-r40/restoration-summary.json" | tee $E/p11-restoration-summary.json   # the restore's real outcome
# ==== END Phase-11 block 3 ====
```

Step 1a reads the main archive only through `evpick` (1u4 review): only
a copy whose own `evcheck` report says `complete: true` (`f3-evidence`, or
else the retry `f3-evidence-2`) is read, and the fence line runs `evpick`
again itself, as `pneed` does. If neither copy is complete, `evpick`
prints nothing and `p11-fence-archive.txt` is empty: write **`fence
archive: unchecked`** in the run log. `p11-fence.json` then covers only
`runtime.stderr`, the owner snapshots, the OBSERVEs and the bootstrap calls,
and its `"fenced": false` says nothing about the main archive's
`transport.db` row. An unchecked or incomplete archive is never passed to
`p11-fence.py`. Like every Phase 11 line, `evpick` stops nothing: the
cleanup continues with step 2.

Step 1a (nc4): `p11-fence.json` `"fenced": false` is expected. `true` is a
finding: write each record's `Site`, `Cells`, `Class`, `Error` and `Time`
into the run log (`runtime.stderr`, the `transport.db` row and any
`transport.failure` in the OBSERVEs should agree, and the first fence
wins). The cleanup continues unchanged. A runtime restart or restore after
a fence refuses that ledger by design (T10 above): record the refusal,
never work around it. After a FENCED T10 the runtime's own lifecycle fence
may also stop the guest transport: a record whose `Time` follows the T10
RESTART is a consequence of T10, not an R12-1-type failure; record it with
that note. A record before T10 (or without T10) is the finding.

Step 2 after a FENCED T10: m0's session is blocked since T9 and the host is
gone, so its unmount may refuse or not return. A normal `umount` only, never
`-f` or `-l`: if it refuses, or `timeout 270` ends it (`rc=124`; SSH
keepalives alone do not, because sshd keeps answering), record that and
continue with step 3;
the guest poweroff in step 5 takes the mount down with the guest. A
mountinfo count above 0 after that is recorded, not fixed.

Step 2 after a host stop (zq3-r13's **R13-1 check**; oc4 and pc4; zq3-r14 to zq3-r27:
both unmounts `rc 0` within 1 s after both sessions blocked `(-112), exporter
ERROR 5`): in zq3-r13 the runtime was gone, m1 (blocked) unmounted in 1 s, but m0's
`umount` (its session **not** blocked) stayed in D in `hfs_control` past
the 270 s bound (`rc=124`) and delayed the poweroff by about 7.5 minutes.
Now the exporter answers ERROR 5 UNAVAILABLE instead of no reply, and every
hfs 9p reply wait ends after 30 s, after which the session is
`transport_failed` and its teardown stops retrying. So **each unmount here
should return within about 30-60 s** (a blocked session in about 1 s).
Each unmount line prints its `rc` and `seconds`; write both into the run
log. `rc=124`, or `seconds` well above 60, is a finding (R13-1 again):
record it, never force, and continue with step 3. The block lines after the
unmounts may show the expected `(-112), exporter ERROR 5` for a session
whose host was gone (record them).

Step 2 of a session that was **not** blocked (for example m1 when the
matrix stopped before T9, or m0 when it stopped before T9 without a block
line): the host is gone by then, so this is the R13-1 case above; the
unmount should also, with z84, log no `failed provider stop` line. Step 4b's
full `dmesg` shows it; a new such line is a finding against z84 (R10-2
again). With 1a4 an unmount behind a stuck recall ends after its 30 s view
wait instead of staying in D (zq3-r11's R11-2: m1's unmount hit the 150 s
bound and the guest poweroff took about 530 s; zq3-r12's blocked m0
unmounted in about 1 s); `rc=124` here is recorded as a finding.

Step 6 waits for the exact line `child-gone` only (h64; `grep -qx`, so
the loop never matches its own echoed command text, zq3-r18's slip; its one
output line `child-wait gone=… tries=…` does not contain that line). The
run's vmm context
`/dev/vmm/hfs-zq3-r40` is still there after the child exits; step 7's
`host.py cleanup` destroys it with the tap. zq3-r7's step 6 waited for
`no-vmm` as well, which could never appear before step 7.

Step 6: zq3-r3's guest needed about 3.5 minutes to power off after its oops
(R3-4), zq3-r11's about 530 s behind its stuck m1 unmount and zq3-r13's
about 7.5 minutes behind its stuck m0 unmount (R13-1; zq3-r12's about
11 s), hence 90
tries (review round 1; still no forced power-off). If the child is still there after them, stop: no
forced power-off without Paul's decision (risk R2). Release tokens in case
`stdout.log` files are redacted or marked spent before anything is copied
into `docs/lab/results`. Expected restore outcome (j44, first run in
zq3-r3): the unmount happens, and the module comparison accepts only the
plan-declared `fusefs.ko` beyond the post-load baseline;
`restoration-summary.json` records it in `window_module_loaded`. **Judge
step 10 only by that file** (zq3-r5): `"mount_restored": true` is success; a
missing file means the restore refused (its traceback is in
`p11-window-restore.txt`), whatever `rc` a `| tee` reported. If the restore
refuses with `normal mount restore incomplete`, check `mount -p` for a
leftover mount first (zq3-r2's cause was the skipped step 8).

**Step 8 is the normal path, not a safety net (2y4, R30-2).** The
runtime's stop on SIGTERM exits 0 and no code in it unmounts, so after
every run that reached the native mount the check lists it and the
unmount line must run (zq3-r30 and zq3-r31: listed, unmounted with rc
0, recheck `no-native-mount`). Only a run that stopped before the mount has nothing
to unmount. The pass still comes only from the recheck.

**What the restore tool's own refusals mean (3y4, 4y4;
`fdescfs-window.py` `a19bd9ec…`).** Since 3y4 `restore` reads the live
mount table before it writes its intent file and compares it with the
normal baseline. `pneed p11-unmounted` stays the first protection; these
messages appear in `p11-window-restore.txt` only if a difference is left
after it. **A message that ends with `nothing dispatched` did not spend
the restore:** no intent file was written and the line may run once more
after the cause is gone.

| Message (the restore's last line) | Meaning | What the operator does |
|---|---|---|
| `mount not in the normal baseline still listed: …; unmount it normally first (never forced), then rerun restore; nothing dispatched` | a mount that the baseline does not have is still there (the native mount, if step 8 was skipped) | if it is `$R/runtime/mnt`: step 8's four lines in order, then the gated restore line again. Any other mount point: stop and preserve, report; never unmount something the run does not own |
| `… a mount of the normal baseline has vanished; do not rerun restore blindly, investigate and restore it; nothing dispatched` | one of f3's ordinary mounts is gone | **stop; do not run the restore again.** Save `f3 'mount -p'` into `$E/p11-mounts-after-refusal.txt`, leave the window set up, report: Paul decides |
| `mount table differs from baseline in order or duplicates (no mount to unmount for that); investigate before any rerun; nothing dispatched` | the same mounts, but in another order or one of them twice | the same: stop, save `mount -p`, leave the window set up, report |
| `setup evidence lacks exactly one window row …; no unmount, nothing dispatched` | the window's own setup record is not as `setup` wrote it | the same: stop, save the output, report; never edit the record |
| `normal mount restore incomplete; retain resources` (no `nothing dispatched`) | the restore **was dispatched** and the mount table afterwards is not the baseline | **the one shot is spent: never run it again.** Save `mount -p` and the window directory listing, keep everything, report (zq3-r2, R29-5) |

For every row: never force an unmount, never edit a file of the window
directory, and go on with Phase 12 only where the row does not say stop
(Rocky's restoration does not depend on the window: if the window stays
set up, say so in the run log and still run Phase 12). **On a row that
says stop, still run Phase 12 block 3** (the operator key copy removal;
workstation only, it touches no host).

**Every other stop in Phases 8 to 11** (a "stop and preserve", a
`stop-uncertain.json`, a child that is still there after step 6, a busy
native unmount, a `pneed` refusal that cannot be cleared): only Phase 8's
two signatures use the copy, and a stopped attempt never signs again, so
**run Phase 12 block 3 at once** and record it, whatever else waits for
Paul's decision.

## Phase 12: normal restoration (A1, A3; about 5-10 min)

```bash
# ==== BEGIN Phase-12 block 1 (run each line on its own) ====
f3 'ls -ld /var/tmp/homelabfs-9p-poc/share'           # R6: vm-bhyve's normal start needs it
$S/tools/lab/vms.sh --approved-action start-rocky    # only after Phase 11 verified next_entry empty and the child gone
rockywait 36                                         # in bash that sourced session.sh (the wrapper is fine), never a bare bash -c; tool timeout >= 900 s (up to about 720 s); prints rocky-ssh-up try N HH:MM:SSZ
rocky "$K check --expect stock $KP; getenforce; sha256sum /root/.ssh/authorized_keys; free -m"   # check --expect stock: running = grub default = 5.14.0-741.35.1.el9_9 (never 6.1.190-hfs-xz3); authorized_keys must be 48ca9084… (R29-3: two keys, paul@zen kept)
rocky 'ls -l /.autorelabel 2>&1; cat /proc/sys/kernel/random/boot_id; journalctl --list-boots --no-pager | tail -n 4' | tee $E/p12-relabel.txt
f3 'doas -n tail -n 30 /zroot/bhyve/rocky/vm-bhyve.log' > $E/p12-vm-bhyve-log.txt
f3 'env TZ=UTC ps -ax -o pid= -o lstart= -o command= | grep "[b]hyve: rocky"' | tee $E/p12-rocky-pid.txt
rocky "$K remove $KP" | tee $E/p12-kernel-remove.json   # U2 (Paul chose removal)
f3 'doas -n vm list; doas -n ls /dev/vmm; ifconfig -l; mount -p | grep -E "fdescfs|fusefs" || echo none; kldstat; zpool list zroot' > $E/p12-final.txt
# ==== END Phase-12 block 1 ====
```

Since the zq3-r32 fill: after Rocky is back and checked (the lines above, U2 included),
record the state of the iormesh VMs (iom1-3 and any k3s test VM). **The run
never starts or stops them** (the iormesh session starts and stops them
one at a time; the window ran while they were stopped):

```bash
# ==== BEGIN Phase-12 block 2 (run each line on its own) ====
f3 'doas -n vm list' | tee $E/p12-iom.txt     # every iormesh VM should still show Stopped; one running: record it and tell Paul, never stop or start it here
# ==== END Phase-12 block 2 ====
```

After the run, the orchestrator (or Claude) tells the iormesh session that
zq3-r40 is over, that f3 is free and that Rocky is back on its stock
kernel with a new boot (so an iormesh series inside Rocky may start
again); the run log records the time.

**The operator key copy is removed (zq3-r30's gap; zq3-r31 ran this block).** `$D/operator/operator-signing-key`
is a copy that the orchestrator placed after the GO (Phase 0). It is
needed only by the watcher in Phase 8. **Whoever placed it removes it**,
after Phase 12's checks and on every stop path that follows the copy (a
stop in Phase 0b, an abort in Phases 1 to 7 and every stop in Phases 8
to 11 included; each of those instructions names this block, and
Recovery has the rule). The operator runs these two lines only
if the orchestrator says so; otherwise the orchestrator runs them and the
run log records who did, and when:

```bash
# ==== BEGIN Phase-12 block 3 (workstation only; run each line on its own; only the party that placed the copy) ====
rm -- $D/operator/operator-signing-key; echo rc=$?   # a plain rm of the one copy, never the original and never another path; rc=0 required (rc=1 with "No such file": it was already removed, record that)
ls -la $D/operator   # must list no operator-signing-key
# ==== END Phase-12 block 3 ====
```

Nothing reads the key's content at any point, and the copy never goes
into `$E`, an archive or a commit.

**Relabel record (SELinux gate, R6-3).** Earlier runs rebooted Rocky about
5 minutes after `start-rocky`. Each test kernel had booted without SELinux
and left `/.autorelabel` behind, so the stock boot relabelled and rebooted
once. That reboot shows as a vm-bhyve "bhyve exited with status 0" followed
by "starting bhyve (run 2)". That vm-bhyve line is the deciding evidence,
because the `/.autorelabel` check below only runs after any relabel reboot. The oc4 test kernel (the unchanged c64 config) boots with
SELinux enforcing, so **no relabel reboot is expected** (zq3-r7 to zq3-r27: none). Write the result into the
run log from three lines:
- `p12-vm-bhyve-log.txt`: the runs since `start-rocky`;
- `p12-relabel.txt`: whether `/.autorelabel` exists at the first SSH answer,
  and the boots `journalctl` lists;
- `p12-rocky-pid.txt`: the bhyve start time.

A relabel reboot, or an `/.autorelabel` still present, is a **finding, not
a failure**. It would mean the test boot ran without SELinux after all, or
something else marked a relabel. Record it and continue.

`rockywait 36` waits up to about 12 minutes for pinned SSH (each failed
try is a bounded SSH attempt through f3 plus 10 s, up to about 20 s; give
the line a tool timeout of at least 900 s, review round 1) (zq3-r12's
slip: its loop ran `bash -c "rocky true"`, where the function does not
exist, and waited 10 minutes for nothing; Rocky's journal began 8 s after
the start). Without a relabel, a stock boot answers in about a minute or
two (zq3-r1's U3: 16 s). With one, it answers after about 5 more minutes:
on `rocky-ssh-timeout` run `rockywait 36` once more; if Rocky still does not
answer, stop and inspect (vm-bhyve log, `vm list`), never force. Run the
`check` line only once SSH answers. Record the new PID, lstart and boot ID
for the next fill. The stock boot is `741.35.1.el9_9`, Rocky's grub
default and `saved_entry` (an ordinary stock boot, as zq3-r27's Phase 12
start was): **the restored kernel must be the stock `5.14.0-741.35.1.el9_9`, and
the custom `6.1.190-hfs-xz3` never becomes Rocky's default** (it is only
ever the one-shot `next_entry`, consumed by the Phase 8 boot and verified
empty in Phase 11; U2 then removes it). Expect Rocky's upgrade timer to tick about 10 minutes
after the start (N1); with today's stamp it only logs the deferred
reboot.

Staging prefix deletion is a separate, later step after the evidence is safe
and `mount -p` shows nothing below `/var/tmp/hfs-validation-xz3`. Left on f3
as evidence:
- `$R`, `/var/tmp/hfs-20261216-zq3r40-fdq` and
  `/var/tmp/hfs-fdescfs-windows/zq3-r40`;
- the zq3-r1 to zq3-r31 directories.

Left on Rocky unless Paul decides otherwise:
- `/root/hfs-zq3-zq3-r40-*` and `$G` (retention records, pod rootfs and
  evidence);
- the kernel state journal;
- the zq3-r1 to zq3-r31 leftovers.

fdescfs and fusefs stay loaded on f3 after this run (setup and step 4 load
them), so a later run in the same f3 boot meets D1 again.

## Recovery (A3)

- **U1** (Rocky running, `next_entry` set): `rocky "$K cancel $KP"`; manual
  fallback `grub2-editenv - unset next_entry; grub2-editenv - list; grubby --default-kernel`.
- **U2** (stock kernel running, `next_entry` empty): `rocky "$K remove $KP"`.
- **U3** (Rocky stopped with `next_entry` set, no candidate child or
  `/dev/vmm/hfs-zq3-r40`): `$S/tools/lab/vms.sh --approved-action start-rocky`
  (test kernel boots once under the normal config); wait for pinned SSH
  with `rockywait 36` in bash that sourced `session.sh` (the wrapper is fine; never a bare `bash -c`; tool timeout
  at least 900 s; once more on a timeout); `rocky "$K check --expect test $KP"`; `rocky "$K
  reboot-to-stock $KP"`; then `rocky "$K check --expect stock $KP"`, U2 and
  the Phase 12 checks. zq3-r1 exercised U3 end to end (16 s to SSH). If the
  first boot reboots itself before the `check --expect test` line (a relabel
  reboot, zq3-r6 R6-3; not expected with the SELinux kernel), `next_entry` is
  already consumed: record it as a finding and continue with `check --expect
  stock`, then U2. A hung test kernel stops here: a forced power-off needs
  Paul's explicit decision; run Phase 12 block 3 (the operator key copy
  removal) at once. A U3 that completes ends with the Phase 12 checks and
  block 3.
- **iormesh VMs on every stop path.** The run never starts or stops
  iom1-3 or the iormesh k3s test VM (the iormesh session owns them). Any
  abort (Phases 1-4, a Phase 6 refusal through U3, a hung test kernel)
  ends with the Phase 12 check `f3 'doas -n vm list'` (record their state;
  a running one is recorded and reported, never touched), and the
  orchestrator or Claude then tells the iormesh session that f3 is free.
- **Operator key copy on every stop path (zq3-r31 fill review).** The
  copy `$D/operator/operator-signing-key` is placed after Paul's GO,
  before Phase 0b. **Every path that ends the attempt after that point
  ends with Phase 12 block 3**, run by the party that placed the copy: a
  Phase 0b STOP, every stop in Phases 1 and 1a, a failure in Phases 2 to
  7 (after U1, U2 or U3 and the window restore where those apply), a
  hung test kernel, and every stop in Phases 8 to 11 (at once, whatever
  waits for Paul). A normal run reaches it after Phase 12's checks. The
  abort instructions of each phase name the block; where one does not,
  this rule applies all the same. A later attempt on the orchestrator's
  word places a new copy by the same rules (standing approval, Phase 0).

## Run log template

`$E/RUN-LOG.md` (private) gets one line per phase or decision, with the UTC
time, as in zq3-r31. The lines new or changed for zq3-r40 are the run
decision (no GO), Phase 3's expected manifest, Phase 4 step 1a, the
guard budget (145: `T7alone`, "dropped by priority (145)"), T7 (z35,
045, the T7alone path, a cut run line), the tool timeouts (045) and the
long-line form (zq3-r39's D-1 and D-2); kept from zq3-r39: Phase 0
(625), the rehearsal (025), Phase 9 (525, 725), release evidence (225),
T9 and T10 (925), the guest log findings (z25), T9's errnos (u25) and
T11's basis (w25, 035):

```text
# ==== BEGIN Run-log-template block 1 (text: not a command, never run) ====
- <UTC> Session: every line in bash through the wrapper (session.sh + vars.env); zsh never used: yes|no.
- <UTC> N1: Rocky clock Europe/Sofia (timedatectl, R1): yes|no; stamp .. and dnf newest #.. (p1-upgrade.json, dnf_unchanged True|False); Phase 5 nightly-gate GO|STOP at ..Z; Phase 1 pod runtime (p1-pod-runtime.txt) unchanged: True|False; kernel facts unchanged: yes|no.
- <UTC> Phase 1 passed: ... fusefs.ko (id ..) and fdescfs.ko (id ..) loaded, no fuse/fdesc mount, inet 10.20.0.133 on vm-public, vars .., swap 0 used yes|no, Rocky PID 19070 running .. = default .. (741.35.1)
- <UTC> Run decision: no per-run GO (Paul's standing approval of 2026-12-13, AGENTS.md); this fill's review passed at ..Z (round .., verdict ..), recorded on zq3 at ..Z; answers that stand: (a) helper-refusal rule, (b) GO condition 3, (c) live family mode; (d) n/a (the r39 candidate 9cd7f951, reused from zq3-r39); 145 merged as 8eca67b0 before the run: yes|no; run-day update needed|not needed (dnf newest #..), its review ..Z: pass|..; run started at step 6 after the second Phase 0 at ..Z.
- <UTC> Phase 0 helper pins (0y4): fill-helper-pins.py check rc ..; requests rc .., pass true yes|no, three request names yes|no; p10-dryrun.py (625) rc .., pass .., lines .., findings none|.. (each time block 1 ran).
- <UTC> Rehearsal (025): p1-rehearsal verdict ..|stop (failed_checks ..); p3-rehearsal-lock rc=10 and pass yes|no; p3-rehearsal-pod preflight_pass .. (rh-selinux.json: 9p label .., virt_use_nfs ..); p3-rehearsal-hold ..; p3-rehearsal-snapshot ..; p4-rehearsal ..; p5ok select needed all six yes|no.
- <UTC> Phase 1a (D1-a): before: fusefs.ko id .. Refs .., fdescfs.ko id .. Refs .., no-fuse-fdesc-mounts yes|no; p1ok GO at both kldunload lines yes|no; kldunload fusefs rc ..; kldunload fdescfs rc ..; after: kldstat lists neither yes|no; p1ok GO at the p1a-unloaded grant yes|no; pass p1a-unloaded yes|no.
- <UTC> iormesh in Rocky (rocky-iormesh-check.sh): Phase 0 check (twice) and Phase 5 check: rc .., last line iormesh-check: clean yes|no, FINDING lines none|.., other-netns pids .., eBPF programs .. (all systemd's yes|no); window agreed with the iormesh session at ..Z (answer ..); told Rocky is back at ..Z.
- <UTC> Tick rate (fv4, 1y4; expected ok, 0.98 to 1.02): before-t1 rc .., source .., hz .., ratio .., verdict ..; kernel line TICK_ONESHOT=y HZ_PERIODIC=n NO_HZ_IDLE=y HIGH_RES_TIMERS=y HZ=250 yes|no; tick devices mode=1 hrtimer_interrupt on every CPU yes|no; after-t5 rc .. (run in T4's block|Phase 11 step 1c|unrun: ..), ratio .., verdict ..; join rc .., ratio .., verdict ..; any slow verdict or mode=0: finding R31-..
- <UTC> Workstation clock (1y4): tick-wall-before-t1 .. (pairs with tick-rate-before-t1.txt's t0_ns); tick-wall-after-t5-p10 ..|absent; tick-wall-after-t5-p11 ..|absent; the one paired with tick-rate-after-t5.txt's t0_ns: -p11 (step 1c ran its two lines)|-p10 (T4's block); difference of the paired wall times .. s; guest t0_ns difference .. s; they agree within a few seconds yes|no (no: finding, the guest's clock drifts).
- <UTC> Helper refusal inside the window (rules): none|helper .., kind wrong argument (corrected, rerun)|evidence mismatch (Phase 11)|third kind (whole output saved in ..; steps unrun ..; steps still run .. by the rule's table if Paul confirmed GO question (a), otherwise Phase 11 at once).
- <UTC> Step 8 (required, 2y4; pu4): check listed the mount yes|no (no: the runtime never mounted yes|no); unmount rc ..|skipped (not listed); recheck no-native-mount yes|no; pass p11-unmounted yes|no; restore dispatched once yes|no; restoration-summary mount_restored ..; any pneed STOP on a restore line: ..; any restore refusal message (3y4/4y4): none|.. (ends with nothing dispatched yes|no; action ..)
- <UTC> Operator key copy: placed by .. at ..Z (after the GO); removed by .. at ..Z (Phase 12 block 3: rm rc .., listing shows no key yes|no) after Phase 12's checks|on the stop path of Phase .. (Recovery, "Operator key copy on every stop path").
- <UTC> T2 (R29-4, ou4): msync rc ..; correlated yes|no; released yes|no; `blocked by QUERY timeout on DRAIN_WRITE` lines none|..; recalls left OPEN in DRAIN none|..
- <UTC> Observations (no gates): dt4 `; Received <used> of <limit> credits` on every charge-pressure line yes|no|no such line, highest used ..; bt4 ordinary-lane slots in those lines ..; bu4 `VIEW_WAIT busy retries exhausted` none|..; ct4 per case controller tickets/leases/reservations .. and processes ..; sv4 `host refused a FORGET with NoSpace` none|.. (finding); mv4/uv4/tv4 NoSpace or ENOSPC refusals none|..
- <UTC> lv4: fresh volume (p2-absent pass, Phase 7 status initialised) yes|no; T5 not run yes|no.
- <UTC> Phase 3: kernel install BLS .. for build ID 04b09fb2 (bzImage 067fae10); pod manifest PM=.. (expected f1f26bd3…, 83 entries, predicted from zq3-r39's 4591e6a2 with 045's workload, yes|no; if no: explained by dnf transaction #.., files ..); rehearsal SELinux verdict .. (expected unavailable, no seinfo); early-stop module block run yes (estop-f3-modules.txt: both listed)|not needed; pod build ..; observer stage probe a9854c20 (by4) yes|no
- <UTC> Phase 3 pod preflight (v35): rh-pod-preflight.json podman {w0, w1} ..; preflight_pass ..; container_removed ..; a refusal of w1's IPC/network join: .. (stop, no window).
- <UTC> Phase 4 step 1a process observer (daemon 597d6ad7, its second run on f3): PASS|FAIL for 597d6ad7 (uid/gid .., groups .., pid ..).
- <UTC> Transport (y15, R33-1): every dispatch exited|uncertain or errored: case/step ..; its transport.json (t-fail-transport.json, or the release/ or lifecycle-STEP/ folder's): outcome .., returncode .., signal .., ssh_error_exit .., killed_by_controller .., seconds_dispatch_to_end .., seconds_silent_before_end .., stderr_last_line .., last_progress ..; keepalive 10 x 6 as recorded yes|no; stdout.log not read for it: yes.
- <UTC> Release evidence (225) per case (t1..t4): pre-release OBSERVE seq .., post-release seq ..; clock before: guest−f3 offset .. ms (±.. ms), after: .. ms; m0 Holds pre .. → post .. (Count, Op/No, LastMs); release released|FAILED. At a failure: last_failure syscall .., role .., record_consumed .., payload_index .., errno .., wall_ns ..; LOOKUP/GETATTR of the failed call in Recent: none (kernel-local exit, candidate 1 or 2)|claim no .. (candidate 3); Holds.LastMs at wall_ns yes|no; dmesg cut lines ..|no guest line; not retried: yes; no kretprobe (no KPROBE_EVENTS): yes; PM-1 kernel line: not in this run (known gap).
- <UTC> Live family mode (tx4): Phase 0 runtime-config LiveFamilies 92 true|..; watcher refusals none|.. (a refused sign-enroll: legacy or another bound, run stopped); Phase 8 proposal Bounds.LiveFamilies 92 true|.., signed enrollment 92 true|..; after the run, from read-only copies of the view ledger (`runtime/owner/controller/viewcontrol-v1.db`) in each case's owner snapshots and in f3-evidence.tar (never in the window; internal/runtimeprep/README.md, "Live mode in the lab"): Families rows per session at each checkpoint, highest m0 .. m1 .. (at most 93 each), distinct families seen across checkpoints m0 .. m1 .., created above rows present (a sweep dropped rows) yes|no|not determinable (family keys are digests and a passing run has one ledger checkpoint, f3-evidence.tar; with one checkpoint write "not determinable from one checkpoint", never "no sweep"); provider Exited markers per session m0 .. m1 ..; failure paths: a transport cell of class NO_SPACE (ErrFamilyBound) none|.., an exit read answered Unavailable/Permission/Stale none|.., a PROCESS_EXIT left PENDING none|.., LedgerBytes NoSpace none|.. (each a finding).
- <UTC> Probe retries (by4, cy4): p9-probe-retries.txt probe_retries .., last_probe_retry ..; p11-probe-retries.txt highest probe_retries .. (in ..), fenced true in any OBSERVE none|..; p11-guest-probe.classes none|.. (class and count; a :RETRY class is the retry's own failure); guest.py terminal line after a failed close (by4) seen|not needed.
- <UTC> Phase 8: launch ..Z (journal launch intent); exporter 4be8a0b9 (fifth run, br4): exporter.stderr empty|..; mount-0 ok|.., mount-1 ok|.., hfs_fdattr once right after cache=mmap on both rows yes|no; transport fence (p8-fence.json / runtime.stderr): none|Site .. Cells .. Class .. Error ..; READY .. s after launch; usable ok|failed: first .., baseline .., final .., claims .., observe_sequence_last L=..; usable_note: none|..; guest block / worker-stopped / ETIMEDOUT lines (with errno and exporter ERROR n): none|..
- <UTC> Phase 8 block 2a: driver started in the background at ..Z; ready-wait rc .. at ..Z (p8-ready-seen.txt); summary-wait rc ..; outcome ..; no task notification waited for: yes|no (R22-2 check).
- <UTC> Waits: every wait (N1 earliest GO, READY/summary, guard-gone, child-gone, rockywait) a bounded foreground loop; no Monitor, timer or notification wakeup armed: yes|no (R23-2 check).
- <UTC> Phase 8 after READY: B=.., U=.., L=.., PM=.. (appended to vars.env); minutes since READY ..
- <UTC> Guard budget: launch ..Z, guard end ..Z; intent.json "max_seconds": 3600 yes|.. (725); Phase 9 gbudget GO|STOP (late_after_ready ..); per step: T1 .., T2 .., T3 .., T4 .., T7early GO|STOP then T7alone (then T7alone GO|STOP then T6late|STOP then phase11)|STOP then T6late (T7 unrun)|STOP then T9 (T7 and T6 unrun)|STOP then phase11, T7run .., T6 after T7: t7_pass True|.. (T6 unrun)|T7 never started, T6late GO|STOP then phase11|STOP then T9 (T6 unrun), T9 ..|STOP after T7 and T6: T9-T11 dropped by priority (145), T10 .., T8 ..|n/a (FENCED); any STOP: steps unrun (guard budget) ..
- <UTC> Phase 9: OBSERVE sequence L+1=.. pass|fail; claims Open per provider ..; mountinfo count ..; Enforcing ..; `LSM: Security Framework initializing` present yes|no (R31-4 pattern); no-hfs-block ..; obs-timing.tsv lines .. (3 ssh-noop + 1 observe); 525: ls -Zd $G/m0 label ..; virt_use_nfs on|off (pass p9-virt-use-nfs yes|no; off: stopped before T1).
- <UTC> 984 timing: ssh-noop median .. s; OBSERVE net median .. s, max .. s over .. samples (after T4: ..); net_max_below_984_bound true|false.
- <UTC> o84 contention: slow OBSERVEs or long-open claims none|..
- <UTC> Phase 1 stops: phase1 rc .. (dnf_unchanged ..), gate GO|STOP rc .., memgate p1 mem-ok (reading .., sum margin .. pages)|..; p1begin attempt ID ..; p1ok GO at all three of Phase 1a's p1ok lines (both kldunloads and the p1a-unloaded grant) yes|no; p4ok refusals none|..; memgate p4 1 mem-ok (margin ..)|..
- <UTC> retainwait per case: credentials ready|.. (retries .., RT=.., applied first .. -> last .., moved during wait yes|no), sync .., metadata .., namespace ..; caseok refusals none|..; seqinit start ..; obs-seq.log gaps none|..; *.failed OBSERVEs none|..
- <UTC> Phase 4 unsupported-before: stage name ..; error null yes|no, exit 0 yes|no; size .., native-unsupported-test PASS|STOP|none, rc ..
- <UTC> Phase 5: drain_recommended True (drained once)|False (not needed); step 1c re-estimate (p5-estimate-2.json): active_based margin .., short_of_bar True|False, p0b-cycled|p0b-skipped (recorded only), decision go on (GO condition 3, Paul's advance GO answer (b) for zq3-r40: a short re-estimate stops nothing on either path, shortfall .. bytes)|stop before select (True without (b), or no True or False printed)|no drain, no re-estimate; Checklist A pass|fail (..), repeated pass|fail; select output ..; Checklist B pass|fail (..); repeats after a pause ..; B failure steps ..|none.
- <UTC> T9 ARM status ARMED|REFUSED|unclear; CALL run|not run.
- <UTC> Passes (lq4): every pgrant printed pass NAME yes|no (STOP lines: ..); every pneed/p5ok refusal: line .., pass ..; once-select/once-stop-rocky used once yes|no.
- <UTC> T6 (9r4): first run printed rc=..|T6 UNCERTAIN|T6 NOT STARTED|nothing; t6-lock.check ..; verdict pass|fail (error ..)|uncertain; T9-T11 and T8 unrun because of it yes|no. T8 probe: rc=.., error .., checks_not_run ..
- <UTC> et4 (kt4): `charge still failed after the retry` lines none|.. (finding); `claim window full` lines none|.. (finding); DESCRIPTION_RELEASE/FORGET/process-exit failure block lines none|..; per case unretired claims m0 ../m1 .. (window 52), processes m0 ../m1 .. (MaxClaims 128).
- <UTC> Phase 11 archives (br4): f3-evidence rc .. complete|incomplete-renamed (problems ..), retry -2 rc .. complete|incomplete|not needed; f3-window-evidence the same.
- <UTC> Phase 5 estimate: active_based margin .. (negative: drained, then Phase 6 decides); Phase 6 margin .. or U3 ..
- <UTC> basewait per case: credentials ready|.. (retries .., BL=..), sync .., metadata .., namespace ..
- <UTC> correlator (2q4): per case accepted|refused ..; recalls_completed m0 .., m1 ..; fences baseline -> retained ..; any recall OPEN at a retained OBSERVE none|..
- <UTC> 3q4/5q4: `view reinstalled since the capture` lines .., `view left LIVE since the capture` lines ..; EXPECTED_TARGET recalls none|.. each R27-2 (after one of those lines)|ALL expected (step ..)|DOMAIN finding; CALL_CONFLICT recalls none|.. each peer conflict (qualifying line .., source ..)|finding; p11-guest-tmpfiles.txt runs at guest .. s|none (ar4)
- <UTC> T1..T4: sequences (L+2 .. L+5) .. (L+14 .. L+17) as expected|differences ..; syscall_batch_success ..
- <UTC> admission steps (p10-admission.py): credentials .. ms (largest gap .. at ..), sync .., metadata .., namespace ..; deadline_hit none|..; etimedout none|..; dispatch error/uncertain none|..
- <UTC> z94 check: recalls during each case's admission (fence/domain-sequence steps between baseline and retained OBSERVE, owner snapshots): credentials ..|none, sync .., metadata .., namespace ..; open-root gap ..
- <UTC> 1h4/4h4/vf4/2f4/ie4/re4 check: guest log lines (local retirement mutex busy / BLOCKED re-check / advance adopted / advance released unadopted -EXDEV / not-yet-current grant waited for the fence and re-queried / passed grant released / view moved / acquiring again / host BLOCKED / released-and-retried acquire / retirement re-send / retry exhausted / re-issued GETATTR or LOOKUP / any WARNING or BUG) none|..; ENOSPC, EAGAIN, ESTALE, EKEYREJECTED, ETIMEDOUT or EOPNOTSUPP from a probe syscall none|.. (failing syscall named by guest.py: ..); T1 m0 and m1 root-admitted yes|no; T1 fchown passed yes|no (R18-1 check); T4 link(2) passed yes|no (vf4 d_drop check); T1 access child below the 0700 root passed yes|no (R20-1/sj4 check); T1 create/fchmod of group-tail passed yes|no and guest `blocked by … (-28)` lines none|.. (R21-1/6m4 check); guest `blocked by uncertain control result on VIEW_RETIRE` lines none|.. (R22-1/km4 check); `retired under charge pressure` lines none|.. (per line: session, own retire errno and freed .., others freed .., lane .. used .. of .. bytes, .. of .. slots, outcome retrying|a concurrent round freed requests (9n4, expected)|nothing freed (finding)); T1 1024-group access child read group-tail yes|no, child syscall/errno on failure .. (R23-1/9n4 check); gn4: per round line view retire errno ..; `charge still failed after the retry` lines none|.. (lane, usage; finding); view controller Leases/Tickets at the T1 baseline .. and after T1 (or at the failure OBSERVE) .. (R24-1/gn4 check); hp4: control-lane `view retire -11` followed by `charge still failed after the retry` in T1 none|.. (R25-1 again, finding); `view retire` errno other than 0 or -11 none|.. (finding, with its round line); T3 hfs_fdattr peer rename: stat(old name) ENOENT and fstat same file yes|no (s64)
- <UTC> ce4 recalls (recalls.py): after T1 total .., advances .. (3h4), self_admissions .. (vj4), by_trigger .. (scopes ALL ../DOMAIN ..; longest phase .. us, longest ACK wait .. us); Phase 11 total .., advances ..; history_found true|false.
- <UTC> iormesh VMs (iom1-3, any k3s test VM): all Stopped at Phase 1 yes|no, Phase 5 step 1 yes|no, Phase 12 yes|no (never started or stopped by the run); iormesh session told at ..Z.
- <UTC> Phase 0b: pre p0b-pre.json pass ..|STOP (swap .. KiB, available .. bytes, needed ..); skip (devices .., used 0) yes|no; cycle rc .. (p0b-swap.rc) or skipped; post Used 0 yes|no; passes p0b-pre, p0b-skip or p0b-swap-rc, p0b-post granted yes|no.
- <UTC> swap (after Phase 0b's skip or cycle): Phase 1 .. KiB used (must be 0, else stop and ask Paul), Phase 5 .. KiB, Phase 6 .. KiB (must be 0 to launch).
- <UTC> Case failure (if any): CASE=.., failing syscall (yf4 name) .. errno ..; fresh OBSERVE sequence N=.. (nextseq) status ..; ENOSPC/EOPNOTSUPP/EAGAIN/ESTALE/EKEYREJECTED/ETIMEDOUT none|..; guest WARNING/BUG lines none|..; block 2b: owner-after rc .., complete|truncated-renamed; retry -2 none|rc .. complete|truncated-renamed (R25-2: every truncated file renamed .partial yes|n/a)
- <UTC> READDIR check (T1 inventory listdir and every later READDIR): passed|failed ..; guest `malformed READDIR page` line none|.. (R26-1 again); host-refused READDIR (a terminal READDIR claim with code IO, the guest's listdir failing at once, Open back to 0) none|.. (finding); m0/m1 last claim number/opcode/status ..
- <UTC> Tool timeouts used: $CTL lines >= 300 s, T6 lock probe exactly 460 s, T8 lock probe >= 300 s, T7 pod_fixture run 570-750 s, Phase 1 dispatch leg >= 900 s, Phase 3 hold >= 600 s, pods wait >= 600 s, w35 wait >= 180 s: yes|no; lines run in the nohup form (rules): none|.. (names, poll counts).
- <UTC> oc4 guest lines: errnos seen (-112 EHOSTDOWN / -116 ESTALE / -71 EPROTO) ..; exporter ERROR n in block/worker lines ..; transport_failed signs ((-112), exporter ERROR 5 or ETIMEDOUT after 30 s) none|..
- <UTC> ETIMEDOUT scan (p11-etimedout-scan.jsonl, releases and T6-T11): none|..; R11-1 check: no early-DRAINED STALE / worker-stopped line|..; z94 recalls visible as open-root gaps: ..; R10-2/1a4 check: T8 unmount rc .. seconds .., new block/worker-stopped/timed-out lines none|..
- <UTC> Transport fence record (p11-fence.json, Phase 11 step 1a): fenced false|true: Site .., Cells .., Class .., Error .., Time ..; runtime.stderr line ..; transport.db row ..; restore refusal (if a restart followed) ..
- <UTC> T5 unrun (deferred, re-plan pending).
- <UTC> T7: gbudget T7early GO|STOP then T7alone (gbudget T7alone GO|STOP then ..)|STOP then T6late|STOP then phase11; pod_fixture run t7_pass .. (exit ..; z35: an unreadable audit log after the mark gives t7_pass false, exit 1)|run line cut (T7-cut wait: t7-fixture-ended yes|no)|refused at check_runtime (N1 drift)|failed on cgroup BPF device rules (a25: crun/systemd error .., a T7 finding, not a stop)|unrun (yielded to T9)|..
- <UTC> T7 sit0 (v35, t7-sit.json): IPV6_SIT ..; accepted_links ..; failures ..
- <UTC> T9 precondition (zq3-r40): (a) t9-pods-1.txt running=.. conmon=..; wait line run no|yes (t9-pods-met yes|no, checks ..); (b) p10-t9-quiesced.py rc .. quiesced ..; counts Leases .., Reservations .., Recall .., Matches ..; pre-ARM lease rows (x35, t9-pre-arm-leases.json) ..; T9 armed yes|no (T9, T10, T11 unrun: precondition (a)|(b) not met).
- <UTC> T9 re-read wait (w35, t9-reread-wait.txt): call_end ..Z, reread_start ..Z, waited_s ..; m1 re-read errno ..|none; an OPEN ALL-scope recall over 60 s or m1 ETIMEDOUT: no|yes (finding).
- <UTC> T9 pre-arm L+18, ARM L+19, post-CALL L+20; classification ..; post-CALL counts (925): Leases .., Reservations .., Tickets .., Recall .., Matches ..; m0 Open .., Pending .., Holds ..
- <UTC> T9 errnos (u25): mkdir in m0 errno ..; m0 re-read errno ..; armed_domain_blocked ..; errno_findings []|.. (non-empty: finding).
- <UTC> T11 (w25, 035): t11-guest-blocks.txt lines .. (m1 lines ..); k04_refusal_observed ..; k04_basis host-exchange|data-probe|null; host_exchange.operation ..; probe.validity ..; recorded as "K04 (host-exchange, weaker)"|"K04 observed (data-probe)"|T11 not observed; p11-guest-dmesg.txt starts at [    0.000000] and non-empty yes|no (no: T11's no-hfs-block unproven).
- <UTC> Guest log findings (z25), per block grep (Phase 9, t-fail, T8 before/after, Phase 11 before/after): eagain-exit lines none|.. (each: session .., op .., site .., number .., step ..; a finding); did-not-settle / registration-timed-out lines none|..; a guest EAGAIN without an eagain-exit line yes (finding: audit missed an exit)|no|n/a.
- <UTC> The reused candidate (daemon 597d6ad7, second lab run; the r38 kernel): Phase 3 install of 04b09fb2 ok|..; Phase 4 step 1a daemon 597d6ad7 PASS|..; Phase 8 boot and READY ..; Phase 9 uname 6.1.190-hfs-xz3 ..; usable ..; any failure here recorded as a finding against the daemon.
- <UTC> T10 post-quiesce L+21, RESTART L+22; status ..|refused (counts Leases .., Reservations .., Recall .., Fenced ..; lease rows (x35, t10-post-quiesce-leases.json) ..); RST line printed RST=none: yes|no (D-5); t10-view-wait.txt: VIEW_WAIT stop line for m0 8bb5c73c yes (expected PM-7 outcome)|no-hfs-block, no such line (finding)|other .. (finding).
- <UTC> Phase 11 step 2 (R13-1 check): umount m0 rc .. seconds .., umount m1 rc .. seconds ..; mountinfo after ..; poweroff to child-gone .. s (step 6 line as written, pattern [h]fs-zq3-r40).
- <UTC> Phase 12: start-rocky ..; rockywait: rocky-ssh-up try .. at ..Z (in the session shell); vm-bhyve runs ..; relabel none|..
# ==== END Run-log-template block 1 ====
```

**zq3-r15 review round 1 (2026-11-19), kept:** tool-timeout comments on every $CTL, lock-probe (>= 300 s) and T7 pod run (>= 420 s) line; the D1 module state (zq3-r40: both modules loaded at the 2026-12-16 18:09Z facts, fdescfs id 33 and fusefs id 34, loaded by zq3-r39's Phase 4 and left loaded); the facts time in EET.

**zq3-r16 review round 1 (2026-11-20), kept:** the zq3-r14 note's boot ID (`b4d9ee31`), the git-diff scope wording, a tool-timeout comment on `$CTL status`.

**zq3-r17 review round 1 (2026-11-20), kept:** the zq3-r5 execution notes' literal key-deletion line and restore-summary paths name the current run ID (zq3-r40), and so does the wait-helper note.

**zq3-r18 review round 1 (2026-11-21), kept:** the case-failure block takes one fresh OBSERVE while the runtime still serves (now in the yf4 direct form, see the zq3-r18 run notes); `recalls.py` picks the history with the largest `total`; iom handling on every stop path (now: check that iom1-3 are still Stopped, never start them).

**zq3-r19 review round 1 (2026-11-21), kept:** the case-failure OBSERVE takes its sequence from a separate persisted `N` line (since zq3-r28 `N=$(nextseq)`, never edited); the T1 `recalls.py` line runs only after a passed T1; (Phase 0b never stops or starts an iom VM: its pre-check needs them all Stopped).

**zq3-r20 review round 1 (2026-11-22), kept:** the Phase 4 F1 recheck diffs against the current facts file, and the Phase 5 memory pre-estimate reads the current Rocky PID.

**zq3-r21 review:** none before its run.

**zq3-r22 review:** none before its run.

**zq3-r23 review round 1 (2026-11-26), kept:** the complete no-drift dnf
refresh steps (refill n1-gate.py, its hpin in session.sh and session.sh's
pin in the Phase 0 list and pins.json; header), and the README's
prep-versus-candidate diff wording.

**zq3-r24 review round 1 (2026-11-27):** PASS, nothing to keep.

**zq3-r25 review round 1 (2026-11-27), kept:** the run-day N1 wording
(the gate refuses a Phase 5 start sooner than 35 minutes after the nightly
dnf run; do not start Phase 2 before then either; the old "Phase 2 no
earlier than 35 minutes after it (the N1 gate refuses sooner)"
overstated what the gate checks), and every `view retire` errno other
than 0 or -11 a finding, recorded with its round line.

**zq3-r26 review round 1 (2026-11-28), kept:** the R25-2 owner-snapshot
check and retry as a BEGIN/END block (Phase 10 block 2b), so the dry run
exercises it, with a truncated retry renamed `.partial` too.

**zq3-r27 review:** no review result is recorded in its sheet.

**zq3-r28 review round 1 (2026-11-29):** executable dnf and memory stops
(`phase1`/`gate`, `memgate`, `p1ok`), `retainwait` and `$RT`, bounded
OBSERVEs with durable sequences, known recall outcomes only, the T1-T4
budget from enforced limits, the negative Phase 5 estimate stated, and
the GO limits.

**zq3-r28 review round 2 (2026-11-29):** blocked on four findings, all
the same fault: a failed check stopped its own line but not later
ones. Fixed with passes that later lines check (`p1ok`, `p4ok`,
`caseok`) and an OBSERVE log that is created only once. Round 3 passed
these four fixes.

**zq3-r28 review round 3:** blocked on three wrong instructions (the
failed-`select` rule, T9's ARM and CALL rules, and the run-day order).
Text, Checklists A and B and one ARM check changed; no helper, limit,
tool, fact or plan did.

**After round 3 (approved by the orchestrator):** one read-only f3
command and its local check for `unsupported-before` (Phase 4 block 3).
**Review round 4 (2026-11-30):** PASS at a0c911f, covering round 3's changes
and this one (zq3-r28).

**zq3-r29 fill reviews (2026-12-05 and 2026-12-06), kept:** Phase 0b with
its pre-check, skip, once marker and post-check; `p0b-swap.py done` in
`p1ok`; the executable dnf stop; au4's memory rule; `evpick`; the
`p4-libs` pass (R29-1); `sh/p0b-cycle.sh` on stdin (R29-2); the two-key
`authorized_keys` pin (R29-3).

**zq3-r30 fill reviews (2026-12-11), kept:** the read-only iormesh check
before the GO and before `select` (now the repository's
`rocky-iormesh-check.sh`), the tick-rate lines as advisory lines with
their own budget seconds, Phase 1a's pass from a recorded `kldstat`, and
the Phase 0b cycle as the expected path when swap is in use. Corrected
from that review's leftovers: the run-log template follows this sheet's
Phase 1a, the helper count is checked by `fill-helper-pins.py check`, and
`retainwait CASE` no longer carries a run number.

**zq3-r31 fill review (2026-12-11), kept:** passed with conditions and
run-day items. Paul's GO followed on 2026-12-11 21:19 UTC: the
helper-refusal rule confirmed; GO condition 3 confirmed and extended to
the swap-skip path; a fresh reviewer for the run-day update; the
candidate as built. **Run-day update (zq3-r31's run-day sheet), from that review:**
GO condition 3 applies after either Phase 0b path (Phase 5 step 1c,
Checklist A, the header and the run-log line), and both proposals are
marked confirmed, their fallback text dropped; Phase 1a's grant line is
behind `p1ok &&` again, as in zq3-r30; Phase 12 block 3 is named on
every stop path after the key copy (each phase's abort text and a rule
in Recovery); the clock lines of T4's block and Phase 11 step 1c write
their own files (`tick-wall-after-t5-p10.txt`, `-p11.txt`), Phase 8
checks six absent names, and the run-log template says which clock
reading pairs with which guest sample; the run-log line for Phase 1a's
`p1ok` lines names all three. **The run-day update's own review:**
passed before zq3-r31's run (OK FOR THE RUN, no blocker; Paul's answer
(c)).

**zq3-r32 fill review (2026-12-12), kept:** GO-READY after two review
rounds (round 1: r32 paths in the execution notes, ids 26/27, the facts
date, the GO fallbacks, the sweep claim, README counts). zq3-r32 did not
run: dnf #79 split the kernel on 2026-12-13, Rocky was rebooted with
Paul's approval, and the zq3-r33 fill replaced it.

**zq3-r33 fill review (2026-12-13), kept:** GO-READY in round 1, no
blocker. Its non-blocking items are fixed here: the zq3-r5 execution
note's key-deletion line and restore-summary paths named zq3-r32 (they
name the current run ID now), and some comments carried `r32` origin labels (now
"since the zq3-r32 fill"; the watcher's "built for zq3-r32" is gone);
the n1-gate's 21:25:00Z stays inclusive. zq3-r33 then ran: T1 passed, T2
ended uncertain (R33-1).

**zq3-r34 fill review (2026-12-13/14), kept:** round 1 BLOCKED on B1
(the run-day refresh: `runday-diff.py`'s bare stamp line and AM clock
line, and step 4's entry condition and its `make-session34.py`
argument), round 2 GO-READY. This fill keeps the fixed `runday-diff.py`
rules (the bare stamp date line is `expected`, the clock pattern is
`(AM |PM )?`) and N3's wording; N1's `session.sh` header is written whole
by `make-session35.py`. zq3-r34 then ran: T1 passed, T2's release failed
(R34-1).

**zq3-r35 fill review (2026-12-14), kept:** a full review (fresh
reviewer, Fable 5.2 at effort medium; z15 and 125 do not apply, PM-9):
GO after B1 (the abort-path key removal and the restore summary named
zq3-r34, fixed in 0d6b09c5; `REVIEW-zq3-r35-fill.md`). The 2026-12-15
refresh (dnf #80 kernel split, Rocky reboot) had its own review.

**zq3-r36 fill review (2026-12-15), kept:** GO after B1 (three lines in
the zq3-r5 execution notes named zq3-r35's tree, R30-1 class; this fill's
`make-sheet37.py` substitutes the run's own observer and window paths in
the execution notes too) and B2 (two false statements), delta PASS; its
run-day items R1-R8 are carried in this sheet
(`REVIEW-zq3-r36-fill.md`). zq3-r36 then ran the matrix but T7 (R36-1).

**zq3-r38 fill review (2026-12-16), kept:** GO after B1 (T9's `jq` read
`armed_domain_blocked` at the top level; it is under `effect_seen`,
fixed), round 2 GO-READY (`REVIEW-zq3-r38-fill.md`). Its RUN-DAY items
and N1, N4, N5 and N9 are carried in "Run-day items from the zq3-r39 and
zq3-r38 fill reviews"; N2 (`guest.py` is in neither stage tarball) and N3 (the README
tools table) are fixed in this fill's text and README; N6 (stale carried
prose) was corrected where this fill touched it; N7: the text checks run
on `run-sheet.md` (`R1_SHEET=run-sheet.md`); N8: the grep accounting
covers the private fill too (README). zq3-r38 then ran T1-T4 and T8 to a
pass; T7 failed (R38-1, R38-2), T9 was `inconsistent` (R38-3), and its
run log recorded five operator deviations (D-1 to D-5), which the
zq3-r39 sheet fixed where the sheet caused them.

**zq3-r39 fill review (2026-12-16), kept:** GO after B1 (a README-only
fix: the open risk R3 named the cgroup/BPF setup), round 2 GO-READY
(`REVIEW-zq3-r39-fill.md`). Its RUN-DAY items 1 to 9 are carried in
"Run-day items from the zq3-r39 and zq3-r38 fill reviews", items 2, 3
and 5 also in the lines' own text; N1 (the other-netns PID in the
iormesh prose) is fixed with this fill's facts (766; 772 at the zq3-r39
fill's); N2 to N5 stand as recorded (no line changed by them). zq3-r39
then ran T1-T4, T8, T9, T10 and T11 (weaker); T7 failed on its audit
bound (R39-1, fixed by z35) and T6 was unrun; its run log recorded
operator deviations D-1 to D-3 (and D-5, read-only lines after the run),
which this sheet answers with the `nohup` form in the rules and the
RESTART status comment.
