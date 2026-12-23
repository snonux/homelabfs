package csihost

import (
	"context"
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/csihostapi"
	"git.buetow.org/homelabfs/internal/csirecord"
	"git.buetow.org/homelabfs/internal/vfs"
)

// A stage that got IO is never served again (review 1 of yb5, B1, B2). Later lifetimes:
// durable_test.go.

// refusedOnce is a host whose stage got IO because another worker staged, and whose
// claim store then went back to the copy that names its own stage.
func refusedOnce(t *testing.T) (h *host, other *otherWorker, stage uint64) {
	t.Helper()
	h = newHost(t)
	h.mustSettle()
	stage = h.mustStage(boot1)
	again := newClaims(t)
	other = newOtherWorker(t, again, h)
	other.stage()
	h.claims.ClaimStore = again
	h.look()
	h.want("held elsewhere", csihostapi.ReasonUnverified, csihostapi.AnswerRefusing)
	h.claims.ClaimStore = h.memory
	return h, other, stage
}

// loseStore repeats the Stage while the claim store goes away between its two reads.
func loseStore(t *testing.T, h *host) {
	t.Helper()
	h.memory.AfterRead(func() { h.memory.SetAvailable(false) })
	defer h.memory.AfterRead(nil)
	_, err := h.Stage(t.Context(), h.request(boot1))
	wantErr(t, "store lost inside a Stage", err, coord.ErrUnavailable)
}

// loseKey takes the claim's key away.
func loseKey(_ *testing.T, h *host) {
	h.claims.ClaimStore = csirecord.NewMemoryClaims(testCluster)
	h.look()
}

// TestNotServedBesideTheOtherHolder (B2): the restored claim names this host's stage
// while the other worker still has its own. This host saw that worker, so it does not
// serve again by itself, whatever is asked of it.
func TestNotServedBesideTheOtherHolder(t *testing.T) {
	h, other, s := refusedOnce(t)
	for range 3 {
		wantErr(t, "settle", h.settleNow(), csirecord.ErrClaimMismatch)
		h.want("claim back", csihostapi.ReasonUnverified, csihostapi.AnswerRefusing)
		if cur, ok := other.records.Current(volA); !ok || cur.State != csirecord.Staged {
			t.Fatal("the other worker's stage:", cur)
		}
		_, err := h.Stage(t.Context(), h.request(boot1))
		wantReason(t, "Stage", err, string(csihostapi.ReasonUnverified))
		_, err = h.Publish(t.Context(), h.publish(boot1, s))
		wantReason(t, "Publish", err, string(csihostapi.ReasonUnverified))
	}
}

// TestDoubtAfterIO (B1): what is only a doubt gives JUKEBOX to a stage that serves, and
// a stage that got IO does not serve again, so that no doubt turns its pages into IO.
func TestDoubtAfterIO(t *testing.T) {
	for what, fault := range map[string]func(*testing.T, *host){"store": loseStore, "key": loseKey} {
		h := newHost(t)
		h.mustSettle()
		h.mustStage(boot1)
		h.start()
		h.mustSettle()
		h.want(what+": restarted", "", csihostapi.AnswerServing)
		fault(t, h)
		h.want(what+": doubt", csihostapi.ReasonUnverified, csihostapi.AnswerWaiting)

		h, _, _ = refusedOnce(t)
		if h.settleNow() == nil {
			fault(t, h)
			t.Fatalf("%s: served again after IO, and then a doubt answers %q", what, h.status().Answer)
		}
		h.want(what+": claim back", csihostapi.ReasonUnverified, csihostapi.AnswerRefusing)
	}
}

// TestClaimIO (task 7c5): the host says so from outside a step, until the stage has ended.
func TestClaimIO(t *testing.T) {
	h := newHost(t)
	h.mustSettle()
	h.mustStage(boot1)
	if s, io := h.ClaimIO(); io {
		t.Fatal("a stage that serves:", s)
	}
	h, _, s := refusedOnce(t)
	if got, io := h.ClaimIO(); !io || got != s {
		t.Fatalf("%d %v, want %d", got, io, s)
	}
	if err := h.EndRefused(t.Context(), s, true); err != nil {
		t.Fatal(err)
	}
	if got, io := h.ClaimIO(); io {
		t.Fatal("after the end:", got)
	}
}

// TestUnstageAfterIO: the host takes the end of such a stage under the authority in its
// record, although Status names none, once the other worker has released the claim. A later
// stage is not marked. For a claim that names the stage again: TestUnstageFreesNoRestoredClaim.
func TestUnstageAfterIO(t *testing.T) {
	h, other, s := refusedOnce(t)
	theirs, _ := other.records.Current(volA)
	other.unstage(theirs.Generation)
	h.claims.ClaimStore = other.claims
	cur, _ := h.current()
	if err := h.Unstage(t.Context(), ref(boot1, s), cur.Authority); err != nil {
		t.Fatal(err)
	}
	h.mustSettle()
	h.mustStage(boot1)
	h.want("a later stage", "", csihostapi.AnswerServing)
}

// TestBrokenOffEndKeepsIO (review 2, M5): a stage that is ending answers IO, whatever is
// known of its claim, also in a later lifetime. Its guest has unmounted or is gone.
func TestBrokenOffEndKeepsIO(t *testing.T) {
	h, _, s := refusedOnce(t)
	cur, _ := h.current()
	h.drop = func(context.Context) error { return errors.New("not yet") }
	if h.Unstage(t.Context(), ref(boot1, s), cur.Authority) == nil {
		t.Fatal("no error")
	}
	if cur, _ = h.current(); cur.State != csirecord.Closing {
		t.Fatalf("%+v", cur)
	}
	if got, io := h.ClaimIO(); !io || got != s {
		t.Fatal("ClaimIO does not name the ending stage, which still needs the operator:", got, io)
	}
	h.claims.ClaimStore = csirecord.NewMemoryClaims(testCluster)
	_ = h.settleNow()
	h.want("claim missing", csihostapi.ReasonUnverified, csihostapi.AnswerRefusing)
	h.start()
	_ = h.settleNow()
	h.want("restarted", csihostapi.ReasonUnverified, csihostapi.AnswerRefusing)
	h.claims.ClaimStore = h.memory
	h.memory.SetAvailable(false)
	h.start()
	_ = h.settleNow()
	h.want("store down", csihostapi.ReasonUnverified, csihostapi.AnswerRefusing)
}

// TestOwnOlderClaimWaits (N2): a claim that names an earlier stage of this same record
// store is an older copy. Nobody else is known to have staged. The same copy with
// another worker's earlier stage can be a new holder, so it gives IO.
func TestOwnOlderClaimWaits(t *testing.T) {
	for _, c := range []struct {
		what   string
		store  byte
		worker string
		answer csihostapi.Answer
	}{
		{"this record store", 2, "r0", csihostapi.AnswerWaiting},
		{"another record store of this worker", 4, "r0", csihostapi.AnswerRefusing},
		{"another worker", 3, "r1", csihostapi.AnswerRefusing},
	} {
		h := newHost(t)
		h.mustSettle()
		if err := h.unstage(boot1, h.mustStage(boot1)); err != nil {
			t.Fatal(err)
		}
		s := h.mustStage(boot1)
		disk, err := vfs.NewSimulator(vfs.Config{})
		if err != nil {
			t.Fatal(err)
		}
		if err := csirecord.Create(t.Context(), disk, testCluster, tid(c.store), c.worker); err != nil {
			t.Fatal(err)
		}
		older := newClaims(t)
		records, err := csirecord.Open(t.Context(), disk, older, tid(90))
		if err != nil {
			t.Fatal(err)
		}
		a := csirecord.Authority{Incarnation: tid(90), Epoch: 1, Closure: h.c.Closure}
		first, err := records.Stage(t.Context(), csirecord.StageRequest{Volume: volA, View: testView, Boot: boot1, Mode: csirecord.SingleNodeWriter, Authority: a}, a)
		if err != nil || first >= s {
			t.Fatal(err, first, s)
		}
		h.claims.ClaimStore = older
		h.look()
		h.want(c.what, csihostapi.ReasonUnverified, c.answer)
	}
}
