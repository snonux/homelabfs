// Package collateral tells the fence broker which roles a guest hosts, so that a
// stop never hits a volume, etcd member, mount or workload that its plan does not
// name (docs/spec/Fence-store.md, "Collateral inventory"). Nothing imports it yet.
//
// f3 cannot look into a guest, and a fence must work while the guest answers
// nothing. So the roles come from two files that were made while the guests ran:
// the static cluster file of the daemons and one inventory for exactly this run
// and these launches. Whatever is missing, damaged, older or contradictory refuses.
package collateral

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/fencebroker"
	"git.buetow.org/homelabfs/internal/fencebroker/codec"
	"git.buetow.org/homelabfs/internal/fencebroker/filestore"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
)

const (
	// Schema names the inventory document.
	Schema       = "homelabfs.fence-collateral/1"
	maxInventory = 64 << 10
)

// ErrInventory: the inventory does not show what the guest hosts.
var ErrInventory = errors.New("collateral: no valid inventory")

// Inventory is what was found inside the guests of one run while they ran.
type Inventory struct {
	Schema string `json:"schema"`
	Run    string `json:"run"`
	// AllowlistSHA256 is the digest of the broker's allowlist.bin.
	AllowlistSHA256 string  `json:"allowlist_sha256"`
	Guests          []Guest `json:"guests"`
}

// Guest is one guest in one launch.
type Guest struct {
	Name        string `json:"name"`
	Node        string `json:"node"`
	Incarnation string `json:"incarnation"`
	Launch      string `json:"launch"`
	// ClusterSHA256 is the digest of the static cluster file of this guest's
	// daemon, read inside the guest.
	ClusterSHA256 string   `json:"cluster_sha256"`
	EtcdMembers   []string `json:"etcd_members"`
	Mounts        []string `json:"mounts"`
	Workloads     []string `json:"workloads"`
	// Complete is the statement of whoever looked that nothing else runs there and
	// that nothing is added until the stop. The host cannot show it.
	Complete bool `json:"complete"`
}

// Source implements fencebroker.Collateral over the two files. It reads them anew
// for each request.
type Source struct {
	inventory, clusterFile string
	read                   func(string) ([]byte, error)
}

var _ fencebroker.Collateral = Source{}

// New returns the source over two files that only root can write.
func New(inventory, clusterFile string) Source {
	return Source{inventory: inventory, clusterFile: clusterFile, read: filestore.ReadFile}
}

// Roles returns every role that the target hosts, or could host without a change of
// its cluster file, in the launch that the request names.
//
// Who is A or B moves with every takeover and etcd may not answer, so the guest is
// reported as sequencer, partner and replica of each volume. The plan has to name
// all three: one that has thought of less is refused.
func (s Source) Roles(ctx context.Context, target codec.EnrolledTarget, req codec.Request) ([]fencebroker.Role, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	raw, err := s.read(s.inventory)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInventory, err)
	}
	clusterRaw, err := s.read(s.clusterFile)
	if err != nil {
		return nil, fmt.Errorf("%w: cluster file: %w", ErrInventory, err)
	}
	g, err := find(raw, target, req)
	if err != nil {
		return nil, err
	}
	if g.ClusterSHA256 != digest(clusterRaw) {
		return nil, fmt.Errorf("%w: %s runs with another cluster file", ErrInventory, g.Name)
	}
	roles, err := volumeRoles(clusterRaw, target)
	if err != nil {
		return nil, err
	}
	stated, err := g.roles()
	if err != nil {
		return nil, err
	}
	roles = append(roles, stated...)
	if err := covers(roles, req); err != nil {
		return nil, err
	}
	return roles, nil
}

func digest(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func text(u record.UUID) string { return fsapi.UUID(u).String() }

// find returns the target's entry, if the inventory is of this run, this allowlist
// and this launch.
func find(raw []byte, t codec.EnrolledTarget, req codec.Request) (Guest, error) {
	var v Inventory
	if len(raw) > maxInventory {
		return Guest{}, fmt.Errorf("%w: oversized", ErrInventory)
	}
	if err := cluster.DecodeStrict(raw, &v); err != nil {
		return Guest{}, fmt.Errorf("%w: %w", ErrInventory, err)
	}
	if v.Schema != Schema || v.Run != text(req.Run) || v.AllowlistSHA256 != hex.EncodeToString(req.AllowlistSHA256[:]) {
		return Guest{}, fmt.Errorf("%w: of another schema, run or allowlist", ErrInventory)
	}
	named := func(g Guest) bool { return g.Name == t.Name }
	i := slices.IndexFunc(v.Guests, named)
	if i < 0 || slices.ContainsFunc(v.Guests[i+1:], named) {
		return Guest{}, fmt.Errorf("%w: %s is not in it exactly once", ErrInventory, t.Name)
	}
	g, l := v.Guests[i], req.Target.Launch
	if req.Target.VM != t.VM || l.Node != t.Node || g.Node != text(l.Node) || g.Incarnation != text(l.Incarnation) || g.Launch != text(l.Launch) {
		return Guest{}, fmt.Errorf("%w: %s was looked at in another launch", ErrInventory, t.Name)
	}
	if !g.Complete {
		return Guest{}, fmt.Errorf("%w: %s is not stated to be complete", ErrInventory, t.Name)
	}
	return g, nil
}

// volumeRoles derives the roles of the target's node from the cluster file.
func volumeRoles(raw []byte, t codec.EnrolledTarget) (out []fencebroker.Role, err error) {
	c, err := cluster.Decode(raw)
	if err != nil {
		return nil, fmt.Errorf("%w: cluster file: %w", ErrInventory, err)
	}
	node := fsapi.UUID(t.Node)
	if c.Cluster != fsapi.UUID(t.Cluster) {
		return nil, fmt.Errorf("%w: the cluster file is of another cluster than %s", ErrInventory, t.Name)
	}
	for _, v := range c.Volumes {
		// A node outside a volume can still be the origin of its writes. No role says
		// that, so such a cluster has no inventory.
		if !slices.ContainsFunc(v.Members, func(m cluster.Member) bool { return m.Node == node }) {
			return nil, fmt.Errorf("%w: %s is no member of volume %s", ErrInventory, t.Name, v.ID)
		}
		for _, kind := range []fencebroker.RoleKind{fencebroker.RoleSequencer, fencebroker.RolePartner, fencebroker.RoleReplica} {
			out = append(out, fencebroker.Role{Kind: kind, Subject: record.UUID(v.ID)})
		}
	}
	return out, nil
}

// roles returns the stated roles, each once.
func (g Guest) roles() (out []fencebroker.Role, err error) {
	for _, list := range []struct {
		kind fencebroker.RoleKind
		ids  []string
	}{{fencebroker.RoleEtcd, g.EtcdMembers}, {fencebroker.RoleMount, g.Mounts}, {fencebroker.RoleWorkload, g.Workloads}} {
		for _, id := range list.ids {
			u, err := fsapi.ParseUUID(id)
			r := fencebroker.Role{Kind: list.kind, Subject: record.UUID(u)}
			if err != nil || !u.Valid() || slices.Contains(out, r) {
				return nil, fmt.Errorf("%w: %s: invalid or repeated identity %q", ErrInventory, g.Name, id)
			}
			out = append(out, r)
		}
	}
	return out, nil
}

// covers refuses a request for a volume or view that this guest does not have.
// Its proof would close a view that lives elsewhere and goes on.
func covers(roles []fencebroker.Role, req codec.Request) error {
	for _, v := range req.Views {
		if !slices.Contains(roles, fencebroker.Role{Kind: fencebroker.RoleMount, Subject: v}) {
			return fmt.Errorf("%w: view %v is not in this guest", ErrInventory, v)
		}
	}
	var volumes []record.UUID
	for _, a := range req.Form1.Predecessors {
		volumes = append(volumes, a.Volume)
	}
	for _, a := range req.Form2.FencePredecessors {
		volumes = append(volumes, a.Volume)
	}
	for _, v := range volumes {
		if !slices.Contains(roles, fencebroker.Role{Kind: fencebroker.RoleReplica, Subject: v}) {
			return fmt.Errorf("%w: volume %v is not in the cluster file", ErrInventory, v)
		}
	}
	return nil
}
