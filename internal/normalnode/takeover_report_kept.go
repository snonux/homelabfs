package normalnode

// What a launch keeps of its disk from one ask of an attempt to the next (task ad5; docs/spec/Takeover/13-building-the-messages.md, "What a
// report takes"). Each of the asks from S1 to V1 is about the whole disk, and each one reads all of it: nothing is answered with what was
// only true for an earlier ask. But nearly all of the work is not to read a frame, it is to decode it, four times and more, and to compare
// what the frames say. That follows from their bytes alone. So an ask reads each file once and holds it against the bytes in memory (unchanged).
// If all are the same, it goes on from what the ask before made of them, and decodes only the frames that are new. If one is another one, or
// cannot be read, all that is kept goes, and the ask reads the disk as the first one did: that look says what is wrong.
//
// An hour (keptFor), ten minutes without an ask (keptIdle), another attempt and another launch end it too, and the server at V1 begins anew.

import (
	"bytes"
	"context"
	"crypto/sha256"
	"reflect"
	"slices"
	"time"

	"git.buetow.org/homelabfs/internal/checkpoint/closurestore"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/recovery/survey"
)

// reportKept is that memory. A node has as much of it as of one report (nodeReport.mostWork), and it is gone before a disk is read anew.
type reportKept struct {
	of    record.TransitionPromise // the attempt
	since time.Time
	kept  planKept
	// seals is what the last whole survey of this disk came to, nil for none.
	seals *keptSurvey
}

type keptSurvey struct {
	own  SealedReport
	said []byte // the word beside the other report
	both bothDisks
}

// looksAt is a look of this report. It goes on from the one before if the disk still has the same bytes.
func (r *nodeReport) looksAt(n *Node, hash record.Hash) func(context.Context) planDisk {
	return func(ctx context.Context) planDisk {
		return n.planDiskFrom(ctx, r.authority, hash, r.keepsLook(ctx))
	}
}

func (r *nodeReport) keepsLook(ctx context.Context) *planKept {
	m := r.memory()
	if k := m.disk; k == nil || !reflect.DeepEqual(k.of, r.promise) || time.Since(k.since) >= keptFor || !k.kept.unchanged(ctx) {
		m.disk = &reportKept{of: r.promise, since: time.Now(), kept: planKept{most: r.mostWork()}} // what was there goes before the disk is read
	}
	m.disk.kept.check = closurestore.Checks{} // the baseline of a checkpoint is no journal: each ask reads it
	return &m.disk.kept
}

// keptIdle is how long the memory stays without an ask. It can be 0.7 GiB, and nobody says that an attempt has come to an end before V1.
// The controller asks again within a minute.
const keptIdle = 10 * time.Minute

// letsGo is for the end of an ask, under reporting: what the node keeps of its disk goes once no other one came for that long.
func (t *takeoverStart) letsGo(after time.Duration) {
	m := &t.reports
	if m.asked = time.Now(); m.disk == nil && m.choice == nil {
		return
	}
	if m.idle != nil {
		m.idle.Reset(after)
		return
	}
	m.idle = time.AfterFunc(after, func() {
		t.reporting.Lock()
		defer t.reporting.Unlock()
		if time.Since(m.asked) >= after { // else an ask came in between, and the timer runs again
			m.disk, m.choice = nil, nil
		}
	})
}

// unchanged reads every file that the looks before read, and is whether all have the same bytes still. A journal that nobody has open was held against its seals,
// so each of its frames has to be among those.
func (k *planKept) unchanged(ctx context.Context) bool {
	if !k.looks.StillSealed(ctx) {
		return false
	}
	verified := k.looks.Verified()
	for stream, src := range verified {
		if s := k.streams[stream]; s == nil || !s.isOf(src) || !s.hasAll(ctx, src) {
			return false
		}
	}
	for _, s := range k.streams {
		src := s.src.Value()
		if src == nil {
			return false
		}
		for _, f := range s.spans {
			for n := f.first; n <= f.last; n++ {
				raw, err := src.Raw(ctx, n)
				if err != nil {
					return false
				}
				if had := s.frames[n]; had != nil {
					if !bytes.Equal(raw, had) {
						return false
					}
				} else if sum, ok := s.sums[n]; !ok || sha256.Sum256(raw) != sum {
					return false
				}
			}
		}
	}
	return true
}

// hasAll is whether every frame of src is in a span.
func (k *keptStream) hasAll(ctx context.Context, src *segment.OriginSource) bool {
	first, next, err := src.BoundsWithin(ctx)
	if err != nil {
		return false
	}
	for _, f := range k.spans {
		if f.last+1 != next {
			return false
		}
		next = f.first
	}
	return next <= max(first, 1)
}

// eachBack hands the frames of s to do, the last one first: those of work that the look has in memory, and all others from the disk.
func (r *nodeReport) eachBack(ctx context.Context, s planStream, do func(raw []byte, kind uint16) (bool, error)) error {
	first, next, err := s.src.BoundsWithin(ctx)
	if err != nil {
		return err
	}
	var k *keptStream
	if m := r.memory().disk; m != nil {
		k = m.kept.streams[s.stream]
	}
	if k != nil && !k.isOf(s.src) {
		k = nil
	}
	for n := next - 1; n >= max(first, 1); {
		if raw := k.frame(n); raw != nil {
			at, err := record.PlaceOf(raw)
			if err != nil {
				return err
			}
			if more, err := do(raw, at.Kind); err != nil || !more {
				return err
			}
			n--
			continue
		}
		low := n // the disk gives all of them up to the next one in memory
		for low > max(first, 1) && k.frame(low-1) == nil {
			low--
		}
		more := true
		if _, err := s.src.EachBackIn(ctx, low, n, func(raw []byte, ref record.NormalRef) (_ bool, err error) {
			more, err = do(raw, ref.Kind)
			return more, err
		}); err != nil || !more {
			return err
		}
		n = low - 1
	}
	return nil
}

// confirmed is the last survey, if d is the disk of it. What came since is no work and has no part in it.
func (k *reportKept) confirmed(d *reportDisk) *keptSurvey {
	if k == nil || k.seals == nil || d == nil || len(d.whole) != 1 || !slices.Equal(d.whole[0].Refs, k.seals.own.Set.Refs) || !d.disk.OnlyGrew(k.seals.both.disk.disk) {
		return nil
	}
	return k.seals
}

// surveyed is the survey of the last ask, if nothing that it is made of is another one now.
func (k *reportKept) surveyed(d *reportDisk, sets [2]survey.Set, said record.ReportSaid) *bothDisks {
	had := k.confirmed(d)
	if had == nil || !slices.Equal(sets[1].Refs, had.both.sets[1].Refs) {
		return nil
	}
	if raw, err := wordOf(said); err != nil || !bytes.Equal(raw, had.said) {
		return nil
	}
	out := had.both
	return &out
}

func (k *reportKept) keeps(own SealedReport, b bothDisks, said record.ReportSaid) {
	if raw, err := wordOf(said); k != nil && err == nil {
		k.seals = &keptSurvey{own: own, said: raw, both: b}
	}
}

// wordOf is said without the name of the ask that brought it.
func wordOf(said record.ReportSaid) ([]byte, error) {
	said.Look = record.UUID{1}
	return record.EncodeReportSaid(said)
}
