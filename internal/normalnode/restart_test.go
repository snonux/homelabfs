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

// restartAuthority is the fixture authority: node id(2) (setup's node) is
// in S and in R but neither A (id(3)) nor B (id(4)).
func restartAuthority() record.NormalAuthority {
	ids := []fsapi.UUID{id(2), id(3), id(4)}
	return record.NormalAuthority{Cluster: id(1), Registry: id(10), RegistryRevision: 1, RecoveryGeneration: id(11), Closure: id(12), ManifestVersion: 1, Admitted: ids,
		Volumes:   []record.NormalVolume{{Volume: id(13), Generation: id(14), Configuration: id(15), Epoch: 1, Replicas: ids}},
		Sequencer: record.Launch{Node: id(3), Incarnation: id(30)}, OwnerPartner: record.Launch{Node: id(4), Incarnation: id(40)}, FenceLineage: []record.Hash{{1}}}
}

// restartNodeWith starts setup's node with the fixture authority changed by
// mutate and, when gated, readiness gating.
func restartNodeWith(t *testing.T, gated bool, mutate func(*record.NormalAuthority)) (*Node, record.NormalAuthority) {
	t.Helper()
	cfg, _ := setup(t)
	a := restartAuthority()
	mutate(&a)
	raw, err := record.EncodeNormalAuthority(a)
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "authority")
	if err := os.WriteFile(file, raw, 0o600); err != nil {
		t.Fatal(err)
	}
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

// restartNode starts a plain origin (neither A nor B) of the fixture.
func restartNode(t *testing.T, gated bool) (*Node, record.NormalAuthority) {
	t.Helper()
	return restartNodeWith(t, gated, func(*record.NormalAuthority) {})
}

// restartRoleNode starts node id(2) as the earlier-incarnation A (role "A")
// or B (role "B") of the fixture, gated.
func restartRoleNode(t *testing.T, role string) (*Node, record.NormalAuthority) {
	t.Helper()
	return restartNodeWith(t, true, func(a *record.NormalAuthority) {
		if role == "A" {
			a.Sequencer = predecessor
		} else {
			a.OwnerPartner = predecessor
		}
	})
}

// predecessor is the fixture's earlier launch of node id(2).
var predecessor = record.Launch{Node: id(2), Incarnation: id(20)}

// fakeRestart is a fail-closed collaborator set: no revocation, no local
// proof (WAITING(exclusion)), and an error past EXCLUDING. local runs
// inside Excluder.Local. The predecessor is known unless unknown is set.
type fakeRestart struct {
	streams  []record.OriginStream
	unknown  bool
	previous record.Launch
	asked    [][]record.UUID // Revoke's node sets
	intents  []recovery.Phase
	local    func()
}

func (f *fakeRestart) config() RestartConfig {
	return RestartConfig{Excluder: f, Discovery: f, Disk: f, Sequencer: f, Frontend: f, Store: f, Observed: func() record.Time { return record.Time{Seconds: 1} },
		Previous: func(context.Context) (record.Launch, bool, error) { return predecessor, !f.unknown, nil },
		Streams: func(_ context.Context, a record.NormalAuthority, previous record.Launch) ([]record.OriginStream, error) {
			f.previous = previous
			return f.streams, nil
		}}
}

var errFakeUnwired = errors.New("not wired")

func (f *fakeRestart) Revoke(_ context.Context, nodes []record.UUID) ([]record.Launch, error) {
	f.asked = append(f.asked, nodes)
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

// A plain origin (neither A nor B) whose predecessor is known runs the 7r3
// machine through Replication's gate: revocation is asked of A's node, the
// pass stops at WAITING(exclusion), reported under the installed hash, and
// the gate stays closed.
func TestRunRestartReportsExclusionWaiting(t *testing.T) {
	n, a := restartNode(t, true)
	f := &fakeRestart{streams: restartStreams(a)}
	s, err := n.RunRestart(t.Context(), f.config())
	if err != nil {
		t.Fatal(err)
	}
	want := recovery.Status{Closure: a.Closure, Phase: recovery.Excluding, Hold: recovery.Waiting, Reason: recovery.ReasonExclusion}
	if s != want || f.previous != predecessor || !slices.Equal(f.intents, []recovery.Phase{recovery.Excluding}) ||
		len(f.asked) != 1 || !slices.Equal(f.asked[0], []record.UUID{a.Sequencer.Node}) {
		t.Fatalf("restart pass: %+v (want %+v), previous %v, intents %v, revoke asked %v", s, want, f.previous, f.intents, f.asked)
	}
	if got, known := n.Readiness().Status(a.Closure); !known || got != want {
		t.Fatalf("gate status %+v %v", got, known)
	}
	_, hash, _ := n.Replication().InstalledAuthority()
	if n.Readiness().ServingReady(a.Closure, hash) || !errors.Is(n.Replication().Ready(), ErrNotReady) {
		t.Fatal("restart pass opened the gate")
	}
}

// Refusals, none of which reports a status: no gating; no installed
// authority; a node outside S; a plain origin whose predecessor is not
// known (the daemon's case: 7r3 deferred); no predecessor or stream lister;
// no streams (recovery.New); an authority naming this lifetime itself as A
// or B (a first start, not a restart).
func TestRunRestartRefusals(t *testing.T) {
	f := &fakeRestart{streams: restartStreams(restartAuthority())}
	off, _ := restartNode(t, false)
	if _, err := off.RunRestart(t.Context(), f.config()); !errors.Is(err, errReadinessOff) {
		t.Fatalf("ungated: %v", err)
	}
	cfg, _ := setup(t)
	cfg.Replication = ReplicationConfig{Enabled: true, AuthorityFile: filepath.Join(t.TempDir(), "absent"), Readiness: &ReadinessOptions{}}
	bare, err := Start(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = bare.Close() })
	if _, err := bare.RunRestart(t.Context(), f.config()); !errors.Is(err, ErrNoRestart) {
		t.Fatalf("no authority: %v", err)
	}
	outside, _ := restartNodeWith(t, true, func(a *record.NormalAuthority) {
		ids := []fsapi.UUID{id(3), id(4), id(5)}
		a.Admitted, a.Volumes[0].Replicas = ids, ids
	})
	if _, err := outside.RunRestart(t.Context(), f.config()); !errors.Is(err, ErrNoRestart) || len(f.asked) != 0 {
		t.Fatalf("not in S: %v", err)
	}
	if len(outside.Readiness().Statuses()) != 0 {
		t.Fatal("a refused restart reported a status")
	}
	n, a := restartNode(t, true)
	unknown := &fakeRestart{streams: restartStreams(a), unknown: true}
	if _, err := n.RunRestart(t.Context(), unknown.config()); !errors.Is(err, ErrNoRestart) || len(unknown.asked)+len(unknown.intents) != 0 {
		t.Fatalf("unknown predecessor: %v, asked %v, intents %v", err, unknown.asked, unknown.intents)
	}
	c := f.config()
	c.Streams = nil
	if _, err := n.RunRestart(t.Context(), c); err == nil || errors.Is(err, ErrNoRestart) {
		t.Fatalf("restart without a stream lister: %v", err)
	}
	c = f.config()
	c.Previous = nil
	if _, err := n.RunRestart(t.Context(), c); err == nil || errors.Is(err, ErrNoRestart) {
		t.Fatalf("restart without a predecessor: %v", err)
	}
	empty := &fakeRestart{}
	if _, err := n.RunRestart(t.Context(), empty.config()); err == nil {
		t.Fatal("restart without streams")
	}
	if len(n.Readiness().Statuses()) != 0 {
		t.Fatal("a refused restart reported a status")
	}
	me := n.lifetime.Identity()
	for _, role := range []string{"A", "B"} {
		self := a
		if role == "A" {
			self.Sequencer = record.Launch{Node: me.Node, Incarnation: me.Incarnation}
		} else {
			self.OwnerPartner = record.Launch{Node: me.Node, Incarnation: me.Incarnation}
		}
		if err := n.Replication().Install(self); err != nil {
			t.Fatal(err)
		}
		if _, err := n.RunRestart(t.Context(), f.config()); !errors.Is(err, ErrNoRestart) {
			t.Fatalf("this lifetime as %s: %v", role, err)
		}
		if len(n.Readiness().Statuses()) != 0 {
			t.Fatalf("this lifetime as %s reported a status", role)
		}
	}
}

// The pass is bound to the install it was built for: a reinstall in the
// middle of the run, of the same authority, refuses its next report
// (ErrStaleAuthority), so the WAITING status never lands.
func TestRunRestartStopsAfterReinstall(t *testing.T) {
	n, a := restartNode(t, true)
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
// and a gated node's gate stays empty, for a restarted A or B too
// (TestW1DefaultPathUnchanged measures the rest).
func TestRunRestartAbsentChangesNothing(t *testing.T) {
	for _, role := range []string{"A", "B"} {
		n, _ := restartRoleNode(t, role)
		if s := n.Readiness().Statuses(); len(s) != 0 {
			t.Fatalf("statuses without a restart pass: %+v", s)
		}
	}
}

// G-12 (Takeover, "Restart scope for 7r3"): a restart of A waits for the
// sequencer transition and a restart of B for the partner transition; the
// pass reports that hold under the installed hash and never opens the gate.
func TestRunRestartReportsTransitionHold(t *testing.T) {
	for role, reason := range map[string]string{"A": recovery.ReasonSequencer, "B": recovery.ReasonPartner} {
		n, a := restartRoleNode(t, role)
		f := &fakeRestart{streams: restartStreams(a)}
		s, err := n.RunRestart(t.Context(), f.config())
		want := recovery.Status{Closure: a.Closure, Phase: recovery.Starting, Hold: recovery.Waiting, Reason: reason}
		if err != nil || s != want {
			t.Fatalf("restarted %s: %+v %v, want %+v", role, s, err, want)
		}
		_, hash, _ := n.Replication().InstalledAuthority()
		if got, known := n.Readiness().Status(a.Closure); !known || got != want || n.Readiness().ServingReady(a.Closure, hash) {
			t.Fatalf("restarted %s: gate %+v %v", role, got, known)
		}
	}
}

// Review 355 round 1, trap (c): for A the wait set is A's own node, which
// is removed, so a Local proof alone would move a restarted A through
// EXCLUDING. A restarted A or B never reaches its collaborators: even an
// Excluder that proves everything is never asked, and the pass stays at
// the transition hold.
func TestRunRestartAOrBNeverExcludes(t *testing.T) {
	for _, role := range []string{"A", "B"} {
		n, a := restartRoleNode(t, role)
		f := &provingRestart{fakeRestart: fakeRestart{streams: restartStreams(a)}}
		s, _ := n.RunRestart(t.Context(), f.config())
		if f.asked != 0 || len(f.intents) != 0 || s.Phase != recovery.Starting || s.Hold != recovery.Waiting {
			t.Fatalf("restarted %s: %d exclusion calls, intents %v, status %+v", role, f.asked, f.intents, s)
		}
	}
}

// provingRestart proves exclusion and confirms every revocation.
type provingRestart struct {
	fakeRestart
	asked int
}

func (p *provingRestart) config() RestartConfig {
	c := p.fakeRestart.config()
	c.Excluder = p
	c.Store = p
	return c
}

func (p *provingRestart) Revoke(_ context.Context, nodes []record.UUID) ([]record.Launch, error) {
	p.asked++
	var out []record.Launch
	for _, n := range nodes {
		out = append(out, record.Launch{Node: n, Incarnation: id(99)})
	}
	return out, nil
}

func (p *provingRestart) Local(context.Context) (recovery.LocalFacts, bool, error) {
	p.asked++
	return recovery.LocalFacts{Boot: id(98)}, true, nil
}
