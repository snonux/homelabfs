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

// Only Partners.New ties B's word to roles that share one order, and only once for an authority.
func TestOnlyAPartnerGivesTheWord(t *testing.T) {
	r := newRig(t, BugNone)
	c := admission.Resources{Bytes: 1 << 20, Operations: 64, OwnerRAM: 1 << 20, Dependencies: 1 << 20}
	cfg := memory.Config{Self: r.lb, Authority: r.a, Baseline: r.seq.cfg.Baseline, Limits: admission.Limits{Global: c, PerPeer: c, PerVolume: c}, Stream: noStream{}}
	random := func(b byte) *bytes.Reader { return bytes.NewReader(bytes.Repeat([]byte{b}, 16)) }
	streams := func(l record.Launch) *Streams { return NewStreams(l, r.journals) }
	var told []OrderKnown
	tell := func(k OrderKnown) { told = append(told, k) }
	var partners Partners
	onA, shared := cfg, cfg
	onA.Self = r.la
	var err error
	if shared.OneOrder, err = memory.NewOneOrder(r.lb, r.a, cfg.Baseline, nil); err != nil {
		t.Fatal(err)
	}
	for name, make := range map[string]func() (*Partner, error){
		"A":                   func() (*Partner, error) { return partners.New(streams(r.la), onA, random(1), tell) },
		"another's streams":   func() (*Partner, error) { return partners.New(streams(r.la), cfg, random(1), tell) },
		"an order of its own": func() (*Partner, error) { return partners.New(streams(r.lb), shared, random(1), tell) },
		"no random bytes":     func() (*Partner, error) { return partners.New(streams(r.lb), cfg, bytes.NewReader(nil), tell) },
		"no identity":         func() (*Partner, error) { return partners.New(streams(r.lb), cfg, random(0), tell) },
		"nobody to tell":      func() (*Partner, error) { return partners.New(streams(r.lb), cfg, random(1), nil) },
	} {
		if _, err := make(); err == nil {
			t.Errorf("%s: a partner", name)
		}
	}
	p, err := partners.New(streams(r.lb), cfg, random(1), tell) // a failure before it is no partner
	if err != nil {
		t.Fatal(err)
	}
	k := p.Known()
	if k.Launch != r.lb || k.Authority != r.seq.hash || k.Last != nil || !k.Order.Valid() || k.Lost || len(told) != 0 {
		t.Fatalf("the word %+v, told %+v", k, told)
	}
	// Nobody can give one role another order afterwards: the word would be a lie.
	if err := p.Phases().Share(shared.OneOrder, cfg.Baseline); !errors.Is(err, ErrRole) {
		t.Fatalf("shared twice: %v", err)
	}
	again, err := partners.New(streams(r.lb), cfg, random(2), tell)
	if err != nil || !again.Known().Lost || len(told) != 1 || !told[0].Lost || told[0].Order == k.Order {
		t.Fatalf("made again: %+v, told %+v, %v", again.Known(), told, err)
	}
	if frames, err := again.Phases().Seal(); !errors.Is(err, ErrLost) || frames != nil || len(told) != 1 {
		t.Fatalf("made again: %d frames, %v, told %d times", len(frames), err, len(told))
	}
	if _, err := again.order.Admit(memory.Reservation{Slot: record.OrderedSlot{Authority: r.seq.hash, Sequencer: r.la, Serial: 1}}); !errors.Is(err, memory.ErrLost) {
		t.Fatalf("an ordinary slot at a partner made again: %v", err)
	}
	if err := again.Learn(nil); !errors.Is(err, memory.ErrLost) {
		t.Fatalf("certificates for a partner made again: %v", err)
	}
	if p.Known().Lost {
		t.Fatal("the first one is lost too")
	}
	for _, end := range []func(*Memory){(*Memory).Lose, func(m *Memory) { _, _ = m.Seal() }} {
		told = nil
		var others Partners
		q, err := others.New(streams(r.lb), cfg, random(3), tell)
		if err != nil {
			t.Fatal(err)
		}
		end(q.Phases())
		end(q.Phases())
		if len(told) != 1 || !told[0].Lost || told[0].Order != q.Known().Order {
			t.Fatalf("told %+v", told)
		}
	}
}

// A stopped partner says that it is lost, once, and refuses a phase as a sealed one does. What it kept
// is still there for Seal, which a lost one has not.
func TestAStoppedPartnerKeepsItsCopies(t *testing.T) {
	r := newRig(t, BugNone)
	c := admission.Resources{Bytes: 1 << 20, Operations: 64, OwnerRAM: 1 << 20, Dependencies: 1 << 20}
	cfg := memory.Config{Self: r.lb, Authority: r.a, Baseline: r.seq.cfg.Baseline, Limits: admission.Limits{Global: c, PerPeer: c, PerVolume: c}, Stream: noStream{}}
	told := 0
	p, err := new(Partners).New(NewStreams(r.lb, r.journals), cfg, bytes.NewReader(bytes.Repeat([]byte{1}, 16)), func(k OrderKnown) {
		if told++; !k.Lost {
			t.Error("told that it is not lost")
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	if p.Holds() {
		t.Fatal("a new partner holds something")
	}
	p.Stop()
	p.Stop()
	if told != 1 || !p.Known().Lost || p.Holds() || p.Phases().Outbox() != nil {
		t.Fatalf("told %d times, %+v, holds %v", told, p.Known(), p.Holds())
	}
	if err := p.Phases().Handle(Message{Kind: MsgGrant, From: r.la, To: r.lb}); !errors.Is(err, ErrSealed) {
		t.Fatalf("a phase after the stop: %v", err)
	}
	if _, err := p.order.Admit(memory.Reservation{}); !errors.Is(err, memory.ErrLost) {
		t.Fatalf("an ordinary slot after the stop: %v", err)
	}
	if _, err := p.Phases().Seal(); err != nil {
		t.Fatalf("Seal after the stop: %v", err)
	}
	p.Phases().Lose()
	if !p.Holds() {
		t.Fatal("one that lost what it kept says that it kept nothing")
	}
}

type noStream struct{}

func (noStream) Next(record.OriginStream, record.Launch) (record.OriginStream, uint64, error) {
	return record.OriginStream{}, 0, errors.New("no slot")
}
