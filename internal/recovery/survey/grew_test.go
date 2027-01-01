package survey

import (
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/selection"
)

// Only frames of a recovery behind the end of the own journals leave a disk the one that it was. Any other change is one, also in a part that no frame has.
func TestADiskThatOnlyGrew(t *testing.T) {
	h := newHistory(t, 3)
	h.run()
	h.crash()
	was, s := h.sealedDisk(1)
	behind, err := record.EncodeNormal(record.NormalRecord{Stream: streamOf(1), Sequence: s.After(), Operation: uid(1), Creator: launchOf(1),
		Payload: record.ForwardedReport{Transition: h.promise().Transition, Original: s.Refs[0], Frame: s.Frames[0]}})
	if err != nil {
		t.Fatal(err)
	}
	other := func(d *Disk) *Journal {
		i := slices.IndexFunc(d.Journals, func(j Journal) bool { return j.Stream.Origin != launchOf(1).Node && len(j.Frames) > 1 })
		if i < 0 {
			t.Fatal("no copy")
		}
		return &d.Journals[i]
	}
	for name, c := range map[string]struct {
		grew   bool
		change func(d *Disk)
	}{
		"nothing": {true, func(*Disk) {}},
		"the same bytes in another place": {true, func(d *Disk) {
			for i := range d.Journals {
				for n, raw := range d.Journals[i].Frames {
					d.Journals[i].Frames[n] = slices.Clone(raw)
				}
			}
		}},
		"a report of another node": {true, func(d *Disk) { j := ownOf(d, streamOf(1)); j.Frames = append(j.Frames, behind) }},
		"that in a copy":           {false, func(d *Disk) { j := other(d); j.Frames = append(j.Frames, behind) }},
		"work":                     {false, func(d *Disk) { j := ownOf(d, streamOf(1)); j.Frames = append(j.Frames, other(d).Frames[0]) }},
		"one frame less":           {false, func(d *Disk) { j := other(d); j.Frames = j.Frames[:len(j.Frames)-1] }},
		"another byte": {false, func(d *Disk) {
			j := other(d)
			j.Frames[1] = slices.Clone(j.Frames[1])
			j.Frames[1][len(j.Frames[1])-1]++
		}},
		"another journal":     {false, func(d *Disk) { d.Journals = append(d.Journals, Journal{Stream: streamOf(2)}) }},
		"one journal less":    {false, func(d *Disk) { d.Journals = d.Journals[1:] }},
		"a name that is left": {false, func(d *Disk) { j := other(d); j.Left = append(j.Left, Left{}) }},
		"a mark":              {false, func(d *Disk) { d.Mark = "x" }},
		"a cut":               {false, func(d *Disk) { d.Cuts = append(d.Cuts, record.TornTail{}) }},
		"a checkpoint":        {false, func(d *Disk) { d.Selected++ }},
		"a statement":         {false, func(d *Disk) { d.Statements = append(d.Statements, selection.Statement{}) }},
		"lost memory":         {false, func(d *Disk) { d.LostRAM = !d.LostRAM }},
		"another start":       {false, func(d *Disk) { d.Lifetimes = d.Lifetimes[1:] }},
	} {
		d := was
		d.Journals, d.Lifetimes = slices.Clone(was.Journals), slices.Clone(was.Lifetimes)
		for i := range d.Journals {
			d.Journals[i].Frames = slices.Clone(d.Journals[i].Frames)
		}
		if c.change(&d); d.OnlyGrew(was) != c.grew {
			t.Errorf("%s: %t", name, !c.grew)
		}
	}
}
