package normalnode

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"strconv"
	"sync"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/origin"
	"git.buetow.org/homelabfs/internal/sim"
	"git.buetow.org/homelabfs/internal/transport"
)

type stepLink struct {
	m     *model
	from  int
	to    *SessionCarrier
	conns map[transport.Class]fsapi.UUID
	q     map[transport.Class][][]byte
	dead  bool
}

func (l *stepLink) Connection(c transport.Class) (fsapi.UUID, error) { return l.conns[c], nil }
func (l *stepLink) Send(_ context.Context, c transport.Class, wire []byte) error {
	l.m.mu.Lock()
	defer l.m.mu.Unlock()
	if l.dead {
		return errors.New("link down")
	}
	l.q[c] = append(l.q[c], wire)
	return nil
}

type mop struct {
	id      record.UUID
	name    string
	session fsapi.UUID
	denied  bool
	replied bool
	o       *origin.Origin
	owner   int
}

type model struct {
	t         *testing.T
	w         *simWorld
	n         *memNet
	rng       *rand.Rand
	mu        sync.Mutex
	links     map[int][2]*stepLink // by origin role
	ids       map[int]fsapi.UUID
	cfgs      [roles]RoleConfig
	ops       []*mop
	count     int
	zombies   []*simNode
	zc        []*SessionCarrier
	zat       []fsapi.UUID // the session each had then
	zs        []fsapi.UUID // the session each was bound to when it was replaced
	published map[uint64]record.SelectedRef
	stats     map[string]int
	seenReply int
}

func newModel(t *testing.T, seed uint64) *model {
	m := &model{t: t, rng: rand.New(rand.NewPCG(seed, 77)), links: map[int][2]*stepLink{}, ids: map[int]fsapi.UUID{}, published: map[uint64]record.SelectedRef{}, stats: map[string]int{}}
	m.w, m.n = newCarrierWorldWith(t, seed, true, func(i int, c *RoleConfig) { m.cfgs[i] = *c })
	a := m.w.nodes[roleA].r
	a.attachSnapshotGate(m.n.carriers[roleA], nil)
	m.w.install()
	m.admit()
	return m
}

func (m *model) admit() {
	if in, ok := m.w.nodes[roleA].r.SnapshotInstalled(); ok {
		m.w.nodes[roleA].r.AdmitSnapshots(in.Generation)
	}
}

func (m *model) settle() { m.n.settle() }

func (m *model) kill(x int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, l := range m.links[x] {
		if l != nil {
			l.dead, l.q = true, map[transport.Class][][]byte{}
		}
	}
}

func (m *model) open(x int) error {
	m.kill(x)
	m.w.sessions++
	id := sim.UUID(m.w.seed, fmt.Sprintf("ms/%d", m.w.sessions))
	conns := map[transport.Class]fsapi.UUID{transport.Control: sim.UUID(m.w.seed, fmt.Sprintf("mc/%d", m.w.sessions)), transport.Live: sim.UUID(m.w.seed, fmt.Sprintf("ml/%d", m.w.sessions))}
	mk := func(from, to int) *stepLink {
		return &stepLink{m: m, from: from, to: m.n.carriers[to], conns: conns, q: map[transport.Class][][]byte{}}
	}
	l := [2]*stepLink{mk(roleA, x), mk(x, roleA)}
	m.mu.Lock()
	m.links[x], m.ids[x] = l, id
	m.mu.Unlock()
	order := [][2]int{{roleA, x}, {x, roleA}}
	k := m.rng.IntN(2)
	for _, i := range []int{k, 1 - k} {
		p := order[i]
		d, err := m.w.nodes[p[1]].r.Authorizer().Advertise()
		if err != nil {
			return err
		}
		if err := m.n.carriers[p[0]].Open(m.t.Context(), m.w.nodes[p[1]].identity(), id, d, l[i]); err != nil {
			return err
		}
	}
	return nil
}

// one delivers one message of a random link and class; false if none is left.
func (m *model) one(x int) bool {
	m.mu.Lock()
	type pick struct {
		l *stepLink
		c transport.Class
	}
	var p []pick
	for _, l := range m.links[x] {
		if l == nil {
			continue
		}
		for _, c := range []transport.Class{transport.Control, transport.Live} {
			if len(l.q[c]) > 0 {
				p = append(p, pick{l, c})
			}
		}
	}
	if len(p) == 0 {
		m.mu.Unlock()
		return false
	}
	c := p[m.rng.IntN(len(p))]
	wire := c.l.q[c.c][0]
	c.l.q[c.c] = c.l.q[c.c][1:]
	m.mu.Unlock()
	_ = c.l.to.Deliver(c.c, wire)
	m.settle()
	return true
}

func (m *model) submit(x int, name string) {
	r := m.w.nodes[x].r
	o, err := r.Origin()
	if err != nil {
		return
	}
	m.count++
	unique := fmt.Sprintf("%s#%d", name, m.count)
	q, p := m.n.b.claim(x, unique)
	p.Command.Name = name
	q.Document.Internal.Intent = createIntent(p)
	m.n.mu.Lock()
	m.n.plans[q.Operation] = p
	m.n.mu.Unlock()
	_, err = o.Submit(m.t.Context(), q)
	if errors.Is(err, origin.ErrBlocked) {
		if _, known := o.Status(q.Operation); known {
			m.t.Fatal("a gated origin registered an operation")
		}
		m.stats["blocked"]++
		return
	}
	if _, known := o.Status(q.Operation); !known {
		m.t.Fatalf("submit: %v", err)
	}
	m.stats["submitted"]++
	m.ops = append(m.ops, &mop{id: q.Operation, name: name, session: m.ids[x], o: o, owner: x})
}

func (m *model) check() {
	m.settle()
	t := m.t
	m.n.mu.Lock()
	for _, c := range m.n.replies[m.seenReply:] {
		if r, ok := c.Payload.(record.RequestReply); ok {
			for _, op := range m.ops {
				if op.id == r.Operation && op.session == c.Header.Session {
					op.denied = true
				}
			}
		}
	}
	m.seenReply = len(m.n.replies)
	m.n.mu.Unlock()
	a := m.w.nodes[roleA].r
	cl, err := a.roles.closureFor(a.hash)
	if err != nil {
		t.Fatal(err)
	}
	cl.published.mu.Lock()
	for s, ref := range m.published {
		if cl.published.published[s] != ref {
			t.Fatalf("published slot %d changed", s)
		}
	}
	for s, ref := range cl.published.published {
		m.published[s] = ref
	}
	cl.published.mu.Unlock()
	serial, names := map[uint64]record.UUID{}, map[string]record.UUID{}
	for _, op := range m.ops {
		st, ok := op.o.Status(op.id)
		if !ok {
			t.Fatal("an operation was forgotten")
		}
		if op.replied && st.State != origin.Replied {
			t.Fatal("a reply was taken back")
		}
		if st.State != origin.Replied {
			continue
		}
		op.replied = true
		raw, ok := cl.frames.Frame(*st.Grant)
		if !ok {
			t.Fatal("A lost the grant of an acknowledged operation")
		}
		r, err := record.DecodeNormal(raw)
		if err != nil {
			t.Fatal(err)
		}
		g := r.Payload.(record.NormalGrant)
		if prev, dup := serial[g.Slot.Serial]; dup || g.Operation != op.id {
			t.Fatalf("slot %d for %v and %v", g.Slot.Serial, prev, op.id)
		}
		serial[g.Slot.Serial] = op.id
		if _, ok := m.published[g.Slot.Serial]; !ok {
			t.Fatalf("acknowledged slot %d is not published", g.Slot.Serial)
		}
		if prev, dup := names[op.name]; dup && st.Result.Code == 0 {
			t.Fatalf("%s applied by %v and %v", op.name, prev, op.id)
		}
		names[op.name] = op.id
	}
	// An open origin has nothing of an earlier session in doubt, on either side.
	for _, x := range []int{roleB, roleC} {
		r := m.w.nodes[x].r
		o, err := r.Origin()
		if err != nil || o.Blocked() != nil {
			continue
		}
		bound := r.roles.origin.session
		for _, op := range m.ops {
			if op.o != o || op.session == bound {
				continue
			}
			if !op.replied && !op.denied {
				t.Fatalf("role %d is open with %v in doubt", x, op.id)
			}
			if cl.machine.InUse(op.id) {
				t.Fatalf("role %d is open while A still works on %v", x, op.id)
			}
		}
		for _, old := range m.ops { // released origins never open again
			if old.owner == x && old.o != o && old.o.Blocked() == nil && !m.unaware(old.o) {
				t.Fatal("two open origins of one node")
			}
		}
	}
	for i, z := range m.zombies {
		if b := z.r.roles.origin; b != nil && (b.session != m.zs[i] || b.origin.Blocked() == nil && !z.r.SessionReady(m.zs[i])) {
			t.Fatal("the replaced launch returned to another session, or is open without one")
		}
	}
}

// unaware: o is the origin of a replaced process that has not yet noticed the
// end of the one session it had when it was replaced. A drops that session.
func (m *model) unaware(o *origin.Origin) bool {
	for i, z := range m.zombies {
		if b := z.r.roles.origin; b != nil && b.origin == o {
			return b.session == m.zs[i] && z.r.SessionReady(m.zs[i])
		}
	}
	return false
}

// restart gives C a new launch; the old process stays, cut off.
func (m *model) restart() {
	t, old := m.t, m.w.nodes[roleC]
	m.kill(roleC)
	m.stats["restart"]++
	n := &simNode{launch: record.Launch{Node: old.launch.Node, Incarnation: sim.UUID(m.w.seed, fmt.Sprintf("inc/%d", len(m.zombies)))}, cluster: old.cluster}
	r, err := NewReplication(n.launch, nil)
	if err != nil {
		t.Fatal(err)
	}
	c, err := NewSessionCarrier(CarrierConfig{Replication: r, Planner: m.n.plan, Observe: m.n.observe})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	cfg := m.cfgs[roleC]
	cfg.Carrier = c
	if err := r.AttachRoles(cfg); err != nil {
		t.Fatal(err)
	}
	n.r = r
	if err := r.Install(m.w.authority); err != nil {
		t.Fatal(err)
	}
	var bound fsapi.UUID
	if b := old.r.roles.origin; b != nil {
		bound = b.session
	}
	at, _ := old.r.SessionWith(m.w.nodes[roleA].launch.Node)
	m.zs, m.zat = append(m.zs, bound), append(m.zat, at)
	m.zombies, m.zc = append(m.zombies, old), append(m.zc, m.n.carriers[roleC])
	m.w.nodes[roleC], m.n.carriers[roleC] = n, c
	for _, i := range []int{roleA, roleB} {
		if err := m.w.nodes[i].r.ExpectIncarnation(n.launch); err != nil {
			t.Fatal(err)
		}
	}
	if m.rng.IntN(2) == 0 {
		old.r.CloseSession(m.ids[roleC])
	}
}

// zombie lets the last replaced launch of C try to come back at A.
func (m *model) zombie() {
	if len(m.zombies) == 0 {
		return
	}
	k := len(m.zombies) - 1
	n, c := m.w.nodes[roleC], m.n.carriers[roleC]
	links, id := m.links[roleC], m.ids[roleC]
	m.w.nodes[roleC], m.n.carriers[roleC] = m.zombies[k], m.zc[k]
	delete(m.links, roleC)
	if err := m.open(roleC); err == nil {
		m.t.Fatal("A opened a session with the replaced launch")
	}
	for m.one(roleC) {
	}
	m.submit(roleC, "zombie")
	if r := m.w.nodes[roleC].r; r.Ready() == nil && !r.SessionReady(m.zat[k]) || r.SessionReady(m.ids[roleC]) {
		have, _ := r.SessionWith(m.w.nodes[roleA].launch.Node)
		o, err := r.Origin()
		var gate error
		if err == nil {
			gate = o.Blocked()
		}
		m.t.Fatalf("the replaced launch is READY on %v, bound to %v, tried %v, at its replacement %v; origin %v gate %v; READY at A %v",
			have, m.zs[k], m.ids[roleC], m.zat[k], err, gate, m.w.nodes[roleA].r.SessionReady(have))
	}
	m.kill(roleC)
	m.w.nodes[roleC], m.n.carriers[roleC] = n, c
	m.links[roleC], m.ids[roleC] = links, id
	m.stats["zombie"]++
}

func (m *model) step(i int) {
	x := []int{roleB, roleC}[m.rng.IntN(2)]
	a := m.w.nodes[roleA].r
	switch k := m.rng.IntN(100); {
	case k < 22:
		m.submit(x, fmt.Sprintf("f%d", m.rng.IntN(60)))
	case k < 78:
		for range 1 + m.rng.IntN(12) {
			if !m.one(x) {
				break
			}
		}
	case k < 88: // cut, on one side or both, now or by the next session
		if m.rng.IntN(10) > 0 { // mostly quiet, else in the middle of something
			for m.one(roleB) || m.one(roleC) {
			}
			m.check()
		}
		m.kill(x)
		m.stats["cut"]++
		if m.rng.IntN(2) == 0 {
			m.w.nodes[x].r.CloseSession(m.ids[x])
		}
		if m.rng.IntN(2) == 0 {
			a.CloseSession(m.ids[x])
		}
		if err := m.open(x); err != nil {
			m.t.Fatalf("open: %v", err)
		}
	case k < 90: // two at once: the second replaces the first half way
		m.stats["twice"]++
		for range 2 {
			if err := m.open(x); err != nil {
				m.t.Fatal(err)
			}
			for range m.rng.IntN(5) {
				m.one(x)
			}
		}
	case k < 94:
		if m.rng.IntN(2) == 0 {
			a.snapshot.hold("model")
		} else {
			a.snapshot.end("model")
		}
	case k < 95:
		i := []int{roleA, roleB, roleC}[m.rng.IntN(3)]
		m.stats["install"]++
		if err := m.w.nodes[i].r.Install(m.w.authority); err != nil {
			m.t.Fatal(err)
		}
		m.admit()
	case k < 96:
		m.restart()
	case k < 98:
		m.zombie()
	default: // a hook that runs late
		m.w.nodes[x].r.roles.sessionClosed(sim.UUID(m.w.seed, fmt.Sprintf("ms/%d", 1+m.rng.IntN(max(1, m.w.sessions-2)))))
	}
	m.check()
}

func seeds(def int) int {
	if n, err := strconv.Atoi(os.Getenv("SEEDS")); err == nil {
		return n
	}
	return def
}

// TestR1d5Model drives three real nodes, one message at a time from a random
// connection, with cuts, double reconnects, installs and restarts of C (whose
// old process stays), and calls check after each step. SEEDS sets the number of
// runs. No node loses published state here, so it does not test Return's cut.
func TestR1d5Model(t *testing.T) {
	total := map[string]int{}
	for seed := range uint64(seeds(40)) {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			m := newModel(t, seed+1000)
			for _, x := range []int{roleB, roleC} {
				if err := m.open(x); err != nil {
					t.Fatal(err)
				}
			}
			returned := 0
			for i := range 150 {
				var was [roles]fsapi.UUID
				var os [roles]*origin.Origin
				for _, x := range []int{roleB, roleC} {
					if b := m.w.nodes[x].r.roles.origin; b != nil {
						was[x], os[x] = b.session, b.origin
					}
				}
				m.step(i)
				for _, x := range []int{roleB, roleC} {
					if b := m.w.nodes[x].r.roles.origin; b != nil && b.origin == os[x] && b.session != was[x] {
						returned++
					}
				}
			}
			for _, op := range m.ops {
				if op.replied {
					total["replied"]++
				}
				if op.denied {
					total["denied"]++
				}
			}
			total["returned"] += returned
			for k, v := range m.stats {
				total[k] += v
			}
			t.Log(m.stats, "returned", returned)
		})
	}
	t.Log("total", total)
}
