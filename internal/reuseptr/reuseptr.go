// Package reuseptr keeps workspaces/REUSE, the pointer to the workspace that the
// next start of a volume goes on from (storage step S5, K10). After a trim the
// journal has no genesis, so only that workspace can open the volume: the
// pointer must be durable before the first trim (task dc5). The daemon and
// nfsdev share this code, so that there is one order of its writes and syncs.
package reuseptr

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// Name is the pointer's file in the directory of the workspaces.
const Name = "REUSE"

// Read returns the workspace the pointer in workspaces names, "" without one. A
// pointer that is damaged or names no workspace is an error: a start that passed
// it over would look for a genesis that may be gone.
func Read(workspaces string) (string, error) {
	raw, err := os.ReadFile(filepath.Join(workspaces, Name))
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	name := strings.TrimSuffix(string(raw), "\n")
	id, err := fsapi.ParseUUID(name)
	if err != nil || id.String() != name {
		return "", fmt.Errorf("%w: reuse pointer %q", fsapi.Invalid, raw)
	}
	if _, err = os.Stat(filepath.Join(workspaces, name, "data")); err != nil {
		return "", fmt.Errorf("reuse pointer names a missing workspace: %w", err)
	}
	return name, nil
}

// Write replaces the pointer durably. First the workspace's own directories are
// synced, so a durable pointer never names a workspace whose roots or index a
// power cut took; then write, fsync, rename and the fsync of workspaces, which
// also holds the workspace's entry. syncDir makes a directory's entries durable.
func Write(workspaces, name string, syncDir func(string) error) error {
	for _, d := range []string{"data", "journal", "progress", "."} {
		if err := syncDir(filepath.Join(workspaces, name, d)); err != nil {
			return err
		}
	}
	tmp := filepath.Join(workspaces, Name+".tmp")
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	_, err = f.WriteString(name + "\n")
	err = errors.Join(err, f.Sync(), f.Close())
	if err != nil {
		return err
	}
	if err = os.Rename(tmp, filepath.Join(workspaces, Name)); err != nil {
		return err
	}
	return syncDir(workspaces)
}

// Remove forgets the pointer durably. Only a start that served the volume from
// its genesis may do so. The workspace stays.
func Remove(workspaces string, syncDir func(string) error) error {
	if err := os.Remove(filepath.Join(workspaces, Name)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return syncDir(workspaces)
}
