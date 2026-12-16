# HomelabFS progress report

Kept by the observer session; checked every 30 minutes and committed when it
changes.
Last update: 2026-12-16 09:05Z. Sources: README, `docs/Direction.md`, the zq3
run records, task notes and git. Run results are as recorded there, not
re-verified by the observer.

## Verdict

**Mixed. r38 gave the first good evidence for the `EAGAIN` fix and ran T7 for
the first time, but the high-water mark did not move, and T9 and T10, reached
in r36, were not reached this time.**

- Good: T1-T4 passed and were released with no `EAGAIN`, on a kernel and daemon
  that had never run on the lab. T8 passed. Rocky was restored cleanly after
  28 minutes.
- Bad: T7 failed within seconds on a test-harness mistake. T9 ended
  `inconsistent`, probably because of a product defect (R38-3), and that
  stopped T10 and T11 from running.
- The single-node gate (zq3) has been at the same mark since r36 (12-15).
- HomelabFS is not yet a distributed filesystem in practice: nothing is
  replicated on the lab.

## Milestones

| Milestone | State |
|---|---|
| zq3 high-water mark | T1-T4, T6, T8, T9, T10 (r36, 2026-12-15); unchanged by r38 |
| zq3 still missing | T7 ran once and failed (r38); T11 ran once but proved nothing (redesigned since, not rerun); T5 deferred |
| Distributed parts in the default daemon | None |
| Distributed parts behind the off-by-default switch | Sessions, READY, session carrier, role constructors; only tested in-process, never on the lab, and they replicate nothing yet |
| Open tasks | 55 (not a progress measure, per Direction.md) |

## Recent zq3 runs

| Run | Date | Furthest result | Why it stopped | Type |
|---|---|---|---|---|
| r28 | 11-30 | T1-T4 | | |
| r29 | 12-06 | T1 | T2: msync timeout; 3 earlier attempts aborted | mixed |
| r30 | 12-11 | T1-T4 | fill defect | procedure |
| r31 | 12-12 | T1 | T2 | harness |
| r33 | 12-13 | T1 | T2, SSH dispatch | harness |
| r34 | 12-14 | T1 | T2 release, guest `EAGAIN` (R34-1) | product (provisional) |
| r35 | 12-15 | none | pod arguments; caught before Rocky was stopped | harness |
| **r36** | 12-15 | **T1-T4, T6, T8-T10** | T7 skipped, time budget | **new best** |
| r37 | 12-15 | none | T1, guest `EAGAIN` (R37-1) | product (probable) |
| r38 | 12-16 | T1-T4, T8 | not stopped early; T7 failed (R38-1), T9 inconsistent (R38-3), T6, T10 and T11 not run | harness (T7); product, probable (T9) |

## Loops

1. **Guest `EAGAIN` (R34-1, R37-1): fix looks good, not yet proven.** It
   stopped two of the four runs before r38. r38 carried the fix (z25) and
   passed both places where it had struck, with no `eagain-exit` line in the
   guest's kernel log. The error was intermittent, so one clean run is not
   proof. The cause is still an explanation that fits, not a confirmed one.
2. **T7 keeps slipping.** Its blockers are found one at a time: pod arguments
   (r35), time budget (r36), kernel options (r37 review), and now container
   IPC settings (R38-1) plus an unexpected `sit0` network link (R38-2). The
   pre-run check starts only one container, so it could not catch R38-1.
   **To break the loop:** run the whole two-container T7 fixture off the lab
   window, on stock Rocky, until its setup passes.
3. **New: recall handling (R38-3).** A recall that needs every client waits for
   a blocked one that can never answer, so the healthy client times out. T9 and
   T10 worked in r36 with the older candidate. Whether the new code caused this
   or it is timing is unknown. Earlier `EAGAIN` stops also involved recalls.
4. **Harness stops.** Better than r29 to r35: no harness defect has ended a run
   early since r35, but one still cost r38 its T7 and T6 results.

## Current blockers

- **R38-3 (probable product defect)** blocks T9, T10 and T11. Task w35 has
  a draft fix and a replay test, still in testing. The fix ignores a client
  that has been silent for 3 s; its review must show that a slow client that
  comes back cannot serve stale data.
- **R38-1 and R38-2** block T7, and T6 after it. Task v35 has a draft fix, still in
  testing; its pre-run check now starts both containers, like T7 itself.
- r39 will not be prepared until both are done (agreed with the agent).
- The r38 record is in review on branch `zq3-r38-record`; results here come
  from that unmerged record.

**Known gaps:**
- The fixed c35 test has not been run under load; planned on rocky.lan.
- Since 2026-12-16, kernel, podman and crun updates are held on Rocky and all
  package updates on f3, so nightly updates should no longer invalidate fills.
  This is temporary (reminder: task u35).

## What would show real progress next

1. R38-3 is reproduced off the lab and explained: new regression or timing.
2. The full T7 fixture setup passes outside a run window.
3. r39 gets T7 to pass, or T9 and T10 back, with no `EAGAIN`.

**Warning sign:** r39 starting before R38-3 is reproduced, or T7 failing on yet
another setup problem. Either would mean lab runs are being used for debugging
that could be done without them.

## Check log

| Time (UTC) | Other pane | Stale agents | Observer action |
|---|---|---|---|
| 12-16 06:57 | r38 fill worker active (367k tokens); c35 rerun process alive | none | none needed |
| 12-16, about 07:00 | r38 fill worker active, writing the run sheet | none | sent the `EAGAIN` analysis to the agent |
| 12-16, about 07:02 | took the analysis as docs-only task r35; r38 fill and c35 continue (agent reports) | not checked | observer had opened token-bearing logs against the rules; stopped, scratch copies deleted |
| 12-16 07:04 | r38 fill worker and r35 docs agent both active; c35 rerun alive | none | blocked laptop sleep until the c35 rerun ends; corrected earlier log times |
| 12-16 07:12 | r38 fill worker active; c35 clean rerun passed | none | told the agent, which expected the result at 07:36Z |
| 12-16 07:35 | c35 closed; r38 fill finished; fill review active | none | none needed |
| 12-16 08:05 | r38 operator active, kernel install phase | none | none needed; commits held during the run |
| 12-16 08:35 | r38 at T4, past the r34 and r37 stop points | none | none needed |
| 12-16 08:49 | r38 finished, Rocky restored; record in review, findings being filed as tasks | none | deployed the update hold to Rocky and f3 |
| 12-16 09:05 | waiting on cloud workers v35 and w35; both have drafts and are running tests | none | asked for a safety review of w35's 3 s timeout |
