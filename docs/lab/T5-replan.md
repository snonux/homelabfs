# zq3 T5 re-plan (task 645, paper only)

Status: analysis, 2026-12-16. No lab time, no code, no fill change. It
answers one question. Can a smaller or staged `cache=mmap` mapped-pressure
case prove T5's property inside the 4 GiB budget without putting T6-T11 at
risk?

Short answer: **no smaller or staged case proves the same property.** The
safest option that keeps the property is **a separate, T5-scoped run**
(option D below). That run executes the unchanged full 4 MiB case on a fresh
run ID and volume, and T6-T11 are not in its plan. The cost is that T5 then
passes in a different run from T6-T11. This note itself did not change the
zq3 completion rule (then T1-T11 in one run). **CHANGED 2026-12-17 (task
v45):** the observer, under Paul's standing rule, replaced that rule after
[D45-1](D45-1-enospc.md) showed T5 cannot follow T1-T4 on one 4 MiB volume.
zq3 now completes when T5 passes in its own run and T1-T4 plus T6-T11 hold
in one other run on the same candidate and spec, the two records naming
each other ([Direction](../Direction.md#zq3-completion-rule--changed-2026-12-17)).
So option D's T5 run, paired with such a companion run, completes zq3. The
per-run high-water mark is unchanged. The decision is recorded below.

## What T5 proves

Run plan T5 row ([zq3-run-plan.md](zq3-run-plan.md), the Phase 10 table):
"`cache=mmap`: full 4 MiB mapped canary, cross-domain hash". The case is
`mapped_pressure` in `tools/lab/retained9p/guest.py`. On m0 it creates
`full`, `ftruncate`s it to 4 MiB (`PAYLOAD = 4 << 20`), maps it
`MAP_SHARED` read/write and dirties all 1024 pages with a deterministic
pattern. Then it calls `msync(MS_SYNC)` and `fsync`, and m1 reads the
whole file back in 64 KiB `pread`s (64 calls). The case passes only if the
SHA-256 from m1 equals the one m0 wrote. The code says on purpose: "no
reduced canary or SIGBUS pass".

The property, stated once:

> Under the signed zq3 spec, unchanged (`Views` Tickets 16, ControlTickets
> 24, Reservations 4, Identities 64, SourceBytes 6 MiB; HostBytes 4 GiB),
> a guest can dirty a mapped file far larger than every live view bound.
> Every dirty page drains through DIRTY_RESERVE / DIRTY_FREEZE / DRAIN_WRITE
> and the retirement and recycling path. Nothing is lost, and the second
> domain reads back exactly the bytes the first domain mapped and wrote.

"Pressure" is the point. The page count (1024) is 16x `Identities`, 64x
`Tickets` and 256x `Reservations`. Each page costs two view tickets, a
DIRTY_RESERVE and a DIRTY_FREEZE (`internal/runtimeprep/README.md`,
coverage notes), and one DRAIN_WRITE claim (`zq3_workload_model_test.go`
model notes: "a DIRTY_RESERVE earmark and a DRAIN_WRITE claim"). That
each page has its own dirty reservation is an inference from these two
sources, not a measured fact. So the live
bounds are passed many times over, and the case only passes if retirement
and recycling (q64/f84) keep up. A case that fits inside the live bounds
never needs recycling and proves something else.

## History (q64, z64)

- Before q64, `Views.Identities` 64 counted every view ticket ever
  admitted. T5's 1024 dirty pages needed about 2050. Funding that as a
  lifetime count would have cost about 630 MiB of host budget
  (`internal/runtimeprep/README.md`), against 38.8 MiB spare under the
  4 GiB `Budget.HostBytes` ceiling. Paul's 2026-11-10 decision (option 4)
  was to defer T5. z64 added the `deferred` plan key, and `mapped-pressure`
  is the only member of `DEFERRABLE` (`controller.py`).
- The run plan's reason has a second part: running T5 "would block both
  sessions for T6-T11". The case uses both domains (m0 writes, m1 reads).
  A failure blocks both guest sessions, and T6-T11 need both sessions.
- q64/f84 fixed the lifetime wall. VIEW_RETIRE recycles retired tickets
  and returns their identity charge, and the ACK archive and recall UUIDs
  are pruned (`viewcontrol/recycling.go`). `Identities` now bounds the
  tickets that are alive at the same time.
  `TestZQ3LeaseCyclesRecycleViewIdentities` (`recycling_test.go`) drives
  read lease cycles with scoped recalls, with every 50th cycle a dirty
  round instead, at these exact Views values. By default it runs 300 cycles plus
  50 after a reopen, and 110 plus 10 under `-short` or `-race`. Once, by
  hand (`HFS_Q64_CYCLES=1000`, 2026-11-14), it ran 1100 cycles and recalls
  that admitted 2320 view tickets. That is more tickets than T5's about
  2048, with identities peaking at 8 of 64. T5 stayed deferred "until it
  is re-planned and run": this note is the re-plan.
- [zq3-r40](results/20261216-zq3-r40/README.md) (2026-12-16) set the
  high-water mark at T1-T4, T6-T10 and T11 (host-exchange, weaker) in one
  run. T5 was declared deferred, and the record names its re-plan as the
  last unrun planned step.

## The budgets the options are measured against

**Host bytes (4 GiB admission ceiling).** Every pool is a fixed signed
bound, so after q64 the bytes T5 needs are already in the spec. No option
below changes `Budget.HostBytes` (4 GiB) or the 38.8 MiB spare. The
question is whether T5's work fits the live bounds once tickets recycle:

| Bound (zq3 spec) | Live limit | T5 total over the case | Fits only if |
|---|---|---|---|
| `Views.Identities` | 64 tickets alive | about 2048 view tickets (2 per page) + control tickets | retirement keeps up: at most 64 alive, so at least 32 full recycle turns |
| `Views.Reservations` | 4 dirty reservations alive | 1024 (one per page, inferred from the two sources above) | at least 256 reserve-drain-retire rounds |
| `Providers.Claims` / unretired-claim bound | 128 / about 24-52 unretired (runtimeprep table) | 1024 DRAIN_WRITE claims + about 70 other calls | claims retire at the rate they are made |
| `Views.SourceBytes` / volume source cut | 6,291,456 bytes for the volume's lifetime | one modelled run ends at about 4,298,298 bytes, the 4 MiB canary included (without the dirtying) | the 1024 DRAIN_WRITE receipts fit in the remaining 1,993,158 bytes, i.e. under about 1,946 bytes per write (unmeasured; one T5 per volume) |

None of these bounds is a lifetime count any more, so the byte budget no
longer limits T5. The ticket count is covered: the hand-measured run
admitted 2320 view tickets, more than T5's about 2048, with no identity
leak. What is unmeasured is the dirty and drain scale. That run had 20
dirty rounds (every 50th of its first 1000 cycles; the 100 after the
reopen are read cycles), each reserving and draining one reservation per
domain, so about 40 reservations. T5 needs 1024 dirty
reservations, so at least 256 reserve-drain-retire rounds at
`Reservations` 4, and 1024 DRAIN_WRITE claims that must retire as fast as
they are made. No test drives either at that scale, and the per-write
receipt size is not modelled. None of these is proven until T5 runs.
Task 945 has since measured both off the lab, at the zq3 spec values: see
[T5-scale-test.md](T5-scale-test.md).

**Time (guard 60 min).** The guard stops the runtime at + 3600 s, and the
Phase 11 reserve is 300 s, so work must end by + 3300 s. From the 045/145
budget (run plan, "The whole-matrix budget against the guard's 60
minutes"):

| Timing basis | T1-T4 released by | Full matrix (T7, T6, T9-T11, T8) ends | Spare before the reserve |
|---|---|---|---|
| r39 real times | about + 1255 s | about + 2172 s | about 1128 s |
| r36 slower T1-T4 | about + 1447 s | about + 2374 s | about 926 s |

T5 has never run, so its time is **unknown**. It needs at least 3072
host operations (2 tickets and 1 claim per page), plus at least 256 drain
rounds, plus 64 reads. At 926 s spare, T5 fits after the full matrix only
if each of those operations averages under about 0.3 s. Nothing measured so
far bounds that figure. `guard-budget.py` has no T5 gate and no T5 charge.

## Options

### A. Smaller canary (for example 64 pages / 256 KiB)

- Budget: trivially fits. 128 tickets and 64 claims fit within one or two
  recycle turns, with almost no time or source bytes.
- Property: **weaker.** With fewer than about 32 pages (64 tickets) the case
  never needs identity recycling (`Identities` 64). Retirement against the
  other live bounds starts lower: above 4 pages for `Reservations` 4 and
  above about 8 pages for `Tickets` 16. Between 32 and a few hundred pages
  it touches recycling but not the scale. It no longer shows "a mapped file far larger
  than every live bound", and it is not the "full 4 MiB" the T5 row and
  `guest.py` require. It also needs a guest.py change (`PAYLOAD`), so it is
  code, not paper, and a fill re-pin.
- Verdict: rejected as a T5 pass. It could at most be a smoke check, and it
  must never be recorded as T5.

### B. Staged case (small canary in the batch, full canary later)

- Budget: the small stage as in A. The full stage has the same open time
  question as C or D.
- Property: the small stage is **weaker** (as A). Only the full stage proves
  T5, so staging adds a case and a harness change but no proof. Two canaries
  on one volume also spend source bytes twice: one full T5 per volume is
  the stated limit.
- Verdict: rejected. It adds harness work and a second partial result that
  could be misread as T5.

### C. T5 in the same run, moved later

The batch order is fixed: `credentials, sync, metadata, namespace,
mapped-pressure` (`controller.py` `CASES`, and the README rule that a plan's
requests are the five minus the deferred ones, in canonical order). Moving
T5 is a harness code change and a code review, not a plan edit.

- C1, T5 last, after T8: **impossible.** After T10's FENCED RESTART there is
  no live runtime (run plan: "T11 and T8 (no live runtime after FENCED)"),
  and T5 needs both live sessions.
- C2, T5 after T6, before T9: T5 must end before T9's gate. At 045's
  figures T6 ends by about + 1658 s (r39) and T9's latest start is
  + 2310 s, which leaves T5 at most about 650 s (about 0.2 s per
  operation). At r36 timing it is less, and 145's re-priced gates do not
  add room. That is against an unmeasured need of at least 3072
  operations. A T5 failure or overrun blocks both
  sessions, or eats T9's gate, and T9, T10 and T11 are lost.
- Property: **kept** (unchanged full case) if it runs.
- Verdict: rejected for now. It reintroduces the exact risk the deferral
  avoids: one unmeasured case can cost T9-T11 in the same run.

### D. Separate T5-scoped run (recommended)

A fresh run ID and run-owned volume. Its plan is the canonical batch with
**no** `deferred` key: T1-T4 run because they come first in the fixed
order. They are cheap, take no new code and leave T5 the state the batch
expects. T5 runs the unchanged full case and is correlated and released.
T6-T11 are **not in the plan**. They are recorded as "not in scope of this
run", never as fail or pass.

- Budget: bytes as in the table above, unchanged spec, one T5 on a fresh
  volume (the source-cut limit holds). Time: T1-T4 end by about + 1255 s
  (r39) to + 1447 s (r36), which leaves T5 about **1850-2045 s** before the
  reserve. That is about twice the spare after a full matrix (926-1128 s)
  and about three times C2's slot (about 650 s).
- Risk to T6-T11: **none**, because they are not in that run. If T5 blocks
  both sessions or the guard stops the runtime, nothing else is lost. The
  failure is T5's finding, and its resources are preserved as usual.
- Property: **kept in full.** Same case bytes, same spec values, same 4 MiB,
  same cross-domain hash.
- Completion (**CHANGED 2026-12-17**, task v45; old text: "What it does
  not give: zq3 completion ... A later full T1-T11 run ... is still needed
  to complete zq3"). The high-water mark stays per run, and a union of runs
  is not a mark (README, Direction). But under the
  [changed completion rule](../Direction.md#zq3-completion-rule--changed-2026-12-17)
  a D pass completes zq3 together with a companion run (T1-T4 and T6-T11
  held, T5 deferred) on the same candidate and spec, the two records naming
  each other. r40 is not that companion (older candidate). A full T1-T11
  run with T5 after T4 is no longer needed for completion, and by
  [D45-1](D45-1-enospc.md) it cannot pass on one 4 MiB volume. If one is
  ever filled anyway, D's measured T5 time must first show that T5 fits
  ahead of the 145 gates (`T7early`, latest start + 2004 s, GO at the
  slowest timing basis); otherwise full-matrix runs keep T5 deferred.
- This is not "an r41 just to repeat T1-T11" (observer, 2026-12-16): it
  targets the one remaining gap, and T1-T4 run only because the batch order
  requires them.
- What its fill must add (fill work, not this task): a `guard-budget.py` T5
  gate and charge, or an explicit fill statement that the guard's 3600 s is
  the only T5 bound. Also a check that `guest.py`'s per-call and per-case
  timeouts allow a slow T5. Today's 256-operation remark in `check_canary`
  covers the recorded calls, not the page faults. A sheet that stops after
  T5's release, with no lifecycle steps (`next` refuses: no remaining case),
  as it does today after T4 when T5 is deferred.

## Decision (default taken, Paul's rule of 2026-12-15)

- **Option D.** It is the safest option that keeps T5's property: it fails
  closed (T5's failure cannot cost T6-T11), changes the least (no spec
  change, no case change, no batch-order change) and keeps the full 4 MiB
  canary.
- A, B and C2 are not adopted. A and B are weaker. C2 keeps the property but
  risks T9-T11 on an unmeasured case. C1 is impossible.
- (History, 2026-12-15: "zq3's completion rule is **not** relaxed ...
  Completion still needs T1-T11 in one run.") **CHANGED 2026-12-17** (task
  v45, observer under Paul's standing rule, reason [D45-1](D45-1-enospc.md)):
  zq3 completes when T5 passes in its own run and T1-T4 plus T6-T11 hold in
  one other run on the same candidate and spec, each record naming the
  other ([Direction](../Direction.md#zq3-completion-rule--changed-2026-12-17)).
  Full-matrix runs keep declaring T5 `deferred` as now.
- Nothing changes in the code, the spec, the fill or the T5 row's
  deferral. The D run needs its own reviewed fill (gate, timeouts, scope)
  before it runs, under the standing rules (reviewed fills only, preserve
  failed resources, never with the three FreeBSD guests).
