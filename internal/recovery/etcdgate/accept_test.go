package etcdgate

import (
	"context"
	"encoding/hex"
	"errors"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/recovery/fence"
)

func nobody(context.Context, coord.GateLook) error { return nil }

// accept gives the command, and wants the refusal, or none for an empty name.
func (w *world) accept(e Etcd, want string) {
	w.t.Helper()
	before := w.k.seen
	err := w.k.Accept(w.t.Context(), e, nobody)
	r := new(Refused)
	if got := errors.As(err, &r); got != (want != "") || r.Name != want {
		w.t.Fatalf("%v, want %q", err, want)
	}
	if want != "" && w.k.seen != before {
		w.t.Fatalf("a refusal changed %+v to %+v", before, w.k.seen)
	}
}

// restored is a gate that was open and has seen an etcd from a copy that is older than what it saw.
func restored(t *testing.T, since func(*world)) *world {
	t.Helper()
	w := newWorld(t).opened()
	old := w.etcd.SaveRevision()
	since(w)
	w.round()
	if err := w.etcd.RestoreRevision(old); err != nil {
		t.Fatal(err)
	}
	w.round()
	return w
}

// A copy that has all that this node saw is accepted by its ID and revision. That opens nothing by itself: the withdrawal is
// written and recorded as after any outage, and what goes back once more closes the gate again.
func TestARestoredEtcdIsAccepted(t *testing.T) {
	w := restored(t, (*world).reserveNothing)
	s := w.is(Closed)
	if s.Etcd.Store != 77 || s.Etcd.Revision != w.etcd.SaveRevision().Revision() || !strings.Contains(s.Waits, "etcd-accept") {
		t.Fatalf("%+v", s)
	}
	w.accept(Etcd{76, s.Etcd.Revision}, OtherEtcd)
	w.accept(Etcd{77, s.Etcd.Revision + 1}, OtherEtcd)
	w.round()
	w.is(Closed)

	w.node.holds = errors.New("no session")
	w.accept(s.Etcd, "")
	w.is(Closed)
	w.node.holds = nil
	w.round()
	w.is(Open)
	if got := w.kinds(); len(got) != 3 || got[2] != fence.Withdrawn {
		t.Fatalf("%v", got)
	}
	look, err := w.reader.GateLook(t.Context(), id(5), id(4))
	if err != nil || look.Withdrawal == nil || look.Withdrawal.Withdrawal.Ordinal != 3 {
		t.Fatalf("%+v, %v", look.Withdrawal, err)
	}
	w.accept(w.is(Open).Etcd, NotWaiting)

	old := w.etcd.SaveRevision()
	w.reserveNothing()
	w.round()
	if err := w.etcd.RestoreRevision(old); err != nil {
		t.Fatal(err)
	}
	w.round()
	w.is(Closed)
}

// Another etcd with the very same records is accepted by its ID, and then the one before is the wrong one.
func TestAnotherEtcdIsAccepted(t *testing.T) {
	w := newWorld(t).opened()
	w.store = 78
	w.round()
	s := w.is(Closed)
	w.accept(Etcd{77, 1}, OtherEtcd)
	w.accept(s.Etcd, "")
	w.is(Open)
	w.store = 77
	w.round()
	w.is(Closed)
}

// What this node saw and the copy has not, or has anew, refuses it. So does an attempt that this node saw, for good.
func TestAnEtcdThatForgotIsRefused(t *testing.T) {
	w := newWorld(t)
	empty := w.etcd.SaveRevision()
	w.opened()
	if err := w.etcd.RestoreRevision(empty); err != nil {
		t.Fatal(err)
	}
	w.round()
	w.accept(w.is(Closed).Etcd, Forgot) // from before the authority

	w = restored(t, func(w *world) { w.reserve(40) })
	w.is(Superseded)
	w.accept(w.k.Status().Etcd, GateEnded)

	w = restored(t, (*world).reserveNothing)
	w.reserve(41) // by somebody who had the copy alone
	w.accept(w.is(Closed).Etcd, Forgot)
	w.etcd.SetQuorum(false)
	w.accept(Etcd{77, 1}, NoAnswer)
	w.node.installed = false
	w.accept(Etcd{77, 1}, NoAuthority)
}

// Whoever is asked can refuse, no look waits for them, and what comes meanwhile is seen.
func TestTheOthersAreAskedBeforeAnEtcdIsAccepted(t *testing.T) {
	w := restored(t, (*world).reserveNothing)
	e := w.k.Status().Etcd
	no := errors.New("no")
	if err := w.k.Accept(t.Context(), e, func(_ context.Context, look coord.GateLook) error {
		if look.Activation.Activation.Authority != hex.EncodeToString(w.node.hash[:]) {
			t.Error("another authority")
		}
		w.round()
		return no
	}); !errors.Is(err, no) {
		t.Fatal(err)
	}
	w.round()
	w.is(Closed)
	r := new(Refused)
	if err := w.k.Accept(t.Context(), e, func(context.Context, coord.GateLook) error { w.reserve(40); return nil }); !errors.As(err, &r) || r.Name != Forgot {
		t.Fatal(err)
	}
	w.round()
	w.is(Closed)
}
