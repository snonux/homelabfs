// Package treedigest computes the digest that the live smoke check L08 compares: one
// SHA-256 over the names, metadata and content of a whole volume at one checkpoint.
// docs/Live-smoke-tests.md specifies the form and says where both sides get their values.
// The package knows no plan and no daemon, so that the controller, for the expected digest,
// and an inspection of a replica can both use it.
package treedigest

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"

	"git.buetow.org/homelabfs/internal/fsapi"
)

const (
	// Form is the first bytes that are hashed. Every change of the form changes it.
	Form = "hfs-live-tree-v1\n"
	// MaxNames bounds the names of one tree, the root's among them.
	MaxNames = 1 << 16
)

// Object is one file, directory or symbolic link with all its names.
type Object struct {
	// Names are paths from the volume's root, without a slash at either end. The root's own
	// name is empty. Only a file or a symbolic link may have more than one.
	Names    []string
	Kind     fsapi.Kind
	Mode     uint16 // permission and special bits
	UID, GID uint32
	// Size and SHA256 are those of a regular file's whole content, holes read as zeros.
	Size   uint64
	SHA256 [sha256.Size]byte
	Target string // of a symbolic link
}

// Digest returns the digest of the tree in lowercase hex. The objects may be in any order.
// It refuses what is no whole tree: an incomplete listing must not get a digest.
func Digest(volume fsapi.UUID, checkpoint uint64, objects []Object) (string, error) {
	b, err := encode(volume, checkpoint, objects)
	if err != nil {
		return "", fmt.Errorf("tree digest: %w", err)
	}
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:]), nil
}

func encode(volume fsapi.UUID, checkpoint uint64, objects []Object) ([]byte, error) {
	if !volume.Valid() || checkpoint == 0 {
		return nil, errors.New("no volume or no checkpoint")
	}
	ordered := slices.Clone(objects)
	for i, o := range ordered {
		if err := o.check(); err != nil {
			return nil, fmt.Errorf("object %q: %w", o.Names, err)
		}
		ordered[i].Names = slices.Sorted(slices.Values(o.Names))
	}
	if err := checkTree(ordered); err != nil {
		return nil, err
	}
	slices.SortFunc(ordered, func(a, b Object) int { return strings.Compare(a.Names[0], b.Names[0]) })
	b := append([]byte(Form), volume[:]...)
	b = binary.BigEndian.AppendUint64(b, checkpoint)
	b = binary.BigEndian.AppendUint32(b, uint32(len(ordered)))
	for _, o := range ordered {
		b = o.append(b)
	}
	return b, nil
}

func (o Object) append(b []byte) []byte {
	b = append(b, byte(o.Kind))
	b = binary.BigEndian.AppendUint16(b, o.Mode)
	b = binary.BigEndian.AppendUint32(b, o.UID)
	b = binary.BigEndian.AppendUint32(b, o.GID)
	b = binary.BigEndian.AppendUint32(b, uint32(len(o.Names)))
	for _, name := range o.Names {
		b = appendText(b, name)
	}
	switch o.Kind {
	case fsapi.Regular:
		b = binary.BigEndian.AppendUint64(b, o.Size)
		b = append(b, o.SHA256[:]...)
	case fsapi.Symlink:
		b = appendText(b, o.Target)
	}
	return b
}

func appendText(b []byte, s string) []byte {
	return append(binary.BigEndian.AppendUint32(b, uint32(len(s))), s...)
}

// check judges one object by itself. A value that its kind does not have is refused, since
// the digest would not show it.
func (o Object) check() error {
	if len(o.Names) == 0 {
		return errors.New("has no name")
	}
	if o.Mode > 0o7777 {
		return fmt.Errorf("mode %#o has more than permission and special bits", o.Mode)
	}
	if o.Kind != fsapi.Regular && (o.Size != 0 || o.SHA256 != [sha256.Size]byte{}) || (o.Kind == fsapi.Symlink) != (o.Target != "") {
		return errors.New("has a value that its kind does not have, or a link without a target")
	}
	switch o.Kind {
	case fsapi.Regular:
		// An unset hash is all zeros, and only an empty file has the hash of nothing.
		if o.SHA256 == [sha256.Size]byte{} || (o.Size == 0) != (o.SHA256 == sha256.Sum256(nil)) {
			return errors.New("size and content hash do not fit")
		}
	case fsapi.Directory:
		if len(o.Names) != 1 {
			return errors.New("is a directory with several names")
		}
	case fsapi.Symlink:
	default:
		return fmt.Errorf("unknown kind %d", o.Kind)
	}
	return nil
}

// checkTree requires that the names make one tree: a root, no name twice, and every name in
// a directory that is there too.
func checkTree(objects []Object) error {
	names := map[string]fsapi.Kind{}
	for _, o := range objects {
		if len(o.Names) > MaxNames-len(names) {
			return fmt.Errorf("more than %d names", MaxNames)
		}
		for _, name := range o.Names {
			if _, ok := names[name]; ok {
				return fmt.Errorf("two objects or entries have the name %q", name)
			}
			names[name] = o.Kind
		}
	}
	if names[""] != fsapi.Directory {
		return errors.New("no root directory")
	}
	for name := range names {
		if name == "" {
			continue
		}
		parent, last := "", name
		if i := strings.LastIndexByte(name, '/'); i >= 0 {
			parent, last = name[:i], name[i+1:]
			if parent == "" {
				return fmt.Errorf("%q begins with a slash", name)
			}
		}
		if last == "" || last == "." || last == ".." || len(last) > fsapi.MaxNameBytes || strings.IndexByte(last, 0) >= 0 {
			return fmt.Errorf("%q is no name", name)
		}
		if names[parent] != fsapi.Directory {
			return fmt.Errorf("%q is in no listed directory", name)
		}
	}
	return nil
}
