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
	e.certificate(foreign, w.cert(1).selection)
	other := w.cert(1).selection
	other.Slot.Authority = record.Hash{1}
	e.certificate(w.certRef, other)
	if len(w.c.certificates) != 0 {
		t.Fatalf("counted %+v", w.c.certificates)
	}
	e.certificate(w.certRef, w.cert(1).selection)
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
	if err := w.c.certify(in); err != nil || len(w.c.chosen) != 0 || len(w.c.certified) != 0 {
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

// certify takes a certificate's choice only where certificates may stand for the journal:
// with A's launch not ended, a journal that lacks a certified choice stays as it is, and
// the selection holds it against the sealed disks as before.
func TestCertifyTakesNothingWhileALives(t *testing.T) {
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
		if err := w.c.certify(in); err != nil {
			t.Fatal(err)
		}
		if taken := w.c.chosen[w.g.ref] == w.choice; taken != ended || w.c.certified[w.o.Node] != ended {
			t.Fatalf("A ended %v: chosen %v, certified %v", ended, w.c.chosen, w.c.certified)
		}
	}
}
