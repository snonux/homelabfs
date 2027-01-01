package survey

import (
	"errors"
	"fmt"
	"reflect"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// reportedBefore puts the report of node n for an earlier attempt, and that of the node beside it, behind n's journal. It
// gives the disk with all of it, and with the names of those frames alone.
func (h *history) reportedBefore(n int) (whole, names Disk) {
	h.t.Helper()
	d, s := h.sealedDisk(n)
	_, other := h.sealedDisk((n + 1) % nodes)
	own := ownOf(&d, streamOf(n))
	for i, raw := range other.Frames {
		f, err := record.EncodeNormal(record.NormalRecord{Stream: streamOf(n), Sequence: s.After() + uint64(i), Operation: uid(1), Creator: launchOf(n),
			Payload: record.ForwardedReport{Transition: h.promise().Transition, Original: other.Refs[i], Frame: raw}})
		if err != nil {
			h.t.Fatal(err)
		}
		own.Frames = append(own.Frames, f)
	}
	names = d
	names.Journals = slices.Clone(d.Journals)
	j := ownOf(&names, streamOf(n))
	l, err := NewLeaver(h.auth)
	if err != nil {
		h.t.Fatal(err)
	}
	for _, raw := range own.Frames[s.First-1:] {
		if attempt, _, ok, err := AttemptOf(raw); err != nil || !ok || attempt != h.promise().Transition {
			h.t.Fatal(attempt, ok, err)
		}
		left, _, err := l.Leave(raw)
		if err != nil {
			h.t.Fatal(err)
		}
		j.Left = append(j.Left, left)
	}
	j.Frames = own.Frames[: s.First-1 : s.First-1]
	return d, names
}

func (h *history) nextPromise() record.TransitionPromise {
	p := h.promise()
	p.Transition, p.Epoch = uid(0x71), p.Epoch+1
	return p
}

// said is every statement of a report, in no order.
func said(r Report) map[string]int {
	out := map[string]int{}
	for _, s := range r.Disk.Statements {
		key := fmt.Sprint(s.Stream, s.Through)
		if s.Frame != nil {
			key += fmt.Sprint(*s.Frame)
		}
		out[key]++
	}
	return out
}

// The next attempt reads the same from the names of the frames of an earlier report as from the frames.
func TestTheNamesOfAnEarlierReportSayTheSame(t *testing.T) {
	for seed := range uint64(60) {
		h := newHistory(t, seed)
		h.opens = seed%2 == 1
		h.run()
		h.crash()
		for n := range nodes {
			whole, names := h.reportedBefore(n)
			var got [2]Report
			for i, d := range []Disk{whole, names} {
				var err error
				if got[i], err = Seal(h.auth, h.nextPromise(), d); err != nil || got[i].Disk.Unread != "" {
					t.Fatal(err, got[i].Disk.Unread)
				}
			}
			if !reflect.DeepEqual(got[0].Records, got[1].Records) || !reflect.DeepEqual(got[0].Disk.Ends, got[1].Disk.Ends) || got[0].Disk.Selected != got[1].Disk.Selected {
				t.Fatalf("seed %d node %d:\n%+v\n%+v", seed, n, got[0].Records, got[1].Records)
			}
			if a, b := said(got[0]), said(got[1]); !reflect.DeepEqual(a, b) {
				t.Fatalf("seed %d node %d: %d statements and %d", seed, n, len(a), len(b))
			}
			last, err := ownOf(&names, streamOf(n)).Last()
			if err != nil || last == nil || last.Sequence != uint64(len(ownOf(&whole, streamOf(n)).Frames)) {
				t.Fatal(last, err)
			}
		}
	}
}

// A frame that is known by its name has its place: a journal with a hole there, or with a name of somebody else, is not
// read whole. Has knows it as a frame.
func TestANameHasItsPlace(t *testing.T) {
	h := staged(t)
	_, d := h.reportedBefore(nC)
	j := ownOf(&d, streamOf(nC))
	for _, raw := range j.Frames {
		if ref, err := record.NormalReference(raw); err != nil || !j.Has(ref) {
			t.Fatal(ref, err)
		}
	}
	for _, l := range j.Left {
		other := l.Ref
		other.SHA256[0]++
		if !j.Has(l.Ref) || j.Has(other) {
			t.Fatal(l.Ref)
		}
	}
	for name, ruin := range map[string]func(){
		"a hole":       func() { j.Left = slices.Delete(j.Left, 1, 2) },
		"another node": func() { j.Left[0].Ref.Stream = streamOf(nB) },
		"no launch":    func() { j.Left[0].Ref.Creator.Incarnation = uid(0xee) },
	} {
		_, d = h.reportedBefore(nC)
		j = ownOf(&d, streamOf(nC))
		ruin()
		if r, err := Seal(h.auth, h.nextPromise(), d); err != nil || r.Disk.Unread == "" {
			t.Errorf("%s: %v", name, err)
		}
	}
	l, err := NewLeaver(h.auth)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := l.Leave(j.Frames[0]); !errors.Is(err, ErrInput) {
		t.Fatalf("a frame of work: %v", err)
	}
}
