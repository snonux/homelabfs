//go:build linux

package csiintegration

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"git.buetow.org/homelabfs/internal/csidriver"
	"git.buetow.org/homelabfs/internal/csirecord"
)

// lab is one case's machinery. Every worker has a guest network namespace with
// the driver and the kernel's NFS client, joined to its host by a link of its own.
// Simplification: the hosts of all workers, and etcd, share one network
// namespace, each host with its own address.
//
// Two hosts of one volume have a directory each and replicate nothing. So a case
// with two workers shows who may use the volume, not what is in it.
type lab struct {
	t       *testing.T
	dir     string
	hosts   netns
	pki     *pki
	cluster csirecord.ID
	boot    csirecord.ID
	workers map[string]*worker

	mu    sync.Mutex
	procs []*proc
	last  string // the last finished step
	at    time.Time
}

// newLab makes the workers' links and the claim store.
func newLab(t *testing.T, workers ...string) *lab {
	t.Helper()
	if os.Getenv(envOn) != "1" {
		t.Skip("set HFS_CSI_NFS=1 (root and an NFS client; tools/integration/csi-nfs.sh)")
	}
	if name := missing(); name != "" {
		t.Skip("this machine lacks ", name)
	}
	machine := os.Getenv(envInside)
	if own, err := os.Readlink("/proc/self/ns/net"); err != nil || !strings.HasPrefix(machine, "net:[") || own == machine {
		t.Fatalf("not in namespaces of its own: network %q, the machine's %q, %v", own, machine, err)
	}
	if os.Getenv(envDaemon) == "" {
		t.Fatal("HFS_CSI_DAEMON must name a built cmd/homelabfs")
	}
	if cpu, err := os.ReadFile("/proc/cpuinfo"); os.Getenv(envHard) == "1" && (err != nil || !strings.Contains(string(cpu), " hypervisor")) {
		t.Fatal("hard mounts are only for a disposable VM, and this is none")
	}
	dir, err := os.MkdirTemp("/var/tmp", "hfs-csi-")
	must(t, err)
	l := &lab{t: t, dir: dir, workers: map[string]*worker{}, last: "start", at: time.Now()}
	t.Cleanup(l.cleanup)
	go l.watchdog()
	l.boot, err = csidriver.BootID()
	must(t, err)
	l.cluster = newID(t)
	l.makeKeys()
	l.hosts = newNetns(t)
	must(t, l.hosts.run("", "ip", "link", "set", "lo", "up"))
	l.startEtcd()
	for i, name := range workers {
		l.workers[name] = l.newWorker(name, i)
	}
	l.step("etcd and %d workers", len(workers))
	return l
}

// makeKeys makes the case's CA in the directory for every key of the case. That is
// a ramfs in the case's own mount namespace: it is never on a disk, and it ends with
// the case, however that ends. The run directory that a failed case leaves has no key.
func (l *lab) makeKeys() {
	l.t.Helper()
	must(l.t, os.Mkdir(l.path("keys"), 0o700))
	must(l.t, unix.Mount("hfs-csi-keys", l.path("keys"), "ramfs", unix.MS_NOSUID|unix.MS_NODEV|unix.MS_NOEXEC, "mode=700"))
	l.pki = newPKI(l.t, l.path("keys", "pki"))
}

func (l *lab) path(parts ...string) string {
	return filepath.Join(append([]string{l.dir}, parts...)...)
}

// step says that something was shown, and keeps the watchdog quiet.
func (l *lab) step(format string, args ...any) {
	l.t.Helper()
	text := fmt.Sprintf(format, args...)
	l.mu.Lock()
	took := time.Since(l.at)
	l.last, l.at = text, time.Now()
	l.mu.Unlock()
	l.t.Logf("shown (%.1f s): %s", took.Seconds(), text)
}

// watchdog ends a case that hangs. Once the servers are gone every call on a soft
// mount fails. A call on a hard one does not, so if the case still does not end this
// process does, and with it the namespaces: a wait for an NFS server can be killed.
func (l *lab) watchdog() {
	for stopped := false; ; time.Sleep(time.Second) {
		l.mu.Lock()
		last, idle, procs := l.last, time.Since(l.at), l.procs
		l.mu.Unlock()
		switch {
		case last == "":
			return
		case stopped && idle > 2*hung:
			fmt.Fprintf(os.Stderr, "WATCHDOG: still nothing since %q; this run ends\n", last)
			os.Exit(3)
		case !stopped && idle > hung:
			stopped = true
			fmt.Fprintf(os.Stderr, "WATCHDOG: nothing since %q; stopping the servers\n", last)
			for _, p := range procs {
				p.killAll()
			}
			l.t.Errorf("WATCHDOG: nothing for %s since %q", hung, last)
		}
	}
}

// end is the normal end of a case: everything stops as an operator would stop it,
// which the supervisors refuse while a stage is recorded.
func (l *lab) end() {
	l.t.Helper()
	for _, w := range l.workers {
		w.stopDriver(syscall.SIGTERM)
	}
	for _, w := range l.workers {
		for _, e := range w.exports {
			e.sup.signal(syscall.SIGTERM)
		}
		for _, e := range w.exports {
			if err := e.sup.wait(); err != nil {
				l.t.Errorf("the supervisor of %s at %s did not accept the stop: %v", e.name, w.name, err)
			}
		}
	}
	if left := nfsMounts(l.t); len(left) != 0 {
		l.t.Errorf("left behind: %+v", left)
	}
	l.step("the normal stop of everything; no NFS mount is left")
}

func (l *lab) cleanup() {
	l.mu.Lock()
	l.last = "" // the watchdog ends
	procs := l.procs
	l.mu.Unlock()
	if l.t.Failed() {
		l.unmountLeft()
	}
	for _, p := range procs {
		p.killAll()
	}
	if l.pki != nil {
		if err := unix.Unmount(l.path("keys"), 0); err != nil {
			l.t.Logf("the keys end with the mount namespace: umount: %v", err)
		}
	}
	if l.t.Failed() || os.Getenv(envKeep) == "1" {
		l.t.Logf("the run directory %s is kept, without its keys", l.dir)
		return
	}
	for _, m := range mounts(l.t) {
		if strings.HasPrefix(m.target, l.dir) {
			l.t.Errorf("%s is still mounted; the run directory %s is kept", m.target, l.dir)
			return
		}
	}
	if err := os.RemoveAll(l.dir); err != nil {
		l.t.Error(err)
	}
}

// unmountLeft tries a normal umount of what a failed case left, while its servers
// still run and have their keys. What stays ends with the mount namespace.
func (l *lab) unmountLeft() {
	left := mounts(l.t)
	for i := len(left) - 1; i >= 0; i-- {
		if m := left[i]; strings.HasPrefix(m.target, l.dir) && m.target != l.path("keys") {
			if out, err := exec.Command("timeout", "20", "umount", m.target).CombinedOutput(); err != nil {
				l.t.Logf("umount %s: %v: %s", m.target, err, out)
			}
		}
	}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// until repeats f until it returns nil, and fails the case after patience.
func (l *lab) until(what string, f func() error) {
	l.t.Helper()
	err := f()
	for deadline := time.Now().Add(patience); err != nil; err = f() {
		if l.t.Failed() || time.Now().After(deadline) {
			l.t.Fatalf("%s: %v", what, err)
		}
		time.Sleep(50 * time.Millisecond)
	}
}
