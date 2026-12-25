package daemoncli

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/recovery/participant"
)

// Finding 35 (review of T6 slice 6a), cured: three healthy daemons with all_origin_admin, without
// all_origin_takeover and without any stored answer. The authority is installed while they run,
// beside their own admin sockets, as at every first formation. The quick set runs this always.
func TestFormationBesideTheAdminSocket(t *testing.T) {
	s := newServeCluster(t)
	for m := range s.configs {
		s.setKeys(m, func(c *Config) { c.AllOriginAdmin = true })
	}
	opts := defaultServeOptions
	opts.tick = 20 * time.Millisecond
	s.start(opts)
	for _, c := range s.configs {
		if st, err := os.Lstat(filepath.Join(c.ControlDir, serveAdminSocket)); err != nil || st.Mode().Type() != os.ModeSocket {
			t.Fatalf("no admin socket: %v", err)
		}
		if _, err := os.Lstat(filepath.Join(c.ControlDir, participant.Directory)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("an answer store: %v", err)
		}
	}
	s.install(0, 1)
	s.await("an authority in each daemon", func() bool {
		return !slices.ContainsFunc(s.serves[:], func(r *replicationServe) bool { return !r.node.Replication().Installed() })
	})
}
