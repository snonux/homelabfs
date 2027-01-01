package delivery

import (
	"context"
	"errors"
	"slices"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// Dials that may outlast their pass (SenderConfig.DialPatience).

// lateDialBound ends a dial that has no end of its own.
const lateDialBound = 10 * time.Second

// errDialing: the dial goes on behind this pass.
var errDialing = errors.New("delivery: the dial still runs")

// lateDial is one dial. peer and err are there once done is closed.
type lateDial struct {
	launch record.Launch
	cancel context.CancelFunc
	done   chan struct{}
	peer   Peer
	err    error
}

// startDials begins the missing dials side by side, and waits DialPatience for them at most.
func (s *Sender) startDials(ctx context.Context) {
	var runs []*lateDial
	for _, r := range s.cfg.Replicas {
		sess := s.sessions[r.Node]
		if r.Node == s.cfg.Self.Node || sess != nil && sess.launch == r {
			continue
		}
		d := s.dials[r.Node]
		if d == nil {
			d = s.startDial(ctx, r)
		}
		runs = append(runs, d)
	}
	patience := time.NewTimer(s.cfg.DialPatience)
	defer patience.Stop()
	for _, d := range runs {
		select {
		case <-d.done:
		case <-patience.C:
			return
		case <-ctx.Done():
			return
		}
	}
}

// startDial dials r with a context of its own, which endDials ends.
func (s *Sender) startDial(ctx context.Context, r record.Launch) *lateDial {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), lateDialBound)
	d := &lateDial{launch: r, cancel: cancel, done: make(chan struct{})}
	if s.dials == nil {
		s.dials = map[record.UUID]*lateDial{}
	}
	s.dials[r.Node] = d
	go func() {
		d.peer, d.err = s.cfg.Dial(ctx, r)
		close(d.done)
		if s.cfg.Dialed != nil && d.err == nil { // a failed one waits for the next pass, or the two would chase each other
			s.cfg.Dialed()
		}
	}()
	return d
}

// dial gives the session of a dial that has ended, or dials in the pass.
func (s *Sender) dial(ctx context.Context, r record.Launch) (Peer, error) {
	if s.cfg.DialPatience <= 0 {
		return s.cfg.Dial(ctx, r)
	}
	d := s.dials[r.Node]
	if d == nil {
		return nil, errDialing
	}
	select {
	case <-d.done:
		delete(s.dials, r.Node)
		d.cancel()
		return d.peer, d.err
	default:
		return nil, errDialing
	}
}

// endDials ends the dials to everybody but keep, and waits for them.
func (s *Sender) endDials(keep []record.Launch) (err error) {
	for node, d := range s.dials {
		if slices.Contains(keep, d.launch) {
			continue
		}
		d.cancel()
		<-d.done
		if d.err == nil {
			err = errors.Join(err, d.peer.Close())
		}
		delete(s.dials, node)
	}
	return err
}
