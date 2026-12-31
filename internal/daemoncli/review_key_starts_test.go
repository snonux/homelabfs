//go:build linux

package daemoncli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/normalnode"
)

// withStarts has a volume with agreed starts at each node.
func withStarts(t *testing.T) *txnCluster {
	t.Helper()
	s := newTxnCluster(t)
	s.run(retentionServeOptions)
	s.register()
	file := s.must(1, createCommand(s.root(1), "a")).Attr.Object
	for n := range 100 {
		s.await("a write", func() bool {
			_, err := s.call(1+n%2, clientRoot, fsapi.Command{Operation: fsapi.Write, Object: file, Data: []byte("y")})
			return err == nil
		})
	}
	return s
}

// C starts again within its authority, whose starts it keeps: that is no strange start, so C takes the authority as it did before.
func TestReviewKeyCAgainBesideItsOwnStarts(t *testing.T) {
	s := withStarts(t)
	s.stopOne(2)
	from := s.configs[2]
	s.configs[2].ControlDir = filepath.Join(shortBase(t), "control")
	s.configs[2].AllOriginAuthority = filepath.Join(s.configs[2].ControlDir, "authority")
	copyControl(t, from.ControlDir, s.configs[2].ControlDir)
	writeAllOrigin(t, configName(s.configs[2]), s.configs[2])
	if err := normalnode.InstallAuthorityFile(s.configs[2].AllOriginAuthority, s.auth); err != nil {
		t.Fatal(err)
	}
	kept, _ := filepath.Glob(filepath.Join(s.configs[2].ControlDir, "transactions", "starts", "digests", "*"))
	if len(kept) == 0 {
		t.Fatal("C keeps no start")
	}
	s.startOne(2, retentionServeOptions)
	want, err := record.NormalAuthorityHash(s.auth)
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := s.serves[2].node.InstallAuthority(); err != nil || !ok {
		t.Errorf("C does not take its own authority %x: %v, %v", want[:4], ok, err)
	}
	s.stop()
}

// Any one node with new journals under a new authority names its old starts. New control directories begin a volume that goes on.
func TestReviewKeyNewJournalsOfOneNode(t *testing.T) {
	for one := range 3 {
		s := withStarts(t)
		s.again(record.RunsManifest(), func(m int, journal string) {
			if m != one { // as if they never had any
				if err := os.RemoveAll(filepath.Join(filepath.Dir(journal), "transactions")); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.RemoveAll(journal); err != nil {
				t.Fatal(err)
			}
		})
		if s.grants(1500 * time.Millisecond) {
			t.Errorf("node %d: A grants writes", one)
		}
		for m := range s.logs {
			if said := strings.Contains(s.logs[m].String(), "keeps a start of the earlier authority"); said != (m == one) {
				t.Errorf("node %d of %d says it: %v", m, one, said)
			}
		}
		s.stop()
	}
}
