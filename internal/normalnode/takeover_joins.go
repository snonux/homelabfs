package normalnode

// What a node adds to a takeover that can ask a fence broker (exclusion.Config; task ad5, T10 and T12;
// docs/spec/Takeover/11-broker-process.md, "The join record at the nodes").

import (
	"context"
	"errors"

	"git.buetow.org/homelabfs/internal/fencebroker/codec"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/exclusion"
)

// FenceOptions are in TakeoverOptions. Allowlist are the exact bytes of codec.EncodeAllowlist, and Guest is the launch of
// the guest that this daemon runs in, as the host handed it in at this very boot (exclusion.ReadGuest).
type FenceOptions struct {
	Allowlist []byte
	Guest     codec.Target
}

var errNotBuilt = errors.New("normalnode: not built")

// TakeoverRuns is exclusion.Config.Runs at this node.
func (n *Node) TakeoverRuns(r TakeoverRoute) func(context.Context, record.NormalAuthority) ([]exclusion.Run, error) {
	return func(context.Context, record.NormalAuthority) ([]exclusion.Run, error) { return nil, errNotBuilt }
}

// TakeoverCreators is exclusion.Config.Creators at this node.
func (n *Node) TakeoverCreators() func(context.Context, record.NormalAuthority) ([]record.Launch, error) {
	return func(context.Context, record.NormalAuthority) ([]record.Launch, error) { return nil, errNotBuilt }
}

// TakeoverFloors is exclusion.Config.Floors at this node.
func (n *Node) TakeoverFloors(r TakeoverRoute) func(record.UUID) (exclusion.Floors, error) {
	return func(record.UUID) (exclusion.Floors, error) { return nil, errNotBuilt }
}
