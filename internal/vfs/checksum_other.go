//go:build !linux && !freebsd

package vfs

import "syscall"

const errChecksum = syscall.Errno(0) // no error of its own
