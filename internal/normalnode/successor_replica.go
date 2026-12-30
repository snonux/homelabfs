package normalnode

// The node of a lost A behind a takeover (task ad5, T14; docs/spec/Takeover/21-a-node-that-comes-back.md). It is
// admitted by the successor and neither its sequencer nor its partner. It keeps copies again, and has no right that the disk
// with its old data could be asked about: no client, no request.

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/recovery/promise"
)

// ErrKeepsCopies: this node came back behind a takeover, and only keeps copies under this authority.
var ErrKeepsCopies = fmt.Errorf("normalnode: this node came back behind a takeover and only keeps copies: %w", fsapi.Unsupported)

// FollowSuccessor installs the successor that etcd activated, if this node is neither its sequencer nor its partner, and says
// whether an authority is installed. False without an error: etcd names the installed file, which is InstallAuthority's.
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
	a, self := c.Authority, n.repl.local.Node
	if self == a.Sequencer.Node || self == a.OwnerPartner.Node {
		return false, ErrSuccessorLaunch
	}
	if err := n.join(ctx, a, c.Hash); err != nil { // as before any install: the next takeover may have to stop this very launch
		return false, err
	}
	if err := t.successors.keepsFollowed(ctx, etcd, c); err != nil {
		return false, err
	}
	// The floor of this node takes the epoch of the takeover, so from here on it closes the old authority too.
	for _, v := range a.Volumes {
		switch st, err := n.promises.TryStartup(ctx, promise.Lineage{Cluster: a.Cluster, Generation: a.RecoveryGeneration, Volume: v.Volume}, nil, n.grants); {
		case errors.Is(err, promise.ErrWriting):
			return false, fmt.Errorf("%w: %w", participant.ErrAsked, err)
		case err != nil:
			return false, fmt.Errorf("%w: volume %v: %w", ErrPromiseStartup, v.Volume, err)
		case st != promise.StartupReady:
			return false, fmt.Errorf("%w: volume %v: state %d", ErrPromiseStartup, v.Volume, st)
		}
	}
	base, err := t.successors.base(c.Hash)
	if err != nil {
		return false, err
	}
	roles := n.repl.roles
	if base != nil && roles != nil { // else it keeps copies too, but can be of no pair (ErrNoBase)
		roles.inherited.Store(&succession{hash: c.Hash, view: base, limits: settingsOf(roles.cfg).limits})
	}
	n.repl.copies.Store(&c.Hash)
	if err := n.repl.installOwn(ctx, a); err != nil {
		n.repl.copies.Store(nil)
		if roles != nil {
			roles.inherited.Store(nil)
		}
		return false, err
	}
	return true, nil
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
