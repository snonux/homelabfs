package takeover

// Attacks of the review of the cures (task ad5; docs/reviews/REVIEW-ad5-t18.md, "The cures"). A test with Shows in its name
// passes while the finding is there; the cure turns it round.

import (
	"context"
	"errors"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/transition"
)

// B told of a later launch of A, whose session is over now. C3 does not name it, so C4 waits, as it should. The next command, by
// the same process, waits for it too, and so does one after a restart of the controller.
func TestReviewCuresTheNextCommandKnowsTheLaunch(t *testing.T) {
	w, b := fenced(t)
	s := w.atC()
	later := launch(nodeA, 77)
	w.nodes[id(nodeB)].facts.Launches = []record.Launch{later}
	a := s.start(w.command())
	w.nodes[id(nodeB)].facts.Launches = nil
	if got := s.waits(a); got != BlockDiscovery || !strings.Contains(a.detail, later.Incarnation.String()) {
		t.Fatalf("%s, %s", got, a.detail)
	}
	cmd := w.command()
	cmd.Supersedes = []record.UUID{a.ID()}
	a = s.start(cmd)
	if got := s.waits(a); got != BlockDiscovery || !strings.Contains(a.detail, later.Incarnation.String()) {
		t.Fatalf("%s, %s", got, a.detail)
	}
	s = w.nextC(b, s, 90)
	cmd.Supersedes = []record.UUID{a.ID()}
	s.missed(b, s.start(cmd), later)
}

// An attempt of a build that did not write the pair, whose log of the asks a person moved away: the launch of C that it asked is
// missing, and the look says so before anything is written.
func TestReviewCuresALogWithoutThePairSaysSo(t *testing.T) {
	w, _ := fenced(t)
	s := w.atB()
	x := id(199)
	if _, err := s.cfg.Attempts.Create(t.Context(), x, s.self, headerOf(w)); err != nil { // as before 6a7b8f2b
		t.Fatal(err)
	}
	w.nodes[id(nodeC)].facts.By = launch(nodeC, 90)
	cmd := w.command()
	cmd.Supersedes = []record.UUID{x}
	_, err := s.Start(t.Context(), cmd)
	refused := new(Refused)
	if !errors.As(err, &refused) || len(refused.Lines) != 1 || refused.Lines[0].Name != BlockDiscovery || !strings.Contains(refused.Lines[0].Reason, x.String()) {
		t.Fatal(err)
	}
}

// Openings that take about as long as their commands wait or stay: each client that open gave is closed in the end, no
// command gets one that is closed, and none has two at once. The last one goes on.
func TestReviewCuresNoClientStaysOfAnOpeningThatIsLate(t *testing.T) {
	w := newWorld(t)
	var mu sync.Mutex
	var all []*client
	var at atomic.Int32
	r := NewRights(func(context.Context) (RightsClient, error) {
		n := at.Add(1)
		time.Sleep(time.Duration(n%9) * 400 * time.Microsecond)
		if n%5 == 0 {
			return nil, errors.New("no such file")
		}
		mu.Lock()
		defer mu.Unlock()
		c := &client{MemoryClient: w.connect(coord.Controller)}
		all = append(all, c)
		return leased{c, &lease{}}, nil
	})
	r.wait = 2 * time.Millisecond
	before, got, refused := runtime.NumGoroutine(), 0, 0
	for i := range 1500 {
		ctx, cancel := context.WithTimeout(t.Context(), time.Duration(1000+i%5*500)*time.Microsecond)
		end, err := r.Begin(ctx, id(volume))
		cancel()
		if err != nil {
			refused++
			time.Sleep(200 * time.Microsecond)
			if e := new(Refused); !errors.As(err, &e) && !errors.Is(err, context.DeadlineExceeded) {
				t.Fatal(err)
			}
			continue
		}
		got++
		if _, err := r.GetPolicy(t.Context()); err != nil {
			t.Fatalf("a client that is closed: %v", err)
		}
		if err := end(); err != nil {
			t.Fatal(err)
		}
	}
	if got == 0 || refused == 0 {
		t.Fatal(got, refused)
	}
	time.Sleep(50 * time.Millisecond)
	mu.Lock()
	defer mu.Unlock()
	if i := slices.IndexFunc(all, func(c *client) bool { _, err := c.GetPolicy(t.Context()); return !errors.Is(err, coord.ErrUnavailable) }); i >= 0 {
		t.Fatalf("client %d of %d stays open", i, len(all))
	}
	if n := runtime.NumGoroutine(); n > before+2 {
		t.Fatalf("%d goroutines, %d before", n, before)
	}
	t.Logf("%d commands had a client, %d had none", got, refused)
}

func headerOf(w *world) transition.AttemptHeader {
	return transition.AttemptHeader{Trigger: transition.TriggerSequencer, Members: []record.UUID{id(volume)}, Predecessors: []record.Hash{w.hash}}
}
