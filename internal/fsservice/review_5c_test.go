package fsservice

import (
	"errors"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/checkpoint/closure"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/storage"
)

// Review of slice 5c, B1: an offered image is taken only if it is the recovered
// state, including receipts after the epoch change.

func look5cRef(origin byte, seq uint64, kind uint16) record.NormalRef {
	var stream record.OriginStream
	stream.Origin[0], stream.Cluster[0], stream.Volume[0] = origin, 0xc1, 0xf1
	stream.Generation[0], stream.Configuration[0], stream.Journal[0] = 0x22, 0x33, origin
	stream.Epoch = 1
	var creator record.Launch
	creator.Node[0], creator.Incarnation[0] = origin, origin+0x40
	var sum record.Hash
	sum[0] = origin
	return record.NormalRef{Stream: stream, Sequence: seq, Creator: creator, Kind: kind, SHA256: sum}
}

func look5cCheckpoint(history record.Hash) record.MixedClosureCheckpoint {
	sel := look5cRef(0x0a, 2, record.NormalSelectionKind)
	grant := look5cRef(0x0a, 1, record.TxnSessionKind)
	frag := look5cRef(0x0c, 1, record.NormalFragmentKind)
	choice := look5cRef(0x0c, 2, record.NormalChoiceKind)
	cut := record.SelectedRef{Slot: record.OrderedSlot{Authority: record.Hash{0xaa}, Sequencer: sel.Creator, Serial: 1}, Certificate: sel}
	m := record.ClosureCheckpoint{
		Checkpoint: record.UUID{1}, Cluster: record.UUID{0xc1}, Closure: record.UUID{0xc2}, Authority: record.Hash{0xaa},
		Cut: cut, Volumes: []record.VolumeCut{{Volume: record.UUID{0xf1}, Generation: record.UUID{0x22}, Cut: cut}},
		Sources:       []record.SourceCut{{Stream: grant.Stream, Anchor: 1, Through: 2, Last: &sel}},
		Slots:         []record.SlotMapping{{Serial: 1, Selection: sel, Grant: grant, Fragment: frag, Choice: choice}},
		IssuedThrough: 1,
		Baseline:      record.ArtifactRef{Name: "baseline", Length: 1, SHA256: record.Hash{0xb0}, ChunkSize: record.ClosureChunkSize, ChunkRoot: record.Hash{0xb1}},
		Catalog:       record.Hash{0xc0}, Payload: record.Hash{0xd0}, Ledgers: record.Hash{0xe0},
	}
	return record.MixedClosureCheckpoint{Manifest: m, Mixed: record.MixedChain{Version: 1, Place: cut, History: history}}
}

func look5cRecovered(t *testing.T) (*TransactionHistory, TransactionRecovery, record.NormalAuthority) {
	t.Helper()
	f := openTx(t, nil, nil)
	if out := wait(t, f.Execute(f.move())); out.State != fsapi.Committed {
		t.Fatalf("the transaction: %+v", out)
	}
	f.idle()
	f.down()
	next, in := f.recovery(uid(6), uid(8))
	v := checkpointEvidence(t, f, &in)
	h, err := RecoverTransactions(t.Context(), in)
	if err != nil {
		t.Fatalf("recover: %v", err)
	}
	m := look5cCheckpoint(h.Baseline()).Manifest
	ck, err := closure.CaptureMixed(v, closure.Meta{Checkpoint: m.Checkpoint, Baseline: m.Baseline, Catalog: m.Catalog, Payload: m.Payload, Ledgers: m.Ledgers}, h.recovered.CheckpointFacts(v.Cut))
	if err != nil {
		t.Fatal(err)
	}
	in.Evidence.Checkpoint = &ck
	return h, in, next
}

// B1: the image the old authority showed, offered with a 5c checkpoint of this
// history, is the recovered state after the successor's epoch.
func TestLook5cAnOfferedImageOfTheRecoveredStateIsTaken(t *testing.T) {
	h, in, next := look5cRecovered(t)
	offered := h.Images()
	last := in.Evidence.Predecessors[len(in.Evidence.Predecessors)-1]
	for i := range offered {
		offered[i].Image.Position.Epoch = last.Volumes[i].Epoch
		offered[i].Image.Position.Generation = last.Volumes[i].Generation
		offered[i].Image.Position.Configuration = last.Volumes[i].Configuration
	}
	in.Offered = offered
	got, err := RecoverTransactions(t.Context(), in)
	if err != nil {
		t.Fatalf("the recovered state offered as the checkpoint image: %v (successor epoch %d, offered epoch %d, receipts got %d)",
			err, next.Volumes[0].Epoch, offered[0].Image.Position.Epoch, len(h.Images()[0].Image.Receipts))
	}
	if !sameReceipts(got.Images()[0].Image, h.Images()[0].Image) {
		t.Fatal("the taken image does not keep the recovered receipts")
	}
}

func sameReceipts(a, b storage.Image) bool {
	if len(a.Receipts) != len(b.Receipts) {
		return false
	}
	for i := range a.Receipts {
		if a.Receipts[i].Sequence != b.Receipts[i].Sequence || a.Receipts[i].ID != b.Receipts[i].ID {
			return false
		}
	}
	return true
}

// A checkpoint of another chain whose history digest was set to this recovery's
// baseline must still be refused: the digest alone is not the proof of the place.
func TestLook5cACheckpointOfAnotherManifestIsRefused(t *testing.T) {
	h, in, _ := look5cRecovered(t)
	ck := look5cCheckpoint(h.Baseline())
	in.Evidence.Checkpoint = &ck
	if _, err := RecoverTransactions(t.Context(), in); err == nil {
		t.Fatal("a checkpoint whose manifest is not this chain was taken as the recovery base")
	} else if !errors.Is(err, fsapi.Stale) && !errors.Is(err, fsapi.Unsupported) {
		t.Logf("refused, not as stale or unsupported: %v", err)
	}
}

// An offered image that is not the recovered state is refused (B1).
func TestLook5cAnOfferedImageThatIsNotTheRecoveredStateIsRefused(t *testing.T) {
	h, in, _ := look5cRecovered(t)
	offered := h.Images()
	last := in.Evidence.Predecessors[len(in.Evidence.Predecessors)-1]
	for i := range offered {
		offered[i].Image.Position.Epoch = last.Volumes[i].Epoch
	}
	if len(offered[0].Image.Objects) == 0 {
		t.Fatal("the recovered image has no object to change")
	}
	objs := slices.Clone(offered[0].Image.Objects)
	objs[0].LedgerRevision++
	offered[0].Image.Objects = objs
	in.Offered = offered
	if _, err := RecoverTransactions(t.Context(), in); !errors.Is(err, fsapi.Stale) {
		t.Fatalf("an offered image that is not the recovered state: %v", err)
	}
}
