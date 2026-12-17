package normalnode

import (
	"context"
	"io/fs"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

// W1 default-path proof (docs/spec/Replication-protocol.md, "W1 wiring",
// "Default-path proof"). With every W1 option off, Start must leave the
// same state, files and goroutines as main does without W1: these numbers
// and listings were measured on main (2571da5, and before on the merge base
// 9b43644) with this same test body, and any W1 change to the default path
// fails them.

// controlListing lists dir relative to itself, with each lifetime's
// incarnation file name replaced by a placeholder.
func controlListing(t *testing.T, dir string, incarnation string) []string {
	t.Helper()
	var out []string
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || path == dir {
			return err
		}
		rel, _ := filepath.Rel(dir, path)
		out = append(out, strings.ReplaceAll(rel, incarnation, "INCARNATION"))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(out)
	return out
}

// settledGoroutines waits briefly for exiting goroutines and counts.
func settledGoroutines() int {
	n := runtime.NumGoroutine()
	for range 50 {
		time.Sleep(2 * time.Millisecond)
		if m := runtime.NumGoroutine(); m == n {
			return n
		} else {
			n = m
		}
	}
	return n
}

// listing is the control directory every default-path case leaves.
var listing = []string{"cluster.json", "incarnations", "incarnations/INCARNATION.json", "node.json"}

func TestW1DefaultPathUnchanged(t *testing.T) {
	cases := []struct {
		name      string
		configure func(*testing.T, *Config)
		extra     int // goroutines a started node holds, measured on main
	}{
		{"replication off (the zq3 path)", func(*testing.T, *Config) {}, 1},
		{"R11 wiring, W1 options nil", func(t *testing.T, c *Config) {
			c.Replication = ReplicationConfig{Enabled: true, AuthorityFile: writeAuthority(t, *c, id(1), 0o600)}
		}, 1},
		{"R11 serve wiring (roles, carrier, normal endpoint), W1 options nil", func(t *testing.T, c *Config) {
			roles := roleConfig(t)
			c.Transport.Normal = true
			c.Transport.Limits.Message, c.Transport.Limits.Bytes = 1<<16, 1<<20
			c.Replication = ReplicationConfig{Enabled: true, AuthorityFile: writeAuthority(t, *c, id(1), 0o600), Roles: &roles, Carrier: &CarrierOptions{}}
		}, 2},
	}
	for _, c := range cases {
		cfg, _ := setup(t)
		c.configure(t, &cfg)
		before := settledGoroutines()
		n, err := Start(context.Background(), cfg)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		during := settledGoroutines()
		files := controlListing(t, cfg.ControlDir, n.lifetime.Identity().Incarnation.String())
		if n.readiness != nil || n.formation != nil || n.promises != nil || n.transitions != nil {
			t.Fatalf("%s: W1 state built: %+v", c.name, n)
		}
		if err := n.Close(); err != nil {
			t.Fatal(err)
		}
		after := settledGoroutines()
		t.Logf("%s: goroutines %d -> %d -> %d, files %q", c.name, before, during, after, files)
		if during-before != c.extra || after != before {
			t.Fatalf("%s: goroutines %d -> %d -> %d, want +%d and back", c.name, before, during, after, c.extra)
		}
		if !slices.Equal(files, listing) {
			t.Fatalf("%s: control directory %q, want %q", c.name, files, listing)
		}
	}
}
