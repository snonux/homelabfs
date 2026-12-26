package daemoncli

import (
	"fmt"
	"io"
	"log/slog"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/recovery"
)

func TestOrderedRestartLocalFacts(t *testing.T) {
	s := newServeCluster(t)
	c := s.configs[0]
	restartKeys(&c)
	writeAllOrigin(t, configName(c), c)
	loaded, err := loadConfig(t.Context(), configName(c))
	if err != nil {
		t.Fatal(err)
	}
	start := func(value byte) *replicationServe {
		opts := defaultServeOptions
		opts.restart, opts.orderLaunches = true, true
		opts.replicaBoot = func() string { return fmt.Sprintf("%032x", value) }
		srv, err := startReplicationServe(t.Context(), loaded, slog.New(slog.NewJSONHandler(io.Discard, nil)), opts)
		if err != nil {
			t.Fatal(err)
		}
		return srv
	}
	closeSolo(t, start(7))
	a := installPlainOrigin(t, s)
	for _, v := range []byte{7, 8} {
		srv := start(v)
		cfg := srv.restartConfig()
		got, ok, err := cfg.Excluder.Local(t.Context())
		want := recovery.LocalFacts{}
		if v == 8 {
			want = recovery.LocalFacts{Boot: record.UUID{15: v}, LocalCache: segment.CacheBootChanged, Clients: segment.ClientsNone}
		}
		if err != nil || ok != (v == 8) || got != want {
			t.Errorf("boot %d got %+v %v %v", v, got, ok, err)
		}
		if st, known := srv.node.Readiness().Status(a.Closure); !known || st.Hold != recovery.Waiting || st.Reason != recovery.ReasonExclusion || st.Phase != recovery.Excluding || st.RecoveryReady {
			t.Errorf("peer revocation missing: %+v", st)
		}
		closeSolo(t, srv)
	}
}

func TestOrderedBootRefusals(t *testing.T) {
	s := &replicationServe{}
	r := normalnode.ReplicationConfig{Enabled: true, Readiness: &normalnode.ReadinessOptions{}}
	s.opts.replicaBoot = func() string { t.Fatal("boot queried"); return "" }
	if s.orderedBoot(r).Valid() {
		t.Fatal("default boot")
	}
	s.opts.orderLaunches = true
	r.Client = &normalnode.ClientOptions{}
	if s.orderedBoot(r).Valid() {
		t.Fatal("client path")
	}
	r.Client = nil
	for _, txt := range []string{"", "001122", "123456789012345678901234567890123", "00000000000000000000000000000000", "0123456789012345678901234567890z"} {
		s.opts.replicaBoot = func() string { return txt }
		if s.orderedBoot(r).Valid() {
			t.Errorf("boot %q", txt)
		}
	}
}
