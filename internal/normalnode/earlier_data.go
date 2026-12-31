package normalnode

// Never an empty volume over earlier data (task 9d5, slice 6a;
// docs/design/Core-client-io.md, "Restart and retirement"). A's view starts from
// the empty baseline under every new authority. Over a disk that holds what an
// earlier authority acknowledged, the volume would look empty and take new
// writes. So with the client path, or with the gated producer over the catch-up's
// copies, a node installs no authority while its journal
// root holds data of the volume that is not of that same authority, and A grants
// nothing before every node said that it looked (earlier_report.go).
//
// It only reads. It repairs, moves and deletes nothing, and no option skips it.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path"
	"slices"
	"strings"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/vfs"
)

// ErrEarlierData refuses an authority over a volume of which this node's disk
// already holds data, or something that it cannot read.
var ErrEarlierData = errors.New("normalnode: this authority is not installed over what the disk already holds")

// ErrPhaseSlots refuses a disk that holds a phase slot of a cross-volume transaction on a
// node that has no key for runs: it cannot read such a chain, and what it wrote behind it
// would build on images without the transaction's effect (Transactions part 6, item 3).
var ErrPhaseSlots = errors.New("normalnode: the disk holds phase slots of transactions, which this node cannot read without the key for runs")

// errNoPhaseLook refuses every authority on a node whose control directory says that its
// journals may hold phase slots, if it can neither read them nor look for them. It is
// ErrEarlierData, so it holds the node back and fails no start.
var errNoPhaseLook = fmt.Errorf("UNSUPPORTED(phase-slots): %w: cluster.json says that the journals of this node may hold phase slots of transactions, and this node has neither the key for runs nor a key with which it looks for them (all_origin_client_io, all_origin_snapshot_checkpoints). Nothing was written", ErrEarlierData)

// errSameAuthority ends a scan: the data is of the authority that is asked for.
var errSameAuthority = errors.New("the same authority")

// CheckEarlierData refuses a unless root, a node's journal root, holds no file of
// a's volumes, or holds a frame that names a itself. Such a frame is written only
// under an installed authority, so this node passed the check before and only
// restarted. The scan covers every tree, generation, configuration and epoch;
// empty directories, which each lifetime leaves behind, are no data. What cannot
// be read or decoded counts as data, never as nothing.
func CheckEarlierData(ctx context.Context, root segment.Backend, a record.NormalAuthority) error {
	_, err := checkEarlierData(ctx, root, a)
	return err
}

// checkEarlierData is CheckEarlierData. unread reports that a refusal rests on a
// read that failed, which a later look may not meet again.
func checkEarlierData(ctx context.Context, root segment.Backend, a record.NormalAuthority) (unread bool, err error) {
	unread, _, err = lookAtEarlierData(ctx, root, a, false)
	return unread, err
}

// lookAtEarlierData is checkEarlierData, and with whole the look of a node without the key
// for runs that must know of every phase slot: it does not end at the first frame of a
// itself but reads the whole disk, and refuses a's own chain too if it holds a phase slot.
// That costs a read of every frame, so it is not the default (wholePass spares the next look
// the same). What it cannot decode under a's own chain is no refusal, as it is none without
// whole: a power cut leaves such a frame, and the journal's readers decide on it. But a phase
// slot can have been in it, so the look passes and says so: gap (U1). What the disk fails to
// read is refused, for another look: it can still show a phase slot.
func lookAtEarlierData(ctx context.Context, root segment.Backend, a record.NormalAuthority, whole bool) (unread bool, gap, err error) {
	hash, err := record.NormalAuthorityHash(a)
	if err != nil {
		return false, nil, err
	}
	s := &earlierScan{root: root, authority: a, hash: hash, trees: map[string]int{}, whole: whole}
	switch err := s.directory(ctx, "."); {
	case errors.Is(err, errSameAuthority):
		return false, nil, nil
	case err != nil:
		return false, nil, err
	case s.same && s.phase != nil:
		return false, nil, s.phaseRefusal()
	case s.same && s.failed > 0:
		return true, nil, s.unreadRefusal()
	case s.same: // the whole look: a's own chain, and no phase slot in what it could read
		return false, s.gap(), nil
	case s.files == 0 && s.damage == nil:
		return false, nil, nil
	}
	return s.unread, nil, s.refusal()
}

// earlierScan is one read-only walk and what it found.
type earlierScan struct {
	root      segment.Backend
	authority record.NormalAuthority
	hash      record.Hash

	files  int
	bytes  int64
	first  string              // the first file, in the order of the walk
	trees  map[string]int      // files by top directory
	other  *record.OrderedSlot // the first slot of another authority
	whole  bool                // read on behind a frame of the same authority, for phase slots
	same   bool                // whole: a frame names the authority that is asked for
	phase  *record.OrderedSlot // the first phase slot
	phased string              // its file
	damage error               // the first thing that could not be read or decoded
	unread bool                // the disk failed a read, which can pass

	failed  int   // files and directories that the disk failed to read and that are not gone
	failure error // the first of them
	torn    int   // files that were read and do not decode
	tear    error // the first of them
}

// directory walks dir. Only an ended ctx and errSameAuthority stop the walk;
// everything else that fails is damage.
func (s *earlierScan) directory(ctx context.Context, dir string) error {
	entries, err := s.list(ctx, dir)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		s.unread = true
		s.damaged(dir, err)
		s.failing(dir, err)
	}
	for _, e := range entries {
		name := path.Join(dir, e.Name)
		if s.foreign(name) || name == birthTree && e.Info.Mode.IsDir() {
			continue
		}
		if e.Info.Mode.IsDir() {
			err = s.directory(ctx, name)
		} else {
			err = s.file(ctx, name, e.Info)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// errListing is an error in the middle of a listing: what is behind it is not known.
var errListing = errors.New("the listing of the directory did not end")

// list is readEntries, again if a name went away under the listing: the file system then ends
// the listing at that name, and what is behind it is not shown.
func (s *earlierScan) list(ctx context.Context, dir string) (entries []vfs.Entry, err error) {
	for range 5 {
		entries, err = readEntries(ctx, s.root, dir)
		if !errors.Is(err, errListing) || !errors.Is(err, os.ErrNotExist) {
			break
		}
	}
	return entries, err
}

// readEntries lists dir in the order of the names, so that every scan of the
// same disk reports the same.
func readEntries(ctx context.Context, root segment.Backend, dir string) (out []vfs.Entry, err error) {
	d, err := root.OpenDir(ctx, dir)
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, d.Close()) }()
	for {
		entries, err := d.ReadDir(ctx, 256)
		out = append(out, entries...)
		if errors.Is(err, io.EOF) || err == nil && len(entries) == 0 {
			slices.SortFunc(out, func(x, y vfs.Entry) int { return strings.Compare(x.Name, y.Name) })
			return out, nil
		}
		if err != nil {
			return out, fmt.Errorf("%w: %w", errListing, err)
		}
	}
}

// birthTree is the birth record of the journal root (daemoncli, birth.go; task cl5-traces).
// The start writes it before an authority is installed, and it holds data of none.
const birthTree = "birth-v1"

// streamTrees are the trees whose names go <tree>/<cluster>/<volume>/....
var streamTrees = []string{"origin-v3", "replica-v3", "replica-quarantine-v3", "replica-gated-v3", "replica-lost-v3"}

// foreign reports whether name is the directory of a volume that the authority
// does not name. A name that is no volume ID, and every tree that is not one of
// streamTrees, is not foreign: it counts.
func (s *earlierScan) foreign(name string) bool {
	parts := strings.Split(name, "/")
	at := 2
	if len(parts) > 1 && (parts[1] == "torn-evidence" || parts[1] == "divergent-evidence") {
		at = 3
	}
	if len(parts) != at+1 || !slices.Contains(streamTrees, parts[0]) {
		return false
	}
	id, err := fsapi.ParseUUID(parts[at])
	return err == nil && !slices.ContainsFunc(s.authority.Volumes, func(v record.NormalVolume) bool { return v.Volume == id })
}

// file counts one file. A frame's file is also read, for the authority it names.
func (s *earlierScan) file(ctx context.Context, name string, info vfs.Info) error {
	s.files++
	s.bytes += info.Size
	s.trees[strings.SplitN(name, "/", 2)[0]]++
	if s.first == "" {
		s.first = name
	}
	if base := path.Base(name); info.Mode.IsRegular() && (!strings.HasPrefix(base, "s") || !strings.HasSuffix(base, ".hfsn")) {
		return nil // no frame: a seal, an anchor or a leftover
	}
	slot, named, phase, readFailed, err := s.frame(ctx, name, info)
	if phase && s.phase == nil {
		s.phase, s.phased = &slot, name
	}
	switch {
	case ctx.Err() != nil:
		return ctx.Err()
	case err != nil:
		s.damaged(name, err)
		if !readFailed {
			s.tearing(name, err)
		} else {
			s.failing(name, err)
		}
	case named && slot.Authority == s.hash && !s.whole:
		return errSameAuthority
	case named && slot.Authority == s.hash:
		s.same = true
	case named && s.other == nil:
		s.other = &slot
	}
	return nil
}

// frame reads one frame and returns the slot it belongs to, if it names one, and whether
// that is a phase slot of a transaction. readFailed says that err is of the disk's read.
func (s *earlierScan) frame(ctx context.Context, name string, info vfs.Info) (slot record.OrderedSlot, named, phase, readFailed bool, err error) {
	if !info.Mode.IsRegular() || info.Size < 1 || info.Size > record.MaxFrame {
		return slot, false, false, false, fmt.Errorf("mode %v, %d bytes: %w", info.Mode, info.Size, segment.ErrCorrupt)
	}
	raw, err := s.read(ctx, name, info.Size)
	if err != nil {
		s.unread = true
		return slot, false, false, true, err
	}
	r, err := record.DecodeNormal(raw)
	if err != nil {
		return slot, false, false, false, err
	}
	if h, phase := phaseSlot(r.Payload); phase {
		return h, true, true, false, nil
	}
	slot, named, err = slotOf(r.Payload)
	return slot, named, false, false, err
}

// phaseSlot is the slot of a phase grant of the transaction engine, or of the fragment that
// carries one. slotOf knows ordinary writes alone and calls such a fragment one without a
// grant, so the look named a healthy journal of transactions damaged (O1 of the review of
// 4d-4d). The look only asks whose data it is, and the plan of a takeover how far the slots go (F1 of the review of 7b); whoever takes a frame for a write still asks
// slotOf, and is refused.
func phaseSlot(payload any) (record.OrderedSlot, bool) {
	if f, ok := payload.(record.OriginFragment); ok {
		r, err := record.DecodeNormal(f.GrantBytes)
		if err != nil {
			return record.OrderedSlot{}, false
		}
		payload = r.Payload
	}
	h, phase := record.PhaseGrant(payload)
	return h.Slot, phase
}

func (s *earlierScan) read(ctx context.Context, name string, size int64) ([]byte, error) {
	f, err := s.root.Open(ctx, name, os.O_RDONLY, 0)
	if err != nil {
		return nil, err
	}
	raw := make([]byte, size)
	n, err := f.ReadAt(ctx, raw, 0)
	if n == len(raw) && errors.Is(err, io.EOF) {
		err = nil
	}
	return raw, errors.Join(err, f.Close())
}

// slotOf returns the slot of a frame that belongs to one. Every write starts with
// a grant at A and its fragment at O, so no node holds a write without such a
// frame; the frames that name no slot only accompany them.
func slotOf(payload any) (slot record.OrderedSlot, named bool, err error) {
	switch p := payload.(type) {
	case record.NormalGrant:
		return p.Slot, true, nil
	case record.OriginFragment:
		r, err := record.DecodeNormal(p.GrantBytes)
		if err != nil {
			return slot, false, err
		}
		if g, ok := r.Payload.(record.NormalGrant); ok {
			return g.Slot, true, nil
		}
		return slot, false, fmt.Errorf("a fragment without a grant: %w", segment.ErrCorrupt)
	case record.OriginChoice:
		return p.Slot, true, nil
	case record.MemoryAcceptance:
		return p.Slot, true, nil
	case record.SlotSelection:
		return p.Slot, true, nil
	}
	return slot, false, nil
}

func (s *earlierScan) damaged(name string, err error) {
	if s.damage == nil {
		s.damage = fmt.Errorf("%s cannot be read: %w", name, err)
	}
}

// failing counts what the disk failed to read. A name that is gone since the listing is a
// trim's work and no failure; a listing that did not end is one, whatever ended it.
func (s *earlierScan) failing(name string, err error) {
	if errors.Is(err, os.ErrNotExist) && !errors.Is(err, errListing) {
		return
	}
	if s.failed++; s.failure == nil {
		s.failure = fmt.Errorf("%q: %w", name, err)
	}
}

// tearing counts what was read and does not decode.
func (s *earlierScan) tearing(name string, err error) {
	if s.torn++; s.tear == nil {
		s.tear = fmt.Errorf("%q: %w", name, err)
	}
}

// gap is what a whole look that passes could not know, or nil.
func (s *earlierScan) gap() error {
	if s.torn == 0 {
		return nil
	}
	return fmt.Errorf("the look for phase slots passed, but %d files do not decode, and it cannot say whether one of them was of a transaction; "+
		"a power cut while a file was written can leave this, so can a later fault of the disk. The first is %w", s.torn, s.tear)
}

// unreadRefusal refuses the chain of the very authority that is asked for while the disk
// fails a read: what it does not show can be a phase slot.
func (s *earlierScan) unreadRefusal() error {
	return fmt.Errorf("%w: the chain of this authority is on the disk, but %d files or directories cannot be read, "+
		"and one of them can hold a phase slot, which this node cannot take without the key for runs. Nothing was written. The first is %w",
		ErrEarlierData, s.failed, s.failure)
}

// refusal says what was found. The status is the one that Takeover (G-12) gives
// the closure: a changed A, or an A that nothing readable shows, waits for the
// sequencer transition, a changed B under the same A for the partner's.
func (s *earlierScan) refusal() error {
	status, owner := "WAITING(sequencer-transition)", "no readable frame names its authority, so it can also be of this same one"
	if s.other != nil {
		owner = fmt.Sprintf("it is of authority %x, not of %x", s.other.Authority[:6], s.hash[:6])
		if s.other.Sequencer == s.authority.Sequencer {
			status = "WAITING(partner-transition)"
		}
	}
	var volumes, trees []string
	for _, v := range s.authority.Volumes {
		volumes = append(volumes, v.Volume.String())
	}
	for _, tree := range slices.Sorted(maps.Keys(s.trees)) {
		trees = append(trees, fmt.Sprintf("%s %d", tree, s.trees[tree]))
	}
	found := fmt.Sprintf("%d files with %d bytes (%s), first %q; %s", s.files, s.bytes, strings.Join(trees, ", "), s.first, owner)
	after := "The data is still on the disk, but it is not served. A new authority for disposable data needs new, empty directories"
	switch {
	case s.files == 0:
		found, after = "a directory that cannot be read", "What cannot be read is not taken for empty"
	case s.other == nil && s.damage != nil && !s.unread:
		after += ". " + cutFirstFrame
	}
	err := fmt.Errorf("%s: %w: volume %s: found %s. Nothing was written. %s",
		status, ErrEarlierData, strings.Join(volumes, ", "), found, after)
	if s.phase != nil {
		err = fmt.Errorf("%w. And: %w", err, s.phaseFound())
	}
	if s.damage != nil {
		err = fmt.Errorf("%w. Damaged: %w", err, s.damage)
	}
	return err
}

// phaseFound names the first phase slot of the walk.
func (s *earlierScan) phaseFound() error {
	return fmt.Errorf("%w: %w: %q is of phase slot %d of authority %x", fsapi.Unsupported, ErrPhaseSlots, s.phased, s.phase.Serial, s.phase.Authority[:6])
}

// phaseRefusal refuses the chain of the very authority that is asked for, on a node
// without the key for runs. It is ErrEarlierData too, so the node keeps the finding as it
// keeps the others: the frames do not go away.
func (s *earlierScan) phaseRefusal() error {
	return fmt.Errorf("UNSUPPORTED(phase-slots): %w: %w. Nothing was written. "+
		"The chain of this authority holds cross-volume transactions. Start this node with the key for runs. "+
		"The key may go off only after a clean end: no open transaction, and a new authority whose base holds no phase slot",
		ErrEarlierData, s.phaseFound())
}

// cutFirstFrame is for damage beside which nothing shows an authority. The disk
// proves neither its cause nor that the write was not acknowledged: a copy in
// replica-v3, or a frame that went bad later, can be of an acknowledged one. So
// the node stays refused.
const cutFirstFrame = "A power cut while a file was written can leave this, also under the authority that is installed already; so can a later fault of the disk. " +
	"The disk does not show which, nor whether the write was acknowledged; also a copy in replica-v3 can be of an acknowledged write. " +
	"Only if you know that nobody ever wrote to this volume, start it again with new, empty directories on every node. " +
	"Otherwise keep this disk"

// takeJournal keeps the journal root for the check: for the node's own install, and for
// any other (Replication.installChanging). Only the client path has the check, and the
// gated producer over the catch-up's copies: its checkpoint of an empty view would
// certify a volume without the data that the disk holds.
func (n *Node) takeJournal(c ReplicationConfig) error {
	switch {
	case c.Client != nil:
		if c.Client.Journal == nil {
			return fmt.Errorf("the client path without the journal root to look for earlier data in")
		}
		n.journal = c.Client.Journal
	case c.Checkpoints != nil && c.Checkpoints.FromCatchUp:
		js, err := sharedJournals(c)
		if err != nil {
			return err
		}
		n.journal = js.backend
	default:
		return nil
	}
	n.repl.earlier = n.lookForEarlierData
	return nil
}

// sharedJournals are the journals that the gated producer over the catch-up's copies needs.
func sharedJournals(c ReplicationConfig) (*SharedJournals, error) {
	if c.Roles != nil {
		if js, ok := c.Roles.Journals.(*SharedJournals); ok && js != nil {
			return js, nil
		}
	}
	return nil, errors.New("normalnode: catch-up checkpoints need shared journals")
}

// refuseEarlierData runs the check before this node installs its authority file, if it has
// one (takeJournal), and keeps a pass for A (tellsChecked).
func (n *Node) refuseEarlierData(ctx context.Context, a record.NormalAuthority) error {
	if n.journal == nil {
		if n.phaseLook {
			return errNoPhaseLook
		}
		return nil
	}
	hash, err := record.NormalAuthorityHash(a)
	if err != nil {
		return err
	}
	if err := n.lookForEarlierData(ctx, a); err != nil {
		return err
	}
	n.repl.wrongKey.Store(nil)
	n.repl.selfChecked(hash)
	return nil
}

// lookForEarlierData is every look of a running node at its disk, whoever asks. A finding
// is kept for the authority: the data does not go away while the daemon has its journal
// root open, a disk of another authority is read whole, and an install is tried again and
// again. Only a read error is looked at again (earlierFinding.keep). A pass is not kept:
// the next authority that is installed may write.
func (n *Node) lookForEarlierData(ctx context.Context, a record.NormalAuthority) error {
	if n.repl != nil && n.repl.roles != nil && n.repl.roles.cfg.runs != nil { // a node may have no Replication
		return nil // each install looks itself, at more, and can go on from what it proves (Replication.beginRuns)
	}
	hash, err := record.NormalAuthorityHash(a)
	if err != nil {
		return err
	}
	if n.repl != nil && n.repl.onlyCopies(hash) {
		return nil // what it has is of the authority before, and this node shows and writes nothing (FollowSuccessor)
	}
	if n.repl != nil && n.repl.roles.succeeds(hash) != nil {
		return nil // the disk was read whole, and what it has is what this authority begins with (successorServer)
	}
	if err := n.earlierKept(hash); err != nil {
		return err
	}
	since, passed := n.wholePassed(hash)
	whole := n.phaseLook && !passed
	unread, gap, err := lookAtEarlierData(ctx, n.journal, a, whole) // without the lock: it can take long
	if err != nil && !errors.Is(err, ErrEarlierData) {
		return err // the scan did not end
	}
	if err != nil {
		if wrong, problem := n.heldCheckpoint(ctx, a); problem != nil {
			// A diagnostic must not change the cause or retry policy of
			// the original refusal, even if a concurrent read failed.
			err = fmt.Errorf("%w. Current checkpoint inspection failed for closure %s. %v", err, a.Closure, problem)
		} else if wrong != nil {
			n.repl.wrongKey.Store(wrong)
			err = fmt.Errorf("%w. And: %w", err, wrong.err)
		}
	}
	n.earlierMu.Lock()
	defer n.earlierMu.Unlock()
	if err != nil {
		n.earlier.keep(hash, err, unread)
		return n.earlier.err
	}
	if n.earlier.hash == hash {
		n.earlier = earlierFinding{}
	}
	if whole {
		n.whole = wholePass{hash: hash, since: since, gap: gap}
	}
	return nil
}

// wholePass is the last whole look that passed. It holds for its authority as long as no
// authority was installed since this process started and no install was tried since: only an
// installed authority lets this node write frames of a chain, and what one started, as a
// round of the catch-up, can write a last frame after it is gone. Until then a further look is the one
// without whole, which still asks whose data the disk holds, so a start reads the whole disk
// once and a node that something else holds back does not read it again at every try (K1).
type wholePass struct {
	hash  record.Hash
	since installMark
	gap   error // what that look could not know
}

// installMark names a time between two tries to install, before the first that installed.
type installMark struct {
	none       bool // no authority was installed yet
	generation uint64
}

func (r *Replication) installMark() installMark {
	r.mu.Lock()
	defer r.mu.Unlock()
	return installMark{none: !r.everInstalled, generation: r.generation}
}

// wholePassed returns the mark of now, for a look that begins, and whether the last whole
// look still answers for hash.
func (n *Node) wholePassed(hash record.Hash) (now installMark, passed bool) {
	if !n.phaseLook || n.repl == nil {
		return now, false
	}
	now = n.repl.installMark()
	n.earlierMu.Lock()
	defer n.earlierMu.Unlock()
	return now, now.none && n.whole.hash == hash && n.whole.since == now
}

// LookGap says what the last whole look for phase slots that passed could not know, or nil.
func (n *Node) LookGap() error {
	n.earlierMu.Lock()
	defer n.earlierMu.Unlock()
	return n.whole.gap
}

// earlierKept returns the finding that still answers for hash, or nil.
func (n *Node) earlierKept(hash record.Hash) error {
	n.earlierMu.Lock()
	defer n.earlierMu.Unlock()
	if n.earlier.due(hash) {
		return nil
	}
	return n.earlier.err
}

// How often and how soon a daemon looks again at a disk that it could not read:
// ten times within about half an hour.
const (
	earlierRereads  = 10
	earlierPause    = 5 * time.Second
	earlierPauseMax = 5 * time.Minute
)

// earlierFinding is the last refusal of lookForEarlierData, and when to look again.
type earlierFinding struct {
	hash  record.Hash
	err   error
	left  int // further looks; 0 keeps err until the restart
	next  time.Time
	pause time.Duration
}

// keep takes a refusal. One with something that could not be read is due for
// another look after a pause, which doubles, for at most earlierRereads times.
func (e *earlierFinding) keep(hash record.Hash, err error, unread bool) {
	if e.err == nil || e.hash != hash || !unread {
		*e = earlierFinding{hash: hash, left: earlierRereads + 1, pause: earlierPause}
	}
	e.err = err
	if !unread {
		e.left = 0
		return
	}
	e.left--
	e.next = time.Now().Add(e.pause)
	e.pause = min(2*e.pause, earlierPauseMax)
	if e.err = fmt.Errorf("%w. A read error can pass: the daemon looks again, up to %d more times", err, e.left); e.left == 0 {
		e.err = fmt.Errorf("%w. The daemon looked %d times and looks again only after a restart", err, earlierRereads+1)
	}
}

// due reports whether e does not answer for hash (any more).
func (e *earlierFinding) due(hash record.Hash) bool {
	return e.err == nil || e.hash != hash || e.left > 0 && !time.Now().Before(e.next)
}
