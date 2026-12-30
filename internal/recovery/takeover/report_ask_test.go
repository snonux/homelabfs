package takeover

import (
	"context"
	"errors"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/participant"
)

// wireTo is a session with peer that answers each ask with BUSY, until it is over.
type wireTo struct {
	peer record.Launch
	head record.ControlHeader
	ask  record.ReportAsk
	left int // asks before the session is over, -1 for no end
	edit func(*record.NormalControl)
	shut *int
}

func (l *wireTo) Send(_ context.Context, a record.Hash, closure record.UUID, q any) error {
	if l.left == 0 {
		return errors.New("the session is over")
	}
	l.left--
	l.ask = q.(record.ReportAsk)
	l.head = record.ControlHeader{Authority: a, Closure: closure, Session: id(99), Sender: l.peer, Receiver: launch(nodeC, lifeC)}
	return nil
}

func (l *wireTo) Receive(context.Context) (record.NormalControl, error) {
	m := record.NormalControl{Header: l.head, Payload: record.ReportPart{Ask: l.ask.Ask, State: record.ReportBusy, By: l.peer}}
	if l.edit != nil {
		l.edit(&m)
	}
	return m, nil
}

func (l *wireTo) Close() error          { *l.shut++; return nil }
func (l *wireTo) Done() <-chan struct{} { return nil }

func reportLine(t *testing.T, lines ...*wireTo) (*ReportSessions, *int, *int) {
	t.Helper()
	dials, shut := 0, 0
	return &ReportSessions{Self: id(nodeC), Clock: &clock{},
		Own: func(context.Context, ReportCall) (record.ReportPart, error) {
			return record.ReportPart{Detail: "own"}, nil
		},
		Dial: func(context.Context, record.UUID) (participant.Ends, participant.Carrier, error) {
			if dials == len(lines) {
				return participant.Ends{}, nil, errors.New("nobody listens")
			}
			l := lines[dials]
			dials++
			l.shut = &shut
			return participant.Ends{Session: id(99), Self: launch(nodeC, lifeC), Peer: l.peer}, l, nil
		}}, &dials, &shut
}

func askNo(n byte, to record.Launch) ReportCall {
	return ReportCall{Authority: record.Hash{1}, Closure: id(23), Ask: record.ReportAsk{Ask: id(n), To: to}}
}

// A session is kept from one ask to the next, and opened again once if it has ended. A new one that fails is an error,
// and the own node needs none.
func TestAReportSessionIsKept(t *testing.T) {
	b := launch(nodeB, lifeB)
	s, dials, shut := reportLine(t, &wireTo{peer: b, left: 2}, &wireTo{peer: b, left: 1})
	for n, want := range []int{1, 1, 2} {
		if part, err := s.Ask(t.Context(), askNo(byte(n+1), b)); err != nil || part.By != b || *dials != want {
			t.Fatalf("ask %d: %+v %v, %d sessions", n+1, part, err, *dials)
		}
	}
	if _, err := s.Ask(t.Context(), askNo(4, b)); err == nil || *shut != 2 {
		t.Fatalf("no session is left: %v, %d closed", err, *shut)
	}
	if part, err := s.Ask(t.Context(), askNo(5, launch(nodeC, lifeC))); err != nil || part.Detail != "own" || *dials != 2 {
		t.Fatalf("%+v %v", part, err)
	}
	s, _, shut = reportLine(t, &wireTo{peer: b, left: -1})
	if _, err := s.Ask(t.Context(), askNo(1, b)); err != nil {
		t.Fatal(err)
	}
	if s.Close(); *shut != 1 {
		t.Fatal("the end closes no session")
	}
}

// Whatever does not belong to the ask is no answer, and the session is left: what comes on it later must not come to
// the next ask.
func TestAnAnswerThatIsNotOfTheAsk(t *testing.T) {
	b := launch(nodeB, lifeB)
	part := func(f func(*record.ReportPart)) func(*record.NormalControl) {
		return func(m *record.NormalControl) {
			p := m.Payload.(record.ReportPart)
			f(&p)
			m.Payload = p
		}
	}
	for name, edit := range map[string]func(*record.NormalControl){
		"of the ask before":    part(func(p *record.ReportPart) { p.Ask = id(77) }),
		"of another launch":    part(func(p *record.ReportPart) { p.By = launch(nodeB, 88) }),
		"of another authority": func(m *record.NormalControl) { m.Header.Authority[0]++ },
		"of another session":   func(m *record.NormalControl) { m.Header.Session = id(98) },
		"of another kind":      func(m *record.NormalControl) { m.Payload = record.StepAnswer{} },
	} {
		s, _, shut := reportLine(t, &wireTo{peer: b, left: -1, edit: edit})
		if _, err := s.Ask(t.Context(), askNo(1, b)); err == nil || *shut != 1 {
			t.Errorf("%s: %v, %d closed", name, err, *shut)
		}
	}
	s, _, shut := reportLine(t, &wireTo{peer: launch(nodeA, lifeA), left: -1})
	if _, err := s.Ask(t.Context(), askNo(1, b)); err == nil || *shut != 1 {
		t.Errorf("a session with another node: %v", err)
	}
}

// The bytes of a whole end where a length says, and nothing is read behind them.
func TestFramesThatAreCut(t *testing.T) {
	raw := framed([][]byte{{1, 2, 3}, {4}})
	if got, err := framesOf(raw); err != nil || !slices.Equal(framed(got), raw) {
		t.Fatal(got, err)
	}
	for n := range len(raw) {
		if got, err := framesOf(raw[:n]); err == nil && n != 0 && n != 7 {
			t.Errorf("%d bytes give %v", n, got)
		}
	}
	if _, err := framesOf([]byte{0, 0, 0, 0}); err == nil {
		t.Error("an empty frame")
	}
	if _, err := framesOf([]byte{255, 255, 255, 255, 1}); err == nil {
		t.Error("a frame behind the end")
	}
}
