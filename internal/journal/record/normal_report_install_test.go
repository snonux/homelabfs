package record

import (
	"reflect"
	"strings"
	"testing"
)

func anInstall() ReportInstall {
	_, m := manifestLiteralValue()
	return ReportInstall{Look: fixtureUUID(1), Survey: stepHash(2), Recovery: stepHash(3), Manifest: m, Writes: true}
}

func installed() ReportInstalled {
	return ReportInstalled{At: &NormalRef{Stream: reportStream(), Sequence: 3, Kind: NormalTransitionManifestKind, SHA256: stepHash(7), Creator: Launch{fixtureUUID(9), fixtureUUID(10)}}}
}

// Both records come back as they were, and no part of one is taken.
func TestReportInstall(t *testing.T) {
	raw, err := EncodeReportInstall(anInstall())
	if err != nil {
		t.Fatal(err)
	}
	if got, err := DecodeReportInstall(raw); err != nil || !reflect.DeepEqual(got, anInstall()) {
		t.Fatalf("%+v, %v", got, err)
	}
	for n := range raw {
		if _, err := DecodeReportInstall(raw[:n]); err == nil {
			t.Fatalf("%d of %d bytes are taken", n, len(raw))
		}
	}
	stored := installed()
	stored.Stored = stepHash(8)
	for _, r := range []ReportInstalled{installed(), stored, {Ends: "manifest-differs", Damaged: true, Why: "frame 3"}} {
		raw, err := EncodeReportInstalled(r)
		if err != nil {
			t.Fatal(err)
		}
		if got, err := DecodeReportInstalled(raw); err != nil || !reflect.DeepEqual(got, r) {
			t.Fatalf("%+v, %v", got, err)
		}
		if _, err := DecodeReportInstalled(append(raw, 0)); err == nil {
			t.Fatal("a byte too many is taken")
		}
	}
}

// What etcd names is the payload alone: the same at both nodes, whatever frame is around it.
func TestTheHashOfAManifest(t *testing.T) {
	m := anInstall().Manifest
	x, err := ManifestHash(m)
	if err != nil {
		t.Fatal(err)
	}
	m.ReservationRevision++
	if y, err := ManifestHash(m); err != nil || x == y {
		t.Fatal("another manifest has the same hash", err)
	}
	m.Reports = nil
	m.Partner = m.Sequencer
	if _, err := ManifestHash(m); err == nil {
		t.Fatal("no manifest has a hash")
	}
}

// Half an answer, or one beside an end, is refused at both ends.
func TestReportInstallLimits(t *testing.T) {
	for name, edit := range map[string]func(*ReportInstalled){
		"nothing":               func(r *ReportInstalled) { r.At = nil },
		"an authority alone":    func(r *ReportInstalled) { r.At, r.Stored = nil, stepHash(8) },
		"beside an end":         func(r *ReportInstalled) { r.Ends = "no-manifest" },
		"a reason for nothing":  func(r *ReportInstalled) { r.Why = "why" },
		"damaged for nothing":   func(r *ReportInstalled) { r.Damaged = true },
		"another kind of frame": func(r *ReportInstalled) { r.At.Kind = NormalRecoveryKind },
		"a name of two lines":   func(r *ReportInstalled) { *r = ReportInstalled{Ends: "a\nb"} },
		"a long name":           func(r *ReportInstalled) { *r = ReportInstalled{Ends: strings.Repeat("e", 129)} },
	} {
		r := installed()
		edit(&r)
		if _, err := EncodeReportInstalled(r); err == nil {
			t.Errorf("%s out: it is taken", name)
		}
		if _, err := DecodeReportInstalled(plain(nil, reflect.ValueOf(r))); err == nil {
			t.Errorf("%s in: it is taken", name)
		}
	}
	for name, edit := range map[string]func(*ReportInstall){
		"no look":     func(q *ReportInstall) { q.Look = UUID{} },
		"no survey":   func(q *ReportInstall) { q.Survey = Hash{} },
		"no recovery": func(q *ReportInstall) { q.Recovery = Hash{} },
		"no manifest": func(q *ReportInstall) { q.Manifest.Partner = q.Manifest.Sequencer },
	} {
		q := anInstall()
		edit(&q)
		if _, err := EncodeReportInstall(q); err == nil {
			t.Errorf("%s out: it is taken", name)
		}
		if _, err := DecodeReportInstall(plain(nil, reflect.ValueOf(q))); err == nil {
			t.Errorf("%s in: it is taken", name)
		}
	}
}
