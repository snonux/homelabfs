package transport

import (
	"math/rand"
	"testing"
)

// No body of a restart status panics, and what is accepted splits into bounded parts.
func TestReviewRestartHostileBodies(t *testing.T) {
	r := rand.New(rand.NewSource(1))
	for i := range 300000 {
		n := r.Intn(140)
		b := make([]byte, n)
		for j := range b {
			b[j] = byte(r.Intn(4)) * byte(r.Intn(2)*r.Intn(64)+r.Intn(2))
		}
		if n > 32 {
			b[32] = byte(r.Intn(7))
		}
		for _, k := range []Kind{Status, StatusReply} {
			if !restartBody(Frame{Kind: k, Body: b}) || n <= 33 {
				continue
			}
			switch {
			case b[32] == RestartOpen:
				if p, ok := SplitRestart(b[33:]); !ok || len(p) == 0 || k == StatusReply && len(p) > 2 {
					t.Fatalf("%d: open %x", i, b)
				}
			case b[32] == RestartEnd && k == Status && n > 65:
				if p, ok := SplitRestart(b[65:]); !ok || len(p) > 2 {
					t.Fatalf("%d: end %x", i, b)
				}
			}
		}
	}
}
