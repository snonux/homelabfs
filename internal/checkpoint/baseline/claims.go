package baseline

// Claims written once (task 9d5, slice 6c4; docs/spec/Checkpoints-W3-producer.md, "Claim
// artifacts"). Version 1 has every claim since slot 1 in each baseline. In version 2 they
// lie in artifacts of their own, each with the claims of one range of slots, and the
// baseline names them. So a checkpoint writes only the new claims.

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/logicalview"
)

// Range names one claim artifact: it has the claims of the slots First to Last of one
// authority. Slots count anew under each authority, so a range without it would not do.
type Range struct {
	Authority   record.Hash
	First, Last uint64
	Artifact    record.ArtifactRef
}

func (r Range) String() string {
	return fmt.Sprintf("claims of slots %d to %d in artifact %s", r.First, r.Last, r.Artifact.Name)
}

// ReadArtifact returns the verified bytes of an artifact, as closurestore.Store.Get does.
type ReadArtifact func(context.Context, record.ArtifactRef) ([]byte, error)

var claimsMagic = [8]byte{'H', 'F', 'S', 'N', 'C', 'L', 'M', 'S'}

const claimsHeader = 8 + 4 + 4 + 2*16 + 32 + 8 + 8

// checkRanges wants the ranges of each authority to join without a gap from slot 1 to its
// last slot, and those of k's authority to come last and to end at k. An authority that
// comes back after another one is refused: its slots cannot start again. Whether an
// earlier authority had more slots than its ranges say, only its successor knows.
func checkRanges(ranges []Range, k record.OrderedSlot) error {
	var at Range
	ended := map[record.Hash]bool{}
	for _, r := range ranges {
		if r.Authority != at.Authority {
			if ended[r.Authority] || r.Authority == (record.Hash{}) {
				return fmt.Errorf("%w: %v: its authority came before", ErrInvalid, r)
			}
			ended[at.Authority] = true
			at = Range{Authority: r.Authority}
		}
		if r.First != at.Last+1 || r.Last < r.First {
			return fmt.Errorf("%w: %v, where slot %d must follow", ErrInvalid, r, at.Last+1)
		}
		at = r
	}
	if at.Authority != k.Authority || at.Last != k.Serial {
		return fmt.Errorf("%w: the claims end at slot %d, and the cut is slot %d", ErrInvalid, at.Last, k.Serial)
	}
	return nil
}

// EncodeClaims writes claims, which must be those of consecutive slots of one authority in
// their order, and returns their range, still without the artifact. The same claims always
// give the same bytes.
func EncodeClaims(cluster, closure record.UUID, claims []logicalview.Claim) ([]byte, Range, error) {
	if len(claims) == 0 {
		return nil, Range{}, fmt.Errorf("%w: a range without claims", ErrInvalid)
	}
	first, last := claims[0].Stage.Slot, claims[len(claims)-1].Stage.Slot
	r := Range{Authority: first.Authority, First: first.Serial, Last: last.Serial}
	size := claimsHeader
	for i, c := range claims {
		if err := inPlace(c, r, i); err != nil {
			return nil, r, err
		}
		raw, err := json.Marshal(c)
		if err != nil {
			return nil, r, err
		}
		size += 4 + len(raw)
	}
	// Made twice, so that a pass needs the memory of the artifact once: a buffer that
	// grows is there twice while it is copied.
	out := append(make([]byte, 0, size), claimsHead(cluster, closure, r)...)
	for _, c := range claims {
		raw, err := json.Marshal(c)
		if err != nil {
			return nil, r, err
		}
		out = append(binary.BigEndian.AppendUint32(out, uint32(len(raw))), raw...)
	}
	return out, r, wholeRange(r, len(claims))
}

func claimsHead(cluster, closure record.UUID, r Range) []byte {
	h := append(make([]byte, 0, claimsHeader), claimsMagic[:]...)
	h = binary.BigEndian.AppendUint32(h, 1)
	h = binary.BigEndian.AppendUint32(h, 0)
	h = append(append(append(h, cluster[:]...), closure[:]...), r.Authority[:]...)
	return binary.BigEndian.AppendUint64(binary.BigEndian.AppendUint64(h, r.First), r.Last)
}

// inPlace wants c to be the whole claim of slot number i of r.
func inPlace(c logicalview.Claim, r Range, i int) error {
	if s := c.Stage.Slot; s.Authority != r.Authority || s.Serial != r.First+uint64(i) {
		return fmt.Errorf("%w: slot %d where slot %d must follow", ErrInvalid, s.Serial, r.First+uint64(i))
	}
	if err := c.CheckResolved(); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	return nil
}

func wholeRange(r Range, n int) error {
	if r.First == 0 || r.Last < r.First || r.Last-r.First != uint64(n)-1 {
		return fmt.Errorf("%w: %d claims for slots %d to %d", ErrInvalid, n, r.First, r.Last)
	}
	return nil
}

// sameBytes holds data to the name of r's artifact, so that a careless reader cannot pass
// other bytes.
func (r Range) sameBytes(data []byte) error {
	if uint64(len(data)) != r.Artifact.Length || sha256.Sum256(data) != r.Artifact.SHA256 {
		return fmt.Errorf("%w: it has other bytes than its name says", ErrInvalid)
	}
	return nil
}

// decodeClaims hands each claim in the artifact of r to visit, one at a time. An error can
// come after some of them.
func (b Baseline) decodeClaims(r Range, data []byte, visit func(logicalview.Claim) error) error {
	if err := r.sameBytes(data); err != nil {
		return err
	}
	if !bytes.HasPrefix(data, claimsHead(b.Cluster, b.Closure, r)) {
		return fmt.Errorf("%w: unknown version, or claims of another range", ErrInvalid)
	}
	n := 0
	for rest := data[claimsHeader:]; len(rest) > 0; n++ {
		if len(rest) < 4 || uint64(len(rest)-4) < uint64(binary.BigEndian.Uint32(rest)) {
			return fmt.Errorf("%w: a claim is cut off", ErrInvalid)
		}
		raw := rest[4 : 4+binary.BigEndian.Uint32(rest)]
		rest = rest[4+len(raw):]
		var c logicalview.Claim
		if err := json.Unmarshal(raw, &c); err != nil {
			return fmt.Errorf("%w: %w", ErrInvalid, err)
		}
		if again, err := json.Marshal(c); err != nil || !bytes.Equal(again, raw) {
			return fmt.Errorf("%w: a claim is not canonical", ErrInvalid)
		}
		if err := inPlace(c, r, n); err != nil {
			return err
		}
		if err := visit(c); err != nil {
			return err
		}
	}
	return wholeRange(r, n)
}

// IsClaims reports whether data begins like a claim artifact.
func IsClaims(data []byte) bool { return bytes.HasPrefix(data, claimsMagic[:]) }

// IsBaseline reports whether data begins like a baseline artifact.
func IsBaseline(data []byte) bool { return bytes.HasPrefix(data, magic[:]) }

// ClaimsOf hands visit every claim of the claim artifact data, for a reader that has the
// artifact and no baseline which names it. It proves the form of the bytes only.
func ClaimsOf(data []byte, visit func(logicalview.Claim) error) error {
	if len(data) < claimsHeader || !IsClaims(data) {
		return fmt.Errorf("%w: no claim artifact", ErrInvalid)
	}
	var b Baseline
	var r Range
	at := data[8+4+4:]
	for _, field := range [][]byte{b.Cluster[:], b.Closure[:], r.Authority[:]} {
		at = at[copy(field, at):]
	}
	r.First, r.Last = binary.BigEndian.Uint64(at), binary.BigEndian.Uint64(at[8:])
	r.Artifact.Length, r.Artifact.SHA256 = uint64(len(data)), sha256.Sum256(data)
	return b.decodeClaims(r, data, visit)
}

// Ranged reports whether b is of version 2, 3 or 4, with its claims in artifacts of their own.
func (b Baseline) Ranged() bool { return len(b.Ranges) > 0 }

// WithRanges returns b as version 2, with its claims in ranges. Every claim up to the cut
// is published, so its ID counts as retired whether the view still holds the claim or not:
// the bytes do not depend on what the view has given up. For the same reason the marks of
// the view's backing stay out: they are set at a retirement, and a damaged baseline can
// only be made again if the same cut always gives the same bytes. A view that is restored
// has no backing yet, so it needs none.
func (b Baseline) WithRanges(ranges []Range) (Baseline, error) {
	b.Ranges, b.State.Claims = ranges, nil
	b.State.Identities = allRetired(b.State.Identities)
	b.State.Frontiers.Installed, b.State.Frontiers.Durable = nil, nil
	return b, b.check()
}

func allRetired(of []logicalview.RecoveryIdentity) []logicalview.RecoveryIdentity {
	ids := make([]logicalview.RecoveryIdentity, len(of))
	for i, id := range of {
		if ids[i] = id; id.State == claimLive {
			ids[i].State = claimRetired
		}
	}
	return ids
}

// Listed is what is needed of a baseline of version 2 at cut to read its claims, from
// ranges that somebody remembers. It has no files and cannot be encoded. ids are a ledger
// of that cut or a later one, which has every ID of the earlier.
func Listed(cluster, closure record.UUID, cut record.SelectedRef, ranges []Range, ids []logicalview.RecoveryIdentity) Baseline {
	return Baseline{Cluster: cluster, Closure: closure, Cut: cut, Ranges: ranges, State: logicalview.RecoveryState{Identities: allRetired(ids)}}
}

// The states of an ID in a view's ledger (logicalview) that matter here.
const (
	claimReserved = 1 // without a claim: its request was refused after the reservation
	claimLive     = 2
	claimRetired  = 3
)

// ClaimsFrom returns b with the reader of its claim artifacts, which Restore needs.
func (b Baseline) ClaimsFrom(read ReadArtifact) Baseline {
	b.read = read
	return b
}

// EachClaim reads the claim artifacts one after the other and hands every claim to visit,
// in the order of the slots. It refuses a missing artifact, other bytes, a claim that does
// not follow the one before, one whose ID is not in the ledger, and a last one that is not
// the cut's. The operations must also follow each other up to the position of the image
// (positions.go), so that the claims say all that a missing receipt said.
func (b Baseline) EachClaim(ctx context.Context, visit func(logicalview.Claim) error) error {
	return b.eachRange(ctx, func(r Range, at *joint) error {
		data, err := b.read(ctx, r.Artifact)
		if err != nil {
			return err
		}
		return b.decodeClaims(r, data, func(c logicalview.Claim) error {
			if err := at.claim(c); err != nil {
				return err
			}
			return visit(c)
		})
	})
}

// eachRange hands every range to do, which must bring the joint to the range's last cut.
func (b Baseline) eachRange(ctx context.Context, do func(Range, *joint) error) error {
	if !b.Ranged() || b.read == nil {
		return errors.New("baseline: no claim artifacts, or nobody to read them")
	}
	if err := checkRanges(b.Ranges, b.Cut.Slot); err != nil {
		return err
	}
	at := &joint{retired: make(map[fsapi.UUID]bool, len(b.State.Identities))}
	for _, id := range b.State.Identities {
		at.retired[id.ID] = id.State == claimRetired
	}
	var of record.Hash
	for _, r := range b.Ranges {
		if err := ctx.Err(); err != nil {
			return err
		}
		if r.Authority != of { // what its positions follow, only it can say
			of, at.done = r.Authority, positions{}
		}
		if err := do(r, at); err != nil {
			return fmt.Errorf("baseline: %v: %w", r, err)
		}
	}
	if at.last != b.Cut {
		return fmt.Errorf("%w: the last claim is of another cut", ErrInvalid)
	}
	return b.endsAtImage(at.done)
}

// joint holds the claims to what is outside their artifact: the cut before them and the
// ledger of the baseline.
type joint struct {
	last    record.SelectedRef
	retired map[fsapi.UUID]bool
	done    positions // of the operations so far, of one authority
}

// claim wants c to build on the cut before it and its ID to be a retired one.
func (j *joint) claim(c logicalview.Claim) error {
	if err := follows(c.Stage.Slot.Serial, c.Stage.Previous, j.last); err != nil {
		return err
	}
	if err := j.known(c.Stage.Slot.Serial, c.Stage.Claim); err != nil {
		return err
	}
	j.last = c.Evidence.Selected
	return j.done.claim(c)
}

func (j *joint) known(serial uint64, id fsapi.UUID) error {
	if !j.retired[id] {
		return fmt.Errorf("%w: the ledger does not have the operation of slot %d", ErrInvalid, serial)
	}
	return nil
}

// follows wants the claim of slot serial, which builds on previous, to build on before. The
// first slot of an authority names no predecessor that could be checked here.
func follows(serial uint64, previous *record.SelectedRef, before record.SelectedRef) error {
	if serial > 1 && (previous == nil || *previous != before) {
		return fmt.Errorf("%w: slot %d does not follow the slot before it", ErrInvalid, serial)
	}
	return nil
}
