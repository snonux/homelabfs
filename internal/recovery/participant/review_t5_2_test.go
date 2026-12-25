package participant

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"os/exec"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/fence"
	"git.buetow.org/homelabfs/internal/recovery/promise"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Review of ad5-t5, second round, bfafee9d with main merged in (REVIEW-ad5-t5-2.md on ad5-review-t5-2). A test
// named "Shows" passes while its finding is open; the others of the findings were turned round with the cure.

// attemptAt is a request of another attempt, with counters of its own.
func attemptAt(t testing.TB, attempt byte, step uint16, to record.Launch, counter uint64) Request {
	r := requestTo(t, step, to)
	r.Key.Attempt = id(attempt)
	for i, c := range r.Closes {
		if hasPromise(step) {
			r.Closes[i].Promise = promiseBytes(t, c.Predecessor, attempt, counter)
		}
	}
	return r
}

// Finding 1. The controller has CLOSED(P). The node starts again and cannot read that answer. P is on its disk and
// closes the authority, so no right admits work.
func TestReviewT52NoRightIsOpenUnderAKeptPromise(t *testing.T) {
	first, later := launch(nodeC, life1), launch(nodeC, life2)
	for _, how := range []string{"damaged", "older copy of the answers", "power cut before the answer"} {
		disk := newDisk(t, 1, vfs.Lose)
		d := start(t, disk, first)
		switch how {
		case "damaged":
			handle(t, d, requestTo(t, StepRights, first))
			disk.badSector = answerDir() + "/" + fileName(StepRights)
		case "older copy of the answers":
			handle(t, d, requestTo(t, StepRights, first))
			if err := disk.Rename(t.Context(), answerDir(), "aside"); err != nil {
				t.Fatal(err)
			}
		default:
			disk.set(func(_ int, op, name string) error {
				if op == "open" && name == answerDir()+"/"+fileName(StepRights)+tmpSuffix {
					return errCut
				}
				return nil
			})
			if _, err := d.ask(t.Context(), requestTo(t, StepRights, first)); !errors.Is(err, errCut) {
				t.Fatal(err)
			}
			disk.set(nil)
			disk.Crash()
		}
		d = start(t, disk, later)
		if d.closed() != 2 {
			t.Fatalf("%s: the promise closes %d of 2", how, d.closed())
		}
		if d.open() != 0 {
			t.Errorf("%s: %d rights open", how, d.open())
		}
	}
}

type attested struct{}

func (attested) Verify(fence.Attestation) error { return nil }

// Finding 2. D3 of C's first launch is in the controller's log; its file is damaged. The daemon of C starts again. The
// controller cannot ask it, so it closes the first launch by exclusion, as the spec wants for a missing answer. Its close set is
// complete, and the later launch still chooses under the old authority, without a promise on its disk. This stays so
// here: that a restarted node serves nothing, and C4 counts the later launch, are rules outside this package.
func TestReviewT52ShowsACompleteCloseWithAnOpenGate(t *testing.T) {
	for _, damaged := range []bool{true, false} {
		first, later := launch(nodeC, life1), launch(nodeC, life2)
		disk := newDisk(t, 1, vfs.Lose)
		handle(t, start(t, disk, first), requestTo(t, StepGate, first))
		if damaged {
			disk.badSector = answerDir() + "/" + fileName(StepGate)
		}
		d := start(t, disk, later)

		cfg := fence.CloserConfig{Log: noLog{}, Verifier: attested{}}
		for _, c := range requestTo(t, StepRights, first).Closes {
			p, err := record.DecodeTransitionPromise(c.Promise)
			if err != nil {
				t.Fatal(err)
			}
			k := fence.Key{Kind: fence.OriginChoice, Launch: first, Predecessor: c.Predecessor}
			cfg.Promises, cfg.Inventory = append(cfg.Promises, p), append(cfg.Inventory, fence.Domain{Key: k})
		}
		closer, err := fence.NewCloser(cfg)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := closer.Fence(t.Context(), fence.Attestation{Ref: record.Hash{1}, Launch: first}); err != nil {
			t.Fatal(err)
		}
		if !closer.Status().Complete {
			t.Fatal("not complete: turn this test round")
		}
		if d.closed() != 0 || (d.open() != 0) != damaged {
			t.Fatalf("damaged %v: %d rights open, %d closed by a promise; cured? turn this test round", damaged, d.open(), d.closed())
		}
	}
}

// etcd is a grant for each volume, or nothing that can be reached.
type etcd struct {
	epoch map[byte]uint64
	down  bool
}

func (e *etcd) GetGrant(_ context.Context, v fsapi.UUID) (coord.Allocation, error) {
	if e.down {
		return coord.Allocation{}, coord.ErrUnavailable
	}
	n := e.epoch[v[15]]
	if n == 0 {
		return coord.Allocation{}, coord.ErrNotFound
	}
	var a coord.Allocation
	a.Revision = int64(n)
	a.Grant.Cluster, a.Grant.Volume = cluster, v
	a.Grant.History.Generation, a.Grant.History.Configuration = id(3), id(byte(0x50+n))
	a.Grant.History.Epoch, a.Grant.History.CoordinatorTerm = n, n
	return a, nil
}

// startOver starts a launch over any authorities, with grants.
func startOver(t testing.TB, root *faultFS, self record.Launch, grants *etcd, auths ...record.NormalAuthority) (d daemon, states []promise.StartupState) {
	t.Helper()
	var err error
	if d.promises, err = promise.Open(t.Context(), root, promise.Config{Cluster: cluster, Generation: id(3)}); err != nil {
		t.Fatal(err)
	}
	d.ledger = &ledger{node: self.Node[15]}
	cfg := Config{Self: self, Promises: d.promises}
	for _, a := range auths {
		for _, v := range a.Volumes {
			st, _ := d.promises.Startup(t.Context(), promise.Lineage{Cluster: cluster, Generation: id(3), Volume: v.Volume}, nil, grants)
			states = append(states, st)
		}
		c := Closure{Authority: a, Ledger: d.ledger}
		for _, k := range Rights(a, hashOf(t, a), self) {
			p, err := fence.NewParticipant(fence.ParticipantConfig{Domain: fence.Domain{Key: k}, Predecessor: a, Store: d.promises, Grants: grants, Flush: granted(0)})
			if err != nil {
				t.Fatal(err)
			}
			c.Rights = append(c.Rights, p)
		}
		d.rights = append(d.rights, c.Rights...)
		cfg.Closures = append(cfg.Closures, c)
	}
	if cfg.Store, err = openNext(t, root, self.Node); err != nil {
		t.Fatal(err)
	}
	if d.node, err = NewNode(cfg); err != nil {
		t.Fatal(err)
	}
	return d, states
}

// What held: the whole control root is put back as it was before the attempt. etcd's grant closes the old authority
// again; without etcd nothing is admitted either, and the promise store refuses the step.
func TestReviewT52BothStoresOlder(t *testing.T) {
	first, later := launch(nodeC, life1), launch(nodeC, life2)
	auths := []record.NormalAuthority{authority(0x20), authority(0x30)}
	for _, down := range []bool{false, true} {
		disk := newDisk(t, 1, vfs.Lose) // empty: as before the attempt
		grants := &etcd{epoch: map[byte]uint64{0x20: 2, 0x30: 2}, down: down}
		d, states := startOver(t, disk, later, grants, auths...)
		for i, a := range auths {
			if err := d.promises.Closed(a); err == nil {
				t.Fatalf("down %v: authority %d is open after %v", down, i, states)
			}
		}
		if _, err := d.ask(t.Context(), requestTo(t, StepRights, first)); !errors.Is(err, ErrOtherLaunch) {
			t.Fatalf("a new answer for the earlier launch: %v", err)
		}
		raw, err := d.ask(t.Context(), requestTo(t, StepRights, later))
		if down != (err != nil) || down != (len(raw) == 0) {
			t.Fatalf("down %v: %v", down, err)
		}
	}
}

// What held: both stores are put back by a plain copy, without a sync. The answers are synced when they are opened, the bytes of the
// promises are not, so CLOSED(P) is given on a promise that a power cut can still tear. The torn file is
// quarantined, as OpenStore made its name durable: the old authority stays refused, and a person has to act.
func TestReviewT52ATornPromiseCopyStaysClosed(t *testing.T) {
	first := launch(nodeC, life1)
	for _, mode := range []vfs.LossMode{vfs.Lose, vfs.Keep, vfs.Tear, vfs.Random} {
		for seed := range uint64(8) {
			from, to := newDisk(t, 1, vfs.Lose), newDisk(t, seed, mode)
			handle(t, start(t, from, first), requestTo(t, StepRights, first))
			copyDir(t, from, to, promise.Directory)
			copyDir(t, from, to, Directory)
			d := start(t, to, launch(nodeC, life2))
			if _, err := d.node.Handle(t.Context(), requestTo(t, StepRights, first)); err != nil {
				t.Fatal(err)
			}
			to.Crash()
			s, err := promise.Open(t.Context(), to, promise.Config{Cluster: cluster, Generation: id(3)})
			if err != nil {
				continue // refused as a whole
			}
			for _, v := range []byte{0x20, 0x30} {
				st, _ := s.Startup(t.Context(), promise.Lineage{Cluster: cluster, Generation: id(3), Volume: id(v)}, nil, noGrants{})
				if s.Closed(authority(v)) == nil {
					t.Fatalf("mode %d, seed %d: CLOSED(P) was given and authority %x is open (startup %d)", mode, seed, v, st)
				}
			}
		}
	}
}

func copyDir(t *testing.T, from, to *faultFS, dir string) {
	t.Helper()
	if err := to.Mkdir(t.Context(), dir, 0o700); err != nil {
		t.Fatal(err)
	}
	d, err := from.OpenDir(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = d.Close() }()
	entries, _ := d.ReadDir(t.Context(), vfs.MaxReadDir)
	for _, e := range entries {
		name := dir + "/" + e.Name
		if e.Info.Mode.IsDir() {
			copyDir(t, from, to, name)
			continue
		}
		in, err := from.Open(t.Context(), name, os.O_RDONLY, 0)
		if err != nil {
			t.Fatal(err)
		}
		b := make([]byte, e.Info.Size)
		_, _ = in.ReadAt(t.Context(), b, 0)
		out, err := to.Open(t.Context(), name, os.O_WRONLY|os.O_CREATE, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := out.WriteAt(t.Context(), b, 0); err != nil {
			t.Fatal(err)
		}
		_ = errors.Join(in.Close(), out.Close())
	}
}

// Finding 3. What ends when etcd is back and what never ends have two names, the same at C1 and C2. A registry revision that is
// too low stays so for this attempt, also when it is asked again and by the next launch.
func TestReviewT52ARefusalForGoodIsNoWait(t *testing.T) {
	first := launch(nodeC, life1)
	auth := authority(0x20)
	only := func(r Request) Request {
		r.Closes = slices.DeleteFunc(r.Closes, func(c Close) bool { return c.Predecessor != hashOf(t, auth) })
		return r
	}
	revision := func(r Request, n uint64) Request {
		for i, c := range r.Closes {
			p, _ := record.DecodeTransitionPromise(c.Promise)
			p.RegistryRevision = n
			b, err := record.EncodeTransitionPromise(p)
			if err != nil {
				t.Fatal(err)
			}
			r.Closes[i].Promise = b
		}
		return r
	}

	// For good.
	disk := newDisk(t, 1, vfs.Lose)
	d, _ := startOver(t, disk, first, &etcd{}, auth)
	handle(t, d, revision(only(attemptAt(t, 8, StepPromise, first, 2)), 4))
	low := revision(only(attemptAt(t, 9, StepPromise, first, 5)), 3)
	var forGood error
	for i := range 4 {
		low.Key.Code = []uint16{StepPromise, StepRights}[i%2]
		if _, forGood = d.node.Handle(t.Context(), low); !errors.Is(forGood, ErrNever) || errors.Is(forGood, ErrNotYet) {
			t.Fatalf("for good: %v", forGood)
		}
		d, _ = startOver(t, disk, first, &etcd{}, auth)
	}

	// Until etcd is back: the floor is a counter at the same place as the promise.
	disk, grants := newDisk(t, 1, vfs.Lose), &etcd{epoch: map[byte]uint64{0x20: 2}}
	d, _ = startOver(t, disk, first, grants, auth)
	grants.down = true
	wait := only(attemptAt(t, 9, StepPromise, first, 2))
	_, waits := d.node.Handle(t.Context(), wait)
	if !errors.Is(waits, ErrNotYet) || errors.Is(waits, ErrNever) {
		t.Fatal(waits)
	}
	wait.Key.Code = StepRights
	_, atRights := d.node.Handle(t.Context(), wait)
	if !errors.Is(atRights, ErrNotYet) || errors.Is(atRights, ErrNever) {
		t.Fatalf("C2 without etcd: %v", atRights)
	}
	t.Logf("for good:     %v", forGood)
	t.Logf("until etcd:   %v", waits)
	t.Logf("same, at C2:  %v", atRights)
	grants.down = false
	handle(t, d, wait)
}

// Finding 3, second part. One predecessor has two volumes. The floor of one explains the refusal, the other has a
// higher registry revision. The promise is superseded, whichever volume comes first.
func TestReviewT52TheVolumeOrderDoesNotDecideTheAnswer(t *testing.T) {
	first := launch(nodeC, life1)
	for _, high := range []byte{0x20, 0x21} { // the volume whose floor is above the promise
		both, one := authority(0x20), authority(0x21)
		both.Volumes = append(both.Volumes, one.Volumes...)
		single := map[byte]record.NormalAuthority{0x20: authority(0x20), 0x21: one}
		single[0x20].Volumes[0].Configuration = id(0x22) // another authority than both
		d, _ := startOver(t, newDisk(t, 1, vfs.Lose), first, &etcd{}, both, single[0x20], single[0x21])
		keep := func(a record.NormalAuthority, attempt byte, revision, counter uint64) Result {
			h := hashOf(t, a)
			b, err := record.EncodeTransitionPromise(record.TransitionPromise{Transition: id(attempt), PredecessorAuthority: h, RegistryRevision: revision,
				Epoch: counter, Term: counter, Exclusions: []record.NormalRef{ref(nodeA, 1)}})
			if err != nil {
				t.Fatal(err)
			}
			r := attemptAt(t, attempt, StepPromise, first, counter)
			r.Closes = []Close{{Predecessor: h, Promise: b}}
			return handle(t, d, r).Results[0]
		}
		for v, a := range single {
			revision, counter := uint64(4), uint64(2)
			if v == high {
				revision, counter = 1, 9
			}
			if got := keep(a, v, revision, counter); got.Outcome != Done {
				t.Fatalf("%+v", got)
			}
		}
		if got := keep(both, 7, 3, 5); got.Outcome != Superseded || got.Epoch != 9 || got.Term != 9 {
			t.Fatalf("volume %x above the promise: %+v", high, got)
		}
	}
}

// Finding 4. Two promises of a size that is allowed do not fit into one answer. The node says so
// for good, and has neither kept one nor stopped a right.
func TestReviewT52NoEffectWithoutAnAnswer(t *testing.T) {
	first := launch(nodeC, life1)
	disk := newDisk(t, 1, vfs.Lose)
	d := start(t, disk, first)
	r := requestTo(t, StepPromise, first)
	for i, c := range r.Closes {
		p, _ := record.DecodeTransitionPromise(c.Promise)
		p.Exclusions = nil
		for n := range uint64(4096) {
			p.Exclusions = append(p.Exclusions, ref(nodeA, n+1))
		}
		slices.SortFunc(p.Exclusions, func(a, b record.NormalRef) int {
			x, _ := record.EncodeNormalRef(a)
			y, _ := record.EncodeNormalRef(b)
			return bytes.Compare(x, y)
		})
		b, err := record.EncodeTransitionPromise(p)
		if err != nil {
			t.Fatal(err)
		}
		r.Closes[i].Promise = b
	}
	for range 2 {
		_, err := d.node.Handle(t.Context(), r)
		if !errors.Is(err, ErrNever) || d.open() != 2 || d.closed() != 0 {
			t.Fatalf("%v, %d open, %d closed", err, d.open(), d.closed())
		}
	}
}

// What held: random histories. Every life is another launch, steps of three attempts come in any order, the power goes anywhere. Once
// a step answered for a predecessor, no right under it is admitted again, and C1 and C2 leave the promise.
func TestReviewT52RandomHistories(t *testing.T) {
	answers, cuts := 0, 0
	for seed := range uint64(60) {
		rng := rand.New(rand.NewPCG(seed, 9))
		disk := newDisk(t, seed, []vfs.LossMode{vfs.Lose, vfs.Keep, vfs.Tear, vfs.Random}[seed%4])
		given := map[string][]byte{}
		stopped, promised := false, false
		for life := range byte(8) {
			disk.set(nil)
			self := launch(nodeC, 0x90+life)
			d := start(t, disk, self)
			if stopped && d.open() != 0 || promised && d.closed() != 2 {
				t.Fatalf("seed %d, life %d: %d open (stopped %v), %d closed (promised %v)", seed, life, d.open(), stopped, d.closed(), promised)
			}
			fired := new(bool)
			if rng.IntN(3) > 0 {
				fired = disk.crashAt(1 + rng.IntN(40))
			}
			for range rng.IntN(7) {
				attempt := byte(5 + rng.IntN(3))
				to := launch(nodeC, 0x90+byte(rng.IntN(int(life)+1)))
				if rng.IntN(2) == 0 {
					to = self
				}
				r := attemptAt(t, attempt, steps[rng.IntN(4)], to, uint64(attempt)-3)
				resp, err := d.node.Handle(t.Context(), r)
				if err != nil {
					continue
				}
				answers++
				k := fmt.Sprint(r.Key)
				if old := given[k]; old != nil && !bytes.Equal(old, resp.Answer) {
					t.Fatalf("seed %d: another answer to %s", seed, k)
				}
				given[k] = resp.Answer
				a, handedOn, err := ReadResponse(r, resp)
				if handedOn != (to != self) || err != nil && (!handedOn || !errors.Is(err, ErrHandedOn)) {
					t.Fatalf("seed %d: %v, %v", seed, handedOn, err)
				}
				if d.open() != 0 {
					t.Fatalf("seed %d: step %d answered and %d rights are open", seed, r.Key.Code, d.open())
				}
				stopped = true
				if err == nil && hasPromise(r.Key.Code) {
					promised = true // superseded and conflict too: what refused it closes the authority
					if d.closed() != 2 {
						t.Fatalf("seed %d: %+v and %d closed", seed, a.Results[0].Outcome, d.closed())
					}
				}
			}
			if *fired {
				cuts++
			} else if rng.IntN(2) == 0 {
				disk.set(nil)
				disk.Crash()
			}
		}
	}
	t.Logf("%d answers, %d cuts within a life", answers, cuts)
}

// What held: work that is admitted all the time, from many sides, has ended when D4 or C2 answers.
func TestReviewT52NoWorkAfterTheAnswer(t *testing.T) {
	self := launch(nodeA, life1)
	for i := range 40 {
		step := []uint16{StepPreserve, StepRights}[i%2]
		d := start(t, newDisk(t, 1, vfs.Lose), self)
		var answered atomic.Bool
		var late, worked atomic.Int64
		var wg sync.WaitGroup
		for _, r := range d.rights {
			for range 4 {
				wg.Go(func() {
					for {
						done, err := r.Admit()
						if err != nil {
							return
						}
						time.Sleep(50 * time.Microsecond)
						worked.Add(1)
						if answered.Load() {
							late.Add(1)
						}
						done()
					}
				})
			}
		}
		for worked.Load() < 8 {
			time.Sleep(20 * time.Microsecond)
		}
		_, err := d.node.Handle(t.Context(), requestTo(t, step, self))
		answered.Store(true)
		wg.Wait()
		if err != nil || late.Load() != 0 {
			t.Fatalf("step %d: %v, %d late", step, err, late.Load())
		}
	}
}

// What held: the holder of the lock is killed, while a child of it lives on. The next process opens the store and has its answer.
func TestReviewT52TheHolderIsKilled(t *testing.T) {
	const env = "HFS_REVIEW_T52_DIR"
	if dir := os.Getenv(env); dir != "" {
		root, err := vfs.NewOS(t.Context(), dir)
		if err != nil {
			t.Fatal(err)
		}
		s, err := OpenStore(t.Context(), root, cluster, id(nodeC))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.put(t.Context(), rightsAnswer(t)); err != nil {
			t.Fatal(err)
		}
		child := exec.Command("sleep", "60")
		if err := child.Start(); err != nil {
			t.Fatal(err)
		}
		fmt.Printf("ready %d\n", child.Process.Pid)
		time.Sleep(time.Minute)
		return
	}
	dir := t.TempDir()
	cmd := exec.Command(os.Args[0], "-test.run=^TestReviewT52TheHolderIsKilled$")
	cmd.Env = append(os.Environ(), env+"="+dir)
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	var pid int
	for lines := bufio.NewScanner(out); pid == 0 && lines.Scan(); {
		_, _ = fmt.Sscanf(lines.Text(), "ready %d", &pid)
	}
	if pid == 0 {
		t.Fatalf("the holder did not start: %v", cmd.Wait())
	}
	orphan, _ := os.FindProcess(pid)
	t.Cleanup(func() { _ = orphan.Kill() })
	root, err := vfs.NewOS(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = root.Close() })
	if _, err := OpenStore(t.Context(), root, cluster, id(nodeC)); !errors.Is(err, vfs.ErrLocked) {
		t.Fatalf("while the holder lives: %v", err)
	}
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = cmd.Wait()
	s, err := OpenStore(t.Context(), root, cluster, id(nodeC))
	if err != nil {
		t.Fatalf("after the kill: %v", err)
	}
	if _, ok := s.get(rightsAnswer(t).Key); !ok {
		t.Fatal("the answer is gone")
	}
	_ = s.Close()
}
