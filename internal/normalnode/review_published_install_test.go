package normalnode

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/recovery"
	"git.buetow.org/homelabfs/internal/recovery/fence"
)

// Reserve A's lease once the seal is synced. C must still append and
// read back the report, but A cannot install under somebody else's lease: it
// interrupts the holder and waits for its end, as long as the step may take.
func reviewPublishedPending(t *testing.T, seed uint64) (*clientWorld, *publishedPeer) {
	t.Helper()
	c, p, n := publishedAttempt(t, seed)
	r := c.nodes[roleA].r
	m := p.machine(t, n)
	var release func()
	step, end := context.WithCancel(t.Context())
	defer end()
	report := func(_ record.Hash, st recovery.Status) error {
		if st.Phase == recovery.Installing && release == nil {
			held, done, err := r.lease.take(t.Context())
			if err != nil {
				return err
			}
			release = done
			context.AfterFunc(held, func() { // interrupted, and it does not give way
				if errors.Is(context.Cause(held), errReturning) {
					end()
				}
			})
			t.Cleanup(release)
		}
		return nil
	}
	st, err := RunRecovery(step, report, p.a.hash, m)
	if !errors.Is(err, errAuthorityLeased) || !errors.Is(err, context.Canceled) || release == nil || !r.lease.taken() || p.installed ||
		st.Phase != recovery.Installing || st.Readiness().ServingReady || p.readback == nil || p.a.firstReceipt == nil {
		t.Fatalf("wanted held installation after readback: %+v %v", st, err)
	}
	release()
	reviewPublishedHeld(t, r, p, p.proof.old)
	return c, p
}

func reviewPublishedHeld(t *testing.T, r *Replication, p *publishedPeer, want record.Launch) {
	t.Helper()
	got, ok := r.auth.Expected(want.Node)
	if !ok || got != want || r.exclusion(want.Node) != p.ticket.prior || r.lease.taken() {
		t.Fatalf("expectation %v, want %v, latch %v, lease %v", got, want, r.exclusion(want.Node), r.lease.taken())
	}
}

func reviewPublishedRetimed(t *testing.T, raw []byte) []byte {
	t.Helper()
	f, err := record.DecodeNormal(raw)
	if err != nil {
		t.Fatal(err)
	}
	f.Observed.Seconds++
	other, err := record.EncodeNormal(f)
	if err != nil {
		t.Fatal(err)
	}
	return other
}

// Keep all the grant decisions and their counts. Even a canonical frame
// with a different observation time is a different report or seal.
func TestReview9d5PublishedInstallExactBytes(t *testing.T) {
	c, p := reviewPublishedPending(t, 9951)
	r, x := c.nodes[roleA].r, p.proof
	next := p.a.serial.Next()
	var before []record.SourceCoverage
	c.machine(func(cl *closure) { before = cl.machine.Coverage() })
	if len(before) != 1 || before[0].Holder != x.old || before[0].Through+1 != p.ticket.report.Sequence {
		t.Fatal("expected coverage of the old launch only")
	}
	refuse := func(name string, ticket RestartSeal, proof serialExclusion, raw []byte) {
		t.Helper()
		if err := ticket.installPublished(t.Context(), proof, raw); err == nil || p.a.serial.Next() != next {
			t.Fatalf("%s changed the ledger or installed: %v", name, err)
		}
		reviewPublishedHeld(t, r, p, x.old)
		c.machine(func(cl *closure) {
			if !reflect.DeepEqual(before, cl.machine.Coverage()) {
				t.Errorf("%s changed coverage", name)
			}
		})
	}
	if err := p.ticket.Activate(t.Context(), p.ticket.report.SHA256); err == nil {
		t.Fatal("empty activation accepted a published report")
	}
	refuse("different readback", *p.ticket, x, reviewPublishedRetimed(t, p.readback))
	ticket := *p.ticket
	ticket.raw = reviewPublishedRetimed(t, ticket.raw)
	refuse("different seal", ticket, x, p.readback)
	ticket = *p.ticket
	ticket.attestation = nil
	refuse("missing proof", ticket, x, p.readback)
	proof := x
	proof.authority.ManifestVersion++
	refuse("another authority", *p.ticket, proof, p.readback)
	proof = x
	proof.assertions = []segment.DurableAssertion{{Stream: p.stream, Through: p.ticket.report.Sequence}}
	refuse("new durable assertion", *p.ticket, proof, p.readback)
	receipt := p.a.firstReceipt
	p.a.firstReceipt = nil
	refuse("no tip receipt", *p.ticket, x, p.readback)
	p.a.firstReceipt = receipt
	if err := p.ticket.installPublished(t.Context(), x, p.readback); err != nil {
		t.Fatal("genuine exchange refused", err)
	}
	reviewPublishedHeld(t, r, p, x.successor)
}

func TestReview9d5PublishedInstallGate(t *testing.T) {
	c, p := reviewPublishedPending(t, 9952)
	r := c.nodes[roleA].r
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := p.ticket.installPublished(ctx, p.proof, p.readback); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled: %v", err)
	}
	reviewPublishedHeld(t, r, p, p.proof.old)
	stopAll(t, r, fence.SequencerGate)
	if err := p.ticket.installPublished(t.Context(), p.proof, p.readback); !errors.Is(err, ErrGateStopped) {
		t.Fatalf("stopped: %v", err)
	}
	reviewPublishedHeld(t, r, p, p.proof.old)
}

func TestReview9d5PublishedInstallExpectation(t *testing.T) {
	c, p := reviewPublishedPending(t, 9953)
	r := c.nodes[roleA].r
	other := p.proof.old
	other.Incarnation[0] ^= 1
	if err := r.auth.ExpectIncarnation(other); err != nil {
		t.Fatal(err)
	}
	if err := p.ticket.installPublished(t.Context(), p.proof, p.readback); err == nil {
		t.Fatal("overwrote a different launch")
	}
	reviewPublishedHeld(t, r, p, other)
	c.machine(func(cl *closure) {
		if held := cl.machine.Coverage(); len(held) != 1 || held[0].Holder != p.proof.old {
			t.Errorf("installed coverage before checking expectation: %+v", held)
		}
	})
}
