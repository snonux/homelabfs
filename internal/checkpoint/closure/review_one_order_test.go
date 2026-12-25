package closure

import (
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/simtest"
)

// Review of "One order for ordinary and phase grants", F3. A run that ends above
// the visible cut K leaves its grants in A's stream. A kind 3 grant there makes
// the capture count and list it (TestCaptureRecordsUnresolvedGrant). A phase grant
// in the same place must be counted too, or refused: the manifest is what a trim
// and a handover rely on.
func TestReviewCaptureSeesARunAboveTheVisibleCut(t *testing.T) {
	w := simtest.New(t, 1)
	w.Submit(simtest.NodeC, "w1", write("XY"))
	w.Run()
	v := simView(t, w)
	a, k := w.Authority, v.Cut
	member := a.Volumes[0].Volume
	header := record.TxnSlot{Authority: a, Slot: record.OrderedSlot{Authority: k.Slot.Authority, Sequencer: k.Slot.Sequencer, Serial: k.Slot.Serial + 1}, Predecessor: &k,
		Baseline: hash(0xb0), Origin: w.Stream(simtest.NodeD), OriginLaunch: w.Launch(simtest.NodeD), Recipient: a.Sequencer, NoEffectResult: record.GrantResult{Code: 1}}
	own := &v.Streams[0]
	raw, err := record.EncodeNormal(record.NormalRecord{Stream: own.Stream, Sequence: uint64(len(own.Frames)) + 1, Operation: id(0x0e), Creator: a.Sequencer,
		Payload: record.TxnSession{Header: header, Principal: record.Principal{Realm: id(0x51), Subject: "u"}, Anchor: member, Nonce: id(0x52), State: record.TxnSessionOpen,
			Credentials: record.Credentials{UID: 1000, GID: 1000}}})
	if err != nil {
		t.Fatal(err)
	}
	own.Frames = append(own.Frames, raw)
	m, err := Capture(v, simMeta())
	if err != nil {
		t.Logf("refused, which is safe: %v", err)
		return
	}
	if m.IssuedThrough != k.Slot.Serial+1 {
		t.Fatalf("the manifest says issued through %d and %d unresolved, but A's stream (through %d in it) holds a grant at serial %d",
			m.IssuedThrough, len(m.Unresolved), len(own.Frames), k.Slot.Serial+1)
	}
}
