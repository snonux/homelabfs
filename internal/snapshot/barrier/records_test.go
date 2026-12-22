package barrier

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/snapshot"
)

// pairRecords is a Records with a B whose answers the test decides.
type pairRecords struct {
	*Log
	settle, permit error  // B's answers
	recorded       []byte // the permit B holds
	keepAnyway     bool   // B records the permit although its answer is permit
	asks           int
	// recordedRelease is the kind 26 permit B holds, more a second one.
	recordedRelease, more []byte
}

func (p *pairRecords) Settle(context.Context) error { return p.settle }

func (p *pairRecords) Permit(_ context.Context, body []byte) error {
	p.asks++
	if p.permit == nil || p.keepAnyway {
		p.recorded = bytes.Clone(body)
	}
	return p.permit
}

func (p *pairRecords) Permitted(record.UUID) []byte { return p.recorded }

func (p *pairRecords) PermitRelease(_ context.Context, body []byte) error {
	p.asks++
	if p.permit == nil || p.keepAnyway {
		p.recordedRelease = bytes.Clone(body)
	}
	return p.permit
}

func (p *pairRecords) PermittedReleases(record.UUID) (out [][]byte) {
	for _, b := range [][]byte{p.recordedRelease, p.more} {
		if b != nil {
			out = append(out, b)
		}
	}
	return out
}

func pair(w *world) *pairRecords {
	p := &pairRecords{Log: w.log()}
	w.m.log = p
	return p
}

func released(entries []Entry) (n int) {
	for _, e := range entries {
		if b, err := snapshot.DecodeBarrier(e.Body); e.Kind == snapshot.BarrierKind && err == nil && b.Phase == snapshot.PhaseReleased {
			n++
		}
	}
	return n
}

// ackAllButLast brings set to HELD with one hold missing.
func (w *world) ackAllButLast(set record.UUID) {
	w.t.Helper()
	w.start(set)
	if _, err := w.m.Advance(w.ctx); err != nil {
		w.t.Fatal(err)
	}
	es := allowlist().Entries
	for _, e := range es[:len(es)-1] {
		if _, err := w.m.HoldAck(w.ctx, ack(w.t, set, e)); err != nil {
			w.t.Fatal(err)
		}
	}
}

func (w *world) lastAck(set record.UUID) error {
	es := allowlist().Entries
	st, err := w.m.HoldAck(w.ctx, ack(w.t, set, es[len(es)-1]))
	if err == nil && st.Phase == "RELEASED" {
		return nil
	}
	return errors.Join(err, errPartner)
}

// bb5: an A that has not learned of a promotion does not end a set RELEASED.
// Its own check still names it as the sequencer, every hold-ack is there, and
// B, which promised the authority away, does not permit. A writes no terminal
// record at all: neither the hold deadline nor an operator's abort ends the
// set, since B's silence may also hide a permit. The pause still ends.
func TestUnawareSequencerNeverReleases(t *testing.T) {
	for _, reachable := range []bool{true, false} { // the settle before the ask works or not
		w := newWorld(t, 1)
		set := id(0x51)
		w.ackAllButLast(set)
		p := pair(w)
		p.permit = errors.New("B promised")
		if err := w.lastAck(set); !errors.Is(err, errPartner) {
			t.Fatalf("the last hold-ack: %v", err)
		}
		if !reachable {
			p.settle = errors.New("no session")
		}
		w.now += 60001 * time.Millisecond
		for range 3 {
			_, _ = w.m.Advance(w.ctx)
		}
		if _, err := w.m.Abort(w.ctx, set, snapshot.ReasonOperator); refusal(err) != RefuseStepRunning {
			t.Fatalf("an abort while B's answer is out: %v", err)
		}
		if n := released(p.Entries()); n != 0 {
			t.Fatalf("%d RELEASED records without B's permit", n)
		}
		if st, err := w.m.Status(set); err != nil || st.Phase != "HELD" {
			t.Fatalf("status %+v %v", st, err)
		}
		if w.gate.closed {
			t.Fatal("admission stayed closed past hold_ms")
		}
		// Once B permits after all, the set ends as recorded.
		p.permit, p.settle = nil, nil
		if st, err := w.m.Advance(w.ctx); err != nil || st.Phase != "RELEASED" || released(p.Entries()) != 1 {
			t.Fatalf("after B's permit: %+v %v", st, err)
		}
	}
}

// A lost answer: B holds the permit, A asks again and gets it; if A dies
// instead, the next machine ends the set RELEASED with the permitted record.
// Without a permit it ends it ABORTED.
func TestPermitDecidesTheRecovery(t *testing.T) {
	set := id(0x51)
	for _, c := range []struct {
		name      string
		permitted bool
		replaced  bool
		phase     string
		reason    string
	}{
		{"permitted", true, false, "RELEASED", ""},
		{"permitted, replaced", true, true, "RELEASED", ""},
		{"not permitted", false, false, "ABORTED", "restart"},
		{"not permitted, replaced", false, true, "ABORTED", "transition"},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := newWorld(t, 1)
			w.ackAllButLast(set)
			p := pair(w)
			p.permit, p.keepAnyway = errors.New("lost"), c.permitted
			if err := w.lastAck(set); !errors.Is(err, errPartner) || released(p.Entries()) != 0 {
				t.Fatalf("lost answer: %v", err)
			}
			cfg := w.m.cfg
			cfg.Replaced = c.replaced
			m, err := Open(w.ctx, p, cfg)
			if err != nil {
				t.Fatal(err)
			}
			st, err := m.Status(set)
			if err != nil || st.Phase != c.phase || (st.AbortReason != nil) != (c.reason != "") || c.reason != "" && *st.AbortReason != c.reason {
				t.Fatalf("%+v %v", st, err)
			}
			if c.permitted {
				es := p.Entries()
				if !bytes.Equal(es[len(es)-1].Body, p.recorded) {
					t.Fatal("RELEASED differs from what B permitted")
				}
			}
			if w.gate.closed || snapshotPins(w.pins.Pins()) == 0 {
				t.Fatalf("gate closed %v, %d pins", w.gate.closed, snapshotPins(w.pins.Pins()))
			}
		})
	}
}

// What B permitted must fit the set; otherwise nothing is written and the
// machine does not open.
func TestForeignPermitRefusesTheOpen(t *testing.T) {
	w := newWorld(t, 1)
	set := id(0x51)
	w.ackAllButLast(set)
	p := pair(w)
	p.permit, p.keepAnyway = errors.New("lost"), true
	_ = w.lastAck(set)
	b, err := snapshot.DecodeBarrier(p.recorded)
	if err != nil {
		t.Fatal(err)
	}
	b.Acks = b.Acks[1:]
	p.recorded, _ = snapshot.EncodeBarrier(b)
	n := len(p.Entries())
	if _, err := Open(w.ctx, p, w.m.cfg); err == nil || len(p.Entries()) != n {
		t.Fatalf("opened over a foreign permit: %v", err)
	}
}

// No effect before B holds what led to it: B unreachable in REQUESTED closes
// no gate and takes no cut, and the phase deadline aborts the set.
func TestNoEffectBeforeBHoldsTheRecords(t *testing.T) {
	w := newWorld(t, 1)
	p := pair(w)
	p.settle = errors.New("no session")
	set := id(0x51)
	w.start(set)
	if _, err := w.m.Advance(w.ctx); !errors.Is(err, errPartner) || w.gate.closed || len(p.Entries()) != 1 {
		t.Fatalf("%v, gate closed %v, %d records", err, w.gate.closed, len(p.Entries()))
	}
	w.now += 60001 * time.Millisecond
	if st, err := w.m.Advance(w.ctx); err != nil || st.Phase != "ABORTED" || *st.AbortReason != "gate-timeout" {
		t.Fatalf("past the deadline: %+v %v", st, err)
	}
	if p.asks != 0 {
		t.Fatal("asked for a permit")
	}
}

// An aborted or unsettled set is never permitted afterwards.
func TestAbortBeforeTheAsk(t *testing.T) {
	w := newWorld(t, 1)
	set := id(0x51)
	w.ackAllButLast(set)
	p := pair(w)
	p.settle = errors.New("no session")
	if err := w.lastAck(set); !errors.Is(err, errPartner) || p.asks != 0 {
		t.Fatalf("asked before B holds the acks: %v, %d asks", err, p.asks)
	}
	if st, err := w.m.Abort(w.ctx, set, snapshot.ReasonOperator); err != nil || st.Phase != "ABORTED" {
		t.Fatalf("abort before the ask: %+v %v", st, err)
	}
	p.settle = nil
	_, _ = w.m.Advance(w.ctx)
	if p.asks != 0 || released(p.Entries()) != 0 {
		t.Fatal("asked for an aborted set")
	}
}

// B is away before A could ask it: hold_ms ends the set, and the pause with it.
func TestHoldDeadlineBeforeTheAsk(t *testing.T) {
	w := newWorld(t, 1)
	set := id(0x51)
	w.ackAllButLast(set)
	p := pair(w)
	p.settle = errors.New("no session")
	if err := w.lastAck(set); !errors.Is(err, errPartner) || !w.gate.closed {
		t.Fatalf("the last hold-ack: %v", err)
	}
	w.now += 60001 * time.Millisecond
	if st, err := w.m.Advance(w.ctx); err != nil || st.Phase != "ABORTED" || *st.AbortReason != "hold-timeout" || w.gate.closed || p.asks != 0 {
		t.Fatalf("past hold_ms: %+v %v, gate closed %v, %d asks", st, err, w.gate.closed, p.asks)
	}
}

// fork is a set of records from several sequencers.
type fork struct {
	t    *testing.T
	seq  map[byte]uint64
	out  []Entry
	body snapshot.Barrier
}

func (f *fork) add(node byte, previous *record.NormalRef, change func(*snapshot.Barrier)) record.NormalRef {
	f.t.Helper()
	b := f.body
	b.Previous = previous
	change(&b)
	raw, err := snapshot.EncodeBarrier(b)
	if err != nil {
		f.t.Fatal(err)
	}
	f.seq[node]++
	ref := record.NormalRef{Stream: stream(node), Sequence: f.seq[node], Creator: launch(node), Kind: snapshot.BarrierKind, SHA256: record.Hash{node, byte(f.seq[node])}}
	f.out = append(f.out, Entry{Ref: ref, Kind: snapshot.BarrierKind, Body: raw})
	return ref
}

// ack adds one hold-ack for the CUT at cut.
func (f *fork) ack(node byte, cut record.NormalRef) record.NormalRef {
	f.t.Helper()
	a := snapshot.HoldAck{Closure: f.body.Closure, Set: f.body.Set, Node: id(nodeC), Barrier: cut, Dataset: "d", Snapshot: "d@t", HoldTag: "t", Holder: "h"}
	raw, err := snapshot.EncodeHoldAck(a)
	if err != nil {
		f.t.Fatal(err)
	}
	f.seq[node]++
	ref := record.NormalRef{Stream: stream(node), Sequence: f.seq[node], Creator: launch(node), Kind: snapshot.HoldAckKind, SHA256: record.Hash{node, byte(f.seq[node])}}
	f.out = append(f.out, Entry{Ref: ref, Kind: snapshot.HoldAckKind, Body: raw})
	return ref
}

// Records of several sequencers of one closure replay in every order to the
// same table, and contradictions refuse it.
func TestReplayOverSeveralSequencers(t *testing.T) {
	w := newWorld(t, 1)
	set := id(0x51)
	w.held(set)
	es := w.log().Entries()
	var request, cut snapshot.Barrier
	for _, e := range es {
		if b, err := snapshot.DecodeBarrier(e.Body); e.Kind == snapshot.BarrierKind && err == nil {
			switch b.Phase {
			case snapshot.PhaseRequested:
				request = b
			case snapshot.PhaseCut:
				cut = b
			}
		}
	}
	asRequest := func(*snapshot.Barrier) {}
	asCut := func(b *snapshot.Barrier) {
		p := b.Previous
		*b = cut
		b.Previous = p
	}
	aborted := func(b *snapshot.Barrier) { b.Phase, b.Reason = snapshot.PhaseAborted, snapshot.ReasonRestart }
	releasedWith := func(acks ...record.NormalRef) func(*snapshot.Barrier) {
		return func(b *snapshot.Barrier) { b.Phase, b.Acks = snapshot.PhaseReleased, acks }
	}
	for _, c := range []struct {
		name  string
		build func(*fork)
		phase string // "" refuses
	}{
		{"both ended it ABORTED", func(f *fork) {
			r := f.add(nodeA, nil, asRequest)
			k := f.add(nodeA, &r, asCut)
			f.add(nodeA, &k, aborted)
			f.add(nodeB, &k, aborted)
		}, "ABORTED"},
		{"the successor did not know the CUT", func(f *fork) {
			r := f.add(nodeA, nil, asRequest)
			f.add(nodeA, &r, asCut)
			f.add(nodeB, &r, aborted)
		}, "ABORTED"},
		{"requested again after an unknown REQUESTED", func(f *fork) {
			f.add(nodeA, nil, asRequest)
			r := f.add(nodeB, nil, asRequest)
			k := f.add(nodeB, &r, asCut)
			f.add(nodeB, &k, aborted)
		}, "ABORTED"},
		{"both ended it RELEASED", func(f *fork) {
			r := f.add(nodeA, nil, asRequest)
			k := f.add(nodeA, &r, asCut)
			a := f.ack(nodeA, k)
			f.add(nodeA, &k, releasedWith(a))
			f.add(nodeB, &k, releasedWith(a))
		}, "RELEASED"},
		{"RELEASED and ABORTED", func(f *fork) {
			r := f.add(nodeA, nil, asRequest)
			k := f.add(nodeA, &r, asCut)
			f.add(nodeA, &k, releasedWith(f.ack(nodeA, k)))
			f.add(nodeB, &k, aborted)
		}, ""},
		{"two CUTs", func(f *fork) {
			r := f.add(nodeA, nil, asRequest)
			f.add(nodeA, &r, asCut)
			r = f.add(nodeB, nil, asRequest)
			f.add(nodeB, &r, asCut)
		}, ""},
		{"one sequencer requests twice", func(f *fork) { f.add(nodeA, nil, asRequest); f.add(nodeA, nil, asRequest) }, ""},
		{"an unknown Previous", func(f *fork) {
			r := f.add(nodeA, nil, asRequest)
			f.out = nil
			f.add(nodeB, &r, aborted)
		}, ""},
		{"changed request values", func(f *fork) {
			r := f.add(nodeA, nil, asRequest)
			f.add(nodeB, &r, func(b *snapshot.Barrier) { aborted(b); b.HoldMS++ })
		}, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := &fork{t: t, seq: map[byte]uint64{}, body: request}
			c.build(f)
			for range f.out { // every rotation, forwards and backwards
				f.out = append(f.out[1:], f.out[0])
				for range 2 {
					slices.Reverse(f.out)
					m := &Machine{sets: map[record.UUID]*setState{}, cfg: w.m.cfg}
					err := m.replay(f.out)
					if c.phase == "" {
						if err == nil {
							t.Fatal("accepted")
						}
						continue
					}
					if err != nil {
						t.Fatal(err)
					}
					if st, err := m.Status(set); err != nil || st.Phase != c.phase {
						t.Fatalf("%+v %v", st, err)
					}
				}
			}
		})
	}
}

// blockedRecords is a Records whose B never answers.
type blockedRecords struct{ *Log }

func (blockedRecords) Settle(ctx context.Context) error {
	<-ctx.Done()
	return ctx.Err()
}

// An operator's abort and a stop of the service interrupt a wait for B.
func TestServiceEndsAWaitForB(t *testing.T) {
	set := id(0x51)
	w := newServiceWorld(t)
	w.records = func(l *Log) Records { return blockedRecords{l} }
	w.open(nil)
	w.start(set, long)
	w.await(set, "REQUESTED")
	began := time.Now()
	st, err := w.s.BarrierRelease(t.Context(), set.String(), true)
	if err != nil || st.Phase != "ABORTED" || w.gate.isClosed() {
		t.Fatalf("abort: %+v %v", st, err)
	}
	w.start(id(0x52), long)
	w.s.Close()
	if took := time.Since(began); took > 20*time.Second { // far above every bound here, far below the deadlines
		t.Fatalf("took %v", took)
	}
}
