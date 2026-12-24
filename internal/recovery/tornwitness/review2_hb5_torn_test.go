package tornwitness

import (
	"encoding/json"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
)

// Second look at hb5-torn-earlier (REVIEW-hb5-torn.md on hb5-review-torn). A red test names
// its finding there.

// N3, a limit that the spec names: a repair, or the next open of a copy, moves the beginning
// of a frame to the evidence tree. There it is read as a file of an unknown form. It is no
// longer listed, and a coverage whose holder is the origin no longer refuses. If this
// changes, the spec has to change with it ("Limits" of "A torn earlier journal").
func TestReview2Hb5SetAsideSaysTheSame(t *testing.T) {
	peer, launch := streamBy(11, 21), record.Launch{Node: torn.Origin, Incarnation: id(91)}
	raw := encode(t, peer, 2, record.NormalFrontier{Stream: torn, Received: 1, Durable: 1, Sources: []record.SourceCoverage{{Stream: torn, Holder: launch, Through: asked,
		Last: record.NormalRef{Stream: torn, Sequence: asked, Creator: launch, Kind: record.NormalSeal, SHA256: record.Hash{1}}}}})
	lost, unlisted := 0, 0
	for _, tree := range []string{"origin-v3", "replica-v3"} {
		for size := 1; size < len(raw); size++ {
			place, aside := newDisk(t), newDisk(t)
			place.copyOf(tree, peer, 1)
			aside.copyOf(tree, peer, 1)
			place.put(fileOf(tree, peer, frameName(2)), raw[:size])
			aside.put(tree+strings.TrimPrefix(segment.TornEvidenceDirectory(peer), "origin-v3")+"/s00000000000000000002.ab.partial", raw[:size])
			before, err := place.scan(nil)
			if err != nil {
				t.Fatal(err)
			}
			after, err := aside.scan(nil)
			if err != nil {
				t.Fatal(err)
			}
			if !before.Clear() && after.Clear() {
				lost++
			}
			if len(before.Cut) == 1 && len(after.Cut) == 0 {
				unlisted++
			}
		}
	}
	if lost != 256 || unlisted != 2*(len(raw)-1) {
		t.Errorf("the limit is another one now: of %d lengths, %d refuse in place and are clear once set aside, %d are no longer listed", 2*(len(raw)-1), lost, unlisted)
	}
}

// N4: the frame number that a repair freed is used again, by the release of a trim. If that
// write is cut too, the evidence of the first repair must not stop the second one for good.
func TestReview2Hb5SameNumberIsCutAgain(t *testing.T) {
	d := newDisk(t)
	end := d.ownEnd()
	first := plainFrame(t, torn, asked)[:149]
	name := segment.TornEvidencePath(record.TornTail{Stream: torn, Sequence: asked, Length: uint64(len(first)), SHA256: record.Hash{1}})
	note, err := json.Marshal(repairNote{Node: torn.Origin.String(), Question: question()})
	if err != nil {
		t.Fatal(err)
	}
	d.put(name, first)
	d.put(strings.TrimSuffix(name, "partial")+"0123.json", note)
	if r, err := d.scan(end); err != nil || !r.Clear() {
		t.Errorf("%+v, %v", r.Found, err)
	}
}

// The beginning of an older frame of the journal, set aside from a copy, says nothing about
// the frame in question, wherever it was cut.
func TestReview2Hb5OlderEvidenceOfACopy(t *testing.T) {
	raw := plainFrame(t, torn, asked-2)
	var refused []int
	for size := 1; size < len(raw); size++ {
		d := newDisk(t)
		d.copyOf("replica-v3", torn, asked-1)
		d.put("replica-v3"+strings.TrimPrefix(segment.TornEvidenceDirectory(torn), "origin-v3")+"/s00000000000000000004.ab.partial", raw[:size])
		if r, err := d.scan(nil); err != nil || !r.Clear() {
			refused = append(refused, size)
		}
	}
	if len(refused) > 0 {
		t.Errorf("refused at the lengths %v", refused)
	}
}
