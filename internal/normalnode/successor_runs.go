package normalnode

// What the roles begin with under the successor of a takeover with transactions (r15, 7d;
// docs/spec/Transactions/16-the-takeover-of-a-daemon.md). It is the history that both nodes chose at L1 (takeover_choice_runs.go), made once
// more of this disk. What it rests on is durable beside the seals of the attempt since M2. From the activation on, when the attempt is
// sure to have its successor, it goes into the store of takeovers too, where a later takeover and the starts look for it.

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"sync/atomic"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/storage"
)

// inheritedRuns is the part of a succession with transactions. A node that was started again behind the takeover has no start: it has
// no role under this authority, and only knows that what it began with is here.
type inheritedRuns struct {
	start *runStart
	begun bool // an authority before had a slot, as nextview.View.Began
	used  atomic.Bool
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
	case k.view != nil:
		image := k.view.Inherited().Files.Image
		return &image
	case k.runs == nil || k.runs.start == nil || len(k.runs.start.history.Images()) == 0:
		return nil
	}
	return &k.runs.start.history.Images()[0].Image
}

func begunBefore(t origintxn.Takeover) bool {
	if len(t.Predecessors) > 1 || t.Start != (record.Hash{}) {
		return true
	}
	slotted := func(frames [][]byte) bool {
		return slices.ContainsFunc(frames, func(raw []byte) bool {
			highest := map[record.Hash]uint64{}
			return raise(highest, raw) == nil && len(highest) > 0
		})
	}
	return slices.ContainsFunc(t.Journals, func(j origintxn.Journal) bool { return slotted(j.Frames) }) ||
		slices.ContainsFunc(t.Equivalents, func(e origintxn.Equivalent) bool { return slotted(e.Frames) }) // the copies of the lost node's journal are here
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
	case n.repl.snapshot != nil:
		return fmt.Errorf("%w: transactions beside the snapshot barrier", ErrServeNotBuilt)
	case n.client.reserved():
		return fmt.Errorf("%w: a mount that outlives the takeover asks what became of its calls, and with transactions nobody tells it", ErrServeNotBuilt)
	}
	if err := roles.secondErr(); err != nil {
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
		if _, ok, err = n.brought(ctx, hash); err == nil && !ok {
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
	t, ok, err := kept.Load(ctx, hash)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errStoreUnread, err)
	}
	if !ok {
		switch t, ok, err = n.besideSeals(ctx, hash); {
		case errors.Is(err, errEvidenceDamaged): // a base that a person brought is as good, and L1 of the next takeover compares it
			damaged := err
			if t, ok, err = n.brought(ctx, hash); err != nil || !ok {
				err = errors.Join(damaged, err)
			}
		case err != nil:
			return nil, err
		case ok:
			err = kept.Keep(ctx, t)
		default:
			t, ok, err = n.brought(ctx, hash)
		}
		if err != nil {
			return nil, fmt.Errorf("normalnode: keep what authority %x began from: %w", hash[:6], err)
		}
		if !ok {
			return nil, nil
		}
	}
	if roles.succeeds(hash) == nil {
		roles.inherited.Store(&succession{hash: hash, runs: &inheritedRuns{begun: begunBefore(t)}, limits: settingsOf(roles.cfg).limits})
	}
	return &namedStart{hash, t.Start}, nil
}

// hasBaseOf is whether the next takeover finds here what the authority a began with.
func (s *roleState) hasBaseOf(a record.NormalAuthority, hash record.Hash) bool {
	if on, _ := a.Runs(); on {
		k := s.keptRunsOf()
		return k != nil && *k == hash
	}
	return s.succeeds(hash) != nil
}

func (s *roleState) keptRunsOf() *record.Hash {
	if s == nil {
		return nil
	}
	return s.keptRuns.Load()
}

// besideSeals finds the evidence of the attempt that brought the authority hash, which the kept activation names.
func (n *Node) besideSeals(ctx context.Context, hash record.Hash) (t origintxn.Takeover, ok bool, err error) {
	if n.takeover.successors == nil {
		return t, false, nil
	}
	x, ok, err := n.takeover.successors.KeptActivation()
	if err != nil || !ok || x.Authority != hash {
		return t, false, err
	}
	t, _, err = reportSeals{n.takeover.root, x.Attempt}.readEvidence(ctx)
	if errors.Is(err, fs.ErrNotExist) {
		return t, false, nil
	}
	if err != nil {
		return t, false, err
	}
	of, err := record.NormalAuthorityHash(t.Successor)
	if err == nil && of != hash {
		err = fmt.Errorf("normalnode: what lies beside the seals of attempt %s is of authority %x: %w", x.Attempt, of[:6], fsapi.Stale)
	}
	return t, err == nil, err
}

var errEvidenceDamaged = fmt.Errorf("%w: the evidence of a successor beside it", errSealDamaged)
