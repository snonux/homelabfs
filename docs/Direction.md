# Project direction (2026-12-14)

Paul decided this on 2026-12-14 after a progress review. It applies to every
agent working on HomelabFS until Paul changes it. It does not lift any hard
rule in `AGENTS.md`.

## Why

The task count is not the problem. New tasks may appear as fast as old ones
close. The problem is the critical path:

- zq3 (single-node 9p deployment gate, open since 2026-10-27) reached T1-T4
  for the first time in r28 on 2026-11-30. No run since has got further:
  r29 failed at T2, r30 passed T1-T4 again but a fill defect stopped T6-T11,
  r31 and r33 failed at T2.
- Up to r28, each run exposed a new HomelabFS defect, and fixing it moved the
  run forward. Since r29, most stops come from the harness and run procedure
  (aborted attempts before any host change, a fill pin defect, the guest SSH
  phase probe, SSH dispatch transport), not from the filesystem.
- Each run costs about a day: a new fill, up to two review rounds and a
  disruptive VM window. A stop at T2 throws all of that away and restarts at
  T1.
- Meanwhile the replication, recovery, emergency and layer-3 splits (R*, RC*,
  EM*, SN*) merged a large amount of spec, TLA, codec and simulation code
  that is explicitly "not wired". About 20 wiring tasks wait behind zq3. The
  longer that code stays unwired, the more likely it is to need rework when
  it meets the real fsservice, normalnode and daemon.

## Direction

1. **No new pre-zq3 spec, sim or codec work.** Do not split umbrella tasks
   further and do not start new simulation-only, spec-only or codec-only
   tasks. Finish what is already started; small review follow-ups to merged
   work are fine. Exceptions need Paul.
2. **Make one zq3 run finish.** zq3 work has priority over everything else:
   - harden the harness and run procedure, especially SSH dispatch and the
     guest phase probe, and catch harness defects before a VM window (for
     example a rehearsal of the dispatch path that does not stop Rocky);
   - let a run resume from the last released test instead of restarting at
     T1, so a stop at T6 does not cost T1-T4 again;
   - reduce per-run overhead: when only a few pins change, review the
     difference from the last reviewed fill, not the whole fill.
   A run still uses only a reviewed fill, and every hard rule still applies.
3. **Start wiring once T1-T4 have passed.** The first wiring wave no longer
   waits for the complete T1-T11 gate. T1-T4 passed in r28 and r30, so R10
   (`wy4`) and R11 (`xy4`, after R10) no longer depend on zq3. W1 (`zz4`) is
   not in this wave: it also depends on R20-R22 (`6z4`, `7z4`, `8z4`), which
   keep their zq3 dependency, so W1 follows the next reassessment. Two
   conditions:
   - the single-node default path, which zq3 tests, must not change
     behaviour: new wiring sits behind configuration that is off by default
     until the distributed tests cover it;
   - zq3 runs keep using their pinned candidate, so wiring on main does not
     change what a zq3 run tests.
   The later wiring and lab tasks (R20-R22, W1-W10, EW1-EW4) keep their zq3
   dependency until R10 and R11 have landed; then reassess them with Paul,
   starting with R20-R22 because W1 needs them.
   - **2026-12-17 (Paul, relayed by the observer session):** R20 (`6z4`) and
     R21 (`7z4`) may start before zq3 is complete. They are off by default,
     the single-node path that zq3 tests must not change behaviour, and the
     pinned zq3 and d45 candidates must not pick this work up. R22 (`8z4`),
     W1 (`zz4`) and everything later keep their zq3 dependency. No lab use
     is included, and T5/d45 work keeps priority when they compete.
   - **2026-12-17 (Paul, relayed by the observer session):** R22 (`8z4`) and
     W1 (`zz4`) may also start before zq3 is complete, on the same terms;
     `8z4` follows `7z4`'s merge and `zz4` follows `8z4`. W1 reaches into
     fsservice and the daemon, so it also needs explicit proof, checked by
     its own reviewer, that the default path is unchanged: no new state,
     files, goroutines or admin behaviour with the configuration off. W2
     onwards, the EW tasks and the R lab tasks keep their zq3 dependency
     until each is reassessed. Paul also asked that later design and
     ordering questions be settled by the recommended default without
     asking him; the AGENTS.md hard rules are unchanged.
   - **2026-12-17, the d45 candidate (observer decision under Paul's
     "do what you recommend"):** the d45 diagnostic candidate (`j45`,
     `88f79061`, from `80288f37`) deliberately carries 6z4's off-by-default
     R20 wiring, an exception to "the pinned candidates do not pick it up".
     Its review confirmed the default path is unchanged, its default-path
     tests pass on that commit, and leaving it out would have meant a
     separate untested branch. 7z4, 8z4 and zz4 stay out of that candidate.
   - **2026-12-17, y45, the W1 remainder (observer decision under Paul's
     standing rule):** y45 may start before zq3 is complete, on zz4's
     terms: off by default, no lab use, no production data, and an
     unchanged default path proven and checked by its own reviewer. It is
     split into small reviewable tasks, in this order: authenticated
     formation and its transport first; then half-formed-group recovery;
     then daemon keys, the transition controller and the restart driver;
     R07/RC15 go in where they fit. **Explicit exception to item 1:** if
     authenticated formation's transport needs a new message, that spec
     and codec work is allowed before zq3. The exception covers only that
     transport; other new pre-zq3 spec, sim or codec work stays out.
4. **Measure progress by milestones.** The README's Current status leads with
   the zq3 high-water mark (furthest test passed and released, run and date)
   and the number of distributed-core parts that run in the real daemon. Do
   not use the number of closed tasks as a progress measure.

## zq3 completion rule — CHANGED 2026-12-17

**Changed rule.** The observer session decided this on 2026-12-17 under
Paul's standing rule (AGENTS.md: take the safest sensible default and record
it); it is also recorded in [Progress-report.md](Progress-report.md)
(commit 2848a13) and in [D45-1](lab/D45-1-enospc.md#sequencing-the-credit-run-and-the-t5-run).

- **Old rule (replaced):** zq3 is complete only when T1-T11 all pass and are
  released in one run.
- **New rule:** zq3 is complete when T5 passes in its own run **and** T1-T4
  plus T6-T11 hold in one other run (the companion run). Both runs use the
  **same candidate and the same spec**, and each run record names the other.
- **Reason:** [D45-1](lab/D45-1-enospc.md) shows that by the spec T5 cannot
  follow T1-T4 on one 4 MiB volume. Unlinked, unpinned objects keep counting
  against the fixed `LogicalBytes` until an authorized reclaim, and the
  controlled runtime forbids one. So T5 must be the first writer on a fresh
  volume, and "T1-T11 in one run" can never be met as written.
- zq3-r40 does not count as the companion run: its candidate is older.
- The per-run high-water mark (item 4) stays as defined: it counts only what
  passed and was released in one run and is not a union of runs. Completion
  is the only thing judged across the two runs. T11 stays marked weaker
  (host-exchange, K04) unless a run improves it.
- **Order:** r45, q45 and s45 merged; then one candidate is built; then the
  companion run (T1-T4 and T6-T11, T5 deferred; its T1-T4 are also T5's
  `resumed` credit); then the T5 run on the same candidate, with T5 as the
  first writer on a fresh volume.

## Limit on 9p work (observer decision, 2026-12-17)

The observer session decided this on 2026-12-17 under Paul's standing rule.
The 9p path is transitional, so its work is capped:
- Finish the 9p tasks already started (q45, r45, s45, v45 and x45). File
  no new 9p speed or exporter work.
- Then run the two planned runs: the companion run, then the T5 run
  ([completion rule](#zq3-completion-rule--changed-2026-12-17)).
- If T5 then fails on speed or another basic limit, start no new round of
  fixes. Record T5 as a known limit and move the effort to the distributed
  core.
- A small harness or fill mistake gets one repeat of the affected run.
- **Capacity (same decision):** if capacity is short, y45's split tasks
  (item 3) go before any optional 9p work.

## How agents apply this

- When choosing work, prefer in this order: zq3 run work and the zq3 harness
  tasks, then the first wiring wave, then review follow-ups. Skip pending
  spec, sim or codec tasks that would start new pre-zq3 work.
- Every zq3 run record states the new high-water mark (or that it did not
  move) and classifies the stop as a product defect or a harness/procedure
  defect.
- The companion run's record and the T5 run's record name each other, the
  shared candidate and the spec, and state whether together they meet the
  [changed completion rule](#zq3-completion-rule--changed-2026-12-17).
- Update the high-water line in `README.md` with every run record.

## Model choice for stuck work (Paul, 2026-12-14)

When a task is stuck, the orchestrator moves it to Claude Fable 5.2
(`claude-fable-5-2`), starting at effort `medium`, as a sub-agent. Default
work stays on the session's normal model. A task counts as stuck when any of
these holds:

- the same zq3 stop class or test (for example T2) recurs in two runs, or a
  run finding (R<n>-<m>) is not root-caused after one fix attempt;
- a task needs a third review round, or a worker has handed it back twice;
- a task has made no merged progress for more than a day of active work.

Uses that fit Fable best: root-causing product defects found by zq3 runs,
the pre-mortem of the next run (read the recent run records, the harness and
the T2-T11 code paths, list every way the run can still fail), and fill
reviews. Raise to `high` only if `medium` does not crack it. Record the model
and effort on the task. Cloud workers take `--model claude-fable-5-2 --effort
medium` where the launcher passes them through; otherwise a local Agent with
model `fable` is acceptable for these tasks.

## Long term, out of scope now (Paul, 2026-12-17)

Paul: "long in the future (out of scope right now) we will be running
kubernetes workloads natively on freebsd anyways, once it is supported."
Reading (the observer session's, not Paul's words): the 9p guest bridge and
its custom Linux kernel are a transitional path; long term, workloads reach
HomelabFS through FUSE on the FreeBSD host. No work starts for this and no
current task changes; zq3, T5 and d45 go on as planned. If closing the last
9p gaps turns out to be expensive after d45, weigh that cost against the
distributed core and the host FUSE path, which are needed either way.
