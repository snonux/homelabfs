package recovery_test

import (
	"errors"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/recovery"
)

// submission builds the successor's exact reports for the previous lifetime
// of a crashed world, with a valid exclusion attestation confirmed by A.
func (w *world) submission(revokers ...record.Launch) recovery.Submission {
	w.t.Helper()
	if len(revokers) == 0 {
		revokers = []record.Launch{w.authority.Sequencer}
	}
	att := segment.ExclusionAttestation{Cluster: w.authority.Cluster, Old: w.previous(), Successor: w.current(), Boot: uid(0xb5),
		LocalCache: segment.CacheBootChanged, Clients: segment.ClientsNone, Revocations: revokers}
	raw, err := segment.EncodeExclusionAttestation(att)
	if err != nil {
		w.t.Fatal(err)
	}
	h, _ := segment.ExclusionAttestationHash(att)
	scan, err := recovery.ScanStreamAbove(w.ctx, w.disk, w.stream, segment.OriginLimits{}, w.floor)
	if err != nil {
		w.t.Fatal(err)
	}
	attempt := uid(0xd9)
	reports, err := recovery.BuildReports(scan, recovery.ReportInput{Authority: w.hash, Successor: w.current(), Previous: w.previous(), Attempt: attempt, Exclusion: h, Observed: record.Time{Seconds: 3}})
	if err != nil {
		w.t.Fatal(err)
	}
	return recovery.Submission{Old: w.previous(), Successor: w.current(), Attempt: attempt, Exclusion: h, Attestation: raw, Reports: reports}
}

func crashedAt(t *testing.T, last phase) (*world, *claim) {
	t.Helper()
	w := newWorld(t)
	c := w.newClaim(0x31, false)
	if err := w.runTo(c, last); err != nil {
		t.Fatal(err)
	}
	w.crash()
	return w, c
}

func TestReconcileSealsStagedGrantAsUnresolved(t *testing.T) {
	w, c := crashedAt(t, phasePrepared)
	r := recovery.Reconcile(w.ledger(w.previous()), w.submission())
	if r.Hold != recovery.Running {
		t.Fatalf("hold %v %s", r.Hold, r.Reason)
	}
	p := r.Seal
	if p.State != 2 || len(p.Grants) != 1 || p.Grants[0] != c.grantRef || len(p.Unresolved) != 1 || len(p.Retained) != 1 || p.Retained[0] != *c.prepared {
		t.Fatalf("seal %+v", p)
	}
	if _, _, err := recovery.SealFrame(p, w.aStream, w.aNext, w.authority.Sequencer, record.Time{}); err != nil {
		t.Fatalf("seal does not encode: %v", err)
	}
}

// Any difference between A's ledger and the successor's disk quarantines;
// nothing is sealed.
func TestReconcileQuarantinesDifferences(t *testing.T) {
	cases := []struct {
		name   string
		last   phase
		edit   func(*world, *recovery.Ledger, *recovery.Submission)
		hold   recovery.Hold
		reason string
	}{
		{"A received a choice the disk lacks", phaseChoice, func(w *world, l *recovery.Ledger, _ *recovery.Submission) {
			other := l.Grants[0].Ref
			other.SHA256[0] ^= 1
			l.Grants[0].Choice = &other
		}, recovery.Quarantined, "choice-differs"},
		{"fragment of a grant A never issued", phaseStage, func(_ *world, l *recovery.Ledger, _ *recovery.Submission) { l.Grants = nil }, recovery.Quarantined, "unknown-grant"},
		{"listed frame bytes missing", phaseStage, func(_ *world, _ *recovery.Ledger, s *recovery.Submission) { clear(s.Reports[0].Frames) }, recovery.Quarantined, "missing-frame"},
		{"report for another attempt", phaseStage, func(_ *world, _ *recovery.Ledger, s *recovery.Submission) { s.Attempt = uid(0xda) }, recovery.Quarantined, "report-identity"},
		{"attestation hash differs", phaseStage, func(_ *world, _ *recovery.Ledger, s *recovery.Submission) { s.Exclusion[0] ^= 1 }, recovery.Quarantined, "exclusion-attestation"},
		{"A never confirmed revocation", phaseStage, func(w *world, _ *recovery.Ledger, s *recovery.Submission) {
			*s = w.submission(record.Launch{Node: nodeC, Incarnation: uid(0x89)})
		}, recovery.Waiting, recovery.ReasonExclusion},
		{"A not continuous", phaseStage, func(_ *world, l *recovery.Ledger, _ *recovery.Submission) { l.Continuous = false }, recovery.Waiting, recovery.ReasonSequencer},
		{"grant not durably staged", phaseGrant, func(*world, *recovery.Ledger, *recovery.Submission) {}, recovery.Waiting, recovery.ReasonGrantNotDurable},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			w, _ := crashedAt(t, c.last)
			l, s := w.ledger(w.previous()), w.submission()
			c.edit(w, &l, &s)
			r := recovery.Reconcile(l, s)
			if r.Hold != c.hold || r.Reason != c.reason {
				t.Fatalf("Reconcile = %v %q, want %v %q", r.Hold, r.Reason, c.hold, c.reason)
			}
			if r.Seal.Successor.Incarnation.Valid() {
				t.Fatal("a held reconciliation produced a seal")
			}
		})
	}
}

// A lifetime with no grants and no acceptances gets an EMPTY seal that
// still names its report.
func TestReconcileEmptySeal(t *testing.T) {
	w := newWorld(t)
	w.crash()
	s := w.submission()
	r := recovery.Reconcile(w.ledger(w.previous()), s)
	if r.Hold != recovery.Running || r.Seal.State != 1 || len(r.Seal.Reports) != 1 || r.Seal.Reports[0] != s.Reports[0].Ref {
		t.Fatalf("reconciliation %+v", r)
	}
	if s.Reports[0].Payload.VerifiedThrough != 0 || s.Reports[0].Payload.Last != nil {
		t.Fatalf("empty stream report %+v", s.Reports[0].Payload)
	}
}

func TestInstallRefusals(t *testing.T) {
	w, _ := crashedAt(t, phaseStage)
	s := w.submission()
	r := recovery.Reconcile(w.ledger(w.previous()), s)
	seals := []record.LifetimeSeal{r.Seal}
	if err := recovery.Install(w.auth, seals, s.Attestation, false); !errors.Is(err, recovery.ErrInstall) {
		t.Fatalf("installed without a durable seal: %v", err)
	}
	if err := recovery.Install(w.auth, nil, s.Attestation, true); !errors.Is(err, recovery.ErrInstall) {
		t.Fatalf("installed without a seal: %v", err)
	}
	if err := recovery.Install(w.auth, seals, s.Attestation[:len(s.Attestation)-1], true); !errors.Is(err, recovery.ErrInstall) {
		t.Fatalf("installed with a bad attestation: %v", err)
	}
	// Another lifetime got installed meanwhile: this attempt is stale.
	other := record.Launch{Node: nodeO, Incarnation: uid(0xcf)}
	if err := w.auth.ExpectIncarnation(other); err != nil {
		t.Fatal(err)
	}
	if err := recovery.Install(w.auth, seals, s.Attestation, true); !errors.Is(err, recovery.ErrInstall) {
		t.Fatalf("stale attempt replaced a newer lifetime: %v", err)
	}
	if got, _ := w.auth.Expected(nodeO); got != other {
		t.Fatalf("expectation moved to %v", got)
	}
}

func TestInstallIsExplicitAndIdempotent(t *testing.T) {
	w, _ := crashedAt(t, phaseStage)
	old := w.previous()
	s := w.submission()
	r := recovery.Reconcile(w.ledger(old), s)
	if w.auth.Permitted(w.current()) != 0 {
		t.Fatal("successor admitted before installation")
	}
	for range 2 {
		if err := recovery.Install(w.auth, []record.LifetimeSeal{r.Seal}, s.Attestation, true); err != nil {
			t.Fatal(err)
		}
	}
	if w.auth.Permitted(w.current()) == 0 || w.auth.Permitted(old) != 0 {
		t.Fatal("installation did not move the expectation to the successor")
	}
}

// Variant of the worked example: the first successor crashes before
// appending its report, so it wrote nothing. The next lifetime seals only
// launch0, and A installs it although A still expects launch1: launch1 is
// the attested previous lifetime, revoked by the new exclusion.
func TestSuccessorCrashBeforeReportSealsOnlyOldest(t *testing.T) {
	w := newWorld(t)
	c := w.newClaim(0x31, false)
	if err := w.runTo(c, phaseStage); err != nil {
		t.Fatal(err)
	}
	launch0 := w.current()
	launch1 := w.crash()
	h := w.harness(recovery.Hints{Pointer: w.pointer()})
	h.disk.limit = 0
	if _, err := h.machine.Run(w.ctx); err == nil {
		t.Fatal("injected install crash not reported")
	}
	w.crash()
	h, s := w.recover()
	if s.Phase != recovery.Serving {
		t.Fatalf("status %+v", s)
	}
	seals := h.machine.Seals()
	if len(seals) != 1 {
		t.Fatalf("%d seals, want one for launch0", len(seals))
	}
	r, _ := record.DecodeNormal(seals[0])
	if p := r.Payload.(record.LifetimeSeal); p.Old != launch0 || len(p.Unresolved) != 1 {
		t.Fatalf("seal %+v", p)
	}
	if err := w.finish(c, h.machine); err != nil {
		t.Fatal(err)
	}
	if err := w.verifyGraph(); err != nil {
		t.Fatalf("history rejected: %v", err)
	}
	checkInstalled(t, w, launch1)
}

// The successor checks A's seal reply: a seal that differs from the
// submission only in one identity field, or that lists an unresolved grant
// this node never staged (it could not DECLINE it), quarantines before
// anything is appended or installed.
func TestSealReplyChecks(t *testing.T) {
	cases := []struct {
		name, reason string
		tamper       func(s *record.LifetimeSeal, staged record.NormalRef)
	}{
		{"exclusion", "seal-identity", func(s *record.LifetimeSeal, _ record.NormalRef) { s.Exclusion[0] ^= 1 }},
		{"attempt", "seal-identity", func(s *record.LifetimeSeal, _ record.NormalRef) { s.Attempt = uid(0x77) }},
		{"unstaged-unresolved", "seal-unresolved", func(s *record.LifetimeSeal, staged record.NormalRef) {
			other := staged // a later grant of A that O never staged
			other.Sequence += 50
			s.Grants = append(s.Grants, other) // Unresolved ⊆ Grants, both sorted
			s.Unresolved = append(s.Unresolved, other)
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w, c := crashedAt(t, phasePrepared)
			h := w.harness(recovery.Hints{Pointer: w.pointer()})
			h.seq.tamper = func(s *record.LifetimeSeal) { tc.tamper(s, c.grantRef) }
			s, err := h.machine.Run(w.ctx)
			if err != nil {
				t.Fatal(err)
			}
			if s.Hold != recovery.Quarantined || s.Reason != tc.reason || s.Phase != recovery.Reconciling {
				t.Fatalf("status %+v, want quarantined %s", s, tc.reason)
			}
			if contains(w.log, "append") || contains(w.log, "intent:INSTALLING") {
				t.Fatalf("installed after a forged seal: %v", w.log)
			}
		})
	}
}

// A grant of Old on a stream that sent no report for Old (Old is already
// closed there, BuildReports skips it) while A has not published it: the
// successor proves nothing about its choice, so it waits on the unknown
// boundary; it never becomes staged or eligible. The way out is A: once A
// publishes the grant (its choice and result are already durable on the
// closed stream), the next attempt keeps it as published and seals.
func TestUnreportedStreamGrantWaitsForPublication(t *testing.T) {
	w := newWorld(t)
	w.crash()
	s := w.submission()
	closed := w.stream
	closed.Origin = nodeC // another stream of this closure, Old closed there
	l := w.ledger(w.previous())
	grant := record.NormalRef{Stream: w.aStream, Sequence: 90, Creator: w.authority.Sequencer, Kind: record.NormalGrantKind}
	l.Grants = append(l.Grants, recovery.LedgerGrant{Ref: grant, Origin: closed, Selected: recovery.Yes, ResultProtected: recovery.Yes, Published: recovery.No})
	r := recovery.Reconcile(l, s)
	if r.Hold != recovery.Waiting || r.Reason != recovery.ReasonUnknownBoundary {
		t.Fatalf("unpublished grant on an unreported stream: %+v, want WAITING(%s)", r, recovery.ReasonUnknownBoundary)
	}
	l.Grants[len(l.Grants)-1].Published = recovery.Yes
	r = recovery.Reconcile(l, s)
	if r.Hold != recovery.Running || r.Verdicts[grant].Class != recovery.ClassPublished || slices.Contains(r.Seal.Unresolved, grant) {
		t.Fatalf("after A published: %+v", r)
	}
}
