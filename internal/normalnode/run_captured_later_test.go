package normalnode

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"testing"

	mixed "git.buetow.org/homelabfs/internal/checkpoint/closure"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/fsservice"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/storage"
	"git.buetow.org/homelabfs/internal/vfs"
)

// The captured view of a second authority, over real nodes: writes of C, a write of A's own
// and a transaction under the first one, and all three again under the second. The view of
// the second A began from a replay of the first three and published the others itself, and
// its checkpoint is proven with that very view (part 10 of the transactions, item 7, 5c).
func TestTheCapturedViewOfASecondAuthorityIsProven(t *testing.T) {
	w := newPowerWorld(t, 621, vfs.Lose)
	var shown []storage.Snapshot
	var in origintxn.RecoverInput
	for life, names := range [][2]string{{"five", "own"}, {"four", "last"}} {
		look5cOn(w)
		if !w.begin() {
			t.Fatalf("life %d: dark", life)
		}
		if _, effect := w.toldC(w.asksOfC(names[0])); !effect {
			t.Fatalf("life %d: C's client was not answered", life)
		}
		if !w.work(life + 1) {
			t.Fatalf("life %d: no transaction", life)
		}
		if err := w.published(w.asks(names[1]), names[1]); err != nil {
			t.Fatalf("life %d: A's own write: %v", life, err)
		}
		view := w.closure().view
		state, err := view.CheckpointState(t.Context(), *view.Frontiers().Visible)
		if err != nil {
			t.Fatal(err)
		}
		shown = state.Versions[0].Images
		w.cut(true)
	}
	in = w.mixedInput()
	first, second := in.Predecessors[0], in.Predecessors[1]
	r, err := origintxn.Recover(in)
	if err != nil {
		t.Fatal(err)
	}
	var planned []int
	for _, e := range r.Effects() {
		planned = append(planned, e.PlannedAt())
	}
	if !slices.Equal(planned, []int{0, 0, 0, 1, 1, 1}) || len(r.OwnWrites()) != 2 || len(r.OthersWrites()) != 2 {
		t.Fatalf("the effects are of authorities %v, own %d, others %d", planned, len(r.OwnWrites()), len(r.OthersWrites()))
	}
	last := in
	last.Journals = nil // of the second authority alone
	for _, j := range in.Journals {
		j.Frames = slices.DeleteFunc(slices.Clone(j.Frames), func(raw []byte) bool {
			ref, err := record.NormalReference(raw)
			return err != nil || ref.Stream.Epoch != second.Volumes[0].Epoch
		})
		last.Journals = append(last.Journals, j)
	}
	v := journalView(t, second, last)
	c, err := mixed.CaptureMixed(v, mixed.Meta{Checkpoint: record.UUID{1},
		Baseline: record.ArtifactRef{Name: "baseline", Length: 1, SHA256: record.Hash{0xb0}, ChunkSize: record.ClosureChunkSize, ChunkRoot: record.Hash{0xb1}},
		Catalog:  record.Hash{0xc0}, Payload: record.Hash{0xd0}, Ledgers: record.Hash{0xe0}}, r.CheckpointFacts(v.Cut))
	if err != nil {
		t.Fatalf("the capture: %v", err)
	}
	a := w.nodes[roleA].r.roles
	image, limits, _, err := a.captured(t.Context(), first)
	if err != nil {
		t.Fatal(err)
	}
	recovery := fsservice.TransactionRecovery{Evidence: in, Images: []storage.Snapshot{image}, Limits: limits, MaxBytes: a.cfg.Limits.WithDefaults().MaxSnapshotBytes,
		Retain: func(context.Context, []origintxn.Equivalent) error { return nil }}
	want, err := fsservice.RecoverTransactions(t.Context(), recovery)
	if err != nil {
		t.Fatal(err)
	}
	recovery.Evidence.Checkpoint, recovery.Captured = &c, shown
	got, err := fsservice.RecoverTransactions(t.Context(), recovery)
	if err != nil {
		t.Fatalf("the second A's own view is refused: %v", err)
	}
	if !reflect.DeepEqual(got.Images(), want.Images()) {
		t.Fatal("with the captured view the successor begins from other images")
	}
	for i := range shown[0].Image.Receipts {
		bad := slices.Clone(shown)
		bad[0].Image = storage.CopyImage(shown[0].Image)
		bad[0].Image.Receipts[i].SHA256[0] ^= 1
		recovery.Captured = bad
		if _, err := fsservice.RecoverTransactions(t.Context(), recovery); !errors.Is(err, fsapi.Stale) {
			t.Fatalf("receipt %d of the view is changed: %v", i, err)
		}
	}
}
