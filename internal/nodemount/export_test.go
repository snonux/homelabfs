//go:build linux

package nodemount

import (
	"io"
	"log/slog"
	"math/rand/v2"
	"net/netip"
	"os"
	"testing"
	"time"
)

// FakeGuest gives the fake kernel to csidriver_test.go, which cannot be in this
// package because csidriver imports it.
type FakeGuest struct{ k *fakeKernel }

func NewFakeGuest(t *testing.T) FakeGuest { return FakeGuest{newKernel(t)} }

func (g FakeGuest) Open(t *testing.T, dir string, server netip.Addr, export Export, observe func(Record, Wait)) *Manager {
	t.Helper()
	m, err := open(Config{StateDir: dir, Server: server, Export: export, Observe: observe, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}, g.k.system(), g.k)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

// Busy lets the next n umounts answer EBUSY.
func (g FakeGuest) Busy(n int) { g.k.set(func() { g.k.umounts = busySteps(n) }) }

// LatePage keeps the superblock of the server's export after its umount.
func (g FakeGuest) LatePage(server netip.Addr, late bool) {
	g.k.set(func() {
		g.k.alive = nil
		if late {
			g.k.alive = []superblock{{server, port}}
		}
	})
}

// HoldMount lets the next mount command run until release is called.
func (g FakeGuest) HoldMount() (release func()) {
	hold := make(chan struct{})
	g.k.set(func() { g.k.mounting = []step{{hold: hold}} })
	return func() { close(hold) }
}

// Commands returns the number of commands and the mounts that are left.
func (g FakeGuest) Commands() (commands, mounts int) {
	g.k.set(func() { commands, mounts = len(g.k.argv), len(g.k.table) })
	return commands, mounts
}

// NoSync makes every sync of a record succeed without one.
func NoSync(t *testing.T) {
	old := fsync
	fsync = func(*os.File) error { return nil }
	t.Cleanup(func() { fsync = old })
}

// Mounts lists the mounted targets of the root namespace.
func (g FakeGuest) Mounts() (out []string) {
	g.k.set(func() {
		for _, e := range g.k.table {
			out = append(out, e.Target)
		}
	})
	return out
}

// Break lets one of the next commands go wrong.
func (g FakeGuest) Break(r *rand.Rand, server netip.Addr) {
	kind, long := r.IntN(6), time.Duration(5+r.IntN(40))*time.Second
	g.k.set(func() {
		switch kind {
		case 0:
			g.k.mounting = []step{{code: 32, out: "mount.nfs: failed"}}
		case 1:
			g.k.mounting = []step{{took: long}}
		case 2:
			g.k.umounts = busySteps(1 + r.IntN(3))
		case 3:
			g.k.umounts = []step{{took: long}}
		case 4:
			g.k.alive = []superblock{{server, port}}
		case 5:
			g.k.alive = nil
		}
	})
}

// Heal takes back what Break did.
func (g FakeGuest) Heal() { g.k.set(func() { g.k.mounting, g.k.umounts, g.k.alive = nil, nil, nil }) }

// Reboot ends every mount and command and starts the next boot.
func (g FakeGuest) Reboot() {
	time.Sleep(time.Minute) // commands that run end first: the fake cannot cut them off
	g.k.set(func() { g.k.table, g.k.other, g.k.alive, g.k.boot = nil, nil, nil, g.k.boot+"+" })
}
