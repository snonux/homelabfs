package takeover

// L1 to M4 over two nodes on paper (task ad5, T11). internal/normalnode has what a real node makes of its disk.

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/transition"
)

// chooses is what a node does with an ask of L1 to M4: what it says follows from its digest of S5 alone.
func (p *paper) chooses(d *desk, q record.ReportAsk) ([]byte, error) {
	c, err := record.DecodeReportChoice(q.Bytes)
	if err != nil {
		return nil, err
	}
	d.chose = append(d.chose, c)
	now, err := p.surveyed(q.Attempt, p.atS5)
	if err != nil {
		return nil, err
	}
	of := func(what string) record.Hash { return sha256.Sum256(append([]byte(what), now[:]...)) }
	says := record.ReportChosen{Through: 9, Cut: of("cut"), Recovery: of("recovery"), History: of("history"), Ledger: of("ledger")}
	if now != c.Survey {
		says = record.ReportChosen{Ends: "survey-changed:" + p.self.Node.String(), Why: "it changed"}
	}
	if d.choice != nil {
		d.choice(p, q.What, &says)
	}
	if says.Ends != "" || q.What == record.ReportSelect {
		return record.EncodeReportChosen(says)
	}
	if says != *c.Agreed {
		return nil, errors.New("not what was agreed on")
	}
	if says.At = p.recovery(d, c); says.At == nil {
		if q.What == record.ReportView {
			return nil, errors.New("no recovery")
		}
		s := streamOf(p.self)
		p.frames[s] = append(slices.Clone(p.frames[s]), d.encode(p.self, uint64(len(p.frames[s]))+1, record.NormalRecovery{Authority: c.Successor, Predecessors: []record.NormalAuthority{d.authority}}))
		p.writes++
		says.At = p.recovery(d, c)
	}
	return record.EncodeReportChosen(says)
}

// recovery finds what this launch wrote for the successor of c.
func (p *paper) recovery(d *desk, c record.ReportChoice) *record.NormalRef {
	for _, raw := range p.frames[streamOf(p.self)] {
		f, err := record.DecodeNormal(raw)
		if err != nil {
			d.t.Fatal(err)
		}
		if r, ok := f.Payload.(record.NormalRecovery); ok && r.Authority.Volumes[0].Epoch == c.Successor.Volumes[0].Epoch {
			return new(d.ref(raw))
		}
	}
	return nil
}

// recoveredOnce: each node has one recovery of a, by the launch that lives, and at most one of any other attempt.
func (d *desk) recoveredOnce(where string, a *Attempt) {
	d.t.Helper()
	now := a.reserved.Attempt.Reserved[0].History.Epoch
	for _, node := range []byte{nodeB, nodeC} {
		p, of := d.papers[id(node)], map[uint64]int{}
		for s, frames := range p.frames {
			for _, raw := range frames {
				if s.Origin != id(node) || d.ref(raw).Kind != record.NormalRecoveryKind {
					continue
				}
				f, err := record.DecodeNormal(raw)
				if err != nil {
					d.t.Fatal(err)
				}
				epoch := f.Payload.(record.NormalRecovery).Authority.Volumes[0].Epoch
				if of[epoch]++; of[epoch] > 1 || epoch == now && f.Creator != p.self {
					d.t.Fatalf("%s: node %d has %d recoveries for epoch %d, by %v", where, node, of[epoch], epoch, f.Creator)
				}
			}
		}
		if of[now] != 1 {
			d.t.Fatalf("%s: node %d has no recovery of this attempt", where, node)
		}
	}
}

func (d *desk) recoveries(node byte) (n int) {
	for _, raw := range d.papers[id(node)].frames[streamOf(d.papers[id(node)].self)] {
		if d.ref(raw).Kind == record.NormalRecoveryKind {
			n++
		}
	}
	return n
}

// Both nodes get the same choice each time, under a new name. They agree before either writes, B writes first, and each writes
// once. What the log says of M1 to M3 is what the install reads (transition.Install).
func TestTheChoiceAtBothNodes(t *testing.T) {
	d := surveyed3(t)
	s := d.atC()
	var asks []string
	d.after = func(q ReportCall, _ *record.ReportPart) error {
		if q.Ask.What >= record.ReportSelect {
			asks = append(asks, fmt.Sprintf("%d %x", q.Ask.What, q.Ask.To.Node[15]))
		}
		return nil
	}
	a := s.start(d.command())
	if got := s.run(a); got != atI4 {
		t.Fatal(got, a.detail)
	}
	if want := []string{"7 3", "7 4", "8 3", "8 4", "9 3", "9 4", // 9 and 11 again are of I4, which looks at everything again
		"10 3", "10 3", "10 4", "10 4", "11 3", "11 3", "11 4", "11 4", "9 3", "9 4", "11 3", "11 4",
		"12 3", "12 4", "13 4"}; !slices.Equal(asks, want) {
		t.Errorf("asked %v", asks)
	}
	if b, c := d.recoveries(nodeB), d.recoveries(nodeC); b != 1 || c != 1 {
		t.Errorf("%d recoveries at B, %d at C", b, c)
	}
	first, looks := d.chose[0], map[record.UUID]bool{}
	for i, c := range d.chose {
		if looks[c.Look] || c.Survey != first.Survey || c.Base != 0 || (c.Agreed == nil) != (i < 2) {
			t.Errorf("choice %d: %+v", i, c)
		}
		looks[c.Look] = true
	}
	next := first.Successor
	if next.Sequencer != launch(nodeB, lifeB) || next.OwnerPartner != launch(nodeC, lifeC) || next.Volumes[0].Epoch != a.reserved.Attempt.Reserved[0].History.Epoch ||
		len(next.FenceLineage) != len(d.authority.FenceLineage)+1 {
		t.Errorf("the successor is %+v", next)
	}
	for _, r := range a.log.Records() {
		if r.Type != transition.TypeComplete || r.Step != codeM2 && r.Step != codeM3 {
			continue
		}
		at := d.papers[*r.Instance]
		ref, err := record.EncodeNormalRef(*at.recovery(d, first))
		if err != nil || !slices.ContainsFunc(r.Evidence, func(e transition.Evidence) bool {
			return e.Class == transition.ClassFrame && string(e.Locator) == string(ref)
		}) || !slices.ContainsFunc(r.Evidence, func(e transition.Evidence) bool {
			return e.Class == transition.ClassAcknowledge && string(e.Locator) == string(slices.Concat(at.self.Node[:], at.self.Incarnation[:]))
		}) {
			t.Errorf("step %d has %+v, %v", r.Step, r.Evidence, err)
		}
	}
}

// What ends an attempt or lets it wait behind S5, by its name.
func TestTheEndsOfTheChoice(t *testing.T) {
	b, c := id(nodeB).String(), id(nodeC).String()
	atC := func(edit func(*record.ReportChosen)) func(*desk) {
		return func(d *desk) {
			d.choice = func(at *paper, _ uint8, says *record.ReportChosen) {
				if at.self.Node == id(nodeC) {
					edit(says)
				}
			}
		}
	}
	// does: something happens right before the first ask of that kind at that node.
	does := func(what uint8, node byte, do func(*desk, *record.ReportAsk)) func(*desk) {
		return func(d *desk) {
			done := false
			d.before = func(q *ReportCall) error {
				if !done && q.Ask.What == what && q.Ask.To.Node == id(node) {
					done = true
					do(d, &q.Ask)
				}
				return nil
			}
		}
	}
	lateFrame := func(node byte) func(*desk, *record.ReportAsk) {
		return func(d *desk, _ *record.ReportAsk) {
			a := launch(nodeA, lifeA)
			d.papers[id(node)].frames[streamOf(a)] = d.journal(a, 6)
		}
	}
	answers := func(what uint8, edit func(*record.ReportPart)) func(*desk) {
		return func(d *desk) {
			d.after = func(q ReportCall, a *record.ReportPart) error {
				if q.Ask.What == what && q.Ask.To.Node == id(nodeB) {
					edit(a)
				}
				return nil
			}
		}
	}
	whole := func(raw []byte) func(*record.ReportPart) {
		return func(a *record.ReportPart) { a.Bytes, a.Total, a.Digest = raw, uint64(len(raw)), sha256.Sum256(raw) }
	}
	for name, x := range map[string]struct {
		set    func(*desk)
		want   string
		wrote  [2]int
		detail string
	}{
		"another cut":                {atC(func(s *record.ReportChosen) { s.Cut[0]++ }), "NEEDS_OPERATOR(cuts-differ)", [2]int{}, ""},
		"another frontier":           {atC(func(s *record.ReportChosen) { s.Through++ }), "NEEDS_OPERATOR(cuts-differ)", [2]int{}, ""},
		"another recovery":           {atC(func(s *record.ReportChosen) { s.Recovery[0]++ }), "NEEDS_OPERATOR(recoveries-differ)", [2]int{}, ""},
		"another view":               {atC(func(s *record.ReportChosen) { s.History[0]++ }), "QUARANTINED(view-mismatch)", [2]int{}, ""},
		"only another ledger":        {atC(func(s *record.ReportChosen) { s.Ledger[0]++ }), "NEEDS_OPERATOR(ledgers-differ)", [2]int{}, ""},
		"no frontier":                {atC(func(s *record.ReportChosen) { *s = record.ReportChosen{Ends: "frontier", Why: "slot 4"} }), "NEEDS_OPERATOR(frontier)", [2]int{}, "slot 4"},
		"a contradiction":            {atC(func(s *record.ReportChosen) { *s = record.ReportChosen{Ends: "contradiction:4", Damaged: true} }), "QUARANTINED(contradiction:4)", [2]int{}, ""},
		"a late frame of A at B, L1": {does(record.ReportSelect, nodeB, lateFrame(nodeB)), "NEEDS_OPERATOR(survey-changed:" + b + ")", [2]int{}, ""},
		"a late frame of A at B, M2": {does(record.ReportRecover, nodeB, lateFrame(nodeB)), "NEEDS_OPERATOR(survey-changed:" + b + ")", [2]int{}, ""},
		"a late frame of A at C, M3": {does(record.ReportRecover, nodeC, lateFrame(nodeC)), "NEEDS_OPERATOR(survey-changed:" + c + ")", [2]int{1, 0}, ""},
		"a late frame of A at C, M4": {does(record.ReportView, nodeC, lateFrame(nodeC)), "NEEDS_OPERATOR(survey-changed:" + c + ")", [2]int{1, 1}, ""},
		"another launch of C at M3":  {does(record.ReportRecover, nodeC, func(d *desk, _ *record.ReportAsk) { d.papers[id(nodeC)].self = launch(nodeC, 91) }), "NEEDS_OPERATOR(other-launch:" + c + ")", [2]int{1, 0}, ""},
		"B cannot say it":            {answers(record.ReportSelect, func(a *record.ReportPart) { *a = record.ReportPart{Ask: a.Ask, By: a.By, State: record.ReportNotSaid} }), "WAITING(choice:" + b + ")", [2]int{}, ""},
		"B is not whole":             {answers(record.ReportSelect, func(a *record.ReportPart) { *a = record.ReportPart{Ask: a.Ask, By: a.By, State: record.ReportPerson} }), "NEEDS_OPERATOR(refused-by:" + b + ")", [2]int{}, ""},
		"no choice":                  {answers(record.ReportSelect, whole([]byte("no"))), "NEEDS_OPERATOR(choice-invalid:" + b + ")", [2]int{}, ""},
		"a recovery without a place": {answers(record.ReportRecover, whole(encoded(t, record.ReportChosen{Through: 9, Cut: record.Hash{1}, Recovery: record.Hash{1}, History: record.Hash{1}, Ledger: record.Hash{1}}))), "NEEDS_OPERATOR(choice-invalid:" + b + ")", [2]int{1, 0}, ""},
		"another view at M4 than at L2": {answers(record.ReportView, func(a *record.ReportPart) {
			says, err := record.DecodeReportChosen(a.Bytes)
			if err != nil {
				t.Fatal(err)
			}
			says.History[0]++
			whole(encoded(t, says))(a)
		}), "NEEDS_OPERATOR(choice-invalid:" + b + ")", [2]int{1, 1}, ""},
		"the recovery is gone before M4": {does(record.ReportView, nodeB, func(d *desk, _ *record.ReportAsk) { d.papers[id(nodeB)].forgets(d) }), "WAITING(choice:" + b + ")", [2]int{0, 1}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			d := surveyed3(t)
			x.set(d)
			s := d.atC()
			a := s.start(d.command())
			if got := s.stops(a); got != x.want || x.detail != "" && a.over.Detail != x.detail {
				t.Fatal(got, a.detail)
			}
			if name == "another launch of C at M3" {
				d.papers[id(nodeC)].self = launch(nodeC, lifeC)
			}
			if wrote := [2]int{d.recoveries(nodeB), d.recoveries(nodeC)}; wrote != x.wrote {
				t.Fatalf("%v recoveries", wrote)
			}
		})
	}
}

func encoded(t *testing.T, c record.ReportChosen) []byte {
	t.Helper()
	raw, err := record.EncodeReportChosen(c)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// forgets takes the recoveries off the disk.
func (p *paper) forgets(d *desk) {
	s := streamOf(p.self)
	p.frames[s] = slices.DeleteFunc(slices.Clone(p.frames[s]), func(raw []byte) bool { return d.ref(raw).Kind == record.NormalRecoveryKind })
}
