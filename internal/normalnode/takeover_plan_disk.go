package normalnode

// What this node's disk and RAM say of the slots, for a takeover plan (task ad5, T3). The
// frames are read from the end of each stream, first until one names a slot, since a stream
// has its slots in their order; then whole, for the transactions and for the certainty that
// none is missing. What the looks before read is not read again (takeover_plan_kept.go). Nothing is opened for it: an open syncs and can create. What a node has not opened is in
// takeover_unopened.go.

import (
	"bytes"
	"cmp"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"slices"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/checkpoint/baseline"
	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/recovery/promise"
	"git.buetow.org/homelabfs/internal/recovery/takeover"
	"git.buetow.org/homelabfs/internal/recovery/transition"
	"git.buetow.org/homelabfs/internal/replication/receiver"
)

const (
	// planSlots is how many slots may follow a checkpoint. It was made for a view that begins there. That of a successor begins at
	// slot 1, whatever this node has, and what bounds that one is the work (record.MaxReportWork): a slot has some 17 KiB of it at
	// the least, so no more than about 15,000 come through, and those fit (part 13, "What a report takes").
	planSlots = 4096
	// planSlotsLeft are kept free for the slots that the old authority still takes between the plan and C1.
	planSlotsLeft = 512
	// slotsUnderWay is what is left of them once this node is stopped, as record.ReportWorkUnderWay is of the work. A can live, and what it has
	// comes in as copies until S2. It opens a slot only behind the certificate of the one before, which takes a node beside it: with
	// both stopped that is one slot more than there was at D5. That bounds what A makes, not what these two know: nothing makes A wait
	// for the copies of its stream, and a slot of its own clients stands nowhere else. So this holds as long as they are less
	// than 64 slots behind (part 13 of the takeover, "What a report takes").
	slotsUnderWay = 64
	// planJournalsLeft are for the journals that come between the plan and C1.
	planJournalsLeft = 24
	// planStartsLeft are for the starts of this node between the plan and its report. Each needs a place in that.
	// startsUnderWay are those of them that a stopped node keeps, as it can be started again between D5 and its report.
	planStartsLeft  = 64
	startsUnderWay  = 8
	planStreamLines = 24
	// maxReportJournals is the most that one OriginCloseReport lists (wire max=4096).
	maxReportJournals = 4096
)

// errPlanTime: the frame, or what follows from it, was not reached in planReads.
var errPlanTime = errors.New("the time of the plan was over before every frame was read")

// errOtherRound: the round that keeps the journals open is not of the authority that was asked for.
var errOtherRound = errors.New("the open journals are not those of the authority that the plan is about: there was an install meanwhile")

// errPlanTrimmed: what a trim took away is known only from a checkpoint or an agreed start.
var errPlanTrimmed = errors.New("its first frames were released, and no checkpoint or agreed start here that can be used covers them")

// planStream is one stream here and what its frames said. err is why not all of them are known.
type planStream struct {
	stream         record.OriginStream
	src            *segment.OriginSource // nil: there is no way to read it
	first, through uint64
	end            uint64 // the last frame that is there; through is the last one that is known
	slot           uint64
	unread         uint64 // the frames left to read; for a journal that nobody opened to be verified, too, which reads each twice
	facts          frameFacts
	stands         bool // what the looks before kept of it was held against the disk in this look
	err            error
	rest           error              // what of err is not about a trimmed beginning (readBeside)
	absent         bool               // there is no copy of any stream of this node (withoutCopy)
	own            bool               // of this node; only a look at journals that nobody opened says it
	cut            *segment.OwnCutEnd // what a cut left behind through, at a node that takes that for a frame that was never written
	begun          *segment.OwnCutEnd // the same behind through of a copy that nobody opened: its origin has that frame
	work           uint64             // what a report counts of its frames (record.WorkOf), as far as they were read
	workEnd        *record.NormalRef  // the last frame of them
	disk           uint64             // what all its frames take on a disk (record.DiskOf), those of a recovery too
}

// planDisk is what is known of the disk. unknown is why there may be more streams than these.
type planDisk struct {
	self          record.UUID            // the node of this disk
	kept          *planKept              // what the looks before learned, and this one; only during the look
	hangs         error                  // nothing was read, as the disk does not return
	stopped       bool                   // a step stopped this node before the look: no write here comes behind it
	closed        bool                   // and a promise of this node closed the authority
	busy          bool                   // or as another look still runs: this one did not begin
	room          error                  // why there is no room for one more file of a successor
	spaces        []spaceAt              // what is free, and what the bound of needs is made of beside the streams
	other         *record.FactsSpace     // what the other node of the pair has; only a plan asks it
	otherErr      error                  // why it did not say it
	files, floor  uint64                 // the most that a base has beside its slots, and what copies leave free
	activated     *record.SeenActivation // only a look for facts asks
	activatedErr  error                  // why it cannot be read
	unknown       error
	lost          bool            // the trace of a loss is on this disk (receiver.LostRoot)
	aside         string          // the own journal of which an end was set aside, as far as it is a mark for the report
	launches      []record.Launch // of the attempts that began here against the authority; only a look for facts asks
	launchesErr   error
	joined        []participant.Join // the join records here; so too, as the next two
	joinsClosed   error              // why no new launch of joinsOf may join any more
	joinsOf       record.UUID
	streams       []planStream
	slot          uint64             // the highest that a frame or a cut of A names
	selected      uint64             // the highest of which a certificate is known here
	began         bool               // the authorities before this one had one, as far as this node has what this one began with
	transaction   string             // the first frame of one, or empty
	keptWhole     bool               // B's journal has the end of what it kept in memory (record.PartnerKept)
	chose         []record.UUID      // see frameFacts
	said          []record.NormalRef // where A's journals end, if B's journal says that the copies have all of them (record.SequencerJournals)
	runs          planRuns
	dependencies  []transition.Dependency
	work          int64                // the same of all that a report of this disk reads
	wrote         map[record.UUID]bool // the launches of this node that have a frame here
	begun         int                  // the starts of this node, as a report has one record for each
	starts        error                // why they cannot be listed
	lives         []record.UUID        // those starts
	checkpoint    *planCheckpoint      // the current one, if it can be used
	checkpointErr error                // why the one that is there cannot be
	unverified    int64                // the bytes of its baseline that are left to read
	start         []record.SourceCut   // of the last start with transactions that all nodes agreed on

	authority record.NormalAuthority
	hash      record.Hash       // of it
	cuts      []record.TornTail // those of the streams
	longest   func(raw []byte, stream record.OriginStream) (uint64, error)

	// words is what the own streams confirm of each other one. Only lookUnopened asks: an open receiver knows it.
	words map[record.OriginStream][]record.NormalRef
}

// planBase is what stands for the frames that a trim released.
type planBase struct {
	checkpoint    *planCheckpoint
	checkpointErr error
	unverified    int64
	start         []record.SourceCut
}

func (d *planDisk) restsOn(b planBase) {
	d.checkpoint, d.checkpointErr, d.unverified, d.start = b.checkpoint, b.checkpointErr, b.unverified, b.start
}

type planCheckpoint struct {
	slot     uint64
	nameless bool
	sources  []record.SourceCut
}

// planMemory is what the RAM alone knows.
func (n *Node) planMemory(hash record.Hash) (d planDisk) {
	if n.repl != nil {
		d.self = n.repl.local.Node
	}
	if n.repl != nil {
		d.began = n.repl.roles.succeeds(hash).began()
	}
	if n.client != nil {
		if cut := n.client.newest(hash); cut != nil {
			d.slot, d.selected = cut.Slot.Serial, cut.Slot.Serial
		}
	}
	return d
}

// stoppedUnder is whether a step that this node answered stopped its rights under authority. They stay so, whatever becomes of
// the attempt. An attempt that a disk-fill noted counts as one (factsAnswered).
func (n *Node) stoppedUnder(authority record.Hash) bool {
	return n.takeover != nil && len(n.takeover.filled[hex.EncodeToString(authority[:])]) > 0 || n.takeover != nil && n.takeover.answers != nil && slices.ContainsFunc(n.takeover.answers.Traces(), func(t participant.Trace) bool {
		return t.Unread == nil && slices.Contains(t.Predecessors, authority)
	})
}

// limits are how many slots and how much work a takeover takes of this disk. The margins are for what is written up to C1. A
// node that is stopped writes nothing, and keeps only the room for what A has under way: else a volume that used
// the margins since D1 would be refused at D5, though all of it fits.
func (d planDisk) limits() (slots uint64, work int64) {
	if d.stopped {
		return planSlots - slotsUnderWay, record.MaxReportWork + record.ReportWorkMargin - record.ReportWorkUnderWay
	}
	return planSlots - planSlotsLeft, record.MaxReportWork
}

// mostJournals is the same for the journals with a frame, those of A too. The recovery names each one, and in its 1 MiB fit 2,062
// (resolved.maxRecovery): those of two nodes, even if they had none in common.
func (d planDisk) mostJournals() int {
	if d.stopped {
		return record.MaxFactsJournals
	}
	return record.MaxFactsJournals - planJournalsLeft
}

// mostStarts is the same for the starts. A stopped node can be started again too. Once its authority is closed no
// margin is left: to refuse the report then would keep nobody from anything.
func (d planDisk) mostStarts() int {
	switch {
	case d.closed:
		return record.MaxReportStarts
	case d.stopped:
		return record.MaxReportStarts - startsUnderWay
	}
	return record.MaxReportStarts - planStartsLeft
}

// planDisk is a look that reads every frame itself.
func (n *Node) planDisk(ctx context.Context, a record.NormalAuthority, hash record.Hash) planDisk {
	return n.planDiskFrom(ctx, a, hash, &planKept{})
}

// planDiskFrom goes on where the looks before stopped, which left kept. Only one look at a time may have that.
func (n *Node) planDiskFrom(ctx context.Context, a record.NormalAuthority, hash record.Hash, kept *planKept) (d planDisk) {
	c := n.catchUp.Load()
	d = n.planMemory(hash)
	d.kept, d.authority, d.hash = kept, a, hash
	defer func() { d.kept = nil }()
	defer kept.looks.LetGo()
	d.stopped = n.stoppedUnder(hash)
	d.closed = d.stopped && n.promises != nil && errors.Is(n.promises.Shut(a), promise.ErrClosed)
	if c == nil {
		d.checkpoint, d.checkpointErr = n.planCheckpoint(ctx, a, hash, kept.current())
		d.unverified = kept.check.Left()
		d.unknown = errors.New("this node keeps no journals and copies that a plan can read")
		return d
	}
	if n.takeover != nil && n.takeover.root != nil {
		starts, err := cluster.Launches(ctx, n.takeover.root)
		d.lives = starts
		if d.begun = len(starts); err != nil && !onlyTheEnd(err) {
			d.starts = err
		}
	}
	now, still := c.still() // before the checkpoint is read: a round after that can install a newer one and trim behind it
	kept.begins(hash, now.installs)
	base := func() (b planBase) { // so too
		if n.repl != nil {
			if at, ok, _ := n.repl.roles.agreedOf(hash); ok { // planRuns has the error
				b.start = at.Sources()
			}
		}
		b.checkpoint, b.checkpointErr = n.planCheckpoint(ctx, a, hash, kept.current())
		b.unverified = kept.check.Left()
		return b
	}
	d.restsOn(base())
	lost, _ := c.lostFrames(ctx) // now, in case that the time is over behind the journals
	if still {
		c.lookUnopened(ctx, a, hash, now, &d)
	} else {
		d.readBeside(base, func(d *planDisk) {
			d.streams, d.unknown = c.planStreams(ctx, a, kept.current())
			d.readAll(ctx, hash)
		})
	}
	d.readAside(ctx, c.journals.backend, a)
	var err error
	if d.lost = lost; !lost {
		d.lost, err = c.lostFrames(ctx) // a round can have noted one meanwhile
	}
	switch {
	case err == nil:
	case !errors.Is(err, errPlanTime):
		d.unknown = errors.Join(d.unknown, fmt.Errorf("whether this disk lost frames once cannot be read: %w", err))
	case d.unknown == nil:
		d.unknown = err
	}
	return d
}

// readAside looks for what makes the report of this node UNKNOWN for good, though its journals can be read again
// (nodeReport.aside). A node that a step stopped may have a report, behind which a cut end is no work. Its authority is
// closed or about to be, and there the report itself says it. The journals are those of the disk: a round leaves out one
// without a frame, also if its only one was set aside.
func (d *planDisk) readAside(ctx context.Context, disk segment.Backend, a record.NormalAuthority) {
	if d.stopped {
		return
	}
	own, err := EarlierStreams(ctx, segment.ReadOnly(disk), a, d.self, record.UUID{})
	for _, stream := range own {
		for _, dir := range evidenceOf(stream) {
			names, unread := namesIn(ctx, disk, dir)
			if err = errors.Join(err, unread); len(names) > 0 {
				d.aside = stream.Journal.String()
				return
			}
		}
	}
	if err != nil {
		d.unknown = errors.Join(d.unknown, fmt.Errorf("whether an end of a journal was set aside cannot be read: %w", late(err)))
	}
}

// lostFrames is whether the trace of a loss is on this disk, whatever lies in its place. What is known of the journals says
// nothing of it: if they and the copies were set back together, no word is left that names what is missing.
func (c *CatchUp) lostFrames(ctx context.Context) (bool, error) {
	_, err := c.journals.backend.Stat(ctx, receiver.LostRoot)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return err == nil, late(err)
}

// readAll reads every stream, first for the slots of all, as those need the least time.
func (d *planDisk) readAll(ctx context.Context, hash record.Hash) {
	if d.kept == nil {
		d.kept = &planKept{}
		d.kept.begins(hash, 0)
	}
	d.beginCuts()
	for i := range d.streams {
		d.read(ctx, &d.streams[i], hash, true)
	}
	base := planBase{checkpoint: d.checkpoint, start: d.start}
	for i := range d.streams {
		s := &d.streams[i]
		if d.read(ctx, s, hash, false); s.first > 1 && !base.covers(s.stream, s.first-1) {
			if s.rest = s.err; onlyTheEnd(d.checkpointErr) { // nobody knows yet how far the checkpoint goes
				s.doubts(errPlanTime)
			} else {
				s.err = errors.Join(s.err, errPlanTrimmed)
			}
		}
	}
	d.passesAbsent()
	d.gather()
	d.holdCuts()
}

// trimsBeside is how many looks a plan makes at journals that are trimmed meanwhile.
const trimsBeside = 3

// readBeside looks at journals that a trim of this node can release frames of meanwhile. It looks again if that trim rested on a later
// checkpoint or agreed start than the look: what was read of the frames is kept, so the next one is short. base is what there is at
// the moment of its call. A beginning that this does not cover either is released without any reason, and stays a doubt.
func (d *planDisk) readBeside(base func() planBase, look func(*planDisk)) {
	clean := *d
	for n := 1; ; n++ {
		look(d)
		trimmed := func(s planStream) bool { return errors.Is(s.err, errPlanTrimmed) }
		if !slices.ContainsFunc(d.streams, trimmed) {
			return
		}
		later := base()
		if slices.ContainsFunc(d.streams, func(s planStream) bool {
			return trimmed(s) && !later.covers(s.stream, s.first-1) && !onlyTheEnd(later.checkpointErr)
		}) {
			return
		}
		if n == trimsBeside {
			d.restsOn(later) // what was released is covered
			for i := range d.streams {
				if s := &d.streams[i]; trimmed(*s) {
					s.err, s.unread = s.rest, max(s.unread, 1)
					s.doubts(errPlanTime)
				}
			}
			return
		}
		*d = clean
		d.restsOn(later)
	}
}

// covers is whether the checkpoint has the stream up to frame n, or the last agreed start with transactions. An older one than the trim
// does not.
func (b planBase) covers(stream record.OriginStream, n uint64) bool {
	return b.checkpoint != nil && sourcesReach(b.checkpoint.sources, stream, n) || sourcesReach(b.start, stream, n)
}

func sourcesReach(sources []record.SourceCut, stream record.OriginStream, n uint64) bool {
	return slices.ContainsFunc(sources, func(c record.SourceCut) bool { return c.Stream == stream && c.Through >= n })
}

// planStreams are the own streams of the round and its copies, each with the doubt that this
// node has about it (CopyExtent), and a line for each other node without a copy here. The doubt rests on the checkpoint, which
// check verifies.
func (c *CatchUp) planStreams(ctx context.Context, a record.NormalAuthority, check checkCurrent) (out []planStream, unknown error) {
	c.mu.RLock()
	r, was := c.round, c.wasUnknown
	c.mu.RUnlock()
	switch {
	case r == nil || r.own == nil:
		return nil, errors.New("the journals are not open yet: a round of the catch-up begins at this moment")
	case !c.isRoundOf(r, a):
		return nil, errOtherRound
	case r.doubt() != nil:
		unknown = fmt.Errorf("%w: %w", errOwnUnknown, r.doubt())
	case was:
		unknown = errOwnWasUnknown
	}
	for _, j := range append(slices.Clone(r.earlier), r.own) {
		broken, err := j.ErrWithin(ctx)
		out = append(out, planStream{stream: j.stream, src: j.OriginSource, err: errors.Join(broken, err)})
	}
	for _, x := range r.cuts {
		out = append(out, planStream{stream: x.end.Stream, src: x.src, cut: x.end})
	}
	if r.cuts == nil {
		for _, t := range r.torn {
			out = append(out, planStream{stream: t.Stream, src: t.Source, err: errors.New("its last write was cut off")})
		}
	}
	if r.receiver == nil {
		return out, errors.Join(unknown, errors.New("this node keeps no copies of the volume"))
	}
	seen := map[record.UUID]bool{c.self.Node: true}
	for _, s := range r.receiver.Copies() {
		seen[s.Origin] = true
		src, err := r.receiver.Copy(s)
		_, doubt := c.copyExtent(ctx, s, check)
		if ctx.Err() != nil && errors.Is(doubt, ctx.Err()) {
			doubt = errPlanTime
		}
		out = append(out, planStream{stream: s, src: src, err: errors.Join(err, doubt)})
	}
	out = append(out, withoutCopy(a, c.self.Node, seen)...)
	if !c.isRoundOf(r, a) {
		return nil, errOtherRound
	}
	return out, unknown
}

// isRoundOf reports whether a is installed now and r runs under that install.
func (c *CatchUp) isRoundOf(r *catchUpRound, a record.NormalAuthority) bool {
	_, installed, generation, ok := c.repl.installedAt()
	hash, err := record.NormalAuthorityHash(a)
	return err == nil && ok && r.generation == generation && hash == installed
}

// read reads what nobody read yet of s, with slotOnly as far as the last frame that names a slot. A stream
// that could not be read once is not read again in this look.
func (d *planDisk) read(ctx context.Context, s *planStream, hash record.Hash, slotOnly bool) {
	if s.src == nil || errors.Is(s.err, errPlanTime) {
		return
	}
	k := d.kept.of(s)
	err := k.read(ctx, s, slotOnly, d.kept.clock(), func(raw []byte, f record.NamedFrame) (frameFacts, error) {
		if d.kept.most > 0 {
			d.kept.keeps(k, f.Ref, raw)
		}
		return d.factsOf(s, raw, f, hash)
	})
	k.tell(s)
	k.settle()
	switch {
	case err == nil:
	case onlyTheEnd(err):
		s.err = errors.Join(s.err, errPlanTime)
	default:
		s.err, s.src = errors.Join(s.err, fmt.Errorf("a frame cannot be read: %w", err)), nil
	}
}

const (
	// frontierRoom is more than one journal takes in one record of a report.
	frontierRoom = 512
	// recordRoom is more than such a record takes without them. Each start has one, also one that wrote nothing.
	recordRoom = 2 << 10
)

// reportSize is how many journals of its own this node has, and the most that its report takes.
func (d planDisk) reportSize() (own int, size int64) {
	for _, s := range d.streams {
		if s.stream.Origin == d.self && s.stream.Journal.Valid() {
			own++
		}
	}
	return own, int64(d.begun)*recordRoom + int64(len(d.wrote))*int64(own)*frontierRoom
}

// reports is why this node could not make its report (S1), as far as what was read shows. It is asked before C1, as behind
// that the old authority is closed for good.
func (d planDisk) reports() error {
	all := 0
	for _, s := range d.streams {
		if s.through > 0 {
			all++
		}
	}
	_, most := d.limits()
	switch own, size := d.reportSize(); {
	case d.starts != nil:
		return d.starts
	case d.begun > d.mostStarts():
		return fmt.Errorf("this node was started %d times under its control directory; a report has room for %d, and here %d of them are left for later starts", d.begun, record.MaxReportStarts, record.MaxReportStarts-d.mostStarts())
	case !d.closed && d.work <= most && d.work+d.runs.more() > most: // closed: to refuse would open nothing, and the evidence can be larger
		return fmt.Errorf("the journals and copies here have %d MiB of frames, each with 1 KiB more than its bytes, and with what the authority began from and what this node keeps in memory a successor would begin from more than %d MiB", d.work>>20, most>>20)
	case d.work > most:
		return fmt.Errorf("the journals and copies here have more than %d MiB of frames, each with 1 KiB more than its bytes", most>>20)
	case own > maxReportJournals:
		return fmt.Errorf("this node has %d journals of its own, and a report lists %d", own, maxReportJournals)
	case all > d.mostJournals():
		return fmt.Errorf("the journals and copies here with a frame are %d, and the recovery of two nodes names %d of each, of which %d are left for later ones", all, record.MaxFactsJournals, record.MaxFactsJournals-d.mostJournals())
	case size > maxReport:
		return fmt.Errorf("this node was started %d times and %d of its launches wrote %d journals, and a report of that has up to %d MiB of %d", d.begun, len(d.wrote), own, size>>20, maxReport>>20)
	}
	return nil
}

// works is what each journal and copy here has, for whoever adds up what two nodes have together (S2 brings each what it
// lacks).
func (d planDisk) works() (out []record.JournalWork) {
	for _, s := range d.streams {
		if s.work > 0 {
			out = append(out, record.JournalWork{Stream: s.stream, Bytes: s.work})
		}
	}
	if more := d.runs.more(); more > 0 && !d.closed {
		out = append(out, record.JournalWork{Stream: d.runs.journal(d.authority, d.hash), Bytes: uint64(more)})
	}
	return out
}

// ends is what shows a disk that was set back, here or at another node (takeover.Facts.Ends), nil if something here is not known.
func (d planDisk) ends() *record.FactsEnds {
	if d.hangs != nil || !d.all() || d.starts != nil || len(d.lives) > record.MaxReportStarts {
		return nil
	}
	out, named := &record.FactsEnds{Starts: slices.Clone(d.lives)}, map[record.OriginStream]uint64{}
	slices.SortFunc(out.Starts, func(a, b record.UUID) int { return bytes.Compare(a[:], b[:]) })
	for _, j := range d.joined {
		out.Joined = append(out.Joined, j.Daemon)
	}
	out.Joined = takeover.Distinct(out.Joined)
	for _, s := range d.streams {
		if s.stream.Origin == d.self && s.end > 0 {
			out.Own = append(out.Own, record.JournalEnd{Stream: s.stream, Through: s.end})
		} else if s.workEnd != nil {
			named[s.stream] = max(named[s.stream], s.workEnd.Sequence)
		}
		for _, c := range s.facts.choices {
			named[c.Stream] = max(named[c.Stream], c.Sequence)
		}
	}
	for stream, through := range named {
		out.Named = append(out.Named, record.JournalEnd{Stream: stream, Through: through})
	}
	slices.SortFunc(out.Named, func(a, b record.JournalEnd) int {
		return cmp.Or(bytes.Compare(a.Stream.Origin[:], b.Stream.Origin[:]), bytes.Compare(a.Stream.Journal[:], b.Stream.Journal[:]))
	})
	if len(out.Joined) > record.MaxFactsLaunches || len(out.Own) > record.MaxFactsJournals || len(out.Named) > record.MaxFactsJournals {
		return nil
	}
	return out
}

// onlyTheEnd reports whether err is the end of a context and nothing else. A disk that fails takes its
// time, so that its error comes behind the time of the plan: it counts all the same.
func onlyTheEnd(err error) bool {
	switch e := err.(type) {
	case interface{ Unwrap() []error }:
		all := e.Unwrap()
		return len(all) > 0 && !slices.ContainsFunc(all, func(err error) bool { return !onlyTheEnd(err) })
	case interface{ Unwrap() error }:
		return onlyTheEnd(e.Unwrap())
	}
	return err == context.Canceled || err == context.DeadlineExceeded
}

// planCheckpoint is the current checkpoint of this node's own store, nil if there is none, and
// an error if it cannot be used. Every byte of its baseline is verified, in parts, and its header is
// read: decoded, the largest one does not fit in the memory of a node. The claims, which are in
// artifacts of their own, are not looked at.
func (n *Node) planCheckpoint(ctx context.Context, a record.NormalAuthority, hash record.Hash, check checkCurrent) (*planCheckpoint, error) {
	if n.journal == nil {
		return nil, nil
	}
	m, head, err := check(ctx, n.journal, a.Cluster, a.Closure, baseline.HeadSize)
	if err != nil {
		return nil, fmt.Errorf("the checkpoint store cannot be read: %w", err)
	}
	if head == nil {
		_, _, resynced, err := receiver.InstalledManifest(ctx, n.journal, a)
		if err == nil && resynced {
			err = errors.New("the checkpoint of a resync is here, and a plan does not judge it")
		}
		return nil, err
	}
	nameless, err := baseline.Head(m, head, m.Baseline.Length)
	switch {
	case err != nil:
		return nil, fmt.Errorf("the baseline of the checkpoint cannot be read: %w", err)
	case m.Cut.Slot.Authority != hash && isEarlier(a, m.Sources):
		return nil, nil // of the authority before a takeover: it stays, and nothing of a is in it
	case m.Cut.Slot.Authority != hash:
		return nil, errors.New("the checkpoint here is of another authority")
	}
	return &planCheckpoint{slot: m.Cut.Slot.Serial, nameless: nameless, sources: m.Sources}, nil
}

// isEarlier says whether all journals behind a checkpoint are of an authority before a takeover.
func isEarlier(a record.NormalAuthority, sources []record.SourceCut) bool {
	return len(sources) > 0 && !slices.ContainsFunc(sources, func(s record.SourceCut) bool { return !beforeEpoch(a, s.Stream) })
}

// beforeEpoch says whether s is a journal of a volume of a, in an epoch before that of a.
func beforeEpoch(a record.NormalAuthority, s record.OriginStream) bool {
	return slices.ContainsFunc(a.Volumes, func(v record.NormalVolume) bool { return v.Volume == s.Volume && s.Epoch < v.Epoch })
}

// all reports whether every frame of every stream that should be here was read.
func (d planDisk) all() bool {
	return d.unknown == nil && len(d.streams) > 0 && !slices.ContainsFunc(d.streams, func(s planStream) bool { return s.err != nil })
}

// ownFrame is whether a journal of node itself has a frame that was read: C2 has to name the last one
// (streamLedger.Last).
func (d planDisk) ownFrame(node record.UUID) bool {
	return slices.ContainsFunc(d.streams, func(s planStream) bool { return s.stream.Origin == node && s.through > 0 })
}

// onlyLate reports whether nothing but the time of the plan stands against all.
func (d planDisk) onlyLate() bool {
	listed := d.unknown == nil && len(d.streams) > 0
	return !d.all() && (listed || d.unknown == errPlanTime) && !slices.ContainsFunc(d.streams, func(s planStream) bool { return s.err != nil && s.err.Error() != errPlanTime.Error() })
}

// base is the slot that a replay could begin after: that of the checkpoint, or with transactions of the last agreed start that is
// whole here, whichever of the two nodes noted it.
func (d planDisk) base() (slot uint64) {
	if d.checkpoint != nil {
		slot = d.checkpoint.slot
	}
	if own := d.runs.starts; own != nil {
		for _, s := range []*record.FactsStarts{own, d.runs.other} {
			if s != nil && s.Agreed != nil && slices.Contains(own.Kept, *s.Agreed) {
				slot = max(slot, s.Agreed.Serial)
			}
		}
	}
	return slot
}

// after is how many slots a replay would have at least.
func (d planDisk) after() uint64 { return max(d.slot, d.base()) - d.base() }

func (d planDisk) shown() admin.PlanSlots {
	out := admin.PlanSlots{AtLeast: max(d.slot, d.base()), Selected: max(d.selected, d.base()), All: d.all(), Checkpoint: d.base(), After: d.after(), Limit: planSlots, Streams: []admin.PlanStream{}}
	for i, s := range d.streams {
		if i == planStreamLines {
			out.StreamsOmitted = len(d.streams) - i
			break
		}
		line := admin.PlanStream{Origin: s.stream.Origin.String(), Journal: s.stream.Journal.String(), First: s.first, Through: s.through, Slot: s.slot}
		if s.err != nil {
			line.Unknown = planText(s.err.Error())
		}
		out.Streams = append(out.Streams, line)
	}
	return out
}
