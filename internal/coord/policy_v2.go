package coord

import (
	"bytes"
	"encoding/hex"
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/fsapi"
)

// Placement triggers of the RC10 attempt record (EM20). The closure
// reservation code still refuses them (fail closed) until the EM21 controller
// wires their step sets; Takeover.md "Joint node and replica-set admission"
// defines the profiles. A re-install is TriggerPlacement with Supersedes.
const (
	TriggerPlacement Trigger = 4
	TriggerAdmit     Trigger = 5
)

// PolicyV2 is coordination policy format 2 (EM20). Its registry is static
// config format 2 (admission only), and each volume carries a replica-set
// mirror R that need not be the fixed Primary/Sync/Async triple. Like format
// 1 it is a candidate control policy: R here is a mirror for plan checks and
// never installs R (the installed normal3 authority does); Placement
// authorizes one attempt and never activates it. Format 1 (Policy) is
// unchanged; each format's decoder refuses the other's bytes.
type PolicyV2 struct {
	Format              uint64
	Registry            cluster.ConfigV2
	Mode                Mode
	EmergencyGeneration fsapi.UUID
	ServingNode         fsapi.UUID
	Recovery            []RecoveryPeer
	Volumes             []VolumeV2
	Placement           *PlacementAuthorization
}

// VolumeV2 is one volume's history, its closure and the R mirror: 3..4096
// admitted nodes in ascending byte order, without roles.
type VolumeV2 struct {
	ID       fsapi.UUID
	History  cluster.History
	Closure  fsapi.UUID
	Replicas []fsapi.UUID
}

// PlacementAuthorization is the coordination allocation of one placement,
// admit or re-install attempt: the operator plan's closure, V, X and D, bound
// to the observed installed authority hash (lowercase hex) and the registry
// revision of this policy. A move names Volume, Leaving and Target; an admit
// names only Target; a re-install names none of them and supersedes the stuck
// placement attempt. Supersedes is ascending and unique, as in the RC10
// attempt record.
type PlacementAuthorization struct {
	Attempt          fsapi.UUID
	Trigger          Trigger
	Closure          fsapi.UUID
	Volume           fsapi.UUID
	Leaving          fsapi.UUID
	Target           fsapi.UUID
	Authority        string
	RegistryRevision uint64
	Supersedes       []fsapi.UUID
}

// EncodePolicyV2 returns the canonical versioned JSON of a valid policy.
func EncodePolicyV2(p PolicyV2) ([]byte, error) {
	if err := p.Validate(); err != nil {
		return nil, err
	}
	return encode(p)
}

// DecodePolicyV2 accepts only canonical, valid format-2 bytes.
func DecodePolicyV2(data []byte) (PolicyV2, error) {
	var p PolicyV2
	if err := decode(data, &p); err != nil {
		return PolicyV2{}, err
	}
	if err := p.Validate(); err != nil {
		return PolicyV2{}, err
	}
	return p, nil
}

// Replicas returns a copy of the R mirror of volume, or nil.
func (p PolicyV2) Replicas(volume fsapi.UUID) []fsapi.UUID {
	for _, v := range p.Volumes {
		if v.ID == volume {
			return slices.Clone(v.Replicas)
		}
	}
	return nil
}

// Validate verifies default-deny format-2 shape; it does not establish
// authority, readiness or activation.
func (p PolicyV2) Validate() error {
	if p.Format != 2 {
		return fmt.Errorf("unsupported policy format")
	}
	registry, err := cluster.NewV2(p.Registry)
	if err != nil {
		return fmt.Errorf("policy registry: %w", err)
	}
	if err := p.validateVolumes(registry); err != nil {
		return err
	}
	switch p.Mode {
	case Normal:
		if p.EmergencyGeneration.Valid() || p.ServingNode.Valid() || len(p.Recovery) != 0 {
			return fmt.Errorf("normal policy contains emergency permissions")
		}
		if p.Placement != nil {
			return p.validatePlacement(registry)
		}
	case Emergency:
		if p.Placement != nil {
			return fmt.Errorf("placement attempts are refused in emergency mode")
		}
		if !p.EmergencyGeneration.Valid() || !admitted(registry, p.ServingNode) || len(p.Recovery) > 4096 {
			return fmt.Errorf("invalid emergency generation or serving node")
		}
		return p.validateRecovery(registry)
	default:
		return fmt.Errorf("unknown admission mode")
	}
	return nil
}

// CheckRecovery is the format-2 counterpart of Policy.CheckRecovery: only a
// manually installed emergency recovery-transfer scope.
func (p PolicyV2) CheckRecovery(node, volume fsapi.UUID) error {
	if err := p.Validate(); err != nil {
		return fmt.Errorf("%w: invalid policy: %v", ErrDenied, err)
	}
	if p.Mode != Emergency {
		return ErrDenied
	}
	for _, peer := range p.Recovery {
		if peer.Node == node && slices.Contains(peer.Volumes, volume) {
			return nil
		}
	}
	return ErrDenied
}

func (p PolicyV2) validateVolumes(registry *cluster.Registry) error {
	if len(p.Volumes) > 4096 {
		return fmt.Errorf("too many volumes")
	}
	seen := make(map[fsapi.UUID]bool)
	for _, v := range p.Volumes {
		h := v.History
		if !v.ID.Valid() || seen[v.ID] || v.ID == p.Registry.Cluster || !v.Closure.Valid() || !h.Generation.Valid() || !h.Configuration.Valid() || h.Epoch == 0 || h.CoordinatorTerm == 0 {
			return fmt.Errorf("invalid or duplicate volume %s", v.ID)
		}
		if _, ok := registry.Node(v.ID); ok {
			return fmt.Errorf("volume reuses node identity")
		}
		seen[v.ID] = true
		if len(v.Replicas) < 3 || len(v.Replicas) > 4096 {
			return fmt.Errorf("volume %s replica count out of bounds", v.ID)
		}
		for i, n := range v.Replicas {
			if !admitted(registry, n) || (i > 0 && bytes.Compare(v.Replicas[i-1][:], n[:]) >= 0) {
				return fmt.Errorf("volume %s replica set is unsorted, duplicated or names a nonadmitted node", v.ID)
			}
		}
	}
	return nil
}

func (p PolicyV2) validateRecovery(registry *cluster.Registry) error {
	seen := make(map[fsapi.UUID]bool)
	for _, peer := range p.Recovery {
		if !admitted(registry, peer.Node) || peer.Node == p.ServingNode || seen[peer.Node] || len(peer.Volumes) == 0 || len(peer.Volumes) > 4096 {
			return fmt.Errorf("invalid recovery peer")
		}
		seen[peer.Node] = true
		volumes := make(map[fsapi.UUID]bool)
		for _, volume := range peer.Volumes {
			if p.Replicas(volume) == nil || volumes[volume] {
				return fmt.Errorf("unknown or duplicate recovery volume")
			}
			volumes[volume] = true
		}
	}
	return nil
}

// validatePlacement checks the plan preconditions that the policy can see.
// The authority-side ones (D in S, X neither A nor B, one live attempt) are
// the controller's and the kind-28 graph's.
func (p PolicyV2) validatePlacement(registry *cluster.Registry) error {
	a := *p.Placement
	raw, err := hex.DecodeString(a.Authority)
	if err != nil || len(raw) != 32 || hex.EncodeToString(raw) != a.Authority || !a.Attempt.Valid() || a.RegistryRevision != p.Registry.Revision || len(a.Supersedes) > 32 {
		return fmt.Errorf("placement plan identity, authority or registry revision")
	}
	for i := 1; i < len(a.Supersedes); i++ {
		if bytes.Compare(a.Supersedes[i-1][:], a.Supersedes[i][:]) >= 0 {
			return fmt.Errorf("placement plan supersedes not ascending and unique")
		}
	}
	var members []VolumeV2
	for _, v := range p.Volumes {
		if v.Closure == a.Closure {
			members = append(members, v)
		}
	}
	if len(members) == 0 {
		return fmt.Errorf("placement plan names an unknown closure")
	}
	var zero fsapi.UUID
	switch {
	case a.Trigger == TriggerAdmit:
		return checkAdmit(registry, a, members, zero)
	case a.Trigger == TriggerPlacement && a.Target == zero:
		if a.Volume != zero || a.Leaving != zero || len(a.Supersedes) == 0 {
			return fmt.Errorf("re-install plan names a move or supersedes nothing")
		}
		return nil
	case a.Trigger == TriggerPlacement:
		return checkMove(registry, a, members)
	}
	return fmt.Errorf("placement plan trigger %d", a.Trigger)
}

// checkAdmit: the target is registry-admitted (the pending flip lands in the
// same policy revision) and in no member's R.
func checkAdmit(registry *cluster.Registry, a PlacementAuthorization, members []VolumeV2, zero fsapi.UUID) error {
	if a.Volume != zero || a.Leaving != zero || len(a.Supersedes) != 0 || !admitted(registry, a.Target) {
		return fmt.Errorf("admit plan shape or target admission")
	}
	for _, v := range members {
		if slices.Contains(v.Replicas, a.Target) {
			return fmt.Errorf("admit target is already a replica")
		}
	}
	return nil
}

// checkMove: V is a closure member, X in R(V), D admitted and outside R(V).
func checkMove(registry *cluster.Registry, a PlacementAuthorization, members []VolumeV2) error {
	if len(a.Supersedes) != 0 || a.Leaving == a.Target || !admitted(registry, a.Target) {
		return fmt.Errorf("move plan shape or target admission")
	}
	for _, v := range members {
		if v.ID == a.Volume {
			if !slices.Contains(v.Replicas, a.Leaving) || slices.Contains(v.Replicas, a.Target) {
				return fmt.Errorf("move plan needs X in R(V) and D outside it")
			}
			return nil
		}
	}
	return fmt.Errorf("move plan volume is not a closure member")
}

func admitted(registry *cluster.Registry, node fsapi.UUID) bool {
	n, ok := registry.Node(node)
	return ok && n.Admission == cluster.Admitted
}
