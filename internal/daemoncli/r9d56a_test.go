package daemoncli

import (
	"bytes"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/normalnode"
)

// Review of 9d5 slice 6a over loopback and real journals. The tests that show a
// finding only log it.

// authorityOf names daemon 0 as A and 1 as B, and admits the daemons of members.
func (s *catchUpCluster) authorityOf(members ...int) record.NormalAuthority {
	var ids []fsapi.UUID
	for _, m := range members {
		ids = append(ids, s.serves[m].node.Identity().Node)
	}
	ids = sortedIDs(ids...)
	launch := func(m int) record.Launch {
		id := s.serves[m].node.Identity()
		return record.Launch{Node: id.Node, Incarnation: id.Incarnation}
	}
	return record.NormalAuthority{Cluster: uuidN(1), Registry: uuidN(10), RegistryRevision: 1, RecoveryGeneration: uuidN(11), Closure: uuidN(12), ManifestVersion: 1, Admitted: ids,
		Volumes:   []record.NormalVolume{{Volume: uuidN(7), Generation: uuidN(14), Configuration: uuidN(15), Epoch: 1 + s.pairs, Replicas: ids}},
		Sequencer: launch(0), OwnerPartner: launch(1), FenceLineage: []record.Hash{{1}}}
}

func (s *catchUpCluster) installOn(a record.NormalAuthority, members ...int) {
	s.t.Helper()
	for _, m := range members {
		if err := normalnode.InstallAuthorityFile(s.configs[m].AllOriginAuthority, a); err != nil {
			s.t.Fatal(err)
		}
	}
}

// onlyC keeps the data of an acknowledged write on C's disk alone.
func onlyC(t *testing.T) *catchUpCluster {
	s := acknowledged(t)
	s.reboot(func(m int, journal string) {
		if m != 2 {
			emptied(t, journal, "origin-v3", "replica-v3")
		}
	})
	return s
}

// Finding M1: C holds the data but runs without the key. A counts its session as
// "holds no earlier data" and grants. Afterwards C's disk passes with the key too.
func TestR9d56aHolderWithoutTheKey(t *testing.T) {
	s := onlyC(t)
	s.configs[2].AllOriginClientIO = false
	writeAllOrigin(t, configName(s.configs[2]), s.configs[2])
	before := len(s.journalFiles(2))
	s.start(retentionServeOptions)
	auth := s.install(0, 1)
	s.await("B READY", func() bool { return s.serves[1].node.Replication().Ready() == nil })
	time.Sleep(time.Second)
	wait := s.serves[0].node.Replication().FirstWriteWait()
	t.Logf("C holds %d files; A waits: %v", before, wait)
	if wait != nil {
		return
	}
	_, err := s.call(1, clientRoot, createCommand(s.root(1), "over it"))
	t.Logf("a write of B beside the data: %v", err)
	disk := s.disk(2)
	defer func() { _ = disk.Close() }()
	s.await("C's disk to pass with the key too", func() bool { return normalnode.CheckEarlierData(t.Context(), disk, auth) == nil })
	t.Logf("C's disk, %d files, now passes with the key", len(s.journalFiles(2)))
}

// Finding M5: B restarts after the authority was made and before its first
// session. The authority names B's old launch, so A waits for ever, and
// authority-install replaces nothing.
func TestR9d56aBRestartsBeforeTheFirstWrite(t *testing.T) {
	s := newClientCluster(t)
	s.start(retentionServeOptions)
	auth := s.authorityOf(0, 1, 2)
	s.installOn(auth, 0, 2)
	s.stopOne(1)
	s.startOne(1, retentionServeOptions)
	s.installOn(auth, 1)
	s.await("C READY", func() bool { return s.serves[2].node.Replication().Ready() == nil })
	time.Sleep(2 * time.Second)
	_, err := s.call(2, clientRoot, createCommand(s.root(2), "first"))
	t.Logf("C's write: %v; A: %v", err, s.serves[0].node.Replication().FirstWriteWait())
	if err == nil {
		t.Fatal("A granted without B")
	}
	s.pairs++
	var out bytes.Buffer
	err = Run(t.Context(), install(configName(s.configs[0]), writeSource(t, s.authorityOf(0, 1, 2), nil)), &out, &out)
	t.Logf("authority-install of the next authority on A: %v", err)
	if err == nil {
		t.Fatal("replaced")
	}
}

// controlFiles reads every file below daemon m's control directory.
func (s *catchUpCluster) controlFiles(m int) map[string]string {
	s.t.Helper()
	files, root := map[string]string{}, s.configs[m].ControlDir
	err := filepath.WalkDir(root, func(name string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		name = strings.TrimPrefix(name, root)
		if !d.Type().IsRegular() {
			files[name] = d.Type().String()
			return nil
		}
		raw, err := os.ReadFile(root + name)
		files[name] = string(raw)
		return err
	})
	if err != nil {
		s.t.Fatal(err)
	}
	return files
}

func changed(before, after map[string]string) (names []string) {
	for name, data := range after {
		if old, ok := before[name]; !ok || old != data {
			names = append(names, name)
		}
	}
	for name := range before {
		if _, ok := after[name]; !ok {
			names = append(names, "-"+name)
		}
	}
	slices.Sort(names)
	return names
}

// authority-install over data changes nothing in the whole control directory. A
// refused daemon changes only what every start writes, and no promise.
func TestR9d56aRefusedBeforeAnyByte(t *testing.T) {
	s := acknowledged(t)
	s.reboot(func(int, string) {})
	var before [3]map[string]string
	for m := range before {
		before[m] = s.controlFiles(m)
	}
	s.start(retentionServeOptions)
	auth := s.authorityOf(0, 1, 2)
	var started [3]map[string]string
	for m, c := range s.configs {
		started[m] = s.controlFiles(m)
		t.Logf("daemon %d, a start without an authority changed %q", m, changed(before[m], started[m]))
		var out bytes.Buffer
		if err := Run(t.Context(), install(configName(c), writeSource(t, auth, nil)), &out, &out); err == nil {
			t.Fatal("installed")
		}
		if now := s.controlFiles(m); !maps.Equal(now, started[m]) {
			t.Errorf("daemon %d: authority-install changed %q", m, changed(started[m], now))
		}
	}
	s.installOn(auth, 0, 1, 2) // past the installer
	for m := range s.configs {
		s.refuses(m)
		if names := changed(started[m], s.controlFiles(m)); !slices.Equal(names, []string{"/authority"}) {
			t.Errorf("daemon %d: the refusal changed %q", m, names)
		}
	}
}

// Two authority-install calls at once with different authorities: one wins, and
// the file is whole.
func TestR9d56aTwoInstallsAtOnce(t *testing.T) {
	for range 20 {
		s := newClientCluster(t)
		c := s.configs[0]
		a := installable(t, c)
		b := a
		b.Volumes = slices.Clone(a.Volumes)
		b.Volumes[0].Epoch++
		errs := make(chan error, 2)
		for _, source := range []string{writeSource(t, a, nil), writeSource(t, b, nil)} {
			go func() {
				var out bytes.Buffer
				errs <- Run(t.Context(), install(configName(c), source), &out, &out)
			}()
		}
		if x, y := <-errs, <-errs; (x == nil) == (y == nil) {
			t.Fatalf("%v; %v", x, y)
		}
		if _, ok, err := normalnode.LoadAuthorityFile(c.AllOriginAuthority); !ok || err != nil {
			t.Fatal(ok, err)
		}
	}
}
