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

// The real check of the place of the permits: a file system in memory, and nothing else.
func TestThePlaceOfThePermitsIsInMemory(t *testing.T) {
	for dir, magic := range map[string]int64{"/dev/shm": unix.TMPFS_MAGIC, "/proc": unix.PROC_SUPER_MAGIC, "/": 0} {
		var st unix.Statfs_t
		if err := unix.Statfs(dir, &st); err != nil || magic != 0 && int64(st.Type) != magic {
			t.Logf("%s is another thing here: %x %v", dir, st.Type, err)
			continue
		}
		if err := emptiedByBoot(dir); (err == nil) != (int64(st.Type) == unix.TMPFS_MAGIC) {
			t.Errorf("%s: %v", dir, err)
		}
	}
	if err := emptiedByBoot("/nowhere/at/all"); err == nil {
		t.Error("a place that is not there")
	}
}
