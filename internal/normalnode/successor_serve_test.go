package normalnode

// What a node begins with under a successor, and how one ask for it runs (task ad5, T12). The whole way over three daemons with a real
// etcd is TestProofServe of internal/daemoncli.

import (
	"context"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/fsservice"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/recovery/fence"
	"git.buetow.org/homelabfs/internal/recovery/nextview"
	"git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/replication/sequencer"
	"git.buetow.org/homelabfs/internal/storage"
)

// flight is a server whose work is what the test says.
func flight(work func(context.Context, *serveRun) (Served, error)) *successorServer {
	v := &successorServer{n: &Node{repl: &Replication{}}, work: work}
	v.ctx, v.stop = context.WithCancel(context.Background())
	return v
}

func askedFor(attempt byte) ActivatedSuccessor { return ActivatedSuccessor{Attempt: id(attempt)} }

// An ask that has the place which the install needs gets a wait and must not hang. The same work goes on, and a repeat gets its end.
// An error is told once, and the ask after that begins anew.
func TestAnAskForTheSuccessorDoesNotWaitForItself(t *testing.T) {
	place, runs, broken := make(chan struct{}), 0, errors.New("the disk")
	v := flight(func(ctx context.Context, r *serveRun) (Served, error) {
		if runs++; runs > 1 {
			return Served{}, ErrNotActivated
		}
		r.waitsNow()
		r.waitsNow()
		<-place
		return Served{}, broken
	})
	for range 2 {
		if _, err := v.ServeSuccessor(t.Context(), askedFor(1)); !errors.Is(err, ErrServeWaits) {
			t.Fatal(err)
		}
	}
	if _, err := v.ServeSuccessor(t.Context(), askedFor(2)); !errors.Is(err, ErrServeWaits) {
		t.Fatalf("another attempt beside one that runs: %v", err)
	}
	close(place)
	<-v.last.done
	if _, err := v.ServeSuccessor(t.Context(), askedFor(1)); !errors.Is(err, broken) || runs != 1 {
		t.Fatalf("%d runs, %v", runs, err)
	}
	if _, err := v.ServeSuccessor(t.Context(), askedFor(1)); !errors.Is(err, ErrNotActivated) || runs != 2 {
		t.Fatalf("%d runs, %v", runs, err)
	}
}

// The end of a node lets no ask begin, and waits for the one that runs. A disk that does not return keeps the node open.
func TestTheEndWaitsForTheRolesOfASuccessor(t *testing.T) {
	hangs := make(chan struct{})
	v := flight(func(ctx context.Context, r *serveRun) (Served, error) {
		<-ctx.Done()
		<-hangs
		return Served{}, ctx.Err()
	})
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := v.ServeSuccessor(ctx, askedFor(1)); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	s := &takeoverStart{serves: v}
	if err := s.endServing(time.Now().Add(20 * time.Millisecond)); !errors.Is(err, ErrServeHangs) {
		t.Fatal(err)
	}
	close(hangs)
	if err := s.endServing(time.Now().Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if _, err := v.ServeSuccessor(t.Context(), askedFor(1)); !errors.Is(err, ErrNotReady) {
		t.Fatalf("after the end: %v", err)
	}
	if err := new(takeoverStart).endServing(time.Now()); err != nil {
		t.Fatal(err)
	}
}

// A node that could serve a successor only in part says so at once, and not after it was stopped.
func TestWhoCanServeNoSuccessorSaysSo(t *testing.T) {
	etcd := &etcdHolds{}
	rights := func(record.NormalAuthority, record.Hash) ([]*fence.Participant, error) { return nil, nil }
	whole := func() *Node {
		return &Node{takeover: &takeoverStart{successors: &SuccessorFiles{}}, grants: &noGrant{}, client: &Client{}, repl: &Replication{etcdGate: &EtcdGate{},
			roles: &roleState{cfg: RoleConfig{rights: rights, Journals: &SharedJournals{}}}}}
	}
	n := whole()
	first, err := n.SuccessorServer(etcd)
	if err != nil {
		t.Fatal(err)
	}
	if again, err := n.SuccessorServer(etcd); err != nil || again != first {
		t.Fatal("a second server of one launch", err)
	}
	if _, err := new(Node).SuccessorServer(etcd); !errors.Is(err, ErrNoTakeover) {
		t.Error(err)
	}
	if _, err := whole().SuccessorServer(nil); !errors.Is(err, ErrServeNotBuilt) {
		t.Error(err)
	}
	for name, edit := range map[string]func(*Node){
		"etcd gate":        func(n *Node) { n.repl.etcdGate = nil },
		"grants":           func(n *Node) { n.grants = nil },
		"client path":      func(n *Node) { n.client = nil },
		"roles":            func(n *Node) { n.repl.roles = nil },
		"transactions":     func(n *Node) { n.repl.roles.cfg.runs = &runsConfig{} },
		"shared journals":  func(n *Node) { n.repl.roles.cfg.Journals = SegmentJournals{} },
		"lab mount":        func(n *Node) { n.client.mount = &LabMount{} },
		"stored authority": func(n *Node) { n.takeover.successors = nil },
	} {
		n := whole()
		edit(n)
		if _, err := n.SuccessorServer(etcd); !errors.Is(err, ErrServeNotBuilt) {
			t.Errorf("%s: %v", name, err)
		}
		n = whole()
		if err := n.cannotServe(); !errors.Is(err, ErrServeNotBuilt) {
			t.Errorf("nobody made a server: %v", err)
		}
		if _, err := n.SuccessorServer(etcd); err != nil || n.cannotServe() != nil {
			t.Fatal(err, n.cannotServe())
		}
		if edit(n); !errors.Is(n.cannotServe(), ErrServeNotBuilt) { // as a mount that came since
			t.Errorf("%s: the facts say that it can", name)
		}
	}
}

// The install of a successor meets a step, which leaves its mark at the door, and then it ends for another reason. The next ask is not BUSY
// for that.
func TestATryThatFailsTakesItsMarkBack(t *testing.T) {
	h := newHeldNode(t, &TakeoverOptions{Pause: time.Nanosecond})
	n := h.promisable()
	door, ask := h.steps(n), h.ask(n, participant.StepGate)
	v := &successorServer{n: n}
	away := errors.New("etcd is away")
	calls := 0
	n.emergencyBarred = func() error {
		if calls++; calls == 2 { // the place is taken
			tries := 0
			err := v.untilFree(t.Context(), &serveRun{s: ActivatedSuccessor{Hash: ptHash(t, h.auth)}, waits: make(chan struct{})}, func() error {
				if tries++; tries == 1 {
					return n.repl.Install(h.auth)
				}
				return away
			})
			if !errors.Is(err, away) || tries != 2 {
				t.Errorf("%d tries: %v", tries, err)
			}
		}
		return nil
	}
	for range 2 {
		if _, err := askDoor(t.Context(), door, ask); err != nil {
			t.Fatal(err)
		}
	}
	if calls < 2 {
		t.Fatal(calls)
	}
}

// A served successor is the only one, and a node that lost it does not say any more that it serves.
func TestAServedSuccessorIsTheOnlyOne(t *testing.T) {
	v := flight(nil)
	v.last = &serveRun{s: askedFor(1), done: make(chan struct{})}
	close(v.last.done)
	if _, err := v.begins(askedFor(2)); !errors.Is(err, ErrNotSuccessor) {
		t.Fatal(err)
	}
	if r, err := v.begins(askedFor(1)); err != nil || r != v.last {
		t.Fatal(err)
	}
}

// inheriting is what a node has that takes over the volume of a world that ended.
type inheriting struct {
	t     *testing.T
	in    nextview.Input
	next  record.NormalAuthority
	k     *succession
	files storage.Snapshot
}

func newInheriting(t *testing.T, seed uint64) *inheriting {
	t.Helper()
	w, disks, _ := endedHistory(t, seed)
	x := &inheriting{t: t, in: w.input(disks, nil)}
	x.next = w.nextAuthority(x.in.NamelessEnd)
	x.k = &succession{hash: ptHash(t, x.next), view: built(t, x.in), limits: x.in.Limits}
	var err error
	if x.files, _, _, err = x.k.begins(t.Context(), x.next); err != nil {
		t.Fatal(err)
	}
	return x
}

// opens opens the view of a, while edit changes what the trust is asked.
func (x *inheriting) opens(a record.NormalAuthority, edit func(*logicalview.Check)) error {
	c := logicalview.Config{Authority: a, Generation: id(94), Baseline: []storage.Snapshot{x.files}, Budget: viewBudget(x.t), Limits: x.in.Limits, NamelessEnd: x.in.NamelessEnd,
		Verifier: editedCheck{x.k.trust(viewTrustNever{}, x.files), edit}}
	view, err := x.k.opens(x.t.Context(), c)
	if err == nil {
		err = view.Close()
	}
	return err
}

// recovered edits a copy of the recovered state.
func recovered(edit func(*logicalview.RecoveryState)) func(*logicalview.Check) {
	return func(c *logicalview.Check) {
		if c.Recovery != nil {
			r := *c.Recovery
			edit(&r)
			c.Recovery = &r
		}
	}
}

// The trust of a node takes the view that it made itself, and nothing beside it.
func TestTheTrustOfASuccessorTakesOnlyTheInheritedView(t *testing.T) {
	x := newInheriting(t, 970)
	if err := x.opens(x.next, func(*logicalview.Check) {}); err != nil {
		t.Fatalf("its own view: %v", err)
	}
	for name, edit := range map[string]func(*logicalview.Check){
		"files at the start": func(c *logicalview.Check) {
			if c.Phase == logicalview.Baseline {
				c.Baseline = []storage.Snapshot{x.k.view.Inherited().Files} // in the old epoch
			}
		},
		"IDs":                     recovered(func(r *logicalview.RecoveryState) { r.Identities = r.Identities[1:] }),
		"files after the restore": recovered(func(r *logicalview.RecoveryState) { r.Versions = append(slices.Clone(r.Versions), r.Versions...) }),
		"proof": func(c *logicalview.Check) {
			if c.Recovery != nil {
				c.Evidence.Proof = []byte("plan")
			}
		},
	} {
		if err := x.opens(x.next, edit); !errors.Is(err, fsapi.Stale) {
			t.Errorf("other %s: %v", name, err)
		}
	}
	other := x.next
	other.RegistryRevision++
	if err := x.opens(other, func(*logicalview.Check) {}); !errors.Is(err, fsapi.Stale) {
		t.Errorf("another authority: %v", err)
	}
	if err := (*succession)(nil).trust(viewTrustNever{}, x.files).Check(t.Context(), logicalview.Check{}); !errors.Is(err, fsapi.Permission) {
		t.Errorf("without a takeover: %v", err)
	}
}

// The root of a volume stays the same one through a takeover, or no client would find its files.
func TestASuccessorKeepsTheRoot(t *testing.T) {
	x := newInheriting(t, 971)
	s, root := &roleState{}, x.k.view.Inherited().Files.Image.Root
	if s.rootOf(x.next, x.k.hash) == root {
		t.Error("an authority without a takeover makes its own root")
	}
	s.inherited.Store(x.k)
	if got := s.rootOf(x.next, x.k.hash); got != root {
		t.Errorf("the root under the successor is %v", got)
	}
}

type editedCheck struct {
	logicalview.Verifier
	edit func(*logicalview.Check)
}

func (e editedCheck) Check(ctx context.Context, c logicalview.Check) error {
	e.edit(&c)
	return e.Verifier.Check(ctx, c)
}

// A write waits for the word of each node, but for that of one that the takeover gave up, and only under its successor.
func TestTheFirstWriteWaitsForNobodyWhoIsGivenUp(t *testing.T) {
	b, looks := record.Launch{Node: id(2)}, func(*fsservice.LogicalPlanner) sequencer.Planner { return nil }
	r := &Replication{roles: &roleState{cfg: RoleConfig{planner: looks}}, local: b, checked: record.Hash{1}, hash: record.Hash{1}, authority: &record.NormalAuthority{Sequencer: b, Admitted: []record.UUID{id(1), id(2), id(3)}},
		confirmed: map[record.UUID]bool{}}
	waits := func(want ...record.UUID) {
		t.Helper()
		if absent, silent := r.unconfirmed(); !slices.Equal(absent, want) || len(silent) != 0 {
			t.Fatalf("it waits for %v and %v", absent, silent)
		}
	}
	waits(id(1), id(3))
	r.roles.inherited.Store(&succession{hash: record.Hash{2}, gone: []record.UUID{id(1)}})
	waits(id(1), id(3))
	r.roles.inherited.Store(&succession{hash: record.Hash{1}, gone: []record.UUID{id(1)}})
	waits(id(3))
}

// B takes no request of a node that the takeover gave up, whatever that node believes: its disk holds what nobody looked at. The other
// nodes ask as before.
func TestNobodyWhoIsGivenUpAsks(t *testing.T) {
	r := &Replication{roles: &roleState{}, hash: record.Hash{1}, authority: &record.NormalAuthority{}}
	planned := errors.New("planned")
	s := &SessionCarrier{repl: r, planner: func(context.Context, record.NormalControl) (Planning, error) { return Planning{}, planned }}
	asks := func(from byte, want error) {
		t.Helper()
		c := record.NormalControl{Header: record.ControlHeader{Sender: record.Launch{Node: id(from)}}, Payload: record.Request{}}
		if err := s.request(t.Context(), c); !errors.Is(err, want) {
			t.Fatalf("a request of node %d: %v", from, err)
		}
	}
	asks(1, planned)
	r.roles.inherited.Store(&succession{hash: record.Hash{1}, gone: []record.UUID{id(1)}})
	asks(1, ErrKeepsCopies)
	asks(3, planned)
}

// One place in the product asks a node for the server of a successor, and that one runs behind the keys of the fence broker alone.
func TestNoProductCodeServesASuccessor(t *testing.T) {
	seen, behindTheKeys := 0, 0
	err := filepath.WalkDir("../..", func(path string, e fs.DirEntry, err error) error {
		if err == nil && e.IsDir() && e.Name() == ".git" {
			return fs.SkipDir
		}
		if err != nil {
			return err
		}
		if e.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		f, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.SkipObjectResolution)
		if err != nil {
			return err
		}
		seen++
		ast.Inspect(f, func(n ast.Node) bool {
			if s, ok := n.(*ast.SelectorExpr); ok && s.Sel.Name == "SuccessorServer" {
				if path == "../../internal/daemoncli/takeoverfence.go" {
					behindTheKeys++
					return true
				}
				t.Errorf("%s names SuccessorServer", path)
			}
			return true
		})
		return nil
	})
	if err != nil || seen < 500 || behindTheKeys != 1 {
		t.Fatal(seen, behindTheKeys, err)
	}
}
