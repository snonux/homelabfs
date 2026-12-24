package authz

import (
	"fmt"
	"math/rand/v2"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/transport"
)

// attackBinding is what the model knows of one session.
type attackBinding struct {
	peer            record.Launch
	seven           bool
	local, remote   Role
	declared, ready bool
}

// Random orders of negotiation (3 or 7), manifest, READY, the end of a session, a
// new authority and the switch, on one node with several peers and session names
// that come back. After each step every transaction kind is tried on every
// session, in both directions, with every peer. It passes exactly on a session
// that bound descriptor 7 itself, is READY and has the roles.
func TestAttackNoSessionWithoutTheFeature(t *testing.T) {
	descriptors := map[bool][]byte{}
	for seven, c := range map[bool]transport.NormalCapability{false: runtimeCapability, true: transactionCapability} {
		b, err := transport.EncodeNormalCapability(c)
		if err != nil {
			t.Fatal(err)
		}
		descriptors[seven] = b
	}
	asks, answers := transactionPayloads()
	sessions := []record.UUID{id(0xd1), id(0xd2), id(0xd3)}
	passed, denied := 0, 0
	for seed := range uint64(36) {
		r := rand.New(rand.NewPCG(seed, 46))
		local := []record.Launch{nodeA, nodeB, nodeC}[seed%3]
		var peers []record.Launch
		for _, l := range []record.Launch{nodeA, nodeB, nodeC, nodeO} {
			if l != local {
				peers = append(peers, l)
			}
		}
		a, on, model := installedFor(t, local), false, map[record.UUID]*attackBinding{}
		if seed%2 == 0 {
			a.AdmitTransactionRequests()
			on = true
		}
		for step := range 60 {
			s, peer := sessions[r.IntN(len(sessions))], peers[r.IntN(len(peers))]
			what := ""
			switch b := model[s]; r.IntN(12) {
			case 0, 1, 2, 3:
				seven := r.IntN(4) != 0 == on
				what = fmt.Sprint("negotiate 7=", seven)
				if a.Negotiate(ident(peer), s, descriptors[seven]) == nil && b == nil {
					for other, m := range model {
						if m.peer == peer {
							delete(model, other)
						}
					}
					model[s] = &attackBinding{peer: peer, seven: seven}
				}
			case 4, 5:
				what = "manifests"
				if b == nil {
					break
				}
				mine, theirs := a.Permitted(local), a.Permitted(b.peer)
				if r.IntN(4) == 0 {
					theirs &^= Origin | Sequencer
				}
				if a.Declare(s, mine, theirs) == nil {
					b.local, b.remote, b.declared, b.ready = mine, theirs, true, false
				}
			case 6, 9, 10, 11:
				what = "READY"
				if a.MarkReady(s) == nil {
					b.ready = true
				}
			case 7:
				if r.IntN(3) == 0 {
					what = "install"
					if err := a.Install(authority()); err != nil {
						t.Fatal(err)
					}
					clear(model)
				} else {
					what = "drop"
					a.Drop(s)
					delete(model, s)
				}
			case 8:
				if r.IntN(6) == 0 {
					what = "switch"
					a.AdmitTransactionRequests()
					on = true
				}
			}
			for _, s := range sessions {
				b := model[s]
				for _, peer := range peers {
					for _, d := range []transport.Direction{transport.Incoming, transport.Outgoing} {
						from, to := peer, local
						if d == transport.Outgoing {
							from, to = to, from
						}
						for i, p := range append(append([]any{}, asks...), answers...) {
							want := b != nil && b.peer == peer && b.seven && b.ready
							if want {
								sender, receiver := b.remote, b.local
								if d == transport.Outgoing {
									sender, receiver = receiver, sender
								}
								if i < len(asks) {
									want = sender&Origin != 0 && receiver&Sequencer != 0 && to == nodeA
								} else {
									want = sender&Sequencer != 0 && receiver&Origin != 0 && from == nodeA
								}
							}
							if err := a.Check(ident(peer), transactionFrame(t, from, to, s, p), d); (err == nil) != want {
								t.Fatalf("seed %d step %d (%s): %T, direction %d, session %x: want %v, got %v", seed, step, what, p, d, s[15], want, err)
							}
							if want {
								passed++
							} else {
								denied++
							}
						}
					}
				}
			}
		}
	}
	if passed < 500 {
		t.Fatalf("only %d passed, %d denied", passed, denied)
	}
}
