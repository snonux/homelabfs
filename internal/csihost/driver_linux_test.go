//go:build linux

package csihost

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"net/netip"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/csidriver"
	"git.buetow.org/homelabfs/internal/csidriver/fakehost"
	"git.buetow.org/homelabfs/internal/csidriver/walk"
	"git.buetow.org/homelabfs/internal/csihostapi"
	"git.buetow.org/homelabfs/internal/csirecord"
	"git.buetow.org/homelabfs/internal/nfsfront"
	"git.buetow.org/homelabfs/internal/nodemount"
	"git.buetow.org/homelabfs/internal/vfs"
)

// The real node service (internal/csidriver) over this backend, through its own
// random walks: lost and late requests, restarts of both, reboots.

// daemons is one worker's host: a daemon, so a Backend, for each volume.
type daemons struct {
	t    *testing.T
	byID map[csirecord.ID]*daemon
}

type daemon struct {
	*Backend
	disk        *vfs.Simulator
	config      Config // without what one lifetime owns
	incarnation csirecord.ID
	gone        byte // every guest boot below it has ended
	failDrops   int
}

// Current and Ended: every boot of the walk is a VM process of its own.
type bootLaunches struct {
	d    *daemon
	boot csirecord.ID // of the request that runs
}

func (l *bootLaunches) Current(context.Context) (string, error) {
	return fmt.Sprintf("%03d", l.boot[15]), nil
}
func (l *bootLaunches) Mine(string) bool                     { return true }
func (l *bootLaunches) Client(context.Context, string) error { return nil }
func (l *bootLaunches) Ended(_ context.Context, launch string) (bool, error) {
	return launch < fmt.Sprintf("%03d", l.d.gone), nil
}

func newDaemons(t *testing.T, claims *csirecord.MemoryClaims, worker int) *daemons {
	d := &daemons{t: t, byID: map[csirecord.ID]*daemon{}}
	for volume, view := range walk.OneView {
		disk, err := vfs.NewSimulator(vfs.Config{})
		if err != nil {
			t.Fatal(err)
		}
		name := fmt.Sprintf("r%d", worker)
		store := csirecord.ID{0: 1, 1: 7, 14: byte(worker), 15: volume[15]}
		if err := csirecord.Create(t.Context(), disk, fakehost.ID(1), store, name); err != nil {
			t.Fatal(err)
		}
		x := &daemon{disk: disk, incarnation: csirecord.ID{0: 1, 1: 8, 14: byte(worker), 15: volume[15]}}
		x.config = Config{Volume: volume, View: view, Worker: name, Closure: strings.Repeat("ab", 32), Claims: claims,
			Export: netip.MustParseAddrPort(fmt.Sprintf("10.9.0.1:%d", fakehost.Port+int(volume[15])-10)), RootFileID: fakehost.FileID,
			Health: func() Health { return Serving }, Stop: csihostapi.StopUnknown, Launches: &bootLaunches{d: x}, Retry: time.Second,
			Drop: func(context.Context) error {
				if x.failDrops > 0 {
					x.failDrops--
					return errors.New("not dropped")
				}
				return nil
			}}
		d.byID[volume] = x
	}
	d.Restart()
	return d
}

func (d *daemons) Restart() {
	for _, x := range d.byID {
		x.incarnation[2]++
		c := x.config
		var err error
		if c.Records, err = csirecord.Open(context.Background(), x.disk, c.Claims, x.incarnation); err != nil {
			d.t.Fatal(err)
		}
		c.Gate, c.Authority = &Gate{}, nfsfront.NewAuthority()
		if c.Boots, err = OpenBoots(context.Background(), x.disk); err != nil {
			d.t.Fatal(err)
		}
		if x.Backend, err = New(c); err != nil {
			d.t.Fatal(err)
		}
		x.look()
	}
}

// look is one pass of Run.
func (x *daemon) look() { _ = x.step(func() error { return x.settle(context.Background()) }) }

func (d *daemons) Transition() {
	for _, x := range d.byID {
		x.look()
		if err := x.step(func() error {
			if s, ok := x.current(); !ok || s.State != csirecord.Staged {
				return nil
			}
			return errors.Join(x.move(context.Background()), x.serve())
		}); err != nil {
			d.t.Fatal(err)
		}
	}
}

func (d *daemons) EndOtherBoots(boot csirecord.ID) {
	for _, x := range d.byID {
		x.gone = boot[15]
		for range 2 { // a revocation can fail once
			x.look()
		}
	}
}

func (d *daemons) Interrupt() {
	for _, x := range d.byID {
		x.failDrops = 1
	}
}

func (d *daemons) Current(volume csirecord.ID) *csirecord.Stage {
	if s, ok := d.byID[volume].current(); ok {
		return &s
	}
	return nil
}

func (d *daemons) Status(ctx context.Context, volume csirecord.ID, view string) (csihostapi.StatusResult, error) {
	d.byID[volume].look()
	return d.byID[volume].Status(ctx, volume, view)
}

func (d *daemons) Stage(ctx context.Context, r csirecord.StageRequest) (csihostapi.StageResult, error) {
	d.byID[r.Volume].c.Launches.(*bootLaunches).boot = r.Boot
	return d.byID[r.Volume].Stage(ctx, r)
}

func (d *daemons) Unstage(ctx context.Context, r csirecord.StageRef, a csirecord.Authority) error {
	return d.byID[r.Volume].Unstage(ctx, r, a)
}

func (d *daemons) Publish(ctx context.Context, r csirecord.PublishRequest) (uint64, error) {
	return d.byID[r.Volume].Publish(ctx, r)
}

func (d *daemons) Unpublish(ctx context.Context, r csirecord.PublishRequest, g uint64) error {
	return d.byID[r.Volume].Unpublish(ctx, r, g)
}

func (d *daemons) Claim(ctx context.Context, volume csirecord.ID) (csirecord.Claim, error) {
	return d.byID[volume].Claim(ctx, volume)
}

// standInGuest is the driver's own stand-in for the mount library.
type standInGuest struct{ *fakehost.Guest }

func (g standInGuest) Open(csidriver.Export) csidriver.Mounts { return g.Guest }
func (g standInGuest) Mounts() (out []string) {
	for target := range g.Mounted {
		out = append(out, target)
	}
	return out
}
func (g standInGuest) Break(r *rand.Rand) {
	err := &nodemount.Error{Code: nodemount.CodeInternal, Reason: "record-write"}
	*[]*error{&g.MountErr, &g.RefuseErr, &g.UmountErr, &g.LostErr}[r.IntN(4)] = err
}
func (g standInGuest) Heal() { g.MountErr, g.RefuseErr, g.UmountErr, g.LostErr = nil, nil, nil, nil }

// TestDriverWalks. HFS_CSI_WALKS=20000 searches longer.
func TestDriverWalks(t *testing.T) {
	dir := t.TempDir()
	walk.Many(t, 1000, 20*time.Second, func(t *testing.T, seed uint64) map[string]int {
		return walk.Run(t, seed, 60, walk.Setup{Server: netip.MustParseAddr("10.9.0.1"), Dir: filepath.Join(dir, fmt.Sprint(seed)),
			Guests: [2]walk.Guest{standInGuest{fakehost.NewGuest()}, standInGuest{fakehost.NewGuest()}},
			Daemon: func(claims *csirecord.MemoryClaims, worker int) fakehost.Daemon { return newDaemons(t, claims, worker) }})
	})
}
