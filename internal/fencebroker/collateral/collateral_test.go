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
	allow              codec.Allowlist
	raw                []byte // of allow
	target             codec.EnrolledTarget
	req                codec.Request
	source             Source
}

func newRig(t *testing.T) *rig {
	t.Helper()
	dir := t.TempDir()
	r := &rig{t: t, inventory: filepath.Join(dir, "collateral.json"), cluster: filepath.Join(dir, "cluster.json"), key: ed25519.NewKeyFromSeed(make([]byte, 32))}
	r.target = enrolled(0)
	r.enrol(r.target)
	authority := func(epoch uint64) []record.Authority {
		return []record.Authority{{Volume: uid(volume1), Generation: uid(0x51), Configuration: uid(0x52), Epoch: epoch, Owner: uid(node), Partner: uid(node + 1),
			Members: []record.UUID{uid(node), uid(node + 1), uid(node + 2)}, CoordinatorTerm: 7, OwnerIncarnation: uid(incarnation), PartnerIncarnation: uid(incarnation + 1)}}
	}
	r.req = codec.Request{Form: codec.Form1, Run: uid(run), PolicySHA256: codec.PolicyDigest(), AllowlistSHA256: sha256.Sum256(r.raw), Recovery: uid(recovery),
		Target:             codec.Target{VM: uid(vm), Launch: codec.NodeLaunch{Node: uid(node), Incarnation: uid(incarnation), Launch: uid(launch)}},
		Form1:              codec.Form1Binding{PlanSHA256: record.Hash{9}, Predecessors: authority(4), Successors: authority(5)},
		ServingGenerations: []record.UUID{uid(0x73)}, Views: []record.UUID{uid(view)}, Nonce: record.Hash{8},
		Authorization: record.Artifact{Kind: 6, ID: uid(0x77), Length: 1, SHA256: record.Hash{1}}}
	r.put(r.cluster, clusterFile())
	r.put(r.inventory, r.document())
	r.source = NewForTest(r.inventory, r.cluster, filestore.ReadFileUnprivileged) // the directories above a test's are not root's
	return r
}

// enrolled is guest hfs-test<n>.
func enrolled(n byte) codec.EnrolledTarget {
	return codec.EnrolledTarget{Name: fmt.Sprintf("hfs-test%d", n), VM: uid(vm + n), Node: uid(node + n), Cluster: uid(clusterID), ConfigPath: "/c", ConfigSHA256: record.Hash{1}, Datasets: []uint64{1 + uint64(n)}, Disks: []record.Hash{{2, n}}}
}

// enrol makes the allowlist of these guests, and the request one under it.
func (r *rig) enrol(targets ...codec.EnrolledTarget) {
	r.t.Helper()
	r.allow = codec.Allowlist{HostKeySHA256: record.Hash{3}, Datastore: codec.Datastore, Root: codec.DatastoreRoot,
		AttestationKey: [32]byte(r.key.Public().(ed25519.PublicKey)), Targets: targets}
	var err error
	if r.raw, err = codec.EncodeAllowlist(r.allow); err != nil {
		r.t.Fatal(err)
	}
	r.req.AllowlistSHA256 = sha256.Sum256(r.raw)
}

// look asks the source for the target of the request.
func (r *rig) look() (fencebroker.Found, error) {
	r.t.Helper()
	return r.source.Roles(r.t.Context(), r.allow, r.target, r.req)
}

func (r *rig) put(name, body string) {
	r.t.Helper()
	if err := os.WriteFile(name, []byte(body), 0o600); err != nil {
		r.t.Fatal(err)
	}
}

// document is the inventory as it is written by hand, of hfs-test0 alone.
func (r *rig) document() string { return r.documentOf(entry(0)) }

func (r *rig) documentOf(guests ...string) string {
	allow := sha256.Sum256(r.raw)
	return fmt.Sprintf(`{"schema":"homelabfs.fence-collateral/2","run":%q,"allowlist_sha256":%q,"stated_by":"tester","guests":[%s]}`,
		text(uid(run)), hex.EncodeToString(allow[:]), strings.Join(guests, ","))
}

// entry is guest hfs-test<n>, with an identity of its own in each place.
func entry(n byte) string {
	c := digest([]byte(clusterFile()))
	return fmt.Sprintf(`{"name":"hfs-test%d","node":%q,"incarnation":%q,"launch":%q,"cluster_sha256":%q,"loaded_cluster_sha256":%q,"own_volumes":[],"all_origin_volumes":[],"etcd_members":[%q],"mounts":[%q],"workloads":[%q],"complete":true}`,
		n, text(uid(node+n)), text(uid(incarnation+n)), text(uid(launch+n)), c, c, text(uid(etcd+n)), text(uid(view+n)), text(uid(work+n)))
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
	got, err := r.look()
	if err != nil || !slices.Equal(got.Roles, want()) {
		t.Errorf("%v %v", got, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if got, err := r.source.Roles(ctx, r.allow, r.target, r.req); err == nil || got.Roles != nil {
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
			r.put(r.inventory, strings.ReplaceAll(r.document(), digest([]byte(clusterFile())), digest([]byte(c))))
		}
	}
	here := digest([]byte(clusterFile()))
	q := func(b byte) string { return `"` + text(uid(b)) + `"` }
	for name, change := range map[string]func(*rig){
		"no inventory":                 func(r *rig) { r.source.inventory += ".not" },
		"no cluster file":              func(r *rig) { r.source.clusterFile += ".not" },
		"empty":                        func(r *rig) { r.put(r.inventory, "") },
		"oversized":                    func(r *rig) { r.put(r.inventory, r.document()+strings.Repeat(" ", maxInventory)) },
		"trailing":                     func(r *rig) { r.put(r.inventory, r.document()+"{}") },
		"other schema":                 edit("collateral/2", "collateral/1"),
		"other run":                    edit(q(run), q(run+1)),
		"other allowlist":              func(r *rig) { r.req.AllowlistSHA256[0]++ },
		"other node":                   edit(`"node":`+q(node), `"node":`+q(node+1)),
		"other incarnation":            edit(q(incarnation), q(incarnation+1)),
		"other launch":                 edit(q(launch), q(launch+1)),
		"request of a new boot":        func(r *rig) { r.req.Target.Launch.Incarnation = uid(incarnation + 1) },
		"request of another VM":        func(r *rig) { r.req.Target.VM = uid(vm + 1) },
		"enrolled as another node":     func(r *rig) { r.target.Node = uid(node + 1) },
		"other guest":                  edit(`"hfs-test0"`, `"hfs-test1"`),
		"no guest":                     edit(entry(0), ""),
		"file changed after the start": edit(`"cluster_sha256":"`+here, `"cluster_sha256":"`+strings.Repeat("0", 64)),
		"loaded another file":          edit(`"loaded_cluster_sha256":"`+here, `"loaded_cluster_sha256":"`+strings.Repeat("0", 64)),
		"loaded file not said":         edit(`"loaded_cluster_sha256":"`+here+`",`, ""),
		"own volumes not said":         edit(`"own_volumes":[],`, ""),
		"all-origin volumes not said":  edit(`"all_origin_volumes":[],`, ""),
		"all-origin without identity":  edit(`"all_origin_volumes":[]`, `"all_origin_volumes":["x"]`),
		"all-origin volume twice": func(r *rig) {
			edit(`"all_origin_volumes":[]`, `"all_origin_volumes":[`+q(0x03)+`,`+q(0x03)+`]`)(r)
			r.req.Form1.Predecessors[0].Volume = uid(0x03)
		},
		"own and all-origin": func(r *rig) {
			edit(`"own_volumes":[],"all_origin_volumes":[]`, `"own_volumes":[`+q(0x03)+`],"all_origin_volumes":[`+q(0x03)+`]`)(r)
			r.req.Form1.Predecessors[0].Volume = uid(0x03)
		},
		"another all-origin volume": func(r *rig) {
			edit(`"all_origin_volumes":[]`, `"all_origin_volumes":[`+q(0x04)+`]`)(r)
			r.req.Form1.Predecessors[0].Volume = uid(0x03)
		},
		"form 2, another all-origin volume": func(r *rig) {
			edit(`"all_origin_volumes":[]`, `"all_origin_volumes":[`+q(0x04)+`]`)(r)
			r.req.Form1, r.req.Form2.FencePredecessors = codec.Form1Binding{}, []codec.PredecessorAuthority{{Volume: uid(0x03)}}
		},
		"own volume without identity": edit(`"own_volumes":[]`, `"own_volumes":["x"]`),
		"nobody stands for it":        edit(`"tester"`, `""`),
		"no person":                   edit(`"tester"`, `"the lab"`),
		"person too long":             edit(`"tester"`, `"`+strings.Repeat("a", 33)+`"`),
		"person not said":             edit(`"stated_by":"tester",`, ""),
		"takeover of an own volume": func(r *rig) {
			edit(`"own_volumes":[]`, `"own_volumes":[`+q(0x03)+`]`)(r)
			r.req.Form1.Predecessors[0].Volume = uid(0x03)
		},
		"own volume of the cluster file twice": edit(`"own_volumes":[]`, `"own_volumes":[`+q(volume1)+`,`+q(volume1)+`]`),
		"mount in capitals":                    edit(q(view), strings.ToUpper(q(0xab))),
		"guest twice":                          edit(entry(0), entry(0)+","+entry(0)),
		"not complete":                         edit("true", "false"),
		"complete as text":                     edit("true", `"true"`),
		"complete not said":                    edit(`,"complete":true`, ""),
		"mounts not said":                      edit(`"mounts":[`+q(view)+`],`, ""),
		"mounts null":                          edit(`"mounts":[`+q(view)+`]`, `"mounts":null`),
		"second mounts":                        edit(`"mounts":`, `"Mounts":[],"mounts":`),
		"unknown field":                        edit(`"complete"`, `"note":"x","complete"`),
		"mount twice":                          edit(q(view), q(view)+","+q(view)),
		"zero member":                          edit(q(etcd), q(0)),
		"etcd's own spelling":                  edit(q(etcd), `"8e9e05c52164694d"`),
		"another cluster file":                 func(r *rig) { r.put(r.cluster, clusterFile()+"\n") },
		"damaged cluster file":                 recluster(func(s string) string { return s[1:] }),
		"another cluster":                      recluster(func(s string) string { return strings.Replace(s, text(uid(clusterID)), text(uid(clusterID+1)), 1) }),
		"no volumes":                           recluster(func(s string) string { s, _, _ = strings.Cut(s, `"volumes":[`); return s + `"volumes":[]}` }),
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
			if got, err := r.look(); !errors.Is(err, ErrInventory) || got.Roles != nil || got.Evidence != "" {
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
	if got, err := r.look(); !errors.Is(err, filestore.ErrUnsafe) || got.Roles != nil || got.Evidence != "" {
		t.Errorf("writable by all: %v %v", got, err)
	}
	if _, err := New("collateral.json", r.cluster).Roles(t.Context(), r.allow, r.target, r.req); !errors.Is(err, filestore.ErrUnsafe) {
		t.Errorf("relative path: %v", err)
	}
}

// host stops every VM at once and counts the stops.
type host struct{ stops int }

func (h *host) Stop(context.Context, fencebroker.Call) error { h.stops++; return nil }
func (h *host) Observe(_ context.Context, c fencebroker.Call) (fencebroker.Observation, error) {
	return fencebroker.Observation{Launch: c.Launch, Exited: true, NoDomain: true, NoReplacement: true, Continuous: true, HostBoot: uid(0x82), Stopped: c.Deadline}, nil
}
func (h *host) Authorize(context.Context, codec.Request) (string, error) {
	return "authorization=" + strings.Repeat("0", 64), nil
}

type clock struct{}

func (clock) Now() time.Time                                   { return time.Unix(1_800_000_000, 0) }
func (clock) Sleep(ctx context.Context, _ time.Duration) error { return ctx.Err() }

// later is a clock that a test moves.
type later struct {
	clock
	by time.Duration
}

func (l *later) Now() time.Time { return l.clock.Now().Add(l.by) }

// submitTwice expects a refusal that leaves the operation open, and submits it again when
// its 120 s are over.
func submitTwice(t *testing.T, b *fencebroker.Broker, c *later, raw []byte) (fencebroker.Result, error) {
	t.Helper()
	if res, err := b.Submit(t.Context(), raw); !errors.Is(err, fencebroker.ErrCollateral) || res.Outcome != 0 {
		t.Errorf("an early refusal: %v %v", res.Outcome, err)
	}
	c.by += fencebroker.TotalBudget
	return b.Submit(t.Context(), raw)
}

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
		if err := store.Put(fencebroker.AllowlistPath, r.raw); err != nil {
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

// A volume that a daemon serves by its own configuration counts whole, once, also
// if the cluster file names it too.
func TestAnOwnVolumeIsReported(t *testing.T) {
	t.Parallel()
	for id, more := range map[byte]int{0x03: 3, volume1: 0} {
		r := newRig(t)
		r.put(r.inventory, strings.Replace(r.document(), `"own_volumes":[]`, `"own_volumes":["`+text(uid(id))+`"]`, 1))
		got, err := r.look()
		if err != nil || len(got.Roles) != len(want())+more {
			t.Fatalf("%x: %v %v", id, got, err)
		}
		for _, kind := range []fencebroker.RoleKind{fencebroker.RoleSequencer, fencebroker.RolePartner, fencebroker.RoleReplica} {
			if !slices.Contains(got.Roles, fencebroker.Role{Kind: kind, Subject: uid(id)}) {
				t.Errorf("%x: role %d is missing", id, kind)
			}
		}
	}
}

// An all-origin volume is in no cluster file. Every node of it has it, it can have a takeover, and the plan has to name it
// whole. That a member has not got it is a contradiction, which names the guest.
func TestAnAllOriginVolumeCanHaveATakeover(t *testing.T) {
	t.Parallel()
	has := func(g string) string {
		return strings.Replace(g, `"all_origin_volumes":[]`, `"all_origin_volumes":["`+text(uid(0x03))+`"]`, 1)
	}
	for name, c := range map[string]struct {
		second string
		form   uint8
		says   string
	}{
		"both have it":                 {has(entry(1)), codec.Form1, ""},
		"form 2":                       {has(entry(1)), codec.Form2, ""},
		"the other member has not":     {entry(1), codec.Form1, "hfs-test1 should have all-origin volume"},
		"it is the other member's own": {strings.Replace(has(entry(1)), `"own_volumes":[],"all_origin_volumes"`, `"all_origin_volumes":[],"own_volumes"`, 1), codec.Form1, "and hfs-test0 has it as all-origin volume"},
	} {
		r := newRig(t)
		r.enrol(r.target, enrolled(1))
		r.put(r.inventory, r.documentOf(has(entry(0)), c.second))
		if r.req.Form1.Predecessors[0].Volume = uid(0x03); c.form == codec.Form2 {
			r.req.Form1, r.req.Form2.FencePredecessors = codec.Form1Binding{}, []codec.PredecessorAuthority{{Volume: uid(0x03)}}
		}
		got, err := r.look()
		if c.says != "" {
			if !errors.Is(err, ErrInventory) || !strings.Contains(err.Error(), c.says) || got.Roles != nil {
				t.Errorf("%s: %v %v", name, got, err)
			}
			continue
		}
		if err != nil || len(got.Roles) != len(want())+3 {
			t.Errorf("%s: %v %v", name, got, err)
		}
		for _, role := range wholeVolume(uid(0x03)) {
			if !slices.Contains(got.Roles, role) {
				t.Errorf("%s: role %v is missing", name, role)
			}
		}
	}
}
