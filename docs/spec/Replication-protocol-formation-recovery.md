# Half-formed group recovery (W1, 055)

> **What:** the operator procedure that re-forms a W1 formation group left
> half-formed by a member restart between attesting and committing (task 055,
> Y2); a part of [Replication-protocol.md](Replication-protocol.md), next to
> its first-start and authenticated formation sections. **When:** before
> changing `internal/normalnode/formation*.go` or restoring control roots.
> **Sections:** Problem; Format change; Procedure; Evidence; Precondition (a
> delegated decision); Fail closed; Default path; Tests and runs. This
> summary is not normative; the text below decides.

## Problem

Task 055 (2026-12-17; defaults taken under Paul's standing rule, recorded
here). A member that restarts between attesting and committing leaves the
group closed for good: the manifest names its old launch, so its new
lifetime cannot prepare, announce or commit, A's commit lacks its vote, and
no member can attest again (each holds `prepared.json` or an earlier
lifetime). No spec defines a recovery, so the narrowest rule is taken: an
explicit, recorded operator procedure with every member present, fail
closed, never inferred from missing or unreadable state
(`internal/normalnode/formation_recovery.go`). Like formation it needs
readiness gating, and no daemon command or admin control exposes it (so no
admin audit entry exists yet; the confirmation is recorded in
`abandoned.json`).

## Format change (said first)

The procedure needs evidence that a member never served by the stuck
formation, and z45 wrote nothing at commit. So:
- `prepared.json` is written with scheme `authenticated-v2`: z45's
  `authenticated-v1` plus one guarantee, the member records
  `formation-v1/<cluster>/committed.json` (`{scheme, formation, manifest,
  member}`, written once like `prepared.json`, directory synced) **before**
  it reports SERVING. A repeated commit finds the identical record, syncs
  the directory again (review N3) and goes on; any other record refuses.
  `committed.json` is never evidence of formation (zz4 review round 2, B1,
  still holds): it only refuses a recovery.
- `authenticated-v1` records (z45) carry no such guarantee: like
  `unauthenticated-v1` they refuse announce, commit and recovery and count
  only as "not empty". z45 never ran outside tests (off by default, no lab
  use), so no such record is known to exist.
- The manifest and the attestation gain `supersedes` (`{formation,
  manifest}`), omitted when absent, so a first-start manifest encodes and
  hashes exactly as in z45.
- `abandoned.json` (`{scheme, formation, manifest, by, precondition}`) is
  new. No protocol message, codec, golden or storage-core format changes.

## Procedure

The operator names the stuck formation explicitly by its UUID and manifest
hash (`FormationRef`); nothing is inferred.
1. `FormationAbandon(ref, confirm)` on every member. `confirm` must be
   `AbandonPrecondition` verbatim (the [precondition](#precondition-a-delegated-decision));
   anything else refuses and writes nothing. The member must not report
   SERVING in this lifetime, and its live formation directory must hold
   exactly `prepared.json` of that manifest (scheme v2, this cluster and
   closure, naming this node by any launch), with no `committed.json` or
   other entry. It records `abandoned.json` (the ref, the abandoning launch
   and the confirmed precondition) and renames the directory, intact, to
   `formation-v1/<cluster>.abandoned-<formation>`; an existing target
   refuses. From then on the formation can never be announced or committed
   on this member. A repeat re-checks; a repeat after a crash between the
   record and the rename completes the rename.
2. `FormationRecoveryAttest(ref)` on every member proves, from local
   records, that it recovered from exactly `ref` ([evidence](#evidence)) and
   does not report SERVING, and returns an attestation with `supersedes`.
   It writes nothing.
3. The z45 steps over those attestations. `NewFormationManifest` refuses
   mixed first-start and recovery attestations and attestations of
   different recoveries. `FormationPrepare` of a manifest with `supersedes`
   re-proves the recovery instead of emptiness and records `prepared.json`
   in a new live directory. A recovery `FormationAnnounce` re-checks the
   member's own evidence (not SERVING, its abandoned set of `ref` still
   exactly `prepared.json` and `abandoned.json`) before it sends.
   `FormationCommit` on A re-checks A's own evidence and needs a PREPARED
   vote of the superseding manifest from every other member; the others
   commit only on A's COMMITTED vote.

## Evidence

**Per member, authenticated (review B1).** The superseding manifest's hash
binds `ref`, and a member sends its PREPARED vote of it only after
re-checking that it never committed `ref` and does not serve. So that vote,
on the member's authenticated session under the installed authority, is
the member's attestation that it never committed `ref`. A's commit needs it
from every member of the abandoned manifest (its members equal the
installed Admitted set, as do the superseding manifest's). One member
holding `committed.json`, reporting SERVING, unreachable or refusing to
attest refuses the recovery everywhere; a single rolled-back member can no
longer re-form a group its peers saw serving.

**Local: "recovered from ref".** No live formation directory; every entry of
`formation-v1` is an abandoned formation directory holding exactly
`prepared.json` and `abandoned.json` of one v2 formation of this cluster and
closure naming this node (so no `committed.json`), abandoned by a launch of
this node under the confirmed precondition; the one for `ref` matches `ref`
and its members are exactly the installed Admitted set; and every lifetime
in `incarnations/` is accounted for: this node's launch in an abandoned
manifest (gated, and served by it only after a `committed.json`), the
launch that abandoned it (gated, named by no manifest it could commit), or
the current lifetime (gated, not SERVING). An unaccounted lifetime may have
run ungated and served, so it refuses.

## Precondition (a delegated decision)

The absence of `committed.json` is evidence only on a control root that was
not restored or rolled back to a snapshot taken before its commit. The lab
snapshots and replicates control roots every 10 minutes, so such a restore
is realistic. What the procedure catches: a member that still reports
SERVING refuses every step, and a single rolled-back member is refused by
its peers' `committed.json`. What it cannot catch: **every** member's
control root rolled back to before its commit and every member restarted;
then nothing on any member distinguishes the group from one that never
committed, and the procedure would re-form a group that served.

Decision (safest default, delegated to the restore design): the procedure
does not try to detect it. The operator must confirm verbatim, per member,
that not every member's control root was restored or rolled back to before
its commit (`AbandonPrecondition`, recorded in `abandoned.json`; without it
the abandon refuses and writes nothing). Restoring all members from
snapshots is not a supported way to recover a group
([Lab-replication.md](../Lab-replication.md)). A restored control root must
first be reconciled before serving, as [Backing-store.md](Backing-store.md)
already requires ("Control is outside per-volume rollback"); until that
reconciliation exists, the options for a mechanism are a restore marker
the restore procedure must leave (which then refuses the recovery) or a
lifetime chain that proves continuity of the control root.
`TestFormationRecoveryAllRolledBackPrecondition` pins the current limit.

## Fail closed

- A member rolled back after its PREPARED vote but before A commits: the
  superseding formation stays half-formed and cannot be recovered again; it
  stays closed (review round 2, N11).
- Anyone committed: A commits first and records `committed.json` before
  SERVING, so A's abandon is refused and A keeps serving; B and C may
  abandon (they never served) but cannot re-form without A.
- A lost disk: no abandoned record, so no recovery attestation and no
  recovery preparation; its first-start attestation cannot be mixed in.
- A member restarted twice before its abandon (an unaccounted lifetime)
  refuses. Recovering it would need a gated-lifetime record; deferred.
- A or B restarted: the installed authority names the old launch, so a new
  authority naming the new launch must be installed first. Replacing an
  installed authority is an authority transition (R17/R19), not
  implemented; until then such a group stays closed outside tests (the
  tests install the new authority directly). A restarted C needs the
  existing reconciled-peer expectations on A (`ExpectIncarnation` on A's
  Authorizer and transport).
- Crash windows that strand a member and need operator inspection, not
  this procedure (review N2): a crash inside a record write can leave a
  temporary file in the live directory (abandon then refuses as not
  exact), and a crash in a recovery `FormationPrepare` after the directory
  was created leaves an empty or temp-only live directory (recovery then
  refuses it as not an abandoned formation).

## Default path

Every step needs readiness gating (`errReadinessOff` otherwise, nothing
written); `committed.json` is written only by a commit, which needs gating
too. No goroutine, listener, file, control-directory entry, admin operation
or status field is added on the default path: `TestW1DefaultPathUnchanged`,
`TestDefaultAdminOperationSetUnchanged` and the other default tests pass
unchanged, and `TestFormationRecoveryOffWithoutReadiness` pins the
refusals.

## Tests and runs

Round 0 (`formation_recovery_test.go`; red first: the file did not compile
against main, "undefined: FormationRef", "n.FormationAbandon undefined"):
`TestFormationRecoveryHalfFormedGroupServes`, `...SequencerRestarted`,
`...RefusedAfterACommitted`, `...NeedsTheExplicitFormation`,
`TestFormationAbandonedFormationNeverCommits`,
`TestFormationRecoveryLostDiskMemberRefused`, `...UnaccountedLifetimeRefused`,
`TestFormationAbandonCompletesAfterACrash`, `TestFormationAbandonNeedsTheV2Record`,
`TestFormationCommitRecordsCommitted` and `TestFormationRecoveryOffWithoutReadiness`.
Changed z45 tests (none deleted): the scheme is `authenticated-v2`
(`TestFormationFreshStartRecordsButStaysClosed`,
`TestFormationPreparedSchemeChecked`, which also refuses
`authenticated-v1`); `TestFormationSecondInitialisationRefused` expects
`committed.json` beside `prepared.json`.

Review round 1 (`formation_recovery_review_test.go`; red first: the
reviewer's probe, `TestFormationRecoveryReviewProbeRestoredControlRoot`,
failed on b132e26 with "member 0 abandoned while it reports SERVING:
<nil>"): `...OneRolledBackMemberRefused`, `...UnreachableMemberRefused`,
`...AllRolledBackPrecondition`, `...AbandonedSetChecks` (N1: M1, M2, M4),
`TestFormationAbandonLiveDirectoryChecks` (M6, M12),
`TestFormationManifestRefusesMixedRecoveries` (M9),
`TestFormationAbandonNeedsTheConfirmedPrecondition` and
`TestFormationRecoveryRechecksAtAttestAndCommit`.

Mutants killed. Round 0: no `committed.json` at commit, the lifetime
accounting dropped, the manifest hash ignored, unknown `formation-v1`
entries skipped, mixed attestations admitted. Round 1: the reviewer's
survivors M1, M2, M4, M6, M9 and M12 (M7 is equivalent); the SERVING check
dropped from abandon and from the recovery attestation; the confirmation
check dropped at abandon and when reading `abandoned.json`; the evidence
re-check dropped from the recovery announce and from A's commit.

Round 0 race run (on `b132e26`): `GOMEMLIMIT=3GiB GOMAXPROCS=4 go test -race
-count=1 -timeout 60m` over `internal/normalnode` and every package whose
tests depend on it (9 packages), 2026-12-17 15:46:49-16:06:07Z: 5 passed, 4
have no tests; x55 did not fire. Non-root (uid 30033): `internal/normalnode`
and `internal/daemoncli` passed.

Round 1 runs, on `c6308f7` (round-1 fixes, main merged at 88d2193), under
the storage/NFS race rule (its 9p part went with the 9p code, tag `last-9p`):
`-race` over `internal/normalnode` and its importers outside the 9p path
(`daemoncli`, `retained9plab` and 4 `cmd` packages without tests),
16:41:47-16:42:21Z: all passed; x55 did not fire. The 9p packages
(`controlledruntime`, `viewcontrol`, `guestbridge`, `runtimeprep`,
`controlledvalidation`) once without `-race`, until 16:48:42Z: all passed.
Full suite `go test ./...` until 16:59:28Z, `go build` and `go vet ./...`:
passed. Non-root (uid 30033): `internal/normalnode` and
`internal/daemoncli` passed. `golangci-lint` (built with go1.26): 0 issues
in `internal/normalnode`. Doc checks (`check_readme_size.py`,
`check_doc_size.py`, `doc_index.py check`, `python3 -m unittest` in
`tools/docs`): OK.
