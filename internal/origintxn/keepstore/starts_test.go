package keepstore

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"path"
	"reflect"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/storage"
	"git.buetow.org/homelabfs/internal/vfs"
)

const startDir = "recovery/starts"

// proven is a start with its images, as a node would have proved it.
type proven struct {
	origintxn.Start
	images []storage.Snapshot
}

// picture is an image of a volume with two files, one of which never changes.
func picture(volume record.UUID, changed string) storage.Snapshot {
	root, position := fsapi.ObjectID{Home: volume, Allocation: id(20)}, fsapi.Position{Volume: volume, Generation: id(9), Configuration: id(10), Epoch: 1}
	s := storage.Snapshot{Image: storage.Image{Version: 1, Volume: volume, Root: root, Position: position,
		Objects: []storage.Object{{Descriptor: storage.Descriptor{Object: root, Kind: fsapi.Directory, Creation: id(30)}, Attr: fsapi.Attr{Object: root, Kind: fsapi.Directory, Mode: 0o777, Nlink: 2, Revision: 1}, LedgerRevision: 1, Parent: &storage.Parent{Object: root, Revision: 1}}}}}
	for i, data := range []string{"always the same", changed} {
		file, name := fsapi.ObjectID{Home: volume, Allocation: id(byte(21 + i))}, string(rune('a'+i))
		s.Image.Objects = append(s.Image.Objects, storage.Object{Descriptor: storage.Descriptor{Object: file, Kind: fsapi.Regular, Creation: id(byte(31 + i))},
			Attr: fsapi.Attr{Object: file, Kind: fsapi.Regular, Mode: 0o644, Nlink: 1, Revision: 1, Size: int64(len(data))}, LedgerRevision: 1, References: []storage.Reference{{Parent: root, Name: name, Revision: 1}}})
		s.Image.Entries = append(s.Image.Entries, storage.Entry{Parent: root, Name: name, Revision: 1, Target: &file})
		s.Image.Payloads = append(s.Image.Payloads, storage.Payload{Object: file, Size: int64(len(data)), SHA256: storage.PayloadDigest([]byte(data))})
		s.Data = append(s.Data, []byte(data))
	}
	return s
}

// provenAt is a start at the slot serial of authority n behind the start before, over two volumes.
func provenAt(t *testing.T, n, serial uint64, before *proven, edits ...func(*proven)) *proven {
	t.Helper()
	a := authority(n)
	hash := hashOf(t, a)
	stream := record.OriginStream{Cluster: id(4), Volume: id(8), Generation: id(9), Configuration: id(10), Epoch: 1, Origin: id(1), Journal: id(14)}
	ref := func(at uint64, kind uint16) record.NormalRef {
		return record.NormalRef{Stream: stream, Sequence: at, Creator: a.Sequencer, Kind: kind, SHA256: record.Hash{byte(at), byte(kind)}}
	}
	k := record.SelectedRef{Slot: record.OrderedSlot{Authority: hash, Sequencer: a.Sequencer, Serial: serial}, Certificate: ref(3*serial, record.NormalSelectionKind)}
	last := ref(3*serial, record.NormalSelectionKind)
	p := &proven{}
	m := &p.Checkpoint.Manifest
	*m = record.ClosureCheckpoint{Checkpoint: id(15), Cluster: id(4), Closure: id(7), Authority: hash, Cut: k, IssuedThrough: serial,
		Sources:  []record.SourceCut{{Stream: stream, Anchor: 1, Through: 3 * serial, Last: &last}},
		Baseline: record.ArtifactRef{Name: "baseline", Length: 5, SHA256: record.Hash{1}, ChunkSize: record.ClosureChunkSize, ChunkRoot: record.Hash{2}}}
	if before != nil {
		m.Predecessor = &before.Digest
	}
	c := &p.Checkpoint.Mixed
	*c = record.MixedChain{Version: 3, Place: k, History: record.Hash{byte(serial)}, Highest: []record.AuthoritySerial{{Authority: hash, Serial: serial}}, Start: &record.MixedStart{Generation: 1}, Inside: &record.MixedInside{Baseline: record.Hash{9}}}
	for i := uint64(1); i <= n; i++ {
		if i < n {
			c.Highest = append(c.Highest, record.AuthoritySerial{Authority: hashOf(t, authority(i)), Serial: 20})
		}
		c.Start.Alive = append(c.Start.Alive, record.MixedAlive{Authority: hashOf(t, authority(i)), Nodes: []record.UUID{id(1)}})
	}
	for i := range 10*n + serial {
		x := record.MixedIdentity{Origin: a.Sequencer}
		binary.BigEndian.PutUint64(x.Operation[:], i+1)
		c.Identities = append(c.Identities, x)
	}
	for _, volume := range []record.UUID{id(8), id(9)} {
		m.Volumes = append(m.Volumes, record.VolumeCut{Volume: volume, Generation: id(9), Cut: k})
		p.images = append(p.images, picture(volume, fmt.Sprintf("slot %d of authority %d, volume %d", serial, n, volume[0])))
		raw, err := storage.EncodeImage(p.images[len(p.images)-1].Image, storage.Limits{})
		if err != nil {
			t.Fatal(err)
		}
		c.Start.Images = append(c.Start.Images, record.MixedImage{Volume: volume, SHA256: sha256.Sum256(raw)})
	}
	slices.SortFunc(c.Highest, func(a, b record.AuthoritySerial) int { return bytes.Compare(a.Authority[:], b.Authority[:]) })
	for _, edit := range edits {
		edit(p)
	}
	var err error
	if c.Start.Operations, err = record.OperationsOf(c.Identities); err != nil {
		t.Fatal(err)
	}
	if p.Digest, err = record.MixedClosureCheckpointDigest(p.Checkpoint); err != nil {
		t.Fatal(err)
	}
	return p
}

func openStarts(t *testing.T, b Backend, limits StartLimits) *Starts {
	t.Helper()
	s, err := OpenStarts(t.Context(), b, startDir, limits)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func keepAll(t *testing.T, s *Starts, all ...*proven) {
	t.Helper()
	for i, p := range all {
		if err := s.Keep(t.Context(), p.Start, p.images); err != nil {
			t.Fatalf("start %d: %v", i, err)
		}
	}
}

// is reports whether the last start of s is want, whole.
func (p *proven) is(s *Starts, ctx context.Context) error { //nolint:revive // reads as a sentence
	return p.loaded(s.Load(ctx))
}

func (p *proven) loaded(got *origintxn.Start, images []storage.Snapshot, ok bool, err error) error {
	if err != nil || !ok {
		return fmt.Errorf("loaded %v: %w", ok, errors.Join(err, errors.New("no start")))
	}
	if got.Digest != p.Digest {
		return fmt.Errorf("the start %x, want %x", got.Digest[:4], p.Digest[:4])
	}
	raw, errA := record.EncodeMixedClosureCheckpoint(got.Checkpoint)
	want, errB := record.EncodeMixedClosureCheckpoint(p.Checkpoint)
	if errA != nil || errB != nil || !bytes.Equal(raw, want) || !reflect.DeepEqual(got.Checkpoint.Mixed.Identities, p.Checkpoint.Mixed.Identities) || len(images) != len(p.images) {
		return errors.New("another checkpoint, table or number of images")
	}
	for i := range images {
		a, errA := storage.EncodeImage(images[i].Image, storage.Limits{})
		b, errB := storage.EncodeImage(p.images[i].Image, storage.Limits{})
		if errA != nil || errB != nil || !bytes.Equal(a, b) || !reflect.DeepEqual(images[i].Data, p.images[i].Data) {
			return fmt.Errorf("another image %d", i)
		}
	}
	return nil
}

// chainOf has two starts in the first authority and one in the third.
func chainOf(t *testing.T) []*proven {
	a := provenAt(t, 1, 4, nil)
	b := provenAt(t, 1, 9, a)
	return []*proven{a, b, provenAt(t, 3, 2, b)}
}

func TestStartsComeBackWhole(t *testing.T) {
	d, all := disk(t, 1, vfs.Lose), chainOf(t)
	s := openStarts(t, d, StartLimits{})
	if _, _, ok, err := s.Load(t.Context()); ok || err != nil {
		t.Fatal("a new store has a start", err)
	}
	for i, p := range all {
		slices.Reverse(p.images) // their order is no matter
		keepAll(t, s, p, all[0], p)
		slices.Reverse(p.images)
		if err := p.is(s, t.Context()); err != nil {
			t.Fatal(i, err)
		}
	}
	size := s.bytes
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if err := s.Keep(t.Context(), all[0].Start, all[0].images); err == nil {
		t.Error("a closed store keeps")
	}
	s = openStarts(t, d, StartLimits{})
	if err := all[2].is(s, t.Context()); err != nil {
		t.Fatal(err)
	}
	// Of each start a frame, a table, two images and two payloads, and the payload that all have.
	if len(s.names) != 3 || len(s.named) != 3*6+1 || len(s.loose) != 0 || s.bytes != size || s.bytes != stored(t, d) {
		t.Errorf("%d digests, %d parts, %d loose, %d bytes, before %d, on the disk %d", len(s.names), len(s.named), len(s.loose), s.bytes, size, stored(t, d))
	}
	for i, p := range all {
		slot := p.Checkpoint.Manifest.Cut.Slot
		if got, ok := s.Digest(slot.Authority, slot.Serial); !ok || got != p.Digest {
			t.Errorf("the digest of start %d: %v", i, ok)
		}
		if _, ok := s.Digest(slot.Authority, slot.Serial+1); ok {
			t.Error("a digest of a slot without a start")
		}
	}
}

// stored is the size of all files of the store.
func stored(t *testing.T, d *vfs.Simulator) (size int64) {
	t.Helper()
	for _, dir := range []string{"digests", "parts"} {
		for _, name := range filesOf(t, d, path.Join(startDir, dir)) {
			f, err := d.Open(t.Context(), path.Join(startDir, dir, name), 0, 0)
			if err != nil {
				t.Fatal(err)
			}
			info, err := f.(vfs.Statter).Stat(t.Context())
			if err = errors.Join(err, f.Close()); err != nil {
				t.Fatal(err)
			}
			size += info.Size
		}
	}
	return size
}

func filesOf(t *testing.T, d *vfs.Simulator, dir string) (out []string) {
	t.Helper()
	h, err := d.OpenDir(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	for {
		entries, err := h.ReadDir(t.Context(), 256)
		for _, e := range entries {
			out = append(out, e.Name)
		}
		if err != nil || len(entries) == 0 {
			_ = h.Close()
			return out
		}
	}
}

func TestStartsThatAreNotTheNextAreRefused(t *testing.T) {
	d, all := disk(t, 1, vfs.Lose), chainOf(t)
	s := openStarts(t, d, StartLimits{})
	keepAll(t, s, all[0], all[1])
	sibling := func(p *proven) { p.Checkpoint.Mixed.Start.Alive[0].Authority[0] ^= 1 }
	other := func(p *proven) { p.Checkpoint.Mixed.History[5]++ }
	bad := func(edit func(*proven)) *proven {
		p := provenAt(t, 1, 12, all[1])
		p.images = slices.Clone(p.images)
		edit(p)
		return p
	}
	for name, x := range map[string]struct {
		p    *proven
		want error
	}{
		"behind the one before the last":       {provenAt(t, 1, 12, all[0]), ErrNotNext},
		"behind none":                          {provenAt(t, 1, 12, nil), ErrNotNext},
		"at a slot below the last":             {provenAt(t, 1, 8, all[1]), ErrNotNext},
		"in a later authority, behind another": {provenAt(t, 2, 1, provenAt(t, 1, 12, all[1])), ErrNotNext},
		"another one at the last slot":         {provenAt(t, 1, 9, all[0], other), ErrDiffer},
		"another one at an earlier slot":       {provenAt(t, 1, 4, nil, other), ErrDiffer},
		"of another closure":                   {provenAt(t, 1, 12, all[1], func(p *proven) { p.Checkpoint.Manifest.Closure = id(3) }), ErrDiffer},
		"of another cluster":                   {provenAt(t, 1, 12, all[1], func(p *proven) { p.Checkpoint.Manifest.Cluster = id(3) }), ErrDiffer},
		"of another line of authorities":       {provenAt(t, 3, 1, all[1], sibling), ErrDiffer},
		"with another digest":                  {bad(func(p *proven) { p.Digest[0] ^= 1 }), origintxn.ErrContradiction},
		"without its table":                    {bad(func(p *proven) { p.Checkpoint.Mixed.Identities = nil }), origintxn.ErrContradiction},
		"with a table of other operations":     {bad(func(p *proven) { p.Checkpoint.Mixed.Identities[3].Operation[0] = 7 }), origintxn.ErrContradiction},
		"with one image":                       {bad(func(p *proven) { p.images = p.images[:1] }), origintxn.ErrContradiction},
		"with an image too many":               {bad(func(p *proven) { p.images = append(p.images, picture(id(3), "")) }), origintxn.ErrContradiction},
		"with a grant that is not over": {provenAt(t, 1, 12, all[1], func(p *proven) {
			p.Checkpoint.Manifest.Unresolved = []record.NormalRef{*p.Checkpoint.Manifest.Sources[0].Last}
		}), origintxn.ErrContradiction},
		"at a slot of another authority": {provenAt(t, 1, 12, all[1], func(p *proven) {
			p.Checkpoint.Manifest.Cut.Slot.Authority[0] ^= 1
			p.Checkpoint.Mixed.Place = p.Checkpoint.Manifest.Cut
		}), origintxn.ErrContradiction},
		"with one image twice":    {bad(func(p *proven) { p.images[1] = p.images[0] }), origintxn.ErrContradiction},
		"with an image of before": {bad(func(p *proven) { p.images[1] = all[0].images[1] }), origintxn.ErrContradiction},
		"with another payload": {bad(func(p *proven) {
			p.images[1].Data = slices.Clone(p.images[1].Data)
			p.images[1].Data[1] = bytes.ToUpper(p.images[1].Data[1])
		}), fsapi.IO},
		"that names one volume less in the images": {provenAt(t, 1, 12, all[1], func(p *proven) {
			p.images, p.Checkpoint.Mixed.Start.Images = p.images[:1], p.Checkpoint.Mixed.Start.Images[:1]
		}), origintxn.ErrContradiction},
		"behind a whole authority":                 {provenAt(t, 1, 12, all[1], func(p *proven) { p.Checkpoint.Mixed.Version, p.Checkpoint.Mixed.Inside = 2, nil }), origintxn.ErrUnsupported},
		"with a slot open":                         {provenAt(t, 1, 12, all[1], func(p *proven) { p.Checkpoint.Manifest.IssuedThrough++ }), origintxn.ErrContradiction},
		"of an authority that is not the last one": {provenAt(t, 2, 1, all[1], func(p *proven) { slices.Reverse(p.Checkpoint.Mixed.Start.Alive) }), origintxn.ErrContradiction},
	} {
		if err := s.Keep(t.Context(), x.p.Start, x.p.images); !errors.Is(err, x.want) {
			t.Errorf("%s: %v, want %v", name, err, x.want)
		}
	}
	if err := all[1].is(s, t.Context()); err != nil {
		t.Error("behind the refusals:", err)
	}
	if n := len(filesOf(t, d, startDir+"/parts")); n != 2*6+1 {
		t.Errorf("a refused start left a file: %d", n)
	}
	keepAll(t, s, all[2])
	if err := s.Keep(t.Context(), provenAt(t, 2, 1, all[2]).Start, provenAt(t, 2, 1, all[2]).images); !errors.Is(err, ErrNotNext) {
		t.Errorf("in an authority before the last: %v", err)
	}
	late := openStarts(t, disk(t, 1, vfs.Lose), StartLimits{})
	if err := late.Keep(t.Context(), all[1].Start, all[1].images); !errors.Is(err, ErrNotNext) {
		t.Errorf("the second one in a new store: %v", err)
	}
}

// The power goes at each step of a Keep. Behind it the last start is the new one, whole, or the one
// before it, and it is the new one if Keep had said so. The same Keep then completes it.
func TestAPowerCutLeavesTheStartOfBeforeOrTheNewOne(t *testing.T) {
	all := chainOf(t)
	slot := all[0].Checkpoint.Manifest.Cut.Slot
	for _, loss := range []vfs.LossMode{vfs.Lose, vfs.Keep, vfs.Tear, vfs.Random} {
		t.Run(fmt.Sprint(loss), func(t *testing.T) {
			t.Parallel()
			seen, left := map[bool]int{}, 0
			for at := 1; ; at++ {
				d := disk(t, uint64(at), loss) //nolint:gosec // small
				f := &failing{Simulator: d}
				s := openStarts(t, f, StartLimits{})
				keepAll(t, s, all[0])
				f.at, f.ops = at, 0
				err := s.Keep(t.Context(), all[1].Start, all[1].images)
				if err != nil {
					if !errors.Is(err, errCut) || !errors.Is(err, ErrUncertain) {
						t.Fatal(err)
					}
					if _, _, _, err := s.Load(t.Context()); !errors.Is(err, ErrUncertain) {
						t.Fatalf("a store is read after a failed write: %v", err)
					}
					if _, ok := s.Digest(slot.Authority, slot.Serial); ok {
						t.Fatal("a digest of a store that failed")
					}
				}
				d.Crash()
				s = openStarts(t, d, StartLimits{})
				left += len(s.loose)
				isNew := len(s.names) == 2
				want := all[0]
				if isNew {
					want = all[1]
				}
				if errL := want.is(s, t.Context()); errL != nil || err == nil && !isNew {
					t.Fatalf("cut %d: the new one %v: %v", at, isNew, errL)
				}
				seen[isNew]++
				keepAll(t, s, all[1], all[2])
				if errL := all[2].is(s, t.Context()); errL != nil {
					t.Fatalf("cut %d: gone on: %v", at, errL)
				}
				if n := len(filesOf(t, d, startDir+"/parts")); n != 3*6+1 {
					t.Fatalf("cut %d: %d parts", at, n)
				}
				if err == nil {
					break
				}
				if at > 200 {
					t.Fatal("the cuts do not end")
				}
			}
			if seen[false] == 0 || left == 0 {
				t.Errorf("%v, %d parts were left", seen, left)
			}
		})
	}
}

func TestDamagedStartsAreRefused(t *testing.T) {
	all := chainOf(t)
	last := all[2].Checkpoint.Mixed.Start
	frame, err := record.EncodeMixedClosureCheckpoint(all[2].Checkpoint)
	if err != nil {
		t.Fatal(err)
	}
	parts := map[string]string{"frame": hashName(sha256.Sum256(frame)), "table": hashName(last.Operations.SHA256), "image": hashName(last.Images[1].SHA256),
		"payload": payloadName(all[2].images[1].Image.Payloads[1].SHA256), "payload that all have": payloadName(all[2].images[1].Image.Payloads[0].SHA256)}
	kept := func(t *testing.T) *vfs.Simulator {
		d := disk(t, 1, vfs.Lose)
		s := openStarts(t, d, StartLimits{})
		keepAll(t, s, all...)
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
		return d
	}
	damaged := func(name string, d *vfs.Simulator) error {
		t.Helper()
		s, err := OpenStarts(t.Context(), d, startDir, StartLimits{})
		if err == nil {
			var ok bool
			_, _, ok, err = s.Load(t.Context())
			if ok {
				t.Errorf("%s: there is a start", name)
			}
			_ = s.Close()
		}
		if !errors.Is(err, ErrCorrupt) {
			t.Errorf("%s: %v", name, err)
		}
		return err
	}
	for name, part := range parts {
		file := path.Join(startDir, "parts", part)
		d := kept(t)
		if err := write(t.Context(), d, file, []byte{0xff}, 4); err != nil {
			t.Fatal(err)
		}
		if err := damaged("a changed byte in the "+name, d); err == nil || !strings.Contains(err.Error(), part+" has other bytes than its name says") {
			t.Errorf("a changed byte in the %s: %v", name, err)
		}
		d = kept(t)
		if err := write(t.Context(), d, file, []byte{0}, 1<<20); err != nil {
			t.Fatal(err)
		}
		_ = damaged("a longer "+name, d)
		d = kept(t)
		if err := d.Unlink(t.Context(), file); err != nil {
			t.Fatal(err)
		}
		if _, err := OpenStarts(t.Context(), d, startDir, StartLimits{}); !errors.Is(err, ErrCorrupt) {
			t.Errorf("no %s: %v", name, err)
		}
		d = kept(t)
		s := openStarts(t, d, StartLimits{})
		if err := d.Unlink(t.Context(), file); err != nil {
			t.Fatal(err)
		}
		if _, _, _, err := s.Load(t.Context()); !errors.Is(err, ErrCorrupt) {
			t.Errorf("the %s goes below an open store: %v", name, err)
		}
		if err := s.Keep(t.Context(), all[2].Start, all[2].images); !errors.Is(err, ErrCorrupt) {
			t.Errorf("the %s is gone, and the start counts as kept: %v", name, err)
		}
	}
	d := kept(t) // the next start rests on a payload of before that is damaged
	if err := write(t.Context(), d, path.Join(startDir, "parts", parts["payload that all have"]), []byte{0xff}, 4); err != nil {
		t.Fatal(err)
	}
	next := provenAt(t, 3, 5, all[2])
	if err := openStarts(t, d, StartLimits{}).Keep(t.Context(), next.Start, next.images); !errors.Is(err, ErrCorrupt) {
		t.Errorf("a start over a damaged payload: %v", err)
	}
	digests := filesOf(t, kept(t), startDir+"/digests")
	slices.Sort(digests)
	d = kept(t)
	if err := d.Unlink(t.Context(), path.Join(startDir, "digests", digests[1])); err != nil {
		t.Fatal(err)
	}
	_ = damaged("the digest in the middle is gone", d)
	d = kept(t)
	if err := write(t.Context(), d, path.Join(startDir, "digests", digests[2]), []byte{0xff}, 9); err != nil {
		t.Fatal(err)
	}
	_ = damaged("a changed digest", d)
	d = kept(t)
	if err := write(t.Context(), d, path.Join(startDir, "parts", "mine"), []byte{1}, 0); err != nil {
		t.Fatal(err)
	}
	_ = damaged("a file of somebody else", d)

	// Digests that are sound each, but do not follow each other.
	d = disk(t, 1, vfs.Lose)
	s := openStarts(t, d, StartLimits{})
	keepAll(t, s, all[0])
	s.kept = nil
	lone := provenAt(t, 1, 9, nil)
	keepAll(t, s, lone)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	_ = damaged("a chain that is broken", d)
}

func TestLimitsOfStarts(t *testing.T) {
	all := chainOf(t)
	d := disk(t, 1, vfs.Lose)
	s := openStarts(t, d, StartLimits{})
	keepAll(t, s, all[0])
	one := s.bytes
	keepAll(t, s, all[1])
	two := s.bytes
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenStarts(t.Context(), d, startDir, StartLimits{Limits: Limits{Bytes: two - 1}}); !errors.Is(err, ErrFull) {
		t.Errorf("more is there than the limit: %v", err)
	}
	for name, x := range map[string]struct {
		limits Limits
		full   bool
	}{"bytes": {Limits{Bytes: two - 1}, true}, "just enough": {Limits{Bytes: two}, false}, "starts": {Limits{Records: 1}, true}} {
		d := disk(t, 1, vfs.Lose)
		s := openStarts(t, d, StartLimits{Limits: x.limits})
		keepAll(t, s, all[0])
		err := s.Keep(t.Context(), all[1].Start, all[1].images)
		if errors.Is(err, ErrFull) != x.full || !x.full && err != nil {
			t.Errorf("%s: %v", name, err)
		}
		if !x.full {
			continue
		}
		if err := all[0].is(s, t.Context()); err != nil || s.bytes != one || stored(t, d) != one {
			t.Errorf("%s: a full store: %v, %d bytes, %d on the disk", name, err, s.bytes, stored(t, d))
		}
	}
	// A Keep that its caller ends anywhere leaves the store as it was, and it goes on.
	left, next := 0, provenAt(t, 1, 11, all[0])
	for after := 0; ; after++ {
		d = disk(t, 1, vfs.Lose)
		s = openStarts(t, d, StartLimits{})
		keepAll(t, s, all[0])
		err := s.Keep(&ending{Context: t.Context(), after: after}, all[1].Start, all[1].images)
		if err == nil {
			break
		}
		if !errors.Is(err, context.Canceled) || errors.Is(err, ErrUncertain) {
			t.Fatal(err)
		}
		if err := all[0].is(s, t.Context()); err != nil {
			t.Fatalf("behind an ended Keep: %v", err)
		}
		left = max(left, len(s.loose))
		keepAll(t, s, next) // another one: the parts that were left are of no use
		if err := next.is(s, t.Context()); err != nil || len(s.loose) != 0 || s.bytes != stored(t, d) {
			t.Fatalf("%v, %d loose", err, len(s.loose))
		}
	}
	if left != 6 {
		t.Errorf("at most %d parts were left", left)
	}
}

// ending is a context that ends after some looks at it.
type ending struct {
	context.Context
	after int
}

func (e *ending) Err() error {
	if e.after--; e.after < 0 {
		return context.Canceled
	}
	return nil
}

func TestStartsAreAloneInTheirDirectory(t *testing.T) {
	d := disk(t, 1, vfs.Lose)
	s := openStarts(t, d, StartLimits{})
	if _, err := OpenStarts(t.Context(), d, startDir, StartLimits{}); !errors.Is(err, vfs.ErrLocked) {
		t.Errorf("a second store: %v", err)
	}
	keepAll(t, s, provenAt(t, 1, 1, nil))
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenTakeovers(t.Context(), d, startDir+"/digests", Limits{}); !errors.Is(err, ErrCorrupt) {
		t.Errorf("starts as takeovers: %v", err)
	}
	if _, err := OpenTakeovers(t.Context(), d, startDir, Limits{}); !errors.Is(err, ErrCorrupt) {
		t.Errorf("the directory of starts as one of takeovers: %v", err)
	}
	for _, name := range filesOf(t, d, startDir+"/parts") {
		if !isPart(name) || isPart(strings.ToUpper(name)) || isPart(name[1:]) {
			t.Errorf("the name %q", name)
		}
	}
}

// The A of a later authority did not have the last start of this node. Its first start goes on from the
// one that it had, or from none, and the next ones from that. The one that was left out stays, and can
// be loaded, but nothing goes on from it any more.
func TestTheChainGoesOnWithoutAStartThatTheNextADidNotHave(t *testing.T) {
	all := chainOf(t)
	for name, base := range map[string]*proven{"the one before": all[0], "none": nil} {
		d := disk(t, 1, vfs.Lose)
		s := openStarts(t, d, StartLimits{})
		keepAll(t, s, all[0], all[1])
		first := provenAt(t, 2, 1, base)
		next := provenAt(t, 2, 5, first)
		keepAll(t, s, first)
		for what, x := range map[string]*proven{"the one left out": provenAt(t, 2, 5, all[1]), "one of before": provenAt(t, 2, 5, all[0]), "none": provenAt(t, 2, 5, nil)} {
			if err := s.Keep(t.Context(), x.Start, x.images); !errors.Is(err, ErrNotNext) {
				t.Errorf("behind %s, the next names %s: %v", name, what, err)
			}
		}
		keepAll(t, s, next)
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
		d.Crash()
		s = openStarts(t, d, StartLimits{})
		if err := next.is(s, t.Context()); err != nil {
			t.Errorf("behind %s: %v", name, err)
		}
		for _, x := range []*proven{all[0], all[1], first, next} {
			if err := x.loaded(s.LoadDigest(t.Context(), x.Digest)); err != nil {
				t.Errorf("behind %s: start %x: %v", name, x.Digest[:4], err)
			}
		}
		if _, _, ok, err := s.LoadDigest(t.Context(), record.Hash{1}); ok || err != nil {
			t.Errorf("a start that nobody kept: %v %v", ok, err)
		}
	}
}
