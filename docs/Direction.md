# Project direction (2026-12-17)

> **Summary (not normative; the text below decides).** What: Paul's current
> direction for all agents. When: before choosing or ordering work.
> Sections: Work in parallel, Current direction, Why, Direction (numbered items), How agents
> apply this, Model choice for stuck work, Long term.

Paul changed the guest path on 2026-12-17: from virtio-9p with a custom Linux
kernel to a local NFS mount with the stock Rocky kernel. The plan is
[NFS guest path](NFS-guest-path.md). This file applies to every agent until Paul
changes it. It does not lift any hard rule in `AGENTS.md`. The direction of
2026-12-14 is kept below as history.

## Work in parallel (Paul, 2026-12-24)

Paul's decision of 2026-12-24, relayed by the observer session: more parallel
work on HomelabFS, as a standing rule. It ends the pause of 2026-12-23 ("no new
feature, no work across several servers except `9d5`"), whose goals `7b5`, `b55`
and `o55` are reached. It lifts no safety rule and no review.

1. Keep about six independent lines of work running, each with its own author,
   branch and task, in the cloud where it needs nothing from the laptop. Six is
   the observer's estimate of what review and merging can carry, not Paul's
   number. When a line ends or waits, start the next ready task.
2. Started with this rule, beside `9d5` and `rc5`: `hb5` (first step: review of
   the branch `sc5-quiet-receiver`), `mb5`, `cw3`.
3. Prefer tasks that open up others, and tasks in different areas. Two lines
   that change the same files merge one after the other.
4. Still one at a time: merges to `main`, and lab windows.
5. Until the end of 2026-12-24 a finding becomes a task only if it can lose data
   or make a volume unusable on a single server, or blocks a running line. Every
   other one is a line on the open task of its area.

## Current direction

1. **Two lines of work, side by side.** The NFS guest path (now `955`, `a55`,
   `b55`, then `d55`) and the distributed native proof (now `105` plus `s15`,
   then `205`). The y45 split is complete. If capacity is short, the NFS gate
   and the native proof go first.
2. **9p is removed.** No new 9p, custom-kernel, exporter or zq3 work, and no zq3
   lab window. NFS10 (`d55`) removed the code after the NFS gate had passed
   (G1-G10, 2026-12-23); the tag `last-9p` has the last commit with it.
3. **zq3 is superseded, not passed.** Its best result stays r40. The NFS guest
   gate G1-G10 replaces it.
4. **Code wiring no longer waits for a guest gate** (observer decision under
   Paul's standing rule). The guest path and the core meet only at
   `fsapi.Filesystem`. Wiring stays off by default, with the default path proven
   unchanged by its own reviewer. Use on shared hosts and canaries still waits
   for the NFS gate (`b55`). Lab runs keep all their own rules.
5. **Keep it small.** No new broad spec, simulation or codec work. Exception: a
   new message that authenticated formation (`z45`) needs, and the short NFS
   contract in the plan.
6. **Measure progress** by the furthest NFS gate passed and by the distributed
   parts that run in the real daemon, not by the number of closed tasks.

7. **Optimize wall-clock completion time (Paul, 2026-12-20).** Keep the scope
   and safety bar; remove waiting, duplicate work and late dependency surprises:
   - **P0, NFS:** review and merge `n65`; run `955` off the lab in parallel with
     `a55`'s preflight/window; then run `b55`. `a55` may prepare through W5c
     before `n65`, but W6 onward and `b55` require its fix. S5/S6, emergency
     wiring and documentation cleanup do not gate `b55`. Record each G gate
     separately and resume a failed gate on the same reviewed candidate instead
     of repeating earlier passes. `d55` then removed the 9p path and its
     test burden.
   - **Native distributed proof:** `105` (daemon retention/resync) and `s15`
     (real isolated fence executor) precede `205`; `jr3` and the dependent
     native suites carry the later acceptance. Closing the old parent tasks is
     bookkeeping, not native evidence. Do not reopen their completed children
     or start new simulation-only work instead.
   - **Storage:** finish `m65`, then `q65`; `j65` follows `m65`, and `o55` runs
     after both `m65` and `q65`. `k55` is their parent. None of these gates
     `b55`; the power-cut proof still gates canaries.
   - **Release tail:** use non-conflicting capacity for the already-ready `ur3`
     and `t15`, then their CSI/snapshot dependents. Keep packaging (`tr3`),
     restore (`or3`/`nv3`) and deployed smoke (`cw3`) dependencies visible.
     Shared-host and canary use still waits for the applicable gates.
   - **Defer:** `e65`, `m15`, `n15` and `o15` wait for `205`; `p65` waits for
     `a55`; `k65` waits for `b55` and becomes obsolete if `d55` removes its
     target. `p55`, `u55` and the remaining `v55` work do not displace P0 work.
   - **Orchestration:** use a fresh orchestrator context per day or milestone;
     worker/reviewer completion notifications drive handoffs where the harness
     provides them. Do not rely on frequent polling to notice finished work.
     Keep the 30-minute observer cadence for an active lab window, but use
     notifications or a lower cadence when no window or live worker needs it.
     Use the fixed worker-prompt checklist before every launch. Ordinary tasks
     keep the two-round review budget; independent durability/fencing review is
     not skipped, and non-blocking findings become follow-ups rather than new
     rounds.

When choosing work, resume genuinely active started tasks first, then launch
non-conflicting ready work in waves in the lane order above. The NFS P0 tasks
carry `+p0`; select them with `ask ready +p0 sort:priority-,urgency-`. Core
wiring tasks may be developed in parallel on their own branches, but merge one
at a time, each re-tested on the then current `main` (2026-12-22; replaces the
observer's limit of two at once, 2026-12-17). Off by default, an unchanged
default path and independent durability/fencing review still apply to each.
Tasks sharing files or a lab resource still serialize or use isolated worktrees. A paused or
merely parent task is not an active worker.

# Earlier direction (2026-12-14), history

Superseded where it says that zq3 comes first or that wiring waits for zq3. The
section on stuck work still applies.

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
4. **Measure progress by milestones.** The README's one status paragraph
   names the milestones: the furthest NFS gate passed (and zq3's closed
   high-water mark) and the distributed-core parts that run in the real
   daemon. `docs/Progress-report.md` carries the detail. Do not use the
   number of closed tasks as a progress measure.

## How agents apply this

- When choosing work, prefer in this order: zq3 run work and the zq3 harness
  tasks, then the first wiring wave, then review follow-ups. Skip pending
  spec, sim or codec tasks that would start new pre-zq3 work.
- Every zq3 run record states the new high-water mark (or that it did not
  move) and classifies the stop as a product defect or a harness/procedure
  defect.
- Record each run in `docs/lab/results`; change the README status
  paragraph only when the high-water mark moves, by replacing its text
  (AGENTS.md, documentation rule).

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
Reading (the observer session's, not Paul's words): the guest path is
transitional. Prefer the smallest solution for it. No work starts for the native
path now.
