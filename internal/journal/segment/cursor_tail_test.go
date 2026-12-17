package segment

import (
	"context"
	"errors"
	"fmt"
	"os"
	"testing"

	"git.buetow.org/homelabfs/internal/vfs"
)

// TestCursorExtendEqualsFullVerification (task f55): after one complete
// Refresh, Extend alone, across rotations (SEAL, rename, successor OPEN),
// visits exactly the frames a complete reader sees, and never rehashes the
// verified prefix.
func TestCursorExtendEqualsFullVerification(t *testing.T) {
	for _, kind := range []uint8{1, 2} {
		t.Run(fmt.Sprint(kind), func(t *testing.T) {
			ctx := context.Background()
			s := testStream(kind)
			sim := simulator(t, vfs.Config{}, s)
			w := mustWriter(t, sim, s, testOptions(s))
			mustAppend(t, w, s)
			c, log := NewCursor(sim, s, RecoveryOptions{}), &cursorLog{}
			if err := log.refresh(ctx, c); err != nil {
				t.Fatal(err)
			}
			visit := func(e Entry) error { log.entries = append(log.entries, e); return nil }
			for i := range 40 {
				mustAppend(t, w, s)
				if i%13 == 12 {
					if err := w.Seal(ctx); err != nil {
						t.Fatal(err)
					}
				}
				if err := c.Extend(ctx, visit); err != nil {
					t.Fatalf("append %d: %v", i, err)
				}
				requireSameAsReader(t, sim, s, log.entries)
			}
			if r, err := Recover(ctx, sim, s, RecoveryOptions{}); err != nil || len(r.Segments) < 3 {
				t.Fatalf("test did not cover rotations: %v", err)
			}
			for i := range c.VerifiedSegments() {
				v, ok := c.Verified(i)
				if !ok {
					t.Fatal("verified segment missing")
				}
				if err := CheckVerified(ctx, sim, v, 100, func(context.Context) error { return nil }); err != nil {
					t.Fatalf("segment %d: %v", i, err)
				}
			}
		})
	}
}

// TestCursorExtendRefusesChangedTail: a shrunk or replaced tail segment and
// an unverified cursor are refused, and the cursor stays invalid until a
// complete Refresh. CheckVerified finds a changed verified byte.
func TestCursorExtendRefusesChangedTail(t *testing.T) {
	ctx := context.Background()
	s := testStream(1)
	sim := simulator(t, vfs.Config{}, s)
	w := mustWriter(t, sim, s, testOptions(s))
	mustAppend(t, w, s)
	mustAppend(t, w, s)
	c, log := NewCursor(sim, s, RecoveryOptions{}), &cursorLog{}
	if err := NewCursor(sim, s, RecoveryOptions{}).Extend(ctx, nil); !errors.Is(err, ErrTailChanged) {
		t.Fatalf("unverified cursor extended: %v", err)
	}
	if err := log.refresh(ctx, c); err != nil {
		t.Fatal(err)
	}
	v, _ := c.Verified(c.VerifiedSegments() - 1)
	f, err := sim.Open(ctx, v.Name, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err = f.Truncate(ctx, v.Size-1); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()
	if err := c.Extend(ctx, func(Entry) error { return nil }); !errors.Is(err, ErrTailChanged) || c.Valid() {
		t.Fatalf("shrunk tail: %v, valid %v", err, c.Valid())
	}
	if err := c.Extend(ctx, func(Entry) error { return nil }); !errors.Is(err, ErrTailChanged) {
		t.Fatal("invalid cursor extended")
	}
	if err := CheckVerified(ctx, sim, v, 64, func(context.Context) error { return nil }); !errors.Is(err, ErrPrefixChanged) {
		t.Fatalf("background check missed a truncation: %v", err)
	}
}
