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
	// authority (1 MiB at most), the join records, the first frame, and what a file system takes beside each of them. Also for the request to
	// the fence broker and its answer, if they go to the same file system: some KiB, though a reader takes up to 4 MiB of each.
	spaceSteps = 8 << 20
	// spaceOfWork is how many bytes of a disk one byte of work is at the most (record.WorkOf, record.DiskOf): a frame counts there with
	// 1 KiB beside its bytes, and here with 4. The frames that are not there yet can all be small.
	spaceOfWork = 4
	// spaceFrame is more than a file system takes for one frame beside its bytes.
	spaceFrame = 4 << 10
)

// placeFence is FenceOptions.Dir. The other node brings nothing there, so no controller hears of it beside the blocks (told).
const placeFence = record.PlaceBeside + 1

// spaceAt is what one place has free (record.PlaceJournals and the next ones, and placeFence). err is why nobody knows it.
type spaceAt struct {
	place uint8
	free  uint64
	err   error
}

// spaceRoot is a file system that says what is free: the root of the journals is one in a daemon.
type spaceRoot interface {
	Space(context.Context) (vfs.Space, error)
}

// unmeasured: the file system does not say what is free, now or ever. Every other error can pass.
func (s spaceAt) unmeasured() bool {
	return errors.Is(s.err, errors.ErrUnsupported) || errors.Is(s.err, fs.ErrInvalid)
}

// spaceBeside is the space of the directory of file. It opens that each time, so nothing of it stays open.
func spaceBeside(file string) SpaceSource { return spaceOf(filepath.Dir(file)) }

func spaceOf(directory string) SpaceSource {
	return func(ctx context.Context) (vfs.Space, error) {
		dir, err := vfs.NewOS(ctx, directory)
		if err != nil {
			return vfs.Space{}, err
		}
		s, err := dir.Space(ctx)
		return s, errors.Join(err, dir.Close())
	}
}

// spaces asks each place, and of one file system only the first: that one wants what goes to those behind it too. It is a part of the
// look at the disk, which nobody waits for longer than its time.
func (t *takeoverStart) spaces(ctx context.Context, journals SpaceSource) (out []spaceAt) {
	seen := map[uint64]bool{0: true} // 0: not known
	for i, ask := range []SpaceSource{journals, t.space, t.besideSpace, t.fenceSpace} {
		if ask == nil {
			continue
		}
		s, err := ask(ctx)
		if known := s.Device != 0 && seen[s.Device]; err == nil && known {
			continue
		}
		seen[s.Device] = true
		out = append(out, spaceAt{place: record.PlaceJournals + uint8(i), free: s.Free, err: err})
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

// journalSpace is that of the journals. They lie below the control directory, and can be a dataset of their own there.
func (n *Node) journalSpace() SpaceSource {
	if c := n.catchUp.Load(); c != nil && c.o.Space != nil {
		return c.o.Space
	} else if c != nil && c.journals != nil {
		if root, ok := c.journals.backend.(spaceRoot); ok {
			return root.Space
		}
	}
	return n.takeover.space
}

// planDiskWithRoom is planDiskFrom, and what the disk has room for.
func (n *Node) planDiskWithRoom(ctx context.Context, a record.NormalAuthority, hash record.Hash) planDisk {
	room, spaces := n.takeover.roomForSuccessor(), n.takeover.spaces(ctx, n.journalSpace()) // first, as they take the least time
	d := n.planDiskFrom(ctx, a, hash, &n.takeover.looks.kept)
	d.room, d.spaces = room, spaces
	if s := n.takeover.successors; s != nil {
		d.authorities = s.authorities()
	}
	d.runs = n.planRuns(ctx, a, hash, &d)
	if n.repl == nil || n.repl.roles == nil {
		return d
	}
	if !d.runs.on { // with transactions I3 writes no base: the evidence is in its place
		d.files = 2 * uint64(max(n.repl.roles.cfg.Limits.WithDefaults().MaxSnapshotBytes, 0)) // an ID takes up to twice its bytes in a base
	}
	if s := n.takeover.successors; s != nil && !d.runs.on {
		if info, err := os.Lstat(s.BasePath(hash)); err == nil { // the next base has the answers of this one; without it NO_BASE stands
			d.files += uint64(max(info.Size(), 0))
		}
	}
	if r := n.repl.roles.cfg.room; r != nil {
		d.floor = r.kept() // S2 takes no copy below it
	}
	return d
}

// needs is how much a takeover writes at most in the place s, without what the other node brings (takeover.Brought). Two places can be of
// one pool, so each counts what goes to those behind it too. What nobody knows has a limit instead: the frames that still come, by the
// old authority and from A.
func (d planDisk) needs(s spaceAt) uint64 {
	if s.place == placeFence {
		return spaceSteps // one request and one answer of at most 4 MiB, and some approvals
	}
	need := spaceSteps + d.files + d.slots()*takeover.RoomSlot
	if s.place == record.PlaceBeside {
		return need
	}
	seals, frames := d.ownReports()
	if need += seals + d.runs.space(); s.place == record.PlaceControl {
		return need
	}
	work := uint64(record.ReportWorkMargin)
	if d.stopped {
		work = record.ReportWorkUnderWay
	}
	return need + frames + d.runs.kept.disk + work*spaceOfWork + d.floor
}

func (d planDisk) slots() uint64 { return max(d.slot, d.base()) }

// ownReports is what the reports of this node take, as seals and as frames. A launch that ends within S1 leaves both, and the next one
// makes both again. So they are as many as the starts that are left to a stopped node, and this one, but no more than a look keeps in
// its memory (maxSealed): behind that no report is made. One more seal is there for the moment of a repeat.
func (d planDisk) ownReports() (seals, frames uint64) {
	_, size := d.reportSize()
	one := uint64(min(size, maxReport)) // more is a block of its own
	times := uint64(startsUnderWay + 1)
	if one > 0 {
		times = min(times, maxSealed/(2*one)+1)
	}
	return (times + 1) * (one + spaceFrame), times * (one + uint64(d.begun)*spaceFrame) // each start has a frame
}

// told is what the controller hears of the space (takeover.Facts.Space), nil if this look did not read every journal here: beside
// the other node a part would look like much that is missing.
func (d planDisk) told() *record.FactsSpace {
	if d.hangs != nil || !d.all() {
		return nil
	}
	out := &record.FactsSpace{Slots: d.slots()}
	_, out.Report = d.ownReports()
	for _, s := range d.streams {
		if s.disk > 0 {
			out.Journals = append(out.Journals, record.JournalWork{Stream: s.stream, Bytes: s.disk})
		}
	}
	if d.runs.kept.disk > 0 { // S1 writes it here, and S2 brings it to the other node
		out.Journals = append(out.Journals, record.JournalWork{Stream: d.runs.journal(d.authority, d.hash), Bytes: d.runs.kept.disk})
	}
	if len(out.Journals) > record.MaxFactsJournals {
		return nil // and REPORT_TOO_LARGE
	}
	for _, s := range d.spaces {
		if s.err == nil && !d.closed && s.place != placeFence {
			out.Places = append(out.Places, d.placeOf(s))
		}
	}
	return out
}

func (d planDisk) placeOf(s spaceAt) record.FactsPlace {
	return record.FactsPlace{Place: s.place, Free: s.free, Wants: d.needs(s)}
}

func inMiB(bytes uint64) uint64 { return (bytes + 1<<20 - 1) >> 20 }

// spaceBlocks refuse what would come to a full disk. Behind C1 they are silent: the volume is closed, and to end the attempt would
// open nothing. A place that never says what is free is no block, or no takeover would ever begin there; any other error is a wait.
func (d planDisk) spaceBlocks(l *planLines) {
	if d.closed {
		return
	}
	mine := d.told()
	for _, s := range d.spaces {
		p, more := d.placeOf(s), uint64(0)
		if s.place != placeFence {
			more = takeover.Brought(s.place, mine, d.other)
		}
		switch {
		case s.err != nil && !s.unmeasured():
			l.add(BlockDiscovery, "see to the disk of this node", "how much is free in %s is not known: %v", takeover.PlaceName(s.place), s.err)
		case s.err == nil && s.free < p.Wants+more:
			l.add(takeover.BlockRoom, takeover.NeedsRoom, "%s", takeover.RoomReason(p, more))
		}
	}
}
