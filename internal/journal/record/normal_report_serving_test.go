package record

import (
	"reflect"
	"testing"
)

func anActive(t *testing.T) ReportActive {
	t.Helper()
	q := ReportActive{Install: anInstall(), View: stepHash(4), Through: 7}
	q.Install.Writes = false
	m := q.Install.Manifest
	hash, err := ManifestHash(m)
	if err != nil {
		t.Fatal(err)
	}
	q.Activation = SeenActivation{Attempt: m.Transition, Authority: m.Successor, Manifest: hash, Revision: 9, Sequencer: m.Sequencer, Partner: m.Partner, Lineage: []Hash{m.Promise.PredecessorAuthority}}
	return q
}

// The three records come back as they were, no part of one is taken, and neither is a byte more.
func TestReportServing(t *testing.T) {
	q := anActive(t)
	raw, err := EncodeReportActive(q)
	if err != nil {
		t.Fatal(err)
	}
	seen, err := EncodeSeenActivation(q.Activation)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := DecodeReportActive(raw); err != nil || !reflect.DeepEqual(got, q) {
		t.Fatalf("%+v, %v", got, err)
	}
	if got, err := DecodeSeenActivation(seen); err != nil || !reflect.DeepEqual(got, q.Activation) {
		t.Fatalf("%+v, %v", got, err)
	}
	for n := range seen {
		if _, err := DecodeSeenActivation(seen[:n]); err == nil {
			t.Fatalf("%d of %d bytes are an activation", n, len(seen))
		}
	}
	if _, err := DecodeSeenActivation(append(seen, 0)); err == nil {
		t.Fatal("a byte too many is taken")
	}
	for _, r := range []ReportServing{{Kept: stepHash(1)}, {Kept: stepHash(1), Authority: stepHash(2), View: stepHash(3)}, {Ends: "serve-not-built", Why: "no"}} {
		raw, err := EncodeReportServing(r)
		if err != nil {
			t.Fatal(err)
		}
		if got, err := DecodeReportServing(raw); err != nil || got != r {
			t.Fatalf("%+v, %v", got, err)
		}
	}
}

// Half an answer, one beside an end, and an activation that is not of the manifest beside it are refused at both ends.
func TestReportServingLimits(t *testing.T) {
	for name, r := range map[string]ReportServing{
		"nothing":             {},
		"beside an end":       {Kept: stepHash(1), Ends: "x"},
		"serves with no view": {Kept: stepHash(1), Authority: stepHash(2)},
		"a view of nothing":   {Kept: stepHash(1), View: stepHash(2)},
		"serves, not kept":    {Authority: stepHash(1), View: stepHash(2)},
		"a slot of nothing":   {Kept: stepHash(1), Last: 3},
		"two lines":           {Ends: "a\nb"},
	} {
		if _, err := EncodeReportServing(r); err == nil {
			t.Errorf("%s out: it is taken", name)
		}
		if _, err := DecodeReportServing(plain(nil, reflect.ValueOf(r))); err == nil {
			t.Errorf("%s in: it is taken", name)
		}
	}
	for name, edit := range map[string]func(*ReportActive){
		"another attempt":     func(q *ReportActive) { q.Activation.Attempt = fixtureUUID(77) },
		"another authority":   func(q *ReportActive) { q.Activation.Authority[0]++ },
		"another manifest":    func(q *ReportActive) { q.Activation.Manifest[0]++ },
		"another sequencer":   func(q *ReportActive) { q.Activation.Sequencer.Incarnation = fixtureUUID(77) },
		"another partner":     func(q *ReportActive) { q.Activation.Partner.Incarnation = fixtureUUID(77) },
		"another predecessor": func(q *ReportActive) { q.Activation.Lineage[0][0]++ },
		"a longer lineage":    func(q *ReportActive) { q.Activation.Lineage = append(q.Activation.Lineage, stepHash(9)) },
		"no lineage":          func(q *ReportActive) { q.Activation.Lineage = nil },
		"no revision":         func(q *ReportActive) { q.Activation.Revision = 0 },
		"no view":             func(q *ReportActive) { q.View = Hash{} },
		"an install":          func(q *ReportActive) { q.Install.Writes = true },
	} {
		q := anActive(t)
		edit(&q)
		if _, err := EncodeReportActive(q); err == nil {
			t.Errorf("%s out: it is taken", name)
		}
		if _, err := DecodeReportActive(plain(nil, reflect.ValueOf(q))); err == nil {
			t.Errorf("%s in: it is taken", name)
		}
	}
}
