package delivery

import (
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// Run is the frames of one stream without a gap, from first on, in the form that
// Derive needs: the sender derives twice in every pass, and a node that only
// listens still gathers 150,000 checkpoints in its own stream (review of sc5, F1).
// Adding a frame takes constant time, and so does every question that Derive asks,
// so a pass costs the same however long the stream is.
//
// Deriving from a Run gives what deriving from its frames one by one gives
// (TestRunDerivesAsItsFrames).
type Run struct {
	stream   record.OriginStream
	first    uint64
	frames   []runFrame
	ends     []int64 // the bytes of the frames up to and with each one
	creators []record.Launch
	owed     uint64 // the last sequence that is not a receiver checkpoint (D7)
	// odd: a frame that Derive would reject is among them. Then it looks at each.
	odd bool
}

// runFrame is a reference without what the run and the position say.
type runFrame struct {
	sha256  record.Hash
	creator uint32
	kind    uint16
}

func newRun(stream record.OriginStream, first uint64) *Run {
	return &Run{stream: stream, first: first}
}

// add appends the next frame.
func (r *Run) add(ref record.NormalRef, size int64) error {
	if ref.Stream != r.stream || ref.Sequence != r.first+uint64(len(r.frames)) {
		return fmt.Errorf("delivery: frame %d does not follow the held frames", ref.Sequence)
	}
	creator := slices.Index(r.creators, ref.Creator)
	if creator < 0 {
		creator, r.creators = len(r.creators), append(r.creators, ref.Creator)
	}
	r.odd = r.odd || frameProblem(r.stream.Volume, ref) != ""
	if ref.Kind != record.NormalFrontierKind {
		r.owed = ref.Sequence
	}
	r.frames = append(r.frames, runFrame{ref.SHA256, uint32(creator), ref.Kind})
	r.ends = append(r.ends, r.bytesThrough(len(r.ends))+size)
	return nil
}

func (r *Run) bytesThrough(n int) int64 {
	if n == 0 {
		return 0
	}
	return r.ends[n-1]
}

// at returns the frame at seq.
func (r *Run) at(seq uint64) (Frame, bool) {
	if seq < r.first || seq-r.first >= uint64(len(r.frames)) {
		return Frame{}, false
	}
	i := int(seq - r.first)
	f := r.frames[i]
	return Frame{Ref: record.NormalRef{Stream: r.stream, Sequence: seq, Creator: r.creators[f.creator], Kind: f.kind, SHA256: f.sha256},
		Bytes: r.ends[i] - r.bytesThrough(i)}, true
}

// has reports whether ref is one of the frames.
func (r *Run) has(ref record.NormalRef) bool {
	f, ok := r.at(ref.Sequence)
	return ok && f.Ref == ref
}

// bytes adds up the frames from from to through that there are.
func (r *Run) bytes(from, through uint64) int64 {
	end := r.first + uint64(len(r.frames)) // behind the last one
	from, through = max(from, r.first), min(through+1, end)
	if from >= through {
		return 0
	}
	return r.bytesThrough(int(through-r.first)) - r.bytesThrough(int(from-r.first))
}

// appendTo appends the frames one by one.
func (r *Run) appendTo(out []Frame) []Frame {
	out = slices.Grow(out, len(r.frames))
	for i := range r.frames {
		f, _ := r.at(r.first + uint64(i))
		out = append(out, f)
	}
	return out
}

// splitRuns returns the runs of in that Derive can use as they are, by stream. The
// frames of every other one are added to in's: when frames of its stream come from
// elsewhere too, each position must be compared.
func splitRuns(in *Input) map[record.OriginStream]*Run {
	if len(in.Runs) == 0 {
		return nil
	}
	alone := map[record.OriginStream]int{}
	for _, r := range in.Runs {
		alone[r.stream]++
	}
	for _, f := range in.Frames {
		if alone[f.Ref.Stream] > 0 {
			alone[f.Ref.Stream]++
		}
	}
	out, frames := map[record.OriginStream]*Run{}, slices.Clip(in.Frames)
	for _, r := range in.Runs {
		switch {
		case len(r.frames) == 0:
		case r.odd || r.stream.Volume != in.Volume || alone[r.stream] > 1:
			frames = r.appendTo(frames)
		default:
			out[r.stream] = r
		}
	}
	in.Frames = frames
	return out
}
