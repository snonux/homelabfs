package retain

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"testing"

	em "git.buetow.org/homelabfs/internal/journal/emergency"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// Fixture: closure K with volumes v1 and v2, a survivor S, an offline
// replica O and a barred replica B. The archive destination D is
// independent of the survivor's disk.
var (
	volA     = fill(0x11)
	volB     = fill(0x12)
	closureK = fill(0x0c)
	nodeS    = fill(0x44)
	nodeO    = fill(0x55)
	nodeB    = fill(0x66)
	destD    = fill(0xde)
	holdH    = fill(0x48)
	keyK     = fill(0x4b)
	planRef  = em.ObjectRef{Kind: em.KindPlan, Length: 1800, SHA256: hash(0xa2)}
)

func fill(b byte) em.UUID {
	var u em.UUID
	for i := range u {
		u[i] = b
	}
	return u
}

func hash(b byte) [32]byte {
	var h [32]byte
	for i := range h {
		h[i] = b
	}
	return h
}

func closure() em.ClosureKey {
	return em.ClosureKey{Closure: closureK, Version: 1, Volumes: []em.UUID{volA, volB}}
}

func budget(stopAt, reserve uint64) em.Budget {
	ceiling := stopAt + reserve + 100
	return em.Budget{
		TotalBytes:   2*ceiling + 4096 + 1<<20,
		PerVolume:    []em.VolumeBudget{{Volume: volA, Ceiling: ceiling, StopAt: stopAt, Reserve: reserve}, {Volume: volB, Ceiling: ceiling, StopAt: stopAt, Reserve: reserve}},
		ReserveBytes: 4096,
		ArchiveBytes: 1 << 20,
	}
}

func scope() em.Scope { return em.Scope{Closures: []em.ClosureKey{closure()}} }

func stream(vol em.UUID) record.OriginStream {
	return record.OriginStream{Cluster: record.UUID(fill(1)), Volume: record.UUID(vol), Generation: record.UUID(fill(0x22)),
		Configuration: record.UUID(fill(0x33)), Epoch: 7, Origin: record.UUID(nodeS), Journal: record.UUID(fill(0x45))}
}

func normalRef(s record.OriginStream, seq uint64) record.NormalRef {
	return record.NormalRef{Stream: s, Sequence: seq, Creator: record.Launch{Node: record.UUID(nodeS), Incarnation: record.UUID(fill(0x46))},
		Kind: record.NormalChoiceKind, SHA256: record.Hash(hash(byte(seq)))}
}

func cut3(vol em.UUID) em.Cut {
	cert := stream(vol)
	return em.Cut{Tag: em.CutNormal3, Selected: record.SelectedRef{
		Slot: record.OrderedSlot{Authority: record.Hash(hash(0xa1)),
			Sequencer: record.Launch{Node: record.UUID(nodeS), Incarnation: record.UUID(fill(0x46))}, Serial: 3},
		Certificate: record.NormalRef{Stream: cert, Sequence: 9,
			Creator: record.Launch{Node: record.UUID(nodeS), Incarnation: record.UUID(fill(0x46))},
			Kind:    record.NormalSelectionKind, SHA256: record.Hash(hash(0xac))},
	}}
}

func history(vol em.UUID, through uint64) em.History3 { return historyFrom(vol, 1, through) }

// historyFrom covers the survivor's stream of vol from anchor through
// through (through >= 1).
func historyFrom(vol em.UUID, anchor, through uint64) em.History3 {
	s := stream(vol)
	last := normalRef(s, through)
	return em.History3{Volume: vol, Selected: cut3(vol),
		Sources: []record.SourceCut{{Stream: s, Anchor: anchor, Through: through, Last: &last}}}
}

func obligation(replica em.UUID, literal uint8) em.Obligation {
	return em.Obligation{Replica: replica, Histories3: []em.History3{history(volA, 8), history(volB, 8)}, Literal: literal}
}

// memArchive is an archive destination holding exact file bytes.
type memArchive struct {
	files     map[em.UUID][]byte
	holds     map[em.UUID]bool
	keys      map[em.UUID]bool
	opens     int
	failOpen  bool
	truncated bool
}

func (m *memArchive) Open(_ context.Context, f em.File) (io.ReadCloser, error) {
	m.opens++
	b, ok := m.files[f.ID]
	if !ok || m.failOpen {
		return nil, errors.New("retrieval failed")
	}
	if m.truncated {
		b = b[:len(b)/2]
	}
	return io.NopCloser(bytes.NewReader(b)), nil
}

func (m *memArchive) HoldActive(_ context.Context, h em.UUID) (bool, error) { return m.holds[h], nil }
func (m *memArchive) KeyAvailable(_ context.Context, k em.UUID) (bool, error) {
	return m.keys[k], nil
}

// archiveFixture builds a complete exact-history archive set of the closure
// through `through` on every volume, its retrieval evidence and the
// destination that holds the bytes.
type archiveFixture struct {
	archive   em.Archive
	retrieval em.Retrieval
	dest      *memArchive
}

func newArchiveFixture(t *testing.T, through uint64) *archiveFixture {
	t.Helper()
	dest := &memArchive{files: map[em.UUID][]byte{}, holds: map[em.UUID]bool{holdH: true}, keys: map[em.UUID]bool{keyK: true}}
	frames := []em.File{fileOf(dest, em.FileSegment, volA, 0x5a, "frames of A"), fileOf(dest, em.FileSegment, volB, 0x5b, "frames of B")}
	payloads := []em.File{fileOf(dest, em.FilePayloadBase, volA, 0x6a, "payload of A")}
	all := append(append([]em.File(nil), payloads...), frames...)
	var sum uint64
	for _, f := range all {
		sum += f.Length
	}
	r := em.Retrieval{Verification: fill(0x13), Plan: planRef, Destination: destD, DestinationBinding: hash(0xdb),
		Files: all, Holds: []em.UUID{holdH}, KeyIDs: []em.UUID{keyK}, RetrievedBytes: sum,
		Verifier: em.NodeLaunch{Node: nodeS, Incarnation: fill(0x79), Launch: fill(0x7a)}, Completed: em.Time{Seconds: 1700001000}}
	a := em.Archive{Archive: fill(0xa1), Plan: planRef, ExactFrames: frames, Payloads: payloads,
		SourceHistories3: []em.History3{history(volA, through), history(volB, through)},
		Destination:      destD, DestinationBinding: hash(0xdb), Holds: []em.UUID{holdH}, KeyIDs: []em.UUID{keyK},
		Obligations: []em.UUID{nodeO, nodeB}, RetainedBytes: sum}
	return &archiveFixture{archive: a, retrieval: r, dest: dest}
}

func fileOf(dest *memArchive, role uint8, home em.UUID, id byte, content string) em.File {
	dest.files[fill(id)] = []byte(content)
	return em.File{Role: role, Home: home, ID: fill(id), Length: uint64(len(content)), SHA256: sha256.Sum256([]byte(content))}
}

// set encodes the fixture; the archive's Verified names the retrieval bytes.
func (f *archiveFixture) set(t *testing.T) ArchiveSet {
	t.Helper()
	rb, err := em.EncodeRetrievalObject(f.retrieval, em.Minor21)
	if err != nil {
		t.Fatal(err)
	}
	f.archive.Verified = em.ObjectRef{Kind: em.KindRetrieval, Length: uint32(len(rb)), SHA256: sha256.Sum256(rb)}
	ab, err := em.EncodeArchiveObject(f.archive, em.Minor21)
	if err != nil {
		t.Fatal(err)
	}
	return ArchiveSet{Archive: ab, Retrieval: rb, Minor: em.Minor21}
}

func profile() Profile {
	return Profile{Configured: true, Plan: planRef, Destination: destD, Binding: hash(0xdb), Independent: true, Budget: budget(1000, 200)}
}

func need() Need {
	return Need{Closure: closure(), Obligations: []em.Obligation{obligation(nodeO, 0), obligation(nodeB, 1)}}
}
