# Review round 1 for task k55s5

Branch reviewed: `origin/claude/worker-card-task-bizmtd` (head `ad1472c0`)
against `origin/main` (merge base `1185b5d4`), 9 commits, 33 files,
+2113/-121. Host: `uname -n` = `vm` (cloud container). The branch argument
in the review prompt was a local scratchpad path, not a branch; the prompt's
own mapping "k55s5 = claude/worker-card-task-bizmtd" was used.

Limits of this review:
- **No task text.** The prompt's "task as given to the worker" section was
  empty, and there is no `ask` CLI here, so `ask info k55s5` could not be
  run. The acceptance criteria were taken from
  `docs/design/Storage-core-S5-plan.md` (sections 3, 5, 6.2, 6.3, 8) and
  from the branch's own scope statement (status paragraph: "k55 part 1").
- **No crap-check.** `crap-check.sh` is not available in the cloud, so it
  was not run. Neither of these counts as a blocker.

```text
Review round 1 for task k55s5
Checks run:
- go build ./... : ok
- go vet (apply, storage/..., fsservice, index, nfsfront/..., failpoint) : ok
- go test -count=1 on the 44 changed + importing packages (go list -deps -test),
  frozen 9p packages included, without -race : all ok (7m35s)
- go test -race -count=1 on the same set minus the frozen 9p packages : no
  DATA RACE; fsservice (TestManyRestartsManyFiles) and replication/simtest hit
  the default 10m timeout under load; rerun alone with -race -timeout 60m :
  both ok (754s, 698s)
- TestManyRestartsManyFiles without -race: branch 44.5s, main 45.3s (no slowdown)
- removed tests at merge base: none (no -func Test* lines, no deleted files)
- goldens/testdata: none changed; docs/spec/Takeover.md and takeover code untouched
- tools/docs: check_readme_size ok, check_doc_size ok, check_links ok,
  doc_index check ok
- function length: new recoverInto 87 lines, openKept 54 lines (see NON-BLOCKING)
- mutants (9, run in a separate worktree, restored after each):
  KILLED  M1 C1 payload fsync skipped        (TestReuseCommitSyncsPayloadFirst)
  KILLED  M5 D11 recount comparison skipped  (TestRecoverFallsBackOnMissingStaleCorrupt)
  KILLED  M7 mark kept in record, reuse off  (TestCheckpointRecordNamesJournalMark)
  KILLED  M9 redo flag off (cut during redo) (TestRecoverReusesTheKeptStore)
  SURVIVED M2 C2 "mark never goes back" check removed
  SURVIVED M3 R3 chain-digest comparison removed (recover.go:177)
  SURVIVED M4 R5 suffix bound removed (recover.go:203)
  SURVIVED M6 dropAllSums on a redone creation removed (format.go:235)
  SURVIVED M8 R3 slot/receipt check removed (recover.go:180)
  (survivors checked against apply, storage, and the TestReuse|TestTrusted|
  TestCrashSeedsReuse runs of storagecrash, nfsfront and fsservice)
BLOCKING:
1. internal/apply/recover.go:177, :180, :203; internal/storage/committer.go:337;
   internal/storage/format.go:235. Five safety checks that the branch claims are
   built have no test that fails when the check is removed. The claims are in
   Durability.md "Reuse of the store across a restart", the plan status and
   the A2/A7 commits. The checks: the R3 chain digest, the R3 slot/receipt
   count, the R5 suffix bound, C2 (the mark never goes back), and the sum drop
   on a redone creation. Mutants M3, M4, M6, M2 and M8 survive. In
   particular, the "foreign record" case of
   TestRecoverFallsBackOnMissingStaleCorrupt is refused by the frame-reference
   check, not by the chain digest. So a record whose mark names the same frame
   behind a different history (another selection of earlier effects) is never
   tested. The chain digest (D5, commit A1) exists for exactly that case.
   How to see it: apply each substitution listed above and run
   `go test ./internal/apply ./internal/storage` and the reuse tests. All
   pass. Needed: one negative test per check, for example: the same journal
   with a different selection before the mark (R3 digest); a record whose
   receipts do not match its slots (R3 count); a suffix over a small
   IntervalBytes (R5); a forged record with fewer slots (C2); and a redo
   that recreates an object whose payload and sums an earlier, lost interval
   wrote, then reads it (dropAllSums).
2. docs/spec/Apply-engine.md:37-40 still defines the history digest as "SHA-256
   over each source frame in order: its exact byte length ..., its complete
   original bytes and one byte indicating whether the frame is selected". A1
   replaced it with the chain D(n) = SHA-256(D(n-1), len, frame, flag)
   (internal/apply/advance_appended.go ChainDigest). This digest is the value
   handed to the Authorizer (`Authorization{selection, h.sum}`) and written
   into progress APPLIED records. The spec now states a false contract for it.
   Plan 3 item 11 lists Apply-engine.md among the docs to change. How to see
   it: compare the spec text with ChainDigest; the values differ for every
   history of more than one frame.
NON-BLOCKING:
- The task text was missing from the review prompt, so the criteria were
  inferred from the S5 plan. If the task asked for more than "part 1"
  (flusher F1-F3, pre-image logs, A3 index model crash mode, downgrade test,
  acceptance 8.2-8.12 with reuse on, the daemon key), those are not built.
  The branch says so honestly in the plan status and in K17.
- A1 changes default-path values: the progress APPLIED prefix digest. An
  APPLIED record written by an older binary now makes Replay and Restart
  fail with Stale (fail closed). The A1 commit says so. But the plan (3 item
  1) and Storage-core.md:310-312 still say "no file or message carries it",
  which is wrong because APPLIED carries the prefix digest (pre-existing
  claim, now with a consequence). Disposable volumes only. The reviewer
  should state that this exception to "default path unchanged" is accepted.
  Everything else on the default path is unchanged:
  - the record keeps no mark with Reuse off (M7 killed);
  - with Reuse off there is no C1/C2 hook, and the index stays NoSync;
  - nfsdev and fsservice with Reuse off take the old Replay path;
  - TestManyRestartsManyFiles takes the same time.
- dropAllSums in ensureObject's reset branch is not gated on Reuse. It is
  correct on the default path (the payload is reset, so the old sums are
  stale), but it is a default-path change that no test covers (M6).
- R1 claim "bbolt only reads an existing, valid file at open" is backed by
  TestOpenBoltExistingWritesNothing; fine. A refusal at R7 (redo) can have
  rewritten payload files and dropped sums in the "preserved" workspace;
  Durability.md correctly limits the byte-for-byte claim to R1-R5.
- Stale comment: internal/storage/storagecrash/harness_test.go durable(): "the
  first child died after the apply of a durable frame". Since ad1472c0 it
  dies at apply.before_apply.
- docs/spec/Durability.md:225 (f55 text) "history digest carried forward from
  its saved hash state": it is now the carried chain value, not a hash state.
- Functions over 50 lines added: recoverInto (recover.go:77, 87 lines) and
  openKept (reopen.go:77, 54 lines). The grown ones: Store.apply (110), Replay
  (82), nfsdev open (67). Suggest splitting the prefix/seen loop and the redo
  loop out of recoverInto.
- No "Red first:" line on A1 (a behaviour change of the digest value). Its new
  test cannot have run against the old code: ChainDigest did not exist there.
- Under the full -race set with default 10m timeout, fsservice and simtest time
  out on this 4-core container; they pass with -timeout 60m. Not caused by
  this branch (same test time as main without -race).
Verdict: BLOCKED
```

# Review round 2 for task k55s5

Branch: `origin/claude/worker-card-task-bizmtd` at `f4503164`. The round 2 commits
on top of round 1's `ad1472c0` are `afa3cc48` (negative tests), `2d06b899`
(specs) and `f4503164` (recoverInto split, comment). Host: `uname -n` = `vm`.
Only the round-1 blocking fixes were checked.

```text
Review round 2 for task k55s5
Checks run:
- go vet ./internal/apply ./internal/storage/... : ok
- go test -race -count=1 -timeout 60m on apply, storage, storagecrash,
  checkpoint, fsservice and every package importing them (go list -deps -test;
  28 packages, frozen 9p packages left out): all ok, 0 DATA RACE (17m19s)
- go test -count=1 -timeout 60m on the same set plus the frozen 9p packages
  (33 packages): all ok (7m04s)
- round-1 mutants, re-run in a separate worktree on f4503164 against
  ./internal/apply ./internal/storage:
  KILLED M1 C1 fsync skipped         TestReuseCommitSyncsPayloadFirst
  KILLED M2 C2 check removed         TestReuseCommitRefusesMarkGoingBack (new)
  KILLED M3 R3 chain digest removed  TestRecoverRefusesAnotherSelectionBeforeTheMark (new)
  KILLED M4 R5 bound removed         TestRecoverRefusesAnUnboundedSuffix (new)
  KILLED M5 D11 comparison skipped   TestRecoverFallsBackOnMissingStaleCorrupt
  KILLED M6 dropAllSums removed      TestRedoCreationDropsLostSums (new)
  KILLED M7 mark kept, reuse off     TestCheckpointRecordNamesJournalMark
  KILLED M8 R3 slot check removed    TestRecoverRefusesSlotsThatAreNotReceipts (new)
  KILLED M9 redo flag off            TestRecoverReusesTheKeptStore
- R3 digest proof:
  P1 frame-reference check (recover.go:192) removed, digest kept:
     TestRecoverRefusesAnotherSelectionBeforeTheMark still passes. The refusal
     comes from the chain digest itself, and the test requires "chain digest"
     in the error.
  P2 frame-reference check and digest both removed: that test fails.
  The test reads the same journal with a different selection before the mark
  (pin 73 selected instead of pin 72). The frame, slots and receipts at the
  mark are the same.
- docs: check_readme_size, check_doc_size, check_links --live, doc_index check
  all ok on f4503164
BLOCKING: none
  1. Fixed: each of M2, M3, M4, M6 and M8 is killed by its own new negative
     test (above). The R3 digest case meets the required shape (P1/P2).
  2. Fixed: docs/spec/Apply-engine.md:38-51 defines the chain as
     D(0) = 32 zero bytes and D(n) = SHA-256(D(n-1) || u64 BE length || frame
     || flag), which matches apply.ChainDigest. It also says where D(N) and
     the prefix D(n) go (Authorizer, BarrieredRestart, APPLIED, the S5 marks),
     and that older APPLIED records fail closed. Apply-engine.md:197,
     Durability.md:225 and :230, Storage-core.md:307-313 and
     Storage-core-S5-plan.md 3 item 1 and K20 now state the chain or are
     consistent with it.
NON-BLOCKING:
- Storage-core-S5-plan.md:79 (section 1, "Inventory: what exists today",
  written against main 611ec1c) still says "the history digest is one running
  SHA-256 ... not the D5 chain". That is true of the inventory's base but
  stale for the merged tree. Suggest "(before A1)".
- Storage-core.md:307 writes "length" without "u64 big-endian". The spec
  (Apply-engine.md) is precise and decides.
- With the digest in place, the R3 frame-reference check (recover.go:192) has
  no test that fails without it (P3: the whole apply suite passes with it
  removed). It is defence in depth: the frame bytes are inside the chain.
- doc_index check fails on this review branch only because REVIEW-k55s5.md is
  a new root Markdown file outside the index. The task branch passes. The
  review file is not meant to be merged.
- crap-check.sh and `ask` are not available in the cloud and were not run.
Verdict: PASS
```
