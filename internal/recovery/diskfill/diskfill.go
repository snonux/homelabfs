// Package diskfill brings an older disk of a stopped node to where the node was: a snapshot, a clone or a copy that lies in the place of its last
// disk. It takes the frames that are missing from pictures of the disks of A and B, and of another disk of the node itself.
// See docs/design/Fill-an-older-disk.md, "The rule", for why nothing is missing then that a client was told of.
package diskfill

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"

	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/vfs"
)

const journalName = "normal-journal"

var (
	// ErrRefused: with these disks it cannot be shown that nothing is missing. Nothing was written.
	ErrRefused = errors.New("the disk is not filled")
	// ErrMissing is an ErrRefused: something names a frame that none of the disks has.
	ErrMissing = fmt.Errorf("%w: a frame is on none of these disks", ErrRefused)
)

func refused(format string, args ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{ErrRefused}, args...)...)
}

// Input names the disks. Each is a control directory with the journals in normal-journal.
type Input struct {
	Control       string // of the node that is stopped; the disk that is filled
	Authority     string // its authority file, in Control
	Node, Cluster record.UUID
	A, B          string   // pictures of the disks of A and B from after the stop of Node
	Own           []string // other disks of Node itself
	Limits        segment.OriginLimits
}

// disk is one control directory. The first one is that of the node, and only its journals and records are ever written.
type disk struct {
	name, dir string
	node      record.UUID
	control   *vfs.OS
	journal   *vfs.OS
}

func (d disk) close() (err error) {
	if d.journal != nil {
		err = d.journal.Close()
	}
	if d.control != nil {
		err = errors.Join(err, d.control.Close())
	}
	return err
}

// Held is the disk of a stopped node with those that fill it. No daemon starts on it before Close.
type Held struct {
	in        Input
	authority record.NormalAuthority
	hash      record.Hash
	stopped   []*cluster.Stopped // of Node, and of its other disks
	lock      io.Closer
	disks     []disk // the first is Input.Control

	step func(string) error // of a test: it runs behind each write
}

// Hold opens the disks and changes nothing.
func Hold(ctx context.Context, in Input) (_ *Held, retErr error) {
	h := &Held{in: in, step: func(string) error { return nil }}
	defer func() {
		if retErr != nil {
			retErr = errors.Join(retErr, h.Close())
		}
	}()
	if filepath.Dir(in.Authority) != in.Control {
		return nil, refused("the authority file %s is not in the control directory, so it is not known where the other disks have theirs", in.Authority)
	}
	var err error
	if h.authority, h.hash, err = authorityOf(in.Authority); err != nil {
		return nil, err
	}
	a := h.authority
	if a.Cluster != in.Cluster || !slices.Contains(a.Admitted, in.Node) {
		return nil, refused("the authority %s is not of this node's cluster, or does not admit it", in.Authority)
	}
	if in.Node == a.Sequencer.Node || in.Node == a.OwnerPartner.Node {
		return nil, refused("this node is A or B of the volume. Only the disk of a third node can be filled: what it lacks was certified by A, and A's own journal says so")
	}
	// A lock on each disk of this node keeps the daemon away, wherever it was started.
	if err := h.hold(ctx, "this disk", in.Control, in.Node); err != nil {
		return nil, err
	}
	for _, s := range []disk{{name: "the disk of A", dir: in.A, node: a.Sequencer.Node}, {name: "the disk of B", dir: in.B, node: a.OwnerPartner.Node}} {
		if err := cluster.CheckPicture(s.dir, s.node); err != nil {
			return nil, refused("%s: %w", s.name, err)
		}
		if err := h.open(ctx, s.name, s.dir, s.node); err != nil {
			return nil, err
		}
	}
	for i, dir := range in.Own {
		if err := h.hold(ctx, fmt.Sprintf("disk %d of --own", i+1), dir, in.Node); err != nil {
			return nil, err
		}
	}
	return h, h.differ()
}

func authorityOf(name string) (a record.NormalAuthority, hash record.Hash, err error) {
	a, ok, err := normalnode.LoadAuthorityFile(name)
	if err == nil && !ok {
		err = refused("%s is not there", name)
	}
	if err == nil {
		hash, err = record.NormalAuthorityHash(a)
	}
	return a, hash, err
}

func (h *Held) hold(ctx context.Context, name, dir string, node record.UUID) error {
	s, err := cluster.HoldStopped(dir, node)
	if err != nil {
		return refused("%s: %w", name, err)
	}
	h.stopped = append(h.stopped, s)
	if m, _ := s.Mark(); m != nil {
		return refused("%s: %w", name, cluster.ErrShut)
	}
	return h.open(ctx, name, dir, node)
}

func (h *Held) open(ctx context.Context, name, dir string, node record.UUID) (err error) {
	h.disks = append(h.disks, disk{name: name, dir: dir, node: node})
	d := &h.disks[len(h.disks)-1]
	if len(h.disks) > 1 {
		if _, hash, err := authorityOf(filepath.Join(dir, filepath.Base(h.in.Authority))); err != nil {
			return refused("%s: %w", name, err)
		} else if hash != h.hash {
			return refused("%s has another authority. If a takeover came since, this node gets the new one by takeover-base; its journals of the old one are over", name)
		}
		if _, err := os.Lstat(filepath.Join(dir, cluster.FillBegunName)); err == nil {
			return refused("%s: %w", name, cluster.ErrFilling)
		}
	}
	if d.control, err = vfs.NewOS(ctx, dir); err != nil {
		return err
	}
	at := filepath.Join(dir, journalName)
	if d.journal, err = vfs.NewOS(ctx, at); err != nil {
		return refused("%s: %w", name, err)
	}
	if names, err := os.ReadDir(at); err != nil {
		return refused("%s: %w", name, err)
	} else if len(names) == 0 {
		return refused("%s: %s is empty. Is its dataset mounted, and does the picture have it?", name, at)
	}
	if len(h.disks) == 1 {
		if h.lock, err = d.control.LockDir(ctx, journalName); err != nil {
			return refused("replication runs on this node, or a command that repairs its journals: %w", err)
		}
	}
	return nil
}

// differ wants each disk to be another one, both its directories.
func (h *Held) differ() error {
	for i, d := range h.disks {
		for _, e := range h.disks[:i] {
			for _, below := range []string{"", journalName} {
				x, err := os.Stat(filepath.Join(d.dir, below))
				y, err2 := os.Stat(filepath.Join(e.dir, below))
				if err := errors.Join(err, err2); err != nil {
					return err
				}
				if os.SameFile(x, y) {
					return refused("%s and %s are the same directory", d.name, e.name)
				}
			}
		}
	}
	return nil
}

// Close releases the disks.
func (h *Held) Close() (err error) {
	if h.lock != nil {
		err = h.lock.Close()
	}
	for _, d := range h.disks {
		err = errors.Join(err, d.close())
	}
	for _, s := range h.stopped {
		err = errors.Join(err, s.Close())
	}
	return err
}
