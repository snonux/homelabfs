package tornwitness

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/checkpoint/closurestore"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
)

// Review of hb5-torn-earlier (REVIEW-hb5-torn.md on hb5-review-torn). A test that is
// red names its finding; it is green once that is cured.

// clearCuts are the lengths at which the last frame of the peer's journal, cut there,
// leaves the answer clear and is not listed as cut, with its place and its kind.
func clearCuts(t *testing.T, raw []byte) (out []int) {
	t.Helper()
	peer := streamBy(11, 21)
	for size := range raw {
		d := newDisk(t)
		d.copyOf("origin-v3", peer, 3)
		d.put(fileOf("origin-v3", peer, frameName(4)), raw[:size])
		r, err := d.scan(nil)
		if err != nil {
			t.Fatalf("%d bytes: %v", size, err)
		}
		told := CutRecord{Journal: StreamText(peer), Sequence: 4, Kind: "too short to show the kind"}
		if size >= 14 {
			told.Kind = record.NormalKindName(binary.BigEndian.Uint16(raw[12:]))
		}
		if r.Clear() && !slices.Equal(r.Cut, []CutRecord{told}) {
			out = append(out, size)
		}
	}
	return out
}

// Claims b and d: a cut frame whose kind is on the disk, and that is of a kind that names
// frames of other streams, passes in silence if it was cut before the name. It was never
// durable, so it does not refuse (F7): the witness and the plan list it.
func TestReviewHb5CutRecordSaysThatItWasCut(t *testing.T) {
	peer := streamBy(11, 21)
	ref := record.NormalRef{Stream: torn, Sequence: asked, Creator: record.Launch{Node: torn.Origin, Incarnation: id(91)}, Kind: record.NormalChoiceKind, SHA256: record.Hash{1}}
	grant := record.NormalRef{Stream: peer, Sequence: 2, Creator: record.Launch{Node: peer.Origin, Incarnation: id(91)}, Kind: record.NormalGrantKind, SHA256: record.Hash{2}}
	launch := record.Launch{Node: peer.Origin, Incarnation: id(91)}
	const kindTo = 14 // the envelope up to the record kind
	for name, raw := range map[string][]byte{
		"b, coverage": encode(t, peer, 4, record.NormalFrontier{Stream: torn, Received: asked, Durable: asked}),
		"d, acceptance": encode(t, peer, 4, record.MemoryAcceptance{Grant: grant, Slot: record.OrderedSlot{Authority: record.Hash{3}, Sequencer: launch, Serial: 1},
			Origin: torn, Recipient: launch, Phase: 2, Target: ref, DurableThrough: asked, Dependencies: []record.NormalRef{ref}}),
	} {
		cuts := clearCuts(t, raw)
		silent := 0
		for _, size := range cuts {
			if size >= kindTo {
				silent++
			}
		}
		if silent > 0 {
			t.Errorf("%s: %d of %d cuts that still show the record kind leave a clear answer without a word, up to %d bytes", name, silent, len(raw)-kindTo, cuts[len(cuts)-1])
		}
	}
}

// Claim a: an anchor whose first frame lies behind the cut one says that this node had
// that frame, and let it go.
func TestReviewHb5AnchorPastTheCutFrame(t *testing.T) {
	peer := streamBy(11, 21)
	for name, c := range map[string]struct {
		basis uint8
		kind  uint16
	}{"release": {segment.AnchorRelease, record.NormalSourceReleaseKind}, "resync": {segment.AnchorResync, record.NormalReplicaPolicyKind}} {
		for first, want := range map[uint64]bool{asked: true, asked + 1: false, asked + 3: false} {
			raw, err := segment.EncodeOriginAnchor(segment.OriginAnchor{Index: 1, First: first, Basis: c.basis, LastHash: record.Hash{4}, Checkpoint: record.Hash{5},
				Ref: record.NormalRef{Stream: peer, Sequence: 4, Creator: record.Launch{Node: peer.Origin, Incarnation: id(91)}, Kind: c.kind, SHA256: record.Hash{6}}})
			if err != nil {
				t.Fatal(err)
			}
			d := newDisk(t)
			d.put(fileOf("replica-v3", torn, segment.OriginAnchorName(1)), raw)
			if r, err := d.scan(nil); err != nil || r.Clear() != want {
				t.Errorf("%s anchor, first frame %d of the copy, cut frame %d: clear %v, want %v (%v)", name, first, asked, r.Clear(), want, err)
			}
		}
	}
}

// goldenManifest is the committed vector of a closure checkpoint.
func goldenManifest(t *testing.T) ([]byte, record.ClosureCheckpoint) {
	t.Helper()
	text, err := os.ReadFile(filepath.Join("..", "..", "journal", "record", "testdata", "normal3_closure_checkpoint.hex"))
	if err != nil {
		t.Fatal(err)
	}
	raw, err := hex.DecodeString(strings.Join(strings.Fields(string(text)), ""))
	if err != nil {
		t.Fatal(err)
	}
	m, err := record.DecodeClosureCheckpoint(raw)
	if err != nil {
		t.Fatal(err)
	}
	return raw, m
}

// Claim c: a manifest that was cut in its spool file. Its SourceCut has the anchor, not
// the end, behind the stream, and opaque takes the anchor for the frame that is named.
func TestReviewHb5CutManifest(t *testing.T) {
	raw, m := goldenManifest(t)
	for _, cut := range m.Sources {
		q := Question{Stream: cut.Stream, Sequence: cut.Through}
		at := strings.Index(string(raw), string(streamBytes(cut.Stream))+string(make([]byte, 7))+"\x01"+string(make([]byte, 7))+string(rune(cut.Through)))
		if at < 0 {
			t.Fatal("no source cut in the vector")
		}
		has := at + streamSize + 16 // the stream, the anchor and the end are there
		silent, last := 0, 0
		for size := has; size <= len(raw); size++ {
			d := newDisk(t)
			d.put("closure-v3/a/b/tmp-00", raw[:size])
			r, err := Scan(t.Context(), d.Simulator, q, nil)
			if err != nil {
				t.Fatal(err)
			}
			if r.Clear() {
				silent, last = silent+1, size
			}
		}
		if silent > 0 {
			t.Errorf("a cut manifest that shows Through = %d (bytes %d on) is clear for that frame at %d lengths, up to %d of %d bytes", cut.Through, has, silent, last, len(raw))
		}
	}
	// Under its final name a cut one is no answer.
	d := newDisk(t)
	d.put("closure-v3/a/b/manifest-00", raw[:len(raw)/2])
	if r, err := d.scan(nil); err == nil {
		t.Errorf("a cut manifest under its final name: %+v", r)
	}
}

// reviewPointer is the file CURRENT of a store, as closurestore writes it.
func reviewPointer(m record.ClosureCheckpoint, digest record.Hash, length uint64) []byte {
	b := []byte("HFSNCURR")
	b = binary.BigEndian.AppendUint32(b, 1)
	b = binary.BigEndian.AppendUint32(b, 0)
	b = append(append(append(b, m.Cluster[:]...), m.Closure[:]...), digest[:]...)
	b = binary.BigEndian.AppendUint64(b, length)
	sum := sha256.Sum256(b)
	return append(b, sum[:]...)
}

// The store says which manifest is the current one. If that file is gone, what the
// checkpoint covered is not known. The cut rule for copies refuses then (branch
// 9d5-6c5b-6, condition 6), and so must the scan.
func TestReviewHb5CurrentManifestGone(t *testing.T) {
	raw, m := goldenManifest(t)
	d := newDisk(t)
	store, err := closurestore.Open(t.Context(), d.Simulator, m.Cluster, m.Closure)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	dir := closurestore.Root + "/" + m.Cluster.String() + "/" + m.Closure.String()
	d.want("a store without a checkpoint", true, nil)
	digest, err := record.ClosureCheckpointDigest(m)
	if err != nil {
		t.Fatal(err)
	}
	d.put(dir+"/CURRENT", reviewPointer(m, digest, uint64(len(raw))))
	if _, _, err := closurestore.ReadCurrent(t.Context(), d.Simulator, m.Cluster, m.Closure); err == nil || !strings.Contains(err.Error(), "is missing") {
		t.Fatalf("the store's own reader: %v", err)
	}
	if r, err := d.scan(nil); err == nil {
		t.Errorf("CURRENT names a manifest that is gone, and the answer is clear %v", r.Clear())
	}
}

// After one repair a later cut of the same journal can never be set aside: the note of the
// first has the journal as text. A refusal too many.
func TestReviewHb5SecondRepairOfAJournal(t *testing.T) {
	d := newDisk(t)
	d.copyOf("origin-v3", torn, asked-1)
	dir := segment.TornEvidenceDirectory(torn)
	d.put(dir+"/s00000000000000000003.ab.partial", plainFrame(t, torn, 3)[:150])
	d.put(dir+"/s00000000000000000003.ab.0123.json", []byte(StreamText(torn)))
	d.put(fileOf("origin-v3", torn, frameName(asked)), plainFrame(t, torn, asked)[:150])
	end, err := segment.FindOwnCutEnd(t.Context(), d.Simulator, torn, segment.OriginLimits{})
	if err != nil || end == nil {
		t.Fatalf("%+v, %v", end, err)
	}
	d.want("frame 3 was repaired before, frame 6 is cut now", true, end)
}
