package normalnode

// What the releases of this node that wait hold of the room below what is kept (task 8l5;
// docs/spec/Checkpoints-W3-daemon-wiring.md, "The write floor", L2 and L3).

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/replication/receiver"
	"git.buetow.org/homelabfs/internal/retention"
)

// trimHold is what a question about a frame of a trim must know of this node's own releases.
// The zero value is that of a node of which none waits.
type trimHold struct {
	// owed are the releases whose intent and anchor are still due. Two small files are held for
	// each, from its write until its unlinks, and no question may give them away.
	owed int
	// helps: one of them waits for the other nodes. Then a further release of this node could
	// not end before it, so nothing is kept for one, and what the trims of the others wait for
	// goes down to what is held: two low nodes free each other so.
	helps bool
	// unknown: this node trims, and no round has looked at each of its streams since the start
	// without a pass that ended as blocked. It does not know which releases wait, so nothing
	// goes below what is kept.
	unknown bool
}

// releaseState is what the last passes found of the release of one stream.
type releaseState uint8

const (
	// releaseOwed was found waiting once, and a later pass ended otherwise without the unlinks.
	releaseOwed releaseState = iota + 1
	// releaseWaits: the last pass found it waiting for the other nodes.
	releaseWaits
)

// heldRoom is the disk of a node whose releases hold h. by, when set, names the streams that
// hold, for the refusal that an operator reads.
type heldRoom struct {
	d  *diskRoom
	h  trimHold
	by string
}

func (d *diskRoom) with(h trimHold) heldRoom { return heldRoom{d: d, h: h} }

// files is how many small files f needs above the slot and what is held.
func (f trimFrame) files(helps bool) uint64 {
	if helps && f > ownRelease {
		return uint64(min(f, copiedRelease+1) - ownRelease)
	}
	return uint64(f)
}

func (r heldRoom) sparesTrim(ctx context.Context, f trimFrame) bool {
	d := r.d
	if d == nil {
		return true
	}
	if r.h.unknown {
		return d.spares(ctx, segment.CheckpointRoomBytes)
	}
	s, err := d.ask(ctx)
	return err == nil && s.Free >= d.slot+d.run.Load()+(f.files(r.h.helps)+2*uint64(r.h.owed))*smallFile
}

// sparesCheckpoint is spares for a receiver checkpoint of this node. awaited: a trim waits for it.
func (r heldRoom) sparesCheckpoint(ctx context.Context, awaited bool) bool {
	if awaited {
		return r.sparesTrim(ctx, awaitedCheckpoint)
	}
	return r.d.spares(ctx, segment.CheckpointRoomBytes)
}

// sparesCopy is spares for a frame of size bytes in the copy of another node's stream.
func (r heldRoom) sparesCopy(ctx context.Context, size int, frame receiver.CopyFrame) bool {
	switch {
	case frame == receiver.CopiedCheckpoint && size <= segment.CheckpointRoomBytes:
		return r.sparesTrim(ctx, copiedCheckpoint)
	case frame == receiver.CopiedRelease && size <= segment.CheckpointRoomBytes:
		return r.sparesTrim(ctx, copiedRelease)
	}
	return r.d.spares(ctx, size)
}

// release refuses a new release of this node, and says why. h is what the releases of its other
// streams hold. Below what is kept there is one at a time: a second one stands behind the first
// in the same stream, so nobody confirms it sooner, and it takes the room that helps needs.
func (r heldRoom) release(ctx context.Context) error {
	if r.d == nil {
		return nil
	}
	if (r.h.unknown || r.h.owed > 0) && !r.d.spares(ctx, segment.CheckpointRoomBytes) {
		why := "another release of this node waits" + r.by
		if r.h.unknown {
			why = "no pass has looked at every stream of this node yet"
		}
		return fmt.Errorf("%w: the release of a trim waits: the disk is below what is kept, and %s", ErrWriteFloor, why)
	}
	if !r.sparesTrim(ctx, ownRelease) {
		return fmt.Errorf("%w: the release of a trim waits for room", ErrWriteFloor)
	}
	return nil
}

// noteRelease keeps what the pass p found of the release of s. The caller holds trimMu.
func (c *CatchUp) noteRelease(s record.OriginStream, p gcPass) {
	switch {
	case errors.Is(p.err, retention.ErrNotDischarged) && p.trim.Release != (record.NormalRef{}):
		c.releases[s] = releaseWaits
	case p.err == nil && p.trim.Through > 0: // its unlinks are done
		delete(c.releases, s)
	case c.releases[s] == releaseWaits:
		c.releases[s] = releaseOwed // fail closed: its two files stay held, and it helps nobody
	}
}

// hold is what the releases of this node hold.
func (c *CatchUp) hold() trimHold { return c.holdBut(record.OriginStream{}) }

// holdBut is hold without the release of s: a new one of s takes its place.
func (c *CatchUp) holdBut(s record.OriginStream) trimHold {
	c.trimMu.Lock()
	defer c.trimMu.Unlock()
	h := trimHold{unknown: c.trimsOn && !c.lookedAtAll}
	for of, state := range c.releases {
		if of != s {
			h.owed++
			h.helps = h.helps || state == releaseWaits
		}
	}
	return h
}

// heldBy names the stream whose release holds room, the lowest one but s, and how many more do.
func (c *CatchUp) heldBy(s record.OriginStream) string {
	c.trimMu.Lock()
	defer c.trimMu.Unlock()
	var held []record.OriginStream
	for of := range c.releases {
		if of != s {
			held = append(held, of)
		}
	}
	if len(held) == 0 {
		return ""
	}
	first := slices.MinFunc(held, compareStreams)
	by := fmt.Sprintf(", for journal %s of node %s", first.Journal, first.Origin)
	if len(held) > 1 {
		by += fmt.Sprintf(" and %d more", len(held)-1)
	}
	return by
}

// looked says that trims begin, or with targets that a round of passes has looked at each of
// them. A release of a stream that is no target any more is forgotten then: no pass will ever
// end it, and its room would be held until a restart.
func (c *CatchUp) looked(targets []gcTarget) { c.lookedRound(targets, true) }

// lookedRound is looked for one round of trimAll. counted is false when a pass of that round
// ended as blocked: the node stays unknown, and a stream that is no target is still forgotten.
func (c *CatchUp) lookedRound(targets []gcTarget, counted bool) {
	c.trimMu.Lock()
	defer c.trimMu.Unlock()
	c.trimsOn = true
	if counted {
		c.lookedAtAll = c.lookedAtAll || targets != nil
	}
	if targets == nil {
		return
	}
	for of := range c.releases {
		if !slices.ContainsFunc(targets, func(t gcTarget) bool { return t.stream == of }) {
			delete(c.releases, of)
		}
	}
}

// lookedAtStream reports that the pass read the releases of its stream. A pass that ended as
// blocked, with an unknown floor or with an error before Trim ran, has not: a waiting release
// of that stream would still be unseen (R2 of the review of 8l5). A refusal of the write floor
// comes from Trim, after that look: a waiting release would have ended the pass as not discharged.
func (p gcPass) lookedAtStream() bool {
	looked := errors.Is(p.err, retention.ErrNotDischarged) || errors.Is(p.err, ErrWriteFloor)
	if looked || p.trim.Through > 0 || p.trim.Release != (record.NormalRef{}) {
		return true
	}
	if p.err != nil {
		return false
	}
	for _, r := range p.blocked {
		if r.Unknown {
			return false
		}
	}
	return true
}

// countsForLook is lookedAtStream, except that a copy whose pass ends as blocked for want of
// this lifetime's checkpoint does not keep the round from counting: a low node cannot take that
// checkpoint while it is unknown, and the releases of this node stand in its own streams.
func (p gcPass) countsForLook(target gcTarget) bool {
	if p.lookedAtStream() {
		return true
	}
	if target.copies == nil || p.err != nil {
		return false
	}
	for _, r := range p.blocked {
		if r.Unknown {
			return true
		}
	}
	return false
}

// blockedUnknown reports that the pass ended as blocked with an unknown floor.
func (p gcPass) blockedUnknown() bool {
	if p.err != nil {
		return false
	}
	for _, r := range p.blocked {
		if r.Unknown {
			return true
		}
	}
	return false
}
