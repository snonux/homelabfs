package origintxn

import (
	"bytes"
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/admission"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/memory"
)

// A successor's first run that is taken back gives up what it adopted, so that ordinary
// writes find the view free, and stops nobody from reading. It says beforehand whether a
// decided COMMIT is in it, whatever the point of the crash.
func TestAFirstRunThatIsTakenBackGivesUpWhatItAdopted(t *testing.T) {
	c := scenarios[0]
	aborts, commits := 0, 0
	points := c.begin(t)
	for _, n := range points.states(points.known) {
		w := c.begin(t)
		for range n {
			w.move()
		}
		w.crash(w.la)
		next := w.next(w.lb, w.lc)
		r, err := Recover(w.input(next))
		if err != nil {
			t.Fatal(err)
		}
		l, configure := orders(t, r.generation)
		l.waits, w.configure = true, configure
		if err := w.install(next, r); err != nil {
			t.Fatal(err)
		}
		var abort []record.TxnID
		commit := false
		for _, x := range w.seq.resuming {
			switch {
			case x.adopted != nil && x.adopted.commit:
				commit = true
			case x.adopted != nil:
				abort = append(abort, x.id)
			}
		}
		if len(l.turns) == 0 {
			continue
		}
		if l.turns[0].request.Decided != commit {
			t.Fatalf("crash after message %d: decided %v, want %v", n, l.turns[0].request.Decided, commit)
		}
		if commit {
			commits++
			continue // the Order never takes it back
		}
		aborts += len(abort)
		l.taken = true
		w.seq.Advance()
		if w.seq.Resuming() || len(w.planner.abandoned) != len(abort) || w.seq.Err() != nil {
			t.Fatalf("crash after message %d: resuming %v, %d of %d given up, %v", n, w.seq.Resuming(), len(w.planner.abandoned), len(abort), w.seq.Err())
		}
	}
	if aborts == 0 || commits == 0 {
		t.Fatalf("%d open aborts, %d decided commits", aborts, commits)
	}
}

// Only NewPartner ties B's word to roles that share one order.
func TestOnlyAPartnerGivesTheWord(t *testing.T) {
	r := newRig(t, BugNone)
	c := admission.Resources{Bytes: 1 << 20, Operations: 64, OwnerRAM: 1 << 20, Dependencies: 1 << 20}
	cfg := memory.Config{Self: r.lb, Authority: r.a, Baseline: r.seq.cfg.Baseline, Limits: admission.Limits{Global: c, PerPeer: c, PerVolume: c}, Stream: noStream{}}
	random := func(b byte) *bytes.Reader { return bytes.NewReader(bytes.Repeat([]byte{b}, 16)) }
	streams := func(l record.Launch) *Streams { return NewStreams(l, r.journals) }
	p, err := NewPartner(streams(r.lb), cfg, random(1))
	if err != nil {
		t.Fatal(err)
	}
	k := p.Known()
	if k.Launch != r.lb || k.Authority != r.seq.hash || k.Last != nil || !k.Order.Valid() {
		t.Fatalf("the word %+v", k)
	}
	other, err := NewPartner(streams(r.lb), cfg, random(2))
	if err != nil || other.Known().Order == k.Order {
		t.Fatalf("an order made again says the same: %v", err)
	}
	// Nobody can give one role another order afterwards: the word would be a lie.
	if err := p.Phases.Share(other.order, cfg.Baseline); !errors.Is(err, ErrRole) {
		t.Fatalf("shared twice: %v", err)
	}
	onA, shared := cfg, cfg
	onA.Self, shared.OneOrder = r.la, other.order
	for name, make := range map[string]func() (*Partner, error){
		"A":                   func() (*Partner, error) { return NewPartner(streams(r.la), onA, random(1)) },
		"another's streams":   func() (*Partner, error) { return NewPartner(streams(r.la), cfg, random(1)) },
		"an order of its own": func() (*Partner, error) { return NewPartner(streams(r.lb), shared, random(1)) },
		"no random bytes":     func() (*Partner, error) { return NewPartner(streams(r.lb), cfg, bytes.NewReader(nil)) },
		"no identity":         func() (*Partner, error) { return NewPartner(streams(r.lb), cfg, random(0)) },
	} {
		if _, err := make(); err == nil {
			t.Errorf("%s: a partner", name)
		}
	}
}

type noStream struct{}

func (noStream) Next(record.OriginStream, record.Launch) (record.OriginStream, uint64, error) {
	return record.OriginStream{}, 0, errors.New("no slot")
}
