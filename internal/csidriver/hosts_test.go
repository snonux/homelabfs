//go:build linux

package csidriver

import (
	"context"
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
	claims := fakehost.Claims(r.t, volA, volB)
	a = &slowHost{Host: fakehost.New(r.t, claims, "r0", 3, hostAddr)}
	b = &slowHost{Host: fakehost.New(r.t, claims, "r0", 4, hostAddr)}
	both, err := NewHosts(map[csirecord.ID]Host{volA: a, volB: b})
	if err != nil {
		r.t.Fatal(err)
	}
	r.node.c.Host = both
	return a, b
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
	r.ok(r.unpublish(viewA, "pod-1"), r.unstage(viewA), r.unpublish(viewB, "pod-2"), r.unstage(viewB))
	if a.Current(volA) != nil || b.Current(volB) != nil {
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
