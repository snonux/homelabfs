package normalnode

// Review of T6 slice 6i-3 with C69 and C78 (865110e5). "Shows" in a name: it passes while its finding is
// open. See REVIEW-ad5-t6-4.md, part 18.

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/recovery/promise"
	"git.buetow.org/homelabfs/internal/vfs"
)

// besideTheGate runs what beside a D3 that has the place and has stopped nothing yet, and tells what became of the D3.
func (h *heldNode) besideTheGate(n *Node, r participant.Request, what func()) error {
	h.t.Helper()
	calls := 0
	n.emergencyBarred = func() error {
		if calls++; calls == 2 {
			what()
		}
		return nil
	}
	defer func() { n.emergencyBarred = nil }()
	_, err := askDoor(h.t.Context(), h.steps(n), r)
	return err
}

// Finding 77. There is one mark for each authority, but two ways to install it: the node's own try, and an I3.
// The I3 waits beside a step. The try of the node, which only cannot reach etcd, takes the mark of both back,
// so the next ask goes before the I3, which would have got in.
func TestReviewT66i3ShowsATryThatTakesTheMarkOfAnI3(t *testing.T) {
	for _, tries := range []bool{false, true} {
		h := newHeldNode(t, &TakeoverOptions{Pause: time.Nanosecond})
		n := h.promisable()
		other := h.ask(n, participant.StepGate)
		other.To.Incarnation = id(99) // refused, so it stops nothing
		_ = h.besideTheGate(n, other, func() {
			if err := n.repl.Install(h.auth); !errors.Is(err, participant.ErrAsked) {
				t.Errorf("beside a step: %v", err)
			}
		})
		h.grants.say(errAway)
		if tries {
			if _, err := n.InstallAuthority(); err == nil || errors.Is(err, participant.ErrAsked) {
				t.Fatal(err)
			}
		}
		_, err := askDoor(t.Context(), h.steps(n), other)
		if out := errors.Is(err, participant.ErrInstalling); out == tries {
			t.Fatalf("CURED? tries %v: the ask is told %v; turn this test round", tries, err)
		}
		if err := n.repl.Install(h.auth); err != nil {
			t.Fatalf("the I3 would not have got in: %v", err)
		}
	}
}

// An install that is refused in each way after its mark leaves none; one that is given up by its caller does.
func TestReviewT66i3WhoLeavesAMark(t *testing.T) {
	refused := errors.New("refused before the door")
	for _, c := range []struct {
		name  string
		again func(*heldNode, *Node) error
		out   bool
	}{
		{"it had its turn", func(h *heldNode, n *Node) error {
			before := n.repl.before
			n.repl.before = func(ctx context.Context, a record.NormalAuthority) (func(bool), error) {
				done, err := before(ctx, a)
				if err == nil {
					done(false)
					return nil, refused
				}
				return done, err
			}
			defer func() { n.repl.before = before }()
			return n.repl.Install(h.auth)
		}, false},
		{"its context ended behind the door", func(h *heldNode, n *Node) error {
			ctx, end := context.WithCancel(h.t.Context())
			before := n.repl.before
			n.repl.before = func(ctx context.Context, a record.NormalAuthority) (func(bool), error) {
				done, err := before(ctx, a)
				end()
				return done, err
			}
			defer func() { n.repl.before = before }()
			_, err := n.repl.installChanging(ctx, h.auth)
			return err
		}, false},
		{"refused by the look at the journals", func(h *heldNode, n *Node) error {
			earlier := n.repl.earlier
			n.repl.earlier = func(context.Context, record.NormalAuthority) error { return refused }
			defer func() { n.repl.earlier = earlier }()
			return n.repl.Install(h.auth)
		}, true}, // for one ask at most
		{"nobody comes again", func(*heldNode, *Node) error { return refused }, true},
	} {
		h := newHeldNode(t, &TakeoverOptions{Pause: time.Nanosecond})
		h.cfg.Transport.Timeout = 6 * time.Second
		n := h.promisable()
		other := h.ask(n, participant.StepGate)
		other.To.Incarnation = id(99)
		_ = h.besideTheGate(n, other, func() {
			if err := n.repl.Install(h.auth); !errors.Is(err, participant.ErrAsked) {
				t.Errorf("%s: beside a step: %v", c.name, err)
			}
		})
		marked := time.Now()
		if err := c.again(h, n); err == nil {
			t.Fatalf("%s: installed", c.name)
		}
		_, err := askDoor(t.Context(), h.steps(n), other)
		if out := errors.Is(err, participant.ErrInstalling); out != c.out && (out || time.Since(marked) <= n.askTime) {
			t.Fatalf("%s: %v", c.name, err)
		}
		if !c.out {
			continue
		}
		for end := marked.Add(n.askTime + gcWait); errors.Is(err, participant.ErrInstalling); time.Sleep(10 * time.Millisecond) {
			if time.Now().After(end) {
				t.Fatalf("%s: the mark stays", c.name)
			}
			_, err = askDoor(t.Context(), h.steps(n), other)
		}
		if time.Since(marked) < n.askTime {
			t.Fatalf("%s: gone after %v", c.name, time.Since(marked))
		}
	}
}

// stopRoot is a disk that hangs at its n-th change for good: before it, or right behind it.
type stopRoot struct {
	participant.Root
	mu     sync.Mutex
	n, at  int
	behind bool
	hangs  chan struct{}
	let    chan struct{}
}

func (r *stopRoot) change(do func() error) error {
	r.mu.Lock()
	r.n++
	here := r.n == r.at
	r.mu.Unlock()
	if here && !r.behind {
		close(r.hangs)
		<-r.let
	}
	err := do()
	if here && r.behind {
		close(r.hangs)
		<-r.let
	}
	return err
}

func (r *stopRoot) Open(ctx context.Context, name string, flag int, perm fs.FileMode) (f vfs.File, err error) {
	if flag == 0 {
		return r.Root.Open(ctx, name, flag, perm)
	}
	err = r.change(func() error { f, err = r.Root.Open(ctx, name, flag, perm); return err })
	return &stopFile{f, r}, err
}
func (r *stopRoot) Rename(ctx context.Context, a, b string) error {
	return r.change(func() error { return r.Root.Rename(ctx, a, b) })
}
func (r *stopRoot) Unlink(ctx context.Context, a string) error {
	return r.change(func() error { return r.Root.Unlink(ctx, a) })
}
func (r *stopRoot) Mkdir(ctx context.Context, a string, p fs.FileMode) error {
	return r.change(func() error { return r.Root.Mkdir(ctx, a, p) })
}
func (r *stopRoot) SyncDir(ctx context.Context, a string) error {
	return r.change(func() error { return r.Root.SyncDir(ctx, a) })
}

type stopFile struct {
	vfs.File
	r *stopRoot
}

func (f *stopFile) WriteAt(ctx context.Context, p []byte, off int64) (n int, err error) {
	err = f.r.change(func() error { n, err = f.File.WriteAt(ctx, p, off); return err })
	return n, err
}
func (f *stopFile) Sync(ctx context.Context) error {
	return f.r.change(func() error { return f.File.Sync(ctx) })
}
func (f *stopFile) DataSync(ctx context.Context) error {
	return f.r.change(func() error { return f.File.DataSync(ctx) })
}

// The end comes by its limit while the startup floor hangs at each change of the disk, before it and behind it.
// The log names the floor. What the next start finds there it can read, and it completes the floor to the same.
func TestReviewT66i3TheNextStartReadsWhatTheEndLeft(t *testing.T) {
	points := 0
	for _, behind := range []bool{false, true} {
		for at := 1; ; at++ {
			h := newHeldNode(t, &TakeoverOptions{Pause: time.Nanosecond})
			h.cfg.Transport.Timeout = 60 * time.Millisecond
			h.grants.say(errAway)
			n := h.start()
			dir := t.TempDir()
			disk, err := vfs.NewOS(t.Context(), dir)
			if err != nil {
				t.Fatal(err)
			}
			grants := &epochGrants{epoch: map[fsapi.UUID]uint64{id(13): 4}} // which is written down
			root := &stopRoot{Root: disk, at: at, behind: behind, hangs: make(chan struct{}), let: make(chan struct{})}
			cfg := promise.Config{Cluster: h.auth.Cluster, Generation: h.auth.RecoveryGeneration}
			over := make(chan struct{})
			go func() {
				defer close(over)
				if n.promises, err = promise.Open(context.Background(), root, cfg); err != nil {
					return
				}
				n.grants = grants
				_, _ = n.InstallAuthority()
			}()
			select {
			case <-root.hangs:
			case <-over:
				if at < 3 {
					t.Fatalf("%d changes only: %v", at, err)
				}
				at = -1
			}
			if at < 0 {
				break
			}
			points++
			if err := n.EndSteps(); err != nil {
				t.Fatal(err)
			}
			if err := n.EndInstalls(over, time.Now()); !errors.Is(err, ErrOwnWork) {
				t.Fatalf("change %d: %v", at, err)
			}
			left := t.TempDir() // what a process that ends now leaves
			if err := os.CopyFS(filepath.Join(left, "c"), os.DirFS(dir)); err != nil {
				t.Fatal(err)
			}
			close(root.let)
			<-over
			again, err := vfs.NewOS(t.Context(), filepath.Join(left, "c"))
			if err != nil {
				t.Fatal(err)
			}
			next, err := promise.Open(t.Context(), again, cfg)
			if err != nil {
				t.Fatalf("change %d, behind %v: the next start: %v", at, behind, err)
			}
			for _, v := range h.auth.Volumes {
				l := promise.Lineage{Cluster: cfg.Cluster, Generation: cfg.Generation, Volume: v.Volume}
				for range 2 { // the first may write it down, the second compares
					if _, err := next.Startup(t.Context(), l, nil, grants); err != nil {
						t.Fatalf("change %d, behind %v: %v", at, behind, err)
					}
				}
				floor, err := next.Floor(l)
				if err != nil {
					t.Fatal(err)
				}
				want, err := n.promises.Floor(l)
				if e, term := floor.Effective(); err == nil {
					if we, wt := want.Effective(); e != we || term != wt {
						t.Fatalf("change %d: %d,%d and not %d,%d", at, e, term, we, wt)
					}
				} else {
					t.Fatal(err)
				}
			}
			_ = again.Close()
		}
	}
	if t.Logf("%d places to hang", points); points < 8 {
		t.Fatal("too few")
	}
}

// The limit of C78 is for the loop that calls InstallAuthority. An I3 is of no loop, so the end does not wait
// for it. One that hangs before it changed anything finds the node closed, and changes nothing any more.
func TestReviewT66i3AnI3BesideTheEnd(t *testing.T) {
	h := newHeldNode(t, &TakeoverOptions{Pause: time.Nanosecond})
	n := h.promisable()
	before := n.repl.before
	inside, let := make(chan struct{}), make(chan struct{})
	n.repl.before = func(ctx context.Context, a record.NormalAuthority) (func(bool), error) {
		done, err := before(ctx, a)
		close(inside)
		<-let
		return done, err
	}
	i3 := make(chan error, 1)
	go func() { i3 <- n.repl.Install(h.auth) }()
	<-inside
	over := make(chan struct{})
	close(over) // the loop has ended
	if err := errors.Join(n.EndSteps(), n.EndInstalls(over, time.Now()), n.Close()); err != nil {
		t.Fatal(err)
	}
	close(let)
	if err := <-i3; err == nil || n.repl.Installed() {
		t.Fatalf("installed at a closed node: %v", err)
	}
}
