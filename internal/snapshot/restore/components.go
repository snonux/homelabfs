package restore

import (
	"bytes"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// verifyComponents maps every restored component to exactly one storage
// entry, checks its received GUIDs and that it stays gated, and refuses a
// target that is, lies inside, or holds a live directory of an admitted
// node. It returns the set of restored components by key.
func verifyComponents(in Input, f setFacts) (map[key]bool, error) {
	if len(in.Components) == 0 {
		return nil, refuse(ReasonMissing, "nothing restored")
	}
	restored := map[key]bool{}
	targets := map[string]bool{}
	for _, c := range in.Components {
		k := key{c.Node, c.Dataset}
		e, ok := f.entries[k]
		if !ok || restored[k] {
			return nil, refuse(ReasonMissing, "component %s %s is not in the set or repeats", c.Node, c.Dataset)
		}
		restored[k] = true
		if strconv.FormatUint(c.DatasetGUID, 10) != e.DatasetGUID || strconv.FormatUint(c.SnapshotGUID, 10) != e.SnapshotGUID {
			return nil, refuse(ReasonGUID, "component %s received dataset/snapshot GUID %d/%d, manifest %s/%s",
				c.Dataset, c.DatasetGUID, c.SnapshotGUID, e.DatasetGUID, e.SnapshotGUID)
		}
		if c.Publication {
			return nil, refuse(ReasonPublication, "component %s has publication enabled", c.Dataset)
		}
		target := filepath.Clean(c.Target)
		if c.Target == "" || targets[target] {
			return nil, refuse(ReasonLiveTarget, "component %s has no private target or shares one", c.Dataset)
		}
		targets[target] = true
		if live, ok := overlapsLive(target, in.Nodes); ok {
			return nil, refuse(ReasonLiveTarget, "component %s target %s overlaps live directory %s", c.Dataset, target, live)
		}
	}
	return restored, nil
}

func overlapsLive(target string, nodes []Node) (string, bool) {
	for _, n := range nodes {
		for _, l := range n.Live {
			l = filepath.Clean(l)
			if within(target, l) || within(l, target) {
				return l, true
			}
		}
	}
	return "", false
}

// within reports whether p is dir or lies below it.
func within(p, dir string) bool {
	return p == dir || strings.HasPrefix(p, strings.TrimSuffix(dir, string(filepath.Separator))+string(filepath.Separator))
}

// classify derives the route. Every restored node must have all of its
// components restored. The whole closure while nothing runs is the
// rollback route; one node whose daemon is stopped is the rejoin route;
// anything else is refused.
func classify(in Input, f setFacts, restored map[key]bool) (Route, []record.UUID, error) {
	var nodes []record.UUID
	for k := range restored {
		if !slices.Contains(nodes, k.node) {
			nodes = append(nodes, k.node)
		}
	}
	slices.SortFunc(nodes, func(a, b record.UUID) int { return bytes.Compare(a[:], b[:]) })
	for k := range f.entries {
		if slices.Contains(nodes, k.node) && !restored[k] {
			return 0, nil, refuse(ReasonMissing, "node %s restored without component %s", k.node, k.dataset)
		}
	}
	running, err := nodeStates(in, f)
	if err != nil {
		return 0, nil, err
	}
	if slices.Equal(nodes, f.nodes) {
		for _, n := range in.Nodes {
			if n.Running {
				return 0, nil, refuse(ReasonServing, "whole-closure restore while node %s runs", n.ID)
			}
		}
		return RouteRollback, nodes, nil
	}
	if len(nodes) != 1 {
		return 0, nil, refuse(ReasonPartial, "%d of %d nodes restored", len(nodes), len(f.nodes))
	}
	if running[nodes[0]] {
		return 0, nil, refuse(ReasonLiveSibling, "node %s is restored beneath its running daemon", nodes[0])
	}
	return RouteRejoin, nodes, nil
}

// nodeStates requires exactly one daemon state per allowlist node and none
// for any other node. An unknown state is refused, never read as stopped:
// otherwise a missing entry would let a live sibling be rolled back
// beneath its daemon.
func nodeStates(in Input, f setFacts) (map[record.UUID]bool, error) {
	running := map[record.UUID]bool{}
	for _, n := range in.Nodes {
		if _, dup := running[n.ID]; dup || !slices.Contains(f.nodes, n.ID) {
			return nil, refuse(ReasonNodeState, "node %s state is repeated or the node is outside the allowlist", n.ID)
		}
		running[n.ID] = n.Running
	}
	for _, n := range f.nodes {
		if _, ok := running[n]; !ok {
			return nil, refuse(ReasonNodeState, "node %s daemon state is not given", n)
		}
	}
	return running, nil
}
