package barrier

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/snapshot"
)

// pairRecords is a Records with a B whose answers the test decides.
type pairRecords struct {
	*Log
	settle, decide error  // B's answers
	recorded       []byte // the decision B holds
	keepAnyway     bool   // B records the decision although its answer is decide
	asks           int
	// What the same means for a release: B's answer, the decisions for REPLACE
	// or DISCARD and for RETIRE, a write of its record that fails, and a B that
	// is away once A wrote it.
	decideRelease error
	releases      [2][]byte
	write, after  error
	request       error // of the next kind 24
}

func (p *pairRecords) Settle(context.Context) error {
	if es := p.Entries(); p.after != nil && len(es) > 0 && es[len(es)-1].Kind == snapshot.ReleaseKind {
		return p.after
	}
	return p.settle
}

func (p *pairRecords) Append(ctx context.Context, creator record.Launch, kind uint16, body []byte) (record.NormalRef, error) {
	if p.request != nil && kind == snapshot.BarrierKind {
		return record.NormalRef{}, p.request
	}
	if p.write != nil && kind == snapshot.ReleaseKind {
		return record.NormalRef{}, p.write
	}
	return p.Log.Append(ctx, creator, kind, body)
}

func (p *pairRecords) Decide(_ context.Context, body []byte) error {
	p.asks++
	if p.decide == nil || p.keepAnyway {
		p.recorded = bytes.Clone(body)
	}
	return p.decide
}

func (p *pairRecords) Decided(record.UUID) []byte { return p.recorded }

func (p *pairRecords) DecideRelease(_ context.Context, body []byte) error {
	p.asks++
	r, err := snapshot.DecodeRelease(body)
	if err == nil && (p.decideRelease == nil || p.keepAnyway) {
		p.releases[r.Mode/snapshot.ModeRetire] = bytes.Clone(body)
	}
	return errors.Join(err, p.decideRelease)
}

func (p *pairRecords) DecidedRelease(_ record.UUID, retire bool) []byte {
	if retire {
		return p.releases[1]
	}
	return p.releases[0]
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
// B, which promised the authority away, records no decision. A writes no terminal
// record at all: neither the hold deadline nor an operator's abort ends the
// set, since B's silence may also hide a recorded decision. The pause still ends.
func TestUnawareSequencerNeverReleases(t *testing.T) {
	for _, reachable := range []bool{true, false} { // the settle before the ask works or not
		w := newWorld(t, 1)
		set := id(0x51)
		w.ackAllButLast(set)
		p := pair(w)
		p.decide = errors.New("B promised")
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
			t.Fatalf("%d RELEASED records without B's decision", n)
		}
		if st, err := w.m.Status(set); err != nil || st.Phase != "HELD" {
			t.Fatalf("status %+v %v", st, err)
		}
		if w.gate.closed {
			t.Fatal("admission stayed closed past hold_ms")
		}
		// Once B decides after all, the set ends as recorded.
		p.decide, p.settle = nil, nil
		if st, err := w.m.Advance(w.ctx); err != nil || st.Phase != "RELEASED" || released(p.Entries()) != 1 {
			t.Fatalf("after B's decision: %+v %v", st, err)
		}
	}
}

// A lost answer: B holds the decision, A asks again and gets it; if A dies
// instead, the next machine ends the set RELEASED with the decided record.
// Without a decision it ends it ABORTED. Either way it asks B first.
func TestDecisionDecidesTheRecovery(t *testing.T) {
	set := id(0x51)
	for _, c := range []struct {
		name     string
		decided  bool
		replaced bool
		phase    string
		reason   string
	}{
		{"decided", true, false, "RELEASED", ""},
		{"decided, replaced", true, true, "RELEASED", ""},
		{"not decided", false, false, "ABORTED", "restart"},
		{"not decided, replaced", false, true, "ABORTED", "transition"},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := newWorld(t, 1)
			w.ackAllButLast(set)
			p := pair(w)
			p.decide, p.keepAnyway = errors.New("lost"), c.decided
			if err := w.lastAck(set); !errors.Is(err, errPartner) || released(p.Entries()) != 0 {
				t.Fatalf("lost answer: %v", err)
			}
			cfg := w.m.cfg
			cfg.Replaced = c.replaced
			n := len(p.Entries())
			if _, err := Open(w.ctx, p, cfg); !errors.Is(err, errPartner) || len(p.Entries()) != n {
				t.Fatalf("ended the set without B: %v", err)
			}
			if !c.decided {
				p.recorded = nil // B did not get that ask either
			}
			p.decide = nil
			m, err := Open(w.ctx, p, cfg)
			if err != nil {
				t.Fatal(err)
			}
			st, err := m.Status(set)
			if err != nil || st.Phase != c.phase || (st.AbortReason != nil) != (c.reason != "") || c.reason != "" && *st.AbortReason != c.reason {
				t.Fatalf("%+v %v", st, err)
			}
			if c.decided {
				es := p.Entries()
				if !bytes.Equal(es[len(es)-1].Body, p.recorded) {
					t.Fatal("RELEASED differs from what B decided")
				}
			}
			if w.gate.closed || snapshotPins(w.pins.Pins()) == 0 {
				t.Fatalf("gate closed %v, %d pins", w.gate.closed, snapshotPins(w.pins.Pins()))
			}
		})
	}
}

// What B decided must fit the set; otherwise nothing is written and the
// machine does not open.
func TestForeignDecisionRefusesTheOpen(t *testing.T) {
	w := newWorld(t, 1)
	set := id(0x51)
	w.ackAllButLast(set)
	p := pair(w)
	p.decide, p.keepAnyway = errors.New("lost"), true
	_ = w.lastAck(set)
	b, err := snapshot.DecodeBarrier(p.recorded)
	if err != nil {
		t.Fatal(err)
	}
	b.Acks = b.Acks[1:]
	p.recorded, _ = snapshot.EncodeBarrier(b)
	n := len(p.Entries())
	if _, err := Open(w.ctx, p, w.m.cfg); err == nil || len(p.Entries()) != n {
		t.Fatalf("opened over a foreign decision: %v", err)
	}
}

// No effect before B holds what led to it: B unreachable in REQUESTED closes
// no gate and takes no cut. Past the phase deadline A only wants to abort the
// set; it ends once B is back.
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
	if _, err := w.m.Advance(w.ctx); !errors.Is(err, errPartner) || p.asks != 0 || len(p.Entries()) != 1 {
		t.Fatalf("past the deadline: %v, %d asks, %d records", err, p.asks, len(p.Entries()))
	}
	p.settle = nil
	if st, err := w.m.Advance(w.ctx); err != nil || st.Phase != "ABORTED" || *st.AbortReason != "gate-timeout" || w.capture.calls != 0 || w.gate.closes != 0 {
		t.Fatalf("B is back: %+v %v", st, err)
	}
}

// An abort while B is away ends nothing yet: no record, no report, no other
// reason and no further hold-ack. But admission reopens, and once B is back
// the set ends ABORTED and nothing else.
func TestAbortWaitsForB(t *testing.T) {
	for name, away := range map[string]func(*pairRecords, error){
		"settle": func(p *pairRecords, err error) { p.settle = err },
		"decide": func(p *pairRecords, err error) { p.decide = err },
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t, 1)
			set := id(0x51)
			w.ackAllButLast(set)
			p := pair(w)
			away(p, errors.New("no session"))
			n := len(p.Entries())
			if _, err := w.m.Abort(w.ctx, set, snapshot.ReasonOperator); refusal(err) != RefuseStepRunning {
				t.Fatalf("abort without B: %v", err)
			}
			if w.gate.closed || snapshotPins(w.pins.Pins()) == 0 {
				t.Fatalf("gate closed %v, %d pins", w.gate.closed, snapshotPins(w.pins.Pins()))
			}
			es := allowlist().Entries
			if _, err := w.m.HoldAck(w.ctx, ack(t, set, es[len(es)-1])); refusal(err) != RefuseStepRunning || len(p.Entries()) != n {
				t.Fatalf("the last hold-ack after the abort: %v", err)
			}
			w.now += 60001 * time.Millisecond // hold_ms gives no other reason
			for range 2 {
				if _, err := w.m.Advance(w.ctx); !errors.Is(err, errPartner) {
					t.Fatalf("advance without B: %v", err)
				}
			}
			if st, err := w.m.Status(set); err != nil || st.Outcome != nil || len(p.Entries()) != n {
				t.Fatalf("reported %+v %v, %d records after %d", st, err, len(p.Entries()), n)
			}
			away(p, nil)
			if st, err := w.m.Advance(w.ctx); err != nil || st.Phase != "ABORTED" || *st.AbortReason != "operator" || released(p.Entries()) != 0 {
				t.Fatalf("B is back: %+v %v", st, err)
			}
			if b, err := snapshot.DecodeBarrier(p.recorded); err != nil || b.Phase != snapshot.PhaseAborted {
				t.Fatalf("B holds %v %v", b.Phase, err)
			}
		})
	}
}

// A's own stream is no longer certain, or full: that is not B's silence, so no end is
// written and admission stays closed until the next install.
func TestUncertainStreamKeepsThePause(t *testing.T) {
	for _, state := range []error{ErrUncertain, ErrRefused} {
		w := newWorld(t, 1)
		set := id(0x51)
		w.ackAllButLast(set)
		p := pair(w)
		p.decide = fmt.Errorf("the stream: %w", state)
		n := len(p.Entries())
		for range 2 {
			if _, err := w.m.Abort(w.ctx, set, snapshot.ReasonOperator); !errors.Is(err, state) || !w.gate.closed || len(p.Entries()) != n {
				t.Fatalf("%v, gate closed %v, %d records after %d", err, w.gate.closed, len(p.Entries()), n)
			}
		}
	}
}

// Every way to abort waits for B in the same way.
func TestEveryAbortWaitsForB(t *testing.T) {
	set := id(0x51)
	last := func(w *world) error {
		es := allowlist().Entries
		_, err := w.m.HoldAck(w.ctx, ack(w.t, set, es[len(es)-1]))
		return err
	}
	for _, c := range []struct {
		name, refusal, reason string
		do                    func(*world) error
	}{
		{"late hold-ack", RefuseStepRunning, "hold-timeout", func(w *world) error {
			w.now += 60001 * time.Millisecond
			return last(w)
		}},
		{"hold-ack after a transition", RefuseStepRunning, "transition", func(w *world) error {
			w.m.cfg.Current = func() error { return errors.New("promoted") }
			return last(w)
		}},
		{"another hold-ack for an entry", RefuseAckRefused, "ack-refused", func(w *world) error {
			e := allowlist().Entries[0]
			e.DatasetGUID = "999"
			_, err := w.m.HoldAck(w.ctx, ack(w.t, set, e))
			return err
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := newWorld(t, 1)
			w.ackAllButLast(set)
			p := pair(w)
			p.decide = errors.New("no session")
			n := len(p.Entries())
			if err := c.do(w); refusal(err) != c.refusal || len(p.Entries()) != n || w.gate.closed {
				t.Fatalf("%v, %d records after %d, gate closed %v", err, len(p.Entries()), n, w.gate.closed)
			}
			p.decide = nil
			if st, err := w.m.Advance(w.ctx); err != nil || st.Phase != "ABORTED" || *st.AbortReason != c.reason {
				t.Fatalf("B is back: %+v %v", st, err)
			}
		})
	}
}

// Once A asked B to end the set RELEASED, a hold-ack changes nothing: the
// same one is answered with the state, another one is refused and neither
// recorded nor taken for a reason to abort.
func TestHoldAckAfterTheAsk(t *testing.T) {
	w := newWorld(t, 1)
	set := id(0x51)
	w.ackAllButLast(set)
	p := pair(w)
	p.decide = errors.New("no session")
	_ = w.lastAck(set)
	if !w.gate.closed {
		t.Fatal("admission opened before hold_ms while B has not answered yet")
	}
	n := len(p.Entries())
	es := allowlist().Entries
	if st, err := w.m.HoldAck(w.ctx, ack(t, set, es[len(es)-1])); err != nil || st.Phase != "HELD" {
		t.Fatalf("a repeat: %+v %v", st, err)
	}
	other := es[0]
	other.DatasetGUID = "999"
	if _, err := w.m.HoldAck(w.ctx, ack(t, set, other)); refusal(err) != RefuseStepRunning || len(p.Entries()) != n {
		t.Fatalf("another one: %v, %d records after %d", err, len(p.Entries()), n)
	}
	p.decide = nil
	if st, err := w.m.Advance(w.ctx); err != nil || st.Phase != "RELEASED" {
		t.Fatalf("B is back: %+v %v", st, err)
	}
}

// B is away before A could ask it: past hold_ms A wants to abort, and the
// pause ends although B cannot confirm that yet.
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
	if _, err := w.m.Advance(w.ctx); !errors.Is(err, errPartner) || w.gate.closed || p.asks != 0 {
		t.Fatalf("past hold_ms: %v, gate closed %v, %d asks", err, w.gate.closed, p.asks)
	}
	p.settle = nil
	if st, err := w.m.Advance(w.ctx); err != nil || st.Phase != "ABORTED" || *st.AbortReason != "hold-timeout" {
		t.Fatalf("B is back: %+v %v", st, err)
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

// discard adds a DISCARD release that names the record at.
func (f *fork) discard(node byte, at record.NormalRef) {
	f.t.Helper()
	raw, err := snapshot.EncodeRelease(snapshot.BackupRelease{Closure: f.body.Closure, Set: f.body.Set, Mode: snapshot.ModeDiscard, Barrier: at, Released: captureResult().Floors, Approval: &record.Hash{1}})
	if err != nil {
		f.t.Fatal(err)
	}
	f.seq[node]++
	ref := record.NormalRef{Stream: stream(node), Sequence: f.seq[node], Creator: launch(node), Kind: snapshot.ReleaseKind, SHA256: record.Hash{node, byte(f.seq[node])}}
	f.out = append(f.out, Entry{Ref: ref, Kind: snapshot.ReleaseKind, Body: raw})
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
		phase string // "" refuses, | separates what the order may choose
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
			f.ack(nodeB, f.add(nodeB, &r, asCut))
		}, "PINNED|HELD"},
		{"one sequencer requests twice", func(f *fork) { f.add(nodeA, nil, asRequest); f.add(nodeA, nil, asRequest) }, "REQUESTED"},
		{"an end outranks the CUT of another request", func(f *fork) {
			r := f.add(nodeA, nil, asRequest)
			f.ack(nodeA, f.add(nodeA, &r, asCut))
			r = f.add(nodeB, nil, asRequest)
			f.add(nodeB, &r, aborted)
		}, "ABORTED"},
		{"two requests that ended differently", func(f *fork) {
			r := f.add(nodeA, nil, asRequest)
			k := f.add(nodeA, &r, asCut)
			f.add(nodeA, &k, releasedWith(f.ack(nodeA, k)))
			r = f.add(nodeB, nil, asRequest)
			f.add(nodeB, &r, aborted)
		}, ""},
		{"a CUT after the end", func(f *fork) {
			r := f.add(nodeA, nil, asRequest)
			e := f.add(nodeA, &r, aborted)
			f.add(nodeA, &e, asCut)
		}, ""},
		{"a backup release of the end", func(f *fork) {
			r := f.add(nodeA, nil, asRequest)
			k := f.add(nodeA, &r, asCut)
			f.discard(nodeA, f.add(nodeA, &k, aborted))
		}, "ABORTED"},
		{"a backup release of the CUT", func(f *fork) {
			r := f.add(nodeA, nil, asRequest)
			k := f.add(nodeA, &r, asCut)
			f.add(nodeA, &k, aborted)
			f.discard(nodeA, k)
		}, ""},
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
					if st, err := m.Status(set); err != nil || !slices.Contains(strings.Split(c.phase, "|"), st.Phase) {
						t.Fatalf("%+v %v", st, err)
					}
				}
			}
		})
	}
}

// Of two REQUESTED records of one set, the one that the decision follows
// counts, in whatever order they come. The other one never left its sequencer.
func TestDecidedRequestCounts(t *testing.T) {
	w := newWorld(t, 1)
	set := id(0x51)
	w.start(set)
	request, err := snapshot.DecodeBarrier(w.log().Entries()[0].Body)
	if err != nil {
		t.Fatal(err)
	}
	f := &fork{t: t, seq: map[byte]uint64{}, body: request}
	for _, root := range []record.NormalRef{f.add(nodeA, nil, func(*snapshot.Barrier) {}), f.add(nodeB, nil, func(*snapshot.Barrier) {})} {
		end := request
		end.Phase, end.Previous, end.Reason = snapshot.PhaseAborted, &root, snapshot.ReasonRestart
		raw, err := snapshot.EncodeBarrier(end)
		if err != nil {
			t.Fatal(err)
		}
		for range 2 {
			slices.Reverse(f.out)
			m := &Machine{sets: map[record.UUID]*setState{}, cfg: w.m.cfg, log: &pairRecords{recorded: raw}}
			if err := m.replay(f.out); err != nil || m.sets[set].first != root {
				t.Fatalf("the set started at %v, not %v: %v", m.sets[set].first, root, err)
			}
		}
	}
}

// blockedRecords is a Records whose B never answers.
type blockedRecords struct{ *Log }

func (blockedRecords) Settle(ctx context.Context) error {
	<-ctx.Done()
	return ctx.Err()
}

// An operator's abort and a stop of the service interrupt a wait for B. The
// abort is refused as not confirmed yet.
func TestServiceEndsAWaitForB(t *testing.T) {
	set := id(0x51)
	w := newServiceWorld(t)
	w.records = func(l *Log) Records { return blockedRecords{l} }
	w.open(nil)
	w.start(set, long)
	w.await(set, "REQUESTED")
	began := time.Now()
	if _, err := w.s.BarrierRelease(t.Context(), set.String(), true); refusal(err) != RefuseStepRunning || w.gate.isClosed() {
		t.Fatalf("abort: %v", err)
	}
	w.s.Close()
	if took := time.Since(began); took > 20*time.Second { // far above every bound here, far below the deadlines
		t.Fatalf("took %v", took)
	}
}

// A stream without room for a whole set refuses the request by name. Nothing
// changes: admission stays open, and the same request is taken once there is room.
func TestRequestWithoutRoom(t *testing.T) {
	w := newWorld(t, 1)
	p, allow := pair(w), encodeAllowlist(t, allowlist())
	req := encodeRequest(t, request(t, id(0x51), allow))
	p.request = fmt.Errorf("the stream: %w", ErrNoSetRoom)
	for range 2 {
		if _, err := w.m.Request(w.ctx, req, allow); refusal(err) != RefuseNoRoom || w.gate.closed || w.m.active != nil || len(w.m.sets) != 0 {
			t.Fatalf("%v, gate closed %v, %d sets", err, w.gate.closed, len(w.m.sets))
		}
	}
	p.request = nil
	if st, err := w.m.Request(w.ctx, req, allow); err != nil || st.Phase != "REQUESTED" {
		t.Fatalf("with room: %+v %v", st, err)
	}
}
