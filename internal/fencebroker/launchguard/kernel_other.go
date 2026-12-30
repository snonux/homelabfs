//go:build !linux && !(freebsd && (amd64 || arm64))

package launchguard

import (
	"errors"

	"golang.org/x/sys/unix"
)

func readKernel() (firmware, system string, boot []byte, err error) {
	return "", "", nil, errors.New("nobody can ask this kernel for its boot")
}

func inMemory(*unix.Statfs_t) bool { return false }
