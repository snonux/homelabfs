package promise

import (
	"context"
	"errors"
	"io/fs"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/vfs"
)

// syncHook runs hook at every file sync, which then fails with fail if that is set.
type syncHook struct {
	Root
	hook func()
	fail error
}

type hookedFile struct {
	vfs.File
	hook func()
	fail error
}

func (h *syncHook) Open(ctx context.Context, name string, flags int, mode fs.FileMode) (vfs.File, error) {
	f, err := h.Root.Open(ctx, name, flags, mode)
	return hookedFile{f, h.hook, h.fail}, err
}

func (f hookedFile) Sync(ctx context.Context) error {
	f.hook()
	if f.fail != nil {
		return f.fail
	}
	return f.File.Sync(ctx)
}

// A caller whose context ended before the store decided gets that error and
// nothing is promised. The store goes on: Closed answers and the same promise
// is accepted.
func TestExpiredCallerDoesNotFailTheStore(t *testing.T) {
	auth := authority(1, vol1)
	for name, promise := range map[string]func(*testing.T, *Store) error{
		"before the call": func(t *testing.T, s *Store) error {
			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			_, err := s.Promise(ctx, auth, promiseFor(t, auth, 1, 2, 2, 1), noGrants())
			return err
		},
		"behind another caller's disk": func(t *testing.T, s *Store) error {
			ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
			defer cancel()
			out := make(chan error, 1)
			s.mu.Lock()
			go func() {
				_, err := s.Promise(ctx, auth, promiseFor(t, auth, 1, 2, 2, 1), noGrants())
				out <- err
			}()
			<-ctx.Done()
			s.mu.Unlock()
			return <-out
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := openReady(t, newSim(t, vfs.Lose, 1), noGrants(), vol1)
			if err := promise(t, s); err == nil || errors.Is(err, ErrFailed) || !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) {
				t.Errorf("an expired caller: %v", err)
			}
			if err := s.Closed(auth); err != nil {
				t.Fatalf("closed by a caller that gave up: %v", err)
			}
			mustPromise(t, s, auth, promiseFor(t, auth, 1, 2, 2, 1), noGrants(), Accepted)
		})
	}
}

// A context that ends while the store writes does not stop the write.
func TestWriteOutlivesItsCaller(t *testing.T) {
	auth := authority(1, vol1)
	ctx, cancel := context.WithCancel(t.Context())
	root := &syncHook{Root: newSim(t, vfs.Lose, 1), hook: cancel}
	s := openReady(t, root, noGrants(), vol1)
	if r, err := s.Promise(ctx, auth, promiseFor(t, auth, 1, 2, 2, 1), noGrants()); err != nil || r.Outcome != Accepted || ctx.Err() == nil {
		t.Fatalf("%v %v", r.Outcome, err)
	}
	if err := s.Closed(auth); !errors.Is(err, ErrClosed) {
		t.Fatalf("after the promise: %v", err)
	}
	// The startup floor's counter file is written the same way.
	higher := noGrants()
	higher.set(vol1, id(0x50), 9, 9)
	ctx, cancel = context.WithCancel(t.Context())
	root.hook = cancel
	if st, err := s.Startup(ctx, l1, nil, higher); err != nil || st != StartupRecoveryOnly {
		t.Fatalf("startup: %v %v", st, err)
	}
}
