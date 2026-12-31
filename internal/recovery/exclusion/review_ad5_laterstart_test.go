package exclusion_test

// The review of "a later start of the guest" (docs/reviews/REVIEW-ad5-later-start.md). A test with Shows in its name passes while the finding is there.

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fencebroker/codec"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/exclusion"
	"git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/recovery/takeover"
	"git.buetow.org/homelabfs/internal/recovery/transition"
)

// Both proofs of A's two launches are asked for again at I5, by a later process of the node, while A's guest is started once more. The first launch is
// proven by a start, against a floor that by then is the attestation of the second, which has no history. A permit that the guard left holds I5 only until it is gone.
func TestReviewI5BehindALaterStart(t *testing.T) {
	b := newBench(t)
	newA := launch(nodeA, 42)
	b.endsAndRises(nodeA, 12, newA)
	c := b.attempt(9, newA)
	if ev := b.finish(c); len(ev) != 2 {
		t.Fatal(ev)
	}
	b.rig.Boot(id(nodeA), 13, true)
	b.rig.Guest(id(nodeA)).Permit = true
	b.rig.Clock.Advance(2 * time.Hour)
	if _, err := b.again(c); takeover.WaitReason(err) != waitA || !strings.Contains(errText(err), "permit") {
		t.Fatal(err)
	}
	b.rig.Guest(id(nodeA)).Permit = false
	b.rig.Clock.Advance(2 * time.Hour)
	ev, err := b.again(c)
	if err != nil || len(ev) != 2 {
		t.Fatal(ev, err)
	}
	b.open()
	if ok, err := b.exc.Verify(t.Context(), c.Attempt, record.UUID{}, ev); err != nil || !ok {
		t.Fatal(ok, err)
	}
	if b.rig.Stops(id(nodeA)) != 1 {
		t.Fatal("stops")
	}
}

// The host's side says that it refused, and the broker did the stop all the same. The question behind the refusal finds it, and nothing is stopped twice.
func TestReviewARefusalThatIsNotTrue(t *testing.T) {
	b := newBench(t)
	b.rig.After = func(call string, raw []byte, err error) ([]byte, error) {
		if call == "submit" {
			return nil, fmt.Errorf("%w: a lie", exclusion.ErrRefused)
		}
		return raw, err
	}
	b.finish(b.attempt(9))
	b.counts(2, 1, 1)
}

// logged is an exchange as a build before the later start stored it: its question takes less, and the broker answered that.
func (b *bench) logged(c takeover.Case, n byte, cold bool) transition.Evidence {
	b.t.Helper()
	ctx := b.t.Context()
	run, err := b.rig.Run(ctx, c.Attempt, codec.Target{})
	if err != nil {
		b.t.Fatal(err)
	}
	q := codec.StopQuestion{Run: run, Attempt: c.Attempt, Promise: digest(c.Promise), Nonce: record.Hash{0xaa, n}, Target: b.runs[n].Guest, HostBoot: cold}
	raw, err := b.rig.Client().RecordedStop(ctx, q)
	if err != nil {
		b.t.Fatal(err)
	}
	if raw[13] != map[bool]byte{false: 0, true: 1}[cold] {
		b.t.Fatal("form", raw[13])
	}
	if err = b.asks.StoreSent(ctx, c.Attempt, participant.Exchange{Question: true, Target: q.Target, Nonce: q.Nonce, Sent: participant.QuestionBytes(q)}); err == nil {
		err = b.asks.StoreProof(ctx, c.Attempt, q.Nonce, raw)
	}
	for _, node := range []byte{nodeB, nodeC} {
		if err == nil {
			err = b.floors[id(node)].Keep(ctx, q.Target.VM, raw)
		}
	}
	if err != nil {
		b.t.Fatal(err)
	}
	return transition.Evidence{Class: transition.ClassFence, Digest: digest(raw), Locator: q.Nonce[:]}
}

// The log and the floors of an older build stay good: its answers of form 0 and 1 are read and counted, and the next question goes on from their floor.
func TestReviewAnswersOfAnOlderBuildStillCount(t *testing.T) {
	for _, cold := range []bool{false, true} {
		b := newBench(t)
		c := b.attempt(9)
		if cold {
			b.rig.PowerCut()
			b.rises(nodeA, 12, launch(nodeA, 42))
		} else {
			b.rig.Fence(id(nodeA), c.Predecessors[0])
		}
		ev := b.logged(c, 0, cold)
		if b.open(); cold {
			c.Cold = true
		}
		if ok, err := b.exc.Verify(t.Context(), c.Attempt, id(nodeA), []transition.Evidence{ev}); err != nil || !ok {
			t.Fatal(cold, ok, err)
		}
		if got := b.closed(c); len(got) != len(c.Open) {
			t.Fatal(cold, got)
		}
		if again, err := b.again(c); err != nil || len(again) != 1 {
			t.Fatal(cold, again, err)
		}
	}
}

// Shows: the guest of C was fenced once and runs under its grant. It ends by itself, and the guard starts it again under the identities that it has, which
// the guard takes. So it is the same launch, in which the pair lives, and nothing proves the end of the daemon before: the takeover waits for a person. With new
// identities and their grant it goes through. The text says "started again by the guard" without that.
func TestReviewShowsASecondStartOfTheSameLaunchProvesNothing(t *testing.T) {
	for _, fresh := range []bool{false, true} {
		b := newBench(t)
		b.rig.Fence(id(nodeC), b.request(1).Predecessors[0])
		b.rig.Boot(id(nodeC), 14, true)
		b.runs[2].Guest = target(b, nodeC)
		b.rig.Guest(id(nodeC)).Running, b.rig.Guest(id(nodeC)).Unseen = false, true
		n := byte(14)
		if fresh {
			n = 15
		}
		b.rig.Boot(id(nodeC), n, fresh)
		b.joins(newC, target(b, nodeC))
		c := withC(b.attempt(9, daemonC), newC)
		if fresh {
			for range 4 {
				if _, err := b.step(c); err == nil {
					break
				}
			}
			if got := b.closed(c); len(got) != len(c.Open) {
				t.Fatal("new identities do not help", got)
			}
			continue
		}
		if err := b.exc.Look(t.Context(), b.auth, c.Pair); takeover.WaitReason(err) != takeover.NewCommand+id(nodeC).String() {
			t.Fatal("not found before the volume is closed:", err)
		}
		b.waits(c, 2, takeover.NewCommand+id(nodeC).String(), "in which the pair")
	}
}

// Shows: a broker from before the later start refuses each question of a new node. So an ordinary takeover, which it could serve, waits with the volume closed, and
// the look before that says nothing. It goes on once the broker is a new one.
func TestReviewShowsAnOlderBrokerHoldsEveryTakeover(t *testing.T) {
	b := newBench(t)
	b.rig.Before = func(_ string, sent any) error {
		if q, ok := sent.(codec.StopQuestion); ok && q.LaterStart {
			return fmt.Errorf("%w: malformed: question about a stop", exclusion.ErrRefused)
		}
		return nil
	}
	if err := b.exc.Look(t.Context(), b.auth, [2]record.Launch{daemonB, daemonC}); err != nil {
		t.Fatal("the look says it:", err)
	}
	c := b.attempt(9)
	b.waits(c, 6, waitA, "malformed")
	b.counts(0, 0, 0)
	b.rig.Before = nil
	b.finish(c)
}
