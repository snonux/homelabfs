// Package viewdigest inspects a committed view: it computes the digest of
// docs/Live-smoke-tests.md ("The digest of the replicas") over one volume at one cut.
//
// It judges the view that it is given and nothing else. That the view is the replica's own,
// built from that node's disk, is the caller's to see to (normalnode.CatchUp.InspectReplica).
package viewdigest

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/labrunner/treedigest"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/storage"
)

// ErrOtherCut says that the view does not show the cut that was asked for.
var ErrOtherCut = errors.New("viewdigest: the view is at another cut")

// Inspection is the answer about one volume. Objects and Bytes only help a person who looks
// for a difference.
type Inspection struct {
	Digest  string
	Cut     record.SelectedRef
	Objects int
	Bytes   uint64
}

// Inspect returns the digest of volume at exactly cut, whose slot's serial is the checkpoint
// in it. Everything is read from one observation, so later publications do not show. It
// gives the whole tree or an error, and changes nothing.
func Inspect(ctx context.Context, view *logicalview.Store, volume fsapi.UUID, cut record.SelectedRef) (_ Inspection, err error) {
	o, err := view.Begin(ctx)
	if err != nil {
		return Inspection{}, err
	}
	defer func() { err = errors.Join(err, o.Close()) }()
	at, err := o.Cut()
	if err != nil {
		return Inspection{}, err
	}
	if at == nil || *at != cut {
		return Inspection{}, fmt.Errorf("%w: asked for slot %d, at %v", ErrOtherCut, cut.Slot.Serial, at)
	}
	image, err := o.Image(ctx, volume)
	if err != nil {
		return Inspection{}, err
	}
	objects, n, err := treeOf(ctx, image, o.Read)
	if err != nil {
		return Inspection{}, fmt.Errorf("viewdigest: volume %s at slot %d: %w", volume, cut.Slot.Serial, err)
	}
	digest, err := treedigest.Digest(volume, cut.Slot.Serial, objects)
	if err != nil {
		return Inspection{}, err
	}
	return Inspection{Digest: digest, Cut: cut, Objects: len(objects), Bytes: n}, nil
}

type reader func(ctx context.Context, id fsapi.ObjectID, p []byte, offset int64) (int, error)

// place is an object with a name, and what the names say of it.
type place struct {
	storage.Object
	names []string
	below uint64 // directories in it
}

// treeOf walks the names of image from its root. An object that has links but no name on
// that walk, or another number of links than names, is damage and no tree.
func treeOf(ctx context.Context, image storage.Image, read reader) ([]treedigest.Object, uint64, error) {
	places := make(map[fsapi.ObjectID]*place, len(image.Objects))
	for _, o := range image.Objects {
		if places[o.Attr.Object] != nil {
			return nil, 0, fmt.Errorf("object %v is listed twice", o.Attr.Object)
		}
		places[o.Attr.Object] = &place{Object: o}
	}
	if err := name(ctx, image, places); err != nil {
		return nil, 0, err
	}
	var out []treedigest.Object
	var total uint64
	for _, o := range image.Objects {
		p := places[o.Attr.Object]
		if err := p.links(); err != nil {
			return nil, 0, err
		}
		if len(p.names) == 0 {
			continue // removed, and only kept for who has it open
		}
		t := treedigest.Object{Names: p.names, Kind: p.Attr.Kind, Mode: p.Attr.Mode, UID: p.Attr.UID, GID: p.Attr.GID}
		switch t.Kind {
		case fsapi.Regular:
			var err error
			if t.SHA256, err = content(ctx, p.Attr, read); err != nil {
				return nil, 0, fmt.Errorf("content of %q: %w", p.names[0], err)
			}
			t.Size = uint64(p.Attr.Size) //nolint:gosec // content refuses a negative size
			total += t.Size
		case fsapi.Symlink:
			t.Target = string(p.Text)
		}
		out = append(out, t)
	}
	return out, total, nil
}

// name gives every object its paths, from the root down.
func name(ctx context.Context, image storage.Image, places map[fsapi.ObjectID]*place) error {
	entries := map[fsapi.ObjectID][]storage.Entry{}
	left := 0
	for _, e := range image.Entries {
		if e.Target != nil { // else a removed name
			entries[e.Parent] = append(entries[e.Parent], e)
			left++
		}
	}
	root := places[image.Root]
	if root == nil {
		return errors.New("the root is missing")
	}
	root.names = []string{""}
	for next := []*place{root}; len(next) != 0; next = next[1:] {
		if err := ctx.Err(); err != nil {
			return err
		}
		dir := next[0]
		if dir.Attr.Kind != fsapi.Directory {
			return fmt.Errorf("%q has a name in it but is no directory", dir.names[0])
		}
		for _, e := range entries[dir.Attr.Object] {
			left--
			at := e.Name
			if dir != root {
				at = dir.names[0] + "/" + e.Name
			}
			p := places[*e.Target]
			switch {
			case p == nil:
				return fmt.Errorf("%q names an object that is not in the volume", at)
			case len(at) > fsapi.MaxPathBytes:
				return fmt.Errorf("a path has more than %d bytes", fsapi.MaxPathBytes)
			case p.Attr.Kind == fsapi.Directory && len(p.names) != 0:
				return fmt.Errorf("directory %q has a second name %q", p.names[0], at)
			}
			p.names = append(p.names, at)
			if p.Attr.Kind == fsapi.Directory {
				dir.below++
			}
			if p.Attr.Kind == fsapi.Directory || len(entries[p.Attr.Object]) != 0 {
				next = append(next, p)
			}
		}
	}
	if left != 0 {
		return fmt.Errorf("%d names are in no directory of the tree", left)
	}
	return nil
}

// links holds the stored link count to the names that the walk found.
func (p *place) links() error {
	want := uint64(len(p.names))
	if p.Attr.Kind == fsapi.Directory && want != 0 {
		want = 2 + p.below
	}
	if p.Attr.Nlink != want {
		return fmt.Errorf("object %v (%q) has %d links, its names make %d", p.Attr.Object, p.names, p.Attr.Nlink, want)
	}
	return nil
}

// content hashes exactly the file's size, and refuses a view that holds fewer or more bytes.
func content(ctx context.Context, a fsapi.Attr, read reader) (sum [sha256.Size]byte, err error) {
	h := sha256.New()
	buf := make([]byte, 64<<10)
	for at := int64(0); ; {
		n, err := read(ctx, a.Object, buf, at)
		if err != nil && !errors.Is(err, io.EOF) {
			return sum, err
		}
		_, _ = h.Write(buf[:n])
		at += int64(n)
		if errors.Is(err, io.EOF) || n == 0 {
			if at != a.Size {
				return sum, fmt.Errorf("has %d bytes, its size is %d", at, a.Size)
			}
			return [sha256.Size]byte(h.Sum(nil)), nil
		}
	}
}
