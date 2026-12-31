package normalnode

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/origintxn/keepstore"
	"git.buetow.org/homelabfs/internal/recovery/resolved"
	"git.buetow.org/homelabfs/internal/replication/origin"
	"git.buetow.org/homelabfs/internal/vfs"
)

// store7f is a store of its own, over a disk that can lose its power.
func store7f(t *testing.T, disk *vfs.Simulator, limits keepstore.Limits) *keepstore.Takeovers {
	t.Helper()
	store, err := keepstore.OpenTakeovers(t.Context(), disk, "takeovers", limits)
	if err != nil {
		t.Fatal(err)
	}
	return store
}

func disk7f(t *testing.T) *vfs.Simulator {
	t.Helper()
	disk, err := vfs.NewSimulator(vfs.Config{})
	if err != nil {
		t.Fatal(err)
	}
	return disk
}

// Two takeovers in a row, each node with its own store. The file that takeover-base writes at the first pair is the only way by which the
// node that came back has the evidence. Then the new sequencer is lost, and the pair is the old partner and that node. Each write that was
// told is there, and both stores take the second evidence behind the first. With evidence that differs from the pair's in anything, L1 ends
// the attempt before anything is written.
func TestReview7fTheFileIsAllThatThePairOfTheSecondTakeoverHas(t *testing.T) {
	wrong := map[string]func(*origintxn.Takeover){
		"baseline":    func(x *origintxn.Takeover) { x.Baseline[3] ^= 1 },
		"no witness":  func(x *origintxn.Takeover) { x.Witnesses = x.Witnesses[:1] },
		"less kept":   func(x *origintxn.Takeover) { x.Equivalents = nil },
		"nobody gone": func(x *origintxn.Takeover) { x.Gone = nil },
		"another line": func(x *origintxn.Takeover) {
			x.Predecessors = append([]record.NormalAuthority{}, x.Predecessors...)
			x.Predecessors[0].RegistryRevision += 7
			x.Witnesses, x.Equivalents, x.Lost = nil, nil, nil
		},
	}
	names := []string{"", "baseline", "", "no witness", "less kept", "", "nobody gone", "another line"}
	ran, refused := 0, 0
	for seed, how := range names {
		rng := rand.New(rand.NewPCG(uint64(seed), 78))
		x := takenMix(t, 10200+uint64(seed), []vfs.LossMode{vfs.Lose, vfs.Keep}[seed%2], 40+rng.IntN(120), rng)
		if x == nil {
			continue
		}
		if err := errors.Join(x.toS5(), x.toM4()); err != nil {
			t.Fatal(err)
		}
		asks, err := x.toI3()
		if err != nil {
			t.Fatal(err)
		}
		first, _, err := x.node[0].seals.readEvidence(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if _, err := x.serves(asks); err != nil {
			t.Fatal(err)
		}
		m, hash := x.pairMix, asks[0].Hash
		stores := [roles]*keepstore.Takeovers{}
		var files [2][]byte
		for i, role := range []int{roleA, roleB} { // the new pair
			stores[role] = store7f(t, disk7f(t), keepstore.Limits{})
			if err := stores[role].Keep(t.Context(), first); err != nil {
				t.Fatal(err)
			}
			r := m.nodes[role].r
			r.roles.cfg.runs.takeovers = stores[role]
			gives := &Node{takeover: &takeoverStart{successors: x.node[i].successors}, repl: r}
			if err := gives.takesRuns(t.Context(), hash); err != nil {
				t.Fatal(err)
			}
			paths, err := gives.SaveBase(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			if files[i], err = os.ReadFile(paths[1]); err != nil {
				t.Fatal(err)
			}
		}
		if !bytes.Equal(files[0], files[1]) {
			t.Fatal("two files")
		}
		if how != "" {
			other := first
			wrong[how](&other)
			s := store7f(t, disk7f(t), keepstore.Limits{})
			if err := s.Keep(t.Context(), other); err != nil {
				t.Fatalf("%s: %v", how, err)
			}
			var out bytes.Buffer
			if err := keepstore.Give(t.Context(), &out, hash, s, nil); err != nil {
				t.Fatal(err)
			}
			files[0] = out.Bytes()
		}
		m.boot(roleC) // the first sequencer comes back, with nothing
		back := m.nodes[roleC].r
		node, store := followsWithRuns(t, x.old, m.nodes[roleC].launch.Node)
		node.repl, stores[roleC] = back, store
		back.roles.cfg.runs.takeovers = store
		if stores[roleB] == m.nodes[roleC].r.roles.cfg.runs.takeovers || m.nodes[roleB].r.roles.cfg.runs.takeovers != takeovers(stores[roleB]) {
			t.Fatal("the nodes share a store")
		}
		writeRaw(t, node.takeover.successors.BasePath(hash), string(files[0]), 0o600)
		if err := node.takesBase(t.Context(), m.authority, hash); err != nil || !back.roles.hasBaseOf(m.authority, hash) {
			t.Fatalf("%s: %v", how, err)
		}
		if err := os.Remove(node.takeover.successors.BasePath(hash)); err != nil {
			t.Fatal(err)
		}
		back.copies.Store(&hash)
		if err := back.Install(m.authority); err != nil {
			t.Fatal(err)
		}

		m.power[roleA].at = m.power[roleA].syncs + rng.IntN(150)
		told := map[string]record.UUID{}
		var own []ownAsk
		if m.work(1 + rng.IntN(3)) {
			for i := range 3 {
				if !m.dark() {
					own = append(own, m.asks(fmt.Sprintf("second%d", i)))
				}
				if !m.dark() {
					name := fmt.Sprintf("partner%d", i)
					told[name] = m.asksOf(roleB, name)
				}
			}
		}
		m.power[roleA].cut()
		m.net.settle()
		var must []string
		for i, w := range own {
			if s := w.status(); s.State == origin.Replied && !s.NoEffect && s.Denied == nil {
				must = append(must, fmt.Sprintf("second%d", i))
			}
		}
		for name, op := range told {
			if _, effect := m.toldAt(roleB, op); effect {
				must = append(must, name)
			}
		}
		m.over(t)
		m.before = &first
		if _, err := m.journalsOf(roleC).Journal(t.Context(), originStream(m.old, m.nodes[roleC].launch.Node, back.roles.cfg.Journal)); err != nil {
			t.Fatal(err)
		}
		stream, frames := m.ofA7b()
		last := selectionsIn(t, frames)
		if len(last) == 0 {
			continue
		}
		n := last[rng.IntN(len(last))]
		p := m.promise
		p.Exclusions = []record.NormalRef{refOf7c(t, frames[n])}
		again := m.stepsOf(p, [2]int{n + 1 + rng.IntN(len(frames)-n), rng.IntN(len(frames) + 1)}, stream, frames)
		for i, role := range []int{roleB, roleC} {
			if again.node[i].roles.cfg.runs.takeovers != takeovers(stores[role]) {
				t.Fatalf("node %d of the second pair has another store", i)
			}
		}
		if err := again.toS5(); !errors.Is(err, resolved.ErrSuccessor) {
			t.Fatalf("seed %d: %v", seed, err)
		}
		digest, err := again.way.agrees(again.stands[0], again.stands[1])
		if err != nil {
			t.Fatal(err)
		}
		next, err := resolved.Successor(m.old, m.promise, id(223), [2]record.Launch{again.node[0].self, again.node[1].self}, []record.Hash{{8}})
		if err != nil {
			t.Fatal(err)
		}
		again.q = record.ReportChoice{Survey: digest, Successor: next}
		err = again.toM4()
		if how != "" {
			t.Logf("%s: %v", how, err)
			if err == nil {
				t.Fatalf("%s: both nodes go on from evidence that differs", how)
			}
			for i := range 2 {
				if _, _, err := again.node[i].seals.readEvidence(t.Context()); err == nil {
					t.Errorf("%s: node %d wrote its evidence", how, i)
				}
			}
			refused++
			continue
		}
		if err != nil {
			t.Fatalf("seed %d: %v", seed, err)
		}
		if asks, err = again.toI3(); err != nil {
			t.Fatal(err)
		}
		for i, role := range []int{roleB, roleC} {
			second, _, err := again.node[i].seals.readEvidence(t.Context())
			if err != nil || len(second.Predecessors) != 2 {
				t.Fatal(err)
			}
			if err := stores[role].Keep(t.Context(), second); err != nil {
				t.Fatalf("seed %d, node %d: %v", seed, i, err)
			}
			if got, ok, err := stores[role].Load(t.Context(), asks[i].Hash); err != nil || !ok || !reflect.DeepEqual(got.Successor, second.Successor) {
				t.Fatal(ok, err)
			}
		}
		if a, _ := stores[roleB].Digest(asks[0].Hash); a != again.q.Agreed.Ledger {
			t.Fatal("the store has other evidence than was agreed")
		}
		if _, err := again.serves(asks); err != nil {
			t.Fatal(err)
		}
		if !m.work(3) {
			t.Fatal("dark")
		}
		m.after(3)
		for _, name := range must {
			if !m.shows(name) {
				t.Fatalf("seed %d: %s was told and is lost", seed, name)
			}
		}
		if w := m.asks("third"); w.status().State != origin.Replied || !m.shows("third") {
			t.Fatal(w.err)
		}
		ran++
	}
	t.Logf("%d second takeovers, %d refused", ran, refused)
	if ran < 2 || refused < 3 {
		t.Error("too few")
	}
}

// A pair node that cannot use what lies beside its seals, or has no room, and finds a base file.
func TestReview7fAPairNodeWithABaseFile(t *testing.T) {
	x, n := behindI4of7d(t, 10010, vfs.Lose, 90, keepstore.Limits{})
	if x == nil {
		t.Fatal("nothing selected")
	}
	x.closesOld()
	for _, m := range n {
		if _, err := m.v.ServeSuccessor(t.Context(), m.ask); err != nil {
			t.Fatal(err)
		}
	}
	hash := n[0].ask.Hash
	paths, err := n[0].SaveBase(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(paths[1])
	if err != nil {
		t.Fatal(err)
	}
	b := n[1]
	lost := func(limits keepstore.Limits) *keepstore.Takeovers {
		s := store7f(t, disk7f(t), limits)
		b.repl.roles.cfg.runs.takeovers = s
		b.repl.roles.keptRuns.Store(nil)
		b.repl.roles.evidence.Store(nil)
		return s
	}
	writeRaw(t, b.takeover.successors.BasePath(hash), string(raw), 0o600)

	full := lost(keepstore.Limits{Records: 10, Bytes: 4096})
	err = b.takesRuns(t.Context(), hash)
	t.Logf("full: %v", err)
	if _, ok, lerr := full.Load(t.Context(), hash); !errors.Is(err, keepstore.ErrFull) || errors.Is(err, ErrBaseFile) || ok || lerr != nil || b.repl.roles.hasBaseOf(b.ask.Authority, hash) {
		t.Fatalf("a full store: %v, %v, %v", err, ok, lerr)
	}
	_, err = b.SaveBase(t.Context())
	t.Logf("full, takeover-base: %v", err)
	if !errors.Is(err, ErrNoBase) || !strings.Contains(err.Error(), "The other node") {
		t.Fatal(err)
	}

	whole := lost(keepstore.Limits{})
	seals := reportSeals{b.takeover.root, b.ask.Activation.Attempt}
	f, err := seals.root.Open(t.Context(), seals.evidence(), os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteAt(t.Context(), []byte("xxxxxxxx"), 100); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	base := b.takeover.successors.BasePath(hash)
	if err := os.Rename(base, base+".away"); err != nil {
		t.Fatal(err)
	}
	if err := b.takesRuns(t.Context(), hash); !errors.Is(err, errEvidenceDamaged) || b.repl.roles.hasBaseOf(b.ask.Authority, hash) {
		t.Fatalf("damaged beside the seals, and no base file: %v", err)
	}
	writeRaw(t, base, string(raw[:len(raw)-1]), 0o600)
	if err := b.takesRuns(t.Context(), hash); !errors.Is(err, errEvidenceDamaged) || !errors.Is(err, ErrBaseFile) {
		t.Fatalf("both damaged: %v", err)
	}
	if err := os.Rename(base+".away", base); err != nil {
		t.Fatal(err)
	}
	if err := b.takesRuns(t.Context(), hash); err != nil || !b.repl.roles.hasBaseOf(b.ask.Authority, hash) {
		t.Fatalf("damaged beside the seals, and a good base file: %v", err)
	}
	if _, ok, err := whole.Load(t.Context(), hash); !ok || err != nil {
		t.Fatal(ok, err)
	}
	lost(keepstore.Limits{})
	if err := seals.root.(*vfs.Simulator).Unlink(t.Context(), seals.evidence()); err != nil {
		t.Fatal(err)
	}
	if err := b.takesRuns(t.Context(), hash); err != nil || !b.repl.roles.hasBaseOf(b.ask.Authority, hash) {
		t.Fatalf("gone beside the seals: %v", err)
	}
	if again, err := b.SaveBase(t.Context()); err != nil {
		t.Fatal(err)
	} else if got, err := os.ReadFile(again[1]); err != nil || !bytes.Equal(got, raw) {
		t.Fatal("what was taken from the file is given on as something else")
	}
}

// cuts7f ends the power at sync n, before it.
type cuts7f struct {
	*vfs.Simulator
	left int
}

var errCut7f = errors.New("the power is gone")

func (c *cuts7f) SyncDir(ctx context.Context, name string) error {
	if c.left--; c.left < 0 {
		return errCut7f
	}
	return c.Simulator.SyncDir(ctx, name)
}

func (c *cuts7f) Rename(ctx context.Context, from, to string) error {
	if c.left--; c.left < 0 {
		return errCut7f
	}
	return c.Simulator.Rename(ctx, from, to)
}

// The power goes within Take and within saveRuns. A new process has all of it or nothing, never says that it has what it lacks, and the
// repeat brings the same bytes.
func TestReview7fPowerCuts(t *testing.T) {
	x, n := behindI4of7d(t, 10010, vfs.Lose, 90, keepstore.Limits{})
	if x == nil {
		t.Fatal("nothing selected")
	}
	x.closesOld()
	a := n[0]
	if _, err := a.v.ServeSuccessor(t.Context(), a.ask); err != nil {
		t.Fatal(err)
	}
	next, hash := a.ask.Authority, a.ask.Hash
	s := a.takeover.successors
	paths, err := a.SaveBase(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(paths[1])
	if err != nil {
		t.Fatal(err)
	}
	// saveRuns: each of its steps fails, with an old file in place and without.
	temps := func() (names []string) {
		all, err := filepath.Glob(s.name + baseTempInfix + "*")
		if err != nil {
			t.Fatal(err)
		}
		return all
	}
	syncFile, rename := s.syncFile, s.rename
	for _, there := range []bool{true, false} {
		if !there {
			if err := os.Remove(paths[1]); err != nil {
				t.Fatal(err)
			}
		}
		s.syncFile = func(f *os.File) error {
			if strings.Contains(f.Name(), baseTempInfix) {
				return errCut7f
			}
			return syncFile(f)
		}
		if _, err := a.SaveBase(t.Context()); !errors.Is(err, errCut7f) {
			t.Fatal(err)
		}
		s.syncFile = syncFile
		s.rename = func(string, string) error { return errCut7f }
		if _, err := a.SaveBase(t.Context()); !errors.Is(err, errCut7f) {
			t.Fatal(err)
		}
		s.rename = rename
		ctx, stop := context.WithCancel(t.Context())
		stop()
		if _, err := a.SaveBase(ctx); !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
		if got, err := os.ReadFile(paths[1]); there != (err == nil) || there && !bytes.Equal(got, raw) || len(temps()) != 0 {
			t.Fatalf("there %v: %v, left %v", there, err, temps())
		}
		writeRaw(t, s.name+baseTempInfix+"0123456789abcdef", "a part", 0o600) // of a process that ended
		if _, err := a.SaveBase(t.Context()); err != nil || len(temps()) != 0 {
			t.Fatal(err, temps())
		}
		if got, err := os.ReadFile(paths[1]); err != nil || !bytes.Equal(got, raw) {
			t.Fatal(err)
		}
	}
	// Take: at each rename and each sync of a directory.
	for at := range 40 {
		disk := &cuts7f{disk7f(t), 1 << 30}
		store, err := keepstore.OpenTakeovers(t.Context(), disk, "takeovers", keepstore.Limits{})
		if err != nil {
			t.Fatal(err)
		}
		node, _ := followsWithRuns(t, x.old, x.old.Sequencer.Node)
		node.repl.roles.cfg.runs.takeovers = store
		writeRaw(t, node.takeover.successors.BasePath(hash), string(raw), 0o600)
		disk.left = at
		err = node.takesBase(t.Context(), next, hash)
		done := disk.left >= 0
		if (err == nil) != node.repl.roles.hasBaseOf(next, hash) || done != (err == nil) {
			t.Fatalf("cut %d: %v, and has it: %v", at, err, node.repl.roles.hasBaseOf(next, hash))
		}
		if !done {
			t.Logf("cut %d: %v; repeat: %v", at, err, node.takesBase(t.Context(), next, hash))
		}
		disk.left = 1 << 30
		_ = store.Close()
		disk.Crash()
		store = store7f(t, disk.Simulator, keepstore.Limits{})
		got, ok, lerr := store.Load(t.Context(), hash)
		if lerr != nil || done && !ok {
			t.Fatalf("cut %d: %v %v", at, ok, lerr)
		}
		if ok && got.Baseline == (record.Hash{}) {
			t.Fatal("half")
		}
		node, _ = followsWithRuns(t, x.old, x.old.Sequencer.Node) // the next process
		node.repl.roles.cfg.runs.takeovers = store
		writeRaw(t, node.takeover.successors.BasePath(hash), string(raw), 0o600)
		if err := node.takesBase(t.Context(), next, hash); err != nil || !node.repl.roles.hasBaseOf(next, hash) {
			t.Fatalf("cut %d, again: %v", at, err)
		}
		if d, ok := store.Digest(hash); !ok || d != x.q.Agreed.Ledger {
			t.Fatal("other bytes")
		}
		if done {
			if at == 0 {
				t.Fatal("no cut")
			}
			return
		}
	}
	t.Fatal("no end")
}

// The pair serves clients while a person asks for the base again and again, the loop of the daemon looks for one, and an activation is read.
func TestReview7fTheBaseBesideADaemonThatServes(t *testing.T) {
	x, n := behindI4of7d(t, 10010, vfs.Lose, 90, keepstore.Limits{})
	if x == nil {
		t.Fatal("nothing selected")
	}
	x.closesOld()
	for _, m := range n {
		if _, err := m.v.ServeSuccessor(t.Context(), m.ask); err != nil {
			t.Fatal(err)
		}
	}
	x.opened7d(n)
	next, hash := n[0].ask.Authority, n[0].ask.Hash
	back, _ := followsWithRuns(t, x.old, x.old.Sequencer.Node)
	paths, err := n[0].SaveBase(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	stop, ended := make(chan struct{}), make(chan error, 16)
	loop := func(do func() error) {
		go func() {
			for {
				select {
				case <-stop:
					ended <- nil
					return
				default:
				}
				if err := do(); err != nil {
					ended <- err
					return
				}
			}
		}()
	}
	loops := 1
	for _, m := range n {
		loops += 4
		loop(func() error {
			if _, err := m.SaveBase(context.Background()); !errors.Is(err, ErrNoBase) { // that one while it is taken again, below
				return err
			}
			return nil
		})
		loop(m.TakeLateBase)
		loop(func() error { _, _, err := m.takeover.successors.KeptActivation(); return err })
		loop(func() error {
			m.repl.roles.keptRuns.Store(nil) // as a node that did not take it yet
			m.installMu.Lock()
			defer m.installMu.Unlock()
			return m.takesRuns(context.Background(), hash)
		})
	}
	loop(func() error { // the person copies while it is written
		raw, err := os.ReadFile(paths[1])
		if err == nil {
			to := back.takeover.successors.BasePath(hash)
			if err = os.WriteFile(to+".new", raw, 0o600); err == nil {
				err = os.Rename(to+".new", to)
			}
		}
		back.repl.roles.keptRuns.Store(nil)
		back.repl.roles.inherited.Store(nil)
		return errors.Join(err, back.takesBase(context.Background(), next, hash))
	})
	for i := range 6 {
		for _, role := range []int{roleA, roleB} {
			name := fmt.Sprintf("beside%d-%d", i, role)
			if role == roleA {
				if w := x.asks(name); w.status().State != origin.Replied {
					t.Error(w.err)
				}
			} else {
				x.asksOf(role, name)
			}
			if !x.shows(name) {
				t.Errorf("%s is not there", name)
			}
		}
	}
	close(stop)
	for range loops {
		if err := <-ended; err != nil {
			t.Error(err)
		}
	}
	if !back.repl.roles.hasBaseOf(next, hash) {
		t.Error("the node that came back has no base")
	}
}
