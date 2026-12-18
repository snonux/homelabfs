Review round 1 for task k55plan

Reviewed: `origin/claude/worker-card-task-96yzm5` (one commit, `9c981b77`
"k55: plan for storage steps S5 (reuse) and S6 (journal trim), no code")
against `origin/main` (`611ec1cc`, which is the merge base). Host: `vm` (cloud
container). The brief named the branch with a local file path; the task id
k55plan and the header `claude/worker-card-task-96yzm5` identify this branch,
the only one with a k55 plan commit.

Checks run:
- No `ask` CLI in the cloud, so the criteria were not read with
  `ask info k55plan`, and the brief's "task as given to the worker" section is
  empty. Criteria taken from the commit message and from `Storage-core.md`
  rows S5/S6 and 5.5: a plan, no code, for a single-node trim behind a
  verified checkpoint that `105`/`8r3` extend with only a replica condition.
  This is not a blocker.
- No crap-check script in the cloud. Not run, not a blocker.
- `git diff --stat origin/main...HEAD`: 3 files, docs only
  (`docs/design/Storage-core-S5-plan.md` +423, `docs/Index.md` +1,
  `tools/docs/doc_index.py` +1). No Go code, so card steps 2 and 4-6 (build,
  tests, `-race`, mutants, red first) are skipped as the card says.
- No deleted file and no test touched (`git diff --name-status`). No golden
  or format file changed. `docs/spec/Takeover.md` and takeover code are not
  touched, so the cache domain rule check does not apply.
- Docs: `doc_index.py check` OK (113 live docs, Index 172 lines/16572 B);
  `check_doc_size.py` OK (new doc 423 lines/29287 B, under 600/48 KiB, has a
  summary block); `check_readme_size.py` OK (107 lines/5462 B);
  `check_links.py` on the new doc OK; `pytest tools/docs` 62 passed.
- Read AGENTS.md, `docs/Direction.md` "Current direction",
  `docs/design/Storage-core.md` 5.5 and rows S5-S7, a65's
  `Storage-crash-harness.md` (F1, F2, point table) on
  `origin/claude/worker-card-task-11m1hx`.
- Checked the plan's code citations against `main`: `index/checkpoint.go:48`
  (record with Through/Floor/NextFloor), `index/bolt.go:47` (NoSync),
  `segment/types.go:64` (PreviousSeal; nil requires stream start at 1),
  `segment/recovery.go:222`, `segment/writer.go:116-129` (rotation),
  `checkpoint/checkpoint.go:208` and `:273` (Trim, ascending unlink),
  no importer of `internal/checkpoint` outside the package,
  `retention/trim.go:154`, `retention` `s%020d.hfsn` names,
  `retention.Calculate` over `delivery.Derive`, `apply/replay.go:106`,
  `:221` (running `sha256.New()` at `:223`), `:236`, `apply/operation.go:108`,
  `fsservice/service.go:664` (refuses PreviousSeal and Repair),
  `fsservice` `discover` and `rebuildTail`, `journal_index.go` (64 bytes,
  4 MiB cap), `committer.go` comment "C1-C3 and C7-C9 are S5's and S6's",
  `nfsfront/nfsdev/volume.go:231` (`freshID` workspace per start),
  `Performance.md` 1.5 s for 4,008 frames. All hold, apart from the one
  below.
- Checked the design claims: 5.5 "exactly that SEAL, or leave it", PREPARED
  as the single-node input, an unknown pin blocks, T2 order, hard-limit peak
  `5 x 2I + I/2` (168 MiB at 16 MiB), S6 defaults 131,072 frames/512 MiB,
  8 MiB segments, catalog 3.0 at S6, `SuspendRestart` refuses with trim on,
  both switches gated on `o55`. Consistent.

BLOCKING:
- `docs/design/Storage-core-S5-plan.md:60`, inventory row
  `internal/storage`, under "What exists today" on `main` at `611ec1c`: it
  lists failpoints `index-reset` and `index-keep` as existing. They are not
  on `main` (`grep -rn 'index-reset\|index-keep' --include=*.go .` finds
  nothing). They come from the a65 branch under review
  (`Storage-crash-harness.md` lines 20, 75-76 on
  `origin/claude/worker-card-task-11m1hx`). This is a false doc claim (card
  item 7). Fix: move the two names to an "a65 (under review)" note, or drop
  them from this row.

NON-BLOCKING:
- `Storage-core-S5-plan.md:242-243`, 6.1 condition 6, says the segment is
  "not the segment whose OPEN is the first durable OPEN after the floor".
  That segment lies above the floor and is never a T2 candidate, so the
  condition as written guards nothing. Section 7 states the intended rule:
  "T2 keeps any segment that is not followed by a verified OPEN naming its
  SEAL". Make 6.1 item 6 say the same, because this is the list the
  durability review will check one condition at a time.
- Pre-existing, not in this diff: `docs/Performance.md:402` says "until
  storage step S5 (task k55: journal trim ...)". That contradicts K1 (S5 =
  reuse, S6 = trim) and the plan's own section 1 (S5 alone does not bound
  restart time). Correct it when S5 lands.
- K9 and B6 add a refusal to the frozen 9p `SuspendRestart` and to the
  controlled source/view paths. The design's S6 row already decides this,
  but Direction item 2 freezes 9p. When S6 is coded, state in that task that
  this is the design's minimal fail-closed guard and no new 9p work.
- Section 9, `TestRestartBoundedByHistory`: at N = 4,000 one-byte commits
  (about 8,000 frames) with 1 MiB intervals, the journal may still be below
  one trim window. The "64,000 at most twice 4,000 plus a constant" check
  still fails without trim, so it is not a false pass. A fixed upper bound
  in frames as well would make the assertion clearer.
- Citation drift: `replay.go:221` points two lines above `sha256.New()`
  (`:223`), and `nfsdev/volume.go:231` is at
  `internal/nfsfront/nfsdev/volume.go`. Cosmetic.
- Doc sizes are within limits (see Checks), so there is nothing to report
  for the merger.

Verdict: BLOCKED

---

Review round 2 for task k55plan

Reviewed: `c9edf0f6` "k55: S5 plan review round 1 fixes" on
`origin/claude/worker-card-task-96yzm5` (diff `9c981b77..c9edf0f6`, one file,
`docs/design/Storage-core-S5-plan.md`, +15/-8). Host: `vm`.

Checks run:
- Round-1 BLOCKING (line 60): the row now lists only the committer test hooks
  `cut`, `commit-pages`, `commit-meta`, `commit-reread`, `layer-dropped`,
  `hard-limit-wait` (`committer.go`, all present on `main`, lines 110-199). It
  marks `failpoint.StorageNames()`, the apply points, `index-reset` and
  `index-keep` as a65 (under review). True: `grep` finds none of them on
  `main`, and all are on `origin/claude/worker-card-task-11m1hx`. **Fixed.**
- NB 1 (6.1 condition 6): it now reads "closed and followed by a verified
  OPEN that names its SEAL; T2 keeps any segment not followed by such an
  OPEN". This matches section 7 and is a real guard. Fixed.
- S6 9p note (B6): it now says the refusal is the design's minimal fail-closed
  guard on frozen 9p, not new 9p work (Direction item 2). This agrees with
  K9 and with design row S6. Fixed.
- NB 4 (frame bound): it adds `ceil(5 x 2I / f) + ceil((I/2) / f)` frames,
  with `f` the smallest frame, for the retained journal and for frames
  verified at restart, whatever N. This follows from the byte bound of
  design 5.5 (every frame is at least `f` bytes). It is a fixed bound, so a
  trim that does nothing fails it at N = 64,000. Fixed.
- NB 5 (citations): `replay.go:223` (`sha256.New()`) and
  `internal/nfsfront/nfsdev/volume.go:231` (`freshID`) are right. Fixed.
- Summary block compared with the text: the What/When/Sections lines still
  match sections 0-10. Nothing in the fixes changes a claim the summary
  makes.
- Doc checks on the task branch (a worktree at `c9edf0f6`): `doc_index.py
  check` OK (113 live docs, Index 172 lines/16572 B); `check_doc_size.py` OK
  (plan 430 lines/30128 B, under 600/48 KiB, summary block present);
  `check_readme_size.py` OK; `check_links.py` OK; `pytest tools/docs` 62
  passed. On this review branch `doc_index.py check` fails only because of
  `REVIEW-k55plan.md` itself (not in the index). That is the review file,
  not the task.

BLOCKING: none

NON-BLOCKING:
- `Storage-core-S5-plan.md` 6.3, first sentence (new in this fix): "on
  `main` today only the committer's test hooks exist" leaves out the
  segment rotation hooks, which are on `main` too: `before-rename`
  (`segment/recovery.go:420`), `before-create` and `after-create`
  (`segment/writer.go:236`, `:245`). Only their registered `segment.*`
  names are a65's. Suggested wording: "only the committer's and the
  segment writer's unregistered hooks exist". Same paragraph: one line is
  about 230 characters and was not rewrapped (cosmetic).
- Section 9's fixed frame bound holds only while no holder blocks the floor
  (no unresolved PREPARED) and no redo commit is lost (design: 328 MiB
  then). The workload has neither, but the test should state it.

Verdict: PASS
