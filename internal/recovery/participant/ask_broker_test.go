package participant

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"errors"
	"fmt"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/fencebroker/codec"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/vfs"
)

var brokerKey = ed25519.NewKeyFromSeed(bytes.Repeat([]byte{7}, 32))

func guestOf(node, n byte) codec.Target {
	return codec.Target{VM: id(node + 0x60), Launch: codec.NodeLaunch{Node: id(node), Incarnation: id(n), Launch: id(n + 1)}}
}

// stopOf is a request for a stop by attempt 9.
func stopOf(t testing.TB, g codec.Target, nonce byte, change ...func(*codec.Request)) Exchange {
	t.Helper()
	a := record.Authority{Volume: id(0x20), Generation: id(3), Configuration: id(0x21), Epoch: 1, Owner: id(nodeA), Partner: id(nodeB), Members: []record.UUID{id(nodeA), id(nodeB), id(nodeC)},
		CoordinatorTerm: 1, OwnerIncarnation: id(life1), PartnerIncarnation: id(life1)}
	next := a
	next.Epoch, next.CoordinatorTerm, next.Owner, next.Partner = 2, 2, id(nodeB), id(nodeC)
	r := codec.Request{Form: codec.Form1, Run: id(0x70), PolicySHA256: codec.PolicyDigest(), AllowlistSHA256: record.Hash{1}, Recovery: id(9), Target: g,
		Form1:              codec.Form1Binding{PlanSHA256: record.Hash{2}, Predecessors: []record.Authority{a}, Successors: []record.Authority{next}},
		ServingGenerations: []record.UUID{id(0x71)}, Nonce: record.Hash{nonce}, Authorization: record.Artifact{Kind: 6, ID: id(0x72), Length: 9, SHA256: record.Hash{nonce, 1}}}
	for _, f := range change {
		f(&r)
	}
	raw, err := codec.EncodeRequest(r)
	if err != nil {
		t.Fatal(err)
	}
	return Exchange{Target: g, Nonce: record.Hash{nonce}, Sent: raw}
}

func questionAbout(t testing.TB, g codec.Target, nonce byte, change ...func(*codec.StopQuestion)) Exchange {
	q := codec.StopQuestion{Run: id(0x70), Attempt: id(9), Promise: sha256.Sum256(rightsRequest(t).Closes[0].Promise), Nonce: record.Hash{nonce}, Target: g, Views: []record.UUID{id(0x73)}}
	for _, f := range change {
		f(&q)
	}
	return Exchange{Question: true, Target: g, Nonce: record.Hash{nonce}, Sent: QuestionBytes(q)}
}

type askCall = func(context.Context, *AskStore) error

func sends(x Exchange) askCall {
	return func(ctx context.Context, s *AskStore) error { return s.StoreSent(ctx, id(9), x) }
}

func proves(nonce byte, proof string) askCall {
	return func(ctx context.Context, s *AskStore) error {
		return s.StoreProof(ctx, id(9), record.Hash{nonce}, []byte(proof))
	}
}

func unknown(nonce byte) askCall {
	return func(ctx context.Context, s *AskStore) error {
		return s.StoreUnknown(ctx, id(9), record.Hash{nonce}, "120 s")
	}
}

// brokerLife is C3 of an attempt: a question, a stop that ends UNKNOWN, another question, a stop with its proof, and a
// recorded stop of another guest.
func brokerLife(t testing.TB) []askCall {
	a, c := guestOf(nodeA, 0x40), guestOf(nodeC, 0x50)
	life := askLife(t)
	return append(slices.Clone(life[:2]), func(ctx context.Context, s *AskStore) error {
		return s.StorePromises(ctx, id(9), rightsRequest(t).Closes)
	},
		sends(questionAbout(t, a, 1)), sends(stopOf(t, a, 2)), unknown(2), sends(questionAbout(t, a, 3)), sends(stopOf(t, a, 4)), proves(4, "signed"),
		sends(questionAbout(t, c, 5)), proves(5, "signed too"))
}

func play(t testing.TB, s *AskStore, calls []askCall) {
	t.Helper()
	for i, call := range calls {
		if err := call(t.Context(), s); err != nil {
			t.Fatalf("call %d: %v", i, err)
		}
	}
}

func exchangesSay(t testing.TB, s *AskStore) string {
	t.Helper()
	all, err := s.Exchanges(id(9))
	return fmt.Sprintf("%+v %v %s", all, err != nil, askSays(t, s))
}

func TestExchangesPowerCutAtEveryOperation(t *testing.T) {
	life := brokerLife(t)
	s := openAsks(t, newDisk(t, 1, vfs.Lose), controller)
	states := []string{exchangesSay(t, s)}
	for i, call := range life {
		play(t, s, []askCall{call})
		if states = append(states, exchangesSay(t, s)); states[i] == states[i+1] {
			t.Fatalf("call %d changes nothing", i)
		}
	}
	for _, mode := range lossModes {
		for at := 1; ; at++ {
			disk := newDisk(t, 1, mode)
			s, fired, done := openAsks(t, disk, controller), disk.crashAt(at), 0
			for _, call := range life {
				if call(t.Context(), s) != nil {
					break
				}
				done++
			}
			disk.set(nil)
			_ = s.Close()
			if !*fired {
				disk.Crash()
			}
			got := exchangesSay(t, openAsks(t, disk, controller))
			if got != states[done] && (!*fired || got != states[done+1]) {
				t.Fatalf("mode %d, operation %d, after %d calls:\n%s", mode, at, done, got)
			}
			if !*fired {
				break
			}
		}
	}
}

// What the log refuses to hold is never sent, as it is stored first.
func TestExchangesThatAreRefused(t *testing.T) {
	a, c := guestOf(nodeA, 0x40), guestOf(nodeC, 0x50)
	later := guestOf(nodeA, 0x44)
	other := func(q *codec.StopQuestion) { q.Promise[0]++ }
	for what, x := range map[string]struct {
		after int // calls of brokerLife
		call  askCall
	}{
		"before the promise":                    {2, sends(questionAbout(t, a, 1))},
		"about another promise":                 {3, sends(questionAbout(t, a, 1, other))},
		"of another attempt":                    {3, sends(questionAbout(t, a, 1, func(q *codec.StopQuestion) { q.Attempt = id(8) }))},
		"a request of another attempt":          {3, sends(stopOf(t, a, 1, func(r *codec.Request) { r.Recovery = id(8) }))},
		"a request about another guest":         {3, sends(Exchange{Target: c, Nonce: record.Hash{1}, Sent: stopOf(t, a, 1).Sent})},
		"a request with another nonce":          {3, sends(Exchange{Target: a, Nonce: record.Hash{2}, Sent: stopOf(t, a, 1).Sent})},
		"no nonce":                              {3, sends(questionAbout(t, a, 0))},
		"a nonce again":                         {4, sends(questionAbout(t, c, 1))},
		"a nonce of a question for a request":   {4, sends(stopOf(t, a, 1))},
		"beside an open request":                {5, sends(stopOf(t, a, 9))},
		"beside one about another launch":       {5, sends(stopOf(t, later, 9))},
		"a request after the proof":             {9, sends(stopOf(t, a, 9))},
		"a question after the proof":            {9, sends(questionAbout(t, a, 9))},
		"a proof without a question":            {4, proves(9, "x")},
		"a proof of nothing":                    {5, proves(2, "")},
		"a second proof":                        {9, proves(4, "x")},
		"the same proof again":                  {9, proves(4, "signed")},
		"a proof after UNKNOWN":                 {6, proves(2, "x")},
		"an answer to the question before":      {7, proves(1, "x")},
		"an answer to a question that is over":  {9, proves(3, "x")},
		"UNKNOWN about a question":              {4, unknown(1)},
		"UNKNOWN after the proof":               {9, unknown(4)},
		"UNKNOWN twice":                         {6, unknown(2)},
		"UNKNOWN without a request":             {4, unknown(9)},
		"a proof that is stored with the bytes": {3, sends(Exchange{Target: a, Nonce: record.Hash{2}, Sent: stopOf(t, a, 2).Sent, Proof: []byte("x")})},
	} {
		s := openAsks(t, newDisk(t, 1, vfs.Lose), controller)
		play(t, s, brokerLife(t)[:x.after])
		before := exchangesSay(t, s)
		if err := x.call(t.Context(), s); !errors.Is(err, ErrInvalid) && !errors.Is(err, ErrCorrupt) {
			t.Errorf("%s: %v", what, err)
		}
		if exchangesSay(t, s) != before {
			t.Errorf("%s: it is stored", what)
		}
	}
}

// A request that never got an answer is over once a recorded stop proved the end of its launch: the next launch of that guest
// can have one of its own, and only one. The log reads the same after a restart.
func TestAProvenLaunchHasNoOpenRequest(t *testing.T) {
	a, later := guestOf(nodeA, 0x40), guestOf(nodeA, 0x44)
	disk := newDisk(t, 1, vfs.Lose)
	s := openAsks(t, disk, controller)
	play(t, s, append(brokerLife(t)[:3], sends(stopOf(t, a, 2)), sends(questionAbout(t, a, 3))))
	if err := sends(stopOf(t, later, 9))(t.Context(), s); !errors.Is(err, ErrInvalid) {
		t.Fatal("beside a request that is open:", err)
	}
	play(t, s, []askCall{proves(3, "signed"), sends(stopOf(t, later, 9))})
	before := exchangesSay(t, s)
	_ = s.Close()
	if s = openAsks(t, disk, controller); exchangesSay(t, s) != before {
		t.Fatal("the log says something else")
	}
	if err := sends(stopOf(t, later, 10))(t.Context(), s); !errors.Is(err, ErrInvalid) {
		t.Fatal("a second one:", err)
	}
}

// A question of I5 comes behind the proof and never before it, has one answer that counts, and is read again as what it is. The proof
// of C3 stays.
func TestAQuestionAgain(t *testing.T) {
	a := guestOf(nodeA, 0x40)
	again := func(nonce byte) Exchange { x := questionAbout(t, a, nonce); x.Again = true; return x }
	disk := newDisk(t, 1, vfs.Lose)
	s := openAsks(t, disk, controller)
	play(t, s, append(brokerLife(t)[:3], sends(questionAbout(t, a, 1))))
	refused := func(what string, call askCall) {
		t.Helper()
		if err := call(t.Context(), s); !errors.Is(err, ErrInvalid) && !errors.Is(err, ErrCorrupt) {
			t.Fatalf("%s: %v", what, err)
		}
	}
	refused("before a proof", sends(again(2)))
	play(t, s, []askCall{proves(1, "signed"), sends(again(3)), sends(again(4))})
	request := stopOf(t, a, 9)
	request.Again = true
	refused("a request again", sends(request))
	refused("an answer to the one before", proves(3, "x"))
	play(t, s, []askCall{proves(4, "signed again")})
	refused("after its answer", sends(again(5)))
	refused("a second answer", proves(4, "x"))
	before := exchangesSay(t, s)
	_ = s.Close()
	s = openAsks(t, disk, controller)
	all, err := s.Exchanges(id(9))
	if exchangesSay(t, s) != before || err != nil || len(all) != 3 || all[0].Again || !all[1].Again || !all[2].Again || string(all[0].Proof) != "signed" || string(all[2].Proof) != "signed again" {
		t.Fatalf("%d exchanges, %v", len(all), err)
	}
}

// A nonce stays used after its attempt is over, and after a restart.
func TestANonceIsUsedOnceByAllAttempts(t *testing.T) {
	disk := newDisk(t, 1, vfs.Lose)
	s := openAsks(t, disk, controller)
	play(t, s, brokerLife(t))
	if err := s.End(t.Context(), id(9), AskNeedsOperator, "test"); err != nil {
		t.Fatal(err)
	}
	closes := slices.Clone(rightsRequest(t).Closes)
	for i := range closes {
		closes[i].Promise = promiseBytes(t, closes[i].Predecessor, 7, 3)
	}
	play(t, s, []askCall{
		func(ctx context.Context, s *AskStore) error { return s.Found(ctx, id(7), foundHere(t)) },
		func(ctx context.Context, s *AskStore) error {
			return s.Reserved(ctx, id(7), AskReserved{Epoch: 3, Term: 3, Revision: 8})
		},
		func(ctx context.Context, s *AskStore) error { return s.StorePromises(ctx, id(7), closes) },
	})
	ask := func(nonce byte) error {
		return s.StoreSent(t.Context(), id(7), questionAbout(t, guestOf(nodeA, 0x40), nonce, func(q *codec.StopQuestion) { q.Attempt, q.Promise = id(7), sha256.Sum256(closes[0].Promise) }))
	}
	for range 2 {
		if err := ask(4); !errors.Is(err, ErrInvalid) {
			t.Fatal(err)
		}
		_ = s.Close()
		s = openAsks(t, disk, controller)
	}
	if err := ask(6); err != nil {
		t.Fatal(err)
	}
}
