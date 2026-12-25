package fsservice

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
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
//	aside   for some names, an NFS client's rename of a file that it still has open
//	free    1 MiB for commands that neither grow the volume nor free anything
//
// Each command may use some of them and must leave the rest (diskLine). A remove may use all
// but the first: if others filled the disk, it is the client's only way out, and there are no
// more removes than names. After a start with less space than its bound it may use the first
// as well (Config.TightSpace), but not with Storage.Reuse. What can be repeated without end and gives nothing back, such as
// cutting a file byte by byte or cutting holes, never gets into the part for the start (review of el5, F1).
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
	// objectDisk bounds the directory and the identity of an object. Both stay after its end.
	objectDisk = 16 << 10
	// asideDisk bounds one rename: its frames (two) and their index, twice. asideNames is for
	// how many names there is room: a client removes far fewer files that it has open.
	asideDisk  = 12 << 10
	asideNames = 256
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
	// index is of the whole journal, from the start on.
	index   indexUse
	payload payloadUse
}

// see counts one frame of the journal.
func (r *diskReserve) see(payload any) {
	r.index.see(payload)
	r.payload.see(payload)
}

// diskLine is how much of the reserve a command must leave.
type diskLine uint8

const (
	growingLine  diskLine = iota // leaves all: more bytes, objects or names
	standingLine                 // leaves all but free: setattr, pins, renames, writes in place, small cuts
	asideLine                    // leaves stop, start and removes
	removingLine                 // leaves stop: a name goes (but see textAnew), or a cut gives back more than it takes
)

// lineOf judges the plan, as 5.3 does: only what raises the bytes or the names grows.
func lineOf(c fsapi.Command, p *plan, cost diskCost) diskLine {
	names := 0
	for k, e := range p.entries {
		if e.Target != nil {
			names++
		}
		if p.inSource[k].Target != nil {
			names--
		}
	}
	if len(p.created) != 0 || names > 0 {
		return growingLine
	}
	for id, o := range p.objects {
		if old, ok := p.original[id]; ok && o.Attr.Size > old.Attr.Size {
			return growingLine
		}
	}
	switch {
	case names < 0 && cost.texts > 0: // more than one remove may take; the unlink still works
		return standingLine
	case names < 0 || -cost.grows >= removeDisk:
		return removingLine
	case c.Operation == fsapi.RenameOp && setAside(c.NewName) && !setAside(c.Name):
		return asideLine
	}
	return standingLine
}

// setAside: an NFS client makes a rename to such a name of the unlink of a file that it has
// open, and unlinks that name at the last close. The way back to another name is an ordinary
// rename, so each name gets here once.
func setAside(name string) bool { return strings.HasPrefix(name, ".nfs") }

// diskCost is what a command takes beside its frames.
type diskCost struct {
	bytes   int64 // written in any case, now
	objects int64 // made
	grows   int64 // by which the payload grows
	texts   int64 // of symlinks, that the index counts besides (textAnew)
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

// diskNeed is what must stay free at line after a command of that cost.
func (s *Service) diskNeed(ctx context.Context, line diskLine, cost diskCost) (int64, error) {
	if line == removingLine && s.config.TightSpace && !s.config.Storage.Reuse {
		// Not with a kept workspace: the next start goes on from it and asks for no room, but only
		// after a stop or in one that is whole. A stop without room would end that (review of gl5, J3).
		// If this is too little the volume or its stop fails, and the journal has it all.
		return cost.bytes + removeDisk, nil
	}
	totals, err := s.applied.Store.Totals(ctx)
	if err != nil {
		return 0, err
	}
	owed, err := s.owed(s.config.Workspace.ID, nil)
	if err != nil {
		return 0, err
	}
	frames := s.writer.Usage().Frames + owed.frames
	indexed := s.disk.index.disk(frames)
	if s.config.Storage.Reuse {
		// A trimmed journal says nothing of what the index holds.
		indexed = int64(totals.Objects+totals.Retired+totals.Entries+totals.Pins+totals.Receipts) * indexPerFrame
	}
	need := diskSlack + indexed + owed.bytes + cost.bytes + cost.objects*objectDisk + max(0, cost.grows)
	if line == removingLine {
		return need, nil
	}
	if !s.config.Storage.Reuse {
		use := &s.disk.payload
		// The start replays the whole history, so it needs what the volume ever held at once.
		need += startDisk(indexed, int64(totals.Objects+totals.Retired)+cost.objects, max(use.peak, use.now+cost.grows))
	}
	need += int64(totals.Names) * removeDisk
	if line <= standingLine && totals.Names > 0 {
		need += commandDisk + createDisk + min(int64(totals.Names), asideNames)*asideDisk
	}
	if line == growingLine {
		need += freeSlack
	}
	return need, nil
}

// startDisk is what a start takes to build a workspace from a journal whose index takes that much.
func startDisk(index, objects, payload int64) int64 {
	return index + objects*objectDisk + payload
}

// admitDisk refuses a command with NoSpace that would not leave what its line must leave.
// Nothing of it may be written before.
func (s *Service) admitDisk(ctx context.Context, line diskLine, cost diskCost) error {
	if !s.config.DiskReserve {
		return nil
	}
	need, err := s.diskNeed(ctx, line, cost)
	if err != nil {
		return err
	}
	free, err := s.diskFree(ctx)
	if err != nil {
		return err
	}
	enough := free >= uint64(need)
	if line == growingLine && s.disk.low == enough {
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
// payload takes it too, also in a hole or anew over what is there. A cut counts by the data
// that is stored behind the new end, and not by the size (gl5, G1): one in a hole frees nothing.
func (s *Service) planCost(ctx context.Context, p *plan, data int) (diskCost, error) {
	c := diskCost{bytes: 2*int64(data) + commandDisk + createDisk, objects: int64(len(p.created))}
	for id, o := range p.objects {
		if o.Attr.Kind == fsapi.Directory {
			continue
		}
		by := storage.PayloadOf(o.Attr)
		if old, ok := p.original[id]; ok {
			by = s.disk.payload.grows(id, old.Attr.Size, o.Attr.Size)
		}
		if by < 0 {
			back, err := s.applied.Store.GivesBack(ctx, id, o.Attr.Size, removeDisk)
			if err != nil {
				return c, err
			}
			by = max(by, -back)
		}
		c.grows += by
	}
	return c, nil
}

// publishDisk copies the reserve for whoever asks. Only the worker calls it, and the start.
func (s *Service) publishDisk(ctx context.Context) {
	if !s.config.DiskReserve || s.State() == Blocked {
		return
	}
	if need, err := s.diskNeed(ctx, growingLine, diskCost{}); err == nil {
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
	l, err := ReadJournal(ctx, c)
	return l.StartDisk, err
}

// JournalLook is what one reading of a whole journal tells, from its first frame to its end.
type JournalLook struct {
	StartDisk int64 // see the function
	// What it is made of: the frames, and those of them that only change what is there; the
	// bounds of the index and of all payload files, now and at their most; and the objects.
	Frames, InPlace, Index, PayloadNow, PayloadPeak, Objects int64
	// operations has the ID of every frame, objects the allocation of every object.
	operations, objects map[fsapi.UUID]bool
}

// HasOperation reports whether a frame of the journal has this ID.
func (l *JournalLook) HasOperation(id fsapi.UUID) bool { return l.operations[id] }

// HasObject reports whether the journal ever made an object with this allocation.
func (l *JournalLook) HasObject(allocation fsapi.UUID) bool { return l.objects[allocation] }

// ReadJournal reads the whole journal of c and writes nothing. One that does not begin at its
// first frame, or does not read cleanly to its end, is an error.
func ReadJournal(ctx context.Context, c Config) (l JournalLook, err error) {
	first := fsapi.Position{Volume: c.Stream.Volume, Generation: c.Stream.Generation, Configuration: c.Stream.Configuration, Epoch: c.Stream.Epoch, Sequence: 1}
	r, err := segment.OpenReader(ctx, c.Source, c.Stream, c.Segment.Recovery, first)
	if err != nil {
		return l, err
	}
	defer func() { err = errors.Join(err, r.Close()) }()
	l.operations, l.objects = map[fsapi.UUID]bool{}, map[fsapi.UUID]bool{}
	ever := map[fsapi.ObjectID]bool{c.Storage.Root: true} // a removed one keeps its directory, and so counts
	l.objects[c.Storage.Root.Allocation] = true
	var use payloadUse
	var index indexUse
	for {
		e, err := r.Next(ctx)
		if errors.Is(err, io.EOF) {
			l.InPlace, l.Index, l.PayloadNow, l.PayloadPeak, l.Objects = index.small, index.disk(l.Frames), use.now, use.peak, int64(len(ever))
			l.StartDisk = startSlack + startDisk(l.Index, l.Objects, use.peak)
			return l, nil
		}
		if err != nil {
			return l, err
		}
		l.Frames++
		index.see(e.Record.Payload)
		use.see(e.Record.Payload)
		l.operations[e.Record.Header.Operation] = true
		if p, ok := e.Record.Payload.(record.Mutation); ok {
			for _, o := range p.Redo.Objects {
				ever[o.Object], l.objects[o.Object.Allocation] = true, true
			}
		}
	}
}

// RemoveBound is what the reserve holds for the remove of one name.
const RemoveBound = removeDisk

// StartBound is the most that StartDisk says for a volume of that many frames and objects, whose
// payload files take payload at most (storage.PayloadDisk): as if every frame made something. Of the
// frames so many are mutations, with data together, and each writes in holes or changes a symlink.
func StartBound(frames, objects, payload, mutations, data int64) int64 {
	holes := (2*mutations + data/(storage.BlockSize*storage.GroupBlocks)) * indexGroup // each can cross a border
	return startSlack + startDisk(frames*indexPerFrame+holes, objects, payload)
}
