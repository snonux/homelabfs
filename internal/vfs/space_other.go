//go:build !linux && !freebsd

package vfs

import (
	"io/fs"
	"os"
)

func fileSystemSpace(*os.File) (Space, error) { return Space{}, fs.ErrInvalid }
