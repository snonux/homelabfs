package daemoncli

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/normalnode"
)

func uuidN(n byte) fsapi.UUID { var u fsapi.UUID; u[0], u[15] = 0x40, n; return u }

// installable is an authority admitting the fixture's node for its volume.
func installable(t *testing.T, c Config) record.NormalAuthority {
	t.Helper()
	node, err := fsapi.ParseUUID(c.NodeID)
	if err != nil {
		t.Fatal(err)
	}
	volume, err := fsapi.ParseUUID(c.VolumeID)
	if err != nil {
		t.Fatal(err)
	}
	ids := sortedIDs(node, uuidN(3), uuidN(4))
	return record.NormalAuthority{Cluster: uuidN(1), Registry: uuidN(10), RegistryRevision: 1, RecoveryGeneration: uuidN(11), Closure: uuidN(12), ManifestVersion: 1, Admitted: ids,
		Volumes:   []record.NormalVolume{{Volume: volume, Generation: uuidN(14), Configuration: uuidN(15), Epoch: 1, Replicas: ids}},
		Sequencer: record.Launch{Node: uuidN(3), Incarnation: uuidN(30)}, OwnerPartner: record.Launch{Node: uuidN(4), Incarnation: uuidN(40)}, FenceLineage: []record.Hash{{1}}}
}

// sortedIDs is a canonical (sorted) node set.
func sortedIDs(ids ...fsapi.UUID) []fsapi.UUID {
	slices.SortFunc(ids, func(x, y fsapi.UUID) int { return bytes.Compare(x[:], y[:]) })
	return ids
}

func writeSource(t *testing.T, a record.NormalAuthority, extra []byte) string {
	t.Helper()
	raw, err := record.EncodeNormalAuthority(a)
	if err != nil {
		t.Fatal(err)
	}
	name := filepath.Join(t.TempDir(), "authority.bin")
	if err := os.WriteFile(name, append(raw, extra...), 0o644); err != nil {
		t.Fatal(err)
	}
	return name
}

// authority-install writes the private canonical authority file the node
// loads at start, once: a second install is refused (R17/R19 transition).
func TestAuthorityInstall(t *testing.T) {
	c, name := fixtureConfig(t)
	c.AllOrigin, c.AllOriginAuthority = true, filepath.Join(c.ControlDir, "authority")
	writeAllOrigin(t, name, c)
	a := installable(t, c)
	src := writeSource(t, a, nil)
	var out bytes.Buffer
	if err := Run(t.Context(), []string{"authority-install", "--config", name, "--authority", src}, &out, &out); err != nil {
		t.Fatal(err, out.String())
	}
	got, ok, err := normalnode.LoadAuthorityFile(c.AllOriginAuthority)
	if err != nil || !ok || got.Closure != a.Closure || !strings.Contains(out.String(), `"authority_hash"`) {
		t.Fatalf("installed authority: %v %v %s", ok, err, out.String())
	}
	if err := Run(t.Context(), []string{"authority-install", "--config", name, "--authority", src}, &out, &out); !errors.Is(err, os.ErrExist) {
		t.Fatalf("second install: %v", err)
	}
}

// A default configuration (all_origin absent) installs nothing, and every
// bad source or an authority for another node or volume is refused before
// anything is written.
func TestAuthorityInstallRefusals(t *testing.T) {
	c, name := fixtureConfig(t)
	authority := filepath.Join(c.ControlDir, "authority")
	a := installable(t, c)
	good := writeSource(t, a, nil)
	var out bytes.Buffer
	if err := Run(t.Context(), []string{"authority-install", "--config", name, "--authority", good}, &out, &out); err == nil || !strings.Contains(err.Error(), "requires all_origin") {
		t.Fatalf("default configuration installed: %v", err)
	}
	c.AllOrigin, c.AllOriginAuthority = true, authority
	writeAllOrigin(t, name, c)
	other, foreign := a, a
	other.Admitted = sortedIDs(uuidN(3), uuidN(4), uuidN(5))
	other.Volumes = []record.NormalVolume{{Volume: a.Volumes[0].Volume, Generation: uuidN(14), Configuration: uuidN(15), Epoch: 1, Replicas: other.Admitted}}
	foreign.Volumes = []record.NormalVolume{{Volume: uuidN(99), Generation: uuidN(14), Configuration: uuidN(15), Epoch: 1, Replicas: a.Admitted}}
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(good, link); err != nil {
		t.Fatal(err)
	}
	for label, src := range map[string]string{"trailing byte": writeSource(t, a, []byte{0}), "another node": writeSource(t, other, nil),
		"another volume": writeSource(t, foreign, nil), "symlink": link, "directory": t.TempDir(), "missing": filepath.Join(t.TempDir(), "absent")} {
		if err := Run(t.Context(), []string{"authority-install", "--config", name, "--authority", src}, &out, &out); err == nil {
			t.Fatalf("%s: installed", label)
		}
	}
	if err := Run(t.Context(), []string{"authority-install", "--config", name}, &out, &out); err == nil {
		t.Fatal("installed without a source")
	}
	if _, err := os.Lstat(authority); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a refused install wrote the authority: %v", err)
	}
}
