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
package delivery

import (
	"bytes"
	"cmp"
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
// lifetime of every node in R(v), one launch per node.
type Input struct {
	Volume      record.UUID
	Replicas    []record.Launch
	Frames      []Frame
	Checkpoints []Checkpoint
	Reports     []Report
	Instances   []Instance
}

// State classifies one (replica, stream) lag entry (D6).
type State uint8

// Lag states. UNAVAILABLE needs a holder survey and is not derived here.
const (
	StateUnknown State = iota + 1
	StateBehind
	StateCurrent
	StateHole
	StateConflict
	StateLost
)

// Cause qualifies a lag entry.
type Cause uint8

// CauseCheckpointBlocked marks lag held at the last checkpoint because the
// receiver's own-stream checkpoint budget refused a newer one.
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

// Rejection is evidence excluded before derivation.
type Rejection struct {
	Ref    record.NormalRef
	Reason string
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
	cps := selectCheckpoints(in, streams, &d)
	reports := currentReports(in)
	for _, r := range uniqueReplicas(in.Replicas) {
		blocked := ownBudgetExhausted(r, streams, in.Instances)
		for _, s := range streams {
			if s.stream.Origin == r.Node {
				continue // the creator holds its own stream
			}
			key := pairKey{r, s.stream}
			lag := deriveLag(r, s, cps[key], reports[key], blocked)
			d.Lag = append(d.Lag, lag)
			if lag.State != StateCurrent {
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
		for seq, f := range s.frames {
			if seq >= inst.First && f.Ref.Kind == record.NormalFrontierKind {
				count, bytes = count+1, bytes+f.Bytes
			}
		}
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

func uniqueReplicas(rs []record.Launch) []record.Launch {
	seen := make(map[record.Launch]bool, len(rs))
	out := make([]record.Launch, 0, len(rs))
	for _, r := range rs {
		if !seen[r] {
			seen[r] = true
			out = append(out, r)
		}
	}
	return out
}

// inventory is the merged known durable frames of one stream.
type inventory struct {
	stream   record.OriginStream
	frames   map[uint64]Frame
	conflict bool
	owedTail uint64
	holes    []Hole
	launches map[record.Launch]bool
}

func (s *inventory) createdBy(l record.Launch) bool { return s.launches[l] }

// buildInventory validates and merges frames per stream, recording
// rejections, duplicates, conflicts and holes, and computes each owed tail.
func buildInventory(in Input, d *Derivation) []*inventory {
	byStream := map[record.OriginStream]*inventory{}
	copies := map[record.NormalRef]int{}
	clash := map[pairSeq][]Frame{}
	for _, f := range in.Frames {
		if reason := frameProblem(in.Volume, f.Ref); reason != "" {
			d.Rejected = append(d.Rejected, Rejection{Ref: f.Ref, Reason: reason})
			continue
		}
		s := byStream[f.Ref.Stream]
		if s == nil {
			s = &inventory{stream: f.Ref.Stream, frames: map[uint64]Frame{}, launches: map[record.Launch]bool{}}
			byStream[f.Ref.Stream] = s
		}
		mergeFrame(s, f, copies, clash)
	}
	for ref, n := range copies {
		if n > 1 {
			d.Duplicates = append(d.Duplicates, Duplicate{Ref: ref, Copies: n})
		}
	}
	for key, fs := range clash {
		d.Conflicts = append(d.Conflicts, Conflict{Stream: key.stream, Sequence: key.seq, Frames: fs})
	}
	out := make([]*inventory, 0, len(byStream))
	for _, s := range byStream {
		s.finish()
		d.Holes = append(d.Holes, s.holes...)
		out = append(out, s)
	}
	sortInventories(out)
	return out
}

type pairSeq struct {
	stream record.OriginStream
	seq    uint64
}

func mergeFrame(s *inventory, f Frame, copies map[record.NormalRef]int, clash map[pairSeq][]Frame) {
	s.launches[f.Ref.Creator] = true
	prev, ok := s.frames[f.Ref.Sequence]
	switch {
	case !ok:
		s.frames[f.Ref.Sequence] = f
		copies[f.Ref] = 1
	case prev == f:
		copies[f.Ref]++
	default:
		s.conflict = true
		key := pairSeq{s.stream, f.Ref.Sequence}
		if clash[key] == nil {
			clash[key] = []Frame{prev}
		}
		if !containsFrame(clash[key], f) {
			clash[key] = append(clash[key], f)
		}
	}
	if f.Ref.Kind != record.NormalFrontierKind {
		// A conflicting position counts as owed if any version is owed.
		s.owedTail = max(s.owedTail, f.Ref.Sequence)
	}
}

func containsFrame(fs []Frame, f Frame) bool {
	for _, g := range fs {
		if g == f {
			return true
		}
	}
	return false
}

// finish records the holes below the highest known frame.
func (s *inventory) finish() {
	var top uint64
	for seq := range s.frames {
		top = max(top, seq)
	}
	for seq := uint64(1); seq <= top; seq++ {
		if _, ok := s.frames[seq]; ok {
			continue
		}
		if n := len(s.holes); n > 0 && s.holes[n-1].Through == seq-1 {
			s.holes[n-1].Through = seq
		} else {
			s.holes = append(s.holes, Hole{Stream: s.stream, From: seq, Through: seq})
		}
	}
}

func frameProblem(volume record.UUID, r record.NormalRef) string {
	switch {
	case r.Stream.Volume != volume:
		return "frame belongs to another volume"
	case r.Sequence == 0:
		return "frame sequence is zero"
	case r.Kind < record.NormalOpen || r.Kind > record.NormalPromiseKind:
		return "frame kind outside normal 3.0"
	case r.Creator.Node != r.Stream.Origin:
		return "frame creator is not the stream origin"
	}
	return ""
}

// selectCheckpoints keeps, per (current replica launch, stream), the valid
// verified checkpoint with the highest Durable. A checkpoint whose Last
// differs from the creator's frame is kept and marks a conflict.
func selectCheckpoints(in Input, streams []*inventory, d *Derivation) map[pairKey]*Checkpoint {
	current := map[record.Launch]bool{}
	for _, r := range in.Replicas {
		current[r] = true
	}
	byStream := map[record.OriginStream]*inventory{}
	for _, s := range streams {
		byStream[s.stream] = s
	}
	out := map[pairKey]*Checkpoint{}
	for i := range in.Checkpoints {
		c := &in.Checkpoints[i]
		if reason := checkpointProblem(in.Volume, c); reason != "" {
			d.Rejected = append(d.Rejected, Rejection{Ref: c.Frame, Reason: reason})
			continue
		}
		if !current[c.Frame.Creator] {
			continue // historical evidence of an earlier holder lifetime
		}
		s := c.Frontier.Stream
		if c.Frontier.Durable > 0 && !knownAt(byStream[s], c.Frontier.Durable) {
			d.Rejected = append(d.Rejected, Rejection{Ref: c.Frame, Reason: "checkpoint covers a frame unknown at its creator"})
			continue
		}
		key := pairKey{c.Frame.Creator, s}
		if prev := out[key]; prev == nil || betterCheckpoint(c, prev) {
			out[key] = c
		}
	}
	return out
}

func knownAt(s *inventory, seq uint64) bool {
	if s == nil {
		return false
	}
	_, ok := s.frames[seq]
	return ok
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
	if f, ok := s.frames[s.owedTail]; ok && s.owedTail > 0 {
		ref := f.Ref
		l.OwedTailRef = &ref
	}
	mismatch := false
	if c != nil && !rep.Lost {
		l.Holder = c.Frame.Creator
		if c.Frontier.Durable > 0 {
			last := c.Frontier.Sources[0].Last
			mismatch = s.frames[c.Frontier.Durable].Ref != last
			if !mismatch {
				l.Through, l.Last = c.Frontier.Durable, &last
			}
		}
	}
	l.FirstHole = firstHole(s, l.Through, rep.HoleAt)
	if l.Through < l.OwedTail {
		l.FramesBehind = l.OwedTail - l.Through
		for seq := l.Through + 1; seq <= l.OwedTail; seq++ {
			l.BytesBehind += s.frames[seq].Bytes
		}
	}
	l.State = classify(l, c != nil, mismatch || s.conflict || rep.Conflict, rep)
	if l.State != StateCurrent && (blocked || rep.CheckpointBlocked) {
		l.Causes = []Cause{CauseCheckpointBlocked}
	}
	return l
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
		return cmp.Or(compareRef(a.Ref, b.Ref), cmp.Compare(a.Reason, b.Reason))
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
