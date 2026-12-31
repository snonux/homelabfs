package keepstore

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/storage"
	"git.buetow.org/homelabfs/internal/vfs"
)

// ErrNotNext refuses a start that does not go on from the last one that is kept.
var ErrNotNext = errors.New("the start does not go on from the last one that is kept")

// Starts keeps the starts inside an authority that this node proved, in their order
// (docs/spec/Transactions/12-a-checkpoint-while-a-runs.md, item 13).
//
// It has three directories. In parts is a file for the frame of each checkpoint, for its table of
// operations, for each image and for each payload of an image, each named by its own hash. In
// digests is a file for each start, with the start's digest and the name of its frame. That file is
// the commit: it is written once all parts are durable. So a power cut leaves the starts of before,
// or the new one as well and whole. Parts that no digest names are what is left of a Keep that was
// cut; the next Keep removes them. DropOld removes old starts. The loss of the last digest file
// looks the same, and is seen only if agreed names that start (ErrCorrupt). In agreed is a file for
// each start of which this node knows that every node keeps it (Agree).
//
// origintxn.Start asks that the digest comes from no store that the checkpoint comes from. That is
// about a checkpoint that somebody else made: a digest beside it says nothing. This store is the
// node's own note of what its own prefix proved (StartInside), so Keep must get nothing else, and
// no node may take the directory of another one for its own. On the way back the digest finds damage
// and nothing more. That the proof was right is for the comparison with the other nodes' digests.
//
// Bytes is 1 GiB by default here, over all files. A payload or image that did not change since an
// earlier start is there once; frame and table are written anew each time. ErrFull refuses more.
//
// It is of one closure, and the only user of its directory until Close.
type Starts struct {
	files        // the digests
	parts  files // only its directory is used
	agreed files // the notes of Agree
	last   int   // of kept, the last one with such a note, or -1
	images storage.Limits
	noted  []record.Hash   // of agreed, as its names
	kept   []keptStart     // as names
	named  map[string]bool // the parts of kept
	loose  map[string]bool // the parts that no digest names
}

// StartLimits bound a store of starts. Images are the limits of the catalogs.
type StartLimits struct {
	Limits
	Images storage.Limits
}

type keptStart struct {
	cluster, closure record.UUID
	line             []record.Hash // the authorities up to the one that it is inside of
	serial           uint64
	digest           record.Hash
	predecessor      *record.Hash
	highest          map[record.Hash]uint64 // of each authority in line
	sources          []record.SourceCut
	parts            map[string]int64 // its files in parts, with their sizes
}

// part is one file of parts. A payload is named by storage.PayloadDigest, all else by SHA-256.
type part struct {
	name string
	raw  []byte
}

// OpenStarts opens or creates the store in dir. It reads each digest, frame and image, and looks
// whether each other part is there. The bytes of those are read by Load.
func OpenStarts(ctx context.Context, b Backend, dir string, limits StartLimits) (_ *Starts, retErr error) {
	if limits.Bytes == 0 {
		limits.Bytes = 1 << 30
	}
	s := &Starts{images: limits.Images, last: -1, named: map[string]bool{}, loose: map[string]bool{}}
	s.drops, s.agreed.drops = true, true
	var notes []startNote
	if err := s.open(ctx, b, path.Join(dir, "digests"), limits.Limits, func(raw []byte) error {
		n, err := decodeStartNote(raw)
		notes = append(notes, n)
		return err
	}); err != nil {
		return nil, err
	}
	defer func() {
		if retErr != nil {
			retErr = errors.Join(fmt.Errorf("keepstore: %w", retErr), s.Close())
		}
	}()
	s.parts = files{b: b, dir: path.Join(dir, "parts"), limits: s.limits}
	if err := makeDir(ctx, b, s.parts.dir); err != nil {
		return nil, err
	}
	if err := s.listParts(ctx); err != nil {
		return nil, err
	}
	for _, n := range notes {
		if err := s.reopen(ctx, n); err != nil {
			return nil, fmt.Errorf("start %x: %w", n.digest[:4], err)
		}
	}
	if err := s.agreed.open(ctx, b, path.Join(dir, "agreed"), Limits{Records: s.limits.Records}, s.reagree); err != nil {
		return nil, fmt.Errorf("the agreed starts: %w", err)
	}
	return s, nil
}

func (s *Starts) listParts(ctx context.Context) (retErr error) {
	d, err := s.b.OpenDir(ctx, s.parts.dir)
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, d.Close()) }()
	for {
		entries, err := d.ReadDir(ctx, 256)
		for _, e := range entries {
			if e.Name != temporary && !isPart(e.Name) {
				return fmt.Errorf("%w: a file that is not its own: %q", ErrCorrupt, e.Name)
			}
			s.loose[e.Name] = true
		}
		if errors.Is(err, io.EOF) || err == nil && len(entries) == 0 {
			return nil
		}
		if err != nil {
			return err
		}
	}
}

// reopen takes the start that n names, whose parts must all be there.
func (s *Starts) reopen(ctx context.Context, n startNote) error {
	frame, err := s.part(ctx, hashName(n.frame))
	if err != nil {
		return err
	}
	cp, err := record.DecodeMixedClosureCheckpoint(frame)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrCorrupt, err)
	}
	k, err := keptOf(origintxn.Start{Checkpoint: cp, Digest: n.digest})
	if err == nil {
		err = s.follows(k, s.first > 1)
	}
	if err != nil {
		return fmt.Errorf("%w: %w", ErrCorrupt, err)
	}
	sizes := map[string]int64{hashName(n.frame): int64(len(frame)), hashName(cp.Mixed.Start.Operations.SHA256): tableSize(cp.Mixed.Start.Operations.Count)}
	for _, x := range cp.Mixed.Start.Images {
		raw, image, err := s.image(x, func(name string) ([]byte, error) { return s.part(ctx, name) })
		if err != nil {
			return err
		}
		sizes[hashName(x.SHA256)] = int64(len(raw))
		for _, p := range image.Payloads {
			sizes[payloadName(p.SHA256)] = p.Size
		}
	}
	k.parts = sizes
	for name, size := range sizes {
		if !s.named[name] && !s.loose[name] {
			return fmt.Errorf("%w: its part %s is gone", ErrCorrupt, name)
		}
		if !s.named[name] {
			s.bytes += size
		}
		s.named[name] = true
		delete(s.loose, name)
	}
	if s.bytes > s.limits.Bytes {
		return fmt.Errorf("%w: the starts have more than %d bytes", ErrFull, s.limits.Bytes)
	}
	s.kept = append(s.kept, k)
	return nil
}

// Keep makes a start durable that this node proved, with its images: first all parts, then its
// digest. It returns nil only then. The same one again writes nothing and reads it. It refuses a start that is
// not whole (origintxn.ErrContradiction), one that is not inside an authority
// (origintxn.ErrUnsupported), one that does not name the last one of its authority that is kept as its
// predecessor, or lies at or below it (ErrNotNext), and one of another closure or line of authorities, or
// another one at the same slot, or one that has less of an authority before than a kept one (ErrDiffer).
//
// The first start of an authority may name any one of the authorities before, or none: the A of that
// authority says which. This node can have one more than that A had when it took over, and the chain
// then goes on without it. Nothing was trimmed for such a start, since not every node had it.
func (s *Starts) Keep(ctx context.Context, start origintxn.Start, images []storage.Snapshot) error {
	return s.keep(ctx, start, images, false)
}

// adopt is Keep for a start that this node did not prove (Take). In a store without a start it may name one before it: the
// store then begins at it, as one whose earlier starts were removed.
func (s *Starts) adopt(ctx context.Context, start origintxn.Start, images []storage.Snapshot) error {
	return s.keep(ctx, start, images, true)
}

func (s *Starts) keep(ctx context.Context, start origintxn.Start, images []storage.Snapshot, adopt bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return s.err
	}
	k, parts, err := s.partsOf(start, images)
	if err != nil {
		return fmt.Errorf("keepstore: %w", err)
	}
	if i := s.at(k.digest); i >= 0 {
		if _, _, err := s.whole(ctx, i); err != nil {
			return fmt.Errorf("keepstore: start %x: %w", k.digest[:4], err)
		}
		return nil
	}
	adopt = adopt && len(s.kept) == 0 && k.predecessor != nil
	if err := s.follows(k, adopt); err != nil {
		return fmt.Errorf("keepstore: %w", err)
	}
	note := startNote{digest: k.digest, frame: digestBytes(parts[len(parts)-1].raw)}.encode()
	fresh, size, err := s.missing(ctx, parts)
	if err != nil {
		return fmt.Errorf("keepstore: %w", err)
	}
	if s.bytes+size+int64(len(note)) > s.limits.Bytes || len(s.names) >= s.limits.Records {
		return fmt.Errorf("keepstore: %w: %d starts and %d bytes are the limit", ErrFull, s.limits.Records, s.limits.Bytes)
	}
	if err := s.write(ctx, fresh); err != nil {
		return err
	}
	put := s.put
	if adopt {
		put = s.putSecond
	}
	if err := put(ctx, [][]byte{note}); err != nil {
		return err
	}
	k.parts = map[string]int64{}
	for _, p := range parts {
		k.parts[p.name] = int64(len(p.raw))
	}
	for _, p := range fresh {
		s.named[p.name] = true
		delete(s.loose, p.name)
	}
	s.bytes, s.kept = s.bytes+size, append(s.kept, k)
	return nil
}

// Load returns the last start that is kept, whole, with its images in the order of their volumes,
// and false if there is none. Each hash is checked. If it is damaged there is an error, and never
// an earlier one in its place: the journals may be trimmed up to the last one.
func (s *Starts) Load(ctx context.Context) (*origintxn.Start, []storage.Snapshot, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return nil, nil, false, s.err
	}
	if len(s.names) == 0 {
		return nil, nil, false, nil
	}
	start, images, err := s.whole(ctx, len(s.names)-1)
	if err != nil {
		return nil, nil, false, fmt.Errorf("keepstore: the last start: %w", err)
	}
	return start, images, true, nil
}

// LoadDigest is Load for the start with this digest, which need not be the last one.
func (s *Starts) LoadDigest(ctx context.Context, digest record.Hash) (*origintxn.Start, []storage.Snapshot, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return nil, nil, false, s.err
	}
	i := s.at(digest)
	if i < 0 {
		return nil, nil, false, nil
	}
	start, images, err := s.whole(ctx, i)
	if err != nil {
		return nil, nil, false, fmt.Errorf("keepstore: start %x: %w", digest[:4], err)
	}
	return start, images, true, nil
}

// Digest names the start that is kept at the slot serial of an authority. Every node that proved it
// has the same one.
func (s *Starts) Digest(authority record.Hash, serial uint64) (digest record.Hash, ok bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := slices.IndexFunc(s.kept, func(k keptStart) bool { return k.line[len(k.line)-1] == authority && k.serial == serial })
	if i < 0 || s.err != nil {
		return record.Hash{}, false
	}
	return s.kept[i].digest, true
}

func (s *Starts) whole(ctx context.Context, i int) (*origintxn.Start, []storage.Snapshot, error) {
	raw, err := s.one(ctx, s.names[i], s.limits.Bytes)
	if err != nil {
		return nil, nil, err
	}
	n, err := decodeStartNote(raw)
	if err != nil {
		return nil, nil, fmt.Errorf("%w: %w", ErrCorrupt, err)
	}
	if raw, err = s.part(ctx, hashName(n.frame)); err != nil {
		return nil, nil, err
	}
	return s.assemble(&n.digest, raw, func(name string) ([]byte, error) { return s.part(ctx, name) })
}

// assemble is a start from its frame and its other parts, each of which part gives with the bytes that its name says. digest is
// what it has to have, or nil.
func (s *Starts) assemble(digest *record.Hash, frame []byte, part func(name string) ([]byte, error)) (*origintxn.Start, []storage.Snapshot, error) {
	cp, err := record.DecodeMixedClosureCheckpoint(frame)
	if err != nil {
		return nil, nil, fmt.Errorf("%w: %w", ErrCorrupt, err)
	}
	own, err := record.MixedClosureCheckpointDigest(cp)
	if err == nil && digest != nil {
		own = *digest // keptOf compares
	}
	if err == nil {
		_, err = keptOf(origintxn.Start{Checkpoint: cp, Digest: own})
	}
	if err != nil {
		return nil, nil, fmt.Errorf("%w: %w", ErrCorrupt, err)
	}
	raw, err := part(hashName(cp.Mixed.Start.Operations.SHA256))
	if err != nil {
		return nil, nil, err
	}
	if cp, err = record.WithMixedOperations(cp, raw); err != nil {
		return nil, nil, fmt.Errorf("%w: %w", ErrCorrupt, err)
	}
	var images []storage.Snapshot
	for _, x := range cp.Mixed.Start.Images {
		_, image, err := s.image(x, part)
		if err != nil {
			return nil, nil, err
		}
		snapshot := storage.Snapshot{Image: image}
		for _, p := range image.Payloads {
			data, err := part(payloadName(p.SHA256))
			if err != nil {
				return nil, nil, err
			}
			snapshot.Data = append(snapshot.Data, data)
		}
		images = append(images, snapshot)
	}
	start := origintxn.Start{Checkpoint: cp, Digest: own}
	if _, _, err := s.partsOf(start, images); err != nil {
		return nil, nil, fmt.Errorf("%w: %w", ErrCorrupt, err)
	}
	return &start, images, nil
}

func (s *Starts) image(x record.MixedImage, part func(name string) ([]byte, error)) ([]byte, storage.Image, error) {
	raw, err := part(hashName(x.SHA256))
	if err != nil {
		return nil, storage.Image{}, err
	}
	image, err := storage.DecodeFloored(raw, s.images)
	if err != nil {
		return nil, storage.Image{}, fmt.Errorf("%w: the image of volume %x: %w", ErrCorrupt, x.Volume[:4], err)
	}
	return raw, image, nil
}

// part reads one part and holds its bytes against its name.
func (s *Starts) part(ctx context.Context, name string) ([]byte, error) {
	raw, err := s.parts.read(ctx, name, s.limits.Bytes)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("%w: the part %s is gone", ErrCorrupt, name)
	}
	if err != nil {
		return nil, err
	}
	if nameOf(name, raw) != name {
		return nil, fmt.Errorf("%w: the part %s has other bytes than its name says", ErrCorrupt, name)
	}
	return raw, nil
}

// missing are the parts that no kept start has, each once, and their size. One that is there has to
// be sound: the new start rests on it.
func (s *Starts) missing(ctx context.Context, parts []part) (out []part, size int64, err error) {
	seen := map[string]bool{}
	for _, p := range parts {
		if seen[p.name] {
			continue
		}
		seen[p.name] = true
		if !s.named[p.name] {
			out, size = append(out, p), size+int64(len(p.raw))
			continue
		}
		if _, err := s.part(ctx, p.name); err != nil {
			return nil, 0, err
		}
	}
	return out, size, nil
}

// write removes what a cut Keep left, and makes the parts durable.
func (s *Starts) write(ctx context.Context, parts []part) error {
	if err := s.unlinkLoose(ctx); err != nil {
		return err
	}
	for _, p := range parts {
		if err := ctx.Err(); err != nil {
			return err // what is written so far is loose
		}
		s.loose[p.name] = true
		if err := vfs.PublishFile(context.WithoutCancel(ctx), s.b, path.Join(s.parts.dir, temporary), path.Join(s.parts.dir, p.name), p.raw, nil); err != nil {
			return s.uncertain(err)
		}
	}
	return nil
}

func (s *Starts) unlinkLoose(ctx context.Context) error {
	for name := range s.loose {
		if err := s.b.Unlink(ctx, path.Join(s.parts.dir, name)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return s.uncertain(err)
		}
		delete(s.loose, name)
	}
	return nil
}

func (s *Starts) uncertain(err error) error {
	s.err = fmt.Errorf("keepstore: %w: %w", ErrUncertain, err)
	return s.err
}

// follows holds k against the last start that is kept. cut: starts were removed since k was kept, and the one that it
// names can be among them.
func (s *Starts) follows(k keptStart, cut bool) error {
	if len(s.kept) == 0 {
		if k.predecessor != nil && !cut {
			return fmt.Errorf("%w: it names a start before it, and none is kept", ErrNotNext)
		}
		return nil
	}
	x := s.kept[len(s.kept)-1]
	if x.cluster != k.cluster || x.closure != k.closure {
		return fmt.Errorf("%w: a start of another closure", ErrDiffer)
	}
	n := min(len(x.line), len(k.line))
	if !slices.Equal(x.line[:n], k.line[:n]) {
		return fmt.Errorf("%w: the start speaks of other authorities than the last one", ErrDiffer)
	}
	for _, y := range s.kept {
		if of := y.line[len(y.line)-1]; len(k.line) > len(y.line) && k.highest[of] < y.serial {
			return fmt.Errorf("%w: it knows authority %x up to slot %d, and a start at its slot %d is kept, so slots are lost", ErrDiffer, of[:4], k.highest[of], y.serial)
		}
		if slices.Equal(y.line, k.line) && y.serial == k.serial {
			return fmt.Errorf("%w: slot %d has the start %x and %x", ErrDiffer, k.serial, y.digest[:4], k.digest[:4])
		}
	}
	if len(k.line) < len(x.line) || len(k.line) == len(x.line) && k.serial < x.serial {
		return fmt.Errorf("%w: it lies below that one", ErrNotNext)
	}
	if len(k.line) > len(x.line) {
		if k.predecessor != nil && !cut && !slices.ContainsFunc(s.kept, func(y keptStart) bool { return y.digest == *k.predecessor }) {
			return fmt.Errorf("%w: it names %x, which is not kept", ErrNotNext, k.predecessor[:4])
		}
		return nil
	}
	if k.predecessor == nil || *k.predecessor != x.digest {
		return fmt.Errorf("%w: it does not name %x as the one before it", ErrNotNext, x.digest[:4])
	}
	return nil
}
