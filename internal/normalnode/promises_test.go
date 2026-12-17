package normalnode

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// noGrant answers every grant read with "no grant": a fresh volume.
type noGrant struct{ reads int }

func (g *noGrant) GetGrant(context.Context, fsapi.UUID) (coord.Allocation, error) {
	g.reads++
	return coord.Allocation{}, coord.ErrNotFound
}

func promiseStart(t *testing.T, o *PromiseOptions) (*Node, Config, error) {
	t.Helper()
	cfg, _ := setup(t)
	cfg.Replication = ReplicationConfig{Enabled: true, AuthorityFile: writeAuthority(t, cfg, id(1), 0o600), Promises: o}
	n, err := Start(context.Background(), cfg)
	if err == nil {
		t.Cleanup(func() { _ = n.Close() })
	}
	return n, cfg, err
}

func permitted(n *Node) bool {
	id := n.lifetime.Identity()
	return n.Replication().Authorizer().Permitted(record.Launch{Node: id.Node, Incarnation: id.Incarnation}) != 0
}

// With the floor and a completed startup floor (no grant yet: a fresh
// volume), the authority is installed through the floor.
func TestPromiseFloorInstallsAfterStartup(t *testing.T) {
	grants := &noGrant{}
	n, _, err := promiseStart(t, &PromiseOptions{Generation: id(11), Grants: grants})
	if err != nil {
		t.Fatal(err)
	}
	if n.Promises() == nil || grants.reads != 1 || !permitted(n) {
		t.Fatalf("floor %v, %d grant reads, permitted %v", n.Promises(), grants.reads, permitted(n))
	}
	if err := n.Replication().Authorizer().SetPromiseFloor(n.Promises()); err == nil {
		t.Fatal("the store is not the Authorizer's promise floor")
	}
}

// Without coordination (WAITING) or for another recovery generation the
// startup floor never completes: nothing is installed, Start still runs
// (unready, fail closed) and InstallAuthority reports why.
func TestPromiseFloorRefusesInstallUntilReady(t *testing.T) {
	for name, o := range map[string]*PromiseOptions{
		"no coordination": {Generation: id(11)}, "another generation": {Generation: id(99), Grants: &noGrant{}},
	} {
		n, _, err := promiseStart(t, o)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if n.Replication().Installed() || permitted(n) {
			t.Fatalf("%s: authority installed past an incomplete floor", name)
		}
		if ok, err := n.InstallAuthority(); ok || !errors.Is(err, ErrPromiseStartup) {
			t.Fatalf("%s: InstallAuthority = %v %v", name, ok, err)
		}
	}
	cfg, _ := setup(t)
	cfg.Replication = ReplicationConfig{Promises: &PromiseOptions{Generation: id(11)}}
	if _, err := Start(context.Background(), cfg); err == nil {
		t.Fatal("promises without the all-origin wiring started")
	}
}

// Without the option no store is opened: no promise-v1 tree appears even
// after an install.
func TestNoPromiseFloorByDefault(t *testing.T) {
	n, cfg, err := promiseStart(t, nil)
	if err != nil {
		t.Fatal(err)
	}
	if n.Promises() != nil || !permitted(n) {
		t.Fatal("default start bound a promise floor")
	}
	if _, err := os.Lstat(filepath.Join(cfg.ControlDir, "promise-v1")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("promise state without the option: %v", err)
	}
}
