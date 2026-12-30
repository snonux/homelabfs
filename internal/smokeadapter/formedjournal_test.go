package smokeadapter

import (
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
)

// The journal of the fake owner of three nodes: the changes of the mirror (mirror_test.go), each
// with a grant, a choice and a result, as node C has them. The real frames of three daemons
// are in TestOwnerLogOfThreeDaemons (internal/daemoncli).

// originFrames are the frames of the stream for the changes, which get the slots from 1 on.
func originFrames(stream record.OriginStream, changes []record.Mutation) ([][]byte, error) {
	id := func(n byte) record.UUID { return record.UUID{0x77, 15: n} }
	a, b, c := record.Launch{Node: id(1), Incarnation: id(11)}, record.Launch{Node: id(2), Incarnation: id(12)}, record.Launch{Node: stream.Origin, Incarnation: id(13)}
	nodes := []record.UUID{stream.Origin, a.Node, b.Node}
	slices.SortFunc(nodes, func(x, y record.UUID) int { return slices.Compare(x[:], y[:]) })
	authority := record.NormalAuthority{Cluster: stream.Cluster, Registry: id(3), RegistryRevision: 1, RecoveryGeneration: id(4), Closure: id(5), ManifestVersion: 1, ManifestSHA256: record.Hash{1}, Admitted: nodes,
		Volumes:   []record.NormalVolume{{Volume: stream.Volume, Generation: stream.Generation, Configuration: stream.Configuration, Epoch: stream.Epoch, Replicas: nodes}},
		Sequencer: a, OwnerPartner: b, FenceLineage: []record.Hash{{2}}}
	hash, err := record.NormalAuthorityHash(authority)
	if err != nil {
		return nil, err
	}
	sequencer := stream
	sequencer.Origin, sequencer.Journal = a.Node, id(6)
	var frames [][]byte
	sequence := map[record.UUID]uint64{}
	add := func(by record.Launch, s record.OriginStream, operation record.UUID, payload any) (record.NormalRef, []byte, error) {
		sequence[s.Origin]++
		raw, err := record.EncodeNormal(record.NormalRecord{Stream: s, Sequence: sequence[s.Origin], Operation: operation, Creator: by, Payload: payload})
		if err != nil {
			return record.NormalRef{}, nil, fmt.Errorf("%T: %w", payload, err)
		}
		if s == stream {
			frames = append(frames, raw)
		}
		ref, err := record.NormalReference(raw)
		return ref, raw, err
	}
	var before *record.SelectedRef
	for i, m := range changes {
		serial := uint64(i) + 1
		operation, slot := record.UUID{0x99, 15: byte(serial), 14: byte(serial >> 8)}, record.OrderedSlot{Authority: hash, Sequencer: a, Serial: serial}
		document := record.RequestDocument{Class: 2, Internal: &record.InternalRequest{Version: 1, ID: record.RequestID{Session: fsapi.SessionID{Principal: record.Principal{Realm: id(7), Subject: "u"}, Anchor: id(8), Nonce: id(9)}, Number: serial}, NamespaceVolume: stream.Volume, View: id(10), Intent: m.Intent}}
		g := record.NormalGrant{Authority: authority, Slot: slot, Predecessor: before, Baseline: record.Hash{3}, Origin: stream, OriginLaunch: c, Recipient: a, Operation: operation, Document: document,
			Credentials: m.Authorizations[0].Credentials, Mutation: m, NoEffectResult: record.GrantResult{Code: 1}}
		grant, raw, err := add(a, sequencer, operation, g)
		if err != nil {
			return nil, err
		}
		fragment, _, err := add(c, stream, operation, record.OriginFragment{GrantBytes: raw})
		if err != nil {
			return nil, err
		}
		prepared := grant
		prepared.Kind = record.NormalAcceptanceKind
		if _, _, err := add(c, stream, operation, record.OriginChoice{Grant: grant, Slot: slot, Choice: 1, Prepared: &prepared, Fragment: []record.NormalRef{fragment}}); err != nil {
			return nil, err
		}
		before = &record.SelectedRef{Slot: slot, Certificate: grant}
		before.Certificate.Kind = record.NormalSelectionKind
		if _, _, err := add(c, stream, operation, record.NormalResult{Grant: grant, Selected: *before, Value: g.Result}); err != nil {
			return nil, err
		}
	}
	return frames, nil
}

// publishFormed writes the changes of the mirror as the journal of node C, and its position.
func publishFormed(dir string, c fakeConfig) error {
	raw, err := os.ReadFile(c.Cluster)
	if err != nil {
		return err
	}
	var registry struct {
		ID string `json:"cluster_id"`
	}
	if err := json.Unmarshal(raw, &registry); err != nil {
		return err
	}
	stream := record.OriginStream{Generation: record.UUID{0x55, 15: 1}, Configuration: record.UUID{0x55, 15: 2}, Epoch: 1, Journal: record.UUID{0x55, 15: 3}}
	for text, id := range map[string]*record.UUID{registry.ID: &stream.Cluster, c.VolumeID: &stream.Volume, c.NodeID: &stream.Origin} {
		if *id, err = fsapi.ParseUUID(text); err != nil {
			return err
		}
	}
	changes, err := mirrored(filepath.Join(dir, "mirror/source/segments"), stream.Volume)
	if err != nil {
		return err
	}
	frames, err := originFrames(stream, changes)
	if err != nil {
		return err
	}
	at := filepath.Join(c.Control, "normal-journal", segment.OriginDirectory(stream))
	if err := os.MkdirAll(at, 0o700); err != nil {
		return err
	}
	for i, f := range frames {
		if err := os.WriteFile(filepath.Join(at, fmt.Sprintf("s%020d.hfsn", i+1)), f, 0o600); err != nil {
			return err
		}
	}
	position, err := json.Marshal(admin.Position{Volume: c.VolumeID, Generation: stream.Generation.String(), Configuration: stream.Configuration.String(), Epoch: 1, Sequence: uint64(len(changes))})
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, "position"), position, 0o600)
}

// mirrored are the committed changes of a journal of one node, as those of volume to.
func mirrored(segments string, to fsapi.UUID) (changes []record.Mutation, err error) {
	pending := map[uint64]record.Mutation{}
	return changes, filepath.WalkDir(segments, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".hfj") {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		for len(data) != 0 {
			size := binary.BigEndian.Uint32(data[20:])
			f, err := record.Decode(data[:size])
			if err != nil {
				return err
			}
			data = data[size:]
			f = renamed(reflect.ValueOf(f), f.Header.Volume, to).Interface().(record.Record)
			switch p := f.Payload.(type) {
			case record.Mutation:
				pending[f.Header.Sequence] = p
			case record.Commit:
				changes = append(changes, pending[p.Mutation.Position.Sequence])
			}
		}
		return nil
	})
}
