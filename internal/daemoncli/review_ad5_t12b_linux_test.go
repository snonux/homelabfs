//go:build linux

package daemoncli

// Attacks of the review of T12, second part (task ad5; docs/reviews/REVIEW-ad5-t12.md, "The second part"): asks 12 and 13 come through the
// real door of real daemons that have a server. TestProofServe asks the server itself.

import (
	"context"
	"sync"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/recovery/etcdgate"
	"git.buetow.org/homelabfs/internal/recovery/nextview"
	"git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/recovery/resolved"
	"git.buetow.org/homelabfs/internal/recovery/takeover"
)

// throughTheDoor is behind I4, with the ask that a controller makes at I5 and V1.
type throughTheDoor struct {
	*activated
	q record.ReportActive
}

func (p *proof) toTheDoor() *throughTheDoor {
	t := p.t
	t.Helper()
	first := p.firstCertificate()
	p.stopOne(0)
	l := p.leadAt(2, nil)
	l.selected = first
	if err := l.reserves(60); err != nil {
		t.Fatal(err)
	}
	l.everyStep()
	p.ends()
	x := &throughTheDoor{activated: &activated{surveying: l.surveys(l.result(participant.StepRights, 1).Promise)}}
	sets := x.passes()
	next, err := resolved.Successor(x.auth, x.promise, record.UUID(l.attempt.Reserved[0].History.Configuration), [2]record.Launch(x.pair[1:]), []record.Hash{fenceOf(x.attempt.Attempt)})
	if err != nil {
		t.Fatal(err)
	}
	says, err := x.chooses(record.ReportChoice{Survey: x.agreed, Successor: next})
	if err != nil {
		t.Fatal(err)
	}
	manifests := x.installs(sets, next, says)
	seen := x.seen()
	view := nextview.DigestOf(says[1].History, says[1].Ledger)
	x.q = record.ReportActive{Install: record.ReportInstall{Survey: x.agreed, Recovery: says[1].Recovery, Manifest: x.manifest(sets, next, says)}, Activation: seen, View: view, Through: says[1].Through}
	for _, m := range []int{1, 2} {
		x.asks[m] = normalnode.ActivatedSuccessor{Attempt: x.attempt.Attempt, Authority: next, Hash: hashOfAuthority(t, next), Predecessor: x.hash, Activation: seen,
			Recovery: *says[m].At, Manifest: manifests[m], Survey: x.agreed, View: view, Through: says[m].Through}
	}
	return x
}

// asksFor makes one of the two asks at daemon m until it is no wait.
func (x *throughTheDoor) asksFor(ctx context.Context, what uint8, m int, q record.ReportActive) (says record.ReportServing, waits []string, err error) {
	for {
		way := x.courier()
		way.Ask = x.sessions.Ask
		says, err = way.Active(ctx, what, x.pair[m], q)
		if err == nil || takeover.WaitReason(err) == "" || ctx.Err() != nil {
			return says, waits, err
		}
		waits = append(waits, err.Error())
		time.Sleep(20 * time.Millisecond)
	}
}

func (x *throughTheDoor) servedBy(what uint8, m int) {
	x.t.Helper()
	ctx, cancel := context.WithTimeout(x.t.Context(), proofPatience)
	defer cancel()
	says, waits, err := x.asksFor(ctx, what, m, x.q)
	kept, _ := record.SeenActivationHash(x.q.Activation)
	if err != nil || says.Kept != kept || what == record.ReportServe && (says.Authority != x.asks[m].Hash || says.View != x.q.View || says.Last != x.q.Through) {
		x.t.Fatalf("daemon %d, ask %d: %+v, %v, behind %q", m, what, says, err, waits)
	}
	x.t.Logf("daemon %d, ask %d behind %d waits %.200q", m, what, len(waits), waits)
}

func (x *throughTheDoor) opens() {
	x.t.Helper()
	p := x.p
	for _, m := range []int{1, 2} {
		p.await("the etcd gate of daemon "+itoa(m), func() bool { return p.serves[m].etcdGate.keeper.Status().State == etcdgate.Open })
	}
	p.await("the pair READY", func() bool {
		return p.serves[1].node.Replication().Ready() == nil && p.serves[2].node.Replication().Ready() == nil
	})
	p.await("the first write", func() bool { return p.serves[1].node.Replication().FirstWriteWait() == nil })
}

// Asks 12 and 13 of the controller, C first, while each is also repeated beside itself; then clients write while the asks come again and
// again. The node serves once, each write is there, and an ask of an earlier step is refused.
func TestReviewT12bServeThroughTheDoor(t *testing.T) {
	p := newServeProof(t)
	x := p.toTheDoor()
	before := x.committed()
	x.server(1)
	x.server(2)
	x.servedBy(record.ReportActivated, 1)
	x.servedBy(record.ReportActivated, 2)
	var all sync.WaitGroup
	stop, end := context.WithCancel(t.Context())
	for range 3 { // the server of C itself, beside the door
		all.Go(func() {
			for stop.Err() == nil {
				if got, err := x.server(2).ServeSuccessor(stop, x.asks[2]); err == nil && got.Authority != x.asks[2].Hash {
					t.Errorf("%+v", got)
				}
				time.Sleep(5 * time.Millisecond)
			}
		})
	}
	x.servedBy(record.ReportServe, 2)
	x.servedBy(record.ReportServe, 1)
	x.opens()
	all.Go(func() {
		for stop.Err() == nil {
			for _, m := range []int{1, 2} {
				for _, what := range []uint8{record.ReportActivated, record.ReportServe} {
					if _, _, err := x.asksFor(stop, what, m, x.q); err != nil && stop.Err() == nil {
						t.Errorf("a late ask %d at daemon %d: %v", what, m, err)
					}
				}
			}
		}
	})
	x.goesOn()
	end()
	all.Wait()
	x.kept()
	x.remembers(before)
	other := x.q
	other.Through++
	ctx, cancel := context.WithTimeout(t.Context(), proofPatience)
	defer cancel()
	if _, _, err := x.asksFor(ctx, record.ReportServe, 1, other); takeover.EndName(err) != "NEEDS_OPERATOR(activation-other:"+x.pair[1].Node.String()+")" {
		t.Errorf("another view: %v", err)
	}
	q := x.q.Install
	q.Writes = true
	for _, what := range []uint8{record.ReportManifest, record.ReportStored} {
		if says, err := x.courier().Install(ctx, what, x.pair[1], q); err == nil {
			t.Errorf("ask %d of an earlier step behind V1: %+v", what, says)
		} else {
			t.Logf("ask %d: %v", what, err)
		}
	}
	if got := p.reads(2, "new"); got != "write 19" {
		t.Errorf("the file has %q", got)
	}
}

// B is asked first, and alone. It serves nothing to anybody without C, and a write waits; once C has it all goes on.
func TestReviewT12bTheSequencerFirst(t *testing.T) {
	p := newServeProof(t)
	x := p.toTheDoor()
	x.server(1)
	x.server(2)
	x.servedBy(record.ReportServe, 1)
	if p.serves[1].node.Replication().FirstWriteWait() == nil {
		t.Error("B would grant without C")
	}
	if _, err := p.call(2, clientRoot, createCommand(p.root(2), "early")); err == nil {
		t.Error("a write at C before V1 there")
	}
	x.servedBy(record.ReportServe, 2)
	x.opens()
	x.goesOn()
	x.kept()
}
