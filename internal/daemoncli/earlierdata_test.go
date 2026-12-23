package daemoncli

import (
	"bytes"
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/normalnode"
)

// Task 9d5, slice 6a, over loopback and real journals: three daemons take an
// acknowledged write, all stop, and a new authority meets what they left.

// journalFiles reads every file below daemon m's journal root.
func (s *catchUpCluster) journalFiles(m int) map[string]string {
	s.t.Helper()
	files, root := map[string]string{}, filepath.Join(s.configs[m].ControlDir, "normal-journal")
	err := filepath.WalkDir(root, func(name string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		raw, err := os.ReadFile(name)
		files[strings.TrimPrefix(name, root+"/")] = string(raw)
		return err
	})
	if err != nil {
		s.t.Fatal(err)
	}
	return files
}

// reboot stops every daemon and gives each a byte-exact copy of its control
// directory without the authority file, as three hosts have after a restart. The
// copy is needed because an A that published keeps its old one locked for as long
// as this process lives (normalnode.Node.Close). edit changes a stopped copy.
func (s *catchUpCluster) reboot(edit func(m int, journal string)) {
	s.t.Helper()
	s.stop()
	for m, c := range s.configs {
		base := shortBase(s.t)
		from := c.ControlDir
		c.ControlDir = filepath.Join(base, "control")
		c.VolumeDir, c.Mountpoint = filepath.Join(base, "volume"), filepath.Join(base, "mount")
		c.AllOriginAuthority = filepath.Join(c.ControlDir, "authority")
		if err := os.Mkdir(c.Mountpoint, 0o700); err != nil {
			s.t.Fatal(err)
		}
		copyControl(s.t, from, c.ControlDir)
		edit(m, filepath.Join(c.ControlDir, "normal-journal"))
		s.configs[m] = c
		writeAllOrigin(s.t, configName(c), c)
	}
	s.pairs++ // the new authority has the next epoch
}

// copyControl is copyPrivate without sockets and the authority file.
func copyControl(t *testing.T, from, to string) {
	t.Helper()
	err := filepath.WalkDir(from, func(name string, d fs.DirEntry, err error) error {
		target := to + strings.TrimPrefix(name, from)
		switch {
		case err != nil:
			return err
		case d.IsDir():
			return os.Mkdir(target, 0o700)
		case !d.Type().IsRegular() || target == filepath.Join(to, "authority"):
			return nil
		}
		raw, err := os.ReadFile(name)
		if err != nil {
			return err
		}
		return os.WriteFile(target, raw, 0o600)
	})
	if err != nil {
		t.Fatal(err)
	}
}

// emptied removes a stopped copy's journals, as new, empty directories have none.
func emptied(t *testing.T, journal string, trees ...string) {
	t.Helper()
	for _, tree := range trees {
		if err := os.RemoveAll(filepath.Join(journal, tree)); err != nil {
			t.Fatal(err)
		}
	}
}

// acknowledged runs a cluster that has acknowledged one write of C, which every
// disk holds, C's own and two copies.
func acknowledged(t *testing.T) *catchUpCluster {
	t.Helper()
	s := newClientCluster(t)
	s.run(retentionServeOptions)
	file := s.must(2, createCommand(s.root(2), "file")).Attr.Object
	s.must(2, fsapi.Command{Operation: fsapi.Write, Object: file, Data: []byte("acknowledged")})
	s.converged(2, s.own(2), s.lastResult(2))
	return s
}

// refuses waits until daemon m says that it refuses the authority, and why.
func (s *catchUpCluster) refuses(m int, says ...string) {
	s.t.Helper()
	s.await("the refusal", func() bool { return strings.Contains(s.logs[m].String(), normalnode.ErrEarlierData.Error()) })
	if s.serves[m].node.Replication().Installed() {
		s.t.Fatalf("daemon %d installed the authority", m)
	}
	for _, text := range append(says, "WAITING(sequencer-transition)", s.configs[m].VolumeID, "still on the disk") {
		if !strings.Contains(s.logs[m].String(), text) {
			s.t.Errorf("daemon %d does not say %q:\n%s", m, text, s.logs[m])
		}
	}
}

// All three hold data: all refuse, a write is not taken, no byte changes, and
// authority-install does not even write the authority file.
func TestNewAuthorityOverDataOnAllThree(t *testing.T) {
	s := acknowledged(t)
	s.reboot(func(int, string) {})
	var before [3]map[string]string
	for m := range before {
		if before[m] = s.journalFiles(m); len(before[m]) == 0 {
			t.Fatalf("daemon %d has no data", m)
		}
	}
	s.start(retentionServeOptions)
	auth := s.install(0, 1)
	for m := range s.serves {
		s.refuses(m, "origin-v3")
		_, err := s.call(m, clientRoot, fsapi.Command{Operation: fsapi.Getattr, Object: fsapi.ObjectID{Home: uuidN(7), Allocation: uuidN(8)}})
		if err == nil {
			t.Fatalf("daemon %d answered a client", m)
		}
	}
	s.stop()
	for m, c := range s.configs {
		if err := os.Remove(c.AllOriginAuthority); err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		err := Run(t.Context(), install(configName(c), writeSource(t, auth, nil)), &out, &out)
		if !errors.Is(err, normalnode.ErrEarlierData) {
			t.Fatalf("authority-install on %d: %v", m, err)
		}
		if _, err := os.Lstat(c.AllOriginAuthority); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("authority-install wrote the file: %v", err)
		}
		if !maps.Equal(before[m], s.journalFiles(m)) {
			t.Fatalf("daemon %d: the journals changed", m)
		}
	}
}

// One node holds data and the two others are empty, A among them. The one
// refuses, and A, which cannot see that disk, grants nothing without it: the
// volume does not come up empty beside the data.
func TestNewAuthorityOverDataOnOne(t *testing.T) {
	cut := func(t *testing.T, journal string) {
		names, err := filepath.Glob(filepath.Join(journal, "origin-v3", "*", "*", "*", "*", "*", "*", "*", "s00000000000000000001.hfsn"))
		if err != nil || len(names) != 1 {
			t.Fatal(names, err)
		}
		if err := os.Truncate(names[0], 100); err != nil {
			t.Fatal(err)
		}
	}
	for name, test := range map[string]struct {
		holder int
		edit   func(t *testing.T, journal string)
		says   string
	}{
		"the origin":              {2, func(t *testing.T, journal string) { emptied(t, journal, "replica-v3") }, "origin-v3"},
		"a receiver only":         {1, func(t *testing.T, journal string) { emptied(t, journal, "origin-v3") }, "replica-v3"},
		"a damaged first journal": {2, func(t *testing.T, journal string) { emptied(t, journal, "replica-v3"); cut(t, journal) }, "Damaged: origin-v3"},
	} {
		t.Run(name, func(t *testing.T) {
			s := acknowledged(t)
			s.reboot(func(m int, journal string) {
				if m == test.holder {
					test.edit(t, journal)
				} else {
					emptied(t, journal, "origin-v3", "replica-v3")
				}
			})
			before := s.journalFiles(test.holder)
			s.start(retentionServeOptions)
			s.install(0, 1)
			s.refuses(test.holder, test.says)
			other := 3 - test.holder
			s.await("the others", func() bool {
				return s.serves[0].node.Replication().Installed() && s.serves[other].node.Replication().Ready() == nil
			})
			_, err := s.call(other, clientRoot, createCommand(s.root(other), "over it"))
			refused(t, "a write beside the data", err, fsapi.Unavailable)
			s.await("A's report", func() bool {
				log := s.logs[0].String()
				return strings.Contains(log, "BLOCKED(missing-report)") && strings.Contains(log, s.configs[test.holder].NodeID)
			})
			s.stop()
			if !maps.Equal(before, s.journalFiles(test.holder)) {
				t.Fatal("the journals changed")
			}
			for _, m := range []int{0, other} {
				if files := s.journalFiles(m); len(files) != 0 {
					t.Fatalf("daemon %d wrote %d files", m, len(files))
				}
			}
		})
	}
}

// What goes on as before: a volume that was never written takes a new authority,
// also after a restart, and new, empty directories are the way out of a refusal.
func TestNewAuthorityOverNothing(t *testing.T) {
	s := newClientCluster(t)
	s.run(retentionServeOptions) // a lifetime that writes nothing
	s.reboot(func(int, string) {})
	s.run(retentionServeOptions)
	s.must(2, createCommand(s.root(2), "file"))
	s.reboot(func(_ int, journal string) { emptied(t, journal, "") })
	s.run(retentionServeOptions)
	s.must(2, createCommand(s.root(2), "file"))
}

// A restart under the same authority installs it over its own data, as before:
// C and B then wait for a transition, and A goes on with the one that is left.
func TestSameAuthorityAfterARestart(t *testing.T) {
	s := acknowledged(t)
	for _, m := range []int{2, 1} {
		s.stopOne(m)
		s.startOne(m, retentionServeOptions)
		s.await("the same authority", func() bool { return s.serves[m].node.Replication().Installed() })
		if m == 2 {
			s.must(1, createCommand(s.root(1), "while C is away"))
		}
	}
	if err := s.serves[0].node.Replication().FirstWriteWait(); err != nil {
		t.Fatal(err)
	}
}
