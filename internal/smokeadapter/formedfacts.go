package smokeadapter

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"git.buetow.org/homelabfs/internal/labrunner"
)

// What live.daemon_facts asks of a volume on three nodes: each of the three daemons is held to
// what it said itself after create, and to the limits that the daemon of one node has. Only
// node A says the used bytes.

// nodeFacts asks the daemon of one node whether it still does its part of v. A node beside the
// owner is first looked at, if this step did not do that yet: nothing else than the candidate is
// started there.
func (t *Transport) nodeFacts(ctx context.Context, v labrunner.SmokeVolume, m made, n formed) (daemonFacts, error) {
	if !t.candidate[n.on] {
		if err := t.CheckSystem(ctx, n.on); err != nil {
			return daemonFacts{}, err
		}
		if _, err := t.versionsOn(ctx, n.on, candidate(t.req.Plan)); err != nil {
			return daemonFacts{}, err
		}
	}
	d, err := t.daemonOn(ctx, n.on, v)
	if err != nil {
		return d, err
	}
	if n.on == Host {
		return d, errors.Join(d.ready(v), d.mine(m))
	}
	return d, d.partOf(v, m, n)
}

// partOf says why the daemon beside the owner's does not do its part, or nothing. A passes calls
// on. B serves nobody, and all that it says is that it answers and knows its part.
func (d daemonFacts) partOf(v labrunner.SmokeVolume, m made, n formed) error {
	if d.Volume.VolumeID != m.VolumeID || d.Volume.NodeID != m.Nodes[n.name] {
		return refused("the node has volume %q of node %q, create made %s of %s", d.Volume.VolumeID, d.Volume.NodeID, m.VolumeID, m.Nodes[n.name])
	}
	s := d.NFS
	if n.role == "b" {
		if s.Enabled || s.Serving {
			return refused("node B says that it has an export: enabled %v, serving %v", s.Enabled, s.Serving)
		}
		return nil
	}
	if want := fmt.Sprintf("%s:%d", n.address, v.NFSPort); !s.Enabled || !s.Serving || s.DomainClosed || s.Epoch != v.Epoch || s.Listen != want {
		return refused("node A does not serve epoch %d at %s: enabled %v, serving %v, closed %v, epoch %d, %.100q", v.Epoch, want, s.Enabled, s.Serving, s.DomainClosed, s.Epoch, s.Listen)
	}
	return nil
}

// peersBefore records what the daemons beside the owner's say after create. One that does not
// answer, or does not know its host yet, is asked again a few times. What is then still missing
// stays missing in the record, and no later step can prove the health.
func (a adapter) peersBefore(ctx context.Context, t *Transport, v labrunner.SmokeVolume, m made) error {
	for name := range otherReplicas(v) {
		p := m.Peers[name]
		for n := 0; ; n++ {
			d, err := t.daemonOn(ctx, replicaOn(name), v)
			if isUncertain(err) {
				return err
			}
			if err == nil {
				p.Before = &hostBefore{Generation: d.Volume.Generation, Host: d.NFS.Host, Asked: d.asked}
			}
			if err == nil && hostKnown(d.NFS.Host) == nil || n == maxAsks || !pauseFor(ctx, a.pause) {
				break
			}
		}
		m.Peers[name] = p
	}
	return nil
}

// nodesUnchanged is hostUnchanged for each of the three nodes.
func (a adapter) nodesUnchanged(ctx context.Context, t *Transport, v labrunner.SmokeVolume, m made) (map[string]hostCompared, error) {
	seen, why := map[string]hostCompared{}, map[string]error{}
	if err := m.peersOf(v); err != nil {
		return seen, err
	}
	for looks := 0; ; looks++ {
		again := false
		for _, n := range formedNodes(v) {
			if _, asked := seen[n.name]; asked && !errors.Is(why[n.name], errSameLook) {
				continue
			}
			c, err := t.compareNode(ctx, v, m, n)
			if isUncertain(err) {
				return seen, err
			}
			seen[n.name], why[n.name] = c, err
			again = again || errors.Is(err, errSameLook)
		}
		if !again || looks == maxLooks || !pauseFor(ctx, a.pause) {
			return seen, byNode(why)
		}
	}
}

// compareNode is compareHost for a node of three. The generation is the authority's there and
// survives a restart, so the time proves the run. The daemon began at most Passed seconds before
// its later answer if it was started after create began to ask. If it runs for longer, the
// daemon that answers now ran already when create asked, and only one can hold the control
// directory. That trusts the controller's clock not to be set back between the two steps. A
// clock that is set forward, or a host that slept, fails the check.
func (t *Transport) compareNode(ctx context.Context, v labrunner.SmokeVolume, m made, n formed) (hostCompared, error) {
	before := m.Before
	if n.on != Host {
		before = m.Peers[n.name].Before
	}
	c := t.since(before)
	c.node = n.name
	d, err := t.nodeFacts(ctx, v, m, n)
	c.After.Host = d.NFS.Host
	if err != nil {
		return c, err
	}
	c.After.Generation, c.After.Asked = d.Volume.Generation, d.asked
	if n.on == Host { // as create took it
		c.After.Generation = d.Status.Volumes[0].Generation
	}
	if before != nil {
		passed := d.answered.Sub(before.Asked)
		if before.Asked.IsZero() || passed < 0 {
			return c, refused("create asked at %v by the controller's clock, and now it is %v", before.Asked, d.answered)
		}
		seconds := int64((passed + time.Second - 1) / time.Second)
		c.Passed = &seconds
	}
	return c, errors.Join(c.sameRun(), c.space())
}

// byNode is one error that names each node with its reason, or nil. The reasons are cut, so that
// a long one does not hide the next node.
func byNode(why map[string]error) error {
	var all []string
	for _, name := range slices.Sorted(maps.Keys(why)) {
		if err := why[name]; err != nil {
			all = append(all, fmt.Sprintf("%s: %.*s", name, maxText/4, err))
		}
	}
	if len(all) == 0 {
		return nil
	}
	return refused("%s", strings.Join(all, "; "))
}

// resources is L09's look at what the volume uses. On three nodes the used bytes are A's, and
// disk and memory are those of each node, within the limits that one node has.
func (t *Transport) resources(ctx context.Context, v labrunner.SmokeVolume, m made, before, after daemonFacts) (any, error) {
	if v.Formation == nil {
		return resourcesOf(t.req.Plan, v, before, after)
	}
	seen, why := map[string]resources{}, map[string]error{}
	for _, n := range formedNodes(v) {
		d := after
		if n.on != Host {
			var err error
			if d, err = t.nodeFacts(ctx, v, m, n); isUncertain(err) {
				return seen, err
			} else if err != nil {
				why[n.name] = err
				continue
			}
		}
		r, used := useOf(t.req.Plan, v, d), new(uint64) // B and C do not say them
		if n.role == "a" {
			used = d.NFS.UsedBytes
		}
		if n.on == Host {
			r.Before = &before.NFS.Usage
		}
		seen[n.name], why[n.name] = r, r.within(used)
	}
	return seen, byNode(why)
}

// lastUsedAtA is lastUsed for a volume on three nodes. No daemon was told to stop yet.
func (t *Transport) lastUsedAtA(ctx context.Context, v labrunner.SmokeVolume, m made) (*uint64, error) {
	n := formedNodes(v)[0]
	d, err := t.nodeFacts(ctx, v, m, n)
	if isUncertain(err) {
		return nil, err
	}
	var used *uint64
	if err == nil {
		used, err = usedWithin(d.NFS.UsedBytes, v)
	}
	if err != nil {
		return nil, refused("%s: %w", n.name, err)
	}
	return used, nil
}
