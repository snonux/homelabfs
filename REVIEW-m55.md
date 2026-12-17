```text
Review round 1 for task m55 (+ l55 part 2) = s4plan-review-1 of the recovery split
Host: vm (uname -n). Branch reviewed: claude/s4-homelabfs-phase1-plan-m62cp2 at 1ee6bfc,
base origin/main 8fc9308 (merge base). Diff: docs/design/Storage-core-S4-plan.md (+454),
docs/Index.md (+1), tools/docs/doc_index.py (+1). A plan only, no code: reviewed as a
safety design against docs/design/Storage-core.md, Durability/Direction/AGENTS and the
code it names on main (internal/apply, internal/storage, internal/fsservice,
internal/journal/segment, internal/nfsbudget), the S2 branch
claude/homelabfs-storage-lazy-plan-si3g44 (d8abf4f) and the S3 branch
claude/s3-storage-step-bwbvhv.

Checks run:
- git diff origin/main...origin/claude/s4-homelabfs-phase1-plan-m62cp2: docs only;
  no Go, no test removed, no golden or v1/E2 format touched; Takeover.md and takeover
  code not touched (Cache domain rule check not applicable).
- go build ./... on the task branch: OK (sanity only; no code changed, so test,
  -race, mutants, frozen-9p package runs and red-first do not apply - card items 2, 4-6).
- `ask info m55`: not available in the cloud container. crap-check.sh: not available
  (and not applicable to a docs-only change). Neither counts as a blocker.
- python3 tools/docs/check_doc_size.py: OK (plan 454 lines, 29,872 bytes, has summary block).
- python3 tools/docs/doc_index.py check: OK (Index.md 185 lines, 18,278 bytes).
- python3 tools/docs/check_links.py docs/design/Storage-core-S4-plan.md: OK.
- python3 tools/docs/check_readme_size.py: OK (107 lines, 5,424 bytes).
- Line references spot-checked on main 8fc9308: advance.go:84-87/:117-136, replay.go
  :157 (Format) and per-effect Export/publish, restart.go:35, progress.go:72,
  operation.go:73, lifetimes.go:57/:145, execute.go:68, service.go:71/:306/:430-447,
  mutation.go:527, catalog.go:76-97: all correct. nfsdev/volume.go:231 is
  internal/nfsfront/nfsdev/volume.go:231 (fresh workspace per open): correct.
- Verified in code: normal start = apply.Replay -> storage.Format into fresh roots
  (replay.go:157, nfsdev fresh workspace); S3 openIndex unlinks index.db on every
  Format/Open/Restore (S3 blocks.go:207), so the index is a deletable cache through
  S4b; the only reader of the progress root besides Replay's checkProgress is the
  frozen SuspendRestart/Reopen pair (readCatalog demands APPLIED for this workspace
  at index len(selected)-1), which the plan's new publish-at-suspend step satisfies;
  durability of an acknowledged write is the journal Flush + Protect, unchanged.

BLOCKING:
1. docs/design/Storage-core-S4-plan.md:422 (P3) and :294 (4.3 budget list): the
   claim "No budget is checked in Apply or replay; all count limits are
   admission-only" is not delivered by the change list, and one count budget has
   no admission and no acceptance-12 case at all: Limits.Pins.
   How to see it: storage.Apply runs validateCatalog (catalog.go:94), whose first
   rule refuses NoSpace when len(objects)+len(retired) > Objects, len(entries) >
   Entries or len(pins) > Pins (catalog.go:516-518). The plan moves only
   Operations (:95) out of Apply; validateTouched keeps "the per-object and
   per-name rules of validateCatalog" without saying the count rules go. Pins:
   every first reference of a non-root object per serving generation journals a
   service-written HandlePin (execute.go:291, journal first, then apply,
   service.go:403); released pins stay in the catalog for good (installCatalog
   keeps them; design line 1030 "released pins stay"); admitPlan
   (mutation.go:527-550) never counts pins; nfsbudget sets MaxFrames to
   2*16384*FramesPerOperation and Operations to 16384 but leaves Pins at the
   default 4096 (format.go:119). So on the NFS profile, after ~4096 pins over
   the volume's life (a few restarts of a ~1,500-file volume re-pin every
   object), Apply refuses the journaled pin, the service blocks, and replay at
   reopen refuses the same frame: exactly the acceptance-12 failure P3 says it
   removes. Also, validateCatalog (with the same counts) stays on Open(image),
   loadImage, Restore and EncodeImage (image.go:151, :291, :297-309, :372), so at S4b,
   when admission counts live objects/names only, SuspendRestart's EncodeImage
   refuses on a volume whose live+retired passes Limits.Objects (a refused
   suspend, P2-compatible, but not stated).
   Fix (text): state that local apply and replay check no count limit at all
   (Objects, Entries, Pins, Operations; only structural decode bounds stay);
   add Pins to admission with the growing/freeing split (a pin is a
   service-written frame of a growing lookup/open: refuse the lookup, never the
   frame after it is journaled), or make released pins leave the count; add
   "pins" to the TestReopenAfterEveryBudget budget list (4.3) and to the S4b
   limits table; say what the count rules in validateCatalog do on the
   image/restore paths at S4b (live-only, or refuse a suspend by design).

2. docs/design/Storage-core-S4-plan.md:85-92 (local apply) and :269 (crash row):
   the undo list as specified is incomplete and the validation it keeps cannot
   be "unchanged", so a refused Apply can leave the in-memory catalog different
   from the journal, and validation can weaken silently.
   How to see it: (a) touched(op) lists objects of op.Objects/op.Object, parents
   and names of op.Entries and pins of op.Pins, but installCatalog for Reclaim
   also writes retired[op.Object] (catalog.go:358); the S2 running index
   (totals, ordered name btree; S2 index.go:104 advanceIndex), A3's opids map and
   A4's orphan set/OrphanBytes are all changed by an apply and are not in the
   undo list. Example: a Reclaim carrying a stray op.Objects entry passes
   installCatalog, then validatePrimitive refuses it (catalog.go:508-511), and
   the undo restores objects but leaves retired[op.Object] set and any derived
   totals moved. (b) validatePrimitive(before, op) reads the pre-apply catalog
   through `before.objects`/`before.entries` (Write/Truncate old size,
   Setattr old Nlink/References/Parent, Unlink/Rmdir/Rename kinds and
   emptiness: catalog.go:364-512). With in-place install, `before` no longer
   exists; called "unchanged" on the installed store, Setattr's
   old-vs-new Nlink/References/Parent check compares new with new and always
   passes. (c) TestApplyLocalMatchesFull (:216, :437) runs random valid
   sequences plus 6.1 duplicates; it would not exercise refusals of invalid
   effects, which is where (a) and (b) show.
   Fix (text): undo = every key installCatalog may write (objects, entries,
   pins, retired) plus every derived structure (S2 totals and name order,
   opids, orphan set and bytes, S3 per-object digests if touched), or apply into
   a per-command overlay and merge on success (as S4b does with the layer
   delta); validatePrimitive takes the pre-images from the undo list; the
   differential test also feeds invalid and conflicting effects (one per
   refusal branch of installCatalog/validatePrimitive) and compares the whole
   catalog and derived totals after each refusal. Also state the physical
   failure case: after s.ready=false (catalog.go:109) a failed
   ensureObject/applyPayload/removePayload leaves the store permanently
   unreadable (readable() refuses; only Format/Open/Restore set ready), so the
   in-place catalog need not be undone there, or undo it too.

NON-BLOCKING:
- :237-241 "Every start still formats fresh roots": true for apply.Replay, but the
  frozen controlled restart (fsservice/controlled_restart.go:88 -> New with
  restartApplied -> BarrieredRestart.Reopen -> storage.Open(image) on the same
  data root) does not. The plan handles it in 2.1 (SuspendRestart publishes); say
  "every start except the frozen controlled Reopen, which verifies every byte
  against the RAM snapshot" in the split-safety text.
- P2 / SuspendRestart publish: the APPLIED.tmp name is also keyed by
  (workspace, index) with O_EXCL (progress.go:89, :197); a suspend that failed
  between writing the tmp and the rename leaves it, and a second suspend then
  fails EEXIST. Fail-closed (refuses a suspend), but say so or reuse/replace it.
  Run the frozen 9p packages (controlledruntime, viewcontrol, guestbridge,
  runtimeprep, controlledvalidation) without -race in A2 and A6
  (docs/Test-automation.md "Frozen 9p packages"); the commit table does not name
  them.
- :114 `releases` map "filled when a HandleRelease effect is applied (at start by
  the replay)": Replay runs in internal/apply; fsservice sees no per-effect
  callback. Name the mechanism at S4a (keep the release FrameRef in the RAM
  storage.Pin, as P5 does on disk at S4b, or one scan at start). A missing ref
  would make a Reclaim's PinsReleased incomplete.
- :363 / P8: the start sweep writes Reclaim frames "refused only when they would
  pass a limit itself"; say that a refused sweep reclaim leaves the orphan and
  the open continues (it must never fail New), and that a pin or release refused
  at the hard limit refuses the client call rather than blocking the volume.
- 4.1 crash table: no rows for segment rotation and SEAL (A5 counts rotations;
  segments budget case), for the per-create identity file + directory fsync kept
  by P11 (ensureObject), or for the start's removal of the old index.db. All are
  covered by "rebuild from the journal", but the task asks for every fsync,
  rename, bbolt commit and seal; add them for completeness.
- 4.3: design acceptance 12 lists an "index" budget; the plan omits it without a
  reason (at S4 the index is a NoSync derived cache with no budget; say so, or
  add the S4b case). The kill is only at a quiescent point after the first
  NoSpace; a second reopen after step 5/6 has used the freeing reserve to the
  hard limit is the riskiest state; make that reopen an explicit step.
- Remaining O(n) scans after "local apply": installCatalog's Reclaim scans all
  pins and entries (catalog.go:348-357), validatePrimitive's Rmdir/Rename scan
  all entries, validateCatalog's directory Nlink rule scans all entries per
  directory. 265 reaps per unlink, so a mass delete stays O(n^2). The files
  test (create/write) will not show it; add a reclaim/rmdir row to the read/
  work-bounded tests or state it as S4b work (pinobj, ent range scans).
- P10 (background pass always on, no switch) is a recorded delegated decision
  and matches the design's S3 row, but Direction item 4 asks for new wiring off
  by default with the default path proven unchanged; consider an off switch
  that defaults on, so a lab volume blocked by a false mismatch can be opened
  without a code change. Observer's call.
- 265 fit (section 5): sound as a split; note that "at release" only fires if
  the NFS front end actually drops its fsapi lookups/handles (service
  lifetimes and pins; reap skips s.lifetimes[id] != nil, lifetimes.go:62), so
  265 must define when NFS drops them, or orphans wait for the next restart.
- Commit order: A3 drops the Operations refusal before A5 adds its admission
  split; between them service-written frames are unlimited by Operations (more
  permissive, not unsafe). Fine; mention it in A3.
- Doc size: plan 454 lines / 29,872 bytes, under the limits, summary block
  present; index entry added in the same change. Nothing to report.

Verdict: BLOCKED
```

Answers to the focus questions (summary):

- State a restart trusts that S4a stops writing: only the progress image and
  APPLIED of the current workspace, read by the frozen controlled Reopen; the
  plan moves that write into SuspendRestart (correct). Replay's checkProgress
  only reads an older workspace's APPLIED, still valid. Nothing else reads the
  per-effect Export fsyncs.
- Undo list complete: no (BLOCKING 2).
- "Every start rebuilds into a fresh workspace": true for Replay; false for
  the frozen Reopen, which verifies against RAM instead (NON-BLOCKING wording).
- S4a on-disk changes: none in format; the progress root stops growing. S4b's
  index stays a deletable cache (S3 openIndex unlinks it on every open).
- Crash list: mostly complete; rotation/seal, identity fsync and index removal
  missing (NON-BLOCKING). TestReopenAfterEveryBudget covers kill and clean
  stop, but misses the pins budget (BLOCKING 1).
- P-defaults: admission plus reserves cannot keep a volume openable while any
  count rule stays in Apply/replay; Pins is such a rule (BLOCKING 1). orph,
  pin release reference, HFSIDX 2.0 with marker 3.0 and the confirm-then-block
  pass are sound.
- 265 fit: sound, given the NFS front end releases its references.
- Commit order: each commit can build and pass; S4a/S4b boundary is clean
  (revert S4b alone is possible).

## Round 2

```text
Review round 2 for task m55 = s4plan-review-1 of the recovery split
Host: vm (uname -n). Reviewed: claude/s4-homelabfs-phase1-plan-m62cp2 at 9256579
(revision 2), only the diff 1ee6bfc..9256579 of docs/design/Storage-core-S4-plan.md,
checked against the round-1 blockers and the observer's decisions.
Checks run: git diff 1ee6bfc..origin/claude/s4-homelabfs-phase1-plan-m62cp2 (one file,
+164/-45, docs only); count-rule and pin call sites re-read on main
(catalog.go:516-518, image.go:151/:291/:297-309/:372, source_size.go:130,
execute.go:291); existing NoSpace tests in internal/storage listed. No code, so no test runs.

B1 (count limits in Apply/replay/images; pins): FIXED.
- :97-108 removes every count rule (Objects+retired, Entries, Pins, Operations) from
  Apply, replay, Open(image), loadImage, Restore and EncodeImage; validateCatalog stays
  without counts; structural decode bounds stay. P3 (:337) matches.
- :136-142 Pins: admission counts active pins only, checked on the lookup/open before
  the pin frame is journaled; released pins are recorded, counted and reported, not
  limited (known growth until S6, recorded for Durability.md in A7). S4b table (:172-176)
  agrees.
- 4.3: a pins budget case (released pins far above Limits.Pins), a second reopen at the
  freeing hard limit (step 7), and TestManyRestartsManyFiles (1,500 files, 20 restarts,
  released pins many times over 4096, no reopen or SuspendRestart refuses). Commits
  A1/A3/A5 carry them.
B2 (undo list): FIXED.
- :63-87 per-command overlay holding objects, names, pins, retired, totals, name order,
  op IDs, orphan set and bytes, and S3 group digests; validatePrimitive reads its
  pre-images from the unchanged catalog and its post-images from catalog+overlay;
  validateTouched on the overlay's keys, no count rule; a refusal drops the overlay;
  merged once on success, before the payload step; a physical failure after
  ready=false is stated as never served. S4b uses the same overlay as the layer delta.
- :357-365 differential test feeds one invalid effect per refusal branch (Setattr
  Nlink/References/Parent and Reclaim with a stray object included; a table test fails
  if a branch has no case) and compares the whole catalog and every derived structure
  after each refusal. Crash row and hook names updated (:224, :271).
Observer decisions checked:
- (3) Background pass always on at S4, rate (period, pacing, pause) a setting (:315-320,
  P10). Argument holds: every start rebuilds, so a false mismatch cannot outlive a
  restart; to be decided again at S5. Recorded as a delegated decision.
- (4) rmdir/rename/reclaim work-bounded rows added in A1, known failures until S4b, made
  green in B4 by seeks (pinobj, ent range) (:155-161, :187, :203, :328).
- (5) 265 drop rule (:286-305, P14): at once for an unlinked object with nothing in
  flight (on the last reply, or right after the unlinking call), otherwise after 300 s
  idle (setting, at least 1 s), LRU when the table is full, never with a call in flight.
  This closes the round-1 note that "at release" never fires on NFS.

BLOCKING: none

NON-BLOCKING:
- A3 removes the count rules from EncodeImage/validateCatalog, which the frozen 9p
  restart and projection paths use; run the frozen 9p packages without -race in A3 too
  (the plan names A2 and A6 only). The frozen controlled projection keeps its own count
  check (source_size.go:130, all pins against Limits.Pins); state that it is left
  unchanged on purpose (frozen path), so the two pin rules do not get "aligned" by
  accident.
- When A3 removes the count rules, any existing test that expects a count NoSpace from
  Apply or EncodeImage must be rewritten as an admission test, not deleted
  (docs/Test-automation.md "No silently lost tests at merge"). The NoSpace tests now in
  internal/storage test byte sizes and the projection budgets, not catalog counts, so
  probably none is affected; the A3 reviewer should check.
- Doc size: plan now 573 lines / 39,897 bytes, under 600 lines and 48 KiB
  (never blocking).

Verdict: PASS
```
