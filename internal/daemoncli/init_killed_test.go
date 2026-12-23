package daemoncli

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// watchSyncDir replaces syncDir by at, which may call the real one. The tests
// that use it do not run in parallel.
func watchSyncDir(t *testing.T, at func(real func(string) error, dir string) error) {
	t.Helper()
	real := syncDir
	t.Cleanup(func() { syncDir = real })
	syncDir = func(dir string) error { return at(real, dir) }
}

// An init is killed between the rename of node.json or volume.json and the sync
// of its directory. The live tree looks complete, so the daemon starts and
// acknowledges a write. A power cut after that must not take the name away: the
// journal would be there without the identities that open it (task 2d5).
func TestIdentitySurvivesKilledInitAndPowerCut(t *testing.T) {
	for _, file := range []string{"node.json", "volume.json"} {
		t.Run(file, func(t *testing.T) {
			c, _ := fixtureConfig(t)
			if _, err := initVolume(t.Context(), c); err != nil {
				t.Fatal(err)
			}
			dir := c.VolumeDir
			if file == "node.json" {
				dir = c.ControlDir
			}
			// From here on the name counts as durable only once dir is synced,
			// and that must come before anything can be acknowledged.
			durable := false
			watchSyncDir(t, func(real func(string) error, d string) error {
				if d == dir && !durable {
					made, err := os.ReadDir(filepath.Join(c.VolumeDir, "workspaces"))
					if err != nil || len(made) != 0 {
						t.Errorf("%s synced only after the start made its workspace: %v, %v", d, made, err)
					}
					durable = true
				}
				return real(d)
			})
			l, err := openLocal(t.Context(), c)
			if err != nil {
				t.Fatal(err)
			}
			send(t, l, fsapi.Command{Operation: fsapi.Create, Parent: l.service.FrontendInfo().Root, Name: "acknowledged", Mode: 0o600, Flags: fsapi.OpenFlags{Access: fsapi.ReadWrite, Create: true, Exclusive: true}})
			if err := l.close(); err != nil {
				t.Fatal(err)
			}

			if !durable { // the power cut
				if err := os.Remove(filepath.Join(dir, file)); err != nil {
					t.Fatal(err)
				}
			}
			if l, err = openLocal(t.Context(), c); err != nil {
				t.Fatalf("the volume with an acknowledged write does not open: %v", err)
			}
			send(t, l, fsapi.Command{Operation: fsapi.Lookup, Parent: l.service.FrontendInfo().Root, Name: "acknowledged"})
			if err := l.close(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// A start that cannot make an identity durable serves nothing, changes nothing
// and lets go of the volume.
func TestFailedIdentitySyncRefusesTheStart(t *testing.T) {
	c, _ := fixtureConfig(t)
	if _, err := initVolume(t.Context(), c); err != nil {
		t.Fatal(err)
	}
	injected := errors.New("injected")
	fail := ""
	watchSyncDir(t, func(real func(string) error, d string) error {
		if d == fail {
			return injected
		}
		return real(d)
	})
	before := treeOf(t, c.VolumeDir)
	for _, fail = range []string{c.ControlDir, c.VolumeDir} {
		if l, err := openLocal(t.Context(), c); l != nil || !errors.Is(err, injected) {
			t.Fatalf("a failed sync of %s: %v, %v", fail, l, err)
		}
		if after := treeOf(t, c.VolumeDir); after != before {
			t.Fatalf("the refused start changed the volume:\n%s\nwas\n%s", after, before)
		}
	}
	fail = ""
	l, err := openLocal(t.Context(), c)
	if err != nil {
		t.Fatal(err)
	}
	if err := l.close(); err != nil {
		t.Fatal(err)
	}
}
