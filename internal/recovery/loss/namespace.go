package loss

import (
	"errors"
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// MaxNamespaces caps a closure's identity namespace set.
const MaxNamespaces = 64

// Request identity tags (NormalRequestID.Tag).
const (
	TagUntyped uint8 = 1 // the 3.0 RequestID, no namespace
	TagTyped   uint8 = 2 // Cluster || Namespace || ID
)

// RequestID is the typed request identity NormalRequestID as a Go value.
// Its wire form belongs to the serving-path request-document version (W2);
// until then loss activation stays gated and this is the simulation's
// rejection mapping.
type RequestID struct {
	Tag       uint8
	Cluster   record.UUID
	Namespace record.NormalNamespace
	ID        record.RequestID
}

// NamespaceSet is a closure's accepted identity namespaces and whether
// untyped (tag 1) identities are still accepted. It lives in storage-side
// state (the kind-19 record, later manifests, the promise store), never in
// the coordination registry.
type NamespaceSet struct {
	Cluster     record.UUID
	Namespaces  []record.NormalNamespace
	Tag1Allowed bool
}

// InitialSet is a closure that never had a loss: no namespace, tag 1 allowed.
func InitialSet(cluster record.UUID) NamespaceSet {
	return NamespaceSet{Cluster: cluster, Tag1Allowed: true}
}

// AfterLoss is the set a loss installs: exactly the namespace it allocated,
// tag 1 barred.
func AfterLoss(cluster record.UUID, ns record.NormalNamespace) NamespaceSet {
	return NamespaceSet{Cluster: cluster, Namespaces: []record.NormalNamespace{ns}}
}

// Admit is the rejection mapping, applied before session lookup or path
// resolution: a tag-1 identity when tag 1 is barred, or a tag-2 identity
// whose cluster or exact namespace triple is not in the set, is refused
// with ErrBarred and never recorded as a grant.
func (s NamespaceSet) Admit(id RequestID) error {
	switch id.Tag {
	case TagUntyped:
		if s.Tag1Allowed {
			return nil
		}
	case TagTyped:
		if id.Cluster == s.Cluster && slices.Contains(s.Namespaces, id.Namespace) {
			return nil
		}
	}
	return fmt.Errorf("%w: tag %d", ErrBarred, id.Tag)
}

// Merge is the closure-merge rule: the union of the sets, tag 1 allowed only
// if both allowed it. A merge above MaxNamespaces is refused and the
// closures stay separate.
func Merge(a, b NamespaceSet) (NamespaceSet, error) {
	if a.Cluster != b.Cluster {
		return NamespaceSet{}, errors.New("loss: merge across clusters")
	}
	out := NamespaceSet{Cluster: a.Cluster, Namespaces: slices.Clone(a.Namespaces), Tag1Allowed: a.Tag1Allowed && b.Tag1Allowed}
	for _, ns := range b.Namespaces {
		if !slices.Contains(out.Namespaces, ns) {
			out.Namespaces = append(out.Namespaces, ns)
		}
	}
	if len(out.Namespaces) > MaxNamespaces {
		return NamespaceSet{}, fmt.Errorf("loss: merged namespace set above %d", MaxNamespaces)
	}
	return out, nil
}

// CheckReturning applies the loss to a returning former member: a launch
// the plan names as former that offers any frame from an excluded suffix is
// quarantined, and nothing of that suffix is imported. Frames outside the
// suffixes are left to the ordinary rejoin (RC15).
func CheckReturning(loss record.NormalLossRecovery, p Plan, from record.Launch, refs []record.NormalRef) error {
	if err := record.VerifyLossLineage(loss, refs); err != nil {
		if p.IsFormer(from) {
			return fmt.Errorf("%w: %v", ErrQuarantined, err)
		}
		return err
	}
	return nil
}
