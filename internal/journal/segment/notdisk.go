package segment

import (
	"context"
	"errors"
	"syscall"
)

// NotTheDisk reports an error that says nothing about the bytes of a journal: the process has
// no file or memory left, may not read, has no room to write, was stopped, or holds a limit
// that the journal exceeds. Such an error is no damage and is never noted as one
// (docs/spec/Checkpoints-W3-noted-disks.md, "What is no damage"; REVIEW-cl5-8.md, U3 and U4):
// the look is repeated at the next start, and a tool refuses for as long as it lasts.
func NotTheDisk(err error) bool {
	for _, not := range []error{ErrLimit, context.Canceled, context.DeadlineExceeded,
		syscall.EMFILE, syscall.ENFILE, syscall.ENOMEM, syscall.EACCES, syscall.EPERM, syscall.ENOSPC, syscall.EDQUOT} {
		if errors.Is(err, not) {
			return true
		}
	}
	return false
}
