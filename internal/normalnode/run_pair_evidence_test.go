package normalnode

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/recovery/selection"
	"git.buetow.org/homelabfs/internal/recovery/survey"
	"git.buetow.org/homelabfs/internal/recovery/takeover"
	"git.buetow.org/homelabfs/internal/replication/origin"
	"git.buetow.org/homelabfs/internal/vfs"
)

// A successor from the two disks of the pair and B's set, without the disk of A (r15 slice 7b).

// both is the survey of B and C, as B has it behind S2 and S4: from real reports, and with every frame that either disk has.
func (k *keeping) both() (survey.Both, error) {
	k.t.Helper()
	ctx := k.t.Context()
	var sets [2]survey.Set
	var disks [2]survey.Disk
	for i, role := range []int{roleB, roleC} {
		r := k.reportOf(role)
		if _, err := k.journalsOf(role).Journal(ctx, r.own()); err != nil {
			return survey.Both{}, fmt.Errorf("the journal of %d: %w", role, err)
		}
		out, err := r.seal(ctx)
		if err != nil {
			return survey.Both{}, fmt.Errorf("the report of %d: %w", role, err)
		}
		d, err := r.read(ctx)
		if err != nil {
			return survey.Both{}, fmt.Errorf("what is on the disk of %d: %w", role, err)
		}
		if d.disk.Mark != "" || d.disk.Unread != "" {
			return survey.Both{}, fmt.Errorf("the disk of %d is in doubt: %s%s", role, d.disk.Mark, d.disk.Unread)
		}
		sets[i], disks[i] = out.Set, d.disk
	}
	said, ends := survey.SaidOf(record.ReportSaid{Copies: survey.EndsOfCopies(sets[0], copyEnds(k.t, disks[1].Journals))}), disks[1]
	said.Statements, said.Selected = append(slices.Clone(ends.Statements), said.Statements...), ends.Selected
	b := disks[0]
	b.Journals = longest(k.t, disks[0].Journals, disks[1].Journals)
	word := func(_ context.Context, s takeover.Survey) (survey.KeptWord, error) {
		return survey.KeptWordOf(s.Authority, b.Journals)
	}
	s := takeover.Survey{Authority: k.old, Promise: k.promise, Sets: sets[:], Excluded: []record.Launch{k.old.Sequencer}, Missing: []record.Launch{k.old.Sequencer}}
	for _, role := range []int{roleB, roleC} {
		s.Excluded = append(s.Excluded, k.launches[role][:len(k.launches[role])-1]...)
	}
	proven, err := takeover.WithoutSequencer(false, word)(ctx, s)
	if err != nil {
		return survey.Both{}, err
	}
	out := survey.Both{Basis: survey.BasisOf(proven)}
	if out.Disks, out.Reports, err = survey.Pair(k.old, b, sets[0], sets[1], said); err != nil {
		return out, err
	}
	return out, out.Check(k.old, k.promise)
}

func copyEnds(t *testing.T, journals []survey.Journal) (out []record.NormalRef) {
	t.Helper()
	for _, j := range journals {
		last, err := j.Last()
		if err != nil {
			t.Fatal(err)
		}
		if last != nil {
			out = append(out, *last)
		}
	}
	return out
}

// longest has of each journal the longer one, which is what S2 leaves at both nodes.
func longest(t *testing.T, x, y []survey.Journal) (out []survey.Journal) {
	t.Helper()
	out = slices.Clone(x)
	for _, j := range y {
		i := slices.IndexFunc(out, func(o survey.Journal) bool { return o.Stream == j.Stream })
		switch {
		case i < 0:
			out = append(out, j)
		case len(out[i].Frames) < len(j.Frames):
			out[i] = j
		}
	}
	return out
}

// oneTakeover hands in one evidence, as the store does behind M2.
type oneTakeover struct{ t origintxn.Takeover }

func (o oneTakeover) Load(context.Context, record.Hash) (origintxn.Takeover, bool, error) {
	return o.t, true, nil
}
func (o oneTakeover) Keep(context.Context, origintxn.Takeover) error { return nil }

// next is the successor: B leads, and C is its partner.
func (k *keeping) next() record.NormalAuthority {
	next := k.old
	next.RegistryRevision++
	next.ManifestVersion++
	next.Volumes = slices.Clone(k.old.Volumes)
	next.Volumes[0].Epoch++
	next.Sequencer, next.OwnerPartner = k.nodes[roleB].launch, k.nodes[roleC].launch
	return next
}

// begins is what role begins next from, by the evidence t alone.
func (k *keeping) begins(role int, t origintxn.Takeover) (*runStart, error) {
	k.t.Helper()
	s := k.nodes[role].r.roles
	keep := func(context.Context, []origintxn.Equivalent) error { return nil } // t has all of it, and is what is kept
	return s.recoverRuns(k.t.Context(), s.cfg.Journals.(*SharedJournals).limits, t.Successor, runEvidence{Predecessors: t.Predecessors, Takeovers: oneTakeover{t}, Starts: s.cfg.runs.ownStarts(), Keep: keep})
}

func (k *keeping) evidenceOf(b survey.Both) (origintxn.Takeover, error) {
	k.t.Helper()
	if k.before != nil {
		return pairEvidence(k.old, k.next(), b, k.before, record.Hash{})
	}
	_, _, baseline, err := k.nodes[roleB].r.roles.captured(k.t.Context(), k.old)
	if err != nil {
		k.t.Fatal(err)
	}
	return pairEvidence(k.old, k.next(), b, nil, baseline)
}

// pairMix is a random mix of transactions, writes of A's own and writes of C, up to a cut of A's power.
type pairMix struct {
	*keeping
	own, ofC map[record.UUID]bool // whether its client was told of an effect
}

func (m *pairMix) works(rng *rand.Rand, n int) {
	var own []ownAsk
	renames, round := 0, len(m.lineage)
	for _, q := range m.asked { // of the authorities before
		renames = max(renames, q.step+1)
	}
	for i := range n {
		if m.dark() {
			break
		}
		kind := rng.IntN(3)
		if renames == len(script) {
			kind = 1 + rng.IntN(2)
		}
		switch kind {
		case 0:
			renames++
			m.work(renames)
		case 1:
			own = append(own, m.asks(fmt.Sprintf("own%d-%d", round, i)))
		default:
			m.ofC[m.asksOfC(fmt.Sprintf("ofc%d-%d", round, i))] = false
		}
	}
	m.power[roleA].cut()
	m.net.settle() // what A sent before still comes
	for _, w := range own {
		s := w.status()
		m.own[w.operation] = s.State == origin.Replied && !s.NoEffect && s.Denied == nil
	}
	for op, told := range m.ofC {
		_, now := m.toldC(op)
		m.ofC[op] = told || now
	}
}

// answered finds each write that a client was told of in the history, and nothing that nobody asked for.
func (m *pairMix) answered(h *runStart) error {
	for _, x := range []struct {
		asked map[record.UUID]bool
		read  []origintxn.OwnWrite
	}{{m.own, h.history.OwnWrites()}, {m.ofC, h.history.OthersWrites()}} {
		for op, told := range x.asked {
			n := 0
			for _, w := range x.read {
				if w.Operation == op && w.Commit {
					n++
				}
			}
			if told && n != 1 {
				return fmt.Errorf("an answered write is there %d times", n)
			}
		}
	}
	names, last := namesOf(h), "one"
	for number := uint64(1); m.told[number].State != 0; number++ {
		if m.told[number].State == fsapi.Committed {
			last = script[m.asked[number-1].step][1]
		}
	}
	n := len(m.asked)
	open := n > 0 && m.told[uint64(n)].State != fsapi.Committed && slices.Contains(names, script[m.asked[n-1].step][1]) // decided, and nobody was told
	if !slices.Contains(names, last) && !open {
		return fmt.Errorf("the file is not at %q, where the client was told that it is: %v", last, names)
	}
	return nil
}

// Whatever sync of A the power goes at, and whatever A's disk keeps: B and C, which never see that disk, begin with every write
// that a client was told of. Both begin with the same. It is the history that all three disks give, but for a last slot that only
// A's disk has decided, and that nobody was told of.
func TestThePairBeginsWithoutTheDiskOfA(t *testing.T) {
	step := 11 // HOMELABFS_ALL_CUTS=1 takes every sync
	if os.Getenv("HOMELABFS_ALL_CUTS") != "" {
		step = 1
	}
	for _, loss := range []vfs.LossMode{vfs.Lose, vfs.Keep, vfs.Tear} {
		for seed := range uint64(3) {
			t.Run(fmt.Sprintf("loss %v, seed %d", loss, seed), func(t *testing.T) {
				t.Parallel()
				cuts, same, less, early, torn := 0, 0, 0, 0, 0
				for at := 1 + int(seed)*3; ; at += step {
					m := &pairMix{keeping: &keeping{powerWorld: newPowerWorld(t, 9400+seed, loss)}, own: map[record.UUID]bool{}, ofC: map[record.UUID]bool{}}
					look5cOn(m.powerWorld)
					m.power[roleA].at = at
					ended := false
					if m.begin() {
						m.works(rand.New(rand.NewPCG(seed, 7)), 8)
						ended = m.power[roleA].syncs < at
					}
					m.over(t)
					b, err := m.both()
					if err != nil {
						t.Fatalf("sync %d: %v", at, err)
					}
					e, err := m.evidenceOf(b)
					if errors.Is(err, errNoKept) && b.Basis.Own == selection.OwnUnaccepted { // B never had its roles, so nobody began
						early++
						continue
					}
					if err != nil {
						t.Fatalf("sync %d: %v", at, err)
					}
					start, err := m.begins(roleB, e)
					if err != nil {
						t.Fatalf("sync %d: %v", at, err)
					}
					if err := m.answered(start); err != nil {
						t.Fatalf("sync %d: %v", at, err)
					}
					other, err := m.begins(roleC, e)
					if err != nil || other.history.Baseline() != start.history.Baseline() || other.base != start.base {
						t.Fatalf("sync %d: C begins with something else: %v", at, err)
					}
					full, err := m.withA()
					if errors.Is(err, origintxn.ErrWaiting) && loss == vfs.Tear { // A's disk has half a frame, and that recovery waits
						torn++
						continue
					}
					if err != nil {
						t.Fatalf("sync %d: all three disks: %v", at, err)
					}
					if full.history.Baseline() == start.history.Baseline() {
						same++
					} else {
						less++
						if err := m.onlyLastOfA(e, full); err != nil {
							t.Errorf("sync %d: %v", at, err)
						}
					}
					if cuts++; ended {
						break
					}
				}
				t.Logf("%d cuts: %d with the history of the three disks, %d without its last slot, %d before B had its roles, %d with half a frame on A's disk", cuts, same, less, early, torn)
				if same == 0 || cuts < 5 {
					t.Error("it does not reach the rule")
				}
			})
		}
	}
}

// onlyLastOfA adds what only A's disk has to the evidence. It has to be one choice more, and with it the history is full's.
func (k *keeping) onlyLastOfA(e origintxn.Takeover, full *runStart) error {
	k.t.Helper()
	i := len(e.Equivalents) - 1
	has, frames, more := map[string]bool{}, slices.Clone(e.Equivalents[i].Frames), 0
	for _, raw := range frames {
		has[string(raw)] = true
	}
	for raw := range review7aFiles(k.powerWorld) {
		if has[raw] {
			continue
		}
		ref, err := record.NormalReference([]byte(raw))
		if err != nil {
			return err
		}
		if frames = append(frames, []byte(raw)); ref.Kind == record.NormalChoiceKind {
			more++
		}
	}
	e.Equivalents = slices.Clone(e.Equivalents)
	e.Equivalents[i].Frames = frames
	start, err := k.begins(roleB, e)
	if err != nil {
		return err
	}
	if more != 1 || start.history.Baseline() != full.history.Baseline() {
		return fmt.Errorf("the three disks have another history, and A's disk has %d choices that the pair does not have", more)
	}
	return nil
}

// withA is the recovery from all three disks, with what B still has in memory.
func (k *keeping) withA() (*runStart, error) {
	k.t.Helper()
	next := k.next()
	k.sealed = nil
	hash := k.promise.PredecessorAuthority
	frames, whole, err := survey.Kept(k.old, k.readOf(roleB))
	if err != nil || !whole {
		k.t.Fatal(whole, err)
	}
	k.sealed = append(k.sealed, origintxn.Equivalent{Authority: hash, Holder: k.b, Missing: k.old.Sequencer.Node, Frames: frames})
	k.ended = append(k.ended, k.old.Sequencer)
	e, err := k.evidence(k.t.Context(), next)
	if err != nil {
		k.t.Fatal(err)
	}
	k.power[roleA].Crash()
	s := k.nodes[roleB].r.roles
	return s.recoverRuns(k.t.Context(), s.cfg.Journals.(*SharedJournals).limits, next, e)
}

func (k *keeping) readOf(role int) []survey.Journal {
	k.t.Helper()
	d, err := k.reportOf(role).read(k.t.Context())
	if err != nil {
		k.t.Fatal(err)
	}
	return d.disk.Journals
}

// input is the evidence t as a recovery reads it that knows both kinds of ordinary writes.
func inputOf(t *testing.T, x origintxn.Takeover) origintxn.RecoverInput {
	t.Helper()
	in, err := x.Evidence(nil)
	if err != nil {
		t.Fatal(err)
	}
	in.OwnWrites, in.OthersWrites = true, true
	return in
}

func (k *keeping) pairInput() origintxn.RecoverInput {
	k.t.Helper()
	b, err := k.both()
	if err != nil {
		k.t.Fatal(err)
	}
	e, err := k.evidenceOf(b)
	if err != nil {
		k.t.Fatal(err)
	}
	return inputOf(k.t, e)
}

// What the rule for a lost disk of A stands on: without one of these nothing begins.
func TestWhatALostDiskOfANeeds(t *testing.T) {
	k := newKeeping(t, 9500, 1, true)
	base := k.pairInput()
	if r, err := origintxn.Recover(base); err != nil || len(r.Unledgered()) != 0 || len(r.OwnWrites()) != 1 || len(r.Visible()) != 1 {
		t.Fatal(err)
	}
	a, c, hash := k.old.Sequencer, k.nodes[roleC].launch.Node, k.promise.PredecessorAuthority
	var ofA []byte // a frame of A's own journal
	for _, raw := range base.Equivalents[0].Frames {
		if ref, err := record.NormalReference(raw); err == nil && ref.Kind != record.NormalGrantKind && ref.Kind < record.TxnSessionKind {
			ofA = raw
		}
	}
	disk := func(in *origintxn.RecoverInput, node record.UUID) *selection.Disk {
		i := slices.IndexFunc(in.Witnesses, func(w origintxn.Witness) bool { return w.Disk.Node == node })
		return &in.Witnesses[i].Disk
	}
	for name, x := range map[string]struct {
		change func(*origintxn.RecoverInput)
		want   error
	}{
		"A's journal is there": {func(in *origintxn.RecoverInput) {
			in.Journals = append(in.Journals, origintxn.Journal{Node: a.Node, Frames: [][]byte{ofA}})
		}, origintxn.ErrContradiction},
		"A's disk is there": {func(in *origintxn.RecoverInput) {
			in.Witnesses = append(in.Witnesses, origintxn.Witness{Authority: hash, Disk: selection.Disk{Node: a.Node}})
		}, origintxn.ErrContradiction},
		"nothing of what B kept": {func(in *origintxn.RecoverInput) { in.Equivalents = nil }, origintxn.ErrWaiting},
		"A may live":             {func(in *origintxn.RecoverInput) { in.Gone = nil }, origintxn.ErrWaiting},
		"no disk of C": {func(in *origintxn.RecoverInput) {
			in.Witnesses = slices.DeleteFunc(in.Witnesses, func(w origintxn.Witness) bool { return w.Disk.Node == c })
		}, origintxn.ErrWaiting},
		"C's disk has a mark":         {func(in *origintxn.RecoverInput) { disk(in, c).Mark = "mark" }, origintxn.ErrWaiting},
		"C's disk was not read whole": {func(in *origintxn.RecoverInput) { disk(in, c).Unread = "unread" }, origintxn.ErrWaiting},
		"another authority":           {func(in *origintxn.RecoverInput) { in.Lost = append(in.Lost, record.Hash{1}) }, origintxn.ErrContradiction},
	} {
		in := base
		in.Journals, in.Equivalents, in.Witnesses, in.Gone, in.Lost = slices.Clone(in.Journals), slices.Clone(in.Equivalents), slices.Clone(in.Witnesses), slices.Clone(in.Gone), slices.Clone(in.Lost)
		x.change(&in)
		if _, err := origintxn.Recover(in); !errors.Is(err, x.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
	back := base // A's node came back empty, and has a journal of a later authority alone
	back.Journals = append(slices.Clone(base.Journals), origintxn.Journal{Node: a.Node})
	if _, err := origintxn.Recover(back); err != nil {
		t.Errorf("A's node came back: %v", err)
	}
	wait := base
	wait.Lost = nil
	if r, err := origintxn.Recover(wait); err != nil || len(r.Unledgered()) != 1 {
		t.Errorf("without the proof nobody has the ledger: %v", err)
	}
}

// A choice that the set should have and lacks is no slot without effect: only the last one can be that.
func TestASetWithoutAChoiceInTheMiddle(t *testing.T) {
	k := newKeeping(t, 9501, 2, true)
	base := k.pairInput()
	whole, err := origintxn.Recover(base)
	if err != nil {
		t.Fatal(err)
	}
	choices, last := 0, uint64(0)
	for _, raw := range base.Equivalents[0].Frames {
		r, err := record.DecodeNormal(raw)
		if err != nil {
			t.Fatal(err)
		}
		if p, ok := r.Payload.(record.OriginChoice); ok && r.Creator == k.old.Sequencer {
			choices, last = choices+1, max(last, p.Slot.Serial)
		}
	}
	for _, drop := range base.Equivalents[0].Frames {
		r, err := record.DecodeNormal(drop)
		if err != nil {
			t.Fatal(err)
		}
		p, ok := r.Payload.(record.OriginChoice)
		if !ok {
			continue
		}
		in := base
		in.Equivalents = slices.Clone(base.Equivalents)
		in.Equivalents[0].Frames = slices.DeleteFunc(slices.Clone(base.Equivalents[0].Frames), func(raw []byte) bool {
			x, err := record.DecodeNormal(raw)
			if err != nil {
				t.Fatal(err)
			}
			result, of := x.Payload.(record.NormalResult) // it would show the hole by itself
			return string(raw) == string(drop) || of && result.Grant == p.Grant
		})
		got, err := origintxn.Recover(in)
		switch {
		case err == nil && got.Baseline() == whole.Baseline():
			t.Errorf("slot %d: nobody noticed that its choice is gone", p.Slot.Serial)
		case err == nil && p.Slot.Serial != last:
			t.Errorf("slot %d of %d: the recovery left it out", p.Slot.Serial, last)
		}
	}
	if choices < 10 {
		t.Fatalf("%d choices", choices)
	}
}

// withDiskOfA is e as it is when the node of A came back to serve and is not lost this time: what its disk has of the last
// authority is there. Of those before it is still lost.
func (k *keeping) withDiskOfA(e origintxn.Takeover) origintxn.Takeover {
	k.t.Helper()
	k.power[roleA].Crash()
	d := sealedDisk{Root: k.disks[roleA], Reporter: k.old.Sequencer, Lifetimes: slices.Clone(k.launches[roleA])}
	var ends []cutEnd
	limits := k.journals().limits
	journal, witnesses, _, err := d.readAll(k.t.Context(), limits, e.Successor, runEvidence{Predecessors: e.Predecessors}, nil, map[record.Hash]uint64{}, &ends)
	if err != nil {
		k.t.Fatal(err)
	}
	journal.Frames = slices.DeleteFunc(journal.Frames, func(raw []byte) bool {
		ref, err := record.NormalReference(raw)
		if err != nil {
			k.t.Fatal(err)
		}
		return !under(k.old, ref.Stream)
	})
	e.Journals, e.Witnesses = append(slices.Clone(e.Journals), journal), append(slices.Clone(e.Witnesses), witnesses[len(witnesses)-1])
	e.Lost = e.Lost[: len(e.Lost)-1 : len(e.Lost)-1]
	return e
}

// A second takeover begins from what the first one kept, though that has no disk of A, and A's node came back since. A is lost
// again, or its disk is there: the history is the same but for a last slot.
func TestTheNextTakeoverBeginsFromTheEvidenceOfTheFirst(t *testing.T) {
	for seed := range uint64(6) {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			t.Parallel()
			rng := rand.New(rand.NewPCG(seed, 19))
			m := &pairMix{keeping: &keeping{powerWorld: newPowerWorld(t, 9600+seed, vfs.LossMode(seed%2))}, own: map[record.UUID]bool{}, ofC: map[record.UUID]bool{}}
			look5cOn(m.powerWorld)
			m.hide = func(e *runEvidence) {
				if m.before != nil {
					e.Takeovers = oneTakeover{*m.before}
				}
			}
			for round := range 3 {
				if !m.begin() {
					t.Fatal("dark")
				}
				if round < 2 {
					m.power[roleA].at = m.power[roleA].syncs + 1 + rng.IntN(150)
				}
				m.works(rng, 6)
				b, err := m.over(t).both()
				if err != nil {
					t.Fatalf("round %d: %v", round, err)
				}
				e, err := m.evidenceOf(b)
				if err != nil {
					t.Fatalf("round %d: %v", round, err)
				}
				start, err := m.begins(roleB, e)
				if err != nil {
					t.Fatalf("round %d: %v", round, err)
				}
				if err := m.answered(start); err != nil {
					t.Fatalf("round %d: %v", round, err)
				}
				if n := len(e.Lost); n != round+1 || len(e.Predecessors) != n || len(e.Witnesses) != 2*n || len(e.Equivalents) != n || len(e.Journals) != 2 {
					t.Fatalf("round %d: %d lost disks of %d authorities", round, n, len(e.Predecessors))
				}
				full, err := m.begins(roleB, m.withDiskOfA(e))
				if err != nil {
					t.Fatalf("round %d: with A's disk: %v", round, err)
				}
				if full.history.Baseline() != start.history.Baseline() {
					if err := m.onlyLastOfA(e, full); err != nil {
						t.Fatalf("round %d: %v", round, err)
					}
				}
				m.cut(false) // A's node is there again
				look5cOn(m.powerWorld)
				e.Successor = m.authority
				m.before = &e
			}
		})
	}
}

// C loses its power too, in the middle of a write to its own journal. The report names that end, and the recovery takes it from
// there. The recovery that looks for such an end by itself waits (finding 12 of the review of T15).
func TestTheEndThatTheReportOfCNames(t *testing.T) {
	named, waits := 0, 0
	for at := 1; at < 40; at += 3 {
		m := &pairMix{keeping: &keeping{powerWorld: newPowerWorld(t, 9700, vfs.Tear)}, own: map[record.UUID]bool{}, ofC: map[record.UUID]bool{}}
		look5cOn(m.powerWorld)
		if !m.begin() {
			t.Fatal("dark")
		}
		m.power[roleC].at = m.power[roleC].syncs + at
		m.works(rand.New(rand.NewPCG(3, 3)), 10)
		m.power[roleC].cut()
		m.configs[roleC].Journal = id(210) // each launch has its own
		m.boot(roleC)
		m.journalsOf(roleC).cuts.Store(true)
		b, err := m.over(t).both()
		if err != nil {
			t.Fatalf("sync %d: %v", at, err)
		}
		e, err := m.evidenceOf(b)
		if err != nil {
			t.Fatal(err)
		}
		start, err := m.begins(roleB, e)
		if err != nil {
			t.Fatalf("sync %d: %v", at, err)
		}
		if err := m.answered(start); err != nil {
			t.Fatalf("sync %d: %v", at, err)
		}
		cuts := 0
		for _, d := range b.Disks {
			cuts += len(d.Cuts)
		}
		if cuts == 0 {
			continue
		}
		named++
		if _, err := m.withA(); errors.Is(err, origintxn.ErrWaiting) {
			waits++
		}
	}
	t.Logf("%d reports with a cut end, the other recovery waits for %d of them", named, waits)
	if named == 0 {
		t.Fatal("no report names an end")
	}
}

// A node makes no evidence from a survey that lacks the set, or behind a takeover of another line.
func TestWhatIsNoEvidenceOfThePair(t *testing.T) {
	k := newKeeping(t, 9502, 1, true)
	b, err := k.both()
	if err != nil {
		t.Fatal(err)
	}
	e, err := k.evidenceOf(b)
	if err != nil {
		t.Fatal(err)
	}
	later := k.next()
	later.RegistryRevision, later.ManifestVersion = later.RegistryRevision+1, later.ManifestVersion+1
	for name, x := range map[string]struct {
		change func(*survey.Both)
		old    record.NormalAuthority
		before *origintxn.Takeover
		base   record.Hash
		want   error
	}{
		"no set": {func(b *survey.Both) {
			b.Disks = slices.Clone(b.Disks)
			b.Disks[0].Journals = slices.DeleteFunc(slices.Clone(b.Disks[0].Journals), func(j survey.Journal) bool { return j.Stream == k.ownOf() })
		}, k.old, nil, e.Baseline, errNoKept},
		"a set, and the survey stands on something else": {func(b *survey.Both) { b.Basis.Own = selection.OwnNone }, k.old, nil, e.Baseline, errNoKept},
		"one disk": {func(b *survey.Both) { b.Disks = b.Disks[:1] }, k.old, nil, e.Baseline, fsapi.Invalid},
		"the takeover before is of another authority": {func(*survey.Both) {}, k.old, &e, record.Hash{}, fsapi.Stale},
		"two beginnings": {func(*survey.Both) {}, e.Successor, &e, e.Baseline, fsapi.Stale},
		"no beginning":   {func(*survey.Both) {}, k.old, nil, record.Hash{}, origintxn.ErrContradiction},
	} {
		y := b
		x.change(&y)
		if _, err := pairEvidence(x.old, later, y, x.before, x.base); !errors.Is(err, x.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// Each node holds the word of the survey against the journals that both have.
func TestANodeReadsTheSetItself(t *testing.T) {
	k := newKeeping(t, 9503, 1, true)
	b, err := k.both()
	if err != nil {
		t.Fatal(err)
	}
	if b.Basis.Own != selection.OwnKept {
		t.Fatalf("%+v", b.Basis)
	}
	other := b
	other.Basis.Own = selection.OwnNone
	if err := other.Check(k.old, k.promise); err == nil {
		t.Error("a set with frames passes for a word that A had no work")
	}
	other = b
	other.Disks = slices.Clone(b.Disks)
	for i := range other.Disks {
		other.Disks[i].Journals = slices.Clone(b.Disks[i].Journals)
		at := slices.IndexFunc(other.Disks[i].Journals, func(j survey.Journal) bool { return j.Stream == k.ownOf() })
		frames, _, err := survey.Kept(k.old, b.Disks[i].Journals)
		if err != nil {
			t.Fatal(err)
		}
		j := &other.Disks[i].Journals[at]
		j.Frames = slices.Delete(slices.Clone(j.Frames), len(frames), len(frames)+1) // the word that closes the set
	}
	if err := other.Check(k.old, k.promise); err == nil {
		t.Error("a set that is not whole passes")
	}
}

// B let an own write of A go once its disk had the copy, so the set has its choice alone. Its bytes and its result come from the copy
// that both nodes have behind S2. Without that copy the recovery waits, and no node leaves the write out.
func TestThePairHasAWriteThatBReleased(t *testing.T) {
	w := newReleasedWorld(t, 9504)
	look5cOn(w.powerWorld)
	first := w.asks("own")
	if s := first.status(); !effect(s) {
		t.Fatalf("the write: %+v", s)
	}
	if held, receipts := w.release(); held != 0 || receipts != 1 {
		t.Fatalf("B holds %d slots and %d receipts behind the release", held, receipts)
	}
	later := w.asks("later")
	if s := later.status(); !effect(s) {
		t.Fatalf("the write behind it: %+v", s)
	}
	w.power[roleA].cut()
	w.net.settle()
	k := (&keeping{powerWorld: w.powerWorld}).over(t)
	b, err := k.both()
	if err != nil {
		t.Fatal(err)
	}
	for _, role := range []int{roleB, roleC} {
		e, err := k.evidenceOf(b)
		if err != nil {
			t.Fatal(err)
		}
		start, err := k.begins(role, e)
		if err != nil {
			t.Fatal(err)
		}
		own := start.history.OwnWrites()
		if len(own) != 2 || own[0].Operation != first.operation || own[1].Operation != later.operation || !own[0].Commit || !own[1].Commit || own[0].Result == nil {
			t.Fatalf("node %d reads %+v", role, own)
		}
	}
	x := b
	x.Disks = slices.Clone(b.Disks)
	x.Disks[0].Journals = slices.DeleteFunc(slices.Clone(b.Disks[0].Journals), func(j survey.Journal) bool { return j.Stream.Origin == k.old.Sequencer.Node })
	if len(x.Disks[0].Journals) == len(b.Disks[0].Journals) {
		t.Fatal("no copy of A's journal")
	}
	e, err := k.evidenceOf(x)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := k.begins(roleB, e); !errors.Is(err, origintxn.ErrWaiting) {
		t.Fatalf("without the copy: %v", err)
	}
}
