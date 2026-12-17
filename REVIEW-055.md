# Review round 2 for task 055 (7z4, Y2: half-formed group recovery)

Branch: `claude/group-recovery-half-formed-lvrblr` at 30fd241 (round-1 fixes
60745b9, merge of main 88d2193 in c6308f7, run record 30fd241). Round-1
report: f53358c on `055-review-1`. Reviewer host (`uname -n`): `vm`. Cloud
review: no `ask` CLI and no `crap-check.sh`, so neither was run (not a
blocker). Scope: only the round-1 points and the observer's addition.

```text
Review round 2 for task 055
Checks run:
- go build ./... ; go vet ./internal/normalnode/: pass
- go test -count=1 ./internal/normalnode/ ./internal/daemoncli/: pass
- -race (GOMAXPROCS=4, -timeout 60m) on normalnode and its importers
  outside the 9p path (daemoncli, retained9plab, 4 cmd packages without
  tests): pass; x55 did not fire
- frozen 9p packages without -race (controlledruntime, viewcontrol,
  guestbridge, runtimeprep, controlledvalidation): pass
- TestW1DefaultPathUnchanged, TestDefaultAdminOperationSetUnchanged,
  TestFormation*OffWithoutReadiness: pass, default/admin tests untouched
- lost tests: Test/Fuzz/Benchmark names at 645113b and at merge base
  88d2193 minus HEAD = 0
- 9 mutants on the round-1 fixes, 8 killed (below)
- 5 probe tests for B1 (below), all pass on 30fd241 (not committed)
- trial merge with origin/main 7446276, then check_doc_size.py,
  doc_index.py check, check_readme_size.py
- git merge-tree of (055 + main) with 155 (ebe36a0)
- ask info / crap-check.sh: not available in the cloud, not run
BLOCKING:
B3 docs/spec/Replication-protocol.md and tools/docs/oversized-docs.txt:
   after a trial merge with origin/main (7446276, z55 byte limits), the
   doc check fails. oversized-docs.txt conflicts (main's "LINES BYTES PATH"
   format against the branch's lines-only line); resolved with main's
   format and the branch's 2124 lines, check_doc_size.py says:
   "FAIL docs/spec/Replication-protocol.md: grew to 141903 bytes (recorded
   141843)". The branch's edits of Replication-protocol.md add 60 bytes
   (2126 -> 2124 lines, 141843 -> 141903 bytes); the 055 part file split
   was measured by lines only. The round-1 doc checks passed only because
   c6308f7 predates z55. How to see it: merge origin/main, take main's
   oversized-docs.txt with 2124 lines, run python3
   tools/docs/check_doc_size.py. Fix: merge main, shorten the 055 edits in
   Replication-protocol.md by at least 60 bytes (for example the stale
   1793/1916 parentheticals, or move the "Scheme" sentence's 055 clause to
   the part file), and record "2124 <bytes>" (or lower).
NON-BLOCKING:
N8 Mutant MI survived: the repeat-commit syncDirectory (N3 fix) can be
   replaced by "return nil" without a failing test. Not observable without
   a fault-injecting syncer; accepted as is.
N9 formation.go:253-255 (FormationAnnounce comment) and
   Replication-protocol.md:1699, 1714-1716 are over-long lines left by the
   in-place edits; wrap them when fixing B3 (also saves bytes).
N10 155 conflicts with 055 (after main) only in docs/Index.md and
   tools/docs/doc_index.py (each adds a part-file line under the same
   entry: keep both) and tools/docs/oversized-docs.txt (each lowers the
   Replication-protocol.md count: take the measured value after both).
   Replication-protocol.md itself auto-merges. No code conflict. N7 (155's
   w1keys.go wording) still applies once both are merged.
N11 Rollback after voting, before A commits (probe 4): C's vote dies with
   its lifetime, A refuses, R stays half-formed; C, rolled back to before
   its recovery prepare, holds no live or abandoned R, so R cannot be
   abandoned on C and a second recovery of R is impossible (fail closed,
   operator inspection). Worth one sentence under "Fail closed" in the
   part file.
Verdict: BLOCKED
```

## Round-1 points

- **B1 (fixed).** FormationAbandon, FormationRecoveryAttest (via
  `recoverable`, so also a recovery FormationPrepare) refuse while this
  lifetime reports SERVING (`notServing`). A recovery FormationAnnounce
  re-checks `notServing` and `neverCommitted` (abandoned set exact, ref
  matches, Admitted set) before it sends, so the PREPARED vote of the
  superseding manifest, whose hash binds `Supersedes`, is the member's
  attestation. FormationCommit re-checks its own `neverCommitted` and
  `complete()` needs every other member's vote; the others commit only on
  A's COMMITTED vote, after their own re-check. Probes on 30fd241:
  1. round-1 probe (every root rolled back, A and B still serving, C
     restarted): now `TestFormationRecoveryReviewProbeRestoredControlRoot`;
     A and B refuse abandon, attest and prepare and keep serving.
  2. two of three rolled back (A and C), all restarted: A and C abandon and
     attest; B (committed.json) refuses abandon, recovery attest and
     first-start attest; a manifest from A's and C's attestations alone is
     refused; nobody serves.
  3. coordinator A alone rolled back, all restarted: A abandons; B and C
     refuse abandon and attest; nobody serves.
  4. rollback after voting, before A's commit (C rolled back to before its
     recovery prepare and restarted): A's commit refused ("no authenticated
     vote ... from" C's old launch); C cannot commit; nobody serves (N11).
  5. rollback after voting, after A's commit: A and B serve by R; C cannot
     commit R and stays closed; A and B refuse to abandon R or re-attest the
     original ref. C alone re-attests the original ref locally, which is
     harmless: no peer can join it.
- **Remaining precondition.** `AbandonPrecondition` is required verbatim by
  FormationAbandon (nothing written otherwise), recorded in abandoned.json
  and re-checked by `readAbandoned` on every read (mutants MD, MF killed);
  `TestFormationRecoveryAllRolledBackPrecondition` pins the limit. There is
  no recovery command or admin control yet (stated in the part file's
  "Problem"), so the precondition is named in the API, the procedure step
  1 and the part file's "Precondition" section; Backing-store.md (new
  paragraph under the control restore text) and Lab-replication.md (a note
  after the recovery steps that changes no snapshot ownership, job or
  script) state it. No script or snapshot ownership changed (checked in the
  diff).
- **B2 (fixed).** No current-tense `authenticated-v1` claim is left in the
  spec; lines 1699, 1727, 1793 and 1916 say v2 since 055. No other doc names
  the scheme.
- **N1 done**: M1, M2, M4 (`...AbandonedSetChecks`), M6, M12
  (`TestFormationAbandonLiveDirectoryChecks`), M9
  (`TestFormationManifestRefusesMixedRecoveries`). **N2 done**: both crash
  windows documented as operator inspection (code comment and "Fail
  closed"). **N3 done**: the repeat path syncs the directory (but see N8).
  **N5 done in part**: the 055 text is in
  `docs/spec/Replication-protocol-formation-recovery.md` (216 lines, with a
  summary block, listed in Index.md), and Replication-protocol.md shrank by
  2 lines, but it grew by 60 bytes, which fails main's byte limit (B3).
- **155.** See N10: index and doc-size list conflicts only, mechanical.

## Mutants (round-1 fixes)

Run with `go test -count=1 -run 'Formation|Default|W1' ./internal/normalnode/`.

| # | Mutant | Result |
|---|--------|--------|
| MA | FormationAbandon: notServing dropped | killed (ReviewProbe, AllRolledBackPrecondition) |
| MB | FormationAnnounce: recovery re-check off | killed (UnreachableMemberRefused) |
| MC | FormationCommit: own evidence re-check off | killed (RechecksAtAttestAndCommit) |
| MD | readAbandoned: precondition unchecked | killed (AbandonNeedsTheConfirmedPrecondition) |
| ME | recoverable: notServing dropped | killed (RechecksAtAttestAndCommit) |
| MF | FormationAbandon: confirmation unchecked | killed (AbandonNeedsTheConfirmedPrecondition) |
| MG | notServing never refuses | killed (3 tests) |
| MH | announce: neverCommitted dropped, notServing kept | killed (UnreachableMemberRefused) |
| MI | repeat commit: syncDirectory dropped | survived (N8) |

## Runs

On 30fd241: `GOMAXPROCS=4 go test -race -count=1 -timeout 60m` over
normalnode (25.3s), daemoncli (10.8s), retained9plab (1.3s) and 4 cmd
packages without tests: all ok. 9p packages without -race: controlledruntime
(358.3s), viewcontrol (326.7s), guestbridge (23.9s), runtimeprep (0.7s),
controlledvalidation (93.5s): all ok.
