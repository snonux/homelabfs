//go:build linux

package daemoncli

// A second takeover (task ad5, T14): B, which serves behind the first one, is lost too. C and A, which came back, go on.

import (
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/takeover"
)

func (p *proof) address(m int) string { return serveAddress((m + p.turned) % 3) }

// behind is the same cluster under the successor of x, with the daemons turned: the next ones of A, B and C are B, C and A.
func (x *activated) behind() *proof {
	p := x.p
	c := *p.catchUpCluster
	s := *p.serveCluster
	s.configs, s.serves, s.done, s.cancels, s.logs = slices.Clone(s.configs), slices.Clone(s.serves), slices.Clone(s.done), slices.Clone(s.cancels), slices.Clone(s.logs)
	c.serveCluster, c.auth = &s, x.asks[2].Authority
	q := &proof{catchUpCluster: &c, e: p.e, ctl: p.ctl, revision: p.revision, granted: int64(x.asks[2].Activation.Revision), hash: x.asks[2].Hash, stop: make(chan struct{}), turned: p.turned + 1, often: p.often, past: append([]record.Hash{p.hash}, p.past...)}
	for m := range 3 {
		from := (m + 1) % 3
		s.configs[m], s.serves[m], s.done[m], s.cancels[m], s.logs[m] = p.configs[from], p.serves[from], p.serveCluster.done[from], p.cancels[from], p.logs[from]
		q.lives[m] = p.lives[from]
	}
	return q
}

// filed is the authority in the file of each node. No takeover changes that one.
func (p *proof) filed() record.Hash {
	if n := len(p.past); n > 0 {
		return p.past[n-1]
	}
	return p.hash
}

// certificateOf is the first certificate that daemon m made under authority a.
func (p *proof) certificateOf(m int, a record.NormalAuthority) *record.NormalRef {
	p.t.Helper()
	for _, j := range p.journalsOf(m) {
		for _, raw := range j.Frames {
			if ref, err := record.NormalReference(raw); err == nil && ref.Kind == record.NormalSelectionKind && ref.Stream.Epoch == a.Volumes[0].Epoch {
				return &ref
			}
		}
	}
	p.t.Fatal("no certificate")
	return nil
}

// B and C serve behind the takeover of a lost A, and A comes back. Then B is lost. C takes over, and A is its partner and takes the
// clients: it has every write of both authorities, though its own disk never had some of the first. Then B comes back in its turn.
func TestProofASecondTakeover(t *testing.T) {
	p := newServeProof(t)
	x := p.toI4()
	ids := x.committed()
	x.serves(2)
	x.serves(1)
	x.awaitsPair()
	x.goesOn()
	x.comesBack("behind")
	names := []string{"of1", "of2", "new", "behind"}
	want := map[string]string{}
	for _, name := range names {
		want[name] = p.reads(2, name)
	}

	for _, m := range []int{0, 2} { // D1 of the next takeover, at both nodes that go on
		x.server(m) // what a daemon with the keys does at its start
		if f := p.factsOf(m, m); len(f.Blocks) != 0 || hashOfAuthority(t, f.Authority) != x.asks[2].Hash || !f.Room {
			t.Errorf("daemon %d says for the next takeover %+v", m, f.Blocks)
		}
	}
	if l := takeover.ReadEtcd(t.Context(), p.ctl, uuidN(7)).Blocks(x.asks[2].Authority, x.asks[2].Hash, 1); len(l) != 0 {
		t.Errorf("etcd has against the next takeover %+v", l)
	}
	first := p.certificateOf(1, x.asks[2].Authority)
	p.published = true
	p.stopOne(1)
	q := x.behind()
	y := q.leads(1, 70, first, x.asks[2].Attempt)
	y.serves(2)
	y.serves(1)
	y.awaitsPair()
	y.writes("of the third authority")
	for _, name := range names {
		if got := q.reads(2, name); got != want[name] {
			t.Errorf("%s: A has %q, and C had %q", name, got, want[name])
		}
	}
	for _, m := range []int{1, 2} {
		for _, id := range ids {
			if a, ok, err := q.serves[m].node.EarlierAnswer(t.Context(), id); err != nil || !ok || a.Operation != id {
				t.Errorf("daemon %d knows operation %s of the first authority as %+v, %v, %v", m, id, a, ok, err)
			}
		}
	}
	y.comesBack("behind the second takeover")
}
