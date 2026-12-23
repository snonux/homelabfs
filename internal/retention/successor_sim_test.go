package retention_test

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/retention"
)

// Simulation of the five rules for a successor beside a cut-off node (task hb5;
// docs/spec/Checkpoints-W3-lease-holder.md). C trims its own stream or its copy
// of A's stream with the real retention.Trim. At one step C is cut off; A goes
// on, or A and B restart under a successor authority, and at once begin work that
// needs frames of C's stream. At a later step C comes back, or loses its power.
//
// The lease, the successor and its reads are models of what the rules say. No
// daemon has them. The oracle knows none of the rules: whatever a node decided to
// read from C's stream must be there, and whatever it decided to take from its
// archive must be readable there.

const simIntents = "origin-reclaim-v3"

// rule names one part of a rule that a test can undo.
type rule string

const (
	ruleArchive      rule = "1: the archive is on every replica"
	ruleConfirmed    rule = "2: every replica confirmed the release"
	ruleSameAuth     rule = "2: a confirmation counts only in the lease's authority"
	ruleReleases     rule = "3: a successor reads the releases first"
	ruleTrimmedCopy  rule = "3: a trimmed copy has lost releases"
	ruleRemember     rule = "4: A forgets no grant"
	ruleNoWait       rule = "4: A does not wait for C"
	ruleResync       rule = "5: a node without copies or archive is no replica"
	ruleResyncedGone rule = "5: a resynced node counts its archive as gone at C"
)

// scene is what happens on A's side once C is cut off.
type scene struct {
	name       string
	goOn       bool // same authority, same lifetimes
	powerA     bool // else a kill only
	powerB     bool
	newA, newB bool // the disk is replaced by an empty one
}

type simWorld struct {
	undone  rule
	scene   scene
	nodes   []*simNode // A, B, C
	target  record.OriginStream
	digest  record.Hash
	early   bool // C uses only confirmations from before its lease, as the daemon does today
	leases  byte
	leased  bool // A has given a lease that has not come back
	linked  bool
	dead    bool // C has no power
	armed   bool
	steps   int
	cutAt   int
	backAt  int
	power   bool // C comes back after a power cut
	stop    context.CancelFunc
	known   map[string]uint64 // C's memory: what each replica confirmed of C's stream
	checked map[string]uint64 // archive prefixes read back already
	bad     error             // the first violation
	missing uint64            // highest frame that C has let go
	late    bool              // C let a frame go after the others had begun
}

var (
	errSimCut     = errors.New("no connection")
	errSimDead    = errors.New("no power")
	errSimRefused = errors.New("lease refused")
)

func (w *simWorld) a() *simNode { return w.nodes[0] }
func (w *simWorld) b() *simNode { return w.nodes[1] }
func (w *simWorld) c() *simNode { return w.nodes[2] }

// keeps reports whether rule r holds in this world.
func (w *simWorld) keeps(r rule) bool { return w.undone != r }

func (w *simWorld) fail(format string, a ...any) {
	if w.bad == nil {
		w.bad = fmt.Errorf("step %d: "+format, append([]any{w.steps}, a...)...)
	}
}

// newSimWorld has three converged nodes, and a checkpoint whose archive covers
// the first two instances of the target stream.
func newSimWorld(copyOfA bool, undone rule) (*simWorld, error) {
	w := &simWorld{undone: undone, linked: true, stop: func() {}, known: map[string]uint64{}, checked: map[string]uint64{}}
	for i := range simNames {
		var wrap func(segment.Backend) segment.Backend
		if i == 2 {
			wrap = func(b segment.Backend) segment.Backend { return stepDisk{b, w.diskStep} }
		}
		n, err := newSimNode(i, wrap)
		if err != nil {
			return nil, err
		}
		w.nodes = append(w.nodes, n)
	}
	w.target = w.c().stream
	if copyOfA {
		w.target = w.a().stream
	}
	for _, n := range w.nodes {
		if err := n.write(simWrites); err != nil {
			return nil, err
		}
	}
	if copyOfA {
		if _, err := w.c().take(w.a()); err != nil {
			return nil, err
		}
	}
	if err := w.deliver(); err != nil {
		return nil, err
	}
	if err := w.distribute(w.target); err != nil {
		return nil, err
	}
	return w, w.bad
}

// distribute makes a checkpoint at A and brings it to the other nodes.
func (w *simWorld) distribute(streams ...record.OriginStream) error {
	if err := w.a().capture(streams...); err != nil {
		return err
	}
	c, _, err := w.a().store.Current()
	if err != nil {
		return err
	}
	w.digest = c.Digest
	if err := w.c().fetch(w.a()); err != nil {
		return err
	}
	if !w.keeps(ruleArchive) {
		return nil
	}
	return w.b().fetch(w.a())
}

// step is one step of C: a change of its disk or a message. The cut and the
// return happen between two of them.
func (w *simWorld) step() {
	if !w.armed {
		return
	}
	w.steps++
	if w.steps == w.cutAt {
		w.cut()
	}
	if w.steps == w.backAt {
		w.back()
	}
	w.check()
}

func (w *simWorld) diskStep() error {
	w.step()
	if w.dead {
		return errSimDead
	}
	return nil
}

// cut ends C's connections. The others do not wait for it.
func (w *simWorld) cut() {
	w.linked = false
	if w.keeps(ruleNoWait) {
		w.leased = false
	}
	if w.leased {
		w.fail("blocked: a node that is cut off holds the lease, so nothing can begin")
		return
	}
	if !w.keeps(ruleRemember) {
		w.a().granted = nil
	}
	s := w.scene
	if s.goOn { // only A begins work without a successor
		w.begin(w.a())
		return
	}
	w.renew(w.a(), s.powerA, s.newA)
	w.renew(w.b(), s.powerB, s.newB)
	w.begin(w.a())
	w.begin(w.b())
}

// renew restarts n under the successor authority.
func (w *simWorld) renew(n *simNode, power, disk bool) {
	n.authority++
	delete(w.checked, n.name)
	if !disk {
		if err := n.restart(power); err != nil {
			w.fail("restart of %s: %v", n.name, err)
		}
		return
	}
	n.member, n.granted = false, nil
	n.launch.Incarnation[7]++
	n.stream.Journal[7]++
	if err := n.newDisk(nil); err != nil {
		w.fail("new disk of %s: %v", n.name, err)
	}
}

// begin is a capture and a snapshot set at n: both need every frame of the
// target. n decides which of them C may no longer have.
func (w *simWorld) begin(n *simNode) {
	if w.bad != nil {
		return
	}
	if !n.member {
		if w.keeps(ruleResync) {
			from := w.a()
			if n == from {
				from = w.b()
			}
			if err := n.fetch(from); err != nil {
				w.fail("resync of %s: %v", n.name, err)
				return
			}
			n.resynced = true
		} else {
			n.member = true
		}
	}
	gone, err := w.gone(n)
	if err != nil {
		w.fail("%s reads the releases: %v", n.name, err)
		return
	}
	n.need = &simNeed{from: gone + 1}
	if gone > 0 {
		if err := n.store.VerifyArchive(context.Background(), w.target, 1, gone); err != nil {
			w.fail("lost: %s takes frames to %d from its archive: %v", n.name, gone, err)
		}
	}
}

// gone is the last frame of the target that n must count as gone at C.
func (w *simWorld) gone(n *simNode) (uint64, error) {
	out := n.granted[w.target]
	if n.resynced && w.keeps(ruleResyncedGone) {
		out = max(out, n.archived(w.target))
	}
	if !w.keeps(ruleReleases) || n.rcv.Status(w.c().stream).Through == 0 {
		return out, nil
	}
	src, err := n.source(w.c().stream)
	if err != nil {
		return 0, err
	}
	frames, err := simRead(src)
	if err != nil {
		return 0, err
	}
	for _, f := range frames {
		r, err := record.DecodeNormal(f.raw)
		if err != nil {
			return 0, err
		}
		if p, ok := r.Payload.(record.SourceRelease); ok && p.Stream == w.target {
			out = max(out, p.Through)
		}
	}
	if w.keeps(ruleTrimmedCopy) && len(src.Anchors()) > 0 {
		out = max(out, n.archived(w.target))
	}
	return out, nil
}

// back is C's return. Under another authority it must install that one, which
// ends its pass; in the same one its pass goes on.
func (w *simWorld) back() {
	switch {
	case w.power:
		w.dead = true
		w.stop()
	case w.a().authority != w.c().authority && w.keeps(ruleSameAuth):
		w.stop()
	default:
		w.linked = true
	}
}

// deliver sends C's stream to the others, who confirm it.
func (w *simWorld) deliver() error {
	for _, n := range w.nodes[:2] {
		w.step()
		if !w.linked || w.dead {
			return errSimCut
		}
		if !n.member {
			continue
		}
		through, err := n.take(w.c())
		if err != nil {
			return err
		}
		w.step()
		if !w.linked || w.dead {
			return errSimCut // confirmed, but C never hears of it
		}
		w.known[n.name] = max(w.known[n.name], through)
	}
	return nil
}

func (w *simWorld) undischarged(release record.NormalRef) (out []record.Launch) {
	for _, n := range w.nodes[:2] {
		if w.known[n.name] < release.Sequence {
			out = append(out, n.launch)
		}
	}
	return out
}

// check is the oracle. Everything a node counts on in C's stream is there, and
// what C has let go is in the archive of every node that kept its disk.
func (w *simWorld) check() {
	dir := segment.OriginDirectory(w.target)
	if w.target != w.c().stream {
		dir = strings.Replace(dir, "origin-v3", "replica-v3", 1)
	}
	for seq := uint64(1); seq <= simWrites && w.bad == nil; seq++ {
		if _, err := w.c().disk.Stat(context.Background(), fmt.Sprintf("%s/s%020d.hfsn", dir, seq)); err == nil {
			continue
		}
		if seq > w.missing {
			w.missing = seq
			w.late = w.late || w.a().need != nil
		}
		for _, n := range w.nodes[:2] {
			if n.need != nil && seq >= n.need.from {
				w.fail("lost: %s counts on frame %d at C (from %d on)", n.name, seq, n.need.from)
			}
		}
	}
	for _, n := range w.nodes[:2] {
		if w.bad != nil || !n.member || w.checked[n.name] >= w.missing {
			continue
		}
		if err := n.store.VerifyArchive(context.Background(), w.target, 1, w.missing); err != nil {
			w.fail("lost: frame %d is gone at C and not in the archive of %s: %v", w.missing, n.name, err)
		}
		w.checked[n.name] = w.missing
	}
}

// Acquire is the lease: each replica says that it holds the archive, then A
// grants up to the lowest pin. It implements retention.Leaser for C.
func (w *simWorld) Acquire(context.Context, record.UUID) (retention.Lease, error) {
	through := uint64(simSealed)
	for _, n := range w.nodes[:2] {
		w.step()
		if !w.linked || w.dead {
			return nil, errSimCut
		}
		if !n.member {
			return nil, fmt.Errorf("%w: %s is no replica yet", errSimRefused, n.name)
		}
		if w.keeps(ruleArchive) {
			if err := n.store.VerifyArchive(context.Background(), w.target, 1, simSealed); err != nil {
				return nil, fmt.Errorf("%w: %w", errSimRefused, err)
			}
		}
	}
	floors := make([]record.CategoryFloor, record.RetentionCategories)
	for i := range floors {
		floors[i] = record.CategoryFloor{Category: uint16(i + 1), State: record.FloorNone}
	}
	for _, n := range w.nodes[:2] {
		if n.need != nil && n.need.from <= through {
			through = n.need.from - 1
			floors[record.CategorySnapshot-1] = record.CategoryFloor{Category: record.CategorySnapshot, State: record.FloorAt, Floor: n.need.from}
		}
	}
	if w.a().granted == nil {
		w.a().granted = map[record.OriginStream]uint64{}
	}
	w.a().granted[w.target] = max(w.a().granted[w.target], through)
	w.leased = true
	w.leases++
	w.step()
	if w.dead {
		return nil, errSimDead
	}
	return simLease{w, retention.Grant{Lease: simID(100 + w.leases), Authority: record.Hash{1}, Checkpoint: w.digest,
		Streams: []retention.StreamGrant{{Stream: w.target, Checkpoint: simSealed, Floors: floors}}}}, nil
}

type simLease struct {
	w *simWorld
	g retention.Grant
}

func (l simLease) Grant() retention.Grant { return l.g }

func (l simLease) Release() error {
	l.w.step()
	if l.w.linked && !l.w.dead {
		l.w.leased = false
	}
	return nil
}

// discharge answers whether every replica has the release frame. Unless early,
// C waits for it under its lease, also while it is cut off.
func (w *simWorld) discharge(ctx context.Context, release record.NormalRef) ([]record.Launch, error) {
	if !w.keeps(ruleConfirmed) {
		return nil, nil
	}
	for range 40 {
		if w.early || len(w.undischarged(release)) == 0 {
			break
		}
		if err := w.deliver(); err != nil && !errors.Is(err, errSimCut) {
			return nil, err
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}
	return w.undischarged(release), nil
}

// pass is one trim at C, with the reopen that follows it.
func (w *simWorld) pass() error {
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	w.stop = stop
	c := w.c()
	cfg := retention.TrimConfig{Self: c.launch, Own: c.own, OwnStream: c.stream, Target: c.own, TargetStream: w.target, Backend: c.b,
		Intents: c.b, IntentDir: simIntents, Leases: w, Discharge: retention.DischargeFunc(w.discharge), Through: simSealed}
	if w.target == c.stream {
		res, err := retention.Trim(ctx, cfg)
		if res.Changed && !w.dead {
			err = errors.Join(err, c.own.Reopen(context.Background()))
		}
		return err
	}
	if _, err := c.confirm(w.target); err != nil {
		return err
	}
	return c.rcv.TrimCopy(ctx, w.target, func(src *segment.OriginSource, copies segment.Backend) (bool, error) {
		cfg.Target, cfg.Backend = src, copies
		res, err := retention.Trim(ctx, cfg)
		return res.Changed, err
	})
}

// run is C's life: deliver and trim, be cut off and come back, and go on until
// nothing more can go.
func (w *simWorld) run() {
	w.armed = true
	for range 3 {
		w.round()
	}
	for w.steps < max(w.cutAt, w.backAt) && w.cutAt > 0 && w.bad == nil {
		w.step()
	}
	w.rejoin()
	for range 3 {
		w.round()
	}
}

func (w *simWorld) round() {
	if w.bad != nil {
		return
	}
	err := w.deliver()
	if err == nil || errors.Is(err, errSimCut) {
		err = errors.Join(err, w.pass())
	}
	if w.bad == nil && w.unexpected(err) {
		w.fail("a round of C: %v", err)
	}
	if w.dead || w.steps >= w.backAt && !w.linked && w.cutAt > 0 {
		w.rejoin()
	}
}

// unexpected reports an error that no cut, refusal or power loss explains.
func (w *simWorld) unexpected(err error) bool {
	if err == nil || w.dead {
		return false
	}
	for _, known := range []error{errSimCut, errSimRefused, context.Canceled, retention.ErrNotDischarged} {
		if errors.Is(err, known) {
			return false
		}
	}
	return true
}

// rejoin ends C's isolation: a new lifetime after a power cut, and the authority
// that the others have.
func (w *simWorld) rejoin() {
	if w.bad != nil {
		return
	}
	if w.dead {
		w.dead, w.armed = false, false
		w.known = map[string]uint64{}
		if err := w.c().restart(true); err != nil {
			w.fail("restart of C: %v", err)
		}
		w.armed = true
	}
	w.c().authority = w.a().authority
	w.linked = true
}

// finish ends the work of the others. Then C can trim everything.
func (w *simWorld) finish() {
	for _, n := range w.nodes {
		n.need = nil
	}
	for range 3 {
		w.round()
	}
	// A new disk stops the trims for good here: a resync of the copies is not
	// simulated. Without rule 5 nobody knows that it is new.
	if replicas := w.a().member && w.b().member && w.keeps(ruleResync); w.bad == nil && replicas && w.missing != simSealed {
		w.fail("stuck: C has let go %d of %d frames", w.missing, simSealed)
	}
}
