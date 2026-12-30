package daemoncli

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/tornwitness"
)

// Keep the daemon trees intact. The alternate configs disagree only on
// the live node behind C's socket, or on its registry revision.
func TestReviewM1BootCrossed(t *testing.T) {
	s, args, dst := firstDaemons(t, retentionServeOptions)
	tryC := func(c Config, why string) {
		t.Helper()
		cmd := slices.Clone(args)
		cmd[7] = filepath.Join(t.TempDir(), "other.json")
		writeAllOrigin(t, cmd[7], c)
		var out bytes.Buffer
		err := Run(t.Context(), cmd, &out, io.Discard)
		if err == nil || !strings.Contains(err.Error(), why) || out.Len() != 0 || present(dst) {
			t.Fatalf("wanted %q with no source, got %v and %q", why, err, out.String())
		}
	}
	c := s.configs[2]
	c.ControlDir = s.configs[1].ControlDir
	tryC(c, "live replication status names a different node")

	c = s.configs[2]
	raw, err := os.ReadFile(c.AllOriginCluster)
	if err != nil {
		t.Fatal(err)
	}
	other := bytes.Replace(raw, []byte(`"registry_revision":1`), []byte(`"registry_revision":2`), 1)
	c.AllOriginCluster = filepath.Join(t.TempDir(), "revision.json")
	if err := os.WriteFile(c.AllOriginCluster, other, 0o600); err != nil {
		t.Fatal(err)
	}
	tryC(c, "one static registry")

	// A symlinked parent must not alias the daemon's private tree.
	alias := filepath.Join(t.TempDir(), "alias")
	if err := os.Symlink(s.configs[0].ControlDir, alias); err != nil {
		t.Fatal(err)
	}
	refuseFirst(t, args, filepath.Join(alias, "source"))
	args[3], args[7] = args[7], args[3]
	reviewBootReport(t, args, dst, s.serves[2].node.Identity())
}

// An explicit role permutation must change the sequencer independently
// of the sorted replica list. Verify the whole report against the file.
func reviewBootReport(t *testing.T, args []string, dst string, sequencer cluster.Identity) {
	t.Helper()
	var out bytes.Buffer
	if err := Run(t.Context(), args, &out, io.Discard); err != nil {
		t.Fatal(err)
	}
	info, err := os.Lstat(dst)
	if err != nil || info.Mode() != 0o600 {
		t.Fatalf("source permissions: %v %v", info, err)
	}
	a, err := readAuthority(dst)
	if err != nil || a.Sequencer != (record.Launch{Node: sequencer.Node, Incarnation: sequencer.Incarnation}) {
		t.Fatalf("source named the wrong A: %+v %v", a.Sequencer, err)
	}
	hash, err := record.NormalAuthorityHash(a)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"source": dst, "cluster_id": sequencer.Cluster.String(), "authority_hash": hexHash(hash)}
	var got map[string]string
	if err := json.Unmarshal(out.Bytes(), &got); err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("report %q, want %v: %v", out.String(), want, err)
	}
}

// A three-file birth of a different node or launch still has the right
// shape. A leftover temporary file must fail even with a matching birth.
func TestReviewM1BootBirth(t *testing.T) {
	c, _ := fixtureConfig(t)
	dir := filepath.Join(c.ControlDir, "normal-journal")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	self := cluster.Identity{Cluster: uuidN(1), Node: uuidN(2), Incarnation: uuidN(3)}
	if err := giveBirth(dir, self.Cluster, self.Node); err != nil {
		t.Fatal(err)
	}
	if err := noteLaunch(dir, self); err != nil {
		t.Fatal(err)
	}
	check := func(want cluster.Identity, accept bool) {
		t.Helper()
		err := firstBirth(t.Context(), c.ControlDir, want.Cluster, want.Node, []string{want.Incarnation.String()})
		if (err == nil) != accept {
			t.Fatalf("identity %+v, want accept %t: %v", want, accept, err)
		}
	}
	check(self, true)
	other := self
	other.Node = uuidN(4)
	check(other, false)
	other = self
	other.Incarnation = uuidN(5)
	check(other, false)
	other = self
	other.Cluster = uuidN(6)
	check(other, false)
	leftover := filepath.Join(dir, tornwitness.BirthTree, tornwitness.BirthFile+".tmp")
	if err := os.WriteFile(leftover, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	check(self, false)
}

func TestReviewM1BootPopulatedVolume(t *testing.T) {
	c, _ := fixtureConfig(t)
	c.AllOriginClientIO, c.AllOriginPort = true, 1234
	c.AllOriginAuthority = filepath.Join(c.ControlDir, "authority")
	c.AllOriginCluster = filepath.Join(c.ControlDir, "cluster.json")
	dst := filepath.Join(t.TempDir(), "source")
	if err := os.Mkdir(c.VolumeDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := checkFirstConfig(c, c, nil, dst, false); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(c.VolumeDir, ".history")
	if err := os.WriteFile(file, []byte("earlier"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := checkFirstConfig(c, c, nil, dst, false); err == nil || !strings.Contains(err.Error(), "populated local volume") {
		t.Fatalf("accepted existing volume: %v", err)
	}
	if got, err := os.ReadFile(file); err != nil || string(got) != "earlier" {
		t.Fatalf("history changed: %q %v", got, err)
	}
}
