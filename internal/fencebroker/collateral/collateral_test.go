package collateral

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fencebroker"
	"git.buetow.org/homelabfs/internal/fencebroker/codec"
	"git.buetow.org/homelabfs/internal/fencebroker/filestore"
	"git.buetow.org/homelabfs/internal/journal/record"
)

func uid(b byte) record.UUID { return record.UUID{15: b} }

const (
	vm, node, clusterID, incarnation, launch = 0x10, 0x20, 0x30, 0x60, 0x68
	volume1, volume2, view, etcd, work       = 0x01, 0x02, 0x75, 0x90, 0xa0
	run, recovery                            = 0x70, 0x71
)

// clusterFile is a static cluster of three nodes with two volumes.
func clusterFile() string {
	nodes, volumes := []string{}, []string{}
	for i := range byte(3) {
		nodes = append(nodes, fmt.Sprintf(`{"node_id":%q,"admission":"admitted","replication_addresses":["192.0.2.%d"]}`, text(uid(node+i)), i+1))
	}
	for _, v := range []byte{volume1, volume2} {
		volumes = append(volumes, fmt.Sprintf(`{"volume_id":%q,"generation":%q,"configuration":%q,"epoch":4,"coordinator_term":7,"members":[{"node_id":%q,"role":"async"},{"node_id":%q,"role":"primary"},{"node_id":%q,"role":"sync"}]}`,
			text(uid(v)), text(uid(0x51)), text(uid(0x52)), text(uid(node)), text(uid(node+1)), text(uid(node+2))))
	}
	return fmt.Sprintf(`{"format_version":1,"cluster_id":%q,"registry_revision":1,"nodes":[%s],"volumes":[%s]}`, text(uid(clusterID)), strings.Join(nodes, ","), strings.Join(volumes, ","))
}

// rig is one valid pair of files, the enrolled guest and a request for it.
type rig struct {
	t                  *testing.T
	inventory, cluster string
	key                ed25519.PrivateKey
	allow              []byte
	target             codec.EnrolledTarget
	req                codec.Request
	source             Source
}

func newRig(t *testing.T) *rig {
	t.Helper()
	dir := t.TempDir()
	r := &rig{t: t, inventory: filepath.Join(dir, "collateral.json"), cluster: filepath.Join(dir, "cluster.json"), key: ed25519.NewKeyFromSeed(make([]byte, 32))}
	r.target = codec.EnrolledTarget{Name: "hfs-test0", VM: uid(vm), Node: uid(node), Cluster: uid(clusterID), ConfigPath: "/c", ConfigSHA256: record.Hash{1}, Datasets: []uint64{1}, Disks: []record.Hash{{2}}}
	var err error
	r.allow, err = codec.EncodeAllowlist(codec.Allowlist{HostKeySHA256: record.Hash{3}, Datastore: codec.Datastore, Root: codec.DatastoreRoot,
		AttestationKey: [32]byte(r.key.Public().(ed25519.PublicKey)), Targets: []codec.EnrolledTarget{r.target}})
	if err != nil {
		t.Fatal(err)
	}
	authority := func(epoch uint64) []record.Authority {
		return []record.Authority{{Volume: uid(volume1), Generation: uid(0x51), Configuration: uid(0x52), Epoch: epoch, Owner: uid(node), Partner: uid(node + 1),
			Members: []record.UUID{uid(node), uid(node + 1), uid(node + 2)}, CoordinatorTerm: 7, OwnerIncarnation: uid(incarnation), PartnerIncarnation: uid(incarnation + 1)}}
	}
	r.req = codec.Request{Form: codec.Form1, Run: uid(run), PolicySHA256: codec.PolicyDigest(), AllowlistSHA256: sha256.Sum256(r.allow), Recovery: uid(recovery),
		Target:             codec.Target{VM: uid(vm), Launch: codec.NodeLaunch{Node: uid(node), Incarnation: uid(incarnation), Launch: uid(launch)}},
		Form1:              codec.Form1Binding{PlanSHA256: record.Hash{9}, Predecessors: authority(4), Successors: authority(5)},
		ServingGenerations: []record.UUID{uid(0x73)}, Views: []record.UUID{uid(view)}, Nonce: record.Hash{8},
		Authorization: record.Artifact{Kind: 6, ID: uid(0x77), Length: 1, SHA256: record.Hash{1}}}
	r.put(r.cluster, clusterFile())
	r.put(r.inventory, r.document())
	r.source = New(r.inventory, r.cluster)
	r.source.read = filestore.ReadFileUnprivileged // the directories above a test's are not root's
	return r
}

func (r *rig) put(name, body string) {
	r.t.Helper()
	if err := os.WriteFile(name, []byte(body), 0o600); err != nil {
		r.t.Fatal(err)
	}
}

// document is the inventory as it is written by hand.
func (r *rig) document() string {
	allow := sha256.Sum256(r.allow)
	return fmt.Sprintf(`{"schema":"homelabfs.fence-collateral/1","run":%q,"allowlist_sha256":%q,"guests":[{"name":"hfs-test0","node":%q,"incarnation":%q,"launch":%q,"cluster_sha256":%q,"etcd_members":[%q],"mounts":[%q],"workloads":[%q],"complete":true}]}`,
		text(uid(run)), hex.EncodeToString(allow[:]), text(uid(node)), text(uid(incarnation)), text(uid(launch)), digest([]byte(clusterFile())), text(uid(etcd)), text(uid(view)), text(uid(work)))
}

func want() (out []fencebroker.Role) {
	for _, v := range []byte{volume1, volume2} {
		out = append(out, fencebroker.Role{Kind: fencebroker.RoleSequencer, Subject: uid(v)}, fencebroker.Role{Kind: fencebroker.RolePartner, Subject: uid(v)}, fencebroker.Role{Kind: fencebroker.RoleReplica, Subject: uid(v)})
	}
	return append(out, fencebroker.Role{Kind: fencebroker.RoleEtcd, Subject: uid(etcd)}, fencebroker.Role{Kind: fencebroker.RoleMount, Subject: uid(view)}, fencebroker.Role{Kind: fencebroker.RoleWorkload, Subject: uid(work)})
}

// The configured async replica is reported as A and B of its volumes too, because
// a takeover can have made it either.
func TestRolesAreAllThatTheGuestCouldHost(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	got, err := r.source.Roles(t.Context(), r.target, r.req)
	if err != nil || !slices.Equal(got, want()) {
		t.Errorf("%v %v", got, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if got, err := r.source.Roles(ctx, r.target, r.req); err == nil || got != nil {
		t.Errorf("after the end: %v %v", got, err)
	}
}

// Every inventory that is missing, damaged, of something else or incomplete gives
// an error and no role at all.
func TestAnInventoryOfAnythingElseIsRefused(t *testing.T) {
	t.Parallel()
	edit := func(old, now string) func(*rig) {
		return func(r *rig) {
			doc := r.document()
			if strings.Count(doc, old) != 1 {
				r.t.Fatalf("%q is %d times in the document", old, strings.Count(doc, old))
			}
			r.put(r.inventory, strings.Replace(doc, old, now, 1))
		}
	}
	// recluster changes the cluster file and names its digest in the inventory.
	recluster := func(change func(string) string) func(*rig) {
		return func(r *rig) {
			c := change(clusterFile())
			if c == clusterFile() {
				r.t.Fatal("nothing changed")
			}
			r.put(r.cluster, c)
			edit(digest([]byte(clusterFile())), digest([]byte(c)))(r)
		}
	}
	guest := func(r *rig) string {
		_, g, _ := strings.Cut(r.document(), `"guests":[`)
		return strings.TrimSuffix(g, "]}")
	}
	q := func(b byte) string { return `"` + text(uid(b)) + `"` }
	for name, change := range map[string]func(*rig){
		"no inventory":             func(r *rig) { r.source.inventory += ".not" },
		"no cluster file":          func(r *rig) { r.source.clusterFile += ".not" },
		"empty":                    func(r *rig) { r.put(r.inventory, "") },
		"oversized":                func(r *rig) { r.put(r.inventory, r.document()+strings.Repeat(" ", maxInventory)) },
		"trailing":                 func(r *rig) { r.put(r.inventory, r.document()+"{}") },
		"other schema":             edit("collateral/1", "collateral/2"),
		"other run":                edit(q(run), q(run+1)),
		"other allowlist":          func(r *rig) { r.req.AllowlistSHA256[0]++ },
		"other node":               edit(`"node":`+q(node), `"node":`+q(node+1)),
		"other incarnation":        edit(q(incarnation), q(incarnation+1)),
		"other launch":             edit(q(launch), q(launch+1)),
		"request of a new boot":    func(r *rig) { r.req.Target.Launch.Incarnation = uid(incarnation + 1) },
		"request of another VM":    func(r *rig) { r.req.Target.VM = uid(vm + 1) },
		"enrolled as another node": func(r *rig) { r.target.Node = uid(node + 1) },
		"other guest":              edit(`"hfs-test0"`, `"hfs-test1"`),
		"guest twice":              func(r *rig) { g := guest(r); edit(g, g+","+g)(r) },
		"not complete":             edit("true", "false"),
		"complete as text":         edit("true", `"true"`),
		"complete not said":        edit(`,"complete":true`, ""),
		"mounts not said":          edit(`"mounts":[`+q(view)+`],`, ""),
		"mounts null":              edit(`"mounts":[`+q(view)+`]`, `"mounts":null`),
		"second mounts":            edit(`"mounts":`, `"Mounts":[],"mounts":`),
		"unknown field":            edit(`"complete"`, `"note":"x","complete"`),
		"mount twice":              edit(q(view), q(view)+","+q(view)),
		"zero member":              edit(q(etcd), q(0)),
		"etcd's own spelling":      edit(q(etcd), `"8e9e05c52164694d"`),
		"another cluster file":     func(r *rig) { r.put(r.cluster, clusterFile()+"\n") },
		"damaged cluster file":     recluster(func(s string) string { return s[1:] }),
		"another cluster":          recluster(func(s string) string { return strings.Replace(s, text(uid(clusterID)), text(uid(clusterID+1)), 1) }),
		"no volumes":               recluster(func(s string) string { s, _, _ = strings.Cut(s, `"volumes":[`); return s + `"volumes":[]}` }),
		"no member of a volume": recluster(func(s string) string {
			i := strings.LastIndex(s, text(uid(node)))
			s = s[:i] + text(uid(node+3)) + s[i+36:]
			return strings.Replace(s, `],"volumes"`, fmt.Sprintf(`,{"node_id":%q,"admission":"admitted","replication_addresses":["192.0.2.9"]}],"volumes"`, text(uid(node+3))), 1)
		}),
		"view that lives elsewhere": func(r *rig) { r.req.Views = append(r.req.Views, uid(view+1)) },
		"volume of another cluster": func(r *rig) { r.req.Form1.Predecessors[0].Volume = uid(0x03) },
		"form 2, unknown volume": func(r *rig) {
			r.req.Form1, r.req.Form2.FencePredecessors = codec.Form1Binding{}, make([]codec.PredecessorAuthority, 1)
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newRig(t)
			change(r)
			if got, err := r.source.Roles(t.Context(), r.target, r.req); !errors.Is(err, ErrInventory) || got != nil {
				t.Errorf("%v %v", got, err)
			}
		})
	}
}

// The files are root's: New reads them by the rules for a record of the store.
func TestTheFilesMustBeSafe(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	if err := os.Chmod(r.inventory, 0o666); err != nil { //nolint:gosec // the unsafe file
		t.Fatal(err)
	}
	if got, err := r.source.Roles(t.Context(), r.target, r.req); !errors.Is(err, filestore.ErrUnsafe) || got != nil {
		t.Errorf("writable by all: %v %v", got, err)
	}
	if _, err := New("collateral.json", r.cluster).Roles(t.Context(), r.target, r.req); !errors.Is(err, filestore.ErrUnsafe) {
		t.Errorf("relative path: %v", err)
	}
}

// host stops every VM at once and counts the stops.
type host struct{ stops int }

func (h *host) Stop(context.Context, fencebroker.Call) error { h.stops++; return nil }
func (h *host) Observe(_ context.Context, c fencebroker.Call) (fencebroker.Observation, error) {
	return fencebroker.Observation{Launch: c.Launch, Exited: true, NoDomain: true, NoReplacement: true, Continuous: true, HostBoot: uid(0x82), Stopped: c.Deadline}, nil
}
func (h *host) Authorize(context.Context, codec.Request) error { return nil }

type clock struct{}

func (clock) Now() time.Time                                   { return time.Unix(1_800_000_000, 0) }
func (clock) Sleep(ctx context.Context, _ time.Duration) error { return ctx.Err() }

// The real broker over this source: a plan that names everything passes, one that
// has forgotten any single role stops nothing.
func TestTheBrokerRefusesAPlanThatForgotARole(t *testing.T) {
	t.Parallel()
	for forgotten := -1; forgotten < len(want()); forgotten++ {
		r := newRig(t)
		planned := want()
		if forgotten >= 0 {
			planned = slices.Delete(planned, forgotten, forgotten+1)
		}
		store, h := fencebroker.NewMemStore(), &host{}
		if err := store.Put(fencebroker.AllowlistPath, r.allow); err != nil {
			t.Fatal(err)
		}
		b, err := fencebroker.New(fencebroker.Config{Profile: fencebroker.ProfileNative, Store: store, Executor: h, Collateral: r.source, Authorizer: h, Clock: clock{},
			Key: r.key, HostBoot: uid(0x82), Boot: uid(0x83), Plans: []fencebroker.Plan{{Run: uid(run), Recovery: uid(recovery), Form: codec.Form1, PlanSHA256: record.Hash{9},
				Targets: []fencebroker.PlanTarget{{VM: uid(vm), Collateral: planned}}}}})
		if err != nil {
			t.Fatal(err)
		}
		raw, err := codec.EncodeRequest(r.req)
		if err != nil {
			t.Fatal(err)
		}
		res, err := b.Submit(t.Context(), raw)
		if forgotten < 0 {
			if err != nil || res.Outcome != fencebroker.Completed || h.stops != 1 {
				t.Errorf("complete plan: %+v %v, %d stops", res, err, h.stops)
			}
		} else if !errors.Is(err, fencebroker.ErrCollateral) || h.stops != 0 {
			t.Errorf("without %v: %v, %d stops", want()[forgotten], err, h.stops)
		}
	}
}
