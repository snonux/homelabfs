package restore

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/checkpoint/closure"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/replication/simtest"
	"git.buetow.org/homelabfs/internal/vfs"
)

func review9b5View(t *testing.T, w *simtest.World) closure.View {
	t.Helper()
	v := closure.View{Authority: w.Authority, Cut: *w.A.Store.Frontiers().Selected}
	v.Streams = []closure.Stream{{Stream: w.Stream(simtest.NodeA), Anchor: 1, Frames: w.A.Ledger.Frames()[:w.A.Ledger.Durable()]}}
	for _, n := range []simtest.Node{simtest.NodeC, simtest.NodeD, simtest.NodeE} {
		s := closure.Stream{Stream: w.Stream(n), Anchor: 1}
		cursor, err := w.O[n].Source.Cursor(w.Ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		for {
			raw, _, err := cursor.Next(w.Ctx)
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				t.Fatal(err)
			}
			s.Frames = append(s.Frames, raw)
		}
		v.Streams = append(v.Streams, s)
	}
	return v
}

func review9b5Journal(t *testing.T, v closure.View) segment.Backend {
	t.Helper()
	dir := t.TempDir()
	disk, err := vfs.NewOS(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range v.Streams {
		if err := os.MkdirAll(filepath.Join(dir, segment.OriginDirectory(s.Stream)), 0700); err != nil {
			t.Fatal(err)
		}
		src, err := segment.OpenOriginSource(t.Context(), disk, s.Stream, segment.Limits{})
		if err != nil {
			t.Fatal(err)
		}
		for _, raw := range s.Frames {
			if _, err := src.Append(t.Context(), raw); err != nil {
				t.Fatal(err)
			}
		}
	}
	return disk
}

func review9b5Prefix(t *testing.T, data string, meta closure.Meta) (*simtest.World, record.ClosureCheckpoint) {
	t.Helper()
	w := simtest.New(t, 461)
	w.Submit(simtest.NodeC, "a", simtest.Intent{Kind: "write", Name: "f", Data: []byte("ab")})
	w.Run()
	w.Submit(simtest.NodeD, "b", simtest.Intent{Kind: "write", Name: "f", Data: []byte(data)})
	w.Run()
	prior, err := closure.Capture(review9b5View(t, w), meta)
	if err != nil {
		t.Fatal(err)
	}
	return w, prior
}

// A continuation previously accepted by serial alone can still pass the
// manifest check. The restored journal must bind slot three to the exact
// certificate at slot two even if slot four links correctly to slot three.
func TestReview9b5RestoredContinuation(t *testing.T) {
	meta := closure.Meta{Checkpoint: id(1), Catalog: hash(1), Payload: hash(2), Ledgers: hash(3),
		Baseline: record.ArtifactRef{Name: "baseline", Length: 5 << 20, SHA256: hash(4), ChunkSize: record.ClosureChunkSize, ChunkRoot: hash(5)}}
	w, prior := review9b5Prefix(t, "cd", meta)
	_, other := review9b5Prefix(t, "ef", meta)
	if prior.Cut.Slot != other.Cut.Slot || prior.Cut.Certificate == other.Cut.Certificate {
		t.Fatal("expected distinct certificates at the second slot")
	}
	for _, key := range []string{"c", "d"} {
		w.Submit(simtest.NodeC, key, simtest.Intent{Kind: "write", Name: "f", Data: []byte(key)})
		w.Run()
	}
	v := review9b5View(t, w)
	meta.Checkpoint = id(2)
	meta.Predecessor = &prior
	next, err := closure.Capture(v, meta)
	if err != nil {
		t.Fatal(err)
	}
	if len(next.Slots) != 2 || next.Slots[0].Serial != 3 {
		t.Fatal("need a two-slot continuation")
	}
	meta.Predecessor = &other
	_, err = closure.Capture(v, meta)
	var refusal *closure.Refusal
	if !errors.As(err, &refusal) || refusal.Rule != closure.RuleFrames {
		t.Fatalf("capture of mismatched prefix: %v", err)
	}
	disk := review9b5Journal(t, v)
	for _, pred := range []*record.ClosureCheckpoint{&prior, &other} {
		d, err := record.ClosureCheckpointDigest(*pred)
		if err != nil {
			t.Fatal(err)
		}
		next.Predecessor = &d
		review9b5Restore(t, v, disk, next, pred, pred == &prior)
	}
}

func review9b5Restore(t *testing.T, v closure.View, disk segment.Backend, next record.ClosureCheckpoint, pred *record.ClosureCheckpoint, valid bool) {
	t.Helper()
	raw, err := record.EncodeClosureCheckpoint(next)
	if err != nil {
		t.Fatal(err)
	}
	digest, err := record.ClosureCheckpointDigest(next)
	if err != nil {
		t.Fatal(err)
	}
	in := Input{Checkpoint: raw, CheckpointInputs: closure.Inputs{Authority: v.Authority, Predecessor: pred},
		Journals: map[record.UUID]segment.Backend{id(7): disk}}
	in.Cut.Authority = next.Authority
	in.Cut.Checkpoint = &digest
	if _, err := closure.VerifyObject(raw, digest, in.CheckpointInputs); err != nil {
		t.Fatal(err)
	}
	_, err = verifyHistory(t.Context(), in, []record.UUID{id(7)})
	if valid {
		if err != nil {
			t.Fatal(err)
		}
		return
	}
	requireReason(t, err, ReasonCheckpoint)
	if !strings.Contains(err.Error(), "(frames): slot 3 ") {
		t.Fatalf("wrong rejection: %v", err)
	}
}
