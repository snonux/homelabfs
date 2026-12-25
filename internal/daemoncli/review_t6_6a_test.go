package daemoncli

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/recovery/participant"
)

// Finding 35 (review of T6 slice 6a): three healthy daemons with all_origin_admin, without
// all_origin_takeover and without any stored answer. The authority is installed while they run, as
// at every first formation. The look lists the control directory, meets the daemon's own admin
// socket there, takes it for an error of the disk, and no daemon ever installs.
func TestReviewT66aShowsTheAdminSocketHoldsEveryNode(t *testing.T) {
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
	time.Sleep(50 * opts.tick)
	for m, serve := range s.serves {
		ok, err := serve.node.InstallAuthority()
		if ok || !errors.Is(err, normalnode.ErrStoppedGates) {
			t.Fatalf("daemon %d: installed %v, %v: the finding is gone", m, ok, err)
		}
		if m == 0 {
			t.Log(err)
		}
	}
}
