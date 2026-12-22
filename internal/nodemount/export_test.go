//go:build linux

package nodemount

import (
	"io"
	"log/slog"
	"net/netip"
	"testing"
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
