package normalnode

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"

	"git.buetow.org/homelabfs/internal/admission"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/fsservice"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/replication/memory"
	"git.buetow.org/homelabfs/internal/replication/origin"
	"git.buetow.org/homelabfs/internal/replication/sequencer"
	"git.buetow.org/homelabfs/internal/replication/verify"
	"git.buetow.org/homelabfs/internal/storage"
)

// closure is A's role state for one installed authority. Every Machine and
// memory-recipient call runs inside serial.Sequence: both write A's stream.
type closure struct {
	hash           record.Hash
	view           *logicalview.Store
	planner        *fsservice.LogicalPlanner
	permissions    fsservice.UnixPermissions
	permissionView fsapi.UUID
	frames         *sequencer.FrameStore
	budget         *admission.Budget
	verifier       *verify.Verifier
	serial         *SerialStream
	published      *PublishedLog
	machine        *sequencer.Machine
	recipient      *memory.Recipient
	carrier        Carrier
}

// memoryLimits bound A's memory-recipient retention per closure.
var memoryLimits = func() admission.Limits {
	r := admission.Resources{Bytes: 64 << 20, Operations: 64, OwnerRAM: 64 << 20, Dependencies: 64 << 20}
	return admission.Limits{Global: r, PerPeer: r, PerVolume: r}
}()

// build constructs A's closure state for authority a.
func (s *roleState) build(ctx context.Context, a record.NormalAuthority) (*closure, error) {
	if len(a.Volumes) != 1 {
		return nil, fmt.Errorf("normalnode: one closure volume per authority: %w", fsapi.Unsupported)
	}
	if s.cfg.Trust == nil {
		return nil, fmt.Errorf("normalnode: no trust delegate for A's committed view")
	}
	hash, err := record.NormalAuthorityHash(a)
	if err != nil {
		return nil, err
	}
	c := &closure{hash: hash, frames: sequencer.NewFrameStore(), carrier: s.carrier()}
	if c.budget, err = s.budget(); err != nil { // one budget for the view and the Machine
		return nil, err
	}
	baseline, err := s.view(ctx, a, c)
	if err != nil {
		return nil, err
	}
	if err := s.stream(ctx, a, c); err != nil {
		return nil, err
	}
	return c, s.sequencer(a, c, baseline)
}

// view builds the committed view over A's captured baseline and its planner.
func (s *roleState) view(ctx context.Context, a record.NormalAuthority, c *closure) (record.Hash, error) {
	snapshot, limits, err := s.cfg.Committed.Baseline(ctx)
	if err != nil {
		return record.Hash{}, fmt.Errorf("normalnode: committed baseline: %w", err)
	}
	baseline, err := baselineHash(snapshot, limits)
	if err != nil {
		return record.Hash{}, err
	}
	if c.verifier, err = verify.New(verify.Config{Authority: a, Frames: c.frames, Delegate: s.cfg.Trust}); err != nil {
		return record.Hash{}, err
	}
	var generation fsapi.UUID
	if _, err := rand.Read(generation[:]); err != nil {
		return record.Hash{}, err
	}
	limit := s.cfg.Limits
	if limit == (logicalview.Limits{}) {
		limit = defaultLimits
	}
	if c.view, err = logicalview.New(ctx, logicalview.Config{Authority: a, Generation: generation, Baseline: []storage.Snapshot{snapshot}, Budget: c.budget, Verifier: c.verifier, Limits: limit}); err != nil {
		return record.Hash{}, fmt.Errorf("normalnode: committed view: %w", err)
	}
	c.permissionView = s.cfg.PermissionView
	if c.permissions, err = fsservice.NewUnixPermissions(c.permissionView); err != nil {
		return record.Hash{}, err
	}
	c.planner, err = fsservice.NewLogicalPlanner(fsservice.LogicalConfig{View: c.view, Permissions: c.permissions})
	return baseline, err
}

func (s *roleState) budget() (*admission.Budget, error) {
	if s.cfg.Budget != nil {
		return s.cfg.Budget, nil
	}
	return admission.New(admission.DefaultConfig())
}

// stream opens A's journal as its shared stream and the PUBLISHED history.
func (s *roleState) stream(ctx context.Context, a record.NormalAuthority, c *closure) error {
	stream := originStream(a, s.local.Node, s.cfg.Journal)
	src, next, err := s.cfg.Journals.Open(ctx, stream)
	if err != nil {
		return fmt.Errorf("normalnode: A's journal: %w", err)
	}
	alloc, err := sequencer.NewStreamAllocator(stream, next, src)
	if err != nil {
		return err
	}
	if c.serial, err = NewSerialStream(alloc); err != nil {
		return err
	}
	c.published, err = NewPublishedLog(c.carrier)
	return err
}

// sequencer builds the Machine and A's memory recipient for remote origins.
func (s *roleState) sequencer(a record.NormalAuthority, c *closure, baseline record.Hash) error {
	var err error
	c.machine, err = sequencer.New(sequencer.Config{Authority: a, Closure: hex.EncodeToString(a.Closure[:]), Stream: c.serial.Stream(), Baseline: baseline,
		Planner: c.planner, View: c.view, Verifier: c.verifier, Ledger: c.serial.Ledger(), Frames: c.frames, Network: c.published, Budget: c.budget})
	if err != nil {
		return err
	}
	c.recipient, err = memory.New(memory.Config{Self: s.local, Authority: a, Baseline: baseline, Limits: memoryLimits, Stream: memoryStream{c.serial, s.local}})
	return err
}

// readConfig serves reads from the same committed view the Machine feeds.
func (c *closure) readConfig() sequencer.ReadConfig {
	return sequencer.ReadConfig{View: c.view, Observer: c.planner, PermissionView: c.permissionView, Permissions: c.permissions, History: c.published}
}

func originStream(a record.NormalAuthority, node, journal fsapi.UUID) record.OriginStream {
	v := a.Volumes[0]
	return record.OriginStream{Cluster: a.Cluster, Volume: v.Volume, Generation: v.Generation, Configuration: v.Configuration, Epoch: v.Epoch, Origin: node, Journal: journal}
}

// memoryStream places A's acceptances (as M) at the next position of A's own
// stream; it is only used inside serial.Sequence.
type memoryStream struct {
	serial *SerialStream
	self   record.Launch
}

func (m memoryStream) Next(history record.OriginStream, creator record.Launch) (record.OriginStream, uint64, error) {
	if creator != m.self || history.Volume != m.serial.Stream().Volume {
		return record.OriginStream{}, 0, fmt.Errorf("normalnode: acceptance for a foreign creator or history")
	}
	return m.serial.Stream(), m.serial.Next(), nil
}

// pump lets the Machine dispatch until it is idle or holds an outstanding
// slot; it runs inside serial.Sequence.
func (c *closure) pump(ctx context.Context) (sequencer.Event, error) {
	var e sequencer.Event
	for range 64 {
		var err error
		if e, err = c.machine.Step(ctx); err != nil || e.Kind == sequencer.Idle || e.Kind == sequencer.Waiting {
			return e, err
		}
	}
	return e, nil
}

// buildOrigin builds this node's origin on its first READY session with M.
// It runs under the replication lock; a failure keeps the session unready.
func (s *roleState) buildOrigin(a record.NormalAuthority, hash record.Hash, session fsapi.UUID) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.origin != nil && s.origin.hash == hash {
		return nil // one origin per install, even after its session closed
	}
	cfg := origin.Config{Authority: a, Stream: originStream(a, s.local.Node, s.cfg.Journal), Launch: s.local, Session: session, Peer: s.carrier()}
	if s.local == a.Sequencer {
		if s.closure == nil || s.closure.hash != hash {
			return fmt.Errorf("%w: owner origin without A's closure", ErrNotReady)
		}
		cfg.Shared = s.closure.serial
	} else {
		src, next, err := s.cfg.Journals.Open(context.Background(), cfg.Stream)
		if err != nil {
			return fmt.Errorf("normalnode: origin journal: %w", err)
		}
		cfg.Source, cfg.Next = src, next
	}
	o, err := origin.New(cfg)
	if err != nil {
		return err
	}
	s.origin = &boundOrigin{origin: o, hash: hash, session: session}
	return nil
}
