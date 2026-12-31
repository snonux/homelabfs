// Package setpack carries a held snapshot set from its hosts to the place where it is kept (task or3, R8;
// docs/spec/Backup-policy/06-pack-and-seal.md): one archive with a slip for each dataset, and one file with the papers that only the pair of the
// closure has.
package setpack

import (
	"archive/tar"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"time"
)

// Sum is what a stream was.
type Sum struct {
	SHA256 string
	Length int64
}

type summing struct {
	h hash.Hash
	n int64
}

func newSumming() *summing { return &summing{h: sha256.New()} }

func (s *summing) Write(b []byte) (int, error) {
	s.n += int64(len(b))
	return s.h.Write(b)
}

func (s *summing) sum() Sum { return Sum{SHA256: hex.EncodeToString(s.h.Sum(nil)), Length: s.n} }

// PackTree writes the directories and regular files below dir to w. The same tree gives the same bytes. A socket is left out, as a snapshot keeps the
// name of a daemon's one. A link or a device is refused: no daemon makes one, so it is not known what it stands for.
func PackTree(ctx context.Context, dir string, w io.Writer) (Sum, error) {
	s := newSumming()
	t := tar.NewWriter(io.MultiWriter(w, s))
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err = errors.Join(err, ctx.Err()); err != nil {
			return err
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return err
		}
		h := &tar.Header{Name: filepath.ToSlash(rel), Mode: 0o600, ModTime: time.Unix(0, 0), Format: tar.FormatPAX}
		switch {
		case rel == ".":
			if !d.IsDir() {
				return fmt.Errorf("%s is no directory", dir)
			}
			return nil
		case d.Type()&fs.ModeSocket != 0:
			return nil
		case d.IsDir():
			h.Typeflag, h.Name, h.Mode = tar.TypeDir, h.Name+"/", 0o700
			return t.WriteHeader(h)
		case !d.Type().IsRegular():
			return fmt.Errorf("%s is no file and no directory (%s)", p, d.Type())
		}
		return packFile(t, h, p)
	})
	if err = errors.Join(err, t.Close()); err != nil {
		return Sum{}, err
	}
	return s.sum(), nil
}

func packFile(t *tar.Writer, h *tar.Header, name string) error {
	f, err := os.Open(name)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	st, err := f.Stat()
	if err != nil {
		return err
	}
	h.Typeflag, h.Size = tar.TypeReg, st.Size()
	if err := t.WriteHeader(h); err != nil {
		return err
	}
	_, err = io.Copy(t, f) // the archive refuses more bytes than the header says, and its next step fewer
	return err
}

// UnpackTree makes dir, which must not be there, from the archive r, durably, and says what r was to its last byte. The caller compares that before
// it believes anything in dir.
func UnpackTree(ctx context.Context, r io.Reader, dir string) (Sum, error) {
	if err := os.Mkdir(dir, 0o700); err != nil {
		return Sum{}, err
	}
	s := newSumming()
	r = io.TeeReader(r, s)
	made := []string{dir}
	for t := tar.NewReader(r); ; {
		h, err := t.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err = errors.Join(err, ctx.Err()); err != nil {
			return Sum{}, err
		}
		name := path.Clean(h.Name)
		if !filepath.IsLocal(name) || name == "." {
			return Sum{}, fmt.Errorf("the archive has the name %q", h.Name)
		}
		to := filepath.Join(dir, filepath.FromSlash(name))
		switch h.Typeflag {
		case tar.TypeDir:
			err = os.Mkdir(to, 0o700)
			made = append(made, to)
		case tar.TypeReg:
			err = unpackFile(t, to)
		default:
			err = fmt.Errorf("the archive has %q, which is no file and no directory", h.Name)
		}
		if err != nil {
			return Sum{}, err
		}
	}
	if _, err := io.Copy(io.Discard, r); err != nil { // what is behind the archive counts too
		return Sum{}, err
	}
	for _, d := range made {
		if err := syncPath(d); err != nil {
			return Sum{}, err
		}
	}
	return s.sum(), nil
}

func unpackFile(r io.Reader, name string) error {
	f, err := os.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, err = io.Copy(f, r)
	if err == nil {
		err = f.Sync()
	}
	return errors.Join(err, f.Close())
}

func syncPath(name string) error {
	f, err := os.Open(name)
	if err != nil {
		return err
	}
	return errors.Join(f.Sync(), f.Close())
}
