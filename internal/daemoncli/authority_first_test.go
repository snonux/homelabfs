package daemoncli

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/normalnode"
)

// Start with no fixture journal or birth record. The daemon must make
// both, and authority-first must learn each launch without a Node handle.
func firstDaemons(t *testing.T, opts serveOptions) (*serveCluster, []string, string) {
	t.Helper()
	s := newServeCluster(t)
	args := []string{"authority-first", "--disposable-validation"}
	for i, role := range []string{"--a", "--b", "--c"} {
		c := &s.configs[i]
		withRetention(c)
		c.AllOriginClientIO = true
		writeAllOrigin(t, configName(*c), *c)
		args = append(args, role, configName(*c))
	}
	dir := filepath.Join(t.TempDir(), "private")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(dir, "source")
	s.start(opts)
	return s, append(args, "--output", dst), dst
}

func TestAuthorityFirstInstall(t *testing.T) {
	s, args, dst := firstDaemons(t, retentionServeOptions)
	var out bytes.Buffer
	if err := Run(t.Context(), args, &out, io.Discard); err != nil {
		t.Fatal(err)
	}
	a, err := readAuthority(dst)
	if err != nil {
		t.Fatal(err)
	}
	hash, err := record.NormalAuthorityHash(a)
	if err != nil || !strings.Contains(out.String(), hexHash(hash)) || !strings.Contains(out.String(), uuidN(1).String()) {
		t.Fatalf("source identity: %v %s", err, out.String())
	}
	launch := func(i int) record.Launch {
		id := s.serves[i].node.Identity()
		return record.Launch{Node: id.Node, Incarnation: id.Incarnation}
	}
	ids := sortedIDs(launch(0).Node, launch(1).Node, launch(2).Node)
	if a.Cluster != uuidN(1) || a.RegistryRevision != 1 || a.RecoveryGeneration != uuidN(11) ||
		a.Sequencer != launch(0) || a.OwnerPartner != launch(1) || !slices.Equal(a.Admitted, ids) ||
		len(a.Volumes) != 1 || a.Volumes[0].Volume != uuidN(7) || !slices.Equal(a.Volumes[0].Replicas, ids) || a.Volumes[0].Epoch != 1 {
		t.Fatalf("first authority: %+v", a)
	}
	if err := Run(t.Context(), args, io.Discard, io.Discard); !errors.Is(err, os.ErrExist) {
		t.Fatalf("replacement of the source: %v", err)
	}
	for _, c := range s.configs {
		if present(c.AllOriginAuthority) {
			t.Fatal("builder installed the authority")
		}
		out.Reset()
		if err := Run(t.Context(), install(configName(c), dst), &out, io.Discard); err != nil || !strings.Contains(out.String(), hexHash(hash)) {
			t.Fatalf("installer: %v %s", err, out.String())
		}
	}
	s.await("three daemons ready", s.allReady)
	s.await("A has every earlier-data report", func() bool { return s.serves[0].node.Replication().FirstWriteWait() == nil })
	refuseFirst(t, args, dst+".again")
}

func refuseFirst(t *testing.T, args []string, dst string) {
	t.Helper()
	cmd := slices.Clone(args)
	cmd[len(cmd)-1] = dst
	if err := Run(t.Context(), cmd, io.Discard, io.Discard); err == nil || present(dst) {
		t.Fatalf("built an authority at %s: %v", dst, err)
	}
}

func TestAuthorityFirstScope(t *testing.T) {
	s, args, dst := firstDaemons(t, retentionServeOptions)
	refuseFirst(t, slices.Delete(slices.Clone(args), 1, 2), dst)
	refuseFirst(t, append([]string{"authority-first", "--a", args[3]}, args[1:]...), dst)
	repeat := slices.Clone(args)
	repeat[7] = repeat[3]
	refuseFirst(t, repeat, dst)
	refuseFirst(t, args, s.configs[2].AllOriginAuthority)
	refuseFirst(t, args, filepath.Join(s.configs[1].ControlDir, "source"))
	c := s.configs[2]
	for _, change := range []func(*Config){
		func(c *Config) { c.VolumeID = uuidN(36).String() },
		func(c *Config) { c.AllOriginPromiseGeneration = uuidN(37).String() },
		func(c *Config) { c.AllOriginClientIO = false },
		func(c *Config) { c.AllOriginReadiness = true },
		func(c *Config) { c.AllOriginAuthority = s.configs[0].AllOriginAuthority },
	} {
		other := c
		change(&other)
		writeAllOrigin(t, configName(c), other)
		refuseFirst(t, args, dst)
	}
	writeAllOrigin(t, configName(c), c)
	if err := Run(t.Context(), args, io.Discard, io.Discard); err != nil {
		t.Fatal(err)
	}
}

func TestAuthorityFirstHistory(t *testing.T) {
	s, args, dst := firstDaemons(t, retentionServeOptions)
	s.stopOne(2)
	refuseFirst(t, args, dst)
	s.startOne(2, retentionServeOptions)
	refuseFirst(t, args, dst)
}

func TestAuthorityFirstEarlierFiles(t *testing.T) {
	s, args, dst := firstDaemons(t, retentionServeOptions)
	if err := os.WriteFile(filepath.Join(s.configs[1].ControlDir, "normal-journal", "prior"), []byte("prior"), 0o600); err != nil {
		t.Fatal(err)
	}
	refuseFirst(t, args, dst)
}

func TestAuthorityFirstStartupWaits(t *testing.T) {
	opts := retentionServeOptions
	opts.grants = nil
	s, args, dst := firstDaemons(t, opts)
	if err := Run(t.Context(), args, io.Discard, io.Discard); err != nil {
		t.Fatal(err)
	}
	for i, c := range s.configs {
		if err := Run(t.Context(), install(configName(c), dst), io.Discard, io.Discard); err != nil {
			t.Fatal(err)
		}
		n := s.serves[i].node
		if ok, err := n.InstallAuthority(); ok || !errors.Is(err, normalnode.ErrPromiseStartup) || n.Replication().Installed() {
			t.Fatalf("authority without coordination: %v %v", ok, err)
		}
	}
}

func TestAuthorityFirstIncarnations(t *testing.T) {
	c := Config{VolumeID: uuidN(7).String(), AllOriginPromiseGeneration: uuidN(11).String()}
	m := cluster.Config{Cluster: uuidN(1), Revision: 17}
	launches := make([]record.Launch, 3)
	for i := range launches {
		launches[i] = record.Launch{Node: uuidN(byte(i + 2)), Incarnation: uuidN(byte(i + 20))}
	}
	a, err := newFirstAuthority(c, m, launches)
	if err != nil || a.RegistryRevision != 17 {
		t.Fatalf("initial authority: %v %+v", err, a)
	}
	if on, known := a.NamelessEnd(); on || !known {
		t.Fatalf("it does not say the setting of all_origin_nameless_end: %v, %v", on, known)
	}
	launches[2].Incarnation = uuidN(50)
	b, err := newFirstAuthority(c, m, launches)
	if err != nil || slices.Equal(a.FenceLineage, b.FenceLineage) {
		t.Fatalf("C absent from first formation: %v", err)
	}
	for _, bad := range []fsapi.UUID{{}, launches[0].Incarnation, launches[1].Node, m.Cluster} {
		launches[2].Incarnation = bad
		if _, err := newFirstAuthority(c, m, launches); err == nil {
			t.Fatalf("accepted C launch %v", bad)
		}
	}
}
