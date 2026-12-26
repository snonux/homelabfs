package daemoncli

import (
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/origin"
)

// No externally published plan, volume ID or view. The carrier starts
// before authority installation and plans against A's admitted session.
func TestDeliveredBarrierInstalledPlanner(t *testing.T) {
	e := deliveredPlanning(t, nil, true)
	for _, srv := range e.serves {
		if srv.node.Client() != nil {
			t.Fatal("client enabled")
		}
	}
	obj := fsapi.ObjectID{Home: e.auth.Volumes[0].Volume, Allocation: uuidN(0xbb)}
	link := record.Symlink{Parent: evidenceRoot, Name: "installed", Object: obj, Text: []byte("under A")}
	for i, intent := range []record.Intent{
		{Kind: 3, Arguments: link},
		{Kind: 9, Arguments: record.Truncate{Object: evidenceFile, Size: 301}},
	} {
		if _, st := sendDeliveredIntent(t, e, i+1, intent); st.State != origin.Replied || st.NoEffect {
			t.Fatalf("origin %d: %+v", i+1, st)
		}
	}
	m, raw := captureDelivered(t, e, 0x6d)
	if m.Cut.Slot.Serial != 2 {
		t.Fatalf("cut at %d", m.Cut.Slot.Serial)
	}
	e.set(0x6d).compareBaseline(m, raw, map[string]string{"installed": "under A"}, 301)
}
