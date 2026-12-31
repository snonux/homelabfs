package normalnode

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/origintxn/keepstore"
	"git.buetow.org/homelabfs/internal/recovery/resolved"
	"git.buetow.org/homelabfs/internal/recovery/selection"
	"git.buetow.org/homelabfs/internal/recovery/takeover"
	"git.buetow.org/homelabfs/internal/vfs"
)

// base7e is a world behind M4, whose evidence is in a store of its own on disk, as behind V1.
func base7e(t *testing.T) (x *choosingRuns, made origintxn.Takeover, store *keepstore.Takeovers, disk *vfs.Simulator) {
	t.Helper()
	x = takenMix(t, 10460, vfs.Lose, 90, rand.New(rand.NewPCG(3, 5)))
	if x == nil {
		t.Fatal("nothing selected")
	}
	if err := errors.Join(x.toS5(), x.toM4()); err != nil {
		t.Fatal(err)
	}
	made, _, err := x.node[0].seals.readEvidence(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if disk, err = vfs.NewSimulator(vfs.Config{}); err != nil {
		t.Fatal(err)
	}
	if store, err = keepstore.OpenTakeovers(t.Context(), disk, "takeovers", keepstore.Limits{}); err != nil {
		t.Fatal(err)
	}
	if err := store.Keep(t.Context(), made); err != nil {
		t.Fatal(err)
	}
	return x, made, store, disk
}

// What the authority began from was there when this node took it, and cannot be read any more. L1 waits for it, behind C1 and for good, so
// a plan has to say it: a baseline of a checkpoint is verified byte for byte there too.
func TestReview7eThePlanReadsWhatTheAuthorityBeganFrom(t *testing.T) {
	for name, breaks := range map[string]func(*keepstore.Takeovers, *vfs.Simulator, string) error{
		"the file is gone": func(_ *keepstore.Takeovers, d *vfs.Simulator, file string) error { return d.Unlink(t.Context(), file) },
		"the store failed": func(s *keepstore.Takeovers, _ *vfs.Simulator, _ string) error { return s.Close() },
	} {
		t.Run(name, func(t *testing.T) {
			x, made, store, disk := base7e(t)
			hash := ptHash(t, made.Successor)
			roles := x.nodes[roleB].r.roles
			roles.cfg.runs.takeovers = store
			roles.keptRuns.Store(&hash) // takesRuns
			digest, ok := store.Digest(hash)
			if !ok {
				t.Fatal("not kept")
			}
			if err := breaks(store, disk, fmt.Sprintf("takeovers/%08d-%x.kept", 1, digest)); err != nil {
				t.Fatal(err)
			}
			r := x.node[0]
			r.authority = made.Successor
			if _, err := r.evidenceFor(t.Context(), bothDisks{}, made.Successor); !errors.Is(err, errStoreUnread) {
				t.Fatalf("L1 can read it: %v", err)
			}
			if !roles.hasBaseOf(made.Successor, hash) {
				t.Skip("NO_BASE says it")
			}
			if d := x.looksAt(roleB, made.Successor); d.runs.err == nil {
				t.Errorf("L1 waits for good, and the plan sees nothing: %+v", d.runs)
			}
		})
	}
}

// A statement that is there twice, or in another place, decides nothing: the same history comes of the evidence with each of them five times.
func TestReview7eStatementsOnce(t *testing.T) {
	ran := 0
	for seed := range uint64(5) {
		x := takenMix(t, 10500+seed, []vfs.LossMode{vfs.Lose, vfs.Keep}[seed%2], 50+int(seed)*20, rand.New(rand.NewPCG(seed, 5)))
		if x == nil {
			continue
		}
		if err := errors.Join(x.toS5(), x.toM4()); err != nil {
			t.Fatal(err)
		}
		made, _, err := x.node[0].seals.readEvidence(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		many := made
		many.Witnesses = slices.Clone(made.Witnesses)
		for i := range many.Witnesses {
			w := &many.Witnesses[i]
			w.Disk.Statements = slices.Repeat(w.Disk.Statements, 5)
			rand.New(rand.NewPCG(seed, 1)).Shuffle(len(w.Disk.Statements), func(a, b int) {
				w.Disk.Statements[a], w.Disk.Statements[b] = w.Disk.Statements[b], w.Disk.Statements[a]
			})
			if once := eachOnce(w.Disk).Statements; len(once) != len(made.Witnesses[i].Disk.Statements) {
				t.Fatalf("%d statements of %d", len(once), len(made.Witnesses[i].Disk.Statements))
			}
		}
		var digests [2]record.Hash
		for i, e := range []origintxn.Takeover{made, many} {
			start, err := x.begins(roleB, e)
			if err == nil {
				digests[i], err = start.digest()
			}
			if err != nil {
				t.Fatal(err)
			}
		}
		if digests[0] != digests[1] {
			t.Fatalf("seed %d: another history", seed)
		}
		// And a journal that is behind what one of them says is still refused, with each once.
		less := made
		less.Witnesses = slices.Clone(made.Witnesses)
		for i := range less.Witnesses {
			d := less.Witnesses[i].Disk
			for _, e := range d.Ends {
				if e.Through > 0 {
					d.Statements = append(slices.Clone(d.Statements), selection.Statement{Stream: e.Stream, Through: e.Through + 1})
				}
			}
			less.Witnesses[i].Disk = eachOnce(d)
		}
		if _, err := x.begins(roleB, less); err == nil {
			t.Fatal("a statement beyond the end of a journal is nothing")
		}
		ran++
	}
	if ran < 2 {
		t.Fatal(ran)
	}
}

// A set of which only the first records came counts for what is left, and never for more or less than all together.
func TestReview7eAHalfWrittenSet(t *testing.T) {
	var k KeptPartners
	hash := record.Hash{1}
	p := &KeptPartner{}
	k.kept = map[record.Hash]*KeptPartner{hash: p}
	frames := [][]byte{make([]byte, 10), make([]byte, 4096), make([]byte, 70), make([]byte, record.MaxKeptFrame)}
	for i, f := range frames {
		f[0] = byte(i + 1)
	}
	if err := p.set.take(hash, frames); err != nil {
		t.Fatal(err)
	}
	all, has, err := k.keeps(t.Context(), hash)
	if err != nil || !has || all.work != p.set.work() {
		t.Fatal(all, has, err)
	}
	for stop := range len(frames) + 1 {
		var came keptBytes
		n := 0
		_ = p.set.write(func(r record.PartnerKept) error {
			if n++; n > 1 {
				return errors.New("cut")
			}
			raw, err := record.EncodeNormal(record.NormalRecord{Stream: record.OriginStream{Cluster: id(1), Volume: id(2), Generation: id(3), Configuration: id(4), Epoch: 1, Origin: id(5), Journal: id(6)}, Sequence: 9, Operation: id(7),
				Creator: record.Launch{Node: id(5), Incarnation: id(8)}, Payload: r})
			if err != nil && len(r.Frame) > 0 {
				raw, err = make([]byte, len(r.Frame)+500), nil // these are no frames
			}
			came.work, came.disk = record.WorkOf(raw), record.DiskOf(raw)
			return err
		})
		left, has, err := k.keeps(t.Context(), hash)
		if err != nil || !has || left.work+came.work > all.work || left.disk+came.disk > all.disk || left.work+keptFixed > all.work {
			t.Fatalf("record %d: %+v left, %+v came, %+v before: %v", stop+1, left, came, all, err)
		}
		all = left
	}
	if all != (keptBytes{}) {
		t.Fatalf("%+v behind the closing one", all)
	}
	p.set.mu.Lock()
	defer p.set.mu.Unlock()
	if _, has, err := k.keeps(t.Context(), hash); err != nil || !has { // held by a seal: no wait
		t.Fatal(has, err)
	}
}

// B at a step that hangs costs a look its time and no more: no seal behind it waits for the look, and the look says that it does not know.
func TestReview7eALookBesideABusyB(t *testing.T) {
	m := newMix(t, 10450, vfs.Lose)
	if !m.begin() {
		t.Fatal("dark")
	}
	m.works(rand.New(rand.NewPCG(2, 31)), 4)
	m.over(t)
	k, hash := &m.nodes[roleB].r.roles.partners, m.promise.PredecessorAuthority
	p := k.of(hash)
	p.lock.Lock()
	ctx, end := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer end()
	_, has, err := k.keeps(ctx, hash)
	if !errors.Is(err, errPlanTime) || has {
		t.Fatal(has, err)
	}
	short, stop := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer stop()
	if _, _, err := k.forReport(short, hash); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
	p.lock.Unlock()
	if _, ok, err := k.forReport(t.Context(), hash); !ok || err != nil {
		t.Fatal(ok, err)
	}
}

// Looks beside a B that works, that seals and that writes its set. For -race.
func TestReview7eLooksBesideB(t *testing.T) {
	m := newMix(t, 10470, vfs.Lose)
	k, hash := &m.nodes[roleB].r.roles.partners, ptHash(t, m.authority)
	stop, done := make(chan struct{}), make(chan error, 1)
	go func() {
		for {
			select {
			case <-stop:
				done <- nil
				return
			default:
			}
			if _, _, err := k.keeps(t.Context(), hash); err != nil {
				done <- err
				return
			}
		}
	}()
	if !m.begin() {
		t.Fatal("dark")
	}
	m.works(rand.New(rand.NewPCG(4, 31)), 6)
	m.over(t)
	r := m.report()
	if _, err := r.seal(t.Context()); err != nil {
		t.Fatal(err)
	}
	close(stop)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

// What a node says goes over the wire with the journal that is in none, at the most that a stopped node may have too.
func TestReview7eTheFactsOnTheWire(t *testing.T) {
	x, made, _, _ := base7e(t)
	a, hash := made.Successor, ptHash(t, made.Successor)
	d := planDisk{authority: a, hash: hash, streams: []planStream{{stream: originStream(a, a.Sequencer.Node, id(41)), first: 1, through: 1, work: 2000, disk: 5000}}}
	d.runs = planRuns{on: true, began: 77, kept: keptBytes{work: 1000, disk: 9000}}
	f := takeover.Facts{By: x.nodes[roleB].launch, Authority: a, Registry: 1, Asks: record.AsksLast, Work: d.works(), Space: d.told()}
	if len(f.Work) != 2 || len(f.Space.Journals) != 2 || f.Work[1].Bytes != 2077 || f.Space.Journals[1].Bytes != 9000 || !f.Work[1].Stream.Journal.Valid() {
		t.Fatalf("%+v %+v", f.Work, f.Space)
	}
	for range record.MaxFactsJournals - 2 { // the most that has a place: no block, and all of it goes over
		d.streams = append(d.streams, planStream{stream: originStream(a, a.Sequencer.Node, authorityID(ptHash(t, a), fmt.Sprint(len(d.streams)))), first: 1, through: 1, work: 2000, disk: 5000})
	}
	d.stopped = true
	if f.Work, f.Space = d.works(), d.told(); len(f.Work) != record.MaxFactsJournals || f.Space == nil || d.reports() != nil {
		t.Fatal(len(f.Work), f.Space == nil, d.reports())
	}
	raw, err := record.EncodeControl(record.NormalControl{Header: record.ControlHeader{Authority: hash, Closure: a.Closure, Sender: f.By, Receiver: x.nodes[roleC].launch, Session: id(90)}, Payload: f.Message(id(91))})
	if err != nil {
		t.Fatal(err)
	}
	back, err := record.DecodeControl(raw)
	if err != nil {
		t.Fatal(err)
	}
	if got := back.Payload.(record.TakeoverFacts); !slices.Equal(got.Work, f.Work) || !slices.Equal(got.Space.Journals, f.Space.Journals) || len(got.Blocks) > 0 {
		t.Fatal("something else came")
	}
}

// The next evidence has the one before and what came since. The plan of the second takeover counts both, and B's memory again.
func TestReview7eTheSecondTakeoverIsCounted(t *testing.T) {
	ran := 0
	for seed := range uint64(5) {
		rng := rand.New(rand.NewPCG(seed, 77))
		x := takenMix(t, 10100+seed, []vfs.LossMode{vfs.Lose, vfs.Keep}[seed%2], 40+rng.IntN(120), rng)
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
		m := x.pairMix
		hash := ptHash(t, m.authority)
		m.boot(roleC)
		back := m.nodes[roleC].r
		back.copies.Store(&hash)
		if err := back.Install(m.authority); err != nil {
			t.Fatal(err)
		}
		size, err := keepstore.EncodeTakeover(first)
		if err != nil {
			t.Fatal(err)
		}
		for _, role := range []int{roleB, roleC} {
			m.nodes[role].r.roles.cfg.runs.takeovers = sized7e{oneTakeover{first}, int64(len(size))}
		}
		m.power[roleA].at = m.power[roleA].syncs + rng.IntN(150)
		if m.work(1 + rng.IntN(3)) {
			for i := range 3 {
				if !m.dark() {
					m.asks(fmt.Sprintf("second%d", i))
				}
			}
		}
		m.power[roleA].cut()
		m.net.settle()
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
		p := m.promise
		p.Exclusions = []record.NormalRef{refOf7c(t, frames[last[0]])}
		again := m.stepsOf(p, [2]int{len(frames), len(frames)}, stream, frames)
		atB, atC := m.looksAt(roleB, m.old), m.looksAt(roleC, m.old)
		for i, d := range []planDisk{atB, atC} {
			var l planLines
			planFacts{authority: m.old, runs: true, disk: d}.transactionBlock(&l)
			if len(l) > 0 || d.runs.began != int64(len(size)) {
				t.Fatalf("seed %d, node %d: %+v, %+v", seed, i, l, d.runs)
			}
		}
		if err := again.toS5(); !errors.Is(err, resolved.ErrSuccessor) {
			t.Fatal(err)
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
		if err := again.toM4(); err != nil {
			t.Fatal(err)
		}
		second, _, err := again.node[1].seals.readEvidence(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		raw, err := keepstore.EncodeTakeover(second)
		if err != nil {
			t.Fatal(err)
		}
		if most := workOf(atB, atC); uint64(len(raw)) > most {
			t.Errorf("seed %d: the plan counted %d, and the second evidence has %d (the first %d)", seed, most, len(raw), len(size))
		} else {
			t.Logf("seed %d: %d of %d, the first %d", seed, len(raw), most, len(size))
		}
		ran++
	}
	if ran < 2 {
		t.Fatal(ran)
	}
}

type sized7e struct {
	oneTakeover
	size int64
}

func (s sized7e) Verify(context.Context, record.Hash, *keepstore.Check) (int64, bool, error) {
	return s.size, true, nil
}
