package normalnode

// The floor of node C's return (docs/spec/Takeover/20-return-above-a-floor.md; task 9d5; off
// unless ClientOptions has both LabRestart and Retirement). A return compares every frame of
// C's journal with A's memory, and retirement takes frames out of that memory. The floor is
// where the comparison starts then: right before slot K of a proven checkpoint, in C's
// stream and in A's. A knows what lies below by the digest of its own copy of C's stream.
//
// The floor moves only with the forgetting, and A forgets only what lies at or below it.
// Once A has told it to a returning C it stands still until that return is complete.

import (
	"context"
	"maps"
	"slices"
	"sync"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery"
)

// returnFloor is A's floor for its one origin. base is nil until the first one.
type returnFloor struct {
	on bool

	mu      sync.Mutex
	base    *recovery.HistoryBase
	frozen  bool               // a returning C has it
	reports []record.NormalRef // of the completed returns
}

// give returns the floor for a C that comes back, or nil if there is none yet, and holds it
// from now on.
func (f *returnFloor) give() *recovery.HistoryBase {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.frozen = f.on
	return f.base
}

// given is the floor that the returning C has. ok is false if it was told none.
func (f *returnFloor) given() (base *recovery.HistoryBase, ok bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.base, f.frozen || !f.on
}

// completed ends the hold: report is that of a return which A has completed.
func (f *returnFloor) completed(report record.NormalRef) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reports, f.frozen = append(f.reports, report), false
}

func (f *returnFloor) returned() []record.NormalRef {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.reports)
}

// nextFloor is the floor that a checkpoint pass may move to: right before slot, if this very
// pass reads all of it from A's disk. A nil one takes nothing.
type nextFloor struct {
	slot            uint64
	grant, fragment record.NormalRef
	result          record.NormalRef
	prefix          record.Hash      // of the copy's frames from 1 up to before fragment
	last            record.NormalRef // the last of them, zero until it was read
	through         uint64           // the copy was read from 1 up to here
	own             bool             // A's own stream was read up to before grant
	done            bool             // the copy was read through result, with nothing foreign in between
	foreign         bool
	reports         map[record.NormalRef]bool // of earlier returns below it; true once read
}

// floorAt prepares the floor at the last claim of r, if that is the slot of its cut.
func (c *closure) floorAt(r *retirement, fragments []record.NormalRef) *nextFloor {
	if !c.floor.on || r.early != nil || len(r.claims) == 0 || len(fragments) != 1 {
		return nil
	}
	l := r.claims[len(r.claims)-1]
	f := &nextFloor{slot: l.slot(), grant: l.grant, fragment: fragments[0], result: l.answer.result.ref(), reports: map[record.NormalRef]bool{}}
	if f.slot != r.cut.Slot.Serial || f.slot < 2 || f.fragment.Sequence < 2 || f.fragment.Stream != f.result.Stream || f.grant.Sequence < 2 {
		return nil
	}
	for _, ref := range c.floor.returned() {
		if ref.Stream == f.fragment.Stream && ref.Sequence < f.fragment.Sequence {
			f.reports[ref] = false
		}
	}
	return f
}

// behind notes that w goes on behind ref. That frame was read just now, and those before it
// in earlier passes.
func (f *nextFloor) behind(ref record.NormalRef, w *streamWalk) {
	if f == nil {
		return
	}
	for report := range f.reports {
		f.reports[report] = f.reports[report] || report.Sequence <= ref.Sequence && w.seen.reports[report]
	}
	if ref.Stream == f.fragment.Stream && w.out.Anchor == 1 {
		f.through = ref.Sequence - 1
	}
	f.took(ref, w)
}

// took notes a frame that the pass read, in the order of its stream. w has all up to ref.
func (f *nextFloor) took(ref record.NormalRef, w *streamWalk) {
	switch {
	case f == nil:
	case ref.Stream == f.grant.Stream:
		f.own = f.own || ref.Sequence == f.grant.Sequence-1
	case ref.Stream != f.fragment.Stream:
	case ref.Sequence < f.fragment.Sequence:
		if ref.Sequence == f.through+1 {
			f.through++
		}
		if f.through+1 == f.fragment.Sequence {
			f.prefix, f.last = record.Hash(w.sums.Sum(nil)), ref
		}
		if _, ok := f.reports[ref]; ok {
			f.reports[ref] = true
		}
	case ref.Sequence > f.result.Sequence:
	case ref == f.result:
		f.done = !f.foreign
	case ref.Kind != record.NormalFragmentKind && ref.Kind != record.NormalChoiceKind && ref.Kind != record.NormalLifetimeReportKind:
		f.foreign = true
	}
}

// base is the floor once all of it was read, else nil.
func (f *nextFloor) base() *recovery.HistoryBase {
	if f == nil || !f.own || !f.done || f.last.Sequence+1 != f.fragment.Sequence {
		return nil
	}
	for read := range maps.Values(f.reports) {
		if !read {
			return nil
		}
	}
	return &recovery.HistoryBase{Own: f.grant.Sequence - 1,
		Floor: record.ReportFloor{Slot: f.slot, Through: f.last.Sequence, Last: f.last, Prefix: f.prefix}}
}

// below reports whether ref lies at or below the place of f, in one of the two streams.
func (f *nextFloor) below(ref record.NormalRef) bool {
	return ref.Stream == f.fragment.Stream && ref.Sequence < f.fragment.Sequence || ref.Stream == f.grant.Stream && ref.Sequence < f.grant.Sequence
}

// belowPlaces names all that frames has below the floor.
func (f *nextFloor) belowPlaces(refs []record.NormalRef) map[record.NormalRef]bool {
	old := map[record.NormalRef]bool{}
	for _, ref := range refs {
		if f.below(ref) {
			old[ref] = false
		}
	}
	return old
}

// moveFloor is the end of a turn that took every claim up to the floor's slot. It moves the floor
// and forgets what lies below, or does neither. A frame that A has below it and that this
// pass did not read is one that A's disk may lack: then the memory stays.
func (c *closure) moveFloor(r *retirement) {
	f, base := r.floor, r.floor.base()
	if base == nil {
		return
	}
	c.floor.mu.Lock()
	defer c.floor.mu.Unlock()
	if c.floor.frozen || c.floor.base != nil && (base.Floor.Slot <= c.floor.base.Floor.Slot || base.Own <= c.floor.base.Own || base.Floor.Through <= c.floor.base.Floor.Through) {
		return
	}
	old := f.belowPlaces(c.frames.Refs())
	for ref := range old {
		if !r.old[ref] {
			return
		}
	}
	c.floor.base = base
	for ref := range old {
		c.frames.Forget(ref)
	}
}

// above are the returns that belong to a history from base on: those whose seal lies behind it.
func (r returns) above(base *recovery.HistoryBase) returns {
	if base == nil {
		return r
	}
	i := slices.IndexFunc(r, func(x completedReturn) bool { return x.seal.Sequence > base.Own })
	if i < 0 {
		return nil
	}
	return r[i:]
}

// told are the returns whose reports C's journal has above the floor, so that C's word has them.
func (r returns) told(base *recovery.HistoryBase) returns {
	if base == nil {
		return r
	}
	return slices.DeleteFunc(slices.Clone(r), func(x completedReturn) bool { return x.report.Sequence <= base.Floor.Through })
}

// copyEnd is the last frame of this node's own copy of stream, or nil if it has none.
func (n *Node) copyEnd(ctx context.Context, stream record.OriginStream) (*record.NormalRef, error) {
	c := n.catchUp.Load()
	if c == nil {
		return nil, nil
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	if c.round == nil || c.round.receiver == nil {
		return nil, ErrNotReady
	}
	if !slices.Contains(c.round.receiver.Copies(), stream) {
		return nil, nil
	}
	src, err := c.round.receiver.Copy(stream)
	if err != nil {
		return nil, err
	}
	return src.LastFrame(ctx)
}

// copyFits reports whether A's own copy of r's stream ends in a frame that C has. The copy
// can have one whose DURABLE never came to A: were it missing at C, C's next launch would
// write another one in its place.
func (c *closure) copyFits(ctx context.Context, h *recovery.SerialHistory, r *recovery.Report) bool {
	if c.copies == nil {
		return true
	}
	if c.copies.end == nil {
		return false
	}
	last, err := c.copies.end(ctx, r.Stream)
	if err != nil {
		return false
	}
	if last == nil || last.Sequence <= h.Base.At() || r.Payload.Last != nil && *last == *r.Payload.Last {
		return true
	}
	_, now := r.Frames[*last]
	_, before := h.Before[*last]
	return now || before
}

// ReturnFloor is what A tells a C that comes back, once it has shut its earlier launch out:
// where the report must start, or nil for the whole journal. peer is C's new launch.
func (s RestartSessions) ReturnFloor(peer record.Launch) (*record.ReportFloor, error) {
	r := s.Node.repl
	if x := r.exclusion(peer.Node); x.next != peer.Incarnation {
		return nil, ErrNotReady
	}
	cl := r.clientClosure()
	if cl == nil {
		return nil, ErrNotReady
	}
	if base := cl.floor.give(); base != nil {
		floor := base.Floor
		return &floor, nil
	}
	return nil, nil
}
