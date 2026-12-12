package simtest

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path"
	"slices"
	"strings"

	"git.buetow.org/homelabfs/internal/admission"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/fsservice"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/replication/memory"
	"git.buetow.org/homelabfs/internal/replication/sequencer"
	"git.buetow.org/homelabfs/internal/replication/verify"
	"git.buetow.org/homelabfs/internal/storage"
	"git.buetow.org/homelabfs/internal/transport"
)

// Ledger is A's owned grant ledger: RAM installation in stream order plus a
// FIFO durable append to A's OriginSource. Blocked models A's disk stalled:
// installs (and so sends) continue, durability does not.
type Ledger struct {
	refs    []record.NormalRef
	frames  [][]byte
	flushed int
	Blocked bool
	source  *segment.OriginSource
	stream  record.OriginStream
	creator record.Launch
}

// Next is the next free position of A's stream.
func (l *Ledger) Next() uint64 { return uint64(len(l.refs) + 1) }

// Install accepts exactly position Next, then flushes unless blocked.
func (l *Ledger) Install(ctx context.Context, ref record.NormalRef, frame []byte) error {
	if ref.Sequence != l.Next() || ref.Stream != l.stream {
		return fmt.Errorf("simtest ledger: install %d, want %d", ref.Sequence, l.Next())
	}
	l.refs = append(l.refs, ref)
	l.frames = append(l.frames, slices.Clone(frame))
	if l.Blocked {
		return nil
	}
	return l.Flush(ctx)
}

// Flush appends every installed, not yet durable frame in order.
func (l *Ledger) Flush(ctx context.Context) error {
	for l.flushed < len(l.frames) {
		if _, err := l.source.Append(ctx, l.frames[l.flushed]); err != nil {
			return err
		}
		l.flushed++
	}
	return nil
}

// Durable reports how many installed frames are synced.
func (l *Ledger) Durable() int { return l.flushed }

// Installed reports how many frames are in RAM.
func (l *Ledger) Installed() int { return len(l.refs) }

// Frames returns owned copies of the installed frames in stream order; the
// first Durable() of them are synced (a closure checkpoint capture reads
// only those, RC22).
func (l *Ledger) Frames() [][]byte {
	out := make([][]byte, len(l.frames))
	for i, f := range l.frames {
		out[i] = slices.Clone(f)
	}
	return out
}

func (l *Ledger) installed(ref record.NormalRef) bool { return slices.Contains(l.refs, ref) }

// nextFor allocates for memory.Stream: A's acceptances share A's stream.
func (l *Ledger) nextFor(history record.OriginStream, creator record.Launch) (record.OriginStream, uint64, error) {
	if creator != l.creator || history.Volume != l.stream.Volume {
		return record.OriginStream{}, 0, errors.New("simtest ledger: foreign creator or history")
	}
	return l.stream, l.Next(), nil
}

type ledgerStream struct{ l *Ledger }

func (s ledgerStream) Next(h record.OriginStream, c record.Launch) (record.OriginStream, uint64, error) {
	return s.l.nextFor(h, c)
}

// claim is the planning input of one submitted operation (G-09 glue).
type claim struct {
	id         record.UUID
	origin     Node
	intent     Intent
	command    fsapi.Command
	cred       fsapi.Cred
	allocation fsapi.ObjectID
	wire       record.Request
	bound      record.Request // O's claim once bound to the granted intent
}

// PublishedSlot is one slot A announced, in visible order.
type PublishedSlot struct {
	Operation record.UUID
	Grant     record.NormalRef
	NoEffect  bool
}

// Sequencer is machine A: sequencer, logical view, evidence verifier and
// memory recipient for remote origins.
type Sequencer struct {
	w         *World
	stream    record.OriginStream
	Store     *logicalview.Store
	Planner   *fsservice.LogicalPlanner
	Frames    *sequencer.FrameStore
	Ledger    *Ledger
	Machine   *sequencer.Machine
	Memory    *memory.Recipient
	claims    map[record.UUID]*claim
	grants    map[record.NormalRef]record.UUID
	Published []PublishedSlot
	Events    []sequencer.Event
	Cancels   []record.CancelReply
	Errors    []error
	// OwnGrants holds grants A issued to itself (O = A); the owner-origin
	// glue (owner.go) acts on them.
	OwnGrants [][]byte
	// Dones lists every barrier DONE A handed to its network (barrier.go).
	Dones []BarrierDone
	owner *owner
	early map[record.NormalRef]parked
}

// parked is a DURABLE that overtook its DATA frame.
type parked struct {
	from Node
	d    record.Durable
}

func newSequencer(w *World) *Sequencer {
	s := &Sequencer{w: w, stream: w.Stream(NodeA), Frames: sequencer.NewFrameStore(), claims: map[record.UUID]*claim{}, grants: map[record.NormalRef]record.UUID{}, early: map[record.NormalRef]parked{}}
	s.Ledger = &Ledger{stream: s.stream, creator: w.Launch(NodeA), source: w.openSource(NodeA, s.stream)}
	budget := w.budget()
	verifier, err := verify.New(verify.Config{Authority: w.Authority, Frames: s.Frames, Delegate: allowChecks{}})
	if err != nil {
		w.fatal("verifier: %v", err)
	}
	s.Store, err = logicalview.New(w.Ctx, logicalview.Config{Authority: w.Authority, Generation: w.uuid("view"), Baseline: []storage.Snapshot{w.baselineSnapshot()}, Budget: budget, Verifier: verifier,
		Limits: logicalview.Limits{MaxSnapshotBytes: 64 << 10, MaxClaimBytes: 64 << 10, Versions: 64, Claims: 64, Handles: 256, Readers: 8, Dependencies: 64, Identities: 128}})
	if err != nil {
		w.fatal("logical view: %v", err)
	}
	permissions, err := fsservice.NewUnixPermissions(w.uuid("policy"))
	if err != nil {
		w.fatal("permissions: %v", err)
	}
	if s.Planner, err = fsservice.NewLogicalPlanner(fsservice.LogicalConfig{View: s.Store, Permissions: permissions, Clock: fixedClock{}}); err != nil {
		w.fatal("planner: %v", err)
	}
	s.Machine, err = sequencer.New(sequencer.Config{Authority: w.Authority, Closure: "closure", Stream: s.stream, Baseline: w.baselineHash(),
		Planner: s.Planner, View: s.Store, Verifier: verifier, Ledger: s.Ledger, Frames: s.Frames, Network: seqNet{s}, Budget: budget})
	if err != nil {
		w.fatal("sequencer: %v", err)
	}
	s.Memory = w.newRecipient(NodeA, ledgerStream{s.Ledger})
	return s
}

func (w *World) newRecipient(n Node, stream memory.Stream) *memory.Recipient {
	m, err := w.recipient(n, stream)
	if err != nil {
		w.fatal("memory %s: %v", n, err)
	}
	return m
}

func (w *World) recipient(n Node, stream memory.Stream) (*memory.Recipient, error) {
	r := admission.Resources{Bytes: 1 << 20, Operations: 64, OwnerRAM: 1 << 20, Dependencies: 1 << 20}
	return memory.New(memory.Config{Self: w.Launch(n), Authority: w.Authority, Baseline: w.baselineHash(), Limits: admission.Limits{Global: r, PerPeer: r, PerVolume: r}, Stream: stream})
}

func (w *World) budget() *admission.Budget {
	config := admission.DefaultConfig()
	pool := &config.Pools[admission.Recovery]
	pool.Global.Bytes, pool.Global.OwnerRAM, pool.PerPeer.Bytes, pool.PerPeer.OwnerRAM = 128<<20, 128<<20, 128<<20, 128<<20
	pool.PerVolume.Bytes, pool.PerVolume.OwnerRAM = 64<<20, 64<<20
	b, err := admission.New(config)
	if err != nil {
		w.fatal("budget: %v", err)
	}
	return b
}

func (w *World) baselineHash() record.Hash { return sha256.Sum256([]byte("simtest baseline")) }

// openSource creates the stream directory on a machine's simulated disk and
// opens (or reopens and verifies) its OriginSource.
func (w *World) openSource(n Node, stream record.OriginStream) *segment.OriginSource {
	disk, err := w.machines[n].runtime.Disk("origin")
	if err != nil {
		w.fatal("disk %s: %v", n, err)
	}
	dir := "."
	for _, part := range strings.Split(segment.OriginDirectory(stream), "/") {
		next := path.Join(dir, part)
		if err := disk.Mkdir(w.Ctx, next, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
			w.fatal("mkdir %s: %v", n, err)
		}
		if err := disk.SyncDir(w.Ctx, dir); err != nil {
			w.fatal("syncdir %s: %v", n, err)
		}
		dir = next
	}
	src, err := segment.OpenOriginSource(w.Ctx, disk, stream, segment.Limits{})
	if err != nil {
		w.fatal("origin source %s: %v", n, err)
	}
	return src
}

// pump lets A dispatch until it is idle or holds an outstanding slot.
func (s *Sequencer) pump() {
	for range 64 {
		e, err := s.Machine.Step(s.w.Ctx)
		if err != nil {
			s.Errors = append(s.Errors, err)
			return
		}
		s.Events = append(s.Events, e)
		if e.Kind == sequencer.Idle || e.Kind == sequencer.Waiting {
			return
		}
	}
}

// submit is REQUEST O -> A as A receives it.
func (s *Sequencer) submit(c *claim) error {
	if _, ok := s.claims[c.id]; !ok {
		s.claims[c.id] = c
	}
	return s.Machine.Submit(sequencer.Request{Wire: c.wire, Launch: s.w.Launch(c.origin), Command: c.command, Cred: c.cred, Allocation: c.allocation})
}

// install records an acceptance M=A created in A's ledger and frames.
func (s *Sequencer) install(a memory.Acceptance) error {
	if s.Ledger.installed(a.Ref) {
		return nil
	}
	if err := s.Ledger.Install(s.w.Ctx, a.Ref, a.Frame); err != nil {
		return err
	}
	return s.Frames.Retain(a.Ref, a.Frame)
}

// data is an origin DATA frame at A. A fragment is prepared at once (its
// transfer may overlap O's sync); choices and results wait for DURABLE.
func (s *Sequencer) data(from Node, frame []byte) (err error) {
	ref, err := record.NormalReference(frame)
	if err != nil {
		return err
	}
	if err := s.Frames.Retain(ref, frame); err != nil {
		return err
	}
	if p, ok := s.early[ref]; ok {
		delete(s.early, ref)
		defer func() { err = errors.Join(err, s.durable(p.from, p.d)) }()
	}
	if ref.Kind != record.NormalFragmentKind {
		return nil
	}
	a, err := s.Memory.Prepare(memory.Prepare{Fragment: frame})
	if err != nil {
		return err
	}
	return s.accept(from, "PREPARED_ACCEPT", a)
}

// durable is O's DURABLE assertion at A for the frame it names.
func (s *Sequencer) durable(from Node, d record.Durable) error {
	raw, ok := s.Frames.Frame(d.Last)
	if !ok {
		// Control and live classes may reorder: park the assertion until
		// its exact frame arrives.
		s.early[d.Last] = parked{from, d}
		return nil
	}
	r, err := record.DecodeNormal(raw)
	if err != nil {
		return err
	}
	sources := []record.SourceCoverage{{Stream: d.Stream, Holder: s.w.Launch(from), Through: d.Through, Last: d.Last}}
	switch p := r.Payload.(type) {
	case record.OriginChoice:
		a, err := s.Memory.Choose(memory.Choice{Grant: p.Grant, Choice: raw, Durable: d})
		if err != nil {
			return err
		}
		if err := s.accept(from, "COMMIT_ACCEPT", a); err != nil {
			return err
		}
		return s.Machine.Choose(s.w.Ctx, sequencer.Choice{Grant: p.Grant, Choice: d.Last, Acceptance: a.Ref, Sources: sources})
	case record.NormalResult:
		selection, ok := s.Frames.Frame(p.Selected.Certificate)
		if !ok {
			return errors.New("result names a certificate A does not hold")
		}
		a, err := s.Memory.Result(memory.Result{Grant: p.Grant, Result: raw, Selection: selection, Durable: d})
		if err != nil {
			return err
		}
		if err := s.accept(from, "RESULT_ACCEPT", a); err != nil {
			return err
		}
		return s.Machine.Protect(s.w.Ctx, sequencer.Protected{Result: raw, ResultAccept: a.Ref, Sources: sources})
	case record.NormalBarrier:
		return s.barrier(raw, r.Operation, d)
	}
	return nil
}

// accept installs M's acceptance and sends ACCEPTED M -> O.
func (s *Sequencer) accept(to Node, label string, a memory.Acceptance) error {
	if err := s.install(a); err != nil {
		return err
	}
	frame := slices.Clone(a.Frame)
	s.w.Bus.send(NodeA, to, label, transport.Accepted, transport.Live, frame, func() error { return s.w.O[to].Origin.HandleAcceptance(s.w.Ctx, frame) })
	return nil
}

// ResendAcceptances repeats every ACCEPTED A sent for grant, as after a
// reconnect; the receipts are the original, never new ones.
func (s *Sequencer) ResendAcceptances(to Node, grant record.NormalRef) {
	for _, ref := range s.Ledger.refs {
		raw, _ := s.Frames.Frame(ref)
		r, err := record.DecodeNormal(raw)
		if a, ok := r.Payload.(record.MemoryAcceptance); err == nil && ok && a.Grant == grant {
			frame := slices.Clone(raw)
			s.w.Bus.send(NodeA, to, phaseLabel(a.Phase), transport.Accepted, transport.Live, frame, func() error { return s.w.O[to].Origin.HandleAcceptance(s.w.Ctx, frame) })
		}
	}
}

func phaseLabel(p uint8) string {
	return [...]string{"", "PREPARED_ACCEPT", "COMMIT_ACCEPT", "RESULT_ACCEPT"}[p]
}

// control encodes one control body from A's or an origin's lifetime.
func (w *World) control(from, to Node, payload any) record.NormalControl {
	return record.NormalControl{Header: record.ControlHeader{Authority: w.hash, Closure: w.Authority.Closure, Sender: w.Launch(from), Receiver: w.Launch(to), Session: w.Session(from, to)}, Payload: payload}
}

func (w *World) sendControl(from, to Node, label string, class transport.Class, payload any, deliver func(record.NormalControl) error) {
	c := w.control(from, to, payload)
	body, err := record.EncodeControl(c)
	if err != nil {
		w.fatal("encode %s: %v", label, err)
	}
	w.Bus.send(from, to, label, transport.NormalControl, class, body, func() error { return deliver(c) })
}

// seqNet is A's sequencer.Network onto the bus.
type seqNet struct{ s *Sequencer }

func (n seqNet) to(l record.Launch) (Node, error) {
	node, ok := n.s.w.node(l)
	if !ok {
		return 0, fmt.Errorf("simtest: no live lifetime %v", l)
	}
	return node, nil
}

func (n seqNet) Reply(_ context.Context, l record.Launch, r record.RequestReply) error {
	to, err := n.to(l)
	if err != nil {
		return err
	}
	n.s.w.sendControl(NodeA, to, "reply", transport.Live, r, func(record.NormalControl) error { n.s.w.History.replyFromA(to, r); return nil })
	return nil
}

func (n seqNet) Grant(_ context.Context, l record.Launch, frame []byte) error {
	to, err := n.to(l)
	if err != nil {
		return err
	}
	ref, _ := record.NormalReference(frame)
	r, _ := record.DecodeNormal(frame)
	n.s.grants[ref] = r.Operation
	if to == NodeA {
		n.s.OwnGrants = append(n.s.OwnGrants, slices.Clone(frame))
		return nil
	}
	f := slices.Clone(frame)
	n.s.w.Bus.send(NodeA, to, "grant", transport.Data, transport.Live, f, func() error { return n.s.w.O[to].grant(f) })
	return nil
}

func (n seqNet) Selected(_ context.Context, l record.Launch, frame []byte) error {
	to, err := n.to(l)
	if err != nil {
		return err
	}
	if to == NodeA {
		return n.s.ownerSelected(slices.Clone(frame))
	}
	f := slices.Clone(frame)
	n.s.w.Bus.send(NodeA, to, "selected", transport.Data, transport.Live, f, func() error { return n.s.w.O[to].Origin.HandleSelection(n.s.w.Ctx, f) })
	return nil
}

func (n seqNet) Published(_ context.Context, l record.Launch, p record.Published) error {
	n.s.publish(p)
	to, err := n.to(l)
	if err != nil {
		return err
	}
	if to == NodeA {
		return nil
	}
	n.s.w.sendControl(NodeA, to, "published", transport.Control, p, func(c record.NormalControl) error { return n.s.w.O[to].Origin.HandlePublished(n.s.w.Ctx, c) })
	return nil
}

// publish records the visible order once per slot.
func (s *Sequencer) publish(p record.Published) {
	for _, old := range s.Published {
		if old.Grant == p.Grant {
			return
		}
	}
	raw, _ := s.Frames.Frame(p.Selected.Certificate)
	r, _ := record.DecodeNormal(raw)
	sel, _ := r.Payload.(record.SlotSelection)
	s.Published = append(s.Published, PublishedSlot{Operation: s.grants[p.Grant], Grant: p.Grant, NoEffect: sel.Outcome == 2})
}

type allowChecks struct{}

func (allowChecks) Check(ctx context.Context, _ logicalview.Check) error { return ctx.Err() }

type fixedClock struct{}

func (fixedClock) Now() fsapi.Timestamp { return fsapi.Timestamp{Seconds: 1_700_000_000} }
