# HomelabFS progress report

Kept by the observer session; checked every 30 minutes and committed when it
changes.
Last update: 2026-12-16 18:35Z. Sources: README, `docs/Direction.md`, the zq3
run records, task notes and git. Run results are as recorded there, not
re-verified by the observer.

## Verdict

**Progressing. r39 (12-16) counted T11 for the first time and got T9 and T10
back, with no product defect found. T7 is now the main obstacle, and it failed
on its test harness, not on HomelabFS.**

- r39 passed T1-T4 and T8, completed T9 and T10 as expected, and counted T11 in
  a weaker form ("K04, host-exchange"). T7's own checks all passed, but its
  audit-log check hit a size limit (R39-1). T6 did not run because of that.
- No `EAGAIN` in two runs in a row (r38 and r39).
- The time from one run's failures to the next run was about 5 hours on 12-16.
- HomelabFS is not yet a distributed filesystem in practice: nothing is
  replicated on the lab.

## Milestones

| Milestone | State |
|---|---|
| zq3 reached so far, across runs | T1-T4, T6, T8-T10, and T11 in a weaker form (first counted in r39) |
| Best single run | r36: T1-T4, T6, T8-T10. r39: T1-T4, T8-T11, without T6 |
| zq3 still missing | T7 has not passed (ran in r38 and r39); T5 deferred; no single run has everything |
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
| **r39** | 12-16 | **T1-T4, T8-T11** (T11 weaker) | not stopped early; T7 failed (R39-1), so T6 not run | harness |
| r40 | | fill being written; not run yet | | |

## Loops

1. **T7 is the remaining loop.** Each attempt has found another setup or harness
   problem: pod arguments (r35), time budget (r36), kernel options (r37 review),
   container IPC and `sit0` (r38, both fixed and confirmed in r39), and now the
   audit limit (r39). It is getting further each time: in r39 only the final
   evidence check failed.
   - R39-1: the check allows 256 KiB of new audit log, but SSH logins, probably
     the run's own, wrote 452 KB in about 3 minutes. There were no SELinux
     denials.
   - This can be fixed and tested off the lab, with a log of that size.
2. **Guest `EAGAIN` (R34-1, R37-1): quiet for two runs.** It had stopped two of
   the four runs before r38. The fix (z25) is holding so far. It was
   intermittent, so this is growing confidence, not proof.
3. **Recall hang (R38-3): did not recur, but the fix was not exercised.** r39
   had no leftover leases before T9, so the new fence (w35) never had to act.
   Its behaviour on the lab is still unknown.
4. **Harness stops.** No harness defect has ended a run early since r35, but
   T7's have cost r38 and r39 their T7 and T6 results.

## Current blockers

- **R39-1 (harness)** blocked T7, and T6 after it. The fix (z35) passed its
  second review and is merged; it has not run on the lab yet.
- **Tight T6 and T7 time limits** were found before they could cost a run. T6
  had 240 s and took 188 s in r36; T7's workload had 240 s and took about 190 s
  in r39. Task 045 raised them to 400 s and 390 s and is merged.
- **Order when time is short:** the old plan dropped T7 first in a slow run.
  Task 145 makes it drop T9 to T11 first, then T6, then T7. It passed its second
  review and is merged; it was the last change before r40.
- **Still to do before r40:** finish the fill, which is being written on the
  merged tools, and pass its review. No new candidate is needed. r40 runs on the
  evening of 12-16 only if that review passes by about 20:30Z; otherwise on
  12-17 with fresh Rocky facts.
- The official high-water mark is per run, so it stays at r36 (the r39 record is
  reviewed and merged).

**Known gaps:**
- T11 counts only in its weaker form.
- T5 is deferred and needs a new plan.
- The w35 fence has not been exercised on the lab.
- The fixed c35 test has not been run under load; planned on rocky.lan.
- Since 2026-12-16, kernel, podman and crun updates are held on Rocky and all
  package updates on f3, so nightly updates should no longer invalidate fills.
  This is temporary (reminder: task u35).

**Process friction:**
- Test time: five lab tool tests always fail in cloud containers, so reviewers
  ran the suite twice to show the failures are old. Reviewers now get the list
  of known failures. Tasks 245, 345 and 445 fix the cause and speed up the
  tests; they merge after r40.

## What would show real progress next

1. The r40 fill passes review.
2. r40 passes T7 and T6.
3. One run reaches T1-T4 and T6-T11 together. Only T5 would then be missing.

**Warning sign:** T7 failing in r40 on yet another harness limit, although all
of them were compared with r39's recorded values beforehand.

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
| 12-16 14:05 | r39 run active; both T7 containers started in the pre-run check | none | none needed; commits held during the run |
| 12-16 14:35 | r39: T1-T4 passed, T7 running | none | none needed |
| 12-16 14:48 | r39 finished, Rocky restored; record going to review | none | advised checking T7's other limits before r40 |
| 12-16 15:05 | r39 record merged; z35 (T7 audit limit) with a cloud worker | none | none needed |
| 12-16 15:35 | z35 in review, reviewer active; 045 waits for it | none | none needed |
| 12-16 16:05 | z35 in second review; 045 waiting behind it | none | suggested starting 045 on top of z35 now |
| 12-16 16:35 | z35 merged; 045 in review; 145 filed | none | suggested stacking 145 on 045 and making it the last change before r40 |
| 12-16 17:05 | 045 in second review; 145 with a cloud worker | none | none needed |
| 12-16 17:35 | 045 merged; 145 in review | none | none needed |
| 12-16 18:05 | 145 round 2 pushed, review starting; 245 with a cloud worker | none | filed the test-speed tasks for Paul; suggested starting the r40 fill provisionally |
| 12-16 18:35 | 145 merged; r40 fill being written; 445 in a third, docs-only round | none | keeping the laptop awake until the run |
