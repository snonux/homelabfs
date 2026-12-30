package receiver

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"time"

	"git.buetow.org/homelabfs/internal/ctxlock"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
)

// An installed checkpoint that does not read (docs/spec/Checkpoints.md E5, "A damaged installed
// checkpoint"). Everything here needs Config.Mends.
//
// A copy with a RESYNC anchor has its frames from the anchor on. What lies below, the installed
// checkpoint covers. While that one does not read, r does not have what a checkpoint of such a
// copy would claim. So r writes and shows none, and nobody may use the copy (usable). It still takes
// frames: the one that names a later checkpoint may be among them.
//
// Two things end that: MendInstalled, and the install of a later checkpoint, which reads nothing
// of the old one. What r confirmed before it found the damage is not taken back.

// openInstalled reads the installed checkpoint for Open.
func (r *Receiver) openInstalled(ctx context.Context) error {
	root, err := r.readInstalled(ctx, 0)
	if err == nil {
		r.installed = root
	} else if r.broken != nil {
		return nil
	}
	return err
}

// readInstalled is readPointerWithin, and notes a checkpoint that does not read twice. The caller
// holds resyncMu.
func (r *Receiver) readInstalled(ctx context.Context, limit time.Duration) (*installedRoot, error) {
	root, err := r.readPointerWithin(ctx, limit)
	if err == nil || !r.cfg.Mends || r.broken != nil || ctx.Err() != nil {
		return root, err
	}
	if root, err = r.readPointer(ctx); err != nil && ctx.Err() == nil { // one failed read is no damage
		r.breaks(ctx, err)
	}
	return root, err
}

// breaks notes that the installed checkpoint does not read. If the disk is the reason, it changed
// bytes that were synced, which leaves the trace of a loss (lostnote.go).
func (r *Receiver) breaks(ctx context.Context, damage error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.installed, r.broken = r.named(ctx), damage
	if !segment.NotTheDisk(damage) {
		r.doubt = true
		if err := r.noteAll(ctx, fmt.Sprintf("The installed checkpoint on this disk does not read, so the disk lost or changed bytes that were synced: %v\n", damage)); err != nil {
			r.unnotedAll(err)
		}
	}
	for s, c := range r.streams {
		if c.gated { // its anchor may be of this very checkpoint, whose install did not end
			c.reset()
			_, _ = r.loadUntil(ctx, s)
		}
	}
}

// named is what the root pointer and the manifest say, without the artifacts. The cuts are empty
// without a manifest, and all is nil without a pointer.
func (r *Receiver) named(ctx context.Context) *installedRoot {
	d, policy, present, err := r.readPointerFile(ctx)
	if err != nil || !present {
		return nil
	}
	root := &installedRoot{d: d, policy: policy, cuts: map[record.OriginStream]record.SourceCut{}}
	if m, err := r.readManifest(ctx, d); err == nil {
		for _, sc := range m.Sources {
			root.cuts[sc.Stream] = sc
		}
	}
	return root
}

// namedLate looks again whether the root pointer names a checkpoint, if none was known when the
// damage was found. Then only the copies that it covers may go on without the others. The caller
// holds resyncMu.
func (r *Receiver) namedLate(ctx context.Context) {
	if r.broken == nil || r.installed != nil {
		return
	}
	root := r.named(ctx)
	if root == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.installed = root
	r.reopenResynced(ctx)
}

// reads notes that the installed checkpoint root reads whole, or that there is none. Every copy
// that rests on it is opened again: until now it was not known which of them it covers. The caller
// holds both locks.
func (r *Receiver) reads(ctx context.Context, root *installedRoot) {
	broken := r.broken
	r.installed, r.broken = root, nil
	if broken != nil {
		r.reopenResynced(ctx)
	}
}

// reopenResynced needs r.mu held.
func (r *Receiver) reopenResynced(ctx context.Context) {
	for s, c := range r.streams {
		if c.awaitsRoot() {
			c.reset()
			_, _ = r.loadUntil(ctx, s) // as in Open, a failure stays with the copy
		}
	}
	for _, c := range r.departed {
		if c.awaitsRoot() {
			c.reset() // departedReady opens it when it is needed
		}
	}
}

// awaitsRoot: what c is depends on what the root pointer names.
func (c *copyState) awaitsRoot() bool {
	if c.src != nil {
		return c.resynced()
	}
	return c.coveredErr != nil // it was refused for want of that checkpoint's word
}

// resynced: the installed checkpoint covers what is below the base of the open copy c.
func (c *copyState) resynced() bool {
	return slices.ContainsFunc(c.src.Anchors(), func(a segment.OriginAnchor) bool { return a.Basis == segment.AnchorResync })
}

// founded reports whether r can read all that a checkpoint of c claims. It needs r.mu held.
func (r *Receiver) founded(c *copyState) bool {
	return r.broken == nil || c.src != nil && !c.resynced()
}

// wasPublished reports, while the installed checkpoint does not read, that the anchor top is no
// newer than the root pointer, as far as that is known. Its copy may take frames then.
func (r *Receiver) wasPublished(top segment.OriginAnchor) bool {
	root := r.installed
	return r.broken != nil && (root == nil || root.policy.Stream == top.Ref.Stream && top.Ref.Sequence <= root.policy.Sequence)
}

// isInstalled reports whether d is installed, and finishes its adoption. If r mends, of another
// checkpoint only the pointer is read: d replaces it, whole or not.
func (r *Receiver) isInstalled(ctx context.Context, d record.Hash) (bool, error) {
	if r.cfg.Mends {
		at, _, present, err := r.readPointerFile(ctx)
		if ctx.Err() != nil {
			return false, ctx.Err()
		}
		if err != nil || !present || at != d {
			return false, nil // of a pointer that does not read install keeps the bytes
		}
	}
	root, err := r.adoptPublished(ctx, 0)
	return root != nil && root.d == d, err
}

// InstalledBroken reports that the installed checkpoint did not read when it was last looked at, and
// which one it is, zero if that is not known.
func (r *Receiver) InstalledBroken() (record.Hash, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.broken == nil || r.installed == nil {
		return record.Hash{}, r.broken != nil
	}
	return r.installed.d, true
}

// MendInstalled makes the installed checkpoint whole again if it did not read: each bad or
// missing file is written again from the chunks of its stage, which stays while it is installed.
// The bad file is kept. true: it reads whole now and did not before. It cannot mend the pointer
// (FinishResync can, if a copy names the stage), the manifest or a chunk; a later checkpoint
// replaces those. room is Resync.Room.
func (r *Receiver) MendInstalled(ctx context.Context, room func(context.Context, uint64) error) (bool, error) {
	if err := ctxlock.Lock(ctx, &r.resyncMu); err != nil {
		return false, err
	}
	defer r.resyncMu.Unlock()
	if r.broken == nil {
		return false, nil
	}
	err := r.mend(ctx, room)
	var root *installedRoot
	if err == nil {
		root, err = r.adoptPublished(ctx, 0)
	}
	if err != nil {
		return false, fmt.Errorf("receiver: the installed checkpoint is damaged, and not mended: %w", err)
	}
	return root != nil, nil
}

func (r *Receiver) mend(ctx context.Context, room func(context.Context, uint64) error) error {
	d, basis, present, err := r.readPointerFile(ctx)
	if err != nil || !present {
		return err
	}
	m, err := r.readManifest(ctx, d)
	if err != nil {
		return err
	}
	p, dir := &stagePlan{d: d, dir: r.stageDir(d), basis: basis, m: m, tables: map[string][]byte{}, room: room}, r.installDir(d)
	if err := mkdirAll(ctx, r.cfg.Backend, dir); err != nil {
		return err
	}
	if err := r.place(ctx, p, dir, m.Baseline); err != nil {
		return err
	}
	refs, err := filedRefs(ctx, r.cfg.Backend, dir+"/"+m.Baseline.Name, m)
	if err != nil {
		return err
	}
	for _, a := range refs[1:] {
		if err := r.place(ctx, p, dir, a); err != nil {
			return err
		}
	}
	return nil
}

// damagedPrefix begins the names of the files that were set aside in the gated directory. No
// code reads or removes them.
const damagedPrefix = "damaged-"

// setFileAside moves the bad file of artifact a out of the install root.
func (r *Receiver) setFileAside(ctx context.Context, name string, a record.ArtifactRef) error {
	if err := r.cfg.Backend.Rename(ctx, name, fmt.Sprintf("%s/%s%x-%s", r.gatedDir(), damagedPrefix, a.SHA256[:8], newTempName())); err != nil {
		return err
	}
	return r.cfg.Backend.SyncDir(ctx, r.gatedDir())
}

// keepPointer keeps the bytes of a root pointer that is none, before the install of p replaces it.
func (r *Receiver) keepPointer(ctx context.Context, p *stagePlan) error {
	if !r.cfg.Mends {
		return nil
	}
	name := r.gatedDir() + "/" + pointerName
	raw, err := readBounded(ctx, r.cfg.Backend, name, 4096)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil
	case err != nil && (ctx.Err() != nil || segment.NotTheDisk(err)):
		return err
	case err != nil: // its bytes cannot be copied
		if err := r.cfg.Backend.Rename(ctx, name, fmt.Sprintf("%s/%s%s-%s", r.gatedDir(), damagedPrefix, pointerName, newTempName())); err != nil {
			return err
		}
		return r.cfg.Backend.SyncDir(ctx, r.gatedDir())
	}
	if d, _, err := decodePointer(raw); err == nil {
		if p.noPointer && r.broken != nil && d != p.d {
			return fmt.Errorf("receiver: the root pointer reads again and names checkpoint %x: %w", d, ErrStagingBlocked)
		}
		return nil
	}
	_, err = preserve(ctx, r.cfg.Backend, r.gatedDir(), damagedPrefix+pointerName, raw)
	return err
}
