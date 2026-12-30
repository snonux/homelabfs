package recovery

import (
	"maps"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
)

// SerialFrontiers comes from continuous A under the same serialization as
// the read of its journal. Next is the allocator's next position, Issued
// is the flushed grant frontier and Published is the exact visible cut.
// A nil Published means a known empty view. Unknowns withhold Frontiers.
type SerialFrontiers struct {
	Next, Issued uint64
	Published    *record.SelectedRef
}

// SerialHistory covers a reconciliation of one remote origin under continuous
// A. The caller supplies the complete synced journal from position one, plus
// every other durable assertion known to A. This path has no trim, owner
// writes or transactions, and no prior seals but those of Returns. A report
// cannot establish continuity or publication.
type SerialHistory struct {
	Authority  record.NormalAuthority
	Stream     record.OriginStream
	Origin     record.Launch
	Continuous bool
	Frontiers  *SerialFrontiers
	Frames     []Frame
	Assertions []segment.DurableAssertion
	// Partner optionally supplies B's entire original stream as retained
	// by A, in position order. Only fully published B and C histories
	// can use it. Nil preserves the single-origin restriction.
	Partner []Frame
	// Settled is Ledger.Settled. With a Partner it stays unused: the grant to
	// stage must be the only open one, and Origin the only origin.
	Settled bool
	// Returns are the reports of the returns that the origin completed before, in order;
	// the last one is by Origin itself. A's seal of each is in Frames. Before are all
	// frames of the origin's stream by launches before Origin, and these reports.
	// Both exclude a Partner. See serial_returns.go.
	Returns [][]byte
	Before  map[record.NormalRef][]byte
	// Base, if not nil: the history starts at the slot of a checkpoint. Excludes a Partner.
	Base *HistoryBase
	// Copies: A takes copies of other streams, so its own one has the checkpoints of its
	// receivers. They belong to no slot.
	Copies bool
}

// HistoryBase is where a history starts whose older part a checkpoint has proved (Takeover
// part 20): Frames begin with the grant of Floor.Slot, right behind the position Own of A's
// stream. Returns are those that A sealed behind it, and Before has the frames above Floor and
// the reports of these returns.
type HistoryBase struct {
	Own   uint64
	Floor record.ReportFloor
}

// Slots is how many slots lie before the history; 0 for a whole one.
func (b *HistoryBase) Slots() uint64 {
	if b == nil {
		return 0
	}
	return b.Floor.Slot - 1
}

// At is how far the floor covers the origin's stream; 0 without one.
func (b *HistoryBase) At() uint64 { return b.floor().At() }

func (b *HistoryBase) own() uint64 {
	if b == nil {
		return 0
	}
	return b.Own
}

func (b *HistoryBase) floor() *record.ReportFloor {
	if b == nil {
		return nil
	}
	return &b.Floor
}

func (h SerialHistory) graphBase() record.GraphBase {
	if h.Base == nil {
		return nil
	}
	return record.GraphBase{h.Stream: h.Base.Own, h.Base.Floor.Last.Stream: h.Base.Floor.Through}
}

// Reconcile derives grant decisions from the bytes A would have to
// preserve for G-10. It does not write a seal or install the successor.
func (h SerialHistory) Reconcile(s Submission) Reconciliation {
	if !h.Continuous || h.Frontiers == nil {
		return stop(Waiting, ReasonSequencer)
	}
	a := h.Authority
	hash, err := record.NormalAuthorityHash(a)
	if err != nil || !inventoryVolume(a, h.Stream) || !h.Stream.Journal.Valid() || h.Stream.Origin != a.Sequencer.Node ||
		s.Old != h.Origin || !slices.Contains(a.Admitted, h.Origin.Node) || !h.Origin.Incarnation.Valid() {
		return stop(Quarantined, "ledger-identity")
	}
	if len(a.Volumes) != 1 || h.Origin.Node == a.Sequencer.Node || h.Origin.Node == a.OwnerPartner.Node || !h.fits(s) {
		return stop(Waiting, ReasonUnknownBoundary)
	}
	if h.Frontiers.Next != h.Base.own()+uint64(len(h.Frames))+1 {
		return stop(Quarantined, "ledger-end")
	}
	att, err := segment.DecodeExclusionAttestation(s.Attestation)
	if err != nil || att.Old != h.Origin {
		return stop(Quarantined, "ledger-exclusion")
	}
	l := Ledger{Authority: a, Old: h.Origin, Continuous: true, Settled: h.Settled && h.Partner == nil, Assertions: slices.Clone(h.Assertions),
		RetainedFrames: make(map[record.NormalRef][]byte), Floor: h.Base.floor()}
	b := serialBuilder{base: h.Base, below: h.graphBase(), copies: h.Copies, l: &l, partner: h.Partner, before: h.Before, hash: hash, front: *h.Frontiers, claims: make(map[record.NormalRef]*serialClaim)}
	if !b.launchesOf(h.Origin, h.Returns) || h.Partner != nil && len(h.Returns) != 0 {
		return stop(Quarantined, "ledger-returns")
	}
	if h.Base != nil && (h.Partner != nil || !b.startAt(h.Frames)) {
		return stop(Quarantined, "ledger-base")
	}
	if reason := b.read(h.Stream, h.Frames); reason != "" {
		if reason == "ledger-scope" {
			return stop(Waiting, reason)
		}
		return stop(Quarantined, reason)
	}
	if l.IssuedThrough != b.front.Issued || !sameSelected(b.published, b.front.Published) {
		return stop(Quarantined, "ledger-frontiers")
	}
	if h.Partner != nil {
		old, ok := b.oldLedger(s)
		if !ok {
			return stop(Quarantined, "ledger-partner")
		}
		l = old
	}
	if len(h.Returns) != 0 {
		if l, err = b.lastLedger(); err != nil {
			return stop(Quarantined, "ledger-returns")
		}
	}
	out := Reconcile(l, s)
	if out.Hold == Running && !b.matches(h.Frames, s) {
		return stop(Quarantined, "ledger-report")
	}
	return out
}

// Bound the joint graph before decoding. The graph format has room for
// 4096 frames. A larger inventory needs a different recovery path.
func (h SerialHistory) fits(s Submission) bool {
	if len(h.Frames) > 4096 || len(h.Assertions) > 4096 || len(s.Reports) > 4096 {
		return false
	}
	left, room := 4096-len(h.Frames), 64<<20
	if len(h.Partner) > left {
		return false
	}
	left -= len(h.Partner)
	if len(h.Before) > left {
		return false
	}
	left -= len(h.Before)
	for _, raw := range h.Before {
		if len(raw) > room {
			return false
		}
		room -= len(raw)
	}
	for _, frames := range [][]Frame{h.Frames, h.Partner} {
		for _, f := range frames {
			if len(f.Raw) > room {
				return false
			}
			room -= len(f.Raw)
		}
	}
	for _, r := range s.Reports {
		if len(r.Prior) != 0 || len(r.Frames) > left || len(r.Raw) > room {
			return false
		}
		left -= len(r.Frames)
		room -= len(r.Raw)
		for _, raw := range r.Frames {
			if len(raw) > room {
				return false
			}
			room -= len(raw)
		}
	}
	return true
}

type serialBuilder struct {
	base      *HistoryBase
	below     record.GraphBase
	copies    bool
	partner   []Frame
	before    map[record.NormalRef][]byte
	launches  []record.Launch    // of the origin, in order; the last one is l.Old
	returns   []record.NormalRef // the report that begins each launch but the first
	now       int                // the launch that A's stream has come to
	l         *Ledger
	hash      record.Hash
	front     SerialFrontiers
	published *record.SelectedRef
	claims    map[record.NormalRef]*serialClaim
	current   *serialClaim
}

type serialClaim struct {
	raw                []byte
	adopted            *record.Adoption // a seal let the next launch end it
	grant              record.NormalGrant
	prepared, accepted record.NormalRef
	selection          *record.SelectedRef
	choice             record.NormalRef
}

func sameSelected(a, b *record.SelectedRef) bool {
	return a == b || a != nil && b != nil && *a == *b
}

// startAt begins right before the grant of the base's slot, whose predecessor is the cut there.
func (b *serialBuilder) startAt(frames []Frame) bool {
	if len(frames) == 0 || b.base.Own == 0 {
		return false
	}
	r, err := record.DecodeNormal(frames[0].Raw)
	g, ok := r.Payload.(record.NormalGrant)
	slot := b.base.Floor.Slot
	if err != nil || !ok || g.Slot.Serial != slot || slot < 2 || g.Predecessor == nil || g.Predecessor.Slot.Serial != slot-1 {
		return false
	}
	b.l.IssuedThrough, b.published = slot-1, g.Predecessor
	return true
}

func (b *serialBuilder) read(stream record.OriginStream, frames []Frame) string {
	for i, f := range frames {
		ref, err := record.NormalReference(f.Raw)
		if err != nil || ref != f.Ref || ref.Stream != stream || ref.Sequence != b.base.own()+uint64(i)+1 || ref.Creator != b.l.Authority.Sequencer {
			return "ledger-frame"
		}
		r, err := record.DecodeNormal(f.Raw)
		if err != nil {
			return "ledger-frame"
		}
		switch p := r.Payload.(type) {
		case record.NormalGrant:
			if p.OriginLaunch != b.launches[b.now] && (b.partner == nil || p.OriginLaunch != b.l.Authority.OwnerPartner) {
				return "ledger-scope"
			}
			if !b.grant(ref, r.Operation, p) {
				return "ledger-grant"
			}
			b.current.raw = f.Raw
		case record.LifetimeSeal:
			if !b.seal(p) {
				return "ledger-seal"
			}
		case record.MemoryAcceptance:
			if !b.accept(f, r.Operation, p) {
				return "ledger-acceptance"
			}
		case record.SlotSelection:
			if !b.selectSlot(ref, r.Operation, p) {
				return "ledger-selection"
			}
		case record.NormalFrontier:
			if !b.copies {
				return "ledger-scope"
			}
		default:
			return "ledger-scope"
		}
	}
	if b.now != len(b.launches)-1 {
		return "ledger-seal"
	}
	return ""
}

func (b *serialBuilder) grant(ref record.NormalRef, op record.UUID, p record.NormalGrant) bool {
	l := b.l
	if p.Recipient != l.Authority.Sequencer || p.Operation != op ||
		p.Slot.Authority != b.hash || p.Slot.Serial != l.IssuedThrough+1 || !sameSelected(p.Predecessor, b.published) ||
		b.current != nil && l.Grants[len(l.Grants)-1].Published != Yes {
		return false
	}
	b.current = &serialClaim{grant: p}
	b.claims[ref] = b.current
	l.IssuedThrough = p.Slot.Serial
	l.Grants = append(l.Grants, LedgerGrant{Ref: ref, Origin: p.Origin, Selected: No, ResultProtected: No, Published: No})
	return true
}

func (b *serialBuilder) accept(f Frame, op record.UUID, p record.MemoryAcceptance) bool {
	c, l := b.current, b.l
	if c == nil || p.Recipient != l.Authority.Sequencer || p.Origin != c.grant.Origin ||
		p.Slot != c.grant.Slot || op != c.grant.Operation || b.claims[p.Grant] != c {
		return false
	}
	g := &l.Grants[len(l.Grants)-1]
	switch p.Phase {
	case 1:
		if c.prepared.Sequence != 0 || g.Choice != nil {
			return false
		}
		c.prepared = f.Ref
	case 2:
		if g.Choice != nil || !c.adopted.Holds(c.grant.Slot, c.grant.OriginLaunch, p.Target.Creator) {
			return false
		}
		c.accepted = f.Ref
		c.choice = p.Target
		g.Choice = &p.Target
	case 3:
		if c.selection == nil || g.ResultProtected == Yes || !c.adopted.Holds(c.grant.Slot, c.grant.OriginLaunch, p.Target.Creator) || p.Target.Sequence <= g.Choice.Sequence {
			return false
		}
		g.ResultProtected = Yes
		if cut := b.front.Published; cut != nil && p.Slot.Serial <= cut.Slot.Serial {
			g.Published = Yes
			b.published = c.selection
		}
	}
	l.Retained = append(l.Retained, f.Ref)
	l.RetainedFrames[f.Ref] = slices.Clone(f.Raw)
	return true
}

func (b *serialBuilder) selectSlot(ref record.NormalRef, op record.UUID, p record.SlotSelection) bool {
	c := b.current
	if c == nil || b.claims[p.Grant] != c || c.selection != nil || p.Slot != c.grant.Slot || op != c.grant.Operation ||
		!sameSelected(p.Predecessor, c.grant.Predecessor) || p.Acceptance != c.accepted ||
		!slices.Equal(p.Volumes, []record.UUID{c.grant.Origin.Volume}) {
		return false
	}
	g := &b.l.Grants[len(b.l.Grants)-1]
	if g.Choice == nil || *g.Choice != p.Choice {
		return false
	}
	g.Selected = Yes
	c.selection = &record.SelectedRef{Slot: p.Slot, Certificate: ref}
	return true
}

// Verify the complete typed dependency graph before returning a seal.
// This also binds operations and anchored IDs uniquely, checks selections
// against the choices and compares the stable result bytes to the grant.
func (b *serialBuilder) matches(own []Frame, s Submission) bool {
	graph := record.NormalRecovery{Authority: b.l.Authority, IssuedThrough: b.l.IssuedThrough, Selected: b.published}
	frames := make(map[record.NormalRef][]byte)
	for _, f := range own {
		if f.Ref.Kind != record.NormalFrontierKind {
			frames[f.Ref] = f.Raw
		}
	}
	for _, f := range b.partner {
		frames[f.Ref] = f.Raw
	}
	for _, r := range s.Reports {
		// This path supports only ordinary fragment, choice and
		// result frames, those of syncs, and the reports of earlier returns.
		// Reconcile already proved exact equality at the end, and distinct positions
		// for the frames of Old. Even a single unlisted position needs a wider recovery path.
		stream := maps.Clone(r.Frames)
		maps.Copy(stream, b.before)
		if len(stream) != len(r.Frames)+len(b.before) {
			return false
		}
		for _, ref := range b.returns { // one below the floor is there for its seal alone
			if ref.Sequence <= b.base.floor().At() {
				frames[ref] = stream[ref]
				delete(stream, ref)
			}
		}
		if uint64(len(stream)) != r.Payload.VerifiedThrough-b.base.floor().At() || !b.inOrder(stream, r.Stream) {
			return false
		}
		for ref, raw := range stream {
			if !slices.Contains(b.returns, ref) && !b.originOrder(ref, raw) && !b.syncOrder(ref, raw, stream) {
				return false
			}
			frames[ref] = raw
		}
	}
	for ref, raw := range frames {
		deps, err := b.below.Dependencies(raw, frames)
		if err != nil {
			return false
		}
		slices.SortFunc(deps, compareRef)
		graph.Graph = append(graph.Graph, record.RecoveryNode{Frame: ref, Dependencies: slices.Compact(deps)})
	}
	slices.SortFunc(graph.Graph, func(x, y record.RecoveryNode) int { return compareRef(x.Frame, y.Frame) })
	authority, err := record.EncodeNormalAuthority(b.l.Authority)
	return err == nil && record.VerifyNormalGraphAbove(graph, frames, [][]byte{authority}, b.below) == nil
}

// A result follows the origin's own choice, even before A emits its
// result acceptance. Graph reachability alone does not impose that order.
func (b *serialBuilder) originOrder(ref record.NormalRef, raw []byte) bool {
	f, err := record.DecodeNormal(raw)
	if err != nil {
		return false
	}
	switch p := f.Payload.(type) {
	case record.OriginFragment:
		grant, err := record.NormalReference(p.GrantBytes)
		c := b.claims[grant]
		return err == nil && c != nil && c.grant.Operation == f.Operation
	case record.OriginChoice:
		c := b.claims[p.Grant]
		return c != nil && (p.Prepared == nil || *p.Prepared == c.prepared)
	case record.NormalResult:
		c := b.claims[p.Grant]
		return c != nil && c.selection != nil && *c.selection == p.Selected && c.choice.Sequence < ref.Sequence
	}
	return false
}

// syncOrder checks a client's sync. A captures its cut with no slot open, so it
// is that of the last result before it in the stream. This holds with one origin
// only, so B's writes beside it are refused. The one source is the prefix of the launch
// that wrote it. stream has all frames.
func (b *serialBuilder) syncOrder(ref record.NormalRef, raw []byte, stream map[record.NormalRef][]byte) bool {
	f, err := record.DecodeNormal(raw)
	p, ok := f.Payload.(record.NormalBarrier)
	if err != nil || !ok || b.partner != nil {
		return false
	}
	var last record.NormalRef
	for result := range stream {
		if result.Kind == record.NormalResultKind && result.Sequence < ref.Sequence && result.Sequence > last.Sequence {
			last = result
		}
	}
	f, err = record.DecodeNormal(stream[last])
	result, ok := f.Payload.(record.NormalResult)
	if err != nil || !ok || !soleOriginSync(p, ref, last, result.Selected, b.hash, ref.Creator, b.l.Authority.Sequencer) {
		return false
	}
	_, held := stream[p.Sources[0].Last]
	return held
}

// soleOriginSync checks the sync ref of old, the only origin. result is the last one
// before it. Whether the source's last frame exists is left to the caller.
func soleOriginSync(p record.NormalBarrier, ref, result record.NormalRef, cut record.SelectedRef, hash record.Hash, old, sequencer record.Launch) bool {
	if len(p.Sources) != 1 || ref.Creator != old || !p.MatchesClientBarrier(hash, old, sequencer) || p.Cuts[0].Selected != cut {
		return false
	}
	src := p.Sources[0]
	return src.Stream == ref.Stream && src.Holder == old && src.Through == src.Last.Sequence &&
		src.Through >= result.Sequence && src.Through < ref.Sequence && len(src.Dependencies) == 0
}

// OpenTail counts the frames at the end of a stream that belong to a write without a
// result: its fragment, and perhaps its choice. frames is the whole stream in order.
func OpenTail(frames []Frame) int {
	n := len(frames)
	if n > 0 {
		if _, ok := frames[n-1].Record.Payload.(record.OriginFragment); ok {
			return 1
		}
	}
	if n > 1 {
		_, chosen := frames[n-1].Record.Payload.(record.OriginChoice)
		if _, ok := frames[n-2].Record.Payload.(record.OriginFragment); ok && chosen {
			return 2
		}
	}
	return 0
}

// LastFrames are the bytes that A may lack of the stream: the frames of its last write,
// and its last frame if that is a sync. Any other sync was complete, so A has it. Before
// them come the reports of all earlier returns, for A to compare with its own.
func LastFrames(frames []Frame) (out [][]byte) {
	for i := len(frames) - 1; i >= 0; i-- {
		_, sync := frames[i].Record.Payload.(record.NormalBarrier)
		_, report := frames[i].Record.Payload.(record.LifetimeReport)
		if !report && (!sync || i == len(frames)-1) {
			out = append(out, frames[i].Raw)
		}
		if _, ok := frames[i].Record.Payload.(record.OriginFragment); ok {
			break
		}
	}
	slices.Reverse(out)
	return append(Returned(frames), out...)
}

// OnlySyncsBeside reports whether frames, a whole stream in order or all of it above a floor, hold three
// frames for each write that has a result and beside them only syncs, and the reports
// that begin a later launch. A report names the frames of the writes alone, so only
// its sender can look at the others.
func OnlySyncsBeside(frames []Frame, hash record.Hash, sequencer record.Launch) bool {
	var last record.NormalRef
	var cut record.SelectedRef
	writes, others := 0, 0
	first := uint64(1)
	if len(frames) != 0 {
		first = frames[0].Ref.Sequence
	}
	for i, f := range frames {
		switch p := f.Record.Payload.(type) {
		case record.NormalResult:
			last, cut = f.Ref, p.Selected
			writes++
		case record.LifetimeReport:
			others++
		case record.NormalBarrier:
			if !soleOriginSync(p, f.Ref, last, cut, hash, f.Ref.Creator, sequencer) || p.Sources[0].Through < first || p.Sources[0].Through-first >= uint64(i) ||
				frames[p.Sources[0].Through-first].Ref != p.Sources[0].Last {
				return false
			}
			others++
		}
	}
	return writes > 0 && len(frames) == 3*writes+others
}
