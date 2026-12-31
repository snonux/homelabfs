package normalnode

import (
	"errors"
	"os"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/recovery/rollback"
	"git.buetow.org/homelabfs/internal/vfs"
)

// The first frames under a rollback at C: its copy of A's journal and its own journal. A look at the disk that goes on beside them is thrown away,
// also one that began between the two: it would find copies, and no journal of this node.
func TestNoLookGoesOnBesideTheFirstFrames(t *testing.T) {
	u := newUnopened(t)
	dir := t.TempDir()
	u.must(os.Chmod(dir, 0o700))
	root, err := vfs.NewOS(t.Context(), dir)
	u.must(err)
	t.Cleanup(func() { _ = root.Close() })
	copied, own := false, false
	disk := &reviewT3Disk{Backend: root}
	disk.look = func(name string) error {
		copied, own = copied || strings.HasPrefix(name, "replica-"), own || strings.HasPrefix(name, "origin-")
		if _, still := u.c.still(); still {
			t.Errorf("a look can begin at %s", name)
		}
		return nil
	}
	journals := NewSharedJournals(disk, trimLimits)
	n := &Node{journal: disk, repl: &Replication{local: u.n.repl.local, roles: &roleState{cfg: RoleConfig{Journals: journals, Journal: id(61)}}}}
	n.catchUp.Store(u.c)
	before, still := u.c.still()
	if !still {
		t.Fatal("somebody writes before the test")
	}
	start := rollback.Start{Open: ownFrameOf(t, u.a, 1, u.auth.Sequencer), Loss: ownFrameOf(t, u.a, 2, u.auth.Sequencer)}
	u.must(n.writesStart(t.Context(), u.auth, start))
	now, still := u.c.still()
	if !copied || !own || !still || now.rounds != before.rounds+1 {
		t.Fatalf("copied %v, own %v, still %v, %d rounds and before %d", copied, own, still, now.rounds, before.rounds)
	}
	streams, err := segment.OriginStreams(t.Context(), disk, u.auth.Cluster, u.own.Volume, id(2))
	if u.must(err); !slices.Contains(streams, u.own) {
		t.Fatal(streams)
	}

	disk.look = func(name string) error { // the copy is made, and the own journal fails
		if strings.HasPrefix(name, "origin-") {
			return errors.New("the disk fails")
		}
		return nil
	}
	u.must(os.RemoveAll(dir + "/origin-v3"))
	n.repl.roles.cfg.Journals = NewSharedJournals(disk, trimLimits)
	if err := n.writesStart(t.Context(), u.auth, start); err == nil {
		t.Fatal("no error of the own journal")
	}
	if _, still := u.c.still(); !still {
		t.Error("the mark stays after an error")
	}
}
