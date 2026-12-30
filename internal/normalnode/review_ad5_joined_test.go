package normalnode

// Attacks of the review of the cures of H1 and H2 and of how ad5 was joined with main (docs/reviews/REVIEW-ad5-lost-a.md, "The join
// with main").

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"slices"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/checkpoint/baseline"
	"git.buetow.org/homelabfs/internal/checkpoint/closurestore"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/recovery/nextview"
)

// H2 again, with journals on both sides of the one of now, in no order, and an empty one: the report is made, it stands when it is read
// again from the disk, and the next node keeps it.
func TestReviewJoinedJournalsOnBothSides(t *testing.T) {
	const m = 2
	high := func(b byte) record.UUID { return record.UUID{0xff, b, 1, 2, 3, 4, 0x45, 7, 0x88, 9} }
	journals := []record.UUID{high(9), id(1), high(1), id(61), high(5)}
	var before []record.Launch
	c := newCatchUpWorldWith(t, 93, CatchUpOptions{Interval: time.Millisecond}, catchUpLimits, func(c *catchUpWorld) {
		for i, journal := range journals {
			l := record.Launch{Node: c.w.nodes[m].launch.Node, Incarnation: id(byte(110 + i))}
			before = append(before, l)
			early := originStream(c.w.authority, l.Node, journal)
			own, err := NewSharedJournals(c.disks[m].Simulator, catchUpLimits).Journal(t.Context(), early)
			if err != nil {
				t.Fatal(err)
			}
			if i == 2 {
				continue // a journal without a frame
			}
			if _, err := own.Append(t.Context(), ownFrameOf(t, early, 1, l)); err != nil {
				t.Fatal(err)
			}
		}
	})
	c.openAll()
	c.write(m, 3)
	c.until("what C wrote is everywhere", func() bool { return c.through(m, 0) >= 3 && c.through(m, 1) >= 3 })
	r := c.reporterAt(m, attemptOver(t, c.w.authority))
	r.lifetimes = append(slices.Clone(before), r.lifetimes...)
	out, err := r.seal(t.Context())
	if err != nil || out.Set.Unknown() {
		t.Fatal(err, out.Report.Disk.Mark)
	}
	again, err := r.seal(t.Context())
	if err != nil || !slices.Equal(again.Set.Refs, out.Set.Refs) {
		t.Fatal("the report that stands is another one", err)
	}
	d, err := r.read(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	own := 0
	for i, j := range d.disk.Journals {
		if i > 0 && compareStreams(d.disk.Journals[i-1].Stream, j.Stream) >= 0 {
			t.Errorf("journal %d is not behind the one before it", i)
		}
		if j.Stream.Origin == r.self.Node {
			own++
		}
	}
	if own != len(journals)+1 {
		t.Errorf("%d own journals, want %d", own, len(journals)+1)
	}
}

// joinedEarlier puts one claim of an authority before that of b in front of b's own, as the checkpoint of a second authority has it:
// slot 1, made by launch old and vouched for by holder.
func joinedEarlier(t *testing.T, w *lastWorld, b baseline.Baseline, holder func(old record.Launch) record.Launch) *baseline.Baseline {
	t.Helper()
	before := record.Hash{0xea}
	c := w.ledger[0]
	evidence := *c.Evidence
	c.Evidence = &evidence
	c.Stage.Claim = fsapi.UUID{0xea, 1, 2, 3, 4, 5, 0x46, 7, 0x88, 9}
	c.Stage.Slot.Authority, evidence.Selected.Slot.Authority = before, before
	evidence.Sources = slices.Clone(evidence.Sources)
	for i := range evidence.Sources {
		evidence.Sources[i].Holder = holder(c.Stage.OriginLaunch)
	}
	stage, err := json.Marshal(c.Stage)
	if err != nil {
		t.Fatal(err)
	}
	c.Digest = sha256.Sum256(stage)
	evidence.Digest = c.Digest
	raw := map[record.Hash][]byte{}
	var ranges []baseline.Range
	for _, claims := range [][]logicalview.Claim{{c}, w.ledger[:b.Cut.Slot.Serial]} {
		data, r, err := baseline.EncodeClaims(b.Cluster, b.Closure, claims)
		if err != nil {
			t.Fatal(err)
		}
		r.Artifact = closurestore.Reference(data)
		raw[r.Artifact.SHA256], ranges = data, append(ranges, r)
	}
	ids := slices.Clone(b.State.Identities)
	of := ids[slices.IndexFunc(ids, func(i logicalview.RecoveryIdentity) bool { return i.ID == w.ledger[0].Stage.Claim })]
	of.ID = c.Stage.Claim
	b.State.Identities = append(ids, of)
	slices.SortFunc(b.State.Identities, func(x, y logicalview.RecoveryIdentity) int { return slices.Compare(x.ID[:], y.ID[:]) })
	b.Ranges = ranges
	b = b.ClaimsFrom(func(_ context.Context, r record.ArtifactRef) ([]byte, error) { return raw[r.SHA256], nil })
	return &b
}

// J1. The checkpoint of a second authority keeps the claims of the first. The view passes those over, "of an earlier authority, by whose
// rules this view cannot judge" (Baseline.Restore), and so did the check in the view that nextview's own one replaced. The new one asks
// for a seal of that slot in a survey that has only what the second authority wrote. So once a launch came back under the first authority
// and ended an open slot, there is no second takeover, for good.
func TestReviewJoinedJ1AnAdoptedClaimOfAnEarlierAuthority(t *testing.T) {
	w, disks, k := endedHistory(t, 948)
	in := w.input(disks, k)
	in.Checkpoint = joinedEarlier(t, w, *k, func(old record.Launch) record.Launch { return old })
	if _, err := nextview.Build(t.Context(), in); err != nil {
		t.Fatal("the test needs a checkpoint that is taken when nobody came back: ", err)
	}
	in.Checkpoint = joinedEarlier(t, w, *k, func(old record.Launch) record.Launch { old.Incarnation = id(77); return old })
	if _, err := nextview.Build(t.Context(), in); err != nil {
		t.Errorf("the same one, where the next launch ended the slot of the earlier authority: %v", err)
	}
}
