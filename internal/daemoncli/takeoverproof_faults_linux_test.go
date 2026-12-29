//go:build linux

package daemoncli

import (
	"context"
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/participant"
)

// the ways in which a message between controller and node goes wrong
const (
	lostAsk    = "the ask is lost"
	lostAnswer = "the answer is lost"
	doubledAsk = "the ask comes twice"
	leftAsk    = "the session ends while the node works"
)

var errMessageLost = errors.New("the test lost a message")

// faultySession has one fault, at the first ask on it.
type faultySession struct {
	*proofSession
	fault string
}

func (s *faultySession) Send(ctx context.Context, authority record.Hash, closure record.UUID, ask any) error {
	if s.fault == lostAsk {
		return nil // as far as the sender knows
	}
	if err := s.proofSession.Send(ctx, authority, closure, ask); err != nil || s.fault != doubledAsk {
		return err
	}
	second, err := s.l.open(ctx, s.peer) // a session of its own: on one the same name twice is a fault of the sender
	if err != nil {
		return err
	}
	defer func() { _ = second.Close() }()
	if err := second.Send(ctx, authority, closure, ask); err != nil {
		return err
	}
	_, err = second.Receive(ctx) // the answer or BUSY, and the first session has ended for it
	return err
}

func (s *faultySession) Receive(ctx context.Context) (record.NormalControl, error) {
	switch s.fault {
	case lostAsk, leftAsk:
		return record.NormalControl{}, errMessageLost
	case lostAnswer:
		if _, err := s.proofSession.Receive(ctx); err != nil {
			return record.NormalControl{}, err
		}
		return record.NormalControl{}, errMessageLost
	}
	return s.proofSession.Receive(ctx)
}

// Each step at the other node has a message that is lost, comes twice or comes for a session that has ended, over
// four volumes each step has each fault, and B and C take turns as controller. All steps are answered in the end,
// and what comes late, behind C2, gets the bytes of the first time and changes nothing.
func TestProofLostDoubledAndLateMessages(t *testing.T) {
	faults := []string{lostAsk, lostAnswer, doubledAsk, leftAsk}
	for turn := range faults {
		t.Run(itoa(turn), func(t *testing.T) {
			t.Parallel()
			p := newProof(t, startEtcdMembers(t, 1), "", nil).serve(proofOptions())
			at, other := 1+turn%2, 2-turn%2
			l := p.leadAt(at, nil)
			had := map[uint16]int{}
			l.wrap = func(s *proofSession) participant.Carrier {
				had[l.now.Code]++
				if had[l.now.Code] > 1 {
					return s
				}
				for i, step := range liveSteps {
					if step == l.now.Code {
						return &faultySession{proofSession: s, fault: faults[(i+turn)%len(faults)]}
					}
				}
				return s
			}
			if err := l.reserves(60); err != nil {
				t.Fatal(err)
			}
			l.everyStep()
			for step, n := range had {
				if n != 2 {
					t.Errorf("step %d took %d sessions", step, n)
				}
			}
			l.late(other)
			l.judge()
		})
	}
}

// late sends each ask of the controller once more as it was, name and all, on a new session.
func (l *lead) late(m int) {
	l.t.Helper()
	before := stepsOnDisk(l.t, l.p.configs[m])
	s, err := l.open(l.t.Context(), m)
	if err != nil {
		l.t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	for _, step := range liveSteps {
		reply, err := askOn(l.t.Context(), s.TakeoverSession, l.me, l.auth.Closure, l.sent[step])
		if a, ok := reply.(record.StepAnswer); err != nil || !ok || string(a.Answer) != string(l.answer(step, m)) {
			l.t.Errorf("the late ask for step %d: %+v, %v", step, reply, err)
		}
	}
	if stepsOnDisk(l.t, l.p.configs[m]) != before {
		l.t.Error("a late ask wrote something")
	}
}
