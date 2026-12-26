package daemoncli

import (
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"git.buetow.org/homelabfs/internal/compat/inventory"
	"git.buetow.org/homelabfs/internal/compat/simtest"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
)

func TestVersionGateStartup(t *testing.T) {
	s := newServeCluster(t)
	c := s.configs[0]
	checkInventoryRefusal(t, c, "missing cluster.json")
	// The default path still admits an unbound node. Then the gate can
	// inventory a clean normal unit with the persisted cluster binding.
	closeSolo(t, startSolo(t, s, 0, defaultServeOptions, func(*Config) {}))
	opts := defaultServeOptions
	opts.versionGate = true
	closeSolo(t, startSolo(t, s, 0, opts, func(*Config) {}))
	path := filepath.Join(c.ControlDir, "cluster.json")
	if err := os.WriteFile(path, []byte(`{"format_version":17}`), 0o600); err != nil {
		t.Fatal(err)
	}
	checkInventoryRefusal(t, c, "UNSUPPORTED_VERSION")
}

func TestVersionGateJournal(t *testing.T) {
	for _, tree := range []string{"origin-v3", "replica-v3"} {
		t.Run(tree, func(t *testing.T) {
			s := newServeCluster(t)
			closeSolo(t, startSolo(t, s, 0, defaultServeOptions, func(*Config) {}))
			c := s.configs[0]
			dir := filepath.Join(c.ControlDir, "normal-journal", tree, uuidN(1).String(), c.VolumeID)
			if err := os.MkdirAll(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "bad"), []byte("unknown"), 0o600); err != nil {
				t.Fatal(err)
			}
			checkInventoryRefusal(t, c, "CORRUPT")
		})
	}
}

func checkInventoryRefusal(t *testing.T, c Config, reason string) {
	t.Helper()
	before, err := simtest.Hashes(c.ControlDir)
	if err != nil {
		t.Fatal(err)
	}
	opts := defaultServeOptions
	opts.versionGate = true
	s, err := startReplicationServe(t.Context(), c, slog.New(slog.NewTextHandler(io.Discard, nil)), opts)
	if s != nil {
		closeSolo(t, s)
		t.Fatal("unexpected startup")
	}
	if err == nil || !strings.Contains(err.Error(), "version inventory") || !strings.Contains(err.Error(), reason) {
		t.Fatalf("want %s, got %v", reason, err)
	}
	after, err := simtest.Hashes(c.ControlDir)
	if err != nil {
		t.Fatal(err)
	}
	if diff := simtest.DiffHashes(before, after); len(diff) != 0 {
		t.Fatalf("changed on refusal: %v", diff)
	}
}

func TestVersionGateStreamPath(t *testing.T) {
	s := record.OriginStream{Cluster: uuidN(1), Volume: uuidN(7), Generation: uuidN(31), Configuration: uuidN(32), Epoch: 1, Origin: uuidN(3), Journal: uuidN(4)}
	r := inventory.Reader{MatchNormalStream: true, Cluster: s.Cluster, Volume: s.Volume, Node: s.Origin, Caps: inventory.Normal3}
	path := "normal-journal/" + segment.OriginDirectory(s) + "/" + segment.FrameName(1)
	for _, foreign := range []bool{false, true} {
		other := s
		if foreign {
			other.Epoch++
		}
		remote := other
		remote.Origin, remote.Journal = uuidN(8), uuidN(9)
		checkpoint := restartCheckpointFrame(t, other, record.Launch{Node: other.Origin, Incarnation: uuidN(99)}, restartCopyFrame(t, remote, 1, 72))
		rec, err := record.DecodeNormal(checkpoint)
		if err != nil {
			t.Fatal(err)
		}
		rec.Sequence = 2
		second, err := record.EncodeNormal(rec)
		if err != nil {
			t.Fatal(err)
		}
		raw := append(restartCopyFrame(t, s, 1, 71), second...)
		rep, err := inventory.Walk(fstest.MapFS{path: &fstest.MapFile{Data: raw}}, r)
		if err != nil || len(rep.Findings) != 1 || rep.Supported() == foreign {
			t.Fatal(foreign, rep, err)
		}
	}
}

func TestVersionGateClosureTree(t *testing.T) {
	s := newServeCluster(t)
	closeSolo(t, startSolo(t, s, 0, defaultServeOptions, func(*Config) {}))
	c := s.configs[0]
	if err := os.Mkdir(filepath.Join(c.ControlDir, "normal-journal", "closure-v3"), 0700); err != nil {
		t.Fatal(err)
	}
	checkInventoryRefusal(t, c, "UNSUPPORTED_VERSION: closure checkpoint")
}
