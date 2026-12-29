package normalnode

// Step S2 of a takeover at one node (task ad5, T8): the report of another node goes into this node's own journal, byte
// for byte, so that it outlives its reporter. A library, as takeover_report.go.

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/survey"
)

// ErrOtherReport: this node keeps another report of that node for the same attempt. Each is sealed once, so one of
// them is of a disk that was set back, and a person has to look.
var ErrOtherReport = errors.New("normalnode: this node keeps another report of that node for the attempt")

// Forwarded is what this node keeps of a report.
type Forwarded struct {
	// Refs are the frames in this node's journal, one for each frame of the report in its order. For this node's own
	// report they are its frames.
	Refs []record.NormalRef
	// Lacks are the last frames of the reporter's journals that this node has no copy of. It keeps what it has; to
	// fetch these is for the step's message (T8b).
	Lacks []record.NormalRef
}

// ForwardReport is step S2 for one whole report under p, given as its frames. This node's own report comes first
// (SealReport): what a node wrote before it is in that. A repeat writes nothing, also in a later launch.
func (n *Node) ForwardReport(ctx context.Context, p record.TransitionPromise, frames [][]byte) (Forwarded, error) {
	r, done, err := n.reportFor(ctx, p)
	if err != nil {
		return Forwarded{}, err
	}
	defer done()
	return r.forward(ctx, frames)
}

func (r *nodeReport) forward(ctx context.Context, frames [][]byte) (Forwarded, error) {
	s, err := survey.ReadSet(r.authority, r.promise, frames)
	if err != nil {
		return Forwarded{}, err
	}
	d, own, err := r.standing(ctx)
	if err != nil {
		return Forwarded{}, err
	}
	if s.Reporter().Node == r.self.Node {
		if !slices.Equal(s.Refs, own.Set.Refs) {
			return Forwarded{}, ErrOtherReport
		}
		return Forwarded{Refs: s.Refs}, nil
	}
	kept, next, err := r.kept(d, s)
	if err != nil {
		return Forwarded{}, err
	}
	var missing [][]byte
	out := Forwarded{Lacks: lacking(d, s)}
	for i, original := range s.Refs {
		ref, ok := kept[original]
		if !ok {
			var raw []byte
			if raw, ref, err = r.enclose(original, s.Frames[i], next); err != nil {
				return Forwarded{}, err
			}
			missing, next = append(missing, raw), next+1
		}
		out.Refs = append(out.Refs, ref)
	}
	if len(missing) == 0 {
		return out, nil
	}
	return out, r.write(ctx, missing)
}

// kept finds what an own journal has of s already, by the original, and the next sequence of this launch's journal.
func (r *nodeReport) kept(d *reportDisk, s survey.Set) (kept map[record.NormalRef]record.NormalRef, next uint64, err error) {
	kept, next = map[record.NormalRef]record.NormalRef{}, 1
	for _, j := range d.disk.Journals {
		if j.Stream.Origin != r.self.Node {
			continue
		}
		for _, raw := range j.Frames {
			ref, err := record.NormalReference(raw)
			if err != nil {
				return nil, 0, err
			}
			if j.Stream == r.own() {
				next = ref.Sequence + 1
			}
			if ref.Kind != record.NormalForwardedReportKind {
				continue
			}
			f, err := record.DecodeNormal(raw)
			if err != nil {
				return nil, 0, err
			}
			p, ok := f.Payload.(record.ForwardedReport)
			if !ok || p.Transition != r.promise.Transition || p.Original.Stream.Origin != s.Stream.Origin {
				continue
			}
			if !slices.Contains(s.Refs, p.Original) {
				return nil, 0, fmt.Errorf("%w: frame %d of journal %s", ErrOtherReport, ref.Sequence, j.Stream.Journal)
			}
			kept[p.Original] = ref
		}
	}
	return kept, next, nil
}

// enclose makes the frame that keeps one frame of a report.
func (r *nodeReport) enclose(original record.NormalRef, frame []byte, sequence uint64) ([]byte, record.NormalRef, error) {
	if len(frame) > record.MaxForwardedFrame {
		return nil, record.NormalRef{}, fmt.Errorf("%w: launch %s, %d bytes, and no node could keep it for another", survey.ErrTooLarge, original.Creator.Incarnation, len(frame))
	}
	now := r.now()
	raw, err := record.EncodeNormal(record.NormalRecord{Stream: r.own(), Sequence: sequence, Operation: r.promise.Transition, Creator: r.self,
		Observed: record.Time{Seconds: now.Unix(), Nanoseconds: uint32(now.Nanosecond())}, Payload: record.ForwardedReport{Transition: r.promise.Transition, Original: original, Frame: frame}})
	if err != nil {
		return nil, record.NormalRef{}, err
	}
	ref, err := record.NormalReference(raw)
	return raw, ref, err
}

// lacking are the ends of the reporter's journals that no copy here has. A checkpoint counts for what a trim released.
func lacking(d *reportDisk, s survey.Set) (out []record.NormalRef) {
	for _, r := range s.Records {
		for _, f := range r.Frontiers {
			for _, c := range f.Sources {
				if !d.has(c.Last) && !slices.Contains(out, c.Last) {
					out = append(out, c.Last)
				}
			}
		}
	}
	return out
}

func (d *reportDisk) has(ref record.NormalRef) bool {
	for _, s := range d.disk.Statements {
		if s.Stream == ref.Stream && s.Through >= ref.Sequence {
			return true
		}
	}
	for _, j := range d.disk.Journals {
		if j.Stream != ref.Stream || len(j.Frames) == 0 {
			continue
		}
		first, err := record.NormalReference(j.Frames[0])
		if err != nil || ref.Sequence < first.Sequence || ref.Sequence-first.Sequence >= uint64(len(j.Frames)) {
			return false
		}
		got, err := record.NormalReference(j.Frames[ref.Sequence-first.Sequence])
		return err == nil && got == ref
	}
	return false
}
