package normalnode

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/recovery/resolved"
	"git.buetow.org/homelabfs/internal/recovery/survey"
	"git.buetow.org/homelabfs/internal/storage"
	"git.buetow.org/homelabfs/internal/vfs"
)

// L1 to M4 under an authority with transactions (r15 slice 7c).

// choosingRuns is a mix that ended, with what both nodes are asked for.
type choosingRuns struct {
	*pairMix
	atS5 [2]bothDisks // as B and as C has it
	node [2]*nodeReport
	q    record.ReportChoice

	way    *pairOf // the steps as the controller asks for them (takeover_choice_steps_test.go)
	stands [2]*reported
}

func newMix(t *testing.T, seed uint64, loss vfs.LossMode) *pairMix {
	t.Helper()
	m := &pairMix{keeping: &keeping{powerWorld: newPowerWorld(t, seed, loss)}, own: map[record.UUID]bool{}, ofC: map[record.UUID]bool{}}
	look5cOn(m.powerWorld)
	m.authority.ManifestSHA256 = record.RunsManifest()
	return m
}

// chooses is behind S5. Both nodes have a copy of A's journal up to a place of its own, one at least up to the certificate that D1 found. ok
// is false if A selected nothing: then there is no takeover.
func (m *pairMix) chooses(rng *rand.Rand) (x *choosingRuns, ok bool) {
	m.t.Helper()
	m.over(m.t)
	stream, frames := m.ofA7b()
	last := -1
	for i, raw := range frames {
		ref, err := record.NormalReference(raw)
		if err != nil {
			m.t.Fatal(err)
		}
		if ref.Kind == record.NormalSelectionKind && (last < 0 || rng.IntN(2) == 0) {
			last, m.promise.Exclusions[0] = i, ref
		}
	}
	if last < 0 {
		return nil, false
	}
	long, short := last+1+rng.IntN(len(frames)-last), rng.IntN(len(frames)+1)
	if rng.IntN(2) == 0 {
		long, short = short, long
	}
	m.puts7b(roleB, stream, frames[:long])
	m.puts7b(roleC, stream, frames[:short])
	at, err := m.surveyedAt7b()
	if err != nil {
		m.t.Fatal(err)
	}
	x = &choosingRuns{pairMix: m, atS5: at}
	for i, role := range []int{roleB, roleC} {
		x.node[i] = m.choosingNode(role)
	}
	x.q.Successor, err = resolved.Successor(m.old, m.promise, id(222), [2]record.Launch{m.nodes[roleB].launch, m.nodes[roleC].launch}, []record.Hash{{7}})
	if err != nil {
		m.t.Fatal(err)
	}
	return x, true
}

// choosingNode is reportOf with what a node chooses by.
func (m *pairMix) choosingNode(role int) *nodeReport {
	m.t.Helper()
	r, roles := m.reportOf(role), m.nodes[role].r.roles
	r.roles, r.settings = roles, settingsOf(roles.cfg)
	r.settings.empty = func(ctx context.Context, a record.NormalAuthority) (storage.Snapshot, error) { // of this world, whose nodes all know it
		out, _, _, err := roles.captured(ctx, a)
		return out, err
	}
	return r
}

func (x *choosingRuns) makes(i int) (madeChoice, error) {
	m, err := x.node[i].makesOf(x.t.Context(), x.atS5[i], x.q)
	m.both = x.atS5[i]
	return m, err
}

// keeps is what M2, M3 and M4 do with the evidence at a node, and gives what a successor begins with from what is on its disk then.
func (x *choosingRuns) keeps(i int, m madeChoice) (*runStart, error) {
	ctx, r := x.t.Context(), x.node[i]
	if err := r.holdsEvidence(ctx, m); err == nil {
		return nil, errors.New("the evidence is there before it was written")
	}
	if err := errors.Join(r.keepsEvidence(ctx, m), r.keepsEvidence(ctx, m), r.holdsEvidence(ctx, m)); err != nil {
		return nil, err
	}
	e, err := r.seals.evidenceOf(ctx, m.says.Ledger)
	if err != nil {
		return nil, err
	}
	start, err := x.begins([]int{roleB, roleC}[i], e)
	if err != nil {
		return nil, err
	}
	if digest, err := start.digest(); err != nil || digest != m.says.History {
		return nil, fmt.Errorf("what is kept begins with something else: %w", err)
	}
	return start, nil
}

// Wherever A's power goes, both nodes say the same of the cut, the recovery, the history and the evidence, each time they are asked, and the
// evidence has every write that a client was told of.
func TestBothNodesChooseTheSameWithTransactions(t *testing.T) {
	for seed := range uint64(6) {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			t.Parallel()
			ran, slots := 0, uint64(0)
			for at := 9 + int(seed)*2; at < 100; at += 23 {
				m := newMix(t, 9700+seed, []vfs.LossMode{vfs.Lose, vfs.Keep}[seed%2])
				m.power[roleA].at = at
				if m.begin() {
					m.works(rand.New(rand.NewPCG(seed, 11)), 8)
				}
				x, ok := m.chooses(rand.New(rand.NewPCG(seed, uint64(at))))
				if !ok {
					continue
				}
				atB, err := x.makes(0)
				if err != nil {
					t.Fatalf("sync %d: B: %v", at, err)
				}
				for i := range 4 {
					again, err := x.makes(i % 2)
					if err != nil || again.says != atB.says {
						t.Fatalf("sync %d: ask %d: %+v and not %+v: %v", at, i, again.says, atB.says, err)
					}
				}
				for i := range x.node {
					start, err := x.keeps(i, atB)
					if err != nil {
						t.Fatalf("sync %d: %v", at, err)
					}
					if err := m.answered(start); err != nil {
						t.Fatalf("sync %d: %v", at, err)
					}
				}
				ran, slots = ran+1, slots+atB.says.Through
			}
			t.Logf("%d cuts, %d slots", ran, slots)
			if ran < 2 || slots == 0 {
				t.Error("it does not reach the rule")
			}
		})
	}
}

// An end has its name, and nothing is written.
func TestWhatEndsAChoiceWithTransactions(t *testing.T) {
	m := newMix(t, 9790, vfs.Lose)
	if !m.begin() {
		t.Fatal("dark")
	}
	rng := rand.New(rand.NewPCG(1, 11))
	m.works(rng, 6)
	x, ok := m.chooses(rng)
	if !ok {
		t.Fatal("A selected nothing")
	}
	wants := func(what, name string, damaged bool) {
		t.Helper()
		_, err := x.makes(0)
		end := x.node[0].endOf(err)
		if end == nil || end.name != name && !strings.HasPrefix(end.name, name+":") || end.damaged != damaged {
			t.Errorf("%s: %v, %+v", what, err, end)
		}
	}
	here := x.node[0]
	roles := here.roles
	here.roles = nil
	wants("a node that is not set for transactions", "transactions", false)
	here.roles = roles

	empty := here.settings.empty
	here.settings.empty = nil
	wants("a node that does not know the first volume", "no-base", false)
	here.settings.empty = empty

	next := x.q.Successor
	x.q.Successor.ManifestSHA256 = record.SettingsManifest(false)
	wants("a successor without them", "successor-authority", false)
	x.q.Successor = next

	whole := x.atS5[0].Disks[0].Journals
	at := slices.IndexFunc(whole, func(j survey.Journal) bool { return j.Stream.Origin == m.nodes[roleC].launch.Node && len(j.Frames) > 2 })
	if at < 0 {
		t.Fatal("C has no journal")
	}
	cut := slices.Clone(whole)
	cut[at].Frames = cut[at].Frames[1:]
	x.atS5[0].Disks = slices.Clone(x.atS5[0].Disks)
	x.atS5[0].Disks[0].Journals = cut
	wants("a trimmed journal", "transactions-not-built", false)
	x.atS5[0].Disks[0].Journals = whole

	basis := x.atS5[0].Basis
	x.atS5[0].Basis.Own = 0
	wants("no word about A's own writes", "own-writes", false)
	x.atS5[0].Basis = basis

	old := here.authority
	here.authority.ManifestVersion++ // it stands behind a takeover
	wants2 := func(what string, err error, name string) {
		t.Helper()
		if end := here.endOf(err); end == nil || !strings.HasPrefix(end.name, name+":") {
			t.Errorf("%s: %v", what, err)
		}
	}
	_, err := here.evidenceFor(t.Context(), x.atS5[0], x.q.Successor)
	wants2("an authority of which this node has nothing", err, "no-base")
	here.roles.cfg.runs.takeovers = brokenTakeovers{}
	if _, err := here.evidenceFor(t.Context(), x.atS5[0], x.q.Successor); err == nil || here.endOf(here.endOfRuns(t.Context(), err)) != nil {
		t.Errorf("a store that cannot be read is an end: %v", err)
	}
	here.roles.cfg.runs.takeovers = nil
	here.authority = old

	atB, err := x.makes(0)
	if err != nil {
		t.Fatal(err)
	}
	wants2("without the file", here.holdsEvidence(t.Context(), atB), "no-evidence")
	if err := here.keepsEvidence(t.Context(), atB); err != nil {
		t.Fatal(err)
	}
	other := atB
	other.says.Ledger[0]++
	wants2("with another file", here.holdsEvidence(t.Context(), other), "no-evidence")
}

// The second takeover begins from what the first left in this node's store, and from nothing if that is of another authority.
func TestAChoiceBehindATakeoverWithTransactions(t *testing.T) {
	m := newMix(t, 9791, vfs.Lose)
	m.hide = func(e *runEvidence) {
		if m.before != nil {
			e.Takeovers = oneTakeover{*m.before}
		}
	}
	rng := rand.New(rand.NewPCG(2, 11))
	for round := range 3 {
		if !m.begin() {
			t.Fatal("dark")
		}
		m.works(rng, 6)
		x, ok := m.chooses(rng)
		if !ok {
			t.Fatal("A selected nothing")
		}
		for _, r := range x.node {
			if m.before != nil {
				r.roles.cfg.runs.takeovers = oneTakeover{*m.before}
			}
		}
		first, err := x.makes(0)
		if err != nil {
			t.Fatalf("round %d: %v", round, err)
		}
		second, err := x.makes(1)
		if err != nil || first.says != second.says {
			t.Fatalf("round %d: %+v and %+v: %v", round, first.says, second.says, err)
		}
		start, err := x.keeps(0, first)
		if err != nil {
			t.Fatalf("round %d: %v", round, err)
		}
		if err := m.answered(start); err != nil {
			t.Fatalf("round %d: %v", round, err)
		}
		e, err := x.node[0].seals.evidenceOf(t.Context(), first.says.Ledger)
		if err != nil || len(e.Predecessors) != round+1 {
			t.Fatalf("round %d: %d authorities: %v", round, len(e.Predecessors), err)
		}
		m.cut(false)
		look5cOn(m.powerWorld)
		e.Successor = m.authority
		m.before = &e
	}
}

type brokenTakeovers struct{ takeovers }

func (brokenTakeovers) Load(context.Context, record.Hash) (origintxn.Takeover, bool, error) {
	return origintxn.Takeover{}, false, errors.New("the disk is away")
}
