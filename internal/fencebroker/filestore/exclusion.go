package filestore

import (
	"fmt"
	"os"

	"git.buetow.org/homelabfs/internal/fencebroker"
)

// Exclusion keeps every broker away from a store and its copy until Close: it
// holds the broker's own exclusive locks, so no broker runs meanwhile and none
// can start. The kernel drops the locks when the process ends. It has no way
// to write a record.
type Exclusion struct {
	held *Copied
	read reader
}

// Exclude takes the exclusion on an installed store and copy, or fails with
// ErrLocked while a broker runs. All checks are those of Open. Like Open it
// first syncs every directory: what a killed broker renamed but did not sync
// is durable before anyone reads it.
func Exclude(dir, copyDir string) (*Exclusion, error) {
	c, err := Open(dir, copyDir)
	return exclusion(c, err, reader{dir: dir, copyDir: copyDir, pause: readPause})
}

// ExcludeUnprivileged is Exclude for tests and simulations, as OpenUnprivileged
// is Open.
func ExcludeUnprivileged(dir, copyDir string) (*Exclusion, error) {
	c, err := openCopied(dir, copyDir, os.Getuid())
	return exclusion(c, err, reader{dir: dir, copyDir: copyDir, uid: os.Getuid(), pause: readPause})
}

func exclusion(c *Copied, err error, r reader) (*Exclusion, error) {
	if err != nil {
		return nil, err
	}
	return &Exclusion{held: c, read: r}, nil
}

// Read is filestore.Read under the exclusion: its answer stays the newest one
// until Close. The paths must name the locked directories before and after.
func (e *Exclusion) Read() (fencebroker.Reader, error) {
	if err := e.current(); err != nil {
		return nil, err
	}
	r, err := e.read.read()
	if err != nil {
		return nil, err
	}
	if err := e.current(); err != nil {
		return nil, err
	}
	return r, nil
}

func (e *Exclusion) current() error {
	for _, s := range []*Store{e.held.store, e.held.copy} {
		s.mu.Lock()
		err := s.usable()
		s.mu.Unlock()
		if err != nil {
			return fmt.Errorf("exclusion: %w", err)
		}
	}
	return nil
}

// Close lets a broker start again.
func (e *Exclusion) Close() error { return e.held.Close() }
