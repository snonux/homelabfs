package origintxn

import (
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/memory"
)

// The phase role of B takes a grant only with the certificates up to its predecessor,
// and one that it could not take leaves its serial free. The slots and certificates are
// real: a chain with O=C, whose M was A, and then one slot with O=A.
func TestThePhaseRoleOfBNeedsAProof(t *testing.T) {
	r := newRig(t, BugNone)
	r.setup(r.lw)
	var certificates [][]byte
	cuts, _ := forge(t, r.seq, nil).every()
	for _, cut := range cuts {
		certificates = append(certificates, r.seq.frames[cut.Certificate])
	}
	var held Message
	r.hold = func(m Message) bool {
		if m.Kind == MsgGrant && m.Memory && m.To == r.lb && held.Frames == nil {
			held = m
		}
		return true
	}
	op := r.op()
	r.org[r.la].Own(op)
	other := r.session
	other.Nonce = id(0x53)
	if err := r.seq.OpenSession(r.la, op, other, record.Credentials{UID: 1000, GID: 1000}); err != nil {
		t.Fatal(err)
	}
	r.run()
	if held.Frames == nil {
		t.Fatal("no grant for B")
	}
	order, err := memory.NewOneOrder(r.lb, r.a, r.seq.cfg.Baseline, nil)
	if err != nil {
		t.Fatal(err)
	}
	b := NewMemory(NewStreams(r.lb, r.journals), r.a)
	if err := b.Share(order, record.Hash{1}); !errors.Is(err, ErrRole) {
		t.Fatalf("an order with another baseline: %v", err)
	}
	if err := b.Share(order, r.seq.cfg.Baseline); err != nil {
		t.Fatal(err)
	}
	give := func(c ...[]byte) error {
		m := held
		m.Frames = append([][]byte{held.Frames[0]}, c...)
		return b.Handle(m)
	}
	for name, c := range map[string][][]byte{"nothing": nil, "one lost": certificates[1:], "the last lost": certificates[:len(certificates)-1]} {
		if err := give(c...); !errors.Is(err, memory.ErrOrder) || !order.Empty() || len(b.Outbox()) != 0 {
			t.Errorf("%s: %v", name, err)
		}
	}
	if err := give(certificates...); err != nil || len(b.Outbox()) != 1 || order.Empty() {
		t.Fatal(err)
	}
	if err := give(); err != nil || len(b.Outbox()) != 1 { // the same grant again
		t.Fatalf("again: %v", err)
	}
	if err := b.Share(order, r.seq.cfg.Baseline); !errors.Is(err, ErrRole) {
		t.Fatalf("shared after a grant: %v", err)
	}
}

// Alone, the phase role takes no certificates and no certificate that names another
// predecessor than its grant.
func TestThePhaseRoleComparesThePredecessor(t *testing.T) {
	r := newRig(t, BugNone)
	r.setup(r.lw)
	forged := 0
	r.hold = func(m Message) bool {
		if m.Kind == MsgResult && m.To == r.la && forged == 0 {
			forged++
			raw := m.Frames[1]
			rec, err := record.DecodeNormal(raw)
			if err != nil {
				t.Fatal(err)
			}
			s := rec.Payload.(record.SlotSelection)
			other := *s.Predecessor
			other.Certificate.SHA256[0] ^= 1
			s.Predecessor = &other
			rec.Payload = s
			certificate, err := record.EncodeNormal(rec)
			if err != nil {
				t.Fatal(err)
			}
			ref, err := record.NormalReference(certificate)
			if err != nil {
				t.Fatal(err)
			}
			result, err := record.DecodeNormal(m.Frames[0])
			if err != nil {
				t.Fatal(err)
			}
			v := result.Payload.(record.NormalResult)
			v.Selected.Certificate = ref
			result.Payload = v
			forgedResult, err := record.EncodeNormal(result)
			if err != nil {
				t.Fatal(err)
			}
			lie := m
			lie.Frames = [][]byte{forgedResult, certificate}
			if err := r.mem[r.la].Handle(lie); !errors.Is(err, ErrBinding) {
				t.Fatalf("a certificate on another predecessor: %v", err)
			}
		}
		if m.Kind == MsgGrant && m.Memory {
			lie := m
			lie.Frames = append([][]byte{m.Frames[0]}, m.Frames[0])
			if err := r.mem[m.To].Handle(lie); !errors.Is(err, memory.ErrOrder) {
				t.Fatalf("certificates without an order: %v", err)
			}
		}
		return false
	}
	r.execute(r.lw, 1, "b")
	r.run()
	r.clean()
	if forged != 1 {
		t.Fatal("no result was forged")
	}
}
