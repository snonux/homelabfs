package closure

import (
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/simtest"
)

// A start inside an authority may have ordinary slots alone, and its frames go through the typed graph all the
// same: that refuses a seal, which an ordinary capture passes over. No other mixed one may.
func TestAStartInsideAnAuthorityOfOrdinarySlots(t *testing.T) {
	w := simtest.New(t, 1)
	for _, data := range []string{"one", "two"} {
		w.Submit(simtest.NodeC, data, write(data))
		w.Run()
	}
	v := simView(t, w)
	facts := func(version uint16) record.MixedChain {
		return record.MixedChain{Version: version, Place: v.Cut, History: record.Hash{1}}
	}
	m, err := CaptureMixed(v, simMeta(), facts(3))
	if err != nil || len(m.Manifest.Slots) != 2 {
		t.Fatalf("%d slots: %v", len(m.Manifest.Slots), err)
	}
	for _, version := range []uint16{1, 2} {
		if _, err := CaptureMixed(v, simMeta(), facts(version)); err == nil || !strings.Contains(err.Error(), "needs a phase slot") {
			t.Errorf("version %d: %v", version, err)
		}
	}
	i := slices.IndexFunc(v.Streams, func(s Stream) bool { return s.Stream == v.Cut.Certificate.Stream })
	raw, err := record.EncodeNormal(record.NormalRecord{Stream: v.Streams[i].Stream, Sequence: v.Streams[i].Through() + 1, Operation: id(0x71), Creator: v.Authority.Sequencer, Observed: record.Time{Seconds: 1},
		Payload: record.LifetimeSeal{Authority: v.Cut.Slot.Authority, Old: launch(0x33), Successor: record.Launch{Node: id(0x33), Incarnation: id(0x7a)}, Attempt: id(0x7b), State: 1, Exclusion: record.Hash{1}}})
	if err != nil {
		t.Fatal(err)
	}
	v.Streams[i].Frames = append(slices.Clone(v.Streams[i].Frames), raw)
	if _, err := Capture(v, simMeta()); err != nil {
		t.Fatalf("an ordinary capture: %v", err)
	}
	if _, err := CaptureMixed(v, simMeta(), facts(3)); err == nil || !strings.Contains(err.Error(), "typed graph") {
		t.Errorf("with a frame that the typed graph refuses: %v", err)
	}
}
