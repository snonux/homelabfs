package normalnode

// The start of a node that may not install its authority (T6 step 3, task ad5;
// docs/spec/Takeover/12-participant-messages.md, "A restarted node"). Only with
// ReplicationConfig.Takeover, off by default. A takeover needs the answers of
// every node that lives, also of one whose promise floor closed its authority, so
// such a node has to run: it starts, installs nothing and serves nothing, says why
// by a name, and goes on completing its startup floor (P3) so that it can take
// promises. It has its answer store open and knows its closure from its own disk.
// takeover_serve.go reads the asks of its sessions for its door; takeover_self.go is the ask of this node itself.

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/recovery/promise"
	"git.buetow.org/homelabfs/internal/recovery/takeover"
	"git.buetow.org/homelabfs/internal/recovery/transition"
	"git.buetow.org/homelabfs/internal/vfs"
)

// TakeoverOptions turns that start on. It needs Promises. Pause is the least time
// between two grant reads of a startup floor that is not complete; zero is 5 s. Attempts tells
// from etcd whose a takeover attempt is; without it every ask is refused. Barred tells of an emergency that
// began after the start (C40), which the boot gate does not see, and may be nil at a node that knows of no
// registry. It is asked several times in each ask and waits no longer than a small part of one.
//
// IsEmergency tells which error of Barred, or of the boot gate, is an emergency that is there, and EmergencyChanged which
// one says that an emergency may have come and gone since the start, which only a new start judges. Every other one is a
// look that failed, for which a takeover waits; so is each one without the two. FrontEnd is as in
// PlanOptions, for what this node says to a controller.
//
// Begun gives the launches that the logs of this node's controller know under an authority (takeover.Begun). It has to
// read them through the stores that write them, or a log that grows meanwhile can look damaged. Nil is a node without a
// controller: it reads them itself.
//
// Fence is what a node needs whose takeovers can ask a fence broker; nil is one whose takeovers cannot. It is refused beside
// FrontEnd: a join record is written before anything is mounted, and says nothing of views.
type TakeoverOptions struct {
	Pause       time.Duration
	Attempts    participant.Attempts
	Barred      func() error
	IsEmergency func(error) bool
	FrontEnd    bool

	EmergencyChanged func(error) bool
	Begun            func(ctx context.Context, volume record.UUID, authority record.Hash) ([]record.Launch, error)
	Fence            *FenceOptions
}

// noAttempts is a node without a client for etcd: nobody is the controller of anything.
type noAttempts struct{}

func (noAttempts) GetAttempt(context.Context, fsapi.UUID) (coord.AttemptRecord, error) {
	return coord.AttemptRecord{}, errNoGrants
}

func (noAttempts) GetReservation(context.Context, fsapi.UUID) (coord.ReservationRecord, error) {
	return coord.ReservationRecord{}, errNoGrants
}

const startupPause = 5 * time.Second

// Why no authority is installed (Held.Reason).
const (
	HeldNoAuthority  = "NO_AUTHORITY"             // there is no authority file
	HeldFile         = "AUTHORITY_FILE"           // it cannot be read, or is of another cluster
	HeldClosed       = "CLOSED"                   // the promise floor closed the authority
	HeldGates        = "GATES_STOPPED"            // this node answered a takeover step about it: only a successor helps
	HeldUnanswered   = "GATES_STOPPED_UNANSWERED" // a step of this launch stopped them and stored no answer: a restart ends that
	HeldAnswer       = "ANSWER_UNREADABLE"        // a stored answer cannot be read, so it may be about any
	HeldAsked        = "BEING_ASKED"              // a takeover step runs, which keeps an install out; tried again
	HeldInstalling   = "BEING_INSTALLED"          // another install is at the door; tried again
	HeldRetired      = "RETIRED"                  // a loss record superseded it
	HeldQuarantined  = "QUARANTINED"              // the promise floor is damaged or contradicted
	HeldStoreFailed  = "STORE_FAILED"             // a write of the promise or the answer store failed, until the next start
	HeldGeneration   = "FOREIGN_GENERATION"
	HeldEarlierData  = "EARLIER_DATA"  // the disk holds data that it is not of
	HeldStartupFloor = "STARTUP_FLOOR" // Held.Floor says why it is not complete
	HeldJoin         = "JOIN_RECORD"   // no other node is known to have the join record of this launch
	HeldEmergency    = "EMERGENCY"
	HeldOther        = "OTHER"

	// HeldEarlierLaunch holds no install, so it is only in what the status says of an installed authority: that
	// one names a launch of this node as A or B which is over.
	HeldEarlierLaunch = "EARLIER_LAUNCH"
)

// The state of the startup floor (Held.Floor).
const (
	FloorUnknown      = "UNKNOWN" // not looked at in this launch
	FloorComplete     = "COMPLETE"
	FloorRecoveryOnly = "RECOVERY_ONLY" // the grant was above the floor; complete from now on
	FloorWaiting      = "WAITING(coordination)"
	FloorDenied       = "NEEDS_OPERATOR(coordination-denied)"
	FloorUnreadable   = "NEEDS_OPERATOR(coordination-unreadable)"
	FloorOwnJournal   = "NEEDS_OPERATOR(own-journal-unreadable)" // and an attempt can have had a promise that only it knows
	FloorRefused      = "REFUSED"                                // by the store itself: Held.Reason has the name
)

// Held is why this node runs without an authority. Reason has been the same from Since on.
// The startup floor is completed also while something else holds the node. WaitingSince is
// when the first grant read was sent of those that failed since one was answered, zero if the
// last was answered, and LastRead the error of the last one. Floor keeps a name that needs an operator until a
// read is answered. The times have a monotonic clock and are of this launch.
type Held struct {
	Reason       string
	Since        time.Time
	Err          error
	Causes       []HeldCause // each thing that holds the node, by name, that of Reason too
	Floor        string
	WaitingSince time.Time
	LastRead     error
}

// HeldCause is one thing that holds a node.
type HeldCause struct {
	Reason string
	Err    error
}

type takeoverStart struct {
	pause   time.Duration
	answers *participant.Store
	barred  func() error // TakeoverOptions.Barred

	door *participant.Door // to what this launch can answer under the authority known

	mu    sync.Mutex // guards held and known; never held over a read
	held  Held
	known record.Hash

	filled    map[string][]record.UUID // cluster.FilledAttempts at the start, which no daemon changes
	unserved  map[string]bool          // cluster.FilledUnserved, the same
	filledErr error
	opened    record.Hash // under this authority opensOwn has done its work; Node.installMu guards it

	streams map[record.Hash][]record.TransitionPromise // what streamPromises read, by the authority
	unread  unreadStreams                              // the last look of it that could not read all
	about   record.NormalAuthority                     // the last one that this node tried to install
	at      string                                     // what installOrHold does now, for the end of the daemon
	etcd    map[record.UUID]etcdSays                   // of the attempts that are shown (readAttempts)

	started  time.Time
	reader   *attemptWatch
	attempts participant.Attempts                                                                          // TakeoverOptions.Attempts, for a plan
	begun    func(ctx context.Context, volume record.UUID, authority record.Hash) ([]record.Launch, error) // TakeoverOptions.Begun
	looks    planLooks

	isEmergency func(error) bool // TakeoverOptions, nil for none
	frontEnd    bool

	emergencyChanged func(error) bool // the same
	successors       *SuccessorFiles  // nil: noSuccessor says why
	noSuccessor      error
	space            SpaceSource      // of the control directory
	besideSpace      SpaceSource      // of the directory of the authority file
	fenceSpace       SpaceSource      // of FenceOptions.Dir, nil without one; all three are only for a look at the disk
	handed           *handedOver      // under reporting: what server was given, nil for nothing
	serves           *successorServer // Node.SuccessorServer, guarded by mu; nil until somebody asks for one
	server           SuccessorServer  // what V1 asks, guarded by mu: serves, but in a test

	// Of the start, and then of InstallAuthority under installMu.
	next  time.Time // the next grant read while the node is held
	floor error     // what the last one left, nil if complete

	root      sealRoot   // the control directory
	reporting sync.Mutex // held by the one report that is being made (takeover_report.go)
	reports   reportMemory
	late      lateRuns // guarded by Node.installMu
	ofLost    lateRuns // of TakeSequencerJournals, only for the loop that calls it, as the next one

	ofLostFile fileState
	cleared    clearing // DropOldBases

	fence *fenceSide // TakeoverOptions.Fence, nil without it
}

// startTakeover opens the answer store. One that cannot be read refuses the start, as the
// promise store does: the node would not know what it answered.
func (n *Node) startTakeover(ctx context.Context, controlDir string, clusterID record.UUID, o *TakeoverOptions, authorityFile string) error {
	if o == nil {
		return nil
	}
	if n.promises == nil {
		return fmt.Errorf("normalnode: the takeover start needs the promise floor")
	}
	root, err := vfs.NewOS(ctx, controlDir)
	if err != nil {
		return err
	}
	n.services = append(n.services, root)
	t := &takeoverStart{pause: o.Pause, barred: o.Barred, held: Held{Reason: HeldNoAuthority, Since: time.Now(), Floor: FloorUnknown}, etcd: map[record.UUID]etcdSays{}, started: time.Now(), root: root,
		isEmergency: o.IsEmergency, emergencyChanged: o.EmergencyChanged, frontEnd: o.FrontEnd, space: root.Space, besideSpace: spaceBeside(authorityFile)}
	if o.Fence != nil && o.Fence.Dir != "" {
		t.fenceSpace = spaceOf(o.Fence.Dir)
	}
	t.filled, t.filledErr = cluster.FilledAttempts(controlDir)
	if t.filledErr == nil {
		t.unserved, t.filledErr = cluster.FilledUnserved(controlDir)
	}
	t.successors, t.noSuccessor = NewSuccessorFiles(authorityFile, n.lifetime.Identity().Node)
	if t.pause <= 0 {
		t.pause = startupPause
	}
	if t.begun = o.Begun; t.begun == nil {
		attempts, err := transition.NewStore(root, clusterID)
		if err != nil {
			return err
		}
		t.begun = func(ctx context.Context, volume record.UUID, authority record.Hash) ([]record.Launch, error) {
			return takeover.ReadBegun(ctx, root, attempts, clusterID, volume, authority)
		}
	}
	if t.answers, err = participant.OpenStore(ctx, root, clusterID, n.lifetime.Identity().Node); err != nil {
		return fmt.Errorf("answers of takeover steps: %w", err)
	}
	n.services = append(n.services, t.answers)
	if t.fence, err = n.startFence(ctx, root, clusterID, o, t.pause); err != nil {
		return err
	}
	attempts := o.Attempts
	if attempts == nil {
		attempts = noAttempts{}
	}
	if t.door, err = participant.NewDoor(n.barred, attempts, n.askTime); err != nil {
		return err
	}
	t.door.KeepMarks(2 * t.pause) // a held node may come to the door once in each pause only
	t.attempts = attempts
	n.takeover = t
	t.reader = n.watchAttempts(attempts)
	n.services = append(n.services, t.reader)
	return nil
}

// EndSteps is the first thing at the end of a node. It lets no takeover step begin any more, tells
// one that runs that its time is over, and waits for it, but no longer than the time of one ask. An
// error, participant.ErrHangs, is a step at a disk that does not return: Close then closes nothing
// that the step may use, and the caller ends the process as it is, which is a crash (C68). So does
// ErrPlanHangs, of a takeover plan at such a disk.
func (n *Node) EndSteps() error {
	if n.takeover == nil {
		return nil
	}
	since := time.Now()
	if err := n.takeover.door.End(); err != nil {
		return fmt.Errorf("normalnode: nothing is closed: %w", err)
	}
	if err := n.takeover.looks.end(since.Add(n.askTime)); err != nil {
		return fmt.Errorf("normalnode: nothing is closed: %w", err)
	}
	if err := n.takeover.endServing(since.Add(n.askTime)); err != nil {
		return fmt.Errorf("normalnode: nothing is closed: %w", err)
	}
	if err := n.takeover.fence.end(since.Add(n.askTime)); err != nil {
		return fmt.Errorf("normalnode: nothing is closed: %w", err)
	}
	return nil
}

// ErrOwnWork: this node was still at its startup floor or an install, a whole ask after its end began. As
// beside a step that hangs, nothing may be closed.
var ErrOwnWork = errors.New("normalnode: the node does not end what it does itself")

// EndInstalls comes after EndSteps, and before anything is closed. It waits until over is closed, which says
// that nobody calls InstallAuthority any more. With takeover it does so no longer than one ask after since,
// the begin of the end: then it is an ErrOwnWork, and the caller ends the process as it is (C78).
func (n *Node) EndInstalls(over <-chan struct{}, since time.Time) error {
	if n.takeover == nil {
		<-over
		return nil
	}
	t := time.NewTimer(time.Until(since.Add(n.askTime)))
	defer t.Stop()
	select {
	case <-over:
		return nil
	case <-t.C:
	}
	select {
	case <-over:
		return nil
	default:
	}
	n.takeover.mu.Lock()
	defer n.takeover.mu.Unlock()
	at := n.takeover.at
	if at == "" {
		at = "its loop, at no install"
	}
	return fmt.Errorf("%w: %s. Nothing is closed", ErrOwnWork, at)
}

func (t *takeoverStart) isAt(what string, authority record.Hash) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.at = what; what != "" {
		t.at = fmt.Sprintf("%s of authority %x", what, authority[:8])
	}
}

// installOrHold installs authority or tells why not. held means that the node runs on
// without it; the caller tries again. The disk is looked at first and etcd last, but a node
// that the first two hold completes its startup floor too: only then can it take a promise.
func (n *Node) installOrHold(ctx context.Context, authority record.NormalAuthority) (held bool, err error) {
	t := n.takeover
	by, err := record.NormalAuthorityHash(authority)
	if err != nil {
		return false, err
	}
	t.trying(authority)
	defer t.isAt("", by)
	t.isAt("the look at the journals before an install", by)
	data, shut, gates := n.refuseEarlierData(ctx, authority), n.promises.Shut(authority), n.refuseStoppedGates(ctx, authority)
	stopped := func() bool { // a stop, and no reason to hold the node
		if ctx.Err() == nil {
			return false
		}
		t.door.GiveUpOwn(by)
		return true
	}
	if stopped() {
		return false, ctx.Err()
	}
	t.isAt("the join record", by)
	unjoined := n.join(ctx, authority, by) // also if something else holds the node, as it can take part in a takeover
	if stopped() {
		return false, ctx.Err()
	}
	installs := data == nil && gates == nil && shut == nil && unjoined == nil && t.floor == nil // then the grant has to be a fresh one
	if installs || !time.Now().Before(t.next) {
		t.isAt("the startup floor", by)
		t.floor = n.completeFloor(ctx, authority)
		shut = n.promises.Shut(authority)
		if stopped() {
			t.next = time.Time{} // the reads did not fail
			return false, ctx.Err()
		}
	}
	causes := []error{shut, gates, data, t.floor, unjoined} // all of them, for the log and the status; heldReason picks one
	for _, e := range causes {
		if err != nil && e != nil {
			err = fmt.Errorf("%w. And: %w", err, e)
		} else if e != nil {
			err = e
		}
	}
	switch only := data == nil && gates == nil && shut == nil && unjoined == nil; {
	case err == nil:
	case only && errors.Is(t.floor, participant.ErrAsked): // as at the door: this install goes first from now on
		if done, e := t.door.ShutOwn(by); e == nil {
			done(false) // that step ended meanwhile
		}
	default:
		t.door.GiveUpOwn(by) // refused before it came to the door (C69)
	}
	if err == nil {
		t.isAt("the install", by)
		if err = n.repl.installOwn(ctx, authority); err == nil {
			return false, nil
		}
		if stopped() {
			return false, err
		}
		causes = []error{err}
		// A promise or a read error between the looks above and this one holds the node too.
		// Any other error is the caller's, but the status tells it and not the hold of before.
		if heldReason(err) == HeldOther {
			t.hold(HeldOther, err, causes...)
			return false, err
		}
	}
	if e := n.knowClosure(authority); e != nil && !errors.Is(e, participant.ErrAsked) && !errors.Is(e, participant.ErrOtherInstall) {
		err = errors.Join(err, e)
		t.hold(HeldOther, err, append(causes, e)...)
		return false, err
	}
	t.hold(heldReason(err), err, causes...)
	return true, err
}

func heldReason(err error) string {
	for _, r := range []struct {
		is   error
		name string
	}{
		{promise.ErrFailed, HeldStoreFailed}, {promise.ErrForeignGeneration, HeldGeneration}, {promise.ErrQuarantined, HeldQuarantined},
		{promise.ErrRetired, HeldRetired}, {promise.ErrClosed, HeldClosed}, {participant.ErrFailed, HeldStoreFailed}, {participant.ErrBlocked, HeldAnswer},
		{participant.ErrGatesUnanswered, HeldUnanswered}, {participant.ErrGatesStopped, HeldGates}, {ErrStoppedGates, HeldAnswer}, {ErrEarlierData, HeldEarlierData},
		{participant.ErrAsked, HeldAsked}, {participant.ErrOtherInstall, HeldInstalling}, {ErrPromiseStartup, HeldStartupFloor}, {promise.ErrIncomplete, HeldStartupFloor},
		{ErrNoJoin, HeldJoin}, {errEarlierLaunch, HeldEarlierLaunch},
	} {
		if errors.Is(err, r.is) {
			return r.name
		}
	}
	return HeldOther
}

// lastRead keeps the error of the last grant read: Startup tells only one that needs a person.
type lastRead struct {
	promise.GrantReader
	err error
}

func (r *lastRead) GetGrant(ctx context.Context, volume fsapi.UUID) (coord.Allocation, error) {
	a, err := r.GrantReader.GetGrant(ctx, volume)
	if r.err = err; errors.Is(err, coord.ErrNotFound) {
		r.err = nil // an answer
	}
	return a, err
}

var errNoGrants = errors.New("this node has no client for etcd")

// completeFloor is promiseStartup for a node that is held. It asks for every volume, as a
// promise needs the floor of all of them, and tells the state of the worst one. Once the
// control root closes the authority it asks only for the volumes that are not complete: what
// the root closed, no grant opens. After a read that etcd did not answer it asks for no more
// in this pass, which would wait as long for each volume.
func (n *Node) completeFloor(ctx context.Context, authority record.NormalAuthority) error {
	t := n.takeover
	own, err := n.readOwnStreams(ctx, authority)
	if err != nil {
		t.next = time.Now().Add(t.pause)
		return fmt.Errorf("%w: %w", ErrPromiseStartup, err)
	}
	pass := floorPass{raised: map[fsapi.UUID]bool{}, failed: map[fsapi.UUID]error{}}
	if err := n.readFloors(ctx, authority, own, &pass); err != nil {
		t.next = time.Time{}
		return err
	}
	t.next = time.Now().Add(t.pause) // from the end of the reads, which can take long
	floor, volume, cause := n.worstFloor(authority, own, pass)
	t.floorIs(floor, pass.sent, pass.last)
	switch {
	case floor == FloorComplete:
		return nil
	case floor == FloorRefused && n.promises.Shut(authority) != nil:
		return nil // which has the reason
	case floor == FloorRecoveryOnly:
		t.next = time.Time{} // the floor is written: the next look compares with it
	}
	err = fmt.Errorf("%w: volume %v: %s", ErrPromiseStartup, volume, floor)
	if cause != nil {
		err = fmt.Errorf("%w: %w", err, cause)
	}
	if last := pass.last; last != nil && !errors.Is(cause, last) {
		err = fmt.Errorf("%w. The last read: %w", err, last)
	}
	return err
}

// floorPass is what one pass of completeFloor read of etcd.
type floorPass struct {
	raised map[fsapi.UUID]bool
	failed map[fsapi.UUID]error
	sent   time.Time // of the first read that failed
	last   error
}

// readFloors asks for the grant of each volume. Its error is a step that keeps its promise at this moment.
func (n *Node) readFloors(ctx context.Context, authority record.NormalAuthority, own ownStreams, pass *floorPass) error {
	shut := n.promises.Shut(authority) != nil
	for _, v := range authority.Volumes {
		l, state := n.floorOf(authority, v)
		if state == FloorRefused || shut && state == FloorComplete {
			continue
		}
		read, now := &lastRead{GrantReader: n.grants}, time.Now()
		st, err := n.promises.TryStartup(ctx, l, own.promises, n.grantsBeside(own, read)) // its error is the read's, or stays in the store
		if errors.Is(err, promise.ErrWriting) {                                           // the try ends as at the door
			return fmt.Errorf("%w: %w", participant.ErrAsked, err)
		}
		pass.raised[v.Volume] = st == promise.StartupRecoveryOnly
		if read.err == nil {
			continue
		}
		if pass.failed[v.Volume], pass.last = read.err, read.err; pass.sent.IsZero() {
			if pass.sent = now; own.asked != nil {
				pass.sent = own.sent
			}
		}
		if errors.Is(read.err, coord.ErrUnavailable) || errors.Is(read.err, errNoGrants) || ctx.Err() != nil {
			break
		}
	}
	return nil
}

// grantsBeside are the grants for the floor, or nil if none may complete it now: this node has no client, or an own
// journal may name a promise that nobody knows. The promises that are known count in any case.
func (n *Node) grantsBeside(own ownStreams, read *lastRead) promise.GrantReader {
	switch {
	case own.unread != nil:
		return nil
	case n.grants == nil || errors.Is(own.asked, errNoGrants):
		read.err = errNoGrants
		return nil
	case own.asked != nil:
		read.GrantReader = failedGrants{own.asked}
	}
	return read
}

// worstFloor is the state of the worst volume after a pass, and why.
func (n *Node) worstFloor(authority record.NormalAuthority, own ownStreams, pass floorPass) (floor string, volume record.UUID, cause error) {
	floor, volume = FloorComplete, authority.Volumes[0].Volume
	for _, v := range authority.Volumes {
		l, state := n.floorOf(authority, v)
		err := pass.failed[v.Volume]
		switch {
		case state == FloorRefused:
		case own.unread != nil: // also over a floor that another authority completed
			state, err = FloorOwnJournal, own.unread
		case err != nil:
			state = floorName(n.promises.Unread(l))
		case state == FloorComplete && pass.raised[v.Volume]:
			state = FloorRecoveryOnly
		case state != FloorComplete: // not asked in this pass
			err = n.promises.Unread(l)
		}
		if floorRank[state] > floorRank[floor] {
			floor, volume, cause = state, v.Volume, err
		}
	}
	return floor, volume, cause
}

// floorRank orders the states of volumes: the node's floor is that of its worst one.
var floorRank = map[string]int{FloorComplete: 0, FloorRecoveryOnly: 1, FloorWaiting: 2, FloorUnreadable: 3, FloorDenied: 4, FloorOwnJournal: 5, FloorRefused: 6}

// floorOf is the state of one volume's floor in the store. It is not complete while a read
// that needs a person was not answered since.
func (n *Node) floorOf(authority record.NormalAuthority, v record.NormalVolume) (promise.Lineage, string) {
	l := promise.Lineage{Cluster: authority.Cluster, Generation: authority.RecoveryGeneration, Volume: v.Volume}
	whole := authority
	authority.Volumes = []record.NormalVolume{v}
	err, unread := n.promises.Closed(authority), n.promises.Unread(l)
	switch {
	case err != nil && !errors.Is(err, promise.ErrClosed) && !errors.Is(err, promise.ErrIncomplete):
		return l, FloorRefused
	case errors.Is(err, promise.ErrIncomplete) && n.takeover.ownJournalHolds(whole):
		return l, FloorOwnJournal
	case unread != nil || errors.Is(err, promise.ErrIncomplete):
		return l, floorName(unread)
	}
	return l, FloorComplete // it is known in full, open or closed
}

func floorName(unread error) string {
	switch {
	case errors.Is(unread, promise.ErrGrantDenied):
		return FloorDenied
	case errors.Is(unread, promise.ErrGrantUnreadable):
		return FloorUnreadable
	}
	return FloorWaiting
}

// floorIs tells the floor after a pass. last is the error of the last read that failed in it,
// and sent when the first of those was sent; nil if every read was answered.
func (t *takeoverStart) floorIs(floor string, sent time.Time, last error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.held.Floor, t.held.LastRead = floor, last
	switch {
	case last == nil:
		t.held.WaitingSince = time.Time{}
	case t.held.WaitingSince.IsZero():
		t.held.WaitingSince = sent
	}
}

// hold tells the reason that decides, and causes, of which nil ones do not count.
func (t *takeoverStart) hold(reason string, err error, causes ...error) {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.held.Reason != reason {
		t.held.Reason, t.held.Since = reason, time.Now()
	}
	t.held.Err, t.held.Causes = err, nil
	for _, e := range causes {
		if e != nil {
			t.held.Causes = append(t.held.Causes, HeldCause{heldReason(e), e})
		}
	}
}

// installed notes what the steps are under that an install brought along, zero for none.
func (t *takeoverStart) installed(steps record.Hash) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.known = steps
}

// knowClosure makes the steps of this launch under the authority of its own disk. Its rights
// admit nothing while the floor is closed or incomplete, and they are those that its roles get if it
// is installed later. Where an authority is installed the door keeps what that install brought along
// (C38), also if a transition installed it while this node was at its own install.
func (n *Node) knowClosure(authority record.NormalAuthority) error {
	t := n.takeover
	hash, err := record.NormalAuthorityHash(authority)
	if err != nil {
		return err
	}
	t.mu.Lock()
	known := t.known == hash
	t.mu.Unlock()
	if known {
		return nil
	}
	cfg, err := n.stepsUnder(authority, hash)
	if err != nil {
		return err
	}
	err = t.door.Open(cfg, func() error { // under the lock that every install holds
		t.mu.Lock()
		defer t.mu.Unlock()
		if n.repl.Installed() {
			return errServes
		}
		t.known = hash
		return nil
	})
	if err != nil && !errors.Is(err, errServes) {
		return fmt.Errorf("closure of this node's own disk: %w", err)
	}
	return nil
}

var errServes = errors.New("normalnode: an authority is installed")

func (n *Node) stepsUnder(authority record.NormalAuthority, hash record.Hash) (participant.Config, error) {
	id := n.lifetime.Identity()
	self := record.Launch{Node: id.Node, Incarnation: id.Incarnation}
	c := participant.Closure{Authority: authority, Ledger: n.ledgerFor(authority, self)}
	var err error
	if c.Rights, err = n.rightsUnder(authority, hash); err != nil {
		return participant.Config{}, err
	}
	cfg := participant.Config{Self: self, Store: n.takeover.answers, Promises: n.promises, Revision: func() uint64 { return n.endpoint.RegistryRevision() }}
	if len(c.Rights) > 0 { // else the authority gives this node nothing to close
		cfg.Closures = []participant.Closure{c}
	}
	return cfg, nil
}

// Held says why this node runs without an authority. It is false once one is installed, and
// without ReplicationConfig.Takeover. It waits for no read.
func (n *Node) Held() (Held, bool) {
	if n.takeover == nil || n.repl.Installed() {
		return Held{}, false
	}
	n.takeover.mu.Lock()
	defer n.takeover.mu.Unlock()
	h := n.takeover.held
	if n.emergencyActive {
		h.Causes = append(slices.Clip(h.Causes), HeldCause{HeldEmergency, ErrEmergencyActive})
		h.Reason, h.Err = HeldEmergency, ErrEmergencyActive
	}
	return h, true
}

// BlockedAttempts are the takeover attempts that this node answers no more, as a stored
// answer cannot be read, with the cause.
func (n *Node) BlockedAttempts() map[record.UUID]error {
	if n.takeover == nil {
		return nil
	}
	return n.takeover.answers.Blocked()
}

// AdminNotInstalled is Held for the status, or nil.
func (n *Node) AdminNotInstalled() *admin.NotInstalled {
	h, ok := n.Held()
	if !ok {
		return nil
	}
	utc := func(t time.Time) string { return t.UTC().Format(time.RFC3339) }
	out := &admin.NotInstalled{Reason: h.Reason, Since: utc(h.Since), Floor: h.Floor, BlockedAttempts: len(n.BlockedAttempts())}
	n.takeover.mu.Lock()
	role := roleOf(n.takeover.about, n.lifetime.Identity().Node) // none before it knows an authority
	n.takeover.mu.Unlock()
	out.Needs = needsOf(h.Reason, h.Floor, role, h.Err)
	if h.Err != nil {
		out.Error = cutText(h.Err.Error())
	}
	told := map[string]bool{}
	for _, c := range h.Causes {
		switch {
		case told[c.Reason]: // its first error is enough for a person, and the log has all
		case c.Reason == h.Reason:
			out.Error = cutText(c.Err.Error())
		default:
			out.Also = append(out.Also, admin.HeldAlso{Reason: c.Reason, Error: cutText(c.Err.Error()), Needs: needsOf(c.Reason, h.Floor, role, c.Err)})
		}
		told[c.Reason] = true
	}
	if !h.WaitingSince.IsZero() {
		out.WaitingSince, out.WaitingSeconds = utc(h.WaitingSince), uint64(max(0, time.Since(h.WaitingSince))/time.Second)
		out.LastError = cutText(h.LastRead.Error())
	}
	return out
}
