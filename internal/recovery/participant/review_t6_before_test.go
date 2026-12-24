package participant

import (
	"errors"
	"math"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/fence"
	"git.buetow.org/homelabfs/internal/recovery/promise"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Review of ad5-t6-before, 6626ca5e (fourth part of REVIEW-ad5-t5-2.md on ad5-review-t5-2). A test named "Shows"
// passes while its finding is open.

// Finding 11. One promise with a wrong, high revision is taken without a question. Every later attempt is refused for good. The refusal
// does not say which revision would do, so the controller discovers the same revision again, and each round leaves two more answers.
func TestReviewT6ShowsAWrongRevisionClosesTheNode(t *testing.T) {
	self, a := launch(nodeC, life1), authority(0x20)
	for _, wrong := range []uint64{1_000_003, math.MaxUint64} {
		d, _ := startOver(t, newDisk(t, 1, vfs.Lose), self, &etcd{}, a)
		handle(t, d, onePredecessor(t, StepPromise, self, a, 8, wrong, 2, 1))
		stored := 0
		for round := range 10 {
			attempt, counter := byte(9+round), uint64(3+round)
			for _, step := range []uint16{StepGate, StepPreserve} {
				r := onePredecessor(t, step, self, a, attempt, 4, counter, 1)
				r.Closes[0].Promise = nil
				handle(t, d, r)
				stored++
			}
			_, err := d.ask(t.Context(), onePredecessor(t, StepPromise, self, a, attempt, 4, counter, 1))
			var why *Refusal
			if !errors.As(err, &why) || why.Reason != ReasonRevision {
				t.Fatalf("cured? turn this test round: %v", err)
			}
			if strings.Contains(err.Error(), "1000003") || strings.Contains(err.Error(), "18446744073709551615") {
				t.Fatal("the refusal names the revision: that part is cured")
			}
		}
		t.Logf("revision %d kept: 10 rounds refused, %d more answers", wrong, stored)
		// The way out: the registry itself is raised to that revision.
		handle(t, d, onePredecessor(t, StepPromise, self, a, 100, wrong, 50, 1))
		if d.open() != 0 {
			t.Fatal("open")
		}
	}
}

// Finding 12. C refuses the revision of this attempt for good, and the controller is told to rediscover. The same Closer still
// takes an exclusion for C's launch, and the close of an attempt that must end is complete.
func TestReviewT6ShowsARefusedAttemptCanStillBeCompleted(t *testing.T) {
	first := launch(nodeC, life1)
	for _, answer := range []fence.Answer{fence.AnswerLowRevision, fence.AnswerSuperseded, fence.AnswerConflict} {
		c := onePredecessor(t, StepRights, first, authority(0x20), 9, 3, 5, 1).Closes[0]
		p, err := record.DecodeTransitionPromise(c.Promise)
		if err != nil {
			t.Fatal(err)
		}
		k := fence.Key{Kind: fence.OriginChoice, Launch: first, Predecessor: c.Predecessor}
		closer, err := fence.NewCloser(fence.CloserConfig{Log: noLog{}, Verifier: attested{}, Promises: []record.TransitionPromise{p}, Inventory: []fence.Domain{{Key: k}}})
		if err != nil {
			t.Fatal(err)
		}
		if err := closer.Reply(t.Context(), fence.Reply{Domain: k, Answer: answer, Epoch: 5, Term: 5}); !errors.Is(err, fence.ErrRediscover) && !errors.Is(err, fence.ErrQuarantine) {
			t.Fatal(err)
		}
		if _, err := closer.Fence(t.Context(), fence.Attestation{Ref: record.Hash{1}, Launch: first}); err != nil || !closer.Status().Complete {
			t.Fatalf("answer %d: cured? turn this test round: %v", answer, err)
		}
	}
}

// What held: the refusal for the revision is the same over a counter floor of another attempt, whatever the outcome of its grant, and
// a node that refuses keeps its floor and the promise it had.
func TestReviewT6LowRevisionBesideAnotherReservation(t *testing.T) {
	a := authority(0x20)
	for _, counter := range []uint64{4, 5, 6} { // below, at and above another attempt's reservation
		disk, grants := newDisk(t, 1, vfs.Lose), &etcd{epoch: map[byte]uint64{}}
		d, _ := startOver(t, disk, launch(nodeC, life1), grants, a)
		handle(t, d, onePredecessor(t, StepPromise, launch(nodeC, life1), a, 8, 4, 2, 1))
		grants.epoch[0x20] = 5
		d, _ = startOver(t, disk, launch(nodeC, life2), grants, a)
		grants.down = true
		raw, err := d.ask(t.Context(), onePredecessor(t, StepRights, launch(nodeC, life2), a, 9, 3, counter, 1))
		if counter < 5 {
			if ans, bad := DecodeAnswer(raw); err != nil || bad != nil || ans.Results[0].Outcome != Superseded {
				t.Fatalf("%d: %v", counter, err)
			}
		} else if !errors.Is(err, ErrNever) || errors.Is(err, ErrNotYet) {
			t.Fatalf("%d: %v", counter, err)
		}
		f, err := d.promises.Floor(promise.Lineage{Cluster: cluster, Generation: id(3), Volume: id(0x20)})
		if err != nil || f.Promise.RegistryRevision != 4 || f.Promise.Epoch != 2 || d.promises.Closed(a) == nil {
			t.Fatalf("%d: %+v, %v", counter, f.Promise, err)
		}
	}
}
