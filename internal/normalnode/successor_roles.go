package normalnode

// What the roles of a node begin with under the successor of a takeover (V1, task ad5, T12; docs/spec/Takeover/19-the-successor.md,
// "What serves behind the activation"). Only a successorServer makes one.

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/checkpoint/baseline"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/recovery/nextview"
	"git.buetow.org/homelabfs/internal/storage"
)

// succession is what the authority before left to the authority hash. Nobody changes it. Nil is an authority that came of
// no takeover, and each method says what holds there. With transactions it has runs and no view: the roles then begin from the
// history, as behind every recovery (runStart), and what that rests on is in the store of takeovers.
type succession struct {
	hash   record.Hash
	view   *nextview.View
	runs   *inheritedRuns
	limits logicalview.Limits
	gone   []record.UUID // the nodes that S4 gave up, for good
	before []record.Hash // every authority that this one came of, as the kept activation of this node names them

	restored bool // it came of a rollback, and not of a takeover
	// rolled is what the authority of a rollback with transactions begins with. It has no view then: its roles begin from these files as those of
	// a first authority do from an empty volume (roleState.restoredFiles).
	rolled *nextview.View
}

// succeeds is what the authority hash begins with, or nil.
func (s *roleState) succeeds(hash record.Hash) *succession {
	if s == nil {
		return nil
	}
	if k := s.inherited.Load(); k != nil && k.hash == hash {
		return k
	}
	return nil
}

// follows says that the authority came of that one, by one takeover or by several.
func (k *succession) follows(of record.Hash) bool { return k != nil && slices.Contains(k.before, of) }

// replaces says that this authority begins at the files, or with transactions at the history, that a takeover made of the disk behind the
// end of the authority old. So a view of old in this process, whose sequencer stayed, is no proof of anything any more, and what a
// transaction had reserved in it is decided there.
func (k *succession) replaces(old record.Hash) bool {
	return k.follows(old) && old != k.hash && (k.view != nil || k.runs != nil && k.runs.start != nil)
}

// without says that nobody waits for a word of node.
func (k *succession) without(node record.UUID) bool { return k != nil && slices.Contains(k.gone, node) }

// gaveUp says whether the takeover that brought the installed authority gave node up. It may be back, but it only keeps
// copies, or has none and serves (claimLocked).
func (r *Replication) gaveUp(node record.UUID) bool {
	hash, ok := r.installedHash()
	return ok && r.roles.succeeds(hash).without(node)
}

// begins is roleState.baseline here: the files that the old authority left, in the epoch of a.
func (k *succession) begins(ctx context.Context, a record.NormalAuthority) (files storage.Snapshot, limits storage.Limits, hash record.Hash, err error) {
	limits = k.limits.WithDefaults().Storage
	if files, err = k.view.Inherited().Baseline(ctx, logicalview.Config{Authority: a, Limits: k.limits}); err == nil {
		hash, err = baselineHash(files, limits)
	}
	return files, limits, hash, err
}

// rootMode is the mode of the root in the files that the old authority left.
func (k *succession) rootMode() (uint16, error) {
	if files := k.image(); files != nil {
		for _, o := range files.Objects {
			if o.Attr.Object == files.Root {
				return o.Attr.Mode, nil
			}
		}
	}
	return 0, fmt.Errorf("normalnode: %w: the files of the old authority have no root", fsapi.Stale)
}

// opens opens A's view with c, whose baseline is what baseline or begins gave.
func (k *succession) opens(ctx context.Context, c logicalview.Config) (*logicalview.Store, error) {
	if k == nil || k.view == nil {
		return logicalview.New(ctx, c)
	}
	c.Baseline = nil
	digest := k.view.Digest()
	return k.view.Succeed(ctx, c, digest[:])
}

// base is what a rollback or a takeover of ordinary writes left, or nil.
func (k *succession) base() *nextview.View {
	switch {
	case k == nil:
		return nil
	case k.rolled != nil:
		return k.rolled
	}
	return k.view
}

// trust is inner, which also takes exactly what this node made of its own disk. The daemon's inner takes no recovered view.
func (k *succession) trust(inner logicalview.Verifier, files storage.Snapshot) logicalview.Verifier {
	if k == nil || k.view == nil {
		return inner
	}
	return inheritedTrust{inner, k, files}
}

type inheritedTrust struct {
	logicalview.Verifier
	k     *succession
	files storage.Snapshot
}

// Check is logicalview.Verifier.
func (t inheritedTrust) Check(ctx context.Context, c logicalview.Check) error {
	var files []storage.Snapshot
	switch c.Phase {
	case logicalview.Baseline:
		files = c.Baseline
	case logicalview.Recovery:
		if c.Recovery == nil || len(c.Recovery.Versions) != 1 {
			return fmt.Errorf("normalnode: %w: no view that a takeover leaves", fsapi.Stale)
		}
		files = c.Recovery.Versions[0].Images
	default:
		return t.Verifier.Check(ctx, c)
	}
	if err := t.same(c, files); err != nil {
		return err
	}
	return ctx.Err()
}

func (t inheritedTrust) same(c logicalview.Check, files []storage.Snapshot) error {
	hash, err := record.NormalAuthorityHash(c.Authority)
	if err != nil {
		return err
	}
	if hash != t.k.hash || len(files) != 1 || len(c.Domains) != 0 {
		return fmt.Errorf("normalnode: %w: another authority than the one that succeeds, or not its one volume", fsapi.Stale)
	}
	has, err := baseline.FilesHash(files[0])
	if err != nil {
		return err
	}
	want, err := baseline.FilesHash(t.files)
	if err == nil && has != want {
		err = fmt.Errorf("normalnode: %w: other files than the authority before left", fsapi.Stale)
	}
	if r := c.Recovery; err == nil && r != nil {
		_, ledger := t.k.view.Parts()
		digest := t.k.view.Digest()
		in := logicalview.Inherited{Identities: r.Identities, Used: r.Used, Allocations: r.Allocations}
		if in.LedgerHash() != ledger || string(c.Evidence.Proof) != string(digest[:]) {
			err = fmt.Errorf("normalnode: %w: other IDs or objects than the authority before gave out", fsapi.Stale)
		}
	}
	return err
}

// rootOf is the root of the one volume of a. It is made of the first authority, and each later one takes it over with the files.
func (s *roleState) rootOf(a record.NormalAuthority, hash record.Hash) fsapi.ObjectID {
	if image := s.succeeds(hash).image(); image != nil {
		return image.Root
	}
	return fsapi.ObjectID{Home: a.Volumes[0].Volume, Allocation: authorityID(hash, "ROOT")}
}

// EarlierAnswer is what the call with this ID was told, or would have been told, under the authority before the one that a takeover
// brought here. False: no slot of it ever had the ID, so nothing was done. It is not done again either way: A's ledger has the ID
// for good, and a request with it is Stale. That the caller means the same request, only the bytes of Answer.Grant show.
// Behind a rollback, and behind each takeover that follows it, an ID without an answer is an error: the snapshot set has the answers of one
// authority, and not of those before it.
func (n *Node) EarlierAnswer(ctx context.Context, operation record.UUID) (nextview.Answer, bool, error) {
	return n.repl.earlierAnswer(ctx, operation)
}

var errBeforeRollback = errors.New("normalnode: the snapshot set of the rollback has no answer for this ID; what became of it is not known here")

func (r *Replication) earlierAnswer(ctx context.Context, operation record.UUID) (nextview.Answer, bool, error) {
	of, hash, ok := r.installed()
	k := r.roles.succeeds(hash)
	if !ok || k == nil {
		return nextview.Answer{}, false, fmt.Errorf("%w: no authority that came of a takeover", ErrNotReady)
	}
	if k.view == nil {
		if k.rolled != nil {
			return nextview.Answer{}, false, errBeforeRollback
		}
		a, ok, err := k.runs.answer(operation)
		if err == nil && !ok && wentBack(of) {
			err = errBeforeRollback
		}
		return a, ok, err
	}
	a, ok, err := k.view.Answer(ctx, operation)
	if err == nil && !ok && (k.restored || k.view.RolledBack()) {
		err = errBeforeRollback
	}
	return a, ok, err
}
