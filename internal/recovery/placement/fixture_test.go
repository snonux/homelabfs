package placement

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"net/netip"
	"slices"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/transition"
	"git.buetow.org/homelabfs/internal/transport"
	"git.buetow.org/homelabfs/internal/vfs"
)

func uid(b byte) (u record.UUID) {
	for i := range u {
		u[i] = b
	}
	u[6], u[8] = u[6]&0x0f|0x40, u[8]&0x3f|0x80
	return u
}

var (
	nA, nB, nC, nD = uid(0x21), uid(0x22), uid(0x23), uid(0x24)
	vol1, vol2     = uid(0x31), uid(0x32)
	errCrash       = errors.New("injected controller crash")
)

func sorted(ids ...record.UUID) []record.UUID {
	slices.SortFunc(ids, func(a, b record.UUID) int { return bytes.Compare(a[:], b[:]) })
	return ids
}

// fixture is one closure on the coord memory backend with in-memory
// reference participants (Participant over memLocal) and a real controller
// record store.
type fixture struct {
	t        *testing.T
	ctx      context.Context
	mem      *coord.Memory
	op, ctl  *coord.MemoryClient
	policy   int64
	disk     *vfs.Simulator
	store    *transition.Store
	nodes    map[record.UUID]*memLocal
	auths    map[record.Hash]record.NormalAuthority
	initial  record.Hash
	logs     map[record.UUID]*transition.Log
	down     map[record.UUID]bool
	admitted []record.UUID
	crashAt  string
	launches int
	// registry is added to the observed registry revision; coord, when
	// set, replaces the controller's coordination client; tamper rewrites
	// a participant's answer on the wire.
	registry uint64
	coord    Coordination
	tamper   func(k transition.Key, a *Answer)
	// hook runs at every controller failpoint. unwritten names the
	// authorities under which A has published no slot. loseQuiesce: A shuts
	// its gate for I6, and stores and answers nothing.
	hook        func(point string)
	unwritten   map[record.Hash]bool
	loseQuiesce bool
}

func newFixture(t *testing.T, s []record.UUID, volumes ...record.UUID) *fixture {
	t.Helper()
	f := &fixture{t: t, ctx: t.Context(), nodes: map[record.UUID]*memLocal{}, auths: map[record.Hash]record.NormalAuthority{},
		logs: map[record.UUID]*transition.Log{}, down: map[record.UUID]bool{}, unwritten: map[record.Hash]bool{}, admitted: sorted(nA, nB, nC, nD)}
	var err error
	if f.mem, err = coord.NewMemory(uid(1)); err != nil {
		t.Fatal(err)
	}
	if f.op, err = f.mem.Connect(coord.Operator); err != nil {
		t.Fatal(err)
	}
	if f.ctl, err = f.mem.Connect(coord.Controller); err != nil {
		t.Fatal(err)
	}
	cfg := cluster.Config{Cluster: uid(1), Revision: 1}
	for i, n := range []record.UUID{nA, nB, nC, nD} {
		cfg.Nodes = append(cfg.Nodes, cluster.Node{ID: n, Admission: cluster.Admitted, Addresses: []netip.Addr{netip.AddrFrom4([4]byte{192, 0, 2, byte(i + 1)})}})
	}
	a := record.NormalAuthority{Cluster: uid(1), Registry: uid(2), RegistryRevision: 1, RecoveryGeneration: uid(3), Closure: uid(4), ManifestVersion: 1,
		Admitted: sorted(slices.Clone(s)...), FenceLineage: []record.Hash{sha256.Sum256([]byte("fence"))}}
	for i, v := range volumes {
		cfg.Volumes = append(cfg.Volumes, cluster.Volume{ID: v, History: cluster.History{Generation: uid(3), Configuration: uid(byte(0x40 + i)), Epoch: 1, CoordinatorTerm: 1},
			Members: []cluster.Member{{Node: nA, Role: cluster.Primary}, {Node: nB, Role: cluster.Sync}, {Node: nC, Role: cluster.Async}}})
		a.Volumes = append(a.Volumes, record.NormalVolume{Volume: v, Generation: uid(3), Configuration: uid(byte(0x40 + i)), Epoch: 1, Replicas: sorted(nA, nB, nC)})
	}
	for i, n := range []record.UUID{nA, nB, nC, nD} {
		f.nodes[n] = &memLocal{f: f, launch: record.Launch{Node: n, Incarnation: uid(byte(0x51 + i))}, answers: map[transition.Key]Answer{}, effects: map[transition.Key]int{}}
	}
	a.Sequencer, a.OwnerPartner = f.nodes[nA].launch, f.nodes[nB].launch
	snap, err := f.op.PutPolicy(f.ctx, 0, coord.Policy{Format: 1, Mode: coord.Normal, Registry: cfg})
	if err != nil {
		t.Fatal(err)
	}
	f.policy = snap.Revision
	if f.initial, err = record.NormalAuthorityHash(a); err != nil {
		t.Fatal(err)
	}
	f.auths[f.initial] = a
	if f.disk, err = vfs.NewSimulator(vfs.Config{Seed: 7, DataLoss: vfs.Lose, NamespaceLoss: vfs.Lose}); err != nil {
		t.Fatal(err)
	}
	if f.store, err = transition.NewStore(f.disk, uid(1)); err != nil {
		t.Fatal(err)
	}
	return f
}

// activated is the authority the activation names, else the initial one.
func (f *fixture) activated() (record.NormalAuthority, record.Hash) {
	act, err := f.ctl.GetActivation(f.ctx, f.auths[f.initial].Volumes[0].Volume)
	if err != nil {
		return f.auths[f.initial], f.initial
	}
	for h, a := range f.auths {
		if hexHash(h) == act.Activation.Authority {
			return a, h
		}
	}
	f.t.Fatalf("activation names an authority nobody installed: %s", act.Activation.Authority)
	return record.NormalAuthority{}, record.Hash{}
}

// changePolicy writes the policy again with the next registry revision. The
// observed registry revision of the view stays (f.registry), so that a test
// sees what the policy revision alone does.
func (f *fixture) changePolicy() {
	f.t.Helper()
	snap, err := f.ctl.GetPolicy(f.ctx)
	if err != nil {
		f.t.Fatal(err)
	}
	snap.Policy.Registry.Revision++
	if snap, err = f.op.PutPolicy(f.ctx, snap.Revision, snap.Policy); err != nil {
		f.t.Fatal(err)
	}
	f.policy = snap.Revision
}

func (f *fixture) view(context.Context) (View, error) {
	a, h := f.activated()
	v := View{Authority: a, RegistryRevision: 1 + f.registry, Admitted: f.admitted}
	if !f.unwritten[h] {
		v.Published = members(a)
	}
	for n, l := range f.nodes {
		if !f.down[n] {
			v.Alive = append(v.Alive, l.launch)
		}
	}
	for id, log := range f.logs {
		v.Superseded = append(v.Superseded, Superseded(log)...)
		if Ended(log) {
			v.Ended = append(v.Ended, id)
		}
		if owner, ok, err := f.store.Owner(f.ctx, a.Volumes[0].Volume); err == nil && ok && owner == id {
			v.Live = append(v.Live, Live{Attempt: id, Trigger: log.Header().Trigger, Quiesced: PastQuiesce(log)})
		}
	}
	return v, nil
}

func (f *fixture) authority(_ context.Context, h record.Hash) (record.NormalAuthority, error) {
	a, ok := f.auths[h]
	if !ok {
		return a, errors.New("fixture: unknown authority")
	}
	return a, nil
}

func (f *fixture) config(p Plan) Config {
	if f.coord != nil {
		return Config{Plan: p, Controller: record.Launch{Node: nA, Incarnation: uid(byte(0x70 + f.launches))}, PolicyRevision: f.policy,
			Coord: f.coord, Nodes: fixtureNodes{f}, View: f.view, Authority: f.authority, Reserve: 1 << 20}
	}
	return Config{Plan: p, Controller: record.Launch{Node: nA, Incarnation: uid(byte(0x70 + f.launches))}, PolicyRevision: f.policy,
		Coord: f.ctl, Nodes: fixtureNodes{f}, View: f.view, Authority: f.authority, Reserve: 1 << 20}
}

func (f *fixture) move(attempt byte, volume, leaving, target record.UUID) Plan {
	_, h := f.activated()
	return Plan{Attempt: uid(attempt), Profile: record.PlacementMove, Closure: uid(4), Volume: volume, Leaving: leaving, Target: target, Authority: h, RegistryRevision: 1}
}

func (f *fixture) admit(attempt byte, target record.UUID) Plan {
	_, h := f.activated()
	return Plan{Attempt: uid(attempt), Profile: record.PlacementAdmit, Closure: uid(4), Target: target, Authority: h, RegistryRevision: 1}
}

func (f *fixture) reinstall(attempt byte, stuck record.UUID) Plan {
	_, h := f.activated()
	return Plan{Attempt: uid(attempt), Profile: record.PlacementReinstall, Closure: uid(4), Authority: h, RegistryRevision: 1, Supersedes: []record.UUID{stuck}}
}

var testBackoff = transition.Backoff{Initial: time.Second, Max: time.Second, Retries: 2}

// begin checks the plan, creates the attempt and returns its controller.
func (f *fixture) begin(p Plan) (*transition.Controller, error) {
	cfg := f.config(p)
	log, err := Begin(f.ctx, f.store, cfg)
	if err != nil {
		return nil, err
	}
	f.logs[p.Attempt] = log
	return f.controller(cfg, log), nil
}

func (f *fixture) controller(cfg Config, log *transition.Log) *transition.Controller {
	cfg.Log = log
	a, err := New(cfg)
	if err != nil {
		f.t.Fatal(err)
	}
	tc := a.Controller(log, instantClock{}, testBackoff)
	tc.Failpoint = func(point string) error {
		if f.hook != nil {
			f.hook(point)
		}
		if point == f.crashAt {
			f.crashAt = ""
			return errCrash
		}
		return nil
	}
	c, err := transition.New(tc)
	if err != nil {
		f.t.Fatal(err)
	}
	return c
}

// restart crashes the controller's disk and reloads the attempt under a new
// controller launch.
func (f *fixture) restart(p Plan) *transition.Controller {
	f.t.Helper()
	f.disk.Crash()
	f.launches++
	var err error
	if f.store, err = transition.NewStore(f.disk, uid(1)); err != nil {
		f.t.Fatal(err)
	}
	cfg := f.config(p)
	log, err := f.store.Load(f.ctx, p.Attempt, cfg.Controller)
	if err != nil {
		f.t.Fatalf("reload: %v", err)
	}
	f.logs[p.Attempt] = log
	return f.controller(cfg, log)
}

func (f *fixture) serving(c *transition.Controller) transition.Status {
	f.t.Helper()
	s, err := c.Run(f.ctx)
	if err != nil || s.State != "SERVING" {
		f.t.Fatalf("run: %+v %+v %v", s, s.Transition, err)
	}
	return s
}

type instantClock struct{}

type firedTimer struct{ c chan time.Time }

func (t firedTimer) C() <-chan time.Time { return t.c }
func (firedTimer) Stop() bool            { return false }
func (instantClock) Now() time.Time      { return time.Unix(1_700_000_000, 0) }
func (instantClock) NewTimer(time.Duration) transport.Timer {
	t := firedTimer{make(chan time.Time, 1)}
	t.c <- time.Unix(1_700_000_000, 0)
	return t
}
func (instantClock) WithTimeout(ctx context.Context, _ time.Duration) (context.Context, context.CancelFunc) {
	return context.WithCancel(ctx)
}

// fixtureNodes routes requests to the reference participants.
type fixtureNodes struct{ f *fixture }

func (n fixtureNodes) Send(ctx context.Context, k transition.Key, to record.Launch, r Request) (Answer, error) {
	l := n.f.nodes[to.Node]
	if l == nil || n.f.down[to.Node] {
		return Answer{}, ErrUnreachable
	}
	if r.Quiesce != nil && n.f.loseQuiesce {
		_, err := l.Quiesce(ctx, *r.Quiesce)
		return Answer{}, errors.Join(ErrUnreachable, err)
	}
	a, err := (&Participant{Local: l}).Handle(ctx, k, to, r)
	if err == nil && n.f.tamper != nil {
		n.f.tamper(k, &a)
	}
	return a, err
}

func (n fixtureNodes) Answer(ctx context.Context, k transition.Key, node record.UUID) (Answer, bool, error) {
	l := n.f.nodes[node]
	if l == nil {
		return Answer{}, false, nil
	}
	return l.Load(ctx, k)
}

// memLocal is one node's local side in memory. It counts every side effect
// per idempotency key.
type memLocal struct {
	f         *fixture
	launch    record.Launch
	answers   map[transition.Key]Answer
	effects   map[transition.Key]int
	seq       uint64
	gate      Gate
	promised  uint64
	installed []record.Hash
	served    []record.NormalRef
	notReady  bool
	badGraph  bool
	// overFrontier: I6 reports a boundary above the issued frontier.
	// otherThrough: P2 records another cut than the requested boundary.
	overFrontier, otherThrough bool
	// open edits what A reports at I6 while a slot of its own is open.
	open func(*Quiesced)
	// closed is what I7 at this node makes of A's answer to I6.
	closed func(*Quiesced)
}

func (l *memLocal) Launch() record.Launch { return l.launch }

func (l *memLocal) Load(_ context.Context, k transition.Key) (Answer, bool, error) {
	a, ok := l.answers[k]
	return a, ok, nil
}

func (l *memLocal) Store(_ context.Context, k transition.Key, a Answer) error {
	if l.effects[k]++; l.effects[k] > 1 {
		l.f.t.Errorf("repeated side effect of step %d at %x", k.Code, l.launch.Node[:1])
	}
	l.answers[k] = a
	return nil
}

func (l *memLocal) Append(_ context.Context, op record.UUID, payload any) ([]byte, error) {
	a := l.f.auths[l.f.initial]
	v := a.Volumes[0]
	l.seq++
	return record.EncodeNormal(record.NormalRecord{Stream: record.OriginStream{Cluster: a.Cluster, Volume: v.Volume, Generation: v.Generation, Configuration: v.Configuration,
		Epoch: v.Epoch, Origin: l.launch.Node, Journal: uid(l.launch.Node[0] + 0x40)}, Sequence: l.seq, Operation: op, Creator: l.launch, Payload: payload})
}

func (l *memLocal) Promise(_ context.Context, _ record.NormalAuthority, p record.TransitionPromise) error {
	if p.Epoch < l.promised {
		return ErrSuperseded
	}
	l.promised = p.Epoch
	return nil
}

func (l *memLocal) Quiesce(_ context.Context, q Quiesce) (Quiesced, error) {
	if err := l.gate.Quiesce(q.Attempt, q.Epoch); err != nil {
		return Quiesced{}, err
	}
	out := Quiesced{IssuedThrough: 9}
	if l.overFrontier {
		out.IssuedThrough = 8
	}
	for _, v := range l.f.auths[q.Predecessor].Volumes {
		cert := record.NormalRef{Stream: record.OriginStream{Cluster: uid(1), Volume: v.Volume, Generation: v.Generation, Configuration: v.Configuration, Epoch: v.Epoch, Origin: nA, Journal: uid(0x61)},
			Sequence: 100, Creator: l.launch, Kind: record.NormalSelectionKind, SHA256: sha256.Sum256(v.Volume[:])}
		out.Boundary = append(out.Boundary, record.NormalCut{Volume: v.Volume, Selected: record.SelectedRef{Slot: record.OrderedSlot{Authority: q.Predecessor, Sequencer: l.launch, Serial: 9}, Certificate: cert}})
	}
	if l.open != nil {
		l.open(&out)
	}
	return out, nil
}

func (l *memLocal) CloseOrigin(_ context.Context, c OriginClose) (record.NormalRef, []record.NormalCut, bool, error) {
	if l.closed == nil {
		return record.NormalRef{}, nil, false, errors.New("memLocal: no head slot")
	}
	q := *l.f.nodes[nA].answers[transition.Key{Attempt: c.Attempt, Code: codeI6, Instance: nA}].Quiesced
	q.Boundary = slices.Clone(q.Boundary)
	l.closed(&q)
	return q.Boundary[0].Selected.Certificate, q.Boundary, true, nil
}

func (l *memLocal) Catchup(_ context.Context, c Catchup) (Receipt, bool, error) {
	if l.notReady {
		return Receipt{}, false, nil
	}
	return Receipt{Holder: l.launch, Checkpoint: sha256.Sum256([]byte("c0")), Volume: c.Volume, Predecessor: c.Predecessor}, true, nil
}

func (l *memLocal) Readiness(_ context.Context, r ReadinessRequest) (record.PlacementReadiness, bool, error) {
	if l.notReady {
		return record.PlacementReadiness{}, false, nil
	}
	through := r.Through
	if l.otherThrough {
		through.Selected.Slot.Serial--
	}
	return record.PlacementReadiness{Transition: r.Attempt, Volume: r.Volume, Predecessor: r.Predecessor, Checkpoint: sha256.Sum256([]byte("c0")),
		Base: through, Through: through, Replay: sha256.Sum256([]byte("replay")), Reserve: r.Reserve}, true, nil
}

func (l *memLocal) Install(in Install) (record.Hash, error) {
	if l.badGraph {
		delete(in.Graph.Frames, in.Manifest.Promises[0])
	}
	if _, err := VerifyInstall(in); err != nil {
		return record.Hash{}, err
	}
	h, err := record.NormalAuthorityHash(in.Installation.Authority)
	if err != nil {
		return h, err
	}
	l.installed = append(l.installed, h)
	l.f.auths[h] = in.Installation.Authority
	return transition.InstallationDigest(in.Installation)
}

func (l *memLocal) Reverify(context.Context, record.Hash) error { return nil }

func (l *memLocal) Serve(_ context.Context, attempt record.UUID, m record.NormalRef) error {
	l.served = append(l.served, m)
	if l.launch.Node == nA {
		return l.gate.Open(attempt)
	}
	return nil
}

func newDisk() (*vfs.Simulator, error) {
	return vfs.NewSimulator(vfs.Config{Seed: 11, DataLoss: vfs.Lose, NamespaceLoss: vfs.Lose})
}
