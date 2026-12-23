# Recall timing diagnostic: the plan (task d45, plan only, round 5)

> **2026-12-17:** 9p, the custom kernel and zq3 are frozen. The guest path is now
> [local NFS](../NFS-guest-path.md). Text about 9p below is history until task
> `c55` has aligned it. Open no zq3 window from this document.
> Task `d55` removed the code from `main`; find it at the tag `last-9p`.

Status: plan, 2026-12-17, cloud container (`uname -n`: `vm`). No lab
access, no fill, no candidate pin, no fill helper or harness code changed.
Round 1 based on `origin/main` `dee6023`; round 2 merged `origin/main`
`23553b2` (f45 merged) and plans the OBSERVE cadence around c45's round-2
timings section (c45 head `75ffbb6`). Round 3 fixes review round 1
(`origin/claude/review-task-d45-5uxlnz`, `REVIEW-d45.md`, `b57974f`):
an entry without its record is evicted, not inconsistent; field checks
that can fail replace the sum check; a `diag` guard-budget step; and the
review's nine notes. Round 4 fixes review round 2
(`origin/claude/d45-review-round-2-tjzalo`, `REVIEW-d45-r2.md`,
`bd2dc00`), checked against c45 at `75ffbb6`: Rest is defined from the
code and has no upper bound, and k counts only the recalls that start
while the pages are being dirtied. Round 5 fixes the second review round
2 (`origin/claude/d45-review-round-2-e4n0jl`, `REVIEW-d45-r2.md`, on
`6e07071`): a step seq evicted from the records section is its own class
in the completeness count, k from the held records is a lower bound with
P computed on the safe side, `RELEASE_RESERVATION` counts as a dirty
round, k below 2 is insufficient, and the review's other notes; it merges
`origin/main` with c45 merged. The harness change this plan needs is
specified in [The harness change](#the-harness-change-follow-up-task) and
left to a follow-up task. The plan and that code are reviewed before the
candidate is pinned.

h45 (2026-12-17, cloud container `vm`, branch
`claude/h45-harness-change-fdrr2j` on `origin/main` `e35a8324`) implements
the harness change. Review round 1 (`origin/h45-review-1`, `REVIEW-h45.md`)
was BLOCKED on the route rule, and its findings are fixed; round 2 is
pending, and so is the d45 fill. Where the
spec was ambiguous or did not match the code, h45 took the safest default
and fixed the text below; see [h45: implementation
decisions](#h45-implementation-decisions).

n45 (D45-1): in zq3-d45-1 the step's 4 MiB ftruncate got ENOSPC: released
T1-T4 still charge 4,199 logical bytes. See [D45-1-enospc.md](D45-1-enospc.md).
Rule: every new lab step is rehearsed off-lab at the exact runtime spec, with
the preceding cases' files present, before it may enter a fill
([Test-automation.md](../Test-automation.md#off-lab-rehearsal-of-every-new-lab-step-n45)).

Inputs: [T5-lab-timing.md](T5-lab-timing.md) (b45 Part B, r40's recall
times), [T5-speed-profile.md](T5-speed-profile.md) (b45 Part A),
[Recall-phase-trace.md](Recall-phase-trace.md) (e45's ranked candidates),
[T5-replan.md](T5-replan.md) (option D), the
[r40 record](results/20261216-zq3-r40/README.md), and:

- c45, **merged on main** (`d4bb73b`, second parent `75ffbb6`; the
  reviewer found `internal/viewcontrol` and `internal/guestbridge`
  unchanged from `75ffbb6`),
  [C45-retained-cut-store.md](C45-retained-cut-store.md) ("Timing fields"
  and "Two sections and their bounds"): the daemon's
  `controller.recall_timings` OBSERVE section and the per-record `seq`.
- f45, **merged on main** (`2f027b7`,
  [Exporter-guest-timing.md](Exporter-guest-timing.md)): the exporter's
  `forwarder/timing` file and the guest's
  `/sys/kernel/homelabfs/recall_timing_v1`.

c45's field names are the ones at `75ffbb6`, which is what main carries.
If a later change renames a field, the follow-up task updates this plan in
the same change as the join tool.

## Short answer

- **One diagnostic window, never a T5 run.** On the candidate that carries
  c45 and f45 (f45 is on main), run T1-T4 exactly as r40 did (T5 declared
  `deferred`), then one new diagnostic step, `mapped-dirty-16`: m0 maps a
  4 MiB file and dirties **16 pages** (four batches of `Reservations` 4),
  `msync`, `fsync`, and m1 reads those 64 KiB back. Then Phase 11 and 12.
  No T6-T11, no lifecycle steps. Expected guard use: T1-T4 by about
  + 1255-1447 s (r39, r36), the step charged 425 s (dispatch, two OBSERVEs, two reads).
- **The step cannot count as T5 or as a zq3 pass.** It is a separate
  request kind with its own version, it is not in `CASES`, it retains no
  payload and emits no token, the controller allows it only after T4's
  release in a plan that defers `mapped-pressure`, and afterwards refuses
  `next`, `lifecycle` and resume credit. `correlate.py` refuses it. The
  record is not a `zq3-rN` record. Each guard has a negative test.
- **Data, read only when no recall is open.** OBSERVE is read only at the
  sheet's existing case boundaries (baseline, retained, post-release) plus
  one before and one after the step. c45's `recall_timings` section is
  bounded (64 KiB, newest entries kept and listed oldest first, about 8
  three-domain entries, fewer when
  the rest of the reply is large), while the records section keeps every
  recall at the pre-c45 capacity. So each recall's timings are taken from
  the first quiet read after it, every read logs the section's effective
  capacity, and every recall that lost its timings is named by `seq`
  ([OBSERVE cadence](#observe-cadence-and-the-bounded-timings-section)). The exporter and guest files are read right after each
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
  `unjoined`, `perturbed`, `fence` or `inconsistent`, and only `joined`
  rows rank.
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
| Candidate | The first candidate built with c45. f45 is merged on main, so the same candidate carries it (a new exporter and a new guest kernel). If f45's parts fail their pre-window checks (native-verify, bhyve build, kernel build, or the Phase 8/9 file reads), d45 does not wait: it runs with what works, and the route rules below treat stages C and D as one stage (see [Without f45](#without-f45)). |
| Plan | The r40 batch plan shape: T5 `mapped-pressure` in `deferred`, T1-T4 in order, then the diagnostic step `mapped-dirty-16` after T4's release. No lifecycle step. T6, T7, T8 and T9-T11 are **not in scope** and are recorded as "not in scope of this run", never as fail or pass. |
| Why T1-T4 | They are the "normal recalls" the task asks for (r40: 13 DOMAIN and 2 ALL recalls in T1-T4, plus 2 DOMAIN recalls at bootstrap), they need no new code, and the batch order requires them before anything mapped. |
| Why 16 pages | Smallest count that gives more than one dirty recall even if the kernel batches differently than modelled: about 3-4 rounds at the modelled one round per batch of 4 (the first batch may need no drain round), and still at least 2 if the kernel batches 8. At 4 rounds it fits 240 s even at 3x r40's per-recall time (4 × 6.4 s × 3 = 77 s, plus admission about 10 s). At one recall per page (16 × 6.4 s = 102 s) it fits at r40's speed but not at about 2.3x with drains added; that outcome is written down in [If the step hits its alarm](#if-the-step-hits-its-alarm). |
| Deadline shape | The step uses the **case** maximum, `seconds` 240 and dispatch bound 255 s, not a lifecycle step's `STEP_SECONDS` 180 and 195 s: it may need 16 recalls. |
| Why a 4 MiB file | T5's save cost comes from source cuts that carry the file's 4 MiB payload (Part A). A 64 KiB file would measure a different ledger. The file is `ftruncate`d to 4 MiB as in T5, and only pages 0-15 are written. |
| Guard budget | T1-T4 gates as in r40; one new `gbudget diag` gate, a new `diag` step in `guard-budget.py` (it refuses unknown steps today), charging **425 s**: the dispatch bound 255 s, the OBSERVEs before and after at 55 s each (be4), and 60 s for the exporter read (`timeout 15`) and the guest read (`timeout 45`). Phase 11 reserve unchanged. |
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
| Phase 11, after the runtime's SIGTERM and before the guest powers off | existing final OBSERVE (before the SIGTERM, as now) | read (`doas -n cat`, one read of 32768 bytes) | **last read** (the ring survives until reboot, not after it) |
| Phase 11, after the exporter stopped | none | final read (the file keeps its last write) | gone |

The Phase 11 reads run **after** the runtime's SIGTERM: nothing needs
them earlier (the guest ring lasts until the reboot, the exporter file
keeps its last write), and after the SIGTERM they cannot use the guard's
300 s Phase 11 reserve. Each has its `timeout` (15 s, 45 s).

Each read is saved with the f3 `date` before and after it (exporter, f3
local) or with `chronyc tracking` output taken in the same SSH session
(guest). The exporter read uses the single-read rule of f45: `cat` or
`dd bs=32k count=1`, then the `generation=G` / `end generation=G` check,
and one re-read on a mismatch. The Phase 11 tar copy of the exporter file
is **never** used: f45 says equal generations do not prove an intact
copy, and the plan already reads the file with `cat` after the exporter
stopped.

Why at these points: each OBSERVE runs one `Admission.Refresh`, a full
guest probe that takes `refreshMu`. An OBSERVE during a recall would make
an ACK's `Prepare` wait (`refresh_wait_us`) and so measure the
diagnostic, not the recall. The guest read is an SSH session to Rocky,
which costs guest CPU, so it also stays at quiet points.

### OBSERVE cadence and the bounded timings section

What c45 round 2 gives (branch `75ffbb6`):

- **Records** (`controller.recalls`): every recall's record with the
  pre-c45 fields plus `seq` (1 for the controller's first recall; `total`
  is the newest one's seq). Bounded at 32 KiB as before: 20 DOMAIN,
  13 two-domain or 10 three-domain records.
- **Timings** (`controller.recall_timings`): one entry per ring record,
  named by `id` and `seq`. It keeps the **newest** entries that fit and
  lists them **oldest first** (`OldestSeq` is the first listed entry's
  seq), with `omitted` and `oldest_seq` (0 when empty). The join tool
  never reads position 0 as the newest. Its rows point at the record's phase and ACK rows **by
  index**, so a timings entry is usable only while its record is also in
  the same reply. The two sections are bounded **separately** (records
  32 KiB, timings 64 KiB), so a reply can hold timings entries whose
  records were already evicted; that is normal, not a contradiction.
  Bound: `min(64 KiB, 124 KiB − the rest of the reply)`.
  About 7.9 KB per three-domain entry (8 entries); zq3 has two domains,
  so its entries are smaller, but the plan does not count on that.
- A completed recall's timings do not change, except that **every** ACK
  row's `published_us` and `read_us` are resolved at copy time (per row,
  after that ACK was recorded); at a quiet point they are all set.

**Planning capacity.** The plan assumes **K = 6 entries** per read (8
minus a margin for a large lease or admission section). The number that
matters is how many recalls *start* between two consecutive reads. In
r40, by start time against the case windows, no interval between the
sheet's existing reads held more than 4 (T1: 3 in the case body, 3 in the
release, one of them, 19:37:27, within seconds of the retained OBSERVE
at one-second resolution, so possibly `perturbed`; T2: 2 and 2, one of
them ALL; T3 and T4 fewer). So the existing
case-boundary reads keep up with a margin, and **no OBSERVE is added
inside a case or a release**: there is no quiet point there, and an
OBSERVE inside a recall perturbs it.

**The diagnostic step can exceed K.** At the modelled one recall per 4
pages it starts about 4 dirty recalls; at one per page it would start 16,
more than K and, with the step's other recalls, more than the records
section's 13 two-domain records. That is accepted, not split into several
dispatches. What it costs, as section 5 defines it:

- R is W's length (guest monotonic time) per completed dirty round, and
  k comes from the **held** records, so evicted step seqs make k_held a
  lower bound on the true k. Evicted seqs are their own class in the
  completeness count (`record evicted`, unclassified). P is computed on
  the safe side: for k_held ≥ 4 it does not depend on k at all
  (P = 64 × W + 64 × r + a); for k_held < 4 it uses k_held, which gives
  the larger P. The `total` delta is only the completeness check, never
  the source of k.
- The newest timings entries are kept, but after the step the newest
  recalls are the ones after W (the `fsync`, m1's open and read-back, the
  closes and the exit's releases). At K = 6 these can push the dirty
  rounds' timings out. The post-step read is therefore **not** promised
  2 dirty recalls with complete timings. If it holds fewer, the run is
  **insufficient** (section 2's minimum, fail closed), not wrong; the
  next step is the one in [If K_eff is small](#if-k_eff-is-small).

**Per read, the join tool logs** the whole reply's size, the records
section's seq range and `total`, the timings section's bytes, entry count,
`omitted` and `oldest_seq`, and the effective capacity K_eff (entries
held). The record prints this table for every read.

**Gap detection, per pair of consecutive reads i−1 and i** (same
controller: `total(i) ≥ total(i−1)`; a smaller `total` means a new
controller epoch, which d45 does not expect, and stops the join for that
interval with a finding):

1. The interval's recalls are the seqs in `(total(i−1), total(i)]`.
   Their count comes from `total`, so it is exact even if rows are
   missing.
2. A seq in that range with no record in read i: **record evicted**
   (the records ring wrapped). For T1-T4, `correlate.py`'s `new_recalls`
   gate already refuses that case; for the step it is only `unjoined`,
   and unclassified in section 5's completeness count.
3. A seq with a record but no timings entry, and `seq < oldest_seq(i)`:
   **timings evicted** (the interval exceeded K_eff). Listed by seq as
   `unjoined`; the record's own phase and ACK `at_us` still count for the
   phase totals, not for the stage split.
4. A seq with a record, no timings entry and `seq ≥ oldest_seq(i)`:
   **timings missing**, a hole the section, which holds one contiguous
   run of the newest entries, should never have. A finding against c45; the interval's timings are `inconsistent`.
5. A timings entry whose record is not in the same reply: **record
   evicted**, `unjoined` **for that seq only** (its rows point at record
   rows by index, so they cannot be read). Expected with one-participant
   DOMAIN recalls: about 20 timings entries fit 64 KiB against 20 DOMAIN
   records in 32 KiB, and the post-step read's ring holds 17 recalls from
   bootstrap and T1-T4 plus 4-16 dirty ones. It never affects other seqs.
6. Self-checks of each read, real contradictions only: `oldest_seq`
   equals the first listed entry's seq and the smallest held seq; held
   entries have contiguous seqs (no hole at or above `oldest_seq`, rule 4);
   `omitted` equals the ring records the section left out (records ring
   count minus entries held). A failed self-check marks that read's
   timings `inconsistent`.
   These equalities assume a **quiet read**. c45 copies the records and
   the timings under separate `c.mu` acquisitions, so a recall that
   starts between the two copies shows as a timings entry whose seq is
   above the records' `total`, or as an `omitted` off by the recalls
   that started in between. Such a mismatch, explained by seqs above
   `total`, is **`perturbed`** (the read was not quiet), not a finding
   against c45.
7. A recall still open at read i−1 is taken from read i only. A recall
   held in both reads must agree on every field present in the earlier
   read; a disagreement is `inconsistent`.

Each recall's timings are taken from the **earliest read after its end**
that holds both its record and its entry.

#### If K_eff is small

If any read has K_eff below 4, or an interval
loses timings for more than one recall, the record says so. The
sufficiency rule of section 2 counts only recalls with complete timings,
so this can only make the run insufficient, never wrong. The next step
then is a c45 follow-up (for example an OBSERVE that returns the timings
section alone), not an OBSERVE inside a case.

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
- **At least 2 dirty recalls** from the step: k_held ≥ 2 (section 5),
  and at least 2 of the counted dirty rounds with complete rows (record
  and timings entry both held). With k_held below 2, R = W / k_held is
  never computed.
- **At most 10 % of daemon rows `inconsistent`** (field checks below).

If any minimum is missed, the run is **insufficient**: no route is chosen,
and the next step is one more diagnostic window on the same candidate and
fill (a reviewed delta only), never a T5 run.

Field checks (each can fail; they replace round 1's sum check, which was
true by construction because "Rest" was the residual). For each ACK row:

1. **Order:** `arrive_us ≤ accept_us ≤ start_us ≤ recv_us ≤ recv_us +
   prepare_us ≤ at_us`, and `at_us ≤ published_us ≤ read_us`
   (publication follows the recorded ACK; c45 resolves both per row).
2. **Every stage ≥ 0:** A, B, C+D, transfer and lane, entry, Prepare,
   Check, ACK save and Rest as defined in the table below.
3. **Controller work fits its window:** `check_us + save_us ≤ at_us −
   (recv_us + prepare_us)` (`at_us` is taken after the save,
   `ack_reply.go`); and `save_encode_us + save_write_us ≤ save_us`.
4. **Prepare's parts fit Prepare:** `refresh_wait_us ≤ prepare_us`, and
   with `probe` = `PROBE`, `probe_us ≤ prepare_us`.
5. **Rest ≥ 0**, with no upper bound. Rest is `at_us − (recv_us +
   prepare_us) − check_us − save_us`. From the code (c45 `75ffbb6`), it
   holds everything in the accepting execution between `recv_us` and
   `at_us` that is neither Prepare, `c.ack` nor `c.save`:
   - **pre-Prepare admission** (`Service.Execute` sets the receive time
     first, `service_execute.go`; then `admitExecution`):
     `Authenticate`, the command re-decode, `CheckScope`,
     `observeCommand`, and for a minor-4 mapped cell
     `Transport.admitMapping` (`mapping.go`), which waits for `t.mu` and
     runs `protectLocked` → `ledger.protect`, **a durable transport
     commit**;
   - after Prepare: `Execution.Check`, `CheckRequest`, the `TryLock`'d
     `acknowledge` up to `c.ack`, and `fenceBeforeACK`.

   It does **not** hold `recordAck`, which runs after `at_us` (`at_us` is
   the time after `c.save`, `ack_reply.go`), nor WouldBlock
   re-executions, which happen before the accepting execution's `recv_us`
   and fall in "entry". Rest contains a per-cell transport commit, so a
   slow commit (e45 candidate 2) makes it large. A large Rest therefore
   **counts toward candidate 2**, which sums it, and is never a reason to
   call a row `inconsistent`. Only a negative Rest is.
   - One legitimate large Rest is not candidate 2: `fenceBeforeACK` that
     fences and runs `c.progress` (with an advance save). It is not
     expected in d45. A row whose recall record shows `fenced`, or whose
     ACK caused the fence, is labelled **`fence`**, listed, and kept out
     of the ranking, so it is read as a fence and not as a wrong field or
     a slow commit.

A row failing any check is `inconsistent`. More than 10 % such rows means a
field does not measure what the plan assumes, and the run stops ranking
until the field definitions are checked against the code. Each failing
check is named in the record.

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
| Entry | `start_us` | `recv_us` | `beginJob` (one transport commit) and every execution before the accepting one (`retries`), each with its own admission |
| Prepare | `recv_us` | `recv_us + prepare_us` | `probe`, `probes`, `refresh_wait_us`, `probe_us` |
| Check | | | `check_us` (pre-c45 field) |
| ACK save | | | `save_us`, `save_encode_us`, `save_write_us`, `save_bytes` |
| Rest | | ACK `at_us` | `at_us − (recv_us + prepare_us) − check_us − save_us`: the accepting execution's pre-Prepare admission (with `admitMapping`'s `t.mu` wait and transport commit), `Execution.Check`, `CheckRequest`, `acknowledge` up to `c.ack`, `fenceBeforeACK`; not `recordAck`. Checked ≥ 0 only; counted in candidate 2 |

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
| Daemon records | a seq in `(total(i−1), total(i)]` with no record in read i | `record evicted`, `unjoined` (T1-T4: `correlate.py` already refuses the case; the step: unclassified, counted in section 5's completeness) |
| Daemon timings | a seq with a record but no entry: below `oldest_seq` is `timings evicted`, at or above it is `timings missing`; an entry with no record in the same reply is `record evicted`; failed self-checks (wrong `oldest_seq` or `omitted`, a changed field) | either evicted case: `unjoined` for that seq only; missing, a failed self-check or a changed field: `inconsistent` and a finding against c45. Rules in [OBSERVE cadence](#observe-cadence-and-the-bounded-timings-section) |
| Daemon rows | an ACK row without the transport times (`arrive_us`, `start_us`, `published_us`, `read_us`): a direct `Execute` or a restored cell | `unjoined` for stages that need them |
| Polls | `polls_dropped` > 0 | stage B unknown for that recall |
| Exporter | `generation` mismatch (re-read once); `n` gaps in `long_hold`, `order_hold` (newest 32) or `wait_event` (newest 64) | the counters still hold; the events are `unjoined` |
| Guest | `records=N` across reads (ring of 128, `n` gaps), `failed` > 0, fewer than 5 records per participant per completed recall (4 events + DRAINED) | missing records `unjoined`; `failed` is a finding |

Every row ends in exactly one class: `joined`, `unjoined` (a source lacks
it), `perturbed` (an OBSERVE overlapped its recall), `fence` (section 2,
kept out of the ranking) or `inconsistent` (a field check failed, a timings contradiction, or for the step a failed
completeness or clock-identity check, section 5). The record prints the count of each class per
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
| 2 | Durability and verification per native cell | `(start_us − arrive_us) + (recv_us − start_us) + save_us + check_us + Rest` median ≥ 0.25 s (Rest carries `admitMapping`'s transport commit; `fence` rows excluded) | that sum's p90 ≤ 50 ms | A daemon task: count and time transport commits per cell (not in c45), and time `admitMapping`'s `t.mu` wait separately from its `protectLocked` commit (Rest holds both, so a large Rest may be contention, not commit cost); then cut the per-cell commits or the contention, whichever the split shows | Drop it |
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

f45 is on main, so this applies only if its parts fail their pre-window
checks or its files are unreadable in the run. Then, stage C+D is one joint stage (gate to
`arrive_us`), and candidates 5, 6, 7 and 9 cannot be told apart. They are
then attributed only by elimination (and, since h45, an `unknown` 5, 6,
7 or 9 bars the deadline and option D rows whatever C+D's median is; see
the h45 decisions): if C+D's median is at least 0.25 s,
the outcome is "guest or exporter, unresolved", and the next step is
fixing f45's part plus one more diagnostic window, **never** a deadline.

### Unexplained remainder

If after all confirmed stages more than 0.25 s of the median phase is
unattributed (a joint stage such as C+D), the run does not choose
a route on that part: the next step is a field for that gap, as e45 did,
not a guess.

## 5. The T5 route

Written before the run. Inputs:

- **The dirtying window W** = [end of the step's recorded `mmap` call,
  end of its recorded `MS_SYNC-diagnostic` call] (the exact call labels
  are fixed in [the harness change](#toolslabretained9pguestpy)).
  `guest.py`'s `emit` stamps every invoke and reply with
  `time.monotonic_ns()`, which on Linux is `CLOCK_MONOTONIC`, the clock
  of the kernel's `ktime_get_ns()` behind f45's header `monotonic_us`
  (patch 0004, `hfs_recall_timing_v1` header). The join tool maps guest
  monotonic time to guest realtime with the header pair (`realtime_us`,
  `monotonic_us`) of the **post-step guest read**, the nearest one after
  W (same boot), then to f3 time with θ (section 3), and compares each
  recall's start (`started_utc`) with W in f3 time. The `chronyc
  tracking` output saved with that read records the guest clock's skew
  (frequency and residual frequency, ppm); a realtime slew between W and
  the read is bounded by that skew times the time from W's end to the
  read, and is added to the boundary margin below. **Clock identity is
  checked, not assumed:** the post-step header's `monotonic_us` must lie
  after the step's last guest `monotonic_ns` stamp and within the f3 time
  from the step's end to the read's end plus 1 s. Otherwise the W mapping
  is unknown and the step's data is `inconsistent`: no route.
- **Dirty rounds:** a recall in W is a dirty round if its record is
  COMPLETED, its kind is `RELEASE` or `RELEASE_RESERVATION` (both are the
  all-domain drain a lease release starts: `RELEASE` with an active lease
  of the lineage, `RELEASE_RESERVATION` with an open reservation and no
  active lease; `tickets.go` `releaseNeedsRecall`, `recall_history.go`),
  and its scope is ALL. A recall in W of another kind or scope (for
  example `CALL_CONFLICT`, or a DOMAIN recall), or one not COMPLETED, is
  listed and **excluded** from k_held.
- **k_held**, the dirty rounds counted from the records held in the
  post-step reply. Records the section evicted cannot be classified, so
  k_held is a **lower bound** on the true k.
- **Recalls outside W are listed and excluded:** before W, the leaf
  and file create, the `ftruncate` and the `mmap` itself; after W, the
  `fsync`, m1's cross-domain open and 64 KiB read-back of m0's file, the
  closes and the process exit's releases. Each is listed with seq, kind,
  scope, start and duration; the read-back's recall time goes into r
  (below), never into R.
- **Boundary uncertainty:** a recall that would be a dirty round (a
  completed all-domain `RELEASE` or `RELEASE_RESERVATION`) whose start is
  within the margin of either end of W is `ambiguous`; any other recall
  there is `excluded` (h45 decisions, "Join tool, W's edge"). The margin is θ's interval width plus
  10 ms plus the slew bound above. An ambiguous recall is excluded from
  k_held, and R and P are also reported with it counted. Excluding it
  gives the smaller k_held and so the larger (or equal) P, the safe side.
- **Evicted step seqs:** a seq in the step's `total` delta with no record
  in the post-step reply is `record evicted` and **unclassified**: it may
  have been before W, a dirty round, or after W. They are counted, listed
  by seq, and never guessed into a class.
- **Completeness:** the `total` delta between the OBSERVEs before and
  after the step must equal k_held + excluded + ambiguous + evicted, each
  seq in exactly one class. Eviction therefore never breaks it. A
  mismatch (a held seq in no class or in two, or a record outside the
  delta's range) is a join-tool or field fault: the step's data is
  `inconsistent`, no route.
- **k_held < 2:** section 2's minimum is missed and the run is
  **insufficient**. R is not computed (no division by zero or by one
  round).
- **R**, the cost per completed dirty round: W's length in guest monotonic
  time (the page stores between `mmap` and `MS_SYNC-diagnostic` are not
  recorded calls; these two are the first and last) divided by k_held.
  Per completed round, not per page: with `Reservations` 4 the first
  batch may need no round, so a per-page figure would run up to 25 % low.
  R is also reported for k_held + evicted (all evicted seqs counted as
  dirty rounds, the most rounds the data allows) and with the ambiguous
  recalls counted.
- **Rounds for T5** = max(256, 64 × k), with k = k_held: the modelled
  one round per 4 pages, or more if the step shows more rounds per page.
- **P = rounds × R + 64 × r + a**, the projected T5 time, where r is one
  64 KiB cross-domain `pread` (from the step's read-back, including any
  recall it started) and a the admission (r40: up to 9.7 s). Since
  rounds × R = max(256, 64 × k) × W / k, P depends on k only below 4:
  - **k_held ≥ 4:** P = 64 × W + 64 × r + a, whatever was evicted (the
    true k is at least k_held, so also ≥ 4).
  - **2 ≤ k_held < 4:** P = 256 × W / k_held + 64 × r + a. The true k may
    be larger, which can only lower P, so k_held is the safe side.
  - The record prints P for k_held (used for the route) and for
    k_held + evicted (and with the ambiguous recalls), so the reader sees
    how much eviction could change it.
- **g45**: whether the candidate carries g45 (c45's follow-up on
  per-request copying and hashing of the 4 MiB payload,
  [Progress-report.md](../Progress-report.md)). It is recorded on the
  candidate and in the d45 record. Without g45, R includes cost g45 is
  meant to remove; if the dirty rounds' time outside the ACK phases (the
  DRAIN phase with its DRAIN_WRITEs, and the dirtying calls) is at least
  25 % of R, g45 counts as a **confirmed fixable candidate** for the
  table below, so no deadline or option D is chosen before g45 is
  measured.
- **G**, the guest side's share of the median phase: stages C (and 7, 9)
  with f45; C+D without f45.

| Outcome | Route |
|---|---|
| Insufficient data (a section 2 minimum missed, k_held < 2 included) or inconsistent data, or the step hit its alarm | None. Repeat the diagnostic (see [If the step hits its alarm](#if-the-step-hits-its-alarm)). |
| G ≥ 25 % | **Investigate the guest first** (candidate 7 or 9, or C+D unresolved). No deadline is chosen while the guest side is the main cost (Paul's annotation, 2026-12-16). |
| P with the confirmed fixes removed (their medians subtracted per phase) ≤ 230 s | **Fix.** File the fix tasks for the confirmed candidates, build a new candidate, and measure again with the same diagnostic before any T5 fill. T5 can then run as an ordinary case. |
| P × 1.25 ≤ 926 s (the lower end of T5-replan's 926-1128 s spare after a full matrix; so P ≤ 740 s) and no fixable candidate is confirmed (g45 included) | **Reviewed T5-only deadline** (finding T5-945-1) in `guest.py` and `controller.py`, and the T7early gate check from T5-replan before T5 is put in a full matrix. |
| P × 1.25 ≤ 1,850 s (option D's smaller slot) | **Option D** with a T5-only deadline in its own fill (T5-replan's decision stands). |
| P × 1.25 > 1,850 s | Nothing fits: **fix first** is mandatory. No T5 run. |

When two rows apply, the earlier one wins (fix before deadline, deadline
before option D). The decision is recorded on the task and in the d45
record, with the numbers that chose it.

### If the step hits its alarm

The step's guest alarm (240 s) or the controller's dispatch bound (255 s)
can end it before `MS_SYNC` returns, for example at one recall per page
and about 2.3x r40's per-recall time with drains. Written before the run:

- The controller records the dispatch as **uncertain** (never replayed);
  the guest terminal, if any, shows the `Deadline`. Nothing is retried.
- The file, the leaf and both sessions are **preserved** as they are;
  Phase 11 runs as the sheet says.
- **R is not computed:** W has no end, and the pages stored before the
  alarm are not recorded calls. The record gives the elapsed time from
  the `mmap`'s end to the alarm, k_held and the evicted seqs. P gets only
  a **lower bound**: 256 × the shortest held COMPLETED dirty round's own
  duration (from its record) + 64 × r + a, since every T5 round takes at
  least one such recall (r and a as measured, or 0 if the read-back never
  ran). With no held completed dirty round there is no bound.
- **No route is chosen.** The T1-T4 stage ranking still stands if its
  minimum was met. The next step is a fix task if the lower bound alone
  gives P × 1.25 > 1,850 s, otherwise a reviewed change to the step
  (fewer pages) and one more diagnostic window.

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

Implemented by h45 (see [h45: implementation
decisions](#h45-implementation-decisions)). It is specified exactly so the
review can check it against this list. Each guard has a negative test.

### `tools/lab/retained9p/guest.py`

- `DIAGNOSTIC_VERSION = "homelabfs-retained9p-diagnostic/1"`.
- `DIAGNOSTICS = {"mapped-dirty-16": mapped_dirty_small}`, a dict separate
  from `CASES`. `DIAG_PAGES = 16`. The file is `PAYLOAD` (4 MiB) long.
- `DIAGNOSTIC_FIELDS = (REQUEST_FIELDS - {"case"}) | {"diagnostic"}`, a
  closed key set like `STEP_FIELDS`. `request_kind` returns
  `"diagnostic"` only for `version == DIAGNOSTIC_VERSION` and
  `keys == DIAGNOSTIC_FIELDS` (`fd_attr` aside, as for the other kinds);
  everything else falls through to `Refused("request shape/version")`. So
  a request with `diagnostic` and `case`, or `diagnostic` and `step`, or a
  case or step version carrying `diagnostic`, is refused.
- Tests pin `DIAGNOSTIC_VERSION`'s string and `DIAGNOSTIC_FIELDS`'s exact
  set, and refuse each mixed shape above.
- `admit_identity`'s `known` check accepts `diagnostic in DIAGNOSTICS`.
  The `seconds` bound stays 180..240.
- `run_case` is not used: a new `run_diagnostic` calls the function and
  never `Retention.retain()`. No retention record, no token, no unlink.
- The leaf is `diagnostic-mapped-dirty-16`, never a case leaf.
- `mapped_dirty_small`'s recorded calls carry exactly these labels, in
  this order (the join tool finds W by the `mmap` and
  `MS_SYNC-diagnostic` labels below, so they are part of the interface): the leaf's own
  `mkdir-exclusive` and `open-leaf` (from `Probe.directory()`, as for every
  case; h45 fixed this list, which left them out), then
  `create-exclusive` (`dirty`), `ftruncate`, **`mmap`**,
  **`MS_SYNC-diagnostic`** (`view.flush`), `fsync-diagnostic`, then on
  m1 `open-cross-domain` and one `pread` of 65536 bytes. No other call
  is labelled `mmap` or `MS_SYNC-diagnostic`, and the page stores between
  them are not recorded calls (as in `mapped_pressure`, whose label is
  `MS_SYNC-full-canary`).
- `emit` keeps stamping with `time.monotonic_ns()` (`CLOCK_MONOTONIC`,
  the clock of f45's `monotonic_us`).
- The terminal is `action: "diagnostic"`, `diagnostic: "mapped-dirty-16"`,
  `payload_retained: false`, `payload_released: false`,
  `acceptance: false`, `zq3: false`.
- Tests: the terminal fields; no token on stdout; a mixed request refused;
  an unknown diagnostic refused; `mapped-dirty-16 not in CASES`; a run of
  `mapped_dirty_small` against a temporary directory emits exactly one
  invoke/reply pair labelled `mmap` and one labelled `MS_SYNC-diagnostic`,
  in that order, with the labels listed above in that order; `emit`'s
  stamp is `time.monotonic_ns`.

### `tools/lab/retained9p/controller.py`

- `DIAGNOSTICS = ["mapped-dirty-16"]`, disjoint from `CASES` and
  `DEFERRABLE` (a test pins both).
- A new optional plan key, `diagnostic`:
  `{"name": "mapped-dirty-16", "reason": "<printable, at most 512>"}`,
  in `OPTIONAL_PLAN_FIELDS`, so it is bound into the plan digest and a
  reviewed plan opts in explicitly. Absent, plan bytes and digest are
  exactly as before. Present, the plan must also defer `mapped-pressure`
  (refused otherwise), and `status`, `state` and `check` repeat it like
  the deferral.
- New subcommand `diagnose --name mapped-dirty-16`, allowed only when:
  1. the plan carries the `diagnostic` key with that name, and its
     `deferred` holds `mapped-pressure` (so T5 is declared not run in the
     same plan);
  2. every planned case is `released`;
  3. no lifecycle step has an intent in the journal;
  4. no diagnostic was dispatched in this run (once, never replayed; an
     uncertain dispatch stays uncertain, as for steps).
- It uses the existing intent journal before SSH and the **case**
  deadline shape (`seconds` 240, dispatch bound 255 s), not a lifecycle
  step's (`STEP_SECONDS` 180, dispatch 195 s).
- `lifecycle` refuses on any plan with the `diagnostic` key
  (`"diagnostic plan: no lifecycle steps"`, h45 review round 1).
- After a diagnostic intent exists: `next` and `lifecycle` refuse
  (`"diagnostic run: no further cases or lifecycle steps"`); `status` and
  `check` print `diagnostic: {"name": ..., "state": ...}` and
  `zq3_counts: false`; `syscall_batch_success` is computed exactly as
  before, from the cases only; T5 stays listed in `deferred`.
- `check_resumed` refuses to credit any case from an earlier run whose
  state holds a diagnostic entry (fail closed: a diagnostic run's T1-T4
  never become resume credit).
- `validate_requests` refuses a plan whose `requests` name a diagnostic.
- Tests, each negative: `diagnose` in a plan without the `diagnostic`
  key; a plan with the key but without the deferral; a plan whose key
  names an unknown diagnostic; `diagnose` without the deferral; before T4's
  release; after a lifecycle intent; a second time; `next` and
  `lifecycle` after it; resume from its state; a plan request naming it.

### `tools/lab/guard-budget.py`

- `STEP_SECONDS["diag"] = 425`: dispatch 255 s + 2 × 55 s OBSERVE (be4)
  + 60 s for the two timing-file reads (exporter `timeout 15`, guest
  `timeout 45`). `CHARGED["diag"] = ("diag",)`. No other step's charge or
  gate changes.
- Tests (in `test_guard_budget.py`): the value 425 and that it is at
  least 255 + 2 × 55 + 60; `diag` GO and STOP at its latest start
  (launch + 3300 − 425) and one second after; an unknown step still
  refuses; every existing step's latest start is unchanged.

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
- It implements sections 2 and 3 of this plan: row classes, the field
  checks,
  θ, the stage table, the sign test, the candidate verdicts of section 4
  and the route inputs R, P and G of section 5. It prints the route the
  rules select; the record states it is a diagnostic.
- Its record has `version: "homelabfs-d45-recall-timing/1"`,
  `diagnostic: true`, `acceptance: false`. `controller.py` and
  `correlate.py` never read it (a test greps both for the version
  string).
- Tests: fixtures built from c45's and f45's test outputs (their field
  names); a record-evicted seq, a timings-evicted seq, a timings hole
  above `oldest_seq`, a wrong `omitted`, a `total` that goes down, a
  recall whose fields change between reads, a timings entry above the
  records' `total` (`perturbed`), a step fixture with a read-back recall
  after W, a create recall before W, a `CALL_CONFLICT` recall and a
  DOMAIN recall in W (both excluded), a `RELEASE_RESERVATION` ALL recall
  in W (counted), a would-be dirty round at W's edge (`ambiguous`,
  excluded, both R values reported; any other recall there `excluded`), a slew bound that widens the margin, a step with
  evicted seqs (`record evicted`, unclassified; completeness holds; with
  k_held ≥ 4, P equals 64 × W + 64 × r + a with and without the
  evictions; with k_held = 3, P uses k_held and the k_held + evicted P
  is printed beside it), k_held = 1 and k_held = 0 (insufficient, no R),
  a held seq classified twice (`inconsistent`), a clock-identity check
  (the post-step header's `monotonic_us` must lie after the step's last
  guest `monotonic_ns` stamp and within the f3 time from the step's end
  to the read's end plus 1 s; a fixture outside it makes the step's W
  mapping unknown and the step `inconsistent`), a generation mismatch, a
  guest `n` gap, an empty θ interval, a timings entry whose record is
  not in the reply (`unjoined` for that seq only, the rest of the read
  still joined) and each field check (an order violation, a negative
  stage, `check_us + save_us` over its window, a negative Rest) each
  produce the right class; a large positive Rest stays `joined` and
  counts toward candidate 2; a fenced recall's rows are `fence`; a
  fixture with known stage times yields the known ranking and route.

### Sheet and records (fill work, listed for the fill review)

- The `diagnose` line, its `gbudget diag` gate (charge 425 s, from the
  `guard-budget.py` change above) and the extra reads of section "Where
  the reads go", each wrapped in its `timeout`.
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
- **f45 goes into the candidate** (merged on main). If a part of it fails
  its checks, d45 still runs; the route rules then forbid a deadline on an
  unresolved guest-or-exporter stage.
- **Planning capacity K = 6 timings entries per read, no mid-case
  OBSERVE.** r40's busiest interval between existing reads held 4
  recalls. The step may overflow K and the records section; that can
  cost the dirty rounds' stage split (then insufficient) and makes k_held
  a lower bound, but P stays on the safe side (section 5).
- **Timings come from the earliest quiet read after the recall**, and
  later reads must agree.
- **Review round 1 (round 3 of this plan):** an entry without its record
  is `unjoined` for that seq only; field checks that can fail replace the
  sum check (its Rest ≤ 50 ms bound was dropped in round 4); the `diag` guard step charges 425 s; R is per
  completed dirty round with T5 rounds = max(256, 64 × k); the deadline
  row uses the lower spare, 926 s; g45 is a route input; `diagnose` needs
  an explicit `diagnostic` plan key; the Phase 11 tar copy of the
  exporter file is never used.
- **Review round 2 (round 4 of this plan):** Rest is defined from the
  code (pre-Prepare admission with `admitMapping`'s transport commit,
  `Execution.Check`, `CheckRequest`, `acknowledge` up to `c.ack`,
  `fenceBeforeACK`; not `recordAck`), checked ≥ 0 only, and counted in
  candidate 2; `admitMapping` moved out of Entry; fenced rows are
  `fence`; k counts only `RELEASE` recalls (round 5: also
  `RELEASE_RESERVATION`, and k is k_held) that start in the dirtying
  window, with the others listed and excluded, edge cases excluded on
  the safe side, and the `total` delta as the completeness check; a
  non-quiet read is `perturbed`; Phase 11 reads run after the runtime's
  SIGTERM.
- **Review round 2, second pass (round 5 of this plan):** evicted step
  seqs are their own unclassified class and completeness is
  k_held + excluded + ambiguous + evicted; k_held is a lower bound, P is
  64 × W + 64 × r + a for k_held ≥ 4 and uses k_held below 4, and is
  printed for k_held + evicted too; `RELEASE_RESERVATION` with scope ALL
  counts as a dirty round; k_held < 2 is insufficient; the call labels
  `mmap` and `MS_SYNC-diagnostic` are in the harness spec with a test; W
  is mapped with the post-step read's header pair, a chrony slew bound in
  the margin and a clock-identity check; the post-step read is no longer
  promised 2 dirty recalls; candidate 2's fix task splits the `t.mu` wait
  from the commit; with the alarm, only a lower bound on P from the
  shortest held round; c45 is recorded as merged.
- **No resume credit from a diagnostic run.** Fail closed.
- **The record is not a zq3 run record** and states the high-water mark did
  not move.
- **Branch:** this cloud session may push only
  `claude/d45-recall-timing-plan-ybdarr`, not `d45-recall-timing-plan`.

### h45: implementation decisions

Taken by h45 under the same rule: the safest default, recorded here.

- **Leaf labels.** `mapped_dirty_small` uses `Probe.directory()`, so its
  first two recorded calls are `mkdir-exclusive` and `open-leaf`. The
  label list above now includes them, and the test pins the full list.
  `mmap` and `MS_SYNC-diagnostic` each still occur exactly once.
- **Read-back mismatch.** A mismatch emits `diagnostic_readback` with
  `match: false` and the terminal stays a success. It is a finding, not a
  refusal (item 5 of section 1).
- **Plan key vs. intent.** The plan's `diagnostic` object goes into the
  state and `check` output as `diagnostic_plan`, with `zq3_counts: false`
  as soon as the plan has the key. The state's `diagnostic` entry is the
  intent (`dispatching-uncertain`, then `completed`). Before any run
  state exists, `check` prints `diagnostic: {"name", "state": "planned"}`.
- **No resume into or out of a diagnostic run.** A plan with both
  `diagnostic` and `resumed` is refused. `check_resumed` also refuses when
  the earlier plan merely has the key, even with no intent recorded.
- **Diagnostic terminal check.** `diagnose` accepts only a terminal with
  action `diagnostic`, the planned name, `zq3: false`,
  `acceptance: false`, no publication, syscall success, no
  retention/release event and no `release_token`, and exactly one
  `diagnostic-observed` event. Anything else is refused and the state stays
  as recorded.
- **Join tool, rows.**
  - Stage A is `max(0, previous read_us − phase start)`. It is 0 for the
    first ACK of a domain.
  - A row with no poll, or with `polls_dropped > 0`, has B unknown and is
    `unjoined`.
  - DRAINED has no poll of its own: it answers the INSTALL_DRAIN event from
    a separate guest worker. So it has no stage B. A DRAINED that arrived
    before the WAIT_DRAINED start (early, BLOCKED) is `unjoined`. The "all
    rows joined" sufficiency count leaves out DRAINED rows, as section 2
    keeps them apart.
  - Within one row, class precedence is `fence`, then `inconsistent` (a
    field check), then `perturbed`. Then `build()` overrides every row of a
    recall with `inconsistent`, `fence` rows included, when the read failed
    a self-check, the recall's fields changed between reads, or its seq is
    a timings hole. That is still the safe side: neither class ranks.
- **Join tool, reads.** Entries above the records' `total` count in the
  timings ring's `omitted`: c45 copies the timings after the history. A
  failed self-check (oldest_seq, contiguity, `omitted`) makes every seq
  taken from that read `inconsistent`. Entries above `total` alone make
  that read `perturbed`.
- **Join tool, step.**
  - r is measured from the `open-cross-domain` invoke to the `pread` reply,
    which errs large (the safe side). a is the `admitted` stamp minus the
    first stamp.
  - With θ not accepted, W's mapping is unknown and the step is
    `inconsistent`, the same as a failed clock-identity check.
  - P_fixed removes each confirmed fix's stage medians over 4 ACK phases
    per round.
  - g45's outside share is `(R − median(end_us − DRAIN duration)) / R`.
- **Join tool, candidates 12 and 13** (`probe_retries`, journal frames)
  print `unknown`. They are read from the run record, not from the
  inputs.
- **Join tool, route (review round 1, B1).**
  - Any confirmed candidate except 12 and 13 bars the reviewed T5-only
    deadline and option D rows.
  - A confirmed 7 or 9 routes to "investigate the guest first", whatever
    G is.
  - Any other confirmed candidate, 11 included (its own fix task for
    BLOCKED resends), gives "fix first", unless P with the confirmed fixes
    removed is already ≤ 230 s ("fix").
  - If 5, 6, 7 or 9 is `unknown` (for example every exporter copy torn,
    or no guest file), the deadline and option D rows are barred too:
    route `none`, fix the missing f45 part, one more diagnostic window.
    This is the safe default and stricter than the original without-f45
    rule: a small C+D median no longer opens a deadline either. The row
    order still applies first, so with an unknown 5, 6, 7 or 9 and P with
    the confirmed fixes removed ≤ 230 s the route is "fix", never a
    deadline.
- **Join tool, W's edge (review round 1).** Only a recall that would be a
  dirty round (a completed all-domain `RELEASE` or `RELEASE_RESERVATION`)
  is `ambiguous` within the margin of W's edge. Any other recall there is
  `excluded`, so the "with ambiguous" R and P never count a DOMAIN or
  `CALL_CONFLICT` recall.
- **No lifecycle steps on a diagnostic plan (review round 1).** `lifecycle`
  refuses on any plan with the `diagnostic` key, before or after
  `diagnose` (`"diagnostic plan: no lifecycle steps"`), as the run's "no
  T6-T11" scope says. `diagnose`'s own refusal after a lifecycle intent
  stays as a second guard.
- **Without f45**, a C+D median ≥ 0.25 s gives route `none` ("unresolved,
  never a deadline"). This applies before every other route row except
  insufficiency.
- **Branch:** this session may push only `claude/h45-harness-change-fdrr2j`,
  not `h45-d45-harness`.

## Not done here

- No fill and no candidate pin. The harness and helper code is h45's, and
  its review is pending.
- The join tool's fixtures are built with c45's and f45's field names and
  text formats (`test_recall_timing_join.py`), not copied from a real
  OBSERVE reply or a real timing file. The first real d45 read checks
  them.
- c45 is merged (`d4bb73b`); its field names were taken at `75ffbb6`, and
  the reviewer found the code paths unchanged on main.
- The r40 per-interval counts behind K are from recall start times
  against the case windows (b45's table and the r40 timeline), at
  one-second resolution; the first real d45 read replaces them.
- Whether OBSERVE's `recall_timings` offsets share the records' time base
  is read from c45's note, not from a real reply; the join tool's first
  fixture from a real OBSERVE checks it.
