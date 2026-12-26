package closure

import (
	"errors"
	"io"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/simtest"
)

// simView is a committed view of a simtest world: K is A's selected cut,
// and every stream is its verified durable prefix (A's synced ledger frames
// only, never its RAM overlay; each origin's durable source).
func simView(t *testing.T, w *simtest.World) View {
	t.Helper()
	f := w.A.Store.Frontiers()
	if f.Selected == nil {
		t.Fatal("nothing selected")
	}
	v := View{Authority: w.Authority, Cut: *f.Selected}
	v.Streams = append(v.Streams, Stream{Stream: w.Stream(simtest.NodeA), Anchor: 1, Frames: w.A.Ledger.Frames()[:w.A.Ledger.Durable()]})
	for _, n := range []simtest.Node{simtest.NodeC, simtest.NodeD, simtest.NodeE} {
		v.Streams = append(v.Streams, Stream{Stream: w.Stream(n), Anchor: 1, Frames: durable(t, w, n)})
	}
	return v
}

func durable(t *testing.T, w *simtest.World, n simtest.Node) [][]byte {
	cursor, err := w.O[n].Source.Cursor(w.Ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	var out [][]byte
	for {
		raw, _, err := cursor.Next(w.Ctx)
		if errors.Is(err, io.EOF) {
			return out
		}
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, raw)
	}
}

func simMeta() Meta {
	return Meta{Checkpoint: id(0x01), Baseline: artifact("baseline", 0xb0), Catalog: hash(0xc0), Payload: hash(0xd0), Ledgers: hash(0xe0)}
}

func write(data string) simtest.Intent {
	return simtest.Intent{Kind: "write", Name: "f", Offset: 1, Data: []byte(data)}
}

// W1 (C, in R) then W2 (D, outside R) write; K is W2's slot. The captured
// manifest maps both slots to their exact fragments, lists W2's stream, and
// passes the verifier and the byte check. Dropping W2's stream is refused.
func TestCaptureFromSimCommittedView(t *testing.T) {
	w := simtest.New(t, 1)
	w.Submit(simtest.NodeC, "w1", write("XY"))
	w.Run()
	w.Submit(simtest.NodeD, "w2", write("ZW"))
	w.Run()
	v := simView(t, w)
	m, err := Capture(v, simMeta())
	if err != nil {
		t.Fatal(err)
	}
	if len(m.Slots) != 2 || m.Cut != v.Cut || m.Slots[1].Fragment.Stream != w.Stream(simtest.NodeD) || m.Slots[0].Fragment.Stream != w.Stream(simtest.NodeC) {
		t.Fatalf("slot mapping %+v", m.Slots)
	}
	in := Inputs{Authority: w.Authority, Required: []record.OriginStream{w.Stream(simtest.NodeD), w.Stream(simtest.NodeE)}}
	if err := Verify(m, in); err != nil {
		t.Fatal(err)
	}
	frames, err := v.Frames()
	if err != nil {
		t.Fatal(err)
	}
	if err := VerifyFrames(m, frames, nil); err != nil {
		t.Fatal(err)
	}
	raw, err := record.EncodeClosureCheckpoint(m)
	if err != nil {
		t.Fatal(err)
	}
	d, _ := record.ClosureCheckpointDigest(m)
	if _, err := VerifyObject(raw, d, in); err != nil {
		t.Fatal(err)
	}

	// A chain's anchor below the view's is taken, one above it or none is not.
	stream := w.Stream(simtest.NodeC)
	for i := range v.Streams {
		if v.Streams[i].Stream == stream {
			for first, ok := range map[uint64]bool{0: false, v.Streams[i].Anchor: true, v.Streams[i].Anchor + 1: false} {
				meta := simMeta()
				meta.Anchors = map[record.OriginStream]uint64{stream: first}
				if _, err := Capture(v, meta); (err == nil) != ok {
					t.Fatalf("anchor %d: %v", first, err)
				}
			}
		}
	}

	// The W2 case: the same manifest without W2's stream is refused.
	cut := m
	cut.Sources = nil
	for _, s := range m.Sources {
		if s.Stream != w.Stream(simtest.NodeD) {
			cut.Sources = append(cut.Sources, s)
		}
	}
	requireRule(t, Verify(cut, Inputs{Authority: w.Authority}), RuleCoverage)

	// A capture without W2's durable source cannot map K at all.
	partial := v
	partial.Streams = []Stream{v.Streams[0], v.Streams[1], v.Streams[3]}
	if _, err := Capture(partial, simMeta()); err == nil {
		t.Fatal("captured K without W2's fragment")
	}

	// A swapped fragment fails the byte check.
	swapped := m
	swapped.Slots = append([]record.SlotMapping(nil), m.Slots...)
	swapped.Slots[1].Grant = m.Slots[0].Grant
	requireRule(t, VerifyFrames(swapped, frames, nil), RuleFrames)
}

// A's committed RAM overlay is capture input, never durable coverage: with
// A's disk stalled, K's certificate is not in A's durable prefix and the
// capture fails closed.
func TestCaptureRefusesRAMOnlyCut(t *testing.T) {
	w := simtest.New(t, 1)
	w.Submit(simtest.NodeC, "w1", write("XY"))
	w.Run()
	w.A.Ledger.Blocked = true
	w.Submit(simtest.NodeD, "w2", write("ZW"))
	w.Run()
	if w.A.Ledger.Durable() == w.A.Ledger.Installed() {
		t.Fatal("A's disk did not stall")
	}
	if _, err := Capture(simView(t, w), simMeta()); err == nil {
		t.Fatal("captured a K that exists only in A's RAM")
	}
}

// An issued grant above K is unresolved, with a pending observation and a
// dependency node.
func TestCaptureRecordsUnresolvedGrant(t *testing.T) {
	w := simtest.New(t, 1)
	w.Submit(simtest.NodeC, "w1", write("XY"))
	w.Run()
	k := *w.A.Store.Frontiers().Selected
	w.Bus.Fault(func(m *simtest.Message) simtest.Action {
		if m.To == simtest.NodeD {
			return simtest.Hold
		}
		return simtest.Deliver
	})
	w.Submit(simtest.NodeD, "w2", write("ZW"))
	w.Run()
	v := simView(t, w)
	v.Cut = k
	m, err := Capture(v, simMeta())
	if err != nil {
		t.Fatal(err)
	}
	if m.IssuedThrough != k.Slot.Serial+1 || len(m.Unresolved) != 1 || len(m.Results) != 1 || m.Results[0].State != 1 || len(m.Graph) != 1 {
		t.Fatalf("issued %d unresolved %v results %v", m.IssuedThrough, m.Unresolved, m.Results)
	}
	frames, err := v.Frames()
	if err != nil {
		t.Fatal(err)
	}
	if err := VerifyFrames(m, frames, nil); err != nil {
		t.Fatal(err)
	}
}

// fork re-encodes the frame at ref after mutate (a new sequence or creator
// gives a distinct ref with otherwise valid bytes) and adds it to frames.
func fork(t *testing.T, frames map[record.NormalRef][]byte, ref record.NormalRef, mutate func(*record.NormalRecord)) record.NormalRef {
	t.Helper()
	r, err := record.DecodeNormal(frames[ref])
	if err != nil {
		t.Fatal(err)
	}
	r.Sequence += 1000
	r.Observed.Seconds++
	mutate(&r)
	raw, err := record.EncodeNormal(r)
	if err != nil {
		t.Fatal(err)
	}
	out, err := record.NormalReference(raw)
	if err != nil {
		t.Fatal(err)
	}
	frames[out] = raw
	return out
}

func capturedTwoSlots(t *testing.T) (*simtest.World, record.ClosureCheckpoint, map[record.NormalRef][]byte) {
	w := simtest.New(t, 1)
	w.Submit(simtest.NodeC, "w1", write("XY"))
	w.Run()
	w.Submit(simtest.NodeD, "w2", write("ZW"))
	w.Run()
	v := simView(t, w)
	m, err := Capture(v, simMeta())
	if err != nil {
		t.Fatal(err)
	}
	frames, err := v.Frames()
	if err != nil {
		t.Fatal(err)
	}
	return w, m, frames
}

func TestVerifyFramesBindsSlotsToSequencerChain(t *testing.T) {
	w, m, frames := capturedTwoSlots(t)
	if m.Slots[0].Result == nil || m.Slots[1].Result == nil {
		t.Fatal("captured slots lack their results")
	}
	clone := func() record.ClosureCheckpoint {
		c := m
		c.Slots = append([]record.SlotMapping(nil), m.Slots...)
		return c
	}

	// Choices swapped between slots.
	c := clone()
	c.Slots[0].Choice, c.Slots[1].Choice = m.Slots[1].Choice, m.Slots[0].Choice
	c.Slots[0].Fragment, c.Slots[1].Fragment = m.Slots[1].Fragment, m.Slots[0].Fragment
	requireRule(t, VerifyFrames(c, frames, nil), RuleFrames)

	// The same selection payload cannot even be encoded in W1's stream by
	// W1: the record context binds a selection's creator to its sequencer,
	// so decoded selection bytes are always the sequencer's.
	r, err := record.DecodeNormal(frames[m.Slots[0].Selection])
	if err != nil {
		t.Fatal(err)
	}
	r.Stream, r.Creator, r.Sequence = w.Stream(simtest.NodeC), w.Launch(simtest.NodeC), 500
	if _, err := record.EncodeNormal(r); err == nil {
		t.Fatal("a selection written by an origin encoded")
	}

	// A forked slot-1 selection with the right serial: slot 2's selection
	// does not chain to it.
	c = clone()
	c.Slots[0].Selection = fork(t, frames, m.Slots[0].Selection, func(*record.NormalRecord) {})
	c.Slots[0].Result = nil
	requireRule(t, VerifyFrames(c, frames, nil), RuleFrames)
}

func TestVerifyFramesUnresolvedSerials(t *testing.T) {
	w := simtest.New(t, 1)
	w.Submit(simtest.NodeC, "w1", write("XY"))
	w.Run()
	k := *w.A.Store.Frontiers().Selected
	w.Bus.Fault(func(m *simtest.Message) simtest.Action {
		if m.To == simtest.NodeD {
			return simtest.Hold
		}
		return simtest.Deliver
	})
	w.Submit(simtest.NodeD, "w2", write("ZW"))
	w.Run()
	v := simView(t, w)
	v.Cut = k
	m, err := Capture(v, simMeta())
	if err != nil {
		t.Fatal(err)
	}
	frames, err := v.Frames()
	if err != nil {
		t.Fatal(err)
	}
	below := m
	below.IssuedThrough = k.Slot.Serial
	requireRule(t, VerifyFrames(below, frames, nil), RuleFrames)
	atK := m
	atK.Cut.Slot.Serial++
	atK.Slots = nil
	requireRule(t, VerifyFrames(atK, frames, nil), RuleFrames)

	// Two distinct grants with the same serial, another serial missing.
	dup := m
	dup.IssuedThrough++
	dup.Unresolved = []record.NormalRef{m.Unresolved[0], fork(t, frames, m.Unresolved[0], func(*record.NormalRecord) {})}
	requireRule(t, VerifyFrames(dup, frames, nil), RuleFrames)
}
