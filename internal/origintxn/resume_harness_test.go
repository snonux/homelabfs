package origintxn

import (
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"maps"
	"reflect"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// world is a rig that survives crashes: the journals stay, everything else of
// a crashed node goes, and recovery builds the next authority over them. Old
// messages stay on the wire and are delivered to whoever is left.
type world struct {
	*rig
	root     record.Hash
	requests map[uint64]Request
	// told is every terminal answer any client got; seen is every request a
	// reader could observe, in order. Neither may ever change.
	told    map[record.RequestID]Reply
	seen    []record.RequestID
	highest uint64
	stale   []error
	gone    map[record.UUID]bool // nodes whose journal is not available
	ended   []record.Launch      // crashed, or alive without its copies
	sealed  record.Hash          // the authority the survivors were sealed for
	equiv   []Equivalent
	absent  map[record.UUID]bool // gone since before the current authority
	salt    byte
	floor   uint64 // proven for the session, and whether it is CLOSED
	closed  bool
	// lineage is what the control root knows: every authority installed so far.
	lineage []record.NormalAuthority
	// ledgers is A's own chain of each authority, as its disk has it.
	ledgers map[uint64]map[record.NormalRef][]byte
	// frames and grants remember what was decoded, by the whole bytes.
	frames map[string]decoded
	grants map[string]grant
	// then is the clients' script. It waits for an open session.
	then func()
	// configure changes the configuration of the next successor.
	configure func(*Config)
	// surveys remembers Survey, by all bytes of the journal.
	surveys map[string]map[record.RequestID]Evidence
}

func newWorld(r *rig) *world {
	return &world{rig: r, root: sha256.Sum256([]byte("baseline")), requests: map[uint64]Request{}, told: map[record.RequestID]Reply{}, gone: map[record.UUID]bool{}, salt: 0x10, lineage: []record.NormalAuthority{r.a}}
}

func (w *world) nodes() []record.Launch { return []record.Launch{w.la, w.lb, w.lc, w.lw} }

// ready opens the session and the affinity where the current chain lacks them.
func (w *world) ready(o record.Launch) {
	w.t.Helper()
	if err := w.seq.Together(func() error { w.open(o); return nil }); err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) open(o record.Launch) {
	w.t.Helper()
	if !w.seq.SessionOpen(w.session) {
		op := w.op()
		w.org[o].Own(op)
		if err := w.seq.OpenSession(o, op, w.session, record.Credentials{UID: 1000, GID: 1000}); err != nil {
			w.t.Fatal(err)
		}
	}
	if !w.seq.AffinityOpen() {
		ops := []record.UUID{w.op(), w.op()}
		for _, op := range ops {
			w.org[o].Own(op)
		}
		if err := w.seq.PublishAffinity(o, ops); err != nil {
			w.t.Fatal(err)
		}
	}
}

// submit sends request number through origin o; a repeat sends the same bytes
// under a fresh operation, as a retry through any node does.
func (w *world) submit(o record.Launch, number uint64) record.RequestID {
	req, rid := w.request(number, "b")
	req.Origin = o
	w.org[o].Own(req.Operation)
	w.requests[number] = req
	w.seq.Execute(req)
	return rid
}

// poll lets the clients act and collects what every role has to say.
func (w *world) poll() {
	if w.then != nil && w.seq.SessionOpen(w.session) && w.seq.AffinityOpen() {
		f := w.then
		w.then = nil
		f()
	}
	w.drain()
}

// move delivers one message and records what the outside could learn from it.
func (w *world) move() bool {
	w.poll()
	if len(w.queue) == 0 {
		return false
	}
	m := w.queue[0]
	w.queue = w.queue[1:]
	w.pass(m)
	return true
}

func (w *world) pass(m Message) {
	w.t.Helper()
	switch {
	case m.Kind == MsgDomain, m.Kind == MsgPrepared || m.Kind == MsgSelection || m.Kind == MsgReply, m.Kind == MsgGrant && !m.Memory:
		if m.Kind != MsgDomain && w.org[m.To] == nil {
			return // the launch is gone
		}
	case m.Kind == MsgChoiceAccept || m.Kind == MsgResultAccept:
		if m.To != w.a.Sequencer {
			return
		}
	default:
		if w.mem[m.To] == nil {
			return
		}
	}
	if m.Kind == MsgDomain && m.From != w.a.Sequencer {
		return
	}
	before := len(w.failed)
	w.deliver(m)
	for _, err := range w.failed[before:] {
		if !errors.Is(err, ErrSealed) && !errors.Is(err, ErrUnknown) && !errors.Is(err, ErrRole) {
			w.t.Fatalf("message %d: %v", m.Kind, err)
		}
		w.stale = append(w.stale, err)
	}
	w.failed = w.failed[:before]
	w.observe()
	if m.Kind == MsgReply && m.Reply.Outcome != nil {
		w.tell(*m.Reply)
	}
}

func (w *world) tell(r Reply) {
	w.t.Helper()
	if o := *r.Outcome; len(o.Committed) == 0 {
		o.Committed = nil // a decoded empty list is not nil
		r.Outcome = &o
	}
	old, ok := w.told[r.ID.Request]
	if ok && !reflect.DeepEqual(old, r) {
		w.t.Fatalf("the answer of request %d changed:\nold %+v %+v\nnew %+v %+v", r.ID.Request.Number, old, old.Outcome, r, r.Outcome)
	}
	w.told[r.ID.Request] = r
}

// observe is a reader at A: once shown, an effect stays, in its order.
func (w *world) observe() {
	w.t.Helper()
	if w.seq.Err() != nil {
		w.t.Fatal(w.seq.Err())
	}
	if w.planner.shut {
		return
	}
	now := w.planner.visible
	if len(now) < len(w.seen) || !slices.Equal(now[:len(w.seen)], w.seen) {
		w.t.Fatalf("visible history went back: %v, was %v", now, w.seen)
	}
	w.seen = slices.Clone(now)
	if g := w.seq.Generation(); g < w.highest {
		w.t.Fatalf("visibility generation went back: %d, was %d", g, w.highest)
	} else {
		w.highest = g
	}
}

func (w *world) settle() {
	w.t.Helper()
	for range 100000 {
		if !w.move() {
			return
		}
	}
	w.t.Fatal("no quiescence")
}

// crash ends one launch: its RAM, its unsynced frames, its roles.
func (w *world) crash(l record.Launch) record.Launch {
	log := w.logs[l]
	log.volatile = nil
	w.ended = append(w.ended, l)
	delete(w.org, l)
	delete(w.mem, l)
	delete(w.logs, l)
	w.salt++
	n := record.Launch{Node: l.Node, Incarnation: id(w.salt)}
	n.Incarnation[0] = 0xc0
	w.logs[n] = log
	for _, p := range []*record.Launch{&w.la, &w.lb, &w.lc, &w.lw} {
		if *p == l {
			*p = n
		}
	}
	w.org[n] = NewOrigin(NewStreams(n, w.journals), log)
	return n
}

// next is the successor authority with sequencer a and partner b.
func (w *world) next(a, b record.Launch) record.NormalAuthority {
	n := w.a
	n.RegistryRevision++
	n.ManifestVersion++
	n.Volumes = slices.Clone(n.Volumes)
	for i := range n.Volumes {
		n.Volumes[i].Epoch++
	}
	n.Sequencer, n.OwnerPartner = a, b
	return n
}

func (w *world) input(next record.NormalAuthority) RecoverInput {
	w.seal()
	in := RecoverInput{Predecessors: slices.Clone(w.lineage), Successor: next, Baseline: w.root, Equivalents: slices.Clone(w.equiv), Gone: slices.Clone(w.ended)}
	for _, l := range w.nodes() {
		if !w.gone[l.Node] {
			in.Journals = append(in.Journals, Journal{Node: l.Node, Frames: w.logs[l].durable})
		}
	}
	w.remember()
	for _, a := range w.lineage {
		in.Witnesses = append(in.Witnesses, w.witness(a, w.ledgers[a.RegistryRevision])...)
	}
	return in
}

// seal ends the survivors' part in the current authority, once, and keeps what
// their memory held for every origin.
func (w *world) seal() {
	hash, err := record.NormalAuthorityHash(w.a)
	if err != nil {
		w.t.Fatal(err)
	}
	if w.sealed == hash {
		return
	}
	w.sealed = hash
	for _, o := range w.org {
		o.Seal(hash)
	}
	for node := range w.absent {
		w.equiv = append(w.equiv, Equivalent{Authority: hash, Holder: memoryHolder(w.a, node), Missing: node})
	}
	for l, m := range w.mem {
		frames, err := m.Seal()
		if err != nil {
			w.ended = append(w.ended, l)
			continue
		}
		for _, n := range w.nodes() {
			if !w.absent[n.Node] && l == w.seq.recipient(record.Launch{Node: n.Node}) {
				w.equiv = append(w.equiv, Equivalent{Authority: hash, Holder: l, Missing: n.Node, Frames: frames})
			}
		}
	}
}

// recover seals the survivors, reads the journals and installs a and b.
func (w *world) recover(a, b record.Launch) error {
	next := w.next(a, b)
	r, err := Recover(w.input(next))
	if err != nil {
		return err
	}
	return w.install(next, r)
}

func (w *world) install(next record.NormalAuthority, r *Recovered) error {
	w.drain() // what the old roles still had to say is on the wire
	w.a = next
	w.lineage = append(w.lineage, next)
	w.absent = maps.Clone(w.gone)
	w.mem = map[record.Launch]*Memory{next.Sequencer: NewMemory(w.org[next.Sequencer].streams, next), next.OwnerPartner: NewMemory(w.org[next.OwnerPartner].streams, next)}
	w.planner = &fakePlanner{volumes: w.v, code: w.planner.code}
	for _, t := range r.Visible() {
		w.planner.visible = append(w.planner.visible, t.ID.Request)
	}
	for _, op := range r.Operations() {
		w.org[next.Sequencer].Own(op)
	}
	var err error
	cfg := Config{Authority: next, Streams: w.org[next.Sequencer].streams, Journals: w.journals, Planner: w.planner, Domains: w.domains}
	for _, o := range w.org {
		o.streams.place = nil // of an earlier A
	}
	w.alone(&cfg, r.generation)
	if w.configure != nil {
		w.configure(&cfg)
		if l, ok := cfg.Order.(*line); ok {
			w.order = l.Alone
		}
	}
	w.share(r.baseline)
	w.seq, err = NewSuccessor(cfg, r)
	return err
}

// check holds once a world is quiet: nothing is left open, and the visible history is exactly the committed requests.
func (w *world) check() {
	w.t.Helper()
	w.observe()
	if w.seq.Resuming() || w.planner.shut {
		w.t.Fatal("still resuming")
	}
	visible := map[record.RequestID]int{}
	for _, rid := range w.planner.visible {
		visible[rid]++
	}
	for number := range w.requests {
		rid := record.RequestID{Session: w.session, Number: number}
		p, ok := w.seq.Progress(rid)
		if number <= w.seq.Session(w.session).Floor {
			if o := w.told[rid]; o.State == Committed && visible[rid] != 1 || visible[rid] > 1 {
				w.t.Fatalf("retired request %d is visible %d times", number, visible[rid])
			}
			continue
		}
		if !ok {
			if visible[rid] != 0 || w.told[rid].Outcome != nil {
				w.t.Fatalf("request %d was forgotten", number)
			}
			continue
		}
		if p.Reply.Outcome == nil {
			w.t.Fatalf("request %d has no outcome: %+v", number, p)
		}
		w.tell(p.Reply)
		if want := map[State]int{Committed: 1}[p.Reply.State]; visible[rid] != want {
			w.t.Fatalf("request %d is %d and visible %d times", number, p.Reply.State, visible[rid])
		}
	}
}

// surveyed is Survey, once for the same journal: proved asks for every request.
func (w *world) surveyed(durable [][]byte) map[record.RequestID]Evidence {
	w.t.Helper()
	var all []byte
	for _, raw := range durable {
		all = append(binary.BigEndian.AppendUint64(all, uint64(len(raw))), raw...)
	}
	if found, ok := w.surveys[string(all)]; ok {
		return found
	}
	found, err := Survey(durable)
	if err != nil {
		w.t.Fatal(err)
	}
	if w.surveys == nil {
		w.surveys = map[string]map[record.RequestID]Evidence{}
	}
	w.surveys[string(all)] = found
	return found
}

// proved is what the journals alone say about a request, read independently of
// Recover: a chosen COMMIT decision anywhere, and any chosen claim or bind.
func (w *world) proved(rid record.RequestID) (claimed, bound, committed bool) {
	w.t.Helper()
	for _, l := range w.nodes() {
		e := w.surveyed(w.logs[l].durable)[rid]
		claimed = claimed || e.Chosen[record.TxnClaimKind]
		bound = bound || e.Chosen[record.TxnBindKind]
	}
	_, committed = w.decision(rid, record.TxnCommit)
	return claimed, bound, committed
}

// decoded is decode, once for the same bytes. The checks look at every frame after every
// message.
func (w *world) decoded(raw []byte) decoded {
	w.t.Helper()
	if d, ok := w.frames[string(raw)]; ok {
		return d
	}
	d, err := decode(raw)
	if err != nil {
		w.t.Fatal(err)
	}
	if w.frames == nil {
		w.frames = map[string]decoded{}
	}
	w.frames[string(raw)] = d
	return d
}

// granted is decodeGrant in the same way.
func (w *world) granted(raw []byte) grant {
	w.t.Helper()
	if g, ok := w.grants[string(raw)]; ok {
		return g
	}
	g, err := decodeGrant(raw)
	if err != nil {
		w.t.Fatal(err)
	}
	if w.grants == nil {
		w.grants = map[string]grant{}
	}
	w.grants[string(raw)] = g
	return g
}

// decision finds a durable decision with this outcome and returns its code.
func (w *world) decision(rid record.RequestID, outcome uint8) (uint16, bool) {
	for _, l := range w.nodes() {
		chosen := map[record.NormalRef]bool{}
		grants := map[record.NormalRef]record.TxnDecision{}
		for _, raw := range w.logs[l].durable {
			d := w.decoded(raw)
			switch p := d.rec.Payload.(type) {
			case record.OriginFragment:
				g := w.granted(p.GrantBytes)
				if v, ok := g.rec.Payload.(record.TxnDecision); ok && v.ID.Request == rid {
					grants[g.ref] = v
				}
			case record.OriginChoice:
				chosen[p.Grant] = p.Choice == 1
			}
		}
		for ref, v := range grants {
			if chosen[ref] && v.Outcome == outcome {
				return v.Code, true
			}
		}
	}
	return 0, false
}
