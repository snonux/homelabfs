package participant

// The one place behind a Door, and who goes first (T6 slice 6i-3, C39 and C69, task ad5;
// docs/spec/Takeover/16-the-steps-at-a-serving-node.md, "The place, and who goes first").

import (
	"errors"
	"fmt"
	"sync"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/transition"
)

var (
	// ErrInstalling: an install of an authority has the door shut, or waits and goes first. Nothing
	// was looked at.
	ErrInstalling = errors.New("participant: an authority is being installed")
	// ErrAsked: the door cannot be shut or get other steps, since an ask is running.
	ErrAsked = errors.New("participant: a takeover step is being answered")
	// ErrOtherInstall is that for another install or other steps, while no ask runs.
	ErrOtherInstall = errors.New("participant: another install is at the door")
)

// place is had by one step, one install or one change of the steps at a time. It is taken at once or
// not at all, so its lock is held over nothing.
type place struct {
	sync.Mutex
	since   time.Time       // it was taken; zero: it is free
	step    *transition.Key // that has it; nil: an install has it
	marks   map[record.Hash]mark
	markFor time.Duration
}

// mark is an install that found a step here, and goes before every new ask at its next try.
type mark struct{ first, until time.Time }

// atError is a refusal by what the node is at since then.
type atError struct {
	error
	since time.Time
}

func (e *atError) Unwrap() error { return e.error }

// enter takes the place for a step. leave gives it back, once.
func (p *place) enter(k transition.Key) (leave func(), err error) {
	p.Lock()
	defer p.Unlock()
	if !p.since.IsZero() {
		if p.step == nil {
			return nil, &atError{ErrInstalling, p.since}
		}
		return nil, &atError{fmt.Errorf("%w, step %d of attempt %v", ErrBusy, p.step.Code, p.step.Attempt), p.since}
	}
	for by, m := range p.marks {
		if !time.Now().Before(m.until) {
			delete(p.marks, by)
			continue
		}
		return nil, &atError{fmt.Errorf("%w: that of %x waits and goes first", ErrInstalling, by[:8]), m.first}
	}
	p.since, p.step = time.Now(), &k
	return p.leave, nil
}

func (p *place) leave() {
	p.Lock()
	defer p.Unlock()
	p.since, p.step = time.Time{}, nil
}

func (p *place) forget() {
	p.Lock()
	defer p.Unlock()
	clear(p.marks)
}

// shut takes the place for an install, or for other steps. If a step has it and the install of by can
// be tried again, that one goes first from now on; a zero by leaves no mark.
func (p *place) shut(by record.Hash) error {
	p.Lock()
	defer p.Unlock()
	switch now := time.Now(); {
	case p.since.IsZero():
		p.since = now
		delete(p.marks, by) // this is its turn
		return nil
	case p.step == nil:
		return ErrOtherInstall
	case by != record.Hash{}:
		m := p.marks[by]
		if m.first.IsZero() {
			m.first = now
		}
		m.until = now.Add(p.markFor)
		p.marks[by] = m
	}
	return fmt.Errorf("%w, step %d of attempt %v", ErrAsked, p.step.Code, p.step.Attempt)
}

// GiveUp takes back the mark that an install of by left: it was refused before it came to the door,
// so it does not wait for a step any more (C69).
func (d *Door) GiveUp(by record.Hash) {
	d.place.Lock()
	defer d.place.Unlock()
	delete(d.place.marks, by)
}
