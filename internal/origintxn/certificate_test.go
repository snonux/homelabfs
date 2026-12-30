package origintxn

import (
	"errors"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/selection"
)

// Slice 5a of r15, A's certificate for an origin without a disk (certificate.go), over a
// lineage built by hand: what certifyGrant takes, what it leaves to wait, and what it
// refuses.

// certWorld is a lineage with A, B and another origin O, and one ordinary grant of O at
// serial 3 that A holds as M.
type certWorld struct {
	c       *lineage
	a, o    record.Launch
	g       grant
	choice  record.NormalRef
	certRef record.NormalRef
}

func newCertWorld() certWorld {
	a, b, o := record.Launch{Node: record.UUID{1}}, record.Launch{Node: record.UUID{2}}, record.Launch{Node: record.UUID{3}}
	w := certWorld{a: a, o: o, c: &lineage{hash: record.Hash{9}, authority: record.NormalAuthority{Sequencer: a, OwnerPartner: b},
		grants: map[record.NormalRef]grant{}, chosen: map[record.NormalRef]record.NormalRef{}, through: map[record.OriginStream]record.NormalRef{},
		certificates: map[record.NormalRef][]certificate{}}}
	stream := record.OriginStream{Origin: o.Node, Epoch: 1}
	w.g = grant{header: record.TxnSlot{Slot: record.OrderedSlot{Authority: w.c.hash, Sequencer: a, Serial: 3}, Origin: stream, OriginLaunch: o, Recipient: a}}
	w.g.rec.Payload = record.NormalGrant{}
	w.g.ref = record.NormalRef{Stream: record.OriginStream{Origin: a.Node, Epoch: 1}, Sequence: 7, Creator: a, SHA256: record.Hash{7}}
	w.choice = record.NormalRef{Stream: stream, Sequence: 4, Creator: o, SHA256: record.Hash{4}}
	w.certRef = record.NormalRef{Stream: w.g.ref.Stream, Sequence: 8, Creator: a, SHA256: record.Hash{8}}
	return w
}

// cert is A's certificate for the world's grant with outcome.
func (w certWorld) cert(outcome uint8) certificate {
	return certificate{w.certRef, record.SlotSelection{Grant: w.g.ref, Slot: w.g.header.Slot, Outcome: outcome, Choice: w.choice}}
}

// A certificate decides its grant with its outcome, COMMIT or NO_EFFECT, and names the
// choice; O's journal counts as durable up to that choice.
func TestACertificateDecidesItsGrant(t *testing.T) {
	for outcome, commit := range map[uint8]bool{1: true, 2: false} {
		w := newCertWorld()
		w.c.certificates[w.g.ref] = []certificate{w.cert(outcome), w.cert(outcome)} // twice the same: from two sources
		if err := w.c.certifyGrant(w.g); err != nil {
			t.Fatal(err)
		}
		if w.c.chosen[w.g.ref] != w.choice || len(w.c.choices) != 1 || w.c.choices[0].Commit != commit || w.c.choices[0].Grant != w.g.ref || len(w.c.selections) != 1 || w.c.uncertified != nil {
			t.Fatalf("outcome %d: chosen %v, choices %+v, selections %+v", outcome, w.c.chosen, w.c.choices, w.c.selections)
		}
		if w.c.through[w.choice.Stream] != w.choice {
			t.Fatalf("outcome %d: O's journal counts up to %+v", outcome, w.c.through)
		}
	}
}

// A grant without a certificate, and a grant that is no ordinary write of another origin
// (a phase slot, a grant that another node holds), is not decided: it stays without a
// choice, and a wait names its serial, its origin and the disk that is needed.
func TestAGrantWithoutACertificateWaitsForTheDisk(t *testing.T) {
	for name, change := range map[string]func(*certWorld){
		"no certificate": func(*certWorld) {},
		"a phase slot": func(w *certWorld) {
			w.g.rec.Payload = record.TxnHome{}
			w.c.certificates[w.g.ref] = []certificate{w.cert(1)}
		},
		"held by B": func(w *certWorld) {
			w.g.header.Recipient = w.c.authority.OwnerPartner
			w.c.certificates[w.g.ref] = []certificate{w.cert(1)}
		},
	} {
		w := newCertWorld()
		change(&w)
		if err := w.c.certifyGrant(w.g); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if len(w.c.chosen) != 0 || len(w.c.choices) != 0 || len(w.c.grants) != 0 || w.c.uncertified == nil {
			t.Fatalf("%s: chosen %v, uncertified %v", name, w.c.chosen, w.c.uncertified)
		}
		err := w.c.waitsForDisk(ErrWaiting)
		if !errors.Is(err, ErrWaiting) || !strings.Contains(err.Error(), "serial 3 of origin 03000000 has no certificate of A") || !strings.Contains(err.Error(), "the disk of node 03000000") {
			t.Fatalf("%s: the wait is named %v", name, err)
		}
	}
	if w := newCertWorld(); w.c.waitsForDisk(ErrWaiting) != ErrWaiting {
		t.Fatal("a wait without such a grant got another name")
	}
}

// Two certificates that differ, and one that does not fit its grant (another slot, a choice
// in another stream or of another launch), are a contradiction and decide nothing.
func TestACertificateThatDoesNotFitIsAContradiction(t *testing.T) {
	for name, certs := range map[string]func(w certWorld) []certificate{
		"two outcomes": func(w certWorld) []certificate { return []certificate{w.cert(1), w.cert(2)} },
		"two choices": func(w certWorld) []certificate {
			x := w.cert(1)
			x.selection.Choice.SHA256 = record.Hash{5}
			return []certificate{w.cert(1), x}
		},
		"another slot": func(w certWorld) []certificate {
			x := w.cert(1)
			x.selection.Slot.Serial = 4
			return []certificate{x}
		},
		"a choice in another stream": func(w certWorld) []certificate {
			x := w.cert(1)
			x.selection.Choice.Stream.Origin = w.a.Node
			return []certificate{x}
		},
		"a choice of another launch": func(w certWorld) []certificate {
			x := w.cert(1)
			x.selection.Choice.Creator = w.a
			return []certificate{x}
		},
	} {
		w := newCertWorld()
		w.c.certificates[w.g.ref] = certs(w)
		if err := w.c.certifyGrant(w.g); !errors.Is(err, ErrContradiction) || len(w.c.chosen) != 0 {
			t.Fatalf("%s: %v, chosen %v", name, err, w.c.chosen)
		}
	}
}

// Only a certificate that the sequencer of its authority created is counted.
func TestOnlyTheSequencersCertificateCounts(t *testing.T) {
	w := newCertWorld()
	e := &evidence{chains: map[record.Hash]*lineage{w.c.hash: w.c}}
	w.c.certificates = nil
	foreign := w.certRef
	foreign.Creator = w.o
	if err := e.certificate(foreign, w.cert(1).selection); err != nil {
		t.Fatal(err)
	}
	other := w.cert(1).selection
	other.Slot.Authority = record.Hash{1}
	if err := e.certificate(w.certRef, other); err != nil {
		t.Fatal(err)
	}
	if len(w.c.certificates) != 0 {
		t.Fatalf("counted %+v", w.c.certificates)
	}
	if err := e.certificate(w.certRef, w.cert(1).selection); err != nil {
		t.Fatal(err)
	}
	if len(w.c.certificates[w.g.ref]) != 1 {
		t.Fatalf("A's own certificate is not counted: %+v", w.c.certificates)
	}
}

// A's certificates stand for choices that a journal lacks only with the reading on, for
// another node than A's, with A's own journal and sealed disk and the node's own journal
// and sealed disk in the evidence, and with A's launch ended. The node's own disk is O1 of
// the review of slice 5a: nothing else says how far A's stream went.
func TestWhenCertificatesMayStandForAJournal(t *testing.T) {
	w := newCertWorld()
	whole := func() RecoverInput {
		w.c.disks = []selection.Disk{{Node: w.a.Node}, {Node: w.o.Node}}
		return RecoverInput{OthersWrites: true, Gone: []record.Launch{w.a}, Journals: []Journal{{Node: w.a.Node}, {Node: w.o.Node}}}
	}
	if !w.c.certifiable(whole(), w.o.Node) {
		t.Fatal("not with everything there")
	}
	for name, change := range map[string]func(*RecoverInput) record.UUID{
		"the reading is off":     func(in *RecoverInput) record.UUID { in.OthersWrites = false; return w.o.Node },
		"A's own journal":        func(*RecoverInput) record.UUID { return w.a.Node },
		"A lives":                func(in *RecoverInput) record.UUID { in.Gone = []record.Launch{w.o}; return w.o.Node },
		"no journal of A":        func(in *RecoverInput) record.UUID { in.Journals = in.Journals[1:]; return w.o.Node },
		"no sealed disk of A":    func(*RecoverInput) record.UUID { w.c.disks = w.c.disks[1:]; return w.o.Node },
		"no journal of the node": func(in *RecoverInput) record.UUID { in.Journals = in.Journals[:1]; return w.o.Node },
		"no disk of the node":    func(*RecoverInput) record.UUID { w.c.disks = w.c.disks[:1]; return w.o.Node },
	} {
		in := whole()
		if node := change(&in); w.c.certifiable(in, node) {
			t.Fatalf("%s: certificates stand for the journal", name)
		}
	}
}

// A node without a journal makes the recovery wait at once. With the reading on the wait
// says that A's certificates alone do not decide; A's ledger and certificates being there
// changes nothing (O1).
func TestAMissingJournalWaitsWhateverACertifies(t *testing.T) {
	w := newCertWorld()
	w.c.authority.Admitted = []record.UUID{w.o.Node}
	w.c.disks = []selection.Disk{{Node: w.a.Node}}
	w.c.ledger = []grant{w.g}
	w.c.certificates[w.g.ref] = []certificate{w.cert(1)}
	in := RecoverInput{OthersWrites: true, Gone: []record.Launch{w.a}, Journals: []Journal{{Node: w.a.Node}}}
	if err := w.c.covered(in); !errors.Is(err, ErrWaiting) || !strings.Contains(err.Error(), "no journal of the admitted origin 03000000. A's certificates alone do not decide") {
		t.Fatalf("with the reading: %v", err)
	}
	if err := w.c.certify(in); !errors.Is(err, ErrWaiting) || len(w.c.chosen) != 0 || len(w.c.certified) != 0 {
		t.Fatalf("certify took %v, %v (%v)", w.c.chosen, w.c.certified, err)
	}
	in.OthersWrites = false
	if err := w.c.covered(in); !errors.Is(err, ErrWaiting) || strings.Contains(err.Error(), "certificates") {
		t.Fatalf("without the reading: %v", err)
	}
}

// H4: a grant with a certificate and no choice in the evidence shows a journal that lost a
// choice. A choice that is there must be the one the certificate names, with its outcome:
// another one is a contradiction. A grant without a certificate shows nothing.
func TestAJournalAgainstItsCertificate(t *testing.T) {
	w := newCertWorld()
	if lost, err := w.c.lostChoice([]grant{w.g}); lost || err != nil {
		t.Fatalf("without a certificate: lost %v, %v", lost, err)
	}
	w.c.certificates[w.g.ref] = []certificate{w.cert(1)}
	if lost, err := w.c.lostChoice([]grant{w.g}); !lost || err != nil {
		t.Fatalf("a certificate and no choice: lost %v, %v", lost, err)
	}
	for name, c := range map[string]struct {
		ref    record.NormalRef
		commit bool
		stale  bool
	}{
		"the choice that the certificate names": {w.choice, true, false},
		"another choice":                        {record.NormalRef{Stream: w.choice.Stream, Sequence: 4, Creator: w.o, SHA256: record.Hash{6}}, true, true},
		"the same frame with another outcome":   {w.choice, false, true},
	} {
		w.c.chosen[w.g.ref] = c.ref
		w.c.choices = []selection.Choice{{Ref: c.ref, Grant: w.g.ref, Commit: c.commit}}
		lost, err := w.c.lostChoice([]grant{w.g})
		if lost || c.stale != errors.Is(err, ErrContradiction) || !c.stale && err != nil {
			t.Fatalf("%s: lost %v, %v", name, lost, err)
		}
	}
}

// certify takes a certificate's choice only where certificates may stand for the journal.
// With A's launch not ended, a journal that lacks a certified choice makes the recovery
// wait, by a name that asks for A's seal, and nothing is taken. (Before O1's cure this was
// TestCertifyTakesNothingWhileALives, and the selection found the journal out.)
func TestCertifyWaitsWhileALives(t *testing.T) {
	for _, ended := range []bool{true, false} {
		w := newCertWorld()
		w.c.authority.Admitted = []record.UUID{w.a.Node, w.o.Node}
		w.c.disks = []selection.Disk{{Node: w.a.Node}, {Node: w.o.Node}}
		w.c.ledger = []grant{w.g}
		w.c.certificates[w.g.ref] = []certificate{w.cert(1)}
		in := RecoverInput{OthersWrites: true, Journals: []Journal{{Node: w.a.Node}, {Node: w.o.Node}}}
		if ended {
			in.Gone = []record.Launch{w.a}
		}
		err := w.c.certify(in)
		if ended != (err == nil) || !ended && (!errors.Is(err, ErrWaiting) || !strings.Contains(err.Error(), "seal A if it lives")) {
			t.Fatalf("A ended %v: %v", ended, err)
		}
		if taken := w.c.chosen[w.g.ref] == w.choice; taken != ended || w.c.certified[w.o.Node] != ended {
			t.Fatalf("A ended %v: chosen %v, certified %v", ended, w.c.chosen, w.c.certified)
		}
	}
}

// O3 of the review of slice 5a: what a recovery keeps. With the reading on, each node but
// A's gets a record of the place at which the cut ended, which is no copy; and a copy of
// its frames only where a write of the node was decided with no certificate of A and no
// copy came in. A recovery that got a place keeps no other. Without the reading nothing is
// kept. (keeps returns two lists since W1's cure; what it keeps is as before.)
func TestWhatARecoveryKeepsOfItsCut(t *testing.T) {
	w := newCertWorld()
	b := w.c.authority.OwnerPartner
	w.c.authority.Admitted = []record.UUID{w.a.Node, b.Node, w.o.Node}
	w.c.grants[w.g.ref], w.c.chosen[w.g.ref] = w.g, w.choice
	w.c.cut = []selection.Slot{{Serial: 2}, {Serial: 3, Grant: w.g.ref}}
	w.c.journals = map[record.UUID][][]byte{w.o.Node: {{1}, {2}}}
	if copies, places := w.c.keeps(RecoverInput{}); len(copies)+len(places) != 0 {
		t.Fatalf("without the reading: %+v %+v", copies, places)
	}
	in := RecoverInput{OthersWrites: true}
	copies, places := w.c.keeps(in)
	if len(places) != 2 || places[0].Missing != b.Node || places[1].Missing != w.o.Node || places[1].Holder != w.a || *places[0].EndsAt != 3 || *places[1].EndsAt != 3 || len(places[0].Frames)+len(places[1].Frames) != 0 {
		t.Fatalf("places %+v", places)
	}
	if len(copies) != 1 || copies[0].Missing != w.o.Node || copies[0].Holder != w.a || copies[0].EndsAt != nil || len(copies[0].Frames) != 2 {
		t.Fatalf("copies %+v", copies)
	}
	w.c.certificates[w.g.ref] = []certificate{w.cert(1)}
	if copies, places := w.c.keeps(in); len(copies) != 0 || len(places) != 2 {
		t.Fatalf("with A's certificate for the slot: %+v %+v", copies, places)
	}
	delete(w.c.certificates, w.g.ref)
	one := uint64(1)
	w.c.endsAt = &one
	in.Equivalents = []Equivalent{{Authority: w.c.hash, Holder: w.a, Missing: w.o.Node, EndsAt: &one}}
	if copies, places := w.c.keeps(in); len(places) != 0 || len(copies) != 1 || len(copies[0].Frames) != 2 {
		t.Fatalf("with a place that an earlier recovery kept: %+v %+v", copies, places)
	}
	in.Equivalents = append(in.Equivalents, Equivalent{Authority: w.c.hash, Holder: w.a, Missing: w.o.Node, Frames: [][]byte{{7}}})
	if copies, places := w.c.keeps(in); len(copies)+len(places) != 0 {
		t.Fatalf("with a place and a copy that came in: %+v %+v", copies, places)
	}
}

// W1 of the review of O1 to O3: what is handed out to be kept has every copy before every
// place, whatever the order in which they came in or were made.
func TestWhatIsKeptHasEveryCopyBeforeEveryPlace(t *testing.T) {
	n := uint64(4)
	copyOf := func(b byte) Equivalent { return Equivalent{Missing: record.UUID{b}} }
	placeOf := func(b byte) Equivalent { return Equivalent{Missing: record.UUID{b}, EndsAt: &n} }
	r := &Recovered{volatile: []Equivalent{placeOf(1), copyOf(2), placeOf(3), copyOf(4)}, places: []Equivalent{placeOf(5)}}
	got := r.Volatile()
	var order []byte
	for _, e := range got {
		order = append(order, e.Missing[0])
	}
	if string(order) != string([]byte{2, 4, 1, 3, 5}) {
		t.Fatalf("order %v", order)
	}
	if len(r.volatile) != 4 || r.volatile[0].EndsAt == nil {
		t.Fatal("Volatile changed what the recovery holds")
	}
}

// A record of a place is no copy: it stands for no disk and no journal, and one with frames
// or a fence is a contradiction.
func TestARecordOfAPlaceIsNoCopy(t *testing.T) {
	w := newCertWorld()
	three := uint64(3)
	place := Equivalent{Authority: w.c.hash, Holder: w.a, Missing: w.o.Node, EndsAt: &three}
	in := RecoverInput{Equivalents: []Equivalent{place}}
	if w.c.copied(in, w.o.Node) {
		t.Fatal("a place counts as a copy")
	}
	in.Equivalents = append(in.Equivalents, Equivalent{Authority: w.c.hash, Holder: w.a, Missing: w.o.Node})
	if !w.c.copied(in, w.o.Node) {
		t.Fatal("an empty copy beside a place does not count")
	}
	e := &evidence{chains: map[record.Hash]*lineage{w.c.hash: w.c}}
	for name, bad := range map[string]Equivalent{
		"frames": {Authority: w.c.hash, Holder: w.a, Missing: w.o.Node, EndsAt: &three, Frames: [][]byte{{1}}},
		"fence":  {Authority: w.c.hash, Holder: w.a, Missing: w.o.Node, EndsAt: &three, Fence: record.Hash{1}},
	} {
		if _, err := e.sources(RecoverInput{Equivalents: []Equivalent{bad}}); !errors.Is(err, ErrContradiction) || !strings.Contains(err.Error(), "has frames or a fence") {
			t.Fatalf("a place with %s: %v", name, err)
		}
	}
}

// A choice for an ordinary grant to another origin behind the place where an earlier
// recovery ended the authority decides nothing; a certificate of A behind the place is a
// contradiction (since N1's cure asked by stale, before the choices, for every kind of slot). A grant at or
// before that place, a phase slot and A's own write are not touched by it.
func TestAGrantBehindAnEarlierRecoverysEnd(t *testing.T) {
	w := newCertWorld()
	if w.c.ended(w.g) {
		t.Fatal("without a kept place")
	}
	for at, out := range map[uint64]bool{0: true, 2: true, 3: false, 9: false} {
		w.c.endsAt = &at
		if w.c.ended(w.g) != out {
			t.Fatalf("kept place %d, grant at 3: left out %v", at, !out)
		}
	}
	two := uint64(2)
	w.c.endsAt = &two
	phase, own := w.g, w.g
	phase.rec.Payload = record.TxnHome{}
	own.header.OriginLaunch, own.header.Recipient = w.a, w.c.authority.OwnerPartner
	if w.c.ended(phase) || w.c.ended(own) {
		t.Fatal("a phase slot or an own write of A is left out")
	}
	if err := w.c.stale(); err != nil {
		t.Fatalf("without a certificate: %v", err)
	}
	// Any certificate of A behind the place, of whatever kind of slot, is the contradiction
	// (N1, P1); one at the place or before it is none.
	at := w.cert(1)
	at.selection.Slot.Serial = 2
	w.c.certificates[w.g.ref] = []certificate{at}
	if err := w.c.stale(); err != nil {
		t.Fatalf("with a certificate at the place: %v", err)
	}
	behind := w.cert(1)
	behind.selection.Slot.Serial = 3
	w.c.certificates[w.g.ref] = []certificate{at, behind}
	if err := w.c.stale(); !errors.Is(err, ErrContradiction) || !strings.Contains(err.Error(), "serial 3, behind the place where an earlier recovery ended this authority (serial 2)") {
		t.Fatalf("with a certificate behind the kept place: %v", err)
	}
	w.c.endsAt = nil
	if err := w.c.stale(); err != nil {
		t.Fatalf("without a kept place: %v", err)
	}
}

// O2 of the review of slice 5a: for a node whose journal lost a certified choice, only the
// statements about that node's own journal are dropped, on every disk; what each disk says
// of the other journals, and what the node's disk saw selected, stays. The node's own end
// counts up to the certified choice.
func TestOnlyTheNodesOwnJournalIsTakenOutOfTheComparison(t *testing.T) {
	w := newCertWorld()
	aStream, oStream := w.g.ref.Stream, w.choice.Stream
	w.c.end(w.choice)
	says := func() []selection.Statement {
		return []selection.Statement{{Stream: aStream, Through: 9}, {Stream: oStream, Through: 5}, {Stream: aStream, Frame: &w.certRef}}
	}
	disks := []selection.Disk{
		{Node: w.a.Node, Selected: 2, Statements: says()},
		{Node: w.o.Node, Selected: 2, Mark: "m", Unread: "u", Statements: says(), Ends: []selection.End{{Stream: oStream, First: 1, Through: 1, Frames: map[uint64]record.NormalRef{}}}},
	}
	w.c.unheld(disks, w.o.Node)
	for _, d := range disks {
		if len(d.Statements) != 2 || d.Statements[0].Stream != aStream || d.Statements[0].Through != 9 || d.Statements[1].Frame == nil || d.Selected != 2 {
			t.Fatalf("the disk of %x says %+v, selected %d", d.Node[:1], d.Statements, d.Selected)
		}
	}
	own := disks[1]
	if own.Mark != "m" || own.Unread != "u" || len(own.Ends) != 1 || own.Ends[0].Through != w.choice.Sequence || own.Ends[0].Frames[w.choice.Sequence] != w.choice {
		t.Fatalf("the node's own disk: %+v", own)
	}
	if len(disks[0].Ends) != 0 {
		t.Fatalf("A's disk got ends: %+v", disks[0].Ends)
	}
}

// A cut that ends before the place where an earlier recovery ended the authority waits, by
// a name with both serials; one that goes on behind it is a contradiction (P1); one that
// ends at it passes.
func TestACutThatDoesNotEndAtAnEarlierRecoverysEnd(t *testing.T) {
	w := newCertWorld()
	w.c.cut = []selection.Slot{{Serial: 1}, {Serial: 3}, {Serial: 2}}
	if err := w.c.reaches(); err != nil {
		t.Fatalf("without a kept place: %v", err)
	}
	for at, want := range map[uint64]error{0: ErrContradiction, 2: ErrContradiction, 3: nil, 4: ErrWaiting} {
		w.c.endsAt = &at
		err := w.c.reaches()
		if want == nil && err != nil || want != nil && !errors.Is(err, want) {
			t.Fatalf("kept place %d, cut to 3: %v", at, err)
		}
		if at == 4 && !strings.Contains(err.Error(), "reach serial 3, and an earlier recovery ended this authority at serial 4") {
			t.Fatalf("kept place 4: %v", err)
		}
		if at == 2 && !strings.Contains(err.Error(), "up to serial 3, behind the place where an earlier recovery ended this authority (serial 2)") {
			t.Fatalf("kept place 2: %v", err)
		}
	}
}
