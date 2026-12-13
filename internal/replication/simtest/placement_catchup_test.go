package simtest

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"git.buetow.org/homelabfs/internal/replication/authz"
	"io"
	"io/fs"
	"path"
	"slices"
	"strings"
	"time"

	"git.buetow.org/homelabfs/internal/admission"
	"git.buetow.org/homelabfs/internal/checkpoint/closure"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/recovery/placement"
	"git.buetow.org/homelabfs/internal/replication/delivery"
	"git.buetow.org/homelabfs/internal/replication/receiver"
	"git.buetow.org/homelabfs/internal/vfs"
)

// catchUp is D's catch-up for V before I4 (Takeover.md "Step 2: placement
// move", P1 and P2): a real receiver.Receiver on D's own crashable staging
// disk, opened under placement.StagingView; the pinned closure checkpoint
// c0 staged and installed by the RC21 resync (AdvanceResync from a
// receiver.StageHolder); and the suffix delivered by real delivery.Senders
// of A, C and E built by placement.NewSender. Harness glue: the checkpoint
// and its BASELINE_REQUIRED policy frame are issued under the staging view,
// because the R15 receiver verifies both against its own configured
// authority; the policy frame is encoded at A's next position but not
// appended to A's ledger; the baseline artifact is synthetic bytes; the
// receiver's checkpoint stream is a second journal of D on the staging disk.
// A member without simulated streams (V2) or an authority of a later epoch
// (no successor serves in this harness) has no bytes to copy: its catch-up
// is a paper receipt, enabled per run.
type catchUp struct {
	pw      *placementWorld
	disk    *vfs.Simulator
	view    record.NormalAuthority
	r       *receiver.Receiver
	self    record.Launch
	pin     *pinned
	holder  *countingHolder
	senders map[Node]*delivery.Sender
	frames  map[record.OriginStream][][]byte
	// crashed are the resync failpoints D already crashed at; crashEvery
	// makes D crash once at each new one.
	crashed    map[string]bool
	crashEvery bool
	crashes    int
	paper      bool
	delivered  int
}

func newCatchUp(pw *placementWorld) *catchUp {
	return &catchUp{pw: pw, disk: pw.disk("staging/D"), crashed: map[string]bool{}}
}

func (cu *catchUp) ownStream() record.OriginStream {
	s := cu.pw.Stream(NodeD)
	s.Journal = cu.pw.uuid("journal/D/replica")
	return s
}

// real reports that V under pred has simulated streams to copy.
func (cu *catchUp) real(c placement.Catchup) bool {
	for _, v := range cu.pw.auths[c.Predecessor].Volumes {
		if v.Volume == c.Volume {
			return c.Volume == cu.pw.volume && v.Epoch == 1
		}
	}
	return false
}

// open (re)opens D's receiver from durable state alone for D's current
// launch.
func (cu *catchUp) open(ctx context.Context, c placement.Catchup) error {
	pw := cu.pw
	view, err := placement.StagingView(pw.auths[c.Predecessor], c.Volume, pw.id(NodeD))
	if err != nil {
		return err
	}
	// A member without simulated slots has no selected cut to capture: the
	// receiver's view keeps the moved volume only (harness limit).
	return cu.openUnder(ctx, view, c.Volume)
}

// openUnder opens D's receiver for volume under view, restricted to that
// volume.
func (cu *catchUp) openUnder(ctx context.Context, view record.NormalAuthority, volume record.UUID) error {
	pw := cu.pw
	view.Volumes = slices.DeleteFunc(slices.Clone(view.Volumes), func(v record.NormalVolume) bool { return v.Volume != volume })
	ownStream := cu.ownStream()
	for _, v := range view.Volumes {
		ownStream.Configuration, ownStream.Epoch = v.Configuration, v.Epoch
	}
	dir := "."
	for _, part := range strings.Split(segment.OriginDirectory(ownStream), "/") {
		next := path.Join(dir, part)
		if err := cu.disk.Mkdir(ctx, next, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
			return err
		}
		if err := cu.disk.SyncDir(ctx, dir); err != nil {
			return err
		}
		dir = next
	}
	own, err := segment.OpenRollingOriginSource(ctx, cu.disk, ownStream, segment.OriginLimits{})
	if err != nil {
		return err
	}
	clock := time.Unix(1_700_000_000, 0)
	r, err := receiver.Open(ctx, receiver.Config{Backend: cu.disk, Self: pw.Launch(NodeD), Authority: view, Volume: volume, Own: own, OwnStream: ownStream,
		CopyLimits: segment.OriginLimits{Instance: segment.Limits{Segments: 3, Bytes: 1 << 20}, Instances: 256}, Interval: time.Second,
		Now: func() time.Time { clock = clock.Add(time.Hour); return clock }})
	if err != nil {
		return err
	}
	cu.view, cu.r, cu.self, cu.senders = view, r, pw.Launch(NodeD), nil
	return nil
}

// crash loses the staging disk's unsynced bytes and the receiver process.
func (cu *catchUp) crash() {
	cu.disk.Crash()
	cu.r, cu.senders = nil, nil
}

// lose replaces D's copy store by an empty one.
func (cu *catchUp) lose() {
	cu.disk = cu.pw.disk(fmt.Sprintf("staging/D/%d", cu.crashes))
	cu.crashes++
	cu.r, cu.senders = nil, nil
}

func (cu *catchUp) sources() []Node { return []Node{NodeA, NodeC, NodeE} }

// refresh reads every stream's durable frames at its holder.
func (cu *catchUp) refresh(ctx context.Context) error {
	pw := cu.pw
	cu.frames = map[record.OriginStream][][]byte{pw.Stream(NodeA): pw.A.Ledger.Frames()[:pw.A.Ledger.Durable()]}
	for _, n := range []Node{NodeC, NodeD, NodeE} {
		cursor, err := pw.O[n].Source.Cursor(ctx, nil)
		if err != nil {
			return err
		}
		var out [][]byte
		for {
			raw, _, err := cursor.Next(ctx)
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				return err
			}
			out = append(out, raw)
		}
		cu.frames[pw.Stream(n)] = out
	}
	return nil
}

// capture pins c0: the committed view at A's selected cut under the staging
// view, every stream its durable prefix. drop omits one origin's stream.
func (cu *catchUp) capture(ctx context.Context, drop record.UUID) (*pinned, error) {
	pw := cu.pw
	if err := cu.refresh(ctx); err != nil {
		return nil, err
	}
	sel := pw.A.Store.Frontiers().Selected
	if sel == nil {
		return nil, errors.New("simtest: nothing selected")
	}
	v := closure.View{Authority: cu.view, Cut: *sel}
	for _, n := range []Node{NodeA, NodeC, NodeD, NodeE} {
		if pw.id(n) != drop {
			v.Streams = append(v.Streams, closure.Stream{Stream: pw.Stream(n), Anchor: 1, Frames: cu.frames[pw.Stream(n)]})
		}
	}
	p := &pinned{baseline: make([]byte, int(record.ClosureChunkSize)+4096)}
	for i := range p.baseline {
		p.baseline[i] = byte(i * 7)
	}
	var table []byte
	for off := 0; off < len(p.baseline); off += int(record.ClosureChunkSize) {
		sum := sha256.Sum256(p.baseline[off:min(off+int(record.ClosureChunkSize), len(p.baseline))])
		table = append(table, sum[:]...)
	}
	base := record.ArtifactRef{Name: "baseline", Length: uint64(len(p.baseline)), SHA256: sha256.Sum256(p.baseline), ChunkSize: record.ClosureChunkSize, ChunkRoot: sha256.Sum256(table)}
	h := sha256.Sum256([]byte("c0"))
	meta := closure.Meta{Checkpoint: pw.uuid("checkpoint/c0"), Baseline: base, Catalog: h, Payload: h, Ledgers: h}
	p.inputs = closure.Inputs{Authority: cu.view, Required: []record.OriginStream{pw.Stream(NodeE)}}
	var err error
	if p.m, err = closure.Capture(v, meta); err != nil {
		return nil, err
	}
	if p.raw, err = record.EncodeClosureCheckpoint(p.m); err != nil {
		return nil, err
	}
	if p.d, err = record.ClosureCheckpointDigest(p.m); err != nil {
		return nil, err
	}
	return p, cu.policy(p)
}

// policy encodes the BASELINE_REQUIRED policy for D naming c0.
func (cu *catchUp) policy(p *pinned) error {
	pw := cu.pw
	ahash, err := record.NormalAuthorityHash(cu.view)
	if err != nil {
		return err
	}
	pol := record.ReplicaPolicy{Authority: ahash, Volume: pw.volume, Replica: pw.id(NodeD), Serial: 1, Policy: record.PolicyBaselineRequired,
		Reason: record.PolicyReasonAddedReplica, Approval: sha256.Sum256([]byte("placement plan")), Checkpoint: &p.d}
	for _, sc := range p.m.Sources {
		if sc.Stream.Origin != pw.id(NodeD) {
			pol.Suffix = append(pol.Suffix, record.StreamStart{Stream: sc.Stream, Start: sc.Through + 1})
		}
	}
	rec := record.NormalRecord{Stream: pw.Stream(NodeA), Sequence: pw.A.Ledger.Next() + 1, Operation: pw.uuid("policy/placement"), Creator: pw.Launch(NodeA), Payload: pol}
	if p.policy, err = record.EncodeNormal(rec); err != nil {
		return err
	}
	p.ref, err = record.NormalReference(p.policy)
	return err
}

// stage advances the resync. An injected crash loses D's unsynced staging
// bytes and restarts D as a new incarnation; the next P1 resumes.
func (cu *catchUp) stage(ctx context.Context) (bool, error) {
	rs := receiver.Resync{Policy: cu.pin.policy, Inputs: cu.pin.inputs, Holders: []receiver.StageSource{cu.holder}}
	rs.Failpoint = func(point string) error {
		if cu.crashEvery && !cu.crashed[point] {
			cu.crashed[point] = true
			return errCrash
		}
		return nil
	}
	ph, err := cu.r.AdvanceResync(ctx, rs)
	if errors.Is(err, errCrash) {
		// The first crashes restart D as a new incarnation (a sim.Node has
		// a bounded number of lifetimes); later ones crash the staging
		// store under the same incarnation.
		if cu.crashes++; cu.crashes <= 3 {
			cu.pw.crashNode(NodeD)
			cu.pw.restartNode(NodeD)
		} else {
			cu.crash()
		}
		return false, nil
	}
	if errors.Is(err, receiver.ErrNoHolder) {
		return false, nil
	}
	return err == nil && ph == receiver.PhaseReplaying, err
}

// catchPeer is one Bulk session from a holder to D's staging receiver.
type catchPeer struct {
	cu   *catchUp
	r    *receiver.Receiver
	from record.UUID
}

func (p *catchPeer) live() error {
	if p.cu.r != p.r {
		return errBulkCut
	}
	return nil
}

func (p *catchPeer) Deliver(ctx context.Context, frame []byte) (delivery.Progress, error) {
	if err := p.live(); err != nil {
		return delivery.Progress{}, err
	}
	x := r05Receiver{p.r}
	s, err := x.Ingest(ctx, p.from, frame)
	if err != nil {
		return delivery.Progress{}, err
	}
	p.cu.delivered++
	return x.Progress(ctx, s)
}

func (p *catchPeer) Need(ctx context.Context, s record.OriginStream) (delivery.Progress, error) {
	if err := p.live(); err != nil {
		return delivery.Progress{}, err
	}
	return r05Receiver{p.r}.Progress(ctx, s)
}

func (p *catchPeer) Close() error { return nil }

func (cu *catchUp) source(n Node) *segment.OriginSource {
	if n == NodeA {
		return cu.pw.A.Ledger.source
	}
	return cu.pw.O[n].Source.OriginSource
}

// deliver runs the holders' senders towards D's current launch until they
// send nothing more.
func (cu *catchUp) deliver(ctx context.Context) error {
	pw := cu.pw
	if cu.senders == nil {
		cu.senders = map[Node]*delivery.Sender{}
		for _, n := range cu.sources() {
			if pw.machines[n].down {
				continue
			}
			credits, err := admission.New(admission.DefaultConfig())
			if err != nil {
				return err
			}
			from, r := pw.id(n), cu.r
			s, err := placement.NewSender(pw.Launch(n), pw.volume, cu.self, []delivery.Held{{Stream: pw.Stream(n), Source: cu.source(n)}},
				func(_ context.Context, l record.Launch) (delivery.Peer, error) {
					if cu.r != r || l != cu.self || pw.machines[NodeD].down {
						return nil, errors.New("simtest: D's staging receiver is not running")
					}
					return &catchPeer{cu: cu, r: r, from: from}, nil
				}, credits)
			if err != nil {
				return err
			}
			cu.senders[n] = s
		}
	}
	for range 16 {
		sent := 0
		for _, n := range cu.sources() {
			if s := cu.senders[n]; s != nil {
				rep, err := s.Pass(ctx)
				if err != nil {
					return fmt.Errorf("pass %s: %w", n, err)
				}
				sent += rep.Sent
			}
		}
		if sent == 0 {
			return nil
		}
	}
	return errors.New("simtest: catch-up delivery did not quiesce")
}

func (cu *catchUp) streams() []record.OriginStream {
	var out []record.OriginStream
	for _, n := range cu.sources() {
		out = append(out, cu.pw.Stream(n))
	}
	return out
}

// paperDigest names the catch-up of a member without simulated bytes.
func paperDigest(c record.UUID) record.Hash {
	return sha256.Sum256(append([]byte("simtest paper catch-up"), c[:]...))
}

// catchup is P1 at D.
func (cu *catchUp) catchup(ctx context.Context, c placement.Catchup) (placement.Receipt, bool, error) {
	pw := cu.pw
	if !cu.real(c) {
		return placement.Receipt{Holder: pw.Launch(NodeD), Volume: c.Volume, Predecessor: c.Predecessor, Checkpoint: paperDigest(c.Volume)}, cu.paper, nil
	}
	if cu.r == nil || cu.self != pw.Launch(NodeD) {
		if err := cu.open(ctx, c); err != nil {
			return placement.Receipt{}, false, err
		}
	}
	if cu.pin == nil {
		p, err := cu.capture(ctx, record.UUID{})
		if err != nil {
			return placement.Receipt{}, false, err
		}
		h, err := receiver.NewStageHolder(p.raw, map[string][]byte{"baseline": p.baseline})
		if err != nil {
			return placement.Receipt{}, false, err
		}
		cu.pin, cu.holder = p, &countingHolder{t: pw.t, h: h, forbidden: map[string]bool{}, crashAt: -1}
	}
	if ok, err := cu.stage(ctx); err != nil || !ok {
		return placement.Receipt{}, false, err
	}
	if err := cu.deliver(ctx); err != nil {
		return placement.Receipt{}, false, err
	}
	return placement.Collect(ctx, placement.ReceiverCopy{Receiver: cu.r}, cu.self, c, cu.pin.d, cu.streams())
}

// readiness is P2 at D: every holder's durable stream through the boundary
// is in D's durable copy. A new incarnation re-verifies from disk.
func (cu *catchUp) readiness(ctx context.Context, req placement.ReadinessRequest) (record.PlacementReadiness, bool, error) {
	pw := cu.pw
	c := placement.Catchup{Volume: req.Volume, Predecessor: req.Predecessor}
	if !cu.real(c) {
		return record.PlacementReadiness{Transition: req.Attempt, Volume: req.Volume, Predecessor: req.Predecessor, Checkpoint: paperDigest(req.Volume),
			Base: req.Through, Through: req.Through, Replay: paperDigest(req.Volume), Reserve: req.Reserve}, cu.paper, nil
	}
	if cu.r == nil || cu.self != pw.Launch(NodeD) {
		if err := cu.open(ctx, c); err != nil {
			return record.PlacementReadiness{}, false, err
		}
	}
	if cu.pin == nil {
		return record.PlacementReadiness{}, false, nil
	}
	if err := cu.deliver(ctx); err != nil {
		return record.PlacementReadiness{}, false, err
	}
	if err := cu.refresh(ctx); err != nil {
		return record.PlacementReadiness{}, false, err
	}
	want, err := cu.want()
	if err != nil {
		return record.PlacementReadiness{}, false, err
	}
	base := record.NormalCut{Volume: req.Volume, Selected: cu.pin.m.Cut}
	base.Selected.Slot.Authority = req.Predecessor
	return placement.Ready(ctx, placement.ReceiverCopy{Receiver: cu.r}, req, cu.pin.d, base, want, 1<<30)
}

// want is the per-stream cut D must hold: every holder's stream tail as the
// harness reads it from the holders' journals (refresh), with the reference
// of the last frame. The controller's boundary is a slot cut and carries no
// stream hashes, so the harness plays the holders here.
func (cu *catchUp) want() ([]record.SourceCut, error) {
	var want []record.SourceCut
	for _, s := range cu.streams() {
		sc := record.SourceCut{Stream: s, Anchor: 1, Through: uint64(len(cu.frames[s]))}
		if sc.Through > 0 {
			ref, err := record.NormalReference(cu.frames[s][sc.Through-1])
			if err != nil {
				return nil, err
			}
			sc.Last = &ref
		}
		want = append(want, sc)
	}
	return want, nil
}

// copyEquals compares D's durable copies with every holder's stream: an OK
// copy of the same length whose durable head reference (the SHA-256 of the
// last frame) is the holder's. Frames below the head are not re-read here;
// the receiver verified each against its stream when it ingested it.
func (cu *catchUp) copyEquals(ctx context.Context) error {
	if err := cu.refresh(ctx); err != nil {
		return err
	}
	want, err := cu.want()
	if err != nil {
		return err
	}
	if err := cu.r.Flush(ctx); err != nil {
		return err
	}
	c := placement.ReceiverCopy{Receiver: cu.r}
	for _, w := range want {
		if st := cu.r.Status(w.Stream); st.State != receiver.StateOK || st.Through != w.Through {
			return fmt.Errorf("copy of %s: %+v, holder has %d frames", w.Stream.Origin, st, w.Through)
		}
		if w.Through == 0 {
			continue
		}
		if head, ok, err := c.Head(ctx, w.Stream); err != nil || !ok || head != *w.Last {
			return fmt.Errorf("copy of %s: durable head %+v (%v, %v), holder ends at %+v", w.Stream.Origin, head, ok, err, *w.Last)
		}
	}
	return nil
}

// requireXFenced is the X fence after I4 (M01.2): the leaving node keeps no
// replica role in the successor; A, B and D, which promised at I8, cannot
// install the predecessor again, so none advertises a session under it; and
// the new replica's receiver, opened under the successor, refuses a replica
// session for C's predecessor stream and C's frames of it, forwarded by C,
// by authority mismatch. C itself is no I8 instance and holds no promise: it
// is fenced by what the others refuse.
func (cu *catchUp) requireXFenced(ctx context.Context, pred, succ record.NormalAuthority, leaving Node) error {
	pw := cu.pw
	if placement.InR(succ, pw.id(leaving)) || slices.Contains(placement.RecoverySources(succ, pw.volume), pw.id(leaving)) {
		return fmt.Errorf("%s keeps a replica role in the successor", leaving)
	}
	for _, n := range []Node{NodeA, NodeB, NodeD} {
		fresh, err := authz.New(pw.Launch(n))
		if err != nil {
			return err
		}
		if err := fresh.SetPromiseFloor(pw.Stores[n]); err != nil {
			return err
		}
		if err := fresh.Install(pred); err == nil {
			return fmt.Errorf("%s installs the predecessor after I4", n)
		}
		if _, err := fresh.Advertise(); err == nil {
			return fmt.Errorf("%s advertises a session under the predecessor after I4", n)
		}
	}
	cu.crash()
	if err := cu.openUnder(ctx, succ, pw.volume); err != nil {
		return fmt.Errorf("D's receiver under the successor: %w", err)
	}
	old := pw.Stream(leaving)
	if _, err := cu.r.Need(ctx, old); !errors.Is(err, receiver.ErrRejected) {
		return fmt.Errorf("replica session for %s's predecessor stream after I4: %v", leaving, err)
	}
	if len(cu.frames[old]) == 0 {
		return fmt.Errorf("%s has no predecessor frame to offer", leaving)
	}
	if _, err := cu.r.Ingest(ctx, pw.id(leaving), cu.frames[old][0]); !errors.Is(err, receiver.ErrRejected) {
		return fmt.Errorf("%s's predecessor frame accepted after I4: %v", leaving, err)
	}
	return nil
}

// requireHeadCompared: against D's real durable copy, readiness holds for
// the holders' cuts and for no cut whose Last names other bytes.
func (cu *catchUp) requireHeadCompared(ctx context.Context, pred record.Hash) error {
	want, err := cu.want()
	if err != nil {
		return err
	}
	c := placement.ReceiverCopy{Receiver: cu.r}
	req := placement.ReadinessRequest{Attempt: cu.pw.volume, Volume: cu.pw.volume, Predecessor: pred, Reserve: 1}
	if _, ok, err := placement.Ready(ctx, c, req, cu.pin.d, record.NormalCut{}, want, 1); err != nil || !ok {
		return fmt.Errorf("not ready for the holders' cuts: %v %v", ok, err)
	}
	i := slices.IndexFunc(want, func(w record.SourceCut) bool { return w.Last != nil })
	if i < 0 {
		return fmt.Errorf("no stream with frames")
	}
	forged := *want[i].Last
	forged.SHA256[0] ^= 1
	want[i].Last = &forged
	if _, ok, err := placement.Ready(ctx, c, req, cu.pin.d, record.NormalCut{}, want, 1); err != nil || ok {
		return fmt.Errorf("ready for a cut D does not hold: %v %v", ok, err)
	}
	return nil
}

func receiverStageDir(cu *catchUp) string {
	return receiver.StageDirectory(cu.pw.Authority.Cluster, cu.pw.volume, cu.pw.position().Generation, cu.pin.d)
}
