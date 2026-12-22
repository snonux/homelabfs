package segment

import (
	"context"
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/vfs"
)

// A reopen in place keeps the tail and stays appendable; a changed tail or a
// layout that does not verify poisons the source.
func TestOriginSourceReopen(t *testing.T) {
	ctx := context.Background()
	open := func(t *testing.T) (*OriginSource, Backend) {
		sim, err := vfs.NewSimulator(vfs.Config{DataLoss: vfs.Lose})
		if err != nil {
			t.Fatal(err)
		}
		stream := originFixture().Stream
		mkdirOrigin(t, sim, stream)
		s, err := OpenRollingOriginSource(ctx, sim, stream, OriginLimits{Instance: Limits{Segments: 3, Bytes: 64 << 10}, Instances: 4})
		if err != nil {
			t.Fatal(err)
		}
		appendOrigin(t, s, 1, 5)
		return s, sim
	}
	t.Run("unchanged", func(t *testing.T) {
		s, _ := open(t)
		before := s.Instances()
		if err := s.Reopen(ctx); err != nil {
			t.Fatal(err)
		}
		if after := s.Instances(); len(after) != len(before) || after[len(after)-1] != before[len(before)-1] {
			t.Fatalf("instances %v, want %v", after, before)
		}
		appendOrigin(t, s, 6, 9)
		if err := s.Reopen(ctx); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("tail lost", func(t *testing.T) {
		s, backend := open(t)
		if err := backend.Unlink(ctx, OriginDirectory(s.stream)+"/"+originName(5)); err != nil {
			t.Fatal(err)
		}
		requirePoisoned(t, s, ErrCorrupt)
	})
	t.Run("unanchored gap", func(t *testing.T) {
		s, backend := open(t)
		if err := backend.Unlink(ctx, OriginDirectory(s.stream)+"/"+originName(1)); err != nil {
			t.Fatal(err)
		}
		requirePoisoned(t, s, ErrCorrupt)
	})
}

func requirePoisoned(t *testing.T, s *OriginSource, want error) {
	t.Helper()
	if err := s.Reopen(context.Background()); !errors.Is(err, want) {
		t.Fatalf("reopen: %v", err)
	}
	if err := s.Reopen(context.Background()); !errors.Is(err, want) {
		t.Fatalf("second reopen healed the source: %v", err)
	}
	if s.err == nil {
		t.Fatal("source still takes appends")
	}
}
