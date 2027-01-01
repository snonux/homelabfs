package normalnode

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"testing"

	"git.buetow.org/homelabfs/internal/admission"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/fsservice"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/replication/sequencer"
	"git.buetow.org/homelabfs/internal/sim"
	"git.buetow.org/homelabfs/internal/storage"
)

type allowChecks struct{}

func (allowChecks) Check(ctx context.Context, _ logicalview.Check) error { return ctx.Err() }

// fakeHistory answers PublishedAt for the cuts it was told about.
type fakeHistory map[uint64]record.SelectedRef

func (h fakeHistory) PublishedAt(serial uint64) (record.SelectedRef, bool) {
	ref, ok := h[serial]
	return ref, ok
}

func (h fakeHistory) PublishedBelow() uint64 { return 0 }

// readsSource builds a baseline-only committed view for each installed
// authority (A has published nothing yet) and counts the builds.
type readsSource struct {
	t       *testing.T
	view    fsapi.UUID
	history fakeHistory
	built   []record.NormalAuthority
	fail    error
}

func (s *readsSource) source(a record.NormalAuthority) (sequencer.ReadConfig, error) {
	if s.fail != nil {
		return sequencer.ReadConfig{}, s.fail
	}
	s.built = append(s.built, a)
	view, err := logicalview.New(s.t.Context(), logicalview.Config{Authority: a, Generation: id(90), Baseline: []storage.Snapshot{baselineOf(a)}, Budget: viewBudget(s.t), Verifier: allowChecks{},
		Limits: logicalview.Limits{MaxSnapshotBytes: 64 << 10, MaxClaimBytes: 64 << 10, Versions: 4, Claims: 4, Handles: 4, Readers: 4, Dependencies: 4, Identities: 16}})
	if err != nil {
		return sequencer.ReadConfig{}, err
	}
	unix, err := fsservice.NewUnixPermissions(s.view)
	if err != nil {
		return sequencer.ReadConfig{}, err
	}
	planner, err := fsservice.NewLogicalPlanner(fsservice.LogicalConfig{View: view, Permissions: unix})
	if err != nil {
		return sequencer.ReadConfig{}, err
	}
	return sequencer.ReadConfig{View: view, Observer: planner, PermissionView: s.view, Permissions: unix, History: s.history}, nil
}

func viewBudget(t *testing.T) *admission.Budget {
	t.Helper()
	config := admission.DefaultConfig()
	pool := &config.Pools[admission.Recovery]
	pool.Global.Bytes, pool.Global.OwnerRAM, pool.PerPeer.Bytes, pool.PerPeer.OwnerRAM = 128<<20, 128<<20, 128<<20, 128<<20
	pool.PerVolume.Bytes, pool.PerVolume.OwnerRAM = 64<<20, 64<<20
	budget, err := admission.New(config)
	if err != nil {
		t.Fatal(err)
	}
	return budget
}

// baselineOf is an empty world-traversable root of the authority's volume.
func baselineOf(a record.NormalAuthority) storage.Snapshot {
	v := a.Volumes[0]
	root := fsapi.ObjectID{Home: v.Volume, Allocation: id(91)}
	return storage.Snapshot{Image: storage.Image{Version: 1, Volume: v.Volume, Root: root, Position: fsapi.Position{Volume: v.Volume, Generation: v.Generation, Configuration: v.Configuration, Epoch: v.Epoch},
		Objects: []storage.Object{{Descriptor: storage.Descriptor{Object: root, Kind: fsapi.Directory, Creation: id(92)}, Attr: fsapi.Attr{Object: root, Kind: fsapi.Directory, Mode: 0o777, Nlink: 2, Revision: 1}, LedgerRevision: 1, Parent: &storage.Parent{Object: root, Revision: 1}}}}}
}

// readRequest is a GETATTR of the root from role from to A on session id.
func (w *simWorld) readRequest(from int, id fsapi.UUID, atLeast *record.SelectedRef) record.NormalControl {
	hash, err := record.NormalAuthorityHash(w.authority)
	if err != nil {
		w.t.Fatal(err)
	}
	v := w.authority.Volumes[0].Volume
	q := record.ReadRequest{Kind: 2, Read: sim.UUID(w.seed, "read"), Volume: v, View: w.view, Object: record.ObjectID{Home: v, Allocation: baselineOf(w.authority).Image.Root.Allocation}, AtLeast: atLeast}
	return record.NormalControl{Header: record.ControlHeader{Authority: hash, Closure: w.authority.Closure, Sender: w.nodes[from].launch, Receiver: w.nodes[roleA].launch, Session: id}, Payload: q}
}

// withReadSources attaches a read source to every node of the world.
func (w *simWorld) withReadSources() [roles]*readsSource {
	var sources [roles]*readsSource
	w.view = sim.UUID(w.seed, "namespace-view")
	for i, n := range w.nodes {
		sources[i] = &readsSource{t: w.t, view: w.view, history: fakeHistory{}}
		if err := n.r.AttachReads(ReadSourceFunc(sources[i].source)); err != nil {
			w.t.Fatal(err)
		}
	}
	return sources
}

// A builds its real read server only once the authority is installed, bound
// to that authority; B and C build none. Nothing is served before READY; on
// a READY session the request reaches A's committed view (still at its
// baseline, so no cut to name). A gate a session earned is dropped when the
// session closes: the same session ID bound again is not gated.
func TestThreeNodesSequencerReadServer(t *testing.T) {
	for seed := uint64(1); seed <= 8; seed++ {
		t.Run(fmt.Sprint(seed), func(t *testing.T) { runSequencerReads(t, seed) })
	}
}

func runSequencerReads(t *testing.T, seed uint64) {
	w := newSimWorld(t, seed)
	sources := w.withReadSources()
	reads := w.nodes[roleA].r.Reads()
	early := sim.UUID(seed, "early")
	if _, err := reads.Serve(t.Context(), w.readRequest(roleC, early, nil)); !errors.Is(err, ErrNotReady) {
		t.Fatalf("served before authority: %v", err)
	}
	w.install()
	for i, s := range sources {
		if want := i == roleA; (len(s.built) == 1) != want || want && s.built[0].Sequencer != w.nodes[roleA].launch {
			t.Fatalf("role %d built %d read servers", i, len(s.built))
		}
	}
	if _, err := reads.Serve(t.Context(), w.readRequest(roleC, early, nil)); !errors.Is(err, ErrNotReady) {
		t.Fatalf("served before READY: %v", err)
	}
	for _, p := range [][2]int{{roleA, roleB}, {roleA, roleC}} {
		if _, errs := w.connect(p[0], p[1]); errs[0] != nil || errs[1] != nil {
			t.Fatal(errs)
		}
	}
	ac := sim.UUID(seed, "session/2")
	if _, err := reads.Serve(t.Context(), w.readRequest(roleC, ac, nil)); !errors.Is(err, sequencer.ErrNoPublishedCut) {
		t.Fatalf("READY read did not reach A's view: %v", err)
	}
	w.gateThenReconnect(sources[roleA], ac)
}

// gateThenReconnect gates session ac with a verified AtLeast that A's view
// has not reached, closes it, binds the same ID again and expects no gate.
func (w *simWorld) gateThenReconnect(src *readsSource, ac fsapi.UUID) {
	hash, err := record.NormalAuthorityHash(w.authority)
	if err != nil {
		w.t.Fatal(err)
	}
	v, a := w.authority.Volumes[0], w.nodes[roleA].launch
	stream := record.OriginStream{Cluster: w.authority.Cluster, Volume: v.Volume, Generation: v.Generation, Configuration: v.Configuration, Epoch: v.Epoch, Origin: a.Node, Journal: sim.UUID(w.seed, "journal/A")}
	cut := record.SelectedRef{Slot: record.OrderedSlot{Authority: hash, Sequencer: a, Serial: 1},
		Certificate: record.NormalRef{Stream: stream, Sequence: 1, Creator: a, Kind: record.NormalSelectionKind, SHA256: sha256.Sum256([]byte("cut"))}}
	src.history[1] = cut
	reads := w.nodes[roleA].r.Reads()
	for _, min := range []*record.SelectedRef{&cut, nil} {
		if _, err := reads.Serve(w.t.Context(), w.readRequest(roleC, ac, min)); !errors.Is(err, sequencer.ErrReadBehind) {
			w.t.Fatalf("gated session: %v", err)
		}
	}
	w.nodes[roleA].r.CloseSession(ac)
	w.nodes[roleC].r.CloseSession(ac)
	w.sessions = 1 // the next connect binds session/2 again
	if _, errs := w.connect(roleA, roleC); errs[0] != nil || errs[1] != nil {
		w.t.Fatal(errs)
	}
	if _, err := reads.Serve(w.t.Context(), w.readRequest(roleC, ac, nil)); !errors.Is(err, sequencer.ErrNoPublishedCut) {
		w.t.Fatalf("closed session's gate survived: %v", err)
	}
}

// A re-install builds a new read server bound to the new authority, and a
// request under the replaced authority is refused, by the READY gate and by
// the new server itself, while one under the new authority reaches A's view.
func TestSequencerReadServerFollowsInstalledAuthority(t *testing.T) {
	w := newSimWorld(t, 3)
	sources := w.withReadSources()
	w.install()
	old := w.authority
	w.authority.ManifestVersion++
	w.install()
	if got := sources[roleA].built; len(got) != 2 || got[1].ManifestVersion != w.authority.ManifestVersion {
		t.Fatalf("re-install built %d servers", len(got))
	}
	for _, p := range [][2]int{{roleA, roleB}, {roleA, roleC}} {
		if _, errs := w.connect(p[0], p[1]); errs[0] != nil || errs[1] != nil {
			t.Fatal(errs)
		}
	}
	ac := sim.UUID(3, "session/2")
	current := w.readRequest(roleC, ac, nil)
	w.authority = old
	stale := w.readRequest(roleC, ac, nil)
	if _, err := w.nodes[roleA].r.Reads().Serve(t.Context(), stale); err == nil || errors.Is(err, sequencer.ErrNoPublishedCut) {
		t.Fatalf("request under the replaced authority: %v", err)
	}
	if _, err := w.nodes[roleA].r.reads.Serve(t.Context(), stale); !errors.Is(err, fsapi.Permission) {
		t.Fatalf("new server answered the replaced authority: %v", err)
	}
	if _, err := w.nodes[roleA].r.Reads().Serve(t.Context(), current); !errors.Is(err, sequencer.ErrNoPublishedCut) {
		t.Fatalf("request under the new authority: %v", err)
	}
}

// wantUninstalled checks that node i holds no authority anywhere and no read
// server: nothing is advertised, negotiated, READY or served.
func (w *simWorld) wantUninstalled(i int) {
	w.t.Helper()
	r := w.nodes[i].r
	if r.authority != nil || r.reads != nil {
		w.t.Fatalf("authority %v or read server %v left installed", r.authority != nil, r.reads != nil)
	}
	if _, err := r.Authorizer().Advertise(); err == nil || r.Authorizer().Permitted(w.nodes[i].launch) != 0 {
		w.t.Fatal("the Authorizer kept an authority")
	}
	w.wantReady(i, false)
	peer := w.nodes[(i+1)%roles]
	descriptor, err := peer.r.Authorizer().Advertise()
	if err != nil {
		w.t.Fatal(err)
	}
	if err := r.Open(peer.identity(), sim.UUID(w.seed, "after"), descriptor); !errors.Is(err, ErrNotReady) {
		w.t.Fatalf("session opened without an authority: %v", err)
	}
	if _, err := r.Reads().Serve(w.t.Context(), w.readRequest(roleC, sim.UUID(w.seed, "x"), nil)); !errors.Is(err, ErrNotReady) {
		w.t.Fatalf("served without an authority: %v", err)
	}
}

// A source that fails fails the install closed before the Authorizer sees
// the new authority, and the earlier authority is uninstalled too.
func TestFailedReadBuildInstallsNoAuthority(t *testing.T) {
	w := newSimWorld(t, 6)
	sources := w.withReadSources()
	w.install()
	sources[roleA].fail = errors.New("no committed view")
	w.authority.ManifestVersion++
	if err := w.nodes[roleA].r.Install(w.authority); err == nil {
		t.Fatal("install with a failing read source succeeded")
	}
	w.wantUninstalled(roleA)
}

// A read source attached after the authority is installed builds A's server
// at once; only one source can be attached; Close drops the server.
func TestAttachReadsAfterInstall(t *testing.T) {
	w := newSimWorld(t, 4)
	w.install()
	src := &readsSource{t: t, view: sim.UUID(4, "namespace-view"), history: fakeHistory{}}
	r := w.nodes[roleA].r
	if err := r.AttachReads(ReadSourceFunc(src.source)); err != nil || len(src.built) != 1 || r.reads == nil {
		t.Fatalf("attach after install: %v, built %d", err, len(src.built))
	}
	if err := r.AttachReads(ReadSourceFunc(src.source)); err == nil {
		t.Fatal("second source attached")
	}
	if err := r.AttachReads(nil); err == nil {
		t.Fatal("nil source attached")
	}
	if err := r.Close(); err != nil || r.reads != nil {
		t.Fatalf("close kept the read server: %v", err)
	}
}

// A failing source attached after the install fails closed as a failed
// install does: the open session is dropped and no authority is left.
func TestAttachReadsFailingAfterInstall(t *testing.T) {
	w := newSimWorld(t, 7)
	w.install()
	if _, errs := w.connect(roleA, roleB); errs[0] != nil || errs[1] != nil {
		t.Fatal(errs)
	}
	src := &readsSource{t: t, view: sim.UUID(7, "namespace-view"), history: fakeHistory{}, fail: errors.New("no committed view")}
	if err := w.nodes[roleA].r.AttachReads(ReadSourceFunc(src.source)); err == nil {
		t.Fatal("failing source attached cleanly")
	}
	if ab := sim.UUID(7, "session/1"); w.nodes[roleA].r.SessionReady(ab) || len(w.nodes[roleA].dropped) != 1 {
		t.Fatal("the open session survived the failed attach")
	}
	w.wantUninstalled(roleA)
}
