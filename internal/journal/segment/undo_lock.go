package segment

import (
	"errors"
	"fmt"
	"os"
	"sync"
)

// ErrUndoRunning is Close's error when the undo's last try did not return. The
// error itself is an UndoRunning.
var ErrUndoRunning = errors.New("the undo of a failed write has not returned")

// UndoRunning is ErrUndoRunning with the moment it ends: Done is closed when the
// call has returned and the file is closed.
type UndoRunning struct{ Done <-chan struct{} }

func (UndoRunning) Error() string        { return ErrUndoRunning.Error() }
func (UndoRunning) Is(target error) bool { return target == ErrUndoRunning }

// kept are the volume locks that wait for an undo (CloseLock), so that a start
// in this process can say why it is refused.
var kept struct {
	sync.Mutex
	locks map[*os.File]os.FileInfo
}

// CloseLock closes the lock of a volume whose close gave cause. If that is an
// UndoRunning, a truncate of the journal may still be carried out, and it would
// cut what a new writer had appended. So the lock then stays until the call has
// returned, in this process too: whoever opens the volume is refused.
func CloseLock(lock *os.File, cause error) error {
	var running UndoRunning
	if !errors.As(cause, &running) {
		return lock.Close()
	}
	info, err := lock.Stat()
	if err == nil { // without it only the clear text is missing
		kept.Lock()
		if kept.locks == nil {
			kept.locks = map[*os.File]os.FileInfo{}
		}
		kept.locks[lock] = info
		kept.Unlock()
	}
	go func() {
		<-running.Done
		_ = lock.Close()
		kept.Lock()
		delete(kept.locks, lock)
		kept.Unlock()
	}()
	return nil
}

// LockRefused is the error of a start that did not get the lock of its volume:
// cause, and the reason if this process keeps the lock for an undo.
func LockRefused(lock *os.File, cause error) error {
	info, err := lock.Stat()
	if err != nil {
		return cause
	}
	kept.Lock()
	defer kept.Unlock()
	for _, other := range kept.locks {
		if os.SameFile(info, other) {
			return fmt.Errorf("this process still holds the volume: a truncate of its journal has not returned from the file system (is the pool suspended?); the volume can be opened again when it has: %w", cause)
		}
	}
	return cause
}
