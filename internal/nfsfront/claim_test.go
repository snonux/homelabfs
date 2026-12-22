package nfsfront

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// Task pa5: every row of the table in docs/spec/CSI.md, "ServingReady and
// what the export answers".

// fakeClaim is the claim source of one view, set by the test. If hold is
// set, ClaimState reads the state, reports on held and waits for hold.
type fakeClaim struct {
	state atomic.Int32
	hold  chan struct{}
	held  chan struct{}
}

func newFakeClaim(st ClaimState) *fakeClaim {
	f := &fakeClaim{}
	f.set(st)
	return f
}

func (f *fakeClaim) set(st ClaimState) { f.state.Store(int32(st)) }

func (f *fakeClaim) ClaimState() ClaimState {
	st := ClaimState(f.state.Load())
	if f.hold != nil {
		f.held <- struct{}{}
		<-f.hold
	}
	return st
}

// claimView serves a second front end of r's volume for one view; every
// command it sends to the service is recorded in the returned opHold.
func claimView(t *testing.T, r *rig, view View, a *Authority, claim ClaimSource) (*rig, *opHold) {
	t.Helper()
	h := &opHold{inner: r.vol.Service}
	c := r.viewConfig(h, view, a)
	c.Claim = claim
	s, err := New(c)
	if err != nil {
		t.Fatal(err)
	}
	v := r.listen(s)
	v.srv = s
	return v, h
}

func servingAuthority(t *testing.T) *Authority {
	t.Helper()
	a := NewAuthority()
	if err := a.Grant(1); err != nil {
		t.Fatal(err)
	}
	return a
}

// TestExportAnswers walks the whole table: the claim state, the authority
// (ServingReady) and the volume's final refusal in every combination, for
// every gated procedure. Only the first row reaches the service.
func TestExportAnswers(t *testing.T) {
	const beyond = ClaimRefused + 1
	for _, tc := range []struct {
		name    string
		claim   ClaimState
		serving bool
		blocked bool
		want    uint32
	}{
		{"current and serving", ClaimCurrent, true, false, nfs3OK},
		{"current, recovering", ClaimCurrent, false, false, nfs3ErrJukebox},
		{"not verified, serving", ClaimUnknown, true, false, nfs3ErrJukebox},
		{"not verified, recovering", ClaimUnknown, false, false, nfs3ErrJukebox},
		{"a value the front end does not know", beyond, true, false, nfs3ErrJukebox},
		{"refused, serving", ClaimRefused, true, false, nfs3ErrIO},
		{"refused, revoked", ClaimRefused, false, false, nfs3ErrIO},
		{"blocked, current and serving", ClaimCurrent, true, true, nfs3ErrIO},
		{"blocked, recovering", ClaimCurrent, false, true, nfs3ErrIO},
		{"blocked, not verified, serving", ClaimUnknown, true, true, nfs3ErrIO},
		{"blocked, not verified, recovering", ClaimUnknown, false, true, nfs3ErrIO},
		{"blocked, refused", ClaimRefused, true, true, nfs3ErrIO},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newRig(t, nil)
			a := NewAuthority()
			if tc.serving {
				a = servingAuthority(t)
			}
			v, h := claimView(t, r, View{}, a, newFakeClaim(tc.claim))
			c := v.dial()
			root := c.mnt("/") // MOUNT and NULL answer in every state
			c.call(progNFS, procNull, nil, acceptSuccess)
			if tc.blocked {
				r.vol.Service.BlockAdmission("task-pa5-test")
			}
			if st, _ := c.getattr(root); st != tc.want {
				t.Fatalf("GETATTR: %d, want %d", st, tc.want)
			}
			// No answer, a refusal included, may keep the domain open.
			defer func() {
				if err := a.Revoke(t.Context()); err != nil {
					t.Error("Revoke:", err)
				}
			}()
			if tc.serving && tc.claim == ClaimCurrent {
				return // the service gave the answer
			}
			for proc := uint32(procGetattr); proc <= procCommit; proc++ {
				st, d := c.nfs(proc, fhArgs(root).b)
				if st != tc.want {
					t.Errorf("procedure %d: %d, want %d", proc, st, tc.want)
				}
				for range failShape[proc] {
					if d.bool() {
						t.Error("attributes in a refusal, procedure", proc)
					}
				}
			}
			if n := len(h.commands()); n != 0 {
				t.Errorf("%d commands reached the service", n)
			}
			jukebox := uint64(0)
			if tc.want == nfs3ErrJukebox {
				jukebox = 1 + procCommit
			}
			if got := v.srv.Stats().Jukebox; got != jukebox {
				t.Errorf("Jukebox counter %d, want %d", got, jukebox)
			}
		})
	}
}

// TestFinalRefusalIsPerView: refusing one view of a volume leaves the
// others serving, and a view that waits (a read-only one, whose claim is not
// verified) answers JUKEBOX even to a mutation, until the volume is blocked.
func TestFinalRefusalIsPerView(t *testing.T) {
	r := newRig(t, nil)
	v := newViewSetRig(t, r, func(int) fsapi.Filesystem { return nil })
	expect := func(when string, want ...uint32) {
		t.Helper()
		for i, w := range want {
			c := v.rigs[i].dial()
			if st, _ := c.getattr(v.tree.f); st != w {
				t.Errorf("%s: GETATTR in view %d: %d, want %d", when, i, st, w)
			}
			if st, _, _, _ := c.write(v.tree.f, 0, []byte("x"), 2); w != nfs3OK && st != w {
				t.Errorf("%s: WRITE in view %d: %d, want %d", when, i, st, w)
			}
			_ = c.conn.Close()
		}
	}
	expect("all current", nfs3OK, nfs3OK, nfs3OK)
	v.claims[0].set(ClaimRefused)
	v.claims[1].set(ClaimUnknown)
	expect("one refused, one unknown", nfs3ErrIO, nfs3ErrJukebox, nfs3OK)
	v.claims[1].set(ClaimCurrent)
	expect("one refused", nfs3ErrIO, nfs3OK, nfs3OK)
	v.claims[0].set(ClaimCurrent)
	expect("staged again", nfs3OK, nfs3OK, nfs3OK)
	v.claims[1].set(ClaimUnknown)
	r.vol.Service.BlockAdmission("task-pa5-test")
	for i := range v.rigs {
		if st, _ := v.rigs[i].dial().getattr(v.tree.f); st != nfs3ErrIO {
			t.Errorf("volume blocked: GETATTR in view %d: %d, want NFS3ERR_IO", i, st)
		}
	}
}

// TestClaimGateComesBeforeDuplicateCache: a repeated CREATE answered while
// the claim was current gets no cached success once the claim is not.
func TestClaimGateComesBeforeDuplicateCache(t *testing.T) {
	r := newRig(t, nil)
	claim := newFakeClaim(ClaimCurrent)
	v, _ := claimView(t, r, View{}, servingAuthority(t), claim)
	c := v.dial()
	root := c.mnt("/")
	create := func() uint32 {
		t.Helper()
		c.xid = 7000 // the same call again
		st, _ := c.create(root, "once", createGuarded, 0o644)
		return st
	}
	if st := create(); st != nfs3OK {
		t.Fatal("CREATE", st)
	}
	if st := create(); st != nfs3OK {
		t.Fatal("control: the repeated CREATE is not answered from the cache:", st)
	}
	claim.set(ClaimRefused)
	if st := create(); st != nfs3ErrIO {
		t.Fatal("repeated CREATE after the claim was lost:", st)
	}
	claim.set(ClaimUnknown)
	if st := create(); st != nfs3ErrJukebox {
		t.Fatal("repeated CREATE while the claim is unknown:", st)
	}
}

// TestRevokeWaitsForACallThatSawTheClaim: a call that read ClaimCurrent
// counts as admitted, so after the host changed the source and Revoke
// returned nil, no call acts on the old state, not even after a new grant.
func TestRevokeWaitsForACallThatSawTheClaim(t *testing.T) {
	r := newRig(t, nil)
	a := servingAuthority(t)
	claim := newFakeClaim(ClaimCurrent)
	claim.hold, claim.held = make(chan struct{}), make(chan struct{}, 1)
	release := func() { close(claim.hold) }
	v, h := claimView(t, r, View{}, a, claim)
	t.Cleanup(func() { // before the server closes, which waits for the call
		if release != nil {
			release()
		}
	})
	c := v.dial()
	root := c.mnt("/")
	if err := nfs4Send(c.conn, 1, progNFS, procGetattr, c.cred, fhArgs(root).b); err != nil {
		t.Fatal(err)
	}
	select {
	case <-claim.held:
	case <-time.After(10 * time.Second):
		t.Fatal("the claim source was not asked")
	}
	claim.set(ClaimRefused)
	ended, cancel := context.WithCancel(context.Background())
	cancel()
	if err := a.Revoke(ended); !errors.Is(err, ErrNotClosed) {
		t.Fatal("Revoke with a call that saw the old claim state:", err)
	}
	release()
	release = nil
	if err := a.Revoke(t.Context()); err != nil {
		t.Fatal(err)
	}
	done := len(h.commands())
	if err := a.Grant(2); err != nil {
		t.Fatal(err)
	}
	claim.held = make(chan struct{}, 8) // hold is closed: no more waiting
	if st, _ := v.dial().getattr(root); st != nfs3ErrIO {
		t.Fatal("granted again without a claim: GETATTR answered", st)
	}
	if n := len(h.commands()); n != done {
		t.Fatal("a command reached the service without a claim")
	}
}

func TestClaimConfiguration(t *testing.T) {
	r := newRig(t, nil)
	c := r.viewConfig(nil, View{}, nil)
	c.Claim = newFakeClaim(ClaimCurrent)
	if _, err := New(c); !errors.Is(err, fsapi.Invalid) {
		t.Error("New with a claim source but no authority:", err)
	}
	c.Authority = NewAuthority()
	if _, err := New(c); err != nil {
		t.Error(err)
	}
}
