package normalnode

// What the roles begin with under the successor of a takeover with transactions (r15, 7d;
// docs/spec/Transactions/16-the-takeover-of-a-daemon.md). It is the history that both nodes chose at L1 (takeover_choice_runs.go), made once
// more of this disk. What it rests on is durable beside the seals of the attempt since M2. From the activation on, when the attempt is
// sure to have its successor, it goes into the store of takeovers too, where a later takeover and the starts look for it.

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"slices"
	"sync/atomic"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/origintxn/keepstore"
	"git.buetow.org/homelabfs/internal/recovery/nextview"
	"git.buetow.org/homelabfs/internal/storage"
	"git.buetow.org/homelabfs/internal/vfs"
)

// inheritedRuns is the part of a succession with transactions. A node that was started again behind the takeover has no start: it has
// no role under this authority, and only knows that what it began with is here.
type inheritedRuns struct {
	start *runStart
	begun bool // an authority before had a slot, as nextview.View.Began
	used  atomic.Bool
}

// answer is EarlierAnswer for an ordinary write, from the history. A transaction has its answer from its session. The history begins at the start
// that both nodes agreed on, so false also stands for a write below it: that one had its result on the disk of its origin (doubt.itself).
func (i *inheritedRuns) answer(operation record.UUID) (a nextview.Answer, ok bool, err error) {
	if i == nil || i.start == nil || i.start.history == nil {
		return a, false, fmt.Errorf("%w: this launch did not begin the authority", ErrNotReady)
	}
	for _, all := range [][]origintxn.OwnWrite{i.start.history.OwnWrites(), i.start.history.OthersWrites()} {
		if at := slices.IndexFunc(all, func(w origintxn.OwnWrite) bool { return w.Operation == operation }); at >= 0 {
			w := all[at]
			return nextview.Answer{Slot: w.Serial, Operation: operation, Grant: w.Grant, Origin: w.Origin, NoEffect: !w.Commit, Value: w.Value}, true, nil
		}
	}
	return a, false, nil
}

// first is the start for one install. Behind that the roles write what it does not have, and a second one would begin without it.
func (k *succession) first() *runStart {
	if k == nil || k.runs == nil || k.runs.used.Load() {
		return nil
	}
	return k.runs.start
}

// uses notes that roles begin from start.
func (k *succession) uses(start *runStart) {
	if start != nil && k != nil && k.runs != nil && k.runs.start == start {
		k.runs.used.Store(true)
	}
}

// lateRuns is the last try of takesRuns by the clock of the daemon. One that failed can have read all of the evidence, so the next one waits.
type lateRuns struct {
	hash record.Hash
	next time.Time
	err  error
}

const lateRunsPause = time.Minute

func (l *lateRuns) takes(hash record.Hash, now time.Time, try func() error) error {
	if l.err != nil && l.hash == hash && now.Before(l.next) {
		return l.err
	}
	err := try()
	*l = lateRuns{hash: hash, next: now.Add(lateRunsPause), err: err}
	return err
}

func (k *succession) began() bool {
	switch {
	case k == nil:
		return false
	case k.runs != nil:
		return k.runs.begun
	}
	return k.view != nil && k.view.Began()
}

// image are the files of the one volume that the authority before left, nil if this node has none of it.
func (k *succession) image() *storage.Image {
	switch {
	case k == nil:
		return nil
	case k.base() != nil:
		image := k.base().Inherited().Files.Image
		return &image
	case k.runs == nil || k.runs.start == nil || len(k.runs.start.history.Images()) == 0:
		return nil
	}
	return &k.runs.start.history.Images()[0].Image
}

func begunBefore(t origintxn.Takeover) bool {
	any := slices.ContainsFunc[[][]byte]
	return begunBy(t, slices.ContainsFunc(t.Journals, func(j origintxn.Journal) bool { return any(j.Frames, slotted) }) ||
		slices.ContainsFunc(t.Equivalents, func(e origintxn.Equivalent) bool { return any(e.Frames, slotted) })) // the copies of the lost node's journal are here
}

func begunBy(t origintxn.Takeover, frames bool) bool {
	return frames || len(t.Predecessors) > 1 || t.Start != (record.Hash{})
}

func slotted(raw []byte) bool {
	highest := map[record.Hash]uint64{}
	return raise(highest, raw) == nil && len(highest) > 0
}

// keptEvidence is what the evidence for the authority hash names, and whether an authority before had a slot. The store of a daemon has not all of
// it in memory for that.
func keptEvidence(ctx context.Context, kept takeovers, hash record.Hash) (named namedStart, begun, ok bool, err error) {
	var t origintxn.Takeover
	if s, scans := kept.(interface {
		Scan(context.Context, record.Hash, func([]byte) error) (origintxn.Takeover, bool, error)
	}); scans {
		t, ok, err = s.Scan(ctx, hash, func(raw []byte) error { begun = begun || slotted(raw); return nil })
	} else if t, ok, err = kept.Load(ctx, hash); ok && err == nil {
		begun = begunBefore(t)
	}
	if err != nil {
		return named, false, false, fmt.Errorf("%w: %w", errStoreUnread, err)
	}
	return namedStart{hash, t.Start}, begunBy(t, begun), ok, nil
}

// lacksForRuns is lacksForServing under an authority with transactions, for what a person can know before anything is closed.
func (n *Node) lacksForRuns() error {
	roles := n.repl.roles
	runs := roles.cfg.runs
	switch {
	case runs.takeovers == nil:
		return fmt.Errorf("%w: transactions without the store of what a successor began from", ErrServeNotBuilt)
	case !runs.ownWrites || !runs.othersWrites:
		return fmt.Errorf("%w: transactions whose recovery does not read ordinary writes, and the successor begins with one", ErrServeNotBuilt)
	case n.repl.snapshot != nil && runs.starts == nil:
		return fmt.Errorf("%w: transactions beside the snapshot barrier without the starts that a set is cut at", ErrServeNotBuilt)
	}
	_, installed, _, _ := n.repl.installedAt()
	if err := roles.secondErrBehind(installed); err != nil {
		return fmt.Errorf("%w: %w", ErrServeNotBuilt, err)
	}
	return nil
}

// runsUnder is viewUnder with transactions.
func (r *nodeReport) runsUnder(ctx context.Context, b bothDisks, agreed record.Hash, next record.NormalAuthority, had record.Hash) (m madeChoice, err error) {
	r.memory().choice = nil // as large as this one, and nobody asks for it behind M4 but by a repeat, which makes it again
	if m, err = r.makesWithRuns(ctx, b, record.ReportChoice{Survey: agreed, Successor: next}); err != nil {
		return m, err
	}
	if m.says.Recovery != had {
		return m, endsHere("recovery-differs", errors.New("this disk makes another recovery now than the one that it wrote"))
	}
	return m, r.holdsEvidence(ctx, m)
}

// evidenceThere is whether evidence is beside the seals, by its name.
func (r *nodeReport) evidenceThere(ctx context.Context) error {
	_, err := r.seals.root.Stat(ctx, r.seals.evidence())
	if errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("%w: %s", errUnprepared, r.seals.evidence())
	}
	return err
}

// takesRuns puts what the authority hash began with into the store of takeovers, if it is not there yet and this node has it beside the
// seals of the attempt, which only the two nodes of the pair ever have, or if a person brought it beside the authority file (successor_runs_base.go).
// Without it a node keeps copies all the same. If it names a start that this node does not have, because its store of starts alone is gone,
// the base of a person has it. Until then this node lacks what the authority began with.
func (n *Node) takesRuns(ctx context.Context, hash record.Hash) error {
	roles := n.repl.roles
	if roles.cfg.runs == nil || roles.cfg.runs.takeovers == nil {
		return nil
	}
	if k := roles.keptRuns.Load(); k != nil && *k == hash {
		return nil
	}
	named := roles.evidence.Load()
	if named == nil || named.authority != hash {
		var err error
		if named, err = n.takesEvidence(ctx, hash); err != nil || named == nil {
			return err
		}
		roles.evidence.Store(named)
	}
	has, err := roles.beginsAt(*named)
	if err == nil && !has {
		var ok bool
		if ok, err = n.brought(ctx, hash); err == nil && !ok {
			return nil // it is looked for again
		}
		if err == nil {
			has, err = roles.beginsAt(*named)
		}
		if err == nil && !has {
			err = fmt.Errorf("%w: it does not bring start %x, which the authority began from", ErrBaseFile, named.start[:4])
		}
	}
	if err != nil {
		return fmt.Errorf("normalnode: the start that authority %x began from: %w", hash[:6], err)
	}
	roles.keptRuns.Store(&hash)
	return nil
}

// namedStart is the start that the evidence of an authority names, zero for none.
type namedStart struct{ authority, start record.Hash }

// beginsAt is whether this node has the start that a recovery of the authority would begin at: a later one that is agreed is as good.
func (s *roleState) beginsAt(named namedStart) (bool, error) {
	if named.start == (record.Hash{}) {
		return true, nil
	}
	if _, ok, err := s.agreedOf(named.authority); ok || err != nil {
		return ok, err
	}
	c := s.cfg.runs.starts
	if c == nil {
		return false, nil
	}
	_, ok, err := c.store.Kept(named.start)
	return ok, err
}

// takesEvidence is takesRuns without the start, nil if this node has no evidence.
func (n *Node) takesEvidence(ctx context.Context, hash record.Hash) (*namedStart, error) {
	roles := n.repl.roles
	kept := roles.cfg.runs.takeovers
	named, begun, ok, err := keptEvidence(ctx, kept, hash)
	if err != nil {
		return nil, err
	}
	if !ok {
		switch ok, err = n.besideSeals(ctx, hash, kept); {
		case errors.Is(err, errEvidenceDamaged): // a base that a person brought is as good, and L1 of the next takeover compares it
			damaged := err
			if ok, err = n.brought(ctx, hash); err != nil || !ok {
				err = errors.Join(damaged, err)
			}
		case err == nil && !ok:
			ok, err = n.brought(ctx, hash)
		}
		if err != nil {
			return nil, fmt.Errorf("normalnode: keep what authority %x began from: %w", hash[:6], err)
		}
		if !ok {
			return nil, nil
		}
		if named, begun, ok, err = keptEvidence(ctx, kept, hash); err != nil || !ok {
			return nil, err
		}
	}
	if roles.succeeds(hash) == nil {
		roles.inherited.Store(&succession{hash: hash, runs: &inheritedRuns{begun: begun}, limits: settingsOf(roles.cfg).limits})
	}
	return &named, nil
}

// hasBaseOf is whether the next takeover finds here what the authority a began with.
func (s *roleState) hasBaseOf(a record.NormalAuthority, hash record.Hash) bool {
	if on, _ := a.Runs(); on && !beginsLineage(a) {
		k := s.keptRunsOf()
		return k != nil && *k == hash
	}
	return s.succeeds(hash) != nil // a later launch has it too, as no node installs the authority of a rollback without it
}

func (s *roleState) keptRunsOf() *record.Hash {
	if s == nil {
		return nil
	}
	return s.keptRuns.Load()
}

// besideSeals keeps the evidence of the attempt that brought the authority hash, which the kept activation names. ok is false if there is none.
func (n *Node) besideSeals(ctx context.Context, hash record.Hash, kept takeovers) (ok bool, err error) {
	if n.takeover.successors == nil {
		return false, nil
	}
	x, ok, err := n.takeover.successors.KeptActivation()
	if err != nil || !ok || x.Authority != hash {
		return false, err
	}
	err = reportSeals{n.takeover.root, x.Attempt}.handsEvidence(ctx, kept, hash)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

// handsEvidence brings what lies beside the seals into the store kept, a part at a time if that takes it so.
func (s reportSeals) handsEvidence(ctx context.Context, kept takeovers, hash record.Hash) (retErr error) {
	to, parts := kept.(interface {
		KeepFrom(ctx context.Context, r io.Reader, size int64, successor, digest record.Hash) error
	})
	if !parts {
		t, _, err := s.readEvidence(ctx)
		if err != nil {
			return err
		}
		if of, err := record.NormalAuthorityHash(t.Successor); err != nil || of != hash {
			return errors.Join(fmt.Errorf("normalnode: what lies beside the seals of attempt %s is of authority %x: %w", s.attempt, of[:6], fsapi.Stale), err)
		}
		return kept.Keep(ctx, t)
	}
	f, size, err := s.open(ctx, s.evidence(), maxEvidence+sha256.Size)
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, f.Close()) }()
	var digest record.Hash
	size -= sha256.Size
	if size <= 0 {
		return fmt.Errorf("%w: %s", errEvidenceDamaged, s.evidence())
	}
	if n, err := f.ReadAt(ctx, digest[:], size); n != len(digest) {
		return errors.Join(err, io.ErrUnexpectedEOF)
	}
	sum := sha256.New() // a node tries again and again, and need not write what is damaged
	if _, err := io.Copy(sum, vfs.NewFileReader(ctx, f, size)); err != nil {
		return err
	}
	if record.Hash(sum.Sum(nil)) != digest {
		return fmt.Errorf("%w: %s", errEvidenceDamaged, s.evidence())
	}
	err = to.KeepFrom(ctx, vfs.NewFileReader(ctx, f, size), size, hash, digest)
	if errors.Is(err, keepstore.ErrNotEvidence) {
		return fmt.Errorf("%w: %s: %w", errEvidenceDamaged, s.evidence(), err)
	}
	return err
}

var errEvidenceDamaged = fmt.Errorf("%w: the evidence of a successor beside it", errSealDamaged)
