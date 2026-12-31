// Package nextviewtest makes a small view that ends at a cut, for tests of what begins with a snapshot set. A real one needs a published
// checkpoint, and so a whole volume.
package nextviewtest

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/gob"
	"testing"

	"git.buetow.org/homelabfs/internal/checkpoint/baseline"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/recovery/nextview"
	"git.buetow.org/homelabfs/internal/storage"
)

// View is one of an empty root directory, that the authority old left at slot through. It is written as a base would be, and read by
// nextview.ReadBase, which holds it to its digest.
func View(t testing.TB, old record.NormalAuthority, through uint64) *nextview.View {
	t.Helper()
	hash, err := record.NormalAuthorityHash(old)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := record.EncodeNormalAuthority(old)
	if err != nil {
		t.Fatal(err)
	}
	v := old.Volumes[0]
	root := fsapi.ObjectID{Home: v.Volume, Allocation: v.Volume}
	files := storage.Snapshot{Image: storage.Image{Version: 1, Volume: v.Volume, Root: root, ReceiptFloor: through,
		Position: fsapi.Position{Volume: v.Volume, Generation: v.Generation, Configuration: v.Configuration, Epoch: v.Epoch, Sequence: through},
		Objects: []storage.Object{{Descriptor: storage.Descriptor{Object: root, Kind: fsapi.Directory, Creation: v.Generation},
			Attr: fsapi.Attr{Object: root, Kind: fsapi.Directory, Mode: 0o700, Nlink: 2, Revision: 1}, LedgerRevision: 1, Parent: &storage.Parent{Object: root, Revision: 1}}}}}
	on, _ := old.NamelessEnd()
	stream := record.OriginStream{Cluster: old.Cluster, Volume: v.Volume, Generation: v.Generation, Configuration: v.Configuration, Epoch: v.Epoch, Origin: old.Sequencer.Node, Journal: v.Volume}
	ref := func(sequence uint64, kind uint16) record.NormalRef {
		return record.NormalRef{Stream: stream, Sequence: sequence, Creator: old.Sequencer, Kind: kind, SHA256: record.Hash{byte(kind), byte(sequence)}}
	}
	last := nextview.Answer{Slot: through, Operation: v.Volume, Grant: ref(2*through, record.NormalGrantKind), Origin: old.Sequencer}
	f := struct { // the fields of baseFile
		Successor, Digest record.Hash
		Old               []byte
		Inherited         logicalview.Inherited
		Through           uint64
		Cut               *record.SelectedRef
		Last              nextview.Answer
		Answers           []nextview.Answer
		Before            *record.Hash
	}{Successor: nextview.Unowned, Old: raw, Inherited: logicalview.Inherited{Files: files, NamelessEnd: on}, Through: through, Last: last, Answers: []nextview.Answer{last},
		Cut: &record.SelectedRef{Slot: record.OrderedSlot{Authority: hash, Sequencer: old.Sequencer, Serial: through}, Certificate: ref(2*through+1, record.NormalSelectionKind)}}
	content, err := baseline.FilesHash(files)
	if err != nil {
		t.Fatal(err)
	}
	h, setting := sha256.New(), record.SettingsManifest(on)
	for _, part := range [][]byte{[]byte("HOMELABFS-SUCCESSOR-VIEW/1\x00"), hash[:], binary.BigEndian.AppendUint64(nil, through), last.Grant.SHA256[:], setting[:], {1}, content[:]} {
		_, _ = h.Write(part)
	}
	f.Digest = nextview.DigestOf(record.Hash(h.Sum(nil)), f.Inherited.LedgerHash())
	var out bytes.Buffer
	out.WriteString("HOMELABFS-SUCCESSOR-BASE/1\n")
	if err := gob.NewEncoder(&out).Encode(f); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(out.Bytes())
	view, err := nextview.ReadBase(append(out.Bytes(), sum[:]...), nextview.Unowned)
	if err != nil {
		t.Fatal(err)
	}
	return view
}
