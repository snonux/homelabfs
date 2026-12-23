//go:build linux

package csiintegration

import (
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

// netns is a network namespace without a name: it ends with the last process and
// file that use it.
type netns struct{ fd int }

func newNetns(t *testing.T) netns {
	t.Helper()
	n := netns{-1}
	err := onThread(func() (err error) {
		if err := unix.Unshare(unix.CLONE_NEWNET); err != nil {
			return err
		}
		n.fd, err = unix.Open("/proc/thread-self/ns/net", unix.O_RDONLY|unix.O_CLOEXEC, 0)
		return err
	})
	must(t, err)
	t.Cleanup(func() { _ = unix.Close(n.fd) })
	return n
}

// onThread runs f on a thread that ends with it, so f may change its namespace.
func onThread(f func() error) error {
	done := make(chan error, 1)
	go func() {
		runtime.LockOSThread() // and never unlock
		done <- f()
	}()
	return <-done
}

// do runs f in the namespace. A process that f starts stays in it, and so does a
// socket that f opens.
func (n netns) do(f func() error) error {
	return onThread(func() error {
		if err := unix.Setns(n.fd, unix.CLONE_NEWNET); err != nil {
			return err
		}
		return f()
	})
}

// run runs one command in the namespace.
func (n netns) run(stdin string, argv ...string) error {
	return n.do(func() error {
		c := exec.Command(argv[0], argv[1:]...)
		c.Stdin = strings.NewReader(stdin)
		if out, err := c.CombinedOutput(); err != nil {
			return fmt.Errorf("%q: %w: %s", argv, err, out)
		}
		return nil
	})
}

const guestLink = "hostonly0"

// join makes the host-only link between a guest and its host, with the
// specification's filter rules on the guest's side.
func join(t *testing.T, guest, hosts netns, link, guestAddr, hostAddr string) {
	t.Helper()
	peer := fmt.Sprintf("/proc/%d/fd/%d", os.Getpid(), hosts.fd)
	must(t, guest.run("", "ip", "link", "add", guestLink, "type", "veth", "peer", "name", link, "netns", peer))
	must(t, guest.run("", "ip", "address", "add", guestAddr+"/24", "dev", guestLink))
	must(t, guest.run("", "ip", "link", "set", guestLink, "up"))
	must(t, hosts.run("", "ip", "address", "add", hostAddr+"/24", "dev", link))
	must(t, hosts.run("", "ip", "link", "set", link, "up"))
	must(t, guest.run(filterRules(t, guestAddr, hostAddr), "/usr/sbin/nft", "-f", "-"))
}

// filterRules are the rules of docs/spec/CSI-deployment.md, which the driver
// demands. HFS_CSI_SPEC names the file where the source tree is not there.
func filterRules(t *testing.T, guest, host string) string {
	t.Helper()
	name := os.Getenv("HFS_CSI_SPEC")
	if name == "" {
		name = "../../docs/spec/CSI-deployment.md"
	}
	raw, err := os.ReadFile(name)
	must(t, err)
	_, rest, ok := strings.Cut(string(raw), "```text guest-filter\n")
	block, _, closed := strings.Cut(rest, "```")
	if !ok || !closed {
		t.Fatal("no block with the rules in ", name)
	}
	network := host[:strings.LastIndex(host, ".")] + ".0/24"
	return strings.NewReplacer("INTERFACE", guestLink, "NETWORK", network, "HOST", host, "GUEST", guest).Replace(block)
}

// cut drops every packet to one port at the hosts, as a server that is there but
// does not answer; mend takes it back.
func (l *lab) cut(port int) (mend func()) {
	l.t.Helper()
	must(l.t, l.hosts.run(fmt.Sprintf("table ip cut {\nchain in {\ntype filter hook input priority 0;\ntcp dport %d drop\n}\n}\n", port), "/usr/sbin/nft", "-f", "-"))
	return func() {
		l.t.Helper()
		must(l.t, l.hosts.run("", "/usr/sbin/nft", "delete", "table", "ip", "cut"))
	}
}
