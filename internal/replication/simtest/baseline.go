package simtest

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/sim"
	"git.buetow.org/homelabfs/internal/storage"
)

// Owner is the one principal of every trace: uid/gid 1000 owns the root and
// the baseline file.
var Owner = fsapi.Cred{UID: 1000, GID: 1000, Groups: []uint32{1000}}

// BaselineData is the content of "f" at the baseline.
const BaselineData = "abcd"

// uuid derives a closure-scoped identity. The first closure of a host keeps
// the historical single-world labels; a later closure prefixes its index, so
// closures sharing machines never share a volume, authority or stream.
func (w *World) uuid(label string) fsapi.UUID {
	if w.index == 0 {
		return sim.UUID(w.Seed, label)
	}
	return sim.UUID(w.Seed, fmt.Sprintf("closure/%d/%s", w.index, label))
}

// Root is the volume root directory.
func (w *World) Root() fsapi.ObjectID {
	return fsapi.ObjectID{Home: w.volume, Allocation: w.uuid("object/root")}
}

// File is the baseline regular file "f".
func (w *World) File() fsapi.ObjectID {
	return fsapi.ObjectID{Home: w.volume, Allocation: w.uuid("object/f")}
}

// Allocation is the never-reused identity an origin chooses for a create.
func (w *World) Allocation(name string) fsapi.ObjectID {
	return fsapi.ObjectID{Home: w.volume, Allocation: w.uuid("allocation/" + name)}
}

// baselineSnapshot is A's verified baseline: a world-traversable root owned
// by 1000 and "f" (0644, 1000:1000) holding BaselineData.
func (w *World) baselineSnapshot() storage.Snapshot {
	root, file := w.Root(), w.File()
	data := []byte(BaselineData)
	snap := storage.Snapshot{Image: storage.Image{Version: 1, Volume: w.volume, Root: root, Position: w.position(),
		Objects: []storage.Object{
			{Descriptor: storage.Descriptor{Object: root, Kind: fsapi.Directory, Creation: w.uuid("creation/root")}, Attr: fsapi.Attr{Object: root, Kind: fsapi.Directory, Mode: 0o777, UID: 1000, GID: 1000, Nlink: 2, Revision: 1}, LedgerRevision: 1, Parent: &storage.Parent{Object: root, Revision: 1}},
			{Descriptor: storage.Descriptor{Object: file, Kind: fsapi.Regular, Creation: w.uuid("creation/f")}, Attr: fsapi.Attr{Object: file, Kind: fsapi.Regular, Mode: 0o644, UID: 1000, GID: 1000, Nlink: 1, Size: int64(len(data)), Revision: 1}, LedgerRevision: 1, References: []storage.Reference{{Parent: root, Name: "f", Revision: 1}}},
		}, Entries: []storage.Entry{{Parent: root, Name: "f", Revision: 1, Target: &file}}, Payloads: []storage.Payload{{Object: file, Size: int64(len(data)), SHA256: sha256.Sum256(data)}}}, Data: [][]byte{data}}
	slices.SortFunc(snap.Image.Objects, func(a, b storage.Object) int {
		return bytes.Compare(a.Attr.Object.Allocation[:], b.Attr.Object.Allocation[:])
	})
	return snap
}

// baselineView is the same baseline as the oracle's fixture input; it is
// never read back from the tested service.
func (w *World) baselineView() sim.ConcurrentView {
	root, file := w.Root(), w.File()
	return sim.ConcurrentView{Generation: w.uuid("trace"), CutKnown: true,
		Names: []sim.ConcurrentName{{Path: sim.ConcurrentPath{Volume: w.volume, Name: "."}, Object: root}, {Path: sim.ConcurrentPath{Volume: w.volume, Name: "f"}, Object: file}},
		Objects: []sim.ConcurrentObject{{ID: root, Kind: fsapi.Directory, Mode: 0o777, UID: 1000, GID: 1000, Nlink: 2},
			{ID: file, Kind: fsapi.Regular, Mode: 0o644, UID: 1000, GID: 1000, Nlink: 1, Size: int64(len(BaselineData)), Data: []byte(BaselineData)}}}
}
