// Package keptstore reads workspaces/REUSE, which names the workspace that a
// start with Reuse on serves from (storage step S5, K10). The starts and the repair
// of a torn journal (task 9c5) must agree on what it says, so it is read here only.
package keptstore

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// Pointer is the pointer's name in the volume's workspaces directory.
const Pointer = "REUSE"

// Read returns the name of the workspace that the pointer in workspaces names, or
// "" if there is no pointer. Everything else is an error: a pointer that cannot be
// understood is never taken for none.
func Read(workspaces string) (string, error) {
	raw, err := os.ReadFile(filepath.Join(workspaces, Pointer))
	if errors.Is(err, fs.ErrNotExist) {
		if _, err = os.Lstat(filepath.Join(workspaces, Pointer)); !errors.Is(err, fs.ErrNotExist) {
			return "", errors.Join(errors.New("reuse pointer is a link to nothing"), err)
		}
		return "", nil
	}
	if err != nil {
		return "", err
	}
	name := strings.TrimSuffix(string(raw), "\n")
	id, err := fsapi.ParseUUID(name)
	if err != nil || id.String() != name {
		return "", fmt.Errorf("%w: reuse pointer %.80q", fsapi.Invalid, raw)
	}
	if _, err = os.Stat(filepath.Join(workspaces, name, "data")); err != nil {
		return "", fmt.Errorf("reuse pointer names a missing workspace: %w", err)
	}
	return name, nil
}
