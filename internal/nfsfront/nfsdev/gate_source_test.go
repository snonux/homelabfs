package nfsdev

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/nfsbudget"
	"git.buetow.org/homelabfs/internal/storage"
	"git.buetow.org/homelabfs/internal/vfs"
)

type seenFS struct {
	storage.Filesystem
	opened *[]string
}

func (s seenFS) Open(ctx context.Context, name string, flag int, perm fs.FileMode) (vfs.File, error) {
	*s.opened = append(*s.opened, name)
	return s.Filesystem.Open(ctx, name, flag, perm)
}

// TestOpenGateSource: the gate's probe stands between the writer and the files of the
// journal, and only there. Without one nothing is wrapped.
func TestOpenGateSource(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "volume")
	if err := Init(t.Context(), dir, 0o700); err != nil {
		t.Fatal(err)
	}
	var opened []string
	probe := func(s storage.Filesystem) storage.Filesystem { return seenFS{s, &opened} }
	for _, o := range []GateOptions{{}, {Source: probe}} {
		v, err := OpenGate(t.Context(), dir, nfsbudget.Default(), o)
		if err != nil {
			t.Fatal(err)
		}
		if err := v.Close(); err != nil {
			t.Fatal(err)
		}
		if (len(opened) > 0) != (o.Source != nil) {
			t.Errorf("with a probe %v: %v", o.Source != nil, opened)
		}
	}
	if all := strings.Join(opened, "\n"); !strings.Contains(all, ".hfj") || strings.Contains(all, "payload") {
		t.Errorf("the probe saw %v", opened)
	}
}

type hostFS struct {
	seenFS
	host string
}

func (s hostFS) HostPath() string { return s.host }

// TestOpenGateData: the probe of the payload files sees those of the workspace that the
// start takes, also of one that replaces a refused workspace, and no journal.
func TestOpenGateData(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "volume")
	if err := Init(t.Context(), dir, 0o700); err != nil {
		t.Fatal(err)
	}
	var opened, hosts []string
	probe := func(s storage.Filesystem) storage.Filesystem {
		host := s.(*vfs.OS).HostPath()
		hosts = append(hosts, host)
		return hostFS{seenFS{s, &opened}, host}
	}
	for start := range 2 {
		v, err := OpenGate(t.Context(), dir, nfsbudget.Default(), GateOptions{Reuse: true, Data: probe})
		if err != nil {
			t.Fatal(err)
		}
		if err := v.Close(); err != nil {
			t.Fatal(err)
		}
		if start == 0 { // the next start refuses this workspace and takes a fresh one
			if err := os.Remove(filepath.Join(hosts[0], "index.db")); err != nil {
				t.Fatal(err)
			}
		}
	}
	if len(hosts) != 3 || hosts[0] != hosts[1] || hosts[2] == hosts[1] {
		t.Errorf("the probe stood over %v", hosts)
	}
	if all := strings.Join(opened, "\n"); all == "" || strings.Contains(all, ".hfj") {
		t.Errorf("the probe saw %v", opened)
	}
}
