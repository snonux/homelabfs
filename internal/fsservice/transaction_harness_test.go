package fsservice

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"

	"git.buetow.org/homelabfs/internal/admission"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/storage"
	"git.buetow.org/homelabfs/internal/txconformance"
)

// txLog is A's origin journal. fail makes the numbered Sync (1 is the first)
// report an error.
type txLog struct {
	mu                sync.Mutex
	volatile, durable [][]byte
	syncs, fail       int
	appendsAfterFail  int
	appends           int
	failAppend        int // the numbered Append fails, later ones succeed
	unreadable        error
}

func (l *txLog) Append(frame []byte) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.fail > 0 && l.syncs >= l.fail || l.failAppend > 0 && l.appends >= l.failAppend {
		l.appendsAfterFail++
	}
	if l.appends++; l.appends == l.failAppend {
		return errors.New("injected append failure")
	}
	l.volatile = append(l.volatile, bytes.Clone(frame))
	return nil
}

func (l *txLog) Sync() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.syncs++; l.syncs == l.fail {
		return errors.New("injected sync failure")
	}
	l.durable, l.volatile = append(l.durable, l.volatile...), nil
	return nil
}

func (l *txLog) Empty() (bool, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.volatile)+len(l.durable) == 0, l.unreadable
}

// Holds reads the unsynced frames too.
func (l *txLog) Holds(authority record.Hash) (bool, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.unreadable != nil {
		return false, l.unreadable
	}
	return origintxn.HoldsAuthority(slices.Concat(l.durable, l.volatile), authority)
}

// txBarrier is one cache domain.
type txBarrier struct {
	mu      sync.Mutex
	changes []TransactionChange
	hold    func(context.Context) error
	none    bool
}

func (b *txBarrier) Hold(ctx context.Context, c TransactionChange) (record.Hash, error) {
	b.mu.Lock()
	b.changes = append(b.changes, c)
	hold, none := b.hold, b.none
	b.mu.Unlock()
	if hold != nil {
		if err := hold(ctx); err != nil {
			return record.Hash{}, err
		}
	}
	if none {
		return record.Hash{}, nil
	}
	return sha256.Sum256([]byte("cache held")), nil
}

func (b *txBarrier) set(hold func(context.Context) error, none bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.hold, b.none = hold, none
}

func (b *txBarrier) calls() []TransactionChange {
	b.mu.Lock()
	defer b.mu.Unlock()
	return slices.Clone(b.changes)
}

// txVerifier proves the publication evidence from its own bytes: the cut is
// the certificate, the certificate selects the COMPLETE, and COMPLETE commits
// the request whose claim the view publishes.
type txVerifier struct {
	mu        sync.Mutex
	refuse    logicalview.Phase
	published int
}

func (v *txVerifier) Check(ctx context.Context, c logicalview.Check) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	if c.Phase == v.refuse {
		return fsapi.Unavailable
	}
	if c.Phase != logicalview.TransactionPublished {
		return ctx.Err()
	}
	certificate, err := record.NormalReference(c.Evidence.Result)
	if err != nil || certificate != c.Evidence.Selected.Certificate {
		return fmt.Errorf("%w: certificate %v", fsapi.Stale, err)
	}
	selection, err := record.DecodeNormal(c.Evidence.Result)
	if err != nil {
		return err
	}
	grant, err := record.NormalReference(c.Evidence.Proof)
	if err != nil || selection.Payload.(record.SlotSelection).Grant != grant {
		return fmt.Errorf("%w: grant %v", fsapi.Stale, err)
	}
	rec, err := record.DecodeNormal(c.Evidence.Proof)
	if err != nil {
		return err
	}
	complete, ok := rec.Payload.(record.TxnComplete)
	if !ok || complete.Outcome.Outcome != record.TxnCommitted || transactionClaim(complete.ID) != c.Stage.Claim || !slices.Equal(c.Evidence.Acks, c.Domains) {
		return fsapi.Stale
	}
	v.published++
	return nil
}

// txHarness is node A's service, B's memory role and the wire between them.
// A goroutine moves messages, so no call waits on the test.
type txHarness struct {
	*TransactionService
	t        testing.TB
	fx       txconformance.Fixture
	config   TransactionConfig
	view     *logicalview.Store
	log      *txLog
	barriers []*txBarrier
	verifier *txVerifier
	memory   *origintxn.Memory
	partner  *origintxn.Memory // of the next service, see successor
	gate     *txGate
	base     logicalview.Config // of the first authority
	lineage  []record.NormalAuthority
	launches uint64
	copies   []origintxn.Equivalent // what every B so far had retained
	gone     []record.Launch

	mu      sync.Mutex
	cond    *sync.Cond
	queue   []origintxn.Message
	held    []origintxn.Message
	busy    bool
	stop    bool
	holding bool
	crash   bool
	// at runs before message n (from 1, both directions) moves and reports
	// whether to lose it. count is n; errs collects refused deliveries.
	at    func(n int) bool
	next  func(n int) bool // at, from the next reopen on
	count int
	twice bool
	errs  []error
}

func txView(fx txconformance.Fixture, configure func(*logicalview.Config)) (*logicalview.Store, logicalview.Config, *txVerifier, error) {
	verifier := &txVerifier{}
	a := record.NormalAuthority{Cluster: uid(410), Registry: uid(411), RegistryRevision: 1, RecoveryGeneration: uid(412), Closure: uid(413), ManifestVersion: 1,
		Admitted: []fsapi.UUID{uid(6), uid(8), uid(9)}, Sequencer: record.Launch{Node: uid(6), Incarnation: uid(7)}, OwnerPartner: record.Launch{Node: uid(8), Incarnation: uid(10)},
		FenceLineage: []record.Hash{sha256.Sum256([]byte("fixture exclusion"))}}
	config := logicalview.Config{Generation: uid(414), Domains: []logicalview.Domain{{ID: uid(415), Session: uid(416)}, {ID: uid(417), Session: uid(418)}}, Verifier: verifier,
		Limits: logicalview.Limits{MaxSnapshotBytes: 64 << 10, MaxClaimBytes: 64 << 10, Versions: 32, Claims: 32, Readers: 4, Identities: 256, Dependencies: 256}}
	for _, v := range fx.Volumes {
		position := fsapi.Position{Volume: v.Volume, Generation: uid(2), Configuration: uid(3), Epoch: 1}
		a.Volumes = append(a.Volumes, record.NormalVolume{Volume: v.Volume, Generation: position.Generation, Configuration: position.Configuration, Epoch: 1, Replicas: a.Admitted})
		config.Baseline = append(config.Baseline, txBaseline(v, position))
	}
	config.Authority = a
	budget, err := admission.New(logicalBudget())
	if err != nil {
		return nil, config, nil, err
	}
	config.Budget = budget
	if configure != nil {
		configure(&config)
	}
	view, err := logicalview.New(context.Background(), config)
	return view, config, verifier, err
}

// txBaseline builds one volume's snapshot from its fixture.
func txBaseline(v txconformance.VolumeSpec, position fsapi.Position) storage.Snapshot {
	allocation := uint64(1000)
	id := func() fsapi.ObjectID {
		allocation++
		return fsapi.ObjectID{Home: v.Volume, Allocation: uid(allocation)}
	}
	now := fixedClock{}.Now()
	root := id()
	nodes := append([]txconformance.Node{{Kind: fsapi.Directory, UID: txconformance.RootUID, GID: txconformance.RootGID, Mode: 0o755}}, v.Nodes...)
	ids := map[string]fsapi.ObjectID{"": root}
	objects := map[string]*storage.Object{}
	out := storage.Snapshot{Image: storage.Image{Version: 1, Volume: v.Volume, Root: root, Position: position}}
	data := map[fsapi.ObjectID][]byte{}
	for _, n := range nodes {
		o := storage.Object{LedgerRevision: 1, Attr: fsapi.Attr{Object: root, Kind: n.Kind, UID: n.UID, GID: n.GID, Mode: n.Mode, Nlink: 1, Revision: 1, Atime: now, Mtime: now, Ctime: now}}
		if n.Path != "" {
			o.Attr.Object = id()
			dir, name := "", n.Path
			if i := strings.LastIndexByte(n.Path, '/'); i >= 0 {
				dir, name = n.Path[:i], n.Path[i+1:]
			}
			target := o.Attr.Object
			out.Image.Entries = append(out.Image.Entries, storage.Entry{Parent: ids[dir], Name: name, Revision: 1, Target: &target})
			o.References = []storage.Reference{{Parent: ids[dir], Name: name, Revision: 1}}
			if n.Kind == fsapi.Directory {
				objects[dir].Attr.Nlink++
				o.Parent = &storage.Parent{Revision: 1, Object: ids[dir], EntryRevision: 1}
			}
		} else {
			o.Parent = &storage.Parent{Revision: 1, Object: root}
		}
		switch n.Kind {
		case fsapi.Directory:
			o.Attr.Nlink = 2
		case fsapi.Symlink:
			o.Text, o.Attr.Size = []byte(n.Target), int64(len(n.Target))
		case fsapi.Regular:
			o.Attr.Size = int64(len(n.Data))
			data[o.Attr.Object] = []byte(n.Data)
		}
		o.Descriptor = storage.Descriptor{Object: o.Attr.Object, Kind: n.Kind, Creation: uid(allocation + 5000)}
		ids[n.Path], objects[n.Path] = o.Attr.Object, &o
	}
	for _, o := range objects {
		out.Image.Objects = append(out.Image.Objects, *o)
	}
	slices.SortFunc(out.Image.Objects, func(a, b storage.Object) int { return compareID(a.Attr.Object, b.Attr.Object) })
	slices.SortFunc(out.Image.Entries, func(a, b storage.Entry) int {
		if n := compareID(a.Parent, b.Parent); n != 0 {
			return n
		}
		return strings.Compare(a.Name, b.Name)
	})
	for _, o := range out.Image.Objects {
		if o.Attr.Kind == fsapi.Regular {
			d := data[o.Attr.Object]
			out.Image.Payloads = append(out.Image.Payloads, storage.Payload{Object: o.Attr.Object, Size: o.Attr.Size, SHA256: storage.PayloadDigest(d)})
			out.Data = append(out.Data, d)
		}
	}
	return out
}

func (v *txVerifier) count() int {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.published
}

func newTxHarness(t testing.TB, fx txconformance.Fixture, configureView func(*logicalview.Config), configure func(*TransactionConfig)) (*txHarness, error) {
	view, viewConfig, verifier, err := txView(fx, configureView)
	if err != nil {
		return nil, err
	}
	h := &txHarness{t: t, fx: fx, view: view, verifier: verifier, log: &txLog{}}
	h.cond = sync.NewCond(&h.mu)
	h.base, h.gate, h.launches = viewConfig, &txGate{}, 600
	h.lineage = []record.NormalAuthority{viewConfig.Authority}
	h.config = TransactionConfig{View: view, Authority: viewConfig.Authority, Baseline: sha256.Sum256([]byte("baseline")), Journals: txJournals(viewConfig.Authority), Log: h.log, Carrier: h, FreshHistory: true, Clock: fixedClock{}, Gate: h.gate}
	for _, v := range fx.Volumes {
		h.config.Views = append(h.config.Views, TransactionView{ID: v.RWView, Volume: v.Volume}, TransactionView{ID: v.ROView, Volume: v.Volume, ReadOnly: true})
	}
	for _, d := range viewConfig.Domains {
		b := &txBarrier{}
		h.barriers = append(h.barriers, b)
		h.config.Caches = append(h.config.Caches, TransactionCache{Domain: d, Barrier: b})
	}
	h.memory = h.alone(&h.config, 0)
	if configure != nil {
		configure(&h.config)
	}
	if h.TransactionService, err = NewTransactionService(h.config); err != nil {
		return nil, err
	}
	done := make(chan struct{})
	go func() { defer close(done); h.wire() }()
	t.Cleanup(func() {
		h.Close()
		h.mu.Lock()
		h.stop = true
		h.cond.Broadcast()
		h.mu.Unlock()
		<-done
	})
	return h, nil
}

// alone gives c the order of an engine without a Machine, and returns B's memory role.
func (h *txHarness) alone(c *TransactionConfig, base uint64) *origintxn.Memory {
	h.t.Helper()
	order, err := origintxn.NewAlone(c.Authority, base)
	if err != nil {
		h.t.Fatal(err)
	}
	c.Order, c.Room, c.Place, c.Lock = order, order, order.Place, &sync.Mutex{}
	m := origintxn.NewMemory(origintxn.NewStreams(c.Authority.OwnerPartner, c.Journals), c.Authority)
	if err := order.Share(m, c.Baseline); err != nil {
		h.t.Fatal(err)
	}
	return m
}

// Send implements TransactionCarrier.
func (h *txHarness) Send(m origintxn.Message) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.queue = append(h.queue, m)
	if h.twice {
		h.queue = append(h.queue, m)
	}
	h.cond.Broadcast()
	return nil
}

func (h *txHarness) wire() {
	h.mu.Lock()
	defer h.mu.Unlock()
	for {
		h.busy = false
		h.cond.Broadcast()
		for len(h.queue) == 0 && !h.stop {
			h.cond.Wait()
		}
		if h.stop {
			return
		}
		m := h.queue[0]
		h.queue, h.busy = h.queue[1:], true
		if h.holding && m.Kind == origintxn.MsgGrant && m.Grant.Kind == record.TxnPreparedKind {
			h.held = append(h.held, m)
			continue
		}
		crash := h.crash && m.Grant.Kind == record.TxnInstallKind
		service, memory := h.TransactionService, h.memory
		h.mu.Unlock()
		var errs []error
		if crash {
			service.Close()
		} else {
			if !h.lost() {
				errs = append(errs, memory.Handle(m))
			}
			for _, reply := range memory.Outbox() {
				if !h.lost() {
					errs = append(errs, service.Deliver(reply))
				}
			}
		}
		h.mu.Lock()
		if err := errors.Join(errs...); err != nil {
			h.errs = append(h.errs, err)
		}
	}
}

// lost counts one message and asks at about it, without the wire's lock.
func (h *txHarness) lost() bool {
	h.mu.Lock()
	h.count++
	n, at := h.count, h.at
	h.mu.Unlock()
	return at != nil && at(n)
}

func (h *txHarness) moved() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.count
}

// idle waits until no message is queued or being handled.
func (h *txHarness) idle() {
	h.mu.Lock()
	defer h.mu.Unlock()
	for (h.busy || len(h.queue) > 0) && !h.stop {
		h.cond.Wait()
	}
}

func (h *txHarness) release() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.queue, h.held, h.holding = append(h.queue, h.held...), nil, false
	h.cond.Broadcast()
}

// Snapshot implements txconformance.Target: reachable objects only.
func (h *txHarness) Snapshot() (txconformance.State, error) {
	o, err := h.view.Begin(context.Background())
	if err != nil {
		return txconformance.State{}, err
	}
	defer func() { _ = o.Close() }()
	s := txconformance.State{Entries: map[txconformance.VolumePath]fsapi.ObjectID{}, Objects: map[fsapi.ObjectID]txconformance.ObjectState{}, Generation: h.Generation()}
	for _, v := range h.fx.Volumes {
		image, err := o.Image(context.Background(), v.Volume)
		if err != nil {
			return s, err
		}
		if err := h.snapshotDir(o, v.Volume, "", image.Root, s); err != nil {
			return s, err
		}
	}
	return s, nil
}

func (h *txHarness) snapshotDir(o *logicalview.Observation, volume fsapi.UUID, prefix string, dir fsapi.ObjectID, s txconformance.State) error {
	ctx := context.Background()
	entries, err := o.ReadDir(ctx, dir, "", 1024)
	if err != nil {
		return err
	}
	for _, e := range entries {
		object, err := o.Stat(ctx, *e.Target)
		if err != nil {
			return err
		}
		a := object.Attr
		state := txconformance.ObjectState{Kind: a.Kind, UID: a.UID, GID: a.GID, Mode: a.Mode, Nlink: a.Nlink, Symlink: string(object.Text)}
		if a.Kind == fsapi.Regular {
			data := make([]byte, a.Size)
			if _, err := o.Read(ctx, a.Object, data, 0); err != nil {
				return err
			}
			state.Hash = sha256.Sum256(data)
		}
		s.Entries[txconformance.Path(volume, prefix+e.Name)], s.Objects[a.Object] = a.Object, state
		if a.Kind == fsapi.Directory {
			if err := h.snapshotDir(o, volume, prefix+e.Name+"/", a.Object, s); err != nil {
				return err
			}
		}
	}
	return nil
}

// Aliases is nil: ordinary operations do not share this chain yet.
func (h *txHarness) Aliases() txconformance.AliasOps { return nil }

// GetStatus lets the wire settle first, so that a held request has its claim.
func (h *txHarness) GetStatus(r fsapi.IdentityRequest) *fsapi.Completion[fsapi.TransactionOutcome] {
	h.idle()
	return h.TransactionService.GetStatus(r)
}

// Cancel releases the held grant after the cancel is recorded: the protected
// ABORT itself needs the wire.
func (h *txHarness) Cancel(r fsapi.IdentityRequest) *fsapi.Completion[fsapi.TransactionOutcome] {
	c := h.TransactionService.Cancel(r)
	h.release()
	return c
}

// HoldApply holds every participant's prepare on the wire.
func (h *txHarness) HoldApply() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.holding = true
}

func (h *txHarness) ReleaseApply() error { h.release(); return nil }

// CrashAfterDecision stops A at its first install after a protected decision.
func (h *txHarness) CrashAfterDecision() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.crash = true
}

// Restart restarts A and waits until it serves again.
func (h *txHarness) Restart() error {
	if err := h.reopen(uid(6), uid(8)); err != nil {
		return err
	}
	select {
	case <-h.Resumed():
		return nil
	case <-h.t.Context().Done():
		return h.t.Context().Err()
	}
}
