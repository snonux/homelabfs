package normalnode

// An authority that begins with the files of a snapshot set (task or3; docs/design/Rollback-in-the-daemon.md, "The restored authority"). Beside
// its file each node has two more:
//
//	<authority file>.base-<SHA-256 of the authority, 64 hex digits>      the files, IDs and answers, as beside a successor
//	<authority file>.rollback-<SHA-256 of the authority, 64 hex digits>  what the rollback left out (rollback.Start)
//
// Without both of them, whole and of this very authority, nothing is installed: the volume would look empty.

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"slices"

	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/recovery/rollback"
	"git.buetow.org/homelabfs/internal/replication/receiver"
	"golang.org/x/sys/unix"
)

const (
	rollbackInfix = ".rollback-"
	maxStartBytes = 256 << 20
)

var (
	// ErrRestoredOff: the authority begins with the files of a rollback, and this node was not told that it may.
	ErrRestoredOff = errors.New("normalnode: this authority begins with a snapshot set, and this node takes none that does (all_origin_restored)")
	// ErrRestoredWaits: etcd does not name this authority (yet). The promise store was not touched.
	ErrRestoredWaits = errors.New("normalnode: the authority of a rollback waits until etcd names it")
)

// StartPath is the place of the record of the rollback that made the authority hash.
func (s *SuccessorFiles) StartPath(hash record.Hash) string {
	return s.name + rollbackInfix + hex.EncodeToString(hash[:])
}

// beginsRestored prepares the install of a, if it is the authority of a rollback; of any other one it says nothing. It comes before everything
// else that an install does: the floor of the promises must not see the grant of the old authority, which it would take for another lineage for
// as long as this launch lives.
func (n *Node) beginsRestored(ctx context.Context, a record.NormalAuthority) error {
	if !record.RestoredAuthority(a) {
		return nil
	}
	if n.restored == nil || n.takeover == nil || n.repl.roles == nil {
		return ErrRestoredOff
	}
	hash, err := record.NormalAuthorityHash(a)
	if err != nil {
		return err
	}
	if err := namedInEtcd(ctx, n.restored, a, hash); err != nil {
		return err
	}
	if n.repl.roles.succeeds(hash) != nil {
		return nil
	}
	if n.takeover.successors == nil {
		return n.takeover.noSuccessor
	}
	if err := n.onlyRestored(ctx, a); err != nil {
		return err
	}
	start, err := n.takeover.successors.start(hash)
	if err != nil {
		return err
	}
	base, err := n.takeover.successors.base(hash) // the last look, as this file can be large and the daemon asks at each tick
	if err != nil {
		return err
	}
	if base == nil {
		return fmt.Errorf("%w: %s is missing. It is the same file at each node: copy it from another one", ErrNoBase, n.takeover.successors.BasePath(hash))
	}
	if _, err := start.Verify(a, base); err != nil {
		return err
	}
	if err := n.join(ctx, a, hash); err != nil { // before the frames, as every frame of a launch is behind its record
		return err
	}
	if err := n.writesStart(ctx, a, start); err != nil {
		return fmt.Errorf("normalnode: the first frames under a rollback: %w", err)
	}
	k := &succession{hash: hash, view: base, limits: settingsOf(n.repl.roles.cfg).limits, restored: true}
	if on, _ := a.Runs(); on { // the two frames are this authority's own, so no look at the disk says any more that it begins here (roleState.begin)
		k.view, k.rolled, k.runs = nil, base, &inheritedRuns{begun: true, start: &runStart{hash: hash}}
	}
	for _, raw := range start.Predecessors {
		p, err := record.DecodeNormalAuthority(raw)
		if err != nil {
			return err
		}
		h, err := record.NormalAuthorityHash(p)
		if err != nil {
			return err
		}
		k.before = append(k.before, h)
	}
	n.repl.roles.inherited.Store(k)
	return nil
}

// onlyRestored refuses the authority of a rollback on a disk with a journal or a copy of another recovery generation. The other look for earlier data
// passes what an authority begins with, as a takeover read that disk before; here nobody did, and the new directories have to be empty.
func (n *Node) onlyRestored(ctx context.Context, a record.NormalAuthority) error {
	if n.journal == nil {
		return fmt.Errorf("%w: this node cannot look at its journals", ErrRestoredOff)
	}
	for _, tree := range streamTrees {
		for _, below := range []string{"", "torn-evidence", "divergent-evidence"} {
			dir := path.Join(tree, below, a.Cluster.String(), a.Volumes[0].Volume.String())
			entries, err := readEntries(ctx, n.journal, dir)
			if err != nil && !errors.Is(err, fs.ErrNotExist) {
				return fmt.Errorf("%w: %s cannot be read: %w", ErrEarlierData, dir, err)
			}
			for _, e := range entries {
				if e.Name != a.RecoveryGeneration.String() {
					return fmt.Errorf("%w: the authority begins with a snapshot set, and this disk has %s/%s, of another recovery generation. A rollback needs new, empty directories", ErrEarlierData, dir, e.Name)
				}
			}
		}
	}
	return nil
}

// heldRestored is beginsRestored, and tells the status of a node with takeovers why it installs nothing.
func (n *Node) heldRestored(ctx context.Context, a record.NormalAuthority) error {
	err := n.beginsRestored(ctx, a)
	if err != nil && ctx.Err() == nil {
		n.takeover.hold(HeldOther, err, err)
	}
	return err
}

func namedInEtcd(ctx context.Context, reader ActivationReader, a record.NormalAuthority, hash record.Hash) error {
	v := a.Volumes[0].Volume
	got, err := reader.GetActivation(ctx, v)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrRestoredWaits, err)
	}
	x := got.Activation
	if got.Revision <= 0 || !x.ValidFor(a.Cluster, v) || x.Authority != hex.EncodeToString(hash[:]) ||
		x.Sequencer != coord.Launch(a.Sequencer) || x.Partner != coord.Launch(a.OwnerPartner) {
		return fmt.Errorf("%w: it names %s", ErrRestoredWaits, x.Authority)
	}
	return nil
}

// start reads what the rollback of that authority left out, and makes the file durable: a person brought it, and without it this node never
// starts again under the authority.
func (s *SuccessorFiles) start(hash record.Hash) (x rollback.Start, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	name := s.StartPath(hash)
	fd, err := unix.Open(name, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return x, fmt.Errorf("normalnode: the record of the rollback, which is the same file at each node and can be copied from another one: %w", &fs.PathError{Op: "open", Path: name, Err: err})
	}
	f := os.NewFile(uintptr(fd), name)
	defer func() { _ = f.Close() }()
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		return x, err
	}
	if err := checkPrivateUpTo(st, maxStartBytes); err != nil {
		return x, fmt.Errorf("normalnode: the record of the rollback %s: %w", name, err)
	}
	raw := make([]byte, st.Size)
	if _, err := io.ReadFull(f, raw); err != nil {
		return x, fmt.Errorf("normalnode: the record of the rollback %s: %w", name, err)
	}
	if x, err = rollback.DecodeStart(raw); err != nil {
		return x, fmt.Errorf("%s: %w", name, err)
	}
	if err := s.synced(s.syncFile(f)); err != nil {
		return x, err
	}
	return x, s.syncNames(path.Dir(name))
}

// writesStart makes the two frames of the rollback the first two of A's own stream. An earlier try may have written them, or the first alone; any
// other frame there is refused. B and C open theirs, as before the commit of a takeover: without a frame of its own a node proves nothing when A
// dies before the first write. Before that they put the two frames of A into their copy of its journal. The volume has files from the start, and
// without a copy of that journal no takeover can begin if A is lost before the catch-up brought them. No look at the journals and copies of this
// node (takeover_unopened.go) goes on beside any of that: between the two it would find copies and no journal of its own.
func (n *Node) writesStart(ctx context.Context, a record.NormalAuthority, start rollback.Start) error {
	roles, self := n.repl.roles.cfg, n.repl.local
	shared, ok := roles.Journals.(interface{ Shared() *SharedJournals })
	if !ok {
		return errors.New("the journals of this node are not shared with its catch-up")
	}
	if c := n.catchUp.Load(); c != nil {
		defer c.begins()()
	}
	stream := originStream(a, self.Node, roles.Journal)
	switch {
	case self == a.Sequencer:
	case self == a.OwnerPartner:
		if err := receiver.BeginCopy(ctx, n.journal, shared.Shared().limits, start.Open, start.Loss); err != nil {
			return err
		}
		return shared.Shared().begin(ctx, stream, self)
	case self.Node == a.Sequencer.Node || self.Node == a.OwnerPartner.Node:
		return nil // a later launch, which waits for a takeover
	default: // C, which the authority names by its node alone. Only its first launch needs this
		had, err := segment.OriginStreams(ctx, n.journal, a.Cluster, stream.Volume, self.Node)
		if err != nil || slices.ContainsFunc(had, func(s record.OriginStream) bool { return s.Generation == stream.Generation && s.Epoch == stream.Epoch }) {
			return err
		}
		if err := receiver.BeginCopy(ctx, n.journal, shared.Shared().limits, start.Open, start.Loss); err != nil {
			return err
		}
		return shared.Shared().begin(ctx, stream, self)
	}
	frames := [][]byte{start.Open, start.Loss}
	for i, want := range frames {
		ref, err := record.NormalReference(want)
		if err != nil {
			return err
		}
		if ref.Stream != stream || ref.Sequence != uint64(i+1) {
			return fmt.Errorf("frame %d is of another journal than that of this launch", i+1)
		}
	}
	j, err := shared.Shared().Journal(ctx, stream)
	if err != nil {
		return err
	}
	return receiver.BeginsWith(ctx, j, frames...)
}
