package participant

// What C3 sends to the fence broker, in the log of the asks (T10, task ad5;
// docs/spec/Takeover/11-broker-process.md, "C3 at the node"). It is stored before it is sent, and what the broker signed is
// stored with it before anything relies on it. Whether a proof is good is for internal/recovery/exclusion, which is the
// only caller: here it is only kept to the exchange that it belongs to.

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/fencebroker/codec"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// Exchange is one request for the stop of a guest, or one question about a stop that the broker recorded.
type Exchange struct {
	Question bool
	// Again: a question of I5, about a launch whose end this attempt has proven already. Before anything opens the broker says once
	// more, to a nonce that no copy of its store can have, that the stop stands (docs/spec/Takeover/19-the-successor.md, "I5 and V1").
	Again  bool
	Target codec.Target
	Nonce  record.Hash
	// Sent are the exact bytes of a request. Of a question they are QuestionBytes.
	Sent []byte
	// Unknown is the broker's own word that a request ended UNKNOWN. A lost reply is none.
	Unknown string
	// Proof is what the broker signed and this node accepted, empty until then.
	Proof []byte
}

// Open: neither a proof nor UNKNOWN is there. A request that is open is sent again as it is.
func (x Exchange) Open() bool { return len(x.Proof) == 0 && x.Unknown == "" }

func (x Exchange) copy() Exchange {
	x.Sent, x.Proof = bytes.Clone(x.Sent), bytes.Clone(x.Proof)
	return x
}

const questionTarget = 16 + 16 + 32 + 32 // where it begins in QuestionBytes

// QuestionBytes has every field of q, so that an answer can be held against exactly the question that was stored. They are
// only for the log: the broker's client has a form of its own.
func QuestionBytes(q codec.StopQuestion) []byte {
	b := append(append([]byte(nil), q.Run[:]...), q.Attempt[:]...)
	b = append(append(b, q.Promise[:]...), q.Nonce[:]...)
	b = binary.BigEndian.AppendUint32(appendTarget(b, q.Target), uint32(len(q.Views)))
	for _, v := range q.Views {
		b = append(b, v[:]...)
	}
	g, h := q.Floor.Guard(), q.Floor.History()
	b = append(binary.BigEndian.AppendUint64(append(b, g.Guard[:]...), g.Revision), g.SHA256[:]...)
	b = append(binary.BigEndian.AppendUint64(b, h.Length), h.SHA256[:]...)
	if takes := q.Takes(); takes != 0 { // at the end, so that every other question is what it was before there was this
		b = append(b, takes)
	}
	return b
}

func appendTarget(b []byte, t codec.Target) []byte {
	b = append(append(b, t.VM[:]...), t.Launch.Node[:]...)
	return append(append(b, t.Launch.Incarnation[:]...), t.Launch.Launch[:]...)
}

func (r *reader) target() codec.Target {
	return codec.Target{VM: r.uuid(), Launch: codec.NodeLaunch{Node: r.uuid(), Incarnation: r.uuid(), Launch: r.uuid()}}
}

// checkSent: the bytes are of this attempt, guest and nonce.
func checkSent(attempt record.UUID, x Exchange) error {
	if x.Nonce == (record.Hash{}) || x.Unknown != "" || len(x.Proof) != 0 || x.Again && !x.Question {
		return corrupt("ask of the broker")
	}
	if !x.Question {
		r, err := codec.DecodeRequest(x.Sent, codec.Form1)
		if err != nil || r.Recovery != attempt || r.Target != x.Target || r.Nonce != x.Nonce {
			return corrupt("request to the broker")
		}
		return nil
	}
	head := append(append(append([]byte(nil), attempt[:]...), make([]byte, 32)...), x.Nonce[:]...)
	if len(x.Sent) <= questionTarget+64 {
		return corrupt("question to the broker")
	}
	copy(head[16:48], x.Sent[32:64]) // the promise is held against the stored one by allowsSent
	if head = appendTarget(head, x.Target); !bytes.Equal(x.Sent[16:16+len(head)], head) {
		return corrupt("question to the broker")
	}
	return nil
}

// allowsSent: nothing goes to the broker before the promise is stored, no nonce is used twice, and a guest is not asked to
// stop while an earlier request about it can still be answered, nor after one that was. A question again needs a proof before it, and
// has one answer.
func (a *askAttempt) allowsSent(x Exchange) error {
	bad := func(what string) error { return fmt.Errorf("%w: ask of the broker %s", ErrInvalid, what) }
	switch {
	case a.promises == nil:
		return bad("before the promise of the attempt is stored")
	case slices.Contains(a.nonces, x.Nonce):
		return bad("with a nonce that was used")
	case x.Question && !slices.ContainsFunc(a.promises, func(c Close) bool { h := sha256.Sum256(c.Promise); return bytes.Equal(h[:], x.Sent[32:64]) }):
		return bad("about another promise")
	case x.Again && !a.provenEnd(x.Target):
		return bad("again, about a launch whose end is not proven")
	}
	for _, y := range a.exchanges {
		if y.Target == x.Target && len(y.Proof) != 0 && (!x.Again || y.Again) {
			return bad("about a launch whose end is proven")
		}
		if !x.Question && !y.Question && y.Target.VM == x.Target.VM && y.Open() && !a.provenEnd(y.Target) {
			return bad("beside a request that is open")
		}
	}
	return nil
}

// provenEnd: a recorded stop can prove the end of a launch whose own request never got an answer. Nothing is open about it then.
func (a *askAttempt) provenEnd(t codec.Target) bool {
	return slices.ContainsFunc(a.exchanges, func(x Exchange) bool { return x.Target == t && len(x.Proof) != 0 })
}

// allowsReply: an exchange has one answer, and of the questions about a launch only the last can be answered.
func (a *askAttempt) allowsReply(r askRecord) error {
	bad := func(what string) error { return fmt.Errorf("%w: answer of the broker %s", ErrInvalid, what) }
	i := slices.IndexFunc(a.exchanges, func(x Exchange) bool { return x.Nonce == r.Exchange.Nonce })
	switch {
	case i < 0:
		return bad("without a question or a request")
	case !a.exchanges[i].Open():
		return bad("where there is one already")
	case r.Kind == askUnknown && a.exchanges[i].Question:
		return bad("that a question cannot have")
	}
	x := a.exchanges[i]
	for j, y := range a.exchanges {
		if y.Target == x.Target && (len(y.Proof) != 0 && (!x.Again || y.Again) || x.Question && y.Question && j > i) {
			return bad("to a question that is over")
		}
	}
	return nil
}

func (a *askAttempt) applyBroker(r askRecord) {
	if r.Kind == askSent {
		a.exchanges, a.nonces = append(a.exchanges, r.Exchange), append(a.nonces, r.Exchange.Nonce)
		return
	}
	i := slices.IndexFunc(a.exchanges, func(x Exchange) bool { return x.Nonce == r.Exchange.Nonce })
	a.exchanges[i].Unknown, a.exchanges[i].Proof = r.Exchange.Unknown, r.Exchange.Proof
}

// StoreSent syncs what is about to be sent to the broker. A nonce that any attempt in this log used is refused.
func (s *AskStore) StoreSent(ctx context.Context, attempt record.UUID, x Exchange) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, a := range s.attempts {
		if slices.Contains(a.nonces, x.Nonce) {
			return fmt.Errorf("%w: a nonce that was used", ErrInvalid)
		}
	}
	return s.exchange(ctx, askRecord{Attempt: attempt, Kind: askSent, Exchange: x.copy()})
}

// StoreProof syncs what the broker signed, together with that this exchange has its one answer.
func (s *AskStore) StoreProof(ctx context.Context, attempt record.UUID, nonce record.Hash, proof []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.exchange(ctx, askRecord{Attempt: attempt, Kind: askProof, Exchange: Exchange{Nonce: nonce, Proof: bytes.Clone(proof)}})
}

// StoreUnknown syncs that the broker itself said UNKNOWN about a request. Only then another request may follow.
func (s *AskStore) StoreUnknown(ctx context.Context, attempt record.UUID, nonce record.Hash, why string) error {
	if why = askProblem(why); why == "" {
		why = "no reason was given"
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.exchange(ctx, askRecord{Attempt: attempt, Kind: askUnknown, Exchange: Exchange{Nonce: nonce, Unknown: why}})
}

func (s *AskStore) exchange(ctx context.Context, r askRecord) error {
	if _, err := s.attempt(r.Attempt); err != nil {
		return err
	}
	return s.append(ctx, r)
}

// Exchanges gives all that an attempt that goes on sent to the broker, in its order.
func (s *AskStore) Exchanges(attempt record.UUID) ([]Exchange, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	a, err := s.attempt(attempt)
	if err != nil {
		return nil, err
	}
	var out []Exchange
	for _, x := range a.exchanges {
		out = append(out, x.copy())
	}
	return out, nil
}
