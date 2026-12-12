package fence

import (
	"context"
	"crypto/sha256"
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

func id(n byte) record.UUID { var u record.UUID; u[0] = 0xfe; u[15] = n; return u }

func launch(n byte) record.Launch { return record.Launch{Node: id(n), Incarnation: id(n + 0x80)} }

var (
	predA = sha256.Sum256([]byte("predecessor a"))
	predB = sha256.Sum256([]byte("predecessor b"))
)

func promiseOf(pred record.Hash, tr byte, e, t uint64) record.TransitionPromise {
	return record.TransitionPromise{Transition: id(tr), PredecessorAuthority: pred, RegistryRevision: 1, Epoch: e, Term: t,
		Exclusions: []record.NormalRef{{Stream: record.OriginStream{Cluster: id(1), Volume: id(2), Generation: id(3), Configuration: id(4), Epoch: 1, Origin: id(5), Journal: id(6)},
			Sequence: 1, Creator: launch(5), Kind: record.NormalCloseKind, SHA256: sha256.Sum256([]byte{tr})}}}
}

func body(t testing.TB, p record.TransitionPromise) []byte {
	t.Helper()
	b, err := record.EncodeTransitionPromise(p)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func dom(kind Kind, l record.Launch, view record.UUID, pred record.Hash) Domain {
	return Domain{Key: Key{Kind: kind, Launch: l, View: view, Predecessor: pred}}
}

// inventory is A's grant gate and view, B's memory right, C's choice right
// and C's empty view, all under predA.
func inventory() []Domain {
	return []Domain{
		dom(SequencerGate, launch(10), record.UUID{}, predA),
		dom(View, launch(10), id(0x40), predA),
		dom(PartnerMemory, launch(11), record.UUID{}, predA),
		dom(OriginChoice, launch(12), record.UUID{}, predA),
		dom(View, launch(12), id(0x42), predA),
	}
}

type verifier struct{ bad map[record.Hash]bool }

func (v verifier) Verify(a Attestation) error {
	if v.bad[a.Ref] {
		return errors.New("signature")
	}
	return nil
}

type completions struct {
	fail    error
	records []Completion
}

func (c *completions) AppendCompletion(_ context.Context, r Completion) error {
	if c.fail != nil {
		return c.fail
	}
	c.records = append(c.records, r)
	return nil
}

func newCloser(t testing.TB, inv []Domain, ps ...record.TransitionPromise) (*Closer, *completions) {
	t.Helper()
	log := &completions{}
	c, err := NewCloser(CloserConfig{Promises: ps, Inventory: inv, Log: log, Verifier: verifier{}})
	if err != nil {
		t.Fatal(err)
	}
	return c, log
}

func closedReply(t testing.TB, k Key, p record.TransitionPromise) Reply {
	return Reply{Domain: k, Answer: AnswerClosed, Promise: body(t, p), Frontier: 7}
}
