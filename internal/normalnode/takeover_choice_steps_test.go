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
	"git.buetow.org/homelabfs/internal/recovery/nextview"
	"git.buetow.org/homelabfs/internal/recovery/resolved"
	"git.buetow.org/homelabfs/internal/recovery/selection"
	"git.buetow.org/homelabfs/internal/recovery/survey"
	"git.buetow.org/homelabfs/internal/recovery/takeover"
	"git.buetow.org/homelabfs/internal/vfs"
)

// S1 to M4 under an authority with transactions, as the controller asks for them (r15 slice 7c). Each step goes through the codec to a
// node with its own disk, and nobody has the disk of A.

// stepsOf has B and C of a mix that ended. copies is how many frames of A's journal catch-up had brought to each.
func (m *pairMix) stepsOf(promise record.TransitionPromise, copies [2]int, stream record.OriginStream, frames [][]byte) *choosingRuns {
	m.t.Helper()
	m.promise = promise
	for i, role := range []int{roleB, roleC} {
		m.puts7b(role, stream, frames[:copies[i]])
	}
	return m.asks7c()
}

// asks7c are the two nodes as their doors have them now, for the promise of m.
func (m *pairMix) asks7c() *choosingRuns {
	m.t.Helper()
	x := &choosingRuns{pairMix: m, way: &pairOf{t: m.t, nodes: map[record.UUID]*nodeReport{}, promise: m.promise}}
	for i, role := range m.pairRoles() {
		x.node[i] = m.choosingNode(role)
		x.node[i].copies = x.node[i].openCopies
		x.way.nodes[x.node[i].self.Node] = x.node[i]
		x.stands[i] = &reported{t: m.t, auth: m.old, promise: m.promise, starts: []record.Launch{x.node[i].self}}
	}
	return x
}

// toS5 is S1 to S5, with S4 as the daemon has it.
func (x *choosingRuns) toS5() error {
	sets, err := x.way.exchange(x.stands[0], x.stands[1])
	if err != nil {
		return err
	}
	s := takeover.Survey{Authority: x.old, Promise: x.promise, Sets: sets[:], Excluded: []record.Launch{x.lostLaunch()}, Missing: []record.Launch{x.lostLaunch()}, OwnerStays: x.stays}
	for _, role := range x.pairRoles() {
		s.Excluded = append(s.Excluded, x.launches[role][:len(x.launches[role])-1]...)
	}
	for i := range 2 { // whichever node has the controller
		proven, err := takeover.Equivalents(true, func(ctx context.Context, _ takeover.Survey) (survey.KeptWord, error) { return x.node[i].keptWord(ctx) })(x.t.Context(), s)
		if err != nil {
			return err
		}
		if i == 1 && !slices.Equal(survey.BasisOf(proven).GivenUp, x.way.basis.GivenUp) {
			return errors.New("the two nodes prove something else at S4")
		}
		x.way.basis = survey.BasisOf(proven)
	}
	digest, err := x.way.agrees(x.stands[0], x.stands[1])
	if err != nil {
		return err
	}
	next, err := resolved.Successor(x.old, x.promise, id(222), [2]record.Launch{x.node[0].self, x.node[1].self}, []record.Hash{{7}})
	x.q = record.ReportChoice{Survey: digest, Successor: next}
	return err
}

func (x *choosingRuns) says(what uint8, i int) (record.ReportChosen, error) {
	return x.way.courier().Choice(x.t.Context(), what, x.node[i].self, x.q)
}

func (x *choosingRuns) toM4() error {
	x.q.Agreed = nil
	var said [2]record.ReportChosen
	for i := range said {
		var err error
		if said[i], err = x.says(record.ReportSelect, i); err != nil {
			return fmt.Errorf("L1 at %d: %w", i, err)
		}
	}
	if said[0] != said[1] {
		return fmt.Errorf("B says %+v\nC says %+v", said[0], said[1])
	}
	x.q.Agreed = &said[0]
	for _, what := range []uint8{record.ReportRecover, record.ReportRecover, record.ReportView} { // a repeat is the first one again
		for i := range 2 {
			if _, err := x.says(what, i); err != nil {
				return fmt.Errorf("ask %d at %d: %w", what, i, err)
			}
		}
	}
	return nil
}

func TestAWholeChoiceWithTransactions(t *testing.T) {
	for seed := range uint64(6) {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			t.Parallel()
			rng := rand.New(rand.NewPCG(seed, 31))
			ran := 0
			for at := 20 + int(seed)*3; at < 160; at += 35 {
				m := newMix(t, 9750+seed, []vfs.LossMode{vfs.Lose, vfs.Keep}[seed%2])
				m.power[roleA].at = at
				if m.begin() {
					m.works(rng, 8)
				}
				m.over(t)
				stream, frames := m.ofA7b()
				last := selectionsIn(t, frames)
				if len(last) == 0 {
					continue
				}
				n := last[rng.IntN(len(last))]
				p := m.promise
				p.Exclusions = []record.NormalRef{refOf7c(t, frames[n])}
				x := m.stepsOf(p, [2]int{n + 1 + rng.IntN(len(frames)-n), rng.IntN(len(frames) + 1)}, stream, frames)
				if err := x.toS5(); err != nil {
					t.Fatalf("sync %d: %v", at, err)
				}
				if x.way.basis.Own != selection.OwnKept {
					t.Fatalf("sync %d: S4 rests on word %d", at, x.way.basis.Own)
				}
				if err := x.toM4(); err != nil {
					t.Fatalf("sync %d: %v", at, err)
				}
				// Both daemons end, and what they kept is all that there is.
				again := m.asks7c()
				again.q = x.q
				var kept [2]origintxn.Takeover
				for i := range 2 {
					if _, err := again.says(record.ReportView, i); err != nil {
						t.Fatalf("sync %d: M4 again at %d: %v", at, i, err)
					}
					var err error
					if kept[i], err = again.node[i].seals.evidenceOf(t.Context(), x.q.Agreed.Ledger); err != nil {
						t.Fatal(err)
					}
					start, err := m.begins([]int{roleB, roleC}[i], kept[i])
					if err != nil {
						t.Fatal(err)
					}
					if digest, err := start.digest(); err != nil || digest != x.q.Agreed.History {
						t.Fatalf("sync %d: node %d begins with something else: %v", at, i, err)
					}
					if err := m.answered(start); err != nil {
						t.Fatalf("sync %d: %v", at, err)
					}
				}
				// An attempt that was given up leaves its evidence, and the next one has one of its own.
				p.Transition, p.Epoch, p.Term = id(202), p.Epoch+1, p.Term+1
				m.promise = p
				next := m.asks7c()
				if err := errors.Join(next.toS5(), next.toM4()); err != nil {
					t.Fatalf("sync %d: the next attempt: %v", at, err)
				}
				if next.q.Agreed.Ledger == x.q.Agreed.Ledger || next.q.Agreed.Through != x.q.Agreed.Through {
					t.Fatalf("sync %d: %+v and then %+v", at, x.q.Agreed, next.q.Agreed)
				}
				ran++
			}
			if ran < 2 {
				t.Errorf("only %d attempts", ran)
			}
		})
	}
}

func refOf7c(t *testing.T, raw []byte) record.NormalRef {
	t.Helper()
	ref, err := record.NormalReference(raw)
	if err != nil {
		t.Fatal(err)
	}
	return ref
}

func selectionsIn(t *testing.T, frames [][]byte) (out []int) {
	t.Helper()
	for i, raw := range frames {
		if refOf7c(t, raw).Kind == record.NormalSelectionKind {
			out = append(out, i)
		}
	}
	return out
}

// M4 without the file, or with another one, is an end by name: this node could not begin.
func TestM4WantsTheEvidence(t *testing.T) {
	m := newMix(t, 9755, vfs.Lose)
	if !m.begin() {
		t.Fatal("dark")
	}
	m.works(rand.New(rand.NewPCG(3, 31)), 6)
	m.over(t)
	stream, frames := m.ofA7b()
	p, last := m.promise, selectionsIn(t, frames)
	p.Exclusions = []record.NormalRef{refOf7c(t, frames[last[len(last)-1]])}
	x := m.stepsOf(p, [2]int{len(frames), 0}, stream, frames)
	if err := errors.Join(x.toS5(), x.toM4()); err != nil {
		t.Fatal(err)
	}
	if err := m.keeping.ofC.Unlink(t.Context(), x.node[1].seals.evidence()); err != nil {
		t.Fatal(err)
	}
	if says, err := x.says(record.ReportView, 1); err == nil || !strings.HasPrefix(says.Ends, "no-evidence:") {
		t.Fatalf("without the file: %v", err)
	}
	if _, err := x.says(record.ReportRecover, 1); err != nil {
		t.Fatalf("M3 writes it again: %v", err)
	}
	if _, err := x.says(record.ReportView, 1); err != nil {
		t.Fatal(err)
	}
}

// The launch of B that never had its roles accepted nothing. It says so by a whole set, once, and has no roles behind that.
func TestAPartnerWithoutRolesWritesAnEmptySet(t *testing.T) {
	u := newUnopened(t)
	u.opens(65)
	c := u.n.catchUp.Load()
	u.n.repl.roles = &roleState{cfg: RoleConfig{Journals: c.journals, Journal: c.roles.Journal, runs: &runsConfig{}}}
	defer func() { u.n.repl.roles = nil }() // the node closes as it began
	p := u.promiseBody(u.promise(5))
	a := u.auth
	a.OwnerPartner = u.n.repl.local
	if r, err := u.n.newReport(t.Context(), a, p, false); err != nil || r.kept != nil {
		t.Fatalf("without transactions: %+v, %v", r, err)
	}
	a.ManifestSHA256 = record.RunsManifest()
	r, err := u.n.newReport(t.Context(), a, p, false)
	if err != nil || r.kept == nil || r.lostRAM || r.kept.next.Of != 0 || !r.kept.next.Closes() {
		t.Fatalf("%+v, %v", r, err)
	}
	wrote := 0
	put := func(q record.PartnerKept) error { wrote++; return nil }
	if err := r.kept.write(put); err != nil {
		t.Fatal(err)
	}
	again, err := u.n.newReport(t.Context(), a, p, false)
	if err != nil || again.kept != r.kept {
		t.Fatalf("a second report has a set of its own: %v", err)
	}
	if served, err := u.n.newReport(t.Context(), a, p, true); err != nil || served.kept != r.kept || served.lostRAM {
		t.Fatalf("one that served an authority before: %+v, %v", served, err)
	}
	if err := again.kept.write(put); err != nil || wrote != 1 {
		t.Fatalf("%d records: %v", wrote, err)
	}
	other := a
	other.OwnerPartner = u.auth.Sequencer
	if r, err := u.n.newReport(t.Context(), other, p, false); err != nil || r.kept != nil {
		t.Fatalf("a node that is not B: %+v, %v", r, err)
	}
}

// A set for roles that are there, or roles behind an empty set, would each be a word that is not true.
func TestAnEmptySetAndRolesExcludeEachOther(t *testing.T) {
	m := newMix(t, 9756, vfs.Lose)
	if !m.begin() {
		t.Fatal("dark")
	}
	hash, err := record.NormalAuthorityHash(m.authority)
	if err != nil {
		t.Fatal(err)
	}
	roles := &m.nodes[roleB].r.roles.partners
	if _, err := roles.never(hash); !errors.Is(err, origintxn.ErrRole) {
		t.Fatalf("beside the roles: %v", err)
	}
	fresh := newMix(t, 9757, vfs.Lose)
	if hash, err = record.NormalAuthorityHash(fresh.authority); err != nil {
		t.Fatal(err)
	}
	if _, err := fresh.nodes[roleB].r.roles.partners.never(hash); err != nil {
		t.Fatal(err)
	}
	if err := fresh.nodes[roleB].r.Install(fresh.authority); !errors.Is(err, origintxn.ErrRole) {
		t.Fatalf("roles behind the word that there are none: %v", err)
	}
}

// Every node holds its own setting against what the authority says of transactions, before anything of the one before is touched.
func TestANodeWithTheOtherSettingInstallsNothing(t *testing.T) {
	m := newMix(t, 9758, vfs.Lose)
	m.authority.ManifestSHA256 = record.SettingsManifest(false)
	for _, role := range []int{roleA, roleB, roleC} {
		if err := m.nodes[role].r.Install(m.authority); !errors.Is(err, nextview.ErrTransactions) {
			t.Errorf("node %d with transactions: %v", role, err)
		}
		m.nodes[role].r.roles.cfg.runs = nil
	}
	m.authority.ManifestSHA256 = record.RunsManifest()
	for _, role := range []int{roleA, roleB, roleC} {
		if err := m.nodes[role].r.Install(m.authority); !errors.Is(err, nextview.ErrTransactions) {
			t.Errorf("node %d without transactions: %v", role, err)
		}
	}
	if err := nextview.CheckRuns(record.NormalAuthority{}, true); err != nil {
		t.Errorf("an authority that says nothing: %v", err)
	}
}
