package txconformance

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"slices"
	"sync"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// Bug plants one deliberate defect in the Fake so tests can prove the suite
// refutes it. Zero is the conforming fake.
type Bug uint8

const (
	// BugNonAtomic removes the source when the decision is taken and installs
	// the destination separately; the destination install is volatile.
	BugNonAtomic Bug = 1 << iota
	// BugReexecuteDuplicates executes a same-bytes retry afresh instead of
	// returning the recorded outcome.
	BugReexecuteDuplicates
	// BugNoAliasInvalidation leaves other mounts' caches and mappings stale.
	BugNoAliasInvalidation
	// BugSkipPermissions admits requests without Unix or view checks.
	BugSkipPermissions
	// BugPrematureReclaim frees an object at link count zero despite handles.
	BugPrematureReclaim
	// BugWrongRejectionCode reports DIRECTORY_NOT_EMPTY as DESTINATION_EXISTS.
	BugWrongRejectionCode
)

func (b Bug) String() string { return fmt.Sprintf("bug(%#x)", uint8(b)) }

// Fixed history identities of the fake. The anchor volume coordinates every
// transaction: it is a participant of each one by definition.
var (
	fakeGeneration    = id(0xf1)
	fakeConfiguration = id(0xf2)
	fakeClosure       = id(0xf3)
)

// Fake is an in-process TransactionService with a logical object layer:
// directories are objects whose entries name object IDs, every object has an
// immutable home, and every volume is one mount with its own cache. Protected
// state survives Restart; held work and the crash flag do not. It is a test
// target only, not an implementation of Transactions.md.
type Fake struct {
	mu   sync.Mutex
	bugs Bug

	// Protected history.
	objects  map[fsapi.ObjectID]*fakeObject
	roots    map[fsapi.UUID]fsapi.ObjectID
	views    map[fsapi.UUID]fakeView
	sessions map[fsapi.SessionID]*fakeSession
	claims   map[fsapi.TransactionID]*fakeClaim
	seq      map[fsapi.UUID]uint64
	visible  uint64
	alloc    uint64

	// Kernel-side state: survives a service restart.
	handles    map[Handle]*fakeHandle
	nextHandle Handle
	caches     map[fsapi.UUID]map[fsapi.ObjectID][]byte
	locks      map[fsapi.ObjectID]uint64

	// Volatile service state.
	down, hold, crashNext bool
	held                  []*fakeClaim
}

type fakeObject struct {
	id       fsapi.ObjectID
	kind     fsapi.Kind
	uid, gid uint32
	mode     uint16
	nlink    uint64
	revision uint64
	data     []byte
	symlink  string
	entries  map[string]fsapi.ObjectID
}

type fakeView struct {
	volume   fsapi.UUID
	readOnly bool
}

type fakeSession struct {
	floor  uint64
	closed bool
}

type fakeClaim struct {
	original fsapi.OriginalRequest
	plan     fakePlan
	terminal *fsapi.TransactionOutcome
	decided  bool
	waiters  []*fsapi.Completion[fsapi.TransactionOutcome]
}

type fakeHandle struct {
	object fsapi.ObjectID
	mount  fsapi.UUID
	mapped bool
}

// FakeFactory returns a Factory of fakes carrying the planted bugs.
func FakeFactory(bugs Bug) Factory {
	return func(fx Fixture) (Target, error) { return NewFake(fx, bugs) }
}

// TransactionsOnlyFactory wraps a factory so its targets expose neither alias
// operations nor fault injection, to check the suite's capability skips.
func TransactionsOnlyFactory(inner Factory) Factory {
	return func(fx Fixture) (Target, error) {
		target, err := inner(fx)
		return transactionsOnly{target}, err
	}
}

type transactionsOnly struct{ inner Target }

func (t transactionsOnly) Aliases() AliasOps        { return nil }
func (t transactionsOnly) Snapshot() (State, error) { return t.inner.Snapshot() }
func (t transactionsOnly) RegisterSession(r fsapi.SessionRequest) *fsapi.Completion[fsapi.SessionOutcome] {
	return t.inner.RegisterSession(r)
}
func (t transactionsOnly) Execute(r fsapi.ExecuteRequest) *fsapi.Completion[fsapi.TransactionOutcome] {
	return t.inner.Execute(r)
}
func (t transactionsOnly) GetStatus(r fsapi.IdentityRequest) *fsapi.Completion[fsapi.TransactionOutcome] {
	return t.inner.GetStatus(r)
}
func (t transactionsOnly) Cancel(r fsapi.IdentityRequest) *fsapi.Completion[fsapi.TransactionOutcome] {
	return t.inner.Cancel(r)
}
func (t transactionsOnly) RetireSession(r fsapi.RetirementRequest) *fsapi.Completion[fsapi.SessionOutcome] {
	return t.inner.RetireSession(r)
}

// NewFake seeds a fake from fx.
func NewFake(fx Fixture, bugs Bug) (*Fake, error) {
	f := &Fake{
		bugs: bugs, objects: map[fsapi.ObjectID]*fakeObject{}, roots: map[fsapi.UUID]fsapi.ObjectID{},
		views: map[fsapi.UUID]fakeView{}, sessions: map[fsapi.SessionID]*fakeSession{},
		claims: map[fsapi.TransactionID]*fakeClaim{}, seq: map[fsapi.UUID]uint64{}, visible: 1,
		handles: map[Handle]*fakeHandle{}, caches: map[fsapi.UUID]map[fsapi.ObjectID][]byte{}, locks: map[fsapi.ObjectID]uint64{},
	}
	for _, volume := range fx.Volumes {
		root := f.newObject(volume.Volume, Node{Kind: fsapi.Directory, UID: RootUID, GID: RootGID, Mode: 0o755})
		f.roots[volume.Volume] = root.id
		f.views[volume.RWView] = fakeView{volume: volume.Volume}
		f.views[volume.ROView] = fakeView{volume: volume.Volume, readOnly: true}
		f.caches[volume.Volume] = map[fsapi.ObjectID][]byte{}
		for _, node := range volume.Nodes {
			if err := f.seed(volume.Volume, node); err != nil {
				return nil, err
			}
		}
	}
	return f, nil
}

func (f *Fake) seed(volume fsapi.UUID, node Node) error {
	parent, name, code := f.parentOf(volume, splitPath(node.Path), nil)
	if code != fsapi.NoFailure {
		return fmt.Errorf("seed %s: parent code %d", node.Path, code)
	}
	parent.entries[name] = f.newObject(volume, node).id
	return nil
}

func (f *Fake) newObject(home fsapi.UUID, node Node) *fakeObject {
	f.alloc++
	var allocation fsapi.UUID
	allocation[0], allocation[8], allocation[15] = 0xa1, byte(f.alloc>>8), byte(f.alloc)
	o := &fakeObject{
		id: fsapi.ObjectID{Home: home, Allocation: allocation}, kind: node.Kind, uid: node.UID, gid: node.GID,
		mode: node.Mode, nlink: 1, revision: 1, data: []byte(node.Data), symlink: node.Target,
	}
	if node.Kind == fsapi.Directory {
		o.entries = map[string]fsapi.ObjectID{}
	}
	f.objects[o.id] = o
	return o
}

// Aliases exposes the ordinary per-mount operations.
func (f *Fake) Aliases() AliasOps { return fakeAliases{f} }

// Snapshot walks every volume root into flat paths.
func (f *Fake) Snapshot() (State, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.down {
		return State{}, fsapi.Unavailable
	}
	s := State{Entries: map[VolumePath]fsapi.ObjectID{}, Objects: map[fsapi.ObjectID]ObjectState{}, Generation: f.visible}
	for volume, root := range f.roots {
		f.walk(volume, "", f.objects[root], s)
	}
	for _, h := range f.handles {
		if o, ok := f.objects[h.object]; ok {
			s.Objects[o.id] = o.state()
		}
	}
	return s, nil
}

func (f *Fake) walk(volume fsapi.UUID, prefix string, dir *fakeObject, s State) {
	for name, child := range dir.entries {
		path := name
		if prefix != "" {
			path = prefix + "/" + name
		}
		o := f.objects[child]
		s.Entries[VolumePath{volume, path}] = child
		s.Objects[child] = o.state()
		if o.kind == fsapi.Directory {
			f.walk(volume, path, o, s)
		}
	}
}

func (o *fakeObject) state() ObjectState {
	s := ObjectState{Kind: o.kind, UID: o.uid, GID: o.gid, Mode: o.mode, Nlink: o.nlink, Symlink: o.symlink}
	if o.kind == fsapi.Regular {
		s.Hash = sha256.Sum256(o.data)
	}
	return s
}

func complete[T fsapi.Reply[T]](out T) *fsapi.Completion[T] {
	c := fsapi.NewCompletion[T]()
	finish(c, out)
	return c
}

// finish publishes a fake reply; an invalid reply is a bug in the fake itself.
func finish[T fsapi.Reply[T]](c *fsapi.Completion[T], out T) {
	if err := c.Complete(out); err != nil {
		panic(fmt.Sprintf("txconformance fake produced an invalid reply: %v", err))
	}
}

// RegisterSession creates or returns the anchored session.
func (f *Fake) RegisterSession(r fsapi.SessionRequest) *fsapi.Completion[fsapi.SessionOutcome] {
	f.mu.Lock()
	defer f.mu.Unlock()
	s, ok := f.sessions[r.Session()]
	if !ok {
		s = &fakeSession{}
		f.sessions[r.Session()] = s
	}
	return complete(f.sessionOutcome(r.Session(), s))
}

func (f *Fake) sessionOutcome(id fsapi.SessionID, s *fakeSession) fsapi.SessionOutcome {
	state := fsapi.SessionReady
	if s.closed {
		state = fsapi.SessionClosed
	}
	return fsapi.SessionOutcome{Session: id, State: state, RetiredThrough: s.floor}
}

// RetireSession advances the durable floor; unresolved claims block it.
func (f *Fake) RetireSession(r fsapi.RetirementRequest) *fsapi.Completion[fsapi.SessionOutcome] {
	f.mu.Lock()
	defer f.mu.Unlock()
	s, ok := f.sessions[r.Session()]
	if !ok || f.down {
		return complete(fsapi.SessionOutcome{Session: r.Session(), State: fsapi.SessionRejected, Code: fsapi.AuthorityUnavailable})
	}
	for id, claim := range f.claims {
		if id.Session == r.Session() && id.Number <= r.Through() && claim.terminal == nil {
			return complete(fsapi.SessionOutcome{Session: r.Session(), State: fsapi.SessionRejected, Code: fsapi.ResourceLimit})
		}
	}
	s.floor = max(s.floor, r.Through())
	s.closed = s.closed || r.Close()
	return complete(f.sessionOutcome(r.Session(), s))
}

func (f *Fake) unclaimed(id fsapi.TransactionID, state fsapi.OutcomeState, code fsapi.TransactionCode) fsapi.TransactionOutcome {
	out := fsapi.TransactionOutcome{ID: id, State: state, Code: code}
	if state == fsapi.Indeterminate {
		out.Code, out.Uncertainty = fsapi.NoFailure, fsapi.MissingAuthority
	}
	return out
}

// retired reports an identity covered by a floor or tombstone, or an
// unregistered session.
func (f *Fake) retired(id fsapi.TransactionID) (fsapi.TransactionOutcome, bool) {
	s, ok := f.sessions[id.Session]
	switch {
	case !ok:
		return f.unclaimed(id, fsapi.Rejected, fsapi.AuthorityUnavailable), true
	case s.closed || id.Number <= s.floor:
		return f.unclaimed(id, fsapi.RetiredID, fsapi.NoFailure), true
	}
	return fsapi.TransactionOutcome{}, false
}

// Execute consults the anchor claim before any path resolution.
func (f *Fake) Execute(r fsapi.ExecuteRequest) *fsapi.Completion[fsapi.TransactionOutcome] {
	f.mu.Lock()
	defer f.mu.Unlock()
	original := r.Original()
	id := original.Spec().ID
	if f.down {
		return complete(f.unclaimed(id, fsapi.Indeterminate, 0))
	}
	if out, ok := f.retired(id); ok {
		return complete(out)
	}
	if claim, ok := f.claims[id]; ok {
		if !claim.original.Equal(original) {
			return complete(fsapi.TransactionOutcome{ID: id, Claimed: true, RequestDigest: claim.original.Digest(), State: fsapi.Rejected, Code: fsapi.IDConflict})
		}
		if f.bugs&BugReexecuteDuplicates == 0 || claim.terminal == nil {
			return f.join(claim)
		}
	}
	claim := &fakeClaim{original: original}
	f.claims[id] = claim
	plan, code := f.plan(original.Spec(), r.Credentials())
	if code == fsapi.DirectoryNotEmpty && f.bugs&BugWrongRejectionCode != 0 {
		code = fsapi.DestinationExists
	}
	if code != fsapi.NoFailure {
		return f.terminate(claim, fsapi.TransactionOutcome{State: fsapi.Rejected, Code: code})
	}
	claim.plan = plan
	return f.admit(claim)
}

// join attaches a same-bytes retry to the existing claim.
func (f *Fake) join(claim *fakeClaim) *fsapi.Completion[fsapi.TransactionOutcome] {
	if claim.terminal != nil {
		return complete(*claim.terminal)
	}
	c := fsapi.NewCompletion[fsapi.TransactionOutcome]()
	claim.waiters = append(claim.waiters, c)
	return c
}

func (f *Fake) admit(claim *fakeClaim) *fsapi.Completion[fsapi.TransactionOutcome] {
	switch {
	case f.crashNext:
		f.crashNext = false
		claim.decided = true
		if f.bugs&BugNonAtomic != 0 {
			f.removeSource(&claim.plan)
		}
		f.down, f.hold, f.held = true, false, nil
		out := f.claimed(claim, fsapi.TransactionOutcome{State: fsapi.Indeterminate, Uncertainty: fsapi.MissingAuthority})
		return complete(out)
	case f.hold:
		if f.bugs&BugNonAtomic != 0 {
			f.removeSource(&claim.plan)
		}
		f.held = append(f.held, claim)
		return f.join(claim)
	}
	claim.decided = true
	return f.terminate(claim, f.install(claim))
}

func (f *Fake) claimed(claim *fakeClaim, out fsapi.TransactionOutcome) fsapi.TransactionOutcome {
	out.ID, out.Claimed, out.RequestDigest = claim.original.Spec().ID, true, claim.original.Digest()
	return out
}

// terminate protects a terminal outcome and completes every waiter.
func (f *Fake) terminate(claim *fakeClaim, out fsapi.TransactionOutcome) *fsapi.Completion[fsapi.TransactionOutcome] {
	out = f.claimed(claim, out)
	claim.terminal = &out
	for _, c := range claim.waiters {
		finish(c, out)
	}
	claim.waiters = nil
	return complete(out)
}

// GetStatus reports without executing; missing history while down is uncertainty.
func (f *Fake) GetStatus(r fsapi.IdentityRequest) *fsapi.Completion[fsapi.TransactionOutcome] {
	f.mu.Lock()
	defer f.mu.Unlock()
	return complete(f.status(r.ID()))
}

func (f *Fake) status(id fsapi.TransactionID) fsapi.TransactionOutcome {
	if f.down {
		return f.unclaimed(id, fsapi.Indeterminate, 0)
	}
	if out, ok := f.retired(id); ok {
		return out
	}
	claim, ok := f.claims[id]
	switch {
	case !ok:
		return f.unclaimed(id, fsapi.Rejected, fsapi.UnknownID)
	case claim.terminal != nil:
		return *claim.terminal
	}
	return f.claimed(claim, fsapi.TransactionOutcome{State: fsapi.Pending, Stage: fsapi.Preparing})
}

// Cancel aborts an undecided claim; a decided one keeps its actual outcome.
func (f *Fake) Cancel(r fsapi.IdentityRequest) *fsapi.Completion[fsapi.TransactionOutcome] {
	f.mu.Lock()
	defer f.mu.Unlock()
	claim, ok := f.claims[r.ID()]
	if f.down || !ok || claim.terminal != nil || claim.decided {
		return complete(f.status(r.ID()))
	}
	f.held = slices.DeleteFunc(f.held, func(c *fakeClaim) bool { return c == claim })
	return f.terminate(claim, fsapi.TransactionOutcome{State: fsapi.Aborted, Code: fsapi.AbortRequested, AbortDecision: f.decision(claim)})
}

// HoldApply keeps later admitted requests pending until ReleaseApply.
func (f *Fake) HoldApply() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.hold = true
}

// ReleaseApply decides and installs every held request in admission order.
func (f *Fake) ReleaseApply() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	held := f.held
	f.hold, f.held = false, nil
	for _, claim := range held {
		claim.decided = true
		f.terminate(claim, f.install(claim))
	}
	return nil
}

// CrashAfterDecision arms a crash after the next admitted request's decision.
func (f *Fake) CrashAfterDecision() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.crashNext = true
}

// Restart drops volatile state, recovers every decided claim from protected
// history, publishes a new visibility generation and invalidates kernel caches.
func (f *Fake) Restart() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.down, f.hold, f.crashNext = false, false, false
	for _, claim := range f.held {
		f.terminate(claim, fsapi.TransactionOutcome{State: fsapi.Aborted, Code: fsapi.AuthorityUnavailable, AbortDecision: f.decision(claim)})
	}
	f.held = nil
	for _, claim := range f.claims {
		if claim.decided && claim.terminal == nil {
			f.terminate(claim, f.recover(claim))
		}
	}
	f.visible++
	if f.bugs&BugNoAliasInvalidation == 0 {
		for volume := range f.caches {
			f.caches[volume] = map[fsapi.ObjectID][]byte{}
		}
	}
	return nil
}

// recover installs a protected COMMIT. The planted non-atomic fake lost its
// volatile destination install and only reports the receipt.
func (f *Fake) recover(claim *fakeClaim) fsapi.TransactionOutcome {
	if f.bugs&BugNonAtomic != 0 {
		return f.receipt(claim)
	}
	return f.install(claim)
}

func (f *Fake) decision(claim *fakeClaim) *fsapi.DecisionRef {
	anchor := claim.original.Spec().ID.Session.Anchor
	f.seq[anchor]++
	position := fsapi.Position{Volume: anchor, Generation: fakeGeneration, Configuration: fakeConfiguration, Epoch: 1, Sequence: f.seq[anchor]}
	digest := sha256.Sum256(bytes.Join([][]byte{claim.original.CanonicalBytes(), []byte("decision")}, nil))
	return &fsapi.DecisionRef{
		ID:     fsapi.DecisionID{Coordinator: anchor, Generation: fakeGeneration, Configuration: fakeConfiguration, Epoch: 1, Term: 1, Request: claim.original.Spec().ID},
		Record: position, Digest: digest,
	}
}

// receipt protects the decision and one committed position per participant.
func (f *Fake) receipt(claim *fakeClaim) fsapi.TransactionOutcome {
	decision := f.decision(claim)
	result := &fsapi.CommittedResult{Object: claim.plan.object, Decision: *decision, Visibility: fsapi.Visibility{Closure: fakeClosure, Manifest: 1, Generation: f.visible}}
	if claim.plan.replaced != nil {
		replaced := *claim.plan.replaced
		result.Replaced = &replaced
	}
	for _, volume := range claim.plan.participants {
		if volume != decision.ID.Coordinator {
			f.seq[volume]++
		}
		result.Positions = append(result.Positions, fsapi.Position{Volume: volume, Generation: fakeGeneration, Configuration: fakeConfiguration, Epoch: 1, Sequence: f.seq[volume]})
	}
	return fsapi.TransactionOutcome{State: fsapi.Committed, Result: result}
}
