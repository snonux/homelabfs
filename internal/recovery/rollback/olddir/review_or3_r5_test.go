package olddir

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/promise"
	"git.buetow.org/homelabfs/internal/recovery/rollback"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Two old directories of one node. The order to retire the first is given to the second.
func TestRvARetirementAtTheOtherDirectory(t *testing.T) {
	first, second := small(t), small(t)
	a, b := order(t, first, 40), order(t, second, 40)
	if a.Statement == b.Statement {
		t.Fatal("the same directory")
	}
	for d, o := range map[*Dir]rollback.Order{&first: a, &second: b} {
		if _, err := do(t, *d, o, nil); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := do(t, second, a, nil); err == nil {
		t.Error("a shut took the other directory")
	}
	a.Step, b.Step = rollback.StepRetire, rollback.StepRetire
	x, err := do(t, second, a, nil)
	if err != nil {
		t.Logf("refused: %v", err)
		return
	}
	if _, err := do(t, second, b, nil); err != nil {
		t.Fatal(err)
	}
	root, err := vfs.NewOS(t.Context(), first.Control)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = root.Close() }()
	old, _, _ := authority(t, 3)
	s, err := promise.Open(t.Context(), root, promise.Config{Cluster: old.Cluster, Generation: old.RecoveryGeneration})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Closed(old); !errors.Is(err, promise.ErrRetired) {
		t.Errorf("both orders are answered (%+v), and the first directory is not retired: %v", x, err)
	}
}

// The authority lies outside of the control directory, and the configuration names another place, or that dataset is not mounted.
func TestRvNoAuthorityWhereTheConfigurationSays(t *testing.T) {
	d := small(t)
	away := t.TempDir()
	if err := os.Rename(d.Authority, filepath.Join(away, "authority")); err != nil {
		t.Fatal(err)
	}
	d.Authority = filepath.Join(away, "authority")
	if s, err := state(t, d); err != nil || len(s.Authorities) != 1 {
		t.Fatalf("%+v, %v", s, err)
	}
	d.Authority = filepath.Join(t.TempDir(), "authority")
	if s, err := state(t, d); err == nil {
		t.Errorf("a statement with %d authorities, and nothing said: digest %x", len(s.Authorities), first(s.Digest()))
	}
}

func first(h record.Hash, _ error) record.Hash { return h }
