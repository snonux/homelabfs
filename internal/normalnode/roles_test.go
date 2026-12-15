package normalnode

import (
	"context"
	"errors"
	"sync"
	"testing"

	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/vfs"
)

// roleConfig is a complete role configuration over a real store and disk.
func roleConfig(t *testing.T) RoleConfig {
	t.Helper()
	cfg, _ := setup(t)
	a, _, err := LoadAuthorityFile(writeAuthority(t, cfg, id(1), 0o600))
	if err != nil {
		t.Fatal(err)
	}
	disk, err := vfs.NewSimulator(vfs.Config{})
	if err != nil {
		t.Fatal(err)
	}
	return RoleConfig{Committed: StoreBaseline{Store: roleStore(t, a), Exclusive: new(sync.Mutex), Limits: storeLimits, MaxBytes: 1 << 20}, Trust: allowChecks{},
		Journals: SegmentJournals{Backend: disk}, Journal: id(60), PermissionView: id(61), Budget: viewBudget(t), Limits: simLimits}
}

// The default daemon path is unchanged (docs/Direction.md item 3): with
// all_origin absent nothing is built, and role state is refused unless the
// wiring is enabled, so it can never run on zq3's single-node path.
func TestDefaultStartBuildsNoRoleState(t *testing.T) {
	cfg, _ := setup(t)
	if cfg.Replication.Roles != nil {
		t.Fatal("default configuration carries role state")
	}
	roles := roleConfig(t)
	cfg.Replication.Roles = &roles
	if n, err := Start(context.Background(), cfg); err == nil {
		_ = n.Close()
		t.Fatal("role state started without the wiring enabled")
	}
	next, err := cluster.Start(context.Background(), cfg.ControlDir, id(1), id(2))
	if err != nil {
		t.Fatalf("lifetime not released: %v", err)
	}
	_ = next.Close()
}

// With the wiring on, role state is attached at start as the coverage and
// read source. This node is not the installed sequencer, so it builds no
// closure; it has no origin before a READY session, and nothing inbound is
// handled. Role state excludes test coverage and a separate read source.
func TestEnabledStartAttachesRoleState(t *testing.T) {
	cfg, _ := setup(t)
	roles := roleConfig(t)
	cfg.Replication = ReplicationConfig{Enabled: true, AuthorityFile: writeAuthority(t, cfg, id(1), 0o600), Roles: &roles}
	n, err := Start(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = n.Close() })
	r := n.Replication()
	if r.roles == nil || r.source != r.roles || r.reads != nil {
		t.Fatal("role state not attached as the read source")
	}
	if _, err := r.Origin(); !errors.Is(err, ErrNotReady) {
		t.Fatalf("origin before READY: %v", err)
	}
	if err := r.Data(t.Context(), record.ControlHeader{}, nil); err == nil {
		t.Fatal("DATA handled before READY")
	}
	for name, edit := range map[string]func(*ReplicationConfig){
		"with dependencies": func(c *ReplicationConfig) { c.Dependencies = &fakeDeps{} },
		"with reads":        func(c *ReplicationConfig) { c.Reads = ReadSourceFunc(nil) },
		"incomplete":        func(c *ReplicationConfig) { c.Roles = &RoleConfig{} },
	} {
		start, _ := setup(t)
		start.Replication = cfg.Replication
		edit(&start.Replication)
		if n, err := Start(context.Background(), start); err == nil {
			_ = n.Close()
			t.Fatalf("%s: started", name)
		}
	}
}

// A's closure that cannot be built (no trust delegate, or more than one
// closure volume) fails the install closed: no authority is left anywhere.
func TestFailedClosureBuildInstallsNoAuthority(t *testing.T) {
	w, _ := newRoleWorldWith(t, 2, func(role int, c *RoleConfig) {
		if role == roleA {
			c.Trust = nil
		}
	})
	installPeers(t, w)
	if err := w.nodes[roleA].r.Install(w.authority); err == nil {
		t.Fatal("A installed without a trust delegate")
	}
	w.wantUninstalled(roleA)
	w, _ = newRoleWorld(t, 3)
	w.authority.Volumes = append(w.authority.Volumes, w.authority.Volumes[0])
	w.authority.Volumes[1].Volume = fsapi.UUID{0xff}
	installPeers(t, w)
	if err := w.nodes[roleA].r.Install(w.authority); !errors.Is(err, fsapi.Unsupported) {
		t.Fatalf("two closure volumes: %v", err)
	}
	w.wantUninstalled(roleA)
}

// installPeers installs the world's authority on B and C only.
func installPeers(t *testing.T, w *simWorld) {
	t.Helper()
	for _, i := range []int{roleB, roleC} {
		if err := w.nodes[i].r.Install(w.authority); err != nil {
			t.Fatal(err)
		}
	}
}
