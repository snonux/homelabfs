package sequencer

import (
	"slices"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// TransferInput is what A' verifies an exported Transfer against: the
// predecessor authority (the successor is A”s installed authority), the
// manifest's Projection digest, the decoded E6 transfer image, and the RC22
// E6 verifier for that image. VerifyImage is required; the caller binds it to
// closure.Verify with the predecessor authority, the obligation inventory,
// the published predecessor checkpoint and the lineage's latest promise
// (this package cannot import internal/checkpoint/closure: its sim tests
// import this package).
type TransferInput struct {
	Transfer    Transfer
	Predecessor record.NormalAuthority
	Projection  record.Hash
	Image       record.ClosureCheckpoint
	VerifyImage func(record.ClosureCheckpoint) error
	// Mixed is what the image carries beside its manifest Image after a run, and
	// VerifyMixed the required proof of it against the journals: the caller binds it to
	// origintxn.Recover with the checkpoint in RecoverInput.Checkpoint. Projection is then
	// the digest of the whole mixed checkpoint. Both are nil for an ordinary chain.
	Mixed       *record.MixedChain
	VerifyMixed func(record.MixedClosureCheckpoint) error
}

// imported is the transfer A' accepted.
type imported struct {
	transfer Transfer
	claims   map[record.UUID]TransferClaim
	results  map[record.UUID]TransferResult

	projection record.Hash
	mixed      []byte // the encoded mixed checkpoint, after a run
}

// ImportTransfer installs old A's exported RAM view at A' after verifying it
// against the SN14 transfer schema (Normal-format.md kind 20 rules and
// VerifyPlacementManifest's image rules, Preferred-owner.md "Transfer
// messages"):
//
//   - the predecessor hashes to Transfer.Authority and its sequencer is
//     Source; the installed successor differs, keeps the cluster, closure, S
//     and every member's history and R, raises every member epoch, and has a
//     sequencer on another node, with A' and B' both in every member's R;
//   - the image hashes to Projection, passes the E6 verifier, is bound to the
//     predecessor and carries Cut, IssuedThrough and no Decisions; after a run it is
//     a mixed checkpoint, which may have Decisions and which this Machine must be
//     able to go on from (checkMixedImage);
//   - the claims are exactly the image's Unresolved grants, one per issued
//     serial above K, each grant's retained bytes naming the claim's
//     operation and origin, each known choice's retained bytes choosing that
//     grant from that origin;
//   - every result is a slot mapping of the image with that result, and its
//     grant and result bytes are retained here;
//   - every holder has empty Dependencies and is a well-formed origin prefix.
//
// The referenced frames must already be in A”s Frames (fetched byte-exact by
// the delivery path); a missing frame is refused UNAVAILABLE, never treated
// as absence. A' must be fresh. An identical re-import is a no-op; any other
// import after one is STALE. On success the holders seed A”s coverage, and
// TransferredClaim and TransferredResult attach same-ID retries.
//
// Resolving a transferred claim (choice, selection, result under the
// successor authority) is the SN17 controller's work, not this machine's.
func (m *Machine) ImportTransfer(in TransferInput) error {
	if m.transfer != nil {
		if equalTransfers(m.transfer.transfer, in.Transfer) && (in.Transfer.Runs == nil || m.transfer.projection == in.Projection) {
			return nil
		}
		return reject(fsapi.Stale, "a different transfer was already imported")
	}
	if m.replaced != nil || m.slot != nil || len(m.queued) != 0 || len(m.barriers) != 0 || m.barrier != nil || len(m.covered) != 0 || m.config.Ledger.Next() != 1 || !m.runs.fresh() {
		return reject(fsapi.Stale, "transfer import into a machine that already has history")
	}
	t := in.Transfer
	if err := m.checkSuccession(in.Predecessor, t); err != nil {
		return err
	}
	mixed, err := m.checkImage(in)
	if err != nil {
		return err
	}
	if err := m.checkClaims(t, in.Image); err != nil {
		return err
	}
	if err := m.checkResults(t, in.Image); err != nil {
		return err
	}
	for _, h := range t.Holders {
		if len(h.Dependencies) != 0 {
			return reject(fsapi.Invalid, "transfer holder with dependencies")
		}
	}
	if err := m.SeedCoverage(t.Holders); err != nil {
		return err
	}
	m.transfer = newImported(t)
	m.transfer.projection, m.transfer.mixed = in.Projection, mixed
	return nil
}

// Imported returns the accepted transfer.
func (m *Machine) Imported() (Transfer, bool) {
	if m.transfer == nil {
		return Transfer{}, false
	}
	return cloneTransfer(m.transfer.transfer), true
}

// TransferredClaim returns the transferred unresolved claim of operation, to
// which a same-ID retry attaches.
func (m *Machine) TransferredClaim(operation record.UUID) (TransferClaim, bool) {
	if m.transfer == nil {
		return TransferClaim{}, false
	}
	c, ok := m.transfer.claims[operation]
	return cloneClaim(c), ok
}

// TransferredResult returns the transferred stable result of operation.
func (m *Machine) TransferredResult(operation record.UUID) (TransferResult, bool) {
	if m.transfer == nil {
		return TransferResult{}, false
	}
	r, ok := m.transfer.results[operation]
	return r, ok
}

// checkSuccession checks the predecessor against the transfer and the
// installed successor against the predecessor.
func (m *Machine) checkSuccession(p record.NormalAuthority, t Transfer) error {
	h, err := record.NormalAuthorityHash(p)
	if err != nil || h != t.Authority || p.Sequencer != t.Source {
		return reject(fsapi.Invalid, "predecessor authority is not the exported one")
	}
	s := m.config.Authority
	if m.hash == h || s.Cluster != p.Cluster || s.Closure != p.Closure || !slices.Equal(s.Admitted, p.Admitted) || len(s.Volumes) != len(p.Volumes) ||
		s.Sequencer.Node == t.Source.Node || s.Sequencer.Node == s.OwnerPartner.Node {
		return reject(fsapi.Invalid, "installed authority is not a placement successor of the predecessor")
	}
	for i, v := range s.Volumes {
		o := p.Volumes[i]
		if v.Volume != o.Volume || v.Generation != o.Generation || v.Configuration != o.Configuration || v.Epoch <= o.Epoch || !slices.Equal(v.Replicas, o.Replicas) ||
			!slices.Contains(v.Replicas, s.Sequencer.Node) || !slices.Contains(v.Replicas, s.OwnerPartner.Node) {
			return reject(fsapi.Invalid, "successor member history, epoch or replicas differ")
		}
	}
	if t.Cut.Slot.Authority != h || t.Cut.Slot.Sequencer != t.Source || t.IssuedThrough < t.Cut.Slot.Serial ||
		uint64(len(t.Claims)) != t.IssuedThrough-t.Cut.Slot.Serial {
		return reject(fsapi.Invalid, "transfer frontier does not match its cut")
	}
	return nil
}

// checkImage binds the transfer image to the projection and the transfer. For a chain
// with phase slots it returns the encoded mixed checkpoint.
func (m *Machine) checkImage(in TransferInput) ([]byte, error) {
	if in.Transfer.Runs != nil || in.Mixed != nil {
		if err := m.checkMixedImage(in); err != nil {
			return nil, err
		}
		return record.EncodeMixedClosureCheckpoint(record.MixedClosureCheckpoint{Manifest: in.Image, Mixed: *in.Mixed})
	}
	d, err := record.ClosureCheckpointDigest(in.Image)
	if err != nil || d != in.Projection {
		return nil, reject(fsapi.Invalid, "transfer image does not hash to the projection")
	}
	if len(in.Image.Decisions) != 0 {
		return nil, reject(fsapi.Invalid, "transfer image with open transactions and no mixed checkpoint")
	}
	// The manifest of a mixed checkpoint alone would lose the sessions and answers.
	if slices.ContainsFunc(in.Image.Slots, func(s record.SlotMapping) bool { return s.Grant.Kind != record.NormalGrantKind }) {
		return nil, reject(fsapi.Unsupported, "transfer image with phase slots and no mixed checkpoint")
	}
	if m.runs != nil && m.runs.base < in.Transfer.IssuedThrough {
		return nil, reject(fsapi.Invalid, "the machine's base is below a generation of the transferred chain")
	}
	return nil, bindImage(in)
}

// bindImage binds the E6 manifest to the transfer and runs the caller's E6 verifier.
func bindImage(in TransferInput) error {
	m, t := in.Image, in.Transfer
	if m.Authority != t.Authority || m.Cut != t.Cut || m.IssuedThrough != t.IssuedThrough {
		return reject(fsapi.Invalid, "transfer image is not bound to the exported cut and frontier")
	}
	if in.VerifyImage == nil {
		return reject(fsapi.Invalid, "no E6 verifier for the transfer image")
	}
	if err := in.VerifyImage(m); err != nil {
		return reject(fsapi.Invalid, "transfer image: "+err.Error())
	}
	return nil
}

// checkClaims requires the claims to be exactly the image's unresolved
// grants, with retained grant and choice bytes that bind them.
func (m *Machine) checkClaims(t Transfer, image record.ClosureCheckpoint) error {
	if !slices.IsSortedFunc(t.Claims, func(a, b TransferClaim) int { return compareOperation(a.Operation, b.Operation) }) ||
		len(t.Claims) != len(image.Unresolved) {
		return reject(fsapi.Invalid, "claims are not one sorted claim per unresolved grant")
	}
	seen := map[record.UUID]bool{}
	for _, c := range t.Claims {
		if seen[c.Operation] || !slices.Contains(image.Unresolved, c.Grant) {
			return reject(fsapi.Invalid, "claim is duplicated or names no unresolved grant of the image")
		}
		seen[c.Operation] = true
		g, err := m.transferredGrant(c.Grant, c.Operation, c.Origin)
		if err != nil {
			return err
		}
		if g.Slot.Authority != t.Authority || g.Slot.Sequencer != t.Source || g.Slot.Serial <= t.Cut.Slot.Serial || g.Slot.Serial > t.IssuedThrough {
			return reject(fsapi.Invalid, "claim grant is not an issued slot above the cut")
		}
		if c.Choice != nil {
			if err := m.transferredChoice(*c.Choice, c); err != nil {
				return err
			}
		}
	}
	return nil
}

// checkResults requires each result to be an image slot mapping carrying it,
// with retained grant and result bytes.
func (m *Machine) checkResults(t Transfer, image record.ClosureCheckpoint) error {
	if !slices.IsSortedFunc(t.Results, func(a, b TransferResult) int { return compareOperation(a.Operation, b.Operation) }) {
		return reject(fsapi.Invalid, "results are not sorted by operation")
	}
	for i, r := range t.Results {
		if i > 0 && t.Results[i-1].Operation == r.Operation || slices.ContainsFunc(t.Claims, func(c TransferClaim) bool { return c.Operation == r.Operation }) {
			return reject(fsapi.Invalid, "result operation is duplicated or also claimed")
		}
		if !slices.ContainsFunc(image.Slots, func(s record.SlotMapping) bool {
			return s.Serial == r.Selected.Slot.Serial && s.Grant == r.Grant && s.Selection == r.Selected.Certificate && s.Result != nil && *s.Result == r.Result
		}) || r.Selected.Slot.Authority != t.Authority || r.Selected.Slot.Serial > t.Cut.Slot.Serial {
			return reject(fsapi.Invalid, "result is not a selected slot of the image with that result")
		}
		if _, err := m.transferredGrant(r.Grant, r.Operation, r.Origin); err != nil {
			return err
		}
		p, err := m.transferredPayload(r.Result)
		if err != nil {
			return err
		}
		if res, ok := p.(record.NormalResult); !ok || res.Grant != r.Grant || res.Selected != r.Selected || r.Result.Creator != r.Origin {
			return reject(fsapi.Invalid, "result frame is not the origin's result of the grant")
		}
	}
	return nil
}

// transferredGrant decodes the retained grant bytes and binds operation and
// origin.
func (m *Machine) transferredGrant(ref record.NormalRef, operation record.UUID, origin record.Launch) (record.NormalGrant, error) {
	p, err := m.transferredPayload(ref)
	if err != nil {
		return record.NormalGrant{}, err
	}
	g, ok := p.(record.NormalGrant)
	if !ok || g.Operation != operation || g.OriginLaunch != origin {
		return record.NormalGrant{}, reject(fsapi.Invalid, "grant frame does not name the transferred operation and origin")
	}
	return g, nil
}

// transferredChoice requires the retained choice bytes to choose the claim's
// grant, created by its origin.
func (m *Machine) transferredChoice(ref record.NormalRef, c TransferClaim) error {
	p, err := m.transferredPayload(ref)
	if err != nil {
		return err
	}
	if choice, ok := p.(record.OriginChoice); !ok || choice.Grant != c.Grant || ref.Creator != c.Origin {
		return reject(fsapi.Invalid, "choice frame is not the origin's choice of the claimed grant")
	}
	return nil
}

// transferredPayload reads exact retained bytes; a miss is unknown evidence.
func (m *Machine) transferredPayload(ref record.NormalRef) (any, error) {
	raw, ok := m.config.Frames.Frame(ref)
	if !ok {
		return nil, reject(fsapi.Unavailable, "transferred frame bytes not retained")
	}
	if got, err := record.NormalReference(raw); err != nil || got != ref {
		return nil, reject(fsapi.Invalid, "transferred frame bytes differ from reference")
	}
	r, err := record.DecodeNormal(raw)
	if err != nil {
		return nil, reject(fsapi.Invalid, "transferred frame does not decode")
	}
	return r.Payload, nil
}

func newImported(t Transfer) *imported {
	t = cloneTransfer(t)
	i := &imported{transfer: t, claims: map[record.UUID]TransferClaim{}, results: map[record.UUID]TransferResult{}}
	for _, c := range t.Claims {
		i.claims[c.Operation] = c
	}
	for _, r := range t.Results {
		i.results[r.Operation] = r
	}
	return i
}

func cloneClaim(c TransferClaim) TransferClaim {
	if c.Choice != nil {
		choice := *c.Choice
		c.Choice = &choice
	}
	return c
}

func cloneTransfer(t Transfer) Transfer {
	claims := make([]TransferClaim, 0, len(t.Claims))
	for _, c := range t.Claims {
		claims = append(claims, cloneClaim(c))
	}
	holders := make([]record.SourceCoverage, 0, len(t.Holders))
	for _, h := range t.Holders {
		h.Dependencies = slices.Clone(h.Dependencies)
		holders = append(holders, h)
	}
	if t.Runs != nil {
		runs := *t.Runs
		t.Runs = &runs
	}
	t.Claims, t.Results, t.Holders = claims, slices.Clone(t.Results), holders
	return t
}

func equalTransfers(a, b Transfer) bool {
	return a.Authority == b.Authority && a.Source == b.Source && a.Cut == b.Cut && a.IssuedThrough == b.IssuedThrough && equalRuns(a.Runs, b.Runs) &&
		slices.EqualFunc(a.Claims, b.Claims, func(x, y TransferClaim) bool {
			return x.Operation == y.Operation && x.Origin == y.Origin && x.Grant == y.Grant && (x.Choice == nil) == (y.Choice == nil) && (x.Choice == nil || *x.Choice == *y.Choice)
		}) && slices.Equal(a.Results, b.Results) && slices.EqualFunc(a.Holders, b.Holders, sameCoverage)
}
