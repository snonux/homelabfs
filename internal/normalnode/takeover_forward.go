package normalnode

// Step S2 of a takeover at one node (task ad5, T8): the report of another node goes into this node's own journal, byte
// for byte, so that it outlives its reporter. A library, as takeover_report.go.

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/recovery/selection"
	"git.buetow.org/homelabfs/internal/recovery/survey"
	"git.buetow.org/homelabfs/internal/replication/receiver"
)

// ErrOtherReport: this node keeps another report of that node for the same attempt. Each is sealed once, so one of
// them is of a disk that was set back, and a person has to look.
var ErrOtherReport = errors.New("normalnode: this node keeps another report of that node for the attempt")

// Forwarded is what this node keeps of a report.
type Forwarded struct {
	// Refs are the frames in this node's journal, one for each frame of the report in its order. For this node's own
	// report they are its frames.
	Refs []record.NormalRef
	// Lacks are the last frames of the reporter's journals that this node has no copy of. It keeps what it has; the
	// controller brings it the rest (takeover_report_frames.go).
	Lacks []record.NormalRef
}

// forward is step S2 for one whole report, given as its frames. This node's own report comes first (seal): what a node
// wrote before it is in that. A repeat writes nothing, also in a later launch.
func (r *nodeReport) forward(ctx context.Context, frames [][]byte) (Forwarded, error) {
	s, err := survey.ReadSet(r.authority, r.promise, frames)
	if err != nil {
		return Forwarded{}, err
	}
	look, err := r.reported(ctx)
	if err != nil {
		return Forwarded{}, err
	}
	if s.Reporter().Node == r.self.Node {
		if !slices.Equal(s.Refs, look.report.Set.Refs) {
			return Forwarded{}, ErrOtherReport
		}
		return Forwarded{Refs: s.Refs}, nil
	}
	kept, err := look.of(s)
	if err != nil {
		return Forwarded{}, err
	}
	out, next := Forwarded{}, look.next
	if out.Lacks, err = r.lacking(ctx, look, s); err != nil {
		return Forwarded{}, err
	}
	var missing [][]byte
	var added []keptFrame
	room := look.room
	for i, original := range s.Refs {
		ref, ok := kept[original]
		if !ok {
			var raw []byte
			if raw, ref, err = r.enclose(original, s.Frames[i], next); err != nil {
				return Forwarded{}, err
			}
			if room -= int64(len(s.Frames[i])); room < 0 { // with it no later look could read the disk
				return Forwarded{}, errReportRoom
			}
			missing, added, next = append(missing, raw), append(added, keptFrame{original, ref}), next+1
		}
		out.Refs = append(out.Refs, ref)
	}
	if len(missing) == 0 {
		return out, nil
	}
	if err := r.write(ctx, missing); err != nil {
		r.memory().look = nil // how far it came is on the disk
		return out, err
	}
	look.kept, look.next, look.room = append(look.kept, added...), next, room
	return out, nil
}

// reportMemory is what one launch keeps from one call to the next, under takeoverStart.reporting. Its own journals take
// nothing but these reports once their work has ended, so a report of another node does not need a new look at the disk.
type reportMemory struct {
	synced map[string]bool
	look   *reportLook // nil: none, or a write did not end well
	disk   *reportKept // nil: none
	asked  time.Time   // when the last ask ended
	idle   *time.Timer // nil: nobody asked; see letsGo

	parts    transfers
	choice   *keptChoice                                   // nil: none
	kept     *keptOf                                       // see nodeReport.keptWord
	sources  map[record.OriginStream]*segment.OriginSource // of the last look for frames
	receiver *receiver.Receiver                            // of a node whose catch-up has none
}

// reportLook is what the disk had of one attempt when this node's own report was confirmed, and what came after.
type reportLook struct {
	promise    record.TransitionPromise
	report     SealedReport
	kept       []keptFrame // of the reports of other nodes
	next       uint64      // in the journal of this launch
	statements []selection.Statement
	room       int64 // for more frames of reports
}

// keptFrame is a frame of another node's report, and the frame here that has it.
type keptFrame struct{ original, ref record.NormalRef }

func (r *nodeReport) memory() *reportMemory {
	if r.remembers == nil {
		r.remembers = &reportMemory{}
	}
	if r.remembers.synced == nil {
		r.remembers.synced = map[string]bool{}
	}
	return r.remembers
}

// reported is the look of this launch at its own report, or a new one.
func (r *nodeReport) reported(ctx context.Context) (*reportLook, error) {
	if l := r.memory().look; l != nil && reflect.DeepEqual(l.promise, r.promise) {
		return l, nil
	}
	d, own, err := r.standing(ctx)
	if err != nil {
		return nil, err
	}
	return r.remember(d, own)
}

// remember takes the look d, on which own is whole or was written since.
func (r *nodeReport) remember(d *reportDisk, own SealedReport) (*reportLook, error) {
	l := &reportLook{promise: r.promise, report: own, next: 1, statements: d.disk.Statements, room: d.room}
	for _, j := range d.disk.Journals {
		if j.Stream.Origin != r.self.Node {
			continue
		}
		last, err := j.Last()
		if err != nil {
			return nil, err
		}
		if j.Stream == r.own() && last != nil {
			l.next = last.Sequence + 1
		}
		for _, raw := range j.Frames {
			ref, err := record.NormalReference(raw)
			if err != nil {
				return nil, err
			}
			if ref.Kind != record.NormalForwardedReportKind {
				continue
			}
			f, err := record.DecodeNormal(raw)
			if err != nil {
				return nil, err
			}
			if p, ok := f.Payload.(record.ForwardedReport); ok && p.Transition == r.promise.Transition {
				l.kept = append(l.kept, keptFrame{p.Original, ref})
			}
		}
	}
	if len(d.whole) == 0 { // it was written since, and sealed, if no try before did that
		size := int64(bytesOf(own.Set.Frames))
		if l.room -= size; !slices.ContainsFunc(d.seals, func(s keptSeal) bool { return s.attempt == r.promise.Transition && s.launch == r.self.Incarnation }) {
			l.room -= size
		}
	}
	if own.Set.Stream == r.own() {
		l.next = max(l.next, own.Set.After())
	}
	r.memory().look = l
	return l, nil
}

// of finds what an own journal has of s already, by the original.
func (l *reportLook) of(s survey.Set) (map[record.NormalRef]record.NormalRef, error) {
	kept := map[record.NormalRef]record.NormalRef{}
	for _, k := range l.kept {
		if k.original.Stream.Origin != s.Stream.Origin {
			continue
		}
		if !slices.Contains(s.Refs, k.original) {
			return nil, fmt.Errorf("%w: frame %d of journal %s", ErrOtherReport, k.ref.Sequence, k.ref.Stream.Journal)
		}
		kept[k.original] = k.ref
	}
	return kept, nil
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
// The copies can grow behind the look, so each end is looked for now; one that cannot be read is lacking too.
func (r *nodeReport) lacking(ctx context.Context, l *reportLook, s survey.Set) (out []record.NormalRef, err error) {
	for _, last := range endsOf(s) {
		if slices.ContainsFunc(l.statements, func(c selection.Statement) bool { return c.Stream == last.Stream && c.Through >= last.Sequence }) {
			continue
		}
		has, err := receiver.HasCopy(ctx, r.journals.backend, last)
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if err != nil || !has {
			out = append(out, last)
		}
	}
	return out, nil
}

// endsOf are the last frames of the reporter's own journals, each once.
func endsOf(s survey.Set) (out []record.NormalRef) {
	seen := map[record.NormalRef]bool{}
	for _, r := range s.Records {
		for _, f := range r.Frontiers {
			for _, c := range f.Sources {
				if !seen[c.Last] {
					seen[c.Last], out = true, append(out, c.Last)
				}
			}
		}
	}
	return out
}

// holds reports whether one of the journals that were read has this very frame.
func (d *reportDisk) holds(ref record.NormalRef) bool {
	return slices.ContainsFunc(d.disk.Journals, func(j survey.Journal) bool { return j.Has(ref) })
}
