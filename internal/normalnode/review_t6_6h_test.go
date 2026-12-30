package normalnode

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Review of T6 slice 6h (b35b9118). A test with "Shows" in its name passes while its finding is open.

// hungRoot is a control root whose directory syncs hang from hang on until let is closed.
type hungRoot struct {
	participant.Root
	mu    sync.Mutex
	hang  bool
	hangs chan struct{}
	let   chan struct{}
	fail  string // a sync of a directory that ends with this name fails
}

func (r *hungRoot) SyncDir(ctx context.Context, name string) error {
	r.mu.Lock()
	hang := r.hang
	r.hang = false
	r.mu.Unlock()
	if hang {
		close(r.hangs)
		<-r.let
	}
	if r.fail != "" && strings.HasSuffix(name, r.fail) {
		return errors.New("input/output error")
	}
	return r.Root.SyncDir(ctx, name)
}

// answersOn gives n an answer store on a disk that a test commands. The node's own reader of attempts
// ends first, as it would read the store while it is changed here.
func (h *heldNode) answersOn(n *Node) *hungRoot {
	h.t.Helper()
	alone(h.t, n)
	disk, err := vfs.NewOS(h.t.Context(), h.t.TempDir())
	if err != nil {
		h.t.Fatal(err)
	}
	root := &hungRoot{Root: disk, hangs: make(chan struct{}), let: make(chan struct{})}
	h.answersAt(n, root)
	return root
}

// answersAt gives n, whose own reader of attempts has ended, an answer store on root.
func (h *heldNode) answersAt(n *Node, root participant.Root) {
	h.t.Helper()
	store, err := participant.OpenStore(h.t.Context(), root, id(1), n.Identity().Node)
	if err != nil {
		h.t.Fatal(err)
	}
	h.t.Cleanup(func() { _ = store.Close() })
	if err := n.takeover.answers.Close(); err != nil {
		h.t.Fatal(err)
	}
	n.takeover.answers = store
	n.takeover.installed(record.Hash{})
	if err := n.knowClosure(h.auth); err != nil {
		h.t.Fatal(err)
	}
}

// The write of an answer fails behind its rename: the file is there, and nobody knows whether it stays.
// The status does not say that nothing was answered: it is STORE_FAILED, by its own name also in the line of
// the attempt, and never a restart alone.
func TestReviewT66hAnAnswerWithAnUncertainEnd(t *testing.T) {
	h := newHeldNode(t, &TakeoverOptions{Pause: time.Nanosecond})
	h.grants.say(errAway)
	n := h.start()
	root, r := h.answersOn(n), h.ask(n, participant.StepGate)
	root.fail = r.Key.Attempt.String()
	if _, err := askDoor(t.Context(), h.steps(n), r); !errors.Is(err, participant.ErrFailed) {
		t.Fatal(err)
	}
	h.grants.say(nil)
	if ok, err := n.InstallAuthority(); ok {
		t.Fatal(ok, err)
	}
	s := n.AdminNotInstalled()
	if s.Reason != HeldStoreFailed || !strings.Contains(s.Needs, "see to the disk and keep it") {
		t.Fatalf("%+v", s)
	}
	l := n.AdminTakeover().Attempts[0]
	if l.Refused != "PERSON(store-failed)" || !strings.Contains(l.Needs, "see to the disk and keep it") || len(l.Answered) != 0 {
		t.Fatalf("%+v", l)
	}
}

// A node that runs for long, and a controller that asks now: somebody asks. The mark comes from the
// last request and not from the start.
func TestReviewT66hSomebodyAsks(t *testing.T) {
	h := newHeldNode(t, &TakeoverOptions{Pause: time.Nanosecond})
	h.grants.say(errAway)
	n := h.start()
	n.takeover.started = time.Now().Add(-10 * nobodyAsks)
	if _, err := askDoor(t.Context(), h.steps(n), h.ask(n, participant.StepGate)); err != nil {
		t.Fatal(err)
	}
	if l := n.AdminTakeover().Attempts[0]; len(l.Marks) != 0 || l.SilentSeconds > 60 {
		t.Fatalf("%+v", l)
	}
}

// Finding 62, cured with C64 and turned round. Part 15: the status waits for no answer that is being
// stored. While the disk hangs in its sync the status comes, and says what was stopped and is not answered.
func TestReviewT66hTheStatusWaitsForNoAnswer(t *testing.T) {
	h := newHeldNode(t, &TakeoverOptions{Pause: time.Nanosecond})
	h.grants.say(errAway)
	n := h.start()
	root := h.answersOn(n)
	root.mu.Lock()
	root.hang = true
	root.mu.Unlock()
	done := make(chan error, 1)
	go func() {
		_, err := askDoor(t.Context(), h.steps(n), h.ask(n, participant.StepGate))
		done <- err
	}()
	<-root.hangs
	if n.AdminNotInstalled() == nil { // it does not wait, as before
		t.Fatal("no status")
	}
	told := make(chan *admin.Takeover, 1)
	go func() { told <- n.AdminTakeover() }()
	select {
	case s := <-told:
		if a := s.Attempts; len(a) != 1 || len(a[0].Answered) != 0 || len(a[0].Unanswered) != 1 {
			t.Errorf("%+v", a)
		}
	case <-time.After(gcWait):
		t.Error("the status waits for the disk")
	}
	close(root.let)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if a := n.AdminTakeover().Attempts; len(a) != 1 || strings.Join(a[0].Answered, "") != "D3" {
		t.Fatalf("%+v", a)
	}
}

// Finding 63, first half. An answer of a newer build is not damaged, and part 12 says: start the newer
// build again. Cured with C65 and turned round: the status says so, and names no copy.
func TestReviewT66hANewerAnswerIsNotDamaged(t *testing.T) {
	h := newHeldNode(t, &TakeoverOptions{Pause: time.Nanosecond})
	h.grants.say(errAway)
	n := h.start()
	if _, err := askDoor(t.Context(), h.steps(n), h.ask(n, participant.StepGate)); err != nil {
		t.Fatal(err)
	}
	if err := n.Close(); err != nil {
		t.Fatal(err)
	}
	files, err := filepath.Glob(filepath.Join(h.cfg.ControlDir, participant.Directory, "*", "*", "s*"))
	if err != nil || len(files) != 1 {
		t.Fatal(files, err)
	}
	raw, err := os.ReadFile(files[0])
	if err != nil {
		t.Fatal(err)
	}
	base := filepath.Base(files[0]) // sNNNNN and the ending: a step that this build does not know
	if err := os.WriteFile(filepath.Join(filepath.Dir(files[0]), "s00999"+base[6:]), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	n = alone(t, h.start()) // its own reader would read h.auth while the test changes it below
	newer := false
	for _, err := range n.BlockedAttempts() {
		newer = newer || errors.Is(err, participant.ErrNewer)
	}
	if !newer {
		t.Fatalf("%v", n.BlockedAttempts())
	}
	h.grants.say(nil)
	h.change(func(a *record.NormalAuthority) { *a = successorOf(h) }) // which no readable answer names
	if raw, err = record.EncodeNormalAuthority(h.auth); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(h.cfg.Replication.AuthorityFile, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if ok, err := n.InstallAuthority(); ok {
		t.Fatal(ok, err)
	}
	s := n.AdminNotInstalled()
	if s.Reason != HeldAnswer || !strings.Contains(s.Needs, "start the newer build again") || strings.Contains(s.Needs, "from a copy") {
		t.Fatalf("%+v", s)
	}
}

type crossedGrants struct{ *moodyGrants }

func (g crossedGrants) GetGrant(_ context.Context, v fsapi.UUID) (a coord.Allocation, _ error) {
	a.Revision = 1
	a.Grant.Cluster, a.Grant.Volume = id(1), v
	a.Grant.History.Generation, a.Grant.History.Configuration = id(99), id(15) // of another generation
	a.Grant.History.Epoch, a.Grant.History.CoordinatorTerm = 9, 9
	return a, nil
}

// Finding 63, second half. A floor that etcd contradicts is in quarantine too, and every file is whole. The
// status told the person to put "the damaged one" back from a copy, which can only be an older one. Cured with
// C65 and turned round: a copy is only for a file that the error calls damaged.
func TestReviewT66hAQuarantineWithoutADamagedFile(t *testing.T) {
	h := newHeldNode(t, &TakeoverOptions{Pause: time.Nanosecond})
	h.cfg.Replication.Promises.Grants = crossedGrants{h.grants}
	n := h.start()
	s := n.AdminNotInstalled()
	if s == nil || s.Reason != HeldQuarantined || !strings.Contains(s.Error, "another lineage") || !strings.Contains(s.Needs, "every file is whole: put no older one back") {
		t.Fatalf("%+v", s)
	}
}

// Finding 64. Part 15 makes one exception to every restart: the node of B while A's disk cannot be read. A
// refusal says it, and since C65 the reasons of a held node, which say "restart" too. Turned round.
func TestReviewT66hEachRestartHasTheException(t *testing.T) {
	for _, reason := range []string{HeldUnanswered, HeldStoreFailed, HeldAnswer, HeldQuarantined, HeldEmergency} {
		if needs := heldNeeds(reason, ""); !strings.Contains(needs, "restart") || !strings.Contains(needs, "node of B") {
			t.Errorf("%s: %q", reason, needs)
		}
	}
}

// Everybody looks at the status, etcd is read for it, controllers of many attempts ask, the
// successor is installed and the node closes, all at once. Nothing hangs, no line is without its attempt, and
// after the successor there is none.
func TestReviewT66hTheStatusBesideEverything(t *testing.T) {
	for range 8 {
		h := newHeldNode(t, &TakeoverOptions{Pause: time.Nanosecond})
		h.grants.say(errAway)
		n := h.start()
		door, stop := h.steps(n), make(chan struct{})
		var asks, looks sync.WaitGroup
		etcd := &statusEtcd{members: []fsapi.UUID{id(13)}}
		for i := range byte(6) {
			asks.Go(func() {
				for _, step := range []uint16{participant.StepGate, participant.StepPreserve, participant.StepGate} {
					r := h.ask(n, step)
					r.Key.Attempt = id(120 + i)
					_, _ = askDoor(t.Context(), door, r)
				}
			})
		}
		for i := range 3 {
			looks.Go(func() {
				for {
					select {
					case <-stop:
						return
					default:
					}
					if i == 0 {
						n.readAttempts(t.Context(), etcd)
					}
					n.AdminNotInstalled()
					s := n.AdminTakeover()
					if len(s.Attempts) > adminAttempts || s.AttemptsOmitted > 2 {
						t.Errorf("%+v", s)
					}
					for _, a := range s.Attempts {
						if len(a.Answered)+len(a.Unanswered) == 0 && a.Unreadable == "" {
							// Another attempt answered about the same gates.
							if s.AttemptsOmitted == 0 && len(s.Attempts) == 1 {
								t.Errorf("a line that says nothing: %+v", a)
							}
						}
					}
				}
			})
		}
		asks.Wait()
		h.grants.say(nil)
		next := successorOf(h)
		if err := n.promiseStartup(t.Context(), next); err != nil {
			t.Fatal(err)
		}
		if err := n.repl.Install(next); err != nil {
			t.Fatal(err)
		}
		if s := n.AdminTakeover(); len(s.Attempts) != 0 || n.AdminNotInstalled() != nil {
			t.Fatalf("after the successor: %+v", s)
		}
		close(stop)
		looks.Wait()
		if err := n.Close(); err != nil {
			t.Fatal(err)
		}
	}
}
