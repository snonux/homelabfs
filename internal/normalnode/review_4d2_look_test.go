package normalnode

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"slices"
	"strings"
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

// Review of r15 slice 4d-2 (the wire of the one order), attack 1: with it off, is one
// byte or one answer different, also between the build before the slice and this one.

// lookDigest is one hash over every envelope of the run: where it goes, class, kind, what
// it carries and how long it is, to the byte. The ids in it are random, so they are left
// out; the order does not depend on the workers.
func (n *memNet) lookDigest(t *testing.T) (string, []string) {
	n.mu.Lock()
	defer n.mu.Unlock()
	var lines []string
	for _, sw := range n.wires {
		what := "?"
		if c, err := record.DecodeControl(sw.frame.Body); err == nil {
			what = fmt.Sprintf("%T", c.Payload)
			if m, ok := c.Payload.(record.SessionManifest); ok {
				what += fmt.Sprintf(" %x", m.Capability)
			}
		} else if ref, err := record.NormalReference(sw.frame.Body); err == nil {
			what = fmt.Sprintf("record %d", ref.Kind)
		}
		lines = append(lines, fmt.Sprintf("to %d class %d kind %d %s: %d bytes, body %d", sw.to, sw.class, sw.frame.Kind, what, len(sw.wire), len(sw.frame.Body)))
	}
	slices.Sort(lines)
	sum := sha256.Sum256([]byte(strings.Join(lines, "\n")))
	return hex.EncodeToString(sum[:]), lines
}

// lookOldBuild is lookDigest of this very run in the build before the slice (f4922955,
// the parent of 9984b27c), taken by this reviewer in a worktree of its own.
const lookOldBuild = "63ec4e36697a5ee9c5fb938e4a37b521e38146704cf276944a2883515a333e81"

// The ordinary run of three nodes over the real carrier, nobody having admitted the one
// order: every envelope is what the build before the slice sent.
func TestLook4d2OffEveryEnvelopeIsAsBefore(t *testing.T) {
	w, n := newCarrierWorld(t, 5, true)
	w.install()
	n.open(roleA, roleB)
	ac := n.open(roleA, roleC)
	_ = ac
	q, p := n.b.claim(roleC, "file")
	n.mu.Lock()
	n.plans[q.Operation] = p
	n.mu.Unlock()
	q.Document.Internal.Intent = createIntent(p)
	if err := n.send(roleC, roleA, q); err != nil {
		t.Fatal(err)
	}
	n.settle()
	for i, c := range n.carriers {
		if err := c.LastError(); err != nil {
			t.Fatalf("carrier %d: %v", i, err)
		}
	}
	n.b.wantResolved()
	got, lines := n.lookDigest(t)
	t.Logf("%d envelopes, digest %s", len(lines), got)
	if got != lookOldBuild {
		t.Fatalf("the envelopes differ from those of the build before the slice: %s, want %s\n%s", got, lookOldBuild, strings.Join(lines, "\n"))
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	for _, sw := range n.wires {
		if sw.frame.Kind != transport.NormalControl {
			continue
		}
		c, err := record.DecodeControl(sw.frame.Body)
		if err != nil {
			t.Fatal(err)
		}
		if record.OrderControl(c.Payload) {
			t.Fatalf("a word of the order went out: %T", c.Payload)
		}
		if m, ok := c.Payload.(record.SessionManifest); ok && m.Capability[23] != 3 {
			t.Fatalf("a manifest names features %d", m.Capability[23])
		}
	}
}

// Nobody admitted the one order and no carrier has an End. A peer that speaks of it all
// the same (47, 48, a frame of a phase grant) loses its session by the Authorizer, as for
// any kind that was not negotiated, and nothing of it reaches the node.
func TestLook4d2OffAPeerThatSpeaksOfTheOrder(t *testing.T) {
	for name, forge := range map[string]func(n *memNet, id fsapi.UUID) (to int, wire []byte){
		"47 from B to A": func(n *memNet, id fsapi.UUID) (int, []byte) {
			return roleA, n.forge(id, roleB, roleA, record.OrderKnown{Order: sim.UUID(7, "order")})
		},
		"47 lost from B to A": func(n *memNet, id fsapi.UUID) (int, []byte) {
			return roleA, n.forge(id, roleB, roleA, record.OrderKnown{Order: sim.UUID(7, "order"), Lost: true})
		},
	} {
		t.Run(name, func(t *testing.T) {
			w, n := newCarrierWorld(t, 61, false)
			w.install()
			id := n.open(roleA, roleB)
			to, wire := forge(n, id)
			if err := n.carriers[to].Deliver(transport.Live, wire); err != nil {
				t.Logf("refused at the door: %v", err)
				return
			}
			n.settle()
			err := n.carriers[to].LastError()
			if err == nil || !strings.Contains(err.Error(), "inbound refused") || w.nodes[to].r.SessionReady(id) {
				t.Fatalf("the session is still READY, or it ended for another reason: %v", err)
			}
		})
	}
}

// Attack 5: the lost word against an acceptance that waits, over the real carrier. B
// accepts A's phase grant and is lost in the same step, before the acceptance left; at
// once somebody tells the carrier (TellOrder), from another goroutine than the worker.
// A must get the acceptance first and the word behind it, each time.
func TestLook4d2TheLostWordBehindTheAcceptanceOverTheCarrier(t *testing.T) {
	for round := range 20 {
		o := newOrderWorld(t, uint64(70+round), true)
		// B's end again, with a lock that loses B right behind its first phase step.
		var arrived []string
		lost, armed := false, false
		b := o.nodes[roleB]
		// A partner of B's that can write its acceptances (the one of orderWorld has no journals).
		res := admission.Resources{Bytes: 64 << 20, Operations: 4096, OwnerRAM: 64 << 20, Dependencies: 64 << 20}
		journals := func(node, _ fsapi.UUID) record.OriginStream {
			v := o.authority.Volumes[0]
			return record.OriginStream{Cluster: o.authority.Cluster, Epoch: v.Epoch, Journal: sim.UUID(o.seed, "look journal"), Origin: node, Volume: v.Volume, Generation: v.Generation, Configuration: v.Configuration}
		}
		partner, err := (&origintxn.Partners{}).New(origintxn.NewStreams(b.launch, journals), memory.Config{Self: b.launch, Authority: o.authority, Baseline: sha256.Sum256([]byte("baseline")),
			Limits: admission.Limits{Global: res, PerPeer: res, PerVolume: res}, Stream: idleStream{}}, bytes.NewReader(bytes.Repeat([]byte{9}, 16)),
			func(origintxn.OrderKnown) { go o.net.carriers[roleB].TellOrder() })
		if err != nil {
			t.Fatal(err)
		}
		o.partner = partner
		e, err := orderwire.New(orderwire.Config{Self: b.launch, Authority: o.authority, Partner: o.partner,
			Deliver: func(context.Context, origintxn.Message) error { return nil },
			Locked: func(_ context.Context, step func() error) error {
				o.mu.Lock()
				defer o.mu.Unlock()
				err := step()
				if armed && !lost { // the step that takes the grant and makes the acceptance
					lost = true
					o.partner.Phases().Lose() // tells the carrier, from another goroutine than its worker
				}
				return err
			}})
		if err != nil {
			t.Fatal(err)
		}
		o.net.carriers[roleB].order = func() *orderwire.End { return e }
		a := o.nodes[roleA]
		ea, err := orderwire.New(orderwire.Config{Self: a.launch, Authority: o.authority, Machine: lookMachine{o, &arrived},
			Deliver: func(_ context.Context, m origintxn.Message) error {
				o.mu.Lock()
				defer o.mu.Unlock()
				arrived = append(arrived, fmt.Sprint("message ", m.Kind))
				return nil
			},
			Locked: func(_ context.Context, step func() error) error {
				o.mu.Lock()
				defer o.mu.Unlock()
				return step()
			}})
		if err != nil {
			t.Fatal(err)
		}
		o.net.carriers[roleA].order = func() *orderwire.End { return ea }
		o.net.open(roleA, roleB)
		o.net.settle()
		g := o.lookGrantToB(t)
		o.mu.Lock()
		armed = true
		o.mu.Unlock()
		if err := o.net.carriers[roleA].SendPhase(t.Context(), g); err != nil {
			t.Fatal(err)
		}
		o.net.settle()
		o.mu.Lock()
		got := slices.Clone(arrived)
		o.mu.Unlock()
		if !lost {
			t.Fatalf("round %d: B never had an acceptance to send: %q, A %v, B %v", round, got, o.net.carriers[roleA].LastError(), o.net.carriers[roleB].LastError())
		}
		word, message := slices.Index(got, "lost"), slices.IndexFunc(got, func(s string) bool { return strings.HasPrefix(s, "message") })
		if word < 0 || message < 0 || message > word {
			t.Fatalf("round %d: A got %q", round, got)
		}
	}
}

// lookMachine notes B's words in the order in which A's end hands them on.
type lookMachine struct {
	*orderWorld
	arrived *[]string
}

func (m lookMachine) PartnerSays(k origintxn.OrderKnown) error {
	if k.Lost {
		*m.arrived = append(*m.arrived, "lost")
	} else {
		*m.arrived = append(*m.arrived, "word")
	}
	return nil
}

// lookGrantToB is A's phase grant for an operation of its own, whose memory is B.
func (o *orderWorld) lookGrantToB(t *testing.T) origintxn.Message {
	t.Helper()
	m := o.phaseGrant(t)
	r, err := record.DecodeNormal(m.Frames[0])
	if err != nil {
		t.Fatal(err)
	}
	s := r.Payload.(record.TxnSession)
	a, b := o.nodes[roleA].launch, o.nodes[roleB].launch
	s.Header.OriginLaunch, s.Header.Recipient = a, b
	s.Header.Origin.Origin = a.Node
	r.Payload = s
	raw, err := record.EncodeNormal(r)
	if err != nil {
		t.Fatal(err)
	}
	ref, err := record.NormalReference(raw)
	if err != nil {
		t.Fatal(err)
	}
	return origintxn.Message{Kind: origintxn.MsgGrant, From: a, To: b, Grant: ref, Frames: [][]byte{raw}, Memory: true}
}
