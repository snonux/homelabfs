package survey

import (
	"errors"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// ownOf is the own journal in d, added empty if there is none.
func ownOf(d *Disk, stream record.OriginStream) *Journal {
	for i := range d.Journals {
		if d.Journals[i].Stream == stream {
			return &d.Journals[i]
		}
	}
	d.Journals = append(d.Journals, Journal{Stream: stream})
	return &d.Journals[len(d.Journals)-1]
}

// sealedDisk is node n's disk with its set behind its journal, and a lifetime before that wrote nothing.
func (h *history) sealedDisk(n int) (Disk, Set) {
	h.t.Helper()
	d := h.disk(n)
	d.Lifetimes = append(d.Lifetimes, record.Launch{Node: launchOf(n).Node, Incarnation: uid(0x05)})
	own := ownOf(&d, streamOf(n))
	r, err := Seal(h.auth, h.promise(), d)
	if err != nil || r.Disk.Unread != "" {
		h.t.Fatal(err, r.Disk.Unread)
	}
	s, err := Encode(streamOf(n), uint64(len(own.Frames))+1, record.Time{Seconds: 9}, r)
	if err != nil {
		h.t.Fatal(err)
	}
	own.Frames = append(slices.Clone(own.Frames), s.Frames...)
	return d, s
}

// A set on its disk is found whole, says the same when it is sealed again, and what a recovery writes behind it
// changes nothing.
func TestASetIsFoundAndConfirmed(t *testing.T) {
	for seed := range uint64(60) {
		h := newHistory(t, seed)
		h.run()
		h.crash()
		for n := range nodes {
			d, s := h.sealedDisk(n)
			own := ownOf(&d, streamOf(n))
			got, err := Find(h.auth, h.promise(), own.Frames)
			if err != nil || len(got) != 1 || !slices.Equal(got[0].Refs, s.Refs) || got[0].Reporter() != launchOf(n) || got[0].Unknown() {
				t.Fatalf("seed %d node %d: %+v %v", seed, n, got, err)
			}
			raw, err := record.EncodeNormal(record.NormalRecord{Stream: streamOf(n), Sequence: s.After(), Operation: uid(1), Creator: launchOf(n),
				Payload: record.ForwardedReport{Transition: h.promise().Transition, Original: s.Refs[0], Frame: s.Frames[0]}})
			if err != nil {
				t.Fatal(err)
			}
			own.Frames = append(own.Frames, raw)
			if _, err := got[0].Confirm(h.auth, d); err != nil {
				t.Fatalf("seed %d node %d: %v", seed, n, err)
			}
		}
	}
}

// Every disk that is not the one of the report is refused.
func TestASetBesideAnotherDisk(t *testing.T) {
	h := staged(t)
	for name, ruin := range map[string]func(*Disk, *Journal){
		"its last frame of work is gone": func(_ *Disk, j *Journal) { j.Frames = j.Frames[:len(j.Frames)-3] },
		"the journal is gone":            func(d *Disk, j *Journal) { *j = Journal{Stream: streamOf(nA)} },
		"work behind the seal": func(_ *Disk, j *Journal) {
			raw, err := record.EncodeNormal(record.NormalRecord{Stream: streamOf(nC), Sequence: uint64(len(j.Frames) + 1), Operation: uid(1), Creator: launchOf(nC), Payload: record.NormalFrontier{Stream: streamOf(nA)}})
			if err != nil {
				t.Fatal(err)
			}
			j.Frames = append(j.Frames, raw)
		},
		"a mark that is new": func(d *Disk, _ *Journal) { d.Mark = "lost" },
		"another journal of the node": func(d *Disk, _ *Journal) {
			s := streamOf(nC)
			s.Journal = uid(0x33)
			raw, err := record.EncodeNormal(record.NormalRecord{Stream: s, Sequence: 1, Operation: uid(1), Creator: launchOf(nC), Payload: record.NormalFrontier{Stream: streamOf(nA)}})
			if err != nil {
				t.Fatal(err)
			}
			d.Journals = append(d.Journals, Journal{Stream: s, Frames: [][]byte{raw}})
		},
	} {
		d, s := h.sealedDisk(nC)
		if _, err := s.Confirm(h.auth, d); err != nil {
			t.Fatal(err)
		}
		ruin(&d, ownOf(&d, streamOf(nC)))
		if _, err := s.Confirm(h.auth, d); !errors.Is(err, ErrBroken) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// Only the whole set counts.
func TestReadSetWantsAllOfIt(t *testing.T) {
	h := staged(t)
	_, s := h.sealedDisk(nC)
	_, other := h.sealedDisk(nB)
	p := h.promise()
	p.Term++
	for name, c := range map[string]struct {
		p      record.TransitionPromise
		frames [][]byte
	}{
		"nothing":               {h.promise(), nil},
		"its beginning":         {h.promise(), s.Frames[:1]},
		"its end":               {h.promise(), s.Frames[1:]},
		"turned round":          {h.promise(), [][]byte{s.Frames[1], s.Frames[0]}},
		"twice":                 {h.promise(), append(slices.Clone(s.Frames), s.Frames...)},
		"of two nodes":          {h.promise(), [][]byte{s.Frames[0], other.Frames[1]}},
		"another promise":       {p, s.Frames},
		"a frame that is none":  {h.promise(), append(slices.Clone(s.Frames), h.nodes[nC].journal[0].raw)},
		"a damaged frame":       {h.promise(), [][]byte{s.Frames[0], s.Frames[1][:50]}},
		"a frame of no journal": {h.promise(), [][]byte{nil}},
	} {
		if _, err := ReadSet(h.auth, c.p, c.frames); !errors.Is(err, ErrSet) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if got, err := ReadSet(h.auth, h.promise(), s.Frames); err != nil || !slices.Equal(got.Refs, s.Refs) {
		t.Fatal(got, err)
	}
	if got, err := Find(h.auth, h.promise(), s.Frames[:1]); err != nil || len(got) != 0 {
		t.Fatalf("a part was found: %v %v", got, err)
	}
}

// A set of a node without a frame has no frontier, and its beginning is missed all the same.
func TestReadSetOfAnEmptyNode(t *testing.T) {
	h := newHistory(t, 1)
	_, s := h.sealedDisk(nO)
	if s.Records[0].State != 2 || s.Records[1].State != 2 {
		t.Fatalf("%+v", s.Records)
	}
	if _, err := ReadSet(h.auth, h.promise(), s.Frames[1:]); !errors.Is(err, ErrSet) {
		t.Fatal(err)
	}
	if _, err := ReadSet(h.auth, h.promise(), s.Frames); err != nil {
		t.Fatal(err)
	}
}

// A mark makes every record UNKNOWN, and the set stays what it is when somebody takes the mark away.
func TestASetWithAMark(t *testing.T) {
	h := staged(t)
	h.nodes[nC].mark = "cut off"
	d, s := h.sealedDisk(nC)
	if !s.Unknown() {
		t.Fatal("not UNKNOWN")
	}
	d.Mark = ""
	if r, err := s.Confirm(h.auth, d); err != nil || r.Disk.Mark == "" {
		t.Fatalf("%q %v", r.Disk.Mark, err)
	}
}
