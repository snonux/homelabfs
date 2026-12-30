package exclusion_test

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"errors"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/fencebroker/codec"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/exclusion"
	"git.buetow.org/homelabfs/internal/recovery/fence"
	"git.buetow.org/homelabfs/internal/recovery/takeover"
	"git.buetow.org/homelabfs/internal/recovery/transition"
)

// A lives and is stopped by the broker alone: first the question, then the request on the disk, then the stop.
func TestALivingAIsStoppedByTheBroker(t *testing.T) {
	b := newBench(t)
	c := b.attempt(9)
	b.waits(c, 1, waitA, "is stored and will be sent")
	b.counts(1, 0, 0)
	stored, err := b.exc.StoredBytes(t.Context(), c.Attempt, id(nodeA))
	if err != nil || len(stored) != 1 {
		t.Fatal(stored, err)
	}
	ev := b.finish(c)
	b.counts(1, 1, 1)
	if stored[0] != digest(b.rig.Sent[0]) || len(ev) != 1 {
		t.Fatal("something else was sent")
	}
	b.finish(c)
	b.counts(1, 1, 1)
}

// A second attempt gets its proof without a second stop: of the launch that ended, whether A is off or was started again. The
// later launch has its join record, or it is a wait for the end of that too (next_test.go).
func TestTheNextAttemptAsksForTheRecordedStop(t *testing.T) {
	for _, again := range []bool{false, true} {
		b := newBench(t)
		b.finish(b.attempt(9))
		b.end(9)
		c, asked := b.attempt(10), 2
		if again {
			b.rig.Boot(id(nodeA), 40, true)
			b.rig.Refuse = errAway
			b.waits(c, 1, waitA, "which no join record names")
			b.joins(launch(nodeA, 40), target(b, nodeA))
			asked += 2 // about both
		}
		b.finish(c)
		b.counts(asked, 1, 1)
		if q := b.rig.Asked[1]; q.Attempt != id(10) || q.Floor.Guard().Revision != 1 || q.Nonce == b.rig.Asked[0].Nonce || q.Promise != digest(c.Promise) {
			t.Fatalf("%+v", q)
		}
		b.open()
		b.finish(c)
		b.counts(asked, 1, 1)
	}
}

// Only the broker's own UNKNOWN allows another request, and that has a nonce and an approval of its own.
func TestAfterUnknown(t *testing.T) {
	b := newBench(t)
	c, a := b.attempt(9), b.rig.Guest(id(nodeA))
	a.Hangs = true
	b.waits(c, 1, waitA, "is stored")
	b.waits(c, 1, waitA, "ended UNKNOWN")
	b.rig.Refuse = errors.New("ask me tomorrow")
	b.waits(c, 2, waitA, "ask me tomorrow")
	if len(b.rig.Sent) != 1 {
		t.Fatal("a stop that nobody approved")
	}
	b.rig.Refuse, a.Hangs = nil, false
	b.finish(c)
	one, two := decoded(t, b.rig.Sent[0]), decoded(t, b.rig.Sent[1])
	if len(b.rig.Sent) != 2 || one.Nonce == two.Nonce || one.Authorization == two.Authorization {
		t.Fatalf("%+v\n%+v", one, two)
	}
	stored, err := b.exc.StoredBytes(t.Context(), c.Attempt, id(nodeA))
	if err != nil || len(stored) != 2 || !slices.IsSortedFunc(stored, func(a, b record.Hash) int { return bytes.Compare(a[:], b[:]) }) {
		t.Fatal(stored, err)
	}
}

func decoded(t *testing.T, raw []byte) codec.Request {
	t.Helper()
	r, err := codec.DecodeRequest(raw, codec.Form1)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// sameApproval gives the approval of the first stop for each one.
type sameApproval struct{ exclusion.Orders }

func (s sameApproval) Stop(ctx context.Context, o exclusion.Order, _ []record.Artifact) (record.Hash, record.Artifact, error) {
	return s.Orders.Stop(ctx, o, nil)
}

func TestAnApprovalIsForOneStop(t *testing.T) {
	b := newBench(t)
	b.attach = func(c *exclusion.Config) { c.Orders = sameApproval{c.Orders} }
	b.open()
	c := b.attempt(9)
	b.rig.Guest(id(nodeA)).Hangs = true
	b.waits(c, 1, waitA, "is stored")
	b.waits(c, 1, waitA, "ended UNKNOWN")
	b.waits(c, 3, waitA, "was for the stop before")
	if len(b.rig.Sent) != 1 {
		t.Fatal("sent")
	}
}

// Silence is never UNKNOWN: the same bytes go again, also after a restart, and the guest is stopped once.
func TestALostReply(t *testing.T) {
	b := newBench(t)
	c := b.attempt(9)
	b.waits(c, 1, waitA, "is stored")
	b.rig.After = func(string, []byte, error) ([]byte, error) { return nil, errAway }
	b.waits(c, 2, waitA, "did not say how the stop ended")
	b.open()
	b.waits(c, 1, waitA, "did not say how the stop ended")
	b.rig.After = nil
	b.finish(c)
	b.counts(1, 4, 1)
	for _, raw := range b.rig.Sent {
		if !bytes.Equal(raw, b.rig.Sent[0]) {
			t.Fatal("other bytes")
		}
	}
}

// While the broker is away nothing goes on, whatever kind of silence it is and wherever it begins.
func TestTheBrokerIsAway(t *testing.T) {
	for _, silence := range []error{errAway, exclusion.ErrNotSent, exclusion.ErrStillAsked} {
		b := newBench(t)
		c := b.attempt(9)
		b.rig.Before = func(string, any) error { return silence }
		b.waits(c, 5, waitA, "gave no recorded stop")
		if all, err := b.asks.Exchanges(c.Attempt); err != nil || (len(all) == 1) != (silence != errAway) {
			t.Fatalf("%d questions stored for %v, %v", len(all), silence, err)
		}
		b.counts(0, 0, 0)
		b.rig.Before = nil
		b.waits(c, 1, waitA, "is stored")
		b.rig.Before = func(string, any) error { return silence }
		b.waits(c, 5, waitA, "did not say how the stop ended")
		b.rig.Before = func(call string, _ any) error {
			if call == "submit" {
				return nil
			}
			return silence
		}
		b.waits(c, 2, waitA, "gave no recorded stop") // the attestation is there, and nobody says that its guard still stands
		if len(b.closed(c)) != 0 {
			t.Fatal("closed")
		}
		b.rig.Before = nil
		b.finish(c)
	}
}

// Questions come more and more slowly, and no nonce is used twice.
func TestQuestionsArePaced(t *testing.T) {
	b := newBench(t)
	b.rig.Refuse = errAway
	c := b.attempt(9)
	for range 20 {
		if _, err := b.exc.Exclude(t.Context(), c, id(nodeA)); takeover.WaitReason(err) != waitA {
			t.Fatal(err)
		}
	}
	b.counts(1, 0, 0)
	b.waits(c, 5, waitA, "nobody approved")
	b.counts(6, 0, 0)
	seen := map[record.Hash]bool{}
	for _, q := range b.rig.Asked {
		seen[q.Nonce] = true
	}
	if len(seen) != 6 {
		t.Fatal("a nonce twice")
	}
}

// signed changes what the broker says, and signs it with key.
func signed(t *testing.T, key ed25519.PrivateKey, raw []byte, request func(*codec.Request), body func(*codec.AttestationBody)) []byte {
	t.Helper()
	s, err := codec.DecodeAttestation(raw, codec.Form1)
	if err != nil {
		t.Fatal(err)
	}
	if request != nil {
		request(&s.Request)
		if s.Body.Request, err = codec.EncodeRequest(s.Request); err != nil {
			t.Fatal(err)
		}
	}
	if body != nil {
		body(&s.Body)
	}
	if raw, err = codec.SignAttestation(s.Body, key); err != nil {
		t.Fatal(err)
	}
	return raw
}

var otherKey = ed25519.NewKeyFromSeed(bytes.Repeat([]byte{9}, 32))

// An attestation counts only for the very request of this attempt, by the broker of the own allowlist.
func TestAttestationsThatAreNoProof(t *testing.T) {
	other := id(99)
	for what, change := range map[string]func(*codec.Request){
		"launch":        func(r *codec.Request) { r.Target.Launch.Launch = other },
		"incarnation":   func(r *codec.Request) { r.Target.Launch.Incarnation = other },
		"guest":         func(r *codec.Request) { r.Target.VM = other },
		"volume":        func(r *codec.Request) { r.Form1.Predecessors[0].Volume, r.Form1.Successors[0].Volume = other, other },
		"generation":    func(r *codec.Request) { r.ServingGenerations = []record.UUID{other} },
		"epoch":         func(r *codec.Request) { r.Form1.Successors[0].Epoch++ },
		"view":          func(r *codec.Request) { r.Views = []record.UUID{other} },
		"attempt":       func(r *codec.Request) { r.Recovery = other },
		"run":           func(r *codec.Request) { r.Run = other },
		"nonce":         func(r *codec.Request) { r.Nonce[3]++ },
		"authorization": func(r *codec.Request) { r.Authorization.SHA256[3]++ },
		"allowlist":     func(r *codec.Request) { r.AllowlistSHA256[3]++ },
	} {
		refused(t, what, func(b *bench, raw []byte) []byte { return signed(t, b.rig.Key, raw, change, nil) })
	}
	refused(t, "another key", func(_ *bench, raw []byte) []byte { return signed(t, otherKey, raw, nil, nil) })
	refused(t, "another guard", func(b *bench, raw []byte) []byte {
		return signed(t, b.rig.Key, raw, nil, func(a *codec.AttestationBody) { a.Guard.Guard = codec.GuardID(other) })
	})
	refused(t, "a flipped byte", func(_ *bench, raw []byte) []byte { raw[len(raw)-1]++; return raw })
	refused(t, "nothing", func(*bench, []byte) []byte { return nil })
}

func refused(t *testing.T, what string, bend func(*bench, []byte) []byte) {
	t.Run(what, func(t *testing.T) {
		b := newBench(t)
		c := b.attempt(9)
		b.waits(c, 1, waitA, "is stored")
		b.rig.After = func(call string, raw []byte, err error) ([]byte, error) {
			if call == "submit" && err == nil {
				raw = bend(b, bytes.Clone(raw))
			}
			return raw, err
		}
		b.waits(c, 2, waitA, "")
		if len(b.closed(c)) != 0 {
			t.Fatal("closed")
		}
		b.rig.After = nil
		b.finish(c)
	})
}

// The same for the recorded stop.
func TestRecordedStopsThatAreNoProof(t *testing.T) {
	other := id(99)
	for what, change := range map[string]func(*codec.RecordedStop){
		"launch":     func(s *codec.RecordedStop) { s.Question.Target.Launch.Launch = other },
		"guest":      func(s *codec.RecordedStop) { s.Question.Target.VM = other },
		"attempt":    func(s *codec.RecordedStop) { s.Question.Attempt = other },
		"promise":    func(s *codec.RecordedStop) { s.Question.Promise[3]++ },
		"nonce":      func(s *codec.RecordedStop) { s.Question.Nonce[3]++ },
		"floor":      func(s *codec.RecordedStop) { s.Question.Floor = codec.Floor{} },
		"allowlist":  func(s *codec.RecordedStop) { s.AllowlistSHA256[3]++ },
		"the guard":  func(s *codec.RecordedStop) { s.Guard.SHA256[3]++ },
		"history":    func(s *codec.RecordedStop) { s.History = codec.History{Length: 1, SHA256: record.Hash{1}} },
		"other view": func(s *codec.RecordedStop) { s.Requested = []record.UUID{other} },
		"a view elsewhere": func(s *codec.RecordedStop) {
			s.Question.Views, s.Requested, s.Present[1].Views = []record.UUID{other}, []record.UUID{other}, []record.UUID{other}
		},
	} {
		t.Run(what, func(t *testing.T) {
			b := newBench(t)
			for _, n := range []byte{9, 10} {
				b.finish(b.attempt(n))
				b.end(n)
			}
			c := b.attempt(11)
			b.rig.After = func(_ string, raw []byte, err error) ([]byte, error) {
				s, bad := codec.OpenRecordedStop(raw, b.rig.Key.Public().(ed25519.PublicKey))
				if err != nil || bad != nil {
					t.Fatal(err, bad)
				}
				change(&s)
				return codec.SignRecordedStop(s, b.rig.Key)
			}
			b.waits(c, 2, waitA, "is no proof")
			b.counts(4, 1, 1)
			b.rig.After = nil
			b.finish(c)
			b.counts(5, 1, 1)
		})
	}
}

// An answer that comes late is to a question that is over.
func TestALateAnswer(t *testing.T) {
	b := newBench(t)
	b.finish(b.attempt(9))
	b.end(9)
	c := b.attempt(10)
	var late [][]byte
	b.rig.After = func(_ string, raw []byte, _ error) ([]byte, error) { late = append(late, raw); return nil, errAway }
	b.waits(c, 1, waitA, "gave no recorded stop")
	b.rig.After = func(string, []byte, error) ([]byte, error) { return late[0], nil }
	b.waits(c, 2, waitA, "answers another question")
	b.rig.After = nil
	b.finish(c)
}

// A store that was put back with its copy: the floor of this node shows it, and no stop goes round that.
func TestAStoreThatWasPutBack(t *testing.T) {
	b := newBench(t)
	b.finish(b.attempt(9))
	b.end(9)
	old := b.rig.Keep()
	b.rig.Boot(id(nodeA), 40, true)
	again := exclusion.Run{Daemon: launch(nodeA, 40), Guest: target(b, nodeA), Generations: []record.UUID{id(70)}}
	b.runs = append(b.runs, again)
	b.finish(b.attempt(10, again.Daemon))
	b.end(10)
	b.rig.PutBack(old)
	c := b.attempt(11)
	b.waits(c, 3, waitA, "gave no recorded stop")
	b.end(11)
	// The store does not know the second launch at all, so another stop is made. Its guard is lower than what was accepted.
	b.rig.Guest(id(nodeA)).Running = true
	b.runs = b.runs[len(b.runs)-1:]
	b.runs = append(b.runs, exclusion.Run{Daemon: daemonA, Guest: again.Guest, Generations: []record.UUID{id(70)}},
		exclusion.Run{Daemon: daemonB, Guest: target(b, nodeB)}, exclusion.Run{Daemon: daemonC, Guest: target(b, nodeC)})
	c = b.attempt(12, again.Daemon)
	b.waits(c, 1, waitA, "is stored")
	b.waits(c, 2, waitA, "and revision 3 was accepted before")
	if len(b.closed(c)) != 0 {
		t.Fatal("closed")
	}
}

// A guard that went on after the stop, as by a grant for the next launch: the first check refuses the attestation, and
// the recorded stop takes its place.
func TestTheGuardWentOn(t *testing.T) {
	b := newBench(t)
	c := b.attempt(9)
	b.waits(c, 1, waitA, "is stored")
	b.rig.After = func(string, []byte, error) ([]byte, error) { return nil, errAway }
	b.waits(c, 1, waitA, "did not say")
	b.rig.After = nil
	b.rig.Boot(id(nodeA), 40, true)
	b.joins(launch(nodeA, 40), target(b, nodeA))
	b.finish(c)
	b.counts(2, 2, 1)
}

// Evidence is only what this attempt accepted for this node.
func TestEvidenceOfSomethingElse(t *testing.T) {
	b := newBench(t)
	c := b.attempt(9)
	ev := b.finish(c)
	for what, change := range map[string]func([]transition.Evidence) []transition.Evidence{
		"none":    func([]transition.Evidence) []transition.Evidence { return nil },
		"digest":  func(e []transition.Evidence) []transition.Evidence { e[0].Digest[0]++; return e },
		"locator": func(e []transition.Evidence) []transition.Evidence { e[0].Locator = make([]byte, 32); return e },
		"class": func(e []transition.Evidence) []transition.Evidence {
			e[0].Class = transition.ClassAcknowledge
			return e
		},
	} {
		if ok, err := b.exc.Verify(t.Context(), c.Attempt, id(nodeA), change(slices.Clone(ev))); ok || err != nil {
			t.Error(what, ok, err)
		}
	}
	if ok, err := b.exc.Verify(t.Context(), c.Attempt, id(nodeC), ev); ok || err != nil {
		t.Error("another node", ok, err)
	}
	b.end(9)
	b.attempt(10)
	if ok, err := b.exc.Verify(t.Context(), id(10), id(nodeA), ev); ok || err != nil {
		t.Error("another attempt", ok, err)
	}
}

// The guard went on, and the broker knows no stop of the launch: its records contradict each other. No other stop is asked
// for beside the one that is open.
func TestTheGuardWentOnAndNoStopIsKnown(t *testing.T) {
	b := newBench(t)
	c := b.attempt(9)
	b.waits(c, 1, waitA, "is stored")
	b.rig.After = func(call string, raw []byte, err error) ([]byte, error) {
		switch call {
		case "guard":
			return nil, codec.ErrGuard
		case "question":
			return nil, exclusion.ErrNotStopped
		}
		return raw, err
	}
	b.waits(c, 3, waitA, "no completed stop")
	if all, err := b.exc.StoredBytes(t.Context(), c.Attempt, id(nodeA)); err != nil || len(all) != 1 {
		t.Fatal(all, err)
	}
	b.rig.After = nil
	b.finish(c)
}

// C4's verifier takes an attestation only for a launch that a join record ties to it, for signed views, and while the attempt
// goes on.
func TestTheVerifierOfC4(t *testing.T) {
	b := newBench(t)
	c := b.attempt(9)
	b.finish(c)
	x := b.exc.Exclusion()
	_, proofs, err := x.Proofs(t.Context(), c)
	if err != nil || len(proofs) != 1 || x.Verifier.Verify(proofs[0]) != nil {
		t.Fatal(proofs, err)
	}
	for what, change := range map[string]func(*fence.Attestation){
		"another launch": func(a *fence.Attestation) { a.Launch = daemonC },
		"a view":         func(a *fence.Attestation) { a.Views = []record.UUID{viewOne} },
		"other bytes":    func(a *fence.Attestation) { a.Ref[0]++ },
	} {
		a := proofs[0]
		if change(&a); x.Verifier.Verify(a) == nil {
			t.Error(what)
		}
	}
	b.end(9)
	if x.Verifier.Verify(proofs[0]) == nil {
		t.Error("the attempt is over")
	}
}
