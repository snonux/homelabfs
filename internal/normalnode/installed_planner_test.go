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

func TestInstalledPlannerConfiguration(t *testing.T) {
	good := func() ReplicationConfig {
		return ReplicationConfig{PlanSnapshotRequests: true, SnapshotGate: true, Promises: &PromiseOptions{},
			Roles: &RoleConfig{ExactRequests: true}, Carrier: &CarrierOptions{}, Checkpoints: &CheckpointOptions{FromCatchUp: true}}
	}
	if err := good().checkSnapshotPlanner(); err != nil {
		t.Fatal(err)
	}
	for name, edit := range map[string]func(*ReplicationConfig){
		"ungated":          func(c *ReplicationConfig) { c.SnapshotGate = false },
		"client":           func(c *ReplicationConfig) { c.Client = &ClientOptions{} },
		"ordered":          func(c *ReplicationConfig) { c.OrderedReplica = true },
		"floor":            func(c *ReplicationConfig) { c.Promises = nil },
		"caller inventory": func(c *ReplicationConfig) { c.Checkpoints.FromCatchUp = false },
		"producer":         func(c *ReplicationConfig) { c.Checkpoints = nil },
		"approximate":      func(c *ReplicationConfig) { c.Roles.ExactRequests = false },
		"carrier":          func(c *ReplicationConfig) { c.Carrier = nil },
		"another planner":  func(c *ReplicationConfig) { c.Carrier.Planner = InternalPlanner(id(31), id(32)) },
	} {
		c := good()
		edit(&c)
		if c.checkSnapshotPlanner() == nil {
			t.Errorf("accepted %s", name)
		}
		c.PlanSnapshotRequests = false
		if err := c.checkSnapshotPlanner(); err != nil {
			t.Error(name, err)
		}
	}
}
