package daemoncli

import (
	"io"
	"log/slog"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/recovery"
	"git.buetow.org/homelabfs/internal/vfs"
)

func TestOrderedRestartRefusesOtherServices(t *testing.T) {
	for _, change := range []func(*Config, *serveOptions){
		func(c *Config, _ *serveOptions) { c.AllOriginClientIO = true },
		func(c *Config, _ *serveOptions) { c.AllOriginSnapshotHolder = "holder" },
		func(_ *Config, o *serveOptions) { o.retention = &normalnode.CatchUpRetention{} },
		func(_ *Config, o *serveOptions) { o.assemble = func(Config, *vfs.OS, *normalnode.ReplicationConfig) {} },
	} {
		c := Config{AllOrigin: true, AllOriginCluster: "unused", AllOriginPort: 1, AllOriginReadiness: true}
		o := serveOptions{orderLaunches: true, restart: true}
		change(&c, &o)
		if _, err := startReplicationServe(t.Context(), c, nil, o); err == nil || !strings.Contains(err.Error(), "ordered restart") {
			t.Fatalf("wanted refusal before opening the cluster, got %v", err)
		}
	}
}

func TestRestartAndCatchUpExcludeEachOther(t *testing.T) {
	s := newServeCluster(t)
	c := s.configs[0]
	restartKeys(&c)
	withRetention(&c)
	writeAllOrigin(t, configName(c), c)
	start := func(restart bool, boot string) *replicationServe {
		t.Helper()
		loaded, err := loadConfig(t.Context(), configName(c))
		if err != nil {
			t.Fatal(err)
		}
		o := retentionServeOptions
		o.restart, o.orderLaunches, o.replicaBoot = restart, true, func() string { return strings.ReplaceAll(boot, "-", "") }
		service, err := startReplicationServe(t.Context(), loaded, slog.New(slog.NewTextHandler(io.Discard, nil)), o)
		if err != nil {
			t.Fatal(err)
		}
		return service
	}
	first := start(false, uuidN(70).String())
	if first.catchUp == nil {
		t.Error("ordinary start lost delivery")
	}
	closeSolo(t, first)
	a := installPlainOrigin(t, s)
	second := start(true, uuidN(71).String())
	checkRestartHeld(t, second)
	if st, ok := second.node.Readiness().Status(a.Closure); !ok || st.Phase != recovery.Excluding || st.RecoveryReady {
		t.Errorf("missing exclusion hold: %+v", st)
	}
	closeSolo(t, second)
	third := start(false, uuidN(72).String())
	defer closeSolo(t, third)
	if third.catchUp == nil {
		t.Fatal("later lifetime lost delivery")
	}
	if _, err := third.node.RunRestart(t.Context(), third.restartConfig()); err == nil || !strings.Contains(err.Error(), "catch-up") {
		t.Fatalf("ordered restart with a running receiver: %v", err)
	}
}

func checkRestartHeld(t *testing.T, s *replicationServe) {
	t.Helper()
	if s.catchUp != nil {
		t.Error("receiver started before inspection")
		return
	}
	_, err := s.node.StartCatchUp(normalnode.CatchUpOptions{Dial: s.dialBulk, Report: s.report})
	if err == nil || !strings.Contains(err.Error(), "restart") {
		t.Errorf("late catch-up after incomplete restart: %v", err)
	}
}
