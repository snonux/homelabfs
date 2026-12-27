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
	"syscall"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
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

// Finding 2. The time of a plan bounds nothing at a disk that hangs: planFacts waits for planDisk.
func TestReviewT3ShowsAPlanHangsWithTheDisk(t *testing.T) {
	sim, err := vfs.NewSimulator(vfs.Config{})
	if err != nil {
		t.Fatal(err)
	}
	free := make(chan struct{})
	n := &Node{journal: &reviewT3Disk{Backend: sim, look: func(string) error { <-free; return nil }}}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	f := planGood(t)
	done := make(chan planDisk, 1)
	go func() { done <- n.planDisk(ctx, f.authority, f.hash) }()
	select {
	case d := <-done:
		t.Fatalf("finding 2 is cured, turn this test: %+v", d)
	case <-time.After(time.Second): // fifty times its time
	}
	close(free)
	<-done
}

// Finding 3. The grant of another node and launch passes as that of the authority.
func TestReviewT3ShowsAGrantOfAnotherOwnerPasses(t *testing.T) {
	f := planGood(t)
	f.etcd.grant.Grant.Owner, f.etcd.grant.Grant.Incarnation = planID(3), planID(13)
	if b := f.blocks(); len(b) != 0 {
		t.Fatalf("finding 3 is cured, turn this test: %+v", b)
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
	go func() { defer close(planned); _, _ = c.planStreams(t.Context(), w.authority) }()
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

// Finding 5. The journals of another install count for the authority that the plan is about.
func TestReviewT3ShowsJournalsOfAnotherInstallCount(t *testing.T) {
	w := newReleaseWorld(t, 9951)
	c := w.lifetime(90)
	old := w.authority
	old.ManifestVersion += 7 // what the plan saw installed before the round of the next one began
	_, unknown := c.planStreams(t.Context(), old)
	if unknown != nil {
		t.Fatalf("finding 5 is cured, turn this test: %v", unknown)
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
	d.streams, d.unknown = c.planStreams(t.Context(), w.authority)
	n := &Node{journal: disk}
	d.checkpoint, d.checkpointErr = n.planCheckpoint(t.Context(), w.authority, hash)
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

// Grant, activation and reservation cannot be mixed to a plan without a block. The policy can.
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
		{"finding 6: an emergency behind the policy", "policy", emergency, nil},
	} {
		f := planGood(t)
		f.etcd = readPlanEtcd(t.Context(), &reviewT3Etcd{now: f.etcd, after: c.after, change: c.change}, planID(7))
		if got := planNames(f.blocks()); !slices.Equal(got, c.want) {
			t.Errorf("%s: %v, want %v", c.what, got, c.want)
		}
	}
}

// What etcd says is cut, quoted for JSON, and fits. Finding 7: a control character above 0x7f is not quoted.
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
	if strings.ContainsAny(string(raw), "\x1b\n\x00\x01") {
		t.Fatal("a control character is not quoted")
	}
	if !strings.Contains(string(raw), "\u009b") {
		t.Fatal("finding 7 is cured, turn this test")
	}
}

// Finding 8. For a frame that was not read D1 waits, and the plan over the same facts has no block.
func TestReviewT3ShowsThePlanPassesWhatD1Refuses(t *testing.T) {
	f := planGood(t)
	f.disk.streams[0].err = errPlanTime
	d := closureDiscoverer{look: func(context.Context) (planFacts, error) { return f, nil }}
	out, err := d.Perform(t.Context(), transition.Request{Step: transition.Step{ID: "D1"}, Header: transition.AttemptHeader{Predecessors: []record.Hash{f.hash}}})
	if err != nil || out.Hold != transition.Waiting || out.Reason != "discovery" {
		t.Fatalf("%+v %v", out, err)
	}
	if p := f.plan(time.Now()); p.Verdict != admin.PlanNoBlock {
		t.Fatalf("finding 8 is cured, turn this test: %+v", p.Blocks)
	}
}
