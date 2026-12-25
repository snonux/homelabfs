package logicalview_test

import (
	"context"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/logicalview"
)

// descender answers for every predecessor that the view asks it about.
type descender struct {
	verifierFunc
	asked []*record.SelectedRef
	err   error
}

func (d *descender) Descends(_ context.Context, visible, _ *record.SelectedRef) error {
	d.asked = append(d.asked, visible)
	return d.err
}

// The view asks its Descender about a predecessor above its own cut only, and stages on
// nothing that the Descender refuses or that it was not asked about.
func TestAPredecessorAboveTheCutNeedsADescender(t *testing.T) {
	config, root, file := viewConfig(t)
	d := &descender{verifierFunc: func(ctx context.Context, _ logicalview.Check) error { return ctx.Err() }}
	config.Verifier = d
	view, err := logicalview.New(t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	f := &viewFixture{config: config, view: view, root: root, file: file}
	first := f.stage(t, 50, []byte("one"))
	e := f.selectStage(t, first)
	if err := view.Publish(t.Context(), e); err != nil {
		t.Fatal(err)
	}
	cut := e.Selected
	stage := func(serial uint64, edit func(*record.SelectedRef)) error {
		g := f.stage(t, 51, []byte("two"))
		above := cut
		above.Slot.Serial = serial
		above.Certificate.SHA256[0] ^= 1
		if edit != nil {
			edit(&above)
		}
		g.Previous, g.Slot.Serial = &above, above.Slot.Serial+1
		_, err := view.Stage(t.Context(), g)
		return err
	}
	requireError(t, stage(1, nil), fsapi.Stale) // another certificate at the cut itself
	requireError(t, stage(4, func(c *record.SelectedRef) { c.Slot.Authority[0]++ }), fsapi.Stale)
	requireError(t, stage(4, func(c *record.SelectedRef) { c.Slot.Sequencer.Node = uid(21) }), fsapi.Stale)
	if len(d.asked) != 0 {
		t.Fatalf("asked %d times", len(d.asked))
	}
	d.err = fsapi.Unavailable
	requireError(t, stage(4, nil), fsapi.Unavailable)
	d.err = nil
	if err := stage(4, nil); err != nil {
		t.Fatal(err)
	}
	if len(d.asked) != 2 || *d.asked[0] != cut || *d.asked[1] != cut {
		t.Fatalf("asked with %v", d.asked)
	}

	plain := newViewFixture(t) // its verifier is no Descender
	g := plain.stage(t, 50, []byte("one"))
	g.Previous, g.Slot.Serial = &cut, 2
	if _, err := plain.view.Stage(t.Context(), g); err == nil {
		t.Fatal("staged without a Descender")
	}
}
