package logicalview

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"fmt"

	"git.buetow.org/homelabfs/internal/admission"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/storage"
)

// The view of the next authority (task ad5, T7; docs/spec/Takeover/18-building-the-controller.md,
// "The view of a successor"). Restore wants the authority that wrote the state, and New knows only
// what is in a baseline. So a Fold brings the last view of the old authority through what was
// decided after it, and Succeed opens the next view over what that leaves.

// Inherited is what one authority leaves to the view of the next one: the files after its last
// decided slot, and every ID and object that it ever gave out. The files have no receipts any
// more, as each of their operations is among the IDs. Their position is still the old one.
type Inherited struct {
	Files       storage.Snapshot
	Identities  []RecoveryIdentity // by ID, and each retired: nothing is undecided any more
	Used        []fsapi.ObjectID
	Allocations []RecoveryAllocation
	NamelessEnd bool // Config.NamelessEnd of the view that made the files
}

// Decided is one slot of the old authority with its outcome. Cut has the certificate of the slot.
// It is nil if A made none, which only the last slot can be without: a later grant names it.
type Decided struct {
	Stage    Stage
	Cut      *record.SelectedRef
	NoEffect bool
}

// Fold repeats decided slots over a view of the authority that granted them. It keeps one
// version and no claim, so its size does not grow with the number of slots. It asks no
// verifier: that each slot is decided so is for its caller to prove.
type Fold struct {
	s    *Store
	last bool // the slot without a certificate is there: nothing can come after it
}

// NewFold takes s, which nobody else may have: a view that is new, or just restored from a
// checkpoint with ranges. It needs a permanent ledger. If it is refused, s stays as it is.
func NewFold(s *Store) (*Fold, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch {
	case s.closed || s.pending != nil || s.transaction != nil || s.readers > 0 || s.pinCount > 0 || s.selected != s.visible:
		return nil, fmt.Errorf("%w: a view that somebody uses, or whose last slot is open", fsapi.Busy)
	case s.config.Limits.Ledger == 0:
		return nil, fmt.Errorf("%w: without a permanent ledger nobody knows the IDs of the authority before", fsapi.Unsupported)
	case len(s.config.Authority.Volumes) != 1 || len(s.claims) > 0:
		return nil, fmt.Errorf("%w: more than one volume, or claims that no archive has", fsapi.Unsupported)
	}
	// An open file of the old authority ends with it: no handle goes over to another A.
	s.handles, s.versions = map[fsapi.OpenHandle]openHandle{}, []*version{s.visible}
	s.replayed = true // nothing but Apply writes to it
	return &Fold{s: s}, nil
}

// Image is a copy of the catalog after the last slot, on which the next operation is planned.
func (f *Fold) Image() storage.Image {
	f.s.mu.Lock()
	defer f.s.mu.Unlock()
	return storage.CopyImage(f.s.visible.images[f.s.config.Authority.Volumes[0].Volume].Image)
}

// Apply repeats the next slot. After an error the fold is of no use.
//
// The receipts of all slots before it go first. A had raised its own floor further than the
// checkpoint that the fold began with says, and clients used that room: with the receipts an
// acknowledged write could be refused here (docs/design/Core-client-receipts.md, "For 6e").
func (f *Fold) Apply(ctx context.Context, d Decided) error {
	s := f.s
	s.mu.Lock()
	defer s.mu.Unlock()
	if f.last {
		return fmt.Errorf("%w: a slot after the one that has no certificate", fsapi.Stale)
	}
	s.replayed = false
	err := s.validateStage(ctx, d.Stage)
	s.replayed = true
	if err != nil {
		return err
	}
	if d.Cut != nil && (!validCut(*d.Cut) || d.Cut.Slot != d.Stage.Slot) {
		return fmt.Errorf("%w: a certificate that is not of slot %d", fsapi.Stale, d.Stage.Slot.Serial)
	}
	s.raiseFloors(s.visible)
	next, err := s.project(ctx, d.Stage.Operations) // also without effect: A had staged it
	if err != nil {
		return err
	}
	if d.NoEffect {
		s.declined++
		next = &version{images: s.visible.images}
	}
	next.cut = cloneCut(d.Cut)
	s.enter(d.Stage)
	s.versions, s.selected, s.visible = []*version{next}, next, next
	f.last = d.Cut == nil
	return nil
}

// enter puts the operation of a decided slot and its objects into the ledger, for good.
func (s *Store) enter(g Stage) {
	s.ledger.put(g.Claim, 3)
	for _, op := range g.Operations {
		for _, c := range op.Objects {
			if c.Before == 0 {
				s.ledger.use(c.After.Attr.Object, g.Claim)
			}
		}
	}
}

// Leave returns what the next view begins with. The fold stays as it is.
func (f *Fold) Leave(ctx context.Context) (Inherited, error) {
	s := f.s
	s.mu.Lock()
	defer s.mu.Unlock()
	files := s.visible.images[s.config.Authority.Volumes[0].Volume]
	var err error
	if files.Image, err = storage.RaiseReceiptFloor(files.Image, files.Image.Position.Sequence); err != nil {
		return Inherited{}, err
	}
	if files, err = storage.Project(ctx, files, nil, s.config.Limits.Storage, s.config.Limits.MaxSnapshotBytes); err != nil {
		return Inherited{}, err
	}
	var state RecoveryState
	s.ledger.export(&state)
	for i := range state.Identities {
		state.Identities[i].State = 3 // also one that no grant ever used: it has no slot, and gets none
	}
	in := Inherited{Files: files, Identities: state.Identities, Used: state.Used, Allocations: state.Allocations, NamelessEnd: s.config.NamelessEnd}
	known, err := restoreLedger(in.state(), nil, s.config.Limits, s.config.namesObjects())
	if err != nil {
		return Inherited{}, err
	}
	return in, known.coversFloors([]*version{{images: map[fsapi.UUID]storage.Snapshot{files.Image.Volume: files}}}, s.config.Limits)
}

// Close gives the reservation back. What the fold has are copies.
func (f *Fold) Close() {
	f.s.mu.Lock()
	defer f.s.mu.Unlock()
	if !f.s.closed {
		releaseArenas(f.s.arena)
		releaseArenas(f.s.recovery)
		f.s.closed = true
	}
}

func (in Inherited) state() RecoveryState {
	return RecoveryState{Version: 1, Versions: []RecoveryVersion{{Images: []storage.Snapshot{in.Files}}}, Identities: in.Identities, Used: in.Used, Allocations: in.Allocations, NamelessEnd: in.NamelessEnd}
}

// Succeed opens the view of c.Authority over in. Its first slot is 1 and has no predecessor.
// c has no baseline: in is it. The verifier decides twice, as for a restore: about the files as
// the baseline, and about the whole of in (Recovery), with proof.
//
// The new authority must say the setting of all_origin_nameless_end, and it is that of in: a
// takeover never changes it, and one that is not said would leave the takeover after this one
// without it.
func Succeed(ctx context.Context, c Config, in Inherited, proof []byte) (*Store, error) {
	c.Limits = c.Limits.WithDefaults()
	if len(c.Baseline) != 0 || c.Limits.Ledger == 0 || int64(len(proof)) > c.Limits.MaxClaimBytes {
		return nil, fsapi.Invalid
	}
	if on, known := c.Authority.NamelessEnd(); !known || on != in.NamelessEnd || c.NamelessEnd != in.NamelessEnd {
		return nil, fmt.Errorf("%w: the authority before had %v, the next one says %v (known: %v), and this node is set to %v", ErrNamelessEnd, in.NamelessEnd, on, known, c.NamelessEnd)
	}
	files, err := in.moved(ctx, c)
	if err != nil {
		return nil, err
	}
	in.Files, c.Baseline = files, []storage.Snapshot{files}
	s, err := open(ctx, c)
	if err != nil {
		return nil, err
	}
	if err := s.inherit(ctx, in, proof); err != nil {
		releaseArenas(s.arena)
		releaseArenas(s.recovery)
		return nil, err
	}
	return s, nil
}

// Baseline is the files of in as the view of c.Authority begins with them, in the epoch of that authority. Succeed begins with
// the same ones, and each grant of c.Authority has their BaselineHash.
func (in Inherited) Baseline(ctx context.Context, c Config) (storage.Snapshot, error) {
	c.Limits = c.Limits.WithDefaults()
	return in.moved(ctx, c)
}

// moved puts the files into the epoch of the next authority. The sequence goes on: it counts
// the operations that the files ever had. A takeover keeps the recovery generation, and only a rollback, whose authority says that it is one, begins
// another.
func (in Inherited) moved(ctx context.Context, c Config) (storage.Snapshot, error) {
	files, p := in.Files, in.Files.Image.Position
	if len(c.Authority.Volumes) != 1 {
		return files, fmt.Errorf("%w: more than one volume", fsapi.Unsupported)
	}
	v := c.Authority.Volumes[0]
	if v.Volume != p.Volume || (v.Generation == p.Generation) == record.RestoredAuthority(c.Authority) || v.Epoch <= p.Epoch || v.Configuration == p.Configuration {
		return files, fmt.Errorf("%w: volume %v in epoch %d does not follow volume %v in epoch %d", fsapi.Stale, v.Volume, v.Epoch, p.Volume, p.Epoch)
	}
	files.Image.Position.Generation, files.Image.Position.Configuration, files.Image.Position.Epoch = v.Generation, v.Configuration, v.Epoch
	return storage.Project(ctx, files, nil, c.Limits.Storage, c.Limits.MaxSnapshotBytes)
}

func (s *Store) inherit(ctx context.Context, in Inherited, proof []byte) error {
	state := in.state()
	state.Authority, state.Generation = s.hash, s.config.Generation
	if err := s.restoreState(ctx, state); err != nil {
		return err
	}
	authority, err := ownedAuthority(s.config.Authority)
	if err != nil {
		return err
	}
	return s.config.Verifier.Check(ctx, Check{Phase: Recovery, Authority: authority, Recovery: &state, Evidence: Evidence{Proof: proof}, Domains: s.config.Domains})
}

// BaselineHash is the name of the files that an authority began with, as each of its grants
// has it: a domain-separated SHA-256 over the canonical image and each payload. The files that a takeover leaves have a receipt
// floor; the bytes without one are the same as ever.
func BaselineHash(s storage.Snapshot, limits storage.Limits) (record.Hash, error) {
	image, err := storage.EncodeFloored(s.Image, limits)
	if err != nil {
		return record.Hash{}, err
	}
	h := sha256.New()
	_, _ = h.Write([]byte("HOMELABFS-NORMAL-BASELINE\x00"))
	for _, part := range append([][]byte{image}, s.Data...) {
		_ = binary.Write(h, binary.BigEndian, uint64(len(part)))
		_, _ = h.Write(part)
	}
	return record.Hash(h.Sum(nil)), nil
}

// PrivateBudget has room for exactly one view of one volume with these limits, and no more in
// any class: for a view that is built beside the one that serves.
func (l Limits) PrivateBudget() (*admission.Budget, error) {
	view, recovery, err := l.Room()
	if err != nil {
		return nil, err
	}
	var c admission.Config
	for class, bytes := range map[admission.Class]uint64{admission.Memory: view, admission.Recovery: recovery} {
		r := admission.Resources{Bytes: bytes, OwnerRAM: bytes, Operations: 1}
		c.Pools[class] = admission.Limits{Global: r, PerPeer: r, PerVolume: r}
	}
	return admission.New(c)
}
