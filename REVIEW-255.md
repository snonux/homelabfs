# Review round 1 for task 255

Task branch `claude/worker-card-task-jfq5y3` (7c9fd7c, 3c0377e) against
`origin/main` (merge base 3f20c93). Reviewer host: `vm` (cloud container).
No `ask` CLI and no crap-check script in the cloud; neither counts as a
blocker.

```text
Review round 1 for task 255
Checks run:
- git diff origin/main...origin/claude/worker-card-task-jfq5y3 (14 files,
  +873/-22); AGENTS.md, docs/Direction.md "Current direction", Takeover.md
  (participant rules, line 2262-2274) read from disk. ask info: not
  available (cloud). crap-check.sh: not available (cloud).
- go build ./... OK; go vet normalnode, recovery/transition OK; gofmt -l
  clean.
- go test -count=1 -race over the changed packages and every package whose
  deps -test include them (cmd/homelabfs, checkpoint/closure, daemoncli,
  emergency/{admit,exit}, normalnode, recovery/{placement,promotion,
  transition}, replication/sequencer, replication/simtest),
  2026-12-17 23:26:51 - 2026-12-18 00:01:39Z: all ok (simtest 2004 s).
- Frozen 9p packages without -race (controlledruntime, viewcontrol,
  guestbridge, runtimeprep, controlledvalidation, retained9plab, and the
  three cmd/ 9p binaries, no test files): all ok.
- Default path: TestW1KeysAbsentChangeNothing, TestNFSKeysAbsentChangeNothing,
  TestTransitionParticipantAbsentChangesNothing, TestW1DefaultPathUnchanged:
  PASS. grep of every caller: TransitionParticipant / NewTransitionParticipant
  are called only from tests; internal/daemoncli and cmd/ untouched.
- No Test/Fuzz/Benchmark function removed; no golden, testdata, journal or
  format file changed. Takeover.md not edited; no NFS path touched, so the
  NFS cache-domain rule is unaffected.
- transition.ServeDigest is a one-line wrapper of serveDigest, the function
  answerEvidence (install.go:312) checks V1 with: same digest.
- Mutants (normalnode + recovery/transition tests), 9 run:
  M1 V1 reports under the currently installed hash (V1 accepts any hash):
     killed (TestTransitionParticipantLateServeRefused)
  M2 I3 uses the bare authz.Authorizer (skips Replication.Install): killed
     (4 tests)
  M3 kept-answer lookup dropped (idempotency): killed
  M4 manifest-list check dropped: killed
  M5 creator check dropped: killed
  M6 to != local guard dropped: killed
  M7 INSTALLING report dropped: killed (incl. controller tests)
  M8 inst.Attempt != k.Attempt check dropped: SURVIVES
  M9 changed request under a used key returns the kept answer: killed
- Review probes (scratch tests, not committed): ABA through Replication and
  ABA through the participant, both FAIL (see BLOCKING 1); attempt-mismatch
  refusal leaves Replication untouched: PASS (correct code, no test).
- Doc checks: check_doc_size OK, doc_index check OK (186 lines, 18441 B),
  check_links on the three changed docs OK, README 107 lines / 5462 B.
BLOCKING:
1. internal/normalnode/transition_participant.go:202-210 (serveLocked) - ABA:
   a stale V1 reopens the gate after a later re-install of the same hash.
   V1 checks only that its attempt's I3 ran (p.installs[k.Attempt]) and that
   Replication's current hash equals that I3's hash. Replication.Install
   keeps no install generation, so after X's I3 installs S, T is installed,
   then S again, X's V1 still matches and reports SERVING. Seen two ways:
   (a) X's I3 installs S; r.Install(T); r.Install(S); X's V1 -> err nil,
       ServingReady(S) true. Install(T) had forgotten S's status (R17/R22:
       every gate closed on an authority change); the stale V1 reopens it.
   (b) entirely through the participant: I3 of X installs S, I3 of Y
       installs T, I3 of Z installs S again (INSTALLING); V1 of X -> err nil,
       ServingReady(S) true, while Z, the attempt that installed the current
       S, has not sent V1.
   (b) breaks Takeover.md 2270-2271 ("No step after D3 ever reopens a gate
   except V1 of the attempt that installs the manifest") and the task's own
   rule "V1 must accept only a manifest this attempt's I3 installed; any
   later authority install refuses it". It also makes the doc claims false:
   transition_participant.go:16-17 ("refuses it once any other authority is
   installed, so a late V1 never opens the gate for a newer authority") and
   docs/spec/Replication-protocol-W1-config.md "V1" bullet ("ReportReadiness
   refuses it once another authority is installed"). How to see it: add the
   two probes below to internal/normalnode and run
   `go test -run TestReviewABA ./internal/normalnode/`. Fix direction (the
   worker's choice): bind V1 to the install it follows, e.g. an install
   generation from Replication that V1 must still see, and drop or
   invalidate other attempts' p.installs on every I3; a red-first test for
   both (a) and (b).
2. internal/normalnode/transition_participant.go:177-179 - the refusal
   "installation of another attempt" (inst.Attempt != k.Attempt) has no
   test: mutant M8 (check removed) passes every test. The task asks that
   each refusal is shown to leave Replication untouched, one test per
   branch. The code is correct (probe: Send with i3(id(91)) for an
   installation of attempt id(90) is refused and the predecessor stays
   installed and SERVING); only the test is missing.
NON-BLOCKING:
- The changed-request-under-a-used-key refusal is tested for the error but
  the test does not re-check Replication state after it (add the same
  InstalledAuthority / ServingReady check as in TestTransitionParticipantRefusals).
- InstallLocal failing after Replication.Install (ExpectIncarnation or the
  replaced-A seeding error) leaves the successor installed with statuses
  forgotten and no kept answer: fail closed (not ServingReady), and a resend
  re-runs it idempotently, but no test pins that path.
- Three test functions exceed 50 lines: TestTransitionParticipantDrivesReadinessThroughInstall
  (74), TestTransitionParticipantRefusals (56),
  TestTransitionParticipantAbsentChangesNothing (55). Production functions
  are all under 40.
- The worker ran simtest without -race; this review ran it under -race
  (pass, 2004 s), so the replication pre-merge rule is covered.
- docs/spec/Replication-protocol-W1-config.md is now 186 lines / 10724 B
  (index class S -> M) and its 255 section carries a long race-run
  paragraph; per the card such status detail belongs in the task or
  Performance.md. Size checks pass.
Verdict: BLOCKED
```

## Probes used for BLOCKING 1 and 2

Not committed as tests (a review changes no code). Place in
`internal/normalnode/` to reproduce.

```go
package normalnode

import (
	"context"
	"testing"

	"git.buetow.org/homelabfs/internal/recovery/transition"
)

func TestReviewABAExternalReinstall(t *testing.T) {
	ctx := context.Background()
	pred, succ, other := ptAuthority(1, ptA, ptB), ptAuthority(2, ptA, ptB), ptAuthority(3, ptA, ptB)
	r, g := gatedServing(t, ptB, pred)
	p, _ := NewTransitionParticipant(r, TransitionParticipantConfig{})
	x := id(90)
	inst := ptInstallation(x, succ, pred)
	if _, err := p.Send(ctx, i3(x, ptB.Node), ptB, transition.InstallRequest{Installation: &inst}); err != nil {
		t.Fatal(err)
	}
	if err := r.Install(other); err != nil {
		t.Fatal(err)
	}
	if err := r.Install(succ); err != nil {
		t.Fatal(err)
	}
	ref := ptManifest(ptB)
	_, err := p.Send(ctx, v1(x, ptB.Node), ptB, transition.InstallRequest{Serve: &ref})
	if err == nil || g.ServingReady(succ.Closure, ptHash(t, succ)) {
		t.Error("ABA: stale V1 opened the gate after a re-install of the same hash")
	}
}

func TestReviewABAThroughParticipant(t *testing.T) {
	ctx := context.Background()
	pred, succ, other := ptAuthority(1, ptA, ptB), ptAuthority(2, ptA, ptB), ptAuthority(3, ptA, ptB)
	r, g := gatedServing(t, ptB, pred)
	p, _ := NewTransitionParticipant(r, TransitionParticipantConfig{})
	x, y, z := id(90), id(91), id(92)
	for _, inst := range []transition.Installation{ptInstallation(x, succ, pred), ptInstallation(y, other, pred), ptInstallation(z, succ, pred)} {
		inst := inst
		if _, err := p.Send(ctx, i3(inst.Attempt, ptB.Node), ptB, transition.InstallRequest{Installation: &inst}); err != nil {
			t.Fatal(err)
		}
	}
	ref := ptManifest(ptB)
	_, err := p.Send(ctx, v1(x, ptB.Node), ptB, transition.InstallRequest{Serve: &ref})
	if err == nil || g.ServingReady(succ.Closure, ptHash(t, succ)) {
		t.Error("ABA: stale V1 of X opened the gate for Z's installation")
	}
}

func TestReviewAttemptMismatchNoEffect(t *testing.T) {
	ctx := context.Background()
	pred, succ := ptAuthority(1, ptA, ptB), ptAuthority(2, ptA, ptB)
	r, g := gatedServing(t, ptB, pred)
	p, _ := NewTransitionParticipant(r, TransitionParticipantConfig{})
	inst := ptInstallation(id(90), succ, pred)
	if _, err := p.Send(ctx, i3(id(91), ptB.Node), ptB, transition.InstallRequest{Installation: &inst}); err == nil {
		t.Fatal("accepted")
	}
	if _, h, _ := r.InstalledAuthority(); h != ptHash(t, pred) || !g.ServingReady(pred.Closure, ptHash(t, pred)) {
		t.Fatal("changed")
	}
}
```

Results on 3c0377e: the two ABA probes FAIL (`err=<nil> servingReady=true`),
the attempt-mismatch probe PASSES.

# Review round 2 for task 255

Fix commit 933d275 on `claude/worker-card-task-jfq5y3` (on top of 3c0377e).
Reviewer host: `vm`. Round 2 checks only the round-1 blocking fixes, plus the
orchestrator's four questions.

```text
Review round 2 for task 255
Checks run:
- git diff 3c0377e..933d275 (5 files, +147/-33): Replication.generation,
  install() returning it, ReportReadinessAt; participant binds I3's
  INSTALLING and V1's SERVING to the generation its own Install ran as;
  3 new tests; W1-config doc V1 text corrected.
- go vet normalnode OK; gofmt clean. No test removed; daemoncli and cmd/
  untouched; no golden/format change.
- go test -count=1 -race on the changed packages and all importers (same
  set as round 1: cmd/homelabfs, checkpoint/closure, daemoncli,
  emergency/{admit,exit}, normalnode, recovery/{placement,promotion,
  transition}, replication/sequencer, replication/simtest),
  2026-12-18 00:42:55-01:07:51Z: all ok (simtest 1463 s).
- Frozen 9p packages without -race (controlledruntime, viewcontrol,
  guestbridge, runtimeprep, controlledvalidation, retained9plab, 9p cmds),
  01:07:51-01:12:14Z: all ok.
- Default path: TestW1KeysAbsentChangeNothing, TestNFSKeysAbsentChangeNothing,
  TestTransitionParticipantAbsentChangesNothing, TestW1DefaultPathUnchanged:
  PASS.
- Mutants, 14 run (round-1 M1-M9 again plus generation mutants):
  M1-M9 all killed (M8 now by TestTransitionParticipantAttemptMismatchNoEffect).
  G1 generation check removed in ReportReadinessAt: killed (both ABA tests)
  G2 V1 reports hash-only (ReportReadiness): killed
  G5 V1 reports at the current generation: killed
  G3 I3's INSTALLING reported hash-only: SURVIVES (safety-equivalent, below)
  G4 generation bumped only on a successful install: SURVIVES
     (safety-equivalent, below)
- Own ABA variations (scratch, -race, not committed), all hold on 933d275:
  S re-installed with no intermediate authority before V1 -> V1 refused;
  install refused by the promise floor (failed inside the lock) between I3
  and V1, with and without a later re-install of S -> V1 refused
  (generation 2 -> 3, 2 -> 4); two attempts installing the same S -> only
  the later attempt's V1 opens, the earlier one is refused before and after,
  and its I3 resend returns the kept answer without closing the gate; two
  participants on one Replication -> the cross-participant ABA is refused;
  200 iterations of V1 racing Install(S) -> gate SERVING exactly when V1
  succeeded; hash-only ReportReadiness after S, P, S installs still works.
- Doc checks: check_doc_size OK, doc_index check OK, links OK.
  W1-config doc 181 lines / 10340 B (down from 186 / 10724).
Answers to the orchestrator's questions:
- Wrap: uint64 incremented once per Install call; it cannot wrap in
  practice. Reset on restart: generation is in memory, like Replication and
  the participant, and they reset together. A restarted node is a new
  incarnation that the controller addresses as another launch, so no old
  generation can be presented to the new lifetime. Race: increment
  (install) and compare (ReportReadinessAt) both run under r.mu; the
  participant's generation is a per-call value read on the same goroutine
  under p.mu; -race is clean and the concurrent probe holds.
- Failed Install: every call that passes the closed check bumps before
  newReads/auth.Install, so a failed install bumps (probe: promise-floor
  refusal, 2 -> 3). A failure before the lock (hash error) or on a closed
  Replication changes nothing and does not bump, which is correct. G4
  survives because a failed install also leaves no authority installed
  (reportLocked refuses) and any later successful install bumps, so
  bumping on failure is defence in depth, not load-bearing.
- Other ReportReadiness callers: the only other non-test caller is
  FormationCommit (formation.go:317). ReportReadiness is the same code as
  before (moved into reportLocked unchanged), and the probe shows it is not
  affected by generation.
- Default path: unchanged (tests above; only tests build the participant).
BLOCKING: none
NON-BLOCKING:
- G3: I3's INSTALLING goes through ReportReadinessAt, but no test tells it
  apart from a hash-only report. That is safe either way: INSTALLING only
  lowers readiness, and the attempt's V1 keeps I3's generation, so it is
  still refused after any later install. A test would need an install
  injected between InstallLocal and the report.
- G4: no test pins "a failed install bumps the generation". It is
  safety-equivalent today (see above). A test like the promise-floor probe
  would pin it if bumping on failure is meant to be a contract.
- replication.go install() comment: "every call that reaches the lock,
  failed or not, starts a new generation". A call on a closed Replication
  reaches the lock without a bump; say "every call past the closed check".
- FormationCommit still reports hash-only, from a hash read earlier in the
  call. It runs under formationMu but not against concurrent installs from
  other paths. This existed before task 255 and is outside its scope;
  consider ReportReadinessAt there in a later formation task.
- Unchanged from round 1: three test functions over 50 lines (77, 56, 55).
Verdict: PASS
```

Probes for round 2 are kept in the reviewer's scratch directory only; the
variations are described above so they can be rebuilt.
