package restore

import (
	"bytes"
	"crypto/ed25519"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/snapshot"
)

func TestSetAcceptsSealedCompleteSet(t *testing.T) {
	f := newFixture(t)
	facts, err := verifySet(f.in)
	if err != nil {
		t.Fatal(err)
	}
	if len(facts.entries) != 9 || len(facts.nodes) != 3 || facts.manifest.Set != id(0x5e).String() {
		t.Fatalf("facts %+v", facts)
	}
}

// Each negative names its reason and changes nothing (verifySet is pure).
func TestSetRefusals(t *testing.T) {
	cases := []struct {
		name   string
		reason Reason
		mutate func(*testing.T, *fixture)
	}{
		{"broken seal", ReasonSeal, func(_ *testing.T, f *fixture) { f.in.Seal = append([]byte(nil), f.in.Seal[:len(f.in.Seal)-3]...) }},
		{"truncated signer key", ReasonSeal, func(_ *testing.T, f *fixture) {
			f.in.Signer = ed25519.NewKeyFromSeed(make([]byte, 32)).Public().(ed25519.PublicKey)[:31]
		}},
		{"valid key of another signer", ReasonSeal, func(_ *testing.T, f *fixture) {
			f.in.Signer = ed25519.NewKeyFromSeed(bytes.Repeat([]byte{1}, ed25519.SeedSize)).Public().(ed25519.PublicKey)
		}},
		{"foreign run", ReasonForeign, func(_ *testing.T, f *fixture) { f.in.Run = id(0x78) }},
		{"foreign cluster", ReasonForeign, func(_ *testing.T, f *fixture) { f.in.Cluster = id(0xc9) }},
		{"checkpoint differs from CUT", ReasonBinding, func(t *testing.T, f *fixture) {
			f.man.CheckpointSHA256 = strings.Repeat("0d", 32)
			f.seal(t)
		}},
		{"barrier is not the RELEASED ref", ReasonBinding, func(_ *testing.T, f *fixture) { f.in.ReleasedRef.Sequence++ }},
		{"CUT of another set", ReasonBinding, func(_ *testing.T, f *fixture) { f.in.Cut.Set = id(0x5f) }},
		{"set aborted", ReasonBinding, func(_ *testing.T, f *fixture) { f.in.Released.Phase = snapshot.PhaseAborted }},
		{"missing component", ReasonMissing, func(t *testing.T, f *fixture) {
			f.man.Storage = f.man.Storage[1:]
			f.seal(t)
		}},
		{"dataset GUID mismatch in manifest", ReasonStorage, func(t *testing.T, f *fixture) {
			f.man.Storage[2].DatasetGUID = "999"
			f.seal(t)
		}},
		{"ack entry hash differs", ReasonStorage, func(_ *testing.T, f *fixture) { f.in.Acks[0].Entry = hash(0xee) }},
		{"ack of another barrier", ReasonStorage, func(_ *testing.T, f *fixture) { f.in.Acks[1].Barrier = logRef(9, snapshot.BarrierKind) }},
		{"one ack missing", ReasonStorage, func(_ *testing.T, f *fixture) { f.in.Acks = f.in.Acks[1:] }},
		{"inventory not verified", ReasonInventory, func(_ *testing.T, f *fixture) { f.in.Inventory = f.in.Inventory[:len(f.in.Inventory)-1] }},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t)
			c.mutate(t, f)
			_, err := verifySet(f.in)
			requireReason(t, err, c.reason)
		})
	}
}

func TestComponentsAndRoutes(t *testing.T) {
	f := newFixture(t)
	facts, err := verifySet(f.in)
	if err != nil {
		t.Fatal(err)
	}
	// Whole closure, every node stopped: the rollback route.
	restored, err := verifyComponents(f.in, facts)
	if err != nil {
		t.Fatal(err)
	}
	route, got, err := classify(f.in, facts, restored)
	if err != nil || route != RouteRollback || len(got) != 3 {
		t.Fatalf("whole closure: %v %v %v", route, got, err)
	}
	// One replica, the others running: the rejoin route.
	one := f.in
	one.Components = nil
	for _, c := range f.in.Components {
		if c.Node == id(0x0c) {
			one.Components = append(one.Components, c)
		}
	}
	one.Nodes = []Node{{ID: id(0x0a), Running: true}, {ID: id(0x0b), Running: true}, {ID: id(0x0c)}}
	restored, err = verifyComponents(one, facts)
	if err != nil {
		t.Fatal(err)
	}
	route, got, err = classify(one, facts, restored)
	if err != nil || route != RouteRejoin || len(got) != 1 || got[0] != id(0x0c) {
		t.Fatalf("one replica: %v %v %v", route, got, err)
	}
}

type componentCase struct {
	name   string
	reason Reason
	mutate func(*fixture)
}

func componentCases() []componentCase {
	only := func(f *fixture, n record.UUID) {
		var keep []Component
		for _, c := range f.in.Components {
			if c.Node == n {
				keep = append(keep, c)
			}
		}
		f.in.Components = keep
	}
	return append([]componentCase{
		{"snapshot GUID mismatch", ReasonGUID, func(f *fixture) { f.in.Components[0].SnapshotGUID++ }},
		{"dataset GUID mismatch", ReasonGUID, func(f *fixture) { f.in.Components[4].DatasetGUID++ }},
		{"publication enabled", ReasonPublication, func(f *fixture) { f.in.Components[3].Publication = true }},
		{"unknown component", ReasonMissing, func(f *fixture) { f.in.Components[2].Dataset = "hfsdata9/data/hfs-run-7/v9" }},
		{"repeated component", ReasonMissing, func(f *fixture) { f.in.Components[1] = f.in.Components[0] }},
		{"target is a live directory", ReasonLiveTarget, func(f *fixture) { f.in.Components[5].Target = f.in.Nodes[1].Live[0] }},
		{"target below a live directory", ReasonLiveTarget, func(f *fixture) { f.in.Components[5].Target = f.in.Nodes[2].Live[0] + "/journal" }},
		{"target above a live directory", ReasonLiveTarget, func(f *fixture) { f.in.Components[5].Target = f.root }},
		{"shared target", ReasonLiveTarget, func(f *fixture) { f.in.Components[1].Target = f.in.Components[0].Target }},
		{"node missing its journal", ReasonMissing, func(f *fixture) {
			only(f, id(0x0c))
			f.in.Components = f.in.Components[:2]
		}},
		{"live sibling beneath its daemon", ReasonLiveSibling, func(f *fixture) {
			only(f, id(0x0c))
			f.in.Nodes[2].Running = true
		}},
		{"whole closure while serving", ReasonServing, func(f *fixture) { f.in.Nodes[0].Running = true; f.in.Nodes[0].Live = nil }},
		{"two of three", ReasonPartial, func(f *fixture) {
			var keep []Component
			for _, c := range f.in.Components {
				if c.Node != id(0x0a) {
					keep = append(keep, c)
				}
			}
			f.in.Components = keep
		}},
		{"nothing restored", ReasonMissing, func(f *fixture) { f.in.Components = nil }},
	}, nodeStateCases(only)...)
}

// nodeStateCases refuse unknown daemon state: it is never read as stopped.
func nodeStateCases(only func(*fixture, record.UUID)) []componentCase {
	return []componentCase{
		// Unknown daemon state refuses: it is never read as stopped.
		{"whole closure, node state not given", ReasonNodeState, func(f *fixture) { f.in.Nodes = nil }},
		{"one replica, its state not given", ReasonNodeState, func(f *fixture) {
			only(f, id(0x0c))
			f.in.Nodes = f.in.Nodes[:2]
		}},
		{"one replica, a sibling's state not given", ReasonNodeState, func(f *fixture) {
			only(f, id(0x0c))
			f.in.Nodes = f.in.Nodes[1:]
		}},
		{"node state given twice", ReasonNodeState, func(f *fixture) {
			only(f, id(0x0c))
			f.in.Nodes = append(f.in.Nodes, Node{ID: id(0x0c), Running: true})
		}},
		{"state of a node outside the allowlist", ReasonNodeState, func(f *fixture) {
			f.in.Nodes = append(f.in.Nodes, Node{ID: id(0x0d)})
		}},
	}
}

func TestComponentRefusals(t *testing.T) {
	cases := componentCases()
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t)
			facts, err := verifySet(f.in)
			if err != nil {
				t.Fatal(err)
			}
			c.mutate(f)
			restored, err := verifyComponents(f.in, facts)
			if err == nil {
				_, _, err = classify(f.in, facts, restored)
			}
			requireReason(t, err, c.reason)
		})
	}
}
