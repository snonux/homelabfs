package survey

import (
	"crypto/sha256"
	"errors"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/selection"
)

// cutAt is a cut end behind the last frame that node n has of its journal in d.
func cutAt(d *Disk, n int) record.TornTail {
	own := ownOf(d, streamOf(n))
	return record.TornTail{Stream: streamOf(n), Sequence: uint64(len(own.Frames)) + 1, Length: 40, SHA256: record.Hash{7}}
}

// setOf seals d as it is. The report begins the journal of the next launch.
func (h *history) setOf(n int, d *Disk) Set {
	h.t.Helper()
	r, err := Seal(h.auth, h.promise(), *d)
	if err != nil || r.Disk.Unread != "" {
		h.t.Fatal(err, r.Disk.Unread)
	}
	in := streamOf(n)
	in.Journal = uid(0x33)
	s, err := Encode(in, 1, record.Time{Seconds: 9}, r)
	if err != nil {
		h.t.Fatal(err)
	}
	return s
}

// The report names the cut end, reads back whole, and stands only on a disk with exactly that end.
func TestASetWithACutEnd(t *testing.T) {
	h := staged(t)
	d := h.disk(nC)
	d.Cuts = []record.TornTail{cutAt(&d, nC)}
	s := h.setOf(nC, &d)
	if s.Unknown() || !slices.Equal(s.Cuts(), d.Cuts) {
		t.Fatalf("%+v", s.Records)
	}
	got, err := ReadSet(h.auth, h.promise(), s.Frames)
	if err != nil || !slices.Equal(got.Cuts(), d.Cuts) {
		t.Fatalf("%+v %v", got.Cuts(), err)
	}
	if _, err := s.Confirm(h.auth, d); err != nil {
		t.Fatal(err)
	}
	if beside, err := Encode(streamOf(nC), d.Cuts[0].Sequence, record.Time{Seconds: 9}, Report{Records: s.Records}); err != nil {
		t.Fatal(err)
	} else if _, err := ReadSet(h.auth, h.promise(), beside.Frames); !errors.Is(err, ErrSet) {
		t.Fatalf("a report in the place of the cut frame: %v", err)
	}
	other := d.Cuts[0]
	other.Length++
	for name, cuts := range map[string][]record.TornTail{"gone": nil, "another one": {other}} {
		now := d
		now.Cuts = cuts
		if _, err := s.Confirm(h.auth, now); !errors.Is(err, ErrBroken) {
			t.Errorf("%s: %v", name, err)
		}
	}
	longest, err := LongestNamed(h.auth)
	if err != nil {
		t.Fatal(err)
	}
	// What the report says of the cut end denies it nowhere, wherever a node keeps that report.
	if through, err := longest(s.Frames[len(s.Frames)-1], streamOf(nC)); err != nil || through != s.Cuts()[0].Sequence-1 {
		t.Fatalf("the report says that its journal went up to %d: %v", through, err)
	}
	d.Cuts = slices.Clone(s.Cuts())
	d.Cuts[0].Sequence++
	if r, err := Seal(h.auth, h.promise(), d); err != nil || r.Disk.Unread == "" {
		t.Fatalf("a cut end that follows nothing: %q %v", r.Disk.Unread, err)
	}
}

// Who denies the cut end: a copy that has the frame, or a word up to it. A frame that its creator sends from memory does not.
func TestWhoDeniesACutEnd(t *testing.T) {
	h := staged(t)
	d := h.disk(nC)
	cut := cutAt(&d, nC)
	at := record.NormalRef{Stream: streamOf(nC), Sequence: cut.Sequence, Creator: launchOf(nC), Kind: record.NormalResultKind}
	for name, c := range map[string]struct {
		s      selection.Statement
		denies bool
	}{
		"the frame itself":    {selection.Statement{Stream: at.Stream, Through: cut.Sequence, Frame: &at}, true},
		"a word far above it": {selection.Statement{Stream: at.Stream, Through: cut.Sequence + 9}, true},
		"the frame before it": {selection.Statement{Stream: at.Stream, Through: cut.Sequence - 1}, false},
		"another journal":     {selection.Statement{Stream: streamOf(nB), Through: cut.Sequence}, false},
		"sent from memory":    {selection.Statement{Stream: at.Stream, Frame: &at}, false},
	} {
		now := d
		now.Statements = []selection.Statement{c.s}
		r, err := Seal(h.auth, h.promise(), now)
		if err != nil {
			t.Fatal(err)
		}
		if got := r.CutNamed([]record.TornTail{cut}) != ""; got != c.denies {
			t.Errorf("%s: %v", name, got)
		}
	}
}

// LongestNamed says of single frames what the report says of all of them.
func TestLongestNamedIsTheWordOfTheReport(t *testing.T) {
	for seed := range uint64(20) {
		h := newHistory(t, seed)
		h.run()
		longest, err := LongestNamed(h.auth)
		if err != nil {
			t.Fatal(err)
		}
		for n := range nodes {
			d := h.disk(n)
			r, err := Seal(h.auth, h.promise(), d)
			if err != nil {
				t.Fatal(err)
			}
			for of := range nodes {
				if of == n {
					continue
				}
				var want, got uint64
				for _, s := range r.Disk.Statements {
					if s.Stream == streamOf(of) {
						want = max(want, s.Through)
					}
				}
				for _, j := range d.Journals {
					for _, raw := range j.Frames {
						through, err := longest(raw, streamOf(of))
						if err != nil {
							t.Fatal(err)
						}
						got = max(got, through)
					}
				}
				if got != want {
					t.Fatalf("seed %d, node %d of %d: %d, and the report has %d", seed, n, of, got, want)
				}
			}
		}
	}
}

// The other disk is the second witness: a word there that the journal had the cut frame is a contradiction, and never a cut. One frame
// later nobody denies it, and the end is nothing.
func TestTheOtherDiskDeniesACutEnd(t *testing.T) {
	h := newHistory(t, 1)
	h.write(nO, true, 5)
	h.write(nC, true, 5)
	h.sync(nA)
	h.sync(nB)
	reports := h.reports()
	var named uint64
	for _, n := range []int{nA, nB} {
		for _, s := range reports[n].Disk.Statements {
			if s.Stream == streamOf(nC) {
				named = max(named, s.Through)
			}
		}
	}
	if named < 2 {
		t.Fatalf("no other disk has a word of this journal: %d", named)
	}
	for _, at := range []uint64{named, named + 1} {
		d := h.disk(nC)
		own := ownOf(&d, streamOf(nC))
		own.Frames = own.Frames[:min(at-1, uint64(len(own.Frames)))]
		d.Cuts = []record.TornTail{cutAt(&d, nC)}
		r, err := Seal(h.auth, h.promise(), d)
		if err != nil || r.Records[0].State == 1 || d.Cuts[0].Sequence != at {
			t.Fatal(r.Records, err)
		}
		now := slices.Clone(reports)
		now[nC] = r
		if d := decide(t, h.attempt(), now); d.Quarantined() != (at == named) || at > named && !d.Ready() {
			t.Fatalf("cut at %d, named up to %d: %+v", at, named, d)
		}
	}
}

// The cut end is the first frame of the only journal of its launch, which then has no frontier. The node itself lists the journal, without
// a frame, and a node that has only the report does not: both have to make the same report of it.
func TestACutFirstFrame(t *testing.T) {
	h := newHistory(t, 1)
	h.write(nO, true, 5)
	d := h.disk(nC)
	own := ownOf(&d, streamOf(nC))
	own.Frames = nil
	d.Cuts = []record.TornTail{{Stream: streamOf(nC), Sequence: 1, SHA256: sha256.Sum256(nil)}}
	s := h.setOf(nC, &d)
	if s.Unknown() || !slices.Equal(s.Cuts(), d.Cuts) {
		t.Fatalf("%+v", s.Records)
	}
	if _, err := s.Confirm(h.auth, d); err != nil {
		t.Errorf("listed: %v", err)
	}
	d.Journals = slices.DeleteFunc(d.Journals, func(j Journal) bool { return j.Stream == streamOf(nC) })
	if _, err := s.Confirm(h.auth, d); err != nil {
		t.Errorf("not listed: %v", err)
	}
}
