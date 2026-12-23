package csihost

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/csihostapi"
	"git.buetow.org/homelabfs/internal/csirecord"
	"git.buetow.org/homelabfs/internal/nfsfront"
	"git.buetow.org/homelabfs/internal/vfs"
)

// TestLifecycle: the export serves exactly while a complete stage exists, and
// is revoked, closed and without references before the claim is released.
func TestLifecycle(t *testing.T) {
	h := newHost(t)
	h.want("before the first look", csihostapi.ReasonUnverified, csihostapi.AnswerWaiting)
	h.mustSettle()
	first := h.want("no stage", "", csihostapi.AnswerRefusing)
	s := h.mustStage(boot1)
	if again := h.mustStage(boot1); again != s {
		t.Fatal("a repeated Stage returned", again, "after", s)
	}
	h.want("staged", "", csihostapi.AnswerServing)
	p := h.publish(boot1, s)
	g, err := h.Publish(t.Context(), p)
	if err != nil {
		t.Fatal(err)
	}
	wantErr(t, "unstage under a live publication", h.unstage(boot1, s), csirecord.ErrPublished)
	h.want("after the refused unstage", "", csihostapi.AnswerServing)
	if err := h.Unpublish(t.Context(), p, g); err != nil {
		t.Fatal(err)
	}
	dropped := false
	h.drop = func(context.Context) error {
		dropped = true
		if !h.auth.Quiesced() || h.gate.ClaimState() != nfsfront.ClaimRefused || h.claim().Stage != s {
			t.Error("references dropped before the close or after the release")
		}
		return nil
	}
	late := h.request(boot1)
	if err := h.unstage(boot1, s); err != nil || !dropped {
		t.Fatal("unstage:", err, "dropped:", dropped)
	}
	after := h.want("unstaged", "", csihostapi.AnswerRefusing)
	if c := h.claim(); c.Worker != "" {
		t.Fatalf("claim still held: %+v", c)
	}
	if after.Authority.Epoch <= first.Authority.Epoch || after.Stage != nil {
		t.Fatalf("after the end: %+v", after)
	}
	// A Stage that the guest had sent before its Unstage must not take the free
	// claim again.
	_, err = h.Stage(t.Context(), late)
	wantErr(t, "late Stage", err, csirecord.ErrStaleAuthority)
	if c := h.claim(); c.Worker != "" {
		t.Fatal("the late Stage took the claim")
	}
	// A repeat for the retired generation is a no-op and leaves a new stage alone.
	next := h.mustStage(boot1)
	if err := h.unstage(boot1, s); err != nil {
		t.Fatal(err)
	}
	h.want("restaged", "", csihostapi.AnswerServing)
	if next <= s {
		t.Fatal("generations", s, next)
	}
}

// TestRestart: nothing is served, staged or published under the new lifetime
// before the claim was checked, and an unreachable claim store keeps JUKEBOX.
func TestRestart(t *testing.T) {
	h := newHost(t)
	h.mustSettle()
	s := h.mustStage(boot1)
	old := h.publish(boot1, s)
	g, err := h.Publish(t.Context(), old)
	if err != nil {
		t.Fatal(err)
	}
	h.memory.SetAvailable(false)
	h.start()
	for range 3 {
		if err := h.settleNow(); err == nil {
			t.Fatal("settled without the claim store")
		}
		st := h.want("claim store down", csihostapi.ReasonUnverified, csihostapi.AnswerWaiting)
		if st.Authority != (csirecord.Authority{}) || st.Stage == nil || st.Stage.Generation != s {
			t.Fatalf("status %+v", st)
		}
	}
	_, err = h.Stage(t.Context(), csirecord.StageRequest{Volume: volA, View: testView, Boot: boot1, Mode: csirecord.SingleNodeWriter, Authority: old.Authority})
	wantReason(t, "Stage", err, string(csihostapi.ReasonUnverified))
	_, err = h.Publish(t.Context(), old)
	wantReason(t, "Publish", err, string(csihostapi.ReasonUnverified))
	wantErr(t, "Unstage", h.Unstage(t.Context(), ref(boot1, s), old.Authority), csirecord.ErrStaleAuthority)

	h.memory.SetAvailable(true)
	h.mustSettle()
	st := h.want("readopted", "", csihostapi.AnswerServing)
	if st.Authority.Incarnation == old.Authority.Incarnation || len(st.Stage.Publications) != 1 || st.Stop != csihostapi.StopKilled {
		t.Fatalf("status %+v", st)
	}
	// The same s and g, under the new authority only.
	_, err = h.Publish(t.Context(), old)
	wantErr(t, "Publish under the old authority", err, csirecord.ErrStaleAuthority)
	if again, err := h.Publish(t.Context(), h.publish(boot1, s)); err != nil || again != g {
		t.Fatal(again, err)
	}
	if h.mustStage(boot1) != s {
		t.Fatal("the stage changed its generation")
	}
}

// TestDeniedClaim: a claim of another worker, or one that contradicts the
// records, answers IO; a missing or free claim keeps waiting. Both at a restart and when
// a repeated Stage finds out.
func TestDeniedClaim(t *testing.T) {
	other := newClaims(t)
	disk, err := vfs.NewSimulator(vfs.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := csirecord.Create(t.Context(), disk, testCluster, tid(3), "r1"); err != nil {
		t.Fatal(err)
	}
	theirs, err := csirecord.Open(t.Context(), disk, other, tid(90))
	if err != nil {
		t.Fatal(err)
	}
	a := csirecord.Authority{Incarnation: tid(90), Epoch: 1, Closure: strings.Repeat("ab", 32)}
	if _, err := theirs.Stage(t.Context(), csirecord.StageRequest{Volume: volA, View: testView, Boot: boot2, Mode: csirecord.SingleNodeWriter, Authority: a}, a); err != nil {
		t.Fatal(err)
	}
	// A claim that names this worker and its record store, but a later stage.
	older := newClaims(t)
	ours, err := vfs.NewSimulator(vfs.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := csirecord.Create(t.Context(), ours, testCluster, tid(2), "r0"); err != nil {
		t.Fatal(err)
	}
	twin, err := csirecord.Open(t.Context(), ours, older, tid(90))
	if err != nil {
		t.Fatal(err)
	}
	r := csirecord.StageRequest{Volume: volA, View: testView, Boot: boot1, Mode: csirecord.SingleNodeWriter, Authority: a}
	s, err := twin.Stage(t.Context(), r, a)
	if err != nil {
		t.Fatal(err)
	}
	if err := twin.Unstage(t.Context(), ref(boot1, s), a, func(context.Context) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if _, err := twin.Stage(t.Context(), r, a); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name   string
		store  csirecord.ClaimStore
		answer csihostapi.Answer
	}{
		{"free claim", newClaims(t), csihostapi.AnswerWaiting},
		{"own claim of another stage", older, csihostapi.AnswerRefusing},
		{"other holder", other, csihostapi.AnswerRefusing},
		{"no claim", csirecord.NewMemoryClaims(testCluster), csihostapi.AnswerWaiting},
	} {
		t.Run(c.name, func(t *testing.T) {
			for _, restart := range []bool{true, false} {
				h := newHost(t)
				h.mustSettle()
				s := h.mustStage(boot1)
				epoch := h.status().Authority.Epoch
				h.claims.ClaimStore = c.store
				if restart {
					h.start()
					h.want("not looked yet", csihostapi.ReasonUnverified, csihostapi.AnswerWaiting)
				} else {
					if _, err := h.Stage(t.Context(), h.request(boot1)); err == nil {
						t.Fatal("staged without the claim")
					}
					h.want("withdrawn", csihostapi.ReasonUnverified, c.answer)
				}
				for range 2 {
					if err := h.settleNow(); err == nil {
						t.Fatal("settled")
					}
				}
				h.want("denied, looked again", csihostapi.ReasonUnverified, c.answer)
				if _, ok := h.current(); !ok {
					t.Fatal("the record is gone")
				}
				// The claim is back: served again, under a new epoch, unless it got IO.
				h.claims.ClaimStore = h.memory
				if c.answer == csihostapi.AnswerRefusing {
					wantErr(t, "claim back after IO", h.settleNow(), csirecord.ErrClaimMismatch)
					h.want("claim back after IO", csihostapi.ReasonUnverified, csihostapi.AnswerRefusing)
					continue
				}
				h.mustSettle()
				st := h.want("claim back", "", csihostapi.AnswerServing)
				if st.Stage.Generation != s || !restart && st.Authority.Epoch <= epoch {
					t.Fatalf("status %+v", st)
				}
			}
		})
	}
}

// TestUnreachableStoreKeepsServing: a claim never moves away from a running
// host, so losing the store does not stop a mount.
func TestUnreachableStoreKeepsServing(t *testing.T) {
	h := newHost(t)
	h.mustSettle()
	h.mustStage(boot1)
	h.memory.SetAvailable(false)
	if _, err := h.Stage(t.Context(), h.request(boot1)); err == nil {
		t.Fatal("staged without the claim store")
	}
	h.mustSettle()
	h.want("store down", "", csihostapi.AnswerServing)
}

// TestInterrupted: a daemon that died in the middle of a Stage or Unstage
// serves nothing, and the repeated call completes.
func TestInterrupted(t *testing.T) {
	stage := func(h *host) {
		h.memory.LoseNextReply()
		if _, err := h.Stage(t.Context(), h.request(boot1)); err == nil {
			t.Fatal("the lost reply was not reported")
		}
	}
	end := func(drop func(*host) error) func(*host) {
		return func(h *host) {
			s := h.mustStage(boot1)
			h.drop = func(context.Context) error { return drop(h) }
			if err := h.unstage(boot1, s); err == nil {
				t.Fatal("not interrupted")
			}
			h.drop = nil
			h.memory.SetAvailable(true)
		}
	}
	for _, c := range []struct {
		state csirecord.State
		reach func(*host)
	}{
		{csirecord.Claiming, stage},
		{csirecord.Closing, end(func(*host) error { return errors.New("no") })},
		{csirecord.Releasing, end(func(h *host) error { h.memory.SetAvailable(false); return nil })},
	} {
		for _, restart := range []bool{false, true} {
			h := newHost(t)
			h.mustSettle()
			c.reach(h)
			cur, ok := h.current()
			if !ok || cur.State != c.state {
				t.Fatalf("state %+v, want %s", cur, c.state)
			}
			h.want(string(c.state), "", csihostapi.AnswerRefusing)
			if restart {
				h.start()
				h.mustSettle()
				h.want(string(c.state)+" after a restart", "", csihostapi.AnswerRefusing)
			}
			if c.state == csirecord.Claiming {
				if g := h.mustStage(boot1); g != cur.Generation {
					t.Fatal("resumed as", g)
				}
				h.want("resumed", "", csihostapi.AnswerServing)
				continue
			}
			_, err := h.Stage(t.Context(), h.request(boot1))
			wantErr(t, "Stage while ending", err, csirecord.ErrEnding)
			if err := h.unstage(boot1, cur.Generation); err != nil {
				t.Fatal(err)
			}
			if h.claim().Worker != "" {
				t.Fatal("claim kept")
			}
			h.mustStage(boot1)
			h.want("staged again", "", csihostapi.AnswerServing)
		}
	}
}

// TestCrashAtEveryRecordStep kills the daemon at each write step of the
// records, before and after it took effect. At no point may the export serve
// without the claim, and after a restart the script completes.
func TestCrashAtEveryRecordStep(t *testing.T) {
	script := func(h *host) error {
		check := func(err error) error {
			_, serving := h.auth.Serving()
			cur, ok := h.current()
			if c := h.claim(); serving && (!ok || c.Stage != cur.Generation) {
				t.Errorf("serving without the claim: %+v, record %+v", c, cur)
			}
			return err
		}
		st, err := h.Stage(t.Context(), h.request(boot1))
		if check(err) != nil {
			return err
		}
		p := h.publish(boot1, st.Stage)
		g, err := h.Publish(t.Context(), p)
		if check(err) != nil {
			return err
		}
		p.Authority = h.status().Authority // a repeated Publish moved it
		if err := check(h.Unpublish(t.Context(), p, g)); err != nil {
			return err
		}
		return check(h.unstage(boot1, st.Stage))
	}
	points := 0
	for _, after := range []bool{false, true} {
		for n := 1; ; n++ {
			h := newHost(t)
			h.mustSettle()
			h.kill.left, h.kill.after = n, after
			err := script(h)
			if !h.kill.killed {
				if err != nil {
					t.Fatal(err)
				}
				break
			}
			points++
			if err == nil {
				t.Fatal("the kill at", n, "was not reported")
			}
			if st := h.status(); st.Ready || st.Reason != csihostapi.ReasonNotReady {
				t.Fatalf("status with a failed record store: %+v", st)
			}
			h.disk.Crash()
			h.start()
			h.mustSettle()
			cur, ok := h.current()
			want := csihostapi.AnswerRefusing
			if ok && cur.State == csirecord.Staged {
				want = csihostapi.AnswerServing
			}
			h.want("after the crash", "", want)
			// The guest finishes an end that was recorded, then starts over.
			if ok && cur.State != csirecord.Staged && cur.State != csirecord.Claiming {
				if err := h.unstage(boot1, cur.Generation); err != nil {
					t.Fatal(n, after, err)
				}
			}
			if err := script(h); err != nil {
				t.Fatal(n, after, "after the crash:", err)
			}
			if h.claim().Worker != "" {
				t.Fatal(n, after, "claim kept")
			}
		}
	}
	if points < 40 {
		t.Fatal("only", points, "crash points")
	}
	t.Log(points, "crash points")
}

// TestHealth: a volume that does not serve is not ready, whatever the records.
func TestHealth(t *testing.T) {
	h := newHost(t)
	h.mustSettle()
	req := h.request(boot1)
	h.health = Recovering
	_, err := h.Stage(t.Context(), req)
	wantReason(t, "recovering", err, "recovering")
	h.health = Blocked
	_, err = h.Stage(t.Context(), req)
	wantReason(t, "blocked", err, "volume-blocked")
	if h.claim().Worker != "" {
		t.Fatal("a refused Stage took the claim")
	}
	h.health = Serving
	s := h.mustStage(boot1)
	h.health = Blocked
	if st := h.status(); st.Ready || st.Reason != csihostapi.ReasonBlocked || st.Answer != csihostapi.AnswerRefusing {
		t.Fatalf("status %+v", st)
	}
	// A blocked volume can still be unmounted and given up.
	if err := h.unstage(boot1, s); err != nil {
		t.Fatal(err)
	}
}

// TestPanicStopsPublicationOnly: a panic does not end the daemon, the claim is
// not released, and no later call does anything.
func TestPanicStopsPublicationOnly(t *testing.T) {
	h := newHost(t)
	h.mustSettle()
	s := h.mustStage(boot1)
	h.drop = func(context.Context) error { panic("synthetic") }
	wantErr(t, "the panicking call", h.unstage(boot1, s), errBroken)
	h.drop = nil
	wantErr(t, "a later call", h.unstage(boot1, s), errBroken)
	_, err := h.Stage(t.Context(), h.request(boot1))
	wantErr(t, "a later Stage", err, errBroken)
	wantErr(t, "settle", h.settleNow(), errBroken)
	h.want("broken", csihostapi.ReasonNotReady, csihostapi.AnswerRefusing)
	if h.claim().Stage != s {
		t.Fatal("the claim was released")
	}
}

// TestOneStepAtATime: a second call does not wait, and Status never does.
func TestOneStepAtATime(t *testing.T) {
	h := newHost(t)
	h.mustSettle()
	s := h.mustStage(boot1)
	auth, req := h.status().Authority, h.request(boot1)
	entered, leave := make(chan struct{}), make(chan struct{})
	h.drop = func(context.Context) error { close(entered); <-leave; return nil }
	done := make(chan error, 1)
	go func() { done <- h.Unstage(context.Background(), ref(boot1, s), auth) }()
	<-entered
	_, err := h.Stage(t.Context(), req)
	wantErr(t, "Stage during Unstage", err, csirecord.ErrBusy)
	h.want("during Unstage", "", csihostapi.AnswerRefusing)
	close(leave)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

// TestRunSettles: the loop alone brings a restarted host back.
func TestRunSettles(t *testing.T) {
	h := newHost(t)
	h.mustSettle()
	h.mustStage(boot1)
	h.memory.SetAvailable(false)
	h.start()
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); h.Run(ctx) }()
	h.want("store down", csihostapi.ReasonUnverified, csihostapi.AnswerWaiting)
	h.memory.SetAvailable(true)
	for deadline := time.Now().Add(30 * time.Second); h.status().Answer != csihostapi.AnswerServing; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("never served: %+v", h.status())
		}
	}
	cancel()
	<-done
}

// TestNewRefuses what would leave a mount without an export or use another
// worker's records.
func TestNewRefuses(t *testing.T) {
	h := newHost(t)
	h.mustSettle()
	h.mustStage(boot1)
	records := h.open()
	for name, change := range map[string]func(*Config){
		"another worker":  func(c *Config) { c.Worker = "r1" },
		"another view":    func(c *Config) { c.View = "other" },
		"another volume":  func(c *Config) { c.Volume = tid(11) },
		"no root file ID": func(c *Config) { c.RootFileID = 0 },
		"no closure":      func(c *Config) { c.Closure = "" },
	} {
		c := h.config(records)
		change(&c)
		if _, err := New(c); err == nil {
			t.Error("accepted", name)
		}
	}
	if _, err := New(h.config(records)); err != nil {
		t.Fatal(err)
	}
}
