package survey

import (
	"errors"
	"reflect"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// wholeCopies gives every node all that the others have on their disks.
func (h *history) wholeCopies() {
	for n := nA; n <= nC; n++ {
		h.sync(n)
	}
	for from := nA; from <= nC; from++ {
		for to := nA; to <= nC; to++ {
			for from != to && len(h.nodes[to].copies[from]) < h.nodes[from].synced {
				h.copyTo(from, to, false)
			}
		}
	}
}

// startHere is an agreed start behind every slot that there is.
func (h *history) startHere() *Start {
	h.wholeCopies()
	s := &Start{Serial: uint64(len(h.writes)), Digest: record.Hash{7}}
	for n := nA; n <= nC; n++ {
		if own := h.nodes[n].journal; len(own) > 0 {
			last := own[len(own)-1].ref
			s.Sources = append(s.Sources, record.SourceCut{Stream: last.Stream, Anchor: 1, Through: last.Sequence, Last: &last})
		}
	}
	return s
}

// trimmedDisk is sealedDisk of a node that trimmed each journal up to some frame before the cut of s, before it made its report.
func (h *history) trimmedDisk(n int, s *Start) (Disk, Set) {
	h.t.Helper()
	d := h.disk(n)
	d.Lifetimes = append(d.Lifetimes, record.Launch{Node: launchOf(n).Node, Incarnation: uid(0x05)})
	own := ownOf(&d, streamOf(n))
	end := uint64(len(own.Frames)) + 1
	for i := range d.Journals {
		if last := s.at(d.Journals[i].Stream); last != nil {
			d.Journals[i].Frames = d.Journals[i].Frames[h.r.IntN(int(last.Sequence)):] //nolint:gosec // small
		}
	}
	r, err := Seal(h.auth, h.promise(), d)
	if err != nil || r.Disk.Unread != "" {
		h.t.Fatal(err, r.Disk.Unread)
	}
	set, err := Encode(streamOf(n), end, record.Time{Seconds: 9}, r)
	if err != nil {
		h.t.Fatal(err)
	}
	own.Frames = append(slices.Clone(own.Frames), set.Frames...)
	return d, set
}

// Both nodes trimmed below an agreed start, each to another place, and sealed their reports behind that. From the start on they make the
// same survey, and it is the one of two nodes that trimmed nothing.
func TestAPairBehindAStart(t *testing.T) {
	issued, idle := 0, 0
	for seed := range uint64(150) {
		h := threeNodes(t, seed)
		for range 1 + h.r.IntN(4) {
			h.write(h.r.IntN(nO), h.r.IntN(5) > 0, 5)
		}
		s := h.startHere()
		for range h.r.IntN(4) {
			h.write(h.r.IntN(nO), h.r.IntN(5) > 0, 5)
		}
		if h.r.IntN(2) == 0 {
			h.write(h.r.IntN(nO), true, 1+h.r.IntN(5))
		}
		h.wholeCopies()
		var disks [nodes]Disk
		var sets [nodes]Set
		for n := nB; n <= nC; n++ {
			disks[n], sets[n] = h.trimmedDisk(n, s)
		}
		pairAt := func(n int, d [nodes]Disk, sets [nodes]Set, s *Start) ([]Disk, []Report, error) {
			other := nB + nC - n
			said := h.saidBy(d[other], sets[n])
			said.Start = s
			return Pair(h.auth, d[n], sets[n], sets[other], said)
		}
		var of [2]record.Hash
		var both [2]Both
		for i, n := range []int{nB, nC} {
			var err error
			if both[i].Disks, both[i].Reports, err = pairAt(n, disks, sets, s); err != nil {
				t.Fatalf("seed %d, node %d: %v", seed, n, err)
			}
			both[i].Start = s
			if of[i], err = Digest(h.auth, both[i], sets[nB], sets[nC]); err != nil {
				t.Fatal(err)
			}
			for _, r := range both[i].Reports {
				if r.Records[0].State == 2 {
					idle++
				}
				if last := r.Records[len(r.Records)-1]; last.IssuedThrough > 0 && last.IssuedThrough <= s.Serial {
					issued++
				}
			}
		}
		if of[0] != of[1] || !reflect.DeepEqual(both[0], both[1]) {
			t.Fatalf("seed %d: the two nodes make two surveys", seed)
		}
		var whole [nodes]Disk
		var wholeSets [nodes]Set
		for n := nB; n <= nC; n++ {
			whole[n], wholeSets[n] = h.sealedDisk(n)
		}
		full, reports, err := pairAt(nB, whole, wholeSets, s)
		if err != nil {
			t.Fatalf("seed %d: %v", seed, err)
		}
		if !reflect.DeepEqual(full, both[0].Disks) {
			t.Fatalf("seed %d: nodes that trimmed nothing have another survey behind the start", seed)
		}
		for i := range reports {
			if !reflect.DeepEqual(reports[i].Disk, both[0].Reports[i].Disk) {
				t.Fatalf("seed %d: another disk", seed)
			}
		}

		// What no start covers, and a report that says something of another disk.
		if _, _, err := pairAt(nB, disks, sets, &Start{Serial: s.Serial, Digest: s.Digest}); err == nil && slices.ContainsFunc(disks[nB].Journals, func(j Journal) bool { return wholeFrom(j) != nil }) {
			t.Fatalf("seed %d: a trimmed journal passes without a cut", seed)
		}
		other := *s
		other.Sources = slices.Clone(s.Sources)
		last := *other.Sources[0].Last
		last.SHA256[0] ^= 1
		other.Sources[0].Last = &last
		if _, _, err := pairAt(nB, disks, sets, &other); !errors.Is(err, ErrBroken) {
			t.Fatalf("seed %d: another frame at the cut: %v", seed, err)
		}
		gone := disks
		gone[nB].Journals = slices.Clone(disks[nB].Journals)
		j := ownOf(&gone[nB], streamOf(nC))
		if at := s.at(streamOf(nC)); at != nil {
			j.Frames = slices.DeleteFunc(slices.Clone(j.Frames), func(raw []byte) bool {
				p, err := record.PlaceOf(raw)
				return err != nil || p.Sequence <= at.Sequence
			})
			if _, _, err := pairAt(nB, gone, sets, s); !errors.Is(err, ErrPair) {
				t.Fatalf("seed %d: a copy that begins behind the cut: %v", seed, err)
			}
		}
		if at := s.at(streamOf(nA)); at != nil {
			gone[nB].Journals = slices.DeleteFunc(slices.Clone(disks[nB].Journals), func(j Journal) bool { return j.Stream == at.Stream })
			if _, _, err := pairAt(nB, gone, sets, s); !errors.Is(err, ErrPair) {
				t.Fatalf("seed %d: no copy of a journal that the start cuts: %v", seed, err)
			}
		}
		if both[0].Reports[1].Records[0].State != 3 {
			continue // C wrote nothing at all
		}
		lies := func(change func(*record.OriginCloseReport)) error {
			r := both[0].Reports[1] // of C
			r.Records = slices.Clone(r.Records)
			change(&r.Records[len(r.Records)-1])
			set, err := Encode(streamOf(nC), sets[nC].First, record.Time{Seconds: 9}, r)
			if err != nil {
				t.Fatal(err)
			}
			with := sets
			with[nC] = set
			_, _, err = pairAt(nB, disks, with, s)
			return err
		}
		if err := lies(func(r *record.OriginCloseReport) { r.IssuedThrough = uint64(len(h.writes)) + 1 }); !errors.Is(err, ErrBroken) {
			t.Fatalf("seed %d: a slot behind the start that no frame has: %v", seed, err)
		}
		ref := sets[nB].Refs[0]
		ref.Stream, ref.Sequence = streamOf(nA), s.Sources[0].Through+1
		if err := lies(func(r *record.OriginCloseReport) { r.Unresolved = append(slices.Clone(r.Unresolved), ref) }); !errors.Is(err, ErrBroken) {
			t.Fatalf("seed %d: a grant behind the start that no frame has: %v", seed, err)
		}
	}
	if issued < 20 || idle < 20 {
		t.Fatalf("%d reports with a last slot below the start, %d with a launch that wrote nothing", issued, idle)
	}
}

func TestTheLaterStart(t *testing.T) {
	x, y, z := &record.AgreedStart{Serial: 3, Digest: record.Hash{1}}, &record.AgreedStart{Serial: 4, Digest: record.Hash{2}}, &record.AgreedStart{Serial: 4, Digest: record.Hash{3}}
	for i, c := range []struct{ a, b, want *record.AgreedStart }{{nil, nil, nil}, {x, nil, x}, {nil, x, x}, {x, y, y}, {y, x, y}, {y, y, y}} {
		if got, err := Later(c.a, c.b); err != nil || got != c.want {
			t.Errorf("%d: %v, %v", i, got, err)
		}
	}
	if _, err := Later(y, z); !errors.Is(err, ErrStarts) {
		t.Error(err)
	}
}

// Below the start a disk may have nothing any more, so a name there cannot be checked. At the cut each disk has the frame.
func TestAStartCoversWhatLiesBelowIt(t *testing.T) {
	stream := record.OriginStream{Origin: record.UUID{1}, Journal: record.UUID{2}, Epoch: 1}
	ref := func(n uint64, sum byte) record.NormalRef {
		return record.NormalRef{Stream: stream, Sequence: n, SHA256: record.Hash{sum}}
	}
	last, other := ref(5, 5), ref(3, 3)
	other.Stream.Journal = record.UUID{3}
	s := &Start{Serial: 2, Sources: []record.SourceCut{{Stream: stream, Through: 5, Last: &last}}}
	for name, x := range map[string]struct {
		s    *Start
		ref  record.NormalRef
		want bool
	}{"below": {s, ref(4, 4), true}, "the cut": {s, last, true}, "another one at the cut": {s, ref(5, 6), false}, "behind": {s, ref(6, 6), false}, "another journal": {s, other, false}, "no start": {nil, ref(1, 1), false}} {
		if got := x.s.Covers(x.ref); got != x.want {
			t.Errorf("%s: %v", name, got)
		}
	}
}
