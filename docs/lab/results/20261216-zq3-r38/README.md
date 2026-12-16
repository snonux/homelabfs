# zq3-r38: the new r38 kernel and daemon reached READY; T1-T4 passed and were released, T7 ran for the first time and failed, T9 came out `inconsistent` (m1 timed out behind an open ALL-scope recall), T10/T11 unrun; Rocky was restored (2026-12-16)

Run sheet: [filled plan](../20261216-zq3-r38-filled-plan/run-sheet.md)
(pin commit `dcbeb0c8`, the **new r38 candidate `8a8770b9…`**: guest
kernel `6.1.190-hfs-xz3` build ID `04b09fb2…`, daemon `8c936d1e…`, both
never run on the lab before this run; exporter `4be8a0b9…` unchanged;
Fable 5.2 review at effort medium: round 1 GO after B1, round 2 GO-READY
([review](../20261216-zq3-r38-filled-plan/REVIEW-zq3-r38-fill.md));
merged on `main` `55a5aa1c`). Live family mode (`LiveFamilies` 92).
Earlier run: [zq3-r37](../20261215-zq3-r37/README.md).

Times are UTC. **Only this README is published.** Everything else stays
private on the workstation (see [Private evidence](#private-evidence)).

**zq3 is not complete.** T5 `mapped-pressure` is still deferred (re-plan
pending). No correlator record is acceptance.

## High-water mark and stop classification

- **The zq3 high-water mark did not move: it stays T1-T4, T6, T8-T10**
  (r36, after w25's T11 correction). This run passed and released T1-T4
  again and passed T8 again, but it added no new test: T7 failed, T6 was
  unrun after it, T9 did not reach its expected classification, and T10
  and T11 were unrun.
- **This run, in short:** Phases 0-9 passed. The new kernel booted
  Enforcing with both 9p mounts, and the new daemon passed step 1a,
  READY (about 34 s after the launch) and `usable`. **T1, T2, T3 and T4
  passed and were released** (`syscall_batch_success` True). **R37-1 did
  not recur:** T1 passed in 202 s with no guest `EAGAIN`. **T7 ran for the
  first time and failed** in about 6 s. w1's `podman run` was refused
  with "joining IPC of container … is not allowed: non-shareable IPC"
  (R38-1), and w0's network namespace had a `sit0` link (R38-2). **T6
  was unrun** (the T6-after-T7 check printed `False`). **T9 ran:** m0 was
  blocked as designed (`armed_domain_blocked` true, `EACCES`). But m1's
  re-read timed out (`ETIMEDOUT` on `lstat` and listing), so the
  classification was `inconsistent` and `errno_findings` was non-empty
  (R38-3). **T10 was unrun:** `correlate.py` refused RESTART because the
  post-quiesce OBSERVE showed `Leases` 2 and `Recall` true. **T11 was
  unrun** (no FENCED T10). **T8 passed:** m1's normal unmount took 31 s
  with rc 0, and the lock probe gave the exact refusal, rc 10.
- **eagain-exit:** not one `eagain-exit` line in any capture. The full
  Phase 11 dmesg (484 lines, starting at `[    0.000000]`, so the ring did
  not wrap) has none. The guest's whole boot is therefore clean of that
  line. No `-internal` site printed either.
- **Stop classification:** the matrix was not stopped early; every block
  ran to its own written end. The two failures have different kinds:
  - **T7 (R38-1): a harness defect** in `pod_fixture.py`. w1 joins
    w0's IPC namespace, but w0 is started without a shareable IPC mode.
    This is shown by podman's own error. R38-2 (`sit0`) is a
    candidate-config or fixture-expectation question.
  - **T9/T10 (R38-3): probably a product defect**, in recall
    coordination when one session is blocked. This is an inference: an
    ALL-scope `EXPECTED_TARGET/VIEW_ACQUIRE` recall requested by m1 at
    08:37:42Z stayed OPEN with 1 ACK, because the blocked m0 cannot ACK.
    m1's re-read and quiesce then timed out, and the open recall kept
    `Recall` true, which refused T10's RESTART. m0's `Leases` 2 alone
    is the expected PM-7 outcome (m0's VIEW_WAIT line is present).

## Authority and GO conditions

- **Paul's standing approval (2026-12-13):** no per-run GO. These answers
  stand; how each was met:
  - (a) the helper-refusal rule. It was not needed: no pinned helper
    refused inside the window (`p10-requests.py` wrote all three
    requests);
  - (b) a short Phase 5 re-estimate does not stop the run; Phase 6 is the
    hard gate. It was not needed: after the one drain the re-estimate was
    +470,969,416 B, `short_of_bar` False (path `p0b-skipped`). Phase 6
    passed by +421,277,384 B;
  - (c) live family mode, `LiveFamilies` 92. The runtime config
    (Phase 0), the proposal and the signed enrollment (Phase 8) all
    printed `true` with `rc=0`;
  - (d) the new candidate `8a8770b9…` with tools pinned at `dcbeb0c8`.
    Each first-time step passed: Phase 3 installed the kernel entry
    `b26c0ac5…-6.1.190-hfs-xz3`, with stock still the default. Phase 4
    step 1a qualified daemon `8c936d1e…`: `p4-observer.py` pass, sha256
    `8c936d1e549489dfeac92572daf7117625b101b7630386d80a969bab1a4f5be2`.
    Phase 8 was the first boot: READY and `usable`. Phase 9 showed
    `6.1.190-hfs-xz3`, Enforcing and exactly two 9p mounts. origin/main
    was `55a5aa1c`, with no diff;
  - (e) the fill review: Fable 5.2 at effort medium, round 1 GO after B1,
    round 2 GO-READY. Only that reviewed fill ran. Its RUN-DAY items are
    answered below.
- **The orchestrator's run-day comparison:** at 07:54Z, rc 0, 0 CHECK
  lines, 0 verdict differences. It was not reused as a Phase 1 record.
- **Run-day order:** Phase 0 again (07:56-07:57Z); Phase 0b's skip
  (swap 0, behind its own `p1begin`); then a new Phase 1 (`p1begin`
  first, 07:58:10Z) with no difference; then Phase 1a at once (08:04Z).
  No earlier pass, reading, window plan or boot entry was reused.
- **Checklists:** Checklist A (repeated as block 5 right before
  `select`) and Checklist B passed every item. Each result is in the run
  log. There was no pause, so nothing was repeated under a new name.
- **After a Phase 5 failure line:** none ran (block 8 was not needed).
- **No improvised recovery:** there was no extra Rocky reboot, no memory
  freed beyond the one reviewed drain, and no limit lowered. Recovery
  paths U1 and U3 were not needed.
- **Fill review RUN-DAY items:**
  - eagain-exit: none anywhere (above); the lines are listed in
    [Findings](#every-eagain-exit-line).
  - `no-hfs-block` false-clean check: the Phase 11 step 4b dmesg is
    non-empty (484 lines) and starts at `[    0.000000] Linux version
    6.1.190-hfs-xz3`, so the "clean" readings stand.
  - T7 (block 8): the tool waited up to 580 s (bounded poll; the line
    returned after about 6 s). The T6-after-T7 check printed exactly
    `False`, so T6 was unrun. Containers and `$G/pod` were preserved and
    nothing was killed. Phase 11's normal m0 unmount was not busy (rc 0
    in 1 s). D3: the podman stderr was read read-only after Phase 12 (R38-1).
    D4 did not apply. D5 did not apply: the run line ended by itself
    about 18 s before T9's ARM. Its workloads have their own 240 s
    deadline, and whether a preserved w0 was still running during T9 is
    unknown.
  - T9: the jq line was read (R38-3). `armed_domain_blocked` true;
    `errno_findings` non-empty: a finding, not waived.
  - T11: unrun (T10 not FENCED), so there is no K04 wording to apply.
  - Failure timing: taken only from token-safe tools (`p10-admission.py`
    and the controller's step records). No `ctrl-run/*/stdout.log` was
    opened by hand.
  - Rocky: one normal stop and one normal start. After the run,
    `check --expect stock` was ok and the grub default is 741.35.1.
    Nothing was written to Rocky's `/home`.
- **N1 nightly gate:** GO at 08:04Z (Phase 1), 08:14Z (Phase 5 step 0),
  and 08:15Z (Checklist A and Checklist B). The last GO before
  `stop-rocky` (08:15:22Z) was well before the 21:25:00Z limit. dnf #81
  (2026-12-16 00:55) was the newest transaction, the stamp read
  2026-12-16, and `dnf_unchanged` was true.
- **Time limits:** the last new step (T8) started at 08:40:12Z, against
  the 22:15Z limit. The guest powered off at 08:42:41Z, against 22:35Z
  and 22:45Z. The guard budget gave GO for every step it was asked about.
- **Laptop:** the `homelabfs-zq3-r38` inhibitor was listed before Phase
  4 (08:12Z), before `select` (08:15Z) and before `stop-rocky`
  (08:15:22Z).
- **iormesh:** no session was reachable (recorded). The read-only Rocky
  check was clean at Phase 0 (07:57:28Z) and at Checklist A (08:14:59Z):
  144 and 143 processes, 12 eBPF programs, all systemd's. iom1-3 were
  Stopped throughout and never touched.
- **SSH:** `SSH_AUTH_SOCK` was exported in every host line through the
  wrapper. `ssh-add -l` listed two keys before the first host line. No
  `Permission denied (publickey)` and no pre-kex `Connection closed`
  occurred. Rocky's first try after the restart timed out during the
  banner exchange while it booted; `rockywait` retried by design.
- **Operator key:** used only by `sign_watch.py` (two signatures, both
  `"watcher": "signed"`, exit 0). It was never read, printed, copied,
  moved or committed. **It was removed at 08:43:45Z** (Phase 12 block 3,
  rm rc 0). `$D/operator` is empty.

## Timeline

| UTC | Event |
|---|---|
| 07:54 | the orchestrator's run-day comparison: rc 0 |
| 07:56:33-07:57:28 | Phase 0 again: every check passed; iormesh clean |
| 07:57:46-07:58:05 | Phase 0b: swap used 0, skip (`p0b-pre`, `p0b-skip`, `p0b-post`) |
| 07:58:10-08:04:10 | New Phase 1 (`p1begin` first): launch facts, f3 facts, the 025 dispatch rehearsal (07:58:25-08:03:48), `memgate p1` mem-ok (08:03:58), Rocky facts, N1 GO, pod runtime unchanged |
| 08:04:18-08:04:28 | Phase 1a: fusefs (32) and fdescfs (31) unloaded normally, `p1a-unloaded` |
| 08:04:40-08:05:00 | Phase 2: f3 staging, hashes and modes |
| 08:05:00-08:12:27 | Phase 3: staging, **first install of kernel `04b09fb2…`**, observer stage, PM `4591e6a2…`/83, pod build, rehearsal lock (rc 10), pod preflight pass, SELinux `unavailable`, hold 320 s, snapshot |
| 08:12:43-08:13:57 | Phase 4: host pins, window plan `8af07dde…`, unsupported-before PASS, **process observer PASS for `8c936d1e`**, window set up, fusefs loaded, observer enrolled, phase-probe rehearsal pass |
| 08:14:00-08:15:20 | Phase 5: gate, rechecks, estimate, one drain, re-estimate, Checklist A, `select`, Checklist B |
| **08:15:22-08:15:26** | **`stop-rocky`** (clean ACPI shutdown) |
| 08:15:33-08:15:48 | Phase 6 bar pass; Phase 7 host setup, fresh volume `2473133e…`, K04 baseline |
| 08:15:54 | Phase 8 launch (guard end 09:15:54); READY at 08:16:28 (seen 08:16:33); `usable` ok at 08:17:16 |
| 08:17:00-08:17:30 | `LiveFamilies` checks, batch fill and check, READY admission, `seqinit`, requests |
| 08:17:31-08:18:20 | Phase 9 pass, tick rate before T1 |
| 08:18:29-08:24:45 | T1 `credentials`: probe 202.0 s, release 123.9 s, **released** |
| 08:24:49-08:28:45 | T2 `sync`: 119.3 s, release 93.5 s, **released** |
| 08:28:50-08:33:20 | T3 `metadata`: 158.7 s, release 86.6 s, **released** |
| 08:33:27-08:36:20 | T4 `namespace`: 57.6 s, release 56.6 s, **released**; status `syscall_batch_success` True; tick rate |
| 08:36:25-08:36:50 | T7: request staged, run line about 6 s, **`t7_pass` false**; T6-after-T7 check `False` → T6 unrun |
| 08:36:52-08:39:10 | T9: ARMED, CALL (mkdir `EPROTO`, 38.0 s), m1 recall OPEN at 08:37:42, reread 62.7 s, **`inconsistent`** |
| 08:39:17-08:40:05 | T10: quiesce 34.4 s; RESTART refused by `correlate.py` (Leases 2, Recall true) → T10 and T11 unrun |
| 08:40:12-08:41:15 | T8: m1 unmount rc 0 in 31 s, lock probe rc 10, empty `ls` → **pass** |
| 08:41:20-08:43:05 | Phase 11 (guard-SIGTERM branch at 08:41:33), window restored |
| 08:43:07-08:43:26 | `start-rocky`; pinned SSH up at 08:43:26 |
| 08:43:28-08:43:42 | Rocky checks, U2, f3 final state, iom state |
| 08:43:45 | operator key copy removed |
| 08:44 | D3 read of the T7 pod evidence on stock Rocky |

## Results by phase

- **Phase 0:**
  - argv verify `89b355ab`, `check-argv`, and the bootstrap plan
    `ba85b03a` all passed;
  - the synthetic batch plan has four cases, with mapped-pressure
    deferred;
  - ssh `d4c70b09…`, the 15 sha256 pins and the csh lint (rc 0) all
    passed;
  - fill-helper-pins found 24 helpers, 4 pins and 0 findings, and its
    requests dry run passed;
  - `LiveFamilies` 92;
  - the p10 dry run: rc 0, 44 lines, findings `[]`.
- **Phase 0b:** one device, 0 KiB used, so the skip ran.
- **Phase 1:**
  - f3: boottime `1796721150`. Rocky was bhyve PID 52670, started
    `Tue Dec 15 11:44:20 2026`, and every other VM was Stopped.
    `/dev/vmm` held rocky only. fdescfs 31 and fusefs 32 were loaded,
    with no fuse or fdesc mount.
  - Rocky: boot `d511a499…` on stock `5.14.0-741.35.1.el9_9`, also the
    grub default and `saved_entry`; `next_entry` empty. Enforcing;
    `authorized_keys` `48ca9084…`; python3.9 `f52d9acc…`; no `hfs-xz3`
    file in `/boot`.
  - Pod runtime unchanged: podman 5.8.5-6, crun 1.29.1-1. The 025
    dispatch rehearsal passed.
- **Phase 3:**
  - kernel install: entry `b26c0ac534534d7fb81b3e0698558bc3-6.1.190-hfs-xz3`,
    BLS `552acdbd…`, initramfs `d9f3bde8…`; `check --expect stock` ok;
  - observer `2e1449dd`, probe `a9854c20`;
  - PM `4591e6a2…` with 83 entries (= expected), built;
  - rehearsal lock probe rc 10 (the exact refusal); pod preflight pass;
    SELinux `unavailable`; hold and snapshot pass.
- **Phase 4:**
  - host hashes and the python3.12 library closure equal the 06:51Z facts;
  - window plan `8af07dde…`, which expires 09:07:52Z; descriptor
    `fdescfs`, supported;
  - fdescfs id 32 (loaded by `setup`), fusefs id 33;
  - observer enrolled: `48ca9084…` → `bf77dd66…`;
  - phase-probe rehearsal pass.
- **Phase 8:** every bootstrap step was ok. READY came at 08:16:28Z and
  `usable` was ok with L = 2.
  - Batch plan `f862ff0f…`, boot `f81808df…`, manifest `b93f22c9…`,
    nonce `f1e54984…`.
  - Mounts 406 (m0) and 423 (m1).
  - Runtime `3fa9cd26…`, cut `1186bb2b…`, epoch 1.
- **Phase 9:**
  - OBSERVE seq 3 passed: both domains REOPENED, claims Open 0,
    `transport_high` 1104; probe retries 0, not fenced.
  - Exactly two 9p mounts, each with
    `rw,cache=mmap,hfs_fdattr,msize=65536,trans=virtio,version=9P2000.L.hfs1.4`.
  - Enforcing, enforce 1, `6.1.190-hfs-xz3`, both LSM and SELinux lines,
    `no-hfs-block`; m0 label `nfs_t`; `virt_use_nfs` on.
  - Guard budget GO; `max_seconds` 3600.
- **Phase 11:** the guard-SIGTERM branch, then steps 0-10 in order:
  - Guard 61036 took one SIGTERM at 08:41:33Z and was gone at 08:41:44Z.
    Receipt: runtime exit 0, not running at guard exit, breach only
    `guard-interrupted` SIGTERM (elapsed 1539.8 s).
  - Both evidence archives were complete on the first try.
    `p11-fence`: `fenced` false; `runtime.stderr` empty. GUEST_PROBE
    classes: none.
  - Guest unmounts: m0 rc 0 in 1 s (m1 was already unmounted by T8), and
    no new line after it.
  - Observer removed (`restored_pre_run` true). `next_entry` empty. No
    AVC (`<no matches>`).
  - Poweroff at 08:42:41Z; child-gone on try 1.
  - Host cleanup with child 61047: tap and vmm destroyed, UEFI vars
    original unchanged.
  - Native mount listed, unmounted rc 0, recheck `no-native-mount`.
    Observer key pair removed on f3.
  - Window restore `mount_restored` true; fusefs kept by the plan.
- **Phase 12:** stock boot, run 1 only, no `/.autorelabel`, so no
  relabel. `check --expect stock` ok. U2 removed the test kernel, its
  modules and `/etc/homelabfs/installed-admission-v1.json`.

## Cases

| Case | Dispatch | Release | Result |
|---|---|---|---|
| T1 `credentials` | probe 202.0 s | 123.9 s, released | **pass** (R37-1 did not recur) |
| T2 `sync` | 119.3 s | 93.5 s, released | **pass** (R34-1 did not recur) |
| T3 `metadata` | 158.7 s | 86.6 s, released | **pass** (s64 fallback case) |
| T4 `namespace` | 57.6 s | 56.6 s, released | **pass**; `syscall_batch_success` True |
| T5 `mapped-pressure` | - | - | **unrun (deferred, re-plan pending)** |
| T7 pod | run line about 6 s | - | **fail** (first real run): w1 refused, non-shareable IPC (R38-1); `sit0` in w0 (R38-2) |
| T6 locks on m0 | - | - | **unrun** (T6-after-T7 check `False`) |
| T6b across m0/m1 | - | - | unsupported, not run (plan) |
| T9 lost reply | ARMED, CALL, reread | - | **ran, `inconsistent`**: m0 blocked (`EACCES`) as expected, m1 `ETIMEDOUT` (R38-3) |
| T10 restart | quiesce only | - | **unrun**: RESTART refused (Leases 2, Recall true) |
| T11 K04 host side | - | - | **unrun** (T10 not FENCED) |
| T8 K04 guest side | unmount rc 0 (31 s) | - | **pass**: lock probe rc 10, exact refusal; `ls` empty |

Case details:

- **T1-T4:** every `basewait` was baseline-ready on its first OBSERVE,
  and every `retainwait` was retained-ready on its first. After each
  release m0 had Open 0, Pending `[]` and `Holds` null.
- **Admission (`p10-admission.py`):**
  - credentials 8,816.5 ms, sync 8,420.0 ms, metadata 8,117.8 ms,
    namespace 9,465.9 ms;
  - the largest gap was `open-root` → `stat-root`: 2,493.9, 1,887.6,
    2,580.3 and 2,518.3 ms;
  - `deadline_hit` and `etimedout` were false for every case.
- **T1's recalls (`recalls-t1`):**
  - 8 `RELEASE/VIEW_RELEASE`, scope DOMAIN, all COMPLETED, with
    `max_blocked_us` 0 and `end_us` from 4.3 to 7.5 s;
  - 99 advances and 11 self-admissions;
  - no CALL_CONFLICT and no EXPECTED_TARGET recall.
- **The whole run's recalls (`recalls-p11`):** 22 in total (16
  `RELEASE/VIEW_RELEASE` and 6 `EXPECTED_TARGET/VIEW_ACQUIRE`), 229
  advances and 40 self-admissions.
  - One ALL-scope RELEASE at 08:26:03Z (in T2) had `max_blocked_us`
    1,133,486.
  - The last recall, at 08:37:42Z, is m1's ALL-scope EXPECTED_TARGET
    recall. It is still OPEN with acks=1 (R38-3).
- **T7:**
  - `t7_pass` false. The failures, verbatim:
    - "Refused: w1 exited before ready";
    - "w0: workload did not exit successfully";
    - "w1: workload did not exit successfully";
    - "w0: network links are ['lo', 'sit0'], expected only lo";
    - "w1: identity report or outside observation missing";
    - "pod: both workloads were not observed";
    - "matrix: case list incomplete or reordered";
    - "locks: lock reports missing".
  - `audit_avc` was empty, SELinux stayed enforcing and the rootfs was
    unchanged.
  - w0 started as `container_t:s0:c731,c914`, PID 13982, with
    `memory.max` 268435456, `memory.swap.max` absent and `pids.max` 64.
    So crun's cgroup v2 device and limit setup worked on this kernel
    (a25's cgroup BPF), which no earlier kernel had.
- **T9:**
  - ARM `ARMED` at seq 21. The CALL completed at 08:37:36.93Z (38.0 s),
    with mkdir errno 71 in m0 and no retry.
  - Post-call seq 22: Leases 2, Reservations 0, Tickets 4, Recall
    false; m0 Open 1 (DESCRIPTION_RELEASE 739 ALLOCATED).
  - The reread completed at 08:38:44.52Z (62.7 s). m1 got
    `listing_errno` 110 and `lstat_errno` 110; m0 got 13 and 13.
  - jq line: `{"classification":"inconsistent","armed_domain_blocked":true,"armed_domain_errno":13,"errno_findings":["lost-reply-reread m1 lstat_errno 110 not in [0, 2]","lost-reply-reread m1 listing_errno 110 not in [0]"]}`.
- **T10:**
  - Quiesce completed at 08:39:54Z: m0 `open_errno` 13, m1
    `open_errno` 110, `drop_caches` 0/0.
  - Post-quiesce seq 23: Leases 2, Reservations 0, Tickets 5, **Recall
    true**, Matches true, Sources 2. `correlate.py command --operation
    restart` refused, so the RESTART was never sent.
  - `t10-view-wait.txt` holds m0's line: "view control worker stopped,
    error -112, exporter ERROR 1, at VIEW_WAIT … view phase LIVE".
- **T8:**
  - Before the unmount, the guest block lines were m0's two only (the
    CALL `(-71), exporter ERROR 1` and VIEW_WAIT). There was no m1 line
    and no `eagain-exit`.
  - After the unmount there was no new line.
- **984 timing:** ssh-noop median 0.195 s. Over 20 OBSERVEs the net
  median was 0.554 s and the max 1.08 s, below the 2.4 s bound. There
  were no failed calls.
- **Tick rate:** 1.0001 before T1, 1.0002 after T4, and 1.0000 for the
  join over 1113.2 s. Every verdict was ok, at hz 250 on the one-shot
  hrtimer.
- **etimedout scan (Phase 11):** every release, the T9 CALL, T7 and T8
  were false. **True for `lifecycle-lost-reply-reread`** (m1's `lstat`
  and listing replies) **and `lifecycle-quiesce`** (m1's `open-root`).
  This is part of R38-3.

## Findings

### R38-1: T7's w1 cannot join w0's IPC namespace (podman: non-shareable IPC)

Facts:
- T7 ran for real for the first time, and `pod_fixture.py run` returned
  after about 6 s with `t7_pass` false.
- `$G/pod/evidence/w1.stderr` (read on stock Rocky after Phase 12, D3)
  holds: `Error: joining IPC of container e195b0b6… is not allowed:
  non-shareable IPC (hint: use IpcMode:shareable for the donor
  container)`.
- w0 started: it had its own namespaces, `container_t`, cgroup limits
  and a seccomp filter. Both stderr files also carry podman's warning
  that the kernel has no swap limit support. That is expected: there is
  no `CONFIG_SWAP` (PM-2).
- No AVC was logged and nothing was relabelled.

Reading (inference): the fixture starts w1 with `--ipc=container:<w0>`
but does not start w0 with `--ipc=shareable`. podman 5.8.5-6 refuses
that join. The 025 preflight runs a single container, so it could not
catch this.

**Classification: a harness defect** in `pod_fixture.py`'s argv, not in
the candidate.

### R38-2: w0's network namespace has a `sit0` link

Fact: the fixture reported "w0: network links are ['lo', 'sit0'],
expected only lo", with `--network=none`.

Reading (inference): `sit0` is created in every new network namespace
when the IPv6-in-IPv4 tunnel driver is built in. The r38 kernel config
probably has `CONFIG_IPV6_SIT=y`. Either the kernel config or the
fixture's expectation must change. This is an open question and was not
checked against the config in this run.

### R38-3: T9's re-read on m1 timed out behind an ALL-scope recall that stayed OPEN with acks=1 (most likely missing the blocked m0's ACK); T10's RESTART was then refused (`Recall` true)

Facts:
- The armed CALL blocked m0 at guest uptime 1295.57 s, with
  `(-71), exporter ERROR 1`. m0's view worker stopped at VIEW_WAIT
  0.1 s later.
- At 08:37:42.368Z, m1 (`ef3b0e5b…`) requested an
  `EXPECTED_TARGET/VIEW_ACQUIRE` recall with **scope ALL**. In every
  later OBSERVE it stays **OPEN with acks=1**.
- m1's re-read `lstat` and listing (08:37:4x-08:38:44Z) failed with
  errno 110. The quiesce's `open-root` on m1 also failed with errno 110.
  The etimedout scan confirms both.
- The correlator gave `inconsistent`, with `errno_findings` for m1's
  110s. `armed_domain_blocked` was true (`EACCES`), as expected.
- The post-quiesce OBSERVE showed Leases 2 and **Recall true**. RESTART
  was refused, so T10 and T11 are unrun.
- No `eagain-exit`, `timed out behind a recall` or `did not settle
  before` line appeared. m1 logged no block line until the host stop
  (uptime 1533.14 s, `(-112), exporter ERROR 5` at VIEW_WAIT: the
  expected form after the guard SIGTERM).
- In r36, with the r35 candidate, the same T9 reached
  `dropped-reply-effect-committed-and-visible` and T10 FENCED.

Reading (inference):
- m1's VIEW_ACQUIRE needed an ALL-scope recall. That recall waits for an
  ACK from m0, whose session is blocked and whose view worker stopped.
  So it never completes, and each of m1's reply waits ends at the 30 s
  hfs reply bound (`ETIMEDOUT`).
- The open recall is also what keeps `Recall` true, which turns T10's
  expected PM-7 refusal into a refusal for two reasons.
- m0's `Leases` 2 with its VIEW_WAIT line matches the sheet's PM-7 rule 3
  (expected). The open recall and m1's timeouts do not: they are new.
- Why r36 did not hit this is unknown. The r38 daemon or kernel may
  route m1's re-read through an EXPECTED_TARGET ALL recall where r35's
  did not. It may also be timing.
- A second difference from r36 besides the candidate: in r38 T7 ran
  before T9 (the T7-early order) and failed, and a failed T7 leaves its
  containers in place. w0's deadline is 240 s, so a preserved T7 workload
  may still have held m0 or its mount during T9 and T10. This record
  cannot rule that out (review round 1 note).
- T8's normal unmount of m1 took 31 s, close to the 30 s reply bound:
  probably one more wait behind the same open recall (inference).

**Classification: probably a product defect** in recall coordination: a
recall that includes a blocked domain should not wait for that domain's
ACK. This is not proven. It is also a T9/T10 design point for the next
run.

### Every eagain-exit line

None. These captures have no `eagain-exit` line, so the lower-bound
count is 0 at every site, `-internal` included:
- Phase 9 `p9-guest.txt`;
- the T1-T4 release dmesgs (`t1`-`t4-release-dmesg-after.txt`);
- T8 before and after the unmount;
- Phase 11 before and after the unmount;
- the full Phase 11 step 4b dmesg (484 lines, starting at
  `[    0.000000]`, not wrapped).

**R37-1 did not recur:** T1 `credentials` passed and was released, with
no guest `EAGAIN`.

### Not findings (recorded)

- m1's `(-112), exporter ERROR 5` block lines at uptime 1533 s: they came
  after the guard SIGTERM, with the host gone. This is the expected
  oc4/R13-1 form.
- m0's `Leases` 2 after T9 with its VIEW_WAIT line: the expected PM-7
  outcome by sheet rule 3, apart from R38-3's `Recall` true.
- `full_original_system_state_restored` false in the restore summary:
  the plan-declared fusefs.ko stays loaded (expected).
- `systemd-tmpfiles-clean` ran at guest 900-905 s (about 08:31Z, during
  T3's dispatch). It is a peer observation from outside the probe; T3
  passed.
- The eBPF count in the iormesh check was 12 programs, all systemd's
  (the facts had 15). The check passed by its own rule.

## Memory margins

- **Phase 0b:** free 2,065,553 pages, swap used 0.
- **Phase 1 `memgate p1`, 08:03:58Z:** free 2,065,611 pages, free margin
  1,803,467 pages; sum 2,781,074 pages, sum margin 2,702,182 pages
  (inactive 715,463, reclaimable ARC 838,612).
- **Phase 4 `memgate p4`, 08:13:05Z:** free 2,048,552 pages, free margin
  1,786,408 pages; sum 2,737,367 pages, sum margin 2,667,426 pages
  (inactive 688,815, reclaimable ARC 847,563).
- **Phase 5 estimate, before the drain:**
  - active-based 15,049,598,344 B against the bar 14,763,950,080, so
    **+285,648,264 B**;
  - `drain_recommended` true;
  - Rocky RSS 1,403,144 KiB.
- **Drain (once):**
  - free rose from 2,044,546 to 2,090,291 pages (+45,745, 187,371,520 B);
  - wired fell from 1,190,249 to 1,145,723 pages;
  - UMA free bytes fell from 278,799,766 to 98,194,326.
- **Phase 5 re-estimate after the drain:** active-based 15,234,919,496 B,
  so **+470,969,416 B**. `short_of_bar` False.
- **Phase 6, Rocky stopped:**
  - reclaimable 15,185,227,464 B, so **+421,277,384 B**;
  - free 2,774,519 pages, inactive 85,634, ARC 3,997,535,688 B;
  - pass.
- **Run peaks (guard receipt):** exporter RSS 363,634,688 B, runtime RSS
  50,802,688 B, disk 33,556,480 B.

## Rocky downtime

- **`stop-rocky` started at 08:15:22.19Z** (ACPI shutdown). Rocky was
  Stopped by 08:15:26Z.
- **bhyve started again at 08:43:08Z: 27 min 42 s with no Rocky bhyve.**
- **Pinned SSH answered at 08:43:26Z: 28 min 04 s from the stop
  command.**
- One clean stop and one start. Rocky was never force-killed and had no
  extra reboot.

## Final state (08:44Z)

- **Rocky:** running as bhyve PID 71172, started `Wed Dec 16 08:43:08 2026` UTC.
  - Boot `d77841a9-56f9-498b-86c1-18524ef3ffc6`.
  - The running kernel, grub default and `saved_entry` are all stock
    `5.14.0-741.35.1.el9_9`; `next_entry` is empty.
  - Enforcing; `authorized_keys` `48ca9084…`.
  - The test kernel is removed (U2).
  - 11,120 MiB available of 11,697, swap used 0.
- **f3:**
  - rocky `Running (71172)`; iom1-3, freebsd and hfs-test0-2 Stopped;
  - `/dev/vmm` holds rocky only, and `tap100` is gone;
  - no fdescfs or fusefs mount;
  - **fdescfs.ko (id 32) and fusefs.ko (id 33) are loaded**, as after a
    normal run;
  - zroot ONLINE.
- **Operator key copy:** removed at 08:43:45Z (rm rc 0). `$D/operator`
  is empty. Its content was never read.
- **Left in place as evidence** (disposable, run-owned):
  - f3: `/var/tmp/hfs-validation-xz3/zq3-r38` (no observer key; the
    window, guard, records and `rehearsal-snapshot` directories),
    `/var/tmp/hfs-20261216-zq3r38-fdq` and
    `/var/tmp/hfs-fdescfs-windows/zq3-r38`;
  - Rocky: `/root/hfs-zq3-zq3-r38-*` and `/var/tmp/hfs-zq3-zq3-r38`,
    with T7's preserved pod tree (`pod/evidence`, `pod/rootfs`) and
    whatever podman still lists for T7 (w0 exited; w1's `podman run` was refused, so it may not exist) (not
    inspected, not removed).

## Deviations (operator)

- **D-1 to D-3, D-5, read-only additions:**
  - D-1: `; echo rc=$?` was appended to Phase 0's first line
    (`argv.py verify`).
  - D-2: the same was appended to the Phase 7 `k04-baseline` line.
  - D-3: the same was appended to the local `cmd-t9-arm` line.
  - D-5: after `correlate.py` refused the RESTART command, the `RST=`
    line still ran on the empty command file. It printed a
    JSONDecodeError and appended `RST=''` to `vars.env`. The f3 RESTART
    line was **not** run.
- **D-4 (an operator mistake):** T9's `lost-reply-reread` line was run as
  `$CTL lifecycle … --step lost-reply-reread | jq -c '.lifecycle'`
  instead of `| tee $E/t9-reread.json`, so `t9-reread.json` was never
  written. The step ran once and was not rerun. The same lifecycle
  record was then saved read-only with `$CTL status --output $OUT` into
  `t9-reread-status-D4.json`. The correlator does not read that file,
  so T9's record is unaffected.
- **Background runs:** the shell tool moves a foreground call to the
  background after 180 s. So these lines ran in the background into a
  file, and each result was read with a bounded foreground loop on the
  wrapper's end line:
  - the dispatch rehearsal and the 320 s hold;
  - the Phase 8 driver (by design);
  - T1's `probe`;
  - every `next` and `release` of T2-T4;
  - T7's run line;
  - T10's quiesce.

  No notification was used as a signal, and no line ran twice.
- **The guard-gone wait** was one bounded loop of the sheet's line,
  polled every 10 s (at most 33 polls). It ended on poll 2.
- **Persisted variables:** each line runs in its own bash. For lines
  that set a variable the next line needs, the operator appended
  `printf '%s=%q\n' … >> $D/vars.env`, as the sheet does for `U`, `L`,
  `B`, `N` and `RT`. This covered `PM`, `F3_NOW`, `WP`, `W`, `EA`, `P`,
  `C`, `CTL`/`CR`/`OUT`, `ARM`, `RST` and `XP`. The values were
  unchanged.
- **Display filters:** several lines had their output piped through `jq`
  or `grep -v` on the operator's side, outside the wrapper, to drop the
  ssh post-quantum banner. The sheet line inside the wrapper, with its
  own `tee`, was unchanged (except D-4).
- **D3 line:** a read-only `ls` and `head` of `$G/pod/evidence/*` on
  stock Rocky after Phase 12, saved in `p12-t7-stderr-D3.txt`.

## Gaps

- **T5 is deferred.** zq3 acceptance is incomplete.
- **T6 has not run on this candidate**, because T7 failed first.
- **T9's expected classification, T10's FENCED RESTART and T11 were not
  reached** (R38-3). T11's new host-exchange basis has still never run.
- R38-3's cause is an inference from the recall history. Three questions
  are still open:
  - why m1's re-read needed an ALL-scope VIEW_ACQUIRE recall;
  - whether the guest or the host should exclude a blocked domain from
    a recall's ACK set;
  - whether a preserved T7 workload could have touched m0 during T9.
- R38-2 was not checked against the r38 kernel config.
- `t9-reread.json` is missing (D-4). Its content is in
  `t9-reread-status-D4.json` and in the controller's own run directory.

## Next steps (not started; each needs its own review)

Steps 1 and 2 are done by task v35 (2026-12-16):
[v35 follow-up](v35-t7-harness-follow-up.md). Step 3 is task w35.

1. **R38-1 (harness):** give w0 `--ipc=shareable` in `pod_fixture.py`
   (or change how w1 shares IPC), and extend the 025 preflight to start
   both workloads, so this is caught before `stop-rocky`.
2. **R38-2:** check `CONFIG_IPV6_SIT` in the r38 config. Then either
   drop it (a kernel rebuild) or let the fixture accept `sit0` (a
   harness change). The owner decides.
3. **R38-3 (product):** explain the ALL-scope `EXPECTED_TARGET/VIEW_ACQUIRE`
   recall that m1 requested after m0 was blocked, and stop a recall from
   waiting on a blocked domain's ACK (or have T9 avoid it). Compare with
   r36's T9 recall history, and weigh the T7-before-T9 confound (a
   preserved T7 workload holding m0) as well as the candidate change.
4. Rerun with the fixes. The z15 resume rule allows starting after the
   released T1-T4 of this chain, if the candidate, the installed
   manifest and the probe hash are unchanged (run plan, z15). A guest or
   daemon fix needs a new candidate and T1 again.
5. Facts for the next fill: Rocky PID 71172, boot `d77841a9…`, started
   `Wed Dec 16 08:43:08 2026` UTC. fdescfs 32 and fusefs 33 are loaded
   on f3. The UEFI vars are new from this start.

## Private evidence

Nothing below is published. All of it is on the workstation under
`/home/paul/tmp/claude/hfs-xz3-20261215-r38/zq3-r38-fill/`:

- `evidence/`:
  - `RUN-LOG.md`;
  - every pass, reading and OBSERVE (`observe-p9.json`, `obs-*.json`,
    `t9-*.json`, `t10-*.json`);
  - `t7-pod.json` and `p12-t7-stderr-D3.txt`;
  - `t8-*`, `recalls-*`, `p10-*` and `p11-*` (including
    `p11-guest-dmesg.txt`);
  - `f3-evidence.tar` and `f3-window-evidence.tar`;
  - the tick-rate files;
- `bootstrap-run/`, `ctrl-run/` (its `stdout.log` files hold release
  tokens), `vars.env`, and the `p0-`/`p5-iormesh-*.txt` checks.
