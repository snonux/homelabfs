package simtest

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"slices"
	"strings"
	"time"

	"git.buetow.org/homelabfs/internal/admission"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/recovery/promotion"
	"git.buetow.org/homelabfs/internal/recovery/transition"
	"git.buetow.org/homelabfs/internal/replication/delivery"
	"git.buetow.org/homelabfs/internal/retention"
	"git.buetow.org/homelabfs/internal/vfs"
)

// R05 delivery harness (SN05; Simulation.md, "R05: async replica
// disconnected through sustained writes and an owner change"). One
// fence-armed world composes the real delivery.Sender of every creator, the
// real receiver.Receiver at the async replica C (behind Replica),
// retention.Calculate over the same durable evidence, promotion.Choose and
// the RC13 crash-path controller. Obligations come only from delivery.Derive
// over durable frames and C's durable checkpoints, never from a send queue.
//
// Glue the harness supplies, because nothing is wired yet (W1):
//
//   - delivery traffic is the Bulk class, carried by a synchronous
//     in-process session from each sender to C's receiver (DATA one exact
//     original frame, PROGRESS C's latest durable checkpoint). The
//     delivery-only partition cuts that class only: C's Live and Control bus
//     links and the RC13 close round stay up, so C answers the close
//     cooperatively. These sessions run no authz check: the RC13 harness
//     installs no successor authority into the authorizers, and A's
//     recovery-only launch is outside Auth1;
//   - the receiver checks frames against the installed authority Auth1; the
//     owner change produces no successor-epoch frames (below);
//   - the external record polls every creator's durable source after each
//     workload step and flags any rewritten or vanished durable frame;
//   - A's frames while A is down are its synced ledger prefix (its intact
//     disk, as the RC13 survey reads it); after the recovery-only restart
//     they are read from A's reopened source;
//   - the RC13 controller installs B' = C (transition.go); promotion.Choose
//     is checked separately to pick B' = A's new launch.
//
// Not modelled (Simulation.md R05, "SN05 implementation and limits"):
// owner-origin slots at A (B's and A's simtest memory recipients follow one
// chain each, so one world runs W slots only), writes at A' after the change
// (no successor sequencer runtime exists; SuccessorRead only), the
// cooperative handoff (SN17), and the full and baseline variants.

// R05QueueLimit sizes C's sender queue so it holds every frame the run owes
// C (decided in Simulation.md R05: no Pause in the main run).
const R05QueueLimit = 1 << 20

var errBulkCut = errors.New("simtest: bulk class partitioned")

// Replica is C's receiver as the harness drives it: Ingest stores one
// exact frame from a forwarder node and names its stream; Progress is C's
// PROGRESS for a stream (its latest durable checkpoint, written first when
// one is due). The suite adapts receiver.Receiver; simtest cannot import
// receiver itself, because internal/checkpoint/closure's tests import
// simtest and receiver imports closure.
type Replica interface {
	Ingest(ctx context.Context, forwarder record.UUID, frame []byte) (record.OriginStream, error)
	Progress(ctx context.Context, s record.OriginStream) (delivery.Progress, error)
}

// DeliveryWorld is one fence-armed world with the R05 delivery roles.
type DeliveryWorld struct {
	*FenceWorld
	Record  *FrameRecord
	Calls   []*Call
	rcv     Replica
	clock   time.Time
	bulkCut map[Node]bool
	senders map[Node]*delivery.Sender
	aSource *segment.OriginSource // A's reopened source after the restart
}

// NewDelivery arms w (as NewTransition does), opens C's receiver with open
// and starts the senders of A, D and E over their own sources.
func NewDelivery(w *World, open func(*DeliveryWorld) Replica) *DeliveryWorld {
	dw := &DeliveryWorld{FenceWorld: NewFence(w), Record: &FrameRecord{Frames: map[record.OriginStream][][]byte{}},
		clock: time.Unix(1_700_000_000, 0), bulkCut: map[Node]bool{}, senders: map[Node]*delivery.Sender{}}
	dw.rcv = open(dw)
	dw.senders[NodeA] = dw.newSender(dw.Launch(NodeA), w.A.Ledger.source, NodeA)
	for _, n := range []Node{NodeD, NodeE} {
		dw.senders[n] = dw.newSender(dw.Launch(n), w.O[n].Source.OriginSource, n)
	}
	dw.observe()
	return dw
}

// newSender delivers one held stream (the creator's own, or old A's from A's
// recovery-only launch) to C's current lifetime.
func (dw *DeliveryWorld) newSender(self record.Launch, src *segment.OriginSource, creator Node) *delivery.Sender {
	credits, err := admission.New(admission.DefaultConfig())
	if err != nil {
		dw.fatal("credits: %v", err)
	}
	from := dw.machines[creator].id
	s, err := delivery.NewSender(delivery.SenderConfig{Self: self, Volume: dw.volume, Replicas: []record.Launch{dw.Launch(NodeC)},
		Held: []delivery.Held{{Stream: dw.Stream(creator), Source: src}}, Credits: credits,
		Dial: func(_ context.Context, l record.Launch) (delivery.Peer, error) {
			if dw.machines[NodeC].down || l != dw.Launch(NodeC) {
				return nil, errors.New("simtest: replica lifetime not running")
			}
			if dw.bulkCut[NodeC] || dw.bulkCut[creator] {
				return nil, errBulkCut
			}
			return &bulkPeer{dw: dw, from: from, creator: creator}, nil
		}})
	if err != nil {
		dw.fatal("sender %s: %v", creator, err)
	}
	return s
}

// bulkPeer is one Bulk session to C's receiver.
type bulkPeer struct {
	dw      *DeliveryWorld
	from    record.UUID
	creator Node
	closed  bool
}

func (p *bulkPeer) live() error {
	if p.closed || p.dw.bulkCut[NodeC] || p.dw.bulkCut[p.creator] {
		p.closed = true
		return errBulkCut
	}
	return nil
}

func (p *bulkPeer) Deliver(ctx context.Context, frame []byte) (delivery.Progress, error) {
	if err := p.live(); err != nil {
		return delivery.Progress{}, err
	}
	s, err := p.dw.rcv.Ingest(ctx, p.from, frame)
	if err != nil {
		return delivery.Progress{}, err
	}
	return p.dw.rcv.Progress(ctx, s)
}

func (p *bulkPeer) Need(ctx context.Context, s record.OriginStream) (delivery.Progress, error) {
	if err := p.live(); err != nil {
		return delivery.Progress{}, err
	}
	return p.dw.rcv.Progress(ctx, s)
}

func (p *bulkPeer) Close() error { p.closed = true; return nil }

// PartitionBulk cuts the Bulk class to and from n; n keeps running and its
// Live and Control links stay up.
func (dw *DeliveryWorld) PartitionBulk(n Node) { dw.bulkCut[n] = true }

// HealBulk restores n's Bulk class.
func (dw *DeliveryWorld) HealBulk(n Node) { dw.bulkCut[n] = false }

// Slot runs one replied 2-byte write from origin n at offset.
func (dw *DeliveryWorld) Slot(attempt string, n Node, offset int64) *Call {
	c := dw.Submit(n, attempt, dw.intent(offset))
	dw.Run()
	dw.Calls = append(dw.Calls, c)
	dw.observe()
	return c
}

// Pair invokes conflicting writes from D and E on the same range before
// either returns (the CC cell), then runs them.
func (dw *DeliveryWorld) Pair(attempt string, offset int64) []*Call {
	d := dw.Submit(NodeD, attempt+"/D", dw.intent(offset))
	e := dw.Submit(NodeE, attempt+"/E", dw.intent(offset))
	dw.Run()
	dw.Calls = append(dw.Calls, d, e)
	dw.observe()
	return []*Call{d, e}
}

func (dw *DeliveryWorld) intent(offset int64) Intent {
	i := len(dw.History.Trace.Calls)
	return Intent{Kind: "write", Name: "f", Offset: offset, Data: fmt.Appendf(nil, "%c%d", 'P'+rune(i), i%10)}
}

// Deliver runs every sender's pass until a round sends nothing.
func (dw *DeliveryWorld) Deliver() {
	for range 16 {
		sent := 0
		for _, n := range []Node{NodeA, NodeD, NodeE} {
			if s := dw.senders[n]; s != nil {
				rep, err := s.Pass(dw.Ctx)
				if err != nil {
					dw.fatal("pass %s: %v", n, err)
				}
				sent += rep.Sent
			}
		}
		dw.observe()
		if sent == 0 {
			return
		}
	}
	dw.fatal("simtest: delivery did not quiesce")
}

// CrashA crashes A (RAM lost, disk intact); its sender is gone with it.
func (dw *DeliveryWorld) CrashA() {
	dw.Crash(NodeA)
	delete(dw.senders, NodeA)
}

// RestartA restarts A from its intact disk as a new launch, recovery-only
// (it is not Auth1's sequencer launch, so it holds no sequencer right; the
// fence world's RestartRecoveryOnly asserts a completed close, which comes
// later on this path), and reopens its old stream there.
func (dw *DeliveryWorld) RestartA() {
	dw.Restart(NodeA)
	dw.recovery[NodeA] = true
	dw.aSource = dw.openSource(NodeA, dw.Stream(NodeA))
}

// Forward starts old A's stream sender at A's recovery-only launch, the
// verified durable holder of that stream after the change.
func (dw *DeliveryWorld) Forward() {
	if dw.aSource == nil {
		dw.fatal("simtest: A not restarted")
	}
	dw.senders[NodeA] = dw.newSender(dw.Launch(NodeA), dw.aSource, NodeA)
}

// ChoosePair is the A-crash pair choice: the former B with intact RAM, A's
// recovery-only launch (classified, its intact disk covering A's stream)
// and C, whose coverage of A's stream stops at its last checkpoint.
func (dw *DeliveryWorld) ChoosePair() promotion.Pair {
	d := dw.Derive(dw.Evidence())
	cover := uint64(0)
	if l, ok := dw.LagOf(d, dw.Stream(NodeA)); ok {
		cover = l.Through
	}
	var cands []promotion.Candidate
	for _, n := range []Node{NodeA, NodeB, NodeC} {
		c := promotion.Candidate{Launch: dw.Launch(n), Admitted: true, Alive: true, Ready: true, Verified: true, Lineage: true, Reserved: true,
			Coverage: map[record.UUID]uint64{dw.volume: cover}}
		switch n {
		case NodeA:
			c.Returning, c.Classified = true, true
			c.Coverage[dw.volume] = uint64(len(dw.aFrames()))
		case NodeB:
			c.RAMIntact, c.Coverage[dw.volume] = dw.Launch(NodeB) == dw.Authority.OwnerPartner, 0
		}
		cands = append(cands, c)
	}
	a, b := dw.machines[NodeA].id, dw.machines[NodeB].id
	return promotion.Choose(promotion.PairInput{Members: []promotion.Member{{Volume: dw.volume, Replicas: dw.Authority.Volumes[0].Replicas}},
		Candidates: cands, Replaced: a, FormerA: a, FormerB: b})
}

// Transition prepares the RC13 controller's crash-path attempt over the R05
// workload (NewTransition without its seeded classes).
func (dw *DeliveryWorld) Transition() *TransitionWorld {
	tw := &TransitionWorld{FenceWorld: dw.FenceWorld, Class: "replied", Trigger: transition.TriggerSequencer, Attempt: dw.uuid("attempt/r05"),
		parts: map[Node]*participant{}, closed: map[Node]bool{}, promised: map[Node]bool{}, recovered: map[Node]bool{},
		clockNow: time.Unix(1_700_000_000, 0), Calls: slices.Clone(dw.Calls)}
	tw.Last = dw.Calls[len(dw.Calls)-1]
	tw.ctlRoot = tw.disk("controller-root")
	for n := range nodeCount {
		tw.parts[n] = &participant{tw: tw, node: n, disk: tw.disk("answers/" + n.String()), persists: map[string]int{}}
	}
	return tw
}

// Owed is every stream whose frames C is owed: A's, D's and E's.
func (dw *DeliveryWorld) Owed() []record.OriginStream {
	return []record.OriginStream{dw.Stream(NodeA), dw.Stream(NodeD), dw.Stream(NodeE)}
}

// aFrames is A's durable stream: its reopened source after the restart,
// otherwise its synced ledger prefix.
func (dw *DeliveryWorld) aFrames() [][]byte {
	if dw.aSource != nil {
		return dw.readSource(dw.aSource)
	}
	return dw.A.Ledger.Frames()[:dw.A.Ledger.Durable()]
}

// creatorFrames is n's durable own stream.
func (dw *DeliveryWorld) creatorFrames(n Node) [][]byte {
	if n == NodeA {
		return dw.aFrames()
	}
	return dw.readSource(dw.O[n].Source.OriginSource)
}

func (dw *DeliveryWorld) readSource(src *segment.OriginSource) [][]byte {
	cursor, err := src.Cursor(dw.Ctx, nil)
	if err != nil {
		dw.fatal("cursor: %v", err)
	}
	var out [][]byte
	for {
		raw, _, err := cursor.Next(dw.Ctx)
		if errors.Is(err, io.EOF) {
			return out
		}
		if err != nil {
			dw.fatal("cursor: %v", err)
		}
		out = append(out, slices.Clone(raw))
	}
}

// observe adds every newly durable creator frame to the external record.
func (dw *DeliveryWorld) observe() {
	for _, n := range []Node{NodeA, NodeC, NodeD, NodeE} {
		dw.Record.observe(dw.Stream(n), dw.creatorFrames(n))
	}
}

// Evidence is the durable delivery evidence for R = {C}: every creator's
// durable frames and C's durable checkpoints (which reach the owner as
// PROGRESS over C's control link). omit drops creators' streams, as an
// owner deriving from its own stream only would.
func (dw *DeliveryWorld) Evidence(omit ...Node) delivery.Input {
	in := delivery.Input{Volume: dw.volume, Replicas: []record.Launch{dw.Launch(NodeC)}}
	for _, n := range []Node{NodeA, NodeC, NodeD, NodeE} {
		if slices.Contains(omit, n) {
			continue
		}
		for _, raw := range dw.creatorFrames(n) {
			ref, err := record.NormalReference(raw)
			if err != nil {
				dw.fatal("ref: %v", err)
			}
			in.Frames = append(in.Frames, delivery.Frame{Ref: ref, Bytes: int64(len(raw))})
			if n == NodeC && ref.Kind == record.NormalFrontierKind {
				in.Checkpoints = append(in.Checkpoints, dw.checkpoint(raw, ref))
			}
		}
	}
	return in
}

func (dw *DeliveryWorld) checkpoint(raw []byte, ref record.NormalRef) delivery.Checkpoint {
	r, err := record.DecodeNormal(raw)
	if err != nil {
		dw.fatal("checkpoint: %v", err)
	}
	f, ok := r.Payload.(record.NormalFrontier)
	if !ok {
		dw.fatal("checkpoint: %T", r.Payload)
	}
	return delivery.Checkpoint{Frame: ref, Frontier: f}
}

// Derive is delivery.Derive over in.
func (dw *DeliveryWorld) Derive(in delivery.Input) delivery.Derivation { return delivery.Derive(in) }

// LagOf is C's lag entry for s.
func (dw *DeliveryWorld) LagOf(d delivery.Derivation, s record.OriginStream) (delivery.Lag, bool) {
	for _, l := range d.Lag {
		if l.Replica == dw.Launch(NodeC) && l.Stream == s {
			return l, true
		}
	}
	return delivery.Lag{}, false
}

// OwedFrames totals the frames C is owed across every stream.
func (dw *DeliveryWorld) OwedFrames(d delivery.Derivation) uint64 {
	var n uint64
	for _, ob := range d.Obligations {
		if ob.Replica == dw.Launch(NodeC) {
			n += ob.Through - ob.From + 1
		}
	}
	return n
}

// RetentionInput is the retention evidence over in: one open segment per
// stream, every origin's source released through its tail (so only replica
// dependencies keep a prefix), every pin category surveyed and empty, no
// recovery hold, ample capacity, and C's queue at its derived backlog under
// limit.
func (dw *DeliveryWorld) RetentionInput(in delivery.Input, limit int64) retention.Input {
	segs := map[record.OriginStream]*retention.Segment{}
	var used int64
	for _, f := range in.Frames {
		s := segs[f.Ref.Stream]
		if s == nil {
			s = &retention.Segment{Stream: f.Ref.Stream, First: f.Ref.Sequence}
			segs[f.Ref.Stream] = s
		}
		s.First, s.Last, s.Bytes = min(s.First, f.Ref.Sequence), max(s.Last, f.Ref.Sequence), s.Bytes+f.Bytes
		used += f.Bytes
	}
	out := retention.Input{Now: dw.clock, Delivery: in, Surveyed: retention.PinCategories, Holds: noHolds{},
		Capacity: retention.Capacity{Total: 1 << 30, Used: used, Reserve: 1 << 20, MaxRecord: 64 << 10}}
	for _, s := range segs {
		out.Segments = append(out.Segments, *s)
		out.Releases = append(out.Releases, retention.Release{Stream: s.Stream, Through: s.Last})
	}
	var backlog int64
	for _, l := range delivery.Derive(in).Lag {
		if l.Replica == dw.Launch(NodeC) {
			backlog += l.BytesBehind
		}
	}
	out.Queues = []retention.Queue{{Replica: dw.Launch(NodeC), Bytes: backlog, Limit: limit}}
	return out
}

// Retention is retention.Calculate over RetentionInput.
func (dw *DeliveryWorld) Retention(in delivery.Input, limit int64) retention.Report {
	return retention.Calculate(dw.RetentionInput(in, limit))
}

type noHolds struct{}

func (noHolds) RecoveryHolds(record.UUID) ([]retention.Pin, error) { return nil, nil }

// RetainsOwed is the retention gate check: every frame replica is owed (from
// its lag in d) is kept, by a replica dependency at exactly the first owed
// sequence.
func RetainsOwed(rep retention.Report, d delivery.Derivation, replica record.Launch) []string {
	var out []string
	for _, l := range d.Lag {
		if l.Replica != replica || l.Through >= l.OwedTail {
			continue
		}
		i := slices.IndexFunc(rep.Streams, func(s retention.StreamReport) bool { return s.Stream == l.Stream })
		if i < 0 || rep.Streams[i].Keep > l.Through+1 {
			out = append(out, fmt.Sprintf("stream of %x releases frame %d still owed", l.Stream.Origin[:4], l.Through+1))
			continue
		}
		if !slices.ContainsFunc(rep.Reasons, func(r retention.Reason) bool {
			return r.Category == retention.CategoryReplica && r.Stream == l.Stream && r.Replica == replica && r.Keep == l.Through+1
		}) {
			out = append(out, fmt.Sprintf("stream of %x has no replica hold at %d", l.Stream.Origin[:4], l.Through+1))
		}
	}
	return out
}

// ObligationsCover is the A' gate check: every obligation before the change
// is covered by one on the same stream and replica after it, from no later
// and through at least as far.
func ObligationsCover(before, after []delivery.Obligation) []string {
	var out []string
	for _, b := range before {
		if !slices.ContainsFunc(after, func(a delivery.Obligation) bool {
			return a.Replica == b.Replica && a.Stream == b.Stream && a.From <= b.From && a.Through >= b.Through
		}) {
			out = append(out, fmt.Sprintf("obligation %d..%d of %x to %x lost", b.From, b.Through, b.Stream.Origin[:4], b.Replica.Node[:4]))
		}
	}
	return out
}

// FrameRecord is the external record: each creator frame's exact bytes,
// added when the harness first sees it durable at its creator.
type FrameRecord struct {
	Frames   map[record.OriginStream][][]byte
	Problems []string
}

func (r *FrameRecord) observe(s record.OriginStream, raws [][]byte) {
	have := r.Frames[s]
	if len(raws) < len(have) {
		r.Problems = append(r.Problems, fmt.Sprintf("stream of %x: durable frames %d..%d vanished", s.Origin[:4], len(raws)+1, len(have)))
	}
	for i, raw := range raws {
		switch {
		case i >= len(have):
			r.Frames[s] = append(r.Frames[s], raw)
		case !bytes.Equal(have[i], raw):
			r.Problems = append(r.Problems, fmt.Sprintf("stream of %x: durable frame %d rewritten", s.Origin[:4], i+1))
		}
	}
}

// Clone copies the recorded frames (for negative mutations).
func (r *FrameRecord) Clone() map[record.OriginStream][][]byte {
	out := maps.Clone(r.Frames)
	for s, f := range out {
		out[s] = slices.Clone(f)
	}
	return out
}

// RecordCheck compares C's copy of every foreign stream in rec with rec:
// every frame through the stream's owed tail must be present byte for byte
// (no frame lost), and every frame of the copy must be in rec (nothing
// installed that was not durable at its creator).
func (dw *DeliveryWorld) RecordCheck(rec map[record.OriginStream][][]byte) []string {
	var out []string
	for _, s := range dw.Owed() {
		want, have := rec[s][:owedLen(rec[s])], dw.CopyFrames(s)
		for i, raw := range want {
			if i >= len(have) {
				out = append(out, fmt.Sprintf("stream of %x: frames %d..%d missing at C", s.Origin[:4], i+1, len(want)))
				break
			}
			if !bytes.Equal(raw, have[i]) {
				out = append(out, fmt.Sprintf("stream of %x: frame %d differs at C", s.Origin[:4], i+1))
			}
		}
		for i := len(rec[s]); i < len(have); i++ {
			out = append(out, fmt.Sprintf("stream of %x: frame %d at C was not durable at its creator", s.Origin[:4], i+1))
		}
	}
	return out
}

// owedLen is the length of the prefix through the owed tail: trailing
// receiver checkpoints are not owed (D7).
func owedLen(raws [][]byte) int {
	n := len(raws)
	for n > 0 {
		ref, err := record.NormalReference(raws[n-1])
		if err != nil || ref.Kind != record.NormalFrontierKind {
			break
		}
		n--
	}
	return n
}

// CopyFrames reads C's verified replica-v3/ copy of s (nil when absent).
func (dw *DeliveryWorld) CopyFrames(s record.OriginStream) [][]byte {
	disk, err := dw.machines[NodeC].runtime.Disk("origin")
	if err != nil {
		dw.fatal("disk C: %v", err)
	}
	src, err := segment.OpenRollingOriginSource(dw.Ctx, replicaTree{disk}, s, segment.OriginLimits{})
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		dw.fatal("copy of %x: %v", s.Origin[:4], err)
	}
	return dw.readSource(src)
}

// replicaTree opens C's replica-v3/ copies with the origin-v3/ layout.
type replicaTree struct{ segment.Backend }

func (b replicaTree) name(n string) string {
	if n == "origin-v3" || strings.HasPrefix(n, "origin-v3/") {
		return "replica-v3" + strings.TrimPrefix(n, "origin-v3")
	}
	return n
}

func (b replicaTree) Open(ctx context.Context, n string, flag int, perm fs.FileMode) (vfs.File, error) {
	return b.Backend.Open(ctx, b.name(n), flag, perm)
}

func (b replicaTree) Stat(ctx context.Context, n string) (vfs.Info, error) {
	return b.Backend.Stat(ctx, b.name(n))
}

func (b replicaTree) OpenDir(ctx context.Context, n string) (vfs.Dir, error) {
	return b.Backend.OpenDir(ctx, b.name(n))
}

func (b replicaTree) SyncDir(ctx context.Context, n string) error {
	return b.Backend.SyncDir(ctx, b.name(n))
}
