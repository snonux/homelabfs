package normalnode

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/transport"
)

// The seeded simulation of slice 2a: B and C write and read two files at the
// same time while the holder of a slot is lost at one step of its grant. Every
// answer is then judged against A's own ledger. The seed decides the holder, the
// step, its fate and all commands; the goroutines' order is the scheduler's.

// The steps of a grant, each named by the envelope that takes it.
const (
	stepRequested = iota // REQUEST to A
	stepGranted          // the grant to the holder
	stepStaged           // the holder's fragment
	stepCommitted        // its COMMIT
	stepPublished        // PUBLISHED to the holder
	stepRetained         // M's acceptance of the durable result
	modelSteps
)

// What becomes of the holder there.
const (
	fateBack    = iota // its session ends, and the next one comes
	fateKilled         // its session ends for good
	fateStopped        // it stops cleanly
	fateSlow           // its messages wait for longer than A does
	modelFates
)

// modelHolderWait is slotHolderWait here: longer than a slot takes while many
// seeds share the machine.
const modelHolderWait = 150 * time.Millisecond

type modelOp struct {
	node       int
	read       bool
	file, part int
	token      string
	start, end int64
	result     fsapi.Result
}

type model struct {
	*clientWorld
	rng          *rand.Rand
	holder       int
	other        int
	step, fate   int
	passes       bool // the envelope at the step still arrives
	occurrence   int  // which slot of the holder it is
	session      fsapi.UUID
	reached      chan struct{}
	files        [2]fsapi.ObjectID
	clock        atomic.Int64
	gone         atomic.Bool // the holder does not come back
	mu           sync.Mutex  // of what follows
	seen         int
	hit, release bool
	late         []transport.Frame
	ops          []*modelOp
	producer     *modelProducer // nil in the rounds without one
}

func newModel(t *testing.T, seed uint64) *model {
	return newModelWith(t, seed, ClientOptions{ReadTimeout: time.Second, HolderWait: modelHolderWait})
}

func newModelWith(t *testing.T, seed uint64, options ClientOptions) *model {
	return newModelLimited(t, seed, options, simLimits)
}

func newModelLimited(t *testing.T, seed uint64, options ClientOptions, limits logicalview.Limits) *model {
	m := &model{clientWorld: newClientWorldLimited(t, 7000+seed, options, limits), rng: rand.New(rand.NewPCG(seed, 95)), reached: make(chan struct{})}
	n := int(seed)
	m.step, n = n%modelSteps, n/modelSteps
	m.fate, n = n%modelFates, n/modelFates
	m.passes, n = n%2 == 1, n/2
	m.holder, m.other = roleB, roleC
	if n%2 == 1 {
		m.holder, m.other = roleC, roleB
	}
	m.occurrence = 1 + m.rng.IntN(4)
	m.session = m.net.b.sessions[[2]int{min(roleA, m.holder), max(roleA, m.holder)}]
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
	m.net.lose = m.network
	return m
}

// stepOf is the step that f takes for the holder, or -1.
func (m *model) stepOf(f transport.Frame) int {
	if c, err := record.DecodeControl(f.Body); err == nil {
		switch c.Payload.(type) {
		case record.Request:
			return stepRequested
		case record.Published:
			return stepPublished
		}
		return -1
	}
	r, err := record.DecodeNormal(f.Body)
	if err != nil {
		return -1
	}
	switch p := r.Payload.(type) {
	case record.NormalGrant:
		return stepGranted
	case record.OriginFragment:
		return stepStaged
	case record.OriginChoice:
		return stepCommitted
	case record.MemoryAcceptance:
		if p.Phase == 3 {
			return stepRetained
		}
	}
	return -1
}

// network lets everything pass until the holder's step, and then does to the
// holder's session what its fate says.
func (m *model) network(f transport.Frame) bool {
	if f.Session != m.session {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.hit {
		if m.stepOf(f) == m.step {
			m.seen++
		}
		if m.seen < m.occurrence {
			return false
		}
		m.hit = true
		close(m.reached)
		if m.passes {
			return false
		}
	}
	switch {
	case m.fate == fateStopped || m.release:
		return false
	case m.fate == fateSlow:
		m.late = append(m.late, f)
	}
	return true
}

func (m *model) isHit() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.hit
}

// strike carries out the fate, after the step was reached.
func (m *model) strike() {
	m.t.Helper()
	select {
	case <-m.reached:
	case <-time.After(20 * time.Second):
		m.t.Fatal("the step was never reached")
	}
	pause := time.Duration(m.rng.Int64N(int64(2 * modelHolderWait)))
	switch m.fate {
	case fateStopped:
		m.gone.Store(true)
		m.clients[m.holder].drain()
		m.away(m.holder, m.session)
	case fateKilled:
		m.gone.Store(true)
		m.away(m.holder, m.session)
	case fateBack:
		m.away(m.holder, m.session)
		m.net.settle()
		time.Sleep(pause)
		m.net.open(roleA, m.holder)
	case fateSlow:
		time.Sleep(modelHolderWait + pause)
		m.mu.Lock()
		defer m.mu.Unlock()
		m.release = true
		for _, f := range m.late { // in the order sent; a newer one waits for mu
			wire, err := transport.EncodeNormalFrame(f, transport.MaxMessage, runtimeCapability)
			to := slices.IndexFunc(m.nodes[:], func(n *simNode) bool { return n.launch.Node == f.Destination })
			if err == nil {
				err = m.net.carriers[to].Deliver(f.Class, wire)
			}
			if err != nil {
				m.t.Error(err)
			}
		}
	}
}

// issue runs one command at node and records its answer.
func (m *model) issue(op *modelOp) {
	command := fsapi.Command{Operation: fsapi.Read, Object: m.files[op.file], Size: 64}
	if !op.read {
		command = fsapi.Command{Operation: fsapi.Write, Object: m.files[op.file], Offset: int64(op.part * 16), Data: []byte(op.token)}
	}
	m.mu.Lock()
	m.ops = append(m.ops, op)
	m.mu.Unlock()
	op.start = m.clock.Add(1)
	r, err := m.dispatch(op.node, command)
	if err != nil {
		op.result.Code = fsapi.Unavailable
		if !errors.Is(err, fsapi.Unavailable) {
			m.t.Errorf("dispatch: %v", err)
		}
	} else {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if op.result, err = r.Completion().Wait(ctx); err != nil {
			m.t.Errorf("node %d waits for ever: read %v, %q", op.node, op.read, op.token)
		}
	}
	op.end = m.clock.Add(1)
}

// modelScript is how many commands each script runs. The holder's writes go on
// after that until its step was reached: on a slow machine A may refuse many.
const modelScript = 8

// script gives node's commands, reads or writes.
func (m *model) script(node int, read bool) (ops []*modelOp) {
	n := modelScript
	if node == m.holder && !read {
		n = 1000
	}
	for i := range n {
		ops = append(ops, &modelOp{node: node, read: read, file: m.rng.IntN(2), part: m.rng.IntN(4), token: fmt.Sprintf("n%d-%013d", node, i)})
	}
	return ops
}

func (m *model) run() {
	var done sync.WaitGroup
	for _, node := range []int{roleB, roleC} {
		for _, read := range []bool{false, true} {
			ops := m.script(node, read)
			done.Go(func() {
				for i, op := range ops {
					if node == m.holder && m.gone.Load() || i >= modelScript && m.isHit() {
						return
					}
					if m.issue(op); op.result.Code == fsapi.Unavailable {
						time.Sleep(modelHolderWait / 4)
					}
				}
			})
		}
	}
	m.strike()
	done.Wait()
}

// finish wants the other writer to go on, unless the slot is open for good: then
// it is refused, and A says why.
func (m *model) finish() {
	m.t.Helper()
	open := false
	if m.fate == fateKilled {
		m.net.settle()
		open = !m.quiescent()
	}
	last := &modelOp{node: m.other, token: "the-last-write--"}
	if open {
		if m.issue(last); last.result.Code != fsapi.Unavailable || m.nodes[roleA].r.SlotWait() == nil {
			m.t.Errorf("behind a killed holder: %v, status %v", last.result.Code, m.nodes[roleA].r.SlotWait())
		}
	} else {
		m.until("the other writer goes on", func() bool {
			last = &modelOp{node: m.other, token: "the-last-write--"}
			m.issue(last)
			return last.result.Code == fsapi.OK
		})
		m.until("A has nothing open", m.quiescent)
	}
	m.issue(&modelOp{node: m.other, read: true})
	for _, c := range m.clients {
		_ = c.Close()
	}
	m.net.settle()
}

// ledger replays A's slots: where each write is, and what both files held after
// every slot.
func (m *model) ledger() (slot map[string]uint64, states [2][]string) {
	m.t.Helper()
	cl, err := m.nodes[roleA].r.roles.closureFor(m.nodes[roleA].r.hash)
	if err != nil {
		m.t.Fatal(err)
	}
	claims := cl.view.Claims()
	slices.SortFunc(claims, func(x, y logicalview.Claim) int { return cmp.Compare(x.Stage.Slot.Serial, y.Stage.Slot.Serial) })
	slot = map[string]uint64{}
	states = [2][]string{{""}, {""}}
	for i, claim := range claims {
		serial := claim.Stage.Slot.Serial
		if serial != uint64(i+1) || claim.Evidence == nil && i != len(claims)-1 {
			m.t.Fatalf("slot %d at position %d, resolved %v", serial, i+1, claim.Evidence != nil)
		}
		now := [2]string{states[0][i], states[1][i]}
		if edit := claim.Stage.Operations[0]; claim.Evidence != nil && !claim.Evidence.NoEffect && len(edit.Data) > 0 {
			token, file := string(edit.Data), slices.Index(m.files[:], edit.Object)
			if slot[token] != 0 {
				m.t.Errorf("%q is in the slots %d and %d", token, slot[token], serial)
			}
			slot[token] = serial
			b := append([]byte(now[file]), make([]byte, max(0, int(edit.Offset)+16-len(now[file])))...)
			copy(b[edit.Offset:], edit.Data)
			now[file] = string(b)
		}
		for f := range states {
			states[f] = append(states[f], now[f])
		}
	}
	return slot, states
}

type modelTally struct{ runs, ok, doubt, applied, refused, reads, kept, empty, checkpoints, passesRefused atomic.Int64 }

// judge wants for every answer: a success is in the ledger, in a slot after
// everything known when the command was given; "not done" is not in it; a read
// shows a state that is no older than that.
func (m *model) judge(tally *modelTally) {
	tally.runs.Add(1)
	slot, states := m.ledger()
	known := map[*modelOp]uint64{} // the slot that an answer proved
	slices.SortFunc(m.ops, func(x, y *modelOp) int { return cmp.Compare(x.end, y.end) })
	for _, op := range m.ops {
		low := uint64(0)
		for before, s := range known {
			if before.end < op.start {
				low = max(low, s)
			}
		}
		at, code := slot[op.token], op.result.Code
		switch {
		case op.read && code == fsapi.OK:
			tally.reads.Add(1)
			s := low
			for s < uint64(len(states[op.file])) && states[op.file][s] != string(op.result.Data) {
				s++
			}
			if s == uint64(len(states[op.file])) {
				m.t.Errorf("node %d read %q, which is no state since slot %d", op.node, op.result.Data, low)
				continue
			}
			known[op] = s
		case code == fsapi.Unavailable:
			if tally.refused.Add(1); !op.read && at != 0 {
				m.t.Errorf("node %d: %q is not done, but in slot %d", op.node, op.token, at)
			}
		case !op.read && code == fsapi.OK:
			if tally.ok.Add(1); at <= low {
				m.t.Errorf("node %d: %q succeeded in slot %d, after an answer at slot %d", op.node, op.token, at, low)
			}
			known[op] = at
		case !op.read && code == fsapi.IO:
			if tally.doubt.Add(1); at != 0 {
				tally.applied.Add(1)
			}
		default:
			m.t.Errorf("node %d: read %v, %v", op.node, op.read, code)
		}
	}
}

// 6 steps, 4 fates, the envelope of the step lost or not, either writer as the
// holder: 96 combinations, each with modelRounds different scripts. In the rounds
// after those the checkpoint producer runs too (client_checkpoint_model_test.go).
const modelRounds = 2

func TestHolderLossModel(t *testing.T) {
	var tally modelTally
	alone := uint64(modelSteps * modelFates * 4 * modelRounds)
	beside := producerSeeds(alone)
	t.Run("seeds", func(t *testing.T) {
		for seed := range alone + uint64(len(beside)) {
			if seed >= alone {
				seed = beside[seed-alone]
			}
			t.Run(fmt.Sprint(seed), func(t *testing.T) {
				t.Parallel()
				m := newModel(t, seed)
				if seed >= alone {
					m.produce(seed)
				}
				m.run()
				m.finish()
				m.judge(&tally)
				if m.producer != nil {
					m.judgeCheckpoints(&tally)
				}
				m.newAuthority(&tally)
				if t.Failed() {
					t.Logf("holder %d, step %d, fate %d, passes %v, slot %d", m.holder, m.step, m.fate, m.passes, m.occurrence)
				}
			})
		}
	})
	t.Logf("a new authority: refused on %d disks with data, none of the %d others", tally.kept.Load(), tally.empty.Load())
	t.Logf("%d seeds: %d writes done, %d in doubt (%d of them applied), %d calls refused, %d reads", tally.runs.Load(),
		tally.ok.Load(), tally.doubt.Load(), tally.applied.Load(), tally.refused.Load(), tally.reads.Load())
	t.Logf("%d checkpoints, %d passes of a producer refused", tally.checkpoints.Load(), tally.passesRefused.Load())
	if n := int64(len(beside)); tally.checkpoints.Load() < 3*n || tally.passesRefused.Load() < n {
		t.Error("the producer was exercised too little")
	}
	if runs := tally.runs.Load(); tally.ok.Load() < runs || tally.reads.Load() < runs || tally.applied.Load() == 0 || tally.doubt.Load() == tally.applied.Load() {
		t.Fatal("the simulation exercises too little")
	}
}
