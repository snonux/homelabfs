package normalnode

// Placement request counters at frontend admission (task q15, W6, slice 1;
// docs/spec/Preferred-owner-W6-wiring.md). With ReplicationConfig.Placement
// set, a filesystem wrapped by Node.PlacementFrontend counts each original
// request it admitted once, for the installed closure, in memory only; and
// Node.PlacementSummary builds this node's PlacementSummary of the last
// five whole minutes. Counting is advisory: it never refuses or changes a
// request, and whatever it cannot count exactly makes a window INCOMPLETE
// or leaves no summary, never a low count. placement_exchange.go sends and
// collects the summaries.

import (
	"bytes"
	"context"
	"crypto/rand"
	"fmt"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/placement/count"
)

// PlacementOptions turns the counters on. Clock reads, for one instant, the
// wall clock that names one-minute buckets and a monotonic clock, which shows
// when the wall clock was stepped; nil takes time.Now's two readings.
type PlacementOptions struct {
	Clock func() (time.Time, time.Duration)

	credits count.Config // tests only; zero takes the pinned credits
}

// placementCounters are one lifetime's counters. All frontends share one
// domain incarnation, fresh per lifetime, and one serial, so no identity is
// ever reused. Its lock is taken before Replication's, never inside it.
type placementCounters struct {
	repl    *Replication
	clock   func() (time.Time, time.Duration)
	credits count.Config
	domain  record.UUID

	mu         sync.Mutex
	serial     uint64
	newest     uint64         // newest bucket the clock has named
	offset     time.Duration  // wall minus monotonic time when newest was first named
	counter    *count.Counter // for bound's closure and members, or nil
	bound      placementBinding
	summarized uint64 // window end of counter's newest summary
}

// placementBinding is what the counters need of the installed authority.
type placementBinding struct {
	generation uint64 // Replication.generation it was read at
	hash       record.Hash
	closure    record.UUID
	members    []record.UUID // sorted
	hosts      []record.UUID // S
	sequencer  record.Launch
}

// startPlacement builds the counters. It opens nothing and starts nothing.
func (n *Node) startPlacement(o *PlacementOptions) (err error) {
	if o != nil {
		n.placement, err = newPlacementCounters(n.repl, o)
	}
	return err
}

func newPlacementCounters(r *Replication, o *PlacementOptions) (*placementCounters, error) {
	p := &placementCounters{repl: r, clock: o.Clock, credits: o.credits}
	if p.clock == nil {
		start := time.Now()
		p.clock = func() (time.Time, time.Duration) {
			t := time.Now()
			return t, t.Sub(start)
		}
	}
	if _, err := rand.Read(p.domain[:]); err != nil {
		return nil, err
	}
	return p, nil
}

// placementBinding returns the binding of the installed authority, or false
// when there is none or it does not admit this launch. have is returned
// unchanged while no install ran since it was read.
func (r *Replication) placementBinding(have placementBinding) (placementBinding, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	a := r.authority
	if r.closed || a == nil || r.auth.Permitted(r.local) == 0 {
		return placementBinding{}, false
	}
	if have.generation == r.generation {
		return have, true
	}
	b := placementBinding{generation: r.generation, hash: r.hash, closure: a.Closure, sequencer: a.Sequencer, hosts: slices.Clone(a.Admitted)}
	for _, v := range a.Volumes {
		b.members = append(b.members, v.Volume)
	}
	slices.SortFunc(b.members, func(x, y record.UUID) int { return bytes.Compare(x[:], y[:]) })
	return b, true
}

// bindLocked reads the clock and follows the installed authority. It returns
// the current bucket, never older than one it returned before; behind says
// that the clock is. Without an admitting authority, or with an unusable
// clock, there are no counters. A new closure or member set starts new
// ones, complete from the next whole bucket on; so does the first authority
// after a time without one, whose requests nobody counted.
func (p *placementCounters) bindLocked() (now record.Time, bucket uint64, behind bool) {
	t, mono := p.clock()
	now = record.Time{Seconds: t.Unix(), Nanoseconds: uint32(t.Nanosecond())}
	bucket = count.BucketOf(now)
	behind = bucket < p.newest
	bucket = max(bucket, p.newest)
	stepped := p.steppedFrom(bucket, time.Duration(t.UnixNano())-mono)
	b, ok := p.repl.placementBinding(p.bound)
	if !ok {
		p.counter, p.bound = nil, placementBinding{}
		return now, bucket, behind
	}
	same := p.counter != nil && b.closure == p.bound.closure && slices.Equal(b.members, p.bound.members)
	p.bound = b
	if same {
		for ; stepped != 0 && stepped <= bucket; stepped++ {
			_ = p.counter.Flag(b.closure, stepped, count.FlagClock)
		}
		return now, bucket, behind
	}
	opened := now
	if behind { // the clock will pass the buckets up to newest a second time
		opened = record.Time{Seconds: int64(bucket)*count.BucketSeconds + 1}
	}
	p.counter, p.summarized = nil, 0
	c, err := count.NewCounter(p.repl.local, []record.UUID{p.domain}, opened, p.credits)
	if err == nil && c.Register(b.closure, b.members) == nil {
		p.counter = c
	}
	return now, bucket, behind
}

// steppedFrom makes bucket the newest and returns the first live bucket that a
// step of the wall clock spoiled, or 0. offset is wall minus monotonic time. A
// step changed it by more than the clock tolerance since the newest bucket was
// first named: that bucket was cut short or drawn out, those skipped had no
// time for requests, and the one it landed in is partial. Drift is taken up
// once per bucket, so it never adds up to a step, and an unnoticed step is far
// too short to leave a bucket empty.
func (p *placementCounters) steppedFrom(bucket uint64, offset time.Duration) (first uint64) {
	d := offset - p.offset
	if p.newest != 0 && (d > count.ClockTolerance || d < -count.ClockTolerance) {
		first = max(p.newest, bucket-min(bucket, count.LiveBuckets-1))
	}
	if first != 0 || bucket != p.newest {
		p.newest, p.offset = bucket, offset
	}
	return first
}

// observe follows the clock and the installed authority without a request.
func (p *placementCounters) observe() (bucket uint64, behind bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	_, bucket, behind = p.bindLocked()
	return bucket, behind
}

// placementOriginal is the measurement identity of one original request. It
// belongs to the first node that counts it and gets its serial and bucket
// then; owner's lock guards the other fields.
type placementOriginal struct {
	owner  atomic.Pointer[placementCounters]
	serial uint64 // 0 until it was charged
	bucket uint64
}

type placementOriginalKey struct{}

// OriginalPlacementRequest marks ctx as one original frontend request. An
// adapter that issues several commands for one request, or retries it, uses
// one such context for all of them: they count once, in the bucket of the
// first admission. A command dispatched without a mark is a request of its
// own.
func OriginalPlacementRequest(ctx context.Context) context.Context {
	return context.WithValue(ctx, placementOriginalKey{}, new(placementOriginal))
}

// charge counts one admitted request on volume.
func (p *placementCounters) charge(o *placementOriginal, volume record.UUID) {
	if !o.owner.CompareAndSwap(nil, p) && o.owner.Load() != p {
		return // another host's: counted there
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	_, bucket, behind := p.bindLocked()
	c, closure := p.counter, p.bound.closure
	if c == nil || !slices.Contains(p.bound.members, volume) {
		return
	}
	volumes := []record.UUID{volume}
	if o.serial != 0 {
		// Known: at most a late binding. One charged by earlier counters
		// flags a bucket before these started; an error says that its
		// bucket has left every window.
		_, _ = c.Bind(count.Identity{Domain: p.domain, Serial: o.serial}, closure, o.bucket, volumes)
		return
	}
	p.serial++
	o.serial, o.bucket = p.serial, bucket
	if behind {
		_ = c.Flag(closure, bucket, count.FlagClock)
	}
	if _, err := c.Charge(count.Admission{Identity: count.Identity{Domain: p.domain, Serial: o.serial}, Closure: closure, Volumes: volumes, Bucket: bucket}); err != nil {
		_ = c.Flag(closure, bucket, count.FlagMissingIdentity)
	}
}

// PlacementFrontend returns fs with its admitted requests counted, for a
// frontend bound to volume and to the serving generation view. fs itself is
// returned while Placement is off. Dispatch hands its arguments on
// unchanged and returns what fs returned.
func (n *Node) PlacementFrontend(volume, view fsapi.UUID, fs fsapi.Filesystem) fsapi.Filesystem {
	if n.placement == nil {
		return fs
	}
	return &placementFrontend{counters: n.placement, volume: volume, view: view, fs: fs}
}

type placementFrontend struct {
	counters     *placementCounters
	volume, view fsapi.UUID
	fs           fsapi.Filesystem
}

// Dispatch counts after fs admitted the command: a dispatch error means it
// was not admitted, and what it later answers (a denial too) is demand.
func (f *placementFrontend) Dispatch(ctx context.Context, r *fsapi.Request, c fsapi.Command) error {
	demand := f.demand(c) // before fs owns the arguments
	if err := f.fs.Dispatch(ctx, r, c); err != nil {
		return err
	}
	if demand {
		o, _ := ctx.Value(placementOriginalKey{}).(*placementOriginal)
		if o == nil {
			o = new(placementOriginal)
		}
		f.counters.charge(o, f.volume)
	}
	return nil
}

// demand reports whether c is a request of this frontend's volume and view
// that measures demand. References, process and descriptor ends, lock
// cancels and reap sweeps are the adapter's own bookkeeping.
func (f *placementFrontend) demand(c fsapi.Command) bool {
	switch {
	case c.Mount != f.volume, c.Generation.Valid() && c.Generation != f.view,
		(c.Handle != 0 || c.DirectoryRevision != 0) && !c.Generation.Valid(),
		(c.Operation == fsapi.RenameOp || c.Operation == fsapi.LinkOp) && c.DestinationMount != c.Mount:
		return false
	case c.Operation >= fsapi.Lookup && c.Operation <= fsapi.Sync:
		return true
	}
	return slices.Contains([]fsapi.Operation{fsapi.TryLock, fsapi.GetLock, fsapi.Unlock, fsapi.WaitLock}, c.Operation)
}

// PlacementSummary builds this node's summary, and its canonical control
// frame, for the window ending with the last whole minute, addressed to the
// installed sequencer A on session (ignored on A itself, whose summary is
// taken in process). Each window has at most one: a repeat is refused, as is
// a call without an admitting authority or while the wall clock is behind.
func (n *Node) PlacementSummary(session fsapi.UUID) ([]byte, count.Summary, error) {
	if n.placement == nil {
		return nil, count.Summary{}, fmt.Errorf("normalnode: placement counters off")
	}
	return n.placement.summary(session)
}

func (p *placementCounters) summary(session fsapi.UUID) ([]byte, count.Summary, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	now, bucket, behind := p.bindLocked()
	switch {
	case p.counter == nil:
		return nil, count.Summary{}, fmt.Errorf("%w: no placement counters", ErrNotReady)
	case behind:
		return nil, count.Summary{}, fmt.Errorf("normalnode: the wall clock is behind placement bucket %d", bucket)
	case bucket-1 <= p.summarized:
		return nil, count.Summary{}, fmt.Errorf("normalnode: placement window %d already summarized", bucket-1)
	}
	b := p.bound
	if b.sequencer == p.repl.local {
		session = b.sequencer.Incarnation
	}
	frame, s, err := p.counter.Summarize(record.ControlHeader{Authority: b.hash, Closure: b.closure, Sender: p.repl.local, Receiver: b.sequencer, Session: session}, b.closure, bucket-1, now)
	if err == nil {
		p.summarized = bucket - 1
	}
	return frame, s, err
}
