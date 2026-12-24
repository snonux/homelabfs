package launchguard

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// permitPath is the empty file without which the bhyve of the guest does not
// start: the guest's configuration passes it to bhyve as "-k FILE", and bhyve
// ends before it makes a CPU if the file cannot be read. It is there only from a
// permitted start until that start's bhyve is visible, so a "vm start" typed on
// the host, a reboot from inside the guest and the start of the host itself all
// end without a guest (docs/spec/Fence-store.md, "Closing the open paths").
func (g Guard) permitPath(name string) string { return filepath.Join(g.Store, "permit-"+name) }

// givePermit makes the permit durable or leaves none.
func (g Guard) givePermit(name string) error {
	f, err := os.OpenFile(g.permitPath(name), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o400)
	if err == nil {
		err = errors.Join(f.Sync(), f.Close(), syncDir(g.Store))
		if err == nil {
			return nil
		}
		err = errors.Join(err, g.takePermit(name))
	}
	return fmt.Errorf("%w: %s: %w", ErrPermit, name, err)
}

// takePermit removes the permit, also one that a killed guard left. nil means
// that it is durably gone.
func (g Guard) takePermit(name string) error {
	if err := os.Remove(g.permitPath(name)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("%w: %s: %w", ErrPermit, name, err)
	}
	if err := syncDir(g.Store); err != nil {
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
