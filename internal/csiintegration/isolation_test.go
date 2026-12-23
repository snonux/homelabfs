//go:build linux

package csiintegration

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// A case and every process that it starts, umount and its NFS helper included, are in
// no namespace of the machine: a call that forgets netns.run then reaches no network
// at all. This needs root but no NFS, and is no case of the script.
func TestNamespacesAreTheCasesOwn(t *testing.T) {
	needNamespaces(t)
	for _, kind := range []string{"mnt", "pid", "net"} {
		out, err := isolated("readlink", "/proc/self/ns/"+kind).Output()
		must(t, err)
		machine, err := os.Readlink("/proc/self/ns/" + kind)
		must(t, err)
		if inside := strings.TrimSpace(string(out)); inside == machine || !strings.HasPrefix(inside, kind+":[") {
			t.Errorf("a case is in %s, the machine in %s", inside, machine)
		}
	}
}

func needNamespaces(t *testing.T) {
	t.Helper()
	if os.Geteuid() != 0 {
		t.Skip("needs root")
	}
	if err := exec.Command("unshare", "--mount", "--pid", "--net", "--fork", "true").Run(); err != nil {
		t.Skip("this machine makes no namespaces: ", err)
	}
}

// mount and umount keep a line for each mount with user-space options in
// /run/mount/utab. A mount namespace shares that file with the machine, and a killed
// case would leave its line there.
func TestMountTableOfTheMachineIsNotWritten(t *testing.T) {
	needNamespaces(t)
	name := filepath.Join("/run/mount", filepath.Base(t.TempDir())+"-hfs-csi-"+newID(t).String())
	t.Cleanup(func() { _ = os.Remove(name) }) // there only if this test fails
	if out, err := isolated("touch", name).CombinedOutput(); err != nil {
		t.Fatalf("a case cannot write its own table: %v: %s", err, out)
	}
	if _, err := os.Lstat(name); !os.IsNotExist(err) {
		t.Fatalf("a case wrote %s on the machine (%v)", name, err)
	}
	if err := isolated("false").Run(); err == nil {
		t.Fatal("the exit status of the case is lost")
	}
}
