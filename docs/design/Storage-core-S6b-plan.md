# Storage core step S6b: torn-block exception with a durable L0 (m65)

> **What:** the plan for task m65, storage step S6b (plan only, no code): the
> torn-block exception bound by a durable per-epoch L0, the journal sync J0
> before the redo, durable acceptance records, the upgrade check U1 and the
> guard bucket s6b-open, every kill point with its outcome, the crash harness
> cases, the probes on paper, bounded reopen time, the commit order and the
> open questions with their defaults; since commit 9 also the implementation's
> decisions (section 9; implemented on `claude/m65-s6b-impl`, Trim still off
> by default). **When:** before coding S6b, when
> reviewing it, and before Trim is turned on anywhere outside tests; load only
> the part you need. **Parts:** 3, in the table below; every old section link
> lands in the section map at the end. This summary is not normative; the text
> below decides.

<!-- kept text below, unchanged (task v55) -->

Task m65, plan only, 2026-12-19, cloud container, on `main` at `07c1ea2`.
Read: `REVIEW-k55s6.md` rounds 1-4 with appendices B and C (branch
`origin/k55s6-review-1`); [S5 plan](Storage-core-S5-plan.md) (status,
sections 4, 6, 8, 9); [Durability](../spec/Durability.md) "Reuse of the
store" and "Journal trim"; [crash harness](Storage-crash-harness.md);
`internal/storage/{blocks,reopen,committer}.go`, `internal/apply/recover.go`,
`internal/index/{index,bolt,digest}.go`, `internal/journal/segment/writer.go`,
`internal/fsservice/service.go`. Decisions taken under the standing rule
(safest default, recorded) are **Q1..Q21** in section 8.

**Review m65 round 1 (BLOCKED, `REVIEW-m65.md` on `origin/m65-review-1`)
is addressed:** (1) the redo reads only durable frames (J0, rows J1-J3);
(2) an `absent` L0 is legitimate when the suffix creates or reclaims the
object; (3) each acceptance is durable with its sum, and the total of all
passes is carried through P+1 (rows A1-A3); (4) the missing rows and cases
are added; (5) no format version change: `redo` is an optional bucket of
HFSIDX 2.0 (Q5). Non-blocking: old commits 6 and 7 merged; clause D counts
only applied ops; the ZFS ordering assumption (Q20); the outside
cut-then-extend case named (D5).

**Review m65 round 2 (BLOCKED, `b5283458`) is addressed as well:**
- (1) A redo begun by an S6a binary is excluded by an upgrade
  precondition, enforced where it can be: a Meta key `s6b-epoch`, which
  S6b writes with every record, plus the check U1. Lemma 1 is restated
  for S6b redos only, Q20 gains the one-dataset condition, and the cases
  `upgrade-from-s6a` pin the rule.
- (2) E2 and E5 have named cases, and a `held` arm makes E5's E1 and E3
  tails reachable.
- The non-blocking points are fixed: J2's Simulator variant, the Writer's
  bucket delete and the Model, a running count key, the wording of Q14
  and Q20, and the downgrade note on the Meta key.
- The plan is split into an index plus parts (AGENTS.md).

**Review m65 round 3 (BLOCKED, `d3f5a5e5`) is addressed as well.** The gap
U3 (an S6a redo over a record S6b wrote) is closed in code, as the reviewer
designed it. A guard bucket, `s6b-open`, is present whenever S6b holds a
floored epoch whose suffix may be non-empty, so after any S6b crash an
S6a binary refuses the index (`ErrVersion`). U3 becomes a refusal, Q21
becomes a code rule, and new cases and mutants pin it. Non-blocking: why
E2's "count 0" is deterministic.

**Review m65 round 4 (BLOCKED, `d227c199`) is addressed as well.** After a
clean stop, two orders of events got round both guards: (a) S6b restarts
and crashes before its first floored commit; (b) after a downgrade, S6a
writes a suffix, crashes before any commit, and partly redoes P. Both are
closed in commit 1, as the reviewer proposed:
- (i) the clean-stop commit deletes both `s6b-open` and `s6b-epoch`;
- (ii) every S6b start on a floored record puts both in one synced
  `Update` (the **guard put**, point `storage.guard-put`) after U1 and the
  redo checks, before the L0 write and before `NewWriter`, so no frame is
  appended without them.

The reader states, rows U1-U8, cases, mutants M-r and M-s, commit 1, Q21
and the downgrade remedy are re-derived from that.

<!-- end of kept text -->

## Parts

Split on 2026-12-17 (task v55) from this file at commit `c8566246`. The parts
hold the rest of the old text unchanged except rebased links; `python3
tools/docs/split_doc.py verify docs/design/Storage-core-S6b-plan.md` proves
it. Line numbers cited elsewhere refer to the old single file: find them in
the last column.

| Part | Sections | Old lines |
|---|---|---|
| [1. Scope, the merge rule and where L0 lives](Storage-core-S6b-plan/01-scope-rule-l0.md) | 0. Base and scope; 1. The rule; 2. Where L0 lives | 58-358 |
| [2. Kill points and crash harness cases](Storage-core-S6b-plan/02-kill-points-harness.md) | 3. Kill points; 4. Crash harness cases | 359-612 |
| [3. Probes, bounded reopen time, commits, open questions](Storage-core-S6b-plan/03-probes-bounds-commits-questions.md) | 5. The probes on paper; 6. Bounded reopen time, and when Trim may go on; 7. Commits, in order; 8. Open questions and the defaults taken; 9. Implementation decisions (added) | 613-810 |

## Section map

Every heading of the old single file under its old anchor, so links to
`#anchor` of this file keep working; follow the link to the part.

- <a id="0-base-and-scope"></a>[0. Base and scope](Storage-core-S6b-plan/01-scope-rule-l0.md#0-base-and-scope)
- <a id="1-the-rule"></a>[1. The rule](Storage-core-S6b-plan/01-scope-rule-l0.md#1-the-rule)
- <a id="2-where-l0-lives"></a>[2. Where L0 lives](Storage-core-S6b-plan/01-scope-rule-l0.md#2-where-l0-lives)
- <a id="3-kill-points"></a>[3. Kill points](Storage-core-S6b-plan/02-kill-points-harness.md#3-kill-points)
- <a id="4-crash-harness-cases"></a>[4. Crash harness cases](Storage-core-S6b-plan/02-kill-points-harness.md#4-crash-harness-cases)
- <a id="5-the-probes-on-paper"></a>[5. The probes on paper](Storage-core-S6b-plan/03-probes-bounds-commits-questions.md#5-the-probes-on-paper)
- <a id="6-bounded-reopen-time-and-when-trim-may-go-on"></a>[6. Bounded reopen time, and when Trim may go on](Storage-core-S6b-plan/03-probes-bounds-commits-questions.md#6-bounded-reopen-time-and-when-trim-may-go-on)
- <a id="7-commits-in-order"></a>[7. Commits, in order](Storage-core-S6b-plan/03-probes-bounds-commits-questions.md#7-commits-in-order)
- <a id="8-open-questions-and-the-defaults-taken"></a>[8. Open questions and the defaults taken](Storage-core-S6b-plan/03-probes-bounds-commits-questions.md#8-open-questions-and-the-defaults-taken)
- <a id="9-implementation-decisions"></a>[9. Implementation decisions](Storage-core-S6b-plan/03-probes-bounds-commits-questions.md#9-implementation-decisions)
