package normalnode

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"path"
	"slices"
	"strings"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/fsservice"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/origintxn/keepstore"
	"git.buetow.org/homelabfs/internal/recovery/survey"
	"git.buetow.org/homelabfs/internal/storage"
	"git.buetow.org/homelabfs/internal/vfs"
)

// This file is what a new authority with runs begins from (r15 slice 4d-4d;
// docs/spec/Transactions/06-one-order-joining.md). Every node with runs asks it before each
// install of another authority, where no lock is held (Replication.installChanging). It
// looks at the node's own disk for every epoch of the volume, whether or not the node has the
// client path and its look (E1). A disk with data of an earlier authority is refused, as the
// client path does, unless the sealed disks of all nodes prove the whole history: then A's
// view, order and service, and both roles of B, begin from that.
//
// It only reads. What the evidence is, and that it is whole, is the word of the one who
// hands it in (runEvidence); no daemon does that yet.

// runEvidence is what was sealed of the volume before a new authority.
type runEvidence struct {
	// Predecessors are all authorities that the control root ever decided for the closure,
	// oldest first, also one that no node ever installed, and never from a disk. None: the new
	// authority is the first. Once a list is in a kept record (Takeovers), one that differs is
	// refused for good.
	Predecessors []record.NormalAuthority
	// Disks are those of all admitted nodes. One that is left out makes the recovery wait,
	// unless Copies replace it (origintxn.RecoverInput).
	Disks []sealedDisk
	// Copies are what the memory holders that still live had sealed (KeptPartners.Seal),
	// and what an earlier recovery kept: the stores of all nodes that ever got records,
	// joined by keepstore.Join. A store that cannot be read is no empty one: without it the
	// evidence is not whole, and there is an error instead.
	Copies []origintxn.Equivalent
	// Ended are the launches that are positively ended.
	Ended []record.Launch
	// Keep makes copies durable where the next recovery finds them (keepstore.Store.Keep).
	// Only A asks for it, before it serves. It may be asked for the same ones again. So that
	// the loss of one disk does not take them, it puts the same records on B's disk too
	// before it returns. B keeps none of its own: it can have read another history from
	// other evidence, and of two places the lower one stands in silence.
	Keep func(context.Context, []origintxn.Equivalent) error
	// Takeovers has what each recovery began from, for the nodes that prove a checkpoint of its
	// successor later (run_takeover.go). Nil: it is not handed on.
	Takeovers takeovers
	// Starts are the stores of the starts of all nodes whose disks are handed in (run_begin_start.go). One that
	// cannot be read is no empty one, as with Copies. None: the recovery begins at the first baseline.
	Starts []keptStarts
}

// sealedDisk is the journal root of one node, which refused the old authorities for good.
type sealedDisk struct {
	Root      segment.Backend
	Reporter  record.Launch   // it answers for the disk
	Lifetimes []record.Launch // every launch of the node up to now, the reporter included
}

// runStart is what a new authority begins from. Without history it is the first one.
type runStart struct {
	hash    record.Hash
	history *fsservice.TransactionHistory
	limits  storage.Limits
	base    uint64 // sequencer.RunInputs.Base
}

// maxHistory bounds the frames that a recovery reads from one disk into RAM.
const maxHistory = 256 << 20

var errUnproved = fmt.Errorf("WAITING(run-evidence): nothing was handed in that proves what the disk holds: %w", fsapi.Unavailable)

// errOldLook refuses an install whose look at the disk is older than what was installed
// since (E2 of the review of 4d-4d; docs/spec/Transactions/07-one-order-visible-cuts.md,
// item 8).
var errOldLook = fmt.Errorf("the look at this node's disk is older than what was installed since: %w", fsapi.Stale)

// errAuthorityEnded refuses an authority that ended for a later one, see mayKeep.
var errAuthorityEnded = fmt.Errorf("a recovery for a later authority has begun to keep what it rests on, so this one is not installed any more: %w", fsapi.Stale)

// begin finds out what authority a begins from on this node. An error refuses the install.
// mayKeep is asked before anything is kept (Replication.mayKeep).
func (s *roleState) begin(ctx context.Context, a record.NormalAuthority, mayKeep func([]record.NormalAuthority) error) (*runStart, error) {
	hash, err := record.NormalAuthorityHash(a)
	if err != nil {
		return nil, err
	}
	if s.local == a.Sequencer {
		if err := errors.Join(s.secondErrUnder(hash), s.spentErr(hash)); err != nil {
			return nil, err // no disk helps this process
		}
	}
	if start := s.succeeds(hash).first(); start != nil {
		return start, nil // made of this disk behind the end of all work on it (nodeReport.runsUnder)
	}
	first := &runStart{hash: hash}
	if s.order.repl.onlyCopies(hash) {
		return first, nil // it has no role and shows nothing of what is on its disk (FollowSuccessor)
	}
	journals, ok := s.cfg.Journals.(*SharedJournals)
	if !ok {
		return nil, fmt.Errorf("normalnode: runs over journals that do not roll, and whose disk nobody can look at: %w: %w", segment.ErrLimit, fsapi.Unsupported)
	}
	refusal := CheckEarlierData(ctx, journals.backend, a)
	if refusal == nil && s.local != a.Sequencer && s.local != a.OwnerPartner {
		if s.cfg.runs.evidence == nil { // else a can be a later authority, and the starts may be of the ones before it
			if err := s.strangeStarts(hash); err != nil {
				return nil, err
			}
		}
		return first, nil // nothing, or something of a: this node took the authority before and restarted
	}
	found, err := s.look(ctx, journals, a)
	if err != nil {
		return nil, err
	}
	if len(found.streams[hash]) > 0 {
		// A and B are named by their launch, so this process wrote it, and what else it
		// knew of the authority is gone.
		return nil, fmt.Errorf("normalnode: the disk holds data of this same authority, whose roles are gone; only a new one goes on: %w: %w", ErrEarlierData, fsapi.Stale)
	}
	var e runEvidence
	if s.cfg.runs.evidence != nil {
		if e, err = s.cfg.runs.evidence(ctx, a); err != nil {
			return nil, recoveryRefused(refusal, fmt.Errorf("the evidence of the earlier authorities: %w", err))
		}
	}
	if len(e.Predecessors) == 0 {
		if refusal == nil && found.files == 0 {
			if err := s.strangeStarts(hash); err != nil {
				return nil, err
			}
			return first, nil
		}
		return nil, recoveryRefused(errors.Join(refusal, ErrEarlierData), errUnproved)
	}
	if keep := e.Keep; keep != nil {
		e.Keep = func(ctx context.Context, c []origintxn.Equivalent) error {
			if err := mayKeep(e.Predecessors); err != nil {
				return err
			}
			return keep(ctx, c)
		}
	}
	if e.Takeovers != nil {
		e.Takeovers = endedFirst{e.Takeovers, func() error { return mayKeep(e.Predecessors) }}
	}
	return s.proved(ctx, journals.limits, a, hash, e, refusal)
}

// strangeStarts refuses to begin a volume with nothing in the journals beside a kept start of another authority. That start
// proves that this node once held data, so its journals are lost or were replaced; and none of the new authority would ever
// be agreed on, which ends the writing after it has taken data (F3 of the review of the key).
func (s *roleState) strangeStarts(hash record.Hash) error {
	c := s.cfg.runs.starts
	if c == nil || c.store == nil {
		return nil
	}
	at, ok := c.store.Last()
	if !ok || at.Authority == hash {
		return nil
	}
	return fmt.Errorf("normalnode: %w: the journals of this node hold nothing of it, but %s/starts in its control directory keeps a start of the earlier authority %x, up to its slot %d. Nothing was written. Bring back the journals that belong to this control directory. Only for a volume whose data may go: give it a new control directory too",
		ErrEarlierData, TransactionsDirectory, at.Authority[:4], at.Serial)
}

// proved is the end of begin: the history that the evidence e proves, or the refusal, which
// names what e itself says is gone (errCopyGone).
func (s *roleState) proved(ctx context.Context, limits segment.OriginLimits, a record.NormalAuthority, hash record.Hash, e runEvidence, refusal error) (*runStart, error) {
	h, err := s.recoverRuns(ctx, limits, a, e)
	if err != nil {
		if e.copyGone() {
			err = fmt.Errorf("%w: %w", err, errCopyGone)
		}
		return nil, recoveryRefused(refusal, fmt.Errorf("the transactions of the earlier authorities: %w", err))
	}
	h.hash = hash
	return h, nil
}

// errCopyGone marks a refusal of the recovery under evidence that names a launch of B as
// ended of which nothing sealed was handed in (O2 of the review of 4d-4e). The refusal
// then does not ask for what B sealed of its RAM, which no longer exists.
var errCopyGone = errors.New("a launch of B ended, and nothing that it sealed was handed in")

// copyGone reports that a memory holder of an earlier authority is named as ended and no
// copy of what it kept for A under that authority was handed in.
func (e runEvidence) copyGone() bool {
	for _, a := range e.Predecessors {
		hash, err := record.NormalAuthorityHash(a)
		if err != nil || !slices.Contains(e.Ended, a.OwnerPartner) {
			continue
		}
		if !origintxn.Copied(e.Copies, hash, a.Sequencer.Node) {
			return true
		}
	}
	return false
}

// recoveryRefused is a refusal of begin over data of an earlier authority (O1 of the review
// of 4d-4d). earlier is what the look at the disk said, or nil if it found nothing of
// another authority. The refusal is an ErrEarlierData then, as the look's is, but it does
// not stand behind the look's text: that advises new, empty directories, which is for
// disposable data that nobody recovers, and here the directories hold what clients were
// answered. It says what to do instead, by the kind of why, and asks for nothing that
// the evidence itself says is gone (errCopyGone).
func recoveryRefused(earlier, why error) error {
	do := "Hand in what is missing or in doubt and install again: the sealed disk of every admitted node, what B sealed of its RAM, and each launch that ended"
	switch {
	case errors.Is(why, errUnproved):
		do = "Hand in the evidence and install again: every earlier authority from the control root, the sealed disk of every admitted node, and what B sealed of its RAM. Only a test can hand it in yet, so until then the volume stays refused"
	case errors.Is(why, errNoStart):
		do = "Hand in the stores of the starts of every admitted node with their disks and install again. What the journals or an earlier try lack is in a start on which the nodes agreed. That is no sign of a loss"
	case errors.Is(why, fsapi.Unsupported):
		do = "The recovery does not read that yet, and no step of an operator changes it: the volume stays refused until it does"
	case errors.Is(why, fsapi.Stale):
		do = "The evidence contradicts the control root or itself. Hand in every authority that the control root ever decided, oldest first, also one that was never installed, and the disks as they are; this node does not choose between two disks"
	case errors.Is(why, keepstore.ErrFull):
		do = "Give the store of the recovery evidence more room and install again. Remove nothing from it: it can be the only trace of an answer"
	case errors.Is(why, errCopyGone):
		do = "Hand in what is missing or in doubt and install again: the sealed disk of every admitted node and each launch that ended. A launch of B ended without a seal, and what it held in RAM went with it: nobody can hand that in any more. If the refusal is for an end of A's journal that was cut off, nothing shows now whether A acted on it, and the volume stays refused"
	}
	written := "Nothing was written"
	if errors.Is(why, errNotKept) {
		written = "The journals are as they were. Some of what the recovery rests on may be kept already, and the next try reads it"
	}
	keep := written + ". Do not empty or replace the directories: they hold what clients were answered"
	if earlier == nil {
		return fmt.Errorf("normalnode: %w. %s. %s", why, keep, do)
	}
	return fmt.Errorf("normalnode: %w: the disk holds data of an earlier authority, and it was not recovered: %w. %s. %s", ErrEarlierData, why, keep, do)
}

// beginRuns is roleState.begin for an install. The authority that is installed keeps what it
// began from, as its roles stay. For another one the old roles go first, and are fenced:
// what they still wrote behind the look would be missing in what the new one begins from. So
// if this refuses, no authority is installed, as after every install that fails, and the
// refusal says so (C1): without runs a refused look leaves the node as it was.
func (r *Replication) beginRuns(ctx context.Context, a record.NormalAuthority, hash record.Hash) (runLook, error) {
	r.mu.Lock()
	if r.closed || r.authority != nil && r.hash == hash {
		r.mu.Unlock()
		return runLook{}, nil
	}
	if r.ended[hash] { // it comes late: what is installed stays
		r.mu.Unlock()
		return runLook{}, fmt.Errorf("normalnode: %w", errAuthorityEnded)
	}
	dropped := r.dropAllLocked()
	hooks := r.hooksLocked()
	r.authority, r.reads, r.confirmed = nil, nil, nil
	r.serving.Store(0)
	r.auth.Uninstall()
	r.roles.resetFor(record.Hash{}, r.roles.succeeds(hash))
	look := runLook{generation: r.generation} // behind the release: nothing writes from here on
	r.mu.Unlock()
	notify(hooks, dropped)
	var err error
	mayKeep := func(ended []record.NormalAuthority) error { return r.mayKeep(look, ended) }
	if look.begins, err = r.roles.begin(ctx, a, mayKeep); errors.Is(err, errOldLook) {
		return look, nil // nothing was kept; the lock says if it is this authority that was installed since
	} else if err != nil {
		return runLook{}, fmt.Errorf("%w. The roles of the authority before went first, so this node has no authority now and serves nothing", err)
	}
	return look, nil
}

// runLook is what beginRuns found, and the install generation of the Replication at that
// time. begins is nil if the authority was installed already, which keeps what it began
// from.
type runLook struct {
	begins     *runStart
	generation uint64
}

// stillHoldsLocked compares the look with what was installed since, under the lock of the
// Replication, where the install goes on (E2 of the review of 4d-4d). The look read the
// disk without the lock. Roles that were installed since may have written behind it, and
// answered clients: a history without that would lose it, and no error would say so.
//
// An authority that has ended for a later one is refused too, whatever its look says
// (mayKeep).
//
// Every install that gets the lock makes a new generation, so the same generation means
// that the node had no roles in between. If the very same authority is installed now, by a
// call beside this one, its look held by this rule, and this call is a second install of
// it: nil, the installed one keeps what it began from. Anything else refuses, and changes
// nothing: what is installed now stays, and the caller installs again, with a new look.
func (l runLook) stillHoldsLocked(r *Replication, hash record.Hash) (*runStart, error) {
	switch {
	case r.authority != nil && r.hash == hash:
		return nil, nil
	case r.ended[hash]:
		return nil, fmt.Errorf("normalnode: %w", errAuthorityEnded)
	case l.begins != nil && l.generation == r.generation:
		return l.begins, nil
	}
	return nil, oldLook()
}

// mayKeep decides, right before a recovery keeps what it rests on, that the authorities
// before its successor have ended on this node, until its process ends. What it keeps can be
// the place where one of them ended, and that record cannot be taken back.
// If one of them were installed behind it and answered a client, the record would refuse
// every later authority for good. So in one step under the lock: if anything was installed
// since the look, the look is old and nothing is kept; if not, none of them is installed
// from here on (stillHoldsLocked).
func (r *Replication) mayKeep(l runLook, ended []record.NormalAuthority) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed || l.generation != r.generation {
		return errOldLook
	}
	if r.ended == nil {
		r.ended = map[record.Hash]bool{}
	}
	for _, a := range ended {
		hash, err := record.NormalAuthorityHash(a)
		if err != nil {
			return err
		}
		r.ended[hash] = true
	}
	return nil
}

func oldLook() error {
	return fmt.Errorf("normalnode: %w. Nothing was changed: what is installed now stays. Install this authority again, and its look is new", errOldLook)
}

// beginning is what begin found for a. It is under the lock of the Replication.
func (s *roleState) beginning(a record.NormalAuthority) (*runStart, error) {
	hash, err := record.NormalAuthorityHash(a)
	if err != nil {
		return nil, err
	}
	if s.begins == nil || s.begins.hash != hash {
		return nil, fmt.Errorf("normalnode: runs without the look at this node's disk for earlier data: %w", fsapi.Unsupported)
	}
	return s.begins, nil
}

// look reads what this node's own disk holds beside the authorities that are recovered.
func (s *roleState) look(ctx context.Context, journals *SharedJournals, a record.NormalAuthority) (*diskLook, error) {
	l := &diskLook{root: journals.backend, node: s.local.Node, authorities: []record.NormalAuthority{a}}
	return l, l.walk(ctx)
}

// recoverRuns proves the history before a, or says what is missing. A chain with ordinary
// writes is refused until the recovery reads those too (part 5, slice 5).
func (s *roleState) recoverRuns(ctx context.Context, limits segment.OriginLimits, a record.NormalAuthority, e runEvidence) (*runStart, error) {
	image, storageLimits, baseline, err := s.captured(ctx, e.Predecessors[0])
	if err != nil {
		return nil, err
	}
	images := []storage.Snapshot{image}
	in, begun, highest, taken, err := s.takenOver(ctx, a, e, baseline)
	if err != nil {
		return nil, err
	}
	copies := diskCopies{}
	if !taken {
		var start *origintxn.Start
		if start, begun, err = e.agreedStart(ctx); err != nil {
			return nil, err
		}
		if in, highest, copies, err = s.runInput(ctx, limits, a, e, baseline, start); err != nil {
			return nil, err
		}
	}
	if in.Start != nil {
		images = begun
	}
	keep := e.Keep
	if keep != nil {
		keep = func(ctx context.Context, c []origintxn.Equivalent) error { return notKept(e.Keep(ctx, c)) }
	}
	if s.local != a.Sequencer {
		keep = func(context.Context, []origintxn.Equivalent) error { return nil } // it serves nothing from them
	}
	history, err := fsservice.RecoverTransactions(ctx, fsservice.TransactionRecovery{Evidence: in, Images: images, Limits: storageLimits, MaxBytes: s.cfg.Limits.WithDefaults().MaxSnapshotBytes, Retain: keep, Accept: ledgered, WithoutReceipts: s.cfg.Limits.Ledger > 0})
	if errors.Is(err, origintxn.ErrOwnUndecided) {
		return nil, fmt.Errorf("%w. %s", err, copies.ends(e.Predecessors))
	}
	if err != nil {
		return nil, err
	}
	if s.local == a.Sequencer && e.Takeovers != nil {
		if err := handOn(ctx, e.Takeovers, in); err != nil {
			return nil, err
		}
	}
	if err := logicalview.CheckBaseline(logicalview.Config{Authority: a, NamelessEnd: s.cfg.NamelessEnd, Limits: s.cfg.Limits, Baseline: history.Images(), Used: history.Used()}); err != nil {
		return nil, fmt.Errorf("normalnode: the recovered files have no room in the view: %w", err)
	}
	h := &runStart{history: history, limits: storageLimits}
	for _, serial := range highest { // of any kind, resolved or not: never one too low
		h.base += serial
	}
	h.base = max(h.base, history.Generation())
	return h, nil
}

// ledgered refuses a history in which an answered transaction can be missing unseen.
func ledgered(h *fsservice.TransactionHistory) error {
	if lost := h.Unledgered(); len(lost) > 0 {
		return fmt.Errorf("WAITING(run-evidence): nobody has the ledger of A of %d earlier authorities, so an answered transaction can be missing unseen: %w", len(lost), fsapi.Unavailable)
	}
	return nil
}

// runInput is the evidence as the recovery takes it: what was handed in, and what each
// sealed disk holds. highest has, for each authority, the highest serial that any frame
// speaks of. With the reading of own writes, what B sealed of A's own work is completed
// from B's disk for the slots that B released or forgot by a start (run_recovery_partner_disk.go); copies has
// what the disks hold of other nodes' journals. The recovery begins at start, nil for the first baseline.
func (s *roleState) runInput(ctx context.Context, limits segment.OriginLimits, a record.NormalAuthority, e runEvidence, baseline record.Hash, start *origintxn.Start) (in origintxn.RecoverInput, highest map[record.Hash]uint64, copies diskCopies, err error) {
	in = origintxn.RecoverInput{Predecessors: e.Predecessors, Successor: a, Baseline: baseline, Start: start, Equivalents: e.Copies, Gone: e.Ended, OwnWrites: s.cfg.runs.ownWrites, OthersWrites: s.cfg.runs.othersWrites}
	highest, copies = map[record.Hash]uint64{}, diskCopies{}
	raiseTo(highest, start)
	var ends []cutEnd
	for _, d := range e.Disks {
		journal, witnesses, held, err := d.readAll(ctx, limits, a, e, start, highest, &ends)
		if err != nil {
			return in, nil, nil, fmt.Errorf("the disk of node %v: %w", d.Reporter.Node, err)
		}
		in.Journals, in.Witnesses = append(in.Journals, journal), append(in.Witnesses, witnesses...)
		copies[d.Reporter.Node] = held
	}
	successor, err := record.NormalAuthorityHash(a)
	if err != nil {
		return in, nil, nil, err
	}
	before := (&diskLook{authorities: append(slices.Clone(e.Predecessors), a), start: start}).skips
	if err := atOrigin(ends, in.Journals, copies, start, func(h record.Hash) bool { return h == successor || before(h) }); err != nil {
		return in, nil, nil, err
	}
	if in.OwnWrites {
		if in.Equivalents, err = copies.released(e.Predecessors, e.Copies, e.Starts); err != nil {
			return in, nil, nil, err
		}
	}
	for _, c := range in.Equivalents {
		for _, raw := range c.Frames {
			if err := raise(highest, raw); err != nil {
				return in, nil, nil, err
			}
		}
	}
	return in, highest, copies, nil
}

// raise notes the highest serial that a frame speaks of, for each authority.
func raise(highest map[record.Hash]uint64, raw []byte) error {
	r, err := record.DecodeNormal(raw)
	if err != nil {
		return err
	}
	if f, ok := r.Payload.(record.OriginFragment); ok {
		return raise(highest, f.GrantBytes)
	}
	slot, named, err := slotOf(r.Payload)
	if h, phase := record.PhaseGrant(r.Payload); phase {
		slot, named = h.Slot, true
	}
	if named {
		highest[slot.Authority] = max(highest[slot.Authority], slot.Serial)
	}
	return err
}

// read reads the whole disk: the node's own journals of all authorities, and for each
// authority what the disk is a witness of. What cannot be read is said in the witness, and
// the recovery waits then. What the successor wrote already is no part of the history: another
// node can install it later than A.
func (d sealedDisk) read(ctx context.Context, limits segment.OriginLimits, successor record.NormalAuthority, e runEvidence, highest map[record.Hash]uint64) (origintxn.Journal, []origintxn.Witness, error) {
	var ends []cutEnd
	journal, witnesses, _, err := d.readAll(ctx, limits, successor, e, nil, highest, &ends)
	if err == nil {
		err = atOrigin(ends, nil, nil, nil, func(record.Hash) bool { return false }) // one disk alone does not say it
	}
	return journal, witnesses, err
}

// readAll is read for a recovery from start, and what the disk holds of other nodes' journals. ends takes the cut ends of
// its copies, for atOrigin.
func (d sealedDisk) readAll(ctx context.Context, limits segment.OriginLimits, successor record.NormalAuthority, e runEvidence, start *origintxn.Start, highest map[record.Hash]uint64, ends *[]cutEnd) (origintxn.Journal, []origintxn.Witness, map[record.OriginStream][][]byte, error) {
	journal := origintxn.Journal{Node: d.Reporter.Node}
	l := &diskLook{root: d.Root, node: d.Reporter.Node, start: start, authorities: append(slices.Clone(e.Predecessors), successor)}
	if err := l.walk(ctx); err != nil {
		return journal, nil, nil, err
	}
	if l.unknown != "" {
		return journal, nil, nil, fmt.Errorf("%s is of an authority that the control root does not name: %w", l.unknown, fsapi.Stale)
	}
	if err := l.cutCopies(ctx, limits); err != nil {
		return journal, nil, nil, err
	}
	if err := l.sealedCopies(ctx, limits); err != nil {
		return journal, nil, nil, err
	}
	*ends = append(*ends, l.ends...)
	var witnesses []origintxn.Witness
	for _, a := range e.Predecessors {
		hash, err := record.NormalAuthorityHash(a)
		if err != nil {
			return journal, nil, nil, err
		}
		w := origintxn.Witness{Authority: hash}
		disk := survey.Disk{Reporter: d.Reporter, Lifetimes: d.Lifetimes, Unread: l.unread, Mark: l.marks[hash]}
		end, err := l.ownStreams(ctx, limits, a, hash, &disk, &journal, &w, highest)
		if err != nil {
			return journal, nil, nil, err
		}
		for _, stream := range slices.SortedFunc(maps.Keys(l.copies), compareStreams) {
			disk.Journals = append(disk.Journals, survey.Journal{Stream: stream, Frames: l.copies[stream]}) // Seal leaves out those of other authorities
		}
		disk.Mark = cutEndMark(disk.Mark, end, e.Copies, hash, d.Reporter.Node)
		report, err := survey.Seal(a, record.TransitionPromise{PredecessorAuthority: hash}, disk)
		if err != nil {
			return journal, nil, nil, err
		}
		w.Disk = report.Disk
		highest[hash] = max(highest[hash], report.Disk.Selected)
		witnesses = append(witnesses, w)
	}
	return journal, witnesses, l.copies, nil
}

// cutEndMark is the mark of doubt of a sealed disk: mark if there is one, else end, the
// name of a cut end among the node's own streams, unless a copy for the node came in.
// A cut end is a frame that was never synced, so nobody acted on it, unless a disk lost
// what it had synced. What the memory holder kept has every choice that A could select,
// so with that copy nothing is in doubt. An end that somebody set aside, or that diverged,
// stays in doubt. A record of a place is no copy and takes no mark away (origintxn.Copied,
// M1 of the review of O1 to O3).
func cutEndMark(mark, end string, kept []origintxn.Equivalent, authority record.Hash, node record.UUID) string {
	if mark == "" && !origintxn.Copied(kept, authority, node) {
		return end
	}
	return mark
}

// ownStreams reads the node's own streams under a into disk, journal and w's ledger, and raises
// highest. end names a cut end, if one of the streams has one.
func (l *diskLook) ownStreams(ctx context.Context, limits segment.OriginLimits, a record.NormalAuthority, hash record.Hash, disk *survey.Disk, journal *origintxn.Journal, w *origintxn.Witness, highest map[record.Hash]uint64) (end string, err error) {
	for _, stream := range l.streams[hash] {
		frames, cut, err := l.frames(ctx, stream, limits)
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		if errors.Is(err, errCutBelow) && !l.skips(hash) {
			return "", fmt.Errorf("%w: %v", errNoStart, err) // it is no loss, which is what a disk without these frames would say
		}
		if err != nil && disk.Unread == "" {
			disk.Unread = err.Error()
		}
		if cut != "" {
			end = cut
		}
		disk.Journals = append(disk.Journals, survey.Journal{Stream: stream, Frames: frames})
		journal.Frames = append(journal.Frames, frames...)
		for _, raw := range frames {
			if err := raise(highest, raw); err != nil {
				return "", err
			}
			if grantOfSequencer(a, hash, raw) {
				w.Ledger = append(w.Ledger, raw)
			}
		}
	}
	return end, nil
}

// grantOfSequencer reports a grant, ordinary or of a phase, that A gave under a.
func grantOfSequencer(a record.NormalAuthority, hash record.Hash, raw []byte) bool {
	r, err := record.DecodeNormal(raw)
	if err != nil || r.Creator != a.Sequencer {
		return false
	}
	if g, ok := r.Payload.(record.NormalGrant); ok {
		return g.Slot.Authority == hash
	}
	h, ok := record.PhaseGrant(r.Payload)
	return ok && h.Slot.Authority == hash
}

// diskLook is one walk over a node's journal root and what it holds of the volume.
type diskLook struct {
	root        segment.Backend
	node        record.UUID
	start       *origintxn.Start // where the recovery begins, or nil: a journal may be trimmed below it
	authorities []record.NormalAuthority

	files   int
	bytes   int64
	streams map[record.Hash][]record.OriginStream // the node's own ones with a file
	copies  map[record.OriginStream][][]byte      // of other nodes' journals
	copyIns map[string]bool                       // the directories of those that have a file
	begins  map[string]uint64                     // where the release anchor in the directory of a copy says that it begins
	marks   map[record.Hash]string                // an end of an own journal was set aside
	unknown string                                // the first file of an own journal under none of authorities
	unread  string                                // the first thing that was not understood
	broken  []brokenFrame                         // of copies, before cutCopies looked at them
	ends    []cutEnd                              // of copies: what atOrigin has to find
}

func (l *diskLook) walk(ctx context.Context) error {
	l.streams, l.copies, l.marks = map[record.Hash][]record.OriginStream{}, map[record.OriginStream][][]byte{}, map[record.Hash]string{}
	l.begins, l.copyIns = map[string]uint64{}, map[string]bool{}
	hashes, err := l.hashes()
	if err != nil {
		return err
	}
	scan := &earlierScan{root: l.root, authority: l.authorities[0]} // for the volumes that are foreign
	var directory func(string) error
	directory = func(dir string) error {
		entries, err := readEntries(ctx, l.root, dir)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			l.doubt(dir, err)
		}
		for _, e := range entries {
			name := path.Join(dir, e.Name)
			switch {
			case scan.foreign(name), name == birthTree && e.Info.Mode.IsDir():
			case e.Info.Mode.IsDir() && l.passes(name, hashes):
			case e.Info.Mode.IsDir():
				if err := directory(name); err != nil {
					return err
				}
			default:
				l.files++
				if err := l.file(ctx, scan, name, e.Info, hashes); err != nil {
					return err
				}
			}
		}
		return nil
	}
	defer l.released()
	return directory(".")
}

func (l *diskLook) hashes() ([]record.Hash, error) {
	hashes := make([]record.Hash, len(l.authorities))
	for i, a := range l.authorities {
		var err error
		if hashes[i], err = record.NormalAuthorityHash(a); err != nil {
			return nil, err
		}
	}
	return hashes, nil
}

// skips reports whether the recovery reads nothing of the authority with this hash: it begins at a later one.
func (l *diskLook) skips(hash record.Hash) bool {
	at := func(of record.Hash) int {
		return slices.IndexFunc(l.authorities, func(a record.NormalAuthority) bool {
			h, err := record.NormalAuthorityHash(a)
			return err == nil && h == of
		})
	}
	return l.start != nil && at(hash) < at(l.start.Checkpoint.Manifest.Authority)
}

// passes reports whether dir has a journal or a copy of an authority that the recovery skips, or what was set aside of
// one. It is not read at all: what is damaged or missing there, also behind a cut removal, says nothing
// of what lies behind the start, and it does not count against maxHistory.
func (l *diskLook) passes(dir string, hashes []record.Hash) bool {
	if l.start == nil {
		return false
	}
	tree, rest, ok := strings.Cut(dir, "/")
	if !ok || tree != "origin-v3" && tree != "replica-v3" {
		return false
	}
	if aside, below, _ := strings.Cut(rest, "/"); aside == "torn-evidence" || aside == "divergent-evidence" {
		rest = below
	}
	_, hash, found := l.own(rest, hashes)
	if tree == "replica-v3" {
		_, hash, found = l.copyIn(tree+"/"+rest, hashes)
	}
	return found && l.skips(hash)
}

func (l *diskLook) doubt(name string, err error) {
	if l.unread == "" {
		l.unread = fmt.Sprintf("%s: %v", name, err)
	}
}

// foreignMark reports whether all volumes of a mark are foreign. One that does not say so is not.
func (l *diskLook) foreignMark(ctx context.Context, scan *earlierScan, name string, info vfs.Info) (bool, error) {
	var volumes []record.UUID
	if info.Mode.IsRegular() && info.Size <= record.MaxFrame {
		raw, err := scan.read(ctx, name, info.Size)
		if ctx.Err() != nil {
			return false, ctx.Err()
		}
		if err == nil {
			volumes = endedVolumes(name, raw)
		}
	}
	ours := func(id record.UUID) bool {
		return slices.ContainsFunc(l.authorities, func(a record.NormalAuthority) bool {
			return slices.ContainsFunc(a.Volumes, func(v record.NormalVolume) bool { return v.Volume == id })
		})
	}
	return len(volumes) > 0 && !slices.ContainsFunc(volumes, ours), nil
}

func (l *diskLook) file(ctx context.Context, scan *earlierScan, name string, info vfs.Info, hashes []record.Hash) error {
	switch tree, rest, _ := strings.Cut(name, "/"); tree {
	case segment.OriginSpool: // a frame that never got its name
		return nil
	case reclaimDirectory: // what a trim was about to unlink: the anchors say what is gone
		if !strings.HasPrefix(name, segment.EndedMark) {
			return nil
		}
		i := slices.IndexFunc(hashes, func(hash record.Hash) bool { return name == markOfEnded(hash) })
		if i < 0 {
			foreign, err := l.foreignMark(ctx, scan, name, info)
			if err == nil && !foreign && l.unknown == "" {
				l.unknown = name // as a journal of it would be
			}
			return err
		} else if !l.skips(hashes[i]) {
			return fmt.Errorf("%w: this node removed the journals of authority %x behind a start of a later one", errNoStart, hashes[i][:4])
		}
		return nil
	case "origin-v3":
		aside, below, _ := strings.Cut(rest, "/")
		if aside = strings.TrimSuffix(aside, "-evidence"); aside != "torn" && aside != "divergent" {
			aside, below = "", rest
		}
		stream, hash, ok := l.own(path.Dir(below), hashes)
		switch {
		case !ok && l.unknown == "":
			l.unknown = name
		case ok && aside != "":
			l.marks[hash] = name + " was set aside"
		case ok && !slices.Contains(l.streams[hash], stream):
			l.streams[hash] = append(l.streams[hash], stream)
		}
	case "replica-v3":
		if !strings.HasPrefix(name, replicaAside) {
			l.copyIns[path.Dir(name)] = true
		}
		if base := path.Base(name); strings.HasSuffix(base, ".anchor") {
			return l.anchor(ctx, scan, name, info.Size)
		} else if !strings.HasPrefix(base, "s") {
			return nil // a seal: sealedCopies
		}
		if strings.HasPrefix(name, replicaAside) {
			return l.setAside(ctx, scan, name, info.Size, hashes)
		}
		if l.bytes += info.Size; !info.Mode.IsRegular() || info.Size > record.MaxFrame || l.bytes > maxHistory {
			l.doubt(name, segment.ErrLimit)
			return nil
		}
		raw, err := scan.read(ctx, name, info.Size)
		var ref record.NormalRef
		if err == nil {
			ref, err = record.NormalReference(raw)
		}
		if err == nil && "replica-v3/"+strings.TrimPrefix(segment.OriginDirectory(ref.Stream), "origin-v3/") != path.Dir(name) {
			err = segment.ErrCorrupt
		}
		if err != nil {
			l.broken = append(l.broken, brokenFrame{name, err})
			return ctx.Err()
		}
		l.copies[ref.Stream] = append(l.copies[ref.Stream], raw) // readEntries sorts them
	default:
		l.doubt(name, errors.New("nobody reads this for a recovery"))
	}
	return nil
}

// anchor takes where a copy that was trimmed begins. A power cut within the trim leaves some of the frames
// below that, in no order, and they were all released.
func (l *diskLook) anchor(ctx context.Context, scan *earlierScan, name string, size int64) error {
	raw, err := scan.read(ctx, name, min(size, record.MaxFrame))
	var a segment.OriginAnchor
	if err == nil {
		a, err = segment.DecodeOriginAnchor(raw)
	}
	if err != nil {
		l.doubt(name, err)
		return ctx.Err()
	}
	if dir := path.Dir(name); a.Basis == segment.AnchorRelease {
		l.begins[dir] = max(l.begins[dir], a.First)
	}
	return nil
}

// released takes the frames below its anchor out of each copy, as the opening of a journal does.
func (l *diskLook) released() {
	for stream, frames := range l.copies {
		first := l.begins["replica-v3/"+strings.TrimPrefix(segment.OriginDirectory(stream), "origin-v3/")]
		l.copies[stream] = slices.DeleteFunc(frames, func(raw []byte) bool {
			ref, err := record.NormalReference(raw)
			return err == nil && ref.Sequence < first
		})
	}
}

// own is the stream of the node whose directory dir is, below its tree, and its authority.
func (l *diskLook) own(dir string, hashes []record.Hash) (stream record.OriginStream, hash record.Hash, ok bool) {
	id, err := fsapi.ParseUUID(path.Base(dir))
	if err != nil {
		return stream, hash, false
	}
	for i, a := range l.authorities {
		for _, v := range a.Volumes {
			s := record.OriginStream{Cluster: a.Cluster, Volume: v.Volume, Generation: v.Generation, Configuration: v.Configuration, Epoch: v.Epoch, Origin: l.node, Journal: id}
			if segment.OriginDirectory(s) == "origin-v3/"+dir {
				return s, hashes[i], true
			}
		}
	}
	return stream, hash, false
}

// frames are all of an own journal. cut says that its last write was cut off: the frames
// before it were durable. Opening verifies the journal and writes nothing. One that was trimmed
// has them from its first one on, which lies at or below the cut of the start.
func (l *diskLook) frames(ctx context.Context, stream record.OriginStream, limits segment.OriginLimits) (out [][]byte, cut string, err error) {
	src, err := segment.OpenRollingOriginSource(ctx, l.root, stream, limits)
	if err != nil {
		held, end, cutErr := segment.OpenCutOwn(ctx, l.root, stream, limits)
		if cutErr != nil || end == nil {
			return nil, "", fmt.Errorf("journal %s: %w", stream.Journal, errors.Join(err, cutErr))
		}
		src, cut = held, fmt.Sprintf("the last write of journal %s was cut off", stream.Journal)
	}
	cursor, err := src.Cursor(ctx, nil)
	if err != nil {
		return nil, cut, err
	}
	for next := uint64(0); ; next++ {
		raw, ref, err := cursor.Next(ctx)
		if errors.Is(err, io.EOF) {
			return out, cut, nil
		}
		if err == nil && next == 0 {
			if next = ref.Sequence; !startsBefore(l.start, stream, next) {
				err = fmt.Errorf("%w, journal %s below frame %d", errCutBelow, stream.Journal, next)
			}
		} else if err == nil && ref.Sequence != next {
			err = fmt.Errorf("journal %s: frame %d is not there: %w", stream.Journal, next, segment.ErrCorrupt)
		}
		if l.bytes += int64(len(raw)); err == nil && l.bytes > maxHistory {
			err = fmt.Errorf("more than %d bytes of history: %w", maxHistory, fsapi.Unsupported)
		}
		if err != nil {
			return out, cut, err
		}
		out = append(out, bytes.Clone(raw))
	}
}
