package sequencer_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/admission"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/replication/memory"
	"git.buetow.org/homelabfs/internal/replication/sequencer"
)

var second = uid(9) // the closure's other member volume

// roomLedger is one stream of A that can keep room. next, if set, decides about each
// append before it happens.
type roomLedger struct {
	*ledger
	room, kept int  // bytes
	most       int  // the largest reservation
	never      bool // no reservation can ever fit
	next       func() error
}

func (l *roomLedger) KeepRun(r segment.RunRoom) (func(), error) {
	bytes := int(r.Bytes)
	if l.never {
		return nil, segment.ErrNeverFits
	}
	if bytes > l.room-l.kept {
		return nil, segment.ErrNoRoom
	}
	l.kept, l.most = l.kept+bytes, max(l.most, bytes)
	return func() { l.kept -= bytes }, nil
}

func (l *roomLedger) Install(ctx context.Context, ref record.NormalRef, raw []byte) error {
	if l.next != nil {
		if err := l.next(); err != nil {
			return err
		}
	}
	return l.ledger.Install(ctx, ref, raw)
}

// headView is a view that accepts a slot above its visible cut without a proof. The
// real one does so only with part 4b; its images do not matter here.
type headView struct{ *logicalview.Store }

func (headView) Stage(_ context.Context, s logicalview.Stage) (record.Hash, error) {
	return sha256.Sum256([]byte{byte(s.Slot.Serial)}), nil
}
func (headView) Unstage(fsapi.UUID, record.Hash) error               { return nil }
func (headView) Select(context.Context, logicalview.Evidence) error  { return nil }
func (headView) Publish(context.Context, logicalview.Evidence) error { return nil }

// renames plans every request as one rename from the first volume to the second.
// extra makes the redo of the first volume that much longer.
type renames struct {
	published []uint64
	extra     int
	reject    fsapi.TransactionCode // instead of any plan
	full      bool                  // as much as the service's planner can say: see Plan
}

func (p *renames) Plan(_ record.TxnID, _ record.OriginalRequest, credentials record.Credentials) (origintxn.Plan, fsapi.TransactionCode) {
	object := record.ObjectID{Home: volume, Allocation: uid(71)}
	from, to := record.ObjectID{Home: volume, Allocation: uid(72)}, record.ObjectID{Home: second, Allocation: uid(73)}
	if p.reject != 0 {
		return origintxn.Plan{}, p.reject
	}
	plan := origintxn.Plan{Participants: []record.UUID{volume, second}, Source: object,
		Intent: record.Intent{Kind: 7, Arguments: record.Rename{SourceParent: from, SourceName: "a", Source: object, DestinationParent: to, DestinationName: "b", Policy: 1, Noop: !p.full}},
		Redo: map[record.UUID]record.Redo{
			volume: {Entries: []record.EntryEdit{{Parent: from, Name: "a", Before: record.EntryState{Revision: 1, Target: &object}, After: record.EntryState{Revision: 2}}}},
			second: {Entries: []record.EntryEdit{{Parent: to, Name: "b", Before: record.EntryState{}, After: record.EntryState{Revision: 1, Target: &object}}}}}}
	redo := plan.Redo[volume]
	for i := 1; i < p.extra; i++ {
		redo.Entries = append(redo.Entries, record.EntryEdit{Parent: from, Name: fmt.Sprintf("b%0200d", i), Before: record.EntryState{}, After: record.EntryState{Revision: 1, Target: &object}})
	}
	if p.full { // four authorizations with the credentials, and a symlink that replaces another
		replaced := record.ObjectID{Home: volume, Allocation: uid(74)}
		for _, o := range []record.ObjectID{object, from, replaced, to} {
			plan.Authorizations = append(plan.Authorizations, record.Authorization{Object: o, ObjectRevision: 1, View: uid(55), PolicyRevision: 1, Credentials: credentials})
		}
		for _, o := range []record.ObjectID{object, replaced} {
			edit := record.ObjectEdit{Object: o, ExpectedRevision: 1, After: record.Metadata{Revision: 2, Type: 3, Size: 4096, Nlink: 1, SymlinkText: bytes.Repeat([]byte("s"), 4096)}}
			redo.Objects = append(redo.Objects, edit)
			plan.Intent.SelectedMetadata = append(plan.Intent.SelectedMetadata, edit)
		}
	}
	plan.Redo[volume] = redo
	return plan, 0
}
func (*renames) Install(record.TxnID, record.UUID, record.Redo) {}
func (p *renames) Publish(_ record.TxnID, generation uint64) {
	p.published = append(p.published, generation)
}
func (*renames) Discard(record.TxnID) {}

// gate answers for O, M, the view and the cache domains.
type gate struct {
	wait    bool
	refuse  error
	asked   []origintxn.RunRequest
	entered int
	waiting map[record.UUID]bool // runs that Enter told to wait
}

func (g *gate) Enter(r origintxn.RunRequest) (bool, error) {
	g.asked = append(g.asked, r)
	if g.waiting == nil {
		g.waiting = map[record.UUID]bool{}
	}
	g.waiting[r.Operations[0]] = g.wait && g.refuse == nil
	if g.wait || g.refuse != nil {
		return false, g.refuse
	}
	g.entered++
	return true, nil
}
func (g *gate) Leave(r origintxn.RunRequest) {
	if !g.waiting[r.Operations[0]] {
		g.entered--
	}
	delete(g.waiting, r.Operations[0])
}

type frameLog struct{}

func (frameLog) Append([]byte) error { return nil }
func (frameLog) Sync() error         { return nil }

// mixed is a closure of two volumes whose one Machine orders ordinary writes and
// the phases of the real engine, with real M and O roles.
type mixed struct {
	*fixture
	seq       *origintxn.Sequencer
	mem       map[record.Launch]*origintxn.Memory
	org       map[record.Launch]*origintxn.Origin
	ledgers   map[record.UUID]*roomLedger
	fullA     *fullable
	orders    map[record.Launch]*memory.OneOrder
	gate      *gate
	plans     *renames
	counted   *editedPlanner // of newSeen
	session   fsapi.SessionID
	ops       byte
	queue     []origintxn.Message
	replies   []origintxn.Reply
	failed    []error
	refused   []origintxn.Message          // the messages of failed
	intercept func(origintxn.Message) bool // true: the message is lost
}

// streamOfA is A's own stream; fullA makes one that can be full.
func (x *mixed) streamOfA() sequencer.Ledger {
	if x.fullA != nil {
		x.fullA.roomLedger = x.ledgers[volume]
		return x.fullA
	}
	return x.ledgers[volume]
}

const mixedBase = 40 // what an old chain resolved, in the tests of a successor's generations

func newMixed(t *testing.T) *mixed {
	t.Helper()
	x := newMixedWith(t, func(m *sequencer.Machine, ledgers map[record.UUID]sequencer.Ledger) error {
		return m.AllowRuns(t, ledgers, mixedBase)
	})
	x.share()
	return x
}

// share gives both nodes their real ordinary role, and one order for it and the phase role.
func (x *mixed) share() {
	x.t.Helper()
	x.real, x.orders = map[record.Launch]*memory.Recipient{}, map[record.Launch]*memory.OneOrder{}
	base := record.Hash(sha256.Sum256([]byte("baseline")))
	for l, head := range map[record.Launch]func() *record.SelectedRef{launchA: func() *record.SelectedRef { return x.machine.Last() }, launchB: nil} {
		order, err := memory.NewOneOrder(l, x.authority, base, head)
		if err != nil {
			x.t.Fatal(err)
		}
		x.orders[l] = order
		x.sharePhases(l)
		r := admission.Resources{Bytes: 64 << 20, Operations: 4096, OwnerRAM: 64 << 20, Dependencies: 64 << 20}
		if x.real[l], err = memory.New(memory.Config{Self: l, Authority: x.authority, Baseline: base, Limits: admission.Limits{Global: r, PerPeer: r, PerVolume: r}, Stream: mStream{x.fixture, l}, OneOrder: order}); err != nil {
			x.t.Fatal(err)
		}
	}
	x.learn = x.orders[launchB].Learn
}

// sharePhases gives the node's order to its phase role, also to one that was made again.
func (x *mixed) sharePhases(l record.Launch) {
	x.t.Helper()
	if err := x.mem[l].Share(x.orders[l], sha256.Sum256([]byte("baseline"))); err != nil {
		x.t.Fatal(err)
	}
}

func newMixedWith(t *testing.T, enable func(*sequencer.Machine, map[record.UUID]sequencer.Ledger) error, full ...*fullable) *mixed {
	t.Helper()
	f := newFixture
	if len(full) > 0 { // for hundreds of writes
		f = func(t *testing.T) *fixture {
			return newFixtureWith(t, baseline(), logicalview.Limits{MaxSnapshotBytes: 64 << 10, MaxClaimBytes: 64 << 10, Versions: 32, Claims: 32, Handles: 8, Readers: 4, Dependencies: 32, Identities: 8192})
		}
	}
	x := &mixed{fixture: f(t), mem: map[record.Launch]*origintxn.Memory{}, org: map[record.Launch]*origintxn.Origin{}, gate: &gate{}, plans: &renames{}}
	if len(full) > 0 {
		x.fullA = full[0]
	}
	v := x.authority.Volumes[0]
	v.Volume = second
	x.authority.Volumes = append(slices.Clone(x.authority.Volumes), v)
	x.ledgers = map[record.UUID]*roomLedger{volume: {ledger: x.ledger, room: 1 << 30}, second: {ledger: &ledger{}, room: 1 << 30}}
	var err error
	x.machine, err = sequencer.New(sequencer.Config{Authority: x.authority, Closure: "closure", Stream: x.stream(launchA.Node), Baseline: sha256.Sum256([]byte("baseline")),
		Planner: x.planner, View: headView{x.view}, Verifier: allow{}, Ledger: x.streamOfA(), Frames: x.flaky, Network: x.net, Budget: x.budget, Issued: x.issued})
	if err != nil {
		t.Fatal(err)
	}
	if err := enable(x.machine, map[record.UUID]sequencer.Ledger{second: x.ledgers[second]}); err != nil {
		t.Fatal(err)
	}
	a := origintxn.NewPlacedStreams(launchA, x.journal, x.machine.PlaceFrame)
	b := origintxn.NewStreams(launchB, x.journal)
	x.mem[launchA], x.mem[launchB] = origintxn.NewMemory(a, x.authority), origintxn.NewMemory(b, x.authority)
	x.org[launchA] = origintxn.NewOrigin(a, frameLog{})
	for _, l := range []record.Launch{launchO1, launchO2} {
		x.org[l] = origintxn.NewOrigin(origintxn.NewStreams(l, x.journal), frameLog{})
	}
	x.seq, err = origintxn.NewSequencer(origintxn.Config{Authority: x.authority, Streams: a, Journals: x.journal, Baseline: sha256.Sum256([]byte("baseline")), Planner: x.plans,
		Domains: []origintxn.Domain{{ID: uid(81), Kind: record.TxnDomainReader}, {ID: uid(82), Kind: record.TxnDomainCache}}, Order: x.machine, Gate: x.gate})
	if err != nil {
		t.Fatal(err)
	}
	x.session = fsapi.SessionID{Principal: fsapi.Principal{Realm: uid(60), Subject: "u"}, Anchor: volume, Nonce: uid(61)}
	return x
}

// journal gives a phase origin another journal than its ordinary stream: the test
// origins of the two paths do not share positions. A's are one.
func (x *mixed) journal(node, v record.UUID) record.OriginStream {
	s := x.stream(node)
	s.Volume = v
	if node != launchA.Node {
		s.Journal[0] = 0x77
	}
	return s
}

func (x *mixed) op(o record.Launch) record.UUID {
	x.ops++
	id := uid(x.ops)
	id[0] = 0xe0
	x.org[o].Own(id)
	return id
}

// setup submits the session with its affinity copies as one run.
func (x *mixed) setup(o record.Launch) {
	x.t.Helper()
	if err := x.seq.Together(func() error {
		if err := x.seq.OpenSession(o, x.op(o), x.session, record.Credentials{UID: 1000, GID: 1000}); err != nil {
			return err
		}
		return x.seq.PublishAffinity(o, []record.UUID{x.op(o), x.op(o)})
	}); err != nil {
		x.t.Fatal(err)
	}
}

func (x *mixed) rename(o record.Launch, number uint64) {
	x.t.Helper()
	view := uid(55)
	x.seq.Execute(origintxn.Request{Origin: o, Session: uid(o.Node[15] + 208), Operation: x.op(o), Credentials: record.Credentials{UID: 1000, GID: 1000},
		Original: record.OriginalRequest{Version: 1, ID: record.RequestID{Session: x.session, Number: number}, Operation: 1, Replacement: 1,
			Source: record.Endpoint{Volume: volume, View: view, Components: []string{"a"}}, Destination: record.Endpoint{Volume: second, View: view, Components: []string{"b"}}}})
}

func (x *mixed) write(o record.Launch, op byte) { x.submit(o, op, truncate(int64(op))) }

// advance steps the Machine once, tells the engine, and delivers what follows.
func (x *mixed) advance() (sequencer.Event, error) {
	x.t.Helper()
	e, err := x.machine.Step(x.t.Context())
	x.seq.Advance()
	x.deliver()
	return e, err
}

func (x *mixed) deliver() {
	x.t.Helper()
	for range 10000 {
		x.queue = append(x.queue, x.seq.Outbox()...)
		for _, l := range []record.Launch{launchA, launchB, launchO1, launchO2} {
			if m := x.mem[l]; m != nil {
				x.queue = append(x.queue, m.Outbox()...)
			}
			if o := x.org[l]; o != nil {
				x.queue = append(x.queue, o.Outbox()...)
			}
		}
		if len(x.queue) == 0 {
			return
		}
		m := x.queue[0]
		x.queue = x.queue[1:]
		if x.intercept != nil && x.intercept(m) {
			continue
		}
		if err := x.handle(m); err != nil {
			x.failed, x.refused = append(x.failed, err), append(x.refused, m)
		}
	}
	x.t.Fatal("the messages do not end")
}

func (x *mixed) handle(m origintxn.Message) error {
	switch m.Kind {
	case origintxn.MsgDomain:
		return x.seq.AckDomain(m.ID.Request, m.Domain, sha256.Sum256(m.Domain[:]))
	case origintxn.MsgReply:
		x.replies = append(x.replies, *m.Reply)
		return x.org[m.To].Handle(m)
	case origintxn.MsgChoiceAccept, origintxn.MsgResultAccept:
		return x.seq.Handle(m)
	case origintxn.MsgChoice, origintxn.MsgResult:
		return x.mem[m.To].Handle(m)
	}
	if m.Kind == origintxn.MsgGrant && m.Memory {
		if err := x.toB(m.To); err != nil {
			return err
		}
		return x.mem[m.To].Handle(m)
	}
	return x.org[m.To].Handle(m)
}

// settle runs everything that is queued to its end.
func (x *mixed) settle() {
	x.t.Helper()
	for range 1000 {
		e, err := x.advance()
		if err != nil {
			x.t.Fatal(err)
		}
		switch e.Kind {
		case sequencer.Idle:
			if len(x.failed) != 0 || x.seq.Err() != nil {
				x.t.Fatalf("messages failed %v, engine %v", x.failed, x.seq.Err())
			}
			return
		case sequencer.Granted:
			for _, l := range []record.Launch{launchA, launchO1, launchO2} {
				if x.net.last(x.t, "grant").to == l {
					x.origin(l).complete(true)
				}
			}
		case sequencer.BarrierIssued:
			b := x.net.barriers[len(x.net.barriers)-1]
			if err := x.machine.CompleteBarrier(x.t.Context(), x.origin(b.to).barrier(b.operation)); err != nil {
				x.t.Fatal(err)
			}
		}
	}
	x.t.Fatal("the closure does not settle")
}

// placed is one slot as A's streams show it.
type placed struct {
	kind        uint16
	slot        record.OrderedSlot
	predecessor *record.SelectedRef
	operation   record.UUID
	volume      record.UUID
	generation  uint64 // of a view barrier
	selected    *record.SelectedRef
}

// chain reads every slot out of A's streams and checks that they are one order:
// serials from 1 without a gap or a second grant, each naming the certificate
// before it, and every frame in the stream of the volume it is for.
func (x *mixed) chain() []placed {
	x.t.Helper()
	bySerial := map[uint64]*placed{}
	certificates := map[uint64]record.SelectedRef{}
	for v, l := range x.ledgers {
		for i, ref := range l.refs {
			raw, ok := x.frames.Frame(ref)
			if !ok || ref.Stream.Volume != v || ref.Sequence != uint64(i+1) {
				x.t.Fatalf("frame %+v at %d of the stream of %v", ref, i+1, v)
			}
			r, err := record.DecodeNormal(raw)
			if err != nil {
				x.t.Fatal(err)
			}
			if c, ok := r.Payload.(record.SlotSelection); ok {
				certificates[c.Slot.Serial] = record.SelectedRef{Slot: c.Slot, Certificate: ref}
				continue
			}
			p := grantOf(r)
			if p == nil {
				continue
			}
			if bySerial[p.slot.Serial] != nil {
				x.t.Fatalf("two grants for serial %d", p.slot.Serial)
			}
			p.kind, p.operation, p.volume = ref.Kind, r.Operation, v
			bySerial[p.slot.Serial] = p
		}
	}
	var out []placed
	for serial := uint64(1); serial <= uint64(len(bySerial)); serial++ {
		p := bySerial[serial]
		if p == nil {
			x.t.Fatalf("no grant for serial %d of %d", serial, len(bySerial))
		}
		before, ok := certificates[serial-1]
		if ok != (p.predecessor != nil) || ok && *p.predecessor != before {
			x.t.Fatalf("serial %d names %+v, not %+v", serial, p.predecessor, before)
		}
		if c, ok := certificates[serial]; ok {
			p.selected = &c
		}
		out = append(out, *p)
	}
	return out
}

func grantOf(r record.NormalRecord) *placed {
	var h record.TxnSlot
	generation := uint64(0)
	switch p := r.Payload.(type) {
	case record.NormalGrant:
		return &placed{slot: p.Slot, predecessor: p.Predecessor}
	case record.TxnSession:
		h = p.Header
	case record.TxnFloor:
		h = p.Header
	case record.TxnAffinity:
		h = p.Header
	case record.TxnClaim:
		h = p.Header
	case record.TxnBind:
		h = p.Header
	case record.TxnBegin:
		h = p.Header
	case record.TxnPrepared:
		h = p.Header
	case record.TxnDecision:
		h = p.Header
	case record.TxnInstall:
		h = p.Header
	case record.TxnViewBarrier:
		h, generation = p.Header, p.Generation
	case record.TxnComplete:
		h = p.Header
	case record.TxnResult:
		h = p.Header
	default:
		return nil
	}
	return &placed{slot: h.Slot, predecessor: h.Predecessor, generation: generation}
}

func kindsOf(chain []placed) []uint16 {
	out := make([]uint16, 0, len(chain))
	for _, p := range chain {
		out = append(out, p.kind)
	}
	return out
}
