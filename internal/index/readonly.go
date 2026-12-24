package index

import (
	"encoding/binary"
	"errors"
	"fmt"
	"hash/fnv"
	"io"
	"os"
)

// bbolt's file format, as far as the size of a file follows from it: a meta page
// is a page header and then magic, version, page size, flags, root bucket (16
// bytes), freelist, high water mark, transaction and the FNV-1a of all before it.
const (
	metaAt       = 16
	metaBytes    = 64
	metaMagic    = 0xED0CDAED
	metaVersion  = 2
	minBoltPages = 4 // the two metas, the freelist and a leaf of a new file
)

// checkWhole refuses a file that is shorter than its own meta pages say. bbolt
// does not: it maps the file and more, and a page behind the end is then a fault
// that kills the process. A file of 0 bytes it even fills, unless read-only. This
// opens the file for reading only. The caller holds the volume's lock, so that
// nothing shortens the file between this and the open.
func checkWhole(path string) (err error) {
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("%w: not a regular file", ErrCorrupt)
	}
	if info.Size() == 0 {
		return fmt.Errorf("%w: the file is empty", ErrCorrupt)
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, f.Close()) }()
	need, err := boltBytes(f)
	if err != nil {
		return err
	}
	if uint64(info.Size()) < need {
		return fmt.Errorf("%w: the file has %d bytes and needs %d", ErrCorrupt, info.Size(), need)
	}
	return nil
}

// boltBytes is the size that the valid meta pages need. The second one is at the
// page size, which only a valid first one tells; else it is searched as bbolt does.
func boltBytes(f io.ReaderAt) (uint64, error) {
	need, page, err := metaNeeds(f, 0)
	if err != nil {
		return 0, err
	}
	if page != 0 {
		second, _, err := metaNeeds(f, page)
		return max(need, second), err
	}
	for at := int64(1 << 10); at <= 16<<20; at *= 2 {
		if need, page, err = metaNeeds(f, at); err != nil || page != 0 {
			return need, err
		}
	}
	return 0, fmt.Errorf("%w: no valid meta page", ErrCorrupt)
}

// metaNeeds reads the meta of the page at. A page that is none gives page size 0:
// one of the two may be damaged. Only a failed read is an error.
func metaNeeds(f io.ReaderAt, at int64) (need uint64, page int64, err error) {
	var m [metaBytes]byte
	if _, err = f.ReadAt(m[:], at+metaAt); errors.Is(err, io.EOF) {
		return 0, 0, nil
	} else if err != nil {
		return 0, 0, err
	}
	word := binary.NativeEndian // bbolt maps its structures as they are in memory
	sum := fnv.New64a()
	_, _ = sum.Write(m[:56])
	if word.Uint32(m[0:]) != metaMagic || word.Uint32(m[4:]) != metaVersion || word.Uint64(m[56:]) != sum.Sum64() {
		return 0, 0, nil
	}
	size, pages := uint64(word.Uint32(m[8:])), max(word.Uint64(m[40:]), minBoltPages)
	if size < 1<<10 || size > 16<<20 || pages > 1<<50/size {
		return 0, 0, fmt.Errorf("%w: a meta page names %d pages of %d bytes", ErrCorrupt, pages, size)
	}
	return pages * size, int64(size), nil
}
