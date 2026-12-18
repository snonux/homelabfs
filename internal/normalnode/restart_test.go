package normalnode

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery"
)

// restartAuthority writes an authority naming node id(2) (setup's node) as
// A with an earlier incarnation, or naming it as no A or B with asA false.
func restartAuthority(t *testing.T, cfg Config, asA bool) (string, record.NormalAuthority) {
	t.Helper()
	ids := []fsapi.UUID{id(2), id(3), id(4)}
	a := record.NormalAuthority{Cluster: id(1), Registry: id(10), RegistryRevision: 1, RecoveryGeneration: id(11), Closure: id(12), ManifestVersion: 1, Admitted: ids,
		Volumes:   []record.NormalVolume{{Volume: id(13), Generation: id(14), Configuration: id(15), Epoch: 1, Replicas: ids}},
		Sequencer: record.Launch{Node: id(3), Incarnation: id(30)}, OwnerPartner: record.Launch{Node: id(4), Incarnation: id(40)}, FenceLineage: []record.Hash{{1}}}
	if asA {
		a.Sequencer = record.Launch{Node: id(2), Incarnation: id(20)}
	}
	raw, err := record.EncodeNormalAuthority(a)
	if err != nil {
		t.Fatal(err)
	}
	name := filepath.Join(t.TempDir(), "authority")
	if err := os.WriteFile(name, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	return name, a
}

// restartNode starts setup's node with the authority file and, when gated,
// readiness gating.
func restartNode(t *testing.T, asA, gated bool) (*Node, record.NormalAuthority) {
	t.Helper()
	cfg, _ := setup(t)
	file, a := restartAuthority(t, cfg, asA)
	cfg.Replication = ReplicationConfig{Enabled: true, AuthorityFile: file}
	if gated {
		cfg.Replication.Readiness = &ReadinessOptions{}
	}
	n, err := Start(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = n.Close() })
	return n, a
}

// fakeRestart is a fail-closed collaborator set: no revocation, no local
// proof (WAITING(exclusion)), and an error past EXCLUDING. local runs
// inside Excluder.Local.
type fakeRestart struct {
	streams  []record.OriginStream
	previous record.Launch
	intents  []recovery.Phase
	local    func()
}

func (f *fakeRestart) config() RestartConfig {
	return RestartConfig{Excluder: f, Discovery: f, Disk: f, Sequencer: f, Frontend: f, Store: f, Observed: func() record.Time { return record.Time{Seconds: 1} },
		Streams: func(_ context.Context, a record.NormalAuthority, previous record.Launch) ([]record.OriginStream, error) {
			f.previous = previous
			return f.streams, nil
		}}
}

var errFakeUnwired = errors.New("not wired")

func (f *fakeRestart) Revoke(context.Context, []record.UUID) ([]record.Launch, error) {
	return nil, nil
}
func (f *fakeRestart) Local(context.Context) (recovery.LocalFacts, bool, error) {
	if f.local != nil {
		f.local()
	}
	return recovery.LocalFacts{}, false, nil
}
func (f *fakeRestart) Discover(context.Context) (recovery.Discovered, error) {
	return recovery.Discovered{}, errFakeUnwired
}
func (f *fakeRestart) Scan(context.Context, record.OriginStream) (recovery.Scan, error) {
	return recovery.Scan{}, errFakeUnwired
}
func (f *fakeRestart) Release(context.Context, record.OriginStream, record.TornTail) error {
	return errFakeUnwired
}
func (f *fakeRestart) Append(context.Context, record.OriginStream, []byte) (record.NormalRef, error) {
	return record.NormalRef{}, errFakeUnwired
}
func (f *fakeRestart) Reconcile(context.Context, recovery.Submission) (recovery.Sealed, error) {
	return recovery.Sealed{}, errFakeUnwired
}
func (f *fakeRestart) Register(context.Context, record.Launch) error { return errFakeUnwired }
func (f *fakeRestart) Intent(_ context.Context, _ record.UUID, p recovery.Phase) error {
	f.intents = append(f.intents, p)
	return nil
}

func restartStreams(a record.NormalAuthority) []record.OriginStream {
	v := a.Volumes[0]
	return []record.OriginStream{{Cluster: a.Cluster, Volume: v.Volume, Generation: v.Generation, Configuration: v.Configuration, Epoch: v.Epoch, Origin: id(2), Journal: id(50)}}
}

// A restarted A (the installed authority names its earlier incarnation)
// runs the machine through Replication's gate: the pass stops at
// WAITING(exclusion), reported under the installed hash, and the gate stays
// closed.
func TestRunRestartReportsExclusionWaiting(t *testing.T) {
	n, a := restartNode(t, true, true)
	f := &fakeRestart{streams: restartStreams(a)}
	s, err := n.RunRestart(t.Context(), f.config())
	if err != nil {
		t.Fatal(err)
	}
	want := recovery.Status{Closure: a.Closure, Phase: recovery.Excluding, Hold: recovery.Waiting, Reason: recovery.ReasonExclusion}
	if s != want || f.previous != a.Sequencer || !slices.Equal(f.intents, []recovery.Phase{recovery.Excluding}) {
		t.Fatalf("restart pass: %+v (want %+v), previous %v, intents %v", s, want, f.previous, f.intents)
	}
	if got, known := n.Readiness().Status(a.Closure); !known || got != want {
		t.Fatalf("gate status %+v %v", got, known)
	}
	_, hash, _ := n.Replication().InstalledAuthority()
	if n.Readiness().ServingReady(a.Closure, hash) || !errors.Is(n.Replication().Ready(), ErrNotReady) {
		t.Fatal("restart pass opened the gate")
	}
}

// Refusals: no gating; no restart (the authority names this node as
// neither A nor B, or nothing is installed); no stream lister; no streams
// (recovery.New). None reports a status.
func TestRunRestartRefusals(t *testing.T) {
	off, a := restartNode(t, true, false)
	f := &fakeRestart{streams: restartStreams(a)}
	if _, err := off.RunRestart(t.Context(), f.config()); !errors.Is(err, errReadinessOff) {
		t.Fatalf("ungated: %v", err)
	}
	other, a := restartNode(t, false, true)
	if _, err := other.RunRestart(t.Context(), f.config()); !errors.Is(err, ErrNoRestart) {
		t.Fatalf("not named as A or B: %v", err)
	}
	if _, known := other.Readiness().Status(a.Closure); known {
		t.Fatal("a refused restart reported a status")
	}
	n, a := restartNode(t, true, true)
	c := f.config()
	c.Streams = nil
	if _, err := n.RunRestart(t.Context(), c); err == nil {
		t.Fatal("restart without a stream lister")
	}
	empty := &fakeRestart{}
	if _, err := n.RunRestart(t.Context(), empty.config()); err == nil {
		t.Fatal("restart without streams")
	}
	if _, known := n.Readiness().Status(a.Closure); known {
		t.Fatal("a refused restart reported a status")
	}
	// The authority naming this lifetime itself is a first start, not a
	// restart.
	me := n.lifetime.Identity()
	self := a
	self.Sequencer.Incarnation = me.Incarnation
	if _, ok := previousLaunch(self, record.Launch{Node: me.Node, Incarnation: me.Incarnation}); ok {
		t.Fatal("this lifetime taken as its own predecessor")
	}
	b := a
	b.Sequencer, b.OwnerPartner = a.OwnerPartner, record.Launch{Node: me.Node, Incarnation: id(21)}
	if p, ok := previousLaunch(b, record.Launch{Node: me.Node, Incarnation: me.Incarnation}); !ok || p != b.OwnerPartner {
		t.Fatalf("a restarted B: %v %v", p, ok)
	}
}

// The pass is bound to the install it was built for: a reinstall in the
// middle of the run, of the same authority, refuses its next report
// (ErrStaleAuthority), so the WAITING status never lands.
func TestRunRestartStopsAfterReinstall(t *testing.T) {
	n, a := restartNode(t, true, true)
	f := &fakeRestart{streams: restartStreams(a)}
	f.local = func() {
		if err := n.Replication().Install(a); err != nil {
			t.Error(err)
		}
	}
	s, err := n.RunRestart(t.Context(), f.config())
	if !errors.Is(err, ErrStaleAuthority) || s.Hold != recovery.Waiting {
		t.Fatalf("after a reinstall: %+v %v", s, err)
	}
	if got, _ := n.Readiness().Status(a.Closure); got.Hold == recovery.Waiting {
		t.Fatalf("the stale pass reported %+v", got)
	}
}

// Default path: without a call nothing runs; Start builds no restart state
// and a gated node's gate stays empty (TestW1DefaultPathUnchanged measures
// the rest).
func TestRunRestartAbsentChangesNothing(t *testing.T) {
	n, _ := restartNode(t, true, true)
	if s := n.Readiness().Statuses(); len(s) != 0 {
		t.Fatalf("statuses without a restart pass: %+v", s)
	}
}
