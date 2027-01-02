package normalnode

// From the independent review of the looks beside a trim (docs/spec/Takeover/15-the-status-of-a-takeover.md, "A trim beside the look").

import (
	"context"
	"errors"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
)

// reviewOvertaken makes a plan that a trim below a new agreed start overtakes at each look. far: the trim also takes frames that came behind
// the moment at which the look asked for the end.
func reviewOvertaken(t *testing.T, far bool, trims, at int) (w *keptWorld, d planDisk) {
	t.Helper()
	w = newKeptWorld(t, 5)
	s := w.streams[0]
	for len(w.frames[s]) < 5*keptInstance {
		w.appendsTo(s)
	}
	looks := 0
	base := func() planBase {
		return planBase{start: []record.SourceCut{{Stream: s, Through: w.first[s] - 1}}}
	}
	d = planDisk{self: planID(2)}
	d.restsOn(base())
	d.readBeside(base, func(d *planDisk) {
		d.streams = []planStream{{stream: s, src: w.srcs[s].OriginSource}}
		if looks++; looks > trims {
			d.readAll(t.Context(), w.hash)
			return
		}
		end, before := uint64(len(w.frames[s])), w.first[s]
		opened := 0
		w.disk.look = func(string) error {
			if opened++; opened < at {
				return nil
			}
			w.disk.look = nil
			for w.first[s] == before || far && w.first[s] <= end+1 {
				w.appendsTo(s)
				w.releases(s)()
			}
			return nil
		}
		d.readAll(t.Context(), w.hash)
		w.disk.look = nil
	})
	t.Logf("%d looks: first %d, end %d, unread %d, %v", looks, d.streams[0].first, d.streams[0].end, d.streams[0].unread, d.doubt())
	return w, d
}

func TestReviewLeftOfAnOvertakenLook(t *testing.T) {
	late := 0
	for at := range 12 {
		w, d := reviewOvertaken(t, true, 9, at+1)
		if n := uint64(len(w.frames[w.streams[0]])); d.onlyLate() {
			if late++; d.left() > n {
				t.Errorf("trim at file %d: %d frames are left of %d: %s", at+1, d.left(), n, d.goesOn())
			}
		}
	}
	if late == 0 {
		t.Error("no look was overtaken")
	}
}

func TestReviewOvertakenByStarts(t *testing.T) {
	for _, trims := range []int{0, 1, 2, 9} {
		w, d := reviewOvertaken(t, false, trims, 1)
		a := w.auth
		a.ManifestSHA256 = record.RunsManifest()
		d.runs.on = true
		var l planLines
		planFacts{self: a.OwnerPartner, authority: a, runs: true, disk: d}.transactionBlock(&l)
		for _, x := range l {
			if strings.Contains(x.Needs, "a person") {
				t.Errorf("%d trims, only late %t: %+v", trims, d.onlyLate(), x)
			}
		}
	}
}

// The start that is asked for behind the look cuts a frame that came during it: no disk was set back. One that cuts a frame that nobody
// has is a gap, and one that a later trim overtook asks for another plan.
func TestReviewStartBehindTheEnd(t *testing.T) {
	w := newTrimmedWorld(t, 5)
	s := w.streams[0]
	d := w.looks(&w.kept, 0)
	end := uint64(len(w.frames[s]))
	w.appendsTo(s)
	cut := func(n uint64, raw []byte) []record.SourceCut {
		ref, err := record.NormalReference(raw)
		w.must(err)
		ref.Sequence = n
		return []record.SourceCut{{Stream: s, Through: n, Last: &ref}}
	}
	came := cut(end+1, w.frames[s][end])
	if err := d.reachesCuts(t.Context(), came); err != nil {
		t.Error(err)
	}
	other := cut(end+1, w.frames[s][end-1])
	for name, c := range map[string][]record.SourceCut{"other bytes": other, "not here": cut(end+100, w.frames[s][end])} {
		if err := d.reachesCuts(t.Context(), c); err == nil || errors.Is(err, errPlanTime) {
			t.Errorf("%s: %v", name, err)
		}
	}
	over, cancel := context.WithCancel(t.Context())
	cancel()
	if err := d.reachesCuts(over, came); !errors.Is(err, errPlanTime) {
		t.Error(err)
	}
	for w.first[s] <= end+1 {
		w.appendsTo(s)
		w.releases(s)()
	}
	if err := d.reachesCuts(t.Context(), came); !errors.Is(err, errPlanTime) {
		t.Error(err)
	}
}

// A frame that is lost beside a trim is found, or the look had read it before.
func TestReviewLossBesideATrim(t *testing.T) {
	found, read := 0, 0
	for seed := uint64(1); seed <= 12; seed++ {
		for at, did := 1, true; did; at++ {
			w := newTrimmedWorld(t, seed)
			s := w.streams[at%4]
			opened := map[string]bool{}
			lost := ""
			var d planDisk
			n := 0
			did = false
			w.disk.look = func(name string) error {
				if n++; n != at {
					opened[name] = true
					return nil
				}
				did = true
				hook := w.disk.look
				w.disk.look = nil
				w.releases(s)
				if end := uint64(len(w.frames[s])); w.first[s] <= end {
					lost = segment.FrameName(w.first[s] + w.r.Uint64N(end+1-w.first[s]))
					if at%3 == 0 {
						lost = segment.FrameName(w.first[s])
					}
					w.unlink(s, lost)
				}
				w.disk.look = hook
				return nil
			}
			kept := &planKept{}
			kept.begins(w.hash, 1)
			d = planDisk{self: planID(2), kept: kept, words: map[record.OriginStream][]record.NormalRef{}, checkpoint: &planCheckpoint{slot: 3}}
			for _, s := range w.streams {
				d.checkpoint.sources = append(d.checkpoint.sources, record.SourceCut{Stream: s, Through: 1 << 20})
				d.streams = append(d.streams, planStream{stream: s, src: w.srcs[s].OriginSource, own: s.Origin == planID(2)})
			}
			d.readAll(t.Context(), w.hash)
			w.disk.look = nil
			if lost == "" {
				continue
			}
			was := false
			for name := range opened {
				was = was || strings.HasSuffix(name, lost) && strings.Contains(name, segment.OriginDirectory(s))
			}
			switch {
			case d.onlyLate():
				t.Fatalf("seed %d file %d: late: %v", seed, at, d.doubt())
			case d.all() && !was:
				t.Fatalf("seed %d file %d: %s is lost and nobody says it", seed, at, lost)
			case d.all():
				read++
			default:
				found++
			}
		}
	}
	if found < 100 || read < 100 {
		t.Errorf("%d found and %d read before show nothing", found, read)
	}
}
