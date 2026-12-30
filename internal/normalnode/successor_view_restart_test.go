package normalnode

import (
	"bytes"
	"errors"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/recovery/nextview"
	"git.buetow.org/homelabfs/internal/recovery/selection"
	"git.buetow.org/homelabfs/internal/recovery/survey"
)

// Task ad5, T7: the history of an authority in which C came back and ended what its earlier
// launch had left open (record.Adoption).

// returned is a world where C stopped in its second write, before it chose, and came back. The
// disks have A's seal of the earlier launch, and in C's stream the report, the DECLINE and, if
// finished, the result of the next one.
func returned(t *testing.T, finished bool) (*openSeal, []survey.Disk) {
	t.Helper()
	for k := uint64(1); k <= 14; k++ { // openSealWith's seeds: the authority says its setting
		statedSettings.Store(9100+k, record.SettingsManifest(false))
		defer statedSettings.Delete(9100 + k)
	}
	o := openSealWith(t, 0, 0)
	if !o.seal(o.tail) {
		t.Fatal("no seal")
	}
	report := o.s.Reports[0]
	at := report.Payload.VerifiedThrough + 2
	decline := o.choice(o.write(), 2, at, o.x.successor)
	if err := o.activate(decline); err != nil {
		t.Fatal(err)
	}
	ends := [][]byte{report.Raw, decline}
	if finished {
		ends = append(ends, o.result(o.write(), decline, at+1, o.x.successor))
		if err := o.ticket.finish(t.Context(), ends[2]); err != nil {
			t.Fatal(err)
		}
	}
	var disks []survey.Disk
	for role, n := range o.c.nodes {
		d := survey.Disk{Reporter: n.launch, Lifetimes: []record.Launch{n.launch}}
		j := survey.Journal{Stream: originStream(o.c.authority, n.launch.Node, n.r.roles.cfg.Journal)}
		if role == roleC {
			j.Stream = report.Stream
		}
		if err := segment.ScanOriginSource(t.Context(), o.c.disks[role], j.Stream, segment.OriginLimits{}, func(_ record.NormalRef, raw []byte) error {
			j.Frames = append(j.Frames, bytes.Clone(raw))
			return nil
		}); err != nil && role != roleB {
			t.Fatal(err)
		}
		if role == roleC {
			d.Reporter, d.Lifetimes = o.x.successor, append(d.Lifetimes, o.x.successor)
			j.Frames = append(j.Frames, ends...)
		}
		if len(j.Frames) > 0 {
			d.Journals = append(d.Journals, j)
		}
		disks = append(disks, d)
	}
	return o, disks
}

// returnedInput is the input at slot 1, with the ledger that a takeover needs. A had none there.
func returnedInput(o *openSeal, disks []survey.Disk) nextview.Input {
	in := o.c.input(disks, nil)
	in.Limits.Ledger = 256
	return in
}

// The next authority takes the DECLINE of the returned C as the choice that it is: the open
// write has no effect, the one before it stays. That holds from the moment that the DECLINE is
// on C's disk, with or without its result.
func TestSuccessorViewOfADeclineAfterARestart(t *testing.T) {
	for _, finished := range []bool{true, false} {
		o, disks := returned(t, finished)
		v := built(t, returnedInput(o, disks))
		if through, _ := v.Through(); through != 2 {
			t.Fatalf("slot %d", through)
		}
		if a, ok, err := v.Answer(t.Context(), o.write().Grant.Operation); !ok || err != nil || !a.NoEffect {
			t.Errorf("finished %v: the open write is answered %+v, %v, %v", finished, a, ok, err)
		}
		files := contents(v.Inherited().Files)
		if _, first := files["first"]; !first || len(files) != 1 && files["second"] != "" {
			t.Errorf("finished %v: %v", finished, files)
		}
	}
}

// Only A's seal of exactly that launch, and only a DECLINE behind its report, make it a choice.
func TestSuccessorViewRefusesAChoiceThatNoSealAllows(t *testing.T) {
	o, disks := returned(t, true)
	in := returnedInput(o, disks)
	built(t, in)
	if len(in.Survey.Adoptions) == 0 {
		t.Fatal("no adoption")
	}
	open := o.write().GrantRef
	mine := func(c selection.Choice) bool { return c.Grant == open }
	adopted := slices.IndexFunc(in.Survey.Adoptions, func(a selection.Adoption) bool { return a.Grant == open })
	for what, edit := range map[string]func(*selection.Input){
		"no seal":                     func(s *selection.Input) { s.Adoptions = nil },
		"the seal is of other grants": func(s *selection.Input) { s.Adoptions = slices.Delete(slices.Clone(s.Adoptions), adopted, adopted+1) },
		"the seal has no report": func(s *selection.Input) {
			s.Adoptions = slices.Clone(s.Adoptions)
			s.Adoptions[adopted].Reports = nil
		},
		"a COMMIT": func(s *selection.Input) {
			s.Choices = slices.Clone(s.Choices)
			s.Choices[slices.IndexFunc(s.Choices, mine)].Commit = true
			s.Selections = slices.DeleteFunc(slices.Clone(s.Selections), func(x selection.Selection) bool { return x.Grant == open })
		},
		"a third launch": func(s *selection.Input) {
			s.Choices = slices.Clone(s.Choices)
			s.Choices[slices.IndexFunc(s.Choices, mine)].Ref.Creator.Incarnation = id(66)
		},
		"the earlier launch itself": func(s *selection.Input) {
			s.Choices = slices.Clone(s.Choices)
			s.Choices[slices.IndexFunc(s.Choices, mine)].Ref.Creator = o.x.old
		},
	} {
		edited := in
		edit(&edited.Survey)
		d := selection.Select(edited.Survey)
		if !slices.ContainsFunc(d.Blocks, func(b selection.Block) bool {
			return b.Reason == selection.ReasonContradiction && b.Serial == 2 && b.Detail == "choice created by another launch"
		}) {
			t.Errorf("%s: %+v", what, d.Blocks)
		}
		if _, err := nextview.Build(t.Context(), edited); !errors.Is(err, nextview.ErrNotSelected) {
			t.Errorf("%s: %v", what, err)
		}
	}
	// A's journal ends before the seal: nothing on the disks allows the DECLINE.
	a := &disks[roleA].Journals[0]
	a.Frames = a.Frames[:slices.IndexFunc(a.Frames, func(raw []byte) bool {
		f, err := record.DecodeNormal(raw)
		_, seal := f.Payload.(record.LifetimeSeal)
		return err == nil && seal
	})]
	if in := returnedInput(o, disks); len(in.Survey.Adoptions) != 0 || selection.Select(in.Survey).Ready() {
		t.Error("it is taken without the seal")
	}
}

// A checkpoint can have the claim of a slot that a returned C ended: then its new launch, and
// not that of the grant, spoke for the frames. The survey's adoption says that it may.
func TestSuccessorViewOfACheckpointWithAnAdoptedClaim(t *testing.T) {
	w, disks, k := endedHistory(t, 947)
	in := w.input(disks, k)
	third := slices.IndexFunc(in.Survey.Grants, func(g selection.Grant) bool { return g.Serial == 3 })
	ref := in.Survey.Grants[third].Ref
	raw, _ := in.Grants.Grant(ref)
	f, err := record.DecodeNormal(raw)
	if err != nil {
		t.Fatal(err)
	}
	grant := f.Payload.(record.NormalGrant)
	next := record.Launch{Node: grant.OriginLaunch.Node, Incarnation: id(77)}
	forged := *k
	w.ledger = w.ledger[:k.Cut.Slot.Serial]
	w.forge(&forged, func(c *logicalview.Claim) {
		c.Evidence.Sources = slices.Clone(c.Evidence.Sources)
		for i := range c.Evidence.Sources {
			c.Evidence.Sources[i].Holder = next
		}
	})
	in.Checkpoint = &forged
	if _, err := nextview.Build(t.Context(), in); err == nil {
		t.Fatal("a claim that another launch vouches for is taken without a seal")
	}
	seal := record.LifetimeSeal{Authority: grant.Slot.Authority, Old: grant.OriginLaunch, Successor: next, Grants: []record.NormalRef{ref}}
	by, ok := record.AdoptionOfGrant(seal, ref, grant)
	if !ok {
		t.Fatal("no adoption")
	}
	seal.Successor.Incarnation = id(78)
	other, _ := record.AdoptionOfGrant(seal, ref, grant)
	in.Survey.Adoptions = []selection.Adoption{{Grant: ref, Slot: grant.Slot, By: other}}
	if _, err := nextview.Build(t.Context(), in); !errors.Is(err, fsapi.Stale) || !strings.Contains(err.Error(), "without a seal") {
		t.Fatalf("the seal is of another launch: %v", err)
	}
	in.Survey.Adoptions = []selection.Adoption{{Grant: ref, Slot: grant.Slot, By: by}}
	built(t, in)
}
