package daemoncli

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/normalnode"
)

// Independent review of 4d-6, second step (R3).

// Every way out of the command gives the node's lock back, and a daemon that starts while
// the command holds it is refused before it writes a launch.
func TestReview4d6bTheLockIsGivenBack(t *testing.T) {
	replaceOn(t)
	for what, spoil := range map[string]func(c Config, args []string) error{
		"done":             func(Config, []string) error { return nil },
		"another hash":     func(_ Config, args []string) error { args[len(args)-1] = strings.Repeat("0", 64); return nil },
		"no installed one": func(c Config, _ []string) error { return os.Remove(c.AllOriginAuthority) },
		"a damaged one":    func(c Config, _ []string) error { return os.WriteFile(c.AllOriginAuthority, []byte("x"), 0o600) },
		"another node's dir": func(c Config, _ []string) error {
			return os.WriteFile(filepath.Join(c.ControlDir, "node.json"), []byte(`{"format_version":1,"node_id":"`+uuidN(99).String()+`"}`), 0o600)
		},
	} {
		c, args, _ := replaceWorld(t)
		if err := spoil(c, args); err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		if err := Run(t.Context(), args, &out, &out); (err == nil) != (what == "done") {
			t.Fatalf("%s: %v", what, err)
		}
		node, err := fsapi.ParseUUID(c.NodeID)
		if err != nil {
			t.Fatal(err)
		}
		if what == "another node's dir" {
			node = uuidN(99)
		}
		lock, err := cluster.HoldNode(c.ControlDir, node)
		if err != nil {
			t.Fatalf("%s: the lock is not given back: %v", what, err)
		}
		if _, err := cluster.Start(t.Context(), c.ControlDir, uuidN(1), node); err == nil {
			t.Fatalf("%s: a daemon starts beside the command", what)
		}
		if _, err := os.Lstat(filepath.Join(c.ControlDir, incarnationsName)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("%s: a launch was written: %v", what, err)
		}
		if err := lock.Close(); err != nil {
			t.Fatal(err)
		}
		life, err := cluster.Start(t.Context(), c.ControlDir, uuidN(1), node)
		if err != nil {
			t.Fatalf("%s: no daemon starts afterwards: %v", what, err)
		}
		if err := life.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

// authority-install takes no lock. Beside authority-replace it changes nothing, whatever the
// order, and the file is the successor at the end.
func TestReview4d6bInstallBesideReplace(t *testing.T) {
	replaceOn(t)
	for range 10 {
		c, args, next := replaceWorld(t)
		source := writeSource(t, installable(t, c), nil)
		var all sync.WaitGroup
		for range 3 {
			all.Go(func() {
				var out bytes.Buffer
				if err := Run(t.Context(), install(args[2], source), &out, &out); err == nil {
					t.Error("authority-install installed over an authority")
				}
			})
		}
		var out bytes.Buffer
		if err := Run(t.Context(), args, &out, &out); err != nil {
			t.Error(err)
		}
		all.Wait()
		got, ok, err := normalnode.LoadAuthorityFile(c.AllOriginAuthority)
		if err != nil || !ok || got.OwnerPartner != next.OwnerPartner {
			t.Fatalf("%v %v", ok, err)
		}
	}
}
