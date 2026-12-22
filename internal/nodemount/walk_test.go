//go:build linux

package nodemount_test

import (
	"fmt"
	"math/rand/v2"
	"net/netip"
	"os"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"

	"git.buetow.org/homelabfs/internal/csidriver"
	"git.buetow.org/homelabfs/internal/csidriver/walk"
	"git.buetow.org/homelabfs/internal/nodemount"
)

var walkServer = netip.MustParseAddr("10.9.0.1")

// realGuest is the real library over the fake kernel.
type realGuest struct {
	nodemount.FakeGuest
	t   *testing.T
	dir string
	m   *nodemount.Manager
}

func (g *realGuest) Open(e csidriver.Export) csidriver.Mounts {
	g.t.Helper()
	if g.m != nil {
		if err := g.m.Close(); err != nil {
			g.t.Fatal(err)
		}
	}
	g.m = g.FakeGuest.Open(g.t, g.dir, walkServer, e, nil)
	return g.m
}

func (g *realGuest) Break(r *rand.Rand) { g.FakeGuest.Break(r, walkServer) }

// TestCSINodeRandomWalks: csidriver's walks over the real library, with commands
// that block, busy umounts and late pages.
func TestCSINodeRandomWalks(t *testing.T) {
	nodemount.NoSync(t)
	dir := t.TempDir()
	walk.Many(t, 300, 20*time.Second, func(t *testing.T, seed uint64) (done map[string]int) {
		synctest.Test(t, func(t *testing.T) {
			defer time.Sleep(time.Hour) // of fake time: commands that still run end
			var guests [2]walk.Guest
			for i := range guests {
				g := &realGuest{FakeGuest: nodemount.NewFakeGuest(t), t: t, dir: filepath.Join(dir, fmt.Sprint(seed, "-", i))}
				if err := os.Mkdir(g.dir, 0o700); err != nil {
					t.Fatal(err)
				}
				guests[i] = g
			}
			done = walk.Run(t, seed, 50, walk.Setup{Server: walkServer, Dir: filepath.Join(dir, fmt.Sprint(seed)), Guests: guests})
		})
		return done
	})
}
