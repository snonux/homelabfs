package index

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
)

// File reads single records of an index that nobody uses and that may be damaged. bbolt maps
// the file, so there a wrong page number, or a block that the disk cannot read, is a fault
// that ends the process, and pages that point in a circle use up the stack (review of fl5,
// G3). Here every byte comes from a read, each position is checked, and the way down has an
// end: damage is an error. A record that is found has passed its CRC, which covers its bucket
// and key too.
type File struct {
	f          *os.File
	size, page int64
	root       uint64
}

const (
	boltHeader   = 16 // of a page, and the size of each element behind it
	boltBranch   = 1
	boltLeaf     = 2
	boltBucket   = 1 // the flag of a leaf's element
	boltMaxDepth = 32
	boltMaxPage  = 16 << 20 // with its overflow; more than any record of an index
)

// OpenFile opens the index at path for reading only and changes nothing.
func OpenFile(path string) (_ *File, err error) {
	if err := checkWhole(path); err != nil {
		return nil, err
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, f.Close())
		}
	}()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	r := &File{f: f, size: info.Size()}
	return r, r.newestMeta()
}

// Close closes the file.
func (r *File) Close() error { return r.f.Close() }

// newestMeta finds the root: of the two metas the one with the higher transaction. bbolt goes on
// with the other one when the newer is damaged; but that one is older, and says nothing about what
// the index knew last. So both must be valid, as they are in every file that was not damaged.
func (r *File) newestMeta() error {
	_, page, err := metaNeeds(r.f, 0)
	if err != nil {
		return err
	}
	newest := uint64(0)
	for i, at := range []int64{0, page} {
		_, valid, err := metaNeeds(r.f, at)
		if err != nil {
			return err
		}
		if valid == 0 || page == 0 {
			return fmt.Errorf("%w: a meta page is not valid", ErrCorrupt)
		}
		var m [metaBytes]byte
		if _, err := r.f.ReadAt(m[:], at+metaAt); err != nil {
			return err
		}
		if tx := binary.NativeEndian.Uint64(m[48:]); i == 0 || tx > newest {
			newest = tx
			r.root, r.page = binary.NativeEndian.Uint64(m[16:]), valid
		}
	}
	return nil
}

// Blank reports whether the file has no bucket at all: whoever made it was killed before
// its first commit.
func (r *File) Blank() (bool, error) {
	p, err := r.read(r.root)
	return err == nil && p.kind() == boltLeaf && p.count() == 0, err
}

// Get returns the value of key, or false if the key is not there. The bucket must be.
func (r *File) Get(bucket string, key []byte) ([]byte, bool, error) {
	raw, flags, ok, err := r.search(r.root, []byte(bucket))
	if err != nil {
		return nil, false, err
	}
	if !ok {
		return nil, false, fmt.Errorf("%w: bucket %s missing", ErrCorrupt, bucket)
	}
	if flags&boltBucket == 0 || len(raw) < boltHeader {
		return nil, false, fmt.Errorf("%w: %s is no bucket", ErrCorrupt, bucket)
	}
	if root := binary.NativeEndian.Uint64(raw); root != 0 {
		raw, flags, ok, err = r.search(root, key)
	} else { // a small bucket lies in the value itself, as one leaf page
		raw, flags, ok, err = boltPage(raw[boltHeader:]).find(key)
	}
	if err != nil || !ok {
		return nil, false, err
	}
	if flags != 0 {
		return nil, false, fmt.Errorf("%w: a bucket in %s", ErrCorrupt, bucket)
	}
	v, err := unseal(bucket, key, raw)
	return v, err == nil, err
}

// search goes down from the page id to the leaf that can hold key.
func (r *File) search(id uint64, key []byte) (value []byte, flags uint32, ok bool, err error) {
	for range boltMaxDepth {
		p, err := r.read(id)
		if err != nil {
			return nil, 0, false, err
		}
		if p.kind() != boltBranch {
			return p.find(key)
		}
		if id, err = p.child(key); err != nil {
			return nil, 0, false, err
		}
	}
	return nil, 0, false, fmt.Errorf("%w: the pages do not end", ErrCorrupt)
}

func (r *File) read(id uint64) (boltPage, error) {
	if id < 2 || id >= uint64(r.size/r.page) {
		return nil, fmt.Errorf("%w: page %d is not in the file", ErrCorrupt, id)
	}
	at := int64(id) * r.page
	var header [boltHeader]byte
	if _, err := r.f.ReadAt(header[:], at); err != nil {
		return nil, err
	}
	size := (1 + int64(binary.NativeEndian.Uint32(header[12:]))) * r.page
	if binary.NativeEndian.Uint64(header[:]) != id || size > max(boltMaxPage, r.page) || at+size > r.size {
		return nil, fmt.Errorf("%w: the header of page %d", ErrCorrupt, id)
	}
	p := make(boltPage, size)
	if n, err := r.f.ReadAt(p, at); n < len(p) {
		return nil, errors.Join(err, io.ErrUnexpectedEOF)
	}
	return p, nil
}

// boltPage is a page with its overflow: number, flags, count and overflow, then the elements,
// each of which says where its key lies, counted from the element.
type boltPage []byte

func (p boltPage) kind() uint16 {
	if len(p) < boltHeader {
		return 0
	}
	return binary.NativeEndian.Uint16(p[8:])
}

// element returns the page from the i-th element on.
func (p boltPage) element(i int) ([]byte, error) {
	at := boltHeader * (1 + i)
	if at+boltHeader > len(p) {
		return nil, fmt.Errorf("%w: a page with too many elements", ErrCorrupt)
	}
	return p[at:], nil
}

func cut(e []byte, pos, size uint32) ([]byte, error) {
	if end := uint64(pos) + uint64(size); end > uint64(len(e)) {
		return nil, fmt.Errorf("%w: an element behind its page", ErrCorrupt)
	}
	return e[pos : uint64(pos)+uint64(size)], nil
}

func (p boltPage) count() int { return int(binary.NativeEndian.Uint16(p[10:])) }

// child is the page below a branch that can hold key: the last one that begins at or before it.
func (p boltPage) child(key []byte) (id uint64, err error) {
	word := binary.NativeEndian
	if p.count() == 0 {
		return 0, fmt.Errorf("%w: an empty branch page", ErrCorrupt)
	}
	for i := range p.count() {
		e, err := p.element(i)
		if err != nil {
			return 0, err
		}
		first, err := cut(e, word.Uint32(e), word.Uint32(e[4:]))
		if err != nil {
			return 0, err
		}
		if i > 0 && bytes.Compare(first, key) > 0 {
			break
		}
		id = word.Uint64(e[8:])
	}
	return id, nil
}

// find looks for key in a leaf.
func (p boltPage) find(key []byte) (value []byte, flags uint32, ok bool, err error) {
	if p.kind() != boltLeaf {
		return nil, 0, false, fmt.Errorf("%w: not a leaf page", ErrCorrupt)
	}
	word := binary.NativeEndian
	for i := range p.count() {
		e, err := p.element(i)
		if err != nil {
			return nil, 0, false, err
		}
		pos, size := word.Uint32(e[4:]), word.Uint32(e[8:])
		have, err := cut(e, pos, size)
		if err != nil {
			return nil, 0, false, err
		}
		if !bytes.Equal(have, key) {
			continue
		}
		both, err := cut(e, pos, size+word.Uint32(e[12:]))
		if err != nil || len(both) < len(have) {
			return nil, 0, false, errors.Join(err, fmt.Errorf("%w: a value behind its page", ErrCorrupt))
		}
		return both[len(have):], word.Uint32(e), true, nil
	}
	return nil, 0, false, nil
}
