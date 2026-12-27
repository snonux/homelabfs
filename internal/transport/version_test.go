package transport

import (
	"encoding/binary"
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/compat"
)

func TestVersionGateSession(t *testing.T) {
	for _, features := range []uint64{0, 3, 7, 15, 67} {
		x, y := config(t, 2), config(t, 3)
		want := compat.Descriptor{Family: compat.FamilyLegacy, Major: 1}
		if features != 0 {
			x, y = normalConfig(t, 2, features), normalConfig(t, 3, features)
			want = compat.Descriptor{Family: compat.FamilyNormal, Major: 3, Features: features}
		}
		x.VersionGate, y.VersionGate = true, true
		a, b := endpoint(t, x), endpoint(t, y)
		c, d := connect(t, a, b, Control)
		id := c.Info().Session
		if got, ok := a.versions.Bound(y.Identity, id); !ok || got != want {
			t.Fatalf("dial binding %+v, %v", got, ok)
		}
		if got, ok := b.versions.Bound(x.Identity, id); !ok || got != want || d.Info().Session != id {
			t.Fatalf("accept binding %+v, %v", got, ok)
		}
		if err := a.NegotiateNormal(c, []byte{1}); !errors.Is(err, compat.ErrRebind) {
			t.Fatalf("changed binding: %v", err)
		}
		data, _ := connect(t, a, b, Live)
		if data.Info().Session != id {
			t.Fatal("different data session")
		}
		a.Revoke(y.Identity.Node)
		if err := b.InstallRegistry(registry(t, 2)); err != nil {
			t.Fatal(err)
		}
		if _, ok := a.versions.Bound(y.Identity, id); ok {
			t.Fatal("binding survived revocation")
		}
		if _, ok := b.versions.Bound(x.Identity, id); ok {
			t.Fatal("binding survived registry replacement")
		}
	}
}

func TestVersionGateDisjoint(t *testing.T) {
	for _, peer := range []Config{config(t, 2), normalConfig(t, 2, 7), normalConfig(t, 2, 67)} {
		refused := make(chan compat.Refusal, 1)
		cfg := normalConfig(t, 3, 3)
		cfg.VersionGate = true
		cfg.VersionRefused = func(r compat.Refusal) { refused <- r }
		a, b := endpoint(t, peer), endpoint(t, cfg)
		addr, err := b.Address()
		if err != nil {
			t.Fatal(err)
		}
		if _, err = a.Dial(t.Context(), uid(3), addr, Control); err == nil {
			t.Fatal("incompatible session admitted")
		}
		select {
		case r := <-refused:
			if r.Outcome() != compat.OutcomeUnsupportedVersion || peer.Normal && r.Reason != compat.FeatureMismatch || !peer.Normal && r.Reason != compat.Disjoint {
				t.Fatalf("refusal %v", &r)
			}
		default:
			t.Fatal("acceptor did not classify version")
		}
	}
}

func TestVersionGateFields(t *testing.T) {
	cfg := normalConfig(t, 2, 3)
	body, err := encodeHello(greeting{1, cfg.Limits, uid(1)}, &runtimeCapability)
	if err != nil {
		t.Fatal(err)
	}
	wire, err := EncodeNormalFrame(Frame{Kind: Hello, Class: Control, Connection: uid(4), Source: uid(2), SourceIncarnation: uid(12), Destination: uid(3), Correlation: uid(5), Body: body}, MaxMessage, runtimeCapability)
	if err != nil {
		t.Fatal(err)
	}
	d := compat.Descriptor{Family: compat.FamilyNormal, Major: 3, Features: 3}
	if err := matchGreeting(d, wire); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		offset int
		value  uint16
		reason compat.Reason
	}{
		{8, 259, compat.Disjoint}, {8, 2, compat.Disjoint}, {10, 1, compat.NewerMinor},
		{HeaderSize, 2, compat.UnknownMajor}, {HeaderSize + 2, 1, compat.NewerMinor},
		{HeaderSize + helloSize + 8, 4, compat.Malformed}, {len(wire) - 2, 19, compat.UnknownFeature},
	} {
		b := append([]byte(nil), wire...)
		binary.BigEndian.PutUint16(b[tc.offset:], tc.value)
		var r *compat.Refusal
		if err := matchGreeting(d, b); !errors.As(err, &r) || r.Reason != tc.reason {
			t.Fatalf("%+v: %v", tc, err)
		}
	}
}
