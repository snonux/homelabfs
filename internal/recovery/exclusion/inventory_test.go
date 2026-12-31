package exclusion_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"git.buetow.org/homelabfs/internal/fencebroker"
	"git.buetow.org/homelabfs/internal/fencebroker/codec"
	"git.buetow.org/homelabfs/internal/fencebroker/collateral"
	"git.buetow.org/homelabfs/internal/fencebroker/filestore"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/exclusion/exclusiontest"
)

// realInventory gives the broker of b its own inventory over two real files (internal/fencebroker/collateral). The cluster file is
// that of an all-origin cluster: it names no volume, as the installed authority does.
func realInventory(b *bench, change func(*collateral.Inventory)) {
	b.t.Helper()
	text := func(u record.UUID) string { return fsapi.UUID(u).String() }
	hash := func(raw []byte) string { h := sha256.Sum256(raw); return hex.EncodeToString(h[:]) }
	put := func(name string, v any) (string, []byte) {
		raw, err := json.Marshal(v)
		if err != nil {
			b.t.Fatal(err)
		}
		name = filepath.Join(b.t.TempDir(), name)
		if err := os.WriteFile(name, raw, 0o600); err != nil {
			b.t.Fatal(err)
		}
		return name, raw
	}
	nodes := []any{}
	for i, n := range b.auth.Admitted {
		nodes = append(nodes, map[string]any{"node_id": text(n), "admission": "admitted", "replication_addresses": []string{[]string{"192.0.2.1", "192.0.2.2", "192.0.2.3"}[i]}})
	}
	clusterFile, raw := put("cluster.json", map[string]any{"format_version": 1, "cluster_id": text(cluster), "registry_revision": 1, "nodes": nodes, "volumes": []any{}})
	refresh := func(run record.UUID) string {
		v := collateral.Inventory{Schema: collateral.Schema, Run: text(run), AllowlistSHA256: hash(b.rig.Allowlist), StatedBy: "tester"}
		for i, g := range b.rig.Guests {
			l := g.Target.Launch
			v.Guests = append(v.Guests, collateral.Guest{Name: []string{"hfs-test0", "hfs-test1", "hfs-test2"}[i], Node: text(l.Node), Incarnation: text(l.Incarnation), Launch: text(l.Launch),
				ClusterSHA256: hash(raw), LoadedClusterSHA256: hash(raw), OwnVolumes: []string{}, AllOriginVolumes: []string{text(b.rig.Volume)},
				EtcdMembers: []string{}, Mounts: []string{}, Workloads: []string{}, Complete: true})
		}
		if change != nil {
			change(&v)
		}
		name, _ := put("collateral.json", v)
		return name
	}
	b.rig.Planned = func(*exclusiontest.Guest) (out []fencebroker.Role) {
		for _, k := range []fencebroker.RoleKind{fencebroker.RoleSequencer, fencebroker.RolePartner, fencebroker.RoleReplica} {
			out = append(out, fencebroker.Role{Kind: k, Subject: b.rig.Volume})
		}
		return out
	}
	b.rig.Inventory = perRun{refresh, clusterFile}
}

// perRun is the real inventory over the document that a person wrote for a run.
type perRun struct {
	write       func(run record.UUID) string
	clusterFile string
}

func (p perRun) Roles(ctx context.Context, a codec.Allowlist, t codec.EnrolledTarget, r codec.Request) (fencebroker.Found, error) {
	return collateral.NewForTest(p.write(r.Run), p.clusterFile, filestore.ReadFileUnprivileged).Roles(ctx, a, t, r)
}

func (p perRun) Present(ctx context.Context, a codec.Allowlist, t codec.EnrolledTarget, run record.UUID) ([]codec.GuestViews, string, error) {
	return collateral.NewForTest(p.write(run), p.clusterFile, filestore.ReadFileUnprivileged).Present(ctx, a, t, run)
}

// Every node of an all-origin volume serves it, and no cluster file names it: C3 has to come through the broker's own inventory all
// the same, by a stop and by the recorded one.
func TestTheBrokersOwnInventoryAllowsATakeover(t *testing.T) {
	b := newBench(t)
	realInventory(b, nil)
	b.finish(b.attempt(9))
	b.counts(1, 1, 1)
	b.end(9)
	b.finish(b.attempt(10))
	b.counts(2, 1, 1)
}

// The other way round: with a member that has not got the volume, a volume that is one guest's own, or a plan that has forgotten
// what A can have become, nothing is stopped. The same attempt goes on once a person has corrected the inventory.
func TestTheBrokersOwnInventoryStopsNothingUnplanned(t *testing.T) {
	for name, c := range map[string]struct {
		says   string
		change func(*collateral.Inventory)
		roles  int
	}{
		"C has not got it": {"hfs-test2 should have all-origin volume", func(v *collateral.Inventory) { v.Guests[2].AllOriginVolumes = []string{} }, 3},
		"A has not got it": {"nor an all-origin volume of hfs-test0", func(v *collateral.Inventory) { v.Guests[0].AllOriginVolumes = []string{} }, 3},
		"it is A's own": {"has it as", func(v *collateral.Inventory) {
			g := &v.Guests[0]
			g.OwnVolumes, g.AllOriginVolumes = g.AllOriginVolumes, g.OwnVolumes
		}, 3},
		"it is C's own": {"has it as", func(v *collateral.Inventory) {
			g := &v.Guests[2]
			g.OwnVolumes, g.AllOriginVolumes = g.AllOriginVolumes, g.OwnVolumes
		}, 3},
		"no replica in the plan": {"collateral not enumerated: role 3/", nil, 2},
	} {
		t.Run(name, func(t *testing.T) {
			b := newBench(t)
			corrected := false
			realInventory(b, func(v *collateral.Inventory) {
				if c.change != nil && !corrected {
					c.change(v)
				}
			})
			planned := b.rig.Planned
			b.rig.Planned = func(g *exclusiontest.Guest) []fencebroker.Role { return planned(g)[:c.roles] }
			attempt := b.attempt(9)
			b.waits(attempt, 1, waitA, "is stored")
			b.waits(attempt, 2, waitA, c.says)
			if n := b.rig.Stops(id(nodeA)); n != 0 {
				t.Fatalf("%d stops", n)
			}
			if c.change == nil {
				return // a plan is not corrected but replaced
			}
			corrected = true
			b.finish(attempt)
			if n := b.rig.Stops(id(nodeA)); n != 1 {
				t.Fatalf("%d stops", n)
			}
		})
	}
}
