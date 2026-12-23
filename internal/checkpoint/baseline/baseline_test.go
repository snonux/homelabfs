package baseline

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/storage"
)

func id(n byte) (u fsapi.UUID) {
	u[6], u[8], u[15] = 0x40, 0x80, n
	return u
}

// testAuthority and testState are one volume with two files.
func testAuthority() record.NormalAuthority {
	nodes := []record.UUID{id(20), id(21), id(22)}
	return record.NormalAuthority{Cluster: id(10), Registry: id(11), RegistryRevision: 1, RecoveryGeneration: id(12), Closure: id(13), ManifestVersion: 1, Admitted: nodes,
		Volumes:   []record.NormalVolume{{Volume: id(1), Generation: id(4), Configuration: id(5), Epoch: 1, Replicas: nodes}},
		Sequencer: record.Launch{Node: id(20), Incarnation: id(23)}, OwnerPartner: record.Launch{Node: id(21), Incarnation: id(24)}, FenceLineage: []record.Hash{{1}}}
}

func testState(t *testing.T) logicalview.RecoveryState {
	t.Helper()
	a := testAuthority()
	hash, err := record.NormalAuthorityHash(a)
	if err != nil {
		t.Fatal(err)
	}
	v := a.Volumes[0]
	stream := record.OriginStream{Cluster: a.Cluster, Volume: v.Volume, Generation: v.Generation, Configuration: v.Configuration, Epoch: 1, Origin: id(20), Journal: id(40)}
	cut := record.SelectedRef{Slot: record.OrderedSlot{Authority: hash, Sequencer: a.Sequencer, Serial: 7},
		Certificate: record.NormalRef{Stream: stream, Sequence: 9, Creator: a.Sequencer, Kind: record.NormalSelectionKind, SHA256: record.Hash{9}}}
	object := func(n byte) fsapi.ObjectID { return fsapi.ObjectID{Home: v.Volume, Allocation: id(n)} }
	root := object(2)
	image := storage.Image{Version: 1, Volume: v.Volume, Root: root, Position: fsapi.Position{Volume: v.Volume, Generation: v.Generation, Configuration: v.Configuration, Epoch: 1},
		Objects: []storage.Object{{Descriptor: storage.Descriptor{Object: root, Kind: fsapi.Directory, Creation: id(6)}, Attr: fsapi.Attr{Object: root, Kind: fsapi.Directory, Mode: 0o700, Nlink: 2, Revision: 1}, LedgerRevision: 1, Parent: &storage.Parent{Object: root, Revision: 1}}}}
	snapshot := storage.Snapshot{}
	for _, f := range []struct {
		n    byte
		name string
		data string
	}{{3, "a", "one"}, {8, "b", "second file"}} {
		o := object(f.n)
		image.Objects = append(image.Objects, storage.Object{Descriptor: storage.Descriptor{Object: o, Kind: fsapi.Regular, Creation: id(f.n + 100)}, Attr: fsapi.Attr{Object: o, Kind: fsapi.Regular, Mode: 0o600, Size: int64(len(f.data)), Nlink: 1, Revision: 1},
			LedgerRevision: 1, References: []storage.Reference{{Parent: root, Name: f.name, Revision: 1}}})
		image.Entries = append(image.Entries, storage.Entry{Parent: root, Name: f.name, Revision: 1, Target: &o})
		image.Payloads = append(image.Payloads, storage.Payload{Object: o, Size: int64(len(f.data)), SHA256: storage.PayloadDigest([]byte(f.data))})
		snapshot.Data = append(snapshot.Data, []byte(f.data))
	}
	snapshot.Image = image
	return logicalview.RecoveryState{Version: 1, Authority: hash, Generation: id(30), Versions: []logicalview.RecoveryVersion{{Cut: &cut, Images: []storage.Snapshot{snapshot}}},
		Used: []fsapi.ObjectID{root, object(3), object(8)}, Identities: []logicalview.RecoveryIdentity{{ID: id(50), State: 1}}, Frontiers: logicalview.Frontiers{Selected: &cut, Visible: &cut}}
}

// made returns an encoded baseline and a manifest that names it.
func made(t *testing.T) ([]byte, record.ClosureCheckpoint) {
	t.Helper()
	b, err := New(testAuthority(), testState(t))
	if err != nil {
		t.Fatal(err)
	}
	raw, s, err := b.Encode()
	if err != nil {
		t.Fatal(err)
	}
	return raw, record.ClosureCheckpoint{Cluster: b.Cluster, Closure: b.Closure, Authority: b.Cut.Slot.Authority, Cut: b.Cut,
		Volumes: []record.VolumeCut{{Volume: b.Volume, Generation: b.Generation, Cut: b.Cut}}, Catalog: s.Catalog, Payload: s.Payload, Ledgers: s.Ledgers}
}

func TestBaselineRoundTrip(t *testing.T) {
	raw, m := made(t)
	b, err := Decode(m, raw)
	if err != nil {
		t.Fatal(err)
	}
	for i, p := range b.Snapshot.Image.Payloads {
		want := map[fsapi.UUID]string{id(3): "one", id(8): "second file"}[p.Object.Allocation]
		if string(b.Snapshot.Data[i]) != want {
			t.Fatalf("%v holds %q", p.Object, b.Snapshot.Data[i])
		}
	}
	again, _, err := b.Encode()
	if err != nil || !bytes.Equal(again, raw) {
		t.Fatalf("another encoding: %v", err)
	}
	if r := b.Recovery(); len(r.Versions) != 1 || len(r.Versions[0].Images) != 1 || len(r.Used) != 3 || len(r.Identities) != 1 {
		t.Fatalf("%+v", r)
	}
}

// Any changed, missing or added byte is refused, and so is a manifest of
// anything else.
func TestDecodeFailsClosed(t *testing.T) {
	raw, m := made(t)
	for i := range raw {
		b := slices.Clone(raw)
		b[i] ^= 1
		if _, err := Decode(m, b); !errors.Is(err, ErrInvalid) {
			t.Fatalf("byte %d: %v", i, err)
		}
	}
	for _, n := range []int{0, 1, headerSize - 1, headerSize, len(raw) - 1} {
		if _, err := Decode(m, raw[:n]); !errors.Is(err, ErrInvalid) {
			t.Fatalf("%d bytes: %v", n, err)
		}
	}
	if _, err := Decode(m, append(slices.Clone(raw), 0)); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	for name, edit := range map[string]func(*record.ClosureCheckpoint){
		"cluster": func(m *record.ClosureCheckpoint) { m.Cluster = id(90) }, "closure": func(m *record.ClosureCheckpoint) { m.Closure = id(90) },
		"authority": func(m *record.ClosureCheckpoint) { m.Authority = record.Hash{9} }, "catalog": func(m *record.ClosureCheckpoint) { m.Catalog = record.Hash{9} },
		"payload": func(m *record.ClosureCheckpoint) { m.Payload = record.Hash{9} }, "ledgers": func(m *record.ClosureCheckpoint) { m.Ledgers = record.Hash{9} },
		"serial":     func(m *record.ClosureCheckpoint) { m.Cut.Slot.Serial++; m.Volumes[0].Cut = m.Cut },
		"volume":     func(m *record.ClosureCheckpoint) { m.Volumes[0].Volume = id(90) },
		"generation": func(m *record.ClosureCheckpoint) { m.Volumes[0].Generation = id(90) },
	} {
		other := m
		other.Volumes = slices.Clone(m.Volumes)
		edit(&other)
		if _, err := Decode(other, raw); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
	// Section lengths whose sum wraps around to the right total.
	wrapped := slices.Clone(raw)
	body := uint64(len(raw) - headerSize)
	for i, n := range []uint64{1<<64 - 1, body + 1, 0} {
		binary.BigEndian.PutUint64(wrapped[headerSize-(3-i)*40:], n)
	}
	if _, err := Decode(m, wrapped); !errors.Is(err, ErrInvalid) {
		t.Fatalf("wrapped lengths: %v", err)
	}
	two := m
	two.Volumes = append(slices.Clone(m.Volumes), m.Volumes[0])
	if _, err := Decode(two, raw); !errors.Is(err, fsapi.Unsupported) {
		t.Fatalf("two volumes: %v", err)
	}
}

// Sections whose digests are right are still held to their own rules.
func TestDecodeChecksConsistentSections(t *testing.T) {
	raw, m := made(t)
	good, err := Decode(m, raw)
	if err != nil {
		t.Fatal(err)
	}
	catalog, err := storage.EncodeImage(good.Snapshot.Image, limits())
	if err != nil {
		t.Fatal(err)
	}
	ledgers, err := json.Marshal(good.State)
	if err != nil {
		t.Fatal(err)
	}
	payload := []byte("onesecond file")
	try := func(catalog, payload, ledgers []byte) error {
		s := Sections{Catalog: sha256.Sum256(catalog), Payload: sha256.Sum256(payload), Ledgers: sha256.Sum256(ledgers)}
		head, err := header(good, s, [3]uint64{uint64(len(catalog)), uint64(len(payload)), uint64(len(ledgers))})
		if err != nil {
			t.Fatal(err)
		}
		m := m
		m.Catalog, m.Payload, m.Ledgers = s.Catalog, s.Payload, s.Ledgers
		_, err = Decode(m, slices.Concat(head, catalog, payload, ledgers))
		return err
	}
	if err := try(catalog, payload, ledgers); err != nil {
		t.Fatal(err)
	}
	edit := func(f func(*logicalview.RecoveryState)) []byte {
		b, err := Decode(m, raw)
		if err != nil {
			t.Fatal(err)
		}
		f(&b.State)
		out, err := json.Marshal(b.State)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	for name, err := range map[string]error{
		"catalog version": try([]byte(strings.Replace(string(catalog), `"HOMELABFS-CATALOG"`, `"HOMELABFS-CATALOH"`, 1)), payload, ledgers),
		"payload order":   try(catalog, []byte("second fileone"), ledgers),
		"payload short":   try(catalog, payload[:10], ledgers),
		"payload long":    try(catalog, append(slices.Clone(payload), 'x'), ledgers),
		"unknown field":   try(catalog, payload, append([]byte(`{"New":1,`), ledgers[1:]...)),
		"not canonical":   try(catalog, payload, append([]byte(" "), ledgers...)),
		"trailing":        try(catalog, payload, append(slices.Clone(ledgers), "{}"...)),
		"state version":   try(catalog, payload, edit(func(s *logicalview.RecoveryState) { s.Version = 2 })),
		"pending":         try(catalog, payload, edit(func(s *logicalview.RecoveryState) { s.Pending = &logicalview.RecoveryPending{} })),
		"pins":            try(catalog, payload, edit(func(s *logicalview.RecoveryState) { s.Versions[0].Pins = 1 })),
		"authority":       try(catalog, payload, edit(func(s *logicalview.RecoveryState) { s.Authority = record.Hash{8} })),
		"visible cut":     try(catalog, payload, edit(func(s *logicalview.RecoveryState) { c := good.Cut; c.Slot.Serial--; s.Frontiers.Visible = &c })),
		"no selected cut": try(catalog, payload, edit(func(s *logicalview.RecoveryState) { s.Frontiers.Selected = nil })),
	} {
		if !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestNewAndEncodeRefuse(t *testing.T) {
	a := testAuthority()
	two := testAuthority()
	two.Volumes = append(two.Volumes, two.Volumes[0])
	if _, err := New(two, testState(t)); !errors.Is(err, fsapi.Unsupported) {
		t.Fatalf("two volumes: %v", err)
	}
	other := testAuthority()
	other.Closure = id(90)
	if _, err := New(other, testState(t)); !errors.Is(err, ErrInvalid) {
		t.Fatalf("another authority: %v", err)
	}
	b, err := New(a, testState(t))
	if err != nil {
		t.Fatal(err)
	}
	b.Snapshot.Data[0] = []byte("other bytes")
	if _, _, err := b.Encode(); err == nil {
		t.Fatal("encoded a payload that is not the catalog's")
	}
	b, err = New(a, testState(t))
	if err != nil {
		t.Fatal(err)
	}
	slices.Reverse(b.Snapshot.Image.Payloads)
	slices.Reverse(b.Snapshot.Data)
	if _, _, err := b.Encode(); err == nil {
		t.Fatal("encoded a catalog out of order")
	}
	b, err = New(a, testState(t))
	if err != nil {
		t.Fatal(err)
	}
	b.Generation = id(91)
	if _, _, err := b.Encode(); !errors.Is(err, ErrInvalid) {
		t.Fatalf("another history: %v", err)
	}
}
