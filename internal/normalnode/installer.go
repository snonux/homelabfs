package normalnode

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"git.buetow.org/homelabfs/internal/journal/record"
	"golang.org/x/sys/unix"
)

// InstallAuthorityFile is the local authority installer (G-06, task y25):
// it writes authority's canonical encoding as the private installed
// authority file name, which LoadAuthorityFile then accepts.
//
// Owner defaults recorded 2026-12-15 under Paul's standing rule ("always
// assume the default": fail closed, smallest scope, feature deferred):
//   - First install only. An existing name (any file type) is refused and
//     left untouched: replacing an installed authority is an R17/R19
//     authority transition, which is not implemented.
//   - The file is written as a new private temporary file in the same
//     directory (0600, synced), linked to name without replacing anything,
//     then the temporary name is removed and the directory synced. A crash
//     before the removal leaves name with two links, which LoadAuthorityFile
//     refuses: startup fails closed and both names stay for inspection.
//   - The written file is read back through LoadAuthorityFile; a mismatch
//     is reported and the file is kept for inspection.
func InstallAuthorityFile(name string, authority record.NormalAuthority) error {
	return installAuthorityFile(name, authority, syncDirectory)
}

func installAuthorityFile(name string, authority record.NormalAuthority, syncDir func(string) error) error {
	raw, err := record.EncodeNormalAuthority(authority)
	if err != nil {
		return err
	}
	if _, err := os.Lstat(name); !errors.Is(err, os.ErrNotExist) {
		if err == nil {
			err = os.ErrExist
		}
		return fmt.Errorf("installed authority %s: replacing one is an authority transition (R17/R19), not implemented: %w", name, err)
	}
	temp, err := writePrivateTemp(filepath.Dir(name), raw)
	if err != nil {
		return err
	}
	if err := os.Link(temp, name); err != nil {
		_ = os.Remove(temp)
		return fmt.Errorf("installed authority: %w", err)
	}
	if err := os.Remove(temp); err != nil {
		return fmt.Errorf("installed authority: remove %s: %w", temp, err)
	}
	if err := syncDir(filepath.Dir(name)); err != nil {
		return err
	}
	return verifyInstalled(name, raw)
}

// writePrivateTemp creates, fills and syncs a new 0600 file in dir.
func writePrivateTemp(dir string, raw []byte) (string, error) {
	return writePrivateTempAs(filepath.Join(dir, ".authority-install-"), raw, (*os.File).Sync)
}

// writePrivateTempAs is writePrivateTemp with the path before the random part of the name,
// and with the sync, which a test can cut.
func writePrivateTempAs(prefix string, raw []byte, sync func(*os.File) error) (string, error) {
	return writesPrivateTemp(prefix, func(w io.Writer) error { _, err := w.Write(raw); return err }, sync)
}

// writesPrivateTemp is it for what need not be in memory whole.
func writesPrivateTemp(prefix string, write func(io.Writer) error, sync func(*os.File) error) (string, error) {
	var suffix [8]byte
	if _, err := rand.Read(suffix[:]); err != nil {
		return "", err
	}
	name := prefix + hex.EncodeToString(suffix[:])
	f, err := os.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL|unix.O_NOFOLLOW, 0o600)
	if err != nil {
		return "", fmt.Errorf("installed authority: %w", err)
	}
	err = f.Chmod(0o600) // the mode is exact whatever the umask
	if err == nil {
		err = write(f)
	}
	if err == nil {
		err = sync(f)
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		_ = os.Remove(name)
		return "", fmt.Errorf("installed authority: %w", err)
	}
	return name, nil
}

func syncDirectory(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer func() { _ = d.Close() }()
	return d.Sync()
}

// verifyInstalled reads name back with the startup loader.
func verifyInstalled(name string, raw []byte) error {
	got, ok, err := LoadAuthorityFile(name)
	if err != nil || !ok {
		return fmt.Errorf("installed authority does not load: %v", err)
	}
	again, err := record.EncodeNormalAuthority(got)
	if err != nil || string(again) != string(raw) {
		return fmt.Errorf("installed authority differs from the request")
	}
	return nil
}
