package daemoncli

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/recovery/nextview"
	"golang.org/x/sys/unix"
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
	if err := Run(t.Context(), install(name, src), &out, &out); err != nil {
		t.Fatal(err, out.String())
	}
	got, ok, err := normalnode.LoadAuthorityFile(c.AllOriginAuthority)
	if err != nil || !ok || got.Closure != a.Closure || !strings.Contains(out.String(), `"authority_hash"`) {
		t.Fatalf("installed authority: %v %v %s", ok, err, out.String())
	}
	if err := Run(t.Context(), install(name, src), &out, &out); !errors.Is(err, os.ErrExist) {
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
	if err := Run(t.Context(), install(name, good), &out, &out); err == nil || !strings.Contains(err.Error(), "requires all_origin") {
		t.Fatalf("default configuration installed: %v", err)
	}
	c.AllOrigin, c.AllOriginAuthority = true, authority
	writeAllOrigin(t, name, c)
	other, foreign, alien := a, a, a
	alien.Cluster = uuidN(2)
	other.Admitted = sortedIDs(uuidN(3), uuidN(4), uuidN(5))
	other.Volumes = []record.NormalVolume{{Volume: a.Volumes[0].Volume, Generation: uuidN(14), Configuration: uuidN(15), Epoch: 1, Replicas: other.Admitted}}
	foreign.Volumes = []record.NormalVolume{{Volume: uuidN(99), Generation: uuidN(14), Configuration: uuidN(15), Epoch: 1, Replicas: a.Admitted}}
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(good, link); err != nil {
		t.Fatal(err)
	}
	fifo := filepath.Join(t.TempDir(), "fifo")
	if err := unix.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	for label, src := range map[string]string{"trailing byte": writeSource(t, a, []byte{0}), "another node": writeSource(t, other, nil),
		"another volume": writeSource(t, foreign, nil), "another cluster": writeSource(t, alien, nil), "non-canonical": reordered(t, a),
		"fifo": fifo, "symlink": link, "directory": t.TempDir(), "missing": filepath.Join(t.TempDir(), "absent")} {
		if err := Run(t.Context(), install(name, src), &out, &out); err == nil {
			t.Fatalf("%s: installed", label)
		}
	}
	for label, args := range map[string][]string{"no source": {"authority-install", "--config", name, "--cluster", uuidN(1).String()},
		"no cluster": {"authority-install", "--config", name, "--authority", good}, "bad cluster": {"authority-install", "--config", name, "--authority", good, "--cluster", "x"}} {
		if err := Run(t.Context(), args, &out, &out); err == nil {
			t.Fatalf("installed with %s", label)
		}
	}
	if _, err := os.Lstat(authority); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a refused install wrote the authority: %v", err)
	}
}

// An authority that says a setting of all_origin_nameless_end is for a node with that setting.
func TestAuthorityInstallHoldsTheKeyToTheAuthority(t *testing.T) {
	c, name := fixtureConfig(t)
	c.AllOrigin, c.AllOriginAuthority = true, filepath.Join(c.ControlDir, "authority")
	writeAllOrigin(t, name, c)
	a := installable(t, c)
	var out bytes.Buffer
	a.ManifestSHA256 = record.SettingsManifest(true)
	err := Run(t.Context(), install(name, writeSource(t, a, nil)), &out, &out)
	if !errors.Is(err, nextview.ErrSettingDiffers) || !strings.Contains(err.Error(), "all_origin_nameless_end") {
		t.Fatalf("the other setting: %v", err)
	}
	if _, err := os.Lstat(c.AllOriginAuthority); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a refused install wrote the authority: %v", err)
	}
	a.ManifestSHA256 = record.SettingsManifest(false)
	if err := Run(t.Context(), install(name, writeSource(t, a, nil)), &out, &out); err != nil {
		t.Fatal(err)
	}
}

// install is the authority-install argument list for the fixture's cluster.
func install(config, source string) []string {
	return []string{"authority-install", "--config", config, "--authority", source, "--cluster", uuidN(1).String()}
}

// reordered writes a's encoding with its first two admitted nodes swapped: a
// set out of canonical order.
func reordered(t *testing.T, a record.NormalAuthority) string {
	t.Helper()
	raw, err := record.EncodeNormalAuthority(a)
	if err != nil {
		t.Fatal(err)
	}
	i, j := bytes.Index(raw, a.Admitted[0][:]), bytes.Index(raw, a.Admitted[1][:])
	if i < 0 || j != i+16 {
		t.Fatal("admitted set not found in the encoding")
	}
	copy(raw[i:], a.Admitted[1][:])
	copy(raw[j:], a.Admitted[0][:])
	name := filepath.Join(t.TempDir(), "reordered.bin")
	if err := os.WriteFile(name, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	return name
}

// A FIFO that does hold a canonical authority is still refused: the source
// must be a regular file, not whatever a writer feeds in.
func TestAuthorityInstallRefusesFilledFIFO(t *testing.T) {
	c, name := fixtureConfig(t)
	c.AllOrigin, c.AllOriginAuthority = true, filepath.Join(c.ControlDir, "authority")
	writeAllOrigin(t, name, c)
	raw, err := record.EncodeNormalAuthority(installable(t, c))
	if err != nil {
		t.Fatal(err)
	}
	fifo := filepath.Join(t.TempDir(), "fifo")
	if err := unix.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	// Opened read-write, the pipe holds the bytes until the installer reads.
	fd, err := unix.Open(fifo, unix.O_RDWR|unix.O_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := unix.Write(fd, raw); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { var out bytes.Buffer; done <- Run(t.Context(), install(name, fifo), &out, &out) }()
	time.Sleep(100 * time.Millisecond) // let the installer open it, then end the stream
	_ = unix.Close(fd)
	if err := <-done; err == nil {
		t.Fatal("a FIFO source was installed")
	}
	if _, err := os.Lstat(c.AllOriginAuthority); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a refused install wrote the authority: %v", err)
	}
}
