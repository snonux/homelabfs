package normalnode

// V1 at a node (task ad5, T12; docs/spec/Takeover/19-the-successor.md, "What serves behind the activation"): the process that stopped
// for a takeover serves the authority that etcd activated. Nothing here is reached without Node.SuccessorServer, which only a daemon
// with the keys of the fence broker calls (daemoncli/takeoverfence.go).

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"sync"
	"time"

	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery"
	"git.buetow.org/homelabfs/internal/recovery/nextview"
	"git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/recovery/promise"
	"git.buetow.org/homelabfs/internal/recovery/survey"
)

var (
	// ErrServeWaits: the node goes on by itself. It waits for a place that somebody else has, most likely the ask that brought the
	// successor here, so that ask has to end. The same question again gets the result.
	ErrServeWaits = errors.New("normalnode: the roles of the successor are being made; ask again")
	// ErrSuccessorLaunch: the authority names an earlier launch of this node. The roles are bound to that one, which is over, and
	// only another takeover (T14) goes on from there.
	ErrSuccessorLaunch = errors.New("normalnode: the activated authority names another launch of this node; a start behind the activation serves nothing until another takeover")
	// ErrNotActivated: etcd does not name exactly this successor now.
	ErrNotActivated = errors.New("normalnode: etcd does not name this successor")
	// ErrServeHangs is a disk that does not return at the end of the daemon.
	ErrServeHangs = errors.New("normalnode: the start of a successor's roles does not end")
)

// servePause is between two tries at the door.
const servePause = 20 * time.Millisecond

// successorServer is the SuccessorServer of one launch. Its work runs beside the asks: a caller is in most cases an ask itself, which
// has the place that the install needs.
type successorServer struct {
	n    *Node
	etcd ActivationReader
	ctx  context.Context // until the end of the node
	stop context.CancelFunc
	work func(context.Context, *serveRun) (Served, error) // serves, but in a test

	writer sync.WaitGroup // writesFirst, which begins before the done of its try and ends with ctx

	mu   sync.Mutex
	last *serveRun
	over bool
}

// serveRun is one try for one successor.
type serveRun struct {
	s      ActivatedSuccessor
	held   sync.Once
	waits  chan struct{} // closed once somebody else had the place
	done   chan struct{}
	served Served // both behind done
	err    error
	told   bool // err was given to a caller, guarded by successorServer.mu
}

// SuccessorServer lets this node serve the successor of a takeover. etcd is read with a quorum. Whoever calls it says that this node
// may do so (daemoncli/takeoverfence.go), and nothing changes before the first ServeSuccessor.
func (n *Node) SuccessorServer(etcd ActivationReader) (SuccessorServer, error) {
	t := n.takeover
	if t == nil {
		return nil, ErrNoTakeover
	}
	if err := n.lacksForServing(etcd); err != nil {
		return nil, err
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.serves == nil {
		t.serves = &successorServer{n: n, etcd: etcd}
		t.serves.work = t.serves.serves
		t.serves.ctx, t.serves.stop = context.WithCancel(context.Background())
		t.server = t.serves
	}
	return t.serves, nil
}

// lacksForServing is why this node could serve no successor, nil if it can.
func (n *Node) lacksForServing(etcd ActivationReader) error {
	switch {
	case etcd == nil || n.grants == nil:
		return fmt.Errorf("%w: no client for etcd", ErrServeNotBuilt)
	case n.repl.etcdGate == nil:
		return fmt.Errorf("%w: a successor is read only behind the etcd gate", ErrServeNotBuilt)
	case n.client == nil || n.repl.roles == nil || !n.speaks():
		return fmt.Errorf("%w: it needs the client path, and roles with rights and shared journals", ErrServeNotBuilt)
	case n.client.reserved() && !n.client.survives:
		return fmt.Errorf("%w: a mount of the authority before would go on under this one", ErrServeNotBuilt)
	case n.takeover.successors == nil:
		return fmt.Errorf("%w: %w", ErrServeNotBuilt, n.takeover.noSuccessor)
	case n.repl.roles.cfg.runs != nil:
		return n.lacksForRuns()
	}
	return nil
}

// cannotServe is why this launch would say serve-not-built at V1, as its facts have to say before anything is closed. A mount can
// have come since the server was made.
func (n *Node) cannotServe() error {
	switch v := n.takeover.serving().(type) {
	case nil:
		return ErrServeNotBuilt
	case *successorServer:
		return n.lacksForServing(v.etcd)
	}
	return nil
}

// serving is what V1 asks: nil as long as nobody called Node.SuccessorServer.
func (t *takeoverStart) serving() SuccessorServer {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.server
}

// ServeSuccessor is SuccessorServer.
func (v *successorServer) ServeSuccessor(ctx context.Context, s ActivatedSuccessor) (Served, error) {
	r, err := v.begins(s)
	if err != nil {
		return Served{}, err
	}
	select {
	case <-r.done:
		return v.tells(r)
	default:
	}
	select {
	case <-r.done:
		return v.tells(r)
	case <-r.waits:
		return Served{}, ErrServeWaits
	case <-ctx.Done():
		return Served{}, ctx.Err()
	}
}

// begins gives the try for s that runs or came to its end, or a new one behind an error that somebody heard.
func (v *successorServer) begins(s ActivatedSuccessor) (*serveRun, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.over {
		return nil, fmt.Errorf("%w: the node ends", ErrNotReady)
	}
	if r := v.last; r != nil {
		running, same := true, reflect.DeepEqual(r.s, s)
		select {
		case <-r.done:
			running = false
		default:
		}
		switch {
		case same && (running || r.err == nil || !r.told):
			return r, nil
		case running:
			return nil, fmt.Errorf("%w: this node is at successor %x of attempt %s", ErrServeWaits, r.s.Hash[:6], r.s.Attempt)
		case r.err == nil && (s.Hash == r.s.Hash || s.Predecessor != r.s.Hash): // else it is the next takeover, and mine wants the promise of that
			return nil, fmt.Errorf("%w: it serves %x of attempt %s, and was asked for something else", ErrNotSuccessor, r.s.Hash[:6], r.s.Attempt)
		}
	}
	r := &serveRun{s: s, waits: make(chan struct{}), done: make(chan struct{})}
	v.last = r
	go func() {
		defer close(r.done)
		r.served, r.err = v.work(v.ctx, r)
	}()
	return r, nil
}

// tells gives the result. What served once can have been stopped since.
func (v *successorServer) tells(r *serveRun) (Served, error) {
	if r.err != nil {
		v.mu.Lock()
		r.told = true
		v.mu.Unlock()
		return Served{}, r.err
	}
	hash, ok := v.n.repl.installedHash()
	if err := v.n.promises.Closed(r.s.Authority); err != nil {
		return Served{}, err
	}
	if g := v.n.readiness; !ok || hash != r.s.Hash || g != nil && !g.ServingReady(r.s.Authority.Closure, hash) {
		return Served{}, fmt.Errorf("%w: it served the successor, and does not any more", ErrNotReady)
	}
	return r.served, nil
}

// endServing lets no try begin any more and waits for the one that runs, until then.
func (t *takeoverStart) endServing(then time.Time) error {
	t.mu.Lock()
	v := t.serves
	t.mu.Unlock()
	if v == nil {
		return nil
	}
	v.mu.Lock()
	v.over = true
	r := v.last
	v.mu.Unlock()
	v.stop()
	if r == nil {
		return nil
	}
	timer := time.NewTimer(time.Until(then))
	defer timer.Stop()
	select {
	case <-r.done:
		v.writer.Wait()
		return nil
	case <-timer.C:
	}
	return fmt.Errorf("%w: authority %x", ErrServeHangs, r.s.Hash[:8])
}

func (r *serveRun) waitsNow() { r.held.Do(func() { close(r.waits) }) }

// serves is one try. Until the install nothing at this node has changed; a failed install leaves it without an authority, and
// the floor keeps the old one out.
func (v *successorServer) serves(ctx context.Context, r *serveRun) (Served, error) {
	s := r.s
	p, err := v.mine(s)
	if err == nil {
		err = v.activated(ctx, s) // before anything is read of the disk
	}
	if err != nil {
		return Served{}, err
	}
	k, err := v.inherits(ctx, r, p)
	if err == nil {
		err = v.n.join(ctx, s.Authority, s.Hash) // under the successor this launch has other rights, and another takeover closes them
	}
	if err == nil {
		if k.view != nil {
			_, err = v.n.saveBase(ctx, s.Hash, k)
		}
	}
	if err == nil {
		k.before, err = v.lineage(s.Hash)
	}
	if err != nil {
		return Served{}, err
	}
	if err := v.untilFree(ctx, r, func() error { return v.enters(ctx, s, k) }); err != nil {
		return Served{}, err
	}
	if k.runs != nil {
		_ = v.n.takesRuns(ctx, s.Hash) // it is durable beside the seals, and no serving waits for a second place: TakeLateBase tries again, and says why
	}
	if v.n.repl.local == s.Authority.OwnerPartner { // only it takes calls of clients
		v.writer.Go(func() { v.writesFirst(v.ctx, s.Hash, k) })
	}
	return Served{Authority: s.Hash, Launch: v.n.repl.local, Last: s.Through, View: s.View}, nil
}

// lineage are the authorities that hash came of, back to the first one. What etcd says and s has is only the nearest one.
func (v *successorServer) lineage(hash record.Hash) ([]record.Hash, error) {
	kept, ok, err := v.n.takeover.successors.KeptActivation()
	if err == nil && (!ok || kept.Authority != hash) {
		err = fmt.Errorf("%w: this node keeps none of authority %x", ErrNotActivated, hash[:6])
	}
	return kept.Lineage, err
}

// untilFree tries again while somebody else has the place that the install needs. Such a try left a mark that lets no ask in before it. If
// it comes to nothing the mark goes, or every ask would be BUSY until it is too old.
func (v *successorServer) untilFree(ctx context.Context, r *serveRun, enters func() error) error {
	for {
		err := enters()
		if err == nil {
			return nil
		}
		if !errors.Is(err, participant.ErrAsked) && !errors.Is(err, participant.ErrOtherInstall) {
			v.n.takeover.door.GiveUp(r.s.Hash)
			return err
		}
		r.waitsNow()
		select {
		case <-ctx.Done():
			v.n.takeover.door.GiveUp(r.s.Hash)
			return ctx.Err()
		case <-time.After(servePause):
		}
	}
}

// mine wants a successor of the authority of this node, in which this very launch is A or B, and gives the promise of its attempt.
func (v *successorServer) mine(s ActivatedSuccessor) (none record.TransitionPromise, err error) {
	n, self := v.n, v.n.repl.local
	hash, err := record.NormalAuthorityHash(s.Authority)
	if err != nil {
		return none, err
	}
	x := s.Activation
	switch {
	case hash != s.Hash || x.Authority != hash || x.Attempt != s.Attempt || len(x.Lineage) == 0 || x.Lineage[0] != s.Predecessor ||
		x.Sequencer != s.Authority.Sequencer || x.Partner != s.Authority.OwnerPartner || len(s.Authority.Volumes) != 1:
		return none, fmt.Errorf("%w: the activation, the attempt and the authority do not belong together", ErrNotActivated)
	case self != x.Sequencer && self != x.Partner && (self.Node == x.Sequencer.Node || self.Node == x.Partner.Node):
		return none, ErrSuccessorLaunch
	case self != x.Sequencer && self != x.Partner:
		return none, fmt.Errorf("%w: this node is neither its sequencer nor its partner", ErrNotSuccessor)
	}
	old, before, ok := n.takeoverAuthority()
	if !ok || before != s.Predecessor || old.Closure != s.Authority.Closure {
		return none, fmt.Errorf("%w: this node was not under the authority before it", ErrNotSuccessor)
	}
	f, err := n.promises.Floor(promise.Lineage{Cluster: old.Cluster, Generation: old.RecoveryGeneration, Volume: old.Volumes[0].Volume})
	if err != nil {
		return none, err
	}
	if f.Promise == nil || f.Promise.Transition != s.Attempt {
		return none, fmt.Errorf("%w: this node gave no promise to attempt %s, or another one later", ErrReportEarly, s.Attempt)
	}
	return *f.Promise, nil
}

// activated reads etcd, and wants the same activation there as s has, and its authority on this disk.
func (v *successorServer) activated(ctx context.Context, s ActivatedSuccessor) error {
	volume := s.Authority.Volumes[0].Volume
	got, err := v.etcd.GetActivation(ctx, volume)
	switch {
	case errors.Is(err, coord.ErrNotFound):
		return fmt.Errorf("%w: it has no activation for the volume", ErrNotActivated)
	case err != nil:
		return fmt.Errorf("%w: %w", ErrActivationUnread, err)
	case !got.Activation.ValidFor(s.Authority.Cluster, volume) || got.Revision <= 0:
		return fmt.Errorf("%w: volume %v: no valid activation", ErrActivationUnread, volume)
	}
	x, a := got.Activation, s.Activation
	if x.Attempt != s.Attempt || x.Authority != hex.EncodeToString(s.Hash[:]) || x.Manifest != hex.EncodeToString(a.Manifest[:]) || uint64(got.Revision) != a.Revision ||
		record.Launch(x.Sequencer) != a.Sequencer || record.Launch(x.Partner) != a.Partner || len(x.Lineage) == 0 || x.Lineage[0] != hex.EncodeToString(s.Predecessor[:]) {
		return fmt.Errorf("%w: it has authority %s of attempt %s at revision %d", ErrNotActivated, x.Authority, x.Attempt, got.Revision)
	}
	files := v.n.takeover.successors
	old, oldHash, err := files.installed()
	if err == nil && oldHash != s.Predecessor { // behind an earlier takeover: the file stays that of the first authority
		var ok bool
		if _, ok, err = files.load(s.Predecessor); err == nil && !ok {
			err = fmt.Errorf("%w: this node has no file of the authority before it", ErrNotSuccessor)
		}
	}
	if err == nil {
		_, err = files.chooseSuccessor(old, oldHash, x)
	}
	return err
}

// inherits makes the view of M4 once more, from the disk of this node. It holds the report's place only for that.
func (v *successorServer) inherits(ctx context.Context, r *serveRun, p record.TransitionPromise) (*succession, error) {
	if lock := &v.n.takeover.reporting; lock.TryLock() {
		lock.Unlock()
	} else {
		r.waitsNow()
	}
	report, done, err := v.n.reportFor(ctx, p) // also: the rights under the old authority are stopped, and what they began is over
	if err != nil {
		return nil, err
	}
	defer done()
	defer func() { report.memory().disk = nil }() // the node goes on to serve, and nobody asks for it again
	k, gone, err := report.inherits(ctx, r.s)
	if err != nil {
		return nil, err
	}
	k.gone = goneOf(report.authority, r.s.Authority, gone)
	return k, nil
}

// goneOf are the nodes that nobody waits for under a, the successor of old: those of gone, and each one that had no copy or has none now. Behind a
// takeover that one had no right, so if it stayed away since, gone names no launch of it. The one that gets a copy by a is such a node.
func goneOf(old, a record.NormalAuthority, gone []record.Launch) []record.UUID {
	out := survey.NoCopy(a)
	for _, node := range a.Volumes[0].Replicas {
		if !slices.Contains(old.Volumes[0].Replicas, node) {
			out = append(out, node)
		}
	}
	for _, l := range gone {
		if !slices.Contains(out, l.Node) && l.Node != a.Sequencer.Node && l.Node != a.OwnerPartner.Node {
			out = append(out, l.Node)
		}
	}
	return out
}

// inherits gives what s names, and the launches that S4 gave up.
func (r *nodeReport) inherits(ctx context.Context, s ActivatedSuccessor) (*succession, []record.Launch, error) {
	b, err := r.pair(ctx, s.Survey)
	if err != nil {
		return nil, nil, err
	}
	if b.sets[0].Reporter() != r.self {
		return nil, nil, errOtherLaunch
	}
	had, err := r.wrote(b, s)
	if err != nil {
		return nil, nil, err
	}
	k, digest, through, err := r.leaves(ctx, b, s, had)
	if err != nil {
		return nil, nil, err
	}
	if digest != s.View || through != s.Through {
		return nil, nil, endsHere("view-differs", fmt.Errorf("the view up to slot %d is %x, and both nodes agreed on %x up to %d", through, digest, s.View, s.Through))
	}
	return k, b.Basis.GivenUp, nil
}

// leaves makes it once more of this disk, with its name and the last slot of the old authority.
func (r *nodeReport) leaves(ctx context.Context, b bothDisks, s ActivatedSuccessor, had record.Hash) (k *succession, digest record.Hash, through uint64, err error) {
	on, err := r.withRuns()
	if err != nil {
		return nil, digest, 0, err
	}
	if on {
		m, err := r.runsUnder(ctx, b, s.Survey, s.Authority, had)
		if err != nil {
			return nil, digest, 0, err
		}
		return &succession{hash: s.Hash, runs: &inheritedRuns{start: m.start, begun: m.start.base > 0 || begunBefore(m.taken)}, limits: r.settings.limits}, nextview.DigestOf(m.says.History, m.says.Ledger), m.says.Through, nil
	}
	view, err := r.viewUnder(ctx, b, s.Survey, s.Authority, had)
	if err != nil {
		return nil, digest, 0, err
	}
	through, _ = view.Through()
	return &succession{hash: s.Hash, view: view, limits: r.settings.limits}, view.Digest(), through, nil
}

// viewUnder makes the view that next begins with once more, if this disk still makes the recovery that has the digest had.
func (r *nodeReport) viewUnder(ctx context.Context, b bothDisks, agreed record.Hash, next record.NormalAuthority, had record.Hash) (*nextview.View, error) {
	x, d, err := r.decides(b, record.ReportChoice{Survey: agreed, Successor: next})
	if err != nil {
		return nil, err
	}
	_, payload, err := x.Recovery(d.Decision().Cut)
	if err == nil && sha256.Sum256(payload) != had {
		err = endsHere("recovery-differs", errors.New("this disk makes another recovery now than the one that it wrote"))
	}
	if err != nil {
		return nil, err
	}
	return r.view(ctx, x, d)
}

// wrote wants the recovery and the manifest of the attempt where s has them in the journal of this launch, and gives the digest of the
// recovery.
func (r *nodeReport) wrote(b bothDisks, s ActivatedSuccessor) (none record.Hash, err error) {
	at, had, err := findOwn(b, r.self, func(p record.NormalRecovery) bool { return p.Authority.Volumes[0].Epoch == r.promise.Epoch })
	if err != nil {
		return none, err
	}
	if at == nil || *at != s.Recovery {
		return none, endsHere("no-recovery", errors.New("the recovery of this attempt is not where the ask says"))
	}
	if hash, err := record.NormalAuthorityHash(had.Authority); err != nil || hash != s.Hash {
		return none, endsHere("recovery-differs", errors.New("the recovery of this attempt is for another authority"))
	}
	at, manifest, err := findOwn(b, r.self, func(p record.TransitionManifest) bool { return p.Transition == s.Attempt })
	if err != nil {
		return none, err
	}
	if at == nil || *at != s.Manifest {
		return none, endsHere("no-manifest", errors.New("the manifest of this attempt is not where the ask says"))
	}
	if hash, err := record.ManifestHash(manifest); err != nil || hash != s.Activation.Manifest {
		return none, endsHere("manifest-differs", errors.New("the manifest of this attempt is another one than etcd activated"))
	}
	payload, err := record.EncodeNormalRecovery(&had)
	return sha256.Sum256(payload), err
}

// enters installs the successor over k and lets this node serve it. The rights, sessions and roles of the old authority have ended
// for good before. etcd is read again, and the grant after it: the look at the disk took long.
func (v *successorServer) enters(ctx context.Context, s ActivatedSuccessor, k *succession) error {
	n := v.n
	n.installMu.Lock()
	defer n.installMu.Unlock()
	if err := n.barred(); err != nil {
		return err
	}
	if err := v.activated(ctx, s); err != nil {
		return err
	}
	l := promise.Lineage{Cluster: s.Authority.Cluster, Generation: s.Authority.RecoveryGeneration, Volume: s.Authority.Volumes[0].Volume}
	switch st, err := n.promises.TryStartup(ctx, l, nil, n.grants); {
	case errors.Is(err, promise.ErrWriting):
		return fmt.Errorf("%w: %w", participant.ErrAsked, err)
	case err != nil:
		return fmt.Errorf("%w: volume %v: %w", ErrPromiseStartup, l.Volume, err)
	case st != promise.StartupReady: // most likely a later attempt has a grant, and this one is over
		return fmt.Errorf("%w: volume %v: state %d", ErrPromiseStartup, l.Volume, st)
	}
	roles := n.repl.roles
	roles.inherited.Store(k)
	n.repl.selfChecked(s.Hash) // 6a: this disk was read whole, and all that is on it is in k
	if err := n.repl.install(ctx, s.Authority); err != nil {
		roles.inherited.Store(nil)
		return err
	}
	_, hash, generation, ok := n.repl.installedAt()
	if !ok || hash != s.Hash {
		return ErrStaleAuthority
	}
	n.takeover.trying(s.Authority) // with transactions a later V1 drops these roles before its place is free, and this node is about this authority then too
	for _, node := range k.gone {  // the takeover proved that its launch stopped; it may come back to keep copies
		n.endpoint.AnyLaunch(node)
	}
	for _, l := range []record.Launch{record.Launch(s.Authority.Sequencer), record.Launch(s.Authority.OwnerPartner)} { // one of them may have come back like that, or was started again in this takeover
		if l.Node != n.repl.local.Node {
			n.endpoint.NamesLaunch(l.Node, l.Incarnation)
		}
	}
	if n.readiness == nil {
		return nil
	}
	return n.repl.ReportReadinessAt(generation, hash, recovery.Status{Closure: s.Authority.Closure, Phase: recovery.Serving})
}
