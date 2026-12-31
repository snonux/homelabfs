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
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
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
	Schema       = "homelabfs.fence-collateral/2"
	maxInventory = 64 << 10
)

// ErrInventory: the inventory does not show what the guest hosts.
var ErrInventory = errors.New("collateral: no valid inventory")

// Inventory is what was found inside the guests of one run while they ran.
type Inventory struct {
	Schema string `json:"schema"`
	Run    string `json:"run"`
	// AllowlistSHA256 is the digest of the broker's allowlist.bin.
	AllowlistSHA256 string `json:"allowlist_sha256"`
	// StatedBy is the person who answers for every statement that no file shows. The
	// broker's record of the stop names it with the digest of this document.
	StatedBy string `json:"stated_by"`
	// Guests are all enrolled guests, not only the one to be stopped: only then does
	// a guest that was looked at twice, or a copied block, contradict something.
	Guests []Guest `json:"guests"`
}

// Guest is one guest in one launch.
type Guest struct {
	Name        string `json:"name"`
	Node        string `json:"node"`
	Incarnation string `json:"incarnation"`
	Launch      string `json:"launch"`
	// ClusterSHA256 is the digest of the static cluster file of this guest's
	// daemon, read inside the guest.
	ClusterSHA256 string `json:"cluster_sha256"`
	// LoadedClusterSHA256 is the digest of what every daemon there loaded at its start,
	// which it reads once. No file shows it: the file may have changed since.
	LoadedClusterSHA256 string `json:"loaded_cluster_sha256"`
	// OwnVolumes are the volumes that a daemon there serves by its own configuration
	// (volume_id, as nfs-serve does), whether the cluster file names them or not. One that
	// it does not name is in no other guest.
	OwnVolumes []string `json:"own_volumes"`
	// AllOriginVolumes are the volumes of every configuration of replication-serve there
	// (volume_id), also if its daemon is down or takes no part any more: it can start
	// again. The cluster file names none of them, and every node of the volume has it.
	AllOriginVolumes []string `json:"all_origin_volumes"`
	EtcdMembers      []string `json:"etcd_members"`
	Mounts           []string `json:"mounts"`
	Workloads        []string `json:"workloads"`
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

var (
	_ fencebroker.Collateral = Source{}
	// person is short, so that the evidence fits into one audit record.
	person = regexp.MustCompile(`^[a-z][a-z0-9._-]{0,31}$`)
)

// New returns the source over two files that only root can write.
func New(inventory, clusterFile string) Source {
	return Source{inventory: inventory, clusterFile: clusterFile, read: filestore.ReadFile}
}

// NewForTest is New for tests and simulations, whose files are not root's: they bring the
// reader. A test of the package filestore refuses a call of it outside the tests.
func NewForTest(inventory, clusterFile string, read func(string) ([]byte, error)) Source {
	return Source{inventory: inventory, clusterFile: clusterFile, read: read}
}

// Roles returns every role that the target hosts, or could host without a change of
// its cluster file, in the launch that the request names.
//
// Who is A or B moves with every takeover and etcd may not answer, so the guest is
// reported as sequencer, partner and replica of each volume. The plan has to name
// all three: one that has thought of less is refused.
func (s Source) Roles(ctx context.Context, allow codec.Allowlist, target codec.EnrolledTarget, req codec.Request) (fencebroker.Found, error) {
	v, roles, evidence, err := s.look(ctx, allow, target, req.Run, req.AllowlistSHA256)
	if err != nil {
		return fencebroker.Found{}, err
	}
	g, err := v.find(target, req)
	if err != nil {
		return fencebroker.Found{}, err
	}
	if err := covers(roles, g, req); err != nil {
		return fencebroker.Found{}, err
	}
	if err := v.agree(allow, roles, g, req); err != nil {
		return fencebroker.Found{}, err
	}
	return fencebroker.Found{Roles: g.all(roles), Evidence: evidence}, nil
}

// all are the roles of g with those that the cluster file gives it.
func (g Guest) all(inCluster []fencebroker.Role) []fencebroker.Role {
	roles := slices.Clone(inCluster)
	for _, r := range append(g.own(), g.stated()...) {
		if !slices.Contains(roles, r) {
			roles = append(roles, r)
		}
	}
	return roles
}

// Targets is what this inventory of run finds in each enrolled guest, as the plan of that run has to name it. A person reads it before
// anything is approved.
func (s Source) Targets(ctx context.Context, allowlist []byte, run record.UUID) (out []fencebroker.PlanTarget, err error) {
	allow, err := codec.DecodeAllowlist(allowlist)
	if err != nil {
		return nil, fmt.Errorf("%w: allowlist: %w", ErrInventory, err)
	}
	for _, t := range allow.Targets {
		v, roles, _, err := s.look(ctx, allow, t, run, sha256.Sum256(allowlist))
		if err != nil {
			return nil, err
		}
		g := v.Guests[slices.IndexFunc(v.Guests, func(g Guest) bool { return g.Name == t.Name })] // look found each one
		out = append(out, fencebroker.PlanTarget{VM: t.VM, Collateral: g.all(roles)})
	}
	return out, nil
}

// look reads both files anew and returns the inventory, if it is whole and consistent,
// the target's roles in the cluster file, and the evidence.
func (s Source) look(ctx context.Context, allow codec.Allowlist, target codec.EnrolledTarget, run record.UUID, allowlist record.Hash) (Inventory, []fencebroker.Role, string, error) {
	fail := func(err error) (Inventory, []fencebroker.Role, string, error) { return Inventory{}, nil, "", err }
	if err := ctx.Err(); err != nil {
		return fail(err)
	}
	raw, err := s.read(s.inventory)
	if err != nil {
		return fail(fmt.Errorf("%w: %w", ErrInventory, err))
	}
	clusterRaw, err := s.read(s.clusterFile)
	if err != nil {
		return fail(fmt.Errorf("%w: cluster file: %w", ErrInventory, err))
	}
	v, err := decode(raw, run, allowlist)
	if err != nil {
		return fail(err)
	}
	roles, err := volumeRoles(clusterRaw, target)
	if err != nil {
		return fail(err)
	}
	if err := v.consistent(allow, digest(clusterRaw), roles); err != nil {
		return fail(err)
	}
	return v, roles, "inventory=" + digest(raw) + " cluster=" + digest(clusterRaw) + " by=" + v.StatedBy, nil
}

// Present returns where each view is now, by the inventory of this run: every enrolled
// guest in the launch in which it was looked at.
func (s Source) Present(ctx context.Context, allow codec.Allowlist, target codec.EnrolledTarget, run record.UUID) ([]codec.GuestViews, string, error) {
	raw, err := codec.EncodeAllowlist(allow)
	if err != nil {
		return nil, "", fmt.Errorf("%w: allowlist: %w", ErrInventory, err)
	}
	v, _, evidence, err := s.look(ctx, allow, target, run, sha256.Sum256(raw))
	if err != nil {
		return nil, "", err
	}
	var out []codec.GuestViews
	for _, t := range allow.Targets {
		g := v.Guests[slices.IndexFunc(v.Guests, func(g Guest) bool { return g.Name == t.Name })] // look found each one
		at := codec.GuestViews{Target: codec.Target{VM: t.VM, Launch: codec.NodeLaunch{Node: t.Node, Incarnation: identity(g.Incarnation), Launch: identity(g.Launch)}}}
		for _, id := range g.Mounts {
			at.Views = append(at.Views, identity(id))
		}
		slices.SortFunc(at.Views, func(a, b record.UUID) int { return bytes.Compare(a[:], b[:]) })
		out = append(out, at)
	}
	return out, evidence, nil
}

func digest(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func text(u record.UUID) string { return fsapi.UUID(u).String() }

// decode returns the inventory, if it is of this run and this allowlist and a person
// stands for it.
func decode(raw []byte, run record.UUID, allowlist record.Hash) (v Inventory, err error) {
	if len(raw) > maxInventory {
		return Inventory{}, fmt.Errorf("%w: oversized", ErrInventory)
	}
	if err := cluster.DecodeStrict(raw, &v); err != nil {
		return Inventory{}, fmt.Errorf("%w: %w", ErrInventory, err)
	}
	if v.Schema != Schema || v.Run != text(run) || v.AllowlistSHA256 != hex.EncodeToString(allowlist[:]) {
		return Inventory{}, fmt.Errorf("%w: of another schema, run or allowlist", ErrInventory)
	}
	if !person.MatchString(v.StatedBy) {
		return Inventory{}, fmt.Errorf("%w: stated_by names no person", ErrInventory)
	}
	return v, nil
}

// consistent requires every enrolled guest once, each complete and with the broker's
// cluster file, and no identity in two of them. inCluster are the roles of the
// cluster file.
func (v Inventory) consistent(allow codec.Allowlist, clusterDigest string, inCluster []fencebroker.Role) error {
	guest, holder := map[string]bool{}, map[string]string{}
	for _, g := range v.Guests {
		i := slices.IndexFunc(allow.Targets, func(t codec.EnrolledTarget) bool { return t.Name == g.Name })
		switch {
		case i < 0:
			return fmt.Errorf("%w: %q is not enrolled", ErrInventory, g.Name)
		case guest[g.Name]:
			return fmt.Errorf("%w: %s is in it twice", ErrInventory, g.Name)
		case g.Node != text(allow.Targets[i].Node):
			return fmt.Errorf("%w: %s is enrolled with another node than %q", ErrInventory, g.Name, g.Node)
		case !g.Complete:
			return fmt.Errorf("%w: %s is not stated to be complete", ErrInventory, g.Name)
		case g.ClusterSHA256 != clusterDigest || g.LoadedClusterSHA256 != clusterDigest:
			return fmt.Errorf("%w: %s has, or its daemons loaded, another cluster file", ErrInventory, g.Name)
		}
		guest[g.Name] = true
		for _, c := range g.claims() {
			u, err := fsapi.ParseUUID(c.id)
			if err != nil || !u.Valid() {
				return fmt.Errorf("%w: %s: %s %q is no identity", ErrInventory, g.Name, c.what, c.id)
			}
			key := c.what + " " + c.id
			other, taken := holder[key]
			// Members of a volume of the cluster file all have it, and so have the nodes of an all-origin one.
			if shared := c.what == allOriginVolume || c.what == ownVolume && replica(inCluster, record.UUID(u)); taken && (other == g.Name || !shared) {
				return fmt.Errorf("%w: %s and %s both have %s", ErrInventory, other, g.Name, key)
			}
			if other, taken := holder[otherKind[c.what]+" "+c.id]; taken {
				return fmt.Errorf("%w: %s has %s, and %s has it as %s", ErrInventory, g.Name, key, other, otherKind[c.what])
			}
			holder[key] = g.Name
		}
	}
	for _, t := range allow.Targets {
		if !guest[t.Name] {
			return fmt.Errorf("%w: %s is enrolled and not in it", ErrInventory, t.Name)
		}
	}
	return nil
}

const ownVolume, allOriginVolume = "own volume", "all-origin volume"

// otherKind: a volume is one guest's own or an all-origin one, never both.
var otherKind = map[string]string{ownVolume: allOriginVolume, allOriginVolume: ownVolume}

// claim is one identity that only one guest can have.
type claim struct{ what, id string }

func (g Guest) claims() []claim {
	out := []claim{{"node", g.Node}, {"incarnation", g.Incarnation}, {"launch", g.Launch}}
	for _, l := range []struct {
		what string
		ids  []string
	}{{ownVolume, g.OwnVolumes}, {allOriginVolume, g.AllOriginVolumes}, {"etcd member", g.EtcdMembers}, {"mount", g.Mounts}, {"workload", g.Workloads}} {
		for _, id := range l.ids {
			out = append(out, claim{l.what, id})
		}
	}
	return out
}

// find returns the target's entry, if it is of the launch that the request names.
func (v Inventory) find(t codec.EnrolledTarget, req codec.Request) (Guest, error) {
	i := slices.IndexFunc(v.Guests, func(g Guest) bool { return g.Name == t.Name })
	if i < 0 {
		return Guest{}, fmt.Errorf("%w: %s is not in it", ErrInventory, t.Name)
	}
	g, l := v.Guests[i], req.Target.Launch
	if req.Target.VM != t.VM || l.Node != t.Node || g.Node != text(l.Node) || g.Incarnation != text(l.Incarnation) || g.Launch != text(l.Launch) {
		return Guest{}, fmt.Errorf("%w: %s was looked at in another launch", ErrInventory, t.Name)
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
		out = append(out, wholeVolume(record.UUID(v.ID))...)
	}
	return out, nil
}

func replica(roles []fencebroker.Role, volume record.UUID) bool {
	return slices.Contains(roles, fencebroker.Role{Kind: fencebroker.RoleReplica, Subject: volume})
}

// wholeVolume is every role that a volume can have.
func wholeVolume(v record.UUID) []fencebroker.Role {
	return []fencebroker.Role{{Kind: fencebroker.RoleSequencer, Subject: v}, {Kind: fencebroker.RolePartner, Subject: v}, {Kind: fencebroker.RoleReplica, Subject: v}}
}

// identity is an id that consistent has checked.
func identity(id string) record.UUID {
	u, _ := fsapi.ParseUUID(id) //nolint:errcheck // checked; else it is the zero identity, which no plan can name
	return record.UUID(u)
}

// own returns every role of the volumes that no cluster file has to name.
func (g Guest) own() (out []fencebroker.Role) {
	for _, id := range slices.Concat(g.OwnVolumes, g.AllOriginVolumes) {
		out = append(out, wholeVolume(identity(id))...)
	}
	return out
}

// stated returns the roles that are no volume's.
func (g Guest) stated() (out []fencebroker.Role) {
	for _, list := range []struct {
		kind fencebroker.RoleKind
		ids  []string
	}{{fencebroker.RoleEtcd, g.EtcdMembers}, {fencebroker.RoleMount, g.Mounts}, {fencebroker.RoleWorkload, g.Workloads}} {
		for _, id := range list.ids {
			out = append(out, fencebroker.Role{Kind: list.kind, Subject: identity(id)})
		}
	}
	return out
}

// covers refuses a request for a volume or view that this guest does not have.
// Its proof would close a view that lives elsewhere and goes on. Only a volume that
// other nodes have too can have a takeover: one of the cluster file or an all-origin one.
func covers(inCluster []fencebroker.Role, g Guest, req codec.Request) error {
	for _, v := range req.Views {
		if !slices.Contains(g.stated(), fencebroker.Role{Kind: fencebroker.RoleMount, Subject: v}) {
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
		if !replica(inCluster, v) && !slices.Contains(g.AllOriginVolumes, text(v)) {
			return fmt.Errorf("%w: volume %v is neither in the cluster file nor an all-origin volume of %s: its configuration counts, also if no daemon runs", ErrInventory, v, g.Name)
		}
	}
	return nil
}

// agree refuses all-origin volumes about which the guests contradict each other, the
// cluster file or the authority of the request: then whoever looked has not looked well,
// and "complete" is worth nothing. It is for a stop only. A stop that is recorded keeps
// its answer (Present), whoever has the volumes by now.
//
// A guest without a volume that another one has is refused as a whole, as volumeRoles
// does for a volume of the cluster file.
func (v Inventory) agree(allow codec.Allowlist, inCluster []fencebroker.Role, target Guest, req codec.Request) error {
	for _, g := range v.Guests {
		for _, id := range g.AllOriginVolumes {
			switch {
			case replica(inCluster, identity(id)):
				return fmt.Errorf("%w: %s has all-origin volume %s, which the cluster file names", ErrInventory, g.Name, id)
			case !slices.Contains(target.AllOriginVolumes, id):
				return fmt.Errorf("%w: %s has all-origin volume %s, which was not seen in %s", ErrInventory, g.Name, id, target.Name)
			}
		}
	}
	missing := func(volume record.UUID, member func(node record.UUID) bool) error {
		for _, t := range allow.Targets {
			g := v.Guests[slices.IndexFunc(v.Guests, func(g Guest) bool { return g.Name == t.Name })] // look found each one
			if !replica(inCluster, volume) && member(t.Node) && !slices.Contains(g.AllOriginVolumes, text(volume)) {
				return fmt.Errorf("%w: %s should have all-origin volume %s, which was not seen there", ErrInventory, t.Name, text(volume))
			}
		}
		return nil
	}
	for _, a := range req.Form1.Predecessors {
		if err := missing(a.Volume, func(n record.UUID) bool { return slices.Contains(a.Members, n) }); err != nil {
			return err
		}
	}
	for _, a := range req.Form2.FencePredecessors { // it names no members, so each guest has to have it
		if err := missing(a.Volume, func(record.UUID) bool { return true }); err != nil {
			return err
		}
	}
	return nil
}
