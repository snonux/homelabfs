package daemoncli

import (
	"context"
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// r9Start runs a new lifetime of the stopped daemon m under the old authority.
func (s *catchUpCluster) r9Start(m int, opts serveOptions) {
	ctx, cancel := context.WithCancel(s.t.Context())
	s.cancels[m] = cancel
	loaded, err := loadConfig(ctx, filepath.Join(filepath.Dir(s.configs[m].ControlDir), "config.json"))
	if err != nil {
		s.t.Fatal(err)
	}
	s.logs[m] = &syncBuffer{}
	serve, err := startReplicationServe(ctx, loaded, slog.New(slog.NewJSONHandler(s.logs[m], nil)), opts)
	if err != nil {
		s.t.Fatal(err)
	}
	s.serves[m], s.done[m] = serve, make(chan error, 1)
	done := s.done[m]
	go func() { done <- serve.run(ctx) }()
}

// One daemon restarts between two acknowledged writes. What do the other nodes
// and the new lifetime answer, and does a read ever miss the first write?
func TestR9d5Restart(t *testing.T) {
	for m, name := range []string{"A", "B", "C"} {
		t.Run(name, func(t *testing.T) {
			if m == 0 {
				t.Skip("an A that published closes with Busy and keeps its lock in this process")
			}
			s := newClientCluster(t)
			s.run(retentionServeOptions)
			file := s.must(2, createCommand(s.root(2), "file")).Attr.Object
			s.must(2, fsapi.Command{Operation: fsapi.Write, Object: file, Data: []byte("first")})
			s.stopOne(m)
			s.r9Start(m, retentionServeOptions)
			time.Sleep(3 * time.Second)
			for _, node := range []int{1, 2} {
				r, err := s.call(node, clientRoot, fsapi.Command{Operation: fsapi.Read, Object: file, Size: 10})
				if err == nil && string(r.Data) != "first" {
					t.Errorf("daemon %d read %q", node, r.Data)
				}
				t.Logf("%s restarted; daemon %d reads %q, %v; writes: %s", name, node, r.Data, err, s.r9Write(node, file, 5*time.Second))
			}
		})
	}
}
