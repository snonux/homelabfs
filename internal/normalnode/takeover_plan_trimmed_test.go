package normalnode

import (
	"context"
	"errors"
	"io/fs"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
)

// newTrimmedWorld has journals with some instances that a trim can take.
func newTrimmedWorld(t *testing.T, seed uint64) *keptWorld {
	t.Helper()
	w := newKeptWorld(t, seed)
	for slices.ContainsFunc(w.streams, func(s record.OriginStream) bool { return len(w.frames[s]) < 3*keptInstance }) {
		w.appends()
	}
	return w
}

// besides looks with what kept has, and does one thing as the look opens its file number at. It says whether it came there.
func (w *keptWorld) besides(kept *planKept, at int, does func()) (d planDisk, did bool) {
	w.t.Helper()
	opened := 0
	w.disk.look = func(string) error {
		if opened++; opened == at {
			did = true
			does()
		}
		return nil
	}
	defer func() { w.disk.look = nil }()
	kept.begins(w.hash, w.install)
	d = planDisk{self: planID(2), kept: kept, words: map[record.OriginStream][]record.NormalRef{}, checkpoint: &planCheckpoint{slot: 3}}
	for _, s := range w.streams {
		d.checkpoint.sources = append(d.checkpoint.sources, record.SourceCut{Stream: s, Through: 1 << 20})
		d.streams = append(d.streams, planStream{stream: s, src: w.srcs[s].OriginSource, own: s.Origin == planID(2)})
	}
	d.readAll(w.t.Context(), w.hash)
	d.kept = nil
	return d, did
}

// A trim takes the first frames of a journal at any moment of a look, and the journal hears of it at once or only behind the look. The
// look knows every frame that is left, and the next one goes on as if nothing had been.
func TestALookBesideATrim(t *testing.T) {
	for _, warm := range []bool{false, true} {
		for _, late := range []bool{false, true} {
			looks := 0
			for at, did := 1, true; did; at++ {
				w := newTrimmedWorld(t, uint64(at))
				if warm {
					w.looks(&w.kept, 9)
				}
				var d planDisk
				reopens := func() {}
				d, did = w.besides(&w.kept, at, func() {
					w.disk.look = nil // the trim reads too
					reopens = w.releases(w.streams[at%4])
					if !late {
						reopens()
						reopens = func() {}
					}
				})
				if !d.all() {
					t.Fatalf("file %d, late %t, warm %t: %v", at, late, warm, d.doubt())
				}
				for i, s := range w.streams {
					if got := d.streams[i]; got.first > w.first[s] || got.unread != 0 || got.through != uint64(len(w.frames[s])) && got.through != 0 {
						t.Fatalf("file %d, late %t, warm %t: %+v", at, late, warm, got)
					}
				}
				reopens()
				w.agrees([]string{"trim"})
				looks++
			}
			if looks < 20 {
				t.Fatalf("%d looks show nothing", looks)
			}
		}
	}
}

// A file that is gone while nobody trims is lost, also if a trim took what is below it, and no later look makes more of it.
func TestALookFindsAFrameThatNobodyReleased(t *testing.T) {
	for _, trims := range []bool{false, true} {
		w := newTrimmedWorld(t, 3)
		s := w.streams[1]
		lost := uint64(len(w.frames[s]))
		d, did := w.besides(&w.kept, 1, func() {
			w.disk.look = nil
			if trims {
				w.releases(s)()
			}
			w.unlink(s, segment.FrameName(lost-1))
		})
		for range 2 {
			if !did || d.all() || d.onlyLate() || !errors.Is(d.streams[1].err, fs.ErrNotExist) {
				t.Fatalf("with a trim %t: %v", trims, d.doubt())
			}
			d = w.looks(&w.kept, 0)
		}
	}
}

// The time of a look is over while it asks whether a trim took the frame: nobody knows then, so the plan has to be made again.
func TestALookThatCannotAskForTheTrim(t *testing.T) {
	w := newTrimmedWorld(t, 3)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	s := w.streams[0]
	w.disk.look = func(string) error {
		w.disk.look = nil
		w.unlink(s, segment.FrameName(uint64(len(w.frames[s]))))
		cancel()
		return nil
	}
	d := planDisk{self: planID(2), streams: []planStream{{stream: s, src: w.srcs[s].OriginSource}}}
	if d.readAll(ctx, w.hash); d.all() || !d.onlyLate() {
		t.Fatal(d.doubt())
	}
}

// A trim can rest on a checkpoint or an agreed start that came behind the one that the look read. The look then begins with that
// one, and if this goes on for three looks it says that the plan has to be made again. A beginning that nothing covers stays a doubt.
func TestALookBesideALaterCheckpoint(t *testing.T) {
	bad := errors.New("bad")
	for name, c := range map[string]struct {
		trims, looks int  // in the first so many looks
		start        bool // what covers is a start
		silent       bool // nothing covers it
		err          error
		other        error // what stands against the stream already
		all, late    bool
	}{
		"none":                 {looks: 1, all: true},
		"one":                  {trims: 1, looks: 2, all: true},
		"one, by a start":      {trims: 1, looks: 2, start: true, all: true},
		"two":                  {trims: 2, looks: 3, all: true},
		"at each look":         {trims: 9, looks: 3, late: true},
		"and another doubt":    {trims: 9, looks: 3, other: bad},
		"without a reason":     {trims: 1, looks: 1, silent: true},
		"no time for the base": {trims: 1, looks: 3, silent: true, err: context.DeadlineExceeded, late: true},
		"a base that is bad":   {trims: 1, looks: 1, silent: true, err: bad},
	} {
		t.Run(name, func(t *testing.T) {
			w := newKeptWorld(t, 5)
			s := w.streams[0]
			for len(w.frames[s]) < 12*keptInstance {
				w.appends()
			}
			through := func() []record.SourceCut { return []record.SourceCut{{Stream: s, Through: w.first[s] - 1}} }
			looks := 0
			base := func() (b planBase) {
				switch {
				case looks > 0 && c.silent:
					b.checkpointErr = c.err
				case c.start:
					b.start = through()
				default:
					b.checkpoint = &planCheckpoint{slot: 3, sources: through()}
				}
				return b
			}
			d := planDisk{self: planID(2)}
			d.restsOn(base())
			d.readBeside(base, func(d *planDisk) {
				if looks++; looks <= c.trims {
					before := w.first[s]
					for w.first[s] == before {
						w.appendsTo(s)
						w.releases(s)()
					}
				}
				d.streams = []planStream{{stream: s, src: w.srcs[s].OriginSource, err: c.other}}
				d.readAll(t.Context(), w.hash)
			})
			if looks != c.looks && name != "no time for the base" || d.all() != c.all || d.onlyLate() != c.late || errors.Is(d.doubt(), errPlanTrimmed) != (c.silent && !c.late) {
				t.Fatalf("%d looks, %v", looks, d.doubt())
			}
			if c.late && !c.silent && d.left() == 0 {
				t.Fatal("nothing is left")
			}
			if c.other != nil && !errors.Is(d.doubt(), c.other) {
				t.Fatal(d.doubt())
			}
		})
	}
}

// As long as the checkpoint is not read to its end, nobody knows whether it covers what was released.
func TestALookBeforeTheCheckpointIsRead(t *testing.T) {
	w := newTrimmedWorld(t, 5)
	s := w.streams[0]
	w.releases(s)()
	for err, late := range map[error]bool{context.DeadlineExceeded: true, errors.New("bad"): false} {
		d := planDisk{checkpointErr: err, streams: []planStream{{stream: s, src: w.srcs[s].OriginSource}}}
		if d.readAll(t.Context(), w.hash); d.all() || d.onlyLate() != late || errors.Is(d.doubt(), errPlanTrimmed) == late {
			t.Fatalf("%v: %v", err, d.doubt())
		}
	}
}
