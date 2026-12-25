package compat

import (
	"bytes"
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/fsapi"
)

var (
	legacy   = Descriptor{FamilyLegacy, 1, 0, 0}
	normalR  = Descriptor{FamilyNormal, 3, 0, 1}
	normalRT = Descriptor{FamilyNormal, 3, 0, 3}
	normalTX = Descriptor{FamilyNormal, 3, 0, 7}
	normalOR = Descriptor{FamilyNormal, 3, 0, 15}
	e20      = Descriptor{FamilyEmergency, 2, 0, 1}
	e21      = Descriptor{FamilyEmergency, 2, 1, 3}
)

func TestIntersectTable(t *testing.T) {
	cases := []struct {
		name        string
		local, peer Descriptor
		reason      Reason
	}{
		{"equal legacy", legacy, legacy, 0},
		{"equal normal records", normalR, normalR, 0},
		{"equal normal runtime", normalRT, normalRT, 0},
		{"equal e2.0", e20, e20, 0},
		{"equal e2.1", e21, e21, 0},
		{"disjoint normal vs e2", normalRT, e21, Disjoint},
		{"disjoint legacy vs normal", legacy, normalRT, Disjoint},
		{"disjoint e2 vs legacy", e20, legacy, Disjoint},
		{"feature mismatch normal 3 vs 1", normalRT, normalR, FeatureMismatch},
		{"feature mismatch normal 1 vs 3", normalR, normalRT, FeatureMismatch},
		{"equal normal transactions", normalTX, normalTX, 0},
		{"feature mismatch normal 7 vs 3", normalTX, normalRT, FeatureMismatch},
		{"feature mismatch normal 3 vs 7", normalRT, normalTX, FeatureMismatch},
		{"equal normal order", normalOR, normalOR, 0},
		{"feature mismatch normal 15 vs 7", normalOR, normalTX, FeatureMismatch},
		{"feature mismatch normal 3 vs 15", normalRT, normalOR, FeatureMismatch},
		{"e2.1 with features 1", e21, Descriptor{FamilyEmergency, 2, 1, 1}, FeatureMismatch},
		{"downgrade e2.1 to e2.0", e21, e20, Downgrade},
		{"newer minor e2.0 vs e2.1", e20, e21, NewerMinor},
		{"newer legacy minor", legacy, Descriptor{FamilyLegacy, 1, 1, 0}, NewerMinor},
		{"unknown major normal 4", normalRT, Descriptor{FamilyNormal, 4, 0, 3}, UnknownMajor},
		{"unknown major e2 9", e20, Descriptor{FamilyEmergency, 9, 0, 1}, UnknownMajor},
		{"unknown major legacy 2", legacy, Descriptor{FamilyLegacy, 2, 0, 0}, UnknownMajor},
		{"unknown feature bit e2", e21, Descriptor{FamilyEmergency, 2, 1, 7}, UnknownFeature},
		{"unknown feature bit normal", normalRT, Descriptor{FamilyNormal, 3, 0, 1 << 63}, UnknownFeature},
		{"legacy carries features", legacy, Descriptor{FamilyLegacy, 1, 0, 1}, UnknownFeature},
		{"unknown family", e20, Descriptor{9, 2, 0, 1}, Disjoint},
	}
	for _, c := range cases {
		got, err := Intersect(c.local, c.peer)
		if c.reason == 0 {
			if err != nil || got != c.local {
				t.Fatalf("%s: %+v, %v", c.name, got, err)
			}
			continue
		}
		var r *Refusal
		if !errors.As(err, &r) || r.Reason != c.reason || r.Outcome() != OutcomeUnsupportedVersion {
			t.Fatalf("%s: %v (%T)", c.name, err, err)
		}
		if r.Peer != c.peer || r.Local != c.local || got != (Descriptor{}) {
			t.Fatalf("%s: refusal lost its descriptors: %+v %+v", c.name, r, got)
		}
	}
}

func TestIntersectRefusesUnsupportedLocal(t *testing.T) {
	for _, d := range []Descriptor{{}, {FamilyNormal, 3, 0, 2}, {FamilyEmergency, 2, 0, 3}, {FamilyEmergency, 2, 2, 3}, {FamilyLegacy, 1, 0, 1}} {
		if _, err := Intersect(d, d); err == nil || errors.As(err, new(*Refusal)) {
			t.Fatalf("unsupported local %+v: %v", d, err)
		}
	}
}

func TestDescriptorBytes(t *testing.T) {
	want := map[Descriptor]string{
		legacy:   "\x00\x01\x00\x00",
		normalR:  "HFSNCAP\x00\x00\x03\x00\x03\x00\x03\x00\x03\x00\x00\x00\x00\x00\x00\x00\x01",
		normalRT: "HFSNCAP\x00\x00\x03\x00\x03\x00\x03\x00\x03\x00\x00\x00\x00\x00\x00\x00\x03",
		normalTX: "HFSNCAP\x00\x00\x03\x00\x03\x00\x03\x00\x03\x00\x00\x00\x00\x00\x00\x00\x07",
		normalOR: "HFSNCAP\x00\x00\x03\x00\x03\x00\x03\x00\x03\x00\x00\x00\x00\x00\x00\x00\x0f",
		e20:      "HFSWIRE2\x00\x02\x00\x00\x00\x00\x00\x00\x00\x00\x00\x01",
		e21:      "HFSWIRE2\x00\x02\x00\x01\x00\x00\x00\x00\x00\x00\x00\x03",
	}
	for d, s := range want {
		b, err := Encode(d)
		if err != nil || string(b) != s {
			t.Fatalf("encode %+v = %q, %v", d, b, err)
		}
		got, err := Parse(d.Family, b)
		if err != nil || got != d {
			t.Fatalf("parse %+v = %+v, %v", d, got, err)
		}
	}
	// An unsupported but well-formed peer descriptor still parses so the
	// refusal can name the found version.
	got, err := Parse(FamilyEmergency, []byte("HFSWIRE2\x00\x09\x00\x00\x00\x00\x00\x00\x00\x00\x00\x01"))
	if err != nil || got != (Descriptor{FamilyEmergency, 9, 0, 1}) {
		t.Fatalf("parse unknown major = %+v, %v", got, err)
	}
}

func TestParseMalformed(t *testing.T) {
	cases := []struct {
		f Family
		b string
	}{
		{FamilyLegacy, "\x00\x01\x00"},
		{FamilyNormal, "HFSNCAP\x00\x00\x03"},
		{FamilyNormal, "HFSNCAQ\x00\x00\x03\x00\x03\x00\x03\x00\x03\x00\x00\x00\x00\x00\x00\x00\x03"},
		{FamilyNormal, "HFSNCAP\x00\x00\x03\x00\x03\x00\x02\x00\x03\x00\x00\x00\x00\x00\x00\x00\x03"},
		{FamilyEmergency, "HFSWIRE2\x00\x02\x00\x00\x00\x00\x00\x00\x00\x00\x00\x01\x00"},
		{FamilyEmergency, "HFSNCAP\x00\x00\x03\x00\x03\x00\x03\x00\x03\x00\x00\x00\x00\x00\x00\x00\x03"},
		{9, "\x00\x01\x00\x00"},
	}
	for _, c := range cases {
		_, err := Parse(c.f, []byte(c.b))
		var r *Refusal
		if !errors.As(err, &r) || r.Reason != Malformed || r.Outcome() != OutcomeCorrupt {
			t.Fatalf("parse %d %q: %v", c.f, c.b, err)
		}
	}
}

func id(n byte) fsapi.UUID { var u fsapi.UUID; u[15] = n; return u }

func peer(inc byte) cluster.Identity {
	return cluster.Identity{Cluster: id(1), Node: id(3), Incarnation: id(inc)}
}

func TestBinderBindsOneSession(t *testing.T) {
	b, err := NewBinder(normalRT)
	if err != nil {
		t.Fatal(err)
	}
	advert, _ := b.Advertise()
	want, _ := Encode(normalRT)
	if !bytes.Equal(advert, want) {
		t.Fatalf("advertise %x", advert)
	}
	advert[0] = 'X' // callers cannot alter the binder's copy
	if again, _ := b.Advertise(); !bytes.Equal(again, want) {
		t.Fatal("advertisement aliased")
	}
	if err := b.Negotiate(peer(13), id(40), want); err != nil {
		t.Fatal(err)
	}
	if d, ok := b.Bound(peer(13), id(40)); !ok || d != normalRT {
		t.Fatalf("bound = %+v %v", d, ok)
	}
	// Identical renegotiation on the same session is idempotent.
	if err := b.Negotiate(peer(13), id(40), want); err != nil {
		t.Fatal(err)
	}
	// Another descriptor is refused by Intersect before binding (a Binder
	// admits only its canonical local bytes); another peer on a bound
	// session is ErrRebind (no in-place change).
	other, _ := Encode(normalR)
	if err := b.Negotiate(peer(13), id(40), other); !errors.As(err, new(*Refusal)) {
		t.Fatalf("rebind with other descriptor: %v", err)
	}
	if err := b.Negotiate(cluster.Identity{Cluster: id(1), Node: id(4), Incarnation: id(14)}, id(40), want); !errors.Is(err, ErrRebind) {
		t.Fatalf("rebind with other peer: %v", err)
	}
	if d, ok := b.Bound(peer(13), id(40)); !ok || d != normalRT {
		t.Fatal("refused rebind changed the binding")
	}
	// The binding is exact: another session or incarnation sees nothing.
	if _, ok := b.Bound(peer(13), id(41)); ok {
		t.Fatal("binding leaked to another session")
	}
	if _, ok := b.Bound(peer(14), id(40)); ok {
		t.Fatal("binding leaked to another incarnation")
	}
	b.Forget(id(40))
	if _, ok := b.Bound(peer(13), id(40)); ok {
		t.Fatal("forgotten session still bound")
	}
}

func TestBinderRefusalBindsNothing(t *testing.T) {
	b, _ := NewBinder(e21)
	down, _ := Encode(e20)
	err := b.Negotiate(peer(13), id(40), down)
	var r *Refusal
	if !errors.As(err, &r) || r.Reason != Downgrade {
		t.Fatalf("downgrade: %v", err)
	}
	if _, ok := b.Bound(peer(13), id(40)); ok {
		t.Fatal("refused negotiation bound a session")
	}
	if err := b.Negotiate(peer(13), id(40), []byte("short")); !errors.As(err, &r) || r.Reason != Malformed {
		t.Fatalf("malformed: %v", err)
	}
	good, _ := Encode(e21)
	for _, p := range []cluster.Identity{{}, {Cluster: id(1), Node: id(3)}, {Node: id(3), Incarnation: id(13)}} {
		if err := b.Negotiate(p, id(40), good); err == nil {
			t.Fatalf("incomplete peer %+v negotiated", p)
		}
	}
	if err := b.Negotiate(peer(13), fsapi.UUID{}, good); err == nil {
		t.Fatal("zero session negotiated")
	}
}

func TestBinderNewIncarnationInheritsNothing(t *testing.T) {
	b, _ := NewBinder(normalRT)
	d, _ := Encode(normalRT)
	if err := b.Negotiate(peer(13), id(40), d); err != nil {
		t.Fatal(err)
	}
	if err := b.Negotiate(peer(13), id(41), d); err != nil {
		t.Fatal(err)
	}
	if err := b.Negotiate(peer(23), id(50), d); err != nil {
		t.Fatal(err)
	}
	for _, s := range []fsapi.UUID{id(40), id(41)} {
		if _, ok := b.Bound(peer(13), s); ok {
			t.Fatalf("old incarnation session %x survived a new incarnation", s)
		}
	}
	if _, ok := b.Bound(peer(23), id(50)); !ok {
		t.Fatal("new incarnation not bound")
	}
	// A stale incarnation cannot bind again after a newer one was seen.
	if err := b.Negotiate(peer(13), id(42), d); !errors.Is(err, ErrStaleIncarnation) {
		t.Fatalf("stale incarnation: %v", err)
	}
}

func TestBinderIsBounded(t *testing.T) {
	b, _ := NewBinder(normalRT)
	d, _ := Encode(normalRT)
	for i := 0; i < MaxBindings; i++ {
		var s fsapi.UUID
		s[0], s[1], s[15] = byte(i>>8), byte(i), 1
		if err := b.Negotiate(peer(13), s, d); err != nil {
			t.Fatalf("binding %d: %v", i, err)
		}
	}
	if err := b.Negotiate(peer(13), id(99), d); !errors.Is(err, ErrBindingLimit) {
		t.Fatalf("over limit: %v", err)
	}
}

func TestNewBinderRefusesUnsupported(t *testing.T) {
	if _, err := NewBinder(Descriptor{FamilyNormal, 3, 0, 2}); err == nil {
		t.Fatal("unsupported local descriptor accepted")
	}
}

func FuzzParse(f *testing.F) {
	for _, d := range []Descriptor{legacy, normalR, normalRT, e20, e21} {
		b, _ := Encode(d)
		f.Add(uint8(d.Family), b)
	}
	f.Fuzz(func(t *testing.T, fam uint8, b []byte) {
		d, err := Parse(Family(fam), b)
		if err != nil {
			return
		}
		again, err := Encode(d)
		if err != nil {
			// Well-formed but unsupported: Intersect against a supported
			// local must refuse it, never accept.
			for _, l := range []Descriptor{legacy, normalR, normalRT, e20, e21} {
				if _, err := Intersect(l, d); err == nil {
					t.Fatalf("unsupported %+v accepted by %+v", d, l)
				}
			}
			return
		}
		if !bytes.Equal(again, b) {
			t.Fatalf("round trip %x != %x", again, b)
		}
	})
}
