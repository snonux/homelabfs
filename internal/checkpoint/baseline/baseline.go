// Package baseline is the codec of the baseline artifact of a closure
// checkpoint (task fb5; docs/spec/Checkpoints-W3-producer.md, "Baseline
// artifact"): A's committed view at K, as one file. It reads and writes no
// storage, and a decoded baseline proves no authority: logicalview.Restore and
// its verifier decide whether it may become a view.
package baseline

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/storage"
)

var (
	// ErrInvalid marks an artifact that is damaged, of an unknown version, or not
	// the baseline its manifest describes.
	ErrInvalid = errors.New("baseline: invalid artifact")
	// ErrNeedsLedger is the refusal of version 2 by a view without a permanent ledger
	// (the key all_origin_retirement).
	ErrNeedsLedger = errors.New("baseline: its claims are in artifacts of their own, which needs all_origin_retirement")
	// ErrReceiptFloor is the refusal of a baseline whose receipt floor is not that of its
	// image, or not one that its version may have.
	ErrReceiptFloor = fmt.Errorf("%w: a receipt floor that does not fit", ErrInvalid)
)

// Bounds of the sections. A larger state is refused on both sides.
const (
	MaxCatalog = 256 << 20
	MaxPayload = 512 << 20
	MaxLedgers = 255 << 20
)

var magic = [8]byte{'H', 'F', 'S', 'N', 'B', 'A', 'S', 'E'}

// Version 1 has every claim in its ledgers section, version 2 names the artifacts that
// have them (claims.go). Version 3 is version 2 whose image has a receipt floor. It has a
// number of its own because the header is all that older software reads before the catalog,
// which it would call damaged. Version 4 is one of a view whose nameless objects end
// (logicalview.Config.NamelessEnd), with a receipt floor or without. Its number is the only
// thing that older software sees of that: the catalog says nothing.
const (
	version    = 1
	ranged     = 2
	floored    = 3
	nameless   = 4
	headerSize = 8 + 4 + 4 + 2*16 + 32 + 8 + record.NormalRefSize + 2*16 + 3*(8+32)
)

// Baseline is a view's state at K in the parts the artifact has. State carries
// no images: they are Snapshot. With Ranges it is version 2, 3 or 4, and State has no claims.
type Baseline struct {
	Cluster, Closure   record.UUID
	Cut                record.SelectedRef
	Volume, Generation record.UUID
	Snapshot           storage.Snapshot
	State              logicalview.RecoveryState
	Ranges             []Range
	// ReceiptFloor is the sequence up to which the image has no receipts any more, and zero
	// before the first retirement (docs/design/Core-client-receipts.md).
	ReceiptFloor uint64

	read ReadArtifact // ClaimsFrom
}

// Sections are the digests the manifest names beside the artifact.
type Sections struct{ Catalog, Payload, Ledgers record.Hash }

// New splits a view's checkpoint state, as version 1. A baseline holds exactly one
// volume, like A's role state.
func New(a record.NormalAuthority, state logicalview.RecoveryState) (Baseline, error) {
	if len(a.Volumes) != 1 {
		return Baseline{}, fmt.Errorf("baseline: %d volumes in one closure: %w", len(a.Volumes), fsapi.Unsupported)
	}
	hash, err := record.NormalAuthorityHash(a)
	if err != nil {
		return Baseline{}, err
	}
	v := a.Volumes[0]
	if len(state.Versions) != 1 || len(state.Versions[0].Images) != 1 || state.Versions[0].Cut == nil || state.Authority != hash {
		return Baseline{}, fmt.Errorf("%w: not one version of the authority's volume", ErrInvalid)
	}
	b := Baseline{Cluster: a.Cluster, Closure: a.Closure, Cut: *state.Versions[0].Cut, Volume: v.Volume, Generation: v.Generation, Snapshot: state.Versions[0].Images[0], State: state}
	b.ReceiptFloor = b.Snapshot.Image.ReceiptFloor
	b.State.Versions = []logicalview.RecoveryVersion{{Cut: state.Versions[0].Cut, Pins: state.Versions[0].Pins}}
	return b, b.check()
}

// NamelessEnd reports whether the view that made b lets nameless objects end: version 4.
func (b Baseline) NamelessEnd() bool { return b.State.NamelessEnd }

// Recovery is the whole state again, as logicalview.Restore reads it.
func (b Baseline) Recovery() logicalview.RecoveryState {
	state := b.State
	state.Versions = []logicalview.RecoveryVersion{{Cut: state.Versions[0].Cut, Pins: state.Versions[0].Pins, Images: []storage.Snapshot{b.Snapshot}}}
	return state
}

// ReplayFloor is the sequence up to which a replay on the image needs no receipts,
// whatever its own floor says: all of it is in a published checkpoint. The image still has
// the floor of the checkpoint before, while A raised its own up to this one and clients
// used that room. A replay that kept these receipts could refuse an acknowledged write for
// want of room.
func (b Baseline) ReplayFloor() uint64 { return b.Snapshot.Image.Position.Sequence }

// Restore opens the baseline as a view under c, whose verifier decides about
// it and proof. The view keeps the generation it had, whatever c says: its
// open handles are of that generation.
//
// Of version 2 the view gets the retired IDs and no claim, however many there are. The
// claims are read (ClaimsFrom) and checked, one artifact at a time, and not kept. Its next
// candidate leaves the receipts up to ReplayFloor out.
func (b Baseline) Restore(ctx context.Context, c logicalview.Config, proof []byte) (*logicalview.Store, error) {
	if !b.Ranged() {
		return b.view(ctx, c, proof)
	}
	if c.Limits.Ledger == 0 {
		return nil, ErrNeedsLedger
	}
	if b.NamelessEnd() != c.NamelessEnd {
		return nil, logicalview.ErrNamelessEnd
	}
	s, err := b.view(ctx, c, proof)
	if err != nil {
		return nil, err
	}
	err = b.EachClaim(ctx, func(claim logicalview.Claim) error {
		if claim.Stage.Slot.Authority != b.Cut.Slot.Authority {
			return nil // of an earlier authority, by whose rules this view cannot judge
		}
		return s.CheckRetired(claim)
	})
	if err == nil {
		err = s.ForgetReceipts(b.Volume, b.ReplayFloor())
	}
	if err != nil {
		return nil, errors.Join(err, s.Close())
	}
	return s, nil
}

// RestorePublished extends a ranged checkpoint by a verified suffix, with
// the same retired claims and receipt floor as Restore. Confirm runs before
// any view escapes, under the caller's gate.
func (b Baseline) RestorePublished(ctx context.Context, c logicalview.Config, proof []byte, replay logicalview.RangedReplay) (*logicalview.Store, error) {
	if !b.Ranged() || c.Limits.Ledger == 0 {
		return nil, ErrNeedsLedger
	}
	var state bytes.Buffer
	if err := json.NewEncoder(&state).Encode(b.Recovery()); err != nil {
		return nil, err
	}
	c.Generation = b.State.Generation
	replay.Cut, replay.Retired = b.Cut, b.EachClaim
	return logicalview.RestorePublished(ctx, c, &state, proof, replay)
}

func (b Baseline) view(ctx context.Context, c logicalview.Config, proof []byte) (*logicalview.Store, error) {
	var state bytes.Buffer
	if err := json.NewEncoder(&state).Encode(b.Recovery()); err != nil {
		return nil, err
	}
	c.Generation = b.State.Generation
	return logicalview.Restore(ctx, c, &state, proof)
}

// check holds the parts to each other.
func (b Baseline) check() error {
	s, at := b.State, b.Snapshot.Image
	if s.Version != 1 || len(s.Versions) != 1 || s.Versions[0].Cut == nil || len(s.Versions[0].Images) != 0 || s.Versions[0].Pins != 0 || s.Selected != 0 || s.Visible != 0 || s.Pending != nil {
		return fmt.Errorf("%w: the ledgers are not of one settled version", ErrInvalid)
	}
	same := func(c *record.SelectedRef) bool { return c != nil && *c == b.Cut }
	if !same(s.Versions[0].Cut) || !same(s.Frontiers.Selected) || !same(s.Frontiers.Visible) || s.Authority != b.Cut.Slot.Authority || b.Cut.Certificate.Creator != b.Cut.Slot.Sequencer {
		return fmt.Errorf("%w: the ledgers are of another cut", ErrInvalid)
	}
	if at.Volume != b.Volume || at.Position.Volume != b.Volume || at.Position.Generation != b.Generation {
		return fmt.Errorf("%w: the catalog is of another volume history", ErrInvalid)
	}
	if b.ReceiptFloor != at.ReceiptFloor {
		return ErrReceiptFloor
	}
	if s.NamelessEnd != at.NamelessEnd {
		return fmt.Errorf("%w: the files and the ledgers differ in whether nameless objects end", ErrInvalid)
	}
	if !b.Ranged() {
		return nil
	}
	if len(s.Claims) > 0 || len(s.Handles) > 0 {
		return fmt.Errorf("%w: claims or handles beside the ranges", ErrInvalid)
	}
	return checkRanges(b.Ranges, b.Cut.Slot)
}

func limits() storage.Limits {
	return storage.Limits{Objects: 1 << 20, Entries: 1 << 20, Operations: 1 << 20, Pins: 1 << 20, FileBytes: 1 << 30}
}

// Encode writes the artifact and returns the digests of its sections. The same
// state always gives the same bytes.
func (b Baseline) Encode() ([]byte, Sections, error) {
	if err := b.check(); err != nil {
		return nil, Sections{}, err
	}
	if b.ReceiptFloor != 0 && !b.Ranged() {
		return nil, Sections{}, fmt.Errorf("%w: %d in version 1", ErrReceiptFloor, b.ReceiptFloor)
	}
	if b.NamelessEnd() && !b.Ranged() {
		return nil, Sections{}, fmt.Errorf("%w: files whose nameless objects end, in version 1", ErrInvalid)
	}
	if err := storage.ValidateSnapshot(b.Snapshot, limits(), MaxPayload); err != nil {
		return nil, Sections{}, err
	}
	catalog, err := storage.EncodeFloored(b.Snapshot.Image, limits())
	if err != nil {
		return nil, Sections{}, err
	}
	payload := slices.Concat(b.Snapshot.Data...) // validated: in catalog order
	ledgers, err := b.encodeLedgers()
	if err != nil {
		return nil, Sections{}, err
	}
	if len(catalog) > MaxCatalog || len(ledgers) > MaxLedgers {
		return nil, Sections{}, fmt.Errorf("baseline: %d catalog and %d ledger bytes: %w", len(catalog), len(ledgers), fsapi.NoSpace)
	}
	sections := Sections{Catalog: sha256.Sum256(catalog), Payload: sha256.Sum256(payload), Ledgers: sha256.Sum256(ledgers)}
	head, err := header(b, sections, [3]uint64{uint64(len(catalog)), uint64(len(payload)), uint64(len(ledgers))})
	return slices.Concat(head, catalog, payload, ledgers), sections, err
}

func (b Baseline) encodeLedgers() ([]byte, error) {
	if b.Ranged() {
		return b.encodeRanged()
	}
	return json.Marshal(b.State)
}

func header(b Baseline, s Sections, size [3]uint64) ([]byte, error) {
	return headerOf(b.version(), b, s, size)
}

func (b Baseline) version() uint32 {
	switch {
	case b.NamelessEnd():
		return nameless
	case b.Ranged() && b.ReceiptFloor != 0:
		return floored
	case b.Ranged():
		return ranged
	}
	return version
}

func headerOf(version uint32, b Baseline, s Sections, size [3]uint64) ([]byte, error) {
	k, err := record.EncodeNormalRef(b.Cut.Certificate)
	if err != nil {
		return nil, err
	}
	h := append(make([]byte, 0, headerSize), magic[:]...)
	h = binary.BigEndian.AppendUint32(h, version)
	h = binary.BigEndian.AppendUint32(h, 0)
	h = append(append(append(h, b.Cluster[:]...), b.Closure[:]...), b.Cut.Slot.Authority[:]...)
	h = binary.BigEndian.AppendUint64(h, b.Cut.Slot.Serial)
	h = append(append(append(h, k...), b.Volume[:]...), b.Generation[:]...)
	for i, sum := range []record.Hash{s.Catalog, s.Payload, s.Ledgers} {
		h = append(binary.BigEndian.AppendUint64(h, size[i]), sum[:]...)
	}
	return h, nil
}

// HeadSize is the length of the header, which Head wants.
const HeadSize = headerSize

// Head verifies the header of the baseline of manifest m, whose digest the caller has checked
// as he has every byte of the artifact, of which head is the beginning and length the whole
// length. It reports whether nameless objects end in it (version 4). What it does not look at
// is the content of the sections: that takes the whole artifact in memory, twice.
func Head(m record.ClosureCheckpoint, head []byte, length uint64) (namelessEnd bool, err error) {
	_, of, size, err := decodeHeader(m, head)
	if err != nil {
		return false, err
	}
	if length != headerSize+size[0]+size[1]+size[2] {
		return false, fmt.Errorf("%w: length", ErrInvalid)
	}
	return of == nameless, nil
}

// decodeHeader wants the header at the beginning of data to be what m names.
func decodeHeader(m record.ClosureCheckpoint, data []byte) (b Baseline, of uint32, size [3]uint64, err error) {
	if len(m.Volumes) != 1 || m.Volumes[0].Cut != m.Cut {
		return b, 0, size, fmt.Errorf("baseline: a manifest of %d volumes: %w", len(m.Volumes), fsapi.Unsupported)
	}
	b = Baseline{Cluster: m.Cluster, Closure: m.Closure, Cut: m.Cut, Volume: m.Volumes[0].Volume, Generation: m.Volumes[0].Generation}
	if len(data) < headerSize || m.Authority != m.Cut.Slot.Authority {
		return b, 0, size, fmt.Errorf("%w: too short, or a manifest of two authorities", ErrInvalid)
	}
	for i, limit := range [3]uint64{MaxCatalog, MaxPayload, MaxLedgers} {
		if size[i] = binary.BigEndian.Uint64(data[headerSize-(3-i)*40:]); size[i] > limit {
			return b, 0, size, fmt.Errorf("%w: section %d has %d bytes", ErrInvalid, i, size[i])
		}
	}
	of = binary.BigEndian.Uint32(data[len(magic):])
	if of < version || of > nameless {
		return b, 0, size, fmt.Errorf("%w: unknown version %d", ErrInvalid, of)
	}
	want, err := headerOf(of, b, Sections{Catalog: m.Catalog, Payload: m.Payload, Ledgers: m.Ledgers}, size)
	if err != nil || !bytes.Equal(data[:headerSize], want) {
		return b, 0, size, fmt.Errorf("%w: a header its manifest does not describe", ErrInvalid)
	}
	return b, of, size, nil
}

// Decode verifies data as the baseline of manifest m, whose digest the caller
// has checked: every header field and section must be what m names.
func Decode(m record.ClosureCheckpoint, data []byte) (Baseline, error) {
	b, of, size, err := decodeHeader(m, data)
	if err != nil {
		return Baseline{}, err
	}
	body := data[headerSize:]
	if uint64(len(body)) != size[0]+size[1]+size[2] {
		return Baseline{}, fmt.Errorf("%w: length", ErrInvalid)
	}
	catalog, payload, ledgers := body[:size[0]], body[size[0]:size[0]+size[1]], body[size[0]+size[1]:]
	if sha256.Sum256(catalog) != m.Catalog || sha256.Sum256(payload) != m.Payload || sha256.Sum256(ledgers) != m.Ledgers {
		return Baseline{}, fmt.Errorf("%w: a section differs from its digest", ErrInvalid)
	}
	if err := b.files(catalog, payload, of == nameless); err != nil {
		return Baseline{}, err
	}
	if of != version {
		if err := b.decodeRanged(ledgers); err != nil {
			return Baseline{}, err
		}
		if !b.Ranged() { // check would take it for version 1
			return Baseline{}, fmt.Errorf("%w: version %d without a claim artifact", ErrInvalid, of)
		}
		if b.version() != of {
			return Baseline{}, fmt.Errorf("%w: %d in version %d", ErrReceiptFloor, b.ReceiptFloor, of)
		}
	} else if err := b.decodeState(ledgers); err != nil {
		return Baseline{}, err
	}
	return b, b.check()
}

// files decodes the verified catalog and payload; each must be in canonical form.
func (b *Baseline) files(catalog, payload []byte, namelessEnd bool) error {
	image, err := storage.DecodeFloored(catalog, limits())
	if err != nil {
		return fmt.Errorf("%w: catalog: %w", ErrInvalid, err)
	}
	image.NamelessEnd = namelessEnd
	b.Snapshot = storage.Snapshot{Image: image}
	for _, p := range image.Payloads {
		if p.Size < 0 || p.Size > int64(len(payload)) {
			return fmt.Errorf("%w: the payload ends early", ErrInvalid)
		}
		b.Snapshot.Data = append(b.Snapshot.Data, slices.Clone(payload[:p.Size]))
		payload = payload[p.Size:]
	}
	if len(payload) != 0 {
		return fmt.Errorf("%w: payload bytes no file has", ErrInvalid)
	}
	if err := storage.ValidateSnapshot(b.Snapshot, limits(), MaxPayload); err != nil {
		return fmt.Errorf("%w: snapshot: %w", ErrInvalid, err)
	}
	return nil
}

// decodeState decodes the ledgers of version 1. Encoding again must give the same bytes,
// so an unknown field, a duplicate or trailing data is refused.
func (b *Baseline) decodeState(ledgers []byte) error {
	if err := json.Unmarshal(ledgers, &b.State); err != nil {
		return fmt.Errorf("%w: ledgers: %w", ErrInvalid, err)
	}
	if again, err := json.Marshal(b.State); err != nil || !bytes.Equal(again, ledgers) {
		return fmt.Errorf("%w: the ledgers are not canonical", ErrInvalid)
	}
	return nil
}
