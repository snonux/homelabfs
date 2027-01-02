//go:build linux

package daemoncli

// takeover-plan (T3 of task ad5) at three real daemons with a real etcd: each refusal that they can
// be brought to, by the command itself, and that a plan changes no file and no key.

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"go.etcd.io/etcd/client/pkg/v3/transport"
	clientv3 "go.etcd.io/etcd/client/v3"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/recovery/takeover"
)

type planLab struct {
	*catchUpCluster
	e    *etcdMembers
	kv   *clientv3.Client
	hash record.Hash
}

func newPlanLab(t *testing.T, set func(m int, c *Config)) *planLab {
	t.Helper()
	l := &planLab{e: startEtcdMembers(t, 1), catchUpCluster: newClientClusterOf(t, labNodes)}
	l.limit = livePatience
	for m := range l.configs {
		l.set(m, takeoverKeys(t, l.e.pki, l.e.endpoints...))
		if set != nil {
			l.set(m, func(c *Config) { set(m, c) })
		}
	}
	ca, cert, key := l.e.pki.client(t)
	secure, err := (transport.TLSInfo{TrustedCAFile: ca, CertFile: cert, KeyFile: key, MinVersion: tls.VersionTLS13}).ClientConfig()
	if err == nil {
		l.kv, err = clientv3.New(clientv3.Config{Endpoints: l.e.endpoints, TLS: secure, DialTimeout: 5 * time.Second})
	}
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.kv.Close() })
	return l
}

func planOptions() serveOptions {
	opts := retentionServeOptions
	opts.grants, opts.etcdTimeout = nil, 5*time.Second
	return opts
}

func (l *planLab) up(opts serveOptions) {
	l.t.Helper()
	l.runGated(opts)
	var err error
	if l.hash, err = record.NormalAuthorityHash(l.auth); err != nil {
		l.t.Fatal(err)
	}
}

func (l *planLab) writes(n int) {
	l.t.Helper()
	root := l.root(1)
	for i := range n {
		l.must(1+i%2, createCommand(root, "f"+itoa(i)))
	}
}

// put writes keys of the cluster in one transaction, as the raw store of another writer would.
// A nil value deletes.
func (l *planLab) put(values map[string]any) int64 {
	l.t.Helper()
	prefix := "/homelabfs/v1/clusters/" + uuidN(1).String() + "/"
	var ops []clientv3.Op
	for key, v := range values {
		if v == nil {
			ops = append(ops, clientv3.OpDelete(prefix+key))
			continue
		}
		raw, err := json.Marshal(v)
		if err != nil {
			l.t.Fatal(err)
		}
		ops = append(ops, clientv3.OpPut(prefix+key, string(raw)))
	}
	r, err := l.kv.Txn(l.t.Context()).Then(ops...).Commit()
	if err != nil {
		l.t.Fatal(err)
	}
	return r.Header.Revision
}

func (l *planLab) revision() int64 {
	l.t.Helper()
	r, err := l.kv.Get(l.t.Context(), "/", clientv3.WithPrefix(), clientv3.WithCountOnly())
	if err != nil {
		l.t.Fatal(err)
	}
	return r.Header.Revision
}

var grantKey, activationKey = "grants/" + uuidN(7).String(), "activations/" + uuidN(7).String()

// first is what the registration of the first authority writes.
func (l *planLab) first(policy int64) (coord.Grant, coord.Activation) {
	a := l.auth
	v := a.Volumes[0]
	return coord.Grant{Format: 1, Cluster: a.Cluster, Volume: v.Volume, Owner: a.Sequencer.Node, Incarnation: a.Sequencer.Incarnation, PolicyRevision: policy,
			History: cluster.History{Generation: a.RecoveryGeneration, Configuration: v.Configuration, Epoch: v.Epoch, CoordinatorTerm: 1}},
		coord.Activation{Format: 1, Cluster: a.Cluster, Volume: v.Volume, Attempt: uuidN(50), Authority: hexHash(l.hash), Manifest: strings.Repeat("c3", 32), Lineage: []string{strings.Repeat("a1", 32)},
			Sequencer: coord.Launch(a.Sequencer), Partner: coord.Launch(a.OwnerPartner)}
}

func (l *planLab) register(policy int64) {
	l.t.Helper()
	g, a := l.first(policy)
	l.put(map[string]any{grantKey: g, activationKey: a})
}

// named are the arguments that name the takeover rightly.
func (l *planLab) named() []string {
	return []string{"--volume", uuidN(7).String(), "--lost-node", l.auth.Sequencer.Node.String(), "--authority", hexHash(l.hash)}
}

// plan runs the command at daemon m.
func (l *planLab) plan(m int, args ...string) admin.TakeoverPlan {
	l.t.Helper()
	var (
		out bytes.Buffer
		err error
		p   admin.TakeoverPlan
	)
	for end := time.Now().Add(5 * time.Minute); ; time.Sleep(100 * time.Millisecond) {
		out, p = bytes.Buffer{}, admin.TakeoverPlan{}
		err = Run(l.t.Context(), append([]string{"takeover-plan", "--config", configName(l.configs[m])}, args...), &out, io.Discard)
		if e := json.Unmarshal(out.Bytes(), &p); e != nil {
			l.t.Fatalf("daemon %d: %v, %v: %s", m, err, e, out.String())
		}
		// With the race detector a loaded machine may not read all frames in the time of one look. The plan says so then, and goes on there.
		late := func(b admin.PlanLine) bool {
			return b.Name == takeover.BlockDiscovery && strings.HasPrefix(b.Needs, "make the plan again: it goes on")
		}
		if !proofRace || !slices.ContainsFunc(p.Blocks, late) || time.Now().After(end) {
			break
		}
	}
	if blocked := len(p.Blocks) > 0; blocked != errors.Is(err, errPlanBlocked) || blocked != (p.Verdict == admin.PlanBlocked) || (!blocked && err != nil) {
		l.t.Fatalf("daemon %d: %d blocks, %s, but %v", m, len(p.Blocks), p.Verdict, err)
	}
	least := 8
	if slices.ContainsFunc(p.NotKnown, func(u admin.PlanLine) bool {
		return u.Name == normalnode.UnknownLifeOfB || u.Name == normalnode.UnknownLifeOfC
	}) {
		least = 6 // A makes the plan about a lost B or C: nothing is unknown about the disk of A
		if l.configs[m].AllOriginTransactions {
			least = 5 // and there is no checkpoint of which it read the header only
		}
	}
	if len(p.NotKnown) < least || !strings.Contains(p.Note, "promises nothing") {
		l.t.Fatalf("daemon %d does not say what it cannot know: %s", m, out.String())
	}
	return p
}

func planNamesOf(lines []admin.PlanLine) (names []string) {
	for _, l := range lines {
		names = append(names, l.Name)
	}
	return names
}

// blocks says that the plan at daemon m has exactly want.
func (l *planLab) blocks(what string, m int, args []string, want ...string) admin.TakeoverPlan {
	l.t.Helper()
	p := l.plan(m, args...)
	if got := planNamesOf(p.Blocks); !slices.Equal(got, want) {
		l.t.Fatalf("%s, daemon %d: %+v\nwant %v\nslots %+v", what, m, p.Blocks, want, p.Found.Slots)
	}
	return p
}

// becomes waits for the blocks, which follow a daemon that came or went.
func (l *planLab) becomes(what string, m int, want ...string) {
	l.t.Helper()
	var got []string
	eventually(l.t, what, func() error {
		if got = planNamesOf(l.plan(m, l.named()...).Blocks); !slices.Equal(got, want) {
			return errors.New(strings.Join(got, ", "))
		}
		return nil
	})
}

// nameless is of every node without a checkpoint of A here: the authorities of these tests say nothing.
const nameless = normalnode.BlockNamelessEnd

func TestTakeoverPlanRefusals(t *testing.T) {
	l := newPlanLab(t, nil)
	l.up(planOptions())
	l.becomes("nothing in etcd, nothing written", 1, normalnode.BlockDiscovery, nameless, normalnode.BlockNoPolicy, normalnode.BlockNoGrant, normalnode.BlockNoActivation)
	for m := range l.configs {
		l.append(m, 1)
	}
	l.becomes("each node has a stream, but no slot", 1, normalnode.BlockNoSlot, nameless, normalnode.BlockNoPolicy, normalnode.BlockNoGrant, normalnode.BlockNoActivation)
	policy := livePolicy(t, l.e.client(coord.Operator), l.serveCluster)
	l.writes(6)
	l.blocks("a policy only", 1, l.named(), nameless, normalnode.BlockNoGrant, normalnode.BlockNoActivation)
	l.register(policy)
	for _, m := range []int{1, 2} {
		l.becomes("registered", m, nameless)                                            // no write needs the session between B and C, nor a copy of B's stream at C
		eventually(t, "the last certificate in the copy of A's journal", func() error { // it comes behind the last write
			if s := l.plan(m, l.named()...).Found.Slots; s.Selected < 6 {
				return fmt.Errorf("%+v", s)
			}
			return nil
		})
		p := l.blocks("registered", m, l.named(), nameless)
		if s := p.Found.Slots; s.AtLeast < 6 || s.Selected < 6 || !s.All || s.Checkpoint != 0 || s.After != s.AtLeast || p.Found.Etcd.NextEpoch != 2 || p.Found.Pair == nil || p.Found.Pair.A.Node != l.configs[1].NodeID {
			t.Fatalf("daemon %d found %+v", m, p.Found)
		}
	}
	l.refusedRequests()
	l.refusedByEtcd(policy)
	l.refusedByState()
}

func (l *planLab) refusedRequests() {
	l.t.Helper()
	with := func(i int, v string) []string { a := l.named(); a[i] = v; return a }
	l.blocks("nothing named", 1, nil, normalnode.BlockNotNamed, nameless)
	l.blocks("no volume named", 1, l.named()[2:], normalnode.BlockNotNamed, nameless)
	l.blocks("another volume", 1, with(1, uuidN(8).String()), normalnode.BlockVolume, nameless)
	l.blocks("another lost node", 1, with(3, l.configs[2].NodeID), normalnode.BlockLostNode, nameless)
	l.blocks("another authority", 1, with(5, strings.Repeat("0", 64)), normalnode.BlockAuthority, nameless)
	l.blocks("on A", 0, l.named(), normalnode.BlockOnA, nameless)
}

// The proof of "read only": the trees of all three nodes and the revision of etcd are the same before the
// first plan that these daemons ever make and after plans on each, blocked ones and others.
func TestTakeoverPlanWritesNothing(t *testing.T) {
	l := newPlanLab(t, nil)
	policy := livePolicy(t, l.e.client(coord.Operator), l.serveCluster)
	l.up(planOptions())
	l.writes(6)
	l.register(policy)
	trees := func() (out [3]map[string]string) {
		for m := range out {
			out[m] = l.controlFiles(m)
		}
		return out
	}
	differ := func(a, b [3]map[string]string) (names []string) {
		for m := range a {
			names = append(names, changed(a[m], b[m])...)
		}
		return names
	}
	before := trees()
	eventually(l.t, "daemons that write nothing any more", func() error {
		time.Sleep(700 * time.Millisecond)
		last := before
		before = trees()
		if names := differ(last, before); len(names) > 0 {
			return errors.New(strings.Join(names, " "))
		}
		return nil
	})
	revision := l.revision()
	for range 3 {
		for m := range l.configs {
			l.plan(m, l.named()...)
			l.plan(m)
			for to := range l.configs { // a question for the facts, to itself and to each other node, writes nothing either
				if _, err := l.facts(m, to); err != nil {
					l.t.Fatal(err)
				}
			}
		}
	}
	if names := differ(before, trees()); len(names) > 0 {
		l.t.Fatalf("a plan changed %v", names)
	}
	if now := l.revision(); now != revision {
		l.t.Fatalf("etcd is at revision %d, before the plans at %d", now, revision)
	}
}

// refusedByEtcd changes one record at a time, and puts it back.
func (l *planLab) refusedByEtcd(policy int64) {
	l.t.Helper()
	g, a := l.first(policy)
	snapshot, err := l.e.client(coord.Daemon).GetPolicy(l.t.Context())
	if err != nil {
		l.t.Fatal(err)
	}
	grant := func(set func(*coord.Grant)) coord.Grant { x := g; set(&x); return x }
	active := func(set func(*coord.Activation)) coord.Activation { x := a; set(&x); return x }
	l.put(map[string]any{grantKey: nil})
	l.blocks("no grant", 1, l.named(), nameless, normalnode.BlockNoGrant)
	l.put(map[string]any{grantKey: g, activationKey: nil})
	l.blocks("no activation", 1, l.named(), nameless, normalnode.BlockNoActivation)
	l.put(map[string]any{activationKey: a})
	l.blocks("two writes", 1, l.named(), nameless, normalnode.BlockTwoWrites)
	l.put(map[string]any{grantKey: grant(func(g *coord.Grant) { g.History.Epoch = 5 }), activationKey: a})
	if p := l.blocks("a later grant", 1, l.named(), nameless, normalnode.BlockGrant); p.Found.Etcd.NextEpoch != 6 {
		l.t.Fatalf("%+v", p.Found.Etcd)
	}
	l.put(map[string]any{grantKey: grant(func(g *coord.Grant) { g.Owner = l.auth.OwnerPartner.Node }), activationKey: a})
	l.blocks("the grant of B", 1, l.named(), nameless, normalnode.BlockGrant)
	l.put(map[string]any{grantKey: g, activationKey: active(func(a *coord.Activation) { a.Authority = strings.Repeat("0", 64) })})
	l.blocks("another authority is active", 1, l.named(), nameless, normalnode.BlockActivation)
	l.put(map[string]any{grantKey: "no grant", activationKey: a})
	l.blocks("a bad grant", 1, l.named(), nameless, normalnode.BlockEtcdRead)
	l.register(policy)

	set := func(change func(*coord.Policy)) {
		l.t.Helper()
		p := snapshot.Policy
		p.Registry.Nodes, p.Registry.Volumes = slices.Clone(p.Registry.Nodes), slices.Clone(p.Registry.Volumes)
		change(&p)
		l.put(map[string]any{"policy": p})
	}
	set(func(p *coord.Policy) { p.Registry.Volumes[0].History.Generation = uuidN(12) })
	l.blocks("another recovery generation", 1, l.named(), nameless, normalnode.BlockGeneration)
	set(func(p *coord.Policy) { p.Registry.Volumes[0].ID = uuidN(8) })
	l.blocks("another volume in the policy", 1, l.named(), nameless, normalnode.BlockPolicyVolume, normalnode.BlockEpoch)
	set(func(p *coord.Policy) {
		p.Registry.Nodes = append(p.Registry.Nodes, cluster.Node{ID: uuidN(99), Admission: cluster.Admitted, Addresses: []netip.Addr{netip.MustParseAddr("192.0.2.9")}})
	})
	l.blocks("a fourth node", 1, l.named(), nameless, normalnode.BlockSet)
	set(func(p *coord.Policy) {
		p.Mode, p.EmergencyGeneration, p.ServingNode = coord.Emergency, uuidN(70), l.auth.OwnerPartner.Node
	})
	l.blocks("an emergency", 1, l.named(), nameless, normalnode.BlockEmergency)
	set(func(p *coord.Policy) { p.Registry.Revision = 2 })
	l.blocks("another registry revision", 1, l.named(), nameless, normalnode.BlockRegistry)
}

// refusedByState is what daemons and controllers do. Each goes on from the one before.
func (l *planLab) refusedByState() {
	l.t.Helper()
	ctl := l.e.client(coord.Controller)
	now, err := ctl.GetPolicy(l.t.Context())
	if err != nil {
		l.t.Fatal(err)
	}
	o, err := ctl.Observe(l.t.Context(), uuidN(7))
	if err != nil {
		l.t.Fatal(err)
	}
	c := newController(l.t, l.serveCluster, 1)
	c.over(l.auth)
	r, err := ctl.Reserve(l.t.Context(), coord.ReserveRequest{Attempt: uuidN(60), Controller: coord.Launch(c.me), Trigger: coord.TriggerSequencer, PolicyRevision: now.Revision,
		Members: []coord.MemberRevision{{Volume: uuidN(7), Revision: o.Grant.Revision}}, Predecessors: []string{hexHash(l.hash)}})
	if err != nil {
		l.t.Fatal(err)
	}
	c.attempt = r.Attempt
	if p := l.blocks("an attempt", 1, l.named(), nameless, normalnode.BlockRegistry, normalnode.BlockAttempt); p.Found.Etcd.ReservedEpoch != 2 || p.Found.Etcd.NextEpoch != 3 {
		l.t.Fatalf("%+v", p.Found.Etcd)
	}
	session, launch := c.session(2)
	for _, step := range liveSteps {
		c.answered(session, c.request(step, launch))
	}
	l.blocks("after the steps", 2, l.named(), normalnode.BlockStopped, nameless, normalnode.BlockRegistry, normalnode.BlockAttempt)
	l.stopOne(2)
	l.becomes("C is gone", 1, normalnode.BlockPartner, nameless, normalnode.BlockRegistry, normalnode.BlockAttempt)
	l.e.stop(0)
	l.blocks("no etcd", 1, l.named(), normalnode.BlockPartner, nameless, normalnode.BlockEtcdAnswer)
}

// An epoch above 1 says that something came before. With etcd as new, or restored, its next epoch is not above.
func TestTakeoverPlanLaterAuthority(t *testing.T) {
	l := newPlanLab(t, nil)
	l.pairs = 6
	policy := livePolicy(t, l.e.client(coord.Operator), l.serveCluster)
	l.up(planOptions())
	l.writes(2)
	want := []string{normalnode.BlockNoBase, nameless, normalnode.BlockNotFirst, normalnode.BlockNoGrant, normalnode.BlockNoActivation, normalnode.BlockEpoch}
	// A write returns with its frame on two disks. That of C goes to A, and B gets its first copy of
	// that stream later: until then the plan of B rightly waits for the discovery.
	l.becomes("B has a copy of each stream", 1, want...)
	p := l.blocks("etcd knows no grant", 1, l.named(), want...)
	if p.Found.Volumes[0].Epoch != 7 || p.Found.Etcd.NextEpoch != 2 {
		t.Fatalf("%+v", p.Found)
	}
	l.register(policy)
	l.blocks("registered", 1, l.named(), normalnode.BlockNoBase, nameless)
}

// An authority that says the setting needs no checkpoint for it: B and C have a plan without a
// block before A made its first one, and a node with the other key refuses.
func TestTakeoverPlanWithTheSettingInTheAuthority(t *testing.T) {
	l := newPlanLab(t, func(m int, c *Config) { c.AllOriginNamelessEnd = m == 2 })
	l.settings = record.SettingsManifest(false)
	policy := livePolicy(t, l.e.client(coord.Operator), l.serveCluster)
	l.up(planOptions())
	l.writes(4)
	l.register(policy)
	l.becomes("the setting of A", 1)
	l.becomes("another setting", 2, nameless)
	if p := l.plan(2, l.named()...); p.Found.Slots.Checkpoint != 0 || !strings.Contains(p.Blocks[0].Reason, "ran with false, this node runs with true") {
		t.Fatalf("%+v", p)
	}
}

// With a checkpoint of A on its disk a node knows the setting of A and counts from there: then, and
// only then, a plan has no block. A node with another setting refuses.
func TestTakeoverPlanWithACheckpoint(t *testing.T) {
	t.Run("the same setting", func(t *testing.T) { planWithACheckpoint(t, false) })
	t.Run("another setting", func(t *testing.T) { planWithACheckpoint(t, true, nameless) })
}

func planWithACheckpoint(t *testing.T, atC bool, want ...string) {
	l := newPlanLab(t, func(m int, c *Config) { c.AllOriginNamelessEnd = m == 2 && atC })
	policy := livePolicy(t, l.e.client(coord.Operator), l.serveCluster)
	opts := everyFourSlots()
	opts.grants, opts.etcdTimeout = nil, 5*time.Second
	l.up(opts)
	l.writesUntil(1, 0)
	l.register(policy)
	l.becomes("A's checkpoint is not here", 2, nameless)
	l.copyCheckpoint(2)
	// It can cover a last PROGRESS, which its origin owes nobody until the next write.
	l.writes(2)
	l.becomes("with it, and with the last frames that it covers", 2, want...)
	p := l.plan(2, l.named()...)
	if s := p.Found.Slots; s.Checkpoint == 0 || s.AtLeast < s.Checkpoint || s.After != s.AtLeast-s.Checkpoint {
		t.Fatalf("%+v", p)
	}
	if len(want) > 0 && !strings.Contains(p.Blocks[0].Reason, "ran with false, this node runs with true") {
		t.Fatalf("%+v", p.Blocks)
	}
	if !slices.Contains(planNamesOf(p.NotKnown), normalnode.UnknownClaims) {
		t.Fatalf("%+v", p.NotKnown)
	}
}

// copyCheckpoint gives daemon m the checkpoints of A.
func (l *planLab) copyCheckpoint(m int) {
	l.t.Helper()
	tree := func(of int) string { return filepath.Join(l.configs[of].ControlDir, "normal-journal", "closure-v3") }
	if err := os.CopyFS(tree(m), os.DirFS(tree(0))); err != nil {
		l.t.Fatal(err)
	}
	err := filepath.WalkDir(tree(0), func(name string, d os.DirEntry, err error) error { // the copy has other modes
		if err != nil {
			return err
		}
		i, err := d.Info()
		return errors.Join(err, os.Chmod(tree(m)+strings.TrimPrefix(name, tree(0)), i.Mode().Perm()))
	})
	if err != nil {
		l.t.Fatal(err)
	}
}

// Frames at C, in its own journal and in a copy, of what the first version does not take over.
func TestTakeoverPlanFrames(t *testing.T) {
	l := newPlanLab(t, nil)
	policy := livePolicy(t, l.e.client(coord.Operator), l.serveCluster)
	l.up(planOptions())
	l.writes(2)
	l.register(policy)
	l.becomes("before", 2, nameless) // as in TestTakeoverPlanRefusals, the session and the copy can be late
	id := l.serves[2].node.Identity()
	self := record.Launch{Node: id.Node, Incarnation: id.Incarnation}
	slot := record.OrderedSlot{Authority: l.hash, Sequencer: l.auth.Sequencer, Serial: 4096}
	accept := func(serial uint64) record.MemoryAcceptance {
		s := slot
		s.Serial = serial
		grant := record.NormalRef{Stream: l.own(0), Sequence: 9, Creator: l.auth.Sequencer, Kind: record.NormalGrantKind, SHA256: record.Hash{1}}
		return record.MemoryAcceptance{Grant: grant, Slot: s, Origin: l.own(1), Recipient: self, Phase: 1, Target: grant, Dependencies: []record.NormalRef{grant}}
	}
	l.frame(2, accept(3584)) // the plan leaves 512 for what is written up to C1
	if p := l.blocks("3584 slots", 2, l.named(), nameless); p.Found.Slots.AtLeast != 3584 {
		t.Fatalf("%+v", p.Found.Slots)
	}
	l.frame(2, accept(3585))
	l.blocks("3585 slots", 2, l.named(), normalnode.BlockSlots, nameless)
	l.frame(0, planTransaction(l.auth, l.own(2), slot, self))
	l.becomes("a transaction in the copy of A's stream", 2, normalnode.BlockTransaction, normalnode.BlockSlots, nameless)
}

func planTransaction(a record.NormalAuthority, origin record.OriginStream, slot record.OrderedSlot, self record.Launch) record.TxnSession {
	slot.Serial = 1 // the only one without a predecessor
	return record.TxnSession{Header: record.TxnSlot{Authority: a, Slot: slot, Baseline: record.Hash{1}, Origin: origin, OriginLaunch: self, Recipient: a.Sequencer, NoEffectResult: record.GrantResult{Code: 1}},
		Principal: record.Principal{Realm: uuidN(80), Subject: "u"}, Anchor: origin.Volume, Nonce: uuidN(81), State: record.TxnSessionOpen}
}

// frame appends payload to daemon m's own stream.
func (l *planLab) frame(m int, payload any) {
	l.t.Helper()
	j, err := l.serves[m].roles.Journals.(*normalnode.SharedJournals).Journal(l.t.Context(), l.own(m))
	if err != nil {
		l.t.Fatal(err)
	}
	id := l.serves[m].node.Identity()
	err = j.Exclusive(l.t.Context(), func() error {
		raw, err := record.EncodeNormal(record.NormalRecord{Stream: j.Stream(), Sequence: j.Next(), Operation: uuidN(200), Creator: record.Launch{Node: id.Node, Incarnation: id.Incarnation}, Payload: payload})
		if err == nil {
			_, err = j.Append(l.t.Context(), raw)
		}
		return err
	})
	if err != nil {
		l.t.Fatal(err)
	}
}

// A node that was restarted: B lost its RAM, and C without its authority file knows nothing of the volume.
func TestTakeoverPlanAfterARestart(t *testing.T) {
	l := newPlanLab(t, nil)
	policy := livePolicy(t, l.e.client(coord.Operator), l.serveCluster)
	l.up(planOptions())
	l.writes(2)
	l.register(policy)
	l.stopOne(1)
	l.startOne(1, planOptions())
	var b admin.TakeoverPlan
	eventually(t, "B says that its launch is over", func() error {
		if b = l.plan(1, l.named()...); !slices.Contains(planNamesOf(b.Blocks), normalnode.BlockOwnLaunch) {
			return errors.New(strings.Join(planNamesOf(b.Blocks), ", "))
		}
		return nil
	})
	if b.Found.Pair != nil {
		t.Fatalf("%+v", b.Found.Pair)
	}
	if c := planNamesOf(l.plan(2, l.named()...).Blocks); !slices.Contains(c, normalnode.BlockOtherLaunch) && !slices.Contains(c, normalnode.BlockPartner) {
		t.Fatalf("C has %v", c)
	}
	l.stopOne(2)
	if err := os.Remove(l.configs[2].AllOriginAuthority); err != nil {
		t.Fatal(err)
	}
	l.startOne(2, planOptions())
	eventually(t, "C without an authority", func() error {
		p := l.plan(2, l.named()...)
		if !slices.Equal(planNamesOf(p.Blocks), []string{normalnode.BlockNotInstalled}) || !strings.Contains(p.Blocks[0].Reason, normalnode.HeldNoAuthority) {
			return errors.New(strings.Join(planNamesOf(p.Blocks), ", "))
		}
		return nil
	})
}

// The end of a daemon does not wait for a plan, and a node without the key makes none.
func TestTakeoverPlanCommand(t *testing.T) {
	ended, cancel := context.WithCancel(t.Context())
	cancel()
	asked := 0
	for _, runs := range []func() bool{nil, func() bool { asked++; return true }} { // each plan asks whether an attempt runs now
		hook := takeoverPlanHook(ended, Config{}, &normalnode.Node{}, runs)
		if _, err := hook(t.Context(), admin.TakeoverPlanRequest{}); !errors.Is(err, normalnode.ErrNoPlan) {
			t.Fatal(err)
		}
	}
	if (*takeoverControl)(nil).attemptRuns() || asked != 1 {
		t.Fatal(asked)
	}
	c, file := fixtureConfig(t)
	c.AllOrigin, c.AllOriginAuthority = true, filepath.Join(c.ControlDir, "authority")
	writeAllOrigin(t, file, c)
	for _, args := range [][]string{{}, {"--config", file, "more"}, {"--config", file}} {
		var out bytes.Buffer
		if err := Run(t.Context(), append([]string{"takeover-plan"}, args...), &out, io.Discard); err == nil || out.Len() != 0 {
			t.Fatalf("%v: %v %s", args, err, out.String())
		}
	}
	var help bytes.Buffer
	_ = Run(t.Context(), []string{"takeover-plan", "-h"}, io.Discard, &help)
	if !strings.Contains(help.String(), "promises nothing about a later moment") {
		t.Fatal(help.String())
	}
}

// With the keys of a whole takeover a plan at B and at C asks the other one what it has, for the room here. It is no block that nobody
// answers: the plan says that it does not know it.
func TestTakeoverPlanAsksTheOtherNodeForItsRoom(t *testing.T) {
	l := newWholeLab(t)
	asks := func(m int) string {
		for _, u := range l.plan(m, l.named()...).NotKnown {
			if u.Name == normalnode.UnknownSpace {
				return u.Reason
			}
		}
		return ""
	}
	for _, m := range []int{1, 2} {
		eventually(t, "a plan that knows what the other node has", func() error {
			if why := asks(m); why != "" { // a look there can be on its way
				return errors.New(why)
			}
			return nil
		})
	}
	l.stopOne(1)
	eventually(t, "a plan without the other node", func() error {
		if why := asks(2); !strings.Contains(why, "how much the other node has") {
			return fmt.Errorf("it says %q", why)
		}
		return nil
	})
}
