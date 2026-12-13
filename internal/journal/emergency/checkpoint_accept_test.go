package emergency

import (
	"errors"
	"testing"
)

// acceptanceWorld reproduces the metadata of the spec generator's
// acceptance_ok fixture (Emergency-format.md, "Isolated canonical
// checkpoint-acceptance sum fixtures"): resolved frame facts keyed by the
// exact RecordRef bytes.
type acceptanceWorld struct {
	normal, emergency CheckpointAcceptance
	identity          AcceptanceIdentity
	frames            map[string]ResolvedFrame
}

func refKey(t *testing.T, r RecordRef) string {
	t.Helper()
	b, err := r.Encode(Minor20)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func newAcceptanceWorld(t *testing.T) *acceptanceWorld {
	w := &acceptanceWorld{
		normal:    specAcceptance(t, "normal_checkpoint_acceptance", Minor20),
		emergency: specAcceptance(t, "emergency_checkpoint_acceptance", Minor20),
	}
	ePos := ctlPos(0x11, 0x23, 0x34, 8, 1)
	w.identity = AcceptanceIdentity{Volume: fill(0x11), Checkpoint: fill(0xc1),
		Manifest: ctlRef(KindCheckpoint, 24, 0xca), Closure: ctlClosure(), Committed: ePos, Applied: ePos}
	w.frames = map[string]ResolvedFrame{
		refKey(t, w.normal.Acceptance):    {Kind: 64, Encoding: 2, Protection: 1, Identity: w.identity, Verified: true},
		refKey(t, w.emergency.Acceptance): {Kind: 132, Encoding: 2, Protection: 2, Identity: w.identity, Verified: true},
		refKey(t, w.emergency.Protection): {Kind: 130, Encoding: 2, Protection: 2, Target: w.emergency.Acceptance, Verified: true},
	}
	return w
}

func (w *acceptanceWorld) resolver(t *testing.T, edit func(map[string]ResolvedFrame)) FrameResolver {
	m := make(map[string]ResolvedFrame, len(w.frames))
	for k, v := range w.frames {
		m[k] = v
	}
	if edit != nil {
		edit(m)
	}
	return func(r RecordRef) (ResolvedFrame, bool) {
		f, ok := m[refKey(t, r)]
		return f, ok
	}
}

// TestAcceptanceGeneratorAsserts mirrors every acceptance_ok assert.
func TestAcceptanceGeneratorAsserts(t *testing.T) {
	w := newAcceptanceWorld(t)
	ok := w.resolver(t, nil)
	if err := CheckAcceptance(w.normal, ok, w.identity, Minor20); err != nil {
		t.Fatalf("normal acceptance: %v", err)
	}
	if err := CheckAcceptance(w.emergency, ok, w.identity, Minor20); err != nil {
		t.Fatalf("emergency acceptance: %v", err)
	}
	relabelled := w.emergency
	relabelled.Tag, relabelled.Protection = AcceptanceNormal, RecordRef{}
	missingProof := w.emergency
	missingProof.Protection = RecordRef{}
	wrongCut := w.identity
	wrongCut.Applied = ctlPos(0x11, 0x22, 0x33, 7, 1)
	nKey, eKey, pKey := refKey(t, w.normal.Acceptance), refKey(t, w.emergency.Acceptance), refKey(t, w.emergency.Protection)
	set := func(key string, f func(*ResolvedFrame)) FrameResolver {
		return w.resolver(t, func(m map[string]ResolvedFrame) { v := m[key]; f(&v); m[key] = v })
	}
	cases := []struct {
		name    string
		a       CheckpointAcceptance
		resolve FrameResolver
		want    AcceptanceIdentity
	}{
		{"tag-2 proof relabelled NORMAL", relabelled, ok, w.identity},
		{"missing E_PROTECT", missingProof, ok, w.identity},
		{"E_CHECKPOINT in mode NORMAL", w.emergency, set(eKey, func(f *ResolvedFrame) { f.Protection = 1 }), w.identity},
		{"E_PROTECT of another target", w.emergency, set(pKey, func(f *ResolvedFrame) { f.Target = w.normal.Acceptance }), w.identity},
		{"wrong cut", w.emergency, ok, wrongCut},
		{"kind 49 ACCEPT", w.normal, set(nKey, func(f *ResolvedFrame) { f.Kind = 49 }), w.identity},
		{"mode-E kind 64", w.emergency, set(eKey, func(f *ResolvedFrame) { f.Kind = 64 }), w.identity},
		{"NORMAL kind 64 in mode E", w.normal, set(nKey, func(f *ResolvedFrame) { f.Protection = 2 }), w.identity},
		{"unverified E_PROTECT", w.emergency, set(pKey, func(f *ResolvedFrame) { f.Verified = false }), w.identity},
		{"missing frame", w.emergency, w.resolver(t, func(m map[string]ResolvedFrame) { delete(m, eKey) }), w.identity},
	}
	for _, c := range cases {
		if err := CheckAcceptance(c.a, c.resolve, c.want, Minor20); err == nil {
			t.Errorf("%s: accepted", c.name)
		}
	}
}

// TestHistoricECoverageAsserts mirrors every can_retain assert: historic E
// coverage stays tag 2 after exit, and current normal retention still needs
// its normal pair, complete durable obligations and publication.
func TestHistoricECoverageAsserts(t *testing.T) {
	w := newAcceptanceWorld(t)
	ok := w.resolver(t, nil)
	cases := []struct {
		gate RetentionGate
		pass bool
	}{
		{RetentionGate{Mode: RetentionNormal, CurrentPair: true, Obligations: true, Published: true}, true},
		{RetentionGate{Mode: RetentionEmergency, CurrentPair: false, Obligations: true, Published: true}, true},
		{RetentionGate{Mode: RetentionNormal, CurrentPair: false, Obligations: true, Published: true}, false},
		{RetentionGate{Mode: RetentionNormal, CurrentPair: true, Obligations: false, Published: true}, false},
		{RetentionGate{Mode: RetentionNormal, CurrentPair: true, Obligations: true, Published: false}, false},
		{RetentionGate{Mode: 3, CurrentPair: true, Obligations: true, Published: true}, false},
	}
	for i, c := range cases {
		err := CheckRetentionGate(c.gate, w.emergency, ok, w.identity, Minor20)
		if (err == nil) != c.pass {
			t.Errorf("case %d (%+v): err %v, want pass=%v", i, c.gate, err, c.pass)
		}
	}
	// The gate never rescues an invalid acceptance.
	bad := w.resolver(t, func(m map[string]ResolvedFrame) { delete(m, refKey(t, w.emergency.Protection)) })
	err := CheckRetentionGate(RetentionGate{Mode: RetentionEmergency, Obligations: true, Published: true}, w.emergency, bad, w.identity, Minor20)
	if !errors.Is(err, ErrAcceptance) {
		t.Fatalf("missing proof: %v", err)
	}
}

// TestIdentityOfCheckpoint binds the fixture checkpoint's volume entry.
func TestIdentityOfCheckpoint(t *testing.T) {
	c := ckCheckpoint(nil)
	id, err := IdentityOf(c, ckCheckpointRef(), fill(0x11))
	if err != nil || id.Committed != ckEPos(5) || id.Checkpoint != fill(0xc1) {
		t.Fatalf("identity %+v: %v", id, err)
	}
	if _, err := IdentityOf(c, ckCheckpointRef(), fill(0x12)); err == nil {
		t.Fatal("identity of a volume outside the closure")
	}
}
