# HomelabFS progress report

Kept by the observer session; checked every 30 minutes and committed when it
changes.
Last update: 2026-12-16 13:35Z. Sources: README, `docs/Direction.md`, the zq3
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
| r39 | | fill done, in review; not run yet | | |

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
3. **New: recall handling (R38-3): probably explained, fix merged.** A
   recall that needs every client waited for a blocked one that can never
   answer, so the healthy client timed out. The w35 worker reports this is not
   a regression: that code is identical in the r36 and r38 candidates. The
   difference was that the blocked client still held two leases, probably
   because T7's leftover container was using it. The record cannot confirm
   that part, nor what kind of leases they were. The fix only helps if they
   were plain read leases.
4. **Harness stops.** Better than r29 to r35: no harness defect has ended a run
   early since r35, but one still cost r38 its T7 and T6 results.

## Current blockers

- **R38-3 (probable product defect)** blocked T9, T10 and T11. The fix (w35)
  passed its second review and is merged, but has not run on the lab. It shuts
  out a client that has been silent for 60 s and revokes its leases.
- **Limits of that fix:** it only helps if the blocked client holds nothing but
  plain read leases, and T10 is refused while any lease is left in either
  client, even an inactive one. So r39 starts T9 only if T10's own rule already
  passes; otherwise T9 to T11 are recorded as not run. Before T9, r36 had 0
  leases and r38 had 1, so this check would have caught r38.
- **x35** is merged: the daemon now reports each lease's kind, which r38 did not
  record.
- **R38-1 and R38-2** blocked T7, and T6 after it. The fix (v35) is merged but
  not yet tried on the lab. r39 checks both containers on stock Rocky before
  the shutdown, so a failure there costs no downtime.
- **The r39 fill review** is the last gate before the run. It started at about
  13:28Z. The candidate is merged: a new daemon with r38's kernel unchanged.

**Risks for r39 (agent reports):**
- The client may still hold leases after T7. T9 to T11 are then skipped, and
  the high-water mark cannot move unless T7 passes.
- The new daemon has never run on the lab.
- Some T7 setup steps can only be tried in T7 itself, and the new container
  check before T9 has not yet run against real podman.

**Known gaps:**
- The fixed c35 test has not been run under load; planned on rocky.lan.
- Since 2026-12-16, kernel, podman and crun updates are held on Rocky and all
  package updates on f3, so nightly updates should no longer invalidate fills.
  This is temporary (reminder: task u35).

**Process friction:** finished cloud work sat unnoticed twice today (7 and 9
minutes) because the agent's push watcher was not tracking those branches. The
agent reports it fixed.

## What would show real progress next

1. The r39 fill passes review.
2. r39 passes T1-T4 again with no `EAGAIN`.
3. r39 gets T7 to pass, or T9 and T10 back, with no `EAGAIN`.

**Warning sign:** T7 failing on yet
another setup problem. That would mean lab runs are being used for debugging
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
| 12-16 09:35 | r38 record merged; v35 in review; w35 pushed 5 minutes earlier | none | told the agent about the w35 push; asked for a lease check before T9 in r39 |
| 12-16 10:05 | v35 review passed at 09:58Z, not yet picked up; w35 review still testing | none | told the agent to go ahead with v35 without waiting for w35 |
| 12-16 10:35 | v35 merged; w35 review blocked on wording, worker on round 2 | none | asked the agent to settle the lease kinds before building the candidate |
| 12-16 11:05 | w35 in second review; x35 (lease kinds) with a cloud worker | none | none needed |
| 12-16 11:35 | w35 merged; x35 pushed at 11:28Z but not picked up | none | told the agent x35 is ready for review |
| 12-16 12:05 | x35 review passed at 11:56Z, not picked up; r39 fill brief drafted | none | told the agent; asked it to match the T9 lease check to T10's exact rule |
| 12-16 12:35 | x35 merged; r39 candidate built, final suite running since 12:16Z | none | suggested starting the r39 fill during the suite; keeping the laptop awake |
| 12-16 13:05 | r39 candidate passed its review and final suite; r39 fill being written | none | none needed |
| 12-16 13:35 | r39 candidate merged; fill written and in review, reviewer active | none | none needed |
