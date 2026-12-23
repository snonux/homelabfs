package normalnode

import (
	"context"
	"fmt"
	"math/rand/v2"
	"os"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/transport"
)

// The random model: B and C write two files, create names and read, while the
// network delays, duplicates, reorders and loses messages, sessions end (on one
// side first, or on both) and nodes install the same authority again and
// reconnect. Every answer is then judged against A's own ledger.

type r9Op struct {
	node       int
	kind       fsapi.Operation
	file       int
	slot       int // quarter of the file that a write replaces
	token      string
	start, end int64
	result     fsapi.Result
	refused    error
	finished   atomic.Bool
}

type r9Model struct {
	*clientWorld
	rng      *rand.Rand
	clock    atomic.Int64
	files    [2]fsapi.ObjectID
	ops      []*r9Op
	sessions map[int]fsapi.UUID // of B and C with A

	mu      sync.Mutex
	pending []transport.Frame
	faults  bool
	wg      sync.WaitGroup
}

func (m *r9Model) capture(f transport.Frame) bool {
	if c, err := record.DecodeControl(f.Body); err == nil {
		switch c.Payload.(type) {
		case record.SessionManifest, record.SessionReady:
			return false
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.faults {
		return false
	}
	m.pending = append(m.pending, f)
	return true
}

// step delivers one pending envelope: in order on its connection, except that
// one in 40 overtakes, and one in 20 is delivered twice.
func (m *r9Model) step(wild bool) bool {
	m.mu.Lock()
	if len(m.pending) == 0 {
		m.mu.Unlock()
		return false
	}
	i := m.rng.IntN(len(m.pending))
	f := m.pending[i]
	if !wild || m.rng.IntN(40) != 0 {
		i = slices.IndexFunc(m.pending, func(g transport.Frame) bool {
			return g.Session == f.Session && g.Destination == f.Destination && g.Class == f.Class
		})
		f = m.pending[i]
	}
	m.pending = slices.Delete(m.pending, i, i+1)
	m.mu.Unlock()
	_ = m.deliver(f)
	if wild && m.rng.IntN(20) == 0 {
		_ = m.deliver(f)
	}
	return true
}

func (m *r9Model) issue(node int) {
	op := &r9Op{node: node, file: m.rng.IntN(2), slot: m.rng.IntN(4), token: fmt.Sprintf("%016d", len(m.ops)+1)}
	c := fsapi.Command{Mount: m.authority.Volumes[0].Volume, Object: m.files[op.file]}
	switch n := m.rng.IntN(10); {
	case n < 5:
		op.kind, c.Offset, c.Data = fsapi.Write, int64(op.slot*16), []byte(op.token)
	case n < 6:
		op.kind, op.token = fsapi.Create, fmt.Sprintf("name%d", m.rng.IntN(4))
		root, err := m.clients[node].Root()
		if err != nil {
			return
		}
		c = fsapi.Command{Mount: c.Mount, Parent: root, Name: op.token, Mode: 0o644, Flags: clientFlags}
	default:
		op.kind, c.Size = fsapi.Read, 64
	}
	c.Operation = op.kind
	m.ops = append(m.ops, op)
	op.start = m.clock.Add(1)
	r := fsapi.NewRequest(fsapi.Cred{})
	if op.refused = m.clients[node].Dispatch(m.t.Context(), r, c); op.refused != nil {
		op.end = m.clock.Add(1)
		op.finished.Store(true)
		return
	}
	m.wg.Go(func() {
		op.result, _ = r.Completion().Wait(context.Background())
		op.end = m.clock.Add(1)
		op.finished.Store(true)
	})
}

// cut ends node's session with A: on both sides, or on one only.
func (m *r9Model) cut(node int) {
	id := m.sessions[node]
	first, second := roleA, node
	if m.rng.IntN(2) == 0 {
		first, second = second, first
	}
	m.nodes[first].r.CloseSession(id)
	if m.rng.IntN(3) != 0 {
		m.nodes[second].r.CloseSession(id)
	}
}

// back installs the same authority at node again and reconnects.
func (m *r9Model) back(node int) {
	m.nodes[roleA].r.CloseSession(m.sessions[node])
	if os.Getenv("R9RESUME") == "" {
		if err := m.nodes[node].r.Install(m.authority); err != nil {
			m.t.Fatal(err)
		}
	} else {
		m.nodes[node].r.CloseSession(m.sessions[node])
	}
	m.sessions[node] = m.net.open(roleA, node)
}

type r9Tally struct{ ok, doubt, refused, reads, lost, blocked, cuts int }

func r9Run(t *testing.T, seed uint64, tally *r9Tally) {
	m := &r9Model{clientWorld: newClientWorld(t, 5000+seed, time.Second), rng: rand.New(rand.NewPCG(seed, 95))}
	m.sessions = map[int]fsapi.UUID{roleB: m.net.b.sessions[[2]int{min(roleA, roleB), max(roleA, roleB)}], roleC: m.ac}
	for i := range m.files {
		r, err := m.create(roleC, fmt.Sprintf("file%d", i))
		if err != nil {
			t.Fatal(err)
		}
		out, err := r.Completion().Wait(t.Context())
		if err != nil || out.Code != fsapi.OK {
			t.Fatal(out.Code, err)
		}
		m.files[i] = out.Attr.Object
	}
	m.net.settle()
	m.net.lose = m.capture
	m.mu.Lock()
	m.faults = true
	m.mu.Unlock()
	cutRate := []int{0, 400, 120, 60}[seed%4]
	wild := seed%3 == 0
	for range 700 {
		switch n := m.rng.IntN(100); {
		case n < 6 && len(m.ops) < 55:
			m.issue(roleB + m.rng.IntN(2))
		case n < 90:
			if !m.step(wild) {
				time.Sleep(50 * time.Microsecond)
			}
		}
		if cutRate != 0 && m.rng.IntN(cutRate) == 0 {
			tally.cuts++
			node := roleB + m.rng.IntN(2)
			m.cut(node)
			if m.rng.IntN(3) != 0 {
				m.back(node)
			}
		}
	}
	m.finish(tally)
	m.judge(seed, tally)
}

// finish lets everything run out, then ends the sessions of what still waits.
func (m *r9Model) finish(tally *r9Tally) {
	quiet := 0
	for deadline := time.Now().Add(20 * time.Second); quiet < 40 && time.Now().Before(deadline); {
		if m.step(false) {
			quiet = 0
			continue
		}
		quiet++
		time.Sleep(time.Millisecond)
	}
	if slices.ContainsFunc(m.ops, func(o *r9Op) bool { return !o.finished.Load() }) {
		tally.blocked++
	}
	for _, c := range m.clients {
		_ = c.Close()
	}
	m.wg.Wait()
	m.net.settle()
}

func (m *r9Model) judge(seed uint64, tally *r9Tally) {
	t := m.t
	bad := func(op *r9Op, format string, args ...any) {
		t.Errorf("seed %d, node %d, op %d %q (%v, refused %v): %s", seed, op.node, op.kind, op.token, op.result.Code, op.refused, fmt.Sprintf(format, args...))
	}
	slot := map[string]uint64{}
	var states [2][]string // the content of each file after each slot
	now := [2]string{}
	for i := range states {
		states[i] = append(states[i], "")
	}
	for i, cl := range m.claims() {
		if cl.Stage.Slot.Serial != uint64(i+1) {
			t.Fatalf("seed %d: slot %d at %d", seed, cl.Stage.Slot.Serial, i+1)
		}
		if cl.Evidence == nil {
			continue
		}
		if cl.Evidence.NoEffect { // only a resumed origin declines
			for f := range states {
				states[f] = append(states[f], now[f])
			}
			continue
		}
		switch a := cl.Stage.Operations[0]; {
		case len(a.Data) > 0:
			token := string(a.Data)
			if slot[token] != 0 {
				t.Errorf("seed %d: write %q applied at %d and %d", seed, token, slot[token], i+1)
			}
			slot[token] = uint64(i + 1)
			f := slices.Index(m.files[:], a.Object)
			b := []byte(now[f])
			if n := int(a.Offset) + 16; len(b) < n {
				b = append(b, make([]byte, n-len(b))...)
			}
			copy(b[a.Offset:], a.Data)
			now[f] = string(b)
		case len(a.Entries) == 1:
			name := a.Entries[0].After.Name
			if slot[name] != 0 {
				t.Errorf("seed %d: %q created at %d and %d", seed, name, slot[name], i+1)
			}
			slot[name] = uint64(i + 1)
		}
		for f := range states {
			states[f] = append(states[f], now[f])
		}
	}
	done := slices.Clone(m.ops)
	slices.SortFunc(done, func(x, y *r9Op) int { return int(x.end - y.end) })
	type point struct {
		end  int64
		slot uint64
	}
	var known []point
	for _, op := range done {
		low := uint64(0)
		for _, p := range known {
			if p.end < op.start {
				low = max(low, p.slot)
			}
		}
		at := slot[op.token]
		switch {
		case op.kind == fsapi.Read && op.refused == nil && op.result.Code == fsapi.OK:
			tally.reads++
			s := low
			for s < uint64(len(states[op.file])) && states[op.file][s] != string(op.result.Data) {
				s++
			}
			if s == uint64(len(states[op.file])) {
				bad(op, "read %q, which is no state at or after slot %d", op.result.Data, low)
				continue
			}
			known = append(known, point{op.end, s})
		case op.kind == fsapi.Read:
			if op.refused == nil && op.result.Code != fsapi.Unavailable {
				bad(op, "a read's error")
			}
		case op.refused != nil || op.result.Code == fsapi.Unavailable || op.result.Code == fsapi.Busy:
			tally.refused++
			if op.kind == fsapi.Write && at != 0 {
				bad(op, "\"no effect\", but slot %d", at)
			}
		case op.result.Code == fsapi.Exists && op.kind == fsapi.Create:
			if at == 0 {
				bad(op, "exists, but nobody created it")
			}
		case op.result.Code == fsapi.IO:
			tally.doubt++
			if at != 0 && op.kind == fsapi.Write {
				tally.lost++
			}
		case op.result.Code == fsapi.OK:
			tally.ok++
			if at == 0 {
				bad(op, "acknowledged, but in no slot")
			}
			if at <= low {
				bad(op, "slot %d, after an earlier answer at slot %d", at, low)
			}
			if op.kind == fsapi.Write && op.result.Attr.Size < int64(op.slot*16+16) {
				bad(op, "size %d", op.result.Attr.Size)
			}
			known = append(known, point{op.end, at})
		default:
			bad(op, "an unexpected code")
		}
	}
}

func TestR9d5Model(t *testing.T) {
	seeds := 200
	if n, err := strconv.Atoi(os.Getenv("R9SEEDS")); err == nil {
		seeds = n
	}
	var tally r9Tally
	for seed := range uint64(seeds) {
		t.Run(fmt.Sprint(seed), func(t *testing.T) { r9Run(t, seed, &tally) })
	}
	t.Logf("%d runs: %+v (lost: IO, but applied; blocked: runs in which a call still waited at the end)", seeds, tally)
	if tally.ok < seeds || tally.reads < seeds || tally.doubt == 0 {
		t.Fatal("the model exercises too little")
	}
}
