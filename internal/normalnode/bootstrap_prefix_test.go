package normalnode

import (
	"context"
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/fsservice"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/storage"
)

// Check the first publication over its real predecessor. Advancing
// one checkpoint source through either early phase must make the pair
// inconsistent, even when the choice and certificate are still later.
func TestBootstrapEarlyPositions(t *testing.T) {
	_, r, in := bootstrapFixture(t, 6488)
	var m record.ClosureCheckpoint
	var before storage.Image
	in.CheckPublished = func(root record.ClosureCheckpoint, _ logicalview.RetiredClaims) (logicalview.CheckPublication, error) {
		m = root
		return func(_ context.Context, image storage.Image, _ logicalview.Claim) error {
			before = storage.CopyImage(image)
			return context.Canceled
		}, nil
	}
	if s, _, err := r.RestoreInstalled(t.Context(), in); s != nil || !errors.Is(err, context.Canceled) {
		t.Fatal("needed the predecessor image", err)
	}
	c := in.Published.Claims[0]
	check := func(root record.ClosureCheckpoint) error {
		verify, err := fsservice.CheckReplicaPublications(root, nil, in.View.Authority, in.Frames)
		if err != nil {
			t.Fatal(err)
		}
		return verify(t.Context(), storage.CopyImage(before), c)
	}
	if err := check(m); err != nil {
		t.Fatal("valid publication", err)
	}
	sel := reviewBootstrapRecord(t, in.Frames, c.Evidence.Selected.Certificate).Payload.(record.SlotSelection)
	choice := reviewBootstrapRecord(t, in.Frames, sel.Choice).Payload.(record.OriginChoice)
	if len(choice.Fragment) != 1 || choice.Prepared == nil {
		t.Fatal("expected one fragment and PREPARED_ACCEPT")
	}
	for name, ref := range map[string]record.NormalRef{"fragment": choice.Fragment[0], "prepared": *choice.Prepared} {
		t.Run(name, func(t *testing.T) {
			root := m
			root.Sources = nil
			for _, source := range m.Sources {
				if source.Stream != ref.Stream {
					root.Sources = append(root.Sources, source)
				}
			}
			root.Sources = append(root.Sources, record.SourceCut{Stream: ref.Stream, Anchor: 1, Through: ref.Sequence, Last: &ref})
			if err := check(root); err == nil {
				t.Fatalf("restored a %s in the checkpoint prefix", name)
			}
		})
	}
}
