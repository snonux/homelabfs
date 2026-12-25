package normalnode

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"

	"git.buetow.org/homelabfs/internal/admission"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/replication/memory"
	"git.buetow.org/homelabfs/internal/replication/orderwire"
	"git.buetow.org/homelabfs/internal/sim"
	"git.buetow.org/homelabfs/internal/transport"
)

// orderWorld is the carrier world with an End on each node, over a Machine that only
// notes B's words, and a real partner on B.
type orderWorld struct {
	*simWorld
	net     *memNet
	partner *origintxn.Partner

	mu    sync.Mutex // the lock of every order here
	words []origintxn.OrderKnown
	due   [][]byte // what A still has for B
	got   []origintxn.Message
}

func (o *orderWorld) PartnerSays(k origintxn.OrderKnown) error {
	o.words = append(o.words, k)
	return nil
}
func (o *orderWorld) Unseen() [][]byte { return o.due }

func (o *orderWorld) RunHolds(record.OrderedSlot) bool { return true }
func (o *orderWorld) Due() bool                        { return len(o.due) > 0 }
func (o *orderWorld) NextPart() ([][]byte, error) {
	part := o.due
	o.due = nil
	return part, nil
}

func (o *orderWorld) heard() []origintxn.OrderKnown {
	o.net.settle()
	o.mu.Lock()
	defer o.mu.Unlock()
	return slices.Clone(o.words)
}

// idleStream is a journal that nothing here writes to.
type idleStream struct{ memory.Stream }

func newOrderWorld(t *testing.T, seed uint64, with bool) *orderWorld {
	t.Helper()
	return newOrderWorldOf(t, seed, true, with)
}

// newOrderWorldOf has nodes that admit the order (as a key will let them) or not, and that
// have an End or not.
func newOrderWorldOf(t *testing.T, seed uint64, admit, with bool) *orderWorld {
	t.Helper()
	w, n := newCarrierWorld(t, seed, false)
	o := &orderWorld{simWorld: w, net: n}
	r := admission.Resources{Bytes: 64 << 20, Operations: 4096, OwnerRAM: 64 << 20, Dependencies: 64 << 20}
	b := w.nodes[roleB].launch
	partners := &origintxn.Partners{}
	var err error
	if o.partner, err = partners.New(origintxn.NewStreams(b, nil), memory.Config{Self: b, Authority: w.authority, Baseline: sha256.Sum256([]byte("baseline")),
		Limits: admission.Limits{Global: r, PerPeer: r, PerVolume: r}, Stream: idleStream{}}, bytes.NewReader(bytes.Repeat([]byte{7}, 16)),
		func(origintxn.OrderKnown) { n.carriers[roleB].TellOrder() }); err != nil {
		t.Fatal(err)
	}
	for i, node := range w.nodes {
		if admit {
			node.r.Authorizer().AdmitOneOrder()
		}
		if !with {
			continue
		}
		c := orderwire.Config{Self: node.launch, Authority: w.authority, Deliver: func(_ context.Context, m origintxn.Message) error {
			o.mu.Lock()
			defer o.mu.Unlock()
			o.got = append(o.got, m)
			return nil
		}}
		if i == roleA || i == roleB {
			c.Locked = func(_ context.Context, step func() error) error {
				o.mu.Lock()
				defer o.mu.Unlock()
				return step()
			}
		}
		if i == roleA {
			c.Machine = o
		}
		if i == roleB {
			c.Partner = o.partner
		}
		e, err := orderwire.New(c)
		if err != nil {
			t.Fatal(err)
		}
		n.carriers[i].order = func() *orderwire.End { return e }
	}
	w.install()
	return o
}

// phaseGrant is A's phase grant to C, whose memory is A.
func (o *orderWorld) phaseGrant(t *testing.T) origintxn.Message {
	t.Helper()
	h, err := record.NormalAuthorityHash(o.authority)
	if err != nil {
		t.Fatal(err)
	}
	a, c := o.nodes[roleA].launch, o.nodes[roleC].launch
	stream := func(node fsapi.UUID) record.OriginStream {
		v := o.authority.Volumes[0]
		return record.OriginStream{Cluster: o.authority.Cluster, Epoch: v.Epoch, Journal: sim.UUID(o.seed, "phase journal"), Origin: node, Volume: v.Volume, Generation: v.Generation, Configuration: v.Configuration}
	}
	header := record.TxnSlot{Authority: o.authority, Slot: record.OrderedSlot{Authority: h, Sequencer: a, Serial: 1}, Baseline: sha256.Sum256([]byte("baseline")),
		Origin: stream(c.Node), OriginLaunch: c, Recipient: a, NoEffectResult: record.GrantResult{Code: 1}}
	raw, err := record.EncodeNormal(record.NormalRecord{Stream: stream(a.Node), Sequence: 1, Operation: sim.UUID(o.seed, "op"), Creator: a,
		Payload: record.TxnSession{Header: header, Principal: record.Principal{Realm: sim.UUID(o.seed, "realm"), Subject: "u"}, Anchor: header.Origin.Volume, Nonce: sim.UUID(o.seed, "nonce"), State: record.TxnSessionOpen}})
	if err != nil {
		t.Fatal(err)
	}
	ref, err := record.NormalReference(raw)
	if err != nil {
		t.Fatal(err)
	}
	return origintxn.Message{Kind: origintxn.MsgGrant, From: a, To: c, Grant: ref, Frames: [][]byte{raw}}
}

// B gives its word behind each READY and at once when it is lost; a phase grant reaches
// its origin; an ordinary session next to it is as before.
func TestCarrierSpeaksOfTheOrder(t *testing.T) {
	o := newOrderWorld(t, 41, true)
	o.net.open(roleA, roleB)
	o.net.open(roleA, roleC)
	words := o.heard()
	if len(words) != 1 || words[0].Lost || words[0].Launch != o.nodes[roleB].launch || !words[0].Order.Valid() {
		t.Fatalf("behind READY A heard %+v", words)
	}
	if err := o.net.carriers[roleA].SendPhase(t.Context(), o.phaseGrant(t)); err != nil {
		t.Fatal(err)
	}
	o.net.settle()
	o.mu.Lock()
	if len(o.got) != 1 || o.got[0].To != o.nodes[roleC].launch || o.got[0].Memory {
		t.Fatalf("C got %+v", o.got)
	}
	o.partner.Phases().Lose() // under the lock: TellOrder only takes note
	o.mu.Unlock()
	if words = o.heard(); len(words) != 2 || !words[1].Lost || words[1].Order != words[0].Order {
		t.Fatalf("after the loss A heard %+v", words)
	}
	o.net.open(roleA, roleB) // a new session replaces the old one
	if words = o.heard(); len(words) != 3 || !words[2].Lost {
		t.Fatalf("behind the next READY A heard %+v", words)
	}
	for i, c := range o.net.carriers {
		if err := c.LastError(); err != nil {
			t.Errorf("carrier %d: %v", i, err)
		}
	}
}

// B is lost while it has no session with A: the next one says so.
func TestCarrierKeepsTheLostWord(t *testing.T) {
	o := newOrderWorld(t, 42, true)
	o.mu.Lock()
	o.partner.Phases().Lose()
	o.mu.Unlock()
	if words := o.heard(); len(words) != 0 {
		t.Fatalf("without a session: %+v", words)
	}
	o.net.open(roleA, roleB)
	if words := o.heard(); len(words) != 1 || !words[0].Lost {
		t.Fatalf("%+v", words)
	}
}

// A node without an End refuses all of it, and the session of who speaks of it ends.
func TestCarrierWithoutTheOrder(t *testing.T) {
	o := newOrderWorld(t, 43, false)
	id := o.net.open(roleA, roleB)
	a, b := o.net.carriers[roleA], o.net.carriers[roleB]
	if words := o.heard(); len(words) != 0 {
		t.Fatalf("a word: %+v", words)
	}
	if err := a.SendPhase(t.Context(), o.phaseGrant(t)); err == nil {
		t.Fatal("a phase grant went out")
	}
	if err := a.CertificatesAhead(t.Context(), o.nodes[roleB].launch); !errors.Is(err, ErrNotReady) {
		t.Fatalf("certificates: %v", err)
	}
	b.TellOrder()
	o.net.settle()
	if err := errors.Join(a.LastError(), b.LastError()); err != nil || !o.nodes[roleA].r.SessionReady(id) {
		t.Fatalf("the session is not as before: %v", err)
	}
	l, err := b.link(o.nodes[roleA].launch)
	if err != nil {
		t.Fatal(err)
	}
	if err := (orderSender{b, l}).Control(t.Context(), record.OrderKnown{Order: sim.UUID(43, "order")}); err != nil {
		t.Fatal(err)
	}
	o.net.settle()
	if err := a.LastError(); !errors.Is(err, fsapi.Unsupported) || o.nodes[roleA].r.SessionReady(id) {
		t.Fatalf("a word without an order here: %v", err)
	}
}

// deliverForged brings a payload or a frame from x to y as the peer x would send it.
func (o *orderWorld) deliverForged(t *testing.T, id fsapi.UUID, x, y int, what any) error {
	t.Helper()
	raw, frame := what.([]byte)
	if !frame {
		return o.net.carriers[y].Deliver(transport.Live, o.net.forge(id, x, y, what))
	}
	from, to := o.nodes[x].launch, o.nodes[y].launch
	wire, err := transport.EncodeNormalFrame(transport.Frame{Kind: transport.Data, Class: transport.Live, Session: id, Connection: o.net.links[id][0].conns[transport.Live],
		Source: from.Node, SourceIncarnation: from.Incarnation, Destination: to.Node, DestinationIncarnation: to.Incarnation, Correlation: sim.UUID(o.seed, "forged"),
		Binding: o.authority.Closure, Body: raw}, transport.MaxMessage, runtimeCapability)
	if err != nil {
		t.Fatal(err)
	}
	return o.net.carriers[y].Deliver(transport.Live, wire)
}

// selection is a certificate of A, as OrderCertificates carries it.
func (o *orderWorld) selection(t *testing.T, g origintxn.Message) []byte {
	t.Helper()
	r, err := record.DecodeNormal(g.Frames[0])
	if err != nil {
		t.Fatal(err)
	}
	h := r.Payload.(record.TxnSession).Header
	ref := func(creator record.Launch, kind uint16) record.NormalRef {
		s := h.Origin
		s.Origin = creator.Node
		return record.NormalRef{Stream: s, Sequence: 3, Creator: creator, Kind: kind, SHA256: record.Hash{1}}
	}
	r.Sequence++
	r.Payload = record.SlotSelection{Grant: g.Grant, Slot: h.Slot, Outcome: 2, Choice: ref(h.OriginLaunch, record.NormalChoiceKind), Acceptance: ref(h.Recipient, record.NormalAcceptanceKind), Volumes: []record.UUID{h.Origin.Volume}}
	raw, err := record.EncodeNormal(r)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// W3: the daemons of today. Nobody called AdmitOneOrder and no carrier has an End. Nothing
// about the order goes out, whatever is called, and a peer that speaks of it (47, 48, a
// phase grant) loses its session by the Authorizer; the other sessions stay.
func TestCarrierOfTodaysDaemons(t *testing.T) {
	for _, name := range []string{"47", "48", "phase grant"} {
		t.Run(name, func(t *testing.T) {
			o := newOrderWorldOf(t, 44, false, false)
			ab, ac := o.net.open(roleA, roleB), o.net.open(roleA, roleC)
			g := o.phaseGrant(t)
			for _, c := range o.net.carriers {
				c.TellOrder()
			}
			o.net.settle()
			if err := o.net.carriers[roleA].SendPhase(t.Context(), g); !errors.Is(err, ErrNotReady) {
				t.Fatalf("a phase grant: %v", err)
			}
			if err := o.net.carriers[roleA].CertificatesAhead(t.Context(), o.nodes[roleB].launch); !errors.Is(err, ErrNotReady) {
				t.Fatalf("certificates: %v", err)
			}
			o.net.settle()
			for _, sw := range o.net.wires {
				if c, err := record.DecodeControl(sw.frame.Body); err == nil && record.OrderControl(c.Payload) || err != nil && orderwire.Phase(sw.frame.Body) {
					t.Fatalf("something of the order went out: %+v", sw.frame.Kind)
				}
			}
			var what any
			x, y, id, other := roleA, roleB, ab, ac
			switch name {
			case "47":
				x, y, what = roleB, roleA, record.OrderKnown{Order: sim.UUID(44, "order")}
			case "48":
				what = record.OrderCertificates{Certificates: [][]byte{o.selection(t, g)}}
			default:
				y, id, other, what = roleC, ac, ab, g.Frames[0]
			}
			if err := o.deliverForged(t, id, x, y, what); err != nil {
				t.Fatalf("not taken in: %v", err)
			}
			o.net.settle()
			err := o.net.carriers[y].LastError()
			if err == nil || !strings.Contains(err.Error(), "inbound refused") || o.nodes[y].r.SessionReady(id) {
				t.Fatalf("the session is READY, or ended for another reason: %v", err)
			}
			if !o.nodes[roleA].r.SessionReady(other) {
				t.Fatal("the other session ended too")
			}
		})
	}
}

// W2: C sends a result for a slot of A's own, whose memory is B. C loses its session, B
// keeps its, and what B says of that slot afterwards is taken.
func TestCarrierEndsTheSessionOfAForeignFrame(t *testing.T) {
	o := newOrderWorld(t, 45, true)
	ab, ac := o.net.open(roleA, roleB), o.net.open(roleA, roleC)
	g := o.lookGrantToB(t)
	// B has no journal here, so its End takes the grant only far enough: A's book has the slot.
	if err := o.net.carriers[roleA].orderEnd().Send(t.Context(), g, noSender{}); err != nil {
		t.Fatal(err)
	}
	certificate := o.selection(t, g)
	selected, _, err := record.CertificateCut(certificate)
	if err != nil {
		t.Fatal(err)
	}
	r, err := record.DecodeNormal(g.Frames[0])
	if err != nil {
		t.Fatal(err)
	}
	h, c := r.Payload.(record.TxnSession).Header, o.nodes[roleC].launch
	frame := func(creator record.Launch, payload any) []byte {
		stream := h.Origin
		stream.Origin = creator.Node
		raw, err := record.EncodeNormal(record.NormalRecord{Stream: stream, Sequence: 7, Operation: r.Operation, Creator: creator, Payload: payload})
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	if err := o.deliverForged(t, ac, roleC, roleA, frame(c, record.NormalResult{Grant: g.Grant, Selected: selected, Value: h.NoEffectResult})); err != nil {
		t.Fatal(err)
	}
	o.net.settle()
	a := o.nodes[roleA].r
	if err := o.net.carriers[roleA].LastError(); !errors.Is(err, orderwire.ErrRole) || a.SessionReady(ac) || !a.SessionReady(ab) {
		t.Fatalf("%v; C is READY %v, B is READY %v", err, a.SessionReady(ac), a.SessionReady(ab))
	}
	b := o.nodes[roleB].launch
	if err := o.deliverForged(t, ab, roleB, roleA, frame(b, record.MemoryAcceptance{Grant: g.Grant, Slot: h.Slot, Origin: h.Origin, Recipient: b, Phase: 1, Target: g.Grant, Dependencies: []record.NormalRef{g.Grant}})); err != nil {
		t.Fatal(err)
	}
	o.net.settle()
	o.mu.Lock()
	defer o.mu.Unlock()
	if len(o.got) != 1 || o.got[0].Kind != origintxn.MsgPrepared || !a.SessionReady(ab) {
		t.Fatalf("A's engine got %+v", o.got)
	}
}

type noSender struct{}

func (noSender) Control(context.Context, any) error { return nil }
func (noSender) Data(context.Context, []byte) error { return nil }
