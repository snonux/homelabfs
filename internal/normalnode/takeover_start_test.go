package normalnode

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/fence"
	"git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/recovery/promise"
	"git.buetow.org/homelabfs/internal/recovery/transition"
	"git.buetow.org/homelabfs/internal/transport"
	"git.buetow.org/homelabfs/internal/vfs"
)

// moodyGrants answers every grant read with err, or with "no grant".
type moodyGrants struct {
	mu    sync.Mutex
	err   error
	reads int
}

func (g *moodyGrants) GetGrant(context.Context, fsapi.UUID) (coord.Allocation, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.reads++
	if g.err != nil {
		return coord.Allocation{}, g.err
	}
	return coord.Allocation{}, coord.ErrNotFound
}

func (g *moodyGrants) say(err error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.err = err
}

func (g *moodyGrants) count() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.reads
}

var (
	errAway   = fmt.Errorf("%w: no leader", coord.ErrUnavailable)
	errDenied = fmt.Errorf("%w: every endpoint refused: %w", coord.ErrUnavailable, coord.RefusedTLS("etcd refuses this node's certificate"))
)

// heldNode is one node's directory over several launches.
type heldNode struct {
	t      *testing.T
	cfg    Config
	grants *moodyGrants
	auth   record.NormalAuthority
	mu     *sync.Mutex // a node that runs asks attemptsOver, which reads auth: change it by change
}

// change sets the authority, or a part of it, that etcd has the attempts over.
func (h *heldNode) change(set func(*record.NormalAuthority)) {
	h.mu.Lock()
	defer h.mu.Unlock()
	set(&h.auth)
}

func newHeldNode(t *testing.T, takeover *TakeoverOptions) *heldNode {
	t.Helper()
	h := &heldNode{t: t, grants: &moodyGrants{}, mu: new(sync.Mutex)}
	h.cfg, _ = setup(t)
	h.cfg.Transport.Network = transport.TCP{}  // setup's checks a first launch only
	h.cfg.Transport.Timeout = 30 * time.Second // as in the daemon: an ask has two thirds of it
	h.cfg.Replication = ReplicationConfig{Enabled: true, AuthorityFile: writeAuthority(t, h.cfg, id(1), 0o600), Promises: &PromiseOptions{Generation: id(11), Grants: h.grants}, Takeover: takeover}
	var ok bool
	var err error
	if h.auth, ok, err = LoadAuthorityFile(h.cfg.Replication.AuthorityFile); err != nil || !ok {
		t.Fatal(ok, err)
	}
	if takeover != nil {
		takeover.Attempts = &attemptsOver{h}
	}
	return h
}

// asker is the controller of every attempt that etcd has in these tests, or it is somebody else's.
var asker = record.Launch{Node: id(3), Incarnation: id(31)}

type askedAttempt struct{}

// ownerStays is in the context of an ask of an attempt that the sequencer leads.
type ownerStays struct{}

// askDoor sends r as the controller of its attempt, which has all volumes reserved meanwhile.
func askDoor(ctx context.Context, d *participant.Door, r participant.Request) (participant.Response, error) {
	return d.Ask(context.WithValue(ctx, askedAttempt{}, r.Key.Attempt), asker, r)
}

// laterAttempt has the counters above those of every other one.
var laterAttempt = id(93)

func countersOf(attempt record.UUID) uint64 {
	if attempt == laterAttempt {
		return 6
	}
	return 5
}

// attemptsOver has every attempt over an authority, at the counters of heldNode.ask.
type attemptsOver struct{ *heldNode }

func (e *attemptsOver) GetAttempt(ctx context.Context, attempt fsapi.UUID) (coord.AttemptRecord, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	hash, err := record.NormalAuthorityHash(e.auth)
	counters := cluster.History{Epoch: countersOf(attempt), CoordinatorTerm: countersOf(attempt)}
	a := coord.Attempt{Attempt: attempt, Controller: coord.Launch{Node: asker.Node, Incarnation: asker.Incarnation}, Trigger: coord.TriggerSequencer, Predecessors: []string{hex.EncodeToString(hash[:])}}
	if by, stays := ctx.Value(ownerStays{}).(transition.Trigger); stays {
		a.Controller, a.Trigger = coord.Launch(e.auth.Sequencer), coord.Trigger(by)
	}
	for _, v := range e.auth.Volumes {
		a.Members = append(a.Members, v.Volume)
		a.Reserved = append(a.Reserved, coord.MemberReservation{Volume: v.Volume, History: counters})
	}
	return coord.AttemptRecord{Attempt: a}, err
}

func (e *attemptsOver) GetReservation(ctx context.Context, v fsapi.UUID) (coord.ReservationRecord, error) {
	attempt, asks := ctx.Value(askedAttempt{}).(record.UUID)
	if !asks {
		return coord.ReservationRecord{}, coord.ErrNotFound
	}
	return coord.ReservationRecord{Reservation: coord.Reservation{Volume: v, Attempt: attempt}}, nil
}

func (h *heldNode) start() *Node {
	h.t.Helper()
	n, err := Start(h.t.Context(), h.cfg)
	if err != nil {
		h.t.Fatal(err)
	}
	h.t.Cleanup(func() { _ = n.Close() })
	return n
}

// held checks that n runs without an authority, for this reason and with this floor, and
// gives nobody a right.
func (h *heldNode) held(n *Node, reason, floor string) Held {
	h.t.Helper()
	got, ok := n.Held()
	if !ok || got.Reason != reason || got.Floor != floor {
		h.t.Fatalf("held %v: %+v, want %s and %s", ok, got, reason, floor)
	}
	if n.Replication().Installed() || permitted(n) || n.Replication().Ready() == nil {
		h.t.Fatal("a held node has an authority or rights")
	}
	if raw, err := n.Replication().Authorizer().Advertise(); err == nil {
		h.t.Fatalf("a held node offers %d bytes", len(raw))
	}
	if s := n.AdminNotInstalled(); s == nil || s.Reason != reason || s.Floor != floor {
		h.t.Fatalf("the status says %+v", s)
	}
	return got
}

func (h *heldNode) promise(epoch uint64) []byte {
	h.t.Helper()
	return h.promiseAt(epoch, h.auth.RegistryRevision)
}

func (h *heldNode) promiseAt(epoch, revision uint64) []byte {
	h.t.Helper()
	return h.promiseOf(id(90), epoch, revision)
}

func (h *heldNode) promiseOf(attempt record.UUID, epoch, revision uint64) []byte {
	h.t.Helper()
	hash, err := record.NormalAuthorityHash(h.auth)
	if err != nil {
		h.t.Fatal(err)
	}
	raw, err := record.EncodeTransitionPromise(record.TransitionPromise{Transition: attempt, PredecessorAuthority: hash, RegistryRevision: revision, Epoch: epoch, Term: epoch,
		Exclusions: []record.NormalRef{{Stream: record.OriginStream{Cluster: id(1), Volume: id(13), Generation: id(14), Configuration: id(15), Epoch: 1, Origin: id(3), Journal: id(6)},
			Sequence: 1, Creator: record.Launch{Node: id(3), Incarnation: id(30)}, Kind: record.NormalCloseKind, SHA256: record.Hash{2}}}})
	if err != nil {
		h.t.Fatal(err)
	}
	return raw
}

// Etcd away, denied, away again, back: the node waits by name, says since when and with
// which last error, keeps the name until a read is answered, and then installs.
func TestHeldWhileEtcdIsAway(t *testing.T) {
	h := newHeldNode(t, &TakeoverOptions{Pause: time.Nanosecond})
	h.grants.say(errAway)
	before := time.Now()
	n := h.start()
	first := h.held(n, HeldStartupFloor, FloorWaiting)
	if first.WaitingSince.Before(before) || !errors.Is(first.LastRead, errAway) || !errors.Is(first.Err, ErrPromiseStartup) || !strings.Contains(first.WaitingSince.String(), "m=") {
		t.Fatalf("%+v", first)
	}
	again := func(err error, floor string) Held {
		t.Helper()
		h.grants.say(err)
		if ok, e := n.InstallAuthority(); ok || !errors.Is(e, ErrPromiseStartup) || !errors.Is(e, err) || !strings.Contains(e.Error(), floor) {
			t.Fatalf("%v: installed %v, %v", err, ok, e)
		}
		now := h.held(n, HeldStartupFloor, floor)
		if now.Since != first.Since || now.WaitingSince != first.WaitingSince || !errors.Is(now.LastRead, err) {
			t.Fatalf("the wait began anew: %+v, first %+v", now, first)
		}
		return now
	}
	again(errDenied, FloorDenied)
	again(errAway, FloorDenied) // nobody answered
	again(errors.New("damaged"), FloorUnreadable)
	time.Sleep(time.Until(first.WaitingSince.Add(1100 * time.Millisecond)))
	if s := n.AdminNotInstalled(); s.WaitingSeconds < 1 || s.WaitingSince == "" || s.LastError != "damaged" {
		t.Fatalf("the status says %+v", s)
	}
	h.grants.say(nil)
	if ok, err := n.InstallAuthority(); !ok || err != nil {
		t.Fatalf("etcd is back: %v %v", ok, err)
	}
	if _, held := n.Held(); held || n.AdminNotInstalled() != nil || !permitted(n) {
		t.Fatal("installed and still held")
	}
}

// Between two reads there is a pause, and the state stays.
func TestHeldNodeAsksWithAPause(t *testing.T) {
	h := newHeldNode(t, &TakeoverOptions{Pause: time.Hour})
	h.grants.say(errAway)
	n := h.start()
	for range 3 {
		if ok, err := n.InstallAuthority(); ok || !errors.Is(err, errAway) {
			t.Fatal(ok, err)
		}
	}
	h.held(n, HeldStartupFloor, FloorWaiting)
	if got := h.grants.count(); got != 1 {
		t.Fatalf("%d reads in one pause", got)
	}
}

// After C1 the floor closes the node's own authority. Without the option the next start
// fails, as before. With it the node starts, also while etcd is away, installs nothing, and
// completes its floor when etcd answers. What it answered, the next launch hands on.
func TestHeldAfterPromise(t *testing.T) {
	h := newHeldNode(t, &TakeoverOptions{Pause: time.Nanosecond})
	n := h.start()
	p, err := record.DecodeTransitionPromise(h.promise(5))
	if err != nil {
		t.Fatal(err)
	}
	if r, err := n.Promises().Promise(t.Context(), h.auth, p, h.grants); err != nil || r.Outcome != promise.Accepted {
		t.Fatal(r, err)
	}
	if err := n.Close(); err != nil {
		t.Fatal(err)
	}

	off := h.cfg
	off.Replication.Takeover = nil
	if n, err := Start(t.Context(), off); !errors.Is(err, promise.ErrClosed) {
		if err == nil {
			_ = n.Close()
		}
		t.Fatalf("without the option the start gave %v", err)
	}

	h.grants.say(errAway)
	n = h.start()
	if got := h.held(n, HeldClosed, FloorWaiting); !errors.Is(got.Err, promise.ErrClosed) || !errors.Is(got.LastRead, errAway) {
		t.Fatalf("%+v", got)
	}
	ask := h.ask(n, participant.StepPromise)
	if _, err := askDoor(t.Context(), h.steps(n), ask); !errors.Is(err, promise.ErrIncomplete) {
		t.Fatalf("a promise without the startup floor: %v", err)
	}
	h.grants.say(nil)
	if ok, err := n.InstallAuthority(); ok || !errors.Is(err, promise.ErrClosed) {
		t.Fatalf("installed a closed authority: %v, %v", ok, err)
	}
	if got := h.held(n, HeldClosed, FloorComplete); !got.WaitingSince.IsZero() || got.LastRead != nil {
		t.Fatalf("still waits: %+v", got)
	}
	reads := h.grants.count()
	if ok, err := n.InstallAuthority(); ok || !errors.Is(err, promise.ErrClosed) || h.grants.count() != reads {
		t.Fatalf("no grant opens it, and yet: %v, %v, %d reads", ok, err, h.grants.count()-reads)
	}
	answer, err := askDoor(t.Context(), h.steps(n), ask)
	if err != nil {
		t.Fatal(err)
	}
	if err := n.Close(); err != nil {
		t.Fatal(err)
	}

	h.grants.say(errAway)
	n = h.start()
	h.held(n, HeldClosed, FloorWaiting)
	handed, err := askDoor(t.Context(), h.steps(n), ask)
	if err != nil || !bytes.Equal(handed.Answer, answer.Answer) || handed.By == answer.By || len(n.BlockedAttempts()) != 0 {
		t.Fatalf("the next launch: %+v, %v", handed, err)
	}
	// Without role state there is no journal that could be asked, and no guess about it.
	if _, err := askDoor(t.Context(), h.steps(n), h.ask(n, participant.StepPreserve)); !errors.Is(err, errNoLedger) {
		t.Fatalf("D4: %v", err)
	}
}

func (h *heldNode) steps(n *Node) *participant.Door {
	h.t.Helper()
	n.takeover.mu.Lock()
	defer n.takeover.mu.Unlock()
	if n.takeover.known == (record.Hash{}) {
		h.t.Fatal("the node does not know its closure")
	}
	return n.takeover.door
}

func (h *heldNode) ask(n *Node, step uint16) participant.Request {
	h.t.Helper()
	hash, err := record.NormalAuthorityHash(h.auth)
	if err != nil {
		h.t.Fatal(err)
	}
	c := participant.Close{Predecessor: hash}
	attempt := id(92)
	if step == participant.StepPromise || step == participant.StepRights {
		c.Promise, attempt = h.promise(5), id(90)
	}
	launch := n.Identity()
	return participant.Request{Cluster: id(1), Key: transition.Key{Attempt: attempt, Code: step, Instance: id(2)},
		To: record.Launch{Node: launch.Node, Incarnation: launch.Incarnation}, Trigger: 1, Closes: []participant.Close{c}}
}

// A disk with data of another authority holds the node too, and its floor is completed all
// the same: it has to be able to take the promise that ends this.
func TestHeldOverEarlierData(t *testing.T) {
	h := newHeldNode(t, &TakeoverOptions{Pause: time.Nanosecond})
	file := h.cfg.Replication.AuthorityFile
	h.cfg.Replication.AuthorityFile = filepath.Join(t.TempDir(), "none")
	n := h.start()
	h.held(n, HeldNoAuthority, FloorUnknown)
	if ok, err := n.InstallAuthority(); ok || err != nil {
		t.Fatal(ok, err)
	}
	journal, err := vfs.NewOS(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = journal.Close() })
	if err := journal.Mkdir(t.Context(), "strange", 0o700); err != nil {
		t.Fatal(err)
	}
	if err := vfs.PublishFile(t.Context(), journal, "strange/x.tmp", "strange/x", []byte("data"), nil); err != nil {
		t.Fatal(err)
	}
	n.journal, n.authorityFile = journal, file
	if ok, err := n.InstallAuthority(); ok || !errors.Is(err, ErrEarlierData) {
		t.Fatal(ok, err)
	}
	h.held(n, HeldEarlierData, FloorComplete)
	n.authorityFile = filepath.Dir(file) // no file that can be read
	if ok, err := n.InstallAuthority(); ok || err == nil {
		t.Fatal(ok, err)
	}
	h.held(n, HeldFile, FloorComplete)
}

// The rights that a held node knows admit nothing, whatever its floor says.
func TestHeldRightsAdmitNothing(t *testing.T) {
	h := newHeldNode(t, &TakeoverOptions{Pause: time.Nanosecond})
	h.grants.say(errAway)
	n := h.start()
	hash, err := record.NormalAuthorityHash(h.auth)
	if err != nil {
		t.Fatal(err)
	}
	launch := n.Identity()
	keys := participant.Rights(h.auth, hash, record.Launch{Node: launch.Node, Incarnation: launch.Incarnation})
	if len(keys) != 1 || keys[0].Kind != fence.OriginChoice {
		t.Fatalf("rights of a later launch: %v", keys)
	}
	right, err := fence.NewParticipant(fence.ParticipantConfig{Domain: fence.Domain{Key: keys[0]}, Predecessor: h.auth, Store: n.Promises()})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := right.Admit(); !errors.Is(err, fence.ErrGated) {
		t.Fatalf("admitted: %v", err)
	}
}

// Without the option nothing of it is there, and the option needs the floor.
func TestNoTakeoverStartByDefault(t *testing.T) {
	h := newHeldNode(t, nil)
	h.grants.say(errAway)
	n := h.start()
	if _, held := n.Held(); held || n.AdminNotInstalled() != nil || n.BlockedAttempts() != nil {
		t.Fatal("held without the option")
	}
	if ok, err := n.InstallAuthority(); ok || !errors.Is(err, ErrPromiseStartup) {
		t.Fatal(ok, err)
	}
	if _, err := os.Lstat(filepath.Join(h.cfg.ControlDir, participant.Directory)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("an answer store without the option: %v", err)
	}
	h = newHeldNode(t, &TakeoverOptions{})
	h.cfg.Replication.Promises = nil
	if n, err := Start(t.Context(), h.cfg); err == nil {
		_ = n.Close()
		t.Fatal("started without the promise floor")
	}
}

// A promise that comes after the looks and before the install holds the node as well: the
// start does not fail for it.
func TestHeldByAPromiseInBetween(t *testing.T) {
	h := newHeldNode(t, &TakeoverOptions{Pause: time.Nanosecond})
	h.grants.say(errAway)
	n := h.start()
	p, err := record.DecodeTransitionPromise(h.promise(5))
	if err != nil {
		t.Fatal(err)
	}
	h.grants.say(nil)
	n.repl.earlier = func(ctx context.Context, a record.NormalAuthority) error { // the last look of Install
		_, err := n.Promises().Promise(ctx, a, p, h.grants)
		return err
	}
	held, err := n.installOrHold(t.Context(), h.auth)
	if !held || !errors.Is(err, promise.ErrClosed) {
		t.Fatalf("held %v: %v", held, err)
	}
	h.held(n, HeldClosed, FloorComplete)
}

// What held the node beside its floor goes away within the pause: it installs at once, but
// not without a grant read of now.
func TestHeldNodeInstallsAfterAFreshRead(t *testing.T) {
	h := newHeldNode(t, &TakeoverOptions{Pause: time.Hour})
	file := h.cfg.Replication.AuthorityFile
	h.cfg.Replication.AuthorityFile = filepath.Join(t.TempDir(), "none")
	n := h.start()
	journal, err := vfs.NewOS(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = journal.Close() })
	hash, err := record.NormalAuthorityHash(h.auth)
	if err != nil {
		t.Fatal(err)
	}
	n.authorityFile, n.journal = file, journal
	n.earlier = earlierFinding{hash: hash, err: ErrEarlierData}
	for range 2 {
		if ok, err := n.InstallAuthority(); ok || !errors.Is(err, ErrEarlierData) || h.grants.count() != 1 {
			t.Fatalf("%v, %v, %d reads", ok, err, h.grants.count())
		}
	}
	n.earlier = earlierFinding{}
	if ok, err := n.InstallAuthority(); !ok || err != nil || h.grants.count() != 2 {
		t.Fatalf("%v, %v, %d reads", ok, err, h.grants.count())
	}
}

// volumeGrants answers per volume with an error, or with "no grant", and counts the reads.
type volumeGrants struct {
	err   map[fsapi.UUID]error
	reads map[fsapi.UUID]int
}

func (g *volumeGrants) GetGrant(_ context.Context, v fsapi.UUID) (coord.Allocation, error) {
	g.reads[v]++
	if err := g.err[v]; err != nil {
		return coord.Allocation{}, err
	}
	return coord.Allocation{}, coord.ErrNotFound
}

// The floor of a node is that of its worst volume. A name stays also in a pass that did not come
// to its volume, and a wait of one volume ends the pass.
func TestHeldTellsTheWorstVolume(t *testing.T) {
	damaged, denied := errors.New("damaged"), fmt.Errorf("%w: no permission", coord.ErrDenied)
	g := &volumeGrants{err: map[fsapi.UUID]error{id(13): damaged, id(23): denied}, reads: map[fsapi.UUID]int{}}
	h := twoVolumes(t, nil)
	h.cfg.Replication.Promises.Grants = g
	n := h.start()
	first := h.held(n, HeldStartupFloor, FloorDenied)
	if !errors.Is(first.Err, denied) || !strings.Contains(first.Err.Error(), id(23).String()) {
		t.Fatalf("%+v", first)
	}
	again := func(one, two error, floor string, last error) {
		t.Helper()
		g.err[id(13)], g.err[id(23)] = one, two
		if ok, err := n.InstallAuthority(); ok || !errors.Is(err, last) {
			t.Fatal(ok, err)
		}
		if now := h.held(n, HeldStartupFloor, floor); now.WaitingSince != first.WaitingSince || !errors.Is(now.LastRead, last) {
			t.Fatalf("%+v", now)
		}
	}
	again(errAway, nil, FloorDenied, errAway)
	if g.reads[id(13)] != 2 || g.reads[id(23)] != 1 {
		t.Fatalf("reads %v", g.reads)
	}
	again(damaged, nil, FloorUnreadable, damaged)
	again(damaged, denied, FloorDenied, denied) // volume 23 was complete
	again(errAway, nil, FloorDenied, errAway)
	again(damaged, nil, FloorUnreadable, damaged)
	again(nil, errAway, FloorWaiting, errAway)
	g.err = nil
	if ok, err := n.InstallAuthority(); !ok || err != nil {
		t.Fatal(ok, err)
	}
}

// C24. What a promise may not exceed is the registry that the node has now, also after a new one was
// installed, and not the revision of its authority.
func TestStepsKnowTheRegistryOfTheNode(t *testing.T) {
	h := newHeldNode(t, &TakeoverOptions{Pause: time.Nanosecond})
	h.grants.say(errAway)
	n := h.start()
	own := h.cfg.Loader.(loader).cfg.Revision
	ask := func(above uint64) error {
		r := h.ask(n, participant.StepPromise)
		p, err := record.DecodeTransitionPromise(r.Closes[0].Promise)
		if err != nil {
			t.Fatal(err)
		}
		p.RegistryRevision += above
		if r.Closes[0].Promise, err = record.EncodeTransitionPromise(p); err != nil {
			t.Fatal(err)
		}
		_, err = askDoor(t.Context(), h.steps(n), r)
		return err
	}
	if own != h.auth.RegistryRevision {
		t.Fatalf("the registry is at %d and the authority at %d", own, h.auth.RegistryRevision)
	}
	var why *participant.RevisionAhead
	if err := ask(1); !errors.As(err, &why) || why.Own != own || why.Promise != own+1 {
		t.Fatalf("a promise above the registry: %v", err)
	}
	next := h.cfg.Loader.(loader)
	next.cfg.Revision++
	raised, err := cluster.Load(t.Context(), next)
	if err != nil {
		t.Fatal(err)
	}
	if err := n.endpoint.InstallRegistry(raised); err != nil {
		t.Fatal(err)
	}
	if err := ask(2); !errors.As(err, &why) || why.Own != own+1 {
		t.Fatalf("a promise above the raised registry: %v", err)
	}
	if err := ask(1); errors.As(err, &why) {
		t.Fatalf("a promise at the raised registry: %v", err)
	}
}
