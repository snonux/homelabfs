# T5-only deadline and the T5 timing stop rules (task s45)

Status: implemented in `tools/lab/retained9p/guest.py` and `controller.py`,
2026-12-17, cloud container (`uname -n`: `vm`). No lab time. Every figure
below comes from the reviewed records named in each row. Nothing here was
measured on the lab by this task.

Decisions in this note were taken by the observer session (2026-12-17) and by
this task under Paul's standing rule ("always assume the default": fail
closed, smallest scope). They are recorded here and on the task.

## Short answer

- **Deadline: `T5_REQUEST_SECONDS_MAX` = 2400 s** for the T5 mapped-pressure
  **case** request only. The dispatch bound is 2415 s, and the plan cap goes up
  to 2415 s only when a planned T5 request needs it. Every other case, every
  release (T5's included), every lifecycle step and the d45 diagnostic keep
  240 s. A request above its bound is refused, by guest.py and by
  controller.py.
- 2400 s fits a T5-only run's slot under the 3600 s guard and the 300 s
  Phase 11 reserve, and keeps 273 s for a slow start (see [Slot](#slot)). The
  arithmetic maximum is about 2,600 s. A longer T5 needs a longer guard,
  which is out of scope.
- **Recomputed need, central (with r45): about 2,000 s. Margin 1.20x.**
  The observer's 670 s counted only the recalls. It left out T5's 3,072
  dirty-path control exchanges (about 800 s) and the 4 MiB host cost per page
  (about 300 s). **Without the probe fix (r45), T5 does not fit** at the
  central figures (about 2,680 s). So the two stop rules below decide
  whether a T5 window opens at all.
- guest.py changes only in this task. The stop rules, the gate and the fill
  need no further guest.py change. So `probe_sha256` can be the same in the
  companion run and the T5 run, as `resumed` requires.

## Inputs (reviewed records)

| Figure | Value | Source |
|---|---|---|
| r40 recalls (22, empty drain) | median 6.39 s, p90 7.85 s, max 9.41 s; bootstrap 3.51 s and 5.98 s | [T5-lab-timing.md](T5-lab-timing.md) Part B |
| d45 recalls (17) | 126.4 s in total, mean 7.44 s; per case 4.5 s (bootstrap), 7.7 s (T1), 8.0 s (T2), 8.4 s (T3), 5.5 s (T4) | [D45-3](results/20261217-d45-recall-timing/D45-3-exporter-holds.md) section 3 |
| d45 SSH phase probe | 79.0 s of 126.4 s (62.5 %); 60-62 % in T1-T3, 75 % in T4; per ACK 0.66 s (bootstrap) to 0.93 s (T1), 0.79 s mean over 100 ACKs | same |
| d45 ACK transport (round trip minus probe) | 0.23 s bootstrap, 0.26 s T4 (single writer); 0.50-0.56 s T1/T2, 0.93 s T3 (case load) | same |
| d45 admission | case 7.3-11.1 s, release 9.7-18.5 s | [d45 record](results/20261217-d45-recall-timing/README.md) |
| T5 work | 1024 pages; at least 256 rounds of 4 (`Reservations` 4); 3,072 host operations (DIRTY_RESERVE, DIRTY_FREEZE, DRAIN_WRITE per page; inferred); 64 cross-domain 64 KiB reads | [T5-replan.md](T5-replan.md) |
| Host cost of a 4 MiB page (rig, not lab) | after c45 0.97 s per page on the slow cloud host; g45 cut 14 % per page (313 to 269 ms on a host about 3x faster). 64 KiB pages cost about 0.2 s (slow host) and 0.11 s (fast host) | [C45 note](C45-retained-cut-store.md), [G45 note](G45-per-op-cost.md) |

A recall is modelled as its five serial phase ACKs:
`r = 5 x (x + p) + 0.1 s`, where `x` is the ACK transport, `p` the probe, and
0.1 s covers phase issue and saves (r40: advance 4 ms median, DRAIN 0.04 s).
This reproduces d45: T4 5 x (0.26 + 0.83) = 5.45 s (measured 5.5 s), T1
5 x (0.56 + 0.93) = 7.45 s (measured 7.7 s), bootstrap 5 x (0.23 + 0.66) =
4.45 s (measured 4.5 s).

## Per-round cost

One round = one recall + 4 pages x 3 control exchanges + 4 pages of 4 MiB
host work:

`R = 5 x (x + p) + 0.1 + 12 x x + 4 x h = 17 x x + 5 x p + 4 x h + 0.1 s`

- `x`, transport per exchange. T5 has one guest process writing, as at
  bootstrap and in T4, so the central value is T4's 0.26 s. Low: 0.23 s.
  High: T1's 0.56 s, as under case load.
- `p`, probe per ACK after r45. **Assumption:** r45 replaces a fresh SSH
  session per probe (TCP, key exchange, authentication, exec) with one request
  on an authenticated channel that stays open. Session setup is most of
  today's 0.66-0.93 s. Central: 0.3 s, a gain of about 65 % against the
  0.83 s T4 figure. **Uncertainty:** 0.1-0.5 s (gain 40-90 %). r45 is not
  measured on the lab. Stop rule (a) is what measures it. The model assumes
  that only VIEW_ACKs probe (`refreshFor`); if the dirty-path calls also
  probed, each would add `p` (a further 12 x p per round).
- `h`, 4 MiB host cost per page above a small page. It is unmeasured on the
  lab. Rig: slow host 0.97 x 0.86 - 0.21 = about 0.63 s; fast host 0.269 -
  0.113 = about 0.16 s. f3's speed against these hosts is unknown, so the
  central value is about their geometric mean, 0.30 s.

## Fixed cost inside the request

Admission up to 20 s (d45 maximum 18.5 s). Setup, `ftruncate`, `mmap`, the
final `MS_SYNC` and `fsync` take about 30 s. The read-back is 64 preads on
m1, about 0.6 s each (two native reads at about 0.3 s), plus the cross-domain
open's ALL recalls (2 x 10 s): about 60 s. Total about 110 s; **the budget
uses 150 s**.

## T5 time

| Scenario | x | p | h | R per round | 256 rounds | With 150 s fixed | Against 2400 s |
|---|---|---|---|---|---|---|---|
| Observer, recalls only, probe gone | - | - | - | 2.6 s | 666 s | about 816 s | fits, but leaves out the dirty path |
| Without r45, central | 0.26 | 0.83 | 0.30 | 9.87 s | 2,527 s | **2,677 s** | **does not fit** |
| With r45, low | 0.23 | 0.1 | 0.16 | 5.15 s | 1,318 s | 1,468 s | fits, 1.63x |
| **With r45, central** | 0.26 | 0.3 | 0.30 | **7.22 s** | 1,848 s | **1,998 s** | **fits, 1.20x** |
| With r45, high | 0.56 | 0.5 | 0.63 | 14.64 s | 3,748 s | 3,898 s | does not fit |

The observer's figures, recomputed: 6.4 s x 256 = 1,638 s (recalls alone,
before any drain). With the whole probe removed, 6.4 x 0.4 = 2.56 s per
recall and 655 s per 256 recalls (666 s at 2.6 s), which is the "about
670 s". Both left out
the dirty path. With it, T5 never fits 240 s in any row, and it fits option
D's 1,850-2,045 s slot (T1-T4 run first) only in the low row.

**Budget at the deadline:** (2400 - 150) / 256 = **8.79 s per round** at zero
margin. The central dirty path takes 12 x 0.26 + 4 x 0.30 = 4.32 s of it. That
leaves **4.47 s per recall at zero margin**. The central recall after r45 is
5 x (0.26 + 0.3) + 0.1 = **2.9 s**.

## Slot

The T5 run credits T1-T4 through `resumed`, so T5 is the first case and the
first writer on a fresh volume (D45-1, [Progress-report](../Progress-report.md)).
T6-T11 are not in its plan. The order of the credit/companion run and the T5
run is in [D45-1-enospc.md](D45-1-enospc.md#sequencing-the-credit-run-and-the-t5-run).

| Item | Launch + |
|---|---|
| First case starts (measured maximum r28-r34: 207 s; d45: 178 s) | at most 480 s by the gate below |
| T5 charge: case dispatch 2415 + release dispatch 255 + two OBSERVEs 60 + slack 90 (the T1-T4 charge shape, be4) | 2,820 s |
| Work ends by (guard 3600 - Phase 11 reserve 300) | 3,300 s |

The gate's **latest T5 start is + 480 s** (3300 - 2820), 273 s above the
slowest measured start (207 s). Correlation fits in the slack, as for T1-T4.
The arithmetic maximum, with only the baseline OBSERVE (55 s) between the
slowest measured start and T5, is 3300 - 262 - 15 - 255 - 60 - 90 = 2,618 s.
2400 s gives up about 200 s of that so that a slow launch does not cost the
T5 window. The release keeps
240 s (dispatch 255 s). Releases took 53-129 s in d45. If T5's release
overran, its payload would be preserved and its uncertainty recorded,
never retried. Option D's 1,850-2,045 s slot assumed T1-T4 run first. With
`resumed`, the slot is about 2,800 s.

`guard-budget.py` has no T5 step yet. The T5 fill must add one (charge
2,820 s, latest start + 480 s) or state by hand that the guard's 3600 s
bounds T5. That is a guard-budget change, not a guest.py change.

## Stop rules

Both rules are written into the [zq3 run plan](zq3-run-plan.md#t5-only-deadline-and-the-t5-stop-rules-s45).
A STOP is a recorded finding. It is never a retry, and it never shortens or
lengthens the deadline.

### (a) Primary: the companion run's recalls

After the companion run (same candidate, r45 and q45 in it, T1-T4 and T6-T11
with T5 `deferred`), read its recall timings offline (c45's
`controller.recall_timings` with q45's donor-send times, f45's guest copies).
**The T5 window opens only if all of these hold:**

1. At least 15 COMPLETED recalls with complete timing rows (the companion
   should give about 20: r40 had 22). Fewer: STOP (insufficient data, fail
   closed).
2. **The recall median is at most 3.58 s** (the 4.47 s zero-margin recall
   budget / 1.25), **and the p90 is at most 4.47 s**.
3. **The single-writer ACK transport is at most 0.33 s** (the dirty path's
   0.26 s x 1.25). This is the median per ACK over the bootstrap ACKs and the
   case ACKs of DOMAIN recalls in T4, T6 and T7, at least 10 ACKs.

Why these margins: about 20 samples give a stable median (r40's spread, sd
about 20 % of the mean, gives about 5 % standard error at n = 20), so 1.25 on
the median mostly covers what the companion cannot show: recalls with a
4 MiB ledger and dirty pages, which no lab run has made. The p90 rule holds
the slow tail to the zero-margin budget. Most of the companion's recalls run
under T1-T3 case load, which makes them slower than T5's single writer
(d45: 7.7-8.4 s against 5.5 s in T4), so the rule errs on the safe side.
Expected at the central figures: T4-type recalls about 2.9 s, case-load
recalls about 4.4 s. **The rule will probably pass only if r45 removes most of
the probe (`p` at most about 0.2 s).** It is the gate that decides, not the
estimate.

### (b) Second: the T5 run's own bootstrap recalls

In the T5 run, after Phase 9's OBSERVE and **before `probe` dispatches T5**,
read the bootstrap recalls (r40 and d45 had two each). **T5 is dispatched
only if:**

1. At least 2 bootstrap recalls COMPLETED with timing rows. Otherwise STOP
   (fail closed).
2. The median per-ACK probe over their ACKs (10 for two DOMAIN recalls) is
   at most 0.5 s, the high end of the r45 assumption. Today it is
   0.66-0.93 s.
3. **The slower bootstrap recall is at most 4.47 s** (the zero-margin
   per-recall budget).

Why this margin: two samples, and pairs vary a lot (r40: 3.51 and 5.98 s,
1.7x). A median or mean of two says almost nothing. So (b) does not test
the fit, which rule (a) decided on about 20 recalls. It tests for a
regression since the companion run: r45's channel not in use, or a slower
host state. It checks the slower of the two against the full zero-margin
budget. An idle recall is expected at 5 x (0.23 + 0.3) + 0.1 = 2.75 s, so
the threshold is 1.6x the expected value, about the spread of r40's pair.
Normal variance does not trip it. A fallback to the SSH probe (d45's idle
recalls: 4.5 s mean with 0.66 s probes) is caught by item 2, which has 10
samples, and usually by item 3 too.

On STOP the run goes to Phase 11 with T5 not dispatched and records "T5 not
run: stop rule (b)". Nothing was created on the volume, so nothing needs
preserving beyond the usual evidence.

## Gaps

- The dirty path (`x` on DIRTY_RESERVE, DIRTY_FREEZE and DRAIN_WRITE, and
  `h`) has never been measured on the lab. The d45 step failed before it
  dirtied a page (D45-1). The T5 run is its first measurement, and its
  deadline is the hang catcher.
- Whether each page costs 3 serial exchanges, or the kernel batches the
  freeze and drain of a round, is an inference (T5-replan). Batching would
  lower R by up to 8 x x (about 2 s).
- If the dirty-path calls also probe, R grows by 12 x p (3.6 s at the
  central p). Rule (a) cannot see that. The T5 run would hit its deadline
  and record it.
- `guard-budget.py` needs a T5 step (above). That is fill or follow-up work.
