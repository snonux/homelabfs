package survey

import (
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/selection"
)

// staged is one acknowledged write through O and a last one through C without a choice.
func staged(t *testing.T) *history {
	h := newHistory(t, 1)
	h.write(nO, true, 5)
	h.write(nC, true, 2)
	h.sync(nA)
	h.crash()
	return h
}

func decide(t *testing.T, a Attempt, reports []Report) selection.Decision {
	t.Helper()
	d, err := decides(t, a, reports)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func wantWait(t *testing.T, d selection.Decision, reason selection.Reason) {
	t.Helper()
	if d.Ready() || d.Quarantined() || !slices.ContainsFunc(d.Blocks, func(b selection.Block) bool { return b.Reason == reason }) {
		t.Fatalf("want a wait for %s: %+v", reason, d)
	}
}

func TestStagedWriteHasNoEffect(t *testing.T) {
	h := staged(t)
	d := decide(t, h.attempt(), h.reports())
	if !d.Ready() || len(d.Cut) != 2 || d.Cut[0].Outcome != selection.OutcomeCommit || d.Cut[1].Basis != selection.BasisClosedAbsence {
		t.Fatalf("%+v", d)
	}
}

// A missing report is never an empty one, whichever node it is of, B's included, which has
// not one frame.
func TestMissingReportWaits(t *testing.T) {
	h := staged(t)
	all := h.reports()
	if got := all[nB].Records[0].State; got != 2 {
		t.Fatalf("B wrote nothing, state %d", got)
	}
	for n := range nodes {
		wantWait(t, decide(t, h.attempt(), slices.Delete(slices.Clone(all), n, n+1)), selection.ReasonMissingReport)
	}
	wantWait(t, decide(t, h.attempt(), nil), selection.ReasonMissingReport)
}

func TestReportsThatDoNotCount(t *testing.T) {
	for name, change := range map[string]func(*Report){
		"another promise": func(r *Report) { r.Records[0].Promise.Term++ },
		"no record":       func(r *Report) { r.Records = nil },
		"another node":    func(r *Report) { r.Records[0].Origin = launchOf(nB) },
		"not excluded":    func(r *Report) { r.Records[0].Reporter.Incarnation = uid(0xee) },
	} {
		t.Run(name, func(t *testing.T) {
			h := staged(t)
			all := h.reports()
			change(&all[nC])
			wantWait(t, decide(t, h.attempt(), all), selection.ReasonDoubtfulDisk)
		})
	}
}

// A new launch reads the disk of the old one: that counts once the old one is excluded.
func TestNewLaunchReportsAnExcludedOne(t *testing.T) {
	h := staged(t)
	all := h.reports()
	d := h.disk(nC)
	d.Reporter.Incarnation = uid(0xee)
	d.Lifetimes = append(d.Lifetimes, d.Reporter)
	var err error
	if all[nC], err = Seal(h.auth, h.promise(), d); err != nil {
		t.Fatal(err)
	}
	if r := all[nC].Records; len(r) != 2 || r[0].State != 3 || r[1].State != 2 {
		t.Fatalf("the records of two lifetimes: %+v", r)
	}
	a := h.attempt()
	wantWait(t, decide(t, a, all), selection.ReasonDoubtfulDisk)
	a.Excluded = []record.Launch{launchOf(nC)}
	if got := decide(t, a, all); !got.Ready() {
		t.Fatalf("%+v", got.Blocks)
	}
}

// What cannot be read makes the closure wait. The rest of the disk still counts.
func TestDiskThatWasNotReadWholeWaits(t *testing.T) {
	for name, change := range map[string]func(*Disk){
		"said":               func(d *Disk) { d.Unread = "a checkpoint does not open" },
		"a broken frame":     func(d *Disk) { d.Journals[0].Frames[0] = []byte("no frame") },
		"a gap":              func(d *Disk) { d.Journals[0].Frames = slices.Delete(d.Journals[0].Frames, 1, 2) },
		"twice":              func(d *Disk) { d.Journals = append(d.Journals, d.Journals[0]) },
		"a frame of another": func(d *Disk) { d.Journals[0].Stream.Journal = uid(0xcc) },
		"an unknown launch":  func(d *Disk) { d.Lifetimes[0].Incarnation = uid(0xcd) },
		"an empty frame":     func(d *Disk) { d.Journals[0].Frames[2] = nil },
	} {
		t.Run(name, func(t *testing.T) {
			h := staged(t)
			all := h.reports()
			d := h.disk(nO)
			change(&d)
			var err error
			if all[nO], err = Seal(h.auth, h.promise(), d); err != nil {
				t.Fatal(err)
			}
			if all[nO].Disk.Unread == "" || all[nO].Records[0].State != 1 {
				t.Fatalf("it counts as read: %+v", all[nO].Records)
			}
			wantWait(t, decide(t, h.attempt(), all), selection.ReasonDoubtfulDisk)
		})
	}
}

// A mark waits even where nothing contradicts the seal, and the record says UNKNOWN.
func TestMarkOfLossWaits(t *testing.T) {
	h := staged(t)
	h.nodes[nC].mark = "an end was set aside"
	all := h.reports()
	if all[nC].Records[0].State != 1 {
		t.Fatalf("%+v", all[nC].Records)
	}
	wantWait(t, decide(t, h.attempt(), all), selection.ReasonDoubtfulDisk)
}

// C chose COMMIT and answered, then lost the end of its disk. Each kind of place that can
// still show it is enough by itself.
func TestEachTraceOfALostEnd(t *testing.T) {
	for name, trace := range map[string]func(*history, *Disk){
		"nothing left": nil,
		"copy": func(h *history, d *Disk) {
			d.Journals = []Journal{{Stream: streamOf(nC), Frames: raws(h.nodes[nC].journal)}}
		},
		"checkpoint":    func(h *history, d *Disk) { d.Statements = []selection.Statement{{Stream: streamOf(nC), Through: 2}} },
		"released slot": func(_ *history, d *Disk) { d.Selected = 1 },
		"selection":     func(h *history, d *Disk) { h.sync(nA); *d = h.disk(nA) },
	} {
		t.Run(name, func(t *testing.T) {
			h := newHistory(t, 2)
			h.write(nC, true, 5)
			h.nodes[nA].synced = 1 // the grant only; the rest was in A's memory
			memory := h.nodes[nA].journal
			all := make([]Disk, nodes)
			for n := range nodes {
				all[n] = h.disk(n)
			}
			all[nA].Journals = []Journal{{Stream: streamOf(nA), Frames: raws(memory[:1])}}
			if trace != nil {
				n := nB
				if name == "selection" {
					n = nA
				}
				trace(h, &all[n])
			}
			all[nC].Journals = []Journal{{Stream: streamOf(nC), Frames: raws(h.nodes[nC].journal[:1])}}
			var reports []Report
			for _, d := range all {
				r, err := Seal(h.auth, h.promise(), d)
				if err != nil || r.Disk.Unread != "" {
					t.Fatal(err, r.Disk.Unread)
				}
				reports = append(reports, r)
			}
			d := decide(t, h.attempt(), reports)
			if trace == nil {
				if !d.Ready() || d.Cut[0].Basis != selection.BasisClosedAbsence {
					t.Fatalf("nothing shows the loss: %+v", d)
				}
			} else if !d.Quarantined() {
				t.Fatalf("not quarantined: %+v", d)
			}
		})
	}
}

func raws(frames []frame) (out [][]byte) {
	for _, f := range frames {
		out = append(out, f.raw)
	}
	return out
}

func TestSealRefusesAnUnnamedDisk(t *testing.T) {
	h := staged(t)
	foreign := h.disk(nC)
	foreign.Lifetimes = append(foreign.Lifetimes, launchOf(nB))
	stranger := Disk{Reporter: record.Launch{Node: uid(0xee), Incarnation: uid(0xef)}}
	stranger.Lifetimes = []record.Launch{stranger.Reporter}
	for name, d := range map[string]Disk{"no lifetimes": {Reporter: launchOf(nC)}, "of another node": foreign, "not admitted": stranger} {
		if _, err := Seal(h.auth, h.promise(), d); !errors.Is(err, ErrInput) {
			t.Fatalf("%s: %v", name, err)
		}
	}
	p := h.promise()
	p.PredecessorAuthority[0]++
	if _, err := Seal(h.auth, p, h.disk(nC)); !errors.Is(err, ErrInput) {
		t.Fatalf("a promise for another authority: %v", err)
	}
}

// The close reports are valid records and say the end of the journal and what is open.
func TestRecordsEncode(t *testing.T) {
	h := staged(t)
	h.nodes[nO].mark = "marked"
	for n, r := range h.reports() {
		for _, c := range r.Records {
			raw, err := record.EncodeNormal(record.NormalRecord{Stream: streamOf(n), Sequence: 99, Operation: uid(1), Creator: c.Reporter, Payload: c})
			if err != nil {
				t.Fatalf("node %d: %v", n, err)
			}
			if _, err := record.DecodeNormal(raw); err != nil {
				t.Fatalf("node %d: %v", n, err)
			}
		}
	}
	c := h.reports()[nC].Records[0]
	if c.IssuedThrough != 2 || len(c.Unresolved) != 1 || len(c.Retained) != 0 || len(c.Frontiers) != 1 || c.Frontiers[0].Durable != 1 {
		t.Fatalf("C's report: %+v", c)
	}
}

// A type that this version does not know, with a journal in it, is not passed over.
func TestUnknownTypeIsNotPassedOver(t *testing.T) {
	type later struct {
		Stream record.OriginStream
		End    uint64
	}
	h := staged(t)
	c, err := scopeOf(h.auth)
	if err != nil {
		t.Fatal(err)
	}
	s := sayings{scope: c}
	s.walk(reflect.ValueOf([]later{{streamOf(nC), 5}}))
	if s.unknown == nil || !strings.Contains(s.unknown.Error(), "later") {
		t.Fatalf("%v", s.unknown)
	}
}

// The frame that a promise names proves nothing: a first frame of a journal that the new disk of its node does not have is no contradiction, also
// within another record. Another frame in its place is one, and so is the same name anywhere else, or one of a later frame.
func TestThePromiseWantsNoFirstFrame(t *testing.T) {
	c, err := scopeOf(authority())
	if err != nil {
		t.Fatal(err)
	}
	open := record.NormalRef{Stream: streamOf(nC), Sequence: 1, Kind: record.NormalOpen}
	later := record.NormalRef{Stream: streamOf(nC), Sequence: 2, Kind: record.NormalFrontierKind}
	promise := func(r record.NormalRef) record.TransitionPromise {
		return record.TransitionPromise{Exclusions: []record.NormalRef{r}}
	}
	for _, x := range []struct {
		name string
		v    any
		want uint64
	}{
		{"promise", promise(open), 0},
		{"report", record.OriginCloseReport{Promise: promise(open)}, 0},
		{"recovery", record.ReportEquivalent{Promise: promise(open)}, 0},
		{"later frame", promise(later), 2},
		{"elsewhere", record.ReportEquivalent{FrontierProof: []record.NormalRef{open}}, 1},
	} {
		s := sayings{scope: c}
		s.walk(reflect.ValueOf(x.v))
		if s.unknown != nil || len(s.statements) != 1 || s.statements[0].Through != x.want || s.statements[0].Frame == nil {
			t.Errorf("%s: %+v %v", x.name, s.statements, s.unknown)
		}
	}
}
