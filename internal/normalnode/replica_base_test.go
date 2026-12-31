package normalnode

import (
	"bytes"
	"context"
	"errors"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/recovery/nextview"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/participant"
)

// baseWorld is a startWorld whose authority came of a takeover: it begins with the files of another
// world that ended. The base lies beside the authority file of each node. The way there, with real
// takeovers, is TestAllNodesShowTheSameDataOverTwoTakeovers of internal/daemoncli.
type baseWorld struct {
	*startWorld
	k     *succession
	files [3]*SuccessorFiles
}

func newBaseWorld(t *testing.T, seed uint64) *baseWorld {
	t.Helper()
	x := newInheriting(t, seed)
	limits := simLimits
	limits.Ledger = 1000
	b := &baseWorld{}
	w, disks := overDisksUnder(t, 31000+seed, ClientOptions{ReadTimeout: time.Second, HolderWait: testHolderWait, Retirement: true}, limits, func(w *clientWorld) {
		w.authority.ManifestVersion++
		w.authority.Volumes[0].Epoch++
		w.authority.Volumes[0].Configuration = id(93)
		b.k = &succession{hash: ptHash(t, w.authority), view: x.k.view, limits: limits}
		for i, n := range w.nodes {
			n.r.roles.inherited.Store(b.k)
			b.files[i] = b.filesOf(t, n.launch.Node)
		}
	})
	b.startWorld = &startWorld{viewWorld: overViews(t, w, disks)}
	b.p = w.producerAt(roleA, disks[roleA], 1)
	t.Cleanup(func() { stopProducer(t, b.p) })
	for i, svc := range b.svc {
		svc.takeover = &takeoverStart{successors: b.files[i], answers: b.answers(i)}
	}
	return b
}

// filesOf is what node keeps beside its authority file: the base.
func (w *baseWorld) filesOf(t *testing.T, node record.UUID) *SuccessorFiles {
	t.Helper()
	files, err := NewSuccessorFiles(filepath.Join(t.TempDir(), "authority"), node)
	if err != nil {
		t.Fatal(err)
	}
	var raw bytes.Buffer
	if err := w.k.view.WriteBase(&raw, w.k.hash); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(files.BasePath(w.k.hash), raw.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	return files
}

func (w *baseWorld) answers(i int) *participant.Store {
	w.t.Helper()
	s, err := participant.OpenStore(w.t.Context(), newSyncDisk(w.t), w.authority.Cluster, w.nodes[i].launch.Node)
	if err != nil {
		w.t.Fatal(err)
	}
	w.t.Cleanup(func() { _ = s.Close() })
	return s
}

// Each node rebuilds the slots of a successor's authority over what that one began with, with A's digest.
func TestReplicaViewBehindATakeover(t *testing.T) {
	w := newBaseWorld(t, 7711)
	w.slots(roleC, roleB, roleC)
	for i := range w.svc {
		w.fed(i)
		for slot := uint64(1); slot <= 3; slot++ {
			w.begun(i, slot, nil)
		}
	}
}

// The base has to be the one that this node took, and the one that A's grants name.
func TestReplicaViewRefusesABaseWithoutProof(t *testing.T) {
	w := newBaseWorld(t, 7712)
	w.slots(roleC, roleB)
	w.fed(roleC)
	w.shows(roleC, 2)
	roleState, path := w.nodes[roleC].r.roles, w.files[roleC].BasePath(w.k.hash)
	good, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	other := &succession{hash: w.k.hash, view: otherView(t, 7712), limits: w.k.limits}
	var raw bytes.Buffer
	if err := other.view.WriteBase(&raw, w.k.hash); err != nil {
		t.Fatal(err)
	}
	torn := bytes.Clone(good)
	torn[len(torn)/2] ^= 1
	for _, c := range []struct {
		name string
		took *succession
		disk []byte // nil: no file
		want error
		why  string
	}{
		{"this node took none", nil, good, ErrNoBase, "takeover-base"},
		{"the file is gone", w.k, nil, ErrNoBase, ""},
		{"a bit of it is wrong", w.k, torn, ErrBaseFile, ""},
		{"half of it", w.k, good[:len(good)/2], ErrBaseFile, ""},
		{"another whole one on the disk", w.k, raw.Bytes(), ErrBaseFile, "this node took"},
		{"another whole one, also in memory", other, raw.Bytes(), fsapi.Stale, ""}, // A's grants name other files
	} {
		roleState.inherited.Store(c.took)
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
		if c.disk != nil {
			if err := os.WriteFile(path, c.disk, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		s, _, err := w.svc[roleC].replicaView(t.Context(), 2)
		if s != nil || !errors.Is(err, c.want) || !strings.Contains(err.Error(), c.why) {
			t.Errorf("%s: %v, %v; want %v (%s)", c.name, s != nil, err, c.want, c.why)
		}
		w.unused(roleC)
		if err := os.WriteFile(path, good, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	roleState.inherited.Store(w.k)
	w.shows(roleC, 2)
}

// otherView is a view of the same volume as newInheriting has, of another history.
func otherView(t *testing.T, seed uint64) *nextview.View {
	t.Helper()
	w := newLastWorld(t, seed)
	w.more(3)
	w.net.settle()
	return built(t, w.input(w.surveyed(), nil))
}

// A node that only keeps copies hears from A that a slot is published only with the grant of the next.
func TestReplicaViewOfANodeThatOnlyKeepsCopies(t *testing.T) {
	w := newBaseWorld(t, 7713)
	w.nodes[roleB].r.copies.Store(&w.k.hash)
	w.slots(roleC, roleC)
	w.fed(roleB)
	w.shows(roleB, 1)
	w.refuses(roleB, 2, errViewBehind, "from A's next one")
	w.slots(roleC)
	w.fed(roleB)
	w.shows(roleB, 2)
	w.shows(roleB, 1)
	w.refuses(roleB, 3, errViewBehind, "from A's next one")
}

// A takeover that begins ends an inspection at once, and none begins after it.
func TestATakeoverEndsAnInspection(t *testing.T) {
	for _, c := range []struct {
		name   string
		begins func(w *baseWorld, floor *toggleFloor, answers *participant.Store)
	}{
		{"the authority is closed", func(_ *baseWorld, floor *toggleFloor, _ *participant.Store) { floor.closed.Store(true) }},
		{"the answers are not known", func(w *baseWorld, _ *toggleFloor, answers *participant.Store) {
			if err := answers.Close(); err != nil {
				w.t.Fatal(err)
			}
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := newBaseWorld(t, 7714)
			w.slots(roleC, roleB)
			w.fed(roleC)
			svc, floor := w.svc[roleC], &toggleFloor{}
			if err := svc.repl.auth.SetPromiseFloor(floor); err != nil {
				t.Fatal(err)
			}
			w.begun(roleC, 2, nil)
			reads := make(chan struct{})
			svc.viewer = func(ctx context.Context, _ uint64) (*logicalview.Store, record.SelectedRef, error) {
				close(reads)
				<-ctx.Done()
				return nil, record.SelectedRef{}, context.Cause(ctx)
			}
			done := make(chan error, 1)
			go func() {
				got, err := svc.InspectReplica(context.WithoutCancel(t.Context()), w.volume(), 2)
				if got != (ReplicaInspection{}) {
					err = errors.New("it gave a digest")
				}
				done <- err
			}()
			<-reads
			c.begins(w, floor, svc.takeover.answers)
			select {
			case err := <-done:
				if !errors.Is(err, ErrNotReady) || !strings.Contains(err.Error(), "a takeover of this authority began") {
					t.Fatal(err)
				}
			case <-time.After(10 * time.Second):
				t.Fatal("the inspection goes on")
			}
			svc.viewer = nil
			if got, err := svc.InspectReplica(t.Context(), w.volume(), 2); got != (ReplicaInspection{}) || !errors.Is(err, ErrNotReady) {
				t.Fatalf("one more: %+v, %v", got, err)
			}
			w.unused(roleC)
		})
	}
}

// Only the kept activation of exactly this authority says which ones it came of.
func TestCheckpointsOfTheLineageAreNoDoubt(t *testing.T) {
	w := newBaseWorld(t, 7715)
	a, hash, _, _ := w.nodes[roleC].r.installedAt()
	before, other := record.Hash{1}, record.Hash{2}
	run := &viewRun{c: w.svc[roleC], a: a, hash: hash}
	keeps := func(of record.Hash) {
		t.Helper()
		raw, err := record.EncodeSeenActivation(record.SeenActivation{Attempt: id(5), Authority: of, Manifest: record.Hash{6}, Revision: 1,
			Sequencer: a.Sequencer, Partner: a.OwnerPartner, Lineage: []record.Hash{before}})
		if err == nil {
			err = w.files[roleC].writeActivation(raw)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	if run.cameAfter(before) {
		t.Fatal("without a kept activation")
	}
	keeps(hash)
	if !run.cameAfter(before) || run.cameAfter(other) || run.cameAfter(hash) {
		t.Fatal("the lineage is not the one that is kept")
	}
	keeps(other)
	if run.cameAfter(before) {
		t.Fatal("the activation of another authority counts")
	}
}
