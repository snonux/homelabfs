//go:build linux

package csidriver

import (
	"os"
	"testing"
)

// NoSync makes every sync of an intent succeed without one.
func NoSync(t *testing.T) {
	old := fsync
	fsync = func(*os.File) error { return nil }
	t.Cleanup(func() { fsync = old })
}
