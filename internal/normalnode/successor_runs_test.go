package normalnode

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/origintxn/keepstore"
	"git.buetow.org/homelabfs/internal/recovery/nextview"
	"git.buetow.org/homelabfs/internal/recovery/transition"
	"git.buetow.org/homelabfs/internal/replication/origin"
	"git.buetow.org/homelabfs/internal/vfs"
)

// What serves behind a takeover with transactions (r15 slice 7d): I2, I3 and what V1 installs, at two nodes with their roles, and never
// with the disk of A.

// toI3 is I2 and I3 at both nodes. It gives what V1 is asked for at each.
func (x *choosingRuns) toI3() (asks [2]ActivatedSuccessor, err error) {
	x.t.Helper()
	next, says := x.q.Successor, *x.q.Agreed
	m := record.TransitionManifest{Transition: x.promise.Transition, Trigger: triggerOf(x.old, next), Promise: x.promise, Successor: ptHash(x.t, next), Sequencer: next.Sequencer, Partner: next.OwnerPartner,
		Predecessors: []record.Hash{x.promise.PredecessorAuthority}, Fences: []record.Hash{{7}}, Reservation: record.Hash{9}, ReservationRevision: 5, Frontend: transition.FrontendFor(x.promise.Transition)}
	var recoveries [2]record.NormalRef
	for i := range 2 {
		said, err := x.says(record.ReportView, i)
		if err != nil {
			return asks, err
		}
		b, err := x.node[i].pair(x.t.Context(), x.q.Survey)
		if err != nil {
			return asks, err
		}
		recoveries[i] = *said.At
		m.Recoveries, m.Reports = append(m.Recoveries, *said.At), append(m.Reports, b.sets[0].Refs[len(b.sets[0].Refs)-1])
	}
	inOrder(x.t, m.Reports)
	inOrder(x.t, m.Recoveries)
	digest, err := record.ManifestHash(m)
	if err != nil {
		return asks, err
	}
	for i := range 2 {
		x.prepared(i)
		for _, what := range []uint8{record.ReportManifest, record.ReportStored, record.ReportStored} { // a repeat is the first one again
			got, err := x.way.courier().Install(x.t.Context(), what, x.node[i].self, record.ReportInstall{Survey: x.q.Survey, Recovery: says.Recovery, Manifest: m, Writes: true})
			if err != nil {
				return asks, fmt.Errorf("ask %d at %d: %w", what, i, err)
			}
			asks[i] = ActivatedSuccessor{Attempt: x.promise.Transition, Authority: next, Hash: m.Successor, Predecessor: x.promise.PredecessorAuthority, Recovery: recoveries[i], Manifest: *got.At,
				Survey: x.q.Survey, View: nextview.DigestOf(says.History, says.Ledger), Through: says.Through}
			asks[i].Activation.Manifest = digest
		}
	}
	return asks, nil
}

// prepared gives node i a place for the successor, and what I3 does beside it, but for the join record.
func (x *choosingRuns) prepared(i int) {
	x.t.Helper()
	r, name := x.node[i], filepath.Join(x.t.TempDir(), "authority")
	raw, err := record.EncodeNormalAuthority(x.old)
	if err != nil {
		x.t.Fatal(err)
	}
	writeRaw(x.t, name, string(raw), 0o600)
	if r.successors, err = NewSuccessorFiles(name, r.self.Node); err != nil {
		x.t.Fatal(err)
	}
	stream := func(a record.NormalAuthority) record.OriginStream { return originStream(a, r.self.Node, r.current) }
	r.ahead = &preparation{
		does: func(ctx context.Context, next record.NormalAuthority, _ record.Hash, view *nextview.View) error {
			if view != nil {
				return errors.New("transactions with a view")
			}
			return r.journals.begin(ctx, stream(next), r.self)
		},
		did: func(ctx context.Context, next record.NormalAuthority, _ record.Hash) error {
			j, err := r.journals.openedWithin(ctx, stream(next))
			if err == nil && (j == nil || j.Next() == 1) {
				err = errUnprepared
			}
			return err
		},
	}
}

// serves is what V1 does at both nodes behind the activation. The lost node keeps its place in the world, as node 2, and never answers.
func (x *choosingRuns) serves(asks [2]ActivatedSuccessor) (old *Replication, err error) {
	x.t.Helper()
	for i, role := range x.pairRoles() {
		k, gone, err := x.node[i].inherits(x.t.Context(), asks[i])
		if err != nil {
			return nil, err
		}
		if k.gone = goneOf(x.node[i].authority, asks[i].Authority, gone); len(k.gone) != 1 || k.gone[0] != x.lostLaunch().Node || !k.began() || k.image() == nil {
			return nil, fmt.Errorf("node %d begins without %v, began %v", i, k.gone, k.began())
		}
		k.before = []record.Hash{asks[i].Predecessor}
		x.nodes[role].r.roles.inherited.Store(k)
	}
	old = x.nodes[roleA].r
	if x.stays {
		old = x.nodes[x.lost()].r
	}
	for pair, id := range x.net.b.sessions {
		for _, i := range pair {
			x.nodes[i].r.CloseSession(id)
		}
		delete(x.net.b.sessions, pair)
	}
	x.net.settle()
	if x.stays {
		x.replaced()
	} else {
		x.turned()
	}
	x.authority = asks[0].Authority
	x.lineage = append(x.lineage, x.authority)
	for _, role := range []int{roleA, roleB} {
		if err := x.nodes[role].r.Install(x.authority); err != nil {
			return nil, fmt.Errorf("install at %d: %w", role, err)
		}
	}
	x.net.open(roleA, roleB)
	return old, nil
}

// turned makes B the first node of the world, C the second and A the last.
func (m *pairMix) turned() {
	turn(&m.nodes)
	turn(&m.power)
	turn(&m.disks)
	turn(&m.configs)
	turn(&m.launches)
	turn(&m.net.carriers)
	m.a = &watchedCarrier{SessionCarrier: m.net.carriers[roleA], self: m.nodes[roleA].launch}
}

func turn[T any](x *[roles]T) { x[0], x[1], x[2] = x[1], x[2], x[0] }

// takenMix is a random mix with A's power gone at its sync at, and B and C before S1 with random copies of A's journal. Nil: A selected nothing.
func takenMix(t *testing.T, seed uint64, loss vfs.LossMode, at int, rng *rand.Rand) *choosingRuns {
	t.Helper()
	m := newMix(t, seed, loss)
	m.power[roleA].at = at
	if m.begin() {
		m.works(rng, 8)
	}
	m.over(t)
	stream, frames := m.ofA7b()
	last := selectionsIn(t, frames)
	if len(last) == 0 {
		return nil
	}
	n := last[rng.IntN(len(last))]
	p := m.promise
	p.Exclusions = []record.NormalRef{refOf7c(t, frames[n])}
	return m.stepsOf(p, [2]int{n + 1 + rng.IntN(len(frames)-n), rng.IntN(len(frames) + 1)}, stream, frames)
}

// Wherever A's power goes, B and C serve behind the takeover. Each answer that a client had comes again, each write that it was told of is
// there once, and transactions and ordinary writes go on.
func TestThePairServesBehindATakeoverWithTransactions(t *testing.T) {
	for seed := range uint64(6) {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			t.Parallel()
			rng, ran := rand.New(rand.NewPCG(seed, 41)), 0
			for at := 20 + int(seed)*3; at < 170; at += 35 {
				x := takenMix(t, 9960+seed, []vfs.LossMode{vfs.Lose, vfs.Keep}[seed%2], at, rng)
				if x == nil {
					continue
				}
				m := x.pairMix
				if err := errors.Join(x.toS5(), x.toM4()); err != nil {
					t.Fatalf("sync %d: %v", at, err)
				}
				asks, err := x.toI3()
				if err != nil {
					t.Fatalf("sync %d: %v", at, err)
				}
				if _, err := x.serves(asks); err != nil {
					t.Fatalf("sync %d: %v", at, err)
				}
				if !m.work(3) { // each request again, with the answer that was given, and then the rest
					t.Fatalf("sync %d: dark", at)
				}
				m.after(3)
				w := m.asks("behind")
				if s := w.status(); s.State != origin.Replied || s.NoEffect || s.Denied != nil || !m.shows("behind") {
					t.Fatalf("sync %d: an ordinary write behind the takeover: %+v, %v", at, s, w.err)
				}
				op := m.asksOf(roleB, "of the partner") // where the clients are now
				if s, effect := m.toldAt(roleB, op); !effect || !m.shows("of the partner") {
					t.Fatalf("sync %d: a write of the partner: %+v, carriers %v, %v", at, s, m.net.carriers[roleA].LastError(), m.net.carriers[roleB].LastError())
				}
				ran++
			}
			if ran < 2 {
				t.Errorf("only %d takeovers", ran)
			}
		})
	}
}

// toBeside is behind I3, with a node that has what B's disks have, and an empty store of takeovers.
func toBeside(t *testing.T) (x *choosingRuns, n *Node, hash record.Hash) {
	t.Helper()
	x = takenMix(t, 9980, vfs.Lose, 90, rand.New(rand.NewPCG(3, 43)))
	if x == nil {
		t.Fatal("A selected nothing")
	}
	if err := errors.Join(x.toS5(), x.toM4()); err != nil {
		t.Fatal(err)
	}
	asks, err := x.toI3()
	if err != nil {
		t.Fatal(err)
	}
	hash = asks[0].Hash
	seen := sawActive(t, asks[0].Authority, x.old, 7)
	seen.Attempt = x.promise.Transition
	if _, err := x.node[0].successors.KeepActivation(seen); err != nil {
		t.Fatal(err)
	}
	return x, x.startedAgain(), hash
}

// startedAgain is a new process over the disks of B.
func (x *choosingRuns) startedAgain() *Node {
	x.t.Helper()
	disk, err := vfs.NewSimulator(vfs.Config{})
	if err != nil {
		x.t.Fatal(err)
	}
	store, err := keepstore.OpenTakeovers(x.t.Context(), disk, "takeovers", keepstore.Limits{})
	if err != nil {
		x.t.Fatal(err)
	}
	return &Node{takeover: &takeoverStart{root: x.node[0].seals.root, successors: x.node[0].successors},
		repl: &Replication{roles: &roleState{cfg: RoleConfig{runs: &runsConfig{takeovers: store}}}}}
}

// A node that starts again behind the takeover takes what the authority began with from beside the seals into its store, once. Then it can be
// of the next pair. It has no start, so no role ever begins from it.
func TestAStartedNodeKeepsWhatItsAuthorityBeganFrom(t *testing.T) {
	x, n, hash := toBeside(t)
	if n.repl.roles.hasBaseOf(x.q.Successor, hash) || n.repl.roles.succeeds(hash) != nil {
		t.Fatal("it is known before anybody looked")
	}
	for range 2 {
		if err := n.takesBase(t.Context(), x.q.Successor, hash); err != nil {
			t.Fatal(err)
		}
	}
	k := n.repl.roles.succeeds(hash)
	if !n.repl.roles.hasBaseOf(x.q.Successor, hash) || !k.began() || k.image() != nil || k.runs.start != nil {
		t.Fatalf("%+v", k)
	}
	kept, ok, err := n.repl.roles.cfg.runs.takeovers.Load(t.Context(), hash)
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	if raw, err := keepstore.EncodeTakeover(kept); err != nil || sha(raw) != x.q.Agreed.Ledger {
		t.Fatalf("it keeps something else than both agreed on: %v", err)
	}
	// Nothing is beside the seals any more: the store has it, also for the next process.
	if err := x.control.Unlink(t.Context(), x.node[0].seals.evidence()); err != nil {
		t.Fatal(err)
	}
	next := x.startedAgain()
	next.repl.roles.cfg.runs.takeovers = n.repl.roles.cfg.runs.takeovers
	if err := next.takesBase(t.Context(), x.q.Successor, hash); err != nil || !next.repl.roles.hasBaseOf(x.q.Successor, hash) {
		t.Fatal(err)
	}
	// A node of no pair has neither, and says no more than that.
	third := x.startedAgain()
	if err := third.takesBase(t.Context(), x.q.Successor, hash); err != nil || third.repl.roles.hasBaseOf(x.q.Successor, hash) || third.repl.roles.succeeds(hash) != nil {
		t.Fatal(err)
	}
}

// What is damaged beside the seals, or of another authority, is taken for nothing and stays.
func TestDamagedEvidenceIsNeverTaken(t *testing.T) {
	x, n, hash := toBeside(t)
	disk, name := x.control, x.node[0].seals.evidence()
	raw, err := x.node[0].seals.read(t.Context(), name, maxEvidence+32)
	if err != nil {
		t.Fatal(err)
	}
	for what, bytes := range map[string][]byte{"empty": {}, "short": raw[:20], "without its end": raw[:len(raw)-32], "one bit": flipped(raw, len(raw)/2), "the end": flipped(raw, len(raw)-1)} {
		if err := vfs.PublishFile(t.Context(), disk, name+".tmp", name, bytes, nil); err != nil {
			t.Fatal(err)
		}
		if err := n.takesBase(t.Context(), x.q.Successor, hash); !errors.Is(err, errSealDamaged) || n.repl.roles.succeeds(hash) != nil {
			t.Errorf("%s: %v", what, err)
		}
		if _, err := x.says(record.ReportView, 0); err == nil {
			t.Errorf("%s: M4 goes on", what)
		}
	}
	if err := vfs.PublishFile(t.Context(), disk, name+".tmp", name, raw, nil); err != nil {
		t.Fatal(err)
	}
	other := x.q.Successor
	other.ManifestVersion++
	if err := n.takesBase(t.Context(), other, ptHash(t, other)); err != nil || n.repl.roles.succeeds(ptHash(t, other)) != nil {
		t.Errorf("another authority: %v", err)
	}
	seen := sawActive(t, other, x.old, 9)
	seen.Attempt = x.promise.Transition
	n.takeover.successors = x.filesOf(other)
	if _, err := n.takeover.successors.KeepActivation(seen); err != nil {
		t.Fatal(err)
	}
	if err := n.takesBase(t.Context(), other, ptHash(t, other)); err == nil || n.repl.roles.succeeds(ptHash(t, other)) != nil {
		t.Errorf("evidence of another authority under this attempt: %v", err)
	}
}

func flipped(raw []byte, at int) []byte {
	raw = append([]byte(nil), raw...)
	raw[at] ^= 1
	return raw
}

func (x *choosingRuns) filesOf(next record.NormalAuthority) *SuccessorFiles {
	x.t.Helper()
	x.prepared(0)
	if err := x.node[0].successors.Store(next, []record.Hash{x.promise.PredecessorAuthority}); err != nil {
		x.t.Fatal(err)
	}
	return x.node[0].successors
}

// I3 wants the evidence there before the commit: without it nobody could serve behind it. V1 wants the very result of M4.
func TestNoSuccessorWithoutItsEvidence(t *testing.T) {
	x, _, _ := toBeside(t)
	asks, err := x.toI3()
	if err != nil {
		t.Fatal(err)
	}
	for name, edit := range map[string]func(*ActivatedSuccessor){
		"view":    func(s *ActivatedSuccessor) { s.View[0]++ },
		"through": func(s *ActivatedSuccessor) { s.Through++ },
	} {
		s := asks[0]
		edit(&s)
		if _, _, err := x.node[0].inherits(t.Context(), s); err == nil {
			t.Errorf("another %s is served", name)
		}
	}
	if err := x.control.Unlink(t.Context(), x.node[0].seals.evidence()); err != nil {
		t.Fatal(err)
	}
	if _, _, err := x.node[0].inherits(t.Context(), asks[0]); err == nil {
		t.Error("it is served without evidence")
	}
	if _, err := x.toI3(); err == nil {
		t.Error("I3 goes on without evidence")
	}
}

// A node that only keeps copies under the authority looks at nothing on its disk and begins with nothing.
func TestANodeThatKeepsCopiesBeginsNothing(t *testing.T) {
	x, _, hash := toBeside(t)
	r := x.nodes[roleC].r
	r.copies.Store(&hash)
	start, err := r.roles.begin(t.Context(), x.q.Successor, nil)
	if err != nil || start.history != nil || start.hash != hash {
		t.Fatalf("%+v, %v", start, err)
	}
	r.copies.Store(nil)
	if _, err := r.roles.begin(t.Context(), x.q.Successor, nil); err == nil {
		t.Fatal("a node with a role takes a disk with data that nobody proved")
	}
}

// What a node with transactions lacks for a successor it says before anything is closed.
func TestWhoCanServeNoTransactionsSaysSo(t *testing.T) {
	whole := func() *Node {
		return &Node{client: &Client{}, repl: &Replication{roles: &roleState{cfg: RoleConfig{runs: &runsConfig{takeovers: oneTakeover{}, ownWrites: true, othersWrites: true}}}}}
	}
	mounted := whole()
	mounted.client.mount, mounted.client.survives = &LabMount{}, true // one that would not go on lacks earlier, in lacksForServing
	for _, n := range []*Node{whole(), mounted} {
		if err := n.lacksForRuns(); err != nil {
			t.Fatal(err)
		}
	}
	for name, edit := range map[string]func(*Node){
		"store":         func(n *Node) { n.repl.roles.cfg.runs.takeovers = nil },
		"own writes":    func(n *Node) { n.repl.roles.cfg.runs.ownWrites = false },
		"others writes": func(n *Node) { n.repl.roles.cfg.runs.othersWrites = false },
		"snapshots":     func(n *Node) { n.repl.snapshot = &snapshotGate{} },
	} {
		n := whole()
		edit(n)
		if err := n.lacksForRuns(); !errors.Is(err, ErrServeNotBuilt) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// A try by the clock that failed is told until the next one, which waits. Another authority does not wait for it.
func TestALateTryWaits(t *testing.T) {
	var l lateRuns
	now, tries, full := time.Unix(100, 0), 0, errors.New("full")
	try := func(err error) func() error { return func() error { tries++; return err } }
	for _, s := range []struct {
		after time.Duration
		hash  byte
		gives error
		want  error
		tries int
	}{{0, 1, full, full, 1}, {time.Second, 1, nil, full, 1}, {2 * time.Second, 2, full, full, 2}, {lateRunsPause + 3*time.Second, 2, nil, nil, 3}, {lateRunsPause + 4*time.Second, 2, nil, nil, 4}} {
		if err := l.takes(record.Hash{s.hash}, now.Add(s.after), try(s.gives)); !errors.Is(err, s.want) || tries != s.tries {
			t.Fatalf("%+v: %v, %d tries", s, err, tries)
		}
	}
}

// What the evidence says is the same whether the store has it in memory at once or reads through it, also where only a frame shows that an
// authority before had a slot.
func TestEvidenceSaysTheSameReadThrough(t *testing.T) {
	x, _, hash := toBeside(t)
	made, _, err := x.node[0].seals.readEvidence(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(made.Predecessors) != 1 || made.Start != (record.Hash{}) || !begunBefore(made) {
		t.Fatal("something else than a frame shows it")
	}
	none := made // nothing was ever written
	none.Journals, none.Equivalents = slices.Clone(made.Journals), nil
	for i := range none.Journals {
		none.Journals[i].Frames = nil
	}
	for what, c := range map[string]struct {
		t     origintxn.Takeover
		begun bool
	}{"with slots": {made, true}, "without": {none, false}} {
		disk, err := vfs.NewSimulator(vfs.Config{})
		if err != nil {
			t.Fatal(err)
		}
		store, err := keepstore.OpenTakeovers(t.Context(), disk, "takeovers", keepstore.Limits{})
		if err != nil {
			t.Fatal(err)
		}
		if _, _, ok, err := keptEvidence(t.Context(), store, hash); ok || err != nil {
			t.Fatal(ok, err)
		}
		if err := store.Keep(t.Context(), c.t); err != nil {
			t.Fatal(err)
		}
		for _, kept := range []takeovers{store, oneTakeover{c.t}} {
			if named, begun, ok, err := keptEvidence(t.Context(), kept, hash); err != nil || !ok || named != (namedStart{authority: hash}) || begun != c.begun {
				t.Errorf("%s, %T: %+v, %v, %v, %v", what, kept, named, begun, ok, err)
			}
		}
	}
}
