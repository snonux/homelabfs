package normalnode

// The report of a node for a takeover (steps S1 and S2, task ad5, T8;
// docs/spec/Takeover/13-building-the-messages.md, "The report of a node"). The controller of a takeover asks for it by
// message (takeover_report_serve.go). A node that promised the attempt, and lives stopped or was started again, reads its
// disk, seals what it found and writes that once behind its own journal.

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"time"

	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/ctxlock"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/recovery/promise"
	"git.buetow.org/homelabfs/internal/recovery/survey"
	"git.buetow.org/homelabfs/internal/replication/receiver"
)

var (
	// ErrReportEarly: this node has not refused the old authority for this attempt, or not all of it has ended.
	ErrReportEarly = errors.New("normalnode: this node makes no report before it has stopped for the attempt")
	// ErrNoOwnJournal: a launch that serves makes its journal before all else. So this disk lost it, or never served, and nothing
	// here tells which.
	ErrNoOwnJournal = errors.New("normalnode: this node has no journal of its own under the authority, and so nothing that it could report")
	// ErrTwoReports: one attempt has one report of a node.
	ErrTwoReports = errors.New("normalnode: there are two whole reports for one attempt on this disk")
)

// SealedReport is the one report of this node for an attempt: the frames of it in this node's journal, and what they were
// made of, for a decision at this node.
type SealedReport struct {
	Set    survey.Set
	Report survey.Report
}

// nodeReport makes it.
type nodeReport struct {
	authority record.NormalAuthority
	promise   record.TransitionPromise
	promised  record.UUID // the attempt that this node promised itself to, only for takeJournals, which is part of none
	self      record.Launch
	asker     record.Launch   // the controller that this answers
	current   record.UUID     // the journal of this launch
	lifetimes []record.Launch // every start of this node, this one too
	lostRAM   bool
	spare     record.UUID // the node that may be taken in (Node.spare)
	kept      *keptSet    // what this launch kept in memory of the sequencer's transactions; nil for none
	journals  *SharedJournals
	seals     reportSeals
	look      func(context.Context) planDisk
	now       func() time.Time
	remembers *reportMemory
	copies    func(context.Context) (ingester, error) // what puts the frames of others into the copies here
	room      func(int, receiver.CopyFrame) bool      // for one more frame in a copy that openCopies opened; nil is always
	most      int64                                   // work that it reads (record.WorkOf), zero is record.MaxReportWork and the margin
	// mostReports are the bytes of reports and seals that it keeps in memory, zero is three times most, or maxSealed.
	mostReports int64
	mostNames   int64 // the same of what earlier attempts left, zero is maxNames
	batch       int   // of frames that go at once, zero is frameBatch
	settings    viewSettings
	roles       *roleState      // for an authority with transactions
	base        *succession     // what the authority began with; nil for the empty volume, and at a node that lacks it
	successors  *SuccessorFiles // nil: noSuccessor says why
	ahead       *preparation    // what I3 does beside the file of the authority
	noSuccessor error
	server      SuccessorServer // nil: this node has nothing that serves a successor
	handed      **handedOver    // what the launch keeps of what it gave to server
	again       *handedOver     // the ask is one of the attempt that server has already
}

// reportFor holds the preconditions of a report against this node, and keeps every other one away until done.
func (n *Node) reportFor(ctx context.Context, p record.TransitionPromise) (r *nodeReport, done func(), err error) {
	if n.takeover == nil {
		return nil, nil, ErrNoTakeover
	}
	if err := ctxlock.Lock(ctx, &n.takeover.reporting); err != nil {
		return nil, nil, err
	}
	defer func() {
		if err != nil {
			n.takeover.reporting.Unlock()
		}
	}()
	if err := n.barred(); err != nil {
		return nil, nil, err
	}
	a, hash, ok := n.takeoverAuthority()
	if !ok || hash != p.PredecessorAuthority {
		return nil, nil, fmt.Errorf("%w: the authority here is another one than that of the attempt", ErrReportEarly)
	}
	if err := n.hasPromised(a, p); err != nil {
		return nil, nil, err
	}
	served, err := n.hasEnded(ctx, a, hash)
	if err != nil {
		return nil, nil, err
	}
	r, err = n.newReport(ctx, a, p, served)
	return r, func() {
		n.takeover.letsGo(keptIdle)
		n.takeover.reporting.Unlock()
	}, err
}

func (n *Node) newReport(ctx context.Context, a record.NormalAuthority, p record.TransitionPromise, served bool) (*nodeReport, error) {
	c, id := n.catchUp.Load(), n.lifetime.Identity()
	if c == nil {
		return nil, errNoLedger
	}
	hash := p.PredecessorAuthority
	self := record.Launch{Node: id.Node, Incarnation: id.Incarnation}
	r := &nodeReport{authority: a, promise: p, self: self, current: c.roles.Journal, journals: c.journals, seals: reportSeals{n.takeover.root, p.Transition},
		now: time.Now, remembers: &n.takeover.reports, spare: n.spare(a),
		settings: settingsOf(c.roles), roles: n.repl.roles, base: n.repl.roles.succeeds(hash), successors: n.takeover.successors, noSuccessor: n.takeover.noSuccessor, server: n.takeover.serving(), handed: &n.takeover.handed}
	r.look = r.looksAt(n, hash)
	if n.takeover.successors != nil {
		r.ahead = n.preparation(c.journals, c.roles.Journal)
	}
	starts, err := cluster.Launches(ctx, n.takeover.root)
	if err != nil {
		return nil, err
	}
	for _, s := range starts {
		r.lifetimes = append(r.lifetimes, record.Launch{Node: id.Node, Incarnation: s})
	}
	if len(starts) > record.MaxReportStarts {
		return nil, fmt.Errorf("%w: this node was started %d times, and a report has room for %d", survey.ErrTooLarge, len(starts), record.MaxReportStarts)
	}
	if !slices.Contains(r.lifetimes, self) {
		return nil, fmt.Errorf("normalnode: the control directory does not have the start of this launch %s", self.Incarnation)
	}
	if n.repl.onlyCopies(hash) || n.takeover.fence != nil && record.TakenOver(a) {
		// A takeover made this authority. What the launches before it had ended with the authority before, and S3 could not show the end
		// of one that a cold start replaced. So it has to know only of those behind it: each has a join record here from before its first
		// frame, also the one that the authority names, and is stopped like any other.
		if r.lifetimes, err = n.takeover.fence.launchesOf(ctx, hash, self); err != nil {
			return nil, err
		}
	}
	// An earlier launch took its RAM with it. Of this one the ledger knows, if it ever had a right.
	// The partner is one exact launch: what counts of its RAM is what it accepted of A's own writes, which no launch before
	// it could do, nor it without a right. So it says that its RAM is lost only if it accepted one: beside the word that A had
	// no clients that is a contradiction (survey.LostSequencer).
	partner := self == a.OwnerPartner
	hadRights := self.Node == a.Sequencer.Node && self != a.Sequencer || self.Node == a.OwnerPartner.Node && !partner // in a launch before
	r.lostRAM = !partner && (!served || hadRights || len(r.lifetimes) > 1)
	r.takesCopiesOf(c)
	if on, _ := a.Runs(); on && partner && n.repl.roles != nil {
		if partners := &n.repl.roles.partners; partners.of(hash) == nil { // also one that served an earlier authority
			r.kept, err = partners.never(hash)
		} else if !served { // its install failed behind the roles
			err = r.keepsOf(ctx, partners, hash)
		}
		if err != nil {
			return nil, err
		}
	}
	if served && !r.lostRAM {
		_, ram, err := n.ledgerFor(a, self).Preserve(ctx)
		if err != nil {
			return nil, err
		}
		r.lostRAM = ram != participant.RAMEmpty
		if partner {
			if err := r.keepsOf(ctx, &n.repl.roles.partners, hash); err != nil {
				return nil, err
			}
		}
	}
	return r, nil
}

// takesCopiesOf says where frames of others go: into the round of the catch-up, or into a receiver of this report if there is none.
func (r *nodeReport) takesCopiesOf(c *CatchUp) {
	r.copies = func(ctx context.Context) (ingester, error) {
		if _, still := c.still(); still { // also at a node that served, if no round of its catch-up has them open: none begins any more
			return r.openCopies(ctx)
		}
		return c.ingest, nil
	}
	r.room = func(size int, frame receiver.CopyFrame) bool {
		return c.roles.room.with(c.hold()).sparesCopy(context.Background(), size, frame)
	}
}

// hasPromised: the control root closes a for exactly this attempt, in every volume.
func (n *Node) hasPromised(a record.NormalAuthority, p record.TransitionPromise) error {
	want, err := record.EncodeTransitionPromise(p)
	if err != nil {
		return err
	}
	if err := n.promises.Shut(a); err == nil {
		return fmt.Errorf("%w: its promise floor does not close the authority", ErrReportEarly)
	} else if !errors.Is(err, promise.ErrClosed) {
		return err // a loss record or damage: a person decides
	}
	for _, v := range a.Volumes {
		f, err := n.promises.Floor(promise.Lineage{Cluster: a.Cluster, Generation: a.RecoveryGeneration, Volume: v.Volume})
		if err != nil {
			return err
		}
		if string(f.PromiseBytes) != string(want) {
			return fmt.Errorf("%w: it has promised volume %s to no attempt, or to another one", ErrReportEarly, v.Volume)
		}
	}
	return nil
}

// hasEnded: every right that this launch had under a is stopped, and what began before is over. served is whether it
// had any; a launch that never installed a gave none out.
func (n *Node) hasEnded(ctx context.Context, a record.NormalAuthority, hash record.Hash) (served bool, err error) {
	n.repl.mu.Lock()
	served = n.repl.everInstalled
	n.repl.mu.Unlock()
	if !served {
		return false, nil
	}
	if !n.speaks() {
		return true, fmt.Errorf("%w: its roles have no rights that a step could stop", ErrReportEarly)
	}
	rights, err := n.rightsUnder(a, hash)
	if err != nil {
		return true, err
	}
	for _, r := range rights {
		select {
		case <-r.Stopped():
		default:
			return true, fmt.Errorf("%w: the right %s is not stopped", ErrReportEarly, r.Domain().Kind)
		}
		if err := r.Drain(ctx); err != nil {
			return true, err
		}
	}
	return true, nil
}

// seal is S1: it gives the report that is on the disk, or makes it. A repeat writes nothing, also in a later launch. A
// report whose state is UNKNOWN is one too: the disk has a mark, and a person decides. The seal is durable before the first frame is written.
func (r *nodeReport) seal(ctx context.Context) (SealedReport, error) {
	d, out, err := r.standing(ctx)
	switch {
	case err == nil:
	case !errors.Is(err, errNoReport):
		return out, err
	default:
		if out, err = r.sealAnew(ctx, d); err != nil {
			return SealedReport{}, err
		}
		if err = r.write(ctx, out.Set.Frames); err != nil {
			return out, err
		}
	}
	_, err = r.remember(d, out)
	return out, err
}

// errNoReport: the disk was read whole, and no whole report is on it.
var errNoReport = fmt.Errorf("%w: its own report is not on its disk yet", ErrReportEarly)

// standing is the disk and the report that is on it, held against each other.
func (r *nodeReport) standing(ctx context.Context) (*reportDisk, SealedReport, error) {
	if err := r.endWork(ctx); err != nil {
		return nil, SealedReport{}, err
	}
	d, err := r.read(ctx)
	if had := r.memory().disk.confirmed(d); err == nil && had != nil {
		return d, had.own, nil
	}
	switch {
	case err != nil:
		return nil, SealedReport{}, err
	case len(d.whole) == 0:
		return d, SealedReport{}, errNoReport
	case len(d.whole) > 1:
		return d, SealedReport{}, ErrTwoReports
	}
	report, err := d.whole[0].Confirm(r.authority, d.disk)
	if err != nil {
		return d, SealedReport{}, err
	}
	return d, SealedReport{d.whole[0], report}, nil
}

// endWork ends what this launch may still write. It comes before the look, and before this launch makes its journal:
// that one would hide that there was none.
func (r *nodeReport) endWork(ctx context.Context) error {
	if err := r.hasOwnJournal(ctx); err != nil {
		return err
	}
	if err := r.keep(ctx); err != nil { // it is work, and it has to be in the report
		return err
	}
	if err := r.journals.EndWork(ctx, r.authority, r.self.Node); err != nil {
		return err
	}
	_, err := streamLedger{r.journals, r.authority, r.self.Node, r.current}.own(ctx)
	return err
}

func (r *nodeReport) hasOwnJournal(ctx context.Context) error {
	own, err := EarlierStreams(ctx, segment.ReadOnly(r.journals.backend), r.authority, r.self.Node, record.UUID{})
	if err != nil {
		return fmt.Errorf("%w: %w", ErrReportDisk, err)
	}
	if len(own) == 0 {
		return ErrNoOwnJournal
	}
	return nil
}

// sealAnew is the seal that this launch made before an append failed, or a new one.
func (r *nodeReport) sealAnew(ctx context.Context, d *reportDisk) (SealedReport, error) {
	for _, s := range d.seals {
		if s.attempt == r.promise.Transition && s.launch == r.self.Incarnation {
			// The sync that ended the writing of it can have failed: then the seal is seen, and a power cut can still take it. The
			// same sync once more can say yes without having written, so the seal is written again.
			if err := r.seals.keep(ctx, s.launch, s.set); err != nil {
				return SealedReport{}, err
			}
			report, err := s.set.Confirm(r.authority, d.disk)
			return SealedReport{s.set, report}, err
		}
	}
	report, err := survey.Seal(r.authority, r.promise, d.disk)
	if err == nil && d.disk.Mark == "" {
		if d.disk.Mark = report.CutNamed(d.disk.Cuts); d.disk.Mark != "" {
			report, err = survey.Seal(r.authority, r.promise, d.disk)
		}
	}
	if err != nil {
		return SealedReport{}, err
	}
	if report.Disk.Unread != "" {
		return SealedReport{}, fmt.Errorf("%w: %s", ErrReportDisk, report.Disk.Unread)
	}
	first := uint64(1)
	for _, j := range d.disk.Journals {
		if j.Stream != r.own() {
			continue
		}
		last, err := j.Last()
		if err != nil {
			return SealedReport{}, err
		}
		if last != nil {
			first = last.Sequence + 1
		}
	}
	now := r.now()
	set, err := survey.Encode(r.own(), first, record.Time{Seconds: now.Unix(), Nanoseconds: uint32(now.Nanosecond())}, report)
	if err != nil {
		return SealedReport{}, err
	}
	return SealedReport{set, report}, r.seals.keep(ctx, r.self.Incarnation, set)
}

// own is the stream that this launch reports in: that of the closure's first volume.
func (r *nodeReport) own() record.OriginStream {
	v := r.authority.Volumes[0]
	return record.OriginStream{Cluster: r.authority.Cluster, Volume: v.Volume, Generation: v.Generation, Configuration: v.Configuration, Epoch: v.Epoch, Origin: r.self.Node, Journal: r.current}
}

// write appends the frames, each synced. One that is there already is taken again.
func (r *nodeReport) write(ctx context.Context, frames [][]byte) error {
	r.memory().parts.holds = nil
	j, err := r.journals.Journal(ctx, r.own())
	if err != nil {
		return err
	}
	return j.Exclusive(ctx, func() error {
		for _, raw := range frames {
			if _, err := j.Append(ctx, raw); err != nil {
				return err
			}
		}
		return nil
	})
}
