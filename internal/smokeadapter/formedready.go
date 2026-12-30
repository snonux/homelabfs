package smokeadapter

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/labrunner"
)

// What L01 and L09 ask the nodes of a volume on three nodes. As in L07, a node's answer shows
// that it received the owner's newest slot, has it on its disk and rebuilt the volume from that.

// maxLag is how long the nodes may need in L09, from the owner's answer after the probe on,
// until all of them have its newest slot: a node that is still behind has no bounded lag. In
// it is the time of the questions, of which one alone can take inspectSeconds.
const maxLag = 2 * time.Minute

// slotNow is where the owner's daemon says that the volume is.
func slotNow(at *admin.Position, m made) (uint64, error) {
	if at == nil || at.Volume != m.VolumeID || at.Sequence == 0 {
		return 0, refused("the owner's daemon names no slot of volume %s: %+v", m.VolumeID, at)
	}
	return at.Sequence, nil
}

// replicasReady is that part of L01: every node beside the owner has the candidate, and every
// node has the owner's newest slot with the tree of a new volume.
func (a adapter) replicasReady(ctx context.Context, t *Transport, v labrunner.SmokeVolume, owner daemonFacts, f findings) error {
	const check = "replicas-ready"
	m, err := readMade(t.req)
	var slot uint64
	if err == nil {
		err = errors.Join(m.peersOf(v), owner.mine(m))
	}
	if err == nil {
		slot, err = slotNow(owner.Status.Volumes[0].SourcePosition, m)
	}
	var digest string
	if err == nil {
		var empty expected
		if empty, err = expectedOf(t.req, nil); err == nil {
			digest, err = empty.digest(slot)
		}
	}
	if err != nil {
		return f.note(check, "records", nil, err)
	}
	if err := a.othersReady(ctx, t, v, f); err != nil || f.open("connection") {
		return err
	}
	return a.allHave(ctx, t, v, m, slot, digest, check, f)
}

// allHave asks every node for slot and wants digest from each.
func (a adapter) allHave(ctx context.Context, t *Transport, v labrunner.SmokeVolume, m made, slot uint64, digest, check string, f findings) error {
	points, err := a.askAll(ctx, t, v, m, slot, check, f)
	for _, p := range points {
		if p.Digest != digest {
			f.lacks(check, fmt.Sprintf("%s: at slot %d it has not the expected tree, %s", p.Node, slot, digest))
		}
	}
	return err
}

// lag is bounded-lag of L09: every node has the slot that the owner's daemon named after the
// probe, with the tree of all that the run wrote, before maxLag is over.
func (a adapter) lag(ctx context.Context, t *Transport, v labrunner.SmokeVolume, m made, owner daemonFacts, f findings) error {
	const check = "bounded-lag"
	slot, err := slotNow(owner.Status.Volumes[0].SourcePosition, m)
	if err == nil {
		err = m.nodesOf(v)
	}
	var digest string
	if err == nil {
		var want expected
		if want, err = expectedOf(t.req, append(slices.Clone(treeSteps), "L09")); err == nil {
			digest, err = want.digest(slot)
		}
	}
	if err != nil {
		return f.note(check, "records", nil, err)
	}
	ctx, cancel := context.WithTimeout(ctx, maxLag)
	defer cancel()
	return a.allHave(ctx, t, v, m, slot, digest, check, f)
}
