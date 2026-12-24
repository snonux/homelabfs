package delivery

import (
	"math/rand/v2"
	"reflect"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

func runOf(t testing.TB, frames []Frame) *Run {
	t.Helper()
	r := newRun(frames[0].Ref.Stream, frames[0].Ref.Sequence)
	for _, f := range frames {
		if err := r.add(f.Ref, f.Bytes); err != nil {
			t.Fatal(err)
		}
	}
	return r
}

// randomEvidence is an input, the frames of up to four streams of it that have no
// gap, and which of them come as runs.
func randomEvidence(rng *rand.Rand) (Input, [][]Frame) {
	in := Input{Volume: volV, Replicas: []record.Launch{lifeR1, lifeR2, lifeR3}}
	var held [][]Frame
	kinds := []uint16{record.NormalFrontierKind, record.NormalFrontierKind, record.NormalOpen, record.NormalFragmentKind}
	if rng.IntN(8) == 0 {
		kinds = append(kinds, 60000) // no defined kind
	}
	for _, creators := range [][]record.Launch{{lifeO}, {lifeA, {Node: nodeA, Incarnation: uid(0x71)}}, {lifeR1}, {lifeR2, oldR2}} {
		s := stream(creators[0].Node)
		first, n := uint64(1+rng.IntN(2)*rng.IntN(9)), uint64(rng.IntN(12))
		var frames []Frame
		for seq := first; seq < first+n; seq++ {
			f := frame(s, seq, creators[rng.IntN(len(creators))], kinds[rng.IntN(len(kinds))])
			f.Bytes = 1 + rng.Int64N(500)
			frames = append(frames, f)
		}
		if n > 0 {
			held = append(held, frames)
		}
		if first > 1 && rng.IntN(5) > 0 {
			in.Bases = append(in.Bases, Base{Holder: lifeO, Stream: s, First: first + uint64(rng.IntN(2)), LastHash: ref(s, first-1, creators[0], record.NormalOpen).SHA256})
		}
		if n > 0 && rng.IntN(8) == 0 { // the same or another frame from elsewhere
			f := frames[rng.IntN(len(frames))]
			f.Ref.SHA256[9] = byte(rng.IntN(2))
			in.Frames = append(in.Frames, f)
		}
		if rng.IntN(8) == 0 {
			in.Frames = append(in.Frames, frame(s, first+n+uint64(rng.IntN(3)), creators[0], record.NormalOpen))
		}
	}
	randomCheckpoints(rng, &in, held)
	for _, frames := range held { // some have used up their checkpoint budget
		if rng.IntN(2) == 0 {
			in.Instances = append(in.Instances, Instance{Stream: frames[0].Ref.Stream, First: uint64(1 + rng.IntN(9)), Frames: 8 + rng.IntN(24)})
		}
	}
	return in, held
}

// randomCheckpoints adds right and wrong checkpoints and reports of the replicas.
func randomCheckpoints(rng *rand.Rand, in *Input, held [][]Frame) {
	for _, r := range in.Replicas {
		for _, frames := range held {
			if s := frames[0].Ref.Stream; s.Origin != r.Node && rng.IntN(4) > 0 {
				last := frames[rng.IntN(len(frames))].Ref
				if rng.IntN(6) == 0 {
					last.SHA256[9] ^= 1
				}
				if rng.IntN(6) == 0 {
					last = ref(s, uint64(1+rng.IntN(20)), lifeO, record.NormalOpen)
				}
				c := checkpoint(r, uint64(1+rng.IntN(14)), s, last.Sequence, last)
				in.Checkpoints = append(in.Checkpoints, c)
				if rng.IntN(3) > 0 {
					in.Frames = append(in.Frames, Frame{Ref: c.Frame, Bytes: 100})
				}
				in.Reports = append(in.Reports, Report{Replica: r, Stream: s, Received: last.Sequence, HoleAt: uint64(rng.IntN(2) * rng.IntN(14))})
			}
		}
	}
}

// Deriving from runs gives exactly what deriving from their frames gives: also with
// bases, gaps before a run, unknown kinds, and other frames of the same stream.
func TestRunDerivesAsItsFrames(t *testing.T) {
	kept, states := 0, map[State]int{}
	for seed := range uint64(4000) {
		rng := rand.New(rand.NewPCG(seed, 1))
		single, held := randomEvidence(rng)
		runs := single
		single.Frames = slices.Clone(single.Frames)
		for _, frames := range held {
			single.Frames = append(single.Frames, frames...)
			if rng.IntN(4) == 0 {
				runs.Frames = append(slices.Clip(runs.Frames), frames...)
				continue
			}
			runs.Runs = append(runs.Runs, runOf(t, frames))
		}
		split := runs
		kept += len(splitRuns(&split))
		want, got := Derive(single), Derive(runs)
		if !reflect.DeepEqual(want, got) {
			t.Fatalf("seed %d:\nframes %+v\nruns   %+v", seed, want, got)
		}
		for _, l := range got.Lag {
			states[l.State]++
		}
	}
	if kept < 4000 {
		t.Fatalf("only %d runs were used as they are", kept)
	}
	for _, s := range []State{StateUnknown, StateBehind, StateCurrent, StateHole, StateConflict} {
		if states[s] < 20 {
			t.Errorf("state %d only %d times: %v", s, states[s], states)
		}
	}
}

// Deriving from a long run costs no more than from a short one (review of sc5, F1).
func TestDeriveCostIgnoresTheLength(t *testing.T) {
	cost := func(n uint64) float64 {
		frames := []Frame{frame(sO, 1, lifeO, record.NormalOpen)}
		for seq := uint64(2); seq <= n; seq++ {
			frames = append(frames, frame(sO, seq, lifeO, record.NormalFrontierKind))
		}
		in := Input{Volume: volV, Replicas: []record.Launch{lifeR1, lifeR2}, Runs: []*Run{runOf(t, frames)}}
		return testing.AllocsPerRun(5, func() { Derive(in) })
	}
	if short, long := cost(10), cost(20000); long > short {
		t.Fatalf("%v allocations for 10 frames, %v for 20000", short, long)
	}
}

func TestRunRefusesAGap(t *testing.T) {
	r := runOf(t, framesO[:2])
	if r.add(framesO[3].Ref, 1) == nil || r.add(framesA[2].Ref, 1) == nil || r.add(framesO[2].Ref, 1) != nil {
		t.Fatal("a run took a frame that does not follow")
	}
}

// The frames of the held streams go to a pass as runs and to Maintain one by one, and
// a reported checkpoint that is a held frame is not counted twice.
func TestSenderHandsOverItsFramesOnce(t *testing.T) {
	foreign, own := fullStream(nodeO), fullStream(nodeR1)
	held := prefix(foreign, lifeO, record.NormalOpen, record.NormalFragmentKind, record.NormalFrontierKind)
	report, ref := checkpointBytes(t, own, lifeR1, held[1].Ref)
	s := &Sender{cfg: SenderConfig{Self: lifeR1, Volume: volV, Replicas: []record.Launch{lifeR1, lifeR2}},
		held: []*heldState{{Held: Held{Stream: foreign}, base: 1, run: runOf(t, held)}, {Held: Held{Stream: own}, base: 1,
			run: runOf(t, []Frame{frame(own, 1, lifeR1, record.NormalOpen), {Ref: ref, Bytes: int64(len(report))}})}},
		checkpoints: map[pairKey][]byte{{lifeR1, foreign}: report}}

	in := s.input()
	if len(in.Runs) != 2 || len(in.Frames) != 0 || len(in.Checkpoints) != 1 {
		t.Fatalf("%d runs, %d frames, %d checkpoints", len(in.Runs), len(in.Frames), len(in.Checkpoints))
	}
	d := Derive(in)
	if len(d.Duplicates)+len(d.Rejected) != 0 || lagFor(t, d, lifeR1, foreign).State != StateCurrent {
		t.Fatalf("derived %+v", d)
	}
	single := s.singleFrames()
	if len(single.Runs) != 0 || len(single.Frames) != len(held)+2 || !reflect.DeepEqual(Derive(single), d) {
		t.Fatalf("frame by frame: %+v", single)
	}
}

func fullStream(origin record.UUID) record.OriginStream {
	s := stream(origin)
	s.Cluster, s.Generation, s.Configuration = uid(1), uid(2), uid(3)
	return s
}

// checkpointBytes is holder's checkpoint through last, frame 2 of its stream own.
func checkpointBytes(t *testing.T, own record.OriginStream, holder record.Launch, last record.NormalRef) ([]byte, record.NormalRef) {
	t.Helper()
	b, err := record.EncodeNormal(record.NormalRecord{Stream: own, Sequence: 2, Operation: uid(7), Creator: holder,
		Payload: record.NormalFrontier{Stream: last.Stream, Received: last.Sequence, Durable: last.Sequence,
			Sources: []record.SourceCoverage{{Stream: last.Stream, Holder: holder, Through: last.Sequence, Last: last}}}})
	if err != nil {
		t.Fatal(err)
	}
	ref, err := record.NormalReference(b)
	if err != nil {
		t.Fatal(err)
	}
	return b, ref
}
