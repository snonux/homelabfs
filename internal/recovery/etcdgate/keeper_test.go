package etcdgate

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/netip"
	"slices"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/fence"
	"git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/vfs"
)

func id(n byte) fsapi.UUID { var u fsapi.UUID; u[0], u[15] = 1, n; return u }

func launch(n byte) record.Launch {
	return record.Launch{Node: id(n), Incarnation: id(n + 28)}
}

var history1 = cluster.History{Generation: id(6), Configuration: id(7), Epoch: 1, CoordinatorTerm: 1}

func authorityOf(seq, partner byte, h cluster.History) record.NormalAuthority {
	nodes := []record.UUID{id(2), id(3), id(4)}
	return record.NormalAuthority{Cluster: id(1), Registry: id(8), RegistryRevision: 1, RecoveryGeneration: h.Generation, Closure: id(9), ManifestVersion: 1, Admitted: nodes,
		Volumes:   []record.NormalVolume{{Volume: id(5), Generation: h.Generation, Configuration: h.Configuration, Epoch: h.Epoch, Replicas: nodes}},
		Sequencer: launch(seq), OwnerPartner: launch(partner), FenceLineage: []record.Hash{sha256.Sum256([]byte("f"))}}
}

func hashOf(t *testing.T, a record.NormalAuthority) record.Hash {
	t.Helper()
	h, err := record.NormalAuthorityHash(a)
	if err != nil {
		t.Fatal(err)
	}
	return h
}

// fakeNode is node 4, C.
type fakeNode struct {
	authority   record.NormalAuthority
	hash        record.Hash
	installed   bool
	holds       error
	epoch, term uint64
	open, ended record.Hash
	saw         uint64
	onClose     func()
	life        byte
}

func (n *fakeNode) Local() record.Launch {
	return record.Launch{Node: id(4), Incarnation: id(32 + n.life)}
}
func (n *fakeNode) Installed() (record.NormalAuthority, record.Hash, bool) {
	return n.authority, n.hash, n.installed
}
func (n *fakeNode) Holds(record.Hash) error { return n.holds }
func (n *fakeNode) Floor(record.UUID) (uint64, uint64, error) {
	return n.epoch, n.term, nil
}
func (n *fakeNode) Raise(_ context.Context, _ record.UUID, g coord.Allocation) error {
	n.epoch, n.term = g.Grant.History.Epoch, g.Grant.History.CoordinatorTerm
	return nil
}
func (n *fakeNode) Saw(store uint64) { n.saw = store }
func (n *fakeNode) Close() {
	n.open = record.Hash{}
	if n.onClose != nil {
		n.onClose()
	}
}
func (n *fakeNode) End(h record.Hash)  { n.open, n.ended = record.Hash{}, h }
func (n *fakeNode) Open(h record.Hash) { n.open = h }

// disk is the control root of the node; fail refuses the n-th change from now on, and with crash all after it.
type disk struct {
	*vfs.Simulator
	fail  int
	crash bool
}

func (d *disk) step() error {
	if d.fail == 0 {
		return nil
	}
	if d.fail--; d.fail > 0 {
		return nil
	}
	if d.crash {
		d.fail = 1
	}
	return errors.New("injected")
}

func (d *disk) Rename(ctx context.Context, a, b string) error {
	if err := d.step(); err != nil {
		return err
	}
	return d.Simulator.Rename(ctx, a, b)
}

func (d *disk) SyncDir(ctx context.Context, a string) error {
	if err := d.step(); err != nil {
		return err
	}
	return d.Simulator.SyncDir(ctx, a)
}

type world struct {
	t                    *testing.T
	etcd                 *coord.Memory
	operator, controller *coord.MemoryClient
	reader, recorder     *coord.MemoryClient
	node                 *fakeNode
	disk                 *disk
	log                  *participant.GateLog
	k                    *Keeper
	store                uint64
	changes              []string
}

// GateLook gives the memory store an ID, as etcd has one.
func (w *world) GateLook(ctx context.Context, volume, node fsapi.UUID) (coord.GateLook, error) {
	look, err := w.reader.GateLook(ctx, volume, node)
	if err == nil {
		look.Store = w.store
	}
	return look, err
}

func newWorld(t *testing.T) *world {
	t.Helper()
	w := &world{t: t, store: 77}
	var err error
	if w.etcd, err = coord.NewMemory(id(1)); err != nil {
		t.Fatal(err)
	}
	for c, capability := range map[**coord.MemoryClient]coord.Capability{&w.operator: coord.Operator, &w.controller: coord.Controller, &w.recorder: coord.Controller, &w.reader: coord.Daemon} {
		if *c, err = w.etcd.Connect(capability); err != nil {
			t.Fatal(err)
		}
	}
	a := authorityOf(2, 3, history1)
	w.node = &fakeNode{authority: a, hash: hashOf(t, a), installed: true, epoch: 1, term: 1}
	sim, err := vfs.NewSimulator(vfs.Config{Seed: 1, DataLoss: vfs.Lose, NamespaceLoss: vfs.Lose})
	if err != nil {
		t.Fatal(err)
	}
	w.disk = &disk{Simulator: sim}
	w.start()
	return w
}

// start is the daemon's: the log and a Keeper.
func (w *world) start() {
	w.t.Helper()
	if w.k != nil {
		w.heard()
	}
	if w.log != nil {
		_ = w.log.Close()
	}
	var err error
	if w.log, err = participant.OpenGateLog(w.t.Context(), w.disk, id(1)); err != nil {
		w.t.Fatal(err)
	}
	w.k = New(Config{Node: w.node, Reader: w, Recorder: w.recorder, Log: w.log, Changed: func(s Status) { w.changes = append(w.changes, s.State) }})
}

func policy() coord.Policy {
	node := func(n byte) cluster.Node {
		return cluster.Node{ID: id(n), Admission: cluster.Admitted, Addresses: []netip.Addr{netip.AddrFrom4([4]byte{192, 0, 2, n})}}
	}
	return coord.Policy{Format: 1, Mode: coord.Normal, Registry: cluster.Config{Cluster: id(1), Revision: 1, Nodes: []cluster.Node{node(2), node(3), node(4)},
		Volumes: []cluster.Volume{{ID: id(5), History: history1, Members: []cluster.Member{{Node: id(2), Role: cluster.Primary}, {Node: id(3), Role: cluster.Sync}, {Node: id(4), Role: cluster.Async}}}}}}
}

func coordLaunch(l record.Launch) coord.Launch {
	return coord.Launch{Node: l.Node, Incarnation: l.Incarnation}
}

func (w *world) register() {
	w.t.Helper()
	if _, err := coord.RegisterFirst(w.t.Context(), w.operator.Client, w.controller.Client, policy(), coord.First{Volume: id(5), History: history1, Authority: hex.EncodeToString(w.node.hash[:]),
		Lineage: []string{strings.Repeat("0f", 32)}, Sequencer: coordLaunch(launch(2)), Partner: coordLaunch(launch(3))}); err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) reserve(attempt byte) {
	w.t.Helper()
	look, err := w.controller.GateLook(w.t.Context(), id(5), id(4))
	if err != nil {
		w.t.Fatal(err)
	}
	p, err := w.controller.GetPolicy(w.t.Context())
	if err == nil {
		_, err = w.controller.Reserve(w.t.Context(), coord.ReserveRequest{Attempt: id(attempt), Controller: coordLaunch(launch(3)), Trigger: coord.TriggerSequencer,
			Members: []coord.MemberRevision{{Volume: id(5), Revision: look.Grant.Revision}}, Predecessors: []string{hex.EncodeToString(w.node.hash[:])}, PolicyRevision: p.Revision})
	}
	if err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) round() { w.k.Round(w.t.Context()) }

// heard waits until Changed has heard all.
func (w *world) heard() []string {
	for talks := true; talks; time.Sleep(time.Millisecond) {
		w.k.mu.Lock()
		talks = w.k.telling
		w.k.mu.Unlock()
	}
	return w.changes
}

func (w *world) is(state string) Status {
	w.t.Helper()
	s := w.k.Status()
	if isOpen := w.node.open == w.node.hash; s.State != state || isOpen != (state == Open) {
		w.t.Fatalf("%+v, open %t; want %s", s, isOpen, state)
	}
	return s
}

func (w *world) kinds() (out []fence.RecordKind) {
	for _, r := range w.log.Records() {
		out = append(out, r.Kind)
	}
	return out
}

func (w *world) opened() *world {
	w.t.Helper()
	w.register()
	w.round()
	w.is(Open)
	if n := len(w.log.Records()); n != 0 {
		w.t.Fatalf("%d records without a detection", n)
	}
	return w
}

var oneOutage = []fence.RecordKind{fence.Detected, fence.FenceRequested, fence.Withdrawn}

// The first read that fails closes the gate, before anything is written; one good read opens it
// again, once etcd has the withdrawal.
func TestShortOutageEndsOpen(t *testing.T) {
	w := newWorld(t).opened()
	records := -1
	w.node.onClose = func() {
		if records < 0 {
			records = len(w.log.Records())
		}
	}
	w.etcd.SetQuorum(false)
	w.round()
	w.is(Closed)
	if w.node.saw != 0 {
		t.Fatalf("the node saw etcd %x in a look that failed", w.node.saw)
	}
	if records != 0 || !slices.Equal(w.kinds(), oneOutage[:2]) {
		t.Fatalf("closed after %d records; %v", records, w.kinds())
	}
	for range 50 { // a long one writes no more
		w.round()
	}
	w.is(Closed)
	w.etcd.SetQuorum(true)
	w.round()
	w.is(Open)
	look, err := w.reader.GateLook(t.Context(), id(5), id(4))
	if err != nil || look.Withdrawal == nil || look.Withdrawal.Withdrawal.Request != 2 || look.Withdrawal.Withdrawal.Ordinal != 3 || !slices.Equal(w.kinds(), oneOutage) {
		t.Fatalf("%+v, %v, %v", look.Withdrawal, err, w.kinds())
	}
	if w.node.saw != w.store {
		t.Fatalf("the node saw etcd %x", w.node.saw)
	}
	if s := w.k.Status(); s.Closings != 1 || !strings.Contains(s.Cause, "etcd was not read") || s.Waits != "" {
		t.Fatalf("%+v", s)
	}
}

// Nothing opens at first without the authority in etcd, the rights to record, and what the node knows.
func TestFirstOpening(t *testing.T) {
	w := newWorld(t)
	w.round()
	if s := w.is(Unconfirmed); !strings.Contains(s.Waits, "names no authority") {
		t.Fatalf("%+v", s)
	}
	w.register()
	w.node.holds = errors.New("no session with A")
	w.round()
	w.is(Unconfirmed)
	w.node.holds = nil
	w.recorder.SetPartition(true)
	w.round()
	if s := w.is(Unconfirmed); !strings.Contains(s.Waits, "takes no withdrawal") {
		t.Fatalf("%+v", s)
	}
	w.recorder.SetPartition(false)
	w.node.epoch = 2
	w.round()
	w.is(Unconfirmed)
	w.node.epoch, w.node.term = 0, 0 // the node started before the authority was registered
	w.round()
	w.is(Open)
	if w.node.epoch != 1 || w.node.term != 1 {
		t.Fatalf("the floor stays at %d", w.node.epoch)
	}
	w.node.installed = false
	w.round()
	w.is(Unconfirmed)
}

// Each of the three conditions alone keeps the gate closed.
func TestEachConditionAlone(t *testing.T) {
	for name, c := range map[string]struct{ breaks, heals func(*world) }{
		"the node":   {func(w *world) { w.node.holds = errors.New("no session") }, func(w *world) { w.node.holds = nil }},
		"the floor":  {func(w *world) { w.node.epoch, w.node.term = 2, 2 }, func(w *world) { w.node.epoch, w.node.term = 1, 1 }},
		"the record": {func(w *world) { w.recorder.SetPartition(true) }, func(w *world) { w.recorder.SetPartition(false) }},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t).opened()
			w.etcd.SetQuorum(false)
			w.round()
			w.etcd.SetQuorum(true)
			c.breaks(w)
			for range 5 {
				w.round()
				if s := w.is(Closed); s.Waits == "" {
					t.Fatal("nothing says why")
				}
			}
			c.heals(w)
			w.round()
			w.is(Open)
			if !slices.Equal(w.kinds(), oneOutage) {
				t.Fatalf("%v", w.kinds())
			}
		})
	}
}

// Etcd goes away again while the withdrawal waits: that is another detection, and the old withdrawal opens nothing.
func TestOutageDuringTheWithdrawal(t *testing.T) {
	w := newWorld(t).opened()
	w.reader.SetPartition(true)
	w.round()
	w.reader.SetPartition(false)
	w.recorder.SetPartition(true)
	w.round()
	w.is(Closed)
	w.reader.SetPartition(true)
	w.round()
	w.reader.SetPartition(false)
	w.recorder.SetPartition(false)
	w.round()
	w.is(Open)
	look, _ := w.reader.GateLook(t.Context(), id(5), id(4))
	if !slices.Equal(w.kinds(), append(slices.Clone(oneOutage), oneOutage...)) || look.Withdrawal.Withdrawal.Ordinal != 6 {
		t.Fatalf("%v, %+v", w.kinds(), look.Withdrawal)
	}
}

// The answer to the record is lost: the next round finds it in etcd, and it is there once.
func TestLostAcknowledgement(t *testing.T) {
	w := newWorld(t).opened()
	w.etcd.SetQuorum(false)
	w.round()
	w.etcd.SetQuorum(true)
	w.recorder.LoseNextCommitReply()
	w.round()
	w.is(Closed)
	at := w.etcd.SaveRevision().Revision()
	w.round()
	w.is(Open)
	if now := w.etcd.SaveRevision().Revision(); now != at {
		t.Fatalf("etcd went from %d to %d", at, now)
	}
}

// An attempt closes the gate for good, whether etcd was away meanwhile or not. A reservation alone writes no grant.
func TestAttemptEndsTheGate(t *testing.T) {
	for _, away := range []bool{false, true} {
		w := newWorld(t).opened()
		if away {
			w.reader.SetPartition(true)
			w.round()
			w.is(Closed)
		}
		w.reserve(40)
		w.reader.SetPartition(false)
		for range 3 {
			w.round()
		}
		s := w.is(Superseded)
		if w.node.ended != w.node.hash || w.node.epoch != 1 || !strings.Contains(s.Cause+s.Waits, "attempt") && !away {
			t.Fatalf("%+v, %+v", s, w.node)
		}
		look, _ := w.reader.GateLook(t.Context(), id(5), id(4))
		if look.Withdrawal != nil {
			t.Fatal("a withdrawal beside an attempt")
		}
		if _, err := w.controller.Activate(t.Context(), coord.ActivateRequest{Attempt: id(40), Authority: strings.Repeat("a2", 32), Manifest: strings.Repeat("b1", 32), Sequencer: coordLaunch(launch(3)), Partner: coordLaunch(launch(4)),
			Activations: []coord.MemberRevision{{Volume: id(5), Revision: look.Activation.Revision}}}); err != nil {
			t.Fatal(err)
		}
		w.round()
		w.is(Superseded)
		if w.node.epoch != 2 || w.node.term != 2 {
			t.Fatalf("the grant did not raise the floor: %d", w.node.epoch)
		}
	}
}

// The reservation comes between the look and the record: nothing is recorded, and the gate ends.
func TestReservationBeforeTheRecord(t *testing.T) {
	w := newWorld(t).opened()
	w.etcd.SetQuorum(false)
	w.round()
	w.etcd.SetQuorum(true)
	w.k.cfg.Recorder = beforeRecord{w.recorder.Client, func() { w.reserve(40) }}
	w.round()
	w.is(Closed)
	w.round()
	w.is(Superseded)
}

type beforeRecord struct {
	*coord.Client
	do func()
}

func (b beforeRecord) RecordWithdrawal(ctx context.Context, look coord.GateLook, w coord.Withdrawal) error {
	b.do()
	return b.Client.RecordWithdrawal(ctx, look, w)
}

// An etcd from an old copy never opens the gate, not even once it has as many revisions as before. Another etcd that
// answers for a while does not either, and the right one does again.
func TestEtcdFromAnOldCopy(t *testing.T) {
	w := newWorld(t).opened()
	old := w.etcd.SaveRevision()
	w.etcd.SetQuorum(false)
	w.round()
	w.etcd.SetQuorum(true)
	w.round()
	w.is(Open)
	if err := w.etcd.RestoreRevision(old); err != nil {
		t.Fatal(err)
	}
	w.round()
	s := w.is(Closed)
	if !strings.Contains(s.Cause, "went back") {
		t.Fatalf("%+v", s)
	}
	for range 5 {
		w.reserveNothing()
		w.round()
		w.is(Closed)
	}

	// What was forgotten is none of the keys that the gate reads, and may still have been an attempt that ended.
	w = newWorld(t).opened()
	old = w.etcd.SaveRevision()
	w.reserveNothing()
	w.round()
	w.is(Open)
	if err := w.etcd.RestoreRevision(old); err != nil {
		t.Fatal(err)
	}
	for range 5 {
		w.round()
		w.is(Closed)
		w.reserveNothing()
	}

	w = newWorld(t).opened()
	w.store = 78
	w.round()
	if s := w.is(Closed); !strings.Contains(s.Cause, "another etcd") {
		t.Fatalf("%+v", s)
	}
	w.round()
	w.is(Closed)
	w.store = 77
	w.round()
	w.is(Open)
}

// reserveNothing moves the revision of the store on.
func (w *world) reserveNothing() {
	w.t.Helper()
	p, err := w.reader.GetPolicy(w.t.Context())
	if err == nil {
		p.Policy.Registry.Revision++
		_, err = w.operator.PutPolicy(w.t.Context(), p.Revision, p.Policy)
	}
	if err != nil {
		w.t.Fatal(err)
	}
}

// Each write of the node's log fails once, at each point of an outage. The gate is closed meanwhile, opens in the
// end, and the log has the outage, whole.
func TestFailedWriteDoesNotEndTheGate(t *testing.T) {
	for at := 1; ; at++ {
		w := newWorld(t).opened()
		w.disk.fail = at
		w.etcd.SetQuorum(false)
		w.round()
		w.is(Closed)
		w.round()
		w.etcd.SetQuorum(true)
		for range 3 {
			w.round()
		}
		hit := w.disk.fail == 0
		w.disk.fail = 0
		w.is(Open)
		got := w.kinds()
		if len(got) < 3 || !slices.Equal(got[len(got)-3:], oneOutage) {
			t.Fatalf("write %d: %v", at, got)
		}
		if !hit {
			if at < 6 {
				t.Fatalf("only %d writes", at)
			}
			return
		}
	}
}

// The disk takes nothing at the second outage: the first one, which is over, does not open the gate.
func TestDetectionThatIsNotWritten(t *testing.T) {
	w := newWorld(t).opened()
	outage := func() {
		w.etcd.SetQuorum(false)
		w.round()
		w.etcd.SetQuorum(true)
	}
	outage()
	w.round()
	w.is(Open)
	w.disk.fail, w.disk.crash = 1, true
	outage()
	w.round()
	w.is(Closed)
	w.disk.fail = 0
	w.round()
	w.is(Open)
	if got := w.kinds(); !slices.Equal(got, append(slices.Clone(oneOutage), oneOutage...)) {
		t.Fatalf("%v", got)
	}
}

// The node ends at each write of an outage and starts again under a new launch, as a start is. The next
// outage of that launch ends open, and etcd has its withdrawal.
func TestCrashAtEachWrite(t *testing.T) {
	for at := 1; at < 12; at++ {
		w := newWorld(t).opened()
		w.disk.fail, w.disk.crash = at, true
		w.etcd.SetQuorum(false)
		w.round()
		w.etcd.SetQuorum(true)
		w.round()
		w.disk.Crash()
		w.disk.fail, w.disk.crash = 0, false
		w.node.life++
		w.start()
		w.is(Unconfirmed)
		w.round()
		w.is(Open)
		w.etcd.SetQuorum(false)
		w.round()
		w.is(Closed)
		w.etcd.SetQuorum(true)
		w.round()
		w.is(Open)
		look, _ := w.reader.GateLook(t.Context(), id(5), id(4))
		if look.Withdrawal == nil || look.Withdrawal.Withdrawal.Node.Incarnation != id(33) {
			t.Fatalf("write %d: %+v", at, look.Withdrawal)
		}
	}
}

// Another authority is installed in this launch: it starts closed and with nothing of the one before.
func TestAnotherAuthority(t *testing.T) {
	w := newWorld(t).opened()
	w.reserve(40)
	w.round()
	w.is(Superseded)
	look, _ := w.reader.GateLook(t.Context(), id(5), id(4))
	h := look.Reservation.Reservation.History
	next := authorityOf(3, 4, h)
	hash := hashOf(t, next)
	if _, err := w.controller.Activate(t.Context(), coord.ActivateRequest{Attempt: id(40), Authority: hex.EncodeToString(hash[:]), Manifest: strings.Repeat("b1", 32), Sequencer: coordLaunch(launch(3)), Partner: coordLaunch(launch(4)),
		Activations: []coord.MemberRevision{{Volume: id(5), Revision: look.Activation.Revision}}}); err != nil {
		t.Fatal(err)
	}
	w.node.authority, w.node.hash, w.node.epoch, w.node.term = next, hash, h.Epoch, h.CoordinatorTerm
	w.round()
	w.is(Open)
	w.etcd.SetQuorum(false)
	w.round()
	w.is(Closed)
	w.etcd.SetQuorum(true)
	w.round()
	w.is(Open)
	if want := []string{Open, Superseded, Unconfirmed, Open, Closed, Open}; !slices.Equal(w.heard(), want) {
		t.Fatalf("%v", w.changes)
	}
}

func TestShort(t *testing.T) {
	long := short(strings.Repeat("ä", 400))
	if len(long) > 300 || !bytes.HasPrefix([]byte(long), []byte("ää")) || strings.ContainsRune(long, '\uFFFD') || short("a\xffb") != "a" {
		t.Fatalf("%q", long)
	}
}
