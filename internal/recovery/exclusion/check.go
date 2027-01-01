package exclusion

// What counts as a proof. Nothing here asks anybody.

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/fencebroker/codec"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/fence"
	"git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/recovery/takeover"
	"git.buetow.org/homelabfs/internal/recovery/transition"
)

type resolved []byte

func (r resolved) Resolve(record.Hash) ([]byte, error) { return r, nil }

// guard is codec.GuardState as a function.
type guard func(record.UUID, codec.NodeLaunch, codec.GuardBinding) error

func (g guard) Current(vm record.UUID, l codec.NodeLaunch, b codec.GuardBinding) error {
	return g(vm, l, b)
}

// asked: the guard of a proof in the log was asked about before the proof was stored. It is asked again before anything
// opens (T12), with a question of its own.
func asked(record.UUID, codec.NodeLaunch, codec.GuardBinding) error { return nil }

// check holds signed against the request or the question that this attempt stored, byte for byte, and gives the views that it
// closes and the floor that it makes.
func (e *Excluder) check(attempt record.UUID, x participant.Exchange, signed []byte, g guard) (views []record.UUID, _ codec.Floor, err error) {
	if x.Question {
		return e.checkAnswer(x, signed)
	}
	req, err := codec.DecodeRequest(x.Sent, codec.Form1)
	if err != nil {
		return nil, codec.Floor{}, err
	}
	v, err := codec.NewVerifier(codec.Pins{Form: codec.Form1, Run: req.Run, Recovery: attempt, PlanSHA256: req.Form1.PlanSHA256, AllowlistSHA256: e.digest, Allowlist: e.cfg.Allowlist}, resolved(signed), g)
	if err != nil {
		return nil, codec.Floor{}, err
	}
	s, err := v.Check(signed)
	if err != nil {
		return nil, codec.Floor{}, err
	}
	if !bytes.Equal(s.Body.Request, x.Sent) {
		return nil, codec.Floor{}, fmt.Errorf("%w: it is about another request", errNoProof)
	}
	if s.Body.Guard.Guard != codec.GuardID(x.Target.VM) {
		return nil, codec.Floor{}, fmt.Errorf("%w: it names the guard of another guest", errNoProof)
	}
	l := x.Target.Launch
	return req.Views, s.Floor(), v.Verify(fence.Attestation{Ref: sha256.Sum256(signed), Launch: record.Launch{Node: l.Node, Incarnation: l.Incarnation}, Views: req.Views})
}

func (e *Excluder) checkAnswer(x participant.Exchange, signed []byte) (views []record.UUID, _ codec.Floor, err error) {
	s, err := codec.OpenRecordedStop(signed, e.key)
	if err != nil {
		return nil, codec.Floor{}, err
	}
	if !bytes.Equal(participant.QuestionBytes(s.Question), x.Sent) {
		return nil, codec.Floor{}, fmt.Errorf("%w: it answers another question", errNoProof)
	}
	// The question in the answer is the stored one, so it is what this node knows by itself.
	s, err = codec.VerifyRecordedStop(codec.StopPins{Question: s.Question, AllowlistSHA256: e.digest, Allowlist: e.cfg.Allowlist}, signed)
	return s.Question.Views, s.Floor(), err
}

// Verify implements takeover.Excluder.
func (e *Excluder) Verify(_ context.Context, attempt, node record.UUID, ev []transition.Evidence) (bool, error) {
	all, err := e.cfg.Asks.Exchanges(attempt)
	if err != nil {
		return false, err
	}
	for _, x := range ev {
		i := slices.IndexFunc(all, func(y participant.Exchange) bool {
			return (node == record.UUID{} || y.Target.Launch.Node == node) && len(y.Proof) != 0 && sha256.Sum256(y.Proof) == x.Digest && bytes.Equal(y.Nonce[:], x.Locator)
		})
		if i < 0 || x.Class != transition.ClassFence {
			return false, nil
		}
		if _, _, err := e.check(attempt, all[i], all[i].Proof, asked); err != nil {
			return false, nil // the bytes are the ones that were accepted, so the log or the allowlist is not what it was
		}
	}
	return len(ev) > 0, nil
}

// Proofs implements takeover.Exclusion: one attestation for each open daemon launch whose guest launch has a proof of this
// attempt. The log has no proof of another one under this attempt.
func (e *Excluder) Proofs(ctx context.Context, c takeover.Case) ([]fence.Reply, []fence.Attestation, error) {
	runs, err := e.runs(ctx, c.Authority, c.Pair)
	if err != nil {
		return nil, nil, err
	}
	all, err := e.cfg.Asks.Exchanges(c.Attempt)
	if err != nil {
		return nil, nil, err
	}
	var out []fence.Attestation
	joined := map[record.Hash][]record.Launch{}
	for _, x := range all {
		if len(x.Proof) == 0 {
			continue
		}
		views, _, err := e.check(c.Attempt, x, x.Proof, asked)
		if err != nil {
			return nil, nil, fmt.Errorf("exclusion: a proof in the log is none any more: %w", err)
		}
		ref := record.Hash(sha256.Sum256(x.Proof))
		for _, d := range c.Open {
			if r, ok := runOf(runs, d.Launch); ok && r.Guest == x.Target && !slices.Contains(joined[ref], d.Launch) {
				joined[ref] = append(joined[ref], d.Launch)
				out = append(out, fence.Attestation{Ref: ref, Launch: d.Launch, Views: views})
			}
		}
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	e.joined = joined
	return nil, out, nil
}

// verifier is the fence.Verifier of C4. It takes an attestation only if Proofs gave it for this daemon launch, as only that
// knows the join records, and only if the proof is in the log of an attempt that goes on and still checks.
type verifier struct{ e *Excluder }

func (v verifier) Verify(a fence.Attestation) error {
	e := v.e
	e.mu.Lock()
	ok := slices.Contains(e.joined[a.Ref], a.Launch)
	e.mu.Unlock()
	if !ok {
		return fmt.Errorf("%w: launch %v is not joined to it", errNoProof, a.Launch.Incarnation)
	}
	attempts, err := e.cfg.Asks.Attempts()
	if err != nil {
		return err
	}
	for _, t := range attempts {
		if t.End != nil || t.Restarted {
			continue
		}
		all, err := e.cfg.Asks.Exchanges(t.Attempt)
		if err != nil {
			return err
		}
		for _, x := range all {
			if len(x.Proof) == 0 || sha256.Sum256(x.Proof) != a.Ref {
				continue
			}
			views, _, err := e.check(t.Attempt, x, x.Proof, asked)
			if err == nil && slices.ContainsFunc(a.Views, func(v record.UUID) bool { return !slices.Contains(views, v) }) {
				err = errors.New("exclusion: a view that is not signed")
			}
			return err
		}
	}
	return fmt.Errorf("%w: no attempt that goes on has it", errNoProof)
}
