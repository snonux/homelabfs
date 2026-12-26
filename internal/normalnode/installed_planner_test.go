package normalnode

import (
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// Both the client and the gated carrier compare against the original
// document. Editing a decoded command must leave that document intact.
func TestPlanningOfPrivateBytes(t *testing.T) {
	volume, view := id(50), id(51)
	data := []byte("original")
	obj := fsapi.ObjectID{Home: volume, Allocation: id(52)}
	doc := &record.InternalRequest{Version: 1, NamespaceVolume: volume, View: view,
		Intent: record.Intent{Kind: 8, Arguments: record.Write{Object: obj, Data: data}}}
	p, err := planningOf(record.Request{Document: record.RequestDocument{Class: 2, Internal: doc}}, volume, view)
	if err != nil {
		t.Fatal(err)
	}
	p.Command.Data[0]++
	if string(data) != "original" {
		t.Fatal("plan aliases the request")
	}
}
