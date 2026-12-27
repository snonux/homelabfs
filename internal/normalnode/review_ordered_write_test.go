package normalnode

import (
	"context"
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/vfs"
)

func reviewOrderedConfig(ask SpaceSource) ReplicationConfig {
	return ReplicationConfig{Enabled: true, OrderedReplica: true,
		Promises: &PromiseOptions{}, Readiness: &ReadinessOptions{},
		Roles:   &RoleConfig{ExactRequests: true, OrderedRequestSpace: ask},
		Carrier: &CarrierOptions{Planner: InternalPlanner(id(31), id(32))}}
}

func TestReviewOrderedWriteOptions(t *testing.T) {
	ask := func(context.Context) (vfs.Space, error) { return vfs.Space{}, nil }
	for name, edit := range map[string]func(*ReplicationConfig){
		"unordered":    func(c *ReplicationConfig) { c.OrderedReplica = false },
		"no floor":     func(c *ReplicationConfig) { c.Promises = nil },
		"no readiness": func(c *ReplicationConfig) { c.Readiness = nil },
		"approximate":  func(c *ReplicationConfig) { c.Roles.ExactRequests = false },
		"runs":         func(c *ReplicationConfig) { c.Roles.runs = &runsConfig{} },
		"client":       func(c *ReplicationConfig) { c.Client = &ClientOptions{} },
		"takeover":     func(c *ReplicationConfig) { c.Takeover = &TakeoverOptions{} },
		"snapshot":     func(c *ReplicationConfig) { c.SnapshotGate = true },
		"producer":     func(c *ReplicationConfig) { c.Checkpoints = &CheckpointOptions{} },
		"delivery":     func(c *ReplicationConfig) { c.Delivery = &DeliveryOptions{} },
		"retention":    func(c *ReplicationConfig) { c.Retention = &RetentionOptions{} },
		"no decoder":   func(c *ReplicationConfig) { c.Carrier.Planner = nil },
		"no carrier":   func(c *ReplicationConfig) { c.Carrier = nil },
	} {
		c := reviewOrderedConfig(ask)
		edit(&c)
		if c.checkOrderedPlanner() == nil {
			t.Error(name)
		}
		c.Roles.OrderedRequestSpace = nil
		if err := c.checkOrderedPlanner(); err != nil {
			t.Errorf("%s affected unrelated configuration: %v", name, err)
		}
	}
}

// Use the planner and floor built by startCarrier. Only replace transport
// with the deterministic role bus to inspect denials and journal positions.
func reviewOrderedBus(t *testing.T, ask SpaceSource) (*roleBus, Planner) {
	t.Helper()
	w, b := newRoleWorld(t, 72173)
	n := &Node{repl: w.nodes[roleA].r}
	cfg := reviewOrderedConfig(ask)
	roles := n.repl.roles.cfg
	bus := roles.Carrier
	roles.Carrier, roles.Limits.Handles = nil, 1
	roles.ExactRequests, roles.OrderedRequestSpace = true, ask
	cfg.Roles = &roles
	cfg.Carrier.Planner = InternalPlanner(w.authority.Volumes[0].Volume, w.view)
	out, err := n.startCarrier(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = n.carrier.Close() })
	if n.Client() != nil || roles.exactWrites != nil || out.Roles.exactWrites == nil || out.Roles.room != nil || out.Roles.planner != nil {
		t.Fatal("wanted a private exact-write floor without client roles")
	}
	out.Roles.Carrier = bus
	n.repl.roles.cfg = *out.Roles
	w.install()
	b.connectAll()
	return b, n.carrier.planner
}

func TestReviewOrderedWriteBeforeGrant(t *testing.T) {
	free, failure := uint64(1<<40), error(nil)
	b, decode := reviewOrderedBus(t, func(context.Context) (vfs.Space, error) {
		return vfs.Space{Total: 1 << 40, Free: free}, failure
	})
	q, create := b.claim(roleC, "test")
	q.Document.Internal.Intent = record.Intent{Kind: intentCreate, Arguments: record.Create{
		Parent: create.Command.Parent, Object: create.Allocation, Name: "test", RequestedMode: 0644, Exclusive: true}}
	b.request(q, create)
	if err := b.drain(); err != nil {
		t.Fatal(err)
	}
	a := b.w.nodes[roleA].r
	cl, err := a.roles.closureFor(a.hash)
	if err != nil {
		t.Fatal(err)
	}
	floor := a.roles.cfg.exactWrites.floor()
	free = floor - 1
	reviewOrderedTry(t, b, decode, cl, create.Allocation, "short", fsapi.NoSpace)
	free, failure = floor, errors.New("unknown space")
	reviewOrderedTry(t, b, decode, cl, create.Allocation, "unknown", fsapi.Unavailable)
	failure = nil
	reviewOrderedTry(t, b, decode, cl, create.Allocation, "altered", fsapi.Unavailable)
	reviewOrderedTry(t, b, decode, cl, create.Allocation, "first", fsapi.OK)
	reviewOrderedTry(t, b, decode, cl, create.Allocation, "another user", fsapi.Permission)
	reviewOrderedTry(t, b, decode, cl, create.Allocation, "second", fsapi.OK)
	if cut, ok := cl.published.Newest(); !ok || cut.Slot.Serial != 3 {
		t.Fatal("expected only the create and two owner writes")
	}
}

func reviewOrderedTry(t *testing.T, b *roleBus, decode Planner, cl *closure, file fsapi.ObjectID, name string, want fsapi.Errno) {
	t.Helper()
	q, _ := b.claim(roleC, name)
	q.Document.Internal.Intent = record.Intent{Kind: intentWrite, Arguments: record.Write{Object: file, Data: []byte(name)}}
	if name == "another user" {
		q.Credentials.UID++
	}
	p, err := decode(t.Context(), record.NormalControl{Header: b.header(roleC, roleA), Payload: q})
	if err != nil || p.Command.Handle != 0 || p.Command.Generation.Valid() {
		t.Fatalf("%s decode: %v", name, err)
	}
	if name == "altered" {
		p.Command.Data[0]++
	}
	before, replies := cl.serial.Next(), len(b.replies)
	b.request(q, p)
	if err := b.drain(); err != nil {
		t.Fatal(err)
	}
	if want == fsapi.OK {
		if cl.serial.Next() <= before || len(b.replies) != replies {
			t.Fatalf("%s missing grant", name)
		}
		return
	}
	if cl.serial.Next() != before || len(b.replies) != replies+1 || b.replies[replies].Operation != q.Operation ||
		b.replies[replies].Code != uint16(want) {
		t.Fatalf("%s wanted %v before grant, replies %+v", name, want, b.replies[replies:])
	}
}
