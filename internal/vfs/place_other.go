//go:build !linux && !freebsd

package vfs

import (
	"context"
	"io/fs"
)

// Place is refused: nothing here says which mount a directory is on.
func (s *OS) Place(context.Context) (Place, error) { return nil, fs.ErrInvalid }
