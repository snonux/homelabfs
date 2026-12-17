# Recall timing diagnostic: the plan (task d45, round 1: plan only)

Status: plan, 2026-12-17, cloud container (`uname -n`: `vm`). No lab
access, no fill, no candidate pin, no fill helper or harness code changed.
Base: `origin/main` at `dee6023`. The harness change this plan needs is
specified in [The harness change](#the-harness-change-follow-up-task) and
left to a follow-up task. The plan and that code are reviewed before the
candidate is pinned.

Inputs: [T5-lab-timing.md](T5-lab-timing.md) (b45 Part B, r40's recall
times), [T5-speed-profile.md](T5-speed-profile.md) (b45 Part A),
[Recall-phase-trace.md](Recall-phase-trace.md) (e45's ranked candidates),
[T5-replan.md](T5-replan.md) (option D), the
[r40 record](results/20261216-zq3-r40/README.md), and two branches in
review, not merged yet:

- c45, `origin/claude/c45-retained-cut-store-v34uls`
  (`docs/lab/C45-retained-cut-store.md`, "Timing fields"): the daemon's
  `controller.recall_timings` OBSERVE section and the per-record `seq`.
- f45, `origin/claude/f45-exporter-guest-timing-gs5567`
  (`docs/lab/Exporter-guest-timing.md`): the exporter's
  `forwarder/timing` file and the guest's
  `/sys/kernel/homelabfs/recall_timing_v1`.

Field names below are the ones on those branches at the time of writing.
If review changes a name, the follow-up task updates this plan in the same
change as the join tool.

## Short answer

- **One diagnostic window, never a T5 run.** On the candidate that carries
  c45 (and f45, if it is ready), run T1-T4 exactly as r40 did (T5 declared
  `deferred`), then one new diagnostic step, `mapped-dirty-16`: m0 maps a
  4 MiB file and dirties **16 pages** (four batches of `Reservations` 4),
  `msync`, `fsync`, and m1 reads those 64 KiB back. Then Phase 11 and 12.
  No T6-T11, no lifecycle steps. Expected guard use: T1-T4 by about
  + 1255-1447 s (r39, r36), the step at most 255 s.
- **The step cannot count as T5 or as a zq3 pass.** It is a separate
  request kind with its own version, it is not in `CASES`, it retains no
  payload and emits no token, the controller allows it only after T4's
  release in a plan that defers `mapped-pressure`, and afterwards refuses
  `next`, `lifecycle` and resume credit. `correlate.py` refuses it. The
  record is not a `zq3-rN` record. Each guard has a negative test.
- **Data, read only when no recall is open.** The OBSERVE section is read
  only at the sheet's existing case boundaries (baseline, retained,
  post-release). The exporter and guest files are read right after each
  post-release OBSERVE, and once more in Phase 11 before the guest powers
  off. No OBSERVE is added inside a case, because each OBSERVE runs a probe
  under the lock being measured.
- **Enough data:** at least **10 unperturbed DOMAIN recalls with complete
  rows** (40 ACK phases, 30 of them not STOPPED; in r40, bootstrap and
  T1-T4 gave 15 DOMAIN and 2 ALL recalls) and **at least 2 dirty recalls** from the step. Less than
  that and the run decides nothing: repeat the diagnostic, do not guess.
- **Joins:** daemon and exporter share f3's `CLOCK_REALTIME`. Daemon and
  guest join exactly on `(session UUID, event sequence)`, and the guest's
  clock offset is bounded from the joined pairs themselves (two one-way
  bounds), with chrony as a cross-check. Every row ends as `joined`,
  `unjoined`, `perturbed` or `inconsistent`, and only `joined` rows rank.
- **Every e45 candidate has a confirm rule, an exclude rule and the next
  step for each, written below before the run.** The T5 route (fix,
  reviewed T5-only deadline, or option D) follows from the projected
  T5 time and from whether the guest side dominates. If the guest side
  dominates, the guest is investigated first, before any deadline.
- **Pre-window checks:** f45's guest file is read on a real boot of the
  new kernel for the first time in Phase 9 (pass rule below);
  `native-verify.sh` on f3 passes for the f45 exporter before the
  candidate is pinned; Rocky's 2026-12-17 glibc and Go update is re-checked
  against every fill pin that depends on it.

## What d45 must answer

1. Where the about 1.1 s median per recall phase goes (r40: 1.07-1.35 s
   from phase start to the first accepted ACK, 0.58 s minimum), split into
   e45's stages A-E.
2. What a **dirty** recall round costs on the lab after c45, at T5's ledger
   size (a 4 MiB file, so its source cuts carry the 4 MiB payload), and
   whether one recall per batch of 4 dirty pages holds on the real kernel.
   T5-replan calls that an inference; it has never been measured.
3. From 1 and 2, the projected T5 time and the T5 route.

Paul's note (2026-12-16) stands: no lab run is spent on the full T5 under
the 240 s limit just to measure it. At r40's 6.39 s median per recall,
256 rounds take about 1,640 s.

## The run

| Item | Plan |
|---|---|
| Candidate | The first candidate built with c45. f45 goes into the **same** candidate if its review has passed by the time the candidate is built (f45 recommends this). If not, d45 does not wait: it runs on c45 alone, and the route rules below treat stages C and D as one stage (see [Without f45](#without-f45)). |
| Plan | The r40 batch plan shape: T5 `mapped-pressure` in `deferred`, T1-T4 in order, then the diagnostic step `mapped-dirty-16` after T4's release. No lifecycle step. T6, T7, T8 and T9-T11 are **not in scope** and are recorded as "not in scope of this run", never as fail or pass. |
| Why T1-T4 | They are the "normal recalls" the task asks for (r40: 13 DOMAIN and 2 ALL recalls in T1-T4, plus 2 DOMAIN recalls at bootstrap), they need no new code, and the batch order requires them before anything mapped. |
| Why 16 pages | Smallest count that gives more than one dirty recall even if the kernel batches differently than modelled: four batches of 4 at the modelled one recall per batch, and still at least 2 dirty recalls if the kernel batches 8. It fits 240 s with room even at 3x r40's per-recall time (4 × 6.4 s × 3 = 77 s, plus admission about 10 s). |
| Why a 4 MiB file | T5's save cost comes from source cuts that carry the file's 4 MiB payload (Part A). A 64 KiB file would measure a different ledger. The file is `ftruncate`d to 4 MiB as in T5, and only pages 0-15 are written. |
| Guard budget | T1-T4 gates as in r40; one new `gbudget diag` gate that charges 255 s (the dispatch bound). Phase 11 reserve unchanged. |
| Record | `docs/lab/results/<date>-d45-recall-timing/README.md`. Not a `zq3-rN` directory and not counted in the run sequence. Its title says "diagnostic, not a zq3 run". It states, as Direction requires of every run record, that the high-water mark **did not move** (it stays r40's), and it classifies any stop as product or harness. |
| Fill | A reviewed fill as usual (Fable 5.2 review). This plan is not a fill. |

### Where the reads go in the sheet

All three sources are read only when no recall is open.

| Point | Daemon (OBSERVE) | Exporter `forwarder/timing` (on f3) | Guest `recall_timing_v1` (on Rocky) |
|---|---|---|---|
| Phase 8, after READY | existing summary | **first read** (pass rule in pre-window checks) | none (guest not yet probed by the sheet) |
| Phase 9 | existing OBSERVE seq 3 | read | **first read on a real boot** (pass rule below) |
| Each of T1-T4: baseline, retained, post-release | existing OBSERVEs, unchanged | read after the post-release OBSERVE | read after the post-release OBSERVE |
| Diagnostic step | one OBSERVE before and one after (new lines; both at quiet points) | read after the post OBSERVE | read after the post OBSERVE |
| Phase 11, before the guest powers off | existing final OBSERVE | read (`doas -n cat`, one read of 32768 bytes) | **last read** (the ring is lost at reboot) |
| Phase 11, after the exporter stopped | none | final read (the file keeps its last write) | gone |

Each read is saved with the f3 `date` before and after it (exporter, f3
local) or with `chronyc tracking` output taken in the same SSH session
(guest). The exporter read uses the single-read rule of f45: `cat` or
`dd bs=32k count=1`, then the `generation=G` / `end generation=G` check,
and one re-read on a mismatch. The Phase 11 tar copy of the exporter file
is not used when its generations differ.

Why at these points: each OBSERVE runs one `Admission.Refresh`, a full
guest probe that takes `refreshMu`. An OBSERVE during a recall would make
an ACK's `Prepare` wait (`refresh_wait_us`) and so measure the
diagnostic, not the recall. The guest read is an SSH session to Rocky,
which costs guest CPU, so it also stays at quiet points.

### When an OBSERVE did overlap a recall

It can still happen (for example a recall that a release starts after the
post-release OBSERVE was sent). The join tool marks every recall whose
`[start, end]` overlaps any OBSERVE's client window (from the sheet's
timestamps, f3 time) as **perturbed**. Perturbed recalls are listed and
counted, never ranked. The admission counters give a second check: the
OBSERVE `probes` delta between two reads, minus the probes counted in the
ACK rows in between, minus 1 (the later OBSERVE's own), is the number of
probes run by other requests (polls). A large count there is reported with
the probe rows, because each such probe can make an ACK queue on
`refreshMu`.

## 1. How the few dirty pages are made

`guest.py` has no small mapped case, and the controller's batch order is
fixed (`CASES`, `validate_requests`). The step is therefore a **separate
diagnostic request kind** dispatched by a new controller subcommand after
the batch. It is not a case and not a lifecycle step. The exact change is
in [The harness change](#the-harness-change-follow-up-task).

What the step does in the guest, in order (all recorded calls, as in
`mapped_pressure`):

1. Full admission, unchanged (`admit`).
2. On m0, in its own leaf `diagnostic-mapped-dirty-16`: create `dirty`
   exclusively, `ftruncate` it to 4 MiB, `mmap` it `MAP_SHARED`
   read/write.
3. Write pages 0-15, each with the T5 pattern
   (`bytes([page % 251]) * 4096`), one page at a time.
4. `view.flush()` (`MS_SYNC`) and `fsync`.
5. On m1: open the same file read-only, one `pread` of 64 KiB at offset 0,
   compare its SHA-256 with the 16 written pages. Emit
   `diagnostic_readback` with `match` true or false. A mismatch is a
   **finding** (a product defect candidate), recorded as such; it does not
   stop Phase 11.
6. Leave the file in place (no retention record, no token, no deletion).
   The volume is disposable; the file is preserved like any failed resource.

What it measures (from the daemon's recall history and timings for the
recalls that start inside the step's window): dirty recalls per 16 pages,
their scope (DOMAIN or ALL), each phase's time, the DRAIN phase with its
DRAIN_WRITEs, and each save's `save_bytes` and `save_us` at T5's ledger
size.

## 2. How many recalls, and the ranking rule

Unit: one **ACK phase row**, from the phase's `at_us` to the accepted ACK's
`at_us`, for STOPPED, INSTALLED_DRAIN, INSTALLED_FINAL and REOPENED.
DRAINED is measured from the WAIT_DRAINED start, as b45 did, and kept
separate. STOPPED is ranked separately (candidate 7 applies only to it).

Minimum for a decision:

- **At least 10 unperturbed DOMAIN recalls** whose rows are all `joined`
  (so 30 non-STOPPED ACK rows, the sign test's n below, and 10 STOPPED
  rows). r40's bootstrap and T1-T4 windows gave 15 DOMAIN recalls; 10
  leaves room for perturbed and incomplete ones. The 2 ALL recalls are
  reported but not needed.
- **At least 2 dirty recalls** from the step with complete rows.
- **At most 10 % of daemon rows `inconsistent`** (sum check below).

If any minimum is missed, the run is **insufficient**: no route is chosen,
and the next step is one more diagnostic window on the same candidate and
fill (a reviewed delta only), never a T5 run.

The sum check: for each non-STOPPED row, the stages below must add up to
the phase interval within 10 ms. A row that misses by more is
`inconsistent`; more than 10 % such rows means the fields are wrong, and
the run stops ranking until the field definitions are checked against the
code.

Stages per ACK phase row (daemon fields from c45; all daemon times are
offsets from the recall's start on the controller clock, like `at_us`;
the follow-up checks that on a real OBSERVE fixture):

| Stage | From | To | Fields |
|---|---|---|---|
| A, previous reply tail | phase start | previous ACK's `read_us` | previous row's `published_us`, `read_us` |
| B, delivery | phase start | the participant's poll row `at_us` for this phase | `polls` (domain, phase, sequence, `at_us`); exporter `wait_event` |
| Gate | phase start | `max(A, B)` | the guest's single event worker can start only after both |
| C+D, guest and exporter | gate | `arrive_us` | guest `queue_us`, `stop_wait_us`, `ack_send_us`, `ack_reply_us`; exporter holds and refusals (f45) |
| Transfer and lane | `arrive_us` | `start_us` | `accept_us` in between |
| Entry | `start_us` | `recv_us` | `beginJob`, `admitMapping` |
| Prepare | `recv_us` | `recv_us + prepare_us` | `probe`, `probes`, `refresh_wait_us`, `probe_us` |
| Check | | | `check_us` (pre-c45 field) |
| ACK save | | | `save_us`, `save_encode_us`, `save_write_us`, `save_bytes` |
| Rest | | ACK `at_us` | residual: Exchange, `TryLock` retries (`retries`), `recordAck` |

Ranking rule: a stage's **share** is its median over the joined non-STOPPED
rows divided by the median phase interval. Stage X ranks above stage Y
when X > Y in at least 23 of 30 paired rows (a sign test, p < 0.01 at
n = 30; with more rows, the same 77 % fraction). Shares within 10 % of
each other with no sign-test result are reported as tied.

## 3. Joining the three sources

### Keys and clocks

| Pair | Key | Clock |
|---|---|---|
| Daemon records ↔ daemon timings | record `id` and `seq`; ACK rows by `ack` index, phase rows by `phase` index | same |
| Daemon ↔ guest | `(session UUID, sequence)`: the guest record's `sequence` is the host event sequence, as in the daemon's ACK rows. Event names map STOPPED↔RECALL, INSTALLED_DRAIN↔INSTALL_DRAIN, DRAINED↔`event=INSTALL_DRAIN ack=DRAINED`, INSTALLED_FINAL↔INSTALL_FINAL, REOPENED↔REOPEN | guest `CLOCK_REALTIME` vs f3; offset estimated below. Guest durations (`queue_us`, `stop_wait_us`, `ack_*_us`) need no offset |
| Daemon ↔ exporter | ACK rows: guest `cell` plus session; polls: domain plus `at_us` | both f3 `CLOCK_REALTIME`: a daemon time is the recall's `started_utc` plus the offset |
| Exporter session index ↔ session UUID | derived, not assumed: the exporter's `session` is an index (0-15). The join tool maps it from rows whose guest cell number matches exactly one daemon ACK row of one session within 50 ms, and accepts the mapping only after 3 consistent matches and no contradiction | |

### Guest clock offset

The offset θ = guest clock minus f3 clock is bounded by the joined pairs
themselves, without trusting either NTP:

- The guest receives the event after the daemon answered the poll:
  `guest arrival_real_us − θ ≥ f3 poll time`, so θ ≤ `arrival_real_us −
  poll time` for every joined event.
- The daemon receives the ACK after the guest sent it: `f3 arrive time ≥
  guest send time − θ`, so θ ≥ `guest send time − f3 arrive time`, where
  the guest send time is `arrival_real_us + ack_send_us`.

θ lies in [max of the lower bounds, min of the upper bounds]. Accept it
when the interval is at most 20 ms wide and non-empty. An empty interval
means a join or a field is wrong: every cross-clock interval is then
reported as unknown and the row stays usable only for single-clock stages.
`chronyc tracking` on Rocky (saved with each guest read) and f3's NTP state
are recorded as a cross-check, not used to compute θ. The guest's tick
ratio line (fv4) stays as in r40.

### Missing rows

| Source | How a gap shows | Rule |
|---|---|---|
| Daemon records | `seq` not contiguous across consecutive OBSERVEs, or `total` minus the records held larger than the ring holds | any gap: the missing recalls are listed as `unjoined`; a gap inside a case window is a finding against the read points |
| Daemon timings | `oldest_seq` above the first record `seq` since the previous read, `omitted` > 0, or an entry missing for a record | listed `unjoined`. 64 KiB holds 8 three-domain recalls and more DOMAIN ones (c45); T1 had 8 recalls in r40, so the per-case read keeps up. A shortfall shows here, never silently |
| Daemon rows | an ACK row without the transport times (`arrive_us`, `start_us`, `published_us`, `read_us`): a direct `Execute` or a restored cell | `unjoined` for stages that need them |
| Polls | `polls_dropped` > 0 | stage B unknown for that recall |
| Exporter | `generation` mismatch (re-read once); `n` gaps in `long_hold`, `order_hold` (newest 32) or `wait_event` (newest 64) | the counters still hold; the events are `unjoined` |
| Guest | `records=N` across reads (ring of 128, `n` gaps), `failed` > 0, fewer than 5 records per participant per completed recall (4 events + DRAINED) | missing records `unjoined`; `failed` is a finding |

Every row ends in exactly one class: `joined`, `unjoined` (a source lacks
it), `perturbed` (an OBSERVE overlapped its recall) or `inconsistent`
(the sum check failed). The record prints the count of each class per
source before any ranking.

## 4. Each candidate: confirm, exclude, next step

Written before the run. "Median" and "p90" are over joined non-STOPPED ACK
rows unless the row says otherwise. Thresholds: **confirmed** as a main
cause at a median of at least 0.25 s or at least 25 % of the median phase;
**excluded** at a p90 of at most 50 ms; anything between is **minor** and
only ranked.

| # (e45) | Candidate | Confirms | Excludes | If confirmed | If excluded |
|---|---|---|---|---|---|
| 1 | Probe slower in a recall, or two probes per Prepare | `probe_us + refresh_wait_us` median ≥ 0.25 s; or `probes` = 2 in ≥ 25 % of rows; compare `probe_us` with the OBSERVE-only mean (`probe_us` / `probes` delta at quiet points) | p90 of `prepare_us` ≤ 50 ms and `probe` = `REUSE` or `probe_us` ≤ 50 ms | A fix task: a persistent observer channel to the guest, so a fresh observation needs no new SSH session. Never a wider reuse window or a skipped probe (b45). If `probe_us` in a recall is much above the quiet-point mean, first find what loads the guest | Drop it; b45's hypothesis is refuted |
| 2 | Durability and verification per native cell | `(start_us − arrive_us) + (recv_us − start_us) + save_us + check_us + rest` median ≥ 0.25 s | that sum's p90 ≤ 50 ms | A daemon task: count and time transport commits per cell (not in c45), then cut the per-cell commits | Drop it |
| 2a | ACK and advance saves at T5 size (dirty recalls) | `save_us` median in the dirty recalls ≥ 0.1 s, or any save other than the one that first stores a cut with `save_bytes` > 1 MB (c45 then did not take the cuts out of the rewritten value on the lab) | every save except the cut-storing one has `save_bytes` < 1 MB and `save_us` ≤ 50 ms | Back to c45: the lab disk (`save_write_us`) or the encode (`save_encode_us`) says which | c45 works on the lab; record it |
| 3 | Previous ACK's reply tail | stage A median ≥ 0.25 s, and A > B in the sign test (A gates) | A p90 ≤ 50 ms | A daemon task on `finishMapped`/`ProduceMapped` and the exporter's read-out; `published_us` vs `read_us` says which side | Drop it |
| 4 | Event delivery (VIEW_WAIT reposts) | stage B median ≥ 0.25 s, and B > A in the sign test | B p90 ≤ 50 ms (the 67 ms repost cadence alone makes this unlikely; then it is minor) | An exporter task on the repost loop (cadence, worker tick), with `wait_event` `polls` and `wait_repost_late` | Drop it |
| 5 | Exporter mutex contention | `(mutex_refused_send + mutex_refused_fetch) × 11 ms`, per phase over the run, ≥ 0.25 s; or `mutex_hold_worker` p90 ≥ 50 ms with `ledger_fsync_*` most of it | refusals × 11 ms per phase ≤ 50 ms | An exporter task: take the snapshot fsyncs and the FUSE write out from under the endpoint mutex | Drop it |
| 6 | Guest-order hold (1000 ms) | `order_hold_end_expired` > 0, or an `order_hold` event of ≥ 0.25 s inside the C+D window of a phase ≥ 1.5 s | `order_hold_started` = 0, or every hold ≤ 50 ms | An exporter task: why a lower guest cell is missing (the event's `guest_cell` names it); a tail cause, so it changes the p90, not the median | Drop it |
| 7 | STOPPED quiesce wait (RECALL only) | in STOPPED rows, `stop_wait_us` median ≥ 50 % of (STOPPED median − non-STOPPED median); r40's gap was about 0.27 s | `stop_wait_us` p90 ≤ 50 ms | A guest task: which in-flight view users hold `view->active`, then decide; never a deadline first | Drop it |
| 8 | Controller `TryLock` contention | `retries` ≥ 1 in ≥ 25 % of rows and the retried rows are slower by ≥ 0.1 s in median | `retries` = 0 in every row | A daemon task on `c.mu` hold times under polls | Drop it |
| 9 | Guest kernel work | `queue_us` plus executor work (`ack_send_us − queue_us`, minus `stop_wait_us`) median ≥ 0.25 s | p90 ≤ 50 ms | A guest task (profile the executor) | Drop it |
| 10 | Phase advance (event build, advance save) | phase row `save_us` + `issue_us` median ≥ 0.1 s | ≤ 50 ms p90 (r40: 1.6-31.9 ms per transition) | With 2a | Drop it |
| 11-13 | BLOCKED resends, probe retries, journal index overflow | `blocked` > 0, `probe_retries` > 0, journal frames > 65536 | all 0, as in r40 | Each its own task | Stay excluded |

### Without f45

If the candidate lacks f45, stage C+D is one joint stage (gate to
`arrive_us`), and candidates 5, 6, 7 and 9 cannot be told apart. They are
then attributed only by elimination: if C+D's median is at least 0.25 s,
the outcome is "guest or exporter, unresolved", and the next step is f45
in a candidate plus one more diagnostic window, **never** a deadline.

### Unexplained remainder

If after all confirmed stages more than 0.25 s of the median phase is
unattributed (the residual "Rest" or a joint stage), the run does not choose
a route on that part: the next step is a field for that gap, as e45 did,
not a guess.

## 5. The T5 route

Written before the run. Inputs:

- **R**, the measured cost per 4 dirty pages: the step's wall time from
  its first dirtying call to its `MS_SYNC` return, divided by 16 and
  multiplied by 4. Measuring per page, not per recall, keeps the
  projection right whatever the kernel's real batching is; the dirty
  recalls per page are reported beside it.
- **P = 256 × R + 64 × r + a**, the projected T5 time, where r is one
  64 KiB cross-domain `pread` (from the step's read-back) and a the
  admission (r40: up to 9.7 s).
- **G**, the guest side's share of the median phase: stages C (and 7, 9)
  with f45; C+D without f45.

| Outcome | Route |
|---|---|
| Insufficient or inconsistent data | None. Repeat the diagnostic. |
| G ≥ 25 % | **Investigate the guest first** (candidate 7 or 9, or C+D unresolved). No deadline is chosen while the guest side is the main cost (Paul's annotation, 2026-12-16). |
| P with the confirmed fixes removed (their medians subtracted per phase) ≤ 230 s | **Fix.** File the fix tasks for the confirmed candidates, build a new candidate, and measure again with the same diagnostic before any T5 fill. T5 can then run as an ordinary case. |
| P ≤ 900 s (with 25 % margin: P × 1.25 ≤ 1,125 s, the r39 spare after a full matrix) and no fixable candidate is confirmed | **Reviewed T5-only deadline** (finding T5-945-1) in `guest.py` and `controller.py`, and the T7early gate check from T5-replan before T5 is put in a full matrix. |
| P × 1.25 ≤ 1,850 s (option D's smaller slot) | **Option D** with a T5-only deadline in its own fill (T5-replan's decision stands). |
| P × 1.25 > 1,850 s | Nothing fits: **fix first** is mandatory. No T5 run. |

When two rows apply, the earlier one wins (fix before deadline, deadline
before option D). The decision is recorded on the task and in the d45
record, with the numbers that chose it.

## 6. Pre-window checks

All before the candidate is pinned or in the sheet's early phases; each
has a pass rule.

1. **f45's guest file on a real boot (never done).** In Phase 9, after the
   existing checks: `sudo cat /sys/kernel/homelabfs/recall_timing_v1`.
   Pass: the file exists (0400 root), the first line starts with
   `hfs_recall_timing_v1 records=`, the last line is `end records=N` with
   the same N, `failed=0`, and the records include the two bootstrap
   recalls' events (N ≥ 10 for two DOMAIN recalls with one participant).
   On a miss: the run continues (T1-T4 and the daemon fields still count
   for d45), the miss is a finding against f45, and the route rules use
   [Without f45](#without-f45).
2. **The exporter file.** After READY in Phase 8: `doas -n cat
   $R/runtime/owner/forwarder/timing | wc -c` is 32768, and the
   generations match. On a miss: as in 1, for candidates 5 and 6.
3. **FreeBSD native-verify and the bhyve build of the f45 exporter.**
   `native-verify.sh` on f3 and the exporter's bhyve build pass before the
   candidate is pinned (f45 lists both as not done). Without them, the
   candidate does not carry f45.
4. **The ELRepo-bound guest kernel build with f45** (`tools/integration/artifacts`),
   two builds at the same O path identical, as every candidate so far.
5. **Rocky's update of 2026-12-17 00:55** (glibc 2.34-290.el9_9.3 with
   devel, headers and static; expat; golang 1.27.5-1; kernel 741.35.1,
   podman 5.8.5-6 and crun 1.29.1-1 unchanged):
   - Phase 1's dnf facts: the newest transaction is no longer r40's #81.
     The fill records the new number and package list, and the nightly
     gate must say GO on it.
   - `needs-restarting -r` lists glibc. The window's own reboot (into the
     hfs kernel, then back to stock in Phase 12) loads the new glibc. Phase
     12 adds `rpm -q glibc golang` and `needs-restarting -r` (rc 0 expected)
     to the final state.
   - `pod_fixture.py` pins Python's closure by SHA-256, `libc.so.6`
     included. T7 is not in this run, so the pod lines (Phase 3 preflight,
     PM check) are dropped from the sheet. If the fill keeps any pod line,
     its pins and the PM prediction are recomputed from Rocky's new facts.
   - Rocky's Go: no candidate input, fill helper or pin in this repository
     depends on it (`grep -rni golang` over `tools/lab` and the r40 fill:
     no hit; the daemon is built for f3 and the kernel on the workstation).
     The fill review confirms this for its own pins.
   - `guest.py` runs under Rocky's `python3` (glibc through `ctypes`):
     nothing pinned, but the harness sweep's guest probe hash is checked on
     run day as usual.
6. **The harness change is merged and reviewed** (next section), and its
   tests pass, before the fill is written.

## The harness change (follow-up task)

Not written here. Specified exactly so the follow-up is small and its
review can check it against this list. Each guard has a negative test.

### `tools/lab/retained9p/guest.py`

- `DIAGNOSTIC_VERSION = "homelabfs-retained9p-diagnostic/1"`.
- `DIAGNOSTICS = {"mapped-dirty-16": mapped_dirty_small}`, a dict separate
  from `CASES`. `DIAG_PAGES = 16`. The file is `PAYLOAD` (4 MiB) long.
- `request_kind` returns `"diagnostic"` for a request with a `diagnostic`
  key and no `case` or `step` key. A request with `diagnostic` and `case`,
  or `diagnostic` and `step`, is refused (`Refused("one request kind")`).
- `admit_identity`'s `known` check accepts `diagnostic in DIAGNOSTICS`.
  The `seconds` bound stays 180..240.
- `run_case` is not used: a new `run_diagnostic` calls the function and
  never `Retention.retain()`. No retention record, no token, no unlink.
- The leaf is `diagnostic-mapped-dirty-16`, never a case leaf.
- The terminal is `action: "diagnostic"`, `diagnostic: "mapped-dirty-16"`,
  `payload_retained: false`, `payload_released: false`,
  `acceptance: false`, `zq3: false`.
- Tests: the terminal fields; no token on stdout; a mixed request refused;
  an unknown diagnostic refused; `mapped-dirty-16 not in CASES`.

### `tools/lab/retained9p/controller.py`

- `DIAGNOSTICS = ["mapped-dirty-16"]`, disjoint from `CASES` and
  `DEFERRABLE` (a test pins both).
- New subcommand `diagnose --name mapped-dirty-16`, allowed only when:
  1. the plan's `deferred` holds `mapped-pressure` (so T5 is declared not
     run in the same plan);
  2. every planned case is `released`;
  3. no lifecycle step has an intent in the journal;
  4. no diagnostic was dispatched in this run (once, never replayed; an
     uncertain dispatch stays uncertain, as for steps).
- It uses the existing intent journal before SSH and the step's deadline
  shape (`seconds` 240, dispatch bound 255 s).
- After a diagnostic intent exists: `next` and `lifecycle` refuse
  (`"diagnostic run: no further cases or lifecycle steps"`); `status` and
  `check` print `diagnostic: {"name": ..., "state": ...}` and
  `zq3_counts: false`; `syscall_batch_success` is computed exactly as
  before, from the cases only; T5 stays listed in `deferred`.
- `check_resumed` refuses to credit any case from an earlier run whose
  state holds a diagnostic entry (fail closed: a diagnostic run's T1-T4
  never become resume credit).
- `validate_requests` refuses a plan whose `requests` name a diagnostic.
- Tests, each negative: `diagnose` without the deferral; before T4's
  release; after a lifecycle intent; a second time; `next` and
  `lifecycle` after it; resume from its state; a plan request naming it.

### `tools/lab/retained9p/correlate.py`

- `case` refuses a guest log whose terminal is `action: "diagnostic"`
  and any case name not in `CASES` (`"diagnostic output is not
  correlatable"`). `lost-reply` and `k04` refuse a run whose state holds a
  diagnostic entry. Tests for each.

### New: `tools/lab/retained9p/recall_timing_join.py`

- Offline, workstation only, like `correlate.py`: reads the saved OBSERVE
  replies, exporter timing copies and guest timing copies (each named with
  its SHA-256), and the sheet's OBSERVE client windows. It writes one
  exclusive 0600 JSON record and a text table.
- It implements sections 2 and 3 of this plan: row classes, the sum check,
  θ, the stage table, the sign test, the candidate verdicts of section 4
  and the route inputs R, P and G of section 5. It prints the route the
  rules select; the record states it is a diagnostic.
- Its record has `version: "homelabfs-d45-recall-timing/1"`,
  `diagnostic: true`, `acceptance: false`. `controller.py` and
  `correlate.py` never read it (a test greps both for the version
  string).
- Tests: fixtures built from c45's and f45's test outputs (their field
  names); a missing `seq`, an `omitted` > 0, a generation mismatch, a
  guest `n` gap and an empty θ interval each produce the right class; a
  fixture with known stage times yields the known ranking and route.

### Sheet and records (fill work, listed for the fill review)

- The `diagnose` line, its `gbudget diag` gate (charge 255 s) and the
  extra reads of section "Where the reads go".
- The record directory and title rules of section "The run".
- No `next` after T4's release, no lifecycle lines, no T6-T8 lines.

## Decisions taken (Paul's rule of 2026-12-15: safest default, recorded)

- **A separate request kind, not a sixth case or a smaller T5.** A smaller
  `mapped-pressure` would invite being read as T5; a distinct kind with
  its own version and refusals cannot be.
- **The step runs in a diagnostic run with T6-T11 out of scope.** Running
  it after T4 in a full-matrix run could block both sessions before T6-T11;
  running it after T9-T11 is impossible (T10's FENCED restart). Smallest
  scope.
- **16 pages, 4 MiB file.** Smallest count that still gives two or more
  dirty recalls under any plausible batching, at T5's ledger size.
- **No OBSERVE inside a case.** Each OBSERVE probes under the lock being
  measured.
- **θ from the data, NTP only as a cross-check.** The join key does not
  need a clock; only cross-clock stage lengths do.
- **f45 not required.** If it misses the candidate, d45 still runs; the
  route rules then forbid a deadline on an unresolved guest-or-exporter
  stage.
- **No resume credit from a diagnostic run.** Fail closed.
- **The record is not a zq3 run record** and states the high-water mark did
  not move.
- **Branch:** this cloud session may push only
  `claude/d45-recall-timing-plan-ybdarr`, not `d45-recall-timing-plan`.

## Not done here

- No fill, no candidate pin, no harness or helper code (follow-up task).
- c45 and f45 are not merged; the field names are taken from their
  branches as of 2026-12-17 and must be rechecked when they merge.
- Whether OBSERVE's `recall_timings` offsets share the records' time base
  is read from c45's note, not from a real reply; the join tool's first
  fixture from a real OBSERVE checks it.
