//go:build linux

package csidriver_test

import (
	"fmt"
	"math/rand/v2"
	"net/netip"
	"path/filepath"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/csidriver"
	"git.buetow.org/homelabfs/internal/csidriver/fakehost"
	"git.buetow.org/homelabfs/internal/csidriver/walk"
	"git.buetow.org/homelabfs/internal/nodemount"
)

type standIn struct{ *fakehost.Guest }

func (g standIn) Open(csidriver.Export) csidriver.Mounts { return g.Guest }
func (g standIn) Reboot()                                { g.Guest.Reboot() }

func (g standIn) Mounts() (out []string) {
	for target := range g.Mounted {
		out = append(out, target)
	}
	return out
}

func (g standIn) Break(r *rand.Rand) {
	fault := func(c nodemount.Code, reason string) error { return &nodemount.Error{Code: c, Reason: reason} }
	switch r.IntN(6) {
	case 0:
		g.MountErr = fault(nodemount.CodeInternal, "mount-failed")
	case 1:
		g.RefuseErr = fault(nodemount.CodeInternal, "record-write")
	case 2:
		g.RefuseErr = fault(nodemount.CodeRefused, "target-directory")
	case 3:
		g.UmountErr = fault(nodemount.CodeInternal, "umount-busy")
	case 4:
		g.UmountErr = fault(nodemount.CodeUnavailable, "superblock-alive")
	case 5:
		g.LostErr = fault(nodemount.CodeInternal, "record-write")
	}
}

func (g standIn) Heal() { g.MountErr, g.RefuseErr, g.UmountErr, g.LostErr = nil, nil, nil, nil }

// TestNodeRandomWalks: the seeds are fixed; a slow machine makes fewer of them.
// HFS_CSI_WALKS=20000 searches longer.
func TestNodeRandomWalks(t *testing.T) {
	csidriver.NoSync(t)
	dir := t.TempDir()
	walk.Many(t, 1000, 20*time.Second, func(t *testing.T, seed uint64) map[string]int {
		return walk.Run(t, seed, 60, walk.Setup{Server: netip.MustParseAddr("10.9.0.1"), Dir: filepath.Join(dir, fmt.Sprint(seed)),
			Guests: [2]walk.Guest{standIn{fakehost.NewGuest()}, standIn{fakehost.NewGuest()}}})
	})
}
