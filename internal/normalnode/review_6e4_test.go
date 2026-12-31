package normalnode

import (
	"bytes"
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/origintxn/keepstore"
	"git.buetow.org/homelabfs/internal/sim"
	"git.buetow.org/homelabfs/internal/transport"
	"git.buetow.org/homelabfs/internal/vfs"
)

// cutTake loses the power of a disk at its n-th change.
type cutTake struct {
	*vfs.Simulator
	left int
}

var errCut6e4 = errors.New("the power is gone")

func (c *cutTake) step() error {
	if c.left--; c.left <= 0 {
		return errCut6e4
	}
	return nil
}

func (c *cutTake) Open(ctx context.Context, name string, flags int, mode os.FileMode) (vfs.File, error) {
	if flags&os.O_CREATE != 0 {
		if err := c.step(); err != nil {
			return nil, err
		}
	}
	return c.Simulator.Open(ctx, name, flags, mode)
}

func (c *cutTake) Rename(ctx context.Context, from, to string) error {
	if err := c.step(); err != nil {
		return err
	}
	return c.Simulator.Rename(ctx, from, to)
}

func (c *cutTake) SyncDir(ctx context.Context, name string) error {
	if err := c.step(); err != nil {
		return err
	}
	return c.Simulator.SyncDir(ctx, name)
}

// given6e4 is given beside a catch-up that reads the same stores.
func (w *cutWorld) given6e4() []byte {
	return w.given(w.authority)
}

// C lost its stores alone, in an authority whose nodes agreed, trimmed and removed. The power of C goes at each change of the
// Take, and A dies right then. Whatever stores are handed in, the recovery has the history of the full replay, or waits.
func TestReview6e4ARecoveryBehindACutTake(t *testing.T) {
	w, ofC := newHandoverWorld(t, 6410)
	w.serve()
	if !w.work(1) {
		t.Fatal("dark")
	}
	w.known(4)
	w.trimmedAll(nil)
	w.stop2()
	w.cut(true)
	if _, err := w.find(func(e *runEvidence) { e.Takeovers = w.takeovers }); err != nil {
		t.Fatal(err)
	}
	w.stop()
	w.serve()
	if err := keepstore.Take(t.Context(), bytes.NewReader(w.given6e4()), review6bHash(t, w.authority), ofC(), w.stores[roleC]); err != nil {
		t.Fatal(err)
	}
	if !w.work(2) {
		t.Fatal("dark")
	}
	w.known(4)
	w.trimmedAll(nil)
	raw := w.given6e4()
	x := w.authority
	w.stop2()
	w.cut(true)
	_, whole := w.recovered()
	_ = ofC().Close()
	seen := map[string]int{}
	for n, done := 1, false; !done; n++ {
		d := w.newSimulator(uint64(6411 + n)) //nolint:gosec // small
		c := &cutTake{Simulator: d, left: 1 << 30}
		take := func(at int) error {
			s, err := keepstore.OpenStarts(t.Context(), c, "starts", keepstore.StartLimits{Images: w.images()})
			if err != nil {
				t.Fatal(err)
			}
			own, err := keepstore.OpenTakeovers(t.Context(), c, "takeovers", keepstore.Limits{})
			if err != nil {
				t.Fatal(err)
			}
			c.left = at
			err = keepstore.Take(t.Context(), bytes.NewReader(raw), review6bHash(t, x), own, s)
			c.left = 1 << 30
			_ = s.Close()
			_ = own.Close()
			return err
		}
		err := take(n)
		done = err == nil
		d.Crash()
		s, oerr := keepstore.OpenStarts(t.Context(), d, "starts", keepstore.StartLimits{Images: w.images()})
		if oerr != nil {
			t.Fatal(n, oerr)
		}
		_, agreed := s.Agreed()
		if done && !agreed {
			t.Fatal("taken, and not agreed")
		}
		for what, stores := range map[string][]keptStarts{"C": {s}, "B and C": {w.stores[roleB], s}, "A and C": {s, w.stores[roleA]}} {
			got, err := w.find(func(e *runEvidence) { e.Takeovers, e.Starts = nil, stores })
			switch {
			case err == nil:
				sameHistory(t, what, got, whole)
				seen[what]++
			case what == "A and C" || !errors.Is(err, fsapi.Unavailable): // A trimmed last, and below what only it knows
				t.Errorf("cut %d, the stores of %s, agreed %v: %v", n, what, agreed, err)
			default:
				seen[what+" waits"]++
			}
		}
		_ = s.Close()
	}
	t.Log(seen)
}

// reboot starts C again on its own within the authority that runs, with what is on its disks now.
func (w *cutWorld) reboot(m int) {
	w.t.Helper()
	w.boot(m)
	var err error
	if w.stores[m], err = keepstore.OpenStarts(w.t.Context(), w.disks[m], "starts", keepstore.StartLimits{Images: w.images()}); err != nil {
		w.t.Fatal(err)
	}
	c := &startsConfig{store: w.stores[m], takeovers: w.takeovers, frames: 1, pause: time.Millisecond}
	w.edit(m, c)
	w.nodes[m].r.roles.cfg.runs.starts = c
	o := CatchUpOptions{Interval: 10 * time.Millisecond, Report: w.report(m), Dial: func(context.Context, fsapi.UUID) (*transport.Conn, error) { return nil, ErrNotReady }}
	w.options(m, &o)
	if w.svc[m], err = newCatchUp(w.nodes[m].r, w.net.carriers[m], o); err != nil {
		w.t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	w.svc[m].cancel = cancel
	w.svc[m].run(ctx)
	if err := w.nodes[m].r.Install(w.authority); err != nil {
		w.t.Fatal(err)
	}
	for _, i := range []int{roleA, roleB} {
		if err := w.nodes[i].r.ExpectIncarnation(w.nodes[m].launch); err != nil {
			w.t.Fatal(err)
		}
	}
	w.net.open(roleA, m)
	w.net.open(roleB, m)
}

// C was there at the takeover and wrote, but no start of the authority was agreed yet, so nobody trimmed any of its journals. Then C comes with
// a new disk. It takes the start of the takeover. Without its own old journal it still proves nothing (N1): each node sends only its own, so nobody
// brings that one back. Then no start is agreed, C says why, and the next takeover waits. With its old journals it is well.
func TestReview6e4ANewDiskWithinAnAuthorityWithoutAStart(t *testing.T) {
	for what, disk := range map[string]bool{"new stores": false, "a new disk": true} {
		t.Run(what, func(t *testing.T) {
			w, ofC := newHandoverWorld(t, 6420)
			w.serve()
			if !w.work(1) {
				t.Fatal("dark")
			}
			w.known(4)
			w.stop2()
			w.cut(true)
			if _, err := w.find(func(e *runEvidence) { e.Takeovers = w.takeovers }); err != nil {
				t.Fatal(err)
			}
			w.stop()
			_ = ofC().Close()
			w.disks[roleC] = w.newSimulator(6421)
			w.serve()
			if !w.work(2) {
				t.Fatal("dark")
			}
			for range 4 {
				w.more()
			}
			w.until("word that C lacks something", func() bool { return w.reported(roleC, "WAITING(start)") })
			old := w.svc[roleC].current().own.Stream()
			w.aside(roleC)
			_ = w.svc[roleC].Close()
			_ = w.stores[roleC].Close()
			if disk {
				w.powerWorld.disks[roleC] = w.newSimulator(6422)
				w.configs[roleC].Journal = sim.UUID(6422, "journal") // a new control directory has another one
			}
			w.reboot(roleC)
			if err := keepstore.Take(t.Context(), bytes.NewReader(w.given6e4()), review6bHash(t, w.authority), ofC(), w.stores[roleC]); err != nil {
				t.Fatal(err)
			}
			hash := review6bHash(t, w.authority)
			var said time.Time // C can say it for a moment too while its copies are a little behind, so go on for a while
			for end := time.Now().Add(gcWait); time.Now().Before(end) && (said.IsZero() || time.Since(said) < time.Second); time.Sleep(time.Millisecond) {
				for _, svc := range w.svc {
					svc.step(t.Context())
				}
				w.carry()
				// A start at the transaction before C's first write has no frame of C, so C can prove it without its old disk.
				if at, _ := w.stores[roleA].Agreed(); at.Authority == hash && (!disk || at.At(old) != nil) {
					if disk {
						t.Fatal("a start is agreed that C cannot have proved")
					}
					return
				}
				if disk && said.IsZero() && w.reported(roleC, "a choice that only its certificate has") {
					said = time.Now()
				}
			}
			if !disk || !w.reported(roleC, "a choice that only its certificate has") {
				t.Fatal("no start is agreed, or nobody says why")
			}
			// The next takeover behind that: the right history, or it waits.
			w.stop2()
			w.cut(true)
			look5cOn(w.powerWorld)
			whole, err := w.find(func(e *runEvidence) {
				e.Takeovers, e.Starts = nil, nil
				for i := range e.Disks {
					e.Disks[i].Root = w.untrimmed(i)
				}
			})
			if err != nil {
				t.Fatal(err)
			}
			if got, err := w.find(func(*runEvidence) {}); err == nil {
				sameHistory(t, "the next takeover", got, whole)
				if at, _ := w.stores[roleA].Agreed(); at.Authority != hash { // behind that early start it needs no more of C
					t.Error("part 14, item 5 says that it waits")
				}
			} else if !errors.Is(err, fsapi.Unavailable) {
				t.Error(err)
			}
		})
	}
}
