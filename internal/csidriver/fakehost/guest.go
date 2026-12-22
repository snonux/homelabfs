//go:build linux

package fakehost

import (
	"context"
	"os"
	"sync"

	"git.buetow.org/homelabfs/internal/nodemount"
)

// Guest stands for the mount library: its records and the guest's mounts, with
// the library's refusals but without children, clocks or a kernel. The library
// itself runs under the node service in internal/nodemount/csidriver_test.go.
type Guest struct {
	mu        sync.Mutex
	Known     map[string]nodemount.Record
	Mounted   map[string]bool
	Leaked    bool  // a mount of the host that no record explains
	MountErr  error // the next mount fails with it
	RefuseErr error // the next mount is refused with it before it is recorded
	UmountErr error // the next unmount fails with it, after Retiring is recorded
	LostErr   error // the next unmount took effect; the caller sees an error
	Made      int   // mounts
}

// NewGuest makes an empty guest.
func NewGuest() *Guest {
	return &Guest{Known: map[string]nodemount.Record{}, Mounted: map[string]bool{}}
}

func refuse(code nodemount.Code, reason string) error {
	return &nodemount.Error{Code: code, Reason: reason}
}

func take(err *error) error { e := *err; *err = nil; return e }

func (g *Guest) attach(want nodemount.Record) (nodemount.Record, error) {
	r, known := g.Known[want.Target]
	retired := r.Phase == nodemount.PhaseUnmounted || r.Phase == nodemount.PhaseRebooted
	older := func(a, b nodemount.Identity) bool {
		return a.Stage < b.Stage || a.Stage == b.Stage && a.Publication < b.Publication
	}
	switch {
	case !known || retired && older(r.ID, want.ID):
	case retired || older(want.ID, r.ID):
		return r, refuse(nodemount.CodeRefused, "stale-generation")
	case r.ID != want.ID:
		return r, refuse(nodemount.CodeUnavailable, "older-mount")
	case r.Phase == nodemount.PhaseUnmounting:
		return r, refuse(nodemount.CodeUnavailable, "unmounting")
	case r.Phase == nodemount.PhaseMounted && r.ReadOnly != want.ReadOnly:
		return r, refuse(nodemount.CodeRefused, "target-conflict")
	case r.Phase == nodemount.PhaseMounted && !g.Mounted[want.Target]:
		return r, refuse(nodemount.CodeRefused, "mount-gone")
	case r.Phase == nodemount.PhaseMounted:
		return r, nil
	}
	if g.Mounted[want.Target] {
		return r, refuse(nodemount.CodeRefused, "unknown-mount")
	}
	if err := take(&g.RefuseErr); err != nil {
		return r, err
	}
	want.Phase = nodemount.PhaseFailed
	g.Known[want.Target] = want
	if err := take(&g.MountErr); err != nil {
		return want, err
	}
	if err := os.MkdirAll(want.Target, 0o755); err != nil {
		return want, err
	}
	want.Phase = nodemount.PhaseMounted
	g.Known[want.Target], g.Mounted[want.Target] = want, true
	g.Made++
	return want, nil
}

// Stage implements csidriver.Mounts.
func (g *Guest) Stage(_ context.Context, q nodemount.StageRequest) (nodemount.Record, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.attach(nodemount.Record{ID: q.ID, Target: q.Target, Port: q.Port, ReadOnly: q.ReadOnly, FileID: q.FileID})
}

// Publish implements csidriver.Mounts.
func (g *Guest) Publish(_ context.Context, q nodemount.PublishRequest) (nodemount.Record, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.attach(nodemount.Record{ID: q.ID, Target: q.Target, Staged: q.Staged, ReadOnly: q.ReadOnly})
}

// Unmount implements csidriver.Mounts.
func (g *Guest) Unmount(_ context.Context, target string, id nodemount.Identity) (nodemount.Record, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	r, known := g.Known[target]
	switch {
	case !known && g.Mounted[target]:
		return r, refuse(nodemount.CodeRefused, "unknown-mount")
	case !known:
		return r, refuse(nodemount.CodeRefused, "no-record")
	case r.ID != id:
		return r, refuse(nodemount.CodeRefused, "test: another generation")
	case r.Phase == nodemount.PhaseUnmounted || r.Phase == nodemount.PhaseRebooted:
		return r, nil
	}
	for _, o := range g.Known {
		if o.Staged == target && o.Holds() {
			return r, refuse(nodemount.CodeRefused, "live-publications")
		}
	}
	r.Phase, r.Retiring = nodemount.PhaseUnmounting, true
	g.Known[target] = r
	if err := take(&g.UmountErr); err != nil {
		return r, err
	}
	r.Phase = nodemount.PhaseUnmounted
	g.Known[target] = r
	delete(g.Mounted, target)
	return r, take(&g.LostErr)
}

// Lookup implements csidriver.Mounts.
func (g *Guest) Lookup(target string) (nodemount.Record, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	r, ok := g.Known[target]
	return r, ok
}

// Records implements csidriver.Mounts.
func (g *Guest) Records() []nodemount.Record {
	g.mu.Lock()
	defer g.mu.Unlock()
	var out []nodemount.Record
	for _, r := range g.Known {
		out = append(out, r)
	}
	return out
}

// Clear implements csidriver.Mounts.
func (g *Guest) Clear(volume, name string) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	for _, r := range g.Known {
		if r.ID.Volume == volume && r.ID.View == name && r.Holds() {
			return refuse(nodemount.CodeUnavailable, "older-mount")
		}
	}
	if g.Leaked {
		return refuse(nodemount.CodeUnavailable, "older-mount")
	}
	return nil
}

// Reboot ends every mount, as the library records it for the next boot.
func (g *Guest) Reboot() {
	g.Mounted = map[string]bool{}
	for t, r := range g.Known {
		if r.Phase != nodemount.PhaseUnmounted {
			r.Phase = nodemount.PhaseRebooted
			g.Known[t] = r
		}
	}
}
