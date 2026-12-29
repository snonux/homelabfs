package baseline

import (
	"bytes"
	"errors"
	"runtime"
	"testing"

	"git.buetow.org/homelabfs/internal/checkpoint/closurestore"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/storage"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Head takes the header that Decode takes, and refuses what is not it.
func TestHeadIsTheHeaderOfDecode(t *testing.T) {
	raw, m := made(t)
	length := uint64(len(raw))
	if end, err := Head(m, raw[:HeadSize], length); err != nil || end {
		t.Fatalf("%v %v", end, err)
	}
	for at := range HeadSize {
		bad := bytes.Clone(raw[:HeadSize])
		bad[at] ^= 1
		if _, err := Head(m, bad, length); !errors.Is(err, ErrInvalid) {
			t.Fatalf("byte %d changed: %v", at, err)
		}
	}
	for _, n := range []uint64{0, length - 1, length + 1} {
		if _, err := Head(m, raw[:HeadSize], n); !errors.Is(err, ErrInvalid) {
			t.Fatalf("length %d: %v", n, err)
		}
	}
	if _, err := Head(m, raw[:HeadSize-1], length); !errors.Is(err, ErrInvalid) {
		t.Fatalf("a short head: %v", err)
	}
	m.Volumes = nil
	if _, err := Head(m, raw[:HeadSize], length); err == nil {
		t.Fatal("a manifest without a volume")
	}
}

// published puts a baseline with payload bytes of one file on a real disk.
func published(t *testing.T, payload int) (*vfs.OS, record.ClosureCheckpoint) {
	t.Helper()
	a, state := testAuthority(), testState(t)
	s := &state.Versions[0].Images[0]
	data := bytes.Repeat([]byte{7}, payload)
	s.Data[0], s.Image.Payloads[0].Size, s.Image.Payloads[0].SHA256 = data, int64(payload), storage.PayloadDigest(data)
	for i, o := range s.Image.Objects {
		if o.Descriptor.Object == s.Image.Payloads[0].Object {
			s.Image.Objects[i].Attr.Size = int64(payload)
		}
	}
	m, raw := largeManifest(t, a, state)
	disk, err := vfs.NewOS(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = disk.Close() })
	store, err := closurestore.Open(t.Context(), disk, a.Cluster, a.Closure)
	if err != nil {
		t.Fatal(err)
	}
	if m.Baseline, err = store.Put(t.Context(), raw); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Publish(t.Context(), m, nil); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	return disk, m
}

func largeManifest(t *testing.T, a record.NormalAuthority, state logicalview.RecoveryState) (record.ClosureCheckpoint, []byte) {
	t.Helper()
	b, err := New(a, state)
	if err != nil {
		t.Fatal(err)
	}
	raw, s, err := b.Encode()
	if err != nil {
		t.Fatal(err)
	}
	kind := func(k uint16) record.NormalRef { r := b.Cut.Certificate; r.Kind = k; return r }
	last := b.Cut.Certificate
	m := record.ClosureCheckpoint{Checkpoint: id(200), Cluster: a.Cluster, Closure: a.Closure, Authority: b.Cut.Slot.Authority, Cut: b.Cut,
		Volumes: []record.VolumeCut{{Volume: b.Volume, Generation: b.Generation, Cut: b.Cut}}, Sources: []record.SourceCut{{Stream: last.Stream, Anchor: 1, Through: last.Sequence, Last: &last}},
		IssuedThrough: b.Cut.Slot.Serial, Catalog: s.Catalog, Payload: s.Payload, Ledgers: s.Ledgers}
	for serial := uint64(1); serial <= b.Cut.Slot.Serial; serial++ {
		m.Slots = append(m.Slots, record.SlotMapping{Serial: serial, Selection: kind(record.NormalSelectionKind), Grant: kind(record.NormalGrantKind), Fragment: kind(record.NormalFragmentKind), Choice: kind(record.NormalChoiceKind)})
	}
	return m, raw
}

// What a look at the current checkpoint costs in memory (Takeover part 18, "What a look
// costs"). Read whole and decoded, a baseline is there twice at the end. Checked in parts, all
// that is ever taken is one part and the manifest, which does not grow with the baseline.
func TestLookAtALargeBaselineIsBounded(t *testing.T) {
	const payload = 64 << 20
	disk, m := published(t, payload)
	var start, end runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&start)
	_, head, err := closurestore.CheckCurrent(t.Context(), disk, m.Cluster, m.Closure, HeadSize)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Head(m, head, m.Baseline.Length); err != nil {
		t.Fatal(err)
	}
	runtime.ReadMemStats(&end)
	parts := end.TotalAlloc - start.TotalAlloc

	runtime.GC()
	runtime.ReadMemStats(&start)
	_, raw, err := closurestore.ReadCurrent(t.Context(), disk, m.Cluster, m.Closure)
	if err != nil {
		t.Fatal(err)
	}
	b, err := Decode(m, raw)
	if err != nil {
		t.Fatal(err)
	}
	runtime.GC()
	runtime.ReadMemStats(&end)
	whole := end.HeapAlloc - start.HeapAlloc
	runtime.KeepAlive(raw)
	runtime.KeepAlive(b)
	t.Logf("baseline of %d bytes: in parts %d bytes taken in all, whole %d bytes held at the end", m.Baseline.Length, parts, whole)
	if parts > 6<<20 {
		t.Fatalf("a look in parts took %d bytes", parts)
	}
	if whole < 2*payload {
		t.Fatalf("a baseline read whole and decoded holds %d bytes only: part 18 says twice its size", whole)
	}
}
