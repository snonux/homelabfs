package normalnode

// How often each step from S5 to V1 reads and decodes the frames of a node (task ad5; docs/spec/Takeover/13-building-the-messages.md,
// "What a report takes"). The volume is closed all that time.

import (
	"cmp"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/workstats"
)

// readsOfAsk is what one ask did at one node, for each frame on its disk.
type readsOfAsk struct{ reads, decodes float64 }

func (x *choosing) counted(name string, i int, frames float64, ask func() error) (out readsOfAsk) {
	x.t.Helper()
	before := workstats.Read()
	if err := ask(); err != nil {
		x.t.Fatalf("%s at node %d: %v", name, i, err)
	}
	did := workstats.Read().Sub(before)
	out = readsOfAsk{float64(did.FramesRead) / frames, float64(did.FramesDecoded) / frames}
	x.t.Logf("%-24s node %d: %4.0f frames with the copies, each read %4.1f times and decoded %4.1f times", name, i, frames, out.reads, out.decodes)
	return out
}

// One ask reads each frame three times: to verify the journal, for the facts of the look, and for the survey. It decodes it at each of
// these, and for two seals: its own report over its disk, and both reports over what the two nodes share. A fragment, one frame of eight here,
// counts twice, as its grant is decoded too.
func TestHowOftenAStepReadsAFrame(t *testing.T) {
	w := newLastWorld(t, 971)
	w.whole = true
	w.overwrites(40, 12)
	_ = w.p.closeStore()
	w.grow(200)
	b, c := w.reported()
	x, ok := w.chooses(b, c, 1)
	if !ok {
		t.Fatal("nothing was selected")
	}
	var frames [2]float64
	for i := range frames {
		d, err := x.at(i).read(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		for _, j := range d.disk.Journals {
			frames[i] += float64(len(j.Frames))
		}
	}
	// To choose, a node looks at the grants once more, and builds the view.
	decodes := map[string]float64{"L1 and L2": 7.5, "M3": 7.5, "M4": 7.5}
	each := func(name string, ask func(i int) error) {
		t.Helper()
		for i := range 2 {
			did := x.counted(name, i, frames[i], func() error { return ask(i) })
			if most := decodes[name]; did.reads > 3.1 || did.decodes > cmp.Or(most, 5.8) {
				t.Errorf("%s at node %d reads a frame %.1f times and decodes it %.1f times", name, i, did.reads, did.decodes)
			}
		}
	}
	each("S5", func(i int) error {
		says, err := x.at(i).seals.said(t.Context(), x.self(x.nodes[1-i]).Incarnation)
		if err == nil {
			_, err = x.at(i).surveyOf(t.Context(), says)
		}
		return err
	})
	for _, s := range []struct {
		name string
		what uint8
	}{{"L1 and L2", record.ReportSelect}, {"L1 again", record.ReportSelect}, {"M3", record.ReportRecover}, {"M4", record.ReportView}} {
		each(s.name, func(i int) error {
			says, err := x.says(s.what, i)
			if s.name == "L1 again" && i == 1 {
				x.q.Agreed = &says
			}
			return err
		})
	}
	y := x.installing()
	y.manifests()
	each("I2", func(i int) error { _, err := y.install(record.ReportManifest, i); return err })
	each("I3", func(i int) error { _, err := y.install(record.ReportStored, i); return err })
	z := y.activating()
	each("I4", func(i int) error {
		_, err := z.courier().Install(t.Context(), record.ReportStored, z.self(z.nodes[i]), z.q.Install)
		return err
	})
	each("I5", func(i int) error { _, err := z.active(record.ReportActivated, i); return err })
	each("V1", func(i int) error { _, err := z.active(record.ReportServe, i); return err })
}
