package closure

import (
	"crypto/sha256"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

const (
	nodeA = byte(0x0a) // sequencer
	nodeB = byte(0x0b) // owner partner
	nodeC = byte(0x0c) // origin W1, replica in R
	nodeD = byte(0x0d) // origin W2, outside R
	nodeE = byte(0x0e) // origin, outside R
)

func id(b byte) record.UUID {
	var u record.UUID
	for i := range u {
		u[i] = b
	}
	return u
}

func hash(b byte) record.Hash {
	var h record.Hash
	for i := range h {
		h[i] = b
	}
	return h
}

func launch(n byte) record.Launch { return record.Launch{Node: id(n), Incarnation: id(n + 0x40)} }

func authority() record.NormalAuthority {
	return record.NormalAuthority{Cluster: id(0xc1), Registry: id(0xc3), RegistryRevision: 1, RecoveryGeneration: id(0xc4), Closure: id(0xc2),
		ManifestVersion: 1, Admitted: []record.UUID{id(nodeA), id(nodeB), id(nodeC), id(nodeD), id(nodeE)},
		Volumes:   []record.NormalVolume{{Volume: id(0xf1), Generation: id(0x22), Configuration: id(0x33), Epoch: 1, Replicas: []record.UUID{id(nodeA), id(nodeB), id(nodeC)}}},
		Sequencer: launch(nodeA), OwnerPartner: launch(nodeB), FenceLineage: []record.Hash{hash(0xfe)}}
}

func authorityHash(t testing.TB) record.Hash {
	h, err := record.NormalAuthorityHash(authority())
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func stream(origin byte) record.OriginStream {
	return record.OriginStream{Cluster: id(0xc1), Volume: id(0xf1), Generation: id(0x22), Configuration: id(0x33), Epoch: 1, Origin: id(origin), Journal: id(origin + 0x80)}
}

func ref(origin byte, seq uint64, kind uint16) record.NormalRef {
	return record.NormalRef{Stream: stream(origin), Sequence: seq, Creator: launch(origin), Kind: kind, SHA256: sha256.Sum256([]byte{origin, byte(seq), byte(kind)})}
}

func ptr(r record.NormalRef) *record.NormalRef { return &r }

func source(origin byte, through uint64, kind uint16) record.SourceCut {
	return record.SourceCut{Stream: stream(origin), Anchor: 1, Through: through, Last: ptr(ref(origin, through, kind))}
}

func artifact(name string, b byte) record.ArtifactRef {
	return record.ArtifactRef{Name: name, Length: 5 << 20, SHA256: hash(b), ChunkSize: record.ClosureChunkSize, ChunkRoot: hash(b + 1)}
}

// manifest is a complete valid checkpoint: slot 1 is W1's (C) write, slot 2
// (K) is W2's (D, outside R) write; grant A:7 for serial 3 is unresolved. D's
// stream holds a staged structural frame beyond its selected fragment, so its
// source cut (5) is past every selected frame of D (3).
func manifest(t testing.TB) record.ClosureCheckpoint {
	h := authorityHash(t)
	k := record.SelectedRef{Slot: record.OrderedSlot{Authority: h, Sequencer: launch(nodeA), Serial: 2}, Certificate: ref(nodeA, 6, record.NormalSelectionKind)}
	return record.ClosureCheckpoint{
		Checkpoint: id(0x01), Cluster: id(0xc1), Closure: id(0xc2), Authority: h, Promise: ptr(ref(nodeA, 1, record.NormalPromiseKind)),
		Cut:     k,
		Volumes: []record.VolumeCut{{Volume: id(0xf1), Generation: id(0x22), Cut: k}},
		Sources: []record.SourceCut{source(nodeA, 7, record.NormalGrantKind), source(nodeC, 4, record.NormalResultKind), source(nodeD, 5, record.NormalOpen)},
		Slots: []record.SlotMapping{
			{Serial: 1, Selection: ref(nodeA, 3, record.NormalSelectionKind), Grant: ref(nodeA, 2, record.NormalGrantKind), Fragment: ref(nodeC, 2, record.NormalFragmentKind), Choice: ref(nodeC, 3, record.NormalChoiceKind), Result: ptr(ref(nodeC, 4, record.NormalResultKind))},
			{Serial: 2, Selection: ref(nodeA, 6, record.NormalSelectionKind), Grant: ref(nodeA, 4, record.NormalGrantKind), Fragment: ref(nodeD, 2, record.NormalFragmentKind), Choice: ref(nodeD, 3, record.NormalChoiceKind)},
		},
		IssuedThrough: 3,
		Unresolved:    []record.NormalRef{ref(nodeA, 7, record.NormalGrantKind)},
		Results:       []record.ResultObservation{{Grant: ref(nodeA, 7, record.NormalGrantKind), State: 1}},
		Graph:         []record.RecoveryNode{{Frame: ref(nodeA, 7, record.NormalGrantKind), Dependencies: []record.NormalRef{ref(nodeD, 2, record.NormalFragmentKind)}}},
		Baseline:      artifact("baseline", 0xb0),
		Catalog:       hash(0xc0), Payload: hash(0xd0), Ledgers: hash(0xe0),
		Archive: []record.ArchiveRef{{Stream: stream(nodeD), FirstIndex: 0, LastIndex: 0, First: 1, Last: 5, Artifact: artifact("archive-d-0", 0x20)}},
		Pins:    []record.RetentionPin{{Category: record.CategoryResult, Stream: stream(nodeC), From: 4, Reference: hash(0x44)}},
	}
}
