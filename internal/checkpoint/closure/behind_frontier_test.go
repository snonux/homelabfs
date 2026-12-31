package closure

import (
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// A receiver says how far its copy goes (NormalFrontier). Where that is an acceptance of a slot of the
// start, the index behind the start leaves the acceptance out, and with it that word, also if another
// receiver's copy ends with it. A word that names anything else stays.
func TestTheWordOfAReceiverBehindAStart(t *testing.T) {
	_, m, frames := capturedTwoSlots(t)
	one, two := m.Slots[0], m.Slots[1]
	var accepted record.NormalRecord
	for _, raw := range frames {
		r, err := record.DecodeNormal(raw)
		if err != nil {
			t.Fatal(err)
		}
		if a, ok := r.Payload.(record.MemoryAcceptance); ok && a.Grant == one.Grant {
			accepted = r
		}
	}
	if accepted.Sequence == 0 {
		t.Fatal("no acceptance of the first slot")
	}
	start := record.MixedClosureCheckpoint{Manifest: m}
	start.Manifest.Sources = nil
	last := map[record.OriginStream]uint64{}
	for _, s := range m.Sources { // the start has all that there is
		last[s.Stream] = s.Through
		start.Manifest.Sources = append(start.Manifest.Sources, s)
	}
	ix := &index{frames: map[record.NormalRef][]byte{}, selections: map[record.NormalRef]record.SlotSelection{}, grants: map[record.NormalRef]record.NormalGrant{},
		phases: map[record.NormalRef]record.TxnSlot{}, choices: map[record.NormalRef]record.OriginChoice{}, results: map[record.NormalRef]record.NormalRef{}}
	add := func(stream record.OriginStream, r record.NormalRecord) record.NormalRef {
		t.Helper()
		last[stream]++
		r.Stream, r.Sequence, r.Operation = stream, last[stream], id(byte(0x90+last[stream]))
		raw, err := record.EncodeNormal(r)
		if err != nil {
			t.Fatal(err)
		}
		ref, err := record.NormalReference(raw)
		if err != nil {
			t.Fatal(err)
		}
		ix.frames[ref] = raw
		return ref
	}
	word := func(by record.Launch, of record.OriginStream, end record.NormalRef) record.NormalRecord {
		return record.NormalRecord{Creator: by, Payload: record.NormalFrontier{Stream: of, Received: end.Sequence, Durable: end.Sequence,
			Sources: []record.SourceCoverage{{Stream: of, Holder: by, Through: end.Sequence, Last: end}}}}
	}
	a, b := accepted.Stream, one.Grant.Stream
	if a == b {
		b = two.Fragment.Stream
	}
	if a == b {
		t.Fatal("one stream")
	}
	atB := record.Launch{Node: b.Origin, Incarnation: id(0x77)}
	late := add(a, accepted)
	left := []record.NormalRef{late, add(b, word(atB, a, late))}
	left = append(left, add(a, word(accepted.Creator, b, left[1])))
	stays := add(a, word(accepted.Creator, b, two.Fragment))
	for _, s := range m.Sources {
		if s.Last != nil {
			ix.frames[*s.Last] = frames[*s.Last]
		}
	}
	if err := ix.behind(start); err != nil {
		t.Fatal(err)
	}
	for i, ref := range left {
		if _, ok := ix.frames[ref]; ok {
			t.Errorf("frame %d of the late acceptance and the words of it is there", i)
		}
	}
	if _, ok := ix.frames[stays]; !ok || len(ix.frames) != 1 {
		t.Errorf("%d frames, with the other word: %v", len(ix.frames), ok)
	}
}
