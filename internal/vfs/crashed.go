package vfs

import (
	"bytes"
	"maps"
	"slices"
)

// Crashed is a new simulator with what a crash of s at this moment would leave under config. s goes on as if nothing
// had been. So a test can look at a crash at each step of one run, and at several outcomes of the same crash.
func (s *Simulator) Crashed(config Config) (*Simulator, error) {
	out, err := NewSimulator(config)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	out.generation, out.linked = s.generation, s.linked
	out.nodes = make([]*memNode, len(s.nodes))
	for i, n := range s.nodes {
		if n == nil {
			continue
		}
		c := *n
		c.data, c.syncedData = bytes.Clone(n.data), bytes.Clone(n.syncedData)
		c.entries, c.syncedEntries = maps.Clone(n.entries), maps.Clone(n.syncedEntries)
		out.nodes[i] = &c
	}
	out.namespace = slices.Clone(s.namespace)
	for i, c := range out.namespace {
		out.namespace[i].entries, out.namespace[i].parents, out.namespace[i].dependencies = slices.Clone(c.entries), maps.Clone(c.parents), slices.Clone(c.dependencies)
	}
	out.lastChange = maps.Clone(s.lastChange)
	s.mu.Unlock()
	out.Crash()
	return out, nil
}
