package normalnode

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/origin"
)

func (m *model) drain(x int) {
	for m.one(x) {
	}
}

func (m *model) originOf(x int) *origin.Origin {
	o, err := m.w.nodes[x].r.Origin()
	if err != nil {
		m.t.Fatal(err)
	}
	return o
}

func (m *model) wrote(x int, name string) *mop {
	m.t.Helper()
	m.submit(x, name)
	m.drain(x)
	m.check()
	op := m.ops[len(m.ops)-1]
	if !op.replied {
		m.t.Fatalf("%s not acknowledged: A %v, origin %v", name, m.n.carriers[roleA].LastError(), m.n.carriers[x].LastError())
	}
	return op
}

func opened(t *testing.T, seed uint64) *model {
	m := newModel(t, seed)
	for _, x := range []int{roleB, roleC} {
		if err := m.open(x); err != nil {
			t.Fatal(err)
		}
		m.drain(x)
	}
	return m
}

// While C is away A installs a successor (B, C do not have it), then the old
// authority again, if it can.
func TestR1d5Successor(t *testing.T) {
	for _, wrote := range []bool{false, true} {
		m := opened(t, 1)
		if wrote {
			m.wrote(roleC, "x")
		}
		o := m.originOf(roleC)
		m.kill(roleC)
		m.w.nodes[roleC].r.CloseSession(m.ids[roleC])
		next := m.w.authority
		next.ManifestVersion++
		a := m.w.nodes[roleA].r
		err := a.Install(next)
		t.Log("wrote", wrote, "install of the successor:", err)
		if (err != nil) != wrote {
			t.Fatal(err)
		}
		m.admit()
		if err == nil {
			if err := a.ExpectIncarnation(m.w.nodes[roleC].launch); err != nil {
				t.Fatal(err)
			}
		}
		if e := m.open(roleC); e != nil {
			t.Log("open refused:", e)
		}
		m.drain(roleC)
		if !errors.Is(o.Blocked(), origin.ErrAway) || m.w.nodes[roleC].r.Ready() == nil {
			t.Fatalf("returned under a successor: %v", o.Blocked())
		}
		err = a.Install(m.w.authority)
		t.Log("the old one again:", err)
		m.admit()
		_ = a.ExpectIncarnation(m.w.nodes[roleC].launch)
		if e := m.open(roleC); e != nil {
			t.Log("open refused:", e)
		}
		m.drain(roleC)
		t.Log("gate:", o.Blocked())
		if wrote && o.Blocked() == nil {
			t.Fatal("returned to an A that lost what it acknowledged")
		}
	}
}

type floor struct{ closed atomic.Bool }

func (f *floor) Closed(record.NormalAuthority) error {
	if f.closed.Load() {
		return errors.New("promised away")
	}
	return nil
}

// A promise on one side while the session is away, or in the middle of the
// handshake after n messages: nothing returns.
func TestR1d5Floor(t *testing.T) {
	for _, side := range []int{roleA, roleC} {
		for n := range 5 {
			m := newModel(t, 2)
			f := &floor{}
			if err := m.w.nodes[side].r.Authorizer().SetPromiseFloor(f); err != nil {
				t.Fatal(err)
			}
			for _, x := range []int{roleB, roleC} {
				if err := m.open(x); err != nil {
					t.Fatal(err)
				}
				m.drain(x)
			}
			m.wrote(roleC, "x")
			o := m.originOf(roleC)
			m.kill(roleC)
			m.w.nodes[roleC].r.CloseSession(m.ids[roleC])
			if n == 0 {
				f.closed.Store(true)
			}
			err := m.open(roleC)
			for range n - 1 {
				m.one(roleC)
			}
			f.closed.Store(true)
			m.drain(roleC)
			if _, serr := o.Submit(t.Context(), m.n.b.claims[m.ops[0].id]); serr != nil {
				t.Fatal("a finished claim is no longer known")
			}
			before := len(m.published)
			m.submit(roleC, "y")
			m.drain(roleC)
			m.check()
			t.Logf("side %d n %d: open %v, gate %v, ready C %v", side, n, err, o.Blocked(), m.w.nodes[roleC].r.Ready())
			if len(m.published) != before {
				t.Fatal("published after the promise")
			}
			if n == 0 && o.Blocked() == nil {
				t.Fatal("open below the floor")
			}
		}
	}
}

// The old process of C keeps its sockets while A already expects the new one.
func TestR1d5ReplacedKeepsItsSession(t *testing.T) {
	m := opened(t, 3)
	m.wrote(roleC, "x")
	old := m.w.nodes[roleC]
	id := m.ids[roleC]
	next := old.launch
	next.Incarnation[5] ^= 0xff
	if err := m.w.nodes[roleA].r.ExpectIncarnation(next); err != nil {
		t.Fatal(err)
	}
	t.Log("A still lists it READY:", m.w.nodes[roleA].r.SessionReady(id))
	before := len(m.published)
	m.submit(roleC, "y")
	m.drain(roleC)
	m.check()
	if len(m.published) != before || m.ops[1].replied {
		t.Fatal("A served the replaced launch")
	}
	if err := m.open(roleC); err == nil {
		t.Fatal("a new session for the replaced launch")
	}
}

// Every prefix of one write is lost with the session, on either side first.
func TestR1d5EveryCut(t *testing.T) {
	open, gated := 0, 0
	for seed := range uint64(6) {
		for n := 0; ; n++ {
			m := opened(t, 100+seed)
			m.wrote(roleC, "first")
			o := m.originOf(roleC)
			m.submit(roleC, "second")
			more := true
			for range n {
				more = m.one(roleC)
			}
			m.check()
			op := m.ops[1]
			if err := m.open(roleC); err != nil {
				t.Fatal(err)
			}
			m.drain(roleC)
			m.check()
			if (o.Blocked() == nil) != op.replied {
				t.Fatalf("seed %d, cut %d: replied %v, gate %v", seed, n, op.replied, o.Blocked())
			}
			if o.Blocked() == nil {
				open++
				m.wrote(roleC, "third")
			} else {
				gated++
			}
			if !more {
				break
			}
		}
	}
	t.Log("open", open, "gated", gated)
}

// Two reconnects run at the same time as writes of the application, with the
// real locks. Run with -race.
func TestR1d5Concurrent(t *testing.T) {
	m := opened(t, 5)
	o := m.originOf(roleC)
	r := m.w.nodes[roleC].r
	stop := make(chan struct{})
	done := make(chan struct{})
	idB := m.ids[roleB]
	go func() {
		defer close(done)
		for i := 0; ; i++ {
			select {
			case <-stop:
				return
			default:
			}
			_ = r.OriginGate()
			_, _ = o.SubmitBarrier(context.Background(), record.UUID{1}, origin.FileSync)
			o.Unresolved()
			_, _ = r.Manifest(idB)
			r.roles.sessionClosed(idB)
		}
	}()
	for i := range 60 {
		id := m.ids[roleC]
		go r.CloseSession(id)
		if err := m.open(roleC); err != nil {
			t.Fatal(err)
		}
		if i%2 == 0 {
			m.one(roleC)
			continue
		}
		m.drain(roleC)
	}
	close(stop)
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("deadlock")
	}
	time.Sleep(20 * time.Millisecond)
	if err := m.open(roleC); err != nil {
		t.Fatal(err)
	}
	m.drain(roleC)
	if o.Blocked() != nil {
		t.Fatal(o.Blocked())
	}
	m.wrote(roleC, "after")
}

type hungJournals struct {
	Journals
	hang chan struct{}
	on   atomic.Bool
	in   chan struct{}
}

type hungSource struct {
	origin.Source
	j *hungJournals
}

func (j *hungJournals) Open(ctx context.Context, s record.OriginStream) (origin.Source, uint64, error) {
	src, next, err := j.Journals.Open(ctx, s)
	return hungSource{src, j}, next, err
}

func (s hungSource) Append(ctx context.Context, f []byte) (record.NormalRef, error) {
	if s.j.on.Load() {
		s.j.in <- struct{}{}
		<-s.j.hang
	}
	return s.Source.Append(ctx, f)
}

// The origin's disk hangs in a handler. What else of the node waits for it?
func TestR1d5HungSync(t *testing.T) {
	j := &hungJournals{hang: make(chan struct{}), in: make(chan struct{}, 8)}
	m := &model{}
	*m = *newModel(t, 6)
	_ = m
	w, n := newCarrierWorldWith(t, 6, true, func(i int, c *RoleConfig) {
		if i == roleC {
			j.Journals, c.Journals = c.Journals, j
		}
	})
	w.install()
	n.open(roleA, roleB)
	n.open(roleA, roleC)
	r := w.nodes[roleC].r
	j.on.Store(true)
	n.requestFromC(t, "x")
	<-j.in
	for name, f := range map[string]func(){
		"Ready":      func() { _ = r.Ready() },
		"OriginGate": func() { _ = r.OriginGate() },
		"SessionWith": func() {
			_, _ = r.SessionWith(fsapi.UUID{})
		},
	} {
		c := make(chan struct{})
		go func() { f(); close(c) }()
		select {
		case <-c:
			t.Log(name, "answers")
		case <-time.After(300 * time.Millisecond):
			t.Log(name, "WAITS for the disk")
		}
	}
	j.on.Store(false)
	close(j.hang)
	n.settle()
}

// The origin on A: its M is B, whose manifest names no cut.
func TestR1d5OwnerOrigin(t *testing.T) {
	m := opened(t, 7)
	o := m.originOf(roleA)
	for range 3 {
		if err := m.open(roleB); err != nil {
			t.Fatal(err)
		}
		m.drain(roleB)
		if o.Blocked() != nil {
			t.Fatal(o.Blocked())
		}
	}
	if m.w.nodes[roleA].r.roles.origin.session != m.ids[roleB] {
		t.Fatal("not on B's session")
	}
	if err := m.open(roleC); err != nil { // C is not A's M
		t.Fatal(err)
	}
	m.drain(roleC)
	if m.w.nodes[roleA].r.roles.origin.session != m.ids[roleB] {
		t.Fatal("bound to C's session")
	}
}
