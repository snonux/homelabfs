package normalnode

// The write floor (docs/spec/Checkpoints-W3-daemon-wiring.md, "The write floor"): a node of the
// client path begins nothing that its journal disk may not have the room to finish. A write that
// meets a full disk after its grant leaves the slot open, and then nobody can write any more.

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/replication/receiver"
)

// What one granted write may still put on the disk of a node. That is the same on each: the
// frames that it does not write itself it gets as copies.
const (
	// floorFrames: fragment, choice and result of the origin; the grant, three acceptances and
	// the selection of A.
	floorFrames = 3 + 5
	// floorFrameDisk is what a file system may take beside a frame: ZFS writes the record of
	// 128 KiB at the end of a file anew before it frees the old one.
	floorFrameDisk = 128 << 10
	// floorSlots: the open slot, and one that a lost session left behind it in doubt.
	floorSlots = 2
)

// ErrWriteFloor says that the disk may not have the room for all that a new write needs.
var ErrWriteFloor = errors.New("normalnode: below the write floor")

// diskRoom answers for the disk of the journals. nil has room for everything: a node without
// the client path has no floor.
type diskRoom struct {
	ask SpaceSource
	// slot is what one granted write may need here.
	slot uint64
	// run is what the run that has the closure may still need (RunGate).
	run atomic.Uint64
}

func newDiskRoom(ask SpaceSource, l logicalview.Limits) *diskRoom {
	if ask == nil {
		return nil
	}
	return &diskRoom{ask: ask, slot: slotBytes(l)}
}

// slotBytes bounds a frame of a slot as the stream's own reserve does, by its grant. That has the
// claim, whose size the view bounds, with its request beside it.
func slotBytes(l logicalview.Limits) uint64 {
	return floorFrames * (2*uint64(l.WithDefaults().MaxClaimBytes) + segment.SlotFrameOverhead + floorFrameDisk)
}

// kept is what must stay free for the writes that were granted. Whatever can wait stops there:
// the copies of other nodes' frames and the receiver's checkpoints, but for what a trim
// waits for (trimFrame).
func (d *diskRoom) kept() uint64 { return floorSlots*d.slot + d.run.Load() }

// floor is what must be free for a new write: what is kept, and as much again. So the copies of
// what was granted before do not stop as soon as new writes do.
func (d *diskRoom) floor() uint64 {
	if d == nil {
		return 0
	}
	return 2*floorSlots*d.slot + d.run.Load()
}

// holdRun is begin for a run of the phase engine with so many frames and bytes at most in
// all of A's streams together. It holds their room until dropRun.
func (d *diskRoom) holdRun(ctx context.Context, frames, bytes int) error {
	if d == nil {
		return nil
	}
	d.run.Store(uint64(frames)*floorFrameDisk + uint64(bytes))
	err := d.begin(ctx, 1)
	if err != nil {
		d.dropRun()
	}
	return err
}

func (d *diskRoom) dropRun() {
	if d != nil {
		d.run.Store(0)
	}
}

// begin refuses a new write, with n in all whose grant may still come. An unknown space refuses
// too, but as something that a client may try again.
func (d *diskRoom) begin(ctx context.Context, n int) error {
	if d == nil {
		return nil
	}
	s, err := d.ask(ctx)
	if err != nil {
		return fmt.Errorf("%w: the free space is unknown: %w: %w", ErrWriteFloor, fsapi.Unavailable, err)
	}
	if need := d.floor() + uint64(max(n, 1)-1)*d.slot; s.Free < need {
		return fmt.Errorf("%w: %d bytes are free and a new write needs %d: %w", ErrWriteFloor, s.Free, need, fsapi.NoSpace)
	}
	return nil
}

// spares reports whether size bytes that can wait may be written now.
func (d *diskRoom) spares(ctx context.Context, size int) bool {
	if d == nil {
		return true
	}
	s, err := d.ask(ctx)
	return err == nil && s.Free >= d.kept()+uint64(size)+floorFrameDisk
}

// trimFrame is a frame that a trim waits for. It may go below what is kept, down to the room of
// one slot: trims are what frees the disk, and without it this node ends those of every other node
// too. The open slot keeps its room; what this can take is that of a second one in doubt.
//
// The value is how many small files must fit above the slot: the frame, and all that comes after it
// on the way to an unlink. So none takes the room of what it makes way for, and a trim of this
// node, which gives room back without any other, needs the least.
type trimFrame uint64

const (
	// ownRelease has the intent and the anchor with it, which are not asked for again: they are
	// written just before the unlinks, when waiting helps nobody.
	ownRelease trimFrame = 3 + iota
	awaitedCheckpoint
	copiedRelease
	copiedCheckpoint
	// smallFile is one of them on the disk.
	smallFile = segment.CheckpointRoomBytes + floorFrameDisk
)

func (d *diskRoom) sparesTrim(ctx context.Context, f trimFrame) bool {
	if d == nil {
		return true
	}
	s, err := d.ask(ctx)
	return err == nil && s.Free >= d.slot+d.run.Load()+uint64(f)*smallFile
}

// sparesCheckpoint is spares for a receiver checkpoint of this node. awaited: a trim waits for it.
func (d *diskRoom) sparesCheckpoint(ctx context.Context, awaited bool) bool {
	if awaited {
		return d.sparesTrim(ctx, awaitedCheckpoint)
	}
	return d.spares(ctx, segment.CheckpointRoomBytes)
}

// sparesCopy is spares for a frame of size bytes in the copy of another node's stream.
func (d *diskRoom) sparesCopy(ctx context.Context, size int, frame receiver.CopyFrame) bool {
	switch {
	case frame == receiver.CopiedCheckpoint && size <= segment.CheckpointRoomBytes:
		return d.sparesTrim(ctx, copiedCheckpoint)
	case frame == receiver.CopiedRelease && size <= segment.CheckpointRoomBytes:
		return d.sparesTrim(ctx, copiedRelease)
	}
	return d.spares(ctx, size)
}

// sparesAgain is asked before the creators send again what found no room. It wants the room of a
// whole slot, so that a disk at the bound does not have them send for each single frame.
func (d *diskRoom) sparesAgain(ctx context.Context) bool {
	return d == nil || d.spares(ctx, int(d.slot))
}
