//go:build linux

package daemoncli

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/recovery/transition"
	"git.buetow.org/homelabfs/internal/vfs"
)

// countedRoot counts the looks at the attempt logs that go through the disk of the controller.
type countedRoot struct {
	participant.Root
	looks atomic.Int64
}

func (r *countedRoot) OpenDir(ctx context.Context, name string) (vfs.Dir, error) {
	if strings.HasPrefix(name, transition.Directory+"/") {
		r.looks.Add(1)
	}
	return r.Root.OpenDir(ctx, name)
}

// What a daemon tells of launches comes from the two logs of its controller, through the stores that write them, and B hears it from C. If a person moves
// the attempt log away, the log of the asks still has the pair.
func TestFactsComeFromTheLogsOfTheController(t *testing.T) {
	l := newCommandLab(t)
	root, opts := &countedRoot{}, released()
	opts.takeoverSeams.disk = func(r participant.Root) participant.Root { root.Root = r; return root }
	l.up(released())
	l.stopOne(2)
	l.startOne(2, opts)
	control := l.serves[2].takeover
	id := l.serves[2].node.Identity()
	self := record.Launch{Node: id.Node, Incarnation: id.Incarnation}
	lost, told := record.Launch{Node: nodeOf(t, l.configs[1]), Incarnation: uuidN(61)}, record.Launch{Node: nodeOf(t, l.configs[0]), Incarnation: uuidN(62)}
	x, volumes, authorities := uuidN(80), []record.UUID{uuidN(7)}, []record.Hash{l.hash}
	if _, err := control.attempts.Create(t.Context(), x, self, transition.AttemptHeader{Trigger: transition.TriggerSequencer, Members: volumes, Predecessors: authorities}, lost, self); err != nil {
		t.Fatal(err)
	}
	asks := control.asks.Load()
	if err := asks.Found(t.Context(), x, participant.AskFound{Controller: self, Revision: 1, Trigger: transition.TriggerSequencer, Members: volumes, Predecessors: authorities,
		Pair: [2]record.Launch{lost, self}, Activations: []uint64{1}}); err != nil {
		t.Fatal(err)
	}
	if err := asks.StoreTold(t.Context(), x, []record.Launch{told}); err != nil {
		t.Fatal(err)
	}
	before := root.looks.Load()
	is := func(when string) {
		t.Helper()
		for _, from := range []int{1, 2} {
			f, err := l.facts(from, 2)
			if err != nil || !slices.Contains(f.Launches, lost) || !slices.Contains(f.Launches, told) || !slices.Contains(f.Launches, self) {
				t.Fatalf("%s, asked by daemon %d: %v, %v", when, from, f.Launches, err)
			}
		}
	}
	is("both logs")
	if root.looks.Load() == before {
		t.Fatal("the facts read the logs beside the store that writes them")
	}
	at := filepath.Join(l.configs[2].ControlDir, transition.Directory, id.Cluster.String(), "attempts", x.String())
	if err := os.Rename(at, filepath.Join(t.TempDir(), "kept")); err != nil {
		t.Fatal(err)
	}
	is("the log of the asks alone")
}

// A question that comes before the controller has opened its logs is an error, so a wait. If the log of the asks could not be opened, the
// disk is read, as a person may have moved the damage away; nobody has to give a command first.
func TestFactsBesideALogThatIsNotOpen(t *testing.T) {
	s := aloneWithRights(t)
	c := s.configs[0]
	ask := (&replicationServe{}).begunHere(c)
	if _, err := ask(t.Context(), uuidN(7), record.Hash{1}); err == nil || !strings.Contains(err.Error(), "not opened its logs yet") {
		t.Fatal(err)
	}
	bad := filepath.Join(c.ControlDir, "asks-v1", uuidN(1).String(), uuidN(60).String())
	if err := os.MkdirAll(bad, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bad, "a00000000000000000001.hfsnask"), []byte("no record"), 0o600); err != nil {
		t.Fatal(err)
	}
	s.startOne(0, takeoverOptions())
	defer s.stopOne(0)
	ask = s.serves[0].begunHere(c)
	if _, err := ask(t.Context(), uuidN(7), record.Hash{1}); err == nil || !strings.Contains(err.Error(), "asks-v1/") {
		t.Fatal(err)
	}
	if err := os.RemoveAll(bad); err != nil {
		t.Fatal(err)
	}
	if got, err := ask(t.Context(), uuidN(7), record.Hash{1}); err != nil || len(got) != 0 {
		t.Fatal(got, err)
	}
	c.AllOriginTakeoverEtcdCert = ""
	if s.serves[0].begunHere(c) != nil {
		t.Fatal("a daemon without a controller has nobody to ask")
	}
}
