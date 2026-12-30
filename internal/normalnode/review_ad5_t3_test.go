package normalnode

// Review of ad5, T3 (docs/reviews/REVIEW-ad5-t3.md). A test with Shows in its name passes while the
// finding is there: its cure turns it round.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/checkpoint/closurestore"
	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/recovery/transition"
	"git.buetow.org/homelabfs/internal/vfs"
)

// reviewT3Disk runs look before each open, and notes everything that is no read.
type reviewT3Disk struct {
	segment.Backend
	look   func(name string) error
	mu     sync.Mutex
	writes []string
}

func (d *reviewT3Disk) wrote(what, name string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.writes = append(d.writes, what+" "+name)
}

func (d *reviewT3Disk) Open(ctx context.Context, name string, flag int, perm fs.FileMode) (vfs.File, error) {
	if flag != os.O_RDONLY {
		d.wrote("open", name)
	}
	if d.look != nil {
		if err := d.look(name); err != nil {
			return nil, err
		}
	}
	return d.Backend.Open(ctx, name, flag, perm)
}

func (d *reviewT3Disk) Rename(ctx context.Context, a, b string) error {
	d.wrote("rename", a)
	return d.Backend.Rename(ctx, a, b)
}

func (d *reviewT3Disk) Unlink(ctx context.Context, name string) error {
	d.wrote("unlink", name)
	return d.Backend.Unlink(ctx, name)
}

func (d *reviewT3Disk) Mkdir(ctx context.Context, name string, perm fs.FileMode) error {
	d.wrote("mkdir", name)
	return d.Backend.Mkdir(ctx, name, perm)
}

func (d *reviewT3Disk) SyncDir(ctx context.Context, name string) error {
	d.wrote("syncdir", name)
	return d.Backend.SyncDir(ctx, name)
}

// reviewT3Stream is a journal of node 2 with one slot, read through disk.
func reviewT3Stream(t *testing.T, f planFacts, look func(string) error) planStream {
	t.Helper()
	sim, err := vfs.NewSimulator(vfs.Config{})
	if err != nil {
		t.Fatal(err)
	}
	disk := &reviewT3Disk{Backend: sim}
	v := f.authority.Volumes[0]
	stream := record.OriginStream{Cluster: f.authority.Cluster, Volume: v.Volume, Generation: v.Generation, Configuration: v.Configuration, Epoch: 1, Origin: planID(2), Journal: planID(40)}
	j, err := NewSharedJournals(disk, segment.OriginLimits{Instance: segment.Limits{Segments: 8, Bytes: 1 << 20}}).Journal(t.Context(), stream)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := record.EncodeNormal(record.NormalRecord{Stream: stream, Sequence: 1, Operation: planID(42), Creator: f.self, Payload: record.OriginOpen{Segment: planID(41), MaximumBytes: 1024}})
	if err == nil {
		_, err = j.Append(t.Context(), raw)
	}
	if err != nil {
		t.Fatal(err)
	}
	disk.look = look
	return planStream{stream: stream, src: j.OriginSource}
}

// Finding 1. A disk that fails takes its time: the read of a frame ends with an error of the disk after
// the time of the plan. It is a block like the same error in time, and it is named.
func TestReviewT3ALateDiskErrorIsNamed(t *testing.T) {
	f := planGood(t)
	eio := &fs.PathError{Op: "read", Path: "frame", Err: syscall.EIO}
	s := reviewT3Stream(t, f, func(string) error { time.Sleep(60 * time.Millisecond); return eio })
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	f.disk.streams = []planStream{s}
	f.disk.readAll(ctx, f.hash)
	p := f.plan(time.Now())
	if !errors.Is(f.disk.streams[0].err, syscall.EIO) || f.disk.onlyLate() || !slices.Equal(planNames(p.Blocks), []string{BlockDiscovery}) {
		t.Fatalf("%s %+v", p.Verdict, p.Blocks)
	}
	if !strings.Contains(p.Blocks[0].Reason, "input/output") {
		t.Fatalf("the plan does not name the error: %+v", p.Blocks)
	}
	for _, c := range []struct {
		err  error
		late bool
	}{{context.Canceled, true}, {fmt.Errorf("x: %w", context.DeadlineExceeded), true}, {errors.Join(context.Canceled, eio), false}, {fmt.Errorf("%w: %w", segment.ErrCorrupt, context.Canceled), false}, {eio, false}} {
		if onlyTheEnd(c.err) != c.late {
			t.Errorf("%v: late %t", c.err, !c.late)
		}
	}
	f.disk.streams = []planStream{reviewT3Stream(t, f, func(string) error { return eio })}
	f.disk.readAll(t.Context(), f.hash)
	if got := planNames(f.blocks()); !slices.Equal(got, []string{BlockDiscovery}) {
		t.Fatal(got)
	}
}

// Finding 2. At a disk that hangs a plan comes back in its time and says so, a later one says that the earlier
// one still waits and asks the disk nothing, and the end of the node waits no longer than it is told.
func TestReviewT3APlanLeavesADiskThatHangs(t *testing.T) {
	sim, err := vfs.NewSimulator(vfs.Config{})
	if err != nil {
		t.Fatal(err)
	}
	free := make(chan struct{})
	var asked atomic.Int32
	n := &Node{takeover: &takeoverStart{looks: planLooks{grace: 20 * time.Millisecond}},
		journal: &reviewT3Disk{Backend: sim, look: func(string) error { asked.Add(1); <-free; return nil }}}
	look := func() planFacts {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
		defer cancel()
		f, since := planGood(t), time.Now()
		if f.disk = n.planDiskInTime(ctx, f.authority, f.hash); time.Since(since) > 5*time.Second {
			t.Fatal("it waited for the disk")
		}
		return f
	}
	for _, says := range []string{"does not return", "an earlier look at it, begun at "} {
		f := look()
		p := f.plan(time.Now())
		if !slices.Equal(planNames(p.Blocks), []string{BlockDiskHangs, BlockNamelessEnd}) || !strings.Contains(p.Blocks[0].Reason, says) || asked.Load() != 1 {
			t.Fatalf("%d calls: %+v", asked.Load(), p.Blocks)
		}
		if out := transition.Discover(f.disk.discovery(f.authority)); out.Hold != transition.Waiting {
			t.Fatalf("D1: %+v", out)
		}
	}
	if err := n.takeover.looks.end(time.Now().Add(20 * time.Millisecond)); !errors.Is(err, ErrPlanHangs) {
		t.Fatal(err)
	}
	close(free)
	if err := n.takeover.looks.end(time.Now().Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if f := look(); f.disk.hangs == nil || errors.Is(f.disk.hangs, ErrPlanHangs) {
		t.Fatalf("a look behind the end: %v", f.disk.hangs)
	}
	n.takeover.looks.ended = false
	if f := look(); f.disk.hangs != nil || asked.Load() < 2 {
		t.Fatalf("the disk is back: %v", f.disk.hangs)
	}
}

// The end of a node beside a plan at a disk that hangs: nothing is closed, as beside a step (C68).
func TestReviewT3ANodeEndsBesideAPlan(t *testing.T) {
	h := newHeldNode(t, &TakeoverOptions{Pause: time.Nanosecond})
	h.grants.say(errAway)
	h.cfg.Transport.Timeout = 1500 * time.Millisecond
	n := h.start()
	closed := false
	if err := n.Attach(closer(func() error { closed = true; return nil })); err != nil {
		t.Fatal(err)
	}
	free := make(chan struct{})
	out, err := n.takeover.looks.begin(nil, func() planDisk { <-free; return planDisk{} })
	if err != nil {
		t.Fatal(err)
	}
	since := time.Now()
	if err := n.Close(); !errors.Is(err, ErrPlanHangs) || closed || time.Since(since) > 10*time.Second {
		t.Fatalf("%v after %v, closed %t", err, time.Since(since), closed)
	}
	close(free)
	<-out
}

// Finding 3. The grant of another node and launch is not that of the authority.
func TestReviewT3AGrantOfAnotherOwnerBlocks(t *testing.T) {
	f := planGood(t)
	f.etcd.grant.Grant.Owner, f.etcd.grant.Grant.Incarnation = planID(3), planID(13)
	if b := f.blocks(); !slices.Equal(planNames(b), []string{BlockGrant}) || !strings.Contains(b[0].Reason, planID(3).String()) {
		t.Fatalf("%+v", b)
	}
}

// Finding 4. While a plan reads this node's closure checkpoint it holds the lock of the round, so an
// install waits for the read, and behind the install every frame of a peer.
func TestReviewT3ShowsAPlanHoldsUpAnInstallAndTheFrames(t *testing.T) {
	w := newReleaseWorld(t, 9950)
	c := w.lifetime(90)
	w.writes(roleC, "one")
	w.net.settle()
	if err := w.feed(roleC, nil); err != nil {
		t.Fatal(err)
	}
	reads, free := make(chan string, 64), make(chan struct{})
	c.journals.backend = &reviewT3Disk{Backend: w.disk, look: func(name string) error {
		if strings.Contains(name, "closure") {
			reads <- name
			<-free
		}
		return nil
	}}
	planned := make(chan struct{})
	go func() {
		defer close(planned)
		_, _ = c.planStreams(t.Context(), w.authority, closurestore.CheckCurrent)
	}()
	t.Log("a plan reads", <-reads)
	installed := make(chan struct{})
	go func() { defer close(installed); c.mu.Lock(); defer c.mu.Unlock() }() // as CatchUp.end and begin
	frames := make(chan struct{})
	go func() { // as CatchUp.ingest, once the install waits
		defer close(frames)
		for c.mu.TryRLock() {
			c.mu.RUnlock()
			time.Sleep(time.Millisecond)
		}
		_, _ = c.ingest(t.Context(), w.nodes[roleC].launch.Node, w.journal(roleC)[0])
	}()
	select {
	case <-installed:
		t.Fatal("finding 4 is cured, turn this test: the install went on")
	case <-frames:
		t.Fatal("finding 4 is cured, turn this test: the frame went on")
	case <-time.After(300 * time.Millisecond):
	}
	close(free)
	<-planned
	<-installed
	<-frames
}

// Finding 5, cured in T9. The journals of another install do not count for the authority that the plan is about.
func TestReviewT3JournalsOfAnotherInstallAreUnknown(t *testing.T) {
	w := newReleaseWorld(t, 9951)
	c := w.lifetime(90)
	old := w.authority
	old.ManifestVersion += 7 // what the plan saw installed before the round of the next one began
	if out, unknown := c.planStreams(t.Context(), w.authority, closurestore.CheckCurrent); unknown != nil || len(out) == 0 {
		t.Fatalf("the installed one: %d streams, %v", len(out), unknown)
	}
	if out, unknown := c.planStreams(t.Context(), old, closurestore.CheckCurrent); !errors.Is(unknown, errOtherRound) || len(out) != 0 {
		t.Fatalf("%d streams, %v", len(out), unknown)
	}
}

// A plan over real journals and copies writes nothing to the disk, and a write would be seen.
func TestReviewT3ReadsOnlyTheDisk(t *testing.T) {
	w := newReleaseWorld(t, 9952)
	c := w.lifetime(90)
	w.writes(roleC, "one")
	w.net.settle()
	if err := w.feed(roleC, nil); err != nil {
		t.Fatal(err)
	}
	disk := &reviewT3Disk{Backend: w.disk}
	c.journals.backend = disk
	hash, err := record.NormalAuthorityHash(w.authority)
	if err != nil {
		t.Fatal(err)
	}
	var d planDisk
	d.streams, d.unknown = c.planStreams(t.Context(), w.authority, closurestore.CheckCurrent)
	n := &Node{journal: disk}
	d.checkpoint, d.checkpointErr = n.planCheckpoint(t.Context(), w.authority, hash, closurestore.CheckCurrent)
	d.readAll(t.Context(), hash)
	if len(d.streams) < 2 || len(disk.writes) != 0 {
		t.Fatalf("%d streams, wrote %v", len(d.streams), disk.writes)
	}
	if err := disk.SyncDir(t.Context(), "."); err != nil || len(disk.writes) != 1 {
		t.Fatal("this disk would not see a write", err)
	}
}

// reviewT3Etcd is an etcd that changes behind the read called after.
type reviewT3Etcd struct {
	now    planEtcd
	after  string
	change func(*planEtcd)
}

func (e *reviewT3Etcd) did(read string) {
	if e.after == read {
		e.change(&e.now)
	}
}

func (e *reviewT3Etcd) GetPolicy(context.Context) (coord.Snapshot, error) {
	defer e.did("policy")
	if e.now.policy == nil {
		return coord.Snapshot{}, coord.ErrNotFound
	}
	return *e.now.policy, nil
}

func (e *reviewT3Etcd) Observe(context.Context, fsapi.UUID) (coord.Observation, error) {
	defer e.did("observe")
	return coord.Observation{Grant: e.now.grant, Activation: e.now.activation}, nil
}

func (e *reviewT3Etcd) GetReservation(context.Context, fsapi.UUID) (coord.ReservationRecord, error) {
	if e.now.reservation == nil {
		return coord.ReservationRecord{}, coord.ErrNotFound
	}
	return *e.now.reservation, nil
}

func (e *reviewT3Etcd) GetAttempt(context.Context, fsapi.UUID) (coord.AttemptRecord, error) {
	return coord.AttemptRecord{}, io.ErrUnexpectedEOF
}

// Policy, grant, activation and reservation cannot be mixed to a plan without a block.
func TestReviewT3EtcdChangesBetweenTheReads(t *testing.T) {
	activate := func(e *planEtcd) {
		g, a := *e.grant, *e.activation
		g.Grant.History.Epoch, g.Revision = 2, 9
		a.Activation.Attempt, a.Activation.Authority, a.Revision = planID(61), strings.Repeat("0", 64), 9
		e.grant, e.activation = &g, &a
		e.reservation = &coord.ReservationRecord{Reservation: coord.Reservation{Attempt: planID(61), History: cluster.History{Epoch: 2}}, Revision: 8}
	}
	emergency := func(e *planEtcd) {
		p := *e.policy
		p.Policy.Mode, p.Revision = coord.Emergency, 9
		e.policy = &p
	}
	for _, c := range []struct {
		what, after string
		change      func(*planEtcd)
		want        []string
	}{
		{"reserved and activated behind the policy", "policy", activate, []string{BlockGrant, BlockActivation}},
		{"reserved and activated behind grant and activation", "observe", activate, []string{BlockAttempt}},
		{"finding 6: an emergency behind the policy", "policy", emergency, []string{BlockEtcdChanged, BlockEmergency}},
		{"an emergency behind grant and activation", "observe", emergency, []string{BlockEtcdChanged, BlockEmergency}},
		{"the policy goes", "observe", func(e *planEtcd) { e.policy = nil }, []string{BlockEtcdChanged, BlockNoPolicy}},
	} {
		f := planGood(t)
		f.etcd = readPlanEtcd(t.Context(), &reviewT3Etcd{now: f.etcd, after: c.after, change: c.change}, planID(7))
		if got := planNames(f.blocks()); !slices.Equal(got, c.want) {
			t.Errorf("%s: %v, want %v", c.what, got, c.want)
		}
	}
}

// What etcd says is cut, quoted for JSON, and fits. Finding 7: also a control character above 0x7f is quoted.
func TestReviewT3TextOfOthers(t *testing.T) {
	f := planGood(t)
	f.etcd = planEtcd{err: errors.New("\x1b[2J\n\x00\u009b2J" + strings.Repeat("\x01é", 1<<16))}
	for i := range 40 {
		f.disk.streams = append(f.disk.streams, planStream{err: fmt.Errorf("%d %s", i, strings.Repeat("\x01", 4096))})
	}
	raw, err := json.Marshal(admin.Response{TakeoverPlan: new(f.plan(time.Now()))})
	if err != nil || len(raw) > 128<<10 {
		t.Fatal(len(raw), err)
	}
	if strings.ContainsAny(string(raw), "\x1b\n\x00\x01\x7f\u0080\u009b\u009f") {
		t.Fatal("a control character is not quoted")
	}
	if got := planText("é\u009b\u0080\u009f\x7f\n ok"); got != `é\u009b\u0080\u009f\u007f\u000a ok` {
		t.Fatal(got)
	}
}

// Finding 8. For a frame that was not read D1 waits, and so does the plan over the same facts. The same
// goes for everything else that D1 can refuse.
func TestReviewT3ThePlanBlocksWhatD1Refuses(t *testing.T) {
	for _, c := range []struct {
		what   string
		set    func(*planFacts)
		reason string
	}{
		{"nothing", func(*planFacts) {}, ""},
		{"late", func(f *planFacts) { f.disk.streams[0].err = errPlanTime }, "discovery"},
		{"bad", func(f *planFacts) { f.disk.streams[0].err = syscall.EIO }, "discovery"},
		{"no stream", func(f *planFacts) { f.disk.streams = nil }, "discovery"},
		{"unknown", func(f *planFacts) { f.disk.unknown = errOwnUnknown }, "discovery"},
		{"hangs", func(f *planFacts) { f.disk = planDisk{hangs: ErrPlanHangs, unknown: ErrPlanHangs} }, "discovery"},
		{"no slot", func(f *planFacts) { f.disk.slot, f.disk.selected, f.disk.checkpoint = 0, 0, nil }, "no-selected-slot"},
		{"alone", func(f *planFacts) { f.sessions, f.peers = nil, nil }, "partner-unavailable"},
		{"not ready", func(f *planFacts) { f.sessions[0].Ready = false }, "partner-unavailable"},
		{"B restarted", func(f *planFacts) { f.self.Incarnation = planID(99) }, "partner-unavailable"},
		{"on A", func(f *planFacts) { f.self = f.authority.Sequencer }, "partner-unavailable"},
	} {
		f := planGood(t)
		c.set(&f)
		d := closureDiscoverer{look: func(context.Context) (planFacts, error) { return f, nil }}
		out, err := d.Perform(t.Context(), transition.Request{Step: transition.Step{ID: "D1"}, Header: transition.AttemptHeader{Predecessors: []record.Hash{f.hash}}})
		p := f.plan(time.Now())
		if err != nil || out.Reason != c.reason || (p.Verdict == admin.PlanNoBlock) != (c.reason == "") {
			t.Errorf("%s: D1 %+v %v, the plan %s %+v", c.what, out, err, p.Verdict, p.Blocks)
		}
	}
	f := planGood(t)
	f.disk.streams[0].err = errPlanTime
	d := closureDiscoverer{look: func(context.Context) (planFacts, error) { return f, nil }}
	out, err := d.Perform(t.Context(), transition.Request{Step: transition.Step{ID: "D1"}, Header: transition.AttemptHeader{Predecessors: []record.Hash{f.hash}}})
	if err != nil || out.Hold != transition.Waiting || out.Reason != "discovery" {
		t.Fatalf("%+v %v", out, err)
	}
	if p := f.plan(time.Now()); p.Verdict != admin.PlanBlocked || !slices.Equal(planNames(p.Blocks), []string{BlockDiscovery}) {
		t.Fatalf("%+v", p.Blocks)
	}
}

// Second part, finding 11, cured. A look counts as over before its value comes, or the next plan, or the
// Verify behind a Perform of D1, could find an "earlier look that still waits" at a healthy disk.
func TestReviewT3AHealthyDiskNeverHangs(t *testing.T) {
	n := &Node{takeover: &takeoverStart{}}
	f := planGood(t)
	wrong := 0
	for range 20000 {
		if d := n.planDiskInTime(t.Context(), f.authority, f.hash); errors.Is(d.hangs, ErrPlanHangs) {
			wrong++
		}
	}
	if wrong != 0 {
		t.Fatal(wrong, "of 20000 looks said that the disk hangs")
	}
}
