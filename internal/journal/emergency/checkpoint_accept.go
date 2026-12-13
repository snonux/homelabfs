package emergency

import (
	"errors"
	"fmt"
	"reflect"
)

// ErrAcceptance reports a CheckpointAcceptance that does not accept the
// expected checkpoint (wrong kind, mode, target, identity or an unverified
// proof).
var ErrAcceptance = errors.New("emergency: checkpoint acceptance rejected")

// Frame kinds a CheckpointAcceptance may name (l.709-721). The frame codecs
// belong to the journal 2.0 task; these are only the closed-sum targets.
const (
	acceptFrameNormal    uint16 = 64  // CHECKPOINT_ACCEPT, mode NORMAL (2.0 only)
	acceptFrameProtect   uint16 = 130 // E_PROTECT
	acceptFrameEmergency uint16 = 132 // E_CHECKPOINT
)

// AcceptanceIdentity is what an acceptance frame must bind for one volume
// of a kind-10 checkpoint: the volume, the common checkpoint UUID, the exact
// manifest object, its closure and that volume's committed and applied
// positions.
type AcceptanceIdentity struct {
	Volume     UUID
	Checkpoint UUID
	Manifest   ObjectRef
	Closure    ClosureKey
	Committed  Position
	Applied    Position
}

// IdentityOf returns the identity a kind-10 checkpoint requires of the
// acceptance of volume; manifest is the ref of its exact object bytes.
func IdentityOf(c Checkpoint, manifest ObjectRef, volume UUID) (AcceptanceIdentity, error) {
	for i, v := range c.Closure.Volumes {
		if v == volume && i < len(c.Committed) && i < len(c.Applied) {
			return AcceptanceIdentity{Volume: v, Checkpoint: c.Checkpoint, Manifest: manifest,
				Closure: c.Closure, Committed: c.Committed[i], Applied: c.Applied[i]}, nil
		}
	}
	return AcceptanceIdentity{}, fmt.Errorf("%w: volume %x not in the checkpoint closure", ErrAcceptance, volume)
}

// ResolvedFrame is the independently resolved and decoded frame a RecordRef
// names: its kind and envelope tags, the identity an acceptance frame binds
// (kinds 64 and 132), the target of an E_PROTECT (kind 130), and whether
// its durable graph was verified (for E_PROTECT: that its verified prefix,
// objects and dependencies cover the entire checkpoint graph).
type ResolvedFrame struct {
	Kind       uint16
	Encoding   uint8
	Protection uint8
	Identity   AcceptanceIdentity
	Target     RecordRef
	Verified   bool
}

// FrameResolver resolves a RecordRef to its decoded frame facts; false
// means the frame is missing, which rejects the acceptance.
type FrameResolver func(RecordRef) (ResolvedFrame, bool)

// CheckAcceptance checks the closed sum against resolved frames (l.709-721):
// tag 1 needs an actual NORMAL (2,1) kind-64 frame binding want; tag 2 needs
// an EMERGENCY (2,2) kind-132 frame binding want and a (2,2) kind-130
// E_PROTECT whose target is exactly that frame. Every frame must be
// verified. Kind 49, a missing E_PROTECT, mode-E kind 64, NORMAL kind 132,
// a mismatched identity or target, or a hash-only proof is rejected. The
// current normal pair and GC predicates are separate (CheckRetentionGate).
func CheckAcceptance(a CheckpointAcceptance, resolve FrameResolver, want AcceptanceIdentity, minor uint16) error {
	if err := a.Validate(minor); err != nil {
		return err
	}
	if a.Volume != want.Volume || a.Checkpoint != want.Checkpoint || a.Manifest != want.Manifest {
		return fmt.Errorf("%w: header does not name the expected checkpoint", ErrAcceptance)
	}
	kind, protection := acceptFrameNormal, ProtectionNormal
	if a.Tag == AcceptanceEmergency {
		kind, protection = acceptFrameEmergency, ProtectionEmergency
	}
	f, ok := resolve(a.Acceptance)
	if !ok || !f.Verified || f.Kind != kind || f.Encoding != EncodingV2 || f.Protection != protection {
		return fmt.Errorf("%w: acceptance frame kind/mode", ErrAcceptance)
	}
	if !reflect.DeepEqual(f.Identity, want) {
		return fmt.Errorf("%w: acceptance frame identity", ErrAcceptance)
	}
	if a.Tag == AcceptanceNormal {
		return nil
	}
	p, ok := resolve(a.Protection)
	if !ok || !p.Verified || p.Kind != acceptFrameProtect || p.Encoding != EncodingV2 || p.Protection != ProtectionEmergency {
		return fmt.Errorf("%w: E_PROTECT kind/mode", ErrAcceptance)
	}
	if !reflect.DeepEqual(p.Target, a.Acceptance) {
		return fmt.Errorf("%w: E_PROTECT target", ErrAcceptance)
	}
	return nil
}

// Retention modes of CheckRetentionGate: the mode of the current retention
// step, not of the acceptance's source history.
const (
	RetentionNormal    uint8 = 1
	RetentionEmergency uint8 = 2
)

// RetentionGate holds the facts besides acceptance that retention needs
// (l.735-747): in normal mode the real current normal pair, and in every
// mode complete durable obligations and closure publication.
type RetentionGate struct {
	Mode        uint8
	CurrentPair bool
	Obligations bool
	Published   bool
}

// CheckRetentionGate admits retention only with a valid acceptance and the
// gate facts. Historic EMERGENCY coverage keeps tag 2 after exit and stays a
// recovery source, but normal-mode retention still needs the current pair:
// old E evidence never stands in for it.
func CheckRetentionGate(g RetentionGate, a CheckpointAcceptance, resolve FrameResolver, want AcceptanceIdentity, minor uint16) error {
	if g.Mode != RetentionNormal && g.Mode != RetentionEmergency {
		return fmt.Errorf("%w: retention mode %d", ErrValue, g.Mode)
	}
	if err := CheckAcceptance(a, resolve, want, minor); err != nil {
		return err
	}
	switch {
	case g.Mode == RetentionNormal && !g.CurrentPair:
		return fmt.Errorf("%w: normal retention without the current normal pair", ErrAcceptance)
	case !g.Obligations:
		return fmt.Errorf("%w: incomplete durable obligations", ErrAcceptance)
	case !g.Published:
		return fmt.Errorf("%w: closure not published", ErrAcceptance)
	}
	return nil
}
