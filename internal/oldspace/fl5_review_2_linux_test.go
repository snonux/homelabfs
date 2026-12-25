package oldspace

import (
	"syscall"
	"testing"
)

func mounters(*testing.T) []mounter {
	do := func(t *testing.T, from, at, kind string, flags uintptr) {
		t.Helper()
		if err := syscall.Mount(from, at, kind, flags, ""); err != nil {
			t.Skipf("no mount: %v", err)
		}
		t.Cleanup(func() { _ = syscall.Unmount(at, syscall.MNT_DETACH) })
	}
	return []mounter{
		{name: "bind", mount: func(t *testing.T, foreign, at string) string {
			do(t, foreign, at, "", syscall.MS_BIND)
			return foreign
		}},
		{name: "tmpfs", mount: func(t *testing.T, _, at string) string {
			do(t, "tmpfs", at, "tmpfs", 0)
			return at
		}},
	}
}
