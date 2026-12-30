package sequencer_test

import (
	"errors"
	"fmt"
	"math/rand/v2"
	"reflect"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/checkpoint/closure"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/replication/sequencer"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Slice 5e of r15: a recovery that starts at a proven checkpoint reads the same history as
// one that replays everything, with nothing left of what lies below.

var startImages = []record.MixedImage{{Volume: volume, SHA256: record.Hash{1}}, {Volume: second, SHA256: record.Hash{2}}}

// startable makes the checkpoint of an end one that a recovery can start at, and proves it
// over in, which may begin at a start itself.
func (w *crashWorld) startable(e linkEnd, in origintxn.RecoverInput, r *origintxn.Recovered) (*origintxn.Start, error) {
	w.t.Helper()
	cut := e.checkpoint.Manifest.Cut
	facts, err := r.StartFacts(cut, startImages)
	if err != nil {
		return nil, err
	}
	c, err := closure.CaptureMixed(w.view(in.Predecessors[e.at], cut), mixedMeta(), facts)
	if err != nil {
		w.t.Fatal(err)
	}
	raw, err := record.EncodeMixedClosureCheckpoint(c)
	if err != nil {
		w.t.Fatal(err)
	}
	if c, err = record.DecodeMixedClosureCheckpoint(raw); err != nil {
		w.t.Fatal(err)
	}
	in.Checkpoint = &c
	if _, err := origintxn.Recover(in); err != nil {
		w.t.Fatalf("the proof of a start at authority %d: %v", e.at, err)
	}
	d, err := record.MixedClosureCheckpointDigest(c)
	if err != nil {
		w.t.Fatal(err)
	}
	return &origintxn.Start{Checkpoint: c, Digest: d}, nil
}

// sameMixed compares two facts as they are written: an empty list and none are the same.
func sameMixed(m record.ClosureCheckpoint, a, b record.MixedChain) bool {
	x, errX := record.MixedClosureCheckpointDigest(record.MixedClosureCheckpoint{Manifest: m, Mixed: a})
	y, errY := record.MixedClosureCheckpointDigest(record.MixedClosureCheckpoint{Manifest: m, Mixed: b})
	return errX == nil && errY == nil && x == y
}

// startedAt is in with the start of predecessor at, and with nothing of the authorities up
// to there: no frame, no copy and no disk.
func (w *crashWorld) startedAt(in origintxn.RecoverInput, at int, s *origintxn.Start) origintxn.RecoverInput {
	w.t.Helper()
	in.Start, in.Baseline = s, record.Hash{0xee} // it is below, and nobody needs it
	var gone []record.Hash
	for _, a := range in.Predecessors[:at+1] {
		h, err := record.NormalAuthorityHash(a)
		if err != nil {
			w.t.Fatal(err)
		}
		gone = append(gone, h)
	}
	first := in.Predecessors[at].Volumes[0].Epoch + 1
	in.Journals = slices.Clone(in.Journals)
	for i, j := range in.Journals {
		in.Journals[i].Frames = slices.DeleteFunc(slices.Clone(j.Frames), func(raw []byte) bool {
			ref, err := record.NormalReference(raw)
			return err != nil || ref.Stream.Epoch < first
		})
	}
	in.Equivalents = slices.DeleteFunc(slices.Clone(in.Equivalents), func(x origintxn.Equivalent) bool { return slices.Contains(gone, x.Authority) })
	in.Witnesses = slices.DeleteFunc(slices.Clone(in.Witnesses), func(x origintxn.Witness) bool { return slices.Contains(gone, x.Authority) })
	return in
}

// answers are the finished requests, as a client can ask for them. Those that the start
// has retired are left out: a client cannot ask for them any more.
func answers(r *origintxn.Recovered, s *origintxn.Start) map[record.RequestID]origintxn.RecoveredTransaction {
	out := map[record.RequestID]origintxn.RecoveredTransaction{}
	for _, t := range r.Transactions() {
		id := t.ID.Request
		if t.Outcome == nil || slices.ContainsFunc(s.Checkpoint.Mixed.Sessions, func(x record.MixedSession) bool {
			return x.Nonce == id.Session.Nonce && (x.Closed != nil || len(x.Floors) > 0 && id.Number <= x.Floors[len(x.Floors)-1].Floor)
		}) {
			continue
		}
		out[id] = origintxn.RecoveredTransaction{ID: t.ID, Original: t.Original, Creds: t.Creds, Operation: t.Operation, Origin: t.Origin, Outcome: t.Outcome, Result: t.Result}
	}
	return out
}

// sameHistory compares a recovery that began at a start with the full replay.
func sameHistory(t *testing.T, name string, s *origintxn.Start, got, full *origintxn.Recovered) {
	t.Helper()
	for what, pair := range map[string][2]any{
		"baseline": {got.Baseline(), full.Baseline()}, "generation": {got.Generation(), full.Generation()},
		"sessions": {got.Sessions(), full.Sessions()}, "affinity": {got.Affine(), full.Affine()},
		"operations": {got.Operations(), full.Operations()}, "answers": {answers(got, s), answers(full, s)},
	} {
		if !reflect.DeepEqual(pair[0], pair[1]) {
			t.Fatalf("%s: another %s than the full replay:\n%v\n%v", name, what, pair[0], pair[1])
		}
	}
	effects := func(r *origintxn.Recovered) (out []string) {
		for _, e := range r.Effects() {
			switch {
			case e.Transaction != nil:
				out = append(out, fmt.Sprint(e.Transaction.ID, e.Transaction.Result, e.Transaction.Plan.Intent))
			case e.Own != nil:
				out = append(out, fmt.Sprint(e.Own.Operation, e.Own.Serial, e.Own.Authority))
			default:
				out = append(out, fmt.Sprint(e.Other.Operation, e.Other.Serial, e.Other.Authority))
			}
		}
		return out
	}
	a, b := effects(got), effects(full)
	if len(a) > len(b) || !slices.Equal(a, b[len(b)-len(a):]) {
		t.Fatalf("%s: effects %v, the full replay has %v", name, a, b)
	}
}

type startEnd struct {
	linkEnd
	start *origintxn.Start
}

// Chains of authorities that die at any point. From each end that has a start every later
// recovery begins, without anything of what lies below; the checkpoints that such a
// recovery makes are, byte for byte, those of the full replay.
func TestAStartReadsTheHistoryOfTheFullReplay(t *testing.T) {
	began, refused, chained, retired := 0, 0, 0, 0
	for i := 0; i < 14; i += shortStride(1) {
		seed := uint64(i)                    //nolint:gosec // small
		r := rand.New(rand.NewPCG(seed, 23)) //nolint:gosec // a seeded history
		w := newCrashWorld(t, simulated(t, seed, vfs.Lose))
		w.ownWrites, w.others = true, true
		w.settle()
		w.setup(w.nodes[inO1])
		w.settle()
		var ends []startEnd
		for link := range 4 {
			if r.IntN(5) > 0 {
				w.write(w.nodes[inO2])
				w.settle()
				w.rename(w.nodes[inO1], uint64(2*link+1))
				w.settle()
				if open := w.seq.Session(w.session); open.Open && open.Settled && r.IntN(3) == 0 && w.done(uint64(2*link+1)) {
					o := w.nodes[inO1]
					if err := w.seq.RetireSession(o.launch, w.op(o), w.session, uint64(2*link+1)); err != nil {
						t.Fatal(err)
					}
				}
				w.rename(w.nodes[inO1], uint64(2*link+2))
				if r.IntN(3) == 0 {
					w.settle()
				}
				for range r.IntN(90) {
					w.move()
				}
			}
			w.fresh = func(_ *sequencer.Machine, in origintxn.RecoverInput, full *origintxn.Recovered) error {
				last, ok := w.capturedEnd(in, full)
				var next *origintxn.Start
				if ok {
					var err error
					if next, err = w.startable(last, in, full); err != nil {
						if !errors.Is(err, origintxn.ErrUnsupported) || len(last.checkpoint.Mixed.Open) == 0 {
							t.Fatalf("seed %d: no start at authority %d: %v", seed, last.at, err)
						}
						refused++
					}
				}
				for _, e := range ends {
					name := fmt.Sprintf("seed %d, start at %d of %d", seed, e.at, len(in.Predecessors))
					bare := w.startedAt(in, e.at, e.start)
					got, err := origintxn.Recover(bare)
					if err != nil {
						t.Fatalf("%s: %v", name, err)
					}
					sameHistory(t, name, e.start, got, full)
					began++
					if slices.ContainsFunc(e.start.Checkpoint.Mixed.Sessions, func(x record.MixedSession) bool { return len(x.Floors) > 0 }) {
						retired++
					}
					whole := in // what lies below may be there still, and is not read
					whole.Start = e.start
					if got, err = origintxn.Recover(whole); err != nil {
						t.Fatalf("%s, with all below: %v", name, err)
					}
					sameHistory(t, name, e.start, got, full)
					if next != nil {
						again, err := w.startable(last, bare, got)
						if err != nil || again.Digest != next.Digest {
							t.Fatalf("%s: the next checkpoint is not that of the full replay: %v", name, err)
						}
						m := last.checkpoint.Manifest // and that of its authority while it ran, read from the same start
						ran, err := origintxn.RecoverPrefix(runningEvidence(t, bare, last.at), origintxn.Prefix{Cut: m.Cut, Sources: m.Sources})
						if err != nil {
							t.Fatalf("%s: the prefix: %v", name, err)
						}
						if facts, err := ran.StartFacts(m.Cut, startImages); err != nil || !sameMixed(m, facts, again.Checkpoint.Mixed) {
							t.Fatalf("%s: the prefix has another history (%v)", name, err)
						}
						chained++
					}
				}
				if next != nil {
					ends = append(ends, startEnd{last, next})
				}
				return nil
			}
			w.crash(w.node(w.authority.Sequencer))
			if err := w.takeover([]int{inC, inA}[link%2], inB); err != nil {
				t.Fatalf("seed %d: %v", seed, err)
			}
			if r.IntN(3) > 0 {
				w.settle()
			}
		}
	}
	t.Logf("%d recoveries from a start, %d of them over retired requests, %d checkpoints behind one, %d ends refused for an open transaction", began, retired, chained, refused)
	// With -short a third of the histories has to show the starts and the chain only.
	if began == 0 || chained == 0 || !testing.Short() && (retired == 0 || refused == 0) {
		t.Fatal("the histories do not show what the test is for")
	}
}

// What is not the start that was proven, or does not fit the history behind it, is refused.
func TestRefusedStarts(t *testing.T) {
	w := newCrashWorld(t, simulated(t, 5, vfs.Lose))
	w.ownWrites, w.others = true, true
	w.settle()
	w.setup(w.nodes[inO1])
	w.settle()
	var start *origintxn.Start
	var old linkEnd
	round := 0
	w.fresh = func(_ *sequencer.Machine, in origintxn.RecoverInput, full *origintxn.Recovered) error {
		round++
		end, ok := w.capturedEnd(in, full)
		if !ok {
			t.Fatal("no place for a checkpoint")
		}
		if round == 1 {
			var err error
			old = end
			if start, err = w.startable(end, in, full); err != nil {
				t.Fatal(err)
			}
			return nil
		}
		good := w.startedAt(in, 0, start)
		got, err := origintxn.Recover(good)
		if err != nil {
			t.Fatal(err)
		}
		if got.CheckpointFacts(end.checkpoint.Manifest.Cut).Version != 0 {
			t.Error("a history behind a start has facts of a checkpoint without one")
		}
		changed := func(edit func(*record.MixedClosureCheckpoint)) *origintxn.Start {
			raw, err := record.EncodeMixedClosureCheckpoint(start.Checkpoint)
			if err != nil {
				t.Fatal(err)
			}
			c, err := record.DecodeMixedClosureCheckpoint(raw)
			if err != nil {
				t.Fatal(err)
			}
			edit(&c)
			d, err := record.MixedClosureCheckpointDigest(c)
			if err != nil {
				t.Fatal(err)
			}
			return &origintxn.Start{Checkpoint: c, Digest: d}
		}
		for name, c := range map[string]struct {
			want error
			edit func(*origintxn.RecoverInput)
		}{
			"another digest": {origintxn.ErrContradiction, func(in *origintxn.RecoverInput) {
				in.Start = &origintxn.Start{Checkpoint: start.Checkpoint, Digest: record.Hash{1}}
			}},
			"changed bytes": {origintxn.ErrContradiction, func(in *origintxn.RecoverInput) {
				in.Start = &origintxn.Start{Checkpoint: changed(func(c *record.MixedClosureCheckpoint) { c.Mixed.Start.Generation++ }).Checkpoint, Digest: start.Digest}
			}},
			"a checkpoint of version 1": {origintxn.ErrUnsupported, func(in *origintxn.RecoverInput) {
				in.Start = changed(func(c *record.MixedClosureCheckpoint) { *c = old.checkpoint })
			}},
			"another history": {origintxn.ErrContradiction, func(in *origintxn.RecoverInput) {
				in.Start = changed(func(c *record.MixedClosureCheckpoint) { c.Mixed.History[0] ^= 1 })
			}},
			"another authority alive": {origintxn.ErrContradiction, func(in *origintxn.RecoverInput) {
				in.Start = changed(func(c *record.MixedClosureCheckpoint) { c.Mixed.Start.Alive[0].Authority[0] ^= 1 })
			}},
			"evidence of another request": {origintxn.ErrContradiction, func(in *origintxn.RecoverInput) {
				in.Start = changed(func(c *record.MixedClosureCheckpoint) {
					e := c.Mixed.Start.Evidence
					e[0], e[1] = e[1], e[0]
				})
			}},
			"no authority of the start": {origintxn.ErrContradiction, func(in *origintxn.RecoverInput) { in.Predecessors = in.Predecessors[1:] }},
			"a checkpoint at the start": {origintxn.ErrUnsupported, func(in *origintxn.RecoverInput) { in.Checkpoint = &start.Checkpoint }},
			"a checkpoint without a start": {origintxn.ErrUnsupported, func(in *origintxn.RecoverInput) {
				in.Checkpoint = &end.checkpoint
			}},
		} {
			in := good
			c.edit(&in)
			if _, err := origintxn.Recover(in); !errors.Is(err, c.want) {
				t.Errorf("%s: %v", name, err)
			}
		}
		return nil
	}
	w.rename(w.nodes[inO1], 1)
	w.settle()
	w.rename(w.nodes[inO2], 2)
	w.settle()
	for i := range 2 {
		w.crash(w.node(w.authority.Sequencer))
		if err := w.takeover([]int{inC, inA}[i], inB); err != nil {
			t.Fatal(err)
		}
		w.settle()
		w.rename(w.nodes[inO1], uint64(3+i))
		w.settle()
	}
	if round != 2 {
		t.Fatalf("%d recoveries", round)
	}
}
