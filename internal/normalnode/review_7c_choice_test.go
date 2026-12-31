package normalnode

import (
	"math/rand/v2"
	"reflect"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn/keepstore"
	"git.buetow.org/homelabfs/internal/recovery/resolved"
	"git.buetow.org/homelabfs/internal/recovery/selection"
	"git.buetow.org/homelabfs/internal/recovery/survey"
	"git.buetow.org/homelabfs/internal/vfs"
)

func atM4of7c(t *testing.T, seed uint64, n int) *choosingRuns {
	t.Helper()
	m := newMix(t, seed, vfs.Lose)
	if !m.begin() {
		t.Fatal("dark")
	}
	m.works(rand.New(rand.NewPCG(seed, 31)), n)
	m.over(t)
	stream, frames := m.ofA7b()
	p, last := m.promise, selectionsIn(t, frames)
	p.Exclusions = []record.NormalRef{refOf7c(t, frames[last[len(last)-1]])}
	x := m.stepsOf(p, [2]int{len(frames), 0}, stream, frames)
	if err := x.toS5(); err != nil {
		t.Fatal(err)
	}
	if err := x.toM4(); err != nil {
		t.Fatal(err)
	}
	return x
}

// The repair of a cut journal and the witness for another node read each file beside the seals (daemoncli, reportSeals), and an error of
// one ends them. An attempt that came to M2 leaves its evidence there for good.
func TestReview7cTheRepairOfAJournalKnowsTheEvidence(t *testing.T) {
	x := atM4of7c(t, 9870, 5)
	names, err := namesIn(t.Context(), x.node[0].seals.root, x.node[0].seals.dir())
	if err != nil {
		t.Fatal(err)
	}
	if names = append(names, evidenceFile+".tmp"); len(names) < 4 {
		t.Fatal(names)
	}
	for _, name := range names {
		raw, err := x.node[0].seals.read(t.Context(), x.node[0].seals.dir()+"/"+name, maxEvidence)
		if err != nil && name != names[len(names)-1] {
			t.Fatal(err)
		}
		if _, _, err := ReadReportSeal(x.promise.Transition.String(), name, raw); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// B had its roles made, and then the install failed: this launch served nothing (everInstalled), and its roles are empty. They end with
// the attempt, and it has to say so by a set, as only that lets S4 go on.
func TestReview7cAPartnerWhoseInstallFailedBehindItsRoles(t *testing.T) {
	m := newMix(t, 9871, vfs.Lose)
	if !m.begin() {
		t.Fatal("dark")
	}
	u := newUnopened(t)
	u.opens(65)
	c := u.n.catchUp.Load()
	roles := &roleState{cfg: RoleConfig{Journals: c.journals, Journal: c.roles.Journal, runs: &runsConfig{}}}
	u.n.repl.roles = roles
	defer func() { u.n.repl.roles = nil }()
	a := u.auth
	a.OwnerPartner, a.ManifestSHA256 = u.n.repl.local, record.RunsManifest()
	p := u.promiseBody(u.promise(5))
	hash := p.PredecessorAuthority // of the authority as this node has it on its disk
	of := m.nodes[roleB].r.roles.partners.of(mustHash7c(t, m.authority))
	roles.partners.kept = map[record.Hash]*KeptPartner{hash: of} // roles that are there, as For leaves them
	r, err := u.n.newReport(t.Context(), a, p, false)
	if err != nil {
		t.Fatal(err)
	}
	if r.kept == nil {
		t.Error("a launch of B with roles and without an install writes no set, so each attempt waits for own-writes for good")
	}
}

func evidence7c(t *testing.T, m madeChoice) runEvidence {
	t.Helper()
	e, err := keepstore.DecodeTakeover(m.evidence)
	if err != nil {
		t.Fatal(err)
	}
	return runEvidence{Predecessors: e.Predecessors, Takeovers: givenTakeover{e}, Keep: keepsNothing}
}

func mustHash7c(t *testing.T, a record.NormalAuthority) record.Hash {
	t.Helper()
	h, err := record.NormalAuthorityHash(a)
	if err != nil {
		t.Fatal(err)
	}
	return h
}

// The recovery and the digest of the cut are of the slots as the frames of both disks have them, for each authority in a row: counted
// here from the frames alone.
func TestReview7cTheRecoveryIsOfTheLastAuthority(t *testing.T) {
	open, lacksCertificate := 0, 0
	for seed := range uint64(20) {
		m := newMix(t, 9880+seed, vfs.Lose)
		m.hide = func(e *runEvidence) {
			if m.before != nil {
				e.Takeovers = oneTakeover{*m.before}
			}
		}
		rng := rand.New(rand.NewPCG(seed, 5))
		for round := range 2 {
			if !m.begin() {
				t.Fatal("dark")
			}
			m.power[roleA].at = m.power[roleA].syncs + 25 + rng.IntN(60)
			m.works(rng, 6)
			x, ok := m.chooses(rng)
			if !ok {
				break
			}
			for _, r := range x.node {
				if m.before != nil {
					r.roles.cfg.runs.takeovers = oneTakeover{*m.before}
				}
			}
			made, err := x.makes(1)
			if err != nil {
				t.Fatalf("seed %d, round %d: %v", seed, round, err)
			}
			hash := m.promise.PredecessorAuthority
			var frames [][]byte
			for _, j := range x.atS5[0].Disks[0].Journals {
				frames = append(frames, j.Frames...)
			}
			set, whole, err := survey.Kept(m.old, x.atS5[0].Disks[0].Journals)
			if err != nil || !whole {
				t.Fatal(whole, err)
			}
			grants, chosen := map[record.NormalRef]uint64{}, map[record.NormalRef]bool{}
			certificate := uint64(0)
			for _, raw := range append(frames, set...) {
				f, err := record.DecodeNormal(raw)
				if err != nil {
					t.Fatal(err)
				}
				if c, ok := f.Payload.(record.OriginChoice); ok && c.Slot.Authority == hash {
					chosen[c.Grant] = true
				}
				if s, ok := f.Payload.(record.SlotSelection); ok && s.Slot.Authority == hash {
					certificate = max(certificate, s.Slot.Serial)
				}
				if p, ok := f.Payload.(record.OriginFragment); ok {
					raw = p.GrantBytes
				}
				s := sees7b2(t, raw, hash)
				f, err = record.DecodeNormal(raw)
				if err != nil {
					t.Fatal(err)
				}
				_, ordinary := f.Payload.(record.NormalGrant)
				if s.slot > 0 && (ordinary || s.phase) {
					grants[refOf7c(t, raw)] = s.slot
				}
			}
			most, lacks := uint64(0), []record.NormalRef(nil)
			for ref, serial := range grants {
				most = max(most, serial)
				if !chosen[ref] {
					lacks = append(lacks, ref)
				}
			}
			r := made.recovery
			if len(r.Predecessors) != 1 || mustHash7c(t, r.Predecessors[0]) != hash || mustHash7c(t, r.Authority) != mustHash7c(t, x.q.Successor) {
				t.Fatalf("seed %d, round %d: it is about other authorities", seed, round)
			}
			if r.IssuedThrough != most || made.says.Through != most {
				t.Fatalf("seed %d, round %d: through %d and %d for %d", seed, round, r.IssuedThrough, made.says.Through, most)
			}
			if r.Selected == nil || r.Selected.Slot.Authority != hash || r.Selected.Slot.Serial != certificate {
				lacksCertificate++
			}
			if !slices.Equal(r.Unresolved, lacks) || len(lacks) > 1 || len(lacks) == 1 && grants[lacks[0]] != most {
				t.Fatalf("seed %d, round %d: open %v for %v", seed, round, r.Unresolved, lacks)
			}
			open += len(lacks)

			// the same slots by selection alone, from the reports: only the word about A's own work is another there
			in, err := survey.InputOf(x.atS5[0].Attempt(m.old, m.promise), x.atS5[0].Reports)
			if err != nil {
				t.Fatal(err)
			}
			in.Lost = &selection.LostSequencer{Node: m.old.Sequencer.Node, Own: selection.OwnKept}
			in.Frontier.Through = most
			ends := map[record.OriginStream]record.NormalRef{} // the set proves how far A's journal went, which the reader of ordinary writes does not know
			for _, raw := range set {
				if ref := refOf7c(t, raw); ref.Sequence > ends[ref.Stream].Sequence && ref.Stream.Origin == m.old.Sequencer.Node {
					ends[ref.Stream] = ref
				}
			}
			for stream, ref := range ends {
				in.Sources = append(in.Sources, record.SourceCoverage{Stream: stream, Holder: ref.Creator, Through: ref.Sequence, Last: ref})
			}
			d := selection.Select(in)
			if !d.Ready() {
				t.Fatalf("seed %d, round %d: %+v", seed, round, d.Blocks)
			}
			start0, err := x.node[0].roles.recoverRuns(t.Context(), x.node[0].journals.limits, x.q.Successor, evidence7c(t, made))
			if err != nil {
				t.Fatal(err)
			}
			_, cut := start0.history.LastDecided()
			if !slices.EqualFunc(cut, d.Cut, func(a, b selection.Slot) bool {
				return a.Serial == b.Serial && a.Grant == b.Grant && a.Outcome == b.Outcome && reflect.DeepEqual(a.Choice, b.Choice)
			}) {
				t.Errorf("seed %d, round %d: other slots than from the reports:\n%+v\n%+v", seed, round, cut, d.Cut)
			}
			decoded, err := keepstore.DecodeTakeover(made.evidence)
			if err != nil {
				t.Fatal(err)
			}
			inFragments, err := grantsIn(decoded)
			if err != nil {
				t.Fatal(err)
			}
			ordinary, _, err := resolved.Survey{Old: m.old, Next: x.q.Successor, Promise: m.promise, Both: x.atS5[0].Both, Sets: resolved.SortedSets(x.atS5[0].Both, x.atS5[0].sets[0], x.atS5[0].sets[1]), Input: in, Within: set, Grants: inFragments}.Recovery(d.Cut)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(ordinary.Results, r.Results) || !reflect.DeepEqual(ordinary.Sources, r.Sources) || !reflect.DeepEqual(ordinary.Equivalents, r.Equivalents) || !reflect.DeepEqual(ordinary.Unresolved, r.Unresolved) {
				t.Errorf("seed %d, round %d: results %v and %v", seed, round, ordinary.Results, r.Results)
			}
			start, err := x.keeps(0, made)
			if err != nil {
				t.Fatal(err)
			}
			if err := m.answered(start); err != nil {
				t.Fatal(err)
			}
			e, err := x.node[0].seals.evidenceOf(t.Context(), made.says.Ledger)
			if err != nil {
				t.Fatal(err)
			}
			m.cut(false)
			look5cOn(m.powerWorld)
			e.Successor = m.authority
			m.before = &e
		}
	}
	t.Logf("%d open slots", open)
	if lacksCertificate > 0 {
		t.Errorf("%d recoveries do not name the highest certificate that is on the disks (docs/spec/Takeover/19-the-successor.md, \"What the recovery says\")", lacksCertificate)
	}
	if open == 0 {
		t.Error("no slot was open")
	}
}
