package launchguard

import (
	"path/filepath"
	"testing"

	"golang.org/x/sys/unix"
)

// The boot is the word of the kernel, never a file that somebody put there. A machine without a firmware ID gives no kernel at all.
func TestTheBootComesFromTheKernel(t *testing.T) {
	id, err := fromKernel("/proc/sys/kernel/random/boot_id", unix.PROC_SUPER_MAGIC)
	if u, bad := parseUUID(id); err != nil || bad != nil {
		t.Fatal(u, err, bad)
	}
	w := newWorld(t)
	w.write("boot_id", []byte(id))
	if got, err := fromKernel(filepath.Join(w.dir, "boot_id"), unix.PROC_SUPER_MAGIC); err == nil {
		t.Error("a copy is taken:", got)
	}
	if k, err := ReadKernel(); err != nil {
		t.Log("this machine has no kernel word:", err)
	} else if u, _ := parseUUID(id); k.Boot != u {
		t.Errorf("boot %v, want %v", k.Boot, u)
	}
}
