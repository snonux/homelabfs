package snapshot

import (
	"bytes"
	"encoding/hex"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// Set HOMELABFS_UPDATE_GOLDEN=1 to rewrite testdata/*.hex after an
// intentional, spec-recorded layout change.
func golden(t *testing.T, name string, got []byte) {
	t.Helper()
	path := filepath.Join("testdata", name+".hex")
	if os.Getenv("HOMELABFS_UPDATE_GOLDEN") == "1" {
		if err := os.WriteFile(path, []byte(hex.EncodeToString(got)+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	want, err := hex.DecodeString(strings.TrimSpace(string(raw)))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(want, got) {
		t.Fatalf("%s: encoding differs from the golden vector\nwant %x\ngot  %x", name, want, got)
	}
}

func discard() BackupRelease {
	return BackupRelease{Closure: id(0xc2), Set: id(0x5e), Mode: ModeDiscard, Barrier: ref(0x0a, 7, BarrierKind),
		Released: []Floor{{Stream: stream(0x0a), Floor: 1}}, Approval: ptr(hash(0xab))}
}

func retire() BackupRelease {
	return BackupRelease{Closure: id(0xc2), Set: id(0x5e), Mode: ModeRetire, Barrier: ref(0x0a, 7, BarrierKind),
		Released: []Floor{{Stream: stream(0x0a), Floor: 1}}, Approval: ptr(hash(0xab)), Previous: ptr(ref(0x0a, 9, ReleaseKind))}
}

func TestGoldenBarrier(t *testing.T) {
	for name, v := range map[string]Barrier{"barrier_requested": requested(), "barrier_cut": cutRecord(),
		"barrier_released": releasedRecord(), "barrier_aborted": abortedRecord()} {
		t.Run(name, func(t *testing.T) {
			b, err := EncodeBarrier(v)
			if err != nil {
				t.Fatal(err)
			}
			golden(t, name, b)
			back, err := DecodeBarrier(b)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(back, v) {
				t.Fatalf("round trip\nwant %+v\ngot  %+v", v, back)
			}
		})
	}
}

func TestGoldenHoldAck(t *testing.T) {
	v := holdAck()
	v.Children = []Child{{Dataset: "hfsdata0/data/hfs-run-7/vol1/data", DatasetGUID: 21, SnapshotGUID: 22},
		{Dataset: "hfsdata0/data/hfs-run-7/vol1/journal", DatasetGUID: 23, SnapshotGUID: 24}}
	b, err := EncodeHoldAck(v)
	if err != nil {
		t.Fatal(err)
	}
	golden(t, "hold_ack", b)
	back, err := DecodeHoldAck(b)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(back, v) {
		t.Fatalf("round trip\nwant %+v\ngot  %+v", v, back)
	}
}

func TestGoldenRelease(t *testing.T) {
	for name, v := range map[string]BackupRelease{"release_replace": replace(), "release_discard": discard(), "release_retire": retire()} {
		t.Run(name, func(t *testing.T) {
			b, err := EncodeRelease(v)
			if err != nil {
				t.Fatal(err)
			}
			golden(t, name, b)
			back, err := DecodeRelease(b)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(back, v) {
				t.Fatalf("round trip\nwant %+v\ngot  %+v", v, back)
			}
		})
	}
}

func TestBarrierRefusesInvalid(t *testing.T) {
	cases := map[string]func(*Barrier){
		"requested with previous":   func(b *Barrier) { b.Phase = PhaseRequested },
		"cut without checkpoint":    func(b *Barrier) { b.Checkpoint = nil },
		"cut without cuts":          func(b *Barrier) { b.Cuts = nil },
		"cut without floors":        func(b *Barrier) { b.Floors = nil },
		"cut with reason":           func(b *Barrier) { b.Reason = ReasonOperator },
		"cut with acks":             func(b *Barrier) { b.Acks = []record.NormalRef{ref(0x0a, 5, HoldAckKind)} },
		"unknown phase":             func(b *Barrier) { b.Phase = 5 },
		"zero phase":                func(b *Barrier) { b.Phase = 0 },
		"reason above 7":            func(b *Barrier) { b.Phase, b.Reason, b.Checkpoint, b.Cuts, b.Floors = PhaseAborted, 8, nil, nil, nil },
		"gate above cap":            func(b *Barrier) { b.GateMS = 30001 },
		"cut above cap":             func(b *Barrier) { b.CutMS = 30001 },
		"hold above cap":            func(b *Barrier) { b.HoldMS = 120001 },
		"zero deadline":             func(b *Barrier) { b.HoldMS = 0 },
		"previous of another kind":  func(b *Barrier) { b.Previous = ptr(ref(0x0a, 3, HoldAckKind)) },
		"floor zero":                func(b *Barrier) { b.Floors[0].Floor = 0 },
		"floors unsorted":           func(b *Barrier) { b.Floors[0], b.Floors[1] = b.Floors[1], b.Floors[0] },
		"floors duplicate stream":   func(b *Barrier) { b.Floors[1].Stream = b.Floors[0].Stream },
		"cuts duplicate volume":     func(b *Barrier) { b.Cuts = append(b.Cuts, b.Cuts[0]) },
		"zero closure":              func(b *Barrier) { b.Closure = record.UUID{} },
		"cut certificate bad kind":  func(b *Barrier) { b.Cuts[0].Selected.Certificate.Kind = 16 },
		"cut slot zero serial":      func(b *Barrier) { b.Cuts[0].Selected.Slot.Serial = 0 },
		"previous zero sequence":    func(b *Barrier) { b.Previous.Sequence = 0 },
		"previous zero epoch":       func(b *Barrier) { b.Previous.Stream.Epoch = 0 },
		"released without acks":     func(b *Barrier) { *b = releasedRecord(); b.Acks = nil },
		"released with reason":      func(b *Barrier) { *b = releasedRecord(); b.Reason = ReasonRestart },
		"released ack bad kind":     func(b *Barrier) { *b = releasedRecord(); b.Acks[0].Kind = BarrierKind },
		"released acks unsorted":    func(b *Barrier) { *b = releasedRecord(); b.Acks[0], b.Acks[1] = b.Acks[1], b.Acks[0] },
		"aborted without reason":    func(b *Barrier) { *b = abortedRecord(); b.Reason = 0 },
		"aborted with a checkpoint": func(b *Barrier) { *b = abortedRecord(); b.Checkpoint = ptr(hash(1)) },
		"requested with reason":     func(b *Barrier) { *b = requested(); b.Reason = ReasonRestart },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			v := cutRecord()
			mutate(&v)
			if _, err := EncodeBarrier(v); err == nil {
				t.Fatal("encode accepted an invalid record")
			}
		})
	}
}

func TestDecodeRefusesTrailingAndTruncated(t *testing.T) {
	b, err := EncodeBarrier(cutRecord())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := DecodeBarrier(append(bytes.Clone(b), 0)); err == nil {
		t.Fatal("trailing byte accepted")
	}
	for n := 0; n < len(b); n += 7 {
		if _, err := DecodeBarrier(b[:n]); err == nil {
			t.Fatalf("truncated at %d accepted", n)
		}
	}
	a, _ := EncodeHoldAck(holdAck())
	if _, err := DecodeHoldAck(a[:len(a)-1]); err == nil {
		t.Fatal("truncated hold-ack accepted")
	}
	r, _ := EncodeRelease(replace())
	if _, err := DecodeRelease(append(bytes.Clone(r), 1)); err == nil {
		t.Fatal("trailing release byte accepted")
	}
	// A presence byte other than 0 or 1 is refused.
	bad := bytes.Clone(b)
	bad[16+16+1] = 2
	if _, err := DecodeBarrier(bad); err == nil {
		t.Fatal("presence byte 2 accepted")
	}
}

func TestHoldAckRefusesInvalid(t *testing.T) {
	cases := map[string]func(*HoldAck){
		"snapshot not dataset@tag": func(a *HoldAck) { a.Snapshot = a.Dataset + "@other" },
		"barrier not kind 24":      func(a *HoldAck) { a.Barrier.Kind = HoldAckKind },
		"dataset with @":           func(a *HoldAck) { a.Dataset = "p/data@x"; a.Snapshot = a.Dataset + "@" + a.HoldTag },
		"empty dataset":            func(a *HoldAck) { a.Dataset = ""; a.Snapshot = "@" + a.HoldTag },
		"long dataset": func(a *HoldAck) {
			a.Dataset = strings.Repeat("d", 256)
			a.Snapshot = a.Dataset + "@" + a.HoldTag
		},
		"empty holder":      func(a *HoldAck) { a.Holder = "" },
		"empty hold tag":    func(a *HoldAck) { a.HoldTag = ""; a.Snapshot = a.Dataset + "@" },
		"zero node":         func(a *HoldAck) { a.Node = record.UUID{} },
		"children unsorted": func(a *HoldAck) { a.Children = []Child{{Dataset: "b", DatasetGUID: 1}, {Dataset: "a", DatasetGUID: 2}} },
		"children dup":      func(a *HoldAck) { a.Children = []Child{{Dataset: "a", DatasetGUID: 1}, {Dataset: "a", DatasetGUID: 2}} },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			v := holdAck()
			mutate(&v)
			if _, err := EncodeHoldAck(v); err == nil {
				t.Fatal("encode accepted an invalid hold-ack")
			}
		})
	}
}

func TestReleaseRefusesInvalid(t *testing.T) {
	cases := map[string]func() BackupRelease{
		"replace without digest":        func() BackupRelease { r := replace(); r.SetDigest = nil; return r },
		"replace without inventory":     func() BackupRelease { r := replace(); r.Inventory = nil; return r },
		"replace installed != released": func() BackupRelease { r := replace(); r.Installed = nil; return r },
		"replace with approval":         func() BackupRelease { r := replace(); r.Approval = ptr(hash(1)); return r },
		"replace with previous":         func() BackupRelease { r := replace(); r.Previous = ptr(ref(0x0a, 9, ReleaseKind)); return r },
		"discard without approval":      func() BackupRelease { r := discard(); r.Approval = nil; return r },
		"discard with digest":           func() BackupRelease { r := discard(); r.SetDigest = ptr(hash(1)); return r },
		"discard installing":            func() BackupRelease { r := discard(); r.Installed = r.Released; return r },
		"retire without previous":       func() BackupRelease { r := retire(); r.Previous = nil; return r },
		"retire previous not kind 26":   func() BackupRelease { r := retire(); r.Previous.Kind = BarrierKind; return r },
		"retire without approval":       func() BackupRelease { r := retire(); r.Approval = nil; return r },
		"retire installing":             func() BackupRelease { r := retire(); r.Installed = r.Released; return r },
		"barrier not kind 24":           func() BackupRelease { r := replace(); r.Barrier.Kind = HoldAckKind; return r },
		"unknown mode":                  func() BackupRelease { r := replace(); r.Mode = 4; return r },
		"inventory sequence zero":       func() BackupRelease { r := replace(); r.Inventory.Sequence = 0; return r },
	}
	for name, build := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := EncodeRelease(build()); err == nil {
				t.Fatal("encode accepted an invalid release")
			}
		})
	}
}

func TestEncodingIsTheRecordWireForEmbeddedTypes(t *testing.T) {
	// The cut certificate and every OriginStream use the HFSNREC field
	// encoding: the certificate bytes inside a CUT record equal
	// record.EncodeNormalRef.
	c := cut()
	want, err := record.EncodeNormalRef(c.Selected.Certificate)
	if err != nil {
		t.Fatal(err)
	}
	b, err := EncodeBarrier(cutRecord())
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(b, want) {
		t.Fatal("the cut certificate is not encoded as record.EncodeNormalRef")
	}
	got, err := encodeRef(c.Selected.Certificate, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("own ref encoding differs from the record wire\nwant %x\ngot  %x", want, got)
	}
}
