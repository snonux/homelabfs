//go:build linux

package daemoncli

// Transactions on a volume whose files end with their last name (docs/spec/Transactions/22-removed-files.md): three real daemons with
// the small view of a lab volume, which without the rule is full for good after some 45 files that were removed or replaced.

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/vfs"
)

func endsNames(c *Config) { c.AllOriginNamelessEnd = true }

// fits is must for a change that the view may have no room for until the nodes agree on the next start.
func (s *txnCluster) fits(m int, c fsapi.Command) (r fsapi.Result) {
	s.t.Helper()
	s.await("room for a change", func() bool {
		var err error
		r, err = s.call(m, clientRoot, c)
		if err != nil && !errors.Is(err, fsapi.Unavailable) && !inDoubt(err) {
			s.tells()
			s.t.Fatal(err)
		}
		return err == nil
	})
	return r
}

// saves is rounds of an editor: daemon m makes a file and writes it, and a transaction puts it where the document is. Then another file is
// made at the same daemon, replaces one by the client's own RENAME, and is removed. Three files end in each round, and the IDs of the
// documents that ended come back.
func (s *txnCluster) saves(m, rounds int, name string) (ended []fsapi.ObjectID) {
	s.t.Helper()
	root := s.root(m)
	find := fsapi.Command{Operation: fsapi.Lookup, Unreferenced: true, Parent: root, Name: name}
	s.replacement = fsapi.Replace
	defer func() { s.replacement = 0 }()
	for n := range rounds {
		body := []byte(name + " " + itoa(n) + strings.Repeat(" ", 200))
		if was, err := s.call(m, clientRoot, find); err == nil {
			ended = append(ended, was.Attr.Object)
		}
		made := s.fits(m, createCommand(root, ".tmp")).Attr.Object
		s.fits(m, fsapi.Command{Operation: fsapi.Write, Object: made, Data: body})
		if out := s.rename(".tmp", name); out.State != fsapi.Committed {
			s.tells()
			s.t.Fatalf("round %d: %+v", n, out)
		}
		if got := s.fits(m, find).Attr.Object; got != made {
			s.t.Fatalf("round %d: %s is %v, and not the new file %v", n, name, got, made)
		}
		for range 2 {
			s.fits(m, createCommand(root, "a"+itoa(n%2)))
			s.fits(m, fsapi.Command{Operation: fsapi.RenameOp, Parent: root, Name: "a" + itoa(n%2), Destination: root, DestinationMount: root.Home, NewName: "b"})
		}
		s.fits(m, fsapi.Command{Operation: fsapi.Unlink, Parent: root, Name: "b"})
	}
	return ended
}

// gone: no daemon of these has one of the files any more.
func (s *txnCluster) gone(ended []fsapi.ObjectID, nodes ...int) {
	s.t.Helper()
	for _, m := range nodes {
		for _, file := range ended {
			if _, err := s.call(m, clientRoot, fsapi.Command{Operation: fsapi.Read, Object: file, Size: 8}); !errors.Is(err, fsapi.NotFound) {
				s.t.Fatalf("daemon %d reads a file that ended: %v", m, err)
			}
		}
	}
}

// Far more files end than the volume has room for.
func TestTransactionsGiveBackTheRoomOfRemovedFiles(t *testing.T) {
	s := newTxnCluster(t)
	for m := range s.configs {
		endsNames(&s.configs[m])
		writeAllOrigin(t, configName(s.configs[m]), s.configs[m])
	}
	s.settings = record.RunsNamelessManifest()
	s.run(txnServeOptions())
	s.register()
	ended := append(s.saves(1, 20, "document"), s.saves(2, 20, "document")...)
	if len(ended) != 39 {
		t.Fatalf("%d documents ended", len(ended))
	}
	// Each has the ID of the operation that made it, and those of one daemon are one row (part 23).
	for i, file := range ended[1:] {
		a, b := ended[i].Allocation, file.Allocation
		if same := [10]byte(a[:]) == [10]byte(b[:]); same != (i != 19) || same && bytes.Compare(a[:], b[:]) >= 0 {
			t.Errorf("document %d is %v, and the next one %v", i, a, b)
		}
	}
	// A counts the answers that it has in memory: of each change since it began, or fewer once all agreed on a start. Of the objects it counts only those that are there.
	use, _, ok := s.serves[0].node.Replication().Ledger()
	if !ok || use.IDs == 0 || use.IDs > 7*40+40 || use.Objects > 4 {
		t.Errorf("after 40 rounds: %+v, %t", use, ok)
	}
	s.gone(ended, 1, 2)
	s.shows(2, "document", "document 19"+strings.Repeat(" ", 89))
	s.stop()
}

// The same over a takeover: the successor replays by the same rule, answers what was decided before, and the room comes back there too.
func TestATakeoverKeepsTheRoomOfRemovedFiles(t *testing.T) {
	l := newTxnLabWith(t, endsNames)
	x := l.x
	ended := append(x.saves(1, 12, "document"), x.saves(2, 12, "document")...)
	x.file(1, "one", "of B")
	first := l.moves("one", "two")
	number := x.number
	l.stopOne(0)
	attempt := l.begins(2)
	l.approves(l.waitsForAPerson(), attempt)
	l.takenOver(attempt)
	x.register()
	l.repeats(number, "one", "two", first)
	x.shows(2, "two", "of B")
	ended = append(ended, x.saves(2, 30, "document")...)
	if len(ended) != 53 {
		t.Fatalf("%d documents ended", len(ended))
	}
	// B began with the highest of each row, so nothing counts there but what came since, and each answer of it stays while the lost node is away.
	use, _, ok := x.serves[1].node.Replication().Ledger()
	if !ok || use.IDs < 7*30 || use.IDs > 7*30+40 {
		t.Errorf("after 30 rounds behind the takeover: %+v, %t", use, ok)
	}
	x.gone(ended, 2)
	x.shows(2, "document", "document 29"+strings.Repeat(" ", 89))
}

// More changes than A has room for answers go through, as each answer goes once every node has it: the limit is for what nobody has yet
// (docs/spec/Transactions/23-no-end-of-the-ledger.md, item 5). Then a takeover, and the same once the lost node is back.
func TestChangesBeyondTheRoomForAnswers(t *testing.T) {
	const limit = 150
	l := newTxnLabWith(t, endsNames, func(o *serveOptions) {
		assemble := o.assemble
		o.assemble = func(c Config, store *vfs.OS, r *normalnode.ReplicationConfig) {
			if assemble != nil {
				assemble(c, store, r)
			}
			r.Roles.Limits.Ledger = limit
		}
	})
	x := l.x
	room := func(m, made int) {
		t.Helper()
		use, _, ok := x.serves[m].node.Replication().Ledger()
		if t.Logf("daemon %d after %d changes: %+v", m, made, use); !ok || use.Limit != limit || use.IDs >= limit {
			t.Errorf("%+v, %t", use, ok)
		}
	}
	x.saves(1, 15, "document")
	x.saves(2, 15, "document")
	room(0, 30*7)
	second, copied := l.comesBack()
	x.at = 1
	x.register()
	x.saves(2, 12, "document") // the lost node says nothing, so each answer stays
	if use, _, ok := x.serves[1].node.Replication().Ledger(); !ok || use.IDs < 12*7 {
		t.Errorf("without the lost node: %+v, %t", use, ok)
	}
	for _, name := range copied {
		l.brings(name)
	}
	l.p.startsOnCopy(0)
	l.p.await("A under the successor", func() bool { return l.follows(second) })
	x.saves(2, 30, "document")
	room(1, 42*7)
	x.shows(2, "document", "document 29"+strings.Repeat(" ", 89))
}

// More changes than the old end of a volume, with the daemon's own limits and trims, then a takeover and more of them. What the three daemons have
// in memory and on a disk does not grow with them.
func TestAVolumeGoesOnBehindItsOldEnd(t *testing.T) {
	if os.Getenv("HFS_LONG_CHANGES") == "" {
		t.Skip("HFS_LONG_CHANGES=1 runs it: over an hour, with -timeout 110m")
	}
	const changes, looks = ledgerLimit + 1000, 8
	l := newTxnLabWith(t, endsNames, func(o *serveOptions) { o.trimPause, o.journals = 0, segment.OriginLimits{} })
	x := l.x
	var heap [looks]uint64
	look := func(n int) uint64 {
		runtime.GC()
		var m runtime.MemStats
		runtime.ReadMemStats(&m)
		var disk int64
		_ = filepath.WalkDir(l.configs[1].ControlDir, func(_ string, e fs.DirEntry, err error) error {
			if err == nil && !e.IsDir() {
				if info, err := e.Info(); err == nil {
					disk += info.Size()
				}
			}
			return nil //nolint:nilerr // a trim takes files away meanwhile
		})
		use, _, _ := x.serves[x.at].node.Replication().Ledger()
		t.Logf("after %d changes: heap of the three %d KiB, disk of B %d KiB, %+v", n, m.HeapAlloc>>10, disk>>10, use)
		return m.HeapAlloc
	}
	save := func(m, n int) { // three changes
		root, tmp := x.root(m), ".tmp"+itoa(m)
		made := x.fits(m, createCommand(root, tmp)).Attr.Object
		x.fits(m, fsapi.Command{Operation: fsapi.Write, Object: made, Data: []byte("save " + itoa(n))})
		if n%50 == 0 {
			x.replacement = fsapi.Replace
			if out := x.rename(tmp, "document"); out.State != fsapi.Committed {
				t.Fatalf("save %d: %+v", n, out)
			}
			x.replacement = 0
			return
		}
		x.fits(m, fsapi.Command{Operation: fsapi.RenameOp, Parent: root, Name: tmp, Destination: root, DestinationMount: root.Home, NewName: "document"})
	}
	began, at := time.Now(), 0
	for n := range changes / 3 {
		if n == at*(changes/3)/looks {
			heap[at] = look(3 * n)
			at++
		}
		save(1+n%2, n)
	}
	t.Logf("%d changes in %v", changes, time.Since(began))
	if heap[looks-1] > heap[2]+heap[2]/2+8<<20 {
		t.Errorf("the memory grows: %v", heap)
	}
	l.comesBack()
	x.at = 1
	x.register()
	for n := range 20 {
		save(2, n)
	}
	look(60)
	if got := x.fits(2, fsapi.Command{Operation: fsapi.Lookup, Unreferenced: true, Parent: x.root(2), Name: "document"}); got.Attr.Object == (fsapi.ObjectID{}) {
		t.Error("no document")
	}
}
