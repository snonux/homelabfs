package fsservice

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sync/atomic"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/storage"
	"git.buetow.org/homelabfs/internal/vfs"
)

// The disk reserve (task el5; design D13, 5.3 "Short of space";
// docs/spec/Durability/05-full-dataset.md). A write that meets a full disk in the middle
// blocks the volume, and a start on a full disk has no room for its workspace. So with
// Config.DiskReserve a command that grows the volume gets NoSpace, before anything of it is
// written, when it would leave less than the reserve. The reserve is worked out from what the
// volume holds, not from fixed limits, so a small volume has a small one:
//
//	stop    the commit of both layers, the journal's end, all that is owed (releases, reclaims)
//	start   one start with a new workspace; nothing with Storage.Reuse, which has no new one
//	removes one remove of every name
//
// Growing commands leave all of it and freeSlack, for commands that free nothing and grow
// nothing (setattr) and for pins, which leave the three. Removes stop only at the first part:
// growing commands left the room for them, and if others filled the disk, a remove is the
// client's only way out. A remove that is refused there would have blocked the volume.
//
// The bounds below are for a file system with blocks of 4 KiB, and for ZFS with records of
// 128 KiB and no compression.
const (
	// diskSlack: a rotation, reservation files, the directories and the format of a
	// workspace, a shortened reclaim (at most a segment), and what ZFS writes anew at the end
	// of a file before it frees the old record.
	diskSlack = 4 << 20
	freeSlack = 1 << 20
	// startSlack: the directories and the format of a workspace, and the first frames.
	startSlack = 256 << 10
	// indexPerFrame bounds what the index takes for each frame of the journal at rest, and so
	// also what writing all of its pages anew takes, once. The most that was measured is 964
	// bytes (new directories with names of 250 bytes), 956 on ZFS (files of 4 KiB), and 1849
	// for symlinks with a text of 4 KiB, which the index holds.
	indexPerFrame = 2 << 10
	// objectDisk bounds the directory and the identity of an object. Both stay after its end.
	objectDisk = 16 << 10
	// removeDisk bounds one remove: its frames (three, 2 KiB) and their index, twice.
	removeDisk = 14 << 10
	// commandDisk: a frame and a payload block that begin or end within a record.
	commandDisk = 2 * 128 << 10
	// createDisk bounds the frames of a create and of its pin and release.
	createDisk = 16 << 10
)

// spaceAsker is a root that knows its file system. vfs.OS is one.
type spaceAsker interface {
	Space(context.Context) (vfs.Space, error)
}

// diskReserve is the state of the reserve. The worker owns it but for now.
type diskReserve struct {
	// now is the least that must be free for growing commands, 0 while unknown.
	now atomic.Uint64
	low bool // the last growing command was refused
}

// diskCost is what a command takes beside its frames.
type diskCost struct {
	bytes   int64 // written in any case, now
	objects int64 // made
	grows   int64 // by which the payload grows
}

// checkDiskReserve refuses a configuration whose roots cannot tell their space.
func (c *Config) checkDiskReserve() error {
	if !c.DiskReserve {
		return nil
	}
	for _, root := range []storage.Filesystem{c.Source, c.Workspace.Data} {
		if _, ok := root.(spaceAsker); !ok {
			return fmt.Errorf("%w: DiskReserve needs roots that know their free space", fsapi.Invalid)
		}
	}
	return nil
}

// diskFree is the smaller one of the free spaces of the journal and of the payload, which are
// one file system unless somebody mounted another. Each must hold the whole reserve then.
func (s *Service) diskFree(ctx context.Context) (uint64, error) {
	free := ^uint64(0)
	for _, root := range []storage.Filesystem{s.config.Source, s.config.Workspace.Data} {
		space, err := root.(spaceAsker).Space(ctx)
		if err != nil {
			return 0, fmt.Errorf("%w: the free space is unknown: %w", fsapi.IO, err)
		}
		free = min(free, space.Free)
	}
	return free, nil
}

// diskNeed is what must stay free for tier after a command of that cost.
func (s *Service) diskNeed(ctx context.Context, tier journalTier, cost diskCost) (int64, error) {
	totals, err := s.applied.Store.Totals(ctx)
	if err != nil {
		return 0, err
	}
	owed, err := s.owed(s.config.Workspace.ID, nil)
	if err != nil {
		return 0, err
	}
	frames := s.writer.Usage().Frames + owed.frames
	indexed := frames
	if s.config.Storage.Reuse {
		// A trimmed journal says nothing of what the index holds.
		indexed = int64(totals.Objects + totals.Retired + totals.Entries + totals.Pins + totals.Receipts)
	}
	need := diskSlack + indexed*indexPerFrame + owed.bytes + cost.bytes + cost.objects*objectDisk + max(0, cost.grows)
	if tier == removingTier {
		return need, nil
	}
	if !s.config.Storage.Reuse {
		use := s.applied.Store.PayloadUse()
		// The start replays the whole history, so it needs what the volume ever held at once.
		need += startDisk(frames, int64(totals.Objects+totals.Retired)+cost.objects, max(use.Peak, use.Now+cost.grows))
	}
	need += int64(totals.Names) * removeDisk
	if tier == growingTier {
		need += freeSlack
	}
	return need, nil
}

// startDisk is what a start takes to build a workspace from a journal.
func startDisk(frames, objects, payload int64) int64 {
	return frames*indexPerFrame + objects*objectDisk + payload
}

// admitDisk refuses a command with NoSpace that would not leave what its tier must leave.
// Nothing of it may be written before.
func (s *Service) admitDisk(ctx context.Context, tier journalTier, cost diskCost) error {
	if !s.config.DiskReserve || tier == serviceTier {
		return nil
	}
	need, err := s.diskNeed(ctx, tier, cost)
	if err != nil {
		return err
	}
	free, err := s.diskFree(ctx)
	if err != nil {
		return err
	}
	enough := free >= uint64(need)
	if tier == growingTier && s.disk.low == enough {
		s.disk.low = !enough
		if enough {
			s.logf("the disk has room again: %d bytes are free", free)
		} else {
			s.logf("the disk is short of space: %d bytes are free and a command that grows the volume must leave %d; until then such commands get NO_SPACE, and reads and removes go on", free, need)
		}
	}
	if !enough {
		return fsapi.NoSpace
	}
	return nil
}

// planCost is the cost of a planned mutation that writes data: a frame holds it, and the
// payload takes it too, also in a hole or anew over what is there.
func planCost(p *plan, data int) diskCost {
	c := diskCost{bytes: 2*int64(data) + commandDisk + createDisk, objects: int64(len(p.created))}
	for id, o := range p.objects {
		c.grows += storage.PayloadDisk(o.Attr.Size)
		if old, ok := p.original[id]; ok {
			c.grows -= storage.PayloadDisk(old.Attr.Size)
		}
	}
	return c
}

// publishDisk copies the reserve for whoever asks. Only the worker calls it, and the start.
func (s *Service) publishDisk(ctx context.Context) {
	if !s.config.DiskReserve || s.State() == Blocked {
		return
	}
	if need, err := s.diskNeed(ctx, growingTier, diskCost{}); err == nil {
		s.disk.now.Store(uint64(need))
	}
}

// DiskReserve is how much must be free for a command that grows the volume, without the
// command itself; false without Config.DiskReserve. It waits for neither the worker nor a
// disk. A blocked volume keeps the last one.
func (s *Service) DiskReserve() (uint64, bool) {
	n := s.disk.now.Load()
	return n, n != 0
}

// logDisk reports the reserve at a start, and that nothing is left to grow, if so.
func (s *Service) logDisk(ctx context.Context) {
	if !s.config.DiskReserve {
		return
	}
	s.publishDisk(ctx)
	free, err := s.diskFree(ctx)
	if err != nil {
		s.logAtStart(err.Error())
		return
	}
	need, _ := s.DiskReserve()
	s.logAtStart(fmt.Sprintf("disk reserve %d bytes, %d are free, %d are left to grow", need, free, max(free, need)-need))
}

// StartDisk bounds what a start takes that builds a new workspace from the journal of c. It
// reads the journal and writes nothing. A small volume needs little: room to grow or to stop is
// not in it, because no volume is refused at its start for being small (5.3).
func StartDisk(ctx context.Context, c Config) (need int64, err error) {
	first := fsapi.Position{Volume: c.Stream.Volume, Generation: c.Stream.Generation, Configuration: c.Stream.Configuration, Epoch: c.Stream.Epoch, Sequence: 1}
	r, err := segment.OpenReader(ctx, c.Source, c.Stream, c.Segment.Recovery, first)
	if err != nil {
		return 0, err
	}
	defer func() { err = errors.Join(err, r.Close()) }()
	sizes := map[fsapi.ObjectID]int64{} // what each payload takes
	var frames, now, peak int64
	resize := func(id fsapi.ObjectID, disk int64) {
		now += disk - sizes[id]
		sizes[id] = disk
		peak = max(peak, now)
	}
	resize(c.Storage.Root, storage.PayloadDisk(0))
	for {
		e, err := r.Next(ctx)
		if errors.Is(err, io.EOF) {
			return StartBound(frames, int64(len(sizes)), peak), nil
		}
		if err != nil {
			return 0, err
		}
		frames++
		switch p := e.Record.Payload.(type) {
		case record.Mutation:
			for _, o := range p.Redo.Objects {
				resize(o.Object, storage.PayloadDisk(int64(o.After.Size)))
			}
		case record.Reclaim:
			resize(p.Object, 0) // its directory stays, and so it still counts
		}
	}
}

// StartBound bounds what a start takes for a volume of that many frames and objects, whose
// payload files take payload at most (storage.PayloadDisk).
func StartBound(frames, objects, payload int64) int64 {
	return startSlack + startDisk(frames, objects, payload)
}
