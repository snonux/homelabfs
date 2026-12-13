package count

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"sort"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// Numbers pinned by the SN14 addendum of Preferred-owner.md.
const (
	BucketSeconds  = 60
	WindowBuckets  = 5
	LiveBuckets    = 7
	DedupHorizon   = 7 // an identity is dropped once its bucket is more than 7 buckets old
	IdentityCredit = 262144
	CellCredit     = 16384
	MaxClosures    = 256
	MaxVolumes     = 64
	MaxDomains     = 16
)

// Bucket flag bits (Normal-format PlacementBucket); zero means complete.
const (
	FlagSaturated uint8 = 1 << iota
	FlagMissingIdentity
	FlagDedupBudget
	FlagCredit
	FlagLateBinding
	FlagClock
	FlagRestart
)

// ErrInvalid reports a caller error: an admission that must not be counted
// (unknown closure, wrong volume, a bucket outside the live range) or a bad
// configuration. The request itself is unaffected.
var ErrInvalid = errors.New("placement count: invalid input")

// Identity is the immutable measurement identity of one original request.
type Identity struct {
	Domain record.UUID
	Serial uint64
}

// Admission is one authenticated, admitted request on a closure: its
// identity, the explicitly bound participant volumes (a repeated volume is
// charged once) and the bucket of its first admission.
type Admission struct {
	Identity Identity
	Closure  record.UUID
	Volumes  []record.UUID
	Bucket   uint64
}

// Outcome says what a Charge or Bind did.
type Outcome uint8

const (
	Counted   Outcome = iota + 1 // a new unit was charged
	Duplicate                    // a retry or forward of a tracked identity
	Foreign                      // another host's frontend domain: never counted here
	Flagged                      // not counted; the bucket is flagged incomplete
)

// Config overrides the credits; zero takes the pinned default.
type Config struct{ IdentityCredit, CellCredit int }

type charge struct {
	closure record.UUID
	bucket  uint64
	volumes []int // member indexes, sorted
}

type bucket struct {
	flags      uint8
	cells      bool // false: credit exhausted, flags only
	identities uint32
	volumes    []uint32 // per member index
	ids        map[Identity]struct{}
}

type closureState struct {
	members   []record.UUID
	index     map[record.UUID]int
	buckets   map[uint64]*bucket
	started   uint64
	published uint64 // Last of the newest built summary
	serial    uint64
	last      record.Hash
	cont      *Continuation
}

// Counter holds one reporter launch's counters for all its closures.
type Counter struct {
	launch   record.Launch
	domains  map[record.UUID]struct{}
	domList  []record.UUID
	started  uint64
	newest   uint64
	cfg      Config
	closures map[record.UUID]*closureState
	ids      map[Identity]charge
	cells    int
}

// BucketOf is floor(UTC Unix seconds / 60), or 0 (invalid) before bucket 1.
func BucketOf(t record.Time) uint64 {
	if t.Seconds < BucketSeconds {
		return 0
	}
	return uint64(t.Seconds / BucketSeconds)
}

// NewCounter starts a launch's counters. domains are its own frontend domain
// incarnations (1 to 16); opened is the wall time it opened frontend
// admission, and Started is the first whole bucket from then on.
func NewCounter(launch record.Launch, domains []record.UUID, opened record.Time, cfg Config) (*Counter, error) {
	if cfg.IdentityCredit <= 0 {
		cfg.IdentityCredit = IdentityCredit
	}
	if cfg.CellCredit <= 0 {
		cfg.CellCredit = CellCredit
	}
	if launch.Node == (record.UUID{}) || launch.Incarnation == (record.UUID{}) || len(domains) == 0 || len(domains) > MaxDomains || !sortedUUIDs(domains) {
		return nil, fmt.Errorf("%w: launch or domains", ErrInvalid)
	}
	started := BucketOf(opened)
	if started == 0 || opened.Nanoseconds >= 1e9 {
		return nil, fmt.Errorf("%w: opened time", ErrInvalid)
	}
	if opened.Seconds%BucketSeconds != 0 || opened.Nanoseconds != 0 {
		started++
	}
	c := &Counter{launch: launch, domains: map[record.UUID]struct{}{}, domList: append([]record.UUID(nil), domains...),
		started: started, newest: started, cfg: cfg, closures: map[record.UUID]*closureState{}, ids: map[Identity]charge{}}
	for _, d := range domains {
		c.domains[d] = struct{}{}
	}
	return c, nil
}

// Started is the first bucket this launch counted from its start.
func (c *Counter) Started() uint64 { return c.started }

// Tracked is the number of identities in the dedup table.
func (c *Counter) Tracked() int { return len(c.ids) }

// Register declares a closure's installed member volumes (sorted, 1 to 64).
// Registering the same members again is a no-op.
func (c *Counter) Register(closure record.UUID, members []record.UUID) error {
	if closure == (record.UUID{}) || len(members) == 0 || len(members) > MaxVolumes || !sortedUUIDs(members) {
		return fmt.Errorf("%w: closure members", ErrInvalid)
	}
	if cs, ok := c.closures[closure]; ok {
		if !equalUUIDs(cs.members, members) {
			return fmt.Errorf("%w: closure already registered with other members", ErrInvalid)
		}
		return nil
	}
	if len(c.closures) >= MaxClosures {
		return fmt.Errorf("%w: closure credit", ErrInvalid)
	}
	cs := &closureState{members: append([]record.UUID(nil), members...), index: map[record.UUID]int{}, buckets: map[uint64]*bucket{}, started: c.started}
	for i, m := range members {
		cs.index[m] = i
	}
	c.closures[closure] = cs
	return nil
}

// Charge counts one admitted request once. See Outcome.
func (c *Counter) Charge(a Admission) (Outcome, error) {
	cs, vols, err := c.admit(a.Closure, a.Bucket, a.Volumes)
	if err != nil {
		return 0, err
	}
	c.Advance(a.Bucket)
	return c.charge(cs, a, vols), nil
}

func (c *Counter) charge(cs *closureState, a Admission, vols []int) Outcome {
	id := a.Identity
	if id.Domain == (record.UUID{}) || id.Serial == 0 {
		c.flag(cs, a.Bucket, FlagMissingIdentity)
		return Flagged
	}
	if _, own := c.domains[id.Domain]; !own {
		return Foreign
	}
	if _, dup := c.ids[id]; dup {
		return Duplicate
	}
	if len(c.ids) >= c.cfg.IdentityCredit {
		c.flag(cs, a.Bucket, FlagDedupBudget)
		return Flagged
	}
	b := c.bucket(cs, a.Bucket)
	if !b.cells {
		b.flags |= FlagCredit
		return Flagged
	}
	c.ids[id] = charge{closure: a.Closure, bucket: a.Bucket, volumes: vols}
	b.ids[id] = struct{}{}
	b.identities = b.bump(b.identities)
	for _, v := range vols {
		b.volumes[v] = b.bump(b.volumes[v])
	}
	return Counted
}

// Bind applies a late binding: volumes become participants of a request
// already charged in bucket. Before any summary containing that bucket was
// built the exact bucket is updated; afterwards, or for an identity this host
// does not track, the bucket is flagged LATE_BINDING.
func (c *Counter) Bind(id Identity, closure record.UUID, bucketID uint64, volumes []record.UUID) (Outcome, error) {
	cs, vols, err := c.admit(closure, bucketID, volumes)
	if err != nil {
		return 0, err
	}
	ch, ok := c.ids[id]
	if !ok || ch.closure != closure || ch.bucket != bucketID {
		c.flag(cs, bucketID, FlagLateBinding)
		return Flagged, nil
	}
	added := missing(ch.volumes, vols)
	if len(added) == 0 {
		return Duplicate, nil
	}
	ch.volumes = mergeSorted(ch.volumes, added)
	c.ids[id] = ch
	if bucketID <= cs.published {
		c.flag(cs, bucketID, FlagLateBinding)
		return Flagged, nil
	}
	b := cs.buckets[bucketID]
	for _, v := range added {
		b.volumes[v] = b.bump(b.volumes[v])
	}
	return Counted, nil
}

// Advance moves the counter's newest bucket forward and drops buckets outside
// the live range and identities beyond the dedup horizon.
func (c *Counter) Advance(newest uint64) {
	if newest <= c.newest {
		return
	}
	c.newest = newest
	for _, cs := range c.closures {
		for id, b := range cs.buckets {
			if id+LiveBuckets <= newest {
				if b.cells {
					c.cells -= len(cs.members)
				}
				delete(cs.buckets, id)
			}
		}
	}
	for id, ch := range c.ids {
		if newest-ch.bucket > DedupHorizon {
			delete(c.ids, id)
		}
	}
}

func (c *Counter) admit(closure record.UUID, bucketID uint64, volumes []record.UUID) (*closureState, []int, error) {
	cs, ok := c.closures[closure]
	if !ok {
		return nil, nil, fmt.Errorf("%w: closure not registered", ErrInvalid)
	}
	if bucketID == 0 || bucketID+LiveBuckets <= c.newest {
		return nil, nil, fmt.Errorf("%w: bucket %d outside the live range", ErrInvalid, bucketID)
	}
	if len(volumes) == 0 {
		return nil, nil, fmt.Errorf("%w: no participant volume", ErrInvalid)
	}
	var vols []int
	for _, v := range volumes {
		i, ok := cs.index[v]
		if !ok {
			return nil, nil, fmt.Errorf("%w: volume not a closure member", ErrInvalid)
		}
		vols = append(vols, i)
	}
	sort.Ints(vols)
	return cs, dedupInts(vols), nil
}

// bucket returns the closure's bucket, allocating its member cells when the
// cell credit allows; otherwise the bucket stays flags-only.
func (c *Counter) bucket(cs *closureState, id uint64) *bucket {
	b, ok := cs.buckets[id]
	if !ok {
		b = &bucket{}
		cs.buckets[id] = b
	}
	if !b.cells && b.flags&FlagCredit == 0 && c.cells+len(cs.members) <= c.cfg.CellCredit {
		c.cells += len(cs.members)
		b.cells, b.volumes, b.ids = true, make([]uint32, len(cs.members)), map[Identity]struct{}{}
	}
	return b
}

func (c *Counter) flag(cs *closureState, id uint64, f uint8) {
	if b, ok := cs.buckets[id]; ok {
		b.flags |= f
		return
	}
	cs.buckets[id] = &bucket{flags: f}
}

// bump increments a u32 counter; reaching 2^32-1 saturates and flags.
func (b *bucket) bump(v uint32) uint32 {
	if v >= math.MaxUint32-1 {
		b.flags |= FlagSaturated
		return math.MaxUint32
	}
	return v + 1
}

// digest is the SHA-256 of the bucket's identities sorted by (domain, serial).
func (b *bucket) digest() record.Hash {
	ids := make([]Identity, 0, len(b.ids))
	for id := range b.ids {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool {
		if c := bytes.Compare(ids[i].Domain[:], ids[j].Domain[:]); c != 0 {
			return c < 0
		}
		return ids[i].Serial < ids[j].Serial
	})
	h := sha256.New()
	var n [8]byte
	for _, id := range ids {
		h.Write(id.Domain[:])
		binary.BigEndian.PutUint64(n[:], id.Serial)
		h.Write(n[:])
	}
	var out record.Hash
	copy(out[:], h.Sum(nil))
	return out
}

func sortedUUIDs(u []record.UUID) bool {
	for i := range u {
		if u[i] == (record.UUID{}) || (i > 0 && bytes.Compare(u[i-1][:], u[i][:]) >= 0) {
			return false
		}
	}
	return true
}

func equalUUIDs(a, b []record.UUID) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func dedupInts(s []int) []int {
	out := s[:0]
	for i, v := range s {
		if i == 0 || v != s[i-1] {
			out = append(out, v)
		}
	}
	return out
}

func missing(have, want []int) []int {
	var out []int
	for _, v := range want {
		if i := sort.SearchInts(have, v); i == len(have) || have[i] != v {
			out = append(out, v)
		}
	}
	return out
}

func mergeSorted(a, b []int) []int {
	out := append(append([]int(nil), a...), b...)
	sort.Ints(out)
	return out
}
