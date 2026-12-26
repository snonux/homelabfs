package daemoncli

import (
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/admin"
)

// These are valid ordinary daemon configurations. The ordered start must
// reject them before creating a journal, launch, socket or formation file.
func TestReview9d5OrderedScopeBeforeOpen(t *testing.T) {
	for _, tc := range []struct {
		name                      string
		transition, loss, restart bool
	}{
		{"transition at formation", true, false, false},
		{"accept loss on restart", false, true, true},
		{"both at formation", true, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := newServeCluster(t).configs[0]
			reviewFirstConfig(&c)
			c.AllOriginTransition, c.AllOriginAcceptLoss = tc.transition, tc.loss
			writeAllOrigin(t, configName(c), c)
			loaded, err := loadConfig(t.Context(), configName(c))
			if err != nil {
				t.Fatal(err)
			}
			plain := defaultServeOptions
			plain.restart = tc.restart
			if err := plain.checkStart(loaded); err != nil || plain.orderLaunches {
				t.Fatalf("ordinary mode changed: ordered %t, %v", plain.orderLaunches, err)
			}
			opts := reviewFirstOptions(t)
			opts.restart = tc.restart
			if opts.restart {
				opts.formationDir = ""
			}
			srv, err := startReplicationServe(t.Context(), loaded, slog.New(slog.NewTextHandler(io.Discard, nil)), opts)
			if srv != nil {
				closeSolo(t, srv)
			}
			if srv != nil || err == nil || !strings.Contains(err.Error(), "plain replica-only") {
				t.Fatalf("expected ordered scope refusal: %v", err)
			}
			files, err := os.ReadDir(c.ControlDir)
			if err != nil || len(files) != 1 || files[0].Name() != "node.json" || opts.formationDir != "" && !emptyDir(opts.formationDir) {
				t.Fatalf("refusal changed startup directories: %v, %v", files, err)
			}
		})
	}
}

func TestReview9d5OrderedScopeAdminStatus(t *testing.T) {
	for _, ordered := range []bool{false, true} {
		s := newServeCluster(t)
		opts := defaultServeOptions
		if ordered {
			opts.restartPort = freePort(t)
			opts.replicaBoot = func() string { return "00000000000000000000000000000007" }
		}
		srv := startSolo(t, s, 0, opts, func(c *Config) {
			restartKeys(c)
			c.AllOriginTransition, c.AllOriginAcceptLoss = !ordered, !ordered
		})
		if srv.opts.orderLaunches != ordered || (srv.recoveryEndpoint != nil) != ordered || srv.admin == nil {
			t.Fatalf("wrong listener, order recording or admin service for ordered=%t", ordered)
		}
		c := s.configs[0]
		socket := filepath.Join(c.ControlDir, serveAdminSocket)
		reply, err := admin.Call(t.Context(), socket, admin.Request{Version: 1, Operation: "status"})
		if err != nil || reply.Status == nil || reply.Status.NodeID != c.NodeID || len(reply.Status.Volumes) != 0 ||
			reply.Readiness != nil || reply.Transitions != nil || reply.Loss != nil {
			t.Fatalf("status ordered=%t: %+v %v", ordered, reply, err)
		}
		closeSolo(t, srv)
	}
}
