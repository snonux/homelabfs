package normalnode

// A node that starts behind a takeover (task ad5, T14 and T15; docs/spec/Takeover/21-a-node-that-comes-back.md): that of the lost A, or
// one of the pair whose named launch is over. It is admitted by the successor, which does not name its launch. It keeps copies, and has no
// right that the disk with its old data could be asked about: no client, no request. Only a node without a copy can have one
// (successor_fourth.go).

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/recovery/promise"
	"git.buetow.org/homelabfs/internal/recovery/survey"
	"git.buetow.org/homelabfs/internal/recovery/takeover"
)

// ErrKeepsCopies: this launch came behind a takeover, and only keeps copies under this authority.
var ErrKeepsCopies = fmt.Errorf("normalnode: this node was started again behind a takeover and only keeps copies: %w", fsapi.Unsupported)

// ErrServesByV1: the authority names this very launch. Only V1 gives it its roles, with the view that both nodes of the pair agreed on.
var ErrServesByV1 = errors.New("normalnode: the activated authority names this launch, and only the end of its takeover lets it serve")

// FollowSuccessor installs the successor that etcd activated, if it does not name this launch, and says whether an authority is
// installed. False without an error: etcd names the installed file, which is InstallAuthority's.
//
// A launch of the sequencer's node or the partner's that came behind the named one has no right either: whoever has one is held to the
// named launch, here and at each other node. It is about the successor from here on, so the next takeover can be commanded here and reads
// this disk (part 21, "The cold start"). What the authority began with is on this disk since before the commit.
//
// The old authority is over, and what this disk has of it that the takeover did not take has no effect, whatever it is: nobody
// was told of it (S4). So the data stays where it is, and nothing here reads it or gives it to anybody.
func (n *Node) FollowSuccessor(ctx context.Context, etcd ActivationReader) (bool, error) {
	t := n.takeover
	switch {
	case t == nil || n.repl == nil || n.promises == nil || n.grants == nil:
		return false, ErrNoTakeover
	case t.successors == nil:
		return false, t.noSuccessor
	}
	n.installMu.Lock()
	defer n.installMu.Unlock()
	if n.repl.Installed() {
		return true, nil
	}
	if err := n.barred(); err != nil {
		return false, err
	}
	c, err := t.successors.Choose(ctx, etcd)
	if err != nil || !c.Successor {
		return false, err
	}
	a, self := c.Authority, n.repl.local
	if self == a.Sequencer || self == a.OwnerPartner {
		return false, ErrServesByV1
	}
	// From here on this node is about the successor, also while something holds it: a takeover of the successor asks this disk and may be
	// commanded here, and a launch behind the promise of an attempt that ended is never installed under it.
	t.trying(a)
	n.repl.copies.Store(&c.Hash)
	err = n.follows(ctx, etcd, c)
	if err == nil {
		return true, nil
	}
	if ctx.Err() == nil {
		reason := heldReason(err)
		if e := n.knowClosure(a); e != nil && !errors.Is(e, participant.ErrAsked) && !errors.Is(e, participant.ErrOtherInstall) {
			err, reason = errors.Join(err, e), HeldOther
		}
		t.hold(reason, err, err)
	}
	return false, err
}

func (n *Node) follows(ctx context.Context, etcd ActivationReader, c AuthorityChoice) error {
	t, a := n.takeover, c.Authority
	n.takesKeepers(a)
	if n.keepsNone(a) { // before the join: a start that waits for it has not been the one that may serve
		if err := n.takesBase(ctx, a, c.Hash); err != nil {
			return err
		}
		if k := n.repl.roles.succeeds(c.Hash); k == nil || k.view == nil {
			return errNoBaseYet
		}
	}
	unjoined := n.join(ctx, a, c.Hash)     // as before any install: the next takeover may have to stop this very launch
	unbased := n.takesBase(ctx, a, c.Hash) // also if something holds this node, as it can take part in a takeover
	if on, _ := a.Runs(); on {
		unbased = nil // it keeps copies without, also with a store that is full or a damaged file, and TakeLateBase tries again and says why
	}
	if err := errors.Join(unjoined, unbased); err != nil {
		return err
	}
	if err := t.successors.keepsFollowed(ctx, etcd, c); err != nil {
		return err
	}
	// The floor of this node takes the epoch of the takeover, so from here on it closes the old authority too.
	for _, v := range a.Volumes {
		switch st, err := n.promises.TryStartup(ctx, promise.Lineage{Cluster: a.Cluster, Generation: a.RecoveryGeneration, Volume: v.Volume}, nil, n.grants); {
		case errors.Is(err, promise.ErrWriting):
			return fmt.Errorf("%w: %w", participant.ErrAsked, err)
		case err != nil:
			return fmt.Errorf("%w: volume %v: %w", ErrPromiseStartup, v.Volume, err)
		case st != promise.StartupReady:
			return fmt.Errorf("%w: volume %v: state %d", ErrPromiseStartup, v.Volume, st)
		}
	}
	serves, err := n.servesWithoutCopy(ctx, a, c.Hash)
	if err != nil {
		return err
	}
	// Before the promise is asked, as that can be one of a takeover in which the disk was lost: then this node is never installed here.
	if t.opens(a, c.Hash, n.repl.local.Node) {
		if err := n.opensOwn(ctx, a); err != nil {
			return fmt.Errorf("normalnode: the first frame on a new disk: %w", err)
		}
		t.opened = c.Hash
	}
	// The promise of a later attempt closed it. A try that cannot end well is none, as each one throws away the look at this disk that runs, and then a
	// takeover never gets one. One on a new disk has the promise alone, without the answer (disk-fill).
	if err := n.promises.Shut(a); err != nil {
		return err
	}
	if !serves {
		return n.repl.installOwn(ctx, a)
	}
	n.repl.copies.Store(nil)
	n.repl.selfChecked(c.Hash) // A hears of it, and takes requests of this launch and of no other one (claimLocked)
	if err := n.repl.installOwn(ctx, a); err != nil {
		n.repl.copies.Store(&c.Hash)
		return err
	}
	return n.servesInstalled(a, c.Hash)
}

// opens says whether this start has to give this node a frame of its own under a by itself. disk-fill brings all that the others have of it, and that
// can be nothing: of the partner of an authority that never served, whose launch wrote one before the commit, and of the third node if the disk was lost
// in a takeover before anybody had a copy. No round of the catch-up begins for either of the two (else Config.Opens does it).
func (t *takeoverStart) opens(a record.NormalAuthority, hash record.Hash, self record.UUID) bool {
	return !slices.Contains(survey.NoCopy(a), self) && t.opened != hash && (t.neverServed(a) || onlyCopiesUnder(a, self) && len(t.filled[hex.EncodeToString(hash[:])]) > 0)
}

// opensOwn writes that frame, if no launch on this disk has one: the next takeover wants to name one (C2), and the promise too. The join record of this
// launch is there. The frame says nothing, and gives no right.
func (n *Node) opensOwn(ctx context.Context, a record.NormalAuthority) error {
	if n.repl.roles == nil || n.journal == nil {
		return nil
	}
	roles, self := n.repl.roles.cfg, n.repl.local
	shared, ok := roles.Journals.(interface{ Shared() *SharedJournals })
	if !ok {
		return errors.New("the journals of this node are not shared with its catch-up")
	}
	if had, err := n.hasOwnFrame(ctx, a, shared.Shared().limits); err != nil || had {
		return err
	}
	if c := n.catchUp.Load(); c != nil {
		defer c.begins()() // no look at this disk goes on beside it
	}
	return shared.Shared().begin(ctx, originStream(a, self.Node, roles.Journal), self)
}

// hasOwnFrame says whether any launch of this node left a frame in a journal of its own under a.
func (n *Node) hasOwnFrame(ctx context.Context, a record.NormalAuthority, limits segment.OriginLimits) (bool, error) {
	had, err := EarlierStreams(ctx, n.journal, a, n.repl.local.Node, n.repl.roles.cfg.Journal)
	if err != nil {
		return false, err
	}
	for _, s := range had {
		if src, _, err := (&segment.OriginLooks{}).Look(ctx, n.journal, s, limits); err != nil || src != nil && src.Next() > 1 {
			return err == nil, err
		}
	}
	return false, nil
}

// takesBase takes what the authority hash began with, if its file is there and this node does not have it yet. Without it the node
// keeps copies too, but can be of no pair (ErrNoBase).
func (n *Node) takesBase(ctx context.Context, a record.NormalAuthority, hash record.Hash) error {
	roles := n.repl.roles
	if roles == nil {
		return nil
	}
	if k := roles.succeeds(hash); k != nil && (k.runs == nil || k.runs.start != nil) { // else the start that its evidence names can still be missing
		return nil
	}
	if on, _ := a.Runs(); on {
		return n.takesRuns(ctx, hash)
	}
	base, err := n.takeover.successors.base(hash)
	if err == nil && base != nil {
		roles.inherited.Store(&succession{hash: hash, view: base, limits: settingsOf(roles.cfg).limits, gone: keepersBeside(a, n.repl.local.Node)})
	}
	return err
}

// TakeLateBase is for a node that follows a successor whose base came later than its authority, and with transactions for every node that
// has not kept yet what its authority began from.
func (n *Node) TakeLateBase() error {
	if n.takeover == nil || n.takeover.successors == nil {
		return nil
	}
	n.installMu.Lock() // before the look, as this node can enter the authority after this one meanwhile
	defer n.installMu.Unlock()
	hash, ok := n.repl.installedHash()
	a, installed, _, still := n.repl.installedAt()
	if on, _ := a.Runs(); ok && still && installed == hash && on && !takeover.First(a) && n.repl.roles != nil {
		return n.takeover.late.takes(hash, time.Now(), func() error { return n.takesRuns(context.Background(), hash) })
	}
	if !ok || !n.repl.onlyCopies(hash) {
		return nil
	}
	return n.takesBase(context.Background(), a, hash)
}

// HasStoredSuccessor says whether a successor lies beside the authority file, by its name only.
func (n *Node) HasStoredSuccessor() (bool, error) { return HasSuccessorFiles(n.authorityFile) }

// onlyCopies says whether this node only keeps copies under the authority hash.
func (r *Replication) onlyCopies(hash record.Hash) bool {
	h := r.copies.Load()
	return h != nil && *h == hash
}

// keepsFollowed keeps the activation of c, as B and C do before they serve it: an etcd that was set back must not lead this node to the
// old authority again, and a takeover of c wants to find it here.
func (s *SuccessorFiles) keepsFollowed(ctx context.Context, etcd ActivationReader, c AuthorityChoice) error {
	got, err := etcd.GetActivation(ctx, c.Authority.Volumes[0].Volume)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrActivationUnread, err)
	}
	now := got.Activation
	x := record.SeenActivation{Attempt: now.Attempt, Revision: uint64(got.Revision), Sequencer: record.Launch(now.Sequencer), Partner: record.Launch(now.Partner), Lineage: make([]record.Hash, 1)}
	if len(now.Lineage) == 0 {
		return fmt.Errorf("%w: authority %s has no predecessor there", ErrActivationUnread, now.Authority)
	}
	for text, into := range map[string]*record.Hash{now.Authority: &x.Authority, now.Manifest: &x.Manifest, now.Lineage[0]: &x.Lineage[0]} {
		if n, err := hex.Decode(into[:], []byte(text)); err != nil || n != len(into) {
			return fmt.Errorf("%w: no hash: %q", ErrActivationUnread, text)
		}
	}
	if x.Authority != c.Hash {
		return fmt.Errorf("%w: it has authority %s now", ErrActivationUnread, now.Authority)
	}
	_, err = s.KeepActivation(x)
	return err
}
