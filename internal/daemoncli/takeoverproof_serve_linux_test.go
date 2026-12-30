//go:build linux

package daemoncli

// V1 at the nodes over three real daemons and a real etcd (task ad5, T12): behind I4 the same processes B and C serve the successor.

import (
	"context"
	"encoding/hex"
	"errors"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/recovery/etcdgate"
	"git.buetow.org/homelabfs/internal/recovery/nextview"
	"git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/recovery/resolved"
)

// newServeProof is a proof with a registered authority, an etcd with its access control, and open etcd gates. Clients write.
func newServeProof(t *testing.T) *proof {
	t.Helper()
	l := newCommandLab(t)
	l.settings = record.SettingsManifest(false)
	l.retirement(true)
	l.gated()
	p := &proof{catchUpCluster: l.catchUpCluster, e: l.e, stop: make(chan struct{})}
	p.revision = livePolicy(t, l.e.client(coord.Operator), l.serveCluster)
	l.up(proofOptions())
	for m := range p.lives {
		p.lives[m] = append(p.lives[m], launchOf(p.serves[m]))
	}
	g, a := l.first(p.revision)
	p.granted = l.put(map[string]any{grantKey: g, activationKey: a})
	l.opens()
	p.ctl = p.attemptsAt("controller", p.e.endpoints[0])
	return p.write(1, 2)
}

// activated is a takeover behind I4.
type activated struct {
	*surveying
	asks [3]normalnode.ActivatedSuccessor // of each node of the pair
}

// toI4 has A gone, and the takeover done up to the activation.
func (p *proof) toI4() *activated {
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
	x := &activated{surveying: l.surveys(l.result(participant.StepRights, 1).Promise)}
	sets := x.passes()
	next, err := resolved.Successor(x.auth, x.promise, record.UUID(l.attempt.Reserved[0].History.Configuration), [2]record.Launch(x.pair[1:]), []record.Hash{{0xc3}})
	if err != nil {
		t.Fatal(err)
	}
	says, err := x.chooses(record.ReportChoice{Survey: x.agreed, Successor: next})
	if err != nil {
		t.Fatal(err)
	}
	manifests := x.installs(sets, next, says)
	seen := x.seen()
	for _, m := range []int{1, 2} {
		x.asks[m] = normalnode.ActivatedSuccessor{Attempt: x.attempt.Attempt, Authority: next, Hash: hashOfAuthority(t, next), Predecessor: x.hash, Activation: seen,
			Recovery: *says[m].At, Manifest: manifests[m], Survey: x.agreed, View: nextview.DigestOf(says[m].History, says[m].Ledger), Through: says[m].Through}
	}
	return x
}

// seen is the activation as etcd has it.
func (x *activated) seen() record.SeenActivation {
	x.t.Helper()
	got, err := x.p.ctl.GetActivation(x.t.Context(), uuidN(7))
	if err != nil {
		x.t.Fatal(err)
	}
	hash := func(s string) (h record.Hash) {
		if n, err := hex.Decode(h[:], []byte(s)); err != nil || n != len(h) {
			x.t.Fatalf("%s: %v", s, err)
		}
		return h
	}
	a := got.Activation
	s := record.SeenActivation{Attempt: a.Attempt, Authority: hash(a.Authority), Manifest: hash(a.Manifest), Revision: uint64(got.Revision), Sequencer: record.Launch(a.Sequencer), Partner: record.Launch(a.Partner)}
	for _, l := range a.Lineage {
		s.Lineage = append(s.Lineage, hash(l))
	}
	return s
}

func (x *activated) server(m int) normalnode.SuccessorServer {
	x.t.Helper()
	s, err := x.p.serves[m].node.SuccessorServer(x.p.serves[m].reopening)
	if err != nil {
		x.t.Fatal(err)
	}
	return s
}

// serves asks daemon m until it serves, as V1 does.
func (x *activated) serves(m int) {
	x.t.Helper()
	ctx, cancel := context.WithTimeout(x.t.Context(), proofPatience)
	defer cancel()
	v := x.server(m)
	got, err := v.ServeSuccessor(ctx, x.asks[m])
	for errors.Is(err, normalnode.ErrServeWaits) {
		time.Sleep(20 * time.Millisecond)
		got, err = v.ServeSuccessor(ctx, x.asks[m])
	}
	if want := (normalnode.Served{Authority: x.asks[m].Hash, Launch: x.p.launch(m), Last: x.asks[m].Through, View: x.asks[m].View}); err != nil || got != want {
		x.t.Fatalf("daemon %d: %+v, %v", m, got, err)
	}
	if again, err := v.ServeSuccessor(ctx, x.asks[m]); err != nil || again != got {
		x.t.Fatalf("daemon %d, asked again: %+v, %v", m, again, err)
	}
}

// reads is the whole file at daemon m.
func (p *proof) reads(m int, name string) string {
	p.t.Helper()
	file := p.must(m, fsapi.Command{Operation: fsapi.Lookup, Parent: p.root(m), Name: name, Unreferenced: true}).Attr.Object
	return string(p.must(m, fsapi.Command{Operation: fsapi.Read, Object: file, Size: 4096}).Data)
}

// A volume that three daemons serve loses A while clients of B and C write. Behind I4 B and C serve the successor in the same
// process: C has every write that a client was told of, takes new ones, which B selects without A, and does nothing twice.
func TestProofServe(t *testing.T) {
	p := newServeProof(t)
	x := p.toI4()
	if _, err := p.call(2, clientRoot, createCommand(p.root(2), "early")); err == nil {
		t.Fatal("a write before V1")
	}
	x.serves(2)
	x.serves(1)
	for _, m := range []int{1, 2} {
		p.await("the etcd gate of daemon "+itoa(m), func() bool { return p.serves[m].etcdGate.keeper.Status().State == etcdgate.Open })
	}
	p.await("the pair READY", func() bool {
		return p.serves[1].node.Replication().Ready() == nil && p.serves[2].node.Replication().Ready() == nil
	})
	p.await("the first write", func() bool { return p.serves[1].node.Replication().FirstWriteWait() == nil })
	if _, err := p.call(2, clientRoot, fsapi.Command{Operation: fsapi.Lookup, Parent: p.root(2), Name: "of1", Unreferenced: true}); !errors.Is(err, fsapi.Unavailable) {
		t.Errorf("a read has no certificate to name before the first write of an authority: %v", err)
	}
	x.goesOn()
	x.kept()
}

// kept: the files are there with the last write that their client was told of, or a later one that it was not told of.
func (x *activated) kept() {
	x.t.Helper()
	p := x.p
	for _, m := range []int{1, 2} {
		got, last, least := p.reads(2, "of"+itoa(m)), -1, -1
		for i, c := range p.calls {
			if c.node == m && c.done {
				least = i
			}
			if c.node == m && c.data == got {
				last = i
			}
		}
		if last < 0 || last < least {
			x.t.Errorf("the file of daemon %d has %q, and write %d was acknowledged", m, got, least)
		}
	}
}

func (x *activated) goesOn() {
	x.t.Helper()
	p := x.p
	file := p.must(2, createCommand(p.root(2), "new")).Attr.Object
	for i := range 20 {
		p.must(2, fsapi.Command{Operation: fsapi.Write, Object: file, Data: []byte("write " + itoa(i))})
	}
	if got := p.reads(2, "new"); got != "write 19" {
		x.t.Errorf("the new file has %q", got)
	}
	if _, err := p.call(1, clientRoot, createCommand(p.root(1), "at A")); !errors.Is(err, fsapi.Unsupported) || strings.Contains(err.Error(), "ready") {
		x.t.Errorf("a client of the sequencer: %v", err)
	}
}
