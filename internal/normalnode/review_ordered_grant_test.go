package normalnode

import (
	"context"
	"encoding/hex"
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/promise"
	"git.buetow.org/homelabfs/internal/vfs"
)

// The activation-only read always succeeds. Count any fallback to it,
// including after a failed observation containing otherwise valid values.
type reviewOrderedReader struct {
	*restartActivations
	grant   coord.Allocation
	reads   int
	during  func()
	failure error
}

func (r *reviewOrderedReader) GetGrant(context.Context, record.UUID) (coord.Allocation, error) {
	return r.grant, nil
}

func (r *reviewOrderedReader) Observe(_ context.Context, volume record.UUID) (coord.Observation, error) {
	r.reads++
	if volume != r.grant.Grant.Volume {
		return coord.Observation{}, coord.ErrNotFound
	}
	o := coord.Observation{Store: 17, Grant: &r.grant, Activation: &r.record}
	if r.during != nil {
		r.during()
	}
	return o, r.failure
}

type reviewGrantWorld struct {
	RestartSessions
	a      record.NormalAuthority
	hash   record.Hash
	origin record.UUID
	reader *reviewOrderedReader
}

func reviewOrderedWorld(t *testing.T, counter bool) reviewGrantWorld {
	t.Helper()
	w := newSimWorld(t, 99279)
	w.authority.Volumes[0].Epoch = 3
	a, v := w.authority, w.authority.Volumes[0]
	h, err := record.NormalAuthorityHash(a)
	if err != nil {
		t.Fatal(err)
	}
	r := &reviewOrderedReader{restartActivations: hintReader(a)}
	act := &r.record.Activation
	act.Volume, act.Authority = v.Volume, hex.EncodeToString(h[:])
	act.Sequencer, act.Partner = coord.Launch(a.Sequencer), coord.Launch(a.OwnerPartner)
	act.Lineage = []string{hex.EncodeToString(a.FenceLineage[0][:])}
	r.grant = coord.Allocation{Revision: r.record.Revision, Grant: coord.Grant{
		Format: 1, Cluster: a.Cluster, Volume: v.Volume, Owner: a.Sequencer.Node, Incarnation: a.Sequencer.Incarnation,
		PolicyRevision: 7, History: cluster.History{Generation: a.RecoveryGeneration, Configuration: v.Configuration, Epoch: v.Epoch, CoordinatorTerm: 6},
	}}
	n := &Node{repl: w.nodes[roleB].r}
	root, err := vfs.NewSimulator(vfs.Config{})
	if err != nil {
		t.Fatal(err)
	}
	o := &PromiseOptions{Generation: a.RecoveryGeneration, Grants: r, root: root}
	if !counter {
		o.Grants = &noGrant{}
	}
	if err := n.startPromises(t.Context(), "", a.Cluster, o); err != nil {
		t.Fatal(err)
	}
	if counter && !errors.Is(n.promiseStartup(t.Context(), a), ErrPromiseStartup) {
		t.Fatal("new counter must first enter recovery-only")
	}
	if err := n.promiseStartup(t.Context(), a); err != nil {
		t.Fatal(err)
	}
	w.installBare()
	return reviewGrantWorld{RestartSessions{Node: n}, a, h, w.nodes[roleC].launch.Node, r}
}

func (w reviewGrantWorld) check(t *testing.T, ctx context.Context) error {
	t.Helper()
	n := w.reader.reads
	err := w.CheckActivation(ctx, w.reader, w.hash, w.origin)
	if w.reader.reads != n+1 || len(w.reader.seen) != 0 {
		t.Fatalf("observations %d, activation-only reads %v", w.reader.reads-n, w.reader.seen)
	}
	return err
}

func TestReviewOrderedGrantNoFallback(t *testing.T) {
	w := reviewOrderedWorld(t, true)
	for _, failure := range []error{coord.ErrUnavailable, coord.ErrDenied, coord.ErrNotFound, nil} {
		w.reader.failure = failure
		if err := w.check(t, t.Context()); !errors.Is(err, failure) {
			t.Fatalf("observation error %v became %v", failure, err)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	w.reader.during = cancel
	if err := w.check(t, ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("ignored cancellation during observation, %v", err)
	}
}

func TestReviewOrderedGrantNoLocalCounter(t *testing.T) {
	w := reviewOrderedWorld(t, false)
	if err := w.check(t, t.Context()); err == nil {
		t.Fatal("coordinator evidence replaced the missing P3 counter")
	}
}

func TestReviewOrderedGrantReinstallation(t *testing.T) {
	w := reviewOrderedWorld(t, true)
	w.reader.during = func() {
		if err := w.Node.repl.Install(w.a); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.check(t, t.Context()); err == nil {
		t.Fatal("observation survived a second installation of identical bytes")
	}
}

// A valid promise arrives at the exact P3 counters while Observe is in
// progress. The authority is still open at this epoch and its grant still
// matches. Only the explicit no-promise rule refuses this combination.
func TestReviewOrderedGrantEqualPromise(t *testing.T) {
	w := reviewOrderedWorld(t, true)
	pred := w.a
	pred.Volumes = []record.NormalVolume{w.a.Volumes[0]}
	pred.Volumes[0].Epoch--
	ph, err := record.NormalAuthorityHash(pred)
	if err != nil {
		t.Fatal(err)
	}
	h := w.reader.grant.Grant.History
	p := record.TransitionPromise{Transition: id(94), PredecessorAuthority: ph, RegistryRevision: pred.RegistryRevision,
		Epoch: h.Epoch, Term: h.CoordinatorTerm, Exclusions: []record.NormalRef{{
			Stream: originStream(pred, pred.Sequencer.Node, id(91)), Sequence: 1, Creator: pred.Sequencer,
			Kind: record.NormalCloseKind, SHA256: record.Hash{1},
		}}}
	w.reader.during = func() {
		got, err := w.Node.Promises().Promise(t.Context(), pred, p, w.reader)
		if err != nil || got.Outcome != promise.Accepted {
			t.Fatalf("expected a stored promise, %v %v", got, err)
		}
		if _, _, ok := w.Candidate(); !ok {
			t.Fatal("need the same installed candidate after the promise")
		}
	}
	if err := w.check(t, t.Context()); err == nil {
		t.Fatal("accepted exact counters despite the new promise")
	}
}
