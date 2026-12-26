package csirecord

import (
	"context"
	"fmt"
	"slices"
	"sync"

	"git.buetow.org/homelabfs/internal/coord"
)

// MaxUnproven bounds the stages of one claim that ended without proof. A
// worker with that many cannot stage the volume again.
const MaxUnproven = 128

// Claim is one volume's claim. Format 2 uses Readers instead of the exclusive
// fields. In format 1 an empty Worker means free.
// A holder with Stage zero has nothing staged but still blocks every other
// worker, because of Unproven. Highest is the largest stage generation that the
// claim ever named or that was abandoned before the claim named it. It never
// decreases, whoever holds the claim.
type Claim struct {
	Format   uint64
	Cluster  ID
	Volume   ID
	Highest  uint64
	Worker   string
	Store    ID
	Stage    uint64
	View     string
	Boot     ID
	Unproven []Unproven
	Readers  []Reader `json:",omitempty"`
}

// owner is the immutable identity of a claim holder.
type owner struct {
	Worker string
	Store  ID
}

// Unproven is a stage whose guest launch ended without an approved proof.
type Unproven struct {
	Stage uint64
	View  string
	Boot  ID
}

// ClaimRecord is a claim and its exact compare-and-set revision.
type ClaimRecord struct {
	Claim    Claim
	Revision int64
}

// ClaimStore is the shared store of claims. Only this package implements it
// and only Store writes through it, so no caller can move a claim directly.
type ClaimStore interface {
	clusterID() ID
	// get is a linearizable read; an absent key is ErrNoClaim.
	get(context.Context, ID) (ClaimRecord, error)
	// swap writes at the exact revision, zero meaning absent. A lost race is
	// coord.ErrConflict. Any other error has an unknown outcome: the write
	// may still commit later, as long as the revision has not moved.
	swap(context.Context, int64, Claim) error
}

// ReadClaim returns the current claim of a volume.
func ReadClaim(ctx context.Context, store ClaimStore, volume ID) (ClaimRecord, error) {
	r, err := store.get(ctx, volume)
	if err == nil && r.Claim.Format != formatOf(store) {
		return ClaimRecord{}, fmt.Errorf("%w: claim format does not match configured sharing", ErrCorrupt)
	}
	return r, err
}

// ProvisionClaim creates the free claim of a volume, once. It is an admin
// step: staging never creates a missing key, because a lost key is not proof
// that nobody holds the volume. An existing claim is coord.ErrConflict.
func ProvisionClaim(ctx context.Context, store ClaimStore, volume ID) error {
	return store.swap(ctx, 0, Claim{Format: formatOf(store), Cluster: store.clusterID(), Volume: volume, Unproven: []Unproven{}})
}

func (c Claim) validate() error {
	bad := func(what string) error { return fmt.Errorf("%w: claim %s: %s", ErrCorrupt, c.Volume, what) }
	if (c.Format != claimFormat && c.Format != readerFormat) || !c.validReaders() || !c.Cluster.Valid() || !c.Volume.Valid() || c.Unproven == nil || len(c.Unproven) > MaxUnproven {
		return bad("header")
	}
	if c.Worker == "" {
		if c.Store.Valid() || c.Stage != 0 || len(c.Unproven) != 0 {
			return bad("free claim with a holder's fields")
		}
	} else if !validName(c.Worker) || !c.Store.Valid() || c.Stage == 0 && len(c.Unproven) == 0 {
		return bad("holder")
	}
	if c.Stage == 0 && (c.View != "" || c.Boot.Valid()) || c.Stage != 0 && (!validName(c.View) || !c.Boot.Valid()) || c.Stage > c.Highest {
		return bad("stage")
	}
	for i, u := range c.Unproven {
		if u.Stage == 0 || u.Stage > c.Highest || i > 0 && c.Unproven[i-1].Stage >= u.Stage || c.Stage != 0 && u.Stage >= c.Stage || !validName(u.View) || !u.Boot.Valid() {
			return bad("unproven stage")
		}
	}
	return nil
}

// names reports whether the claim holds exactly this stage. A claim with the
// same holder and generation but another view or boot is a contradiction.
func (c Claim) names(o owner, s Stage) (bool, error) {
	if s.SharedReaders != (c.Format == readerFormat) {
		return false, ErrClaimMismatch
	}
	if c.Format == readerFormat {
		return c.readerNames(o, s)
	}
	if c.Worker != o.Worker || c.Store != o.Store || c.Stage != s.Generation {
		return false, nil
	}
	if c.View != s.View || c.Boot != s.Boot {
		return false, fmt.Errorf("%w: stage %d has another view or boot", ErrClaimMismatch, s.Generation)
	}
	return true, nil
}

// swapClaim replaces the claim that was read. It refuses a step that would lower
// Highest or name a generation that may already have been returned.
func swapClaim(ctx context.Context, store ClaimStore, old ClaimRecord, next Claim) error {
	if next.Format != old.Claim.Format {
		return ErrClaimMismatch
	}
	for _, r := range next.Readers {
		if r.Stage <= old.Claim.Highest && !slices.Contains(old.Claim.Readers, r) {
			prior := r
			prior.Unproven = false
			if !r.Unproven || !slices.Contains(old.Claim.Readers, prior) {
				return ErrClaimMismatch
			}
		}
	}
	if next.Highest < old.Claim.Highest || next.Stage != 0 && next.Stage != old.Claim.Stage && next.Stage <= old.Claim.Highest {
		return fmt.Errorf("%w: stage %d, highest %d after %d", ErrClaimMismatch, next.Stage, next.Highest, old.Claim.Highest)
	}
	return store.swap(ctx, old.Revision, next)
}

// takeable returns nil only if this host may put a stage into the claim.
func (c Claim) takeable(o owner, readOnly bool) error {
	if c.Format == readerFormat {
		return c.admitReader(o, readOnly)
	}
	switch {
	case c.Worker == "":
		return nil
	case c.Worker != o.Worker:
		return fmt.Errorf("%w: %s", ErrClaimHeld, c.Worker)
	case c.Store != o.Store:
		return fmt.Errorf("%w: held by an earlier record store of this worker", ErrClaimMismatch)
	case c.Stage != 0:
		return fmt.Errorf("%w: claim names stage %d", ErrClaimMismatch, c.Stage)
	case len(c.Unproven) >= MaxUnproven:
		return fmt.Errorf("%w: %d stages ended without proof", ErrExhausted, len(c.Unproven))
	}
	return nil
}

// take gives a takeable claim to the stage.
func (c Claim) take(o owner, s Stage) Claim {
	if c.Format == readerFormat {
		c.Readers = append(slices.Clone(c.Readers), Reader{Worker: o.Worker, Store: o.Store, Stage: s.Generation, View: s.View, Boot: s.Boot})
		c.Highest = s.Generation
		return c
	}
	c.Worker, c.Store = o.Worker, o.Store
	c.Stage, c.View, c.Boot, c.Highest = s.Generation, s.View, s.Boot, s.Generation
	return c
}

// drop ends the stage the claim names. An unproven end, or any older one,
// keeps the holder.
func (c Claim) drop(end End) Claim {
	c.Unproven = slices.Clone(c.Unproven)
	if end == Rebooted {
		c.Unproven = append(c.Unproven, Unproven{Stage: c.Stage, View: c.View, Boot: c.Boot})
	}
	c.Stage, c.View, c.Boot = 0, "", ID{}
	if len(c.Unproven) == 0 {
		c.Worker, c.Store = "", ID{}
	}
	return c
}

func (c Claim) unproven(stage uint64) bool {
	if c.Format == readerFormat {
		return slices.ContainsFunc(c.Readers, func(r Reader) bool { return r.Stage == stage && r.Unproven })
	}
	return slices.ContainsFunc(c.Unproven, func(u Unproven) bool { return u.Stage == stage })
}

// MemoryClaims is a linearizable simulator with controllable faults, not
// durable storage. Create it with NewMemoryClaims.
type MemoryClaims struct {
	mu        sync.Mutex
	cluster   ID
	revision  int64
	values    map[ID]memoryClaim
	down      bool
	loseReply bool
	afterRead func()
}

type memoryClaim struct {
	data     []byte
	revision int64
}

var _ ClaimStore = (*MemoryClaims)(nil)

// NewMemoryClaims returns an empty simulator.
func NewMemoryClaims(cluster ID) *MemoryClaims {
	return &MemoryClaims{cluster: cluster, values: map[ID]memoryClaim{}}
}

// SetAvailable makes every later call fail, or work again.
func (m *MemoryClaims) SetAvailable(up bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.down = !up
}

// LoseNextReply lets the next successful swap commit and report failure.
func (m *MemoryClaims) LoseNextReply() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.loseReply = true
}

// AfterRead runs f after every later read, before its caller gets the answer. f may
// call m, and it may block, whatever the caller's context says. nil ends it.
func (m *MemoryClaims) AfterRead(f func()) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.afterRead = f
}

func (m *MemoryClaims) clusterID() ID { return m.cluster }

func (m *MemoryClaims) get(ctx context.Context, volume ID) (ClaimRecord, error) {
	r, err := m.read(ctx, volume)
	m.mu.Lock()
	f := m.afterRead
	m.mu.Unlock()
	if f != nil {
		f()
	}
	return r, err
}

func (m *MemoryClaims) read(ctx context.Context, volume ID) (ClaimRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return ClaimRecord{}, err
	}
	if m.down {
		return ClaimRecord{}, coord.ErrUnavailable
	}
	v, ok := m.values[volume]
	if !ok {
		return ClaimRecord{}, ErrNoClaim
	}
	c, err := decodeClaim(v.data, m.cluster, volume)
	return ClaimRecord{Claim: c, Revision: v.revision}, err
}

func (m *MemoryClaims) swap(ctx context.Context, revision int64, c Claim) error {
	data, err := encodeClaim(c)
	if err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if m.down {
		return coord.ErrUnavailable
	}
	if c.Cluster != m.cluster || m.values[c.Volume].revision != revision {
		return coord.ErrConflict
	}
	m.revision++
	m.values[c.Volume] = memoryClaim{data: data, revision: m.revision}
	if m.loseReply {
		m.loseReply = false
		return fmt.Errorf("commit reply lost: %w", coord.ErrUnavailable)
	}
	return nil
}
