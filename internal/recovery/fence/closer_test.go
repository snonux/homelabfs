package fence

import (
	"crypto/sha256"
	"errors"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// Every domain closes only on positive evidence; the close set is complete
// only when all of them have a FENCE_COMPLETED record.
func TestCloserCompletesOnlyOnPositiveEvidence(t *testing.T) {
	ctx := t.Context()
	p := promiseOf(predA, 9, 2, 2)
	inv := inventory()
	c, log := newCloser(t, inv, p)
	for _, d := range inv {
		if c.State(d.Key) != Open {
			t.Fatalf("%s starts %v", d.Key, c.State(d.Key))
		}
		if err := c.Request(d.Key); err != nil {
			t.Fatal(err)
		}
	}
	for _, d := range inv[2:] {
		if err := c.Reply(ctx, closedReply(t, d.Key, p)); err != nil {
			t.Fatalf("%s: %v", d.Key, err)
		}
	}
	// Silence, a timeout or TTL expiry is UNKNOWN, never a close.
	if err := c.Unknown(inv[0].Key, "timeout"); err != nil {
		t.Fatal(err)
	}
	st := c.Status()
	if st.Complete || c.State(inv[0].Key) != Unknown || c.State(inv[1].Key) != Closing || len(st.Waiting) != 2 || st.Reason != "WAITING(exclusion)" {
		t.Fatalf("status before fence %+v, states %v %v", st, c.State(inv[0].Key), c.State(inv[1].Key))
	}
	closed, err := c.Fence(ctx, Attestation{Ref: sha256.Sum256([]byte("att")), Launch: launch(10), Views: []record.UUID{id(0x40)}})
	if err != nil || len(closed) != 2 {
		t.Fatalf("fence closed %v: %v", closed, err)
	}
	st = c.Status()
	if !st.Complete || st.Transition != id(9) || len(log.records) != len(inv) {
		t.Fatalf("status %+v records %d", st, len(log.records))
	}
	for i, r := range log.records {
		if r.Ordinal != uint64(i+1) {
			t.Fatalf("ordinal %d at %d", r.Ordinal, i)
		}
		want := Cooperative
		if r.Domain.Launch == launch(10) {
			want = Fenced
		}
		if r.Method != want {
			t.Fatalf("%s method %v", r.Domain, r.Method)
		}
	}
}

// A reply that is not CLOSED(P_k) of the domain's exact launch counts for
// nothing; refusals surface as rediscovery or quarantine.
func TestCloserRefusesNonPositiveReplies(t *testing.T) {
	ctx := t.Context()
	p := promiseOf(predA, 9, 2, 2)
	inv := inventory()
	choice := inv[3].Key
	other := choice
	other.Launch.Incarnation = id(0x77) // a newer incarnation of the same node
	cases := []struct {
		name string
		r    Reply
		want error
	}{
		{"other incarnation", closedReply(t, other, p), ErrNotPositive},
		{"other promise", closedReply(t, choice, promiseOf(predA, 8, 2, 2)), ErrNotPositive},
		{"superseded", Reply{Domain: choice, Answer: AnswerSuperseded, Epoch: 3, Term: 3}, ErrRediscover},
		{"low revision", Reply{Domain: choice, Answer: AnswerLowRevision, Epoch: 1, Term: 1}, ErrRediscover},
		{"conflict", Reply{Domain: choice, Answer: AnswerConflict, Promise: body(t, promiseOf(predA, 8, 2, 2))}, ErrQuarantine},
		{"unknown predecessor", Reply{Domain: choice, Answer: AnswerUnknownPredecessor}, ErrNotPositive},
	}
	for _, tc := range cases { // each at a closer of its own, as some of them end it
		c, log := newCloser(t, inv, p)
		if err := c.Reply(ctx, tc.r); !errors.Is(err, tc.want) {
			t.Fatalf("%s: %v, want %v", tc.name, err, tc.want)
		}
		if c.State(choice) != Open || len(log.records) != 0 {
			t.Fatalf("%s: state %v records %v", tc.name, c.State(choice), log.records)
		}
	}
	c, _ := newCloser(t, inv, p)
	// A rejected or unverifiable attestation, or one of another launch, is no input.
	bad := Attestation{Ref: sha256.Sum256([]byte("bad")), Launch: launch(10), Views: []record.UUID{id(0x40)}}
	c.verifier = verifier{bad: map[record.Hash]bool{bad.Ref: true}}
	if _, err := c.Fence(ctx, bad); !errors.Is(err, ErrNotPositive) {
		t.Fatalf("bad attestation: %v", err)
	}
	if closed, err := c.Fence(ctx, Attestation{Ref: sha256.Sum256([]byte("x")), Launch: record.Launch{Node: id(10), Incarnation: id(0x55)}}); err != nil || len(closed) != 0 {
		t.Fatalf("attestation of another incarnation closed %v: %v", closed, err)
	}
	if c.Status().Complete {
		t.Fatal("complete without evidence")
	}
}

// A mounted cache domain closes only by a covering attestation (G-08).
func TestCloserMountedViewNeedsAttestation(t *testing.T) {
	ctx := t.Context()
	p := promiseOf(predA, 9, 2, 2)
	inv := inventory()
	inv[4].Mounted = true
	c, _ := newCloser(t, inv, p)
	if err := c.Reply(ctx, closedReply(t, inv[4].Key, p)); !errors.Is(err, ErrG08) {
		t.Fatalf("cooperative close of a mounted view: %v", err)
	}
	if err := CheckPublication(inv[4]); !errors.Is(err, ErrG08) {
		t.Fatalf("publication into a mounted view: %v", err)
	}
	if err := CheckPublication(inv[1]); err != nil {
		t.Fatalf("empty view: %v", err)
	}
	if closed, err := c.Fence(ctx, Attestation{Ref: sha256.Sum256([]byte("c")), Launch: launch(12), Views: []record.UUID{id(0x42)}}); err != nil || !slices.Contains(closed, inv[4].Key) {
		t.Fatalf("fence of the mounted view: %v %v", closed, err)
	}
}

// The FENCE_COMPLETED record is written before the close counts; a failed
// write leaves the domain unclosed and the closer failed.
func TestCloserPersistsBeforeCounting(t *testing.T) {
	ctx := t.Context()
	p := promiseOf(predA, 9, 2, 2)
	inv := inventory()
	c, log := newCloser(t, inv, p)
	log.fail = errors.New("disk")
	if err := c.Reply(ctx, closedReply(t, inv[2].Key, p)); !errors.Is(err, ErrFailed) {
		t.Fatalf("reply with failing log: %v", err)
	}
	log.fail = nil
	if c.State(inv[2].Key) == Closed {
		t.Fatal("closed without a record")
	}
	if err := c.Reply(ctx, closedReply(t, inv[3].Key, p)); !errors.Is(err, ErrFailed) {
		t.Fatalf("failed closer accepted a reply: %v", err)
	}
}

// A joined transition closes each predecessor's domains with its own
// promise; the set stays incomplete while one predecessor is open.
func TestCloserJoinNeedsEveryPredecessor(t *testing.T) {
	ctx := t.Context()
	pa, pb := promiseOf(predA, 9, 3, 3), promiseOf(predB, 9, 3, 3)
	inv := []Domain{dom(OriginChoice, launch(12), record.UUID{}, predA), dom(OriginChoice, launch(12), record.UUID{}, predB)}
	if _, err := NewCloser(CloserConfig{Promises: []record.TransitionPromise{pa}, Inventory: inv, Log: &completions{}, Verifier: verifier{}}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("predecessor without promise: %v", err)
	}
	if _, err := NewCloser(CloserConfig{Promises: []record.TransitionPromise{pa, promiseOf(predB, 8, 3, 3)}, Inventory: inv, Log: &completions{}, Verifier: verifier{}}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("promises of two transitions: %v", err)
	}
	c, _ := newCloser(t, inv, pa, pb)
	if err := c.Reply(ctx, closedReply(t, inv[1].Key, pa)); !errors.Is(err, ErrNotPositive) {
		t.Fatalf("predB domain closed with predA's promise: %v", err)
	}
	if err := c.Reply(ctx, closedReply(t, inv[0].Key, pa)); err != nil {
		t.Fatal(err)
	}
	if st := c.Status(); st.Complete || len(st.Waiting) != 1 || st.Waiting[0] != inv[1].Key {
		t.Fatalf("half-closed join: %+v", st)
	}
	if err := c.Reply(ctx, closedReply(t, inv[1].Key, pb)); err != nil {
		t.Fatal(err)
	}
	if !c.Status().Complete {
		t.Fatal("join not complete")
	}
}

// A retried CLOSED(P) is idempotent: one record, same state.
func TestCloserIdempotentRetry(t *testing.T) {
	ctx := t.Context()
	p := promiseOf(predA, 9, 2, 2)
	inv := inventory()
	c, log := newCloser(t, inv, p)
	for range 2 {
		if err := c.Reply(ctx, closedReply(t, inv[3].Key, p)); err != nil {
			t.Fatal(err)
		}
	}
	if len(log.records) != 1 {
		t.Fatalf("records %d", len(log.records))
	}
	if err := c.Unknown(inv[3].Key, "late timeout"); err != nil || c.State(inv[3].Key) != Closed {
		t.Fatalf("a timeout reopened a closed domain: %v %v", err, c.State(inv[3].Key))
	}
}

// A promise whose predecessor has no inventory domain is refused.
func TestCloserRefusesPromiseWithoutDomain(t *testing.T) {
	inv := []Domain{dom(OriginChoice, launch(12), record.UUID{}, predA)}
	_, err := NewCloser(CloserConfig{Promises: []record.TransitionPromise{promiseOf(predA, 9, 3, 3), promiseOf(predB, 9, 3, 3)}, Inventory: inv, Log: &completions{}, Verifier: verifier{}})
	if !errors.Is(err, ErrInvalid) {
		t.Fatalf("promise without a domain: %v", err)
	}
}

// An attempt that a participant refused for good closes nothing more, by no answer and by no exclusion, and
// is never complete (C14): else the broker would stop a healthy guest for a dead attempt.
func TestCloserEndsWithTheAttempt(t *testing.T) {
	p := promiseOf(predA, 9, 2, 2)
	inv := []Domain{dom(OriginChoice, launch(11), record.UUID{}, predA), dom(OriginChoice, launch(12), record.UUID{}, predA)}
	for name, c := range map[string]struct {
		r    Reply
		want error
		why  string
	}{
		"superseded":   {Reply{Answer: AnswerSuperseded, Epoch: 3, Term: 3}, ErrRediscover, "SUPERSEDED"},
		"low revision": {Reply{Answer: AnswerLowRevision, Epoch: 1, Term: 1}, ErrRediscover, "SUPERSEDED"},
		"conflict":     {Reply{Answer: AnswerConflict, Promise: body(t, promiseOf(predA, 8, 2, 2))}, ErrQuarantine, "QUARANTINED"},
	} {
		for _, whole := range []bool{false, true} { // before and after the last domain closed
			m, log := newCloser(t, inv, p)
			for i, d := range inv {
				if i == 0 || whole {
					if err := m.Reply(t.Context(), closedReply(t, d.Key, p)); err != nil {
						t.Fatal(err)
					}
				}
			}
			records := len(log.records)
			c.r.Domain = inv[1].Key
			if err := m.Reply(t.Context(), c.r); !errors.Is(err, c.want) {
				t.Fatalf("%s: %v", name, err)
			}
			if closed, err := m.Fence(t.Context(), Attestation{Ref: record.Hash{1}, Launch: launch(12)}); !errors.Is(err, c.want) || len(closed) != 0 {
				t.Errorf("%s: an exclusion afterwards closed %v: %v", name, closed, err)
			}
			if err := m.Reply(t.Context(), closedReply(t, inv[1].Key, p)); !errors.Is(err, c.want) {
				t.Errorf("%s: an answer afterwards: %v", name, err)
			}
			if err := m.Request(inv[1].Key); !errors.Is(err, c.want) {
				t.Errorf("%s: a request afterwards: %v", name, err)
			}
			if st := m.Status(); st.Complete || st.Reason != c.why || len(log.records) != records {
				t.Errorf("%s: %+v, %d records", name, st, len(log.records))
			}
		}
	}
}
