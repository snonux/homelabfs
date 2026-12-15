package normalnode

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/origin"
	"git.buetow.org/homelabfs/internal/replication/sequencer"
	"git.buetow.org/homelabfs/internal/sim"
)

var _ origin.SharedStream = (*SerialStream)(nil)

// The default configuration builds no replication service: the single-node
// path zq3 tests is unchanged (docs/Direction.md item 3).
func TestDefaultStartBuildsNoReplicationService(t *testing.T) {
	cfg, _ := setup(t)
	if cfg.Replication != (ReplicationConfig{}) {
		t.Fatal("default configuration enables replication")
	}
	n, err := Start(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = n.Close() })
	if n.Replication() != nil || len(n.services) != 0 {
		t.Fatal("default start built a replication service")
	}
}

// writeAuthority writes a canonical authority admitting the fixture node.
func writeAuthority(t *testing.T, cfg Config, clusterID fsapi.UUID, mode os.FileMode) string {
	t.Helper()
	ids := []fsapi.UUID{id(2), id(3), id(4)}
	a := record.NormalAuthority{Cluster: clusterID, Registry: id(10), RegistryRevision: 1, RecoveryGeneration: id(11), Closure: id(12), ManifestVersion: 1, Admitted: ids,
		Volumes:   []record.NormalVolume{{Volume: id(13), Generation: id(14), Configuration: id(15), Epoch: 1, Replicas: ids}},
		Sequencer: record.Launch{Node: id(3), Incarnation: id(30)}, OwnerPartner: record.Launch{Node: id(4), Incarnation: id(40)}, FenceLineage: []record.Hash{{1}}}
	raw, err := record.EncodeNormalAuthority(a)
	if err != nil {
		t.Fatal(err)
	}
	name := filepath.Join(t.TempDir(), "authority")
	if err := os.WriteFile(name, raw, mode); err != nil {
		t.Fatal(err)
	}
	return name
}

func enabledStart(t *testing.T, file string) (*Node, error) {
	t.Helper()
	cfg, _ := setup(t)
	cfg.Replication = ReplicationConfig{Enabled: true, AuthorityFile: file}
	n, err := Start(context.Background(), cfg)
	if err == nil {
		t.Cleanup(func() { _ = n.Close() })
	}
	return n, err
}

// With the wiring on, the installed authority is loaded at start (G-06); the
// node still serves nothing before READY.
func TestEnabledStartLoadsInstalledAuthority(t *testing.T) {
	cfg, _ := setup(t)
	n, err := enabledStart(t, writeAuthority(t, cfg, id(1), 0o600))
	if err != nil {
		t.Fatal(err)
	}
	r := n.Replication()
	id := n.lifetime.Identity()
	if r == nil || r.Authorizer().Permitted(record.Launch{Node: id.Node, Incarnation: id.Incarnation}) == 0 {
		t.Fatal("authority not installed")
	}
	if err := r.Ready(); !errors.Is(err, ErrNotReady) {
		t.Fatalf("ready without sessions: %v", err)
	}
}

// An absent installer file is no authority: start succeeds, nothing serves.
func TestEnabledStartWithoutAuthorityStaysUnready(t *testing.T) {
	n, err := enabledStart(t, filepath.Join(t.TempDir(), "absent"))
	if err != nil {
		t.Fatal(err)
	}
	if err := n.Replication().Ready(); !errors.Is(err, ErrNotReady) {
		t.Fatalf("ready without authority: %v", err)
	}
	if err := n.Replication().Open(cluster.Identity{Cluster: id(1), Node: id(3), Incarnation: id(30)}, id(50), nil); !errors.Is(err, ErrNotReady) {
		t.Fatalf("open without authority: %v", err)
	}
}

// A present but unusable authority fails start closed and releases the
// lifetime.
func TestEnabledStartRefusesBadAuthority(t *testing.T) {
	cfg, _ := setup(t)
	trailing := writeAuthority(t, cfg, id(1), 0o600)
	raw, _ := os.ReadFile(trailing)
	if err := os.WriteFile(trailing, append(raw, 0), 0o600); err != nil {
		t.Fatal(err)
	}
	cases := map[string]string{"foreign cluster": writeAuthority(t, cfg, id(9), 0o600), "not private": writeAuthority(t, cfg, id(1), 0o644), "not canonical": trailing, "no file named": ""}
	for name, file := range cases {
		start, _ := setup(t)
		start.Replication = ReplicationConfig{Enabled: true, AuthorityFile: file}
		if n, err := Start(context.Background(), start); err == nil {
			_ = n.Close()
			t.Fatalf("%s: started", name)
		}
		// The failed start released the lifetime: a new one starts.
		next, err := cluster.Start(context.Background(), start.ControlDir, id(1), id(2))
		if err != nil {
			t.Fatalf("%s: lifetime not released: %v", name, err)
		}
		_ = next.Close()
	}
}

// frame encodes one valid normal frame at position seq of stream.
func frame(t *testing.T, stream record.OriginStream, seq uint64) (record.NormalRef, []byte) {
	t.Helper()
	raw, err := record.EncodeNormal(record.NormalRecord{Stream: stream, Sequence: seq, Operation: id(7), Creator: record.Launch{Node: stream.Origin, Incarnation: id(8)},
		Payload: record.NormalFrontier{Stream: stream, Received: 1, Durable: 1}})
	if err != nil {
		t.Fatal(err)
	}
	ref, err := record.NormalReference(raw)
	if err != nil {
		t.Fatal(err)
	}
	return ref, raw
}

type memorySource struct{ mu sync.Mutex }

func (s *memorySource) Append(_ context.Context, raw []byte) (record.NormalRef, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return record.NormalReference(raw)
}

func serialStream(t *testing.T) (*SerialStream, record.OriginStream) {
	t.Helper()
	stream := record.OriginStream{Cluster: id(1), Volume: id(13), Generation: id(14), Configuration: id(15), Epoch: 1, Origin: id(3), Journal: id(16)}
	alloc, err := sequencer.NewStreamAllocator(stream, 1, &memorySource{})
	if err != nil {
		t.Fatal(err)
	}
	s, err := NewSerialStream(alloc)
	if err != nil {
		t.Fatal(err)
	}
	return s, stream
}

// The Machine's encode at Ledger.Next and its Install run under the stream
// lock: an origin Place issued in between waits, so the install is not
// stale, and the origin frame takes the following position.
func TestSerialStreamSerializesMachineAndOriginPlace(t *testing.T) {
	s, stream := serialStream(t)
	ledger := s.Ledger()
	placed := make(chan error, 1)
	err := s.Sequence(t.Context(), func(ctx context.Context) error {
		ref, raw := frame(t, stream, ledger.Next())
		go func() {
			_, err := s.Place(context.Background(), func(p uint64) ([]byte, error) { _, raw := frame(t, stream, p); return raw, nil })
			placed <- err
		}()
		time.Sleep(20 * time.Millisecond) // give an unserialized Place the position
		return ledger.Install(ctx, ref, raw)
	})
	if err != nil {
		t.Fatalf("machine install: %v", err)
	}
	if err := <-placed; err != nil || s.Next() != 3 {
		t.Fatalf("origin place: %v, next %d", err, s.Next())
	}
}

// Outside Sequence the Machine's Install is refused unwritten.
func TestSerialStreamRefusesInstallOutsideSequence(t *testing.T) {
	s, stream := serialStream(t)
	ref, raw := frame(t, stream, s.Next())
	if err := s.Ledger().Install(context.Background(), ref, raw); err == nil || s.Next() != 1 {
		t.Fatalf("install outside the lock: %v, next %d", err, s.Next())
	}
}

// While one Sequence call holds the stream, an Install from another
// goroutine (without that call's holder token) is refused unwritten, and so
// is an Install carrying the token of an earlier, finished call.
func TestSerialStreamRefusesInstallFromAnotherHolder(t *testing.T) {
	s, stream := serialStream(t)
	ledger := s.Ledger()
	var stale context.Context
	if err := s.Sequence(t.Context(), func(ctx context.Context) error { stale = ctx; return nil }); err != nil {
		t.Fatal(err)
	}
	err := s.Sequence(t.Context(), func(context.Context) error {
		ref, raw := frame(t, stream, ledger.Next())
		other := make(chan error, 1)
		go func() { other <- ledger.Install(context.Background(), ref, raw) }()
		if err := <-other; err == nil {
			return errors.New("install from another goroutine accepted")
		}
		if err := ledger.Install(stale, ref, raw); err == nil {
			return errors.New("install with a finished call's token accepted")
		}
		return nil
	})
	if err != nil || s.Next() != 1 {
		t.Fatalf("%v, next %d", err, s.Next())
	}
}

type sentNetwork struct{ published []record.Published }

func (n *sentNetwork) Reply(context.Context, record.Launch, record.RequestReply) error { return nil }
func (n *sentNetwork) Grant(context.Context, record.Launch, []byte) error              { return nil }
func (n *sentNetwork) Selected(context.Context, record.Launch, []byte) error           { return nil }
func (n *sentNetwork) Published(_ context.Context, _ record.Launch, p record.Published) error {
	n.published = append(n.published, p)
	return nil
}

type checkingNetwork struct {
	sentNetwork
	log *PublishedLog
	t   *testing.T
}

func (n *checkingNetwork) Published(ctx context.Context, to record.Launch, p record.Published) error {
	if got, ok := n.log.PublishedAt(p.Visible.Slot.Serial); !ok || got != p.Visible {
		n.t.Fatal("PUBLISHED sent before it was recorded")
	}
	return n.sentNetwork.Published(ctx, to, p)
}

// Each PUBLISHED is in the history before it is sent; a conflicting
// certificate at a recorded serial is refused and not sent.
func TestPublishedLogRecordsBeforeSending(t *testing.T) {
	net := &checkingNetwork{t: t}
	log, err := NewPublishedLog(net)
	if err != nil {
		t.Fatal(err)
	}
	net.log = log
	p := record.Published{Visible: record.SelectedRef{Slot: record.OrderedSlot{Serial: 4}, Certificate: record.NormalRef{Sequence: 9}}}
	for range 2 { // a resend records once
		if err := log.Published(t.Context(), record.Launch{}, p); err != nil {
			t.Fatal(err)
		}
	}
	conflict := p
	conflict.Visible.Certificate.Sequence++
	if err := log.Published(t.Context(), record.Launch{}, conflict); !errors.Is(err, fsapi.Invalid) || len(net.published) != 2 {
		t.Fatalf("conflict: %v, sent %d", err, len(net.published))
	}
	if got, ok := log.PublishedAt(4); !ok || got != p.Visible {
		t.Fatal("conflict replaced the history")
	}
}

// Session negatives: no manifest without role state, a manifest for another
// session, a second manifest, READY before manifests, and a READY replayed
// from another session are all refused.
func TestSessionEstablishmentRefusals(t *testing.T) {
	w := newSimWorld(t, 3)
	w.install()
	first, errs := w.connect(roleA, roleB)
	if errs[0] != nil || errs[1] != nil {
		t.Fatal(errs)
	}
	a, b := w.nodes[roleA].r, w.nodes[roleB].r
	oldReady := mustReady(t, w, first)
	oldManifest, _ := b.Manifest(first)
	descriptor, _ := b.Authorizer().Advertise()
	second := sim.UUID(3, "second")
	if err := a.Open(w.nodes[roleB].identity(), second, descriptor); err != nil {
		t.Fatal(err)
	}
	if a.SessionReady(first) || a.Ready() == nil {
		t.Fatal("a new session of the peer kept the old READY")
	}
	if _, err := a.LocalReady(second); err == nil {
		t.Fatal("READY before manifests")
	}
	if err := a.PeerManifest(second, oldManifest); err == nil {
		t.Fatal("manifest of another session accepted")
	}
	if _, err := a.Manifest(second); err != nil {
		t.Fatal(err)
	}
	if err := b.Open(w.nodes[roleA].identity(), second, mustAdvertise(t, a)); err != nil {
		t.Fatal(err)
	}
	m, _ := b.Manifest(second)
	if err := a.PeerManifest(second, m); err != nil {
		t.Fatal(err)
	}
	if err := a.PeerManifest(second, m); err == nil {
		t.Fatal("second manifest accepted")
	}
	if err := a.PeerReady(second, oldReady); err == nil {
		t.Fatal("READY of another session accepted")
	}
	none, _ := NewReplication(record.Launch{Node: id(5), Incarnation: id(6)}, nil)
	if _, err := none.Manifest(first); err == nil {
		t.Fatal("manifest without role state")
	}
}

func mustAdvertise(t *testing.T, r *Replication) []byte {
	t.Helper()
	d, err := r.Authorizer().Advertise()
	if err != nil {
		t.Fatal(err)
	}
	return d
}

// mustReady rebuilds B's READY of an earlier session from its manifests.
func mustReady(t *testing.T, w *simWorld, session fsapi.UUID) []byte {
	t.Helper()
	b := w.nodes[roleB].r
	b.mu.Lock()
	s := b.sessions[session]
	b.mu.Unlock()
	if s == nil {
		t.Fatal("no such session at B")
	}
	raw, err := b.LocalReady(session)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// After Sequence has returned (nothing running), an Install carrying that
// finished call's ctx is refused unwritten: the holder token is reset.
func TestSerialStreamRefusesFinishedCallAfterSequence(t *testing.T) {
	s, stream := serialStream(t)
	var stale context.Context
	if err := s.Sequence(t.Context(), func(ctx context.Context) error { stale = ctx; return nil }); err != nil {
		t.Fatal(err)
	}
	ref, raw := frame(t, stream, s.Next())
	if err := s.Ledger().Install(stale, ref, raw); err == nil || s.Next() != 1 {
		t.Fatalf("install with a finished call's ctx: %v, next %d", err, s.Next())
	}
}

// blockingSource holds the first Append until release is closed. finished
// is set inside Append, so inside alloc.Install and under installMu.
type blockingSource struct {
	entered, release chan struct{}
	once             sync.Once
	finished         atomic.Bool
}

func (s *blockingSource) Append(_ context.Context, raw []byte) (record.NormalRef, error) {
	s.once.Do(func() { close(s.entered); <-s.release; s.finished.Store(true) })
	return record.NormalReference(raw)
}

// The token check and the install are one step under the install lock: a
// Sequence call whose token an in-flight Install carries does not return
// (and release the stream) until that Install has finished.
func TestSerialStreamSequenceWaitsForTokenInstall(t *testing.T) {
	stream := record.OriginStream{Cluster: id(1), Volume: id(13), Generation: id(14), Configuration: id(15), Epoch: 1, Origin: id(3), Journal: id(16)}
	src := &blockingSource{entered: make(chan struct{}), release: make(chan struct{})}
	alloc, err := sequencer.NewStreamAllocator(stream, 1, src)
	if err != nil {
		t.Fatal(err)
	}
	s, err := NewSerialStream(alloc)
	if err != nil {
		t.Fatal(err)
	}
	installed := make(chan error, 1)
	err = s.Sequence(t.Context(), func(ctx context.Context) error {
		ref, raw := frame(t, stream, s.Ledger().Next())
		go func() { installed <- s.Ledger().Install(ctx, ref, raw) }()
		<-src.entered
		go func() { time.Sleep(50 * time.Millisecond); close(src.release) }()
		return nil
	})
	finished := src.finished.Load() // before waiting for the installer
	if err := <-installed; err != nil {
		t.Fatalf("token install refused: %v", err)
	}
	if err != nil || !finished {
		t.Fatalf("Sequence returned before the token's install finished: %v", err)
	}
}

// A configured read source is attached at start. A node that is not the
// installed sequencer builds no read server and serves no read.
func TestEnabledStartAttachesReadSource(t *testing.T) {
	cfg, _ := setup(t)
	calls := 0
	cfg.Replication = ReplicationConfig{Enabled: true, AuthorityFile: writeAuthority(t, cfg, id(1), 0o600),
		Reads: ReadSourceFunc(func(record.NormalAuthority) (sequencer.ReadConfig, error) {
			calls++
			return sequencer.ReadConfig{}, nil
		})}
	n, err := Start(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = n.Close() })
	r := n.Replication()
	if r.source == nil || r.reads != nil || calls != 0 {
		t.Fatalf("source attached %v, server %v, calls %d", r.source != nil, r.reads != nil, calls)
	}
	if err := r.AttachReads(cfg.Replication.Reads); err == nil {
		t.Fatal("second read source attached")
	}
	if _, err := r.Reads().Serve(t.Context(), record.NormalControl{}); !errors.Is(err, ErrNotReady) {
		t.Fatalf("non-sequencer served: %v", err)
	}
}
