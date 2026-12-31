package normalnode

// The free space that a takeover needs at this node (task ad5; docs/spec/Takeover/21-a-node-that-comes-back.md, "Before the commit").
// From C1 on the volume is closed, and until V1 each node of the pair writes. A full disk would keep the volume closed until a
// person makes room. So a plan and each look before C1 hold what is free against an upper bound of what comes.

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/takeover"
	"git.buetow.org/homelabfs/internal/vfs"
)

const (
	// spaceSteps is for what is small or has a fixed limit: the promise, the answers, the recovery (1 MiB at most), the manifest, the
	// authority (1 MiB at most), the join records, the first frame, and what a file system takes beside each of them.
	spaceSteps = 8 << 20
	// spaceSlot is more than one slot takes in a base: its answer, its ID and its object.
	spaceSlot = 1 << 10
)

// spaceAt is what one place has free. err is why nobody knows it.
type spaceAt struct {
	place  string
	beside bool // only the authority and its base go there
	free   uint64
	err    error
}

// unmeasured: the file system does not say what is free, now or ever. Every other error can pass.
func (s spaceAt) unmeasured() bool {
	return errors.Is(s.err, errors.ErrUnsupported) || errors.Is(s.err, fs.ErrInvalid)
}

// spaceBeside is the space of the directory of file. It opens that each time, so nothing of it stays open.
func spaceBeside(file string) SpaceSource {
	return func(ctx context.Context) (vfs.Space, error) {
		dir, err := vfs.NewOS(ctx, filepath.Dir(file))
		if err != nil {
			return vfs.Space{}, err
		}
		s, err := dir.Space(ctx)
		return s, errors.Join(err, dir.Close())
	}
}

// spaces asks both places. It is a part of the look at the disk, which nobody waits for longer than its time.
func (t *takeoverStart) spaces(ctx context.Context) (out []spaceAt) {
	for _, at := range []struct {
		place  string
		beside bool
		ask    SpaceSource
	}{{"the control directory", false, t.space}, {"the directory of the authority file", true, t.besideSpace}} {
		if at.ask != nil {
			s, err := at.ask(ctx)
			out = append(out, spaceAt{place: at.place, beside: at.beside, free: s.Free, err: err})
		}
	}
	return out
}

// roomForSuccessor is why no more successor could be stored beside the authority file. It counts files, not bytes.
func (t *takeoverStart) roomForSuccessor() error {
	if t.successors == nil {
		return t.noSuccessor
	}
	return t.successors.Room()
}

// planDiskWithRoom is planDiskFrom, and what the disk has room for.
func (n *Node) planDiskWithRoom(ctx context.Context, a record.NormalAuthority, hash record.Hash) planDisk {
	room, spaces := n.takeover.roomForSuccessor(), n.takeover.spaces(ctx) // first, as they take the least time
	d := n.planDiskFrom(ctx, a, hash, &n.takeover.looks.kept)
	d.room, d.spaces = room, spaces
	if n.repl == nil || n.repl.roles == nil {
		return d
	}
	files := uint64(max(n.repl.roles.cfg.Limits.WithDefaults().MaxSnapshotBytes, 0))
	d.files = 2 * files // an ID takes up to twice its bytes in a base
	if s := n.takeover.successors; s != nil {
		if info, err := os.Lstat(s.BasePath(hash)); err == nil { // the next base has the answers of this one; without it NO_BASE stands
			d.files += uint64(max(info.Size(), 0))
		}
	}
	if r := n.repl.roles.cfg.room; r != nil {
		d.floor = r.kept() // S2 takes no copy below it
	}
	return d
}

// needs is how much a takeover writes at most in the place s. The two can be of one file system, or of one pool, so what goes beside
// the authority file counts in the control directory too. What nobody here knows has a limit instead: the report of the other node,
// and the frames that still come, by the old authority, from A and with S2.
func (d planDisk) needs(s spaceAt) uint64 {
	beside := spaceSteps + d.files + max(d.slot, d.base())*spaceSlot
	if s.beside {
		return beside
	}
	frames := uint64(record.ReportWorkMargin)
	if d.stopped {
		frames = record.ReportWorkUnderWay
	}
	_, own := d.reportSize()
	return beside + frames + 2*uint64(own) + maxReport + d.floor // the own one is there as the seal and as frames
}

func inMiB(bytes uint64) uint64 { return (bytes + 1<<20 - 1) >> 20 }

// spaceBlocks refuse what would come to a full disk. Behind C1 they are silent: the volume is closed, and to end the attempt would
// open nothing. A place that never says what is free is no block, or no takeover would ever begin there; any other error is a wait.
func (d planDisk) spaceBlocks(l *planLines) {
	if d.closed {
		return
	}
	for _, s := range d.spaces {
		switch need := d.needs(s); {
		case s.err != nil && !s.unmeasured():
			l.add(BlockDiscovery, "see to the disk of this node", "how much is free in %s is not known: %v", s.place, s.err)
		case s.err == nil && s.free < need: // another node hears 128 bytes of it
			l.add(takeover.BlockRoom, "a person: make room at this node, or raise the quota, before anything is stopped; then give the command again. Behind C1 the volume would stay closed until there is room. Remove nothing in the control directory or beside the authority file for it",
				"%d MiB are free in %s, and a takeover may need %d", s.free>>20, s.place, inMiB(need))
		}
	}
}
