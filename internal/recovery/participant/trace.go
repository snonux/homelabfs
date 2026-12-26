package participant

// What a node can show a person of the attempts that stopped gates here (T6 slice 6h, C15, task
// ad5; docs/spec/Takeover/15-the-status-of-a-takeover.md, "Attempts"). Nothing here is looked at
// by a step, and it opens and ends nothing.

import (
	"bytes"
	"cmp"
	"slices"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// Trace is one attempt in this node's answer store, or that this launch stopped gates for.
type Trace struct {
	Attempt record.UUID
	// Steps were answered, by these launches, about these predecessors.
	Steps        []uint16
	Launches     []record.Launch
	Predecessors []record.Hash
	// Unanswered are the predecessors whose gates this launch stopped for the attempt, while no
	// answer of any attempt about them is stored.
	Unanswered []record.Hash
	// Unread is why an answer of the attempt cannot be read, or nil.
	Unread error
}

// Names tells whether the attempt stopped the gates under authority, or may have.
func (t Trace) Names(authority record.Hash) bool {
	return t.Unread != nil || slices.Contains(t.Predecessors, authority) || slices.Contains(t.Unanswered, authority)
}

type trace struct {
	steps    map[uint16]bool
	launches map[record.Launch]bool
	answered map[record.Hash]bool
	stopped  map[record.Hash]bool // by this launch
}

// trace is what the store notes of an attempt. The caller holds s.mu and s.shown, or is the only one.
func (s *Store) trace(attempt record.UUID) *trace {
	t := s.traces[attempt]
	if t == nil {
		t = &trace{map[uint16]bool{}, map[record.Launch]bool{}, map[record.Hash]bool{}, map[record.Hash]bool{}}
		s.traces[attempt] = t
	}
	return t
}

// added notes an answer that is stored. The caller holds s.mu, or is the only one.
func (s *Store) added(a Answer) {
	s.shown.Lock()
	defer s.shown.Unlock()
	s.gates.add(a)
	t := s.trace(a.Key.Attempt)
	t.steps[a.Key.Code], t.launches[a.Launch] = true, true
	for _, r := range a.Results {
		t.answered[r.Predecessor] = true
	}
}

// Traces lists every attempt that the store knows, by its ID. It reads no file and waits for no
// answer that is being stored.
func (s *Store) Traces() []Trace {
	s.shown.Lock()
	defer s.shown.Unlock()
	ids := map[record.UUID]bool{}
	for id := range s.traces {
		ids[id] = true
	}
	for id := range s.blocked {
		ids[id] = true
	}
	hashes := func(a, b record.Hash) int { return bytes.Compare(a[:], b[:]) }
	var out []Trace
	for id := range ids {
		t := Trace{Attempt: id, Unread: s.blocked[id]}
		if known := s.traces[id]; known != nil {
			t.Steps = sorted(known.steps, cmp.Compare)
			t.Launches = sorted(known.launches, func(a, b record.Launch) int { return bytes.Compare(a.Incarnation[:], b.Incarnation[:]) })
			t.Predecessors = sorted(known.answered, hashes)
			t.Unanswered = slices.DeleteFunc(sorted(known.stopped, hashes), func(h record.Hash) bool { return s.gates.stopped[h].answered })
		}
		out = append(out, t)
	}
	slices.SortFunc(out, func(a, b Trace) int { return bytes.Compare(a.Attempt[:], b.Attempt[:]) })
	return out
}

func sorted[K comparable](m map[K]bool, by func(a, b K) int) []K {
	var out []K
	for k := range m {
		out = append(out, k)
	}
	slices.SortFunc(out, by)
	return out
}

// Asked is the last request of an attempt's controller in this launch.
type Asked struct {
	Last time.Time // with a monotonic clock
	// Refused is what it was told, by name, or nil after an answer and while the request runs.
	// It has been the same verdict and reason without a break from Since on.
	Refused *record.StepRefusal
	Since   time.Time
}

// Asked tells of every attempt whose controller asked this launch. Nobody else's request is in
// it: whoever has not shown the right leaves no trace here.
func (d *Door) Asked() map[record.UUID]Asked {
	d.asked.Lock()
	defer d.asked.Unlock()
	out := map[record.UUID]Asked{}
	for id, a := range d.asked.by {
		if len(a.running) > 0 {
			a.Refused, a.Since = nil, time.Time{}
			a.Last = slices.MaxFunc(append(slices.Clone(a.running), a.Last), time.Time.Compare) // they begin in any order
		}
		out[id] = a.Asked
	}
	return out
}

// askNote is an attempt that was asked. Last is that of the requests which have ended.
type askNote struct {
	Asked
	running []time.Time // when each that runs began
}

// ask notes a request of the controller. The caller calls done with what became of it, and learns since when
// the attempt has been told the same refusal. A request that no controller sends (ErrInvalid) leaves no
// trace, as it was neither answered nor refused (C84).
func (d *Door) ask(r Request) (done func(error) (since time.Time)) {
	d.asked.Lock()
	defer d.asked.Unlock()
	if d.asked.by == nil {
		d.asked.by = map[record.UUID]askNote{}
	}
	a := d.asked.by[r.Key.Attempt]
	began := time.Now()
	a.running = append(a.running, began)
	d.asked.by[r.Key.Attempt] = a
	return func(err error) time.Time {
		var refused *record.StepRefusal
		if err != nil {
			ask := record.StepAsk{Attempt: r.Key.Attempt, Step: r.Key.Code}
			for _, c := range r.Closes {
				ask.Closes = append(ask.Closes, record.StepClose{Predecessor: c.Predecessor})
			}
			if body, ok := (Refused{Err: err}).Named(ask); ok {
				refused = &body
			}
		}
		d.asked.Lock()
		defer d.asked.Unlock()
		a := d.asked.by[r.Key.Attempt]
		i := slices.Index(a.running, began)
		a.running = slices.Delete(a.running, i, i+1)
		if err != nil && refused == nil {
			if d.asked.by[r.Key.Attempt] = a; len(a.running) == 0 && a.Last.IsZero() {
				delete(d.asked.by, r.Key.Attempt)
			}
			return time.Time{}
		}
		if began.After(a.Last) {
			a.Last = began
		}
		if refused == nil {
			a.Since = time.Time{}
		} else if a.Refused == nil || a.Refused.Verdict != refused.Verdict || a.Refused.Reason != refused.Reason {
			a.Since = time.Now()
		}
		a.Refused = refused
		d.asked.by[r.Key.Attempt] = a
		return a.Since
	}
}

// Needs is what a person does about a refusal, or "" if there is no more to say than its name and
// Detail. It is not WayOut, which nobody is shown before its list can be done (C46, C49).
func Needs(r record.StepRefusal) string {
	switch verdict, reason, known := r.Read(); {
	case !known:
	case verdict == record.StepNever && reason == record.StepNeverRevision:
		return "raise nothing and stop no guest: there is no safe way to raise the registry today"
	case verdict == record.StepPerson && reason == record.StepPersonRevisionAhead:
		return "raise nothing and stop no guest; look at the promise and at the controller first, which are most likely wrong"
	case verdict == record.StepPerson && (reason == record.StepPersonUncertain || reason == record.StepPersonStoreFailed):
		return "see to the disk and keep it, then restart this daemon, as this launch never answers it: not at the node of B while A's disk cannot be read. " +
			"That makes no node A or B again, so the volume needs a successor as before. The old launch then needs its own exclusion, and what was written is known from the report of this disk"
	case verdict == record.StepNever:
		return "the attempt is over; stop no guest for it"
	}
	return ""
}
