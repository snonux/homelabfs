package storagecrash

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

// The room that these tests take in the temp folder.

const pageBytes = 4096

// writeSparse writes raw to path like os.WriteFile, but leaves a hole for every page of
// zeros. An index has 16 MiB from its first commit on, of which some 40 pages are used; the
// store's own file is as sparse. Copies without holes took 10 GB in one test.
func writeSparse(path string, raw []byte) (err error) {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, f.Close()) }()
	var zeros [pageBytes]byte
	for at := 0; at < len(raw); at += pageBytes {
		page := raw[at:min(at+pageBytes, len(raw))]
		if bytes.Equal(page, zeros[:len(page)]) {
			continue
		}
		if _, err = f.WriteAt(page, int64(at)); err != nil {
			return err
		}
	}
	return f.Truncate(int64(len(raw)))
}

// copyTree copies what is below from into the folder to, which exists, with private modes.
func copyTree(from, to string) error {
	return filepath.WalkDir(from, func(p string, d fs.DirEntry, err error) error {
		if err != nil || p == from {
			return err
		}
		rel, err := filepath.Rel(from, p)
		if err != nil {
			return err
		}
		if d.IsDir() {
			return os.Mkdir(filepath.Join(to, rel), 0o700)
		}
		raw, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		return writeSparse(filepath.Join(to, rel), raw)
	})
}

// giveBack removes the volumes of a case that is judged, for a test with so many cases that
// they must not all wait for its end. Their nodes are closed.
func giveBack(t *testing.T, vs ...volume) {
	t.Helper()
	for _, v := range vs {
		if err := os.RemoveAll(v.Base); err != nil {
			t.Error(err)
		}
	}
}

func TestWriteSparse(t *testing.T) {
	page := bytes.Repeat([]byte{7}, pageBytes)
	zero := make([]byte, 64*pageBytes)
	for name, raw := range map[string][]byte{
		"empty": {}, "short": []byte("abc"), "zeros": zero, "a hole at the end": append(bytes.Clone(page), zero...),
		"a hole at the start": append(bytes.Clone(zero), 1), "zeros that end inside a page": zero[:pageBytes+5],
	} {
		path := filepath.Join(t.TempDir(), "file")
		if err := os.WriteFile(path, bytes.Repeat([]byte{9}, 100*pageBytes), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := writeSparse(path, raw); err != nil { // over a longer file, as an index is put back
			t.Fatal(err)
		}
		if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, raw) {
			t.Errorf("%s: %v, %d bytes, want %d", name, err, len(got), len(raw))
		}
	}
}
