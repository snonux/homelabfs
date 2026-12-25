package normalnode

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/recovery/fence"
	"git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/replication/sequencer"
	"git.buetow.org/homelabfs/internal/transport"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Review of T6 slice 6g (c8a2f543). "Shows" in a name: it passes while its finding is open.

// While B and C write four at a time, somebody asks for the frontier at every frame that A writes
// and at every message that it sends, and two more ask all the time. No number is ever below a grant
// that A had handed to its journal or sent, none falls, and after the drain two askers hear the same.
func TestReviewT66gTheFrontierIsNeverBelowAGrant(t *testing.T) {
	numbers, unknowns := 0, 0
	for seed := uint64(1); seed <= 6; seed++ {
		g := newGateLife(t, 8100+seed, withRights)
		g.clients[roleB].timeout, g.clients[roleC].timeout = 50*time.Millisecond, 50*time.Millisecond
		cl, right := g.closureOfA(), rightOf(t, g.nodes[roleA].r, fence.SequencerGate)
		granted := func() uint64 { g.mu.Lock(); defer g.mu.Unlock(); return g.granted }
		var mu sync.Mutex
		ask := func(who string) {
			before := granted() // what A has handed on before the question
			n, err := right.Flusher().Flush(t.Context())
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				if unknowns++; !errors.Is(err, sequencer.ErrIssuedUnknown) || n != 0 {
					t.Errorf("seed %d, %s: %d, %v", seed, who, n, err)
				}
				return
			}
			if numbers++; n < before {
				t.Errorf("seed %d, %s: the frontier is %d, and slot %d has a grant", seed, who, n, before)
			}
		}
		var lines atomic.Int64
		g.mu.Lock()
		g.each = func() {
			ask("at a frame")
			if lines.Add(1) == int64(20+seed*15) {
				right.Stop()
			}
		}
		g.mu.Unlock()
		quit := make(chan struct{})
		var askers, calls sync.WaitGroup
		for range 2 {
			askers.Add(1)
			go func() {
				defer askers.Done()
				last := uint64(0)
				for {
					select {
					case <-quit:
						return
					case <-time.After(100 * time.Microsecond):
						ask("beside")
						if n, err := right.Flusher().Flush(t.Context()); err == nil {
							if n < last {
								t.Errorf("seed %d: the frontier fell from %d to %d", seed, last, n)
							}
							last = n
						}
					}
				}
			}()
		}
		for w := range 4 {
			calls.Add(1)
			go func() {
				defer calls.Done()
				node := []int{roleB, roleC}[w%2]
				for i := range 6 {
					if r, err := g.create(node, string(rune('a'+w))+string(rune('0'+i))); err == nil {
						t.Logf("seed %d: %v", seed, g.code(r))
					}
				}
			}()
		}
		calls.Wait()
		right.Stop()
		if err := right.Drain(t.Context()); err != nil {
			t.Fatal(err)
		}
		end := granted()
		close(quit)
		askers.Wait()
		for range 2 {
			if n, err := right.Flusher().Flush(t.Context()); err != nil || n != end {
				t.Fatalf("seed %d: after the drain %d, %v; granted %d", seed, n, err, end)
			}
		}
		g.net.settle()
		_ = cl.checkHolder(time.Now, 0) // a sweep, and what is sent again
		g.away(roleC, g.ac)
		g.ac = g.net.open(roleA, roleC)
		g.net.settle()
		if n, err := right.Flusher().Flush(t.Context()); err != nil || n != end || granted() != end {
			t.Fatalf("seed %d: later %d, %v; granted %d, then %d", seed, n, err, end, granted())
		}
	}
	if numbers < 100 || unknowns == 0 {
		t.Fatalf("%d numbers and %d without an answer say little", numbers, unknowns)
	}
}

// brokenDisk breaks one operation of a disk: it creates no file, writes half, does not sync, does not close, or
// loses its context there.
type brokenDisk struct {
	*syncDisk
	ops, failAt int
	half        bool
}

type brokenFile struct {
	vfs.File
	d *brokenDisk
}

func (d *brokenDisk) next() error {
	if d.ops++; d.ops == d.failAt {
		return errInjected
	}
	return nil
}

func (d *brokenDisk) Open(ctx context.Context, name string, flag int, mode fs.FileMode) (vfs.File, error) {
	if flag&os.O_CREATE == 0 {
		return d.syncDisk.Open(ctx, name, flag, mode)
	}
	if err := d.next(); err != nil {
		return nil, err
	}
	f, err := d.syncDisk.Open(ctx, name, flag, mode)
	if err != nil {
		return nil, err
	}
	return brokenFile{f, d}, nil
}

func (d *brokenDisk) SyncDir(ctx context.Context, name string) error {
	err := d.syncDisk.SyncDir(ctx, name) // it is done, and the caller hears that it failed
	return errors.Join(d.next(), err)
}

func (f brokenFile) Stat(ctx context.Context) (vfs.Info, error) {
	return f.File.(vfs.Statter).Stat(ctx)
}

func (f brokenFile) WriteAt(ctx context.Context, p []byte, off int64) (int, error) {
	if err := f.d.next(); err != nil {
		n := len(p)
		if f.d.half {
			n /= 2
		}
		n, _ = f.File.WriteAt(ctx, p[:n], off)
		return n, err
	}
	return f.File.WriteAt(ctx, p, off)
}

func (f brokenFile) Sync(ctx context.Context) error {
	err := f.File.Sync(ctx)
	return errors.Join(f.d.next(), err)
}

func (f brokenFile) Close() error {
	err := f.File.Close()
	return errors.Join(f.d.next(), err)
}

// Every operation of A's disk in a write breaks in turn, also after it had its effect. If A says a
// frontier, then no grant above it is on the disk, neither now nor for the next launch after a power
// cut, and none was sent. If it says none, the next launch can open the journal or names it damaged.
func TestReviewT66gEveryBrokenOperationOfADisk(t *testing.T) {
	known, unknown, hidden := 0, 0, 0
	for _, half := range []bool{false, true} {
		for k := 1; ; k++ {
			var broken *brokenDisk
			s := newServingWorldOver(t, func(d *syncDisk) segment.Backend {
				broken = &brokenDisk{syncDisk: d, half: half}
				return broken
			})
			s.begin("first", 1000)
			broken.failAt = broken.ops + k
			q, p := s.b.claim(roleC, "second")
			s.b.request(q, p)
			for len(s.b.queue) > 0 {
				f := s.b.queue[0]
				s.b.queue = s.b.queue[1:]
				_ = f()
			}
			if broken.ops < broken.failAt {
				if known == 0 || unknown == 0 || hidden == 0 {
					t.Fatalf("%d operations: %d known, %d unknown, %d of them on the disk", k-1, known, unknown, hidden)
				}
				break
			}
			sent := uint64(0)
			if raw := s.b.sent[record.NormalGrantKind]; raw != nil {
				if r, err := record.DecodeNormal(raw); err != nil {
					t.Fatal(err)
				} else {
					sent = r.Payload.(record.NormalGrant).Slot.Serial
				}
			}
			issued, err := rightOf(t, s.nodes[roleA].r, fence.SequencerGate).Flusher().Flush(t.Context())
			stream := originStream(s.authority, s.nodes[roleA].launch.Node, s.nodes[roleA].r.roles.cfg.Journal)
			_, asked := s.ask(t.Context(), s.steps(roleA), roleA, participant.StepRights)
			torn := false
			for _, cut := range []bool{false, true} {
				if cut {
					s.disks[roleA].Crash()
				}
				disk, damaged := grantOnDisk(t, s.disks[roleA], stream)
				if err == nil && (disk > issued || sent > issued) {
					t.Fatalf("half %v, operation %d, cut %v: A says %d; %d is on the disk and %d was sent", half, k, cut, issued, disk, sent)
				}
				if err != nil && disk == 2 {
					hidden++ // the number before it would have lost this one
				}
				torn = torn || damaged != nil
			}
			if err != nil {
				unknown++
			} else {
				known++
			}
			// A later frame can be torn beside a known frontier: then the journal refuses the answer.
			if asked == nil && (err != nil || torn) {
				t.Fatalf("half %v, operation %d: C2 has an answer", half, k)
			}
		}
	}
	t.Logf("%d known, %d unknown", known, unknown)
}

// grantOnDisk is the highest slot with a grant that a next launch finds in stream.
func grantOnDisk(t *testing.T, disk *syncDisk, stream record.OriginStream) (granted uint64, err error) {
	t.Helper()
	j, err := NewSharedJournals(disk, sharedLimits).Journal(t.Context(), stream)
	if err != nil {
		return 0, err // damaged: a person looks at it
	}
	for n := j.Next() - 1; n > 0; n-- {
		raw, err := readName(t, disk, stream, n)
		if err != nil {
			t.Fatal(err)
		}
		r, err := record.DecodeNormal(raw)
		if err != nil {
			t.Fatal(err)
		}
		if g, ok := r.Payload.(record.NormalGrant); ok {
			granted = max(granted, g.Slot.Serial)
		}
	}
	return granted, nil
}

func readName(t *testing.T, disk *syncDisk, stream record.OriginStream, n uint64) (raw []byte, err error) {
	t.Helper()
	err = segment.ScanOriginSource(t.Context(), disk, stream, sharedLimits, func(ref record.NormalRef, frame []byte) error {
		if ref.Sequence == n {
			raw = append([]byte(nil), frame...)
		}
		return nil
	})
	return raw, err
}

// newServingWorldOver is newServingWorld with A's journal over another backend.
func newServingWorldOver(t *testing.T, over func(*syncDisk) segment.Backend) *servingWorld {
	t.Helper()
	s := &servingWorld{}
	s.simWorld, s.b = newRoleWorldWith(t, 7, func(role int, c *RoleConfig) {
		s.disks[role] = newSyncDisk(t)
		var backend segment.Backend = s.disks[role]
		if role == roleA {
			backend = over(s.disks[role])
		}
		s.shared[role] = NewSharedJournals(backend, sharedLimits)
		c.Journals = s.shared[role]
		at := c.Carrier.(carrier)
		issued := new(sequencer.Issued)
		c.rights = func(a record.NormalAuthority, hash record.Hash) (out []*fence.Participant, err error) {
			for _, key := range participant.Rights(a, hash, at.b.w.nodes[at.from].launch) {
				p, err := fence.NewParticipant(fence.ParticipantConfig{Domain: fence.Domain{Key: key}, Predecessor: a, Store: keptPromises{}, Flush: issued})
				if err != nil {
					return nil, err
				}
				out = append(out, p)
			}
			return out, nil
		}
	})
	s.install()
	s.b.connectAll()
	return s
}

// A request that found A's role just before it was released finds a fenced journal. Nothing
// is written, and all the same the frontier is unknown for the life of this launch.
func TestReviewT66gShowsAReleasedRoleThatLosesTheFrontier(t *testing.T) {
	s := newServingWorld(t)
	s.begin("first", 1000)
	r := s.nodes[roleA].r
	right := rightOf(t, r, fence.SequencerGate)
	c, err := r.roles.closureFor(r.hash)
	if err != nil {
		t.Fatal(err)
	}
	refs, _ := s.frames(roleA)
	q, p := s.b.claim(roleC, "second")
	h := s.b.header(roleC, roleA)
	r.roles.reset(record.Hash{}) // the request has found the role and not yet its lock
	_, err = r.enqueue(t.Context(), c, sequencer.Request{Wire: q, Launch: h.Sender, Session: h.Session, Command: p.Command, Cred: p.Cred, Allocation: p.Allocation})
	after, _ := s.frames(roleA)
	n, unknown := right.Flusher().Flush(t.Context())
	t.Logf("the request: %v, the frontier: %d, %v", err, n, unknown)
	if len(after) != len(refs) {
		t.Fatal("a released role wrote a frame")
	}
	if unknown == nil {
		t.Fatal("the frontier is still known; turn this test round")
	}
}

// hookedDisk calls before at each sync, from any goroutine.
type hookedDisk struct {
	*vfs.Simulator
	before atomic.Pointer[func()]
}

type hookedFile struct {
	vfs.File
	d *hookedDisk
}

func (d *hookedDisk) sync() {
	if f := d.before.Load(); f != nil {
		(*f)()
	}
}

func (d *hookedDisk) Open(ctx context.Context, name string, flag int, mode fs.FileMode) (vfs.File, error) {
	f, err := d.Simulator.Open(ctx, name, flag, mode)
	if err != nil {
		return nil, err
	}
	return hookedFile{f, d}, nil
}

func (d *hookedDisk) SyncDir(ctx context.Context, name string) error {
	d.sync()
	return d.Simulator.SyncDir(ctx, name)
}

func (f hookedFile) Stat(ctx context.Context) (vfs.Info, error) {
	return f.File.(vfs.Statter).Stat(ctx)
}

func (f hookedFile) Sync(ctx context.Context) error {
	f.d.sync()
	return f.File.Sync(ctx)
}

// C2 of A beside a writer without a right that begins after the first look at the journal and
// hangs in its sync; and D4 beside an open of another journal that hangs. Finding 53, cured with C54 and
// turned round: the step ends with its request, and gives the door back while the disk still hangs.
func TestReviewT66gAStepEndsWithItsRequest(t *testing.T) {
	for _, step := range []uint16{participant.StepRights, participant.StepPreserve} {
		var disk *hookedDisk
		s := newServingWorldOver(t, func(d *syncDisk) segment.Backend {
			disk = &hookedDisk{Simulator: d.Simulator}
			return disk
		})
		s.begin("first", 1000)
		stream := originStream(s.authority, s.nodes[roleA].launch.Node, s.nodes[roleA].r.roles.cfg.Journal)
		older := stream
		older.Journal = id(97)
		writeJournal(t, s.disks[roleA], older, 2)
		door := s.steps(roleA)
		if _, err := s.ask(t.Context(), door, roleA, participant.StepGate); err != nil {
			t.Fatal(err)
		}
		own := s.shared[roleA].opened(stream)
		stuck, free, wrote := make(chan struct{}), make(chan struct{}), make(chan error, 1)
		var syncs atomic.Int64
		hang := func() { close(stuck); <-free }
		if step == participant.StepRights {
			before := func() {
				switch syncs.Add(1) {
				case 1: // C2 opens the earlier journal: now a receiver writes its checkpoint
					go func() {
						wrote <- own.Exclusive(context.Background(), func() error {
							_, err := own.Append(context.Background(), ownFrameOf(t, stream, own.Next(), s.nodes[roleA].launch))
							return err
						})
					}()
					<-stuck
				case 2:
					hang()
				}
			}
			disk.before.Store(&before)
		} else {
			before := func() {
				if syncs.Add(1) == 1 {
					hang()
				}
			}
			disk.before.Store(&before)
			go func() {
				_, err := s.shared[roleA].Journal(context.Background(), older)
				wrote <- err
			}()
			<-stuck
		}
		ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
		answered := make(chan error, 1)
		go func() {
			_, err := s.ask(ctx, door, roleA, step)
			answered <- err
		}()
		select {
		case err := <-answered:
			if !errors.Is(err, context.DeadlineExceeded) {
				t.Errorf("step %d: %v", step, err)
			}
		case <-time.After(gcWait):
			t.Errorf("step %d outlives its request", step)
		}
		<-stuck
		for end := time.Now().Add(gcWait); ; time.Sleep(time.Millisecond) {
			if reopen, err := door.Shut(record.Hash{}); err == nil {
				reopen(false)
				break
			} else if time.Now().After(end) {
				t.Errorf("step %d keeps the door: %v", step, err)
				break
			}
		}
		cancel()
		close(free)
		if err := <-wrote; err != nil {
			t.Error(err)
		}
		if _, err := s.ask(t.Context(), door, roleA, step); err != nil {
			t.Errorf("the repeat of step %d: %v", step, err)
		}
	}
}

// After an uncertain grant neither a repeat nor another attempt gets an answer, and the error has the slot. The
// next launch has no right SequencerGate, so its answers have no frontier: the grant is in A's journal.
func TestReviewT66gTheWayOutOfAnUncertainGrant(t *testing.T) {
	s := newServingWorld(t)
	s.begin("first", 1000)
	disk := s.disks[roleA]
	disk.failAt = disk.syncs + 2 // the directory: the frame itself is synced
	q, p := s.b.claim(roleC, "second")
	s.b.request(q, p)
	_ = s.b.queue[0]()
	door := s.steps(roleA)
	if _, err := s.ask(t.Context(), door, roleA, participant.StepRights); err == nil || !strings.Contains(err.Error(), "slot 2") {
		t.Fatal(err)
	}
	n := s.nodes[roleA]
	hash := n.r.hash
	next := record.Launch{Node: n.launch.Node, Incarnation: id(66)}
	for _, key := range participant.Rights(s.authority, hash, next) {
		if key.Kind == fence.SequencerGate {
			t.Fatal("a later launch has A's right")
		}
	}
	stream := originStream(s.authority, n.launch.Node, n.r.roles.cfg.Journal)
	if granted, err := grantOnDisk(t, disk, stream); err != nil || granted != 2 {
		t.Fatalf("the next launch finds slot %d, %v", granted, err)
	}
	if _, err := rightOf(t, n.r, fence.SequencerGate).Admit(); !errors.Is(err, fence.ErrGated) {
		t.Fatal(err)
	}
}

// Finding 56: the acceptances of B's roles for runs are frames of B itself, it sent them to A, and they
// are in its RAM only. Closed with slice 6f-2 (C56): D4 says that this RAM is lost, and not that nothing
// was pending.
func TestReviewT66gAcceptancesOfBThatD4CallsLost(t *testing.T) {
	r := newRunWorldWith(t, 8500, func(role int, c *RoleConfig) {
		if role == roleB {
			withRights(c)
		}
	})
	b := r.nodes[roleB]
	if !b.r.Installed() || b.r.roles.order.end.Load() == nil {
		t.Fatal("B has no roles for runs")
	}
	var mu sync.Mutex
	var sent []record.NormalRef
	r.net.lose.set(func(f transport.Frame) bool {
		if ref, err := record.NormalReference(f.Body); err == nil && f.Source == b.launch.Node && ref.Creator == b.launch && ref.Stream.Journal != b.r.roles.cfg.Journal {
			mu.Lock()
			defer mu.Unlock()
			sent = append(sent, ref)
		}
		return false
	})
	r.ready()
	if out := answered(r, r.rename(1, "one", "two")); out.State != fsapi.Committed {
		t.Fatalf("%+v", out)
	}
	journals := b.r.roles.cfg.Journals.(*SharedJournals)
	stopAndDrain(t, rightOf(t, b.r, fence.PartnerMemory))
	ledger := partnerLedger{streamLedger{journals, r.authority, b.launch.Node, b.r.roles.cfg.Journal}, &b.r.roles.partners}
	frames, ram, err := ledger.Preserve(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(sent) == 0 {
		t.Fatal("B sent no acceptance of its own")
	}
	for _, ref := range sent {
		if journals.opened(ref.Stream) != nil {
			t.Fatalf("%+v has a journal", ref)
		}
	}
	if ram != participant.RAMLost || len(frames) != 0 {
		t.Fatalf("D4 says %d and %d frames", ram, len(frames))
	}
	t.Logf("%d frames of B in RAM only", len(sent))
}
