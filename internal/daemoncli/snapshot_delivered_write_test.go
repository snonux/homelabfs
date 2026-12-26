package daemoncli

import (
	"bytes"
	"testing"

	"git.buetow.org/homelabfs/internal/checkpoint/baseline"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/replication/origin"
)

// Use the shared empty volume and unmounted trust delegate on all three
// daemons. No client, command table, borrowed handle or restored store.
func TestDeliveredBarrierWrite(t *testing.T) {
	e := deliveredSetup(t, nil, true, func(r *normalnode.ReplicationConfig) { clientRoles(r.Roles, uuidN(1)) })
	var root fsapi.ObjectID
	for i, srv := range e.serves {
		empty, ok := srv.roles.Committed.(normalnode.EmptyBaseline)
		_, trusted := srv.roles.Trust.(clientTrust)
		if !ok || !empty.Shared || !trusted || srv.node.Client() != nil {
			t.Fatalf("unexpected roles at %d", i)
		}
		b, _, err := empty.BaselineFor(t.Context(), e.auth)
		if err != nil || i > 0 && b.Image.Root != root {
			t.Fatalf("shared root %d: %v", i, err)
		}
		root = b.Image.Root
	}
	obj := fsapi.ObjectID{Home: root.Home, Allocation: uuidN(0xbc)}
	create := record.Create{Parent: root, Name: "through", Object: obj, Exclusive: true, RequestedMode: 0600}
	data := bytes.Repeat([]byte{7, 0, 9, 0}, 1250)
	for i, intent := range []record.Intent{
		{Kind: 1, Arguments: create},
		{Kind: 8, Arguments: record.Write{Object: obj, Data: data}},
		{Kind: 8, Arguments: record.Write{Object: obj, Offset: 4095, Data: []byte("cross")}},
	} {
		if _, st := sendDeliveredIntent(t, e, 1+i%2, intent); st.State != origin.Replied || st.NoEffect || st.Grant == nil {
			t.Fatalf("intent %d: %+v", i, st)
		}
	}
	m, raw := captureDelivered(t, e, 0x6e)
	b, err := baseline.Decode(m, raw)
	if err != nil || m.Cut.Slot.Serial != 3 || b.Cut != m.Cut {
		t.Fatalf("delivered cut %+v: %v", m.Cut, err)
	}
	image := b.Snapshot.Image
	if image.Root != root || len(image.Entries) != 1 || image.Entries[0].Parent != root || image.Entries[0].Name != create.Name ||
		image.Entries[0].Target == nil || *image.Entries[0].Target != obj {
		t.Fatalf("entry %+v", image.Entries)
	}
	want := bytes.Clone(data)
	copy(want[4095:], "cross")
	if len(b.Snapshot.Data) != 1 || !bytes.Equal(b.Snapshot.Data[0], want) {
		t.Fatal("captured bytes differ after offset write")
	}
}
