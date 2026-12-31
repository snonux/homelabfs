package vfs

import (
	"context"
	"errors"
	"io"
)

// FileReader reads the first bytes of a file, one after the other, until ctx ends.
type FileReader struct {
	ctx      context.Context
	f        File
	at, size int64
}

// NewFileReader reads the first size bytes of f. A file that has less is io.ErrUnexpectedEOF.
func NewFileReader(ctx context.Context, f File, size int64) *FileReader {
	return &FileReader{ctx: ctx, f: f, size: size}
}

func (r *FileReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	if len(p) == 0 {
		return 0, nil
	}
	if r.at >= r.size {
		return 0, io.EOF
	}
	n, err := r.f.ReadAt(r.ctx, p[:min(int64(len(p)), r.size-r.at)], r.at)
	r.at += int64(n)
	switch {
	case n > 0 && errors.Is(err, io.EOF):
		return n, nil
	case n == 0 && (err == nil || errors.Is(err, io.EOF)):
		return 0, io.ErrUnexpectedEOF
	}
	return n, err
}
