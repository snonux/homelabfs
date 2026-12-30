package normalnode

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"

	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/sim"
)

// role indexes the three closure roles: A (sequencer), B (owner partner) and
// C (an origin and replica). A rotation places them on physical machines.
const (
	roleA = iota
	roleB
	roleC
	roles
)

// fakeDeps is one node's role state: the dependencies it still misses, per
// peer node.
type fakeDeps struct {
	mu      sync.Mutex
	missing map[fsapi.UUID][]record.NormalRef
}

func (d *fakeDeps) Coverage(peer record.Launch) (Coverage, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return Coverage{Missing: slices.Clone(d.missing[peer.Node])}, nil
}

func (d *fakeDeps) resolve() {
	d.mu.Lock()
	defer d.mu.Unlock()
	clear(d.missing)
}

// countingReads is the read service behind the gate; it counts what it served.
type countingReads struct{ served int }

func (c *countingReads) Serve(_ context.Context, q record.NormalControl) (record.NormalControl, error) {
	c.served++
	return q, nil
}

type simNode struct {
	launch  record.Launch
	cluster fsapi.UUID
	r       *Replication
	deps    *fakeDeps
	reads   *countingReads
	gated   *GatedReads
	dropped []record.UUID
}

func (n *simNode) identity() cluster.Identity {
	return cluster.Identity{Cluster: n.cluster, Node: n.launch.Node, Incarnation: n.launch.Incarnation}
}

type simWorld struct {
	t         *testing.T
	seed      uint64
	rng       *rand.Rand
	nodes     [roles]*simNode // by role
	authority record.NormalAuthority
	sessions  int
	view      fsapi.UUID // namespace view of the read sources
}

func newSimWorld(t *testing.T, seed uint64) *simWorld {
	t.Helper()
	w := &simWorld{t: t, seed: seed, rng: rand.New(rand.NewPCG(seed, 11))}
	clusterID := sim.UUID(seed, "cluster")
	rot := int(seed % roles) // rotation: physical machine k plays role (k+rot)%3
	for m := range roles {
		launch := record.Launch{Node: sim.UUID(seed, fmt.Sprintf("node/%d", m)), Incarnation: sim.UUID(seed, fmt.Sprintf("incarnation/%d", m))}
		deps := &fakeDeps{missing: map[fsapi.UUID][]record.NormalRef{}}
		r, err := NewReplication(launch, deps)
		if err != nil {
			t.Fatal(err)
		}
		n := &simNode{launch: launch, cluster: clusterID, r: r, deps: deps, reads: &countingReads{}}
		if n.gated, err = NewGatedReads(r, n.reads); err != nil {
			t.Fatal(err)
		}
		r.OnSessionClose(func(id record.UUID) { n.dropped = append(n.dropped, id) })
		w.nodes[(m+rot)%roles] = n
	}
	w.authority = w.buildAuthority(clusterID)
	return w
}

// statedSettings has the ManifestSHA256 of the authority of a world by its seed, for tests
// that want one which says its settings. The other worlds have one that says nothing.
var statedSettings sync.Map

func (w *simWorld) buildAuthority(clusterID fsapi.UUID) record.NormalAuthority {
	var ids []fsapi.UUID
	for _, n := range w.nodes {
		ids = append(ids, n.launch.Node)
	}
	slices.SortFunc(ids, func(a, b fsapi.UUID) int { return slices.Compare(a[:], b[:]) })
	u := func(s string) fsapi.UUID { return sim.UUID(w.seed, s) }
	stated, _ := statedSettings.Load(w.seed)
	manifest, _ := stated.(record.Hash)
	return record.NormalAuthority{Cluster: clusterID, ManifestSHA256: manifest, Registry: u("registry"), RegistryRevision: 1, RecoveryGeneration: u("recovery"), Closure: u("closure"), ManifestVersion: 1,
		Admitted: ids, Volumes: []record.NormalVolume{{Volume: u("volume"), Generation: u("generation"), Configuration: u("configuration"), Epoch: 1, Replicas: ids}},
		Sequencer: w.nodes[roleA].launch, OwnerPartner: w.nodes[roleB].launch, FenceLineage: []record.Hash{sha256.Sum256([]byte("normalnode sim"))}}
}

// install writes the authority through the G-06 installer file and loads it
// on every node, in a seeded order, then expects C's incarnation at A and B.
func (w *simWorld) install() {
	raw, err := record.EncodeNormalAuthority(w.authority)
	if err != nil {
		w.t.Fatal(err)
	}
	file := filepath.Join(w.t.TempDir(), "authority")
	if err := os.WriteFile(file, raw, 0o600); err != nil {
		w.t.Fatal(err)
	}
	for _, i := range w.rng.Perm(roles) {
		a, ok, err := LoadAuthorityFile(file)
		if err != nil || !ok {
			w.t.Fatalf("load authority: %v %v", ok, err)
		}
		if err := w.nodes[i].r.Install(a); err != nil {
			w.t.Fatal(err)
		}
	}
	for _, i := range []int{roleA, roleB} {
		if err := w.nodes[i].r.ExpectIncarnation(w.nodes[roleC].launch); err != nil {
			w.t.Fatal(err)
		}
	}
}

// connect opens a fresh session between roles x and y and exchanges
// manifests and READYs. It returns the session and the READY errors of x
// and y (nil once that side sent READY).
func (w *simWorld) connect(x, y int) (fsapi.UUID, [2]error) {
	w.sessions++
	id := sim.UUID(w.seed, fmt.Sprintf("session/%d", w.sessions))
	nx, ny := w.nodes[x], w.nodes[y]
	for _, p := range [][2]*simNode{{nx, ny}, {ny, nx}} {
		descriptor, err := p[1].r.Authorizer().Advertise()
		if err != nil {
			w.t.Fatal(err)
		}
		if err := p[0].r.Open(p[1].identity(), id, descriptor); err != nil {
			w.t.Fatalf("open: %v", err)
		}
	}
	for _, p := range [][2]*simNode{{nx, ny}, {ny, nx}} {
		m, err := p[0].r.Manifest(id)
		if err != nil {
			w.t.Fatalf("manifest: %v", err)
		}
		if err := p[1].r.PeerManifest(id, m); err != nil {
			w.t.Fatalf("peer manifest: %v", err)
		}
	}
	var errs [2]error
	for i, p := range [][2]*simNode{{nx, ny}, {ny, nx}} {
		ready, err := p[0].r.LocalReady(id)
		if errs[i] = err; err != nil {
			continue
		}
		if err := p[1].r.PeerReady(id, ready); err != nil {
			w.t.Fatalf("peer ready: %v", err)
		}
	}
	return id, errs
}

// read sends one READ_REQUEST from role from to A over session id.
func (w *simWorld) read(from int, id fsapi.UUID) error {
	return w.readWith(from, id, func(*record.ControlHeader) {})
}

// readWith is read with the header changed by edit before it is sent.
func (w *simWorld) readWith(from int, id fsapi.UUID, edit func(*record.ControlHeader)) error {
	hash, err := record.NormalAuthorityHash(w.authority)
	if err != nil {
		w.t.Fatal(err)
	}
	h := record.ControlHeader{Authority: hash, Closure: w.authority.Closure, Sender: w.nodes[from].launch, Receiver: w.nodes[roleA].launch, Session: id}
	edit(&h)
	_, err = w.nodes[roleA].gated.Serve(w.t.Context(), record.NormalControl{Header: h, Payload: record.ReadRequest{}})
	return err
}

func (w *simWorld) wantReady(i int, ready bool) {
	w.t.Helper()
	if err := w.nodes[i].r.Ready(); (err == nil) != ready {
		w.t.Fatalf("seed %d role %d: Ready() = %v, want ready %v", w.seed, i, err, ready)
	}
}

// Three nodes start with no installed authority: nothing negotiates or
// serves. After the authority is installed from the installer file, READY is
// gated by sessions with the dependencies, and C's missing dependency keeps
// it (and A's read service for C) closed until C reconnects with nothing
// missing. A rotation per seed moves the roles over the machines.
func TestThreeNodesGateUntilReady(t *testing.T) {
	for seed := uint64(1); seed <= 8; seed++ {
		t.Run(fmt.Sprint(seed), func(t *testing.T) { runThreeNodeReady(t, seed) })
	}
}

// beforeAuthority checks that with no installed authority nothing is READY,
// negotiates or serves.
func (w *simWorld) beforeAuthority() {
	w.t.Helper()
	early := sim.UUID(w.seed, "early")
	for i, n := range w.nodes {
		w.wantReady(i, false)
		peer := w.nodes[(i+1)%roles]
		if err := n.r.Open(peer.identity(), early, nil); !errors.Is(err, ErrNotReady) {
			w.t.Fatalf("open before authority: %v", err)
		}
	}
	if err := w.read(roleC, early); !errors.Is(err, ErrNotReady) || w.nodes[roleA].reads.served != 0 {
		w.t.Fatalf("served before authority: %v", err)
	}
}

func runThreeNodeReady(t *testing.T, seed uint64) {
	w := newSimWorld(t, seed)
	w.beforeAuthority()
	v := w.authority.Volumes[0]
	stream := record.OriginStream{Cluster: w.authority.Cluster, Volume: v.Volume, Generation: v.Generation, Configuration: v.Configuration, Epoch: v.Epoch, Origin: w.nodes[roleA].launch.Node, Journal: sim.UUID(seed, "journal/A")}
	missing := record.NormalRef{Stream: stream, Sequence: 1, Creator: w.nodes[roleA].launch, Kind: record.NormalGrantKind, SHA256: sha256.Sum256([]byte("grant"))}
	w.nodes[roleC].deps.missing[w.nodes[roleA].launch.Node] = []record.NormalRef{missing}
	w.install()
	for i := range roles {
		w.wantReady(i, false) // authority installed, no session yet
	}
	pairs := [][2]int{{roleA, roleB}, {roleA, roleC}, {roleB, roleC}}
	w.rng.Shuffle(len(pairs), func(i, j int) { pairs[i], pairs[j] = pairs[j], pairs[i] })
	var ac fsapi.UUID
	for _, p := range pairs {
		id, errs := w.connect(p[0], p[1])
		if p == [2]int{roleA, roleC} {
			ac = id
			if errs[0] != nil || !errors.Is(errs[1], ErrDependencyMissing) {
				t.Fatalf("A-C READY: %v", errs)
			}
		} else if errs[0] != nil || errs[1] != nil {
			t.Fatalf("%v READY: %v", p, errs)
		}
	}
	w.wantReady(roleA, true)
	w.wantReady(roleB, true)
	w.wantReady(roleC, false)
	if err := w.read(roleC, ac); !errors.Is(err, ErrNotReady) || w.nodes[roleA].reads.served != 0 {
		t.Fatalf("A served C's unready session: %v", err)
	}
	w.nodes[roleC].deps.resolve()
	w.nodes[roleA].r.CloseSession(ac)
	w.nodes[roleC].r.CloseSession(ac)
	if !slices.Contains(w.nodes[roleA].dropped, ac) || !slices.Contains(w.nodes[roleC].dropped, ac) {
		t.Fatal("closing a session did not drop its per-session state")
	}
	next, errs := w.connect(roleA, roleC)
	if errs[0] != nil || errs[1] != nil {
		t.Fatalf("A-C reconnect READY: %v", errs)
	}
	w.wantReady(roleC, true)
	if err := w.read(roleC, ac); !errors.Is(err, ErrNotReady) {
		t.Fatalf("closed session served: %v", err)
	}
	if err := w.read(roleC, next); err != nil || w.nodes[roleA].reads.served != 1 {
		t.Fatalf("READY session not served: %v", err)
	}
}

// On a READY session, A serves only a request from that session's bound
// peer, addressed to A, under the installed authority and closure: another
// admitted sender, another receiver, a wrong authority hash or a wrong
// closure is refused and nothing is served.
func TestAdmitBindsSenderReceiverAndAuthority(t *testing.T) {
	w := newSimWorld(t, 5)
	w.install()
	for _, p := range [][2]int{{roleA, roleB}, {roleA, roleC}} {
		if _, errs := w.connect(p[0], p[1]); errs[0] != nil || errs[1] != nil {
			t.Fatal(errs)
		}
	}
	ac := sim.UUID(5, "session/2") // the A-C session
	if err := w.read(roleC, ac); err != nil || w.nodes[roleA].reads.served != 1 {
		t.Fatalf("bound read not served: %v", err)
	}
	cases := map[string]func(*record.ControlHeader){
		"another admitted sender": func(h *record.ControlHeader) { h.Sender = w.nodes[roleB].launch },
		"another receiver":        func(h *record.ControlHeader) { h.Receiver = w.nodes[roleB].launch },
		"wrong authority hash":    func(h *record.ControlHeader) { h.Authority[0] ^= 1 },
		"wrong closure":           func(h *record.ControlHeader) { h.Closure[0] ^= 1 },
	}
	for name, edit := range cases {
		if err := w.readWith(roleC, ac, edit); !errors.Is(err, ErrNotReady) || w.nodes[roleA].reads.served != 1 {
			t.Errorf("%s: %v, served %d", name, err, w.nodes[roleA].reads.served)
		}
	}
}
