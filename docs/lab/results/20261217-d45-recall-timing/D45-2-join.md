# D45-2: why 97 of 100 daemon rows had no transport times (task o45)

Run zq3-d45-1 (2026-12-17), finding D45-2: the offline join
(`tools/lab/retained9p/recall_timing_join.py`) joined 3 of 100 daemon ACK
rows; the other 97 were `unjoined` with "no transport times", and the guest
clock offset θ was not accepted (interval 413.5 ms wide). o45 debugged the
join against the run's real inputs (the d45 inputs manifest, the 19 OBSERVE
replies, the exporter and guest timing copies) on the workstation. This
note holds aggregated numbers only; the evidence stays private.

## Root cause: the daemon never recorded the times (producer, not the join)

The join reads the fields correctly. Every one of the 17 recalls (seq 1-17)
has its timings entry in every read after it (no `record evicted`,
`timings evicted` or `timings missing`; every read's self-check `ok`), and
all 100 guest rows join. The 97 rows are unjoined because their timings
entries in `evidence.controller.recall_timings.records[].acks[]` **do not
contain** `arrive_us`, `start_us`, `published_us` or `read_us` (the four
fields the join's check at `recall_timing_join.py:362`, `ack_inputs`,
reads; it finds them absent and returns "no transport times", line 364).
They also lack `accept_us` and `cell`, which the check does not read. The 3 joined rows are the only ones with
those fields, and they are also the only ones with a guest `cell`.

Those 97 entries do have `recv_us`, `prepare_us`, `probe*` and the save
split, with `retries` 0 and no `cell`. That is exactly what
`RecallAckTiming.offsets` (`internal/viewcontrol/recall_timings.go:232`)
writes when the request's `guestbridge.RequestTiming` has a zero
`Accepted`: a request whose context carried no transport timing, so
`receivedTiming` (`internal/guestbridge/request_timing.go:96`) made a fresh
one at `Service.Execute`.

Why the transport timing is missing: **a donor send (reclaim, frame flag 2,
e64) is built in the transport's reclaim workspace, and that cell never gets
a `RequestTiming`.** `Transport.nextCell`
(`internal/guestbridge/endpoint.go:494-497`) creates the workspace with
`newCell(f)` only; numbered cells get theirs in `allocateCell`
(`endpoint.go:517`, `c.timing = newRequestTiming(time.Now())`).
`acceptedTiming` returns early on a nil timing, the job is queued with
`timing: nil` (`endpoint.go:611`), `runJob` attaches none
(`worker.go:118`), and `MarkPublished`/`MarkReadOut` are no-ops on nil. The
exporter reclaims a fully read, responded cell with its next send whenever
one exists, so in steady state almost every guest VIEW_ACK is a donor send;
only an ACK sent when no cell was reclaimable took a fresh numbered cell
(3 of 100 here). That steady-state explanation is an inference, consistent
with the 97/3 split and with hfs9p.c's e64 donor-send comments; the d45
evidence does not record which cells were donor sends. A throwaway test on the o45 branch's base (not committed)
confirmed it: a mapped HELLO followed by an admitted mapped donor send
leaves the donor's cell with `timing == nil`.

The d45 plan's "Missing rows" table
([D45-recall-timing-plan.md](../../D45-recall-timing-plan.md#missing-rows))
names only "a direct `Execute` or a restored cell" for an ACK row without
transport times; donor sends are the case it missed, and they are the
common one.

Not the cause, ruled out on the real inputs:

| Suspect | Result |
|---|---|
| Join key (session, sequence, ACK) | all 100 guest rows join; every daemon row's recall and ACK index is found |
| Field name or unit | the 3 timed rows use the plan's names and microsecond offsets and pass every field check; the 97 simply lack the fields |
| A filter | none drops rows: 0 fence, 0 perturbed (no OBSERVE window overlaps any recall), 0 inconsistent, no polls dropped |
| Daemon timings ring | 17 records, 35,672 encoded bytes at the last read, `omitted` 0, `oldest_seq` 1: nothing evicted |
| Exporter ring (32 KiB, one read) | every copy whole (generation matches), but each keeps only the newest 32 `long_hold`/`order_hold` and newest 64 `wait_event` events (hfs9p.c `HFS9P_TIMING_RING`, `HFS9P_TIMING_WAIT_RING`), so most are gone between reads. That limits the C+D split and the exporter session mapping, not the daemon transport times. The mapping also needs daemon `cell` numbers, which the 97 rows lack too |

## Producer change to file (not implemented here)

Producer: the **daemon**, `internal/guestbridge` (not the exporter, not the
guest). Change: give the donor workspace cell its timing at its first chunk,
as `allocateCell` does for a numbered cell, i.e. add
`c.timing = newRequestTiming(time.Now())` in `nextCell`'s donor branch
(`endpoint.go:494-497`). Nothing else is needed: `takeReclaim` moves the
same cell into the table, so its timing stays. The fix also restores the
donor ACK's `retries` (today `Attempts` stays 0 on the fresh timing, so
Entry's retry count is invisible for donor ACKs) and its guest `cell`. Test: a mapped
donor VIEW_ACK through the real transport and worker records `Arrived ≤
Accepted ≤ Started ≤ Received`, its guest cell, and `published`/`readOut`
(as `TestMappedCellTimingThroughExecute` does for a numbered cell), and the
controller's `recall_timings` row has `arrive_us`..`read_us`. Diagnostics
only; no decision reads the timing. The plan's "Missing rows" row should
then name donor sends as fixed. It needs a new candidate and another d45
window before the plan's ranking can be made.

## Join code: unchanged (default taken)

The join implements the plan's rule for this case. The plan says such a row
is "`unjoined` for stages that need them"; the tool marks the whole row
unjoined. That is coarser, but it does not change the outcome: the ranking
rule needs every stage of a row (A, C+D, transfer and entry need the
transport times). Default (Paul's rule of 2026-12-15, smallest scope): no
join change, so no regression fixture; the single-clock numbers below were
computed by a workstation-only script with the join's own functions.

## Re-run: can T1-T4's 17 recalls give the plan's stage ranking?

**No.** The re-run on the real inputs reproduces the record exactly: 3
joined rows, 97 unjoined, 0 DOMAIN recalls with all rows joined (10 needed),
an empty stage table, no route. No join fix can change that, because the
fields were never recorded.

What the daemon's single-clock fields do give (not the plan's ranking: A,
C+D, transfer and entry cannot be split). DOMAIN non-STOPPED rows
(INSTALLED_DRAIN, INSTALLED_FINAL, REOPENED), n = 42, seconds, share = the
median over the median phase interval:

| Stage | median s | p90 s | share |
|---|---|---|---|
| phase (phase start → ACK `at_us`) | 1.154 | 1.866 | 1.00 |
| Prepare (`prepare_us`) | 0.790 | 1.372 | 0.68 |
| poll → `recv_us` (C+D, transfer and entry, plus any part of A beyond B; an upper bound for them) | 0.230 | 0.534 | 0.20 |
| B (phase start → poll) | 0.022 | 0.185 | 0.02 |
| Rest | 0.016 | 0.028 | 0.01 |
| Check | 0.003 | 0.005 | 0.003 |
| ACK save | 0.003 | 0.004 | 0.002 |

Sign tests (23/30 rule, n = 42): Prepare is above every other stage (38 of
42 rows against poll → recv, 41 of 42 against B, Rest, check and save);
poll → recv is above B (38 of 42), Rest, check and save (42 of 42). Prepare is almost all probe: 41 of 42 rows decided `PROBE`,
`probe_us` median 0.790 s, `refresh_wait_us` 0. DOMAIN STOPPED rows (n = 14):
phase 1.407 s, Prepare 0.840 s (0.60), poll → recv 0.352 s. DOMAIN DRAINED
(n = 14, from WAIT_DRAINED): phase 1.293 s, Prepare 0.930 s (0.72). The
ALL recalls (3, 30 rows) look the same, with longer phases. No field check
fails on any of the 100 rows (Rest ≥ 0, Prepare's parts fit Prepare).

So the single-clock view points at the ACK's verification probe in Prepare
as the largest stage, about two thirds of each phase. Per the plan this is
not a confirmed candidate verdict: confirmation needs the joined rows.

## Guest clock offset θ

Not acceptable from the recorded fields. The record's interval used the 3
joined rows (width 413.5 ms). Over all 100 rows, with `recv_us` in place of
the missing `arrive_us` (a valid but looser lower bound, since the cell
arrives before `Service.Execute` starts): lower bound −18.5 ms, the plan's
poll upper bound +24.2 ms, width 42.8 ms (38.0 ms if the guest's ACK reply
time is also used as an upper bound, which the plan does not list). Both
exceed the 20 ms limit. On the 3 timed rows `recv_us − arrive_us` was about
6 ms, so even with `arrive_us` on every row the interval would likely stay
above 20 ms; the plan's bound needs the producer fix and a new window to
tell.
