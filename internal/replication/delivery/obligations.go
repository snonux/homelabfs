// Package delivery derives async delivery obligations and lag (R14).
//
// Derive is a pure function of durable evidence: the creators' durable origin
// frames of one volume (outside origins, A's grants and selections, M's
// acceptances, every replica's own stream), the persisted receiver checkpoints,
// and placement R. It performs no I/O and reads no clock. It implements the
// R12 addendum of docs/spec/Replication-protocol.md ("Async delivery
// obligations"): the creator owns each stream's obligation (D2); every r in R
// is owed every stream's prefix through its owed tail, the last frame that is
// not a receiver checkpoint (D1, D7); only r's durable checkpoint under r's
// current lifetime discharges, never a RAM receipt, Received, a transport ACK
// or an empty send queue (Discharge); holes are reported, never skipped (D5);
// and lag is a per (r, s) vector with CHECKPOINT_BLOCKED as a cause (D6, D7).
// Since RC20 it takes each holder's retained base (Bases) so a released
// prefix is neither a hole nor a conflict (D8), and an optional holder survey
// (Survey) from which it derives UNAVAILABLE (D9); see base.go.
package delivery

import (
	"bytes"
	"cmp"
	"reflect"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// Default instance cap of an own stream and the checkpoint share of it (D7).
const (
	defaultInstanceFrames = 4096
	defaultInstanceBytes  = 64 << 20
	checkpointShare       = 8
)

// Frame is one durable frame known to exist at its creator or in a verified
// durable copy. Ref names the creator bytes; Bytes is the frame file size.
// The same frame may be listed once per holder: identical copies are
// duplicates, differing ones at one position are conflicts.
type Frame struct {
	Ref   record.NormalRef
	Bytes int64
}

// Checkpoint is a persisted receiver checkpoint: a durable top-level
// NormalFrontier frame in the receiver's own stream (Frame, whose creator is
// the holder launch) whose exact bytes have reached the obligation owner.
type Checkpoint struct {
	Frame    record.NormalRef
	Frontier record.NormalFrontier
}

// Report is a receiver PROGRESS observation. Received is RAM only and never
// discharges. HoleAt reports a hole at that sequence, Lost the loss of the
// copy (ending the current launch's assertions for the stream), Conflict a
// byte conflict, and CheckpointBlocked a refused checkpoint.
type Report struct {
	Replica                           record.Launch
	Stream                            record.OriginStream
	Received, HoleAt                  uint64
	Lost, Conflict, CheckpointBlocked bool
}

// Instance names the open instance of an own stream: its first sequence and
// configured instance limits (zero selects 4096 frames / 64 MiB). A stream
// with no Instance is treated as one instance starting at sequence 1.
type Instance struct {
	Stream record.OriginStream
	First  uint64
	Frames int
	Bytes  int64
}

// Input is the complete evidence for one volume. Replicas holds the current
// lifetime of every node in R(v), one launch per node; a node listed with two
// different launches is rejected and gets no lag. A checkpoint counts only if
// its Frame is also among Frames, at that position of the holder's stream.
// Runs are more frames, in a form that costs the same however many they are.
// Bases are the holders' retained bases after a release or resync (D8);
// Survey, when set, is the D9 holder survey.
type Input struct {
	Volume      record.UUID
	Replicas    []record.Launch
	Frames      []Frame
	Runs        []*Run
	Checkpoints []Checkpoint
	Reports     []Report
	Instances   []Instance
	Bases       []Base
	Survey      *Survey
}

// State classifies one (replica, stream) lag entry (D6).
type State uint8

// Lag states. UNAVAILABLE is derived only from a holder survey (D9).
const (
	StateUnknown State = iota + 1
	StateBehind
	StateCurrent
	StateHole
	StateConflict
	StateLost
	StateUnavailable
)

// Cause qualifies a lag entry.
type Cause uint8

// CauseCheckpointBlocked marks lag held at the last checkpoint because the
// receiver's checkpoints are refused. It is attached to every entry of r that
// is not CURRENT (UNKNOWN, BEHIND, HOLE, CONFLICT and LOST alike) when r's open
// own-stream instance has used its checkpoint budget, and to the (r, s) entry
// r reported as refused. It says r's next checkpoint would be refused, not
// that one for this stream was pending.
const CauseCheckpointBlocked Cause = 1

// Obligation is an undischarged duty of Owner (the stream's creator) to
// deliver s's frames From..Through to Replica.
type Obligation struct {
	Owner         record.UUID
	Replica       record.Launch
	Stream        record.OriginStream
	From, Through uint64
}

// Lag is the per (replica, stream) vector. Through and Last are the verified
// discharged prefix; Received is reported RAM state only.
type Lag struct {
	Replica      record.Launch
	Stream       record.OriginStream
	Owner        record.UUID
	OwedTail     uint64
	OwedTailRef  *record.NormalRef
	Through      uint64
	Last         *record.NormalRef
	Holder       record.Launch
	Received     uint64
	FirstHole    uint64
	FramesBehind uint64
	BytesBehind  int64
	State        State
	Causes       []Cause
}

// Hole is a missing range in a stream's known durable inventory.
type Hole struct {
	Stream        record.OriginStream
	From, Through uint64
}

// Duplicate is a frame listed more than once with identical bytes.
type Duplicate struct {
	Ref    record.NormalRef
	Copies int
}

// Conflict is one stream position with differing frames.
type Conflict struct {
	Stream   record.OriginStream
	Sequence uint64
	Frames   []Frame
}

// Rejection is evidence excluded before derivation: a frame or checkpoint
// (Ref) or an ambiguous replica launch (Replica).
type Rejection struct {
	Ref     record.NormalRef
	Replica record.Launch
	Reason  string
}

// Derivation is the deterministic result; every slice is sorted.
type Derivation struct {
	Obligations []Obligation
	Lag         []Lag
	Holes       []Hole
	Duplicates  []Duplicate
	Conflicts   []Conflict
	Rejected    []Rejection
}

// Derive computes obligations, holes, duplicates and lag from durable
// evidence. Input order never changes the result.
func Derive(in Input) Derivation {
	var d Derivation
	streams := buildInventory(in, &d)
	replicas := validReplicas(in.Replicas, &d)
	cps := selectCheckpoints(in, replicas, streams, &d)
	reports := currentReports(in)
	for _, r := range replicas {
		blocked := ownBudgetExhausted(r, streams, in.Instances)
		for _, s := range streams {
			if s.stream.Origin == r.Node {
				continue // the creator holds its own stream
			}
			key := pairKey{r, s.stream}
			lag := deriveLag(r, s, cps[key], reports[key], blocked)
			applySurvey(&lag, in.Survey)
			d.Lag = append(d.Lag, lag)
			if lag.Through < lag.OwedTail {
				d.Obligations = append(d.Obligations, Obligation{
					Owner: s.stream.Origin, Replica: r, Stream: s.stream,
					From: lag.Through + 1, Through: lag.OwedTail,
				})
			}
		}
	}
	sortDerivation(&d)
	return d
}

type pairKey struct {
	replica record.Launch
	stream  record.OriginStream
}

// checkpointBudget returns X and Y: one eighth of the instance limits,
// rounded down and at least one (D7).
func checkpointBudget(inst Instance) (int, int64) {
	frames, bytes := inst.Frames, inst.Bytes
	if frames == 0 {
		frames = defaultInstanceFrames
	}
	if bytes == 0 {
		bytes = defaultInstanceBytes
	}
	return max(frames/checkpointShare, 1), max(bytes/checkpointShare, 1)
}

// ownBudgetExhausted reports whether r's open own-stream instance has used its
// checkpoint budget, so its next checkpoint would be refused.
func ownBudgetExhausted(r record.Launch, streams []*inventory, instances []Instance) bool {
	for _, s := range streams {
		if s.stream.Origin != r.Node || !s.createdBy(r) {
			continue
		}
		inst := Instance{Stream: s.stream, First: 1}
		for _, i := range instances {
			if i.Stream == s.stream {
				inst = i
			}
		}
		xFrames, yBytes := checkpointBudget(inst)
		count, bytes := 0, int64(0)
		s.each(func(seq uint64, f Frame) {
			if seq >= inst.First && f.Ref.Kind == record.NormalFrontierKind {
				count, bytes = count+1, bytes+f.Bytes
			}
		})
		if count >= xFrames || bytes >= yBytes {
			return true
		}
	}
	return false
}

// currentReports merges reports per (replica launch, stream); a report from
// an earlier lifetime never matches a current replica key.
func currentReports(in Input) map[pairKey]Report {
	out := make(map[pairKey]Report, len(in.Reports))
	for _, rep := range in.Reports {
		key := pairKey{rep.Replica, rep.Stream}
		prev := out[key]
		prev.Replica, prev.Stream = rep.Replica, rep.Stream
		prev.Received = max(prev.Received, rep.Received)
		if rep.HoleAt != 0 && (prev.HoleAt == 0 || rep.HoleAt < prev.HoleAt) {
			prev.HoleAt = rep.HoleAt
		}
		prev.Lost = prev.Lost || rep.Lost
		prev.Conflict = prev.Conflict || rep.Conflict
		prev.CheckpointBlocked = prev.CheckpointBlocked || rep.CheckpointBlocked
		out[key] = prev
	}
	return out
}

// validReplicas drops exact repeats and rejects every launch of a node that
// is listed with more than one launch: its current lifetime is ambiguous.
func validReplicas(rs []record.Launch, d *Derivation) []record.Launch {
	launches := map[record.UUID][]record.Launch{}
	for _, r := range rs {
		if !slices.Contains(launches[r.Node], r) {
			launches[r.Node] = append(launches[r.Node], r)
		}
	}
	out := make([]record.Launch, 0, len(launches))
	for _, ls := range launches {
		if len(ls) == 1 {
			out = append(out, ls[0])
			continue
		}
		for _, l := range ls {
			d.Rejected = append(d.Rejected, Rejection{Replica: l, Reason: "node listed with more than one launch"})
		}
	}
	return out
}

// inventory is the merged known durable frames of one stream. frames holds
// only unambiguous positions; a position with differing frames has no
// representative, and the first such position stops Through below it. A stream
// with a run has all its frames there, and none in seen and frames.
type inventory struct {
	stream        record.OriginStream
	run           *Run
	seen          map[uint64][]Frame
	frames        map[uint64]Frame
	firstConflict uint64
	owedTail      uint64
	base          uint64
	baseHash      [32]byte
	holes         []Hole
	launches      map[record.Launch]bool
}

func (s *inventory) createdBy(l record.Launch) bool {
	return s.launches[l] || s.run != nil && slices.Contains(s.run.creators, l)
}

// frame returns the unambiguous frame at seq.
func (s *inventory) frame(seq uint64) (Frame, bool) {
	if s.run != nil {
		return s.run.at(seq)
	}
	f, ok := s.frames[seq]
	return f, ok
}

// holds reports whether ref is the unambiguous frame at its position.
func (s *inventory) holds(ref record.NormalRef) bool {
	f, ok := s.frame(ref.Sequence)
	return ok && f.Ref == ref
}

// each calls fn for every unambiguous frame.
func (s *inventory) each(fn func(uint64, Frame)) {
	if s.run != nil {
		for i := range s.run.frames {
			seq := s.run.first + uint64(i)
			f, _ := s.run.at(seq)
			fn(seq, f)
		}
	}
	for seq, f := range s.frames {
		fn(seq, f)
	}
}

// bytes adds up the unambiguous frames from from to through.
func (s *inventory) bytes(from, through uint64) (n int64) {
	if s.run != nil {
		return s.run.bytes(from, through)
	}
	for seq := from; seq <= through; seq++ {
		n += s.frames[seq].Bytes // holes and conflicts add 0
	}
	return n
}

// knownAt reports whether some durable holder has a frame at seq.
func (s *inventory) knownAt(seq uint64) bool {
	if s == nil {
		return false
	}
	if s.run != nil {
		_, ok := s.run.at(seq)
		return ok
	}
	return len(s.seen[seq]) > 0
}

// buildInventory validates and merges frames per stream, recording
// rejections, duplicates, conflicts and holes, and computes each owed tail.
// Every step is independent of input order.
func buildInventory(in Input, d *Derivation) []*inventory {
	byStream := map[record.OriginStream]*inventory{}
	for stream, r := range splitRuns(&in) {
		byStream[stream] = &inventory{stream: stream, run: r, owedTail: r.owed, base: 1}
	}
	copies := map[record.NormalRef]int{}
	for _, f := range in.Frames {
		if reason := frameProblem(in.Volume, f.Ref); reason != "" {
			d.Rejected = append(d.Rejected, Rejection{Ref: f.Ref, Reason: reason})
			continue
		}
		s := byStream[f.Ref.Stream]
		if s == nil {
			s = &inventory{stream: f.Ref.Stream, seen: map[uint64][]Frame{}, launches: map[record.Launch]bool{}, base: 1}
			byStream[f.Ref.Stream] = s
		}
		copies[f.Ref]++
		s.add(f)
	}
	for ref, n := range copies {
		if n > 1 {
			d.Duplicates = append(d.Duplicates, Duplicate{Ref: ref, Copies: n})
		}
	}
	applyBases(in, byStream, d)
	out := make([]*inventory, 0, len(byStream))
	for _, s := range byStream {
		d.Conflicts = append(d.Conflicts, s.finish()...)
		d.Holes = append(d.Holes, s.holes...)
		out = append(out, s)
	}
	sortInventories(out)
	return out
}

func (s *inventory) add(f Frame) {
	s.launches[f.Ref.Creator] = true
	if !slices.Contains(s.seen[f.Ref.Sequence], f) {
		s.seen[f.Ref.Sequence] = append(s.seen[f.Ref.Sequence], f)
	}
	if f.Ref.Kind != record.NormalFrontierKind {
		// A conflicting position counts as owed if any version is owed.
		s.owedTail = max(s.owedTail, f.Ref.Sequence)
	}
}

// finish splits positions into unambiguous frames and conflicts, and records
// the holes below the highest known frame and at or above the retained base.
func (s *inventory) finish() []Conflict {
	if s.run != nil {
		if s.base < s.run.first {
			s.holes = []Hole{{Stream: s.stream, From: s.base, Through: s.run.first - 1}}
		}
		return nil
	}
	s.frames = map[uint64]Frame{}
	var top uint64
	var conflicts []Conflict
	for seq, fs := range s.seen {
		top = max(top, seq)
		if len(fs) == 1 {
			s.frames[seq] = fs[0]
			continue
		}
		if s.firstConflict == 0 || seq < s.firstConflict {
			s.firstConflict = seq
		}
		conflicts = append(conflicts, Conflict{Stream: s.stream, Sequence: seq, Frames: slices.Clone(fs)})
	}
	for seq := s.base; seq <= top; seq++ {
		if s.knownAt(seq) {
			continue
		}
		if n := len(s.holes); n > 0 && s.holes[n-1].Through == seq-1 {
			s.holes[n-1].Through = seq
		} else {
			s.holes = append(s.holes, Hole{Stream: s.stream, From: seq, Through: seq})
		}
	}
	return conflicts
}

func frameProblem(volume record.UUID, r record.NormalRef) string {
	switch {
	case r.Stream.Volume != volume:
		return "frame belongs to another volume"
	case r.Sequence == 0:
		return "frame sequence is zero"
	case !record.KnownNormalKind(r.Kind):
		// Every defined kind is owed like any other non-checkpoint frame,
		// the RC05 release and policy kinds included (D8).
		return "frame kind is not a defined normal record kind"
	case r.Creator.Node != r.Stream.Origin:
		return "frame creator is not the stream origin"
	}
	return ""
}

// selectCheckpoints keeps, per (current replica launch, stream), the valid
// verified checkpoint with the highest Durable. A checkpoint must be persisted
// in its holder's stream inventory; one whose Durable decreases under its
// launch is rejected. A checkpoint whose Last differs from the creator's frame
// is kept and marks a conflict.
func selectCheckpoints(in Input, replicas []record.Launch, streams []*inventory, d *Derivation) map[pairKey]*Checkpoint {
	byStream := map[record.OriginStream]*inventory{}
	for _, s := range streams {
		byStream[s.stream] = s
	}
	candidates := map[pairKey][]*Checkpoint{}
	for i := range in.Checkpoints {
		c := &in.Checkpoints[i]
		if !slices.Contains(replicas, c.Frame.Creator) {
			if reason := checkpointProblem(in.Volume, c); reason != "" {
				d.Rejected = append(d.Rejected, Rejection{Ref: c.Frame, Reason: reason})
			}
			continue // historical evidence of an earlier holder lifetime
		}
		if reason := currentCheckpointProblem(in.Volume, c, byStream); reason != "" {
			d.Rejected = append(d.Rejected, Rejection{Ref: c.Frame, Reason: reason})
			continue
		}
		key := pairKey{c.Frame.Creator, c.Frontier.Stream}
		if !slices.ContainsFunc(candidates[key], func(p *Checkpoint) bool { return reflect.DeepEqual(p, c) }) {
			candidates[key] = append(candidates[key], c)
		}
	}
	out := map[pairKey]*Checkpoint{}
	for key, cs := range candidates {
		out[key] = monotoneBest(cs, d)
	}
	return out
}

// currentCheckpointProblem checks shape, persistence in the holder's stream
// and that the creator knows the frame at Durable.
func currentCheckpointProblem(volume record.UUID, c *Checkpoint, byStream map[record.OriginStream]*inventory) string {
	if reason := checkpointProblem(volume, c); reason != "" {
		return reason
	}
	holder := byStream[c.Frame.Stream]
	if holder == nil || !holder.holds(c.Frame) {
		return "checkpoint frame is not in the holder's durable stream"
	}
	if s := byStream[c.Frontier.Stream]; c.Frontier.Durable > 0 && !s.knownAt(c.Frontier.Durable) && (s == nil || !s.released(c.Frontier.Durable)) {
		return "checkpoint covers a frame unknown at its creator"
	}
	return ""
}

// monotoneBest walks one launch's checkpoints for one stream in holder-stream
// order, rejects any whose Durable is below an earlier one, and returns the
// best remaining.
func monotoneBest(cs []*Checkpoint, d *Derivation) *Checkpoint {
	slices.SortFunc(cs, func(a, b *Checkpoint) int { return compareRef(a.Frame, b.Frame) })
	var best *Checkpoint
	var high uint64
	for _, c := range cs {
		if c.Frontier.Durable < high {
			d.Rejected = append(d.Rejected, Rejection{Ref: c.Frame, Reason: "checkpoint Durable decreases under one launch"})
			continue
		}
		high = c.Frontier.Durable
		if best == nil || betterCheckpoint(c, best) {
			best = c
		}
	}
	return best
}

// betterCheckpoint orders by Durable, then by checkpoint frame position so
// the choice never depends on input order.
func betterCheckpoint(c, prev *Checkpoint) bool {
	if c.Frontier.Durable != prev.Frontier.Durable {
		return c.Frontier.Durable > prev.Frontier.Durable
	}
	return compareRef(c.Frame, prev.Frame) > 0
}

// checkpointProblem applies the R12 checkpoint shape rules that need no
// copy bytes (Normal-format.md, receiver durable checkpoint).
func checkpointProblem(volume record.UUID, c *Checkpoint) string {
	f, holder := c.Frontier, c.Frame.Creator
	switch {
	case frameProblem(volume, c.Frame) != "":
		return "checkpoint frame: " + frameProblem(volume, c.Frame)
	case c.Frame.Kind != record.NormalFrontierKind:
		return "checkpoint frame is not a NormalFrontier"
	case f.Stream.Volume != volume:
		return "checkpoint names a stream of another volume"
	case f.Stream.Origin == holder.Node:
		return "checkpoint names the holder's own stream"
	case f.Received < f.Durable:
		return "checkpoint Received is below Durable"
	case f.Visible != nil || len(f.Acceptances) != 0:
		return "checkpoint asserts visibility or memory retention"
	case f.Durable == 0 && len(f.Sources) != 0:
		return "Durable=0 checkpoint names sources"
	case f.Durable == 0:
		return ""
	case len(f.Sources) != 1:
		return "checkpoint must name exactly one source"
	}
	src := f.Sources[0]
	if src.Stream != f.Stream || src.Holder != holder || src.Through != f.Durable ||
		src.Last.Stream != f.Stream || src.Last.Sequence != f.Durable || len(src.Dependencies) != 0 {
		return "checkpoint source does not match its holder and Durable prefix"
	}
	return ""
}

// deriveLag classifies one (replica, stream) pair. Only a verified durable
// checkpoint advances Through; the report contributes observations only.
func deriveLag(r record.Launch, s *inventory, c *Checkpoint, rep Report, blocked bool) Lag {
	l := Lag{Replica: r, Stream: s.stream, Owner: s.stream.Origin, OwedTail: s.owedTail, Received: rep.Received}
	if f, ok := s.frame(s.owedTail); ok && s.owedTail > 0 {
		ref := f.Ref
		l.OwedTailRef = &ref
	}
	mismatch := false
	if c != nil && !rep.Lost {
		l.Holder = c.Frame.Creator
		l.Through, l.Last, mismatch = verifiedThrough(s, c)
	}
	l.FirstHole = firstHole(s, l.Through, rep.HoleAt)
	if l.Through < l.OwedTail {
		l.FramesBehind = l.OwedTail - l.Through
		l.BytesBehind = s.bytes(l.Through+1, l.OwedTail)
	}
	l.State = classify(l, c != nil, mismatch || s.firstConflict != 0 || rep.Conflict, rep)
	if l.State != StateCurrent && (blocked || rep.CheckpointBlocked) {
		l.Causes = []Cause{CauseCheckpointBlocked}
	}
	return l
}

// verifiedThrough returns the discharged prefix a checkpoint proves. At or
// past the stream's first conflicting position it stops just before it, with
// Last the unambiguous frame there (nil if unknown). Below it, a Last that
// differs from the creator's frame is a mismatch and proves nothing.
func verifiedThrough(s *inventory, c *Checkpoint) (uint64, *record.NormalRef, bool) {
	durable := c.Frontier.Durable
	if durable == 0 {
		return 0, nil, false
	}
	if s.firstConflict != 0 && durable >= s.firstConflict {
		through := s.firstConflict - 1
		if f, ok := s.frame(through); ok {
			ref := f.Ref
			return through, &ref, false
		}
		return through, nil, false
	}
	last := c.Frontier.Sources[0].Last
	if _, ok := s.frame(durable); !ok && s.released(durable) {
		return s.verifyBelowBase(durable, last)
	}
	if !s.holds(last) {
		return 0, nil, true
	}
	return durable, &last, false
}

// firstHole is the lowest owed missing sequence above Through: an inventory
// gap or a valid receiver HOLE report. Reports at or below Through are stale.
func firstHole(s *inventory, through, reported uint64) uint64 {
	var first uint64
	for _, h := range s.holes {
		if h.Through > through && h.From <= s.owedTail {
			first = max(h.From, through+1)
			break
		}
	}
	if reported > through && (first == 0 || reported < first) {
		first = reported
	}
	return first
}

func classify(l Lag, hasCheckpoint, conflict bool, rep Report) State {
	switch {
	case conflict:
		return StateConflict
	case rep.Lost:
		return StateLost
	case l.OwedTail == 0 || (hasCheckpoint && l.Through >= l.OwedTail):
		return StateCurrent
	case l.FirstHole != 0 && (l.FirstHole == l.Through+1 || l.FirstHole == rep.HoleAt):
		return StateHole
	case !hasCheckpoint:
		return StateUnknown
	}
	return StateBehind
}

func sortInventories(ss []*inventory) {
	slices.SortFunc(ss, func(a, b *inventory) int { return compareStream(a.stream, b.stream) })
}

func sortDerivation(d *Derivation) {
	slices.SortFunc(d.Obligations, func(a, b Obligation) int {
		return cmp.Or(compareLaunch(a.Replica, b.Replica), compareStream(a.Stream, b.Stream))
	})
	slices.SortFunc(d.Lag, func(a, b Lag) int {
		return cmp.Or(compareLaunch(a.Replica, b.Replica), compareStream(a.Stream, b.Stream))
	})
	slices.SortFunc(d.Holes, func(a, b Hole) int {
		return cmp.Or(compareStream(a.Stream, b.Stream), cmp.Compare(a.From, b.From))
	})
	slices.SortFunc(d.Duplicates, func(a, b Duplicate) int { return compareRef(a.Ref, b.Ref) })
	for i := range d.Conflicts {
		slices.SortFunc(d.Conflicts[i].Frames, compareFrame)
	}
	slices.SortFunc(d.Conflicts, func(a, b Conflict) int {
		return cmp.Or(compareStream(a.Stream, b.Stream), cmp.Compare(a.Sequence, b.Sequence))
	})
	slices.SortFunc(d.Rejected, func(a, b Rejection) int {
		return cmp.Or(compareRef(a.Ref, b.Ref), compareLaunch(a.Replica, b.Replica), cmp.Compare(a.Reason, b.Reason))
	})
}

func compareUUID(a, b record.UUID) int { return bytes.Compare(a[:], b[:]) }

func compareLaunch(a, b record.Launch) int {
	return cmp.Or(compareUUID(a.Node, b.Node), compareUUID(a.Incarnation, b.Incarnation))
}

func compareStream(a, b record.OriginStream) int {
	return cmp.Or(compareUUID(a.Cluster, b.Cluster), compareUUID(a.Volume, b.Volume),
		compareUUID(a.Generation, b.Generation), compareUUID(a.Configuration, b.Configuration),
		cmp.Compare(a.Epoch, b.Epoch), compareUUID(a.Origin, b.Origin), compareUUID(a.Journal, b.Journal))
}

func compareRef(a, b record.NormalRef) int {
	return cmp.Or(compareStream(a.Stream, b.Stream), cmp.Compare(a.Sequence, b.Sequence),
		compareLaunch(a.Creator, b.Creator), cmp.Compare(a.Kind, b.Kind), bytes.Compare(a.SHA256[:], b.SHA256[:]))
}

func compareFrame(a, b Frame) int {
	return cmp.Or(compareRef(a.Ref, b.Ref), cmp.Compare(a.Bytes, b.Bytes))
}
