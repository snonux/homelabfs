//go:build linux

package csidriver

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"google.golang.org/grpc/codes"

	"git.buetow.org/homelabfs/internal/csidriver/fakehost"
	"git.buetow.org/homelabfs/internal/csihostapi"
	"git.buetow.org/homelabfs/internal/csirecord"
)

// slowHost is a host API that can stop answering: a call then lasts as long as its
// caller waits, and no longer than the client's own limit.
type slowHost struct {
	*fakehost.Host
	silent atomic.Bool
	asked  atomic.Int32
	// unstage, if set, is how long an Unstage takes. It then fails, as with a claim
	// store that the daemon does not reach. Every Status is still answered at once.
	unstage time.Duration
}

func (h *slowHost) Unstage(ctx context.Context, r csihostapi.UnstageRequest) error {
	if h.unstage == 0 {
		return h.Host.Unstage(ctx, r)
	}
	select {
	case <-ctx.Done():
		return &csihostapi.Error{Code: csihostapi.CodeDeadline, Reason: "host-deadline"}
	case <-time.After(h.unstage):
		return &csihostapi.Error{Code: csihostapi.CodeUnavailable, Reason: "claim-store-unavailable"}
	}
}

func (h *slowHost) Status(ctx context.Context, volume csirecord.ID, name string) (csihostapi.StatusResult, error) {
	h.asked.Add(1)
	if h.silent.Load() {
		select {
		case <-ctx.Done():
		case <-time.After(45 * time.Second):
		}
		return csihostapi.StatusResult{}, &csihostapi.Error{Code: csihostapi.CodeDeadline, Reason: "host-deadline"}
	}
	return h.Host.Status(ctx, volume, name)
}

// twoAPIs gives the rig's node an API for each of its two volumes.
func twoAPIs(r *rig) (a, b *slowHost) {
	r.t.Helper()
	apis := severalAPIs(r, volA, volB)
	return apis[0], apis[1]
}

func severalAPIs(r *rig, volumes ...csirecord.ID) (apis []*slowHost) {
	r.t.Helper()
	claims, by := fakehost.Claims(r.t, volumes...), map[csirecord.ID]Host{}
	for i, v := range volumes {
		apis = append(apis, &slowHost{Host: fakehost.New(r.t, claims, "r0", byte(3+i), hostAddr)})
		by[v] = apis[i]
	}
	hosts, err := NewHosts(by)
	if err != nil {
		r.t.Fatal(err)
	}
	clear(by) // the caller's map is not used later
	r.node.c.Host = hosts
	return apis
}

// leftover leaves a stage at the API that no record of the guest explains.
func (r *rig) leftover(h *slowHost, v view) {
	r.t.Helper()
	h.Fail(csihostapi.OpStage, fakehost.Reply)
	r.want(r.stage(v), codes.Unavailable, "host-unreachable")
}

// took is how long a call waits.
func (r *rig) took(call func() error) time.Duration {
	r.t.Helper()
	start := time.Now()
	r.ok(call())
	return time.Since(start)
}

// Every operation goes to the API of its volume and to no other.
func TestHostsVolumeChooses(t *testing.T) {
	r := newRig(t)
	a, b := twoAPIs(r)
	r.ok(r.stage(viewA), r.publish(viewA, "pod-1"))
	if a.Current(volA) == nil || b.asked.Load() != 0 || len(b.Calls()) != 0 {
		t.Fatal("the other API was asked")
	}
	r.ok(r.stage(viewB), r.publish(viewB, "pod-2"))
	if a.Current(volB) != nil || b.Current(volA) != nil || b.Current(volB) == nil {
		t.Fatal("a stage at the wrong API")
	}
	a.Calls()
	b.Calls()
	asked := b.asked.Load()
	r.ok(r.unpublish(viewA, "pod-1"), r.unstage(viewA))
	if len(a.Calls()) != 2 || len(b.Calls()) != 0 || b.asked.Load() != asked {
		t.Fatal("the end of the one volume was sent to the other API")
	}
	r.ok(r.unpublish(viewB, "pod-2"), r.unstage(viewB))
	if len(a.Calls()) != 0 || a.Current(volA) != nil || b.Current(volB) != nil {
		t.Fatal("a stage is left")
	}
}

// No API is asked for a volume that none is named for.
func TestHostsUnknownVolume(t *testing.T) {
	r := newRig(t)
	a, b := twoAPIs(r)
	other := view{fakehost.ID(12), "music-writer"}
	r.want(r.stage(other), codes.NotFound, "view-not-allowed")
	r.want(r.unstage(other), codes.NotFound, "view-not-allowed")
	h := r.node.c.Host
	_, stage := h.Stage(t.Context(), csirecord.StageRequest{Volume: other.Volume})
	_, publish := h.Publish(t.Context(), csirecord.PublishRequest{StageRef: csirecord.StageRef{Volume: other.Volume}})
	for _, err := range []error{stage, publish, h.Unstage(t.Context(), csihostapi.UnstageRequest{StageRef: csirecord.StageRef{Volume: other.Volume}}),
		h.Unpublish(t.Context(), csihostapi.UnpublishRequest{PublishRequest: csirecord.PublishRequest{StageRef: csirecord.StageRef{Volume: other.Volume}}})} {
		r.want(statusOf(err), codes.NotFound, "view-not-allowed")
	}
	if a.asked.Load()+b.asked.Load() != 0 || len(a.Calls())+len(b.Calls()) != 0 || len(r.guest.Mounted) != 0 {
		t.Fatal("an API was asked, or something is mounted")
	}
	for name, by := range map[string]map[csirecord.ID]Host{"none": {}, "no volume": {csirecord.ID{}: a}, "no API": {volA: nil}} {
		if _, err := NewHosts(by); err == nil {
			t.Error("accepted:", name)
		}
	}
}

// The API of one volume is silent and a stage there waits for its end. Calls for the
// other volume lose the time of one look a minute, however often their own API
// answers, and leftovers at that one are still ended.
func TestHostsSilenceIsOneAPIs(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t)
		a, b := twoAPIs(r)
		a.Fail(csihostapi.OpStage, fakehost.Reply)
		r.want(r.stage(viewA), codes.Unavailable, "host-unreachable")
		a.silent.Store(true)
		took := func(f func() error) time.Duration {
			t.Helper()
			start := time.Now()
			r.ok(f())
			return time.Since(start)
		}
		if d := took(func() error { return r.stage(viewB) }); d > lookTimeout {
			t.Fatalf("the first call for the other volume took %s", d)
		}
		for range 3 {
			if d := took(func() error { return r.publish(viewB, "pod-1") }) + took(func() error { return r.unpublish(viewB, "pod-1") }); d != 0 {
				t.Fatalf("calls for the other volume waited %s for the silent API", d)
			}
		}
		r.ok(r.unstage(viewB))
		// Another view of the answering API has a stage that nobody here knows of.
		left := view{volB, "sync-state"}
		b.Fail(csihostapi.OpStage, fakehost.Reply)
		r.want(r.stage(left), codes.Unavailable, "host-unreachable")
		r.ok(r.unstage(viewB))
		if b.Current(volB) != nil {
			t.Fatal("the silent API keeps the look from the other one")
		}
		// Nobody calls for the first volume again, and yet its stage is ended.
		a.silent.Store(false)
		time.Sleep(lookPause)
		r.ok(r.unstage(viewB))
		if a.Current(volA) != nil {
			t.Fatal("the stage at the API that was silent is left for good")
		}
	})
}

// An API that answers every Status and is slow with the rest holds up calls for the
// other volume once a minute too, also if its own volume's calls go on meanwhile.
// Those look at it each time.
func TestHostsSlowAPI(t *testing.T) {
	for name, x := range map[string]struct {
		unstage, first time.Duration
		own            bool
	}{"answers late": {3 * time.Second, 3 * time.Second, false}, "no answer": {time.Hour, lookTimeout, false}, "with calls of its own": {time.Hour, lookTimeout, true}} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				r := newRig(t)
				a, _ := twoAPIs(r)
				r.leftover(a, viewA)
				a.unstage = x.unstage
				if x.unstage < lookTimeout { // a slow call of its own starts no pause
					r.want(r.unstage(viewA), codes.Unavailable, "claim-store-unavailable")
				}
				for i, want := range []time.Duration{x.first, 0, 0, 0, 0, 0} {
					if x.own {
						if _, err := r.node.status(t.Context(), viewA); err != nil {
							t.Fatal(err)
						}
					}
					if d := r.took(func() error { return r.unstage(viewB) }); d != want {
						t.Fatalf("call %d for the other volume waited %s, want %s", i+1, d, want)
					}
				}
				a.unstage = 0
				r.ok(r.unstage(viewA))
				if a.Current(volA) != nil {
					t.Fatal("the volume's own call did not end its leftover")
				}
			})
		})
	}
}

// Several silent APIs cost no more than one, although each stops at another time.
func TestHostsSilenceIsShared(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t)
		others := []csirecord.ID{volA, fakehost.ID(12), fakehost.ID(13), fakehost.ID(14)}
		apis := severalAPIs(r, append([]csirecord.ID{volB}, others...)...)
		for i, v := range others {
			r.leftover(apis[i+1], view{v, "music-writer"})
			apis[i+1].unstage = time.Nanosecond // it fails, so the leftover stays
			time.AfterFunc(time.Duration(i)*15*time.Second, func() { apis[i+1].silent.Store(true) })
		}
		var waited time.Duration
		for start := time.Now(); time.Since(start) < 5*time.Minute; time.Sleep(time.Second) {
			waited += r.took(func() error { return r.unstage(viewB) })
		}
		if most := 6 * (lookTimeout + time.Second); waited > most {
			t.Fatalf("%s lost in five minutes, more than %s", waited, most)
		}
	})
}

// No API's look waits for that at another one: in turn, the second would find
// nothing left of the time that they share.
func TestHostsLookedAtSideBySide(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t)
		a, b := twoAPIs(r)
		r.leftover(a, viewA)
		a.unstage = time.Nanosecond // it fails, so the leftover stays
		r.leftover(b, viewB)
		a.unstage, b.unstage = 4*time.Second, 4*time.Second
		start := time.Now()
		r.node.lookAgain(t.Context(), csirecord.ID{})
		if d := time.Since(start); d != 4*time.Second {
			t.Fatalf("two looks of 4 s took %s", d)
		}
	})
}

// The same for a stage whose answer was lost: nothing was ever mounted, but the host
// holds the stage and the claim.
func TestHostsWithoutANeverMountedVolume(t *testing.T) {
	r := newRig(t)
	a, b := twoAPIs(r)
	r.leftover(a, viewA)
	hosts, err := NewHosts(map[csirecord.ID]Host{volB: b})
	r.ok(err)
	var log bytes.Buffer
	c := r.node.c
	c.Host, c.Log = hosts, slog.New(slog.NewTextHandler(&log, nil))
	_, err = NewNode(c)
	r.ok(err)
	if a.Current(volA) == nil || !strings.Contains(log.String(), "level=WARN") || !strings.Contains(log.String(), volA.String()) {
		t.Fatalf("log %q", log.String())
	}
}

// A driver that starts without the API of a volume that is still mounted says so.
// With the API back the volume is ended as usual.
func TestHostsWithoutAMountedVolume(t *testing.T) {
	r := newRig(t)
	twoAPIs(r)
	all := r.node.c.Host.(*Hosts)
	r.ok(r.stage(viewA), r.publish(viewA, "pod-1"), r.stage(viewB), r.unstage(viewB))
	start := func(by map[csirecord.ID]Host) string {
		hosts, err := NewHosts(by)
		r.ok(err)
		var log bytes.Buffer
		c := r.node.c
		c.Host, c.Log = hosts, slog.New(slog.NewTextHandler(&log, nil))
		r.node, err = NewNode(c)
		r.ok(err)
		return log.String()
	}
	if log := start(map[csirecord.ID]Host{fakehost.ID(12): all.by[volB]}); !strings.Contains(log, "level=WARN") || !strings.Contains(log, volA.String()) || strings.Contains(log, volB.String()) {
		t.Fatalf("log %q", log)
	}
	r.want(r.unpublish(viewA, "pod-1"), codes.NotFound, "view-not-allowed")
	if !r.guest.Mounted[r.staging(viewA)] {
		t.Fatal("the volume was unmounted without its API")
	}
	if log := start(all.by); log != "" {
		t.Fatalf("log %q", log)
	}
	r.ok(r.unpublish(viewA, "pod-1"), r.unstage(viewA))
	if len(r.guest.Mounted) != 0 {
		t.Fatal(r.guest.Mounted)
	}
}

// Its own calls wait for the silent API, and calls for the other volume that run at
// the same time do not.
func TestHostsSilentCallBlocksNoOther(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t)
		a, _ := twoAPIs(r)
		a.silent.Store(true)
		done := make(chan error, 1)
		go func() { done <- r.stage(viewA) }()
		synctest.Wait()
		start := time.Now()
		r.ok(r.stage(viewB), r.publish(viewB, "pod-1"), r.unpublish(viewB, "pod-1"), r.unstage(viewB))
		if d := time.Since(start); d != 0 {
			t.Fatalf("the other volume waited %s", d)
		}
		r.want(<-done, codes.DeadlineExceeded, "host-deadline")
	})
}

// With one API nothing asks it again after a silence until it has answered a call,
// however long that takes. That is the behaviour from before there could be several.
func TestOneHostStaysSilent(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t)
		h := &slowHost{Host: r.host}
		r.node.c.Host = h
		r.host.Fail(csihostapi.OpStage, fakehost.Reply)
		r.want(r.stage(viewA), codes.Unavailable, "host-unreachable")
		h.silent.Store(true)
		r.node.lookAgain(t.Context(), csirecord.ID{})
		asked := h.asked.Load()
		time.Sleep(time.Hour)
		r.node.lookAgain(t.Context(), csirecord.ID{})
		if h.asked.Load() != asked {
			t.Fatal("a look at the silent host")
		}
		h.silent.Store(false)
		r.ok(r.unstage(viewB))
		r.ok(r.unstage(viewB))
		r.clean(viewA)
	})
}
