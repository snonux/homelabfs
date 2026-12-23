//go:build linux

package csiintegration

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

// A case and every process that it starts, umount and its NFS helper included, are in
// no namespace of the machine: a call that forgets netns.run then reaches no network
// at all. This needs root but no NFS, and is no case of the script.
func TestNamespacesAreTheCasesOwn(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("needs root")
	}
	if err := exec.Command("unshare", "--mount", "--pid", "--net", "--fork", "true").Run(); err != nil {
		t.Skip("this machine makes no namespaces: ", err)
	}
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
