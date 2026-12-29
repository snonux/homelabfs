package participant

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// once consults every reservation again, including on entry after a
// cancelled call. An unavailable member must not hide a changed one.
func (a *Asker) once(ctx context.Context, p AskIntent) (AskNote, error) {
	for _, v := range p.Members {
		read, stop := context.WithTimeout(ctx, a.cfg.Timeout)
		got, err := a.cfg.Attempts.GetReservation(read, v)
		var unavailable bool
		if err != nil {
			unavailable = errors.Is(unread(read, err), ErrNotYet)
		}
		stop()
		if ctx.Err() != nil {
			return AskNote{}, ctx.Err()
		}
		switch {
		case unavailable:
			continue
		case errors.Is(err, coord.ErrNotFound): // D2 read it, and nobody ever deletes one
			return AskNote{Action: AskNeedsOperator, Problem: "etcd-restored"}, nil
		case err != nil:
			return AskNote{Action: AskNeedsOperator, Problem: "reservation unreadable"}, nil
		case got.Reservation.Cluster != a.cfg.Cluster || got.Reservation.Volume != v || !got.Reservation.Attempt.Valid():
			return AskNote{Action: AskNeedsOperator, Problem: "wrong reservation"}, nil
		case got.Reservation.Attempt != p.Request.Key.Attempt:
			return AskNote{Action: AskSuperseded, Problem: "another attempt reserved the volume"}, nil
		case !slices.Equal(got.Reservation.Members, p.Members):
			return AskNote{Action: AskNeedsOperator, Problem: "reservation members differ"}, nil
		}
	}
	r := p.Request
	q := newStepAsk(r)
	if r.To.Node == a.cfg.Self.Node {
		ctx, cancel := context.WithTimeout(ctx, a.cfg.Timeout)
		defer cancel()
		return a.local(ctx, r, q)
	}
	return a.remote(ctx, r, q)
}

func newStepAsk(r Request) record.StepAsk {
	q := record.StepAsk{Attempt: r.Key.Attempt, Step: r.Key.Code, To: r.To, Trigger: uint8(r.Trigger)}
	for !q.Ask.Valid() {
		rand.Read(q.Ask[:])
	}
	for _, c := range r.Closes {
		q.Closes = append(q.Closes, record.StepClose{Predecessor: c.Predecessor, Promise: bytes.Clone(c.Promise)})
	}
	return q
}

func (a *Asker) local(ctx context.Context, r Request, q record.StepAsk) (AskNote, error) {
	req, err := r.own()
	if err != nil {
		return AskNote{}, err
	}
	resp, err := a.cfg.AskSelf(ctx, req)
	if ctx.Err() != nil {
		return lost(ctx.Err()), nil
	}
	if err == nil {
		if resp.By != a.cfg.Self {
			return AskNote{}, fmt.Errorf("%w: local answer from another launch", ErrInvalid)
		}
		return answerNote(r, resp)
	}
	f, ok := (Refused{Err: err}).Reply(q)
	if !ok || f.Verdict == record.StepOtherLaunch && r.To == a.cfg.Self {
		return AskNote{}, fmt.Errorf("%w: local refusal: %w", ErrInvalid, err)
	}
	return a.refusalNote(ctx, r, f), nil
}

func lost(err error) AskNote {
	return AskNote{Action: AskRepeat, Problem: record.StepDetail(err)}
}

// There is only one ask on each session. Thus a double or late reply
// cannot reach the next ask. Transport refuses a session that already
// aged while dialling (C18). That too needs a new one.
func (a *Asker) remote(ctx context.Context, r Request, q record.StepAsk) (AskNote, error) {
	dial, stop := context.WithTimeout(ctx, a.cfg.Timeout)
	e, c, err := a.cfg.Dial(dial, r.To.Node)
	stop()
	if c != nil {
		defer func() { _ = c.Close() }()
	}
	if err != nil {
		return lost(err), nil
	}
	if c == nil || e.Cluster != r.Cluster || !e.Session.Valid() || e.Self != a.cfg.Self || !validLaunch(e.Peer) || e.Peer.Node != r.To.Node {
		return AskNote{}, fmt.Errorf("%w: wrong takeover session", ErrInvalid)
	}
	ctx, cancel := context.WithTimeout(ctx, a.cfg.Timeout)
	defer cancel()
	h := record.ControlHeader{Authority: r.Closes[0].Predecessor, Closure: r.Closure, Sender: e.Self, Receiver: e.Peer, Session: e.Session}
	if err := c.Send(ctx, h.Authority, h.Closure, q); err != nil {
		return lost(err), nil
	}
	reply, err := c.Receive(ctx)
	if ctx.Err() != nil {
		return lost(ctx.Err()), nil
	}
	if err != nil {
		return lost(err), nil
	}
	if err := record.CheckStepReply(record.NormalControl{Header: h, Payload: q}, reply); err != nil {
		return lost(err), nil
	}
	if f, ok := reply.Payload.(record.StepRefusal); ok {
		return a.refusalNote(ctx, r, f), nil
	}
	return answerNote(r, Response{By: e.Peer, Answer: reply.Payload.(record.StepAnswer).Answer})
}

func answerNote(r Request, resp Response) (AskNote, error) {
	resp.Answer = bytes.Clone(resp.Answer)
	ans, _, err := ReadResponse(r, resp)
	if err != nil {
		return AskNote{}, err
	}
	n := AskNote{Action: AskAnswered, Response: resp}
	for _, x := range ans.Results {
		switch x.Outcome {
		case Conflict:
			n.Action = AskQuarantined
			return n, nil
		case Superseded:
			n.Action = AskSuperseded
		}
	}
	return n, nil
}

func (a *Asker) refusalNote(ctx context.Context, r Request, f record.StepRefusal) AskNote {
	n := AskNote{Action: AskNeedsOperator, Refusal: &f, Problem: f.Name()}
	verdict, reason, known := f.Read()
	if !known {
		return n
	}
	switch verdict {
	case record.StepBusy, record.StepNotYet:
		n.Action = AskRepeat
	case record.StepOtherLaunch:
		n.Action = AskExclude
	case record.StepNever:
		switch reason {
		case record.StepNeverRevision:
			n.Action = AskSuperseded
			n.Floor = RevisionFloor{Node: r.To.Node, Revision: f.Kept}
		case record.StepNeverReserved:
			n.Action = AskSuperseded
		case record.StepNeverConflict:
			n.Action = AskQuarantined
		case record.StepNeverController:
			a.controller(ctx, r, &n)
		}
	case record.StepPerson:
		if reason == record.StepPersonRefused {
			a.controller(ctx, r, &n)
		}
	}
	return n
}

// A bare refusal does not establish whose attempt this is. Leave another
// node's attempt alone and never resume an earlier controller launch.
func (a *Asker) controller(ctx context.Context, r Request, n *AskNote) {
	rec, err := a.cfg.Attempts.GetAttempt(ctx, r.Key.Attempt)
	owner := rec.Attempt.Controller
	switch {
	case err != nil || rec.Attempt.Cluster != a.cfg.Cluster || rec.Attempt.Attempt != r.Key.Attempt || !owner.Node.Valid() || !owner.Incarnation.Valid():
		n.Problem = "attempt missing or unreadable"
	case owner.Node != a.cfg.Self.Node:
		n.Action = AskLeave
	case owner.Incarnation != a.cfg.Self.Incarnation:
		n.Problem = "controller-restarted"
	}
}
