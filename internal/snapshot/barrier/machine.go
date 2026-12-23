package barrier

import (
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"slices"
	"sort"
	"sync"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/retention"
	"git.buetow.org/homelabfs/internal/snapshot"
)

// Gate closes and reopens mutation and transaction admission for every
// origin of a closure (the I6-equivalent gate). Close returns nil only once
// admitted work is drained and caches cannot bypass the gate; an error is
// retried until gate_ms expires.
//
// Open must be idempotent. It also runs at the start over a log that holds
// any set, because the gate may have outlived the last machine: it ends only
// this barrier's closing of admission, never one that another owner holds.
// Both methods must return when ctx ends. Service bounds an Open to 500 ms
// inside an admin call and inside NewService, and to 60 s in its driver,
// which retries a failed or cut-short Open until it succeeds; so an Open must
// be able to finish within 60 s, and to be called again after it was cut
// short.
type Gate interface {
	Close(ctx context.Context, closure record.UUID) error
	Open(ctx context.Context, closure record.UUID) error
}

// Capture is a durable closure cut: the checkpoint digest, the authority it
// was captured under, the per-volume cuts and the SNAPSHOT floor of every
// stream.
type Capture struct {
	Authority  record.Hash
	Checkpoint record.Hash
	Cuts       []record.NormalCut
	Floors     []snapshot.Floor
}

// Capturer captures a durable closure checkpoint at the gate. Capture must
// return when ctx ends.
type Capturer interface {
	Capture(ctx context.Context, closure record.UUID) (Capture, error)
}

// Pinner holds the retention pins of each set. SetPins replaces the set's
// pins (nil clears them) and must be idempotent. It gets no context, and it
// holds the machine while it runs: neither a deadline, an abort nor
// Service.Close can end it, so it must return promptly by itself.
type Pinner interface {
	SetPins(set record.UUID, pins []retention.Pin) error
}

// Point is a step boundary at which a test may crash the machine.
type Point string

// Step boundaries. Each fires right after the named effect.
const (
	PointRequested Point = "requested" // kind 24 REQUESTED durable
	PointGated     Point = "gated"     // gate closed (RAM)
	PointCaptured  Point = "captured"  // capture returned, CUT not yet written
	PointCut       Point = "cut"       // kind 24 CUT durable, pins not installed
	PointPinned    Point = "pinned"    // SNAPSHOT pins installed
	PointAck       Point = "ack"       // first kind 25 durable
	PointDecided   Point = "decided"   // A and B hold the decision, no terminal record
	PointReleased  Point = "released"  // kind 24 RELEASED durable, gate not reopened
	PointAborted   Point = "aborted"   // kind 24 ABORTED durable, gate not reopened
	PointRecovered Point = "recovered" // restart abort durable, gate not reopened
)

// AllPoints are the barrier step boundaries (PointRecovered is Open's own).
var AllPoints = []Point{PointRequested, PointGated, PointCaptured, PointCut, PointPinned, PointAck, PointDecided, PointReleased, PointAborted}

// ErrCrash is returned when Config.Crash simulated a crash at a point. The
// effect named by the point is done (durable when it is a record); the
// machine must be discarded.
var ErrCrash = errors.New("barrier: simulated crash")

// Config wires one Machine. Authority is the installed authority, Creator
// this A (it must be Authority.Sequencer), Holder the hold tool identity the
// approved plan names. Now is A's monotonic clock. Conflict, when set,
// reports a transition, loss, emergency, membership change or trim lease
// holding the closure; it is read at B0 only. Current, when set, reports why
// Authority no longer holds. It is read at every step, at every hold-ack and
// right before CUT and RELEASED are written; an error ends the barrier with
// ABORTED(transition), so no set completes after the authority changed.
// Replaced says that this process already ran a barrier service: a set it left
// open ended with that install (transition), not with a restart. Crash is the
// simulator hook.
type Config struct {
	Authority record.NormalAuthority
	Creator   record.Launch
	Holder    string
	Gate      Gate
	Capture   Capturer
	Pins      Pinner
	Now       func() time.Duration
	Conflict  func() error
	Current   func() error
	Replaced  bool
	Crash     func(Point) bool
	// Signer is the pinned signer of the recovery-set seals; without one every
	// REPLACE is refused. Referenced returns nil only when no restore, catch-up
	// or transfer pin names the set. It is asked for a new RETIRE or DISCARD and
	// again before Open completes a decided one. Without it no RETIRE takes
	// effect, but a DISCARD does: whoever lets a node use a set must set it.
	Signer     ed25519.PublicKey
	Referenced func(set record.UUID) error
}

type ackKey struct {
	node    record.UUID
	dataset string
}

type ackState struct {
	ref    record.NormalRef
	digest [32]byte
	ack    snapshot.HoldAck
}

// setState is everything the log says about one set, plus its last step.
type setState struct {
	requested snapshot.Barrier
	first     record.NormalRef   // its REQUESTED
	last      record.NormalRef   // what the next kind 24 names as Previous
	ends      []record.NormalRef // every terminal record: one per sequencer that ended it
	terminal  *snapshot.Barrier
	cut       *snapshot.Barrier
	cutRef    *record.NormalRef
	acks      map[ackKey]ackState
	release   *snapshot.BackupRelease // the latest kind 26 that A and B hold: it decides the pins
	releases  map[snapshot.Mode]*releaseState
	asked     []byte // the kind 26 payload B was asked to decide; no record yet
	step      int
}

// active is the RAM state of the one running barrier.
type active struct {
	set     record.UUID
	st      *setState
	allow   admin.SnapshotAllowlist
	entries map[ackKey]admin.SnapshotAllowlistEntry
	start   time.Duration
	gated   bool
	end     *snapshot.Barrier // the chosen terminal record: from here on A asks B for no other
}

// Machine is the barrier machine of one closure on its sequencer. It is not
// safe for concurrent use.
type Machine struct {
	cfg      Config
	log      Records
	authHash record.Hash
	sets     map[record.UUID]*setState
	active   *active
	reopen   bool   // Gate.Open is still due after a terminal record; retried
	stepped  func() // set by Service: called after every step of Advance
}

// Open replays the records of every earlier sequencer, reinstalls every set's
// pins, ends every set that has no terminal record and then reopens admission
// when there is any set. A set that an earlier sequencer decided ends that
// way, because it may have been reported so; every other one ends
// ABORTED(restart), or ABORTED(transition) with Config.Replaced. Either way B
// records the decision first. A decided release without a record is completed in
// the same way (complete). Open never gates or captures. When the pins or a
// record fail, Open fails with the gate as it found it: the caller keeps
// admission and retention stopped and retries. A failed reopen stays pending
// (ReopenPending).
func Open(ctx context.Context, log Records, cfg Config) (*Machine, error) {
	h, err := record.NormalAuthorityHash(cfg.Authority)
	if err != nil {
		return nil, err
	}
	if cfg.Creator != cfg.Authority.Sequencer || cfg.Gate == nil ||
		cfg.Capture == nil || cfg.Pins == nil || cfg.Now == nil || cfg.Holder == "" {
		return nil, errors.New("barrier: incomplete config, or this node is not the sequencer")
	}
	m := &Machine{cfg: cfg, log: log, authHash: h, sets: map[record.UUID]*setState{}}
	if err := m.replay(log.Entries()); err != nil {
		return nil, fmt.Errorf("barrier: replay: %w", err)
	}
	if err := m.recover(ctx); err != nil {
		return nil, err
	}
	return m, nil
}

func (m *Machine) sortedSets() []record.UUID {
	out := make([]record.UUID, 0, len(m.sets))
	for s := range m.sets {
		out = append(out, s)
	}
	sort.Slice(out, func(i, j int) bool { return string(out[i][:]) < string(out[j][:]) })
	return out
}

func (m *Machine) recover(ctx context.Context) error {
	// Pins come first: they follow from the CUT record alone, and nothing may
	// be trimmed or admitted before they are held.
	if err := m.installAllPins(); err != nil {
		return err
	}
	for _, set := range m.sortedSets() {
		st := m.sets[set]
		if st.terminal != nil {
			continue
		}
		if err := m.end(ctx, st); err != nil {
			return err
		}
		if m.crash(PointRecovered) {
			return ErrCrash
		}
	}
	for _, set := range m.sortedSets() {
		if err := m.complete(ctx, m.sets[set]); err != nil {
			return err
		}
	}
	// The gate may have outlived the last machine, closed by a set ended
	// just now or by one whose reopen was still pending.
	m.reopen = len(m.sets) > 0
	_ = m.reopenGate(ctx) // a failure stays pending and is retried
	return nil
}

// end decides and writes the terminal record of a set an earlier machine left
// open. What the latest known decision says stays. It is decided again in this
// epoch: a node outside this pair may hold another decision, of an epoch in
// between that never took effect, and that one must lose from now on.
func (m *Machine) end(ctx context.Context, st *setState) error {
	b := m.terminal(st, snapshot.PhaseAborted)
	b.Reason = snapshot.ReasonRestart
	if m.cfg.Replaced {
		b.Reason = snapshot.ReasonTransition
	}
	if body := m.log.Decided(st.requested.Set); body != nil {
		var err error
		if b, err = snapshot.DecodeBarrier(body); err != nil {
			return fmt.Errorf("barrier: the decision for set %s: %w", st.requested.Set, err)
		}
	}
	if err := m.checkBarrier(st, b); err != nil {
		return fmt.Errorf("barrier: the decision for set %s: %w", st.requested.Set, err)
	}
	if err := m.decide(ctx, b); err != nil {
		return err
	}
	_, err := m.append(ctx, b)
	return err
}

// decide has B and A record that the set of b ends with b.
func (m *Machine) decide(ctx context.Context, b snapshot.Barrier) error {
	body, err := snapshot.EncodeBarrier(b)
	if err != nil {
		return err
	}
	if err := m.log.Decide(ctx, body); err != nil {
		return partner(err)
	}
	if m.crash(PointDecided) {
		return ErrCrash
	}
	return nil
}

// terminal is the set's terminal record of phase, without what the phase adds.
func (m *Machine) terminal(st *setState, phase snapshot.Phase) snapshot.Barrier {
	b := st.requested
	b.Phase, b.Previous = phase, ptrTo(st.last)
	return b
}

func (m *Machine) installAllPins() error {
	for _, set := range m.sortedSets() {
		if err := m.installPins(set); err != nil {
			return fmt.Errorf("barrier: pins of set %s: %w", set, err)
		}
	}
	return nil
}

func (m *Machine) installPins(set record.UUID) error {
	st := m.sets[set]
	return m.cfg.Pins.SetPins(set, snapshot.Pins(st.cut, st.release))
}

func (m *Machine) crash(p Point) bool { return m.cfg.Crash != nil && m.cfg.Crash(p) }

// pinnedSets says for each terminal set that still holds pins what ends them.
func (m *Machine) pinnedSets() (out []string) {
	for _, set := range m.sortedSets() {
		st := m.sets[set]
		if st.terminal == nil || len(snapshot.Pins(st.cut, st.release)) == 0 {
			continue
		}
		needs := "DISCARD"
		if st.release != nil {
			if needs = "RETIRE"; m.cfg.Referenced == nil {
				needs += ", which this node refuses because it does not survey who uses the backup"
			}
		}
		out = append(out, fmt.Sprintf("set %s needs a %s", set, needs))
	}
	return out
}

func (m *Machine) append(ctx context.Context, b snapshot.Barrier) (record.NormalRef, error) {
	body, err := snapshot.EncodeBarrier(b)
	if err != nil {
		return record.NormalRef{}, err
	}
	ref, err := m.log.Append(ctx, m.cfg.Creator, snapshot.BarrierKind, body)
	if err != nil {
		return record.NormalRef{}, err
	}
	return ref, m.applyBarrier(ref, b)
}

func ptrTo[T any](v T) *T { return &v }

// MemPins is an in-memory Pinner: the RAM pin table a restart loses. It is
// safe for concurrent use: the driver installs pins while others read them.
type MemPins struct {
	mu   sync.Mutex
	sets map[record.UUID][]retention.Pin
}

// SetPins replaces the set's pins.
func (p *MemPins) SetPins(set record.UUID, pins []retention.Pin) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.sets == nil {
		p.sets = map[record.UUID][]retention.Pin{}
	}
	if len(pins) == 0 {
		delete(p.sets, set)
		return nil
	}
	p.sets[set] = slices.Clone(pins)
	return nil
}

// Pins returns every held pin, ordered by holder then position.
func (p *MemPins) Pins() []retention.Pin {
	p.mu.Lock()
	defer p.mu.Unlock()
	var out []retention.Pin
	for _, ps := range p.sets {
		out = append(out, ps...)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].ID != out[j].ID {
			return out[i].ID < out[j].ID
		}
		return string(out[i].Stream.Origin[:]) < string(out[j].Stream.Origin[:])
	})
	return out
}
