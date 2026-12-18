package simtest

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"slices"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/recovery/rejoin"
	"git.buetow.org/homelabfs/internal/recovery/selection"
	"git.buetow.org/homelabfs/internal/recovery/transition"
	"git.buetow.org/homelabfs/internal/replication/delivery"
	"git.buetow.org/homelabfs/internal/replication/receiver"
	"git.buetow.org/homelabfs/internal/sim"
)

// R07 (RC15): return the former A after the successor's activation
// (Simulation.md "Returning former owner scenario R07 (RC15)"). The RC13
// world runs one SEQUENCER attempt to SERVING (A' = B, B' = C). The former A
// then restarts in a new launch and runs the real rejoin machine: RECOVERING,
// classification of every frame of its old ledger stream against the
// successor's cut (RC11 selection over the survey), preservation of the
// divergent suffix with segment.QuarantineOriginSuffix, and catch-up of the
// selected history's origin streams through the real R15 receiver (on A's
// disk, its checkpoints continuing A's old stream under the new launch) fed
// by one real R16 sender per origin. Harness glue: the manifest view is the
// harness's own selection; the senders reach the receiver by direct calls
// (no transport); the successor serves through the RC13 glue.
//
// Limitation (Takeover.md "RC15 returning-owner implementation decisions",
// catch-up binding): catch-up covers the predecessor history only, under the
// predecessor binding the successor names. The successor writes nothing
// after activation here, and the R15 receiver refuses streams of another
// epoch or configuration (TestTraceRejoinR07SuccessorBindingRefusesHistory),
// so catch-up of successor-configuration streams and post-activation writes
// is not exercised; W1 closes it.

// rejoinRun is one returning former A.
type rejoinRun struct {
	t         *testing.T
	tw        *TransitionWorld
	ctx       context.Context
	old, self record.Launch
	stream    record.OriginStream
	disk      segment.Backend
	rj        *rejoin.Rejoin
	local     segment.OriginLocal
	frames    []rejoin.Frame
	cut       selection.Decision
	plan      rejoin.Plan
	src       *segment.OriginSource
	recv      *receiver.Receiver
	senders   []*delivery.Sender
	passes    int
}

// servedTransition runs the RC13 attempt for class to SERVING.
func servedTransition(t *testing.T, seed uint64, class string) *TransitionWorld {
	t.Helper()
	tw := NewTransition(New(t, seed), class, transition.TriggerSequencer)
	tw.Begin()
	tw.SuccessorRead("before")
	s, err := tw.Drive(2)
	served(t, tw, s, err, 0)
	return tw
}

// returnFormerA restarts A in a new launch and enters RECOVERING. tear, when
// set, leaves a partial frame at the next position of A's old stream first,
// as a crash inside an append would.
func returnFormerA(t *testing.T, tw *TransitionWorld, tear bool) *rejoinRun {
	t.Helper()
	rr := &rejoinRun{t: t, tw: tw, ctx: tw.Ctx, old: tw.Launch(NodeA), stream: tw.Stream(NodeA)}
	tw.Restart(NodeA)
	rr.self = tw.Launch(NodeA)
	disk, err := tw.machines[NodeA].runtime.Disk("origin")
	if err != nil {
		t.Fatal(err)
	}
	rr.disk = disk
	if tear {
		rr.tear()
	}
	act, err := tw.ctl.GetActivation(rr.ctx, tw.volume)
	if err != nil || act.Activation.Attempt != tw.Attempt || act.Activation.Sequencer.Node != tw.Launch(NodeB).Node {
		t.Fatalf("no newer activation found by the returning A: %+v %v", act, err)
	}
	succ, err := tw.successorAuthorityObject(rr.ctx)
	if err != nil {
		t.Fatal(err)
	}
	if rr.rj, err = rejoin.Begin(rejoin.Entry{Self: rr.self, Old: rr.old, Former: rejoin.FormerSequencer, Successor: succ}); err != nil {
		t.Fatal(err)
	}
	rr.gated("recovering")
	return rr
}

// gated records a client read at A, unavailable while A holds no role.
func (rr *rejoinRun) gated(id string) {
	if rr.rj.Serving() {
		rr.t.Fatal("returning A serves")
	}
	rr.tw.unavailable(NodeA, "rejoin-"+id, rr.rj.State().String())
}

// tear writes and syncs half of a frame at A's next stream position.
func (rr *rejoinRun) tear() {
	local, err := segment.ReadOriginLocal(rr.ctx, rr.disk, rr.stream, segment.OriginLimits{})
	if err != nil || len(local.Frames) == 0 {
		rr.t.Fatalf("tear: %v", err)
	}
	r, err := record.DecodeNormal(local.Frames[len(local.Frames)-1])
	if err != nil {
		rr.t.Fatal(err)
	}
	r.Sequence++
	full, err := record.EncodeNormal(r)
	if err != nil {
		rr.t.Fatal(err)
	}
	dir := segment.OriginDirectory(rr.stream)
	f, err := rr.disk.Open(rr.ctx, fmt.Sprintf("%s/s%020d.hfsn", dir, r.Sequence), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		rr.t.Fatal(err)
	}
	if _, err := f.WriteAt(rr.ctx, full[:len(full)/2], 0); err != nil {
		rr.t.Fatal(err)
	}
	if err := errors.Join(f.Sync(rr.ctx), f.Close(), rr.disk.SyncDir(rr.ctx, dir)); err != nil {
		rr.t.Fatal(err)
	}
}

// classify reads A's old stream read-only and classifies it against the
// successor's cut and the given retained assertions.
func (rr *rejoinRun) classify(asserted ...segment.DurableAssertion) error {
	var err error
	if rr.local, err = segment.ReadOriginLocal(rr.ctx, rr.disk, rr.stream, segment.OriginLimits{}); err != nil {
		rr.t.Fatal(err)
	}
	if rr.frames, err = rejoin.Decode(rr.local.Frames); err != nil {
		rr.t.Fatal(err)
	}
	if rr.cut, err = rr.tw.Select(); err != nil || !rr.cut.Ready() {
		rr.t.Fatalf("successor cut: %v %+v", err, rr.cut.Blocks)
	}
	rr.plan = rejoin.Classify(rr.stream, rr.frames, rr.local.Torn, rejoin.Manifest{Cut: rr.cut.Cut, Assertions: asserted})
	return rr.rj.Classify(rr.plan)
}

// checkClasses is the per-frame oracle: a selected grant and evidence of a
// slot resolved by an adopted COMMIT or DECLINE are required; evidence of the
// last slot is divergent exactly when the cut resolved it by closed absence
// (class staged).
func (rr *rejoinRun) checkClasses() {
	outcome, absent := map[record.NormalRef]selection.Outcome{}, map[record.NormalRef]bool{}
	for _, s := range rr.cut.Cut {
		outcome[s.Grant], absent[s.Grant] = s.Outcome, s.Basis == selection.BasisClosedAbsence
	}
	for i, v := range rr.plan.Frames {
		want := rejoin.RequiredSource
		switch p := rr.frames[i].Payload.(type) {
		case record.MemoryAcceptance:
			if absent[p.Grant] {
				want = rejoin.DivergentSuffix
			}
		case record.NormalResult:
			if absent[p.Grant] {
				want = rejoin.DivergentSuffix
			}
		case record.NormalGrant:
			if _, ok := outcome[v.Ref]; !ok {
				rr.t.Fatalf("frame %d: grant outside the cut", v.Ref.Sequence)
			}
		}
		if v.Class != want {
			rr.t.Fatalf("frame %d (kind %d): %s (%s), want %s", v.Ref.Sequence, v.Ref.Kind, v.Class, v.Reason, want)
		}
	}
	noEffect := rr.tw.Class == "staged"
	if divergent := rr.plan.From != 0 && rr.plan.From <= uint64(len(rr.frames)); divergent != noEffect {
		rr.t.Fatalf("class %s: divergent complete suffix %v (from %d of %d)", rr.tw.Class, divergent, rr.plan.From, len(rr.frames))
	}
}

// preserve moves the divergent suffix into the evidence tree (or just
// reopens the stream) and checks the evidence bytes.
func (rr *rejoinRun) preserve() {
	rr.t.Helper()
	err := rr.rj.Preserve(rr.ctx, func(ctx context.Context, p rejoin.Plan) error {
		from, refs, torn := p.Suffix()
		var err error
		rr.src, err = segment.QuarantineOriginSuffix(ctx, rr.disk, rr.stream, segment.SuffixQuarantine{From: from, Frames: refs, Torn: torn,
			Authorize: func(context.Context, []record.NormalRef, *record.TornTail) error {
				if rr.rj.State() != rejoin.Recovering {
					return errors.New("not recovering")
				}
				return nil
			}})
		return err
	})
	if err != nil {
		rr.t.Fatalf("preserve: %v", err)
	}
	if rr.src == nil {
		if rr.src, err = segment.OpenRollingOriginSource(rr.ctx, rr.disk, rr.stream, segment.OriginLimits{}); err != nil {
			rr.t.Fatal(err)
		}
	}
	rr.checkEvidence()
}

// checkEvidence: every divergent frame is in the evidence tree with its
// original bytes, and the stream holds exactly the kept prefix.
func (rr *rejoinRun) checkEvidence() {
	from, refs, torn := rr.plan.Suffix()
	for _, ref := range refs {
		if got := rr.read(segment.SuffixEvidencePath(ref)); string(got) != string(rr.local.Frames[ref.Sequence-rr.local.First]) {
			rr.t.Fatalf("evidence of frame %d differs", ref.Sequence)
		}
	}
	if torn != nil && len(rr.read(segment.SuffixTornEvidencePath(*torn))) != int(torn.Length) {
		rr.t.Fatal("torn evidence differs")
	}
	kept := uint64(len(rr.local.Frames))
	if from != 0 {
		kept = from - 1
	}
	if got, err := segment.ReadOriginLocal(rr.ctx, rr.disk, rr.stream, segment.OriginLimits{}); err != nil || uint64(len(got.Frames)) != kept || got.Torn != nil {
		rr.t.Fatalf("stream after preserve: %d frames, want %d (%v)", len(got.Frames), kept, err)
	}
}

func (rr *rejoinRun) read(name string) []byte {
	f, err := rr.disk.Open(rr.ctx, name, os.O_RDONLY, 0)
	if err != nil {
		rr.t.Fatalf("read %s: %v", name, err)
	}
	defer func() { _ = f.Close() }()
	b := make([]byte, 1<<20)
	n, err := f.ReadAt(rr.ctx, b, 0)
	if err != nil && !errors.Is(err, io.EOF) {
		rr.t.Fatal(err)
	}
	return b[:n]
}

// openCatchUp opens the R15 receiver on A's disk and one R16 sender per
// origin. The receiver's authority is the rejoin's HistoryBinding: the
// predecessor authority the successor's attempt names (D1/D5 predecessor
// hashes), never the copy on A's disk taken on trust.
func (rr *rejoinRun) openCatchUp() {
	tw := rr.tw
	binding, err := rr.rj.HistoryBinding(tw.Authority, tw.header().Predecessors)
	if err != nil {
		rr.t.Fatalf("history binding: %v", err)
	}
	succ, err := tw.successorAuthorityObject(rr.ctx)
	if err != nil {
		rr.t.Fatal(err)
	}
	if _, err := rr.rj.HistoryBinding(succ, tw.header().Predecessors); !errors.Is(err, rejoin.ErrBinding) {
		rr.t.Fatalf("successor accepted as the predecessor binding: %v", err)
	}
	rr.recv, err = receiver.Open(rr.ctx, receiver.Config{Backend: rr.disk, Self: rr.self, Authority: binding, Volume: tw.volume,
		Own: rr.src, OwnStream: rr.stream, Interval: time.Nanosecond, Now: time.Now})
	if err != nil {
		rr.t.Fatal(err)
	}
	for _, n := range []Node{NodeC, NodeD, NodeE} {
		peer := rejoinPeer{r: rr.recv, forwarder: tw.machines[n].id}
		s, err := delivery.NewSender(delivery.SenderConfig{Self: tw.Launch(n), Volume: tw.volume, Replicas: []record.Launch{rr.self},
			Held:    []delivery.Held{{Stream: tw.Stream(n), Source: tw.O[n].Source.OriginSource}},
			Dial:    func(context.Context, record.Launch) (delivery.Peer, error) { return peer, nil },
			Credits: tw.budget()})
		if err != nil {
			rr.t.Fatal(err)
		}
		rr.senders = append(rr.senders, s)
	}
}

// catchUpPass is one bounded pass of every sender; current when all
// converged.
func (rr *rejoinRun) catchUpPass(ctx context.Context) (bool, error) {
	rr.passes++
	current := true
	for _, s := range rr.senders {
		rep, err := s.Pass(ctx)
		if err != nil {
			return false, err
		}
		current = current && rep.Converged()
	}
	return current, nil
}

// catchUp runs passes until the rejoin reaches REPLICA (bounded).
func (rr *rejoinRun) catchUp() {
	rr.openCatchUp()
	for range 8 {
		if err := rr.rj.CatchUp(rr.ctx, rr.catchUpPass); err != nil {
			rr.t.Fatalf("catch-up: %v", err)
		}
		if rr.rj.State() == rejoin.Replica {
			break
		}
		rr.gated(fmt.Sprintf("catching-up-%d", rr.passes))
	}
	if rr.rj.State() != rejoin.Replica {
		rr.t.Fatalf("not current after %d passes", rr.passes)
	}
	rr.checkCopies()
}

// checkCopies: A's copy of every origin stream holds the origin's whole
// durable stream with a matching durable checkpoint, and A's old stream
// continues after the kept prefix with frames of the new launch only.
func (rr *rejoinRun) checkCopies() {
	for _, n := range []Node{NodeC, NodeD, NodeE} {
		raws, _, err := rr.tw.rawFrames(n)
		if err != nil {
			rr.t.Fatal(err)
		}
		st := rr.recv.Status(rr.tw.Stream(n))
		if st.State != receiver.StateOK || st.Through != uint64(len(raws)) || st.CheckpointThrough != st.Through {
			rr.t.Fatalf("copy of %s: %+v, want through %d", n, st, len(raws))
		}
	}
	local, err := segment.ReadOriginLocal(rr.ctx, rr.disk, rr.stream, segment.OriginLimits{})
	if err != nil {
		rr.t.Fatal(err)
	}
	frames, err := rejoin.Decode(local.Frames)
	if err != nil {
		rr.t.Fatal(err)
	}
	kept := len(rr.local.Frames)
	if rr.plan.From != 0 {
		kept = int(rr.plan.From - 1)
	}
	if len(frames) <= kept {
		rr.t.Fatal("no checkpoint continued A's old stream")
	}
	for _, f := range frames[kept:] {
		if f.Ref.Creator != rr.self || f.Ref.Kind != record.NormalFrontierKind {
			rr.t.Fatalf("frame %d after the kept prefix: creator %v kind %d", f.Ref.Sequence, f.Ref.Creator, f.Ref.Kind)
		}
	}
}

// refuseFailback is the R07 negative: every way to give A back to the
// returning node is refused, and coordination still holds exactly the
// successor's one activation.
func (rr *rejoinRun) refuseFailback() {
	tw := rr.tw
	if err := rr.rj.Eligible(rejoin.RoleSequencer); !errors.Is(err, rejoin.ErrNoFailback) {
		rr.t.Fatalf("eligible as A: %v", err)
	}
	if err := rr.rj.AdmitPair(rr.self, tw.Launch(NodeC)); !errors.Is(err, rejoin.ErrNoFailback) {
		rr.t.Fatalf("pair with the former A as A': %v", err)
	}
	if err := rejoin.CheckPair(rr.self.Node, []record.UUID{rr.old.Node}); !errors.Is(err, rejoin.ErrNoFailback) {
		rr.t.Fatalf("takeover naming the former A: %v", err)
	}
	act, err := tw.ctl.GetActivation(rr.ctx, tw.volume)
	if err != nil || act.Activation.Attempt != tw.Attempt || tw.Activates != 1 || tw.Activated != 1 {
		rr.t.Fatalf("activation changed: %+v %v (%d/%d)", act, err, tw.Activates, tw.Activated)
	}
}

// oracle: the successor still serves, nothing is lost, the whole history
// passes CheckConcurrentHistory.
func (rr *rejoinRun) oracle() {
	tw := rr.tw
	if _, ok := tw.SuccessorRead("after-rejoin"); !ok {
		rr.t.Fatal("successor stopped serving")
	}
	if got := tw.HistoryCheck(); len(got) != 0 {
		rr.t.Fatalf("lost history: %q", got)
	}
	if len(tw.Problems) != 0 {
		rr.t.Fatalf("problems: %q", tw.Problems)
	}
	if r := tw.History.Check(); r.Verdict != sim.ConcurrentPass {
		rr.t.Fatalf("oracle %s: %s", r.Verdict, r.Reason)
	}
}

// rejoinPeer delivers to A's receiver by direct call; every reply carries
// the receiver's latest durable checkpoint after a flush.
type rejoinPeer struct {
	r         *receiver.Receiver
	forwarder record.UUID
}

func (p rejoinPeer) Deliver(ctx context.Context, frame []byte) (delivery.Progress, error) {
	rep, err := p.r.Ingest(ctx, p.forwarder, frame)
	if err != nil {
		return delivery.Progress{}, err
	}
	return p.Need(ctx, rep.Stream)
}

func (p rejoinPeer) Need(ctx context.Context, s record.OriginStream) (delivery.Progress, error) {
	if err := p.r.Flush(ctx); err != nil {
		return delivery.Progress{}, err
	}
	rep, err := p.r.Need(ctx, s)
	return delivery.Progress{Checkpoint: rep.Checkpoint, Received: rep.Through, HoleAt: rep.HoleAt}, err
}

func (rejoinPeer) Close() error { return nil }

// TestTraceRejoinR07 runs R07 for every seeded class over the eight seeds:
// staged leaves a divergent suffix (A's PREPARED acceptance of a slot the
// successor resolved NO_EFFECT by closed absence); the others, decline with
// its adopted DECLINE included, keep every frame.
func TestTraceRejoinR07(t *testing.T) {
	t.Parallel()
	for _, class := range SeedClasses {
		for _, seed := range seeds {
			t.Run(fmt.Sprintf("%s/seed%d", class, seed), func(t *testing.T) {
				rr := returnFormerA(t, servedTransition(t, seed, class), false)
				if err := rr.classify(); err != nil {
					t.Fatalf("classify: %v", err)
				}
				rr.checkClasses()
				rr.refuseFailback()
				rr.preserve()
				rr.gated("preserved")
				rr.catchUp()
				rr.gated("replica")
				rr.refuseFailback()
				if err := rr.rj.AdmitPair(rr.tw.Launch(NodeB), rr.self); err != nil {
					t.Fatalf("former A as B' after catch-up: %v", err)
				}
				rr.oracle()
			})
		}
	}
}

// TestTraceRejoinR07TornTail: a crash inside A's last append left a partial
// frame that no retained assertion reaches; it joins the divergent suffix
// and is preserved, and the stream continues below it.
func TestTraceRejoinR07TornTail(t *testing.T) {
	t.Parallel()
	for _, class := range []string{"staged", "pending", "replied"} {
		for _, seed := range seeds[:4] {
			t.Run(fmt.Sprintf("%s/seed%d", class, seed), func(t *testing.T) {
				rr := returnFormerA(t, servedTransition(t, seed, class), true)
				if err := rr.classify(); err != nil {
					t.Fatalf("classify: %v", err)
				}
				if rr.plan.Torn == nil || rr.plan.Torn.Class != rejoin.DivergentSuffix || rr.plan.From == 0 {
					t.Fatalf("torn plan %+v from %d", rr.plan.Torn, rr.plan.From)
				}
				rr.checkClasses()
				rr.preserve()
				rr.catchUp()
				rr.refuseFailback()
				rr.oracle()
			})
		}
	}
}

// TestTraceRejoinR07ConflictQuarantines is the negative: a retained
// assertion reaches the torn frame (bytes asserted durable are missing), so
// the returning A quarantines, moves nothing, never catches up and stays
// unavailable while the successor keeps serving.
func TestTraceRejoinR07ConflictQuarantines(t *testing.T) {
	t.Parallel()
	for _, seed := range seeds[:4] {
		t.Run(fmt.Sprintf("seed%d", seed), func(t *testing.T) {
			rr := returnFormerA(t, servedTransition(t, seed, "staged"), true)
			before, err := segment.ReadOriginLocal(rr.ctx, rr.disk, rr.stream, segment.OriginLimits{})
			if err != nil || before.Torn == nil {
				t.Fatalf("torn fixture: %v", err)
			}
			err = rr.classify(segment.DurableAssertion{Stream: rr.stream, Through: before.Torn.Sequence})
			if !errors.Is(err, rejoin.ErrQuarantined) || rr.rj.State() != rejoin.Quarantined {
				t.Fatalf("classify: %v %v", err, rr.rj.State())
			}
			if err := rr.rj.Preserve(rr.ctx, func(context.Context, rejoin.Plan) error { return errors.New("must not run") }); !errors.Is(err, rejoin.ErrState) {
				t.Fatalf("preserve after quarantine: %v", err)
			}
			after, err := segment.ReadOriginLocal(rr.ctx, rr.disk, rr.stream, segment.OriginLimits{})
			if err != nil || after.Torn == nil || *after.Torn != *before.Torn || len(after.Frames) != len(before.Frames) ||
				!slices.EqualFunc(after.Frames, before.Frames, func(a, b []byte) bool { return string(a) == string(b) }) {
				t.Fatalf("quarantine changed the stream: %v", err)
			}
			if err := rr.rj.Eligible(rejoin.RolePartner); !errors.Is(err, rejoin.ErrState) {
				t.Fatalf("eligible as B' while quarantined: %v", err)
			}
			rr.gated("quarantined")
			rr.refuseFailback()
			rr.oracle()
		})
	}
}

// TestTraceRejoinR07SuccessorBindingRefusesHistory pins the limitation the
// catch-up binding decision rests on: a receiver bound to the successor
// authority refuses the predecessor-epoch origin streams that hold the
// selected cut, so they are caught up under the predecessor binding.
func TestTraceRejoinR07SuccessorBindingRefusesHistory(t *testing.T) {
	t.Parallel()
	tw := servedTransition(t, seeds[0], "replied")
	rr := returnFormerA(t, tw, false)
	if err := rr.classify(); err != nil {
		t.Fatal(err)
	}
	rr.preserve()
	succ, err := tw.successorAuthorityObject(rr.ctx)
	if err != nil {
		t.Fatal(err)
	}
	cfg := receiver.Config{Backend: rr.disk, Self: rr.self, Authority: succ, Volume: tw.volume,
		Own: rr.src, OwnStream: rr.stream, Interval: time.Nanosecond, Now: time.Now}
	if _, err := receiver.Open(rr.ctx, cfg); err == nil {
		t.Fatal("successor binding accepted A's predecessor-epoch stream as its own")
	}
	// An own stream at the successor's epoch opens, and still refuses the
	// predecessor-epoch frames of the selected cut.
	cfg.OwnStream = rr.stream
	cfg.OwnStream.Epoch, cfg.OwnStream.Configuration = succ.Volumes[0].Epoch, succ.Volumes[0].Configuration
	mkdirStream(t, rr.ctx, rr.disk, cfg.OwnStream)
	if cfg.Own, err = segment.OpenRollingOriginSource(rr.ctx, rr.disk, cfg.OwnStream, segment.OriginLimits{}); err != nil {
		t.Fatal(err)
	}
	r, err := receiver.Open(rr.ctx, cfg)
	if err != nil {
		t.Fatalf("receiver under the successor binding: %v", err)
	}
	raws, _, err := tw.rawFrames(NodeC)
	if err != nil || len(raws) == 0 {
		t.Fatalf("origin frames: %v", err)
	}
	if _, err := r.Ingest(rr.ctx, tw.machines[NodeC].id, raws[0]); !errors.Is(err, receiver.ErrRejected) {
		t.Fatalf("predecessor-epoch frame under the successor binding: %v", err)
	}
}

func mkdirStream(t *testing.T, ctx context.Context, disk segment.Backend, s record.OriginStream) {
	t.Helper()
	dir := "."
	for _, part := range strings.Split(segment.OriginDirectory(s), "/") {
		next := path.Join(dir, part)
		if err := disk.Mkdir(ctx, next, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
			t.Fatal(err)
		}
		if err := disk.SyncDir(ctx, dir); err != nil {
			t.Fatal(err)
		}
		dir = next
	}
}
