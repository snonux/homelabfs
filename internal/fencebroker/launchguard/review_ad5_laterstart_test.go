package launchguard

// The review of "a later start of the guest" (docs/reviews/REVIEW-ad5-later-start.md): the real guard over the real files, and a host
// that keeps the truth. A guard is killed at each of its steps, what it began goes on without it, and somebody types "vm start" at any time.

import (
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fencebroker"
	"git.buetow.org/homelabfs/internal/fencebroker/filestore"
)

// truth is the host. handed is the launch that the host gave the guest last, which happens before the permit is made.
type truth struct {
	mu       sync.Mutex
	w        *world
	handed   Identity
	runs     bool
	starting bool // a "vm start" that has read nothing yet: it names the guest
	ever     map[Identity]int
	bad      []string
}

func (h *truth) permit() bool {
	_, err := os.Lstat(h.w.guard().permitPath("hfs-test0"))
	return err == nil
}

// comesUp is what a "vm start" of anybody ends in. The caller holds mu.
func (h *truth) comesUp() {
	h.starting = false
	if h.permit() && !h.runs {
		h.runs = true
		h.ever[h.handed]++
		if later := h.laterThan(h.handed); later != "" {
			h.bad = append(h.bad, "a launch comes up behind the proof of its end: "+later)
		}
	}
}

// audits are the records as they lie there, also while a guard has the locks.
func (h *truth) audits() (out []fencebroker.AuditRecord) {
	s, err := filestore.ReadUnprivileged(h.w.store, h.w.copy)
	if err != nil {
		return nil // a guard writes now; the next look has it
	}
	m := fencebroker.NewMemStore()
	names, err := s.List("")
	for _, n := range names {
		if raw, gerr := s.Get(n); gerr == nil {
			err = errors.Join(err, m.Put(n, raw))
		}
	}
	if err != nil {
		h.w.t.Error(err)
		return nil
	}
	c := fencebroker.NewMemStore()
	raw, _ := m.Get(fencebroker.AllowlistPath)
	_ = c.Put(fencebroker.AllowlistPath, raw)
	both, err := fencebroker.WithCopy(m, c)
	if err != nil {
		h.w.t.Error(err)
		return nil
	}
	b, err := fencebroker.New(fencebroker.Config{Profile: fencebroker.ProfileNative, Store: both, Executor: brokerHost{}, Collateral: brokerHost{}, Authorizer: brokerHost{},
		Clock: &brokerClock{now: time.Unix(1_800_000_000, 0)}, Key: brokerKey, HostBoot: uid(0x82), Boot: uid(0x83), Plans: []fencebroker.Plan{plan}})
	if err != nil {
		h.w.t.Error(err)
		return nil
	}
	if out, err = b.Audit(); err != nil {
		h.w.t.Error(err)
	}
	return out
}

// laterThan names the start that says that id is over, empty without one.
func (h *truth) laterThan(id Identity) string {
	mine := false
	for _, a := range h.audits() {
		l := a.Start.Launch
		switch {
		case a.Event != fencebroker.EventStartedInTurn || a.VM != uid(0x10):
		case l == launchOf(id):
			mine = true
		case mine:
			return fmt.Sprint(l.Launch)
		}
	}
	return ""
}

// one is the host as one guard process sees it. It dies at step left.
type one struct {
	*truth
	id   Identity
	left int
}

func (o *one) dies() {
	if o.left--; o.left == 0 {
		runtime.Goexit()
	}
}

func (o *one) Look(name string) (Facts, error) {
	o.dies()
	o.mu.Lock()
	f := Facts{Target: o.w.host.facts[name].Target, Stopped: !o.runs, Closed: true, Context: o.runs}
	if o.starting {
		f.Others = []string{"77"}
	}
	if o.runs {
		f.PID = "42"
	}
	if o.runs && o.laterThan(o.handed) != "" {
		o.bad = append(o.bad, "a launch runs that is over by the records")
	}
	o.mu.Unlock()
	o.dies()
	return f, nil
}

func (o *one) Start(string) (bool, error) {
	o.mu.Lock()
	o.starting = true
	o.mu.Unlock()
	o.dies() // the child goes on without its guard
	o.mu.Lock()
	o.comesUp()
	o.mu.Unlock()
	o.dies()
	return true, nil
}

func (o *one) guard() Guard {
	return Guard{Store: o.w.store, Copy: o.w.copy, Host: o, uid: os.Getuid(), Say: func(f string, _ ...any) {
		if !strings.Contains(f, "permitted") {
			return
		}
		o.dies()
		o.mu.Lock()
		o.handed = o.id
		o.mu.Unlock()
		o.dies()
	}, exclude: filestore.ExcludeUnprivileged, sleep: func(time.Duration) { runtime.Gosched() },
		kernel: func() (fencebroker.Kernel, error) { return boot(2), nil }, volatile: func(string) error { return nil }}
}

// runsGuard is one guard process, to its end.
func (h *truth) runsGuard(t *testing.T, id Identity, left int) (err error) {
	err = errors.New("killed")
	done := make(chan struct{})
	go func() {
		defer close(done)
		o := &one{truth: h, id: id, left: left}
		_, err = o.guard().Launch(t.Context(), "hfs-test0", id)
	}()
	<-done
	return err
}

func (h *truth) says(t *testing.T, did []string) {
	t.Helper()
	if len(h.bad) > 0 {
		t.Fatal(h.bad, did)
	}
}

func TestReviewNoLaunchComesBackBehindARealGuard(t *testing.T) {
	proofs, twice, killed := 0, 0, 0
	for seed := range uint64(30) {
		rnd := rand.New(rand.NewPCG(seed, 5))
		h := &truth{w: newWorld(t), ever: map[Identity]int{}}
		var did []string
		for range 25 {
			switch n := rnd.IntN(8); n {
			case 0, 1, 2, 3:
				i, left := byte(1+rnd.IntN(4)), rnd.IntN(14)
				err := h.runsGuard(t, identity(i), left)
				if err != nil && err.Error() == "killed" {
					killed++
				}
				did = append(did, fmt.Sprintf("guard %d dies at %d: %v", i, left, err))
			case 4, 5:
				h.mu.Lock()
				h.comesUp()
				h.mu.Unlock()
				did = append(did, "vm start")
			default:
				h.runs = false
				did = append(did, "it ends")
			}
			if h.runs && h.laterThan(h.handed) != "" {
				h.bad = append(h.bad, "a launch runs that is over by the records")
			}
			h.says(t, did)
		}
		for id, n := range h.ever {
			if n > 1 {
				twice++
			}
			if h.laterThan(id) != "" {
				proofs++
			}
		}
	}
	t.Log(proofs, "launches over by a later start,", twice, "that came up twice before,", killed, "guards killed")
	if proofs < 15 || twice < 3 || killed < 50 {
		t.Fatal("the test tests nothing")
	}
}

// Guards for the same guest at the same moment, one of them for a launch that ran already.
func TestReviewGuardsAtOnce(t *testing.T) {
	for range 15 {
		h := &truth{w: newWorld(t), ever: map[Identity]int{}}
		if err := h.runsGuard(t, identity(1), 0); err != nil {
			t.Fatal(err)
		}
		h.runs = false
		var all sync.WaitGroup
		for _, n := range []byte{1, 2, 3} {
			all.Go(func() { _ = h.runsGuard(t, identity(n), 0) })
		}
		all.Wait()
		h.mu.Lock()
		if !h.runs || h.laterThan(h.handed) != "" {
			h.bad = append(h.bad, "nobody runs, or one that is over")
		}
		h.mu.Unlock()
		h.says(t, nil)
	}
}
