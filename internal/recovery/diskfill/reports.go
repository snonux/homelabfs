package diskfill

// What A or B keeps of an attempt that the node answered on the disk that is gone (docs/spec/Takeover/24-a-new-disk.md, "A disk that is lost within
// a takeover"). From its S2 on the other node of the pair has the report of this one, frame by frame, in its own journal. It names the journal that the
// report was in, so a later survey wants that journal. The frames are all there is to bring: the report is the last thing that the node wrote there.

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/promise"
	"git.buetow.org/homelabfs/internal/recovery/rollback"
	"git.buetow.org/homelabfs/internal/recovery/survey"
)

// keptFrame is one frame of a report of the node. by is the frame that has it.
type keptFrame struct {
	ref, by record.NormalRef
	raw     []byte
}

// heldEnd is the last frame that a journal has.
func (j *Journal) heldEnd() uint64 { return j.Ends - uint64(len(j.kept)) }

// has wants exactly that frame, which is not behind the end.
func (j *Journal) has(ctx context.Context, ref record.NormalRef) error {
	if end := j.heldEnd(); ref.Sequence > end {
		if got := j.kept[ref.Sequence-end-1].ref; got != ref {
			return errors.New("the report that is kept of this node has another one")
		}
		return nil
	}
	_, err := j.held[j.best].src.Read(ctx, ref)
	return err
}

// reports puts the frames of each report behind the journal that it was in. Every end that they name has to be there: the other node brings those frames
// first and keeps the report then (a build from before 2027-01-02 did it the other way round).
func (w *walk) reports(ctx context.Context) error {
	slices.SortStableFunc(w.kept, func(x, y keptFrame) int {
		return cmp.Or(bytes.Compare(x.ref.Stream.Journal[:], y.ref.Stream.Journal[:]), cmp.Compare(x.ref.Sequence, y.ref.Sequence))
	})
	for i, f := range w.kept {
		if i > 0 && w.kept[i-1].ref == f.ref {
			continue // A's disk and B's copy of it have the same one
		}
		s := f.ref.Stream
		if !rollback.Wrote(w.h.authority, s) {
			continue // of an authority that is over
		}
		j := w.streams[s]
		if j == nil {
			j = &Journal{Stream: s}
			w.streams[s] = j
		}
		if f.ref.Sequence > j.Ends {
			if f.ref.Sequence != j.Ends+1 {
				return fmt.Errorf("%w: frame %d of this node's journal %s. Behind it is the report of the node for a takeover, which frame %d of journal %s of node %s keeps", ErrMissing,
					j.Ends+1, s.Journal, f.by.Sequence, f.by.Stream.Journal, f.by.Stream.Origin)
			}
			j.kept = append(j.kept, f)
			j.Ends, j.From = f.ref.Sequence, "the report of it that node "+f.by.Stream.Origin.String()+" keeps"
		}
		if err := j.has(ctx, f.ref); err != nil {
			return refused("frame %d of this node's journal %s is another one than in the report that node %s keeps: %w", f.ref.Sequence, s.Journal, f.by.Stream.Origin, err)
		}
		w.wrote[f.ref.Creator.Incarnation] = true
	}
	return w.whole()
}

// whole holds the frames of each report against its rules, and notes the ends that it names.
func (w *walk) whole() error {
	type report struct{ attempt, launch record.UUID }
	frames, by, promises, ends := map[report][][]byte{}, map[report]record.NormalRef{}, map[report]record.TransitionPromise{}, map[report]record.NormalRef{}
	ended := map[report]bool{}
	var last record.NormalRef
	for _, f := range w.kept {
		if f.ref == last {
			continue
		}
		last = f.ref
		if !rollback.Wrote(w.h.authority, f.ref.Stream) {
			continue
		}
		r, err := record.DecodeNormal(f.raw)
		if err != nil {
			return refused("a report of this node that node %s keeps: %w", f.by.Stream.Origin, err)
		}
		p, ok := r.Payload.(record.OriginCloseReport)
		if !ok {
			return refused("node %s keeps a frame of this node of kind %d, for which this is not built", f.by.Stream.Origin, f.ref.Kind)
		}
		at := report{p.Promise.Transition, r.Creator.Incarnation}
		frames[at], by[at], promises[at], ends[at] = append(frames[at], f.raw), f.by, p.Promise, f.ref
		ended[at] = p.Origin == p.Reporter // that record is the last one of a report
		for _, x := range p.Frontiers {
			for _, source := range x.Sources {
				w.names = append(w.names, named{source.Last, f.ref})
			}
		}
	}
	for at, all := range frames {
		if end := ends[at]; w.streams[end.Stream].Ends > end.Sequence {
			continue // the journal goes on behind what is kept of it, so the rest is there as well
		}
		if !ended[at] {
			continue // the other node ended while it wrote them. A report that a crash ended is no report at either node: the next attempt passes it over (survey.Find)
		}
		if _, err := survey.ReadSet(w.h.authority, promises[at], all); err != nil {
			return refused("what node %s keeps of the report of this node for the takeover %s is no report: %w", by[at].Stream.Origin, at.attempt, err)
		}
	}
	return nil
}

// promised finds the highest promise of A or B to end this authority. The node may have given the same one on the disk that is gone, and a promise is the
// same bytes at each node. So the disk gets it, whether the node gave it or not: then no older attempt gets another word of it. An older disk that
// knows the attempt gets it too: the report that comes back names it.
func (h *Held) promised(p *Plan) error {
	var best *record.TransitionPromise
	for i, d := range h.disks { // the one that is filled first: what it has as high needs nobody else's
		for _, v := range h.authority.Volumes {
			all, err := files(d.dir, filepath.Join(promise.Directory, h.in.Cluster.String(), h.authority.RecoveryGeneration.String(), v.Volume.String()))
			if err != nil {
				return refused("%s: %w", d.name, err)
			}
			for _, name := range all {
				if filepath.Ext(name) != ".hfsp" {
					continue
				}
				raw, err := os.ReadFile(filepath.Join(d.dir, name))
				var e promise.Entry
				if err == nil {
					e, err = promise.DecodeFile(filepath.ToSlash(name), raw)
				}
				if err != nil {
					return refused("%s has a promise that cannot be read, %s: %w", d.name, name, err)
				}
				if x := e.Promise; x == nil || x.PredecessorAuthority != h.hash || best != nil && cmp.Or(cmp.Compare(x.Epoch, best.Epoch), cmp.Compare(x.Term, best.Term)) <= 0 {
					continue
				}
				if best = e.Promise; i > 0 {
					p.Promise, p.promise = filepath.ToSlash(name), raw
				}
			}
		}
	}
	if p.Promise != "" && len(h.authority.Volumes) != 1 { // each volume has a file of its own, and no takeover has more than one
		return refused("a takeover of %d volumes at once was promised, for which this is not built", len(h.authority.Volumes))
	}
	return nil
}
