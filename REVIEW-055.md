# Review round 1 for task 055 (7z4, Y2: half-formed group recovery)

Branch reviewed: `claude/group-recovery-half-formed-lvrblr` (b132e26 code,
645113b docs) against its merge base 17cac4b (z45 on main). Reviewer host
(`uname -n`): `vm`. Cloud review: no `ask` CLI and no `crap-check.sh` here,
so neither was run (not a blocker).

```text
Review round 1 for task 055
Checks run:
- go build ./... ; go vet ./internal/normalnode/: pass
- go test -count=1 ./internal/normalnode/ ./internal/daemoncli/: pass
- go test -race -count=1 -timeout 60m over internal/normalnode and its 8
  importers (GOMAXPROCS=4): pass (5 ok, 4 without tests); x55 did not fire
- non-root (uid 65534, nobody): go test -count=1 ./internal/normalnode/
  ./internal/daemoncli/ ./internal/admin/: pass
- TestW1DefaultPathUnchanged, TestDefaultAdminOperationSetUnchanged: pass,
  files untouched by the diff
- lost tests: Test/Fuzz/Benchmark names at merge base 17cac4b minus HEAD = 0
  (11 added)
- first-start encoding: a fixed FormationManifest and FormationAttestation
  marshalled on origin/main and on HEAD: identical bytes, identical hash
  (a2776d02...431b). No golden file in the diff.
- merges: HEAD with current origin/main clean; HEAD with 155
  (claude/daemon-config-w1-options-h10hh9, 899f38b) clean (git merge-tree)
- function length: no function over 50 lines in the changed .go files
- 13 mutants run (below); a probe test for a restored control root (below)
- ask info / crap-check.sh: not available in the cloud, not run
BLOCKING:
B1 internal/normalnode/formation_recovery.go:36-49,115-157 and
   docs/spec/Replication-protocol.md ("Format change", "Recovered from ref is
   positive evidence only"): a restored (rolled-back) control root lets the
   recovery re-form a group that already served. "No committed.json" is the
   only evidence that a member never served; a control snapshot taken after
   prepare and before commit holds prepared.json, the same incarnations/ and
   no committed.json. The lab's control roots are snapshotted and replicated
   to f2 every 10 minutes, so this is a real restore path, and
   Backing-store.md ("Control is outside per-volume rollback") requires a
   restored control snapshot to be reconciled before serving. Nothing in
   the procedure checks that. How to see it: the probe below forms the group
   (all three SERVING), removes committed.json on each member (the
   rolled-back state), restarts C, runs abandonAll and recover: it PASSES,
   so a group that served by formation 0x5a is re-formed to SERVING by a
   superseding formation. A and B even abandon while their current lifetime
   reports SERVING by that formation: FormationAbandon never looks at this
   lifetime's readiness gate. The task names this case as BLOCKING (a
   restored backup letting the recovery wrongly proceed), and the spec's
   "positive proof" claim is false without a no-rollback precondition.
   Smallest fix (default under the standing rule, fail closed): (1) state in
   the spec that the absence of committed.json is proof only on a control
   root that was never restored or rolled back, and that a restored control
   root must refuse the recovery until the Backing-store reconciliation
   exists. Back this with a mechanism, or record it as a delegated decision
   with its options, for example a restore marker the restore procedure
   must leave, or refusing recovery on any member whose control root carries
   no lifetime chain that proves continuity. (2) Make FormationAbandon refuse
   while this lifetime's readiness gate reports SERVING. (3) Add the probe as
   a test.
B2 docs/spec/Replication-protocol.md:1729-1731, 1794-1796, 1921: still say
   that FormationPrepare records scheme `authenticated-v1` and that the tests
   expect `authenticated-v1`. The code writes `authenticated-v2`, and
   TestFormationFreshStartRecordsButStaysClosed and
   TestFormationPreparedSchemeChecked now check v2. Line 1796 is the z45 step
   list, which a reader takes as the current spec. Other passages were
   updated in place (1833) or added (1950), so these lines are stale and
   false against the code. Fix them in place or mark them "(v2 since 055)".
NON-BLOCKING:
N1 Surviving mutants (tests do not pin these checks; each is defence in
   depth, none unsafe alone): M1 checkRef's Admitted-set equality dropped;
   M2 readAbandoned's `By.Node` check dropped; M4 abandonedSet's exact
   {abandoned, prepared} listing dropped; M6 FormationAbandon's exact live
   listing dropped (still refused by accident: a [committed, prepared] pair
   takes the "already abandoned" branch and fails on the missing
   abandoned.json); M9 "different recoveries mixed" (only first-start vs
   recovery is tested, although the spec claims both); M12 abandon's
   target-exists check dropped. M7 (ref must be among the abandoned) is
   equivalent: checkRef reads the same directory.
N2 Crash windows that strand a member (fail closed, but the claims "a
   repeat after a crash ... completes" and "a restart during the recovery
   formation is recovered the same way" are wider than the code). A crash
   inside formationStore.write leaves `.authority-install-*` in the live
   directory, and every later abandon refuses. A crash in a recovery
   FormationPrepare after mkdirs and before the link leaves an empty or
   temp-only live directory: recoverable refuses it as "not an abandoned
   formation" and abandon refuses it as not exact. No procedure exists for
   either. Document both as "operator inspection, no recovery".
N3 recordCommitted (formation_recovery.go:96-107): if a first commit's
   syncDirectory fails after the link, a repeated commit takes the ErrExist
   path and reports SERVING without syncing the directory again. The normal
   order is right: writePrivateTemp fsyncs the file, link, remove temp,
   fsync the directory, then ReportReadiness(SERVING). Call syncDirectory on
   the ErrExist path as well.
N4 The authenticated-v1 to v2 change is a safe default: z45 never ran
   outside tests (the distributed core has never run on the lab), so no v1
   record is known. A v1 record would strand its member, because it can
   neither first-start nor abandon. That is fail closed and documented.
N5 Doc rules: Replication-protocol.md is 2265 lines and grows by about 150.
   AGENTS.md allows only shrinking for docs over 600 lines, and this doc has
   no summary block. tools/docs/ (with oversized-docs.txt) is not on main
   yet, so no check fails today, but the 055 section should go to a part
   file when the r55/s55 tooling lands.
N6 No entry is needed in Normal-format.md: formation records were never
   specified there (z45 neither). Replication-protocol.md carries the format
   change, "said first", as the task asked. internal/compat/inventory does
   not know formation-v1/ (unchanged since z45).
N7 155 merges cleanly. Its w1keys.go comment says readiness gating makes
   "the first-start formation steps" available; with 055, the recovery
   steps are too. Update the wording when both are merged.
Verdict: BLOCKED
```

## Answers to the task's questions

- **committed.json order.** FormationCommit runs installedForFormation,
  member, prepared, complete and authenticated, then recordCommitted. In
  formationStore.write that is writePrivateTemp (write, `f.Sync`), link to
  committed.json, remove the temp file, `syncDirectory(dir)`, and only then
  `ReportReadiness(SERVING)`; A sends its COMMITTED votes after that. The
  first write of the directory also syncs both parents (mkdirs). So yes, the
  record and its directory are synced before SERVING, apart from N3.
  committed.json is read only by recordCommitted (to compare on a repeat)
  and is never read as evidence of formation: abandon only refuses because
  the file is present in the listing.
- **v1 records.** Treated like unauthenticated-v1. TestFormationPreparedSchemeChecked
  (the "z45 scheme" case) and TestFormationAbandonNeedsTheV2Record cover
  this. See N4.
- **supersedes.** It is `omitempty` on a pointer, so a first-start manifest
  and attestation are byte-identical to z45's. Checked directly; z45 has no
  golden file.
- **Spec entry.** The change is in Replication-protocol.md, but see B2 for
  stale lines. Normal-format.md: see N6.
- **FormationAbandon idempotence.** The exact UUID and hash are required
  (killed mutant M8). It refuses when committed.json is present. It records
  abandoned.json, renames the directory intact and syncs formation-v1. A
  crash after the record, or after the rename, is handled by a repeat
  (TestFormationAbandonCompletesAfterACrash). A crash inside the write is
  not handled (N2).
- **Lifetime accounting.** Inside one control root a lifetime cannot go
  unrecorded: cluster.persistLifetime writes incarnations/<id>.json with
  O_EXCL and syncs the directory before the lifetime gets an identity, so a
  crash before the record means no lifetime ran. A lost disk refuses,
  because there is no abandoned record and formation-v1 is missing
  (TestFormationRecoveryLostDiskMemberRefused). A restored backup does not
  refuse: see B1.
- **Mixing.** NewFormationManifest refuses mixing (killed per the worker; see
  TestFormationRecoveryLostDiskMemberRefused). Mixing different recoveries
  is untested (N1, M9). FormationPrepare re-proves its own Supersedes
  anyway.
- **Default path.** Every entry point goes through installedForFormation,
  which returns errReadinessOff before writing anything
  (TestFormationRecoveryOffWithoutReadiness). TestW1DefaultPathUnchanged and
  TestDefaultAdminOperationSetUnchanged pass and are unchanged.
- **155.** No conflict (N7).

## Mutants

Run with `go test -count=1 -run 'Formation|Default|W1' ./internal/normalnode/`.

| # | Mutant | Result |
|---|--------|--------|
| M1 | checkRef: Admitted equality dropped | survived |
| M2 | readAbandoned: By.Node unchecked | survived |
| M3 | recordCommitted: compare on repeat dropped | killed (TestFormationCommitRecordsCommitted) |
| M4 | abandonedSet: exact listing dropped | survived |
| M5 | abandoning launch not accounted | killed (...UnaccountedLifetimeRefused) |
| M6 | FormationAbandon: exact live listing dropped | survived (refused by another path) |
| M7 | ref not required among abandoned | survived (equivalent) |
| M8 | manifest hash ignored in abandonable | killed (...NeedsTheExplicitFormation) |
| M9 | different recoveries may mix | survived |
| M10 | unknown formation-v1 entries skipped | killed (...HalfFormedGroupServes) |
| M11 | lifetime accounting dropped | killed (...UnaccountedLifetimeRefused) |
| M12 | abandon target-exists check dropped | survived |
| M13 | no committed.json at commit | killed (4 tests) |

## Probe for B1 (not committed as a test)

```go
func TestReviewProbeRestoredControlRootRecovers(t *testing.T) {
	g := newFormationGroup(t, true)
	c := g.form()
	h, _ := c.Manifest.Hash()
	for i := range g.nodes {
		g.wantServing(i, "formed")
		os.Remove(filepath.Join(g.dirs[i], formationRoot, id(1).String(), committedName))
	}
	g.restartC()
	ref := FormationRef{Formation: c.Manifest.Formation, Manifest: h}
	g.abandonAll(ref)
	g.recover(200, ref) // PASSES: a group that served is re-formed
}
```

## Race run

On 645113b: `GOMAXPROCS=4 go test -race -count=1 -timeout 60m` over
internal/normalnode and the 8 packages that import it. Exit 0:
controlledruntime ok (889.2s), daemoncli ok (11.9s), normalnode ok (23.8s),
retained9plab ok (1.2s), runtimeprep ok (2.2s), and 4 cmd packages without
tests. The known flake TestR22ReplicaRestartCatchesUpWithoutGatingServing
(x55) did not fire.
