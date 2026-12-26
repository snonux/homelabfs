package fsservice

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"slices"

	"git.buetow.org/homelabfs/internal/apply"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
)

// New reconstructs the explicitly selected initialized volume before opening
// its serving gate. Errors preserve every resource. It never initializes a
// source, repairs a torn tail, imports production data or accepts CURRENT.
func New(ctx context.Context, c Config) (*Service, error) {
	if err := configure(&c); err != nil {
		return nil, err
	}
	ids := c.restartIDs
	if ids == nil {
		ids = make(map[fsapi.UUID]bool)
	}
	handleHigh := c.restartHandle
	c.restartIDs = nil
	c.restartHandle = 0
	s := &Service{config: c, accepted: make(map[*fsapi.Request]bool), queue: make(chan command, c.Limits.Queue), done: make(chan struct{}), ids: ids, nextHandle: handleHigh, allocations: make(map[fsapi.ObjectID]bool), reserved: make(map[fsapi.UUID]reservation), releases: make(map[fsapi.ObjectID][]record.FrameRef), orphans: make(map[fsapi.ObjectID]int64), lifetimes: make(map[fsapi.ObjectID]*lifetime), handles: make(map[fsapi.OpenHandle]handle), pending: make(map[fsapi.UUID]command), waits: make(map[fsapi.UUID]fsapi.LockOwner), owners: make(map[fsapi.LockOwner]bool), sessions: make(map[fsapi.UUID]bool)}
	s.setState(Recovering, "replaying-local-history")
	if err := s.checkRoots(ctx); err != nil {
		return nil, err
	}
	if err := s.scanReservations(ctx); err != nil {
		return nil, err
	}
	if err := s.startAnchor(ctx); err != nil {
		return nil, err
	}
	if err := s.discover(ctx); err != nil {
		return nil, err
	}
	if err := s.removeTorn(ctx); err != nil {
		return nil, err
	}
	if s.config.Storage.Trim {
		s.config.Storage.Trimmer = trimmer{s}
		s.config.Storage.Holders = append(slices.Clone(s.config.Storage.Holders), &s.prepared)
	}
	c = s.config
	restartApplied := c.restartApplied
	c.restartApplied = nil
	s.config.restartApplied = nil
	if err := s.check(ctx); err != nil {
		return nil, err
	}
	reader, err := s.reader(ctx)
	if err != nil {
		return nil, err
	}
	ac := c.Apply
	ac.Storage = c.Storage
	if ac.Storage.Logf == nil {
		ac.Storage.Logf = c.Logf
	}
	ac.Workspace = c.Workspace.ID
	ac.Authorizer = s.authorizer()
	if restartApplied == nil {
		s.applied, err = s.replayOrReuse(ctx, reader, ac)
	} else {
		s.applied, err = restartApplied.Reopen(ctx, c.Workspace.Data, c.Workspace.Journal, c.Workspace.Progress, reader, ac.Authorizer)
	}
	closeErr := reader.Close()
	if err != nil {
		return nil, err
	}
	if closeErr != nil {
		return nil, closeErr
	}
	// Task 7z4: commands plan against the store's running totals. Open
	// recounts the whole catalog, compares it with the running totals and
	// the secondary name order, and refuses to serve on any mismatch. The
	// budgets are then checked on the verified totals; no Export at start
	// (S4a A5).
	totals, err := verifyCatalogIndex(s.applied.Store, ctx)
	if err != nil {
		return nil, err
	}
	counted, err := storePlan(ctx, s.applied.Store, c.Clock.Now())
	if err != nil {
		return nil, err
	}
	if counted.totals != totals {
		return nil, fmt.Errorf("%w: running catalog totals differ from the verified recount", fsapi.IO)
	}
	if err = s.admitPlan(counted); err != nil {
		return nil, err
	}
	options := c.Segment
	options.GroupCommit = true
	options.Structural = func(uint64) record.Header {
		id, e := s.newUUID()
		if e != nil {
			return record.Header{}
		}
		s.journaledID(id)
		return s.header(id)
	}
	options.NewSegment = func() fsapi.UUID { id, _ := s.newUUID(); return id }
	options.Recovery = s.recovery()
	options.Logf = s.logf
	s.writer, err = segment.NewWriter(ctx, c.Source, c.Stream, options)
	if err != nil {
		return nil, err
	}
	if err = s.check(ctx); err != nil {
		return nil, s.closeWriter(err)
	}
	// The verified tail starts from a complete verification before the first
	// serve (task f55).
	s.tail.mu.Lock()
	s.tail.complete.Add(1)
	err = s.rebuildTail(ctx)
	s.tail.mu.Unlock()
	if err != nil {
		return nil, s.closeWriter(err)
	}
	// The journal is read and synced and the catalog open: no reservation
	// file of an earlier run is needed any more (task vb5). A file that
	// cannot be removed does not refuse the start.
	if err = s.releaseReservations(ctx); err != nil {
		return nil, s.closeWriter(err)
	}
	if err = s.startPace(ctx); err != nil {
		return nil, s.closeWriter(err)
	}
	// Leftover orphans are offered once before the first serve, when no
	// front-end reference can exist (task 265, S4 plan 5 and P8).
	if err = s.startSweep(ctx); err != nil {
		return nil, s.closeWriter(err)
	}
	if err = s.workspaceReady(ctx); err != nil {
		return nil, err
	}
	s.openTrim()
	s.trimLeftovers(ctx)
	s.logHistory(ctx)
	s.logDisk(ctx)
	// Not before: a store that is refused for reuse fails too, and another takes its place.
	s.applied.Store.OnStop(s.storeStopped)
	s.setState(Serving, "")
	go s.run()
	s.startPrefixCheck()
	s.startPass()
	return s, nil
}

// closeWriter ends a start that failed with err after it had its writer. An undo
// that still runs is part of the error: the caller must keep the volume's lock.
func (s *Service) closeWriter(err error) error {
	if closed := s.writer.Close(); errors.Is(closed, segment.ErrUndoRunning) {
		return errors.Join(err, closed)
	}
	return err
}

// Dispatch snapshots arguments before bounded admission. Cancellation affects
// admission/waiting only; an accepted command runs using service-owned context.
func (s *Service) Dispatch(ctx context.Context, r *fsapi.Request, c fsapi.Command) error {
	if c.DescriptionOnly && c.Operation != fsapi.Release {
		return fsapi.Invalid
	}
	if c.Unreferenced && (c.Operation != fsapi.Lookup || s.config.RequireControlledViews) {
		return fsapi.Invalid
	}
	if c.Unpinned && (!onlyReads(c) || s.config.RequireControlledViews) {
		return fsapi.Invalid
	}
	if err := c.ValidateCreation(); err != nil {
		return err
	}
	if err := r.Validate(); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if len(c.Name) > 255 || len(c.NewName) > 255 || len(c.After) > 255 {
		return fsapi.NameTooLong
	}
	if len(c.Data) > s.config.Limits.IOBytes || c.Size < 0 || c.Operation < fsapi.Lookup || c.Operation > fsapi.Reap {
		return fsapi.Invalid
	}
	c = c.Clone()
	var permit ControlledPermit
	if s.config.RequireControlledViews {
		s.mu.Lock()
		admission := s.viewAdmission
		s.mu.Unlock()
		if admission == nil {
			return fsapi.Unavailable
		}
		var err error
		permit, err = admission.AdmitNative(ctx, r.Credentials(), c)
		if err != nil {
			return err
		}
		if permit == nil {
			return fsapi.Permission
		}
	}
	admitted := false
	defer func() {
		if !admitted && permit != nil {
			permit.Close()
		}
	}()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.State() != Serving {
		return fsapi.Unavailable
	}
	select {
	case <-r.Completion().Done():
		return fsapi.Stale
	default:
	}
	if s.accepted[r] {
		return fsapi.Busy
	}
	select {
	case s.queue <- command{request: r, value: c, permit: permit}:
		admitted = true
		s.accepted[r] = true
		return nil
	default:
		return fsapi.NoSpace
	}
}

// State returns the current serving gate, including uncertain failures.
func (s *Service) State() State {
	if s.stopReason.Load() != nil {
		return Blocked
	}
	return State(s.state.Load())
}

// Close closes admission and drains every accepted command. It adds no client
// durability promise and retains conservative lookup/open pins across restart.
func (s *Service) Close() error {
	s.mu.Lock()
	if !s.closed {
		s.closed = true
		close(s.queue)
	}
	s.mu.Unlock()
	<-s.done
	s.stopPrefixCheck()
	s.stopPass()
	s.closeTrim()
	s.sourceCut.Lock()
	defer s.sourceCut.Unlock()
	end := s.cleanEnd()
	err := s.writer.Close()
	if err != nil {
		end = 0
	}
	// Release the store's index file (g55); the store serves nothing after.
	// The final commit names the journal's end: when its record reaches it
	// (the suffix is empty), the S6b guard goes (U4).
	if s.applied.Store != nil {
		err = errors.Join(err, s.applied.Store.CloseClean(end))
		s.stoppedCleanly = end != 0 && err == nil
		// A late reader of the closed store tells nothing more, so this wait is the last.
		s.applied.Store.OnStop(func(error) {})
		s.telling.Wait()
	}
	return err
}

// StoppedCleanly reports, after Close has returned, that nothing ever blocked the service, that
// the journal ends where the service knows it ends, and that the store committed all of it.
func (s *Service) StoppedCleanly() bool {
	s.sourceCut.Lock()
	defer s.sourceCut.Unlock()
	return s.stoppedCleanly
}

// cleanEnd is the journal end a clean stop may name to drop the S6b guard,
// or 0, which keeps it (task 0c5). A blocked service may have left a frame
// in the file that it answered as failed: without the guard the next start
// would take that suffix for an older binary's and refuse it for ever (U1);
// with it the start redoes the suffix as after a crash. So the end is named
// only when nothing blocked the service and the writer vouches that the file
// ends at the last selected frame. Close calls it after the worker and the
// background checks have stopped, and before it closes the writer.
func (s *Service) cleanEnd() uint64 {
	e := s.selection.Effects
	if s.endedBlocked || s.stopReason.Load() != nil || len(e) == 0 {
		return 0
	}
	selected := e[len(e)-1].Position.Sequence
	if last, ok := s.writer.End(); !ok || last != selected {
		return 0
	}
	return selected
}

func (s *Service) run() {
	defer close(s.done)
	ctx := context.Background()
	for cmd := range s.commands() {
		if cmd.controlled != nil {
			s.tail.busy.Add(1)
			cmd.controlled(ctx)
			s.publishUsed()
			s.publishHistory()
			s.tail.busy.Add(-1)
			s.retryLocks(ctx)
			continue
		}
		if s.State() != Serving {
			s.finish(cmd, fsapi.Result{Code: fsapi.Unavailable})
			s.retryLocks(ctx)
			continue
		}
		if cmd.value.Operation == fsapi.WaitLock {
			id := cmd.value.Lock.WaitID
			_, used := s.waits[id]
			if !id.Valid() || used {
				s.finish(cmd, fsapi.Result{Code: fsapi.Invalid})
				continue
			}
			if len(s.waits) >= s.config.Limits.Locks {
				s.finish(cmd, fsapi.Result{Code: fsapi.NoSpace})
				continue
			}
			s.waits[id] = cmd.value.Lock.Owner
		}
		s.tail.busy.Add(1)
		result := s.evaluate(ctx, cmd)
		s.publishDisk(ctx)
		s.publishUsed()
		s.publishHistory()
		s.tail.busy.Add(-1)
		if cmd.value.Operation == fsapi.WaitLock && result.Code == fsapi.WouldBlock {
			s.pending[cmd.value.Lock.WaitID] = cmd
		} else {
			s.finish(cmd, result)
		}
		s.retryLocks(ctx)
	}
	for id, cmd := range s.pending {
		s.finish(cmd, fsapi.Result{Code: fsapi.Unavailable})
		delete(s.pending, id)
	}
	s.locks = nil
	s.endedBlocked = s.State() != Serving // before the close itself blocks
	s.setState(Blocked, "service-closed")
}
func (s *Service) evaluate(ctx context.Context, cmd command) fsapi.Result {
	if s.State() != Serving {
		return fsapi.Result{Code: fsapi.Unavailable}
	}
	if s.config.RequireControlledViews {
		if cmd.permit == nil {
			return fsapi.Result{Code: fsapi.Unavailable}
		}
		cut := &ControlledCut{service: s, active: true}
		err := cmd.permit.Check(ctx, cut)
		cut.active = false
		if err != nil {
			return fsapi.Result{Code: errno(err)}
		}
	}
	previous := s.activePermit
	s.activePermit = cmd.permit
	defer func() { s.activePermit = previous }()
	result, err := s.execute(ctx, cmd.request.Credentials(), cmd.value)
	if err != nil {
		return fsapi.Result{Code: errno(err), NotOwner: errors.Is(err, errNotOwner)}
	}
	result.Generation = s.config.Workspace.ID
	if err = s.check(ctx); err != nil {
		s.setState(Blocked, "authority-check-failed")
		return fsapi.Result{Code: errno(err)}
	}
	return result
}
func (s *Service) finish(cmd command, result fsapi.Result) {
	if cmd.permit != nil {
		cmd.permit.Close()
	}
	// Publish and leave s.accepted under one s.mu hold (j55): a caller that sees
	// the reply must find the service done with the request. Complete only closes
	// a channel; deleting first would let Dispatch admit the request twice.
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := cmd.request.Completion().Complete(result); err != nil {
		s.setState(Blocked, "completion-failed")
		_ = cmd.request.Completion().Complete(fsapi.Result{Code: fsapi.IO})
	}
	delete(s.accepted, cmd.request)
}
func (s *Service) check(ctx context.Context) error {
	if s.stopReason.Load() != nil {
		return fsapi.Unavailable
	}
	if s.config.Validation != nil {
		return nil
	}
	s.publishStatus("authority-check")
	err := s.config.Protocol.Check(ctx, s.selection.Through.Position)
	if err == nil {
		s.publishStatus("")
	}
	return err
}
func (s *Service) reader(ctx context.Context) (*segment.Reader, error) {
	p := fsapi.Position{Volume: s.config.Stream.Volume, Generation: s.config.Stream.Generation, Configuration: s.config.Stream.Configuration, Epoch: s.config.Stream.Epoch, Sequence: 1 + s.anchor.Frame.Position.Sequence}
	return segment.OpenReader(ctx, s.config.Source, s.config.Stream, s.recovery(), p)
}
func (s *Service) discover(ctx context.Context) error {
	r, err := s.reader(ctx)
	if err != nil {
		return s.tornHelp(err)
	}
	defer func() { _ = r.Close() }()
	selected := apply.Selection{Proof: []byte("disposable-local-validation-v1"), Anchor: s.anchor}
	type release struct {
		object fsapi.ObjectID
		ref    record.FrameRef
	}
	var releases []release
	frames := 0
	var total int64
	for {
		e, err := r.Next(ctx)
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		frames++
		total += int64(len(e.Bytes))
		s.prepared.see(e)
		s.disk.see(e.Record.Payload)
		if frames > s.config.Apply.MaxFrames || total > s.config.Apply.MaxBytes {
			return fsapi.NoSpace
		}
		s.ids[e.Record.Header.Operation] = true
		if r, ok := s.reserved[e.Record.Header.Operation]; ok {
			r.journaled = true
			s.reserved[e.Record.Header.Operation] = r
		}
		selected.Through = e.Reference
		switch p := e.Record.Payload.(type) {
		case record.VolumeInit:
			s.allocations[p.Root] = true
			selected.Effects = append(selected.Effects, e.Reference)
		case record.Mutation:
			for _, o := range p.Redo.Objects {
				if o.ExpectedRevision == 0 {
					s.allocations[o.Object] = true
				}
			}
		case record.Prepared:
			for _, o := range p.Operation.Redo.Objects {
				if o.ExpectedRevision == 0 {
					s.allocations[o.Object] = true
				}
			}
		case record.HandleRelease:
			releases = append(releases, release{p.Object, e.Reference})
			selected.Effects = append(selected.Effects, e.Reference)
		case record.Commit, record.HandlePin, record.Reclaim:
			selected.Effects = append(selected.Effects, e.Reference)
		}
	}
	if len(selected.Effects) == 0 {
		return fsapi.Invalid
	}
	s.observedSource = selected.Through.Position
	if s.config.Validation != nil {
		s.selection = selected
	} else {
		s.selection = cloneSelection(s.config.Selection)
	}
	effects := make(map[record.FrameRef]bool, len(s.selection.Effects))
	for _, ref := range s.selection.Effects {
		effects[ref] = true
	}
	for _, r := range releases {
		if effects[r.ref] {
			s.releases[r.object] = append(s.releases[r.object], r.ref)
		}
	}
	return nil
}
func (s *Service) protect(ctx context.Context, id fsapi.UUID, payloads ...any) error {
	var later []any
	for _, p := range payloads {
		if pin, ok := p.(record.HandlePin); ok {
			later = append(later, s.releaseOf(pin.Pin, pin.Object))
		}
	}
	return s.protectTier(ctx, payloadTier(payloads), id, later, payloads...)
}

// protectTier is protect with the journal reserve tier the caller chose
// (journal_budget.go): a client mutation's plan decides it. later are the
// frames the service will owe for these, charged now and appended later.
func (s *Service) protectTier(ctx context.Context, tier journalTier, id fsapi.UUID, later []any, payloads ...any) error {
	if err := s.checkProtect(ctx, false, id, payloads); err != nil {
		return err
	}
	return s.journalProtected(ctx, tier, id, later, payloads)
}

// unused forgets operation and pin IDs of a refused effect: while the
// service still serves, a refusal came before the first append, so nothing
// names them. Kept, the refusals of a full volume would use up the ID
// allowance (newUUID) and with it every later remove (task 2c5). The one
// exception is an operation whose reservation file could not be removed
// (task vb5): the file still names it. The check of the state is extra
// caution, which no test holds: a blocked service journals nothing more, so
// its IDs no longer matter.
func (s *Service) unused(ids ...fsapi.UUID) {
	if s.State() != Serving {
		return
	}
	s.forgetIDs(ids)
}

// protectRecovered protects one effect of a plan that was admitted before a
// crash and is being completed by recovery. It is protect, except that the
// source preflight is made against the plain SourceBytes limit (task sv4):
// the release reserve is a rule for new admissions. Applied here it could
// refuse, on a catalog whose reserve is short, the pin of a create whose
// mutation is already journaled, and that claim could never be completed.
func (s *Service) protectRecovered(ctx context.Context, id fsapi.UUID, payload any) error {
	payloads := []any{payload}
	if err := s.checkProtect(ctx, true, id, payloads); err != nil {
		return err
	}
	return s.journalProtected(ctx, serviceTier, id, nil, payloads)
}

// checkProtect is the controlled profile's source preflight of the effects
// about to be journaled, by the active permit. recovered: see
// protectRecovered.
func (s *Service) checkProtect(ctx context.Context, recovered bool, id fsapi.UUID, payloads []any) error {
	if !s.config.RequireControlledViews {
		return nil
	}
	if s.activePermit == nil {
		return fsapi.Permission
	}
	cut := &ControlledCut{service: s, active: true, admitted: true, permit: s.activePermit, recovered: recovered}
	defer func() { cut.active = false }()
	effects := make([]ControlledEffect, 0, len(payloads))
	for _, payload := range payloads {
		effects = append(effects, ControlledEffect{id, payload})
	}
	return s.activePermit.CheckSource(ctx, cut, effects)
}

// journalProtected appends the checked effects, has them protected and
// applies them; any failure after the first append blocks the service.
func (s *Service) journalProtected(ctx context.Context, tier journalTier, id fsapi.UUID, later, payloads []any) error {
	step, err := s.historyDue(ctx)
	if err != nil {
		return err
	}
	s.sourceCut.Lock()
	defer s.sourceCut.Unlock()
	// A trim since the last command moved the journal's start (S6).
	if err := s.syncWindow(); err != nil {
		return err
	}
	// The journal reserves refuse before the first append, so a refused
	// command leaves nothing behind and the service keeps serving.
	if step, err = s.admitPaced(ctx, step, tier, id, payloads, later); err != nil {
		return err
	}
	before := s.writer.Usage()
	if step {
		if err = s.takeStep(ctx); err != nil {
			return s.block(err)
		}
	}
	proposal, err := s.appendBatch(ctx, id, payloads)
	if err != nil {
		return s.block(err)
	}
	s.grew(before, len(payloads))
	if err = s.protectBatch(ctx, &proposal); err != nil {
		return s.block(err)
	}
	// Read back and verify only the frames just appended (task f55,
	// commit_tail.go); the complete verification runs on its triggers.
	s.publishStatus("local-apply")
	if err := s.advanceSource(ctx, proposal.Selection); err != nil {
		return s.block(err)
	}
	if err := s.tail.hit("advanced"); err != nil {
		return s.block(err)
	}
	s.selection = cloneSelection(proposal.Selection)
	for _, e := range proposal.Frames {
		if r, ok := e.Record.Payload.(record.HandleRelease); ok {
			s.releases[r.Object] = append(s.releases[r.Object], e.Reference)
		}
	}
	s.publishStatus("")
	return nil
}

// appendBatch appends the frames of one batch, each MUTATION with its
// COMMIT, and returns the proposal that selects them.
func (s *Service) appendBatch(ctx context.Context, id fsapi.UUID, payloads []any) (Proposal, error) {
	proposal := Proposal{Previous: s.selection.Through, Selection: cloneSelection(s.selection)}
	for _, p := range payloads {
		if m, ok := p.(record.Mutation); ok {
			e, err := s.append(ctx, id, m)
			if err != nil {
				return proposal, err
			}
			proposal.Frames = append(proposal.Frames, e)
			p = record.Commit{Mutation: e.Reference, Authority: s.config.Authority, Dependencies: []fsapi.Position{s.selection.Through.Position}}
		}
		e, err := s.append(ctx, id, p)
		if err != nil {
			return proposal, err
		}
		proposal.Frames = append(proposal.Frames, e)
		proposal.Through = e.Reference
		proposal.Selection.Through = e.Reference
		proposal.Selection.Effects = append(proposal.Selection.Effects, e.Reference)
	}
	return proposal, nil
}

// protectBatch syncs the appended frames locally while the partner protects
// them, and puts the proof into the proposal's selection. Every error
// follows an append, so the caller blocks the service on it.
func (s *Service) protectBatch(ctx context.Context, proposal *Proposal) error {
	type answer struct {
		proof []byte
		err   error
	}
	ch := make(chan answer, 1)
	if s.config.Validation == nil {
		go func() { p, e := s.config.Protocol.Protect(ctx, cloneProposal(*proposal)); ch <- answer{p, e} }()
	} else {
		ch <- answer{proof: []byte("disposable-local-validation-v1")}
	}
	if err := s.tail.hit("appended"); err != nil {
		return err
	}
	s.publishStatus("local-journal-flush")
	localErr := s.writer.Flush(ctx)
	if s.config.Validation == nil {
		s.publishStatus("partner-protection")
	}
	remote := <-ch
	if localErr != nil {
		return localErr
	}
	if remote.err != nil {
		return remote.err
	}
	if len(remote.proof) == 0 || len(remote.proof) > 1<<20 {
		return fsapi.Invalid
	}
	proposal.Selection.Proof = slices.Clone(remote.proof)
	if err := s.check(ctx); err != nil {
		return err
	}
	return s.tail.hit("synced")
}
func (s *Service) append(ctx context.Context, id fsapi.UUID, p any) (segment.Entry, error) {
	r := record.Record{Header: s.header(id), Payload: p}
	receipt, err := s.writer.Append(ctx, r)
	if err != nil {
		return segment.Entry{}, err
	}
	s.journaledID(id)
	s.disk.see(p)
	s.observedSource = receipt.Reference.Position
	r.Header.Sequence = receipt.Reference.Position.Sequence
	raw, err := record.Encode(r)
	if err != nil {
		return segment.Entry{}, err
	}
	// Decode snapshots every pointer/slice from planning before handing bytes to
	// an external protocol implementation.
	owned, err := record.Decode(raw)
	if err != nil {
		return segment.Entry{}, err
	}
	return segment.Entry{Bytes: raw, Record: owned, Reference: receipt.Reference}, nil
}
func (s *Service) header(id fsapi.UUID) record.Header {
	return record.Header{Volume: s.config.Stream.Volume, Generation: s.config.Stream.Generation, Configuration: s.config.Stream.Configuration, Epoch: s.config.Stream.Epoch, Operation: id, Incarnation: s.config.Authority.OwnerIncarnation, Observed: s.config.Clock.Now()}
}

// storeStopped blocks the service with the store, from whatever goroutine, and before the store
// refuses its first call: nothing can be served until a new service rebuilds the store. The
// store's mutex is held, so the log line gets a goroutine of its own: a log whose reader hangs
// must not stop everybody who asks the store. Close waits for the line.
func (s *Service) storeStopped(err error) {
	s.blockCause.CompareAndSwap(0, uint32(errno(err)))
	s.stopFor("store-stopped")
	s.telling.Go(func() { s.logf("the store stopped serving: %v", err) })
}

func (s *Service) block(err error) error {
	s.blockCause.CompareAndSwap(0, uint32(errno(err)))
	s.setState(Blocked, "operation-failed-preserve-state")
	// After any append, sync, read-back or apply failure nothing may continue
	// from the verified tail: the next serve verifies completely (task f55).
	s.tail.mu.Lock()
	if s.tail.cursor != nil {
		s.tail.cursor.Invalidate()
	}
	s.tail.mu.Unlock()
	return err
}
func cloneSelection(v apply.Selection) apply.Selection {
	v.Effects = slices.Clone(v.Effects)
	v.Proof = slices.Clone(v.Proof)
	return v
}
func errno(err error) fsapi.Errno {
	var code fsapi.Errno
	if errors.As(err, &code) && code != fsapi.OK {
		return code
	}
	if errors.Is(err, fs.ErrNotExist) {
		return fsapi.NotFound
	}
	if errors.Is(err, segment.ErrLimit) {
		return fsapi.NoSpace
	}
	return fsapi.IO
}
func configure(c *Config) error {
	if c.Validation != nil {
		if !c.Validation.Disposable || c.Validation.Name == "" || c.Protocol != nil {
			return fsapi.Invalid
		}
		v := *c.Validation
		c.Validation = &v
	} else if c.Protocol == nil || c.Permissions == nil {
		return fmt.Errorf("%w: explicit authority/commit and permission policies required", fsapi.Unavailable)
	}
	// The local policy grants only inside its own disposable profile.
	if local, ok := c.Reclamation.(*LocalReclamation); ok && (local == nil || c.Validation == nil || *c.Validation != local.profile) {
		return fsapi.Permission
	}
	if !c.PrefixCheck.normalize() {
		return fsapi.Invalid
	}
	c.Authority.Members = slices.Clone(c.Authority.Members)
	a := c.Authority
	if !a.Owner.Valid() || !a.Partner.Valid() || a.Owner == a.Partner || !a.OwnerIncarnation.Valid() || !a.PartnerIncarnation.Valid() || a.CoordinatorTerm == 0 || len(a.Members) < 3 || len(a.Members) > 4096 || !slices.Contains(a.Members, a.Owner) || !slices.Contains(a.Members, a.Partner) {
		return fsapi.Invalid
	}
	for i, m := range a.Members {
		if !m.Valid() || i > 0 && bytes.Compare(a.Members[i-1][:], m[:]) >= 0 {
			return fsapi.Invalid
		}
	}

	if c.Stream.Kind != 1 || c.Stream.Volume != c.Storage.Volume || c.Stream.Generation != c.Authority.Generation || c.Stream.Configuration != c.Authority.Configuration || c.Stream.Epoch != c.Authority.Epoch || c.Authority.Volume != c.Storage.Volume || c.Storage.Root.Home != c.Storage.Volume || !c.Workspace.ID.Valid() || c.Storage.Closure != nil {
		return fsapi.Invalid
	}
	if c.Storage.Trim && !c.Storage.Reuse {
		return fmt.Errorf("%w: Storage.Trim requires Storage.Reuse (S6, K2)", fsapi.Invalid)
	}
	// A partner that catches up needs frames a trim drops, and an operation ID
	// may come back once its frame is gone: nobody has argued either (task rc5).
	if c.Storage.Trim && (c.Protocol != nil || c.Validation == nil) {
		return fmt.Errorf("%w: Storage.Trim and replication exclude each other: only the local validation profile without a Protocol trims its journal", fsapi.Invalid)
	}
	if err := c.checkDiskReserve(); err != nil {
		return err
	}
	if c.Clock == nil {
		c.Clock = fsapi.WallClock{}
	}
	if c.Random == nil {
		c.Random = rand.Reader
	}
	l := &c.Limits
	if l.Queue == 0 {
		l.Queue = 64
	}
	if l.IOBytes == 0 {
		l.IOBytes = 1 << 20
	}
	if l.Handles == 0 {
		l.Handles = 1024
	}
	if l.Locks == 0 {
		l.Locks = 4096
	}
	if l.Locks < 1 || l.Locks > 1<<20 {
		return fsapi.Invalid
	}
	if l.Lookups == 0 {
		l.Lookups = 4096
	}
	if l.Reservations == 0 {
		l.Reservations = 4096
	}
	if l.LogicalBytes == 0 {
		l.LogicalBytes = 64 << 20
	}
	if l.Queue < 1 || l.Queue > 4096 || l.IOBytes < 1 || l.IOBytes > 1<<20 || l.Handles < 1 || l.Lookups < 1 || l.Reservations < 1 || l.Reservations > 1<<20 || l.Handles > 1<<20 || l.Lookups > 1<<20 || l.LogicalBytes < 1 {
		return fsapi.Invalid
	}
	if c.Apply.MaxFrames == 0 {
		c.Apply.MaxFrames = 4096
	}
	if c.Apply.MaxBytes == 0 {
		c.Apply.MaxBytes = 64 << 20
	}
	if c.Apply.MaxFrames < 1 || c.Apply.MaxFrames > 1<<20 || c.Apply.MaxBytes < 1 || c.Apply.MaxBytes > 1<<30 || c.Segment.Recovery.PreviousSeal != nil || c.Segment.Recovery.Repair != nil {
		return fsapi.Invalid
	}
	if c.Segment.MaximumBytes == 0 {
		c.Segment.MaximumBytes = 16 << 20
		if c.Storage.Trim {
			// S6, B6 (D7): segments of half the checkpoint interval, so
			// a trim frees space within about one interval.
			c.Segment.MaximumBytes = trimSegmentBytes
		}
	}
	if c.Storage.Trim && c.Segment.Recovery.Limits.Bytes == 0 {
		c.Segment.Recovery.Limits.Bytes = trimWindowBytes
	}
	c.Selection = cloneSelection(c.Selection)
	return nil
}

type validationAuthorizer struct{}

func (validationAuthorizer) Authorize(_ context.Context, a apply.Authorization) error {
	if string(a.Selection.Proof) != "disposable-local-validation-v1" {
		return fsapi.Permission
	}
	return nil
}
func (s *Service) authorizer() apply.Authorizer {
	if s.config.Validation != nil {
		return validationAuthorizer{}
	}
	return s.config.Protocol
}

func cloneProposal(p Proposal) Proposal {
	p.Selection = cloneSelection(p.Selection)
	p.Frames = slices.Clone(p.Frames)
	for i := range p.Frames {
		p.Frames[i].Bytes = slices.Clone(p.Frames[i].Bytes)
		r, err := record.Decode(p.Frames[i].Bytes)
		if err == nil {
			p.Frames[i].Record = r
		}
	}
	return p
}
