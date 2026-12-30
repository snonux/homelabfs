package normalnode

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/recovery/fence"
	"git.buetow.org/homelabfs/internal/replication/origin"
)

// The status of runs at the admin socket (W1 of the review of part 2j).

// largestTransactions is as much as the status of runs ever says, with why as every error of others.
func largestTransactions(why string) *admin.Transactions {
	at := time.Now().UTC().Format(time.RFC3339)
	return &admin.Transactions{
		PartnerWait: &admin.PartnerWait{State: "WAITING(owner-partner)", Authority: strings.Repeat("x", 16), Slot: math.MaxUint64, Since: at, Partner: strings.Repeat("x", 36), Why: cutText(why), Needs: partnerWaitNeeds},
		PartnerPin: &admin.PartnerPin{State: "PIN_FULL", StreamJournal: strings.Repeat("x", 36), From: math.MaxUint64, Bytes: math.MaxInt64, Limit: math.MaxInt64,
			Why: pinUnknown + ". It ends with a checkpoint of A's closure on this disk that covers frame 18446744073709551615 (it covers frame 18446744073709551615), or with a successor that serves", Needs: partnerPinNeeds},
		Restart: restartText(fmt.Errorf("WAITING(sequencer-gate): the sweep of the stopped A failed: %s", why)),
	}
}

// On a node without the client path nobody looks at the slot by the clock. Its own watch does, for
// the status alone: the wait is named, and gone once the partner accepted.
func TestAWaitForThePartnerIsNamedWithoutTheClientPath(t *testing.T) {
	t.Parallel()
	r, w := lookOpenSlot(t, 243)
	a := r.nodes[roleA].r
	behind := r.asks("behind")
	var ticks atomic.Int64
	at := time.Unix(1700000000, 0).UTC()
	watch := startOwnSlotWatch(a, func() time.Time { return at.Add(time.Duration(ticks.Add(1)-1) * time.Second) }, time.Millisecond)
	await(t, "the wait", func() bool { return a.adminTransactions().PartnerWait != nil })
	p := a.adminTransactions().PartnerWait
	h, _ := r.closure().machine.Holder()
	if p.State != "WAITING(owner-partner)" || p.Slot != h.Slot.Serial || p.Partner != r.nodes[roleB].launch.Node.String() || p.Since != at.Format(time.RFC3339) || p.Needs == "" {
		t.Fatalf("A says %+v", p)
	}
	if n := ticks.Load(); n < int64(slotHolderWait/time.Second)+1 {
		t.Fatalf("named after %d looks", n)
	}
	if s := behind.status(); s.State == origin.Replied {
		t.Fatalf("the watch answered a write behind: %+v", s)
	}
	r.net.lose.set(nil)
	r.reopen()
	if s := w.status(); !effect(s) {
		t.Fatalf("with the messages back the write is %+v", s)
	}
	await(t, "the end of the wait", func() bool { return a.adminTransactions().PartnerWait == nil })
	if err := watch.Close(); err != nil {
		t.Fatal(err)
	}
	n := ticks.Load()
	time.Sleep(20 * time.Millisecond)
	if ticks.Load() != n {
		t.Fatal("the watch goes on after its Close")
	}
	r.carriersWell()
}

func await(t *testing.T, what string, done func() bool) {
	t.Helper()
	for end := time.Now().Add(gcWait); !done(); time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("no %s", what)
		}
	}
}

// Where only a restart ends the wait, the partner is not named: at a stopped A, whatever the last
// look saw, and behind an origin that is gated for good.
func TestAStoppedANamesNoPartner(t *testing.T) {
	t.Parallel()
	for name, end := range map[string]func(*testing.T, *runWorld){
		"stopped": func(t *testing.T, r *runWorld) { stopAll(t, r.nodes[roleA].r, fence.SequencerGate); r.net.settle() },
		"gated": func(t *testing.T, r *runWorld) {
			o, err := r.nodes[roleA].r.Origin()
			if err != nil {
				t.Fatal(err)
			}
			o.Stop(errInjected)
		},
	} {
		t.Run(name, func(t *testing.T) {
			r, _ := lookOpenSlot(t, 244)
			a := r.nodes[roleA].r
			at := time.Unix(1700000000, 0).UTC()
			if wait := lookAt(t, r, at); wait != nil {
				t.Fatalf("at the first look: %v", wait)
			}
			if lookAt(t, r, at.Add(slotHolderWait)) == nil || a.adminTransactions().Restart != "" {
				t.Fatalf("before that A says %+v", a.adminTransactions())
			}
			end(t, r)
			if s := a.adminTransactions(); s.PartnerWait != nil || !strings.Contains(s.Restart, "WAITING(restart)") || !strings.Contains(s.Restart, "Start the node again") {
				t.Fatalf("A says %+v", s)
			}
			if err := a.PartnerWait(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// The wait is named after ClientOptions.HolderWait, the time after which A refuses what waits.
func TestTheWaitForThePartnerTakesTheHolderWait(t *testing.T) {
	t.Parallel()
	r, _ := lookOpenSlot(t, 243)
	r.nodes[roleA].r.roles.cfg.holderWait = time.Minute
	at := time.Unix(1700000000, 0).UTC()
	for _, step := range []struct {
		after time.Duration
		named bool
	}{{0, false}, {slotHolderWait, false}, {time.Minute - 1, false}, {time.Minute, true}} {
		if wait := lookAt(t, r, at.Add(step.after)); (wait != nil) != step.named {
			t.Fatalf("after %s: %v", step.after, wait)
		}
	}
	c := newClientWorldWith(t, 1221, ClientOptions{HolderWait: time.Hour})
	if got := c.nodes[roleA].r.roles.holderWait(); got != time.Hour {
		t.Fatalf("the client path gives the status %s", got)
	}
}

// The owner partner shows its pin, and with a full one what to do.
func TestTheAdminStatusShowsThePinOfThePartner(t *testing.T) {
	t.Parallel()
	r, _ := ownReleaseWorld(t, 184)
	b := r.nodes[roleB].r
	if s := b.adminTransactions(); s == nil || *s != (admin.Transactions{}) {
		t.Fatalf("without a pin B says %+v", s)
	}
	pin := PartnerPin{Authority: b.hash, Stream: r.streamOfA(), From: 7, Why: pinReleased, Bytes: 2, Limit: 3}
	want := admin.PartnerPin{State: "PIN", StreamJournal: pin.Stream.Journal.String(), From: 7, Bytes: 2, Limit: 3, Why: pinReleased}
	for _, full := range []bool{false, true} {
		if pin.Full = full; full {
			want.State, want.Needs = "PIN_FULL", partnerPinNeeds
		}
		p := pin
		b.pinned.Store(&p)
		if s := b.adminTransactions(); s.PartnerPin == nil || *s.PartnerPin != want {
			t.Fatalf("B says %+v", s.PartnerPin)
		}
	}
}

// Without runs the reply has no word of them, and no node watches.
func TestWithoutRunsTheAdminStatusIsAsBefore(t *testing.T) {
	t.Parallel()
	c := newClientWorldWith(t, 1222, ClientOptions{})
	for _, n := range c.nodes {
		if s := n.r.adminTransactions(); s != nil {
			t.Fatalf("%+v", s)
		}
	}
	raw, err := json.Marshal(admin.ReplicationLag{})
	if err != nil || strings.Contains(string(raw), "transactions") {
		t.Fatalf("%s, %v", raw, err)
	}
	runs := &RoleConfig{runs: &runsConfig{}}
	for i, step := range []struct {
		c     ReplicationConfig
		watch bool
	}{{ReplicationConfig{}, false}, {ReplicationConfig{Roles: &RoleConfig{}}, false}, {ReplicationConfig{Roles: runs}, true},
		{ReplicationConfig{Roles: runs, Client: &ClientOptions{}}, false}, {ReplicationConfig{Roles: runs, PlanSnapshotRequests: true}, false}} {
		if step.c.ownSlotUnwatched() != step.watch {
			t.Errorf("case %d", i)
		}
	}
}

func TestCutMiddleKeepsBothEnds(t *testing.T) {
	t.Parallel()
	if got := cutMiddle("0123456789", 4); got != "01 ... 89" || cutMiddle("0123", 4) != "0123" {
		t.Fatal(got)
	}
	for _, w := range []error{&restartWait{}, &ownWait{}, &ownWait{why: errInjected}} {
		if got := restartText(w); got != w.Error() {
			t.Errorf("a text of ours is cut: %s", got)
		}
	}
	if got := restartText(errors.New("begin" + strings.Repeat("\x01", 4096) + "end")); !strings.HasPrefix(got, "begin") || !strings.HasSuffix(got, "end") {
		t.Errorf("%q", got)
	}
}
