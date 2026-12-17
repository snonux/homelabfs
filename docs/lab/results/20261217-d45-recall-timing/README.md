# zq3-d45-1: d45 recall-timing diagnostic (diagnostic, not a zq3 run): T1-T4 passed and were released, 6.1 and 6.2 passed, the one `mapped-dirty-16` step failed in the guest at `ftruncate` with ENOSPC, so no route was chosen; Rocky was restored (2026-12-17)

Run sheet: [filled plan](../20261217-d45-recall-timing-filled-plan/run-sheet.md)
(j45's candidate `88f79061…`, its first lab run: guest kernel
`6.1.190-hfs-xz3` build ID `eb36cc33…` with f45's recall timing records,
the exporter with f45's `forwarder/timing`, the CGO daemon `6a367461…`
(first qualification); tools pinned at `ec0635bc`; Fable 5.2 fill review
GO AFTER C1, C1/N9/N10 applied in `4ba7abb3`, merged on `main`
`2571da5d`). Plan: [D45 recall timing plan](../../D45-recall-timing-plan.md).
Live family mode (`LiveFamilies` 92). Fresh volume
`8a7541cb-0ac6-4b37-bc0e-2a16d6b9ba21`.
Earlier run: [zq3-r40](../20261216-zq3-r40/README.md).

Times are UTC. **Only this README is published.** Everything else stays
private on the workstation (see [Private evidence](#private-evidence)).

**This is a diagnostic, not a zq3 run.** It is never T5 and never a zq3
pass. **The high-water mark stays zq3-r40's** (T1-T4, T6-T10, T11 on the
weaker host-exchange basis). T5 `mapped-pressure` stays deferred; T6-T11
were **not in scope of this run**. The join record says
`diagnostic: true`, `acceptance: false`, `zq3: false`, `t5: false`.

## Where the run stopped

The window ran to its planned end: T1-T4, the one diagnostic step,
Phase 11 and Phase 12 all ran. The **diagnostic step** did not produce
its measurement: the guest's `ftruncate` of the step's 4 MiB file on m0
answered **ENOSPC** (sequence 4, before any `mmap` or `MS_SYNC`). The
stop is therefore **in the product's reply to the harness's step** (the
product refused the size), not in the harness's transport or the
operator's lines. Whether the refusal is a correct budget refusal for a
step sized wrongly by the plan (harness side) or a product defect is not
proven (see [D45-1](#d45-1-the-diagnostic-step-failed-at-ftruncate-with-enospc)).

## Timeline

| UTC | Event |
|---|---|
| 09:21:42 | Preconditions: `origin/main` `2571da5d`; tools-path diff from `ec0635bc` empty; sheet and README equal to the public copy; inhibitor listed |
| 09:21-09:24 | Phase 0 (twice) and the run-day comparison: pins 19/19, helper pins 26/4/0, `p10-dryrun` pass, iormesh clean; 0 CHECK lines, 10 verdicts OK |
| 09:25:00 | Phase 0b skipped (swap 0, `skip true`) |
| 09:25:05-09:34:00 | Phase 1: rehearsal dispatch pass; memgate p1 mem-ok; nightly gate GO (dnf #82 newest); pod runtime unchanged |
| 09:34:15 | Phase 1a: fusefs (35) and fdescfs (34) unloaded |
| 09:34:55-09:36:22 | Phase 2 staged; Phase 3 kernel entry installed (not the default) |
| 09:36:30-09:46:22 | One SSH banner timeout on a read-only check (Wi-Fi), pause, one retry passed (see Deviations) |
| 09:46:29-09:56:02 | Phase 3 rehearsals (lock, hold, snapshot) pass; PM=skip |
| 09:56:23-09:57:40 | Phase 4: daemon qualified (pid 40424, uid 0), plan `c0d1fd51…`, window setup and qualify, observer key enrolled, phase-probe pass |
| 09:58:03-09:59:50 | Phase 5: gate GO, rechecks, estimate, one drain, re-estimate, Checklist A |
| 10:00:06 | SELECT once (`next_entry` = the test entry) |
| 10:00:53 | stop-rocky (ACPI); Rocky Stopped by 10:01:00 |
| 10:01:05-10:01:17 | Phase 6 bar pass; Phase 7 setup and volume init |
| 10:01:30.94 | Phase 8 launch; READY seen 10:02:09 |
| 10:03:01 | Check 6.2: `xread p8-ready` usable (**pass**) |
| 10:03:05-10:03:32 | Phase 9: OBSERVE seq 3; check 6.1: `gread p9 --first` (**pass**); tick rate ok |
| 10:04:29-10:10:55 | T1 credentials |
| 10:11:07-10:15:31 | T2 sync |
| 10:15:39-10:20:12 | T3 metadata |
| 10:20:20-10:22:40 | T4 namespace |
| 10:23:33 | `gbudget diag` GO; OBSERVE seq 20 |
| 10:23:35-10:24:11 | DIAGNOSE `mapped-dirty-16` (once): ENOSPC at `ftruncate`, `dispatching-uncertain` |
| 10:24:26 | OBSERVE seq 21; `xread diag`, `gread diag` rc 0 |
| 10:24:52-10:27:01 | Phase 11: guard SIGTERM 10:24:59, evidence, guest unmounts, observer removal, guest poweroff 10:26:33, cleanup, native unmount, window restore |
| 10:27:09 | start-rocky; SSH up 10:27:29 |
| 10:27:34-10:27:46 | Phase 12 checks, U2 kernel removal, final state, iormesh VMs Stopped |
| 10:27:48 | Operator key copy removed |
| 10:28:16-10:28:19 | Offline join (`route: none`, "step alarm") |

## Results by phase

- **Phase 0 / run-day comparison:** pass (twice); `fill-helper-pins`
  26 hashed, 4 listed, 0 missing; `p10-dryrun-d45` pass, 14 lines.
- **Phase 1:** rehearsal dispatch pass (guest leg refused "guest boot
  changed", as designed); Rocky boot `c8b44230`, stock 741.35.1, PID
  60974; `needs-restarting` not judged here.
- **Phase 1a:** pass (both modules unloaded).
- **Phase 2/3:** pass; kernel entry
  `b26c0ac534534d7fb81b3e0698558bc3-6.1.190-hfs-xz3`, initramfs
  `8449dd5b`; T8-form probe on stock refused as expected (rc 10).
- **Phase 4:** pass; the j45 CGO daemon qualified on its first run
  (record `6a367461…`); fdescfs id 35 and fusefs id 36 after setup.
- **Phase 5:** pass; one drain; Checklists A and B pass; SELECT once.
- **Phase 6/7:** pass; tap100; volume `8a7541cb…` initialised.
- **Phase 8:** READY about 38 s after launch; L=2; both LiveFamilies
  checks true; batch plan `0d946590…`, mount ids [406, 510].
- **Phase 9:** OBSERVE seq 3 pass; m0/m1 9p `hfs_fdattr` mounts;
  Enforcing on `6.1.190-hfs-xz3`; `virt_use_nfs` on; tick ratio 1.0001.
- **Phase 10:** T1-T4 and the diagnostic (below).
- **Phase 11:** fence check `fenced: false`; `f3-evidence.tar` complete
  (54 members) and `f3-window-evidence.tar` complete (18), no retry;
  GUEST_PROBE classes empty, every OBSERVE `probe_retries` 0; tick ratio
  over the whole matrix 1.0000 (1187.9 s); both guest unmounts rc 0 in
  0 s; observer removal `restored_pre_run: true`; `next_entry` empty;
  no AVC; guest poweroff, child gone after 2 tries; host cleanup (tap and
  vmm destroyed, vars original unchanged); native mount listed and
  unmounted (rc 0), recheck `no-native-mount`; window restore
  `mount_restored: true` (`fusefs.ko` retained by the reviewed plan).
- **Phase 12:** Rocky restored on stock (see [Final state](#final-state-102748z)).

## Pre-window checks (plan section 6)

- **6.1 (f45 guest timing file, first real-boot read): PASS.** `gread p9
  --first`: records 10, failed 0, skew 696.561 ppm, `pass_6_1: true`.
- **6.2 (exporter timing read at READY): PASS.** `xread p8-ready` usable,
  generation 46471, 32768 bytes.
- **6.5 (Rocky's glibc and golang after the restore):**
  `glibc-2.34-290.el9_9.3`, `golang-1.27.5-1.el9_9`, `needs-restarting -r`
  rc 0 ("Reboot should not be necessary").

## T1-T4

| Case | Probe/next | Release | Recalls in the case | xread / gread |
|---|---|---|---|---|
| T1 credentials | 208.66 s, `syscall_success` true | 129.42 s, released | 6 RELEASE/VIEW_RELEASE (DOMAIN) | rc 0 / rc 0 (40 records) |
| T2 sync | 130.79 s, true | 90.08 s, released | RELEASE/VIEW_RELEASE incl. one scope ALL (10:12:30, 10.52 s) | rc 0 / rc 0 (65) |
| T3 metadata | 157.78 s, true | 81.00 s, released | one CALL_CONFLICT/SYNC (10:16:36, ALL, 11.97 s) and one CALL_CONFLICT/CREATE (10:16:56, ALL, 7.98 s) | rc 0 / rc 0 (95) |
| T4 namespace | 49.37 s, true | 53.02 s, released | RELEASE/VIEW_RELEASE | rc 0 / rc 0 (100) |

- `syscall_batch_success` True; each case `payload-retained-awaiting-correlation`
  then `released`; after each release m0 claims Open 0, Holds null.
- Admission (case dispatch): 7945 / 11099 / 7343 / 8312 ms; release
  admission 18502 / 9678 / 16424 / 11309 ms (credentials, sync, metadata,
  namespace); no `deadline_hit`, no `etimedout` anywhere.
- OBSERVE timing over the 17 OBSERVEs: median 0.471 s, max 0.722 s.
- Whole run: 17 recalls (15 RELEASE/VIEW_RELEASE, 1 CALL_CONFLICT/SYNC,
  1 CALL_CONFLICT/CREATE), all COMPLETED, 230 advances, 34 self
  admissions, `max_blocked_us` 0 everywhere.
- OBSERVE sequences matched the table (Phase 9: 3; T1 4-7, T2 8-11,
  T3 12-15, T4 16-19; diagnostic 20 and 21). **No failed or killed
  OBSERVE (N4).** Every `gread` gave a chronyc skew (**no N3 null**).
- Read rc: `xread` p8-ready, p9, t1-t4, diag, p11-after-sigterm,
  p11-final: all rc 0; `gread` p9, t1-t4, diag, p11-last: all rc 0.

## The diagnostic (`mapped-dirty-16`)

- `gbudget diag` GO (2277 s left, step budget 425 s). Dispatched once at
  10:23:35, ended 10:24:11; never retried.
- Controller: state `dispatching-uncertain`, error "Refused: required
  diagnostic did not complete: mapped-dirty-16"; `zq3_counts` False.
- Token-free transport record: returncode 1, 31.01 s, not killed by the
  controller, no SSH error; `last_failed_reply` errno 28 (ENOSPC) on
  `ftruncate`, sequence 4; last failure at 10:24:07.48;
  terminal `syscall_success` false.
- No recall at all ran during the step's window (recall total 17 before
  and after).
- The count-only check of the step's `stdout.log` printed 0 (the file
  was never opened).
- Per the plan's "If the step hits its alarm" rule: **R is not computed**,
  P has no lower bound (no held completed dirty round), **no route is
  chosen**. The file, leaf and sessions were preserved until Phase 11.

## The offline join (an input for the T5 decision, not a decision)

`d45-join-inputs.py` rc 0: `f45` true, `g45` true, 19 reads, `step`
true (token-free), offset window [-799, 209533] µs, no findings.
`recall_timing_join.py` rc 0, record sha256 `e131aafb…`, all three
files mode 600.

- **Route: `none`**, why "step alarm"; next "repeat the diagnostic (never
  a T5 run)". G and P are null.
- **Step:** `alarm` true, why "no mmap reply", `inconsistent` true,
  `k_held` 0, `a` 7.32 s, `r` 0.
- **Ranking: empty.** The section 2 minimum was **not met**
  (`sufficient` false; 0 complete dirty rounds; 0 domain recalls with all
  rows joined). Of 100 daemon rows only 3 joined; 97 are "no transport
  times". Guest rows: 100 of 100 joined. θ (guest offset) not accepted:
  interval 413.5 ms, wider than 20 ms. Every stage median is null and no
  sign test has data.
- Candidates as the join printed them: 5 (exporter mutex contention) and
  6 (guest-order hold) **confirmed**; 7, 10 and 11 **excluded**; 1, 2,
  2a, 3, 4, 8, 9, 12 and 13 unknown. The exporter's gap lists hold 22,866
  `long_hold` and 130 `order_hold` entries, 0 `wait_event`.
- Since no route is chosen, the plan's next step applies: a reviewed
  change to the step and one more diagnostic window (the lower-bound
  fix-first branch cannot apply without a bound).

## Findings

### D45-1: the diagnostic step failed at `ftruncate` with ENOSPC

**Facts:** in its own leaf on m0, `mapped-dirty-16` created its file
and its `ftruncate` to `PAYLOAD` (4 MiB, `4 << 20`) failed with errno 28
at 10:24:07.48, sequence 4, about 30 s after dispatch. No `mmap`,
`MS_SYNC` or recall followed. The guest's dmesg has no hfs line at that
time. The runtime's budget record lists `Service.LogicalBytes` 4,194,304
(4 MiB); T1-T4's files were still on the volume.

**Guesses (unproven):** (a) the 4 MiB `ftruncate` exceeds the service's
4 MiB logical-byte budget once T1-T4's files count, so the product
refused correctly and the step is sized wrongly; T5 `mapped-pressure`
uses the same 4 MiB `ftruncate` and would then meet the same refusal.
(b) A control-lane or ticket capacity refusal like R21-1 to R25-1. The
next fill should check (a) offline before any repeat window.

### D45-2: the join could not rank stages: 97 of 100 daemon rows lack transport times

**Facts:** the join classed 97 daemon rows "no transport times" and
3 joined; θ was not accepted (413.5 ms interval). K_eff grew to 17 with
no evicted or missing timings, so the copies were complete; the join
found no transport time to pair with most rows. **Guess:** the
exporter's transport times are recorded only for some phases (or the
join's key does not match most rows); a join-side or f45-side check is
needed before a repeat window, or the repeat cannot rank either.

### D45-3 (observation): candidates 5 and 6 were confirmed by counters alone

The exporter gap counts (22,866 `long_hold`, 130 `order_hold`) confirm
candidates 5 and 6 under the plan's table without any stage ranking.
They are inputs for fix tasks, not a route.

### D45-4 (observation): both sessions' control workers stopped after the guard SIGTERM

At guest 1406.2 s both sessions logged "blocked by uncertain control
result on VIEW_WAIT (-112), exporter ERROR 5" and "view control worker
stopped". This came after the 10:24:59 SIGTERM, when the host side was
gone; it is the expected consequence, not a T1-T4 or diagnostic event.
No new line appeared after the normal unmounts.

### Every eagain-exit line

**None.** 0 `eagain-exit` lines in the guest dmesg (475 lines, from
boot) and in every block check.

### Not findings (recorded)

- `systemd-tmpfiles-clean` ran in the guest at 900.8-924.2 s (evidence
  only, the ar4 note).
- The SSH banner timeout at 09:36:30 was the laptop's Wi-Fi, not a host.

## Memory margins

| Point | Reading |
|---|---|
| memgate p1 (09:33:47) | mem-ok on reading 1: sum margin **2,673,021 pages**, free margin 1,083,133 |
| memgate p4 (09:56:55) | mem-ok: sum margin **2,646,463 pages**, free margin 1,076,031 |
| Phase 5 estimate (09:58:16) | active_based 14,954,518,240 B, margin **+190,568,160 B**, drain recommended |
| Phase 5 drain (09:58:21) | free +53,304 pages (about 218 MB); wired 1,587,173 to 1,535,028; uma_free 270,288,394 to 59,503,506 |
| Phase 5 re-estimate (09:58:26) | 15,170,519,168 B, margin **+406,569,088 B**, `short_of_bar` False |
| Phase 6 bar (10:01:05) | reclaimable 15,125,893,536 vs 14,763,950,080, margin **+361,943,456 B** (pass) |
| Guard peaks (1346 samples) | exporter RSS max 310,075,392; runtime RSS max 53,850,112; disk max 33,230,336; available min 14,271,219,808; swap 0; no violation until the SIGTERM |
| Rocky after restore | free 11,135 MiB of 11,697, swap 0 used |

## Rocky downtime

- ACPI shutdown sent at **10:00:53Z**; Stopped by 10:01:00Z.
- bhyve started at 10:27:09Z (run 1 only, no relabel reboot); SSH up at
  **10:27:29Z** (second `rockywait` try; the first was a banner timeout
  while Rocky booted).
- **Downtime: about 26 min 36 s** from the stop request to SSH (26 min
  16 s to the bhyve start).

## Final state (10:27:48Z)

- **Rocky:**
  - Running, bhyve PID 53521 (lstart 10:27:09Z), boot ID
    `05665158-afc1-4a8a-85dc-528482d502e0`.
  - Release `5.14.0-741.35.1.el9_9`; grub default 741.35.1;
    `saved_entry` stock; `next_entry` empty.
  - `check --expect stock` ok (problems []); U2 removed every `hfs-xz3`
    file and `/etc/homelabfs/installed-admission-v1.json`.
  - Enforcing; `/.autorelabel` absent; one boot listed.
  - authorized_keys `48ca9084` (pre-run).
  - glibc .3 and golang 1.27.5; `needs-restarting -r` rc 0.
- **f3:**
  - Same boot.
  - `vm list`: rocky Running (53521); freebsd, iom1-3 and hfs-test0-2
    Stopped.
  - `/dev/vmm` rocky only; tap100 gone; no fdescfs or fusefs mount.
  - `fdescfs.ko` (id 35) and `fusefs.ko` (id 36) stay loaded by the
    reviewed plan, so a later run in this f3 boot meets D1 again.
  - zroot ONLINE, 339G free.
  - The observer directory holds only `rocky-known_hosts`.
  - Left as evidence: `/var/tmp/hfs-validation-xz3/zq3-d45-1`,
    `/var/tmp/hfs-20261217-zq3d45-fdq` and
    `/var/tmp/hfs-fdescfs-windows/zq3-d45-1`.
- **Rocky leftovers (as the sheet says):** `/root/hfs-zq3-zq3-d45-1-*`
  (incoming, kernel-stage, kernel-state, pod, tools),
  `/var/tmp/hfs-zq3-zq3-d45-1`; `/etc/homelabfs` is gone.
- **Operator key copy:** removed at 10:27:48Z (`rm` rc 0; directory
  empty). It was never read, printed, copied or committed.
- **iormesh:** VMs Stopped at Phase 0, Phase 5 and Phase 12; never
  started or touched. No iormesh session was reachable; the orchestrator
  tells it that the window is over.
- **Received sink:** never touched.

## Deviations (operator)

- **D-1:** in the first Phase 0 three pairs of local read-only lines ran
  in one tool call each (each line through its own wrapper, both outputs
  read). From the second Phase 0 on, one line per call.
- **D-2:** in Phase 11 block 3 step 0 I started one line late: the three
  local `jf` reads ran before the receipt `cat` and failed
  (FileNotFoundError), and one comment line ran with the persist flag for
  `XP`, writing `XP=''`. I then ran the receipt line and the three reads
  in order (`XP=43524`, persisted; the later line wins). Nothing touched
  a host.
- **Banner timeout (09:36:30Z):** a read-only `check --expect stock`
  failed with "Connection timed out during banner exchange" (laptop
  Wi-Fi). Per R2-5/R3-2 I paused until a minute of pings stayed under
  100 ms (max 76.6 ms), kept the empty output, and retried once: pass.
- **Checklist B** was repeated (`p5b2`) because I read Phases 6-8 after
  it; all four checks passed again.
- Long lines ran under `nohup` through the same per-line wrapper with
  bounded foreground polls; no Monitor, timer or notification was waited
  on.

## Gaps

- The diagnostic measured nothing on the dirty path (D45-1): R, P and G
  are unknown; no route.
- The T1-T4 stage ranking did not meet its minimum (D45-2).
- T5 stays deferred; T6-T11 not in scope; zq3 is not complete and the
  high-water mark is zq3-r40's.

## Next steps (not started; each needs its own review)

1. D45-1: check offline whether the 4 MiB `ftruncate` exceeds the
   service's logical-byte budget with T1-T4's files present; then a
   reviewed change to the step (size or leaf) and one more diagnostic
   window. This also bears on T5 `mapped-pressure`'s 4 MiB file.
2. D45-2: find why 97 of 100 daemon rows lack transport times before a
   repeat window.
3. Candidates 5 and 6 (D45-3): fix tasks may be filed from the counters.

## Commit checks

The staged diff was scanned for the two private-key header strings (none
found). gitleaks ran on the staged diff with the branch's
`.gitleaksignore`. Files were staged by exact path.

## Private evidence

Nothing below is published. All of it is on the workstation under
`/home/paul/tmp/claude/hfs-xz3-20261217-d45/d45-fill/`:

- `evidence/`: `RUN-LOG.md`; every pass, reading and OBSERVE
  (`observe-p9.json`, `obs-*.json`); `diag-*`, `recalls-*`, `p10-*`,
  `p11-*` (including `p11-guest-dmesg.txt`) and `p12-*`; the tick-rate
  files; `f3-evidence.tar` and `f3-window-evidence.tar`; the join's
  `d45-join-inputs.json`, `d45-join.json` and `d45-join.txt` (0600);
- `bootstrap-run/`, `ctrl-run/` (its `stdout.log` files hold release
  tokens and were never opened), `vars.env`, and the Phase 0 checks.
