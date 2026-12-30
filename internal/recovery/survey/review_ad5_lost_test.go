package survey

// Attacks of the independent review of the takeover without the disk of A (docs/reviews/REVIEW-ad5-lost-a.md). A test with
// F and a number in its name fails until that finding is cured.

import (
	"bytes"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/selection"
)

// threeNodes is a history whose authority admits A, B and C alone, as every daemon's does.
func threeNodes(t testing.TB, seed uint64) *history {
	h := newHistory(t, seed)
	h.auth.Admitted = h.auth.Admitted[:3]
	var err error
	if h.hash, err = record.NormalAuthorityHash(h.auth); err != nil {
		t.Fatal(err)
	}
	return h
}

// behindS2 is the disk of node n once it has the report and the frames of node other, and the longest copy of A.
func (h *history) behindS2(n, other int, disks map[int]Disk) Disk {
	d := disks[n]
	d.Journals = slices.Clone(d.Journals)
	for _, j := range disks[other].Journals {
		if j.Stream == streamOf(n) {
			continue
		}
		if j.Stream == streamOf(other) { // its report travels by itself, and is no frame of the copy
			j.Frames = slices.DeleteFunc(slices.Clone(j.Frames), func(raw []byte) bool {
				return isReport(h.t, raw)
			})
		}
		here := ownOf(&d, j.Stream)
		if len(here.Frames) < len(j.Frames) {
			here.Frames = j.Frames
		}
	}
	return d
}

func isReport(t testing.TB, raw []byte) bool {
	t.Helper()
	r, _, err := decode(raw)
	if err != nil {
		t.Fatal(err)
	}
	_, ok := r.Payload.(record.OriginCloseReport)
	return ok
}

// cutOf is the cut that a node makes of its pair, by the rule for a lost A.
func (h *history) cutOf(reports []Report) selection.Decision {
	h.t.Helper()
	a := h.attempt()
	a.NoOwnWrites, a.Excluded = true, []record.Launch{launchOf(nA)}
	a.Equivalents = []selection.Equivalent{{Missing: launchOf(nA), Proof: selection.FrontierLostSequencer}}
	for n := nB; n <= nC; n++ {
		a.Excluded = append(a.Excluded, record.Launch{Node: launchOf(n).Node, Incarnation: uid(0x05)})
	}
	d, err := decides(h.t, a, reports)
	if err != nil {
		h.t.Fatal(err)
	}
	return d
}

// The condition that the candidate rule lacked. C lost the end of its journal without a mark, and B has the frames. Over the
// disks themselves the rule stops. Over the pair at C it does not: S4 says yes, and the write that C's client was told of
// is not in the cut. Only the pair at B, or the ends of B's copies handed to C, show it.
func TestReviewLostDiskTheOtherNodeHasMore(t *testing.T) {
	h := threeNodes(t, 1)
	h.write(nC, true, 5)
	for len(h.nodes[nB].copies[nC]) < 3 {
		h.copyTo(nC, nB, false)
	}
	h.nodes[nC].journal, h.nodes[nC].synced = nil, 0
	h.checkpointOf(nB)
	h.checkpointOf(nC)

	disks, sets := map[int]Disk{}, map[int]Set{}
	var apart []Report
	for n := nB; n <= nC; n++ {
		disks[n], sets[n] = h.sealedDisk(n)
		r, err := sets[n].Confirm(h.auth, disks[n])
		if err != nil {
			t.Fatal(err)
		}
		apart = append(apart, r)
	}
	if d := h.cutOf(apart); !d.Quarantined() {
		t.Fatalf("over the two disks: %+v", d)
	}
	if _, _, err := Pair(h.auth, h.behindS2(nB, nC, disks), sets[nB], sets[nC], Said{}); err == nil {
		t.Fatal("B makes a pair in which C has less than B's copy")
	}
	atC := h.behindS2(nC, nB, disks)
	_, reports, err := Pair(h.auth, atC, sets[nC], sets[nB], Said{})
	if err != nil {
		t.Fatal(err)
	}
	d := h.cutOf(reports)
	t.Logf("the pair at C alone: ready %v, %q", d.Ready(), h.lost(d))
	if !d.Ready() || h.lost(d) == "" {
		t.Error("C sees it by itself now: the report of this review can say so")
	}
	copied := h.nodes[nB].copies[nC]
	_, reports, err = Pair(h.auth, atC, sets[nC], sets[nB], Said{Statements: []selection.Statement{{Stream: streamOf(nC), Through: uint64(len(copied)), Frame: &copied[len(copied)-1].ref}}})
	if err != nil {
		t.Fatal(err)
	}
	if d := h.cutOf(reports); !d.Quarantined() {
		t.Fatalf("with the ends of B's copies: %+v", d)
	}
}

// checkpointOf gives n a frame of its own that is no write.
func (h *history) checkpointOf(n int) {
	h.put(n, record.NormalFrontier{Stream: streamOf(nA)}, frame{})
	h.sync(n)
}

// If both nodes make their pair, both cut the same and lose nothing, wherever A died and whatever end B or C lost. So the two
// pairs together are the condition, and one alone is not.
func TestReviewLostDiskBothPairsTogetherAreEnough(t *testing.T) {
	both, one, wrong := 0, 0, 0
	for seed := range uint64(400) {
		h := threeNodes(t, seed)
		for i, n := 0, 1+h.r.IntN(4); i <= n; i++ {
			steps := 5
			if i == n {
				steps = 1 + h.r.IntN(5)
			}
			h.write(nB+h.r.IntN(2), h.r.IntN(5) > 0, steps)
			for range h.r.IntN(5) {
				if from, to := h.r.IntN(nO), nB+h.r.IntN(2); from != to {
					h.copyTo(from, to, false)
				}
			}
			h.sync(nA)
		}
		h.crash()
		if h.r.IntN(2) == 0 {
			h.loseEnd(nB+h.r.IntN(2), false, false)
		}
		h.nodes[nA] = node{}
		h.judge()
		disks, sets := map[int]Disk{}, map[int]Set{}
		for n := nB; n <= nC; n++ {
			disks[n], sets[n] = h.sealedDisk(n)
		}
		var cuts []selection.Decision
		for _, n := range []int{nB, nC} {
			other := nB + nC - n
			if _, reports, err := Pair(h.auth, h.behindS2(n, other, disks), sets[n], sets[other], Said{}); err == nil {
				cuts = append(cuts, h.cutOf(reports))
			}
		}
		switch {
		case len(cuts) == 2:
			both++
			if cuts[0].Ready() != cuts[1].Ready() || len(cuts[0].Cut) != len(cuts[1].Cut) {
				t.Fatalf("seed %d: B cuts %+v, C %+v", seed, cuts[0], cuts[1])
			}
			if why := h.lost(cuts[0]); why != "" {
				t.Fatalf("seed %d: %s", seed, why)
			}
		case len(cuts) == 1:
			one++
			if h.lost(cuts[0]) != "" {
				wrong++
			}
		}
	}
	t.Logf("%d with both pairs, %d with one, of which %d lose an answered write", both, one, wrong)
	if both < 200 || one < 10 || wrong == 0 {
		t.Fatal("the histories do not reach it")
	}
}

// F2: B's launch in the authority lives and says that its RAM is lost: it accepted a step of a write of A's own, or never
// served. The word that A never had clients is wrong then, and B's own report shows it. The cut goes on all the same.
func TestReviewLostDiskF2BDeniesThatAHadNoClients(t *testing.T) {
	lost, waits := 0, 0
	everyLoss(t, 3, func(_ string, w *lostWorld) {
		if !w.bLives || !w.accepted {
			return
		}
		a, reports := w.without()
		a.NoOwnWrites = true
		if d := w.decides(a, reports); w.lost(d) != "" {
			lost++
		} else if !d.Ready() {
			waits++
		}
	})
	if lost > 0 {
		t.Errorf("%d histories lose an answered write beside a B that lives and knows of it, %d are stopped", lost, waits)
	}
}

// F6: the disks that Pair gives say of a B that kept its RAM that it lost it, if the node had an earlier start.
func TestReviewLostDiskF6ThePairForgetsThatBKeptItsRAM(t *testing.T) {
	h := threeNodes(t, 2)
	h.write(nC, true, 5)
	h.checkpointOf(nB)
	disks, sets := map[int]Disk{}, map[int]Set{}
	for n := nB; n <= nC; n++ {
		disks[n], sets[n] = h.sealedDisk(n)
	}
	d := disks[nB]
	own := ownOf(&d, streamOf(nB))
	own.Frames, d.LostRAM = slices.DeleteFunc(slices.Clone(own.Frames), func(raw []byte) bool { return isReport(t, raw) }), false
	r, err := Seal(h.auth, h.promise(), d)
	if err != nil {
		t.Fatal(err)
	}
	if sets[nB], err = Encode(streamOf(nB), uint64(len(own.Frames))+1, record.Time{Seconds: 9}, r); err != nil {
		t.Fatal(err)
	}
	own.Frames = append(own.Frames, sets[nB].Frames...)
	disks[nB] = d
	pair, reports, err := Pair(h.auth, h.behindS2(nB, nC, disks), sets[nB], sets[nC], Said{})
	if err != nil {
		t.Fatal(err)
	}
	for i := range pair {
		if pair[i].Reporter != launchOf(nB) {
			continue
		}
		if n := len(reports[i].Records); reports[i].Records[n-1].LostRAM {
			t.Fatal("the report forgot it too")
		}
		if pair[i].LostRAM {
			t.Error("the report says that B kept its RAM, and the disk beside it that it did not")
		}
	}
}

// A grant without a choice in the middle: the next grant names its certificate, so its origin once had a choice and lost
// it. That is never "no effect".
func TestReviewLostDiskAnOpenGrantInTheMiddle(t *testing.T) {
	h := threeNodes(t, 3)
	h.write(nC, true, 5)
	h.write(nB, true, 2)
	c := &h.nodes[nC]
	c.journal, c.synced = c.journal[:1], 1 // the fragment is left
	h.nodes[nA] = node{}
	var reports []Report
	for n := nB; n <= nC; n++ {
		d, s := h.sealedDisk(n)
		r, err := s.Confirm(h.auth, d)
		if err != nil {
			t.Fatal(err)
		}
		reports = append(reports, r)
	}
	if d := h.cutOf(reports); !d.Quarantined() {
		t.Fatalf("%+v", d)
	}
}

// A COMMIT whose grant no disk has: a frame of the origin is missing. The choice names its fragment, so the closure waits, with
// the result behind it and without it.
func TestReviewLostDiskAChoiceWithoutItsGrant(t *testing.T) {
	for _, steps := range []int{5, 3} {
		h := threeNodes(t, 4)
		h.write(nC, true, steps)
		h.checkpointOf(nB)
		h.nodes[nA] = node{}
		c := &h.nodes[nC]
		c.journal = c.journal[1:]
		c.synced = len(c.journal)
		var reports []Report
		for n := nB; n <= nC; n++ {
			d := h.disk(n)
			r, err := Seal(h.auth, h.promise(), d)
			if err != nil || r.Disk.Unread != "" {
				t.Fatal(err, r.Disk.Unread)
			}
			reports = append(reports, r)
		}
		d := h.cutOf(reports)
		t.Logf("%d steps: %+v", steps, d.Blocks)
		if d.Ready() {
			t.Errorf("%d steps: a COMMIT is on C's disk, and the cut is %+v", steps, d.Cut)
		}
	}
}

// A copy of A's journal that only one node has can end in a grant that nobody staged. Then the two nodes have two cuts.
func TestReviewLostDiskAGrantThatOneNodeHas(t *testing.T) {
	h := threeNodes(t, 5)
	h.write(nC, true, 5)
	h.write(nC, true, 1)
	h.sync(nA)
	h.checkpointOf(nB)
	raws := func(more int) (out Journal) {
		out.Stream = streamOf(nA)
		for _, f := range h.nodes[nA].journal[:len(h.nodes[nA].journal)-1+more] {
			out.Frames = append(out.Frames, bytes.Clone(f.raw))
		}
		return out
	}
	var cuts []int
	for more := range 2 {
		var reports []Report
		for n := nB; n <= nC; n++ {
			d := h.disk(n)
			d.Journals = append(slices.DeleteFunc(d.Journals, func(j Journal) bool { return j.Stream == streamOf(nA) }), raws(more))
			r, err := Seal(h.auth, h.promise(), d)
			if err != nil {
				t.Fatal(err)
			}
			reports = append(reports, r)
		}
		d := h.cutOf(reports)
		if !d.Ready() || h.lost(d) != "" {
			t.Fatalf("%+v", d)
		}
		cuts = append(cuts, len(d.Cut))
	}
	if cuts[0] != 1 || cuts[1] != 2 {
		t.Fatal(cuts)
	}
}
