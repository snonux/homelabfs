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
	"strings"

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
	// Starts is the one that Node ran on last, if its journals are damaged. Only its starts, and what it promised or answered, are read.
	Starts string
	// NewDisk: the disk of Node is gone, and Control is a new one, with its node.json and an empty normal-journal. It gets the files of the
	// authority from the disk of A too.
	NewDisk bool
	Named   []string // what the configuration names; such a file or directory may be in Control before the node ever ran there
	Limits  segment.OriginLimits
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
	successor bool               // of a takeover
	unserved  bool               // the node is the partner of an authority that has to prove that it never served (never.go)
	stopped   []*cluster.Stopped // of Node, and of its other disks
	lock      io.Closer
	disks     []disk           // the first is Input.Control
	last      *disk            // Input.Starts, without its journals
	floors    map[floor]uint64 // see earlier
	marked    []record.UUID    // the same
	placed    []record.UUID    // starts that the fill that did not end wanted to give a place in the chain
	brings    []string         // the files that a new disk gets from A's, by their paths there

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
	// A lock on each disk of this node keeps the daemon away, wherever it was started.
	own := append([]string{in.Control}, in.Own...)
	for i, dir := range own {
		if err := h.hold(ownName(i), dir); err != nil {
			return nil, err
		}
	}
	if in.NewDisk {
		if err := h.isNew(); err != nil {
			return nil, err
		}
	}
	if err := h.agree(ctx); err != nil {
		return nil, err
	}
	a := h.authority
	if a.Cluster != in.Cluster || !slices.Contains(a.Admitted, in.Node) {
		return nil, refused("the authority %x is not of this node's cluster, or does not admit it", h.hash)
	}
	if len(a.Admitted) != 3 {
		return nil, refused("the authority %x admits %d nodes: one of them keeps no copy, and no fill knows its writes yet (docs/design/Fourth-node.md). If this is A or B, a takeover without this node makes it the third one, and then it needs no fill", h.hash, len(a.Admitted))
	}
	third := a.OwnerPartner.Node
	if h.unserved = in.NewDisk && h.successor && in.Node == a.OwnerPartner.Node; h.unserved {
		third = thirdOf(a)
	}
	if !h.unserved && (in.Node == a.Sequencer.Node || in.Node == a.OwnerPartner.Node) {
		return nil, refused("this node is A or B of the volume now: the sequencer is node %s and its partner node %s. Only the disk of the third node can be filled: "+
			"what that lacks was certified by A, and A's own journal says so. A takeover without this node makes it the third one, and then it needs no fill. "+
			"Read the steps in docs/design/Fill-an-older-disk.md before that takeover: a disk from before the last one needs the files of takeover-base and a start with them first. Do not restart A meanwhile", a.Sequencer.Node, a.OwnerPartner.Node)
	}
	if err := h.open(ctx, ownName(0), in.Control, in.Node); err != nil {
		return nil, err
	}
	for _, s := range []disk{{name: nameA, dir: in.A, node: a.Sequencer.Node}, {name: nameB, dir: in.B, node: third}} {
		if err := cluster.CheckPicture(s.dir, s.node); err != nil {
			return nil, refused("%s has to be that of node %s now: %w", s.name, s.node, err)
		}
		if err := h.open(ctx, s.name, s.dir, s.node); err != nil {
			return nil, err
		}
	}
	for i, dir := range in.Own {
		if err := h.open(ctx, ownName(i+1), dir, in.Node); err != nil {
			return nil, err
		}
	}
	if in.Starts != "" {
		if err := h.openStarts(ctx, in.Starts); err != nil {
			return nil, err
		}
	}
	return h, h.differ()
}

const (
	nameA = "the disk of A"
	nameB = "the disk of B"

	nameStarts = "the disk of --starts"
)

func ownName(i int) string {
	if i == 0 {
		return "this disk"
	}
	return fmt.Sprintf("disk %d of --own", i)
}

// agree finds the authority that the volume has now: the newest one that a disk shows. A and B each keep it before they serve, so both have to
// show that one. A disk of this node can be from before it. But the one that is filled has to have the files with which it can go on, as without
// them no start on it would follow.
func (h *Held) agree(ctx context.Context) error {
	base := filepath.Base(h.in.Authority)
	type one struct {
		name, dir string
		x         normalnode.AuthorityOnDisk
	}
	all := []one{{name: nameA, dir: h.in.A}, {name: nameB, dir: h.in.B}}
	for i, dir := range append([]string{h.in.Control}, h.in.Own...) {
		if i > 0 || !h.in.NewDisk || here(h.in.Authority) {
			all = append(all, one{name: ownName(i), dir: dir})
		}
	}
	if h.in.Starts != "" {
		all = append(all, one{name: nameStarts, dir: h.in.Starts})
	}
	var now normalnode.AuthorityOnDisk
	var says string
	for i := range all {
		x, err := normalnode.LookAtAuthority(filepath.Join(all[i].dir, base), h.in.Node)
		if errors.Is(err, os.ErrNotExist) && all[i].dir == h.in.Control {
			return refused("%s: %w. If the last disk of this node is gone and you gave it a new, empty one, say so by --new-disk", all[i].name, err)
		}
		if err != nil {
			return refused("%s: %w", all[i].name, err)
		}
		if all[i].x = x; i == 0 || x.Follows(now) {
			now, says = x, all[i].name
		}
	}
	for i, d := range all {
		switch {
		case !now.Follows(d.x):
			return refused("%s shows the authority %x and %s shows %x, and neither came of the other", says, now.Hash[:6], d.name, d.x.Hash[:6])
		case i < 2 && d.x.Hash != now.Hash:
			return refused("%s is from before a takeover: it shows the authority %x, and %s shows %x. Make a new picture. If that node was away since, it has to come back first",
				d.name, d.x.Hash[:6], says, now.Hash[:6])
		}
	}
	h.authority, h.hash, h.successor = now.Authority, now.Hash, len(now.Before) > 0
	if h.in.NewDisk {
		files, _, err := normalnode.FilesForANewDisk(ctx, filepath.Join(h.in.A, base), h.in.Node)
		if err == nil { // A's disk has all that this one gets, so what holds for it there will hold here
			err = normalnode.CanGoOnWith(ctx, filepath.Join(h.in.A, base), h.in.Node, now)
		}
		if err != nil {
			return refused("%s does not have what a new disk needs: %w", nameA, err)
		}
		h.brings = files
		return nil
	}
	return h.goesOn(ctx, now)
}

// mayBeOnANewDisk: everything else may be a word that the node gave on this disk, such as a promise or a floor, so it is no new one.
func (h *Held) mayBeOnANewDisk(base, name string) bool {
	switch base {
	case "node.json", journalName, ".zfs", cluster.FillBegunName + ".tmp": // the last one is of a fill that was stopped at its first write
		return true
	}
	return slices.ContainsFunc(h.in.Named, func(named string) bool { return named == name || strings.HasPrefix(named, name+"/") })
}

// isNew refuses a disk on which this node ran: that one is filled as it is. Only an earlier fill of the new disk can have begun.
func (h *Held) isNew() error {
	if h.in.Starts != "" {
		return refused("a new disk takes no --starts: that is for an older disk of this node, whose last one is damaged")
	}
	if len(h.in.Own) > 0 {
		return refused("a new disk takes no other disk of this node by --own. If one is left, put that in the place of the last one and fill it, without --new-disk")
	}
	if began, err := h.beganNew(); err != nil {
		return refused("%s of an earlier fill: %w", cluster.FillBegunName, err)
	} else if began {
		return nil
	}
	entries, err := os.ReadDir(h.in.Control)
	if err != nil {
		return refused("%s: %w", h.in.Control, err)
	}
	for _, e := range entries {
		if name := filepath.Join(h.in.Control, e.Name()); !h.mayBeOnANewDisk(e.Name(), name) {
			return refused("%s is there, so this is no new disk: that has its node.json and an empty %s, and what the configuration names. If it is an older one of this node, give the command without --new-disk. "+
				"If it is new and was started too early, make another one", name, journalName)
		}
	}
	at := filepath.Join(h.in.Control, journalName)
	switch names, err := os.ReadDir(at); {
	case errors.Is(err, os.ErrNotExist):
		return refused("%s is not there. Make it, empty, for the user of the daemon alone (0700), or mount its dataset", at)
	case err != nil:
		return refused("%s: %w", at, err)
	case len(names) > 0:
		return refused("%s has something in it, so this is no new disk. If these are the journals of this node and only the rest of its disk is gone, "+
			"keep them aside, unchanged, and put an empty directory or dataset there: the fill takes everything from A and B", at)
	}
	return nil
}

// goesOn: the disk that is filled has to have the files with which it can go on under now.
func (h *Held) goesOn(ctx context.Context, now normalnode.AuthorityOnDisk) error {
	switch err := normalnode.CanGoOnWith(ctx, h.in.Authority, h.in.Node, now); {
	case errors.Is(err, normalnode.ErrTwoBehind):
		return refused("take a later disk or snapshot of this node, from under the authority before the present one or under that itself, or give it a new disk (--new-disk): %w", err)
	case err != nil:
		return refused("a takeover came since, and this disk does not have what it needs to go on behind it. Give takeover-base at a node that serves, put the two files that it "+
			"names beside %s, and give this command again: %w", h.in.Authority, err)
	}
	return nil
}

func (h *Held) hold(name, dir string) error {
	s, err := cluster.HoldStopped(dir, h.in.Node)
	if err != nil {
		return refused("%s: %w", name, err)
	}
	h.stopped = append(h.stopped, s)
	if m, _ := s.Mark(); m != nil {
		return refused("%s: %w", name, cluster.ErrShut)
	}
	return nil
}

func (h *Held) open(ctx context.Context, name, dir string, node record.UUID) (err error) {
	h.disks = append(h.disks, disk{name: name, dir: dir, node: node})
	d := &h.disks[len(h.disks)-1]
	if len(h.disks) > 1 {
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
	} else if len(names) == 0 && (len(h.disks) > 1 || !h.in.NewDisk) {
		return refused("%s: %s is empty. Is its dataset mounted, and does the picture have it?", name, at)
	}
	if len(h.disks) == 1 {
		if h.lock, err = d.control.LockDir(ctx, journalName); err != nil {
			return refused("replication runs on this node, or a command that repairs its journals: %w", err)
		}
	}
	return nil
}

// openStarts takes the disk of --starts, of which nothing in normal-journal counts.
func (h *Held) openStarts(ctx context.Context, dir string) (err error) {
	if err := h.hold(nameStarts, dir); err != nil {
		return err
	}
	if here(filepath.Join(dir, cluster.FillBegunName)) {
		return refused("%s: %w", nameStarts, cluster.ErrFilling)
	}
	h.last = &disk{name: nameStarts, dir: dir, node: h.in.Node}
	h.last.control, err = vfs.NewOS(ctx, dir)
	return err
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
	if h.last != nil {
		err = errors.Join(err, h.last.close())
	}
	for _, s := range h.stopped {
		err = errors.Join(err, s.Close())
	}
	return err
}
