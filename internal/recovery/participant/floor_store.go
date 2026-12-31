package participant

// The floor of each guest: the one last thing that a node accepted from the fence broker about it (T10, task ad5;
// docs/spec/Takeover/11-broker-process.md, "C3 at the node"). It outlives every attempt. A store of the broker that was
// put back together with its copy is noticed by nothing else.

import (
	"context"
	"crypto/ed25519"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"

	"git.buetow.org/homelabfs/internal/fencebroker/codec"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/vfs"
)

// FloorDirectory is the directory of the floors in a node's control root, of the guest with the UUID vm:
//
//	fence-floor-v1/<cluster>/<vm>/f<ordinal20>.hfsnflo
const FloorDirectory = "fence-floor-v1"

const (
	floorMagic  = "HFSNFLO\x00"
	floorSuffix = ".hfsnflo"
	maxFloors   = 4096
)

var (
	// ErrFloorLost: this node does not know what it accepted last about a guest. That is no zero: zero is only right if no
	// node ever accepted anything, and then somebody said so (Settle).
	ErrFloorLost = errors.New("participant: the floor of the guest is lost")
	// ErrNoFloor is an ErrFloorLost of a node where nothing says that it ever had one. It looks the same if the directory was
	// taken away, so it is no zero either.
	ErrNoFloor = fmt.Errorf("%w: this node has none", ErrFloorLost)
	// ErrFloorConflict: two things that were accepted cannot both be of one history of the broker's store.
	ErrFloorConflict = errors.New("participant: two floors of the guest contradict each other")
)

// FloorStore keeps the floors of one node. A floor is kept as the bytes that the broker signed, so that none can be made
// up or put together from two.
type FloorStore struct {
	tree
	cluster record.UUID
	key     ed25519.PublicKey

	mu     sync.Mutex // held over the disk
	lock   io.Closer  // nil once closed
	failed bool       // a write failed: the disk is read again first
	guests map[record.UUID]*guestFloor
}

type guestFloor struct {
	count  uint64
	signed []byte
	err    error // it cannot be read
}

// OpenFloorStore reads every floor. key is the broker's, from the node's own allowlist. The damage of one guest's floor is
// that guest's alone, and its floor is lost.
func OpenFloorStore(ctx context.Context, root Root, cluster record.UUID, key ed25519.PublicKey) (_ *FloorStore, err error) {
	if root == nil || !cluster.Valid() || len(key) != ed25519.PublicKeySize {
		return nil, fmt.Errorf("%w: configuration of the floors", ErrInvalid)
	}
	s := &FloorStore{tree: tree{root}, cluster: cluster, key: slices.Clone(key)}
	if err := s.ensureDirs(ctx, FloorDirectory); err != nil {
		return nil, err
	}
	if s.lock, err = root.LockDir(ctx, FloorDirectory); err != nil {
		return nil, err
	}
	if err = s.newerElsewhere(ctx, "fence-floor-v", FloorDirectory); err == nil {
		err = s.load(ctx)
	}
	if err != nil {
		return nil, errors.Join(err, s.Close())
	}
	return s, nil
}

// Close gives the directory back.
func (s *FloorStore) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.lock == nil {
		return nil
	}
	lock := s.lock
	s.lock = nil
	return lock.Close()
}

func (s *FloorStore) dir() string { return FloorDirectory + "/" + s.cluster.String() }

func floorName(ordinal uint64) string { return fmt.Sprintf("f%020d%s", ordinal, floorSuffix) }

func (s *FloorStore) load(ctx context.Context) error {
	if err := s.ensureDirs(ctx, FloorDirectory, s.dir()); err != nil {
		return err
	}
	clusters, err := s.dirs(ctx, FloorDirectory)
	if err != nil {
		return err
	}
	if len(clusters) != 1 || clusters[0] != s.cluster {
		return corrupt("floors of another cluster")
	}
	vms, err := s.dirs(ctx, s.dir())
	if err != nil {
		return err
	}
	found := map[record.UUID]*guestFloor{}
	for _, vm := range vms {
		if found[vm], err = s.loadGuest(ctx, vm); err != nil {
			return err
		}
	}
	s.guests, s.failed = found, false
	return nil
}

// loadGuest reads the floors of one guest. The last one counts, and all before it have to be there.
func (s *FloorStore) loadGuest(ctx context.Context, vm record.UUID) (*guestFloor, error) {
	dir := s.dir() + "/" + vm.String()
	entries, err := s.list(ctx, dir)
	if err != nil {
		return nil, err
	}
	g, files := &guestFloor{}, map[string]vfs.Info{}
	for _, e := range entries {
		if !strings.HasSuffix(e.Name, tmpSuffix) || !e.Info.Mode.IsRegular() { // a temporary one was never relied on
			files[e.Name] = e.Info
		}
	}
	for n := uint64(1); n <= uint64(len(files)); n++ {
		name := floorName(n)
		raw, damage, err := s.read(ctx, dir+"/"+name, files[name], maxAskBytes)
		if err != nil {
			return nil, err
		}
		var signed []byte
		if damage == nil {
			signed, damage = decodeFloor(raw, s.cluster, vm, n)
		}
		if damage == nil {
			_, damage = FloorOf(signed, vm, s.key)
		}
		if damage != nil {
			g.err = &Damaged{dir + "/" + name, damage}
			return g, nil
		}
		g.count, g.signed = n, signed
	}
	return g, nil
}

// FloorOf is the floor of what the broker signed about a guest, and zero for no bytes.
func FloorOf(signed []byte, vm record.UUID, key ed25519.PublicKey) (codec.Floor, error) {
	if len(signed) == 0 {
		return codec.Floor{}, nil
	}
	if s, err := codec.OpenRecordedStop(signed, key); err == nil {
		if s.Question.Target.VM != vm {
			return codec.Floor{}, corrupt("floor of another guest")
		}
		return s.Floor(), nil
	}
	a, err := codec.OpenAttestation(signed, key)
	if err != nil {
		return codec.Floor{}, err
	}
	if a.Request.Target.VM != vm {
		return codec.Floor{}, corrupt("floor of another guest")
	}
	return a.Floor(), nil
}

// FloorRises: new takes the place of old. It has a higher revision of the same guard, or it is an answer of the same
// revision with a longer history. A guard that is zero, of a guest that had no tombstone yet, is below every other one.
func FloorRises(old, new codec.Floor) bool {
	o, n := old.Guard(), new.Guard()
	switch {
	case old == codec.Floor{}:
		return new != codec.Floor{}
	case o == codec.GuardBinding{} && n != o:
		return true
	case o.Guard != n.Guard:
		return false
	case n.Revision != o.Revision:
		return n.Revision > o.Revision
	}
	return n == o && new.History().Length > old.History().Length
}

// HighestFloor gives the higher one of what two nodes keep about a guest.
func HighestFloor(a, b []byte, vm record.UUID, key ed25519.PublicKey) ([]byte, error) {
	x, err := FloorOf(a, vm, key)
	if err != nil {
		return nil, err
	}
	y, err := FloorOf(b, vm, key)
	switch {
	case err != nil:
		return nil, err
	case x == y || FloorRises(y, x):
		return a, nil
	case FloorRises(x, y):
		return b, nil
	}
	return nil, fmt.Errorf("%w: guest %v", ErrFloorConflict, vm)
}

// guest gives what is known of vm. The caller holds s.mu.
func (s *FloorStore) guest(ctx context.Context, vm record.UUID) (*guestFloor, error) {
	if s.lock == nil {
		return nil, errClosed
	}
	if s.failed {
		if err := s.load(ctx); err != nil {
			return nil, err
		}
	}
	g := s.guests[vm]
	switch {
	case g == nil || g.count == 0 && g.err == nil:
		return nil, fmt.Errorf("%w: guest %v", ErrNoFloor, vm)
	case g.err != nil:
		return nil, fmt.Errorf("%w: guest %v: %w", ErrFloorLost, vm, g.err)
	}
	return g, nil
}

// Floor gives the signed bytes that were accepted last about vm. None, without an error, is the word that no node ever
// accepted any.
func (s *FloorStore) Floor(ctx context.Context, vm record.UUID) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	g, err := s.guest(ctx, vm)
	if err != nil {
		return nil, err
	}
	return slices.Clone(g.signed), nil
}

// Keep syncs what was accepted about vm, unless something higher is there already. It begins no floor: whoever lost
// one would else go on from what came last.
func (s *FloorStore) Keep(ctx context.Context, vm record.UUID, signed []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	g, err := s.guest(ctx, vm)
	if err != nil {
		return err
	}
	if len(signed) == 0 {
		return fmt.Errorf("%w: no proof to keep", ErrInvalid)
	}
	top, err := HighestFloor(g.signed, signed, vm, s.key)
	if err != nil || slices.Equal(top, g.signed) {
		return err
	}
	return s.write(ctx, vm, g.count+1, signed)
}

// Settle writes the first floor of vm on this node: the highest of what both other nodes keep, each as its Floor gave it.
// Each takeover leaves the floor at two of the three, and this node may have been one, so one of them can be too low: it is enough only if a person
// says that the other node is gone, and then that one is empty here. For a guest that is new to all three, a person says so, and all are empty.
func (s *FloorStore) Settle(ctx context.Context, vm record.UUID, others [2][]byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.guest(ctx, vm)
	if err == nil {
		return fmt.Errorf("%w: guest %v has a floor here", ErrInvalid, vm)
	}
	if g := s.guests[vm]; !errors.Is(err, ErrFloorLost) || g != nil && g.err != nil {
		return err // what is damaged a person moves away first, and keeps
	}
	top, err := HighestFloor(others[0], others[1], vm, s.key)
	if err != nil {
		return err
	}
	return s.write(ctx, vm, 1, top)
}

// write does not stop for the end of ctx once it began.
func (s *FloorStore) write(ctx context.Context, vm record.UUID, ordinal uint64, signed []byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if ordinal > maxFloors {
		return fmt.Errorf("%w: floors of guest %v", ErrAskLogFull, vm)
	}
	raw, err := encodeFloor(s.cluster, vm, ordinal, signed)
	if err != nil {
		return err
	}
	ctx = context.WithoutCancel(ctx)
	dir := s.dir() + "/" + vm.String()
	name := dir + "/" + floorName(ordinal)
	if err = s.ensureDirs(ctx, FloorDirectory, s.dir(), dir); err == nil {
		err = vfs.PublishFile(ctx, s.root, name+tmpSuffix, name, raw, nil)
	}
	if err != nil {
		s.failed = true
		return fmt.Errorf("participant: the floor of guest %v is not known to be on the disk: %w", vm, err)
	}
	s.guests[vm] = &guestFloor{count: ordinal, signed: slices.Clone(signed)}
	return nil
}

func encodeFloor(cluster, vm record.UUID, ordinal uint64, signed []byte) ([]byte, error) {
	b := binary.BigEndian.AppendUint64(append(append([]byte(nil), cluster[:]...), vm[:]...), ordinal)
	return seal(floorMagic, appendBytes(b, signed))
}

func decodeFloor(raw []byte, cluster, vm record.UUID, ordinal uint64) ([]byte, error) {
	r, err := unseal(floorMagic, raw)
	if err != nil {
		return nil, err
	}
	c, v, n := r.uuid(), r.uuid(), r.u64()
	signed := r.bytes()
	if r.bad || len(r.b) != 0 || c != cluster || v != vm || n != ordinal {
		return nil, corrupt("floor")
	}
	return signed, nil
}
