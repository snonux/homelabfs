package normalnode

import (
	"context"
	"encoding/hex"
	"errors"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/promise"
	"git.buetow.org/homelabfs/internal/vfs"
)

// etcdHolds answers the activation of each volume, or the volume's error.
type etcdHolds struct {
	records map[record.UUID]coord.ActivationRecord
	errs    map[record.UUID]error
	err     error
}

func (e *etcdHolds) GetActivation(_ context.Context, v fsapi.UUID) (coord.ActivationRecord, error) {
	if e.err != nil {
		return coord.ActivationRecord{}, e.err
	}
	if err := e.errs[v]; err != nil {
		return coord.ActivationRecord{}, err
	}
	r, ok := e.records[v]
	if !ok {
		return r, coord.ErrNotFound
	}
	r.Activation.Lineage = slices.Clone(r.Activation.Lineage)
	return r, nil
}

func hexHash(h record.Hash) string { return hex.EncodeToString(h[:]) }

// activationOf is what I4 writes for a, with the given predecessors.
func activationOf(t *testing.T, a record.NormalAuthority, preds ...record.NormalAuthority) *etcdHolds {
	t.Helper()
	lineage := []string{hexHash(record.Hash{1})}
	if len(preds) > 0 {
		lineage = nil
	}
	for _, p := range preds {
		lineage = append(lineage, hexHash(ptHash(t, p)))
	}
	e := &etcdHolds{records: map[record.UUID]coord.ActivationRecord{}, errs: map[record.UUID]error{}}
	for _, v := range a.Volumes {
		e.records[v.Volume] = coord.ActivationRecord{Revision: 7, Activation: coord.Activation{Format: 1, Cluster: a.Cluster, Volume: v.Volume, Attempt: id(70),
			Authority: hexHash(ptHash(t, a)), Manifest: hexHash(record.Hash{2}), Sequencer: coord.Launch(a.Sequencer), Partner: coord.Launch(a.OwnerPartner), Lineage: lineage}}
	}
	return e
}

func (e *etcdHolds) edit(v record.UUID, change func(*coord.ActivationRecord)) *etcdHolds {
	r := e.records[v]
	change(&r)
	e.records[v] = r
	return e
}

// Etcd gives no usable answer at the restart: no authority at all, by the name of what is
// missing, whatever lies on the disk, and above all not the old one.
func TestChooseWithoutAnActivation(t *testing.T) {
	b := newBeside(t)
	next := nextPair(b.old, 2)
	b.store(next)
	v := b.old.Volumes[0].Volume
	third := nextPair(b.old, 8)
	ended, end := context.WithCancel(t.Context())
	end()
	bad := func(change func(*coord.ActivationRecord)) ActivationReader {
		return activationOf(t, next, b.old).edit(v, change)
	}
	for what, c := range map[string]struct {
		ctx  context.Context
		etcd ActivationReader
		want error
		also error
	}{
		"no client":        {t.Context(), nil, ErrActivationUnread, coord.ErrUnavailable},
		"unreachable":      {t.Context(), &etcdHolds{err: coord.ErrUnavailable}, ErrActivationUnread, coord.ErrUnavailable},
		"denied":           {t.Context(), &etcdHolds{err: coord.ErrDenied}, ErrActivationUnread, coord.ErrDenied},
		"the start ends":   {ended, activationOf(t, next, b.old), ErrActivationUnread, context.Canceled},
		"no activation":    {t.Context(), &etcdHolds{}, ErrNoActivation, nil},
		"no revision":      {t.Context(), bad(func(r *coord.ActivationRecord) { r.Revision = 0 }), ErrActivationUnread, nil},
		"another cluster":  {t.Context(), bad(func(r *coord.ActivationRecord) { r.Activation.Cluster = id(90) }), ErrActivationUnread, nil},
		"another volume":   {t.Context(), bad(func(r *coord.ActivationRecord) { r.Activation.Volume = id(90) }), ErrActivationUnread, nil},
		"no hash":          {t.Context(), bad(func(r *coord.ActivationRecord) { r.Activation.Authority = "abcd" }), ErrActivationUnread, nil},
		"a third one":      {t.Context(), activationOf(t, third, b.old), ErrSuccessorAbsent, nil},
		"other sequencer":  {t.Context(), bad(func(r *coord.ActivationRecord) { r.Activation.Sequencer.Incarnation = id(91) }), ErrActivationRoles, nil},
		"other partner":    {t.Context(), bad(func(r *coord.ActivationRecord) { r.Activation.Partner.Incarnation = id(91) }), ErrActivationRoles, nil},
		"unknown lineage":  {t.Context(), activationOf(t, next, third), ErrNotSuccessor, nil},
		"old, other roles": {t.Context(), activationOf(t, b.old).edit(v, func(r *coord.ActivationRecord) { r.Activation.Partner.Incarnation = id(91) }), ErrActivationRoles, nil},
	} {
		got, err := b.process().Choose(c.ctx, c.etcd)
		if !errors.Is(err, c.want) || c.also != nil && !errors.Is(err, c.also) {
			t.Errorf("%s: %v", what, err)
		}
		if got.Hash != (record.Hash{}) || got.Successor || len(got.Authority.Admitted) != 0 {
			t.Errorf("%s: an authority beside the error: %+v", what, got)
		}
	}
	b.oldUntouched()
}

// Over several volumes only one whole vector counts.
func TestChooseOverSeveralVolumes(t *testing.T) {
	b := newBeside(t)
	v := b.old.Volumes[0]
	v.Volume = id(21)
	b.old.Volumes = append(b.old.Volumes, v)
	raw, err := record.EncodeNormalAuthority(b.old)
	if err != nil {
		t.Fatal(err)
	}
	writeRaw(t, b.name, string(raw), 0o600)
	next := nextPair(b.old, 2)
	b.store(next)
	whole := func() *etcdHolds { return activationOf(t, next, b.old) }
	if c, err := b.process().Choose(t.Context(), whole()); err != nil || !c.Successor {
		t.Fatalf("the whole vector: %v", err)
	}
	for _, volume := range []record.UUID{id(13), id(21)} {
		for what, change := range map[string]func(*coord.ActivationRecord){
			"revision": func(r *coord.ActivationRecord) { r.Revision++ },
			"attempt":  func(r *coord.ActivationRecord) { r.Activation.Attempt = id(71) },
			"manifest": func(r *coord.ActivationRecord) { r.Activation.Manifest = hexHash(record.Hash{3}) },
			"partner":  func(r *coord.ActivationRecord) { r.Activation.Partner.Incarnation = id(91) },
			"lineage":  func(r *coord.ActivationRecord) { r.Activation.Lineage = []string{hexHash(record.Hash{3})} },
			"authority": func(r *coord.ActivationRecord) {
				r.Activation = activationOf(t, b.old).records[r.Activation.Volume].Activation
			},
		} {
			if _, err := b.process().Choose(t.Context(), whole().edit(volume, change)); !errors.Is(err, ErrActivationMixed) {
				t.Errorf("volume %v, another %s: %v", volume, what, err)
			}
		}
		partial := whole()
		delete(partial.records, volume)
		if _, err := b.process().Choose(t.Context(), partial); !errors.Is(err, ErrActivationMixed) {
			t.Errorf("volume %v without one: %v", volume, err)
		}
		away := whole()
		away.errs[volume] = coord.ErrUnavailable
		if _, err := b.process().Choose(t.Context(), away); !errors.Is(err, ErrActivationUnread) || !errors.Is(err, coord.ErrUnavailable) {
			t.Errorf("volume %v not answered: %v", volume, err)
		}
	}
}

// A file that came to its name by other hands is no successor because etcd names it.
func TestChooseChecksTheStoredOne(t *testing.T) {
	for what, edit := range notSuccessors {
		b := newBeside(t)
		next, preds := nextPair(b.old, 2), b.preds()
		edit(&next, &preds)
		raw, err := record.EncodeNormalAuthority(next)
		if err != nil {
			t.Fatalf("%s: %v", what, err)
		}
		writeRaw(t, b.path(next), string(raw), 0o600)
		etcd := activationOf(t, next, b.old)
		for _, v := range b.old.Volumes { // as etcd would hold it for this closure
			etcd.records[v.Volume] = etcd.records[next.Volumes[0].Volume]
			etcd.edit(v.Volume, func(r *coord.ActivationRecord) {
				r.Activation.Volume, r.Activation.Cluster = v.Volume, b.old.Cluster
				if len(preds) != 1 || preds[0] != b.preds()[0] {
					r.Activation.Lineage = []string{hexHash(record.Hash{7})}
				}
			})
		}
		if _, err := b.process().Choose(t.Context(), etcd); !errors.Is(err, ErrNotSuccessor) {
			t.Errorf("%s: %v", what, err)
		}
	}
}

// The operator's way out of a damaged file: it is moved out, and a copy of another node's file of that name is put
// there by hand.
func TestChooseTakesACopyFromAnotherNode(t *testing.T) {
	b, other := newBeside(t), newBeside(t)
	next := nextPair(b.old, 2)
	other.store(next)
	writeRaw(t, b.path(next), "torn", 0o600)
	etcd := activationOf(t, next, b.old)
	if _, err := b.process().Choose(t.Context(), etcd); !errors.Is(err, ErrSuccessorFile) {
		t.Fatal(err)
	}
	if err := os.Rename(b.path(next), filepath.Join(t.TempDir(), "kept")); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(other.path(next))
	if err != nil {
		t.Fatal(err)
	}
	writeRaw(t, b.path(next), string(raw), 0o600)
	b.chosen(0, next)
	b.disk.powerCut(false) // the start that chose it synced it
	b.chosen(0, next)
}

// Without a usable installed file nothing can be compared and nothing is chosen.
func TestChooseWithoutTheInstalledFile(t *testing.T) {
	b := newBeside(t)
	next := nextPair(b.old, 2)
	b.store(next)
	if err := os.Remove(b.name); err != nil {
		t.Fatal(err)
	}
	if _, err := b.process().Choose(t.Context(), activationOf(t, next, b.old)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("absent: %v", err)
	}
	writeRaw(t, b.name, "damaged", 0o600)
	if c, err := b.process().Choose(t.Context(), activationOf(t, next, b.old)); err == nil {
		t.Fatalf("damaged: %+v", c)
	}
}

// coordinated is a coordinator that has activated old, as the first authority.
type coordinated struct {
	t        *testing.T
	memory   *coord.Memory
	daemon   *coord.Client
	control  *coord.Client
	policy   int64
	attempts []record.UUID
}

func newCoordinated(t *testing.T, nodes []record.UUID, volume record.UUID) *coordinated {
	t.Helper()
	m, err := coord.NewMemory(id(1))
	if err != nil {
		t.Fatal(err)
	}
	connect := func(as coord.Capability) *coord.Client {
		c, err := m.Connect(as)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = c.Close() })
		return c.Client
	}
	p := coord.Policy{Format: 1, Mode: coord.Normal, Registry: cluster.Config{Cluster: id(1), Revision: 1,
		Volumes: []cluster.Volume{{ID: volume, History: cluster.History{Generation: id(11), Configuration: id(15), Epoch: 1, CoordinatorTerm: 1}}}}}
	for i, role := range []cluster.Role{cluster.Primary, cluster.Sync, cluster.Async} {
		p.Registry.Nodes = append(p.Registry.Nodes, cluster.Node{ID: nodes[i], Admission: cluster.Admitted, Addresses: []netip.Addr{netip.AddrFrom4([4]byte{127, 0, 0, byte(i + 2)})}})
		p.Registry.Volumes[0].Members = append(p.Registry.Volumes[0].Members, cluster.Member{Node: nodes[i], Role: role})
	}
	snapshot, err := connect(coord.Operator).PutPolicy(t.Context(), 0, p)
	if err != nil {
		t.Fatal(err)
	}
	return &coordinated{t: t, memory: m, daemon: connect(coord.Daemon), control: connect(coord.Controller), policy: snapshot.Revision}
}

// reserve is D2 over the volume, and returns a with the reserved history (I1).
func (c *coordinated) reserve(attempt byte, a record.NormalAuthority, pred record.Hash) record.NormalAuthority {
	c.t.Helper()
	v := a.Volumes[0].Volume
	req := coord.ReserveRequest{Attempt: id(attempt), Controller: coord.Launch(a.Sequencer), Trigger: coord.TriggerSequencer, Members: []coord.MemberRevision{{Volume: v, Revision: c.grant(v)}},
		Predecessors: []string{hexHash(pred)}, PolicyRevision: c.policy, Supersedes: c.attempts}
	r, err := c.control.Reserve(c.t.Context(), req)
	if err != nil {
		c.t.Fatal(err)
	}
	c.attempts = []record.UUID{id(attempt)}
	a.Volumes = slices.Clone(a.Volumes)
	h := r.Attempt.Reserved[0].History
	a.RecoveryGeneration, a.Volumes[0].Configuration, a.Volumes[0].Epoch = h.Generation, h.Configuration, h.Epoch
	return a
}

func (c *coordinated) grant(v record.UUID) int64 {
	g, err := c.control.GetGrant(c.t.Context(), v)
	if err != nil && !errors.Is(err, coord.ErrNotFound) {
		c.t.Fatal(err)
	}
	return g.Revision
}

// activate is I4.
func (c *coordinated) activate(attempt byte, a record.NormalAuthority) error {
	c.t.Helper()
	v := a.Volumes[0].Volume
	x, err := c.control.GetActivation(c.t.Context(), v)
	if err != nil && !errors.Is(err, coord.ErrNotFound) {
		c.t.Fatal(err)
	}
	_, err = c.control.Activate(c.t.Context(), coord.ActivateRequest{Attempt: id(attempt), Authority: hexHash(ptHash(c.t, a)), Manifest: hexHash(record.Hash{2}),
		Sequencer: coord.Launch(a.Sequencer), Partner: coord.Launch(a.OwnerPartner), Activations: []coord.MemberRevision{{Volume: v, Revision: x.Revision}}})
	return err
}

// The whole way with the coordinator's own records and a real promise floor: an attempt
// dies between I3 and I4, the next one stores its own and is activated, and at each point
// the node starts again. Before I4 the start keeps the old authority, which the floor
// refuses, so it waits; without etcd it has none; after I4 it has the successor.
func TestSuccessorAroundTheActivation(t *testing.T) {
	b := newBeside(t)
	c := newCoordinated(t, b.old.Admitted, b.old.Volumes[0].Volume)
	b.old = c.reserve(50, b.old, record.Hash{1})
	raw, err := record.EncodeNormalAuthority(b.old)
	if err != nil {
		t.Fatal(err)
	}
	b.raw = string(raw)
	writeRaw(t, b.name, b.raw, 0o600)
	b.disk.settle()
	if _, err := b.process().Choose(t.Context(), c.daemon); !errors.Is(err, ErrNoActivation) {
		t.Fatalf("reserved, not activated: %v", err)
	}
	if err := c.activate(50, b.old); err != nil {
		t.Fatal(err)
	}
	floor := floorOver(t, b.old, c.daemon)
	if err := floor.Closed(b.old); err != nil {
		t.Fatal(err)
	}
	oldChosen := func(when string) {
		t.Helper()
		b.disk.powerCut(false)
		got, err := b.process().Choose(t.Context(), c.daemon)
		if err != nil || got.Successor || got.Hash != ptHash(t, b.old) {
			t.Fatalf("%s: %+v %v", when, got, err)
		}
		if err := floor.Closed(got.Authority); !errors.Is(err, promise.ErrClosed) {
			t.Fatalf("%s: the floor lets the old one through: %v", when, err)
		}
	}
	promised := func(epoch uint64, attempt byte) {
		t.Helper()
		p := ptPromise(id(attempt), b.old, epoch)
		p.RegistryRevision, p.Term = b.old.RegistryRevision, epoch
		if r, err := floor.Promise(t.Context(), b.old, p, c.daemon); err != nil || r.Outcome != promise.Accepted {
			t.Fatalf("C1: %+v %v", r, err)
		}
	}

	first := c.reserve(51, nextPair(b.old, 2), ptHash(t, b.old))
	promised(first.Volumes[0].Epoch, 51)
	b.store(first)
	oldChosen("the first attempt died between I3 and I4")

	second := c.reserve(52, nextPair(b.old, 2), ptHash(t, b.old))
	promised(second.Volumes[0].Epoch, 52)
	b.store(second)
	oldChosen("before I4")
	if err := c.activate(51, first); err == nil {
		t.Fatal("the superseded attempt was activated")
	}
	if err := c.activate(52, second); err != nil {
		t.Fatal(err)
	}
	c.memory.SetQuorum(false)
	if _, err := b.process().Choose(t.Context(), c.daemon); !errors.Is(err, ErrActivationUnread) || !errors.Is(err, coord.ErrUnavailable) {
		t.Fatalf("etcd gone at the restart: %v", err)
	}
	c.memory.SetQuorum(true)
	b.disk.powerCut(false)
	got, err := b.process().Choose(t.Context(), c.daemon)
	if err != nil || !got.Successor || got.Hash != ptHash(t, second) {
		t.Fatalf("after I4: %+v %v", got, err)
	}
	if err := floor.Closed(got.Authority); err != nil {
		t.Fatalf("the floor refuses the successor: %v", err)
	}
	if err := floor.Closed(first); !errors.Is(err, promise.ErrClosed) {
		t.Fatalf("the floor lets the first attempt's through: %v", err)
	}
	b.oldUntouched()
}

// floorOver is a promise store on a disk of its own, ready for a's volume.
func floorOver(t *testing.T, a record.NormalAuthority, grants promise.GrantReader) *promise.Store {
	t.Helper()
	root, err := vfs.NewOS(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = root.Close() })
	s, err := promise.Open(t.Context(), root, promise.Config{Cluster: a.Cluster, Generation: a.RecoveryGeneration})
	if err != nil {
		t.Fatal(err)
	}
	l := promise.Lineage{Cluster: a.Cluster, Generation: a.RecoveryGeneration, Volume: a.Volumes[0].Volume}
	for _, want := range []promise.StartupState{promise.StartupRecoveryOnly, promise.StartupReady} { // the first takes the grant's counters
		if st, err := s.Startup(t.Context(), l, nil, grants); err != nil || st != want {
			t.Fatal(st, err)
		}
	}
	return s
}
