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

// A checkpoint that A made over real nodes while it went on, with the view that A had there:
// writes of C, a write of A's own and a transaction, then the checkpoint, then all three again
// under the same authority. The recovery proves it inside that authority with A's very view, and
// begins from the same images as one without it (part 10 of the transactions, item 7, 5f).
func TestTheCapturedViewInsideAnAuthorityIsProven(t *testing.T) {
	w := newPowerWorld(t, 631, vfs.Lose)
	look5cOn(w)
	if !w.begin() {
		t.Fatal("dark")
	}
	var shown []storage.Snapshot
	var at record.MixedClosureCheckpoint
	for turn, names := range [][2]string{{"five", "own"}, {"four", "last"}} {
		if _, effect := w.toldC(w.asksOfC(names[0])); !effect {
			t.Fatalf("turn %d: C's client was not answered", turn)
		}
		if !w.work(turn + 1) {
			t.Fatalf("turn %d: no transaction", turn)
		}
		if err := w.published(w.asks(names[1]), names[1]); err != nil {
			t.Fatalf("turn %d: A's own write: %v", turn, err)
		}
		if turn > 0 {
			break
		}
		view := w.closure().view
		state, err := view.CheckpointState(t.Context(), *view.Frontiers().Visible)
		if err != nil {
			t.Fatal(err)
		}
		shown = state.Versions[0].Images
		old, ended := w.authority, w.ended // what the disks have here, as if A and B died now
		w.authority.RegistryRevision++
		w.authority.ManifestVersion++
		w.authority.Volumes = slices.Clone(old.Volumes)
		w.authority.Volumes[0].Epoch++
		w.ended = append(slices.Clone(ended), w.nodes[roleA].launch, w.nodes[roleB].launch)
		in := w.mixedInput()
		w.authority, w.ended = old, ended
		r, err := origintxn.Recover(in)
		if err != nil {
			t.Fatalf("the history up to here: %v", err)
		}
		v := journalView(t, w.authority, in)
		at, err = mixed.CaptureMixed(v, mixed.Meta{Checkpoint: record.UUID{1},
			Baseline: record.ArtifactRef{Name: "baseline", Length: 1, SHA256: record.Hash{0xb0}, ChunkSize: record.ClosureChunkSize, ChunkRoot: record.Hash{0xb1}},
			Catalog:  record.Hash{0xc0}, Payload: record.Hash{0xd0}, Ledgers: record.Hash{0xe0}}, r.CheckpointFacts(v.Cut))
		if err != nil {
			t.Fatalf("the capture: %v", err)
		}
	}
	first := w.lineage[len(w.lineage)-1]
	w.cut(true)
	in := w.mixedInput()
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
	recovery.Evidence.Checkpoint, recovery.Captured = &at, shown
	if _, err := fsservice.RecoverTransactions(t.Context(), recovery); err == nil {
		t.Fatal("taken without the option")
	}
	recovery.Evidence.CheckpointInside = true
	got, err := fsservice.RecoverTransactions(t.Context(), recovery)
	if err != nil {
		t.Fatalf("A's own view is refused: %v", err)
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
