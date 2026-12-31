package launchguard

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"git.buetow.org/homelabfs/internal/fencebroker/codec"
	"git.buetow.org/homelabfs/internal/fencebroker/handin"
)

// permitPath is the file without which the bhyve of the guest does not
// start: the guest's configuration passes it to bhyve as "-k FILE", and bhyve
// ends before it makes a CPU if the file cannot be read. It is there only from a
// permitted start until that start's bhyve is visible, so a "vm start" typed on
// the host, a reboot from inside the guest and the start of the host itself all
// end without a guest (docs/spec/Fence-store.md, "Closing the open paths").
//
// It has two lines: the launch, which bhyve puts into the firmware tables of this very machine, where the guest finds it (handin).
//
// Its directory is a file system in memory of its own. On the disk a permit would outlive a power cut, and in the next boot anybody could
// start the guest with it, with no start recorded.
func (g Guard) permitPath(name string) string { return filepath.Join(g.permits(), "permit-"+name) }

func (g Guard) permits() string { return filepath.Join(g.Store, "permits") }

// emptiedByBoot refuses a directory whose files are still there after the next boot. A permit there would outlive a power cut.
func emptiedByBoot(dir string) error { return handin.EmptiedByBoot(dir) }

// givePermit makes the permit for the launch t or leaves none. bhyve never finds a half one: only the start behind it reads it.
func (g Guard) givePermit(name string, t codec.Target) error {
	f, err := os.OpenFile(g.permitPath(name), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o400)
	if err == nil {
		_, err = f.Write(handin.Bhyve(t))
		err = errors.Join(err, f.Sync(), f.Close(), syncDir(g.permits()))
		if err == nil {
			return nil
		}
		err = errors.Join(err, g.takePermit(name))
	}
	return fmt.Errorf("%w: %s: %w", ErrPermit, name, err)
}

// takePermit removes the permit, also one that a killed guard left. nil means
// that it is gone.
func (g Guard) takePermit(name string) error {
	if err := os.Remove(g.permitPath(name)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("%w: %s: %w", ErrPermit, name, err)
	}
	if err := syncDir(g.permits()); err != nil {
		return fmt.Errorf("%w: %s: %w", ErrPermit, name, err)
	}
	return nil
}

func syncDir(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	return errors.Join(d.Sync(), d.Close())
}
