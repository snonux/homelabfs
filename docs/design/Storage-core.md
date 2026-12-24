# Storage core: one design for file size, files, catalog copies and journal trim

> **What:** the design of the single-node storage core: the on-disk index,
> checksums per block, checkpoint and recovery, journal trim, the integrity
> checks, the acceptance list, the plan S0-S8 and the decisions D1-D13.
> **When:** before touching internal/storage, internal/index, internal/apply
> or the checkpoint and trim code of internal/fsservice; load only the part
> that holds your section. **Parts:** 5, in the table below; every old section
> link lands in the section map at the end. This summary is not normative; the
> text below decides.

<!-- kept text below, unchanged (task v55) -->

Task `n55`, 2026-12-17, **revision 4b** (after review rounds 1 to 4 and the
observer's decisions; sections 12 to 14 map every point). S2, S3 and S4
are implemented (see Performance.md and the S4 plan). It covers
`g55` (file size), `l55` (Export hashing and fsync), `m55` (catalog copy per
commit) and `k55` (single-node journal trim), and builds on `f55` (verified
journal tail). Evidence: task `i55`, `docs/Performance.md` "Write cost must not
grow with stored data".

**`fsapi.Filesystem` is kept unchanged** (`internal/fsapi/filesystem.go:146`,
one method, `Dispatch`). `fsapi.Command`, `fsapi.Result` and the NFS front end
do not change. All changes are below `fsservice`: in `storage`, `apply` and the
private parts of `fsservice`. The journal record and segment formats do not
change either.

Decisions are marked **D1..D13** and listed in section 10. Known limits are in
section 11.

<!-- end of kept text -->

## Parts

Split on 2026-12-23 (task v55) from this file at commit `9ce81948`. The parts
hold the rest of the old text unchanged except rebased links; `python3
tools/docs/split_doc.py verify docs/design/Storage-core.md` proves it. Line
numbers cited elsewhere refer to the old single file: find them in the last
column.

| Part | Sections | Old lines |
|---|---|---|
| [1. Current design, options and recommendation](Storage-core/01-current-design-and-options.md) | 1. The current design in brief; 2. Options; 3. Recommendation | 20-233 |
| [2. Formats, invariants, command order and checkpoint](Storage-core/02-formats-commands-checkpoint.md) | 4. Formats (4.1 to 4.3); 5. Crash and recovery argument (5.1 to 5.3) | 234-629 |
| [3. Recovery, trim and a crash at each step](Storage-core/03-recovery-trim-crash-steps.md) | 5.4 Recovery (D12); 5.5 Trim (D4); 5.6 A crash at each step, torn writes, a lost fsync, a stale checkpoint; 5.7 What the simulator cannot check, and how it is covered | 630-926 |
| [4. Integrity, trimmed receipts (D3), findings, acceptance](Storage-core/04-integrity-and-acceptance.md) | 6. Integrity: what is verified when; 7. How each finding is resolved; 8. Acceptance | 927-1219 |
| [5. Plan, decisions, known limits and revisions](Storage-core/05-plan-decisions-limits-revisions.md) | 9. Plan; 10. Decisions; 11. Known limits; 12. Changes in revision 2; 13. Changes in revision 3; 14. Changes in revision 4 | 1220-1415 |

## Section map

Every heading of the old single file under its old anchor, so links to
`#anchor` of this file keep working; follow the link to the part.

- <a id="1-the-current-design-in-brief"></a>[1. The current design in brief](Storage-core/01-current-design-and-options.md#1-the-current-design-in-brief)
- <a id="2-options"></a>[2. Options](Storage-core/01-current-design-and-options.md#2-options)
  - <a id="comparison"></a>[Comparison](Storage-core/01-current-design-and-options.md#comparison)
  - <a id="what-zfs-checksums-cover-and-what-they-do-not"></a>[What ZFS checksums cover and what they do not](Storage-core/01-current-design-and-options.md#what-zfs-checksums-cover-and-what-they-do-not)
  - <a id="zfs-record-size"></a>[ZFS record size](Storage-core/01-current-design-and-options.md#zfs-record-size)
- <a id="3-recommendation"></a>[3. Recommendation](Storage-core/01-current-design-and-options.md#3-recommendation)
- <a id="4-formats"></a>[4. Formats](Storage-core/02-formats-commands-checkpoint.md#4-formats)
  - <a id="41-new-and-changed"></a>[4.1 New and changed](Storage-core/02-formats-commands-checkpoint.md#41-new-and-changed)
  - <a id="42-affected-tests-messages-and-specs"></a>[4.2 Affected tests, messages and specs](Storage-core/02-formats-commands-checkpoint.md#42-affected-tests-messages-and-specs)
  - <a id="43-the-authenticated-digests-of-the-closure-checkpoint-d10"></a>[4.3 The authenticated digests of the closure checkpoint (D10)](Storage-core/02-formats-commands-checkpoint.md#43-the-authenticated-digests-of-the-closure-checkpoint-d10)
- <a id="5-crash-and-recovery-argument"></a>[5. Crash and recovery argument](Storage-core/02-formats-commands-checkpoint.md#5-crash-and-recovery-argument)
  - <a id="51-state-intervals-and-invariants"></a>[5.1 State, intervals and invariants](Storage-core/02-formats-commands-checkpoint.md#51-state-intervals-and-invariants)
  - <a id="52-command-order-of-every-write-and-fsync"></a>[5.2 Command: order of every write and fsync](Storage-core/02-formats-commands-checkpoint.md#52-command-order-of-every-write-and-fsync)
  - <a id="53-checkpoint-nothing-of-it-runs-on-the-worker"></a>[5.3 Checkpoint: nothing of it runs on the worker](Storage-core/02-formats-commands-checkpoint.md#53-checkpoint-nothing-of-it-runs-on-the-worker)
  - <a id="54-recovery-d12"></a>[5.4 Recovery (D12)](Storage-core/03-recovery-trim-crash-steps.md#54-recovery-d12)
  - <a id="55-trim-d4"></a>[5.5 Trim (D4)](Storage-core/03-recovery-trim-crash-steps.md#55-trim-d4)
  - <a id="56-a-crash-at-each-step-torn-writes-a-lost-fsync-a-stale-checkpoint"></a>[5.6 A crash at each step, torn writes, a lost fsync, a stale checkpoint](Storage-core/03-recovery-trim-crash-steps.md#56-a-crash-at-each-step-torn-writes-a-lost-fsync-a-stale-checkpoint)
  - <a id="57-what-the-simulator-cannot-check-and-how-it-is-covered"></a>[5.7 What the simulator cannot check, and how it is covered](Storage-core/03-recovery-trim-crash-steps.md#57-what-the-simulator-cannot-check-and-how-it-is-covered)
- <a id="6-integrity-what-is-verified-when"></a>[6. Integrity: what is verified when](Storage-core/04-integrity-and-acceptance.md#6-integrity-what-is-verified-when)
  - <a id="61-d3-why-a-trimmed-receipt-is-not-needed-single-node"></a>[6.1 D3: why a trimmed receipt is not needed (single node)](Storage-core/04-integrity-and-acceptance.md#61-d3-why-a-trimmed-receipt-is-not-needed-single-node)
- <a id="7-how-each-finding-is-resolved"></a>[7. How each finding is resolved](Storage-core/04-integrity-and-acceptance.md#7-how-each-finding-is-resolved)
- <a id="8-acceptance"></a>[8. Acceptance](Storage-core/04-integrity-and-acceptance.md#8-acceptance)
- <a id="9-plan"></a>[9. Plan](Storage-core/05-plan-decisions-limits-revisions.md#9-plan)
- <a id="10-decisions"></a>[10. Decisions](Storage-core/05-plan-decisions-limits-revisions.md#10-decisions)
- <a id="11-known-limits"></a>[11. Known limits](Storage-core/05-plan-decisions-limits-revisions.md#11-known-limits)
- <a id="12-changes-in-revision-2"></a>[12. Changes in revision 2](Storage-core/05-plan-decisions-limits-revisions.md#12-changes-in-revision-2)
- <a id="13-changes-in-revision-3"></a>[13. Changes in revision 3](Storage-core/05-plan-decisions-limits-revisions.md#13-changes-in-revision-3)
- <a id="14-changes-in-revision-4"></a>[14. Changes in revision 4](Storage-core/05-plan-decisions-limits-revisions.md#14-changes-in-revision-4)
