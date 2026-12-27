package closurestore

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"strings"
	"sync"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Backend is the private storage root the store shares with the journals. Its
// lock keeps a second store out of a directory, in another process too.
type Backend interface {
	segment.Backend
	vfs.Locker
}

var (
	// ErrCorrupt marks a present file that does not verify, or one that a
	// durable file names and that is missing. Nothing is repaired, except by a store
	// that OpenHealing opened.
	ErrCorrupt = errors.New("closure store: corrupt")
	// ErrUncertain marks a rename whose durability is unknown: every later
	// call fails until the store is opened again.
	ErrUncertain = errors.New("closure store: uncertain publication")
	// ErrRefused marks a manifest that may not become current.
	ErrRefused = errors.New("closure store: publication refused")

	errClosed = errors.New("closure store: closed")
	// errForeign is a whole pointer that is not this closure's. It belongs to somebody, so
	// nothing is ever written over it.
	errForeign = errors.New("the pointer is of another closure")
	// errMeanwhile is what a reader without the lock also finds in a sound store, when the
	// producer gives a name to another file between two of its steps.
	errMeanwhile = errors.New("the store may have been written meanwhile")
)

// readLooks is how often ReadCurrent looks before errMeanwhile counts as damage. The producer
// renames once in a while, so already a second look at a sound store hardly meets another one.
const readLooks = 5

// Root holds every closure's directory, beside origin-v3 and replica-v3.
const Root = "closure-v3"

// MaxArtifact bounds one artifact, which is read and written as a whole.
const MaxArtifact = 1 << 30

const (
	pointerName = "CURRENT"
	tempPrefix  = "tmp-"
)

// Store is the only user of its directory from Open to Close: it holds the
// directory's lock.
type Store struct {
	mu               sync.Mutex
	b                Backend
	lock             io.Closer // nil once closed
	dir              string
	cluster, closure record.UUID
	current          *Checkpoint
	durable          map[record.ArtifactRef]bool // known durable in this lifetime
	archived         map[archiveKey]record.ArchiveRef
	absent           map[archiveKey]bool                 // FindArchived found no artifact
	room             func(context.Context, uint64) error // LimitRoom
	err              error
	heal             *healer // nil unless OpenHealing opened it
}

// Close gives the directory back to a later Open; every other call fails from
// then on. It writes nothing, also after ErrUncertain.
func (s *Store) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.lock == nil {
		return nil
	}
	lock := s.lock
	s.lock, s.err = nil, errClosed
	return lock.Close()
}

// Checkpoint is one published manifest with its digest D and exact object.
type Checkpoint struct {
	Digest   record.Hash
	Manifest record.ClosureCheckpoint
	Object   []byte
}

// Open opens or creates the store of one closure. It syncs the directory
// before it reads a name: one it finds may come from a rename that an earlier
// lifetime never made durable. The bytes behind a name always were. While
// another store of the directory is open it fails with vfs.ErrLocked. Once the
// store is verified, Open removes the temporary files of earlier lifetimes; a
// store that it refuses keeps every file.
func Open(ctx context.Context, b Backend, cluster, closure record.UUID) (*Store, error) {
	return open(ctx, b, cluster, closure, nil)
}

func open(ctx context.Context, b Backend, cluster, closure record.UUID, heal *healer) (_ *Store, retErr error) {
	if b == nil || cluster == (record.UUID{}) || closure == (record.UUID{}) {
		return nil, errors.New("closure store: incomplete identity")
	}
	dir, err := makeDirectory(ctx, b, Root, cluster.String(), closure.String())
	if err != nil {
		return nil, err
	}
	lock, err := b.LockDir(ctx, dir)
	if err != nil {
		return nil, fmt.Errorf("closure store: %w", err)
	}
	defer func() {
		if retErr != nil {
			retErr = errors.Join(retErr, lock.Close())
		}
	}()
	if err := b.SyncDir(ctx, dir); err != nil {
		return nil, err
	}
	s := &Store{b: b, lock: lock, dir: dir, cluster: cluster, closure: closure, durable: map[record.ArtifactRef]bool{}, archived: map[archiveKey]record.ArchiveRef{}, absent: map[archiveKey]bool{}, heal: heal}
	if err := s.recover(ctx); err != nil {
		return nil, err
	}
	s.sweep(ctx)
	return s, nil
}

// recover finds the checkpoint that the pointer names and verifies it. A new
// directory gets its first pointer.
func (s *Store) recover(ctx context.Context) error {
	if err := s.unlinkHalves(ctx); err != nil {
		return err
	}
	p, err := s.pointed(ctx)
	if errors.Is(err, fs.ErrNotExist) {
		return s.create(ctx)
	}
	again := s.heal != nil && s.heal.opened
	if again {
		p, err = s.rightPointer(ctx, p, err)
	}
	if err != nil {
		return err
	}
	if p.digest == (record.Hash{}) && p.length == 0 {
		return nil // nothing published yet
	}
	c, err := s.loadKnown(ctx, p.digest)
	if err != nil {
		return err
	}
	if p.length != uint64(len(c.Object)) {
		return fmt.Errorf("%w: the pointer gives another manifest length", ErrCorrupt)
	}
	for _, ref := range artifacts(c.Manifest) {
		switch err := s.present(ctx, ref); {
		case err == nil:
			s.durable[ref] = true
		case !again || !errors.Is(err, errLength): // the producer heals that one
			return err
		}
	}
	for _, a := range c.Manifest.Archive {
		s.archived[archiveKey{a.Stream, a.FirstIndex}] = a
	}
	s.advance(&c)
	return nil
}

// pointed reads the pointer, which must be of this closure.
func (s *Store) pointed(ctx context.Context) (pointer, error) {
	raw, err := s.read(ctx, pointerName, pointerSize, pointerSize)
	if err != nil {
		return pointer{}, err
	}
	p, err := decodePointer(raw)
	if err == nil && (p.cluster != s.cluster || p.closure != s.closure) {
		err = fmt.Errorf("%w: %w", ErrCorrupt, errForeign)
	}
	return p, err
}

// pointerTo is the pointer to c, or that of an empty store.
func (s *Store) pointerTo(c *Checkpoint) pointer {
	p := pointer{cluster: s.cluster, closure: s.closure}
	if c != nil {
		p.digest, p.length = c.Digest, uint64(len(c.Object))
	}
	return p
}

// ReadCurrent returns the current manifest of a closure and the verified bytes of its
// baseline, or no bytes if nothing is published. It checks the length in
// CURRENT just as Open does. It needs no lock and writes nothing, not
// even the directory: Open makes, syncs and sweeps. So it says what the files say now, not
// what is durable. A store that lost its pointer is ErrCorrupt, as for Open.
//
// The producer may write meanwhile. What only looks like damage because of that is looked at
// again; everything else is returned at once.
func ReadCurrent(ctx context.Context, b segment.Backend, cluster, closure record.UUID) (m record.ClosureCheckpoint, raw []byte, err error) {
	s := &Store{b: readOnly{b}, dir: Root + "/" + cluster.String() + "/" + closure.String(), cluster: cluster, closure: closure}
	for range readLooks {
		if m, raw, err = s.look(ctx); !errors.Is(err, errMeanwhile) {
			break
		}
	}
	return m, raw, err
}

// ReadCurrentManifest is ReadCurrent without the baseline: it returns the checkpoint that
// CURRENT names, and ok is false if nothing is published. It reads no artifact, so it says
// nothing about them.
func ReadCurrentManifest(ctx context.Context, b segment.Backend, cluster, closure record.UUID) (c Checkpoint, ok bool, err error) {
	s := &Store{b: readOnly{b}, dir: Root + "/" + cluster.String() + "/" + closure.String(), cluster: cluster, closure: closure}
	for range readLooks {
		if c, ok, err = s.lookManifest(ctx); !errors.Is(err, errMeanwhile) {
			break
		}
	}
	return c, ok, err
}

// look is one look of ReadCurrent.
func (s *Store) look(ctx context.Context) (m record.ClosureCheckpoint, raw []byte, err error) {
	c, ok, err := s.lookManifest(ctx)
	if err != nil || !ok {
		return m, nil, err
	}
	raw, err = s.get(ctx, c.Manifest.Baseline)
	if err != nil {
		return m, nil, fmt.Errorf("baseline: %w", err)
	}
	return c.Manifest, raw, nil
}

// lookManifest is one look of ReadCurrentManifest.
func (s *Store) lookManifest(ctx context.Context) (_ Checkpoint, ok bool, _ error) {
	p, err := s.pointed(ctx)
	if errors.Is(err, fs.ErrNotExist) {
		if err = s.pointerLost(ctx); errors.Is(err, fs.ErrNotExist) {
			err = nil // no directory either
		}
		p = pointer{}
	}
	if err != nil {
		return Checkpoint{}, false, fmt.Errorf("CURRENT: %w", err)
	}
	if p.digest == (record.Hash{}) && p.length == 0 {
		return Checkpoint{}, false, nil
	}
	c, err := s.load(ctx, p.digest)
	if err != nil {
		return Checkpoint{}, false, fmt.Errorf("manifest: %w", err)
	}
	if p.length != uint64(len(c.Object)) {
		return Checkpoint{}, false, fmt.Errorf("%w: CURRENT gives another manifest length", ErrCorrupt)
	}
	return c, true, nil
}

// readOnly is a backend for ReadCurrent, which asks for no lock.
type readOnly struct{ segment.Backend }

func (readOnly) LockDir(context.Context, string) (io.Closer, error) {
	return nil, errors.New("closure store: opened to read only")
}

// create makes the pointer of an empty store, which names nothing.
func (s *Store) create(ctx context.Context) error {
	if err := s.pointerLost(ctx); err != nil {
		return err
	}
	temp, err := s.spool(ctx, s.pointerTo(nil).encode())
	if err != nil {
		return err
	}
	return s.expose(ctx, temp, s.dir+"/"+pointerName)
}

// pointerLost judges a directory without a pointer. The pointer comes before any other
// file, so a file beside none means that it was lost, and with it the chain: that is not a
// new store.
func (s *Store) pointerLost(ctx context.Context) (retErr error) {
	d, err := s.b.OpenDir(ctx, s.dir)
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, d.Close()) }()
	for {
		entries, err := d.ReadDir(ctx, 64)
		for _, e := range entries {
			if !strings.HasPrefix(e.Name, tempPrefix) {
				return fmt.Errorf("%w: %s is missing beside %s: %w", ErrCorrupt, pointerName, e.Name, errMeanwhile)
			}
		}
		if errors.Is(err, io.EOF) || err == nil && len(entries) == 0 {
			return nil
		}
		if err != nil {
			return err
		}
	}
}

// present checks an artifact's metadata only; Get verifies its bytes.
func (s *Store) present(ctx context.Context, ref record.ArtifactRef) error {
	i, err := s.b.Stat(ctx, s.dir+"/"+artifactName(ref.SHA256))
	if errors.Is(err, fs.ErrNotExist) || err == nil && !private(i) {
		return fmt.Errorf("%w: artifact %s is missing, or not a private file", ErrCorrupt, ref.Name)
	}
	if err == nil && uint64(i.Size) != ref.Length {
		return fmt.Errorf("%w: artifact %s: %w", ErrCorrupt, ref.Name, errLength)
	}
	return err
}

// load reads and verifies the manifest d.
func (s *Store) load(ctx context.Context, d record.Hash) (Checkpoint, error) {
	raw, err := s.read(ctx, manifestName(d), 1, record.MaxFrame)
	if errors.Is(err, fs.ErrNotExist) {
		return Checkpoint{}, fmt.Errorf("%w: manifest %x is missing", ErrCorrupt, d)
	}
	if err != nil {
		return Checkpoint{}, err
	}
	m, err := record.DecodeClosureCheckpoint(raw)
	if err != nil {
		return Checkpoint{}, fmt.Errorf("%w: manifest %x: %w", ErrCorrupt, d, err)
	}
	if got, err := record.ClosureCheckpointDigest(m); err != nil || got != d || m.Cluster != s.cluster || m.Closure != s.closure {
		return Checkpoint{}, fmt.Errorf("%w: manifest %x is another one", ErrCorrupt, d)
	}
	return Checkpoint{Digest: d, Manifest: m, Object: raw}, nil
}

// Current returns the published checkpoint; ok is false when there is none.
func (s *Store) Current() (c Checkpoint, ok bool, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil || s.current == nil {
		return Checkpoint{}, false, s.err
	}
	return *s.current, true, nil
}

// Named reads the pointer back from the disk and wants it to name the current
// checkpoint. Without it the next Open finds none, whatever else is whole. A
// pointer that is damaged is replaced by the next publication.
func (s *Store) Named(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ready(ctx); err != nil {
		return err
	}
	return s.named(ctx)
}

func (s *Store) named(ctx context.Context) error {
	if s.current == nil {
		return fmt.Errorf("%w: nothing is published", ErrRefused)
	}
	p, err := s.pointed(ctx)
	if errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("%w: %s is missing", ErrCorrupt, pointerName)
	}
	if err != nil {
		return err
	}
	if p != s.pointerTo(s.current) {
		return fmt.Errorf("%w: the pointer names another checkpoint", ErrCorrupt)
	}
	return nil
}

// Checkpoint reads the manifest d of the published chain, such as the current
// one's predecessor.
func (s *Store) Checkpoint(ctx context.Context, d record.Hash) (Checkpoint, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ready(ctx); err != nil {
		return Checkpoint{}, err
	}
	c, err := s.load(ctx, d)
	if err == nil && s.heal != nil && s.current != nil && s.current.Manifest.Predecessor != nil && *s.current.Manifest.Predecessor == d {
		s.heal.previous = &c // of an earlier lifetime: from now on Mend can heal it
	}
	return c, err
}

// Reference returns the reference of data: named by its digest.
func Reference(data []byte) record.ArtifactRef {
	sum := sha256.Sum256(data)
	root := sha256.New()
	for rest := data; len(rest) > 0; {
		n := min(len(rest), int(record.ClosureChunkSize))
		chunk := sha256.Sum256(rest[:n])
		root.Write(chunk[:])
		rest = rest[n:]
	}
	ref := record.ArtifactRef{Name: hex.EncodeToString(sum[:]), Length: uint64(len(data)), SHA256: sum, ChunkSize: record.ClosureChunkSize}
	copy(ref.ChunkRoot[:], root.Sum(nil))
	return ref
}

// Put makes an artifact durable. It publishes nothing: only a manifest names
// artifacts, and only Publish makes one current.
func (s *Store) Put(ctx context.Context, data []byte) (record.ArtifactRef, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ready(ctx); err != nil {
		return record.ArtifactRef{}, err
	}
	if len(data) == 0 || len(data) > MaxArtifact {
		return record.ArtifactRef{}, fmt.Errorf("%w: an artifact of %d bytes", ErrRefused, len(data))
	}
	ref := Reference(data)
	if err := s.publish(ctx, artifactName(ref.SHA256), data); err != nil {
		return record.ArtifactRef{}, err
	}
	s.durable[ref] = true
	return ref, nil
}

// Get reads an artifact and verifies every byte against ref.
func (s *Store) Get(ctx context.Context, ref record.ArtifactRef) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ready(ctx); err != nil {
		return nil, err
	}
	data, err := s.get(ctx, ref)
	if err == nil {
		// Open synced the directory, and only this store adds names to it since.
		s.durable[ref] = true
	}
	return data, err
}

func (s *Store) get(ctx context.Context, ref record.ArtifactRef) ([]byte, error) {
	if ref.Length == 0 || ref.Length > MaxArtifact {
		return nil, fmt.Errorf("%w: artifact %s has length %d", ErrCorrupt, ref.Name, ref.Length)
	}
	data, err := s.read(ctx, artifactName(ref.SHA256), int64(ref.Length), int64(ref.Length))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("%w: artifact %s is missing", ErrCorrupt, ref.Name)
	}
	if err != nil {
		return nil, err
	}
	if Reference(data) != ref {
		return nil, fmt.Errorf("%w: artifact %s does not verify", ErrCorrupt, ref.Name)
	}
	return data, nil
}

// Publish makes m durable and then current. m must succeed the current
// checkpoint exactly, and every artifact it names must have been made durable
// by this store. permit, if set, is asked right before the pointer moves; its
// error leaves the old checkpoint current, and leave is called once the pointer
// has moved and is durable, or has failed to be. Publishing the current one again
// does nothing.
//
// beside are artifacts that m needs and does not name itself, such as the claim artifacts
// that its baseline names. They too must have been made durable by this store, or have been
// read and verified by it (Get).
func (s *Store) Publish(ctx context.Context, m record.ClosureCheckpoint, permit func() (leave func(), err error), beside ...record.ArtifactRef) (Checkpoint, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ready(ctx); err != nil {
		return Checkpoint{}, err
	}
	d, err := record.ClosureCheckpointDigest(m)
	if err != nil {
		return Checkpoint{}, err
	}
	if s.current != nil && s.current.Digest == d {
		return *s.current, nil
	}
	if err := s.admissible(m, beside); err != nil {
		return Checkpoint{}, err
	}
	raw, err := record.EncodeClosureCheckpoint(m)
	if err != nil {
		return Checkpoint{}, err
	}
	if err := s.publish(ctx, manifestName(d), raw); err != nil {
		return Checkpoint{}, err
	}
	if _, err := s.pointed(ctx); errors.Is(err, errForeign) {
		return Checkpoint{}, err // every other pointer, a damaged one too, is this store's
	}
	c := &Checkpoint{Digest: d, Manifest: m, Object: raw}
	if s.heal != nil {
		s.heal.next = c // whatever becomes of the rename below
	}
	temp, err := s.spool(ctx, s.pointerTo(c).encode())
	if err != nil {
		return Checkpoint{}, err
	}
	if permit != nil {
		leave, err := permit()
		if err != nil {
			_ = s.b.Unlink(context.WithoutCancel(ctx), temp)
			return Checkpoint{}, err
		}
		defer leave()
	}
	if err := s.expose(ctx, temp, s.dir+"/"+pointerName); err != nil {
		return Checkpoint{}, err
	}
	s.advance(c)
	return *c, nil
}

func (s *Store) admissible(m record.ClosureCheckpoint, beside []record.ArtifactRef) error {
	if m.Cluster != s.cluster || m.Closure != s.closure {
		return fmt.Errorf("%w: a checkpoint of another closure", ErrRefused)
	}
	if (m.Predecessor == nil) != (s.current == nil) || s.current != nil && *m.Predecessor != s.current.Digest {
		return fmt.Errorf("%w: it does not succeed the current checkpoint", ErrRefused)
	}
	for _, ref := range append(artifacts(m), beside...) {
		if !s.durable[ref] {
			return fmt.Errorf("%w: artifact %s is not known to be durable", ErrRefused, ref.Name)
		}
	}
	return nil
}

func artifacts(m record.ClosureCheckpoint) []record.ArtifactRef {
	out := []record.ArtifactRef{m.Baseline}
	for _, a := range m.Archive {
		out = append(out, a.Artifact)
	}
	return out
}

// pointer is the content of CURRENT. Digest and length are zero until the
// first checkpoint is published.
type pointer struct {
	cluster, closure record.UUID
	digest           record.Hash
	length           uint64
}

var pointerMagic = [8]byte{'H', 'F', 'S', 'N', 'C', 'U', 'R', 'R'}

const pointerSize = 8 + 4 + 4 + 16 + 16 + sha256.Size + 8 + sha256.Size

func (p pointer) encode() []byte {
	b := append(make([]byte, 0, pointerSize), pointerMagic[:]...)
	b = binary.BigEndian.AppendUint32(b, 1)
	b = binary.BigEndian.AppendUint32(b, 0)
	b = append(append(append(b, p.cluster[:]...), p.closure[:]...), p.digest[:]...)
	b = binary.BigEndian.AppendUint64(b, p.length)
	sum := sha256.Sum256(b)
	return append(b, sum[:]...)
}

func decodePointer(b []byte) (p pointer, err error) {
	if len(b) == pointerSize {
		copy(p.cluster[:], b[16:])
		copy(p.closure[:], b[32:])
		copy(p.digest[:], b[48:])
		p.length = binary.BigEndian.Uint64(b[80:])
	}
	if !bytes.Equal(b, p.encode()) {
		return pointer{}, fmt.Errorf("%w: the pointer is damaged or of an unknown version", ErrCorrupt)
	}
	return p, nil
}
