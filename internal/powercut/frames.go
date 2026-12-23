package powercut

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"io/fs"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strconv"
)

// Frame is frame n (from 1) of a stream: its number, then bytes that only
// this seed, stream and number give. ZFS cannot compress them away.
func Frame(seed uint64, stream, n, size int) []byte {
	b := make([]byte, size)
	fill(rand.New(rand.NewPCG(seed<<16|uint64(stream), uint64(n))), b)
	binary.BigEndian.PutUint64(b, uint64(n))
	return b
}

// streamPath is the file of one stream.
func streamPath(dir string, stream int) string {
	return filepath.Join(dir, "stream-"+strconv.Itoa(stream))
}

// ReadStream reads a frame file after a cut and says what it holds. A file
// that does not exist holds nothing.
func ReadStream(path string, seed uint64, stream, size int) (Stream, error) {
	var s Stream
	f, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		s.Missing = true
		return s, nil
	}
	if err != nil {
		return s, err
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return s, err
	}
	buf := make([]byte, size)
	for {
		n, err := io.ReadFull(f, buf)
		if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
			return s, err
		}
		want := Frame(seed, stream, s.Whole+1, size)
		if n == size && bytes.Equal(buf, want) {
			s.Whole++
			continue
		}
		s.Rest = info.Size() - int64(s.Whole)*int64(size)
		s.Prefix = n > 0 && n < size && bytes.Equal(buf[:n], want[:n])
		return s, nil
	}
}
