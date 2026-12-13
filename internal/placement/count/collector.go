package count

import (
	"bytes"
	"errors"
	"fmt"
	"sort"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// Collector timing (Preferred-owner.md, "Bucket clock tolerance").
const (
	CollectionDeadline = 90 * time.Second
	ClockTolerance     = 5 * time.Second
)

// ErrRejected reports a summary the collector refused; it never counts as
// zero, so its host's round stays incomplete unless another summary lands.
var ErrRejected = errors.New("placement summary rejected")

func rejected(format string, args ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{ErrRejected}, args...)...)
}

// Verdict is the result of an Offer that was not rejected.
type Verdict uint8

const (
	Accepted Verdict = iota + 1 // stored and placed in its round
	Held                        // early within the clock tolerance; joins the next round when it opens
)

// Cause is a bitset of the reasons a host makes a round incomplete.
type Cause uint8

const (
	CauseMissing   Cause = 1 << iota // no accepted summary
	CauseFlagged                     // INCOMPLETE summary
	CauseChainGap                    // accepted as a new chain base
	CauseClock                       // Sent outside the 5 s tolerance
	CauseDuplicate                   // more than one accepted summary
)

// HostCount is one host's closure count in a round.
type HostCount struct {
	Node     record.UUID
	Requests uint64
}

// Round is a closed collection round, consumed once.
type Round struct {
	Round, Last uint64
	Complete    bool
	Counts      []HostCount // one per installed host, sorted by node
	Summaries   []record.Hash
	Causes      map[record.UUID]Cause
}

type stored struct {
	launch record.Launch
	serial uint64
	hash   record.Hash
}

type placed struct {
	hash     record.Hash
	requests uint64
	causes   Cause
}

type openRound struct {
	number, last uint64
	deadline     time.Duration
	closed       bool
	got          map[record.UUID]*placed
}

type heldFrame struct {
	frame []byte
	wall  record.Time
}

// Collector is the sequencer-side summary collector for one closure under
// one installed authority. Its state is neither transferred nor persisted.
type Collector struct {
	self      record.Launch
	authority record.Hash
	closure   record.UUID
	members   []record.UUID
	hosts     map[record.UUID]record.Launch
	stored    map[record.UUID]stored
	rounds    map[uint64]*openRound
	newest    uint64
	opened    uint64
	held      []heldFrame
}

// NewCollector starts a collector. hosts are the current launches of the
// closure's installed S, including self.
func NewCollector(self record.Launch, authority record.Hash, closure record.UUID, members []record.UUID, hosts []record.Launch) (*Collector, error) {
	if closure == (record.UUID{}) || len(members) == 0 || len(members) > MaxVolumes || !sortedUUIDs(members) || len(hosts) == 0 {
		return nil, fmt.Errorf("%w: collector configuration", ErrInvalid)
	}
	c := &Collector{self: self, authority: authority, closure: closure, members: append([]record.UUID(nil), members...),
		hosts: map[record.UUID]record.Launch{}, stored: map[record.UUID]stored{}, rounds: map[uint64]*openRound{}}
	for _, h := range hosts {
		if _, dup := c.hosts[h.Node]; dup || h.Node == (record.UUID{}) {
			return nil, fmt.Errorf("%w: collector hosts", ErrInvalid)
		}
		c.hosts[h.Node] = h
	}
	if c.hosts[self.Node] != self {
		return nil, fmt.Errorf("%w: collector is not an installed host", ErrInvalid)
	}
	return c, nil
}

// SetLaunch installs a host's new current launch; the old launch's
// summaries are rejected from then on.
func (c *Collector) SetLaunch(l record.Launch) error {
	if _, ok := c.hosts[l.Node]; !ok {
		return fmt.Errorf("%w: launch of a host outside S", ErrInvalid)
	}
	c.hosts[l.Node] = l
	return nil
}

// Open opens the round for window end last once the collector's wall clock
// reads (last+1)*60; its deadline is 90 s later on the monotonic clock.
// Held summaries for this window join it.
func (c *Collector) Open(last uint64, wall record.Time, mono time.Duration) error {
	if last < WindowBuckets || last <= c.newest {
		return fmt.Errorf("%w: round %d is not newer than %d", ErrInvalid, last, c.newest)
	}
	if wall.Seconds < 0 || uint64(wall.Seconds) < (last+1)*BucketSeconds {
		return fmt.Errorf("%w: round %d opened before its window ended", ErrInvalid, last)
	}
	c.opened++
	r := &openRound{number: c.opened, last: last, deadline: mono + CollectionDeadline, got: map[record.UUID]*placed{}}
	c.rounds[last], c.newest = r, last
	for id := range c.rounds {
		if id+LiveBuckets <= last {
			delete(c.rounds, id)
		}
	}
	held := c.held
	c.held = nil
	for _, h := range held {
		if s, err := c.check(h.frame); err == nil && s.Last == last {
			_ = c.place(r, s, h.frame, h.wall)
		}
	}
	return nil
}

// Offer validates one received frame at the collector's wall and monotonic
// times and places it in its round, holds it, or rejects it (ErrRejected).
func (c *Collector) Offer(frame []byte, wall record.Time, mono time.Duration) (Verdict, error) {
	s, err := c.check(frame)
	if err != nil {
		return 0, err
	}
	r := c.rounds[s.Last]
	switch {
	case r == nil && c.newest > 0 && s.Last == c.newest+1:
		opens := record.Time{Seconds: int64((s.Last + 1) * BucketSeconds)}
		if !within(wall, opens, ClockTolerance) {
			return 0, rejected("future window %d", s.Last)
		}
		c.held = append(c.held, heldFrame{frame: append([]byte(nil), frame...), wall: wall})
		return Held, nil
	case r == nil && s.Last > c.newest:
		return 0, rejected("future window %d", s.Last)
	case r == nil:
		return 0, rejected("stale window %d", s.Last)
	case r.closed || mono > r.deadline:
		return 0, rejected("late for round %d", s.Last)
	}
	if err := c.place(r, s, frame, wall); err != nil {
		return 0, err
	}
	return Accepted, nil
}

// check decodes and applies the context rules that do not depend on rounds.
func (c *Collector) check(frame []byte) (Summary, error) {
	s, err := DecodeSummary(frame)
	if err != nil {
		return Summary{}, rejected("%v", err)
	}
	h := s.Header
	if h.Authority != c.authority || h.Closure != c.closure {
		return Summary{}, rejected("not the installed authority")
	}
	if h.Receiver != c.self {
		return Summary{}, rejected("not addressed to this collector")
	}
	if cur, ok := c.hosts[h.Sender.Node]; !ok || cur != h.Sender {
		return Summary{}, rejected("sender is not the host's current launch")
	}
	if err := CheckMembers(s, c.members); err != nil {
		return Summary{}, rejected("%v", err)
	}
	return s, nil
}

// place applies the serial and chain rules, stores the entry and records the
// summary in round r.
func (c *Collector) place(r *openRound, s Summary, frame []byte, wall record.Time) error {
	node := s.Header.Sender.Node
	st, ok := c.stored[node]
	base := ok && (st.launch == s.Header.Sender || (s.Predecessor != nil && st.launch == *s.Predecessor))
	if base && s.Serial <= st.serial {
		return rejected("serial %d not above %d", s.Serial, st.serial)
	}
	var causes Cause
	if s.Previous != nil && (!base || st.hash != *s.Previous) {
		causes |= CauseChainGap
	}
	if s.Continuity == Incomplete {
		causes |= CauseFlagged
	}
	if !within(s.Sent, wall, ClockTolerance) {
		causes |= CauseClock
	}
	hash := frameHash(frame)
	c.stored[node] = stored{launch: s.Header.Sender, serial: s.Serial, hash: hash}
	if prev := r.got[node]; prev != nil {
		causes |= prev.causes | CauseDuplicate
	}
	r.got[node] = &placed{hash: hash, requests: s.Requests(), causes: causes}
	return nil
}

// Close consumes the round for window end last once its deadline passed.
func (c *Collector) Close(last uint64, mono time.Duration) (Round, error) {
	r := c.rounds[last]
	if r == nil || r.closed {
		return Round{}, fmt.Errorf("%w: round %d not open", ErrInvalid, last)
	}
	if mono < r.deadline {
		return Round{}, fmt.Errorf("%w: round %d before its deadline", ErrInvalid, last)
	}
	r.closed = true
	out := Round{Round: r.number, Last: last, Complete: true, Causes: map[record.UUID]Cause{}}
	for node := range c.hosts {
		p := r.got[node]
		if p == nil {
			p = &placed{causes: CauseMissing}
		} else {
			out.Summaries = append(out.Summaries, p.hash)
		}
		if p.causes != 0 {
			out.Causes[node], out.Complete = p.causes, false
		}
		out.Counts = append(out.Counts, HostCount{Node: node, Requests: p.requests})
	}
	sort.Slice(out.Counts, func(i, j int) bool { return bytes.Compare(out.Counts[i].Node[:], out.Counts[j].Node[:]) < 0 })
	sort.Slice(out.Summaries, func(i, j int) bool { return bytes.Compare(out.Summaries[i][:], out.Summaries[j][:]) < 0 })
	return out, nil
}

// within reports |a-b| <= tol without overflow.
func within(a, b record.Time, tol time.Duration) bool {
	ds := a.Seconds - b.Seconds
	limit := int64(tol/time.Second) + 1
	if ds > limit || ds < -limit {
		return false
	}
	d := time.Duration(ds)*time.Second + time.Duration(a.Nanoseconds) - time.Duration(b.Nanoseconds)
	return d <= tol && d >= -tol
}
