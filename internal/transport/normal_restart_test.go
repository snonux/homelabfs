package transport

import "testing"

func TestRestartDescriptorIsolated(t *testing.T) {
	c := NormalCapability{3, 3, 3, 3, RestartFeatures}
	if c.Features != 34 || !c.controls() || c.takeover() || c.order() || c.transactions() {
		t.Fatal(c)
	}
	for bit := range 64 {
		changed := c
		changed.Features ^= 1 << bit
		if _, err := EncodeNormalCapability(changed); err == nil {
			t.Fatalf("restart with bit %d changed", bit)
		}
	}
	f := Frame{Class: Control, Session: uid(1), Correlation: uid(1), Binding: uid(2), Body: make([]byte, 32)}
	for k := OpenStream; k <= NormalControl; k++ {
		f.Kind = k
		ok := k == Status || k == StatusReply
		if err := validateNormalMessage(f, c); (err == nil) != ok {
			t.Fatalf("restart kind %v: %v", k, err)
		}
		if !ok {
			continue
		}
		for _, features := range []uint64{1, 3, 7, 15, 18} {
			if validateNormalMessage(f, NormalCapability{3, 3, 3, 3, features}) == nil {
				t.Fatalf("restart control accepted with features %d", features)
			}
		}
		f.Class = Live
		if validateNormalMessage(f, c) == nil {
			t.Fatal("restart traffic on live socket")
		}
		f.Class = Control
	}
}
