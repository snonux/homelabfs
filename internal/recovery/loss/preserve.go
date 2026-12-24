package loss

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// PreservedDir is the preserved tree's directory under a pool root.
const PreservedDir = "loss-preserved"

// DirPreserver preserves copies on local directory trees. Root maps a holder
// to its pool root; Rel names the holder's old stream copy (and whatever
// control root belongs with it) relative to that root. Preserve renames
// <root>/<rel> to <root>/loss-preserved/<transition>/<rel> on the same pool
// and syncs; it never deletes or rewrites a byte. A retry after the rename
// finds the tree already preserved and only re-hashes it.
type DirPreserver struct {
	Root func(holder record.Launch) string
	Rel  func(p Preserve) string

	sync func(dir string) error // tests; nil is syncDir
}

func (d DirPreserver) paths(transition record.UUID, p Preserve) (src, dst string, err error) {
	root, rel := d.Root(p.Holder), filepath.Clean(d.Rel(p))
	if root == "" || rel == "." || filepath.IsAbs(rel) || strings.HasPrefix(rel, "..") {
		return "", "", fmt.Errorf("loss: preserve path %q under %q", rel, root)
	}
	return filepath.Join(root, rel), filepath.Join(root, PreservedDir, transition.String(), rel), nil
}

// Preserve moves the copy (once) and returns its manifest hash.
func (d DirPreserver) Preserve(ctx context.Context, transition record.UUID, p Preserve) (record.Hash, error) {
	src, dst, err := d.paths(transition, p)
	if err != nil {
		return record.Hash{}, err
	}
	if _, err := os.Lstat(dst); errors.Is(err, fs.ErrNotExist) {
		if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
			return record.Hash{}, err
		}
		if err := os.Rename(src, dst); err != nil {
			return record.Hash{}, err
		}
	} else if err != nil {
		return record.Hash{}, err
	}
	// Also when the tree was there: the call that moved it may have ended
	// before these syncs.
	sync := d.sync
	if sync == nil {
		sync = syncDir
	}
	for _, dir := range append([]string{filepath.Dir(src)}, ancestors(d.Root(p.Holder), filepath.Dir(dst))...) {
		if err := sync(dir); err != nil {
			return record.Hash{}, err
		}
	}
	_, h, err := Manifest(ctx, dst)
	return h, err
}

// Verify re-hashes the preserved tree against manifest.
func (d DirPreserver) Verify(ctx context.Context, transition record.UUID, p Preserve, manifest record.Hash) error {
	_, dst, err := d.paths(transition, p)
	if err != nil {
		return err
	}
	_, h, err := Manifest(ctx, dst)
	if err != nil {
		return err
	}
	if h != manifest {
		return fmt.Errorf("loss: preserved tree %s changed", dst)
	}
	return nil
}

// Manifest lists every regular file under root as "<sha256 hex>  <rel>\n",
// in WalkDir lexical path order, and returns the list and its SHA-256. Symlinks and other
// non-regular entries are refused rather than followed.
func Manifest(ctx context.Context, root string) ([]byte, record.Hash, error) {
	var lines []string
	err := filepath.WalkDir(root, func(path string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if e.IsDir() {
			return nil
		}
		if !e.Type().IsRegular() {
			return fmt.Errorf("loss: non-regular preserved entry %s", path)
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		sum := sha256.Sum256(b)
		lines = append(lines, hex.EncodeToString(sum[:])+"  "+filepath.ToSlash(rel)+"\n")
		return nil
	})
	if err != nil {
		return nil, record.Hash{}, err
	}
	m := []byte(strings.Join(lines, ""))
	return m, sha256.Sum256(m), nil
}

// ancestors lists dir and each parent up to and including root, deepest
// first: every directory MkdirAll may have created, and the one that gained
// the new entry.
func ancestors(root, dir string) []string {
	root = filepath.Clean(root)
	var out []string
	for d := filepath.Clean(dir); ; d = filepath.Dir(d) {
		out = append(out, d)
		if d == root || d == filepath.Dir(d) {
			return out
		}
	}
}

func syncDir(dir string) error {
	f, err := os.Open(dir)
	if err != nil {
		return err
	}
	return errors.Join(f.Sync(), f.Close())
}
