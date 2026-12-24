package fencebroker

import (
	"errors"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/fencebroker/codec"
	"git.buetow.org/homelabfs/internal/journal/record"
)

const person = "the owner of the lab"

func (r *rig) authorize(l codec.NodeLaunch) error {
	return r.b.AuthorizeRecoveryLaunch(r.t.Context(), uid(0x10), l, recovery)
}

func (r *rig) giveUp(l codec.NodeLaunch) error {
	return r.b.GiveUpProof(r.t.Context(), uid(0x10), l, person)
}

// unproven has one stop of the first VM that ended UNKNOWN: the guest hung, or it went down
// and the look before the proof refused.
func unproven(t *testing.T, hang bool) *rig {
	t.Helper()
	r := newRig(t)
	looks := 0
	if r.exec.exitAfter = 0; hang {
		r.exec.exitAfter = -1
	} else {
		r.exec.onLook = func() {
			if looks++; looks == 4 { // admission, tombstone, stop, proof
				r.exec.inventoryErr = errGone
			}
		}
	}
	res, err := r.b.Submit(t.Context(), encode(t, request(t, 0, 1)))
	if err != nil || res.Outcome != Unknown {
		t.Fatalf("%v %v", res.Outcome, err)
	}
	r.exec.onLook, r.exec.inventoryErr, r.exec.exitAfter = nil, nil, 0
	r.exec.vms = map[record.UUID]*vmState{}
	return r
}

// Finding F1, closed: while the proof about the launch before is missing, no recovery launch
// is granted. A new request ends that, or a named person who gives the proof up.
func TestNoRecoveryLaunchLosesAProof(t *testing.T) {
	t.Parallel()
	for _, hang := range []bool{false, true} {
		for _, giveUp := range []bool{false, true} {
			r := unproven(t, hang)
			for range 2 {
				if err := r.authorize(freshLaunch()); !errors.Is(err, ErrUnproven) || !strings.Contains(err.Error(), oldLaunch(0).Launch.String()) {
					t.Fatalf("hang %v: %v", hang, err)
				}
				r.restart()
			}
			if countEvents(r, EventRecoveryLaunch) != 0 || !errors.Is(r.b.CheckLaunch(uid(0x10), freshLaunch()), ErrInhibited) {
				t.Error("a refused grant left something")
			}
			if giveUp {
				if err := r.giveUp(oldLaunch(0)); err != nil {
					t.Fatal(err)
				}
				if err := r.b.CheckLaunch(uid(0x10), freshLaunch()); !errors.Is(err, ErrInhibited) {
					t.Errorf("giving up alone allows a launch: %v", err)
				}
				recs, err := r.b.Audit()
				if err != nil || !strings.HasSuffix(recs[len(recs)-1].Detail, person) {
					t.Errorf("the person is not recorded: %v", err)
				}
				r.restart()
			} else {
				mustComplete(t, r, encode(t, request(t, 0, 2)))
			}
			if err := errors.Join(r.authorize(freshLaunch()), r.b.CheckLaunch(uid(0x10), freshLaunch()), CheckRecords(r.store, uid(0x10))); err != nil {
				t.Errorf("hang %v, given up %v: %v", hang, giveUp, err)
			}
		}
	}
}

// Whoever asks for the proof again wants it: what was given up before counts no more.
func TestANewRequestTakesBackWhatWasGivenUp(t *testing.T) {
	t.Parallel()
	r := unproven(t, true)
	if err := r.giveUp(oldLaunch(0)); err != nil {
		t.Fatal(err)
	}
	r.exec.exitAfter = -1
	r.exec.vms = map[record.UUID]*vmState{}
	if res, err := r.b.Submit(t.Context(), encode(t, request(t, 0, 2))); err != nil || res.Outcome != Unknown {
		t.Fatalf("%v %v", res.Outcome, err)
	}
	if err := r.authorize(freshLaunch()); !errors.Is(err, ErrUnproven) {
		t.Errorf("given up before the new request: %v", err)
	}
	if err := errors.Join(r.giveUp(oldLaunch(0)), r.authorize(freshLaunch())); err != nil {
		t.Error(err)
	}
}

// What was given up counts for its launch and its guest only, not for the next one.
func TestAProofIsGivenUpForOneLaunch(t *testing.T) {
	t.Parallel()
	r := unproven(t, true)
	if err := errors.Join(r.giveUp(oldLaunch(0)), r.authorize(freshLaunch())); err != nil {
		t.Fatal(err)
	}
	next := request(t, 0, 2)
	next.Target.Launch = freshLaunch()
	r.exec.exitAfter = -1
	r.exec.vms = map[record.UUID]*vmState{}
	if res, err := r.b.Submit(t.Context(), encode(t, next)); err != nil || res.Outcome != Unknown {
		t.Fatalf("%v %v", res.Outcome, err)
	}
	if err := r.authorize(grantedLaunch(5)); !errors.Is(err, ErrUnproven) {
		t.Errorf("given up for the launch before: %v", err)
	}
	if err := r.giveUp(oldLaunch(0)); !errors.Is(err, ErrTarget) {
		t.Errorf("a launch that was not revoked last: %v", err)
	}
	if err := errors.Join(r.giveUp(freshLaunch()), r.authorize(grantedLaunch(5))); err != nil {
		t.Error(err)
	}
}

// Nor for another guest that waits for its proof too.
func TestAProofIsGivenUpForOneGuest(t *testing.T) {
	t.Parallel()
	r := unproven(t, true)
	r.exec.exitAfter = -1
	if res, err := r.b.Submit(t.Context(), encode(t, request(t, 1, 2))); err != nil || res.Outcome != Unknown {
		t.Fatalf("%v %v", res.Outcome, err)
	}
	if err := r.b.GiveUpProof(t.Context(), uid(0x11), oldLaunch(1), person); err != nil {
		t.Fatal(err)
	}
	if err := r.authorize(freshLaunch()); !errors.Is(err, ErrUnproven) {
		t.Errorf("given up for the other guest: %v", err)
	}
}

func TestWhatCannotBeGivenUp(t *testing.T) {
	t.Parallel()
	open := newRig(t)
	open.store.CrashAfter(5)
	if _, err := open.b.Submit(t.Context(), encode(t, request(t, 0, 1))); !errors.Is(err, ErrCrashed) {
		t.Fatal(err)
	}
	open.restart()
	done := newRig(t)
	mustComplete(t, done, encode(t, request(t, 0, 1)))
	for name, c := range map[string]struct {
		r    *rig
		vm   byte
		l    codec.NodeLaunch
		by   string
		want error
	}{
		"an open operation":    {open, 0x10, oldLaunch(0), person, ErrConflict},
		"a proof that exists":  {done, 0x10, oldLaunch(0), person, ErrConflict},
		"never fenced":         {newRig(t), 0x10, oldLaunch(0), person, ErrNotFound},
		"another launch":       {unproven(t, true), 0x10, freshLaunch(), person, ErrTarget},
		"another VM":           {unproven(t, true), 0x77, oldLaunch(0), person, ErrTarget},
		"nobody":               {unproven(t, true), 0x10, oldLaunch(0), "", ErrBinding},
		"spaces":               {unproven(t, true), 0x10, oldLaunch(0), " ", ErrBinding},
		"two lines":            {unproven(t, true), 0x10, oldLaunch(0), "a\nb", ErrBinding},
		"no text":              {unproven(t, true), 0x10, oldLaunch(0), "a\xff", ErrBinding},
		"longer than a record": {unproven(t, true), 0x10, oldLaunch(0), strings.Repeat("a", maxPerson+1), ErrBinding},
	} {
		n := len(c.r.audit())
		if err := c.r.b.GiveUpProof(t.Context(), uid(c.vm), c.l, c.by); !errors.Is(err, c.want) {
			t.Errorf("%s: %v", name, err)
		}
		if len(c.r.audit()) != n {
			t.Errorf("%s: something was recorded", name)
		}
	}
}

// Records in which a proof was given up that then exists contradict each other: the older
// state was put back, or the audit record is not the broker's.
func TestAGivenUpProofNeedsItsUnknownStop(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	raw := encode(t, request(t, 0, 1))
	res := mustComplete(t, r, raw)
	if err := r.b.audit(EventProofGivenUp, res.Request, uid(0x10), 0, "proof given up by "+person); err != nil {
		t.Fatal(err)
	}
	if err := r.authorize(freshLaunch()); !errors.Is(err, ErrIncident) {
		t.Error(err)
	}
}
