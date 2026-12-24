package normalnode

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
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
