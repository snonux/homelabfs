//go:build linux

package daemoncli

// Three new daemons begin with the files of a snapshot set (task or3, R2): a real etcd, and the records that the machine of the rollback writes,
// made by the test. The commands that write them, and that shut the old directories, have their own tests.

import (
	"bytes"
	"crypto/tls"
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"go.etcd.io/etcd/client/pkg/v3/transport"
	clientv3 "go.etcd.io/etcd/client/v3"

	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/recovery"
	"git.buetow.org/homelabfs/internal/recovery/etcdgate"
	"git.buetow.org/homelabfs/internal/recovery/nextview"
	"git.buetow.org/homelabfs/internal/recovery/rollback"
	"git.buetow.org/homelabfs/internal/snapshot/restore"
	"git.buetow.org/homelabfs/internal/testport"
)

// rolling is a volume that is rolled back.
type rolling struct {
	*snapshotLab
	view     *nextview.View
	terms    rollback.Terms
	next     record.NormalAuthority
	before   record.NormalAuthority
	frames   rollback.Start
	received restore.Input // the received set, whose components are in target
	target   string
	ordered  bool // the daemons form by the records of an operator, as in a real first start
}

// newRolling is a volume with a captured set, files that the set does not have, and all daemons down.
func newRolling(t *testing.T) *rolling {
	t.Helper()
	return newRollingBehind(t, func(*snapshotLab) {})
}

// newRollingBehind does more with the volume before all daemons go down.
func newRollingBehind(t *testing.T, more func(l *snapshotLab)) *rolling {
	t.Helper()
	return rollingOf(newSnapshotLab(t), more)
}

// rollingOf is newRollingBehind for the volume of l.
func rollingOf(l *snapshotLab, more func(l *snapshotLab)) *rolling {
	l.t.Helper()
	l.makes(7, 1, 2)
	kept := maps.Clone(l.want)
	set := l.s.set(0xc1)
	set.captured()
	target, in := set.toCheck()
	l.makes(5, 1, 2)
	more(l)
	l.stop()
	l.limit = max(l.limit, 30*time.Second)
	x := &rolling{snapshotLab: l, view: set.view(in), before: l.auth, received: in, target: target}
	x.want = kept
	return x
}

// fresh starts three daemons on empty directories of the same nodes.
func (x *rolling) fresh(generation byte, set func(m int, c *Config)) {
	x.t.Helper()
	for m := range x.configs {
		dir := filepath.Join(shortBase(x.t), "control")
		x.says("node-init", "--control", dir, "--node-id", x.configs[m].NodeID)
		x.set(m, func(c *Config) {
			c.ControlDir, c.VolumeDir, c.AllOriginAuthority = dir, filepath.Join(filepath.Dir(dir), "volume"), filepath.Join(dir, "authority")
			c.AllOriginPromiseGeneration, c.AllOriginRestored = uuidN(generation).String(), true
			if set != nil {
				set(m, c)
			}
		})
	}
	x.t.Cleanup(x.stop)
	for m := range x.configs {
		opts := x.opts()
		if x.ordered {
			opts.formationDir = freshFormationDir(x.t)
		}
		x.startOne(m, opts)
	}
	for m, s := range x.serves {
		id := s.node.Identity()
		x.terms.Launches[m] = record.Launch{Node: id.Node, Incarnation: id.Incarnation}
		x.p.lives[m] = []record.Launch{launchOf(s)}
	}
	x.terms.Transition, x.terms.Generation, x.terms.RegistryRevision = uuidN(generation+1), uuidN(generation), 1
	x.terms.Epoch, x.terms.View = x.view.Old().Volumes[0].Epoch+1, x.view.Digest()
}

// made makes the authority and the first two frames of A.
func (x *rolling) made() {
	t := x.t
	t.Helper()
	plan := record.Hash{0x50, byte(x.terms.Epoch)}
	a, err := x.terms.Authority(x.view, []record.NormalAuthority{x.before}, plan)
	if err != nil {
		t.Fatal(err)
	}
	old, err := record.NormalAuthorityHash(x.before)
	if err != nil {
		t.Fatal(err)
	}
	v, sequencer := a.Volumes[0], a.Sequencer
	stream := record.OriginStream{Cluster: a.Cluster, Volume: v.Volume, Generation: v.Generation, Configuration: v.Configuration, Epoch: v.Epoch, Origin: sequencer.Node, Journal: rollback.JournalOf(sequencer)}
	was := stream
	was.Generation, was.Configuration, was.Epoch, was.Journal = x.before.Volumes[0].Generation, x.before.Volumes[0].Configuration, x.before.Volumes[0].Epoch, uuidN(0x31)
	_, cut := x.view.Through()
	open, errOpen := record.EncodeNormal(record.NormalRecord{Stream: stream, Sequence: 1, Operation: uuidN(0x32), Creator: sequencer, Payload: record.OriginOpen{Segment: uuidN(0x33), MaximumBytes: 64 << 20}})
	loss, errLoss := record.EncodeNormal(record.NormalRecord{Stream: stream, Sequence: 2, Operation: uuidN(0x34), Creator: sequencer, Payload: record.NormalLossRecovery{
		Transition: x.terms.Transition, Closure: a.Closure, NewGeneration: a.RecoveryGeneration, Predecessors: []record.Hash{old}, Cuts: []record.NormalCut{{Volume: v.Volume, Selected: *cut}},
		Excluded: []record.LossSuffix{{Stream: was, After: 9}}, UnknownOutcomes: 1, Namespace: record.NormalNamespace{Registry: a.Registry, Generation: a.RecoveryGeneration, Serial: 1},
		Preserved: []record.PreservedCopy{{Holder: x.before.Sequencer, Stream: was, Manifest: record.Hash{1}}}, Exclusions: []record.Hash{{2}},
		Evidence: record.Hash{3}, Plan: plan, Approval: record.Hash{4}, Reservation: record.Hash{5}}})
	raw, errOld := record.EncodeNormalAuthority(x.before)
	if err := errors.Join(errOpen, errLoss, errOld); err != nil {
		t.Fatal(err)
	}
	x.next, x.frames = a, rollback.Start{Open: open, Loss: loss, Predecessors: [][]byte{raw}}
	x.auth = a
	if x.hash, err = record.NormalAuthorityHash(a); err != nil {
		t.Fatal(err)
	}
	x.p.hash = x.hash
}

// installs writes the three files of the new authority at daemon m; change may damage them.
func (x *rolling) installs(m int, change func(files map[string][]byte)) {
	x.t.Helper()
	var base bytes.Buffer
	start, err := x.frames.Encode()
	if err = errors.Join(err, x.view.WriteBase(&base, x.hash)); err != nil {
		x.t.Fatal(err)
	}
	name := x.configs[m].AllOriginAuthority
	files := map[string][]byte{name + ".base-" + hexHash(x.hash): base.Bytes(), name + ".rollback-" + hexHash(x.hash): start}
	if change != nil {
		change(files)
	}
	for _, name := range slices.Sorted(maps.Keys(files)) {
		if err := os.WriteFile(name, files[name], 0o600); err != nil {
			x.t.Fatal(err)
		}
	}
	if present(name) {
		return
	}
	if err := normalnode.InstallAuthorityFile(name, x.next); err != nil {
		x.t.Fatal(err)
	}
}

// commits is the transaction of L7.
func (x *rolling) commits() {
	t := x.t
	t.Helper()
	cert, key := x.e.pki.identity(t, "root", false)
	secure, err := (transport.TLSInfo{TrustedCAFile: x.e.pki.ca, CertFile: cert, KeyFile: key, MinVersion: tls.VersionTLS13}).ClientConfig()
	if err != nil {
		t.Fatal(err)
	}
	kv, err := clientv3.New(clientv3.Config{Endpoints: x.e.endpoints, TLS: secure, DialTimeout: 5 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = kv.Close() }()
	x.kv = kv
	policy, err := x.p.ctl.GetPolicy(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	v := x.next.Volumes[0]
	policy.Policy.Registry.Volumes[0].History = cluster.History{Generation: x.next.RecoveryGeneration, Configuration: v.Configuration, Epoch: v.Epoch, CoordinatorTerm: 1}
	revision := x.put(map[string]any{"policy": policy.Policy})
	g, a := x.first(revision)
	a.Lineage = nil
	for _, h := range x.next.FenceLineage {
		a.Lineage = append(a.Lineage, hexHash(h))
	}
	x.p.revision = revision
	x.p.granted = x.put(map[string]any{grantKey: g, activationKey: a})
}

// waits: no daemon has a right, and each says why.
func (x *rolling) waits(why error, nodes ...int) {
	x.t.Helper()
	for _, m := range nodes {
		x.p.await("daemon "+itoa(m)+" to say: "+why.Error(), func() bool {
			held, ok := x.serves[m].node.Held()
			return ok && errors.Is(held.Err, why)
		})
		if x.serves[m].node.Replication().Installed() {
			x.t.Fatalf("daemon %d installed it", m)
		}
	}
}

// ready is a volume that was rolled back and that nobody has written since.
func (x *rolling) ready(generation byte) {
	x.t.Helper()
	x.fresh(generation, nil)
	x.made()
	for m := range x.configs {
		x.installs(m, nil)
	}
	x.commits()
	x.forms()
	x.floors()
}

// forms: all three serve what they began with.
func (x *rolling) forms() {
	x.t.Helper()
	for m := range x.configs {
		said := ""
		x.p.await("daemon "+itoa(m)+" to install", func() bool {
			if held, ok := x.serves[m].node.Held(); ok && held.Err != nil && held.Err.Error() != said {
				said = held.Err.Error()
				x.t.Logf("daemon %d: %s", m, said)
			}
			return x.serves[m].node.Replication().Installed()
		})
		if x.ordered {
			continue
		}
		if err := x.serves[m].node.Readiness().Report(x.hash, recovery.Status{Closure: x.next.Closure, Phase: recovery.Serving}); err != nil {
			x.t.Fatal(err)
		}
	}
	if x.ordered {
		carryOrderedRecords(x.t, x.serveCluster, "attestation")
		carryOrderedRecords(x.t, x.serveCluster, "receipt")
	}
	x.p.await("three daemons READY", x.allReady)
	x.p.await("the first write", func() bool { return x.serves[0].node.Replication().FirstWriteWait() == nil })
	for m := range x.configs {
		x.p.await("the gate of daemon "+itoa(m), func() bool { return x.serves[m].etcdGate.keeper.Status().State == etcdgate.Open })
	}
	want := x.want
	x.snapshotLab = x.sets()
	x.want = want
}

// has: the clients of daemon m see these files and none that the rollback left out.
func (x *rolling) has(nodes ...int) {
	x.t.Helper()
	for _, m := range nodes {
		root := x.s.c.root(m)
		for i := range len(x.want) + 6 {
			name := "file " + itoa(i)
			look := func() error {
				_, err := x.s.c.call(m, clientRoot, fsapi.Command{Operation: fsapi.Lookup, Parent: root, Name: name, Unreferenced: true})
				return err
			}
			err := look()
			for end := time.Now().Add(30 * time.Second); errors.Is(err, fsapi.Unavailable) && time.Now().Before(end); err = look() { // a client asks again
				time.Sleep(20 * time.Millisecond)
			}
			if x.want[name] && err != nil || !x.want[name] && !errors.Is(err, fsapi.NotFound) {
				x.t.Fatalf("daemon %d, %q (in the set or made since: %t): %v", m, name, x.want[name], err)
			}
		}
	}
}

// The whole of R2: nothing before etcd names the authority, then the files of the set and nothing of after it, new names in the place of those left
// out, a set of its own, and a takeover.
func TestAVolumeBeginsWithASnapshotSet(t *testing.T) {
	x := newRolling(t)
	x.fresh(0x61, nil)
	x.made()
	for m := range x.configs {
		x.installs(m, nil)
	}
	x.waits(normalnode.ErrRestoredWaits, 0, 1, 2)
	x.commits()
	x.forms()
	x.makes(1, 2) // before a change nobody has a cut to read at
	x.has(1, 2)
	for m := range x.configs {
		if got, err := os.ReadFile(x.configs[m].AllOriginAuthority); err != nil || len(got) == 0 {
			t.Fatal(err)
		}
	}
	x.makes(5, 1, 2)
	x.has(1, 2)
	x.takes(0xc2)
	x.floors()
	x.takenOver()
	x.has(2)
	x.makes(4, 2)
	x.has(2)
	x.takes(0xc3)
}

// A client that never unmounted has handles of before the rollback. The volume and the file live on under the same IDs, and still each of its calls is
// stale, also behind the next takeover. A new mount sees the file as the set has it.
func TestAHandleOfBeforeARollbackIsStale(t *testing.T) {
	x := newRolling(t)
	testNFSLoopback, testNFSUnreservedPorts = true, true // reserved ports need root
	t.Cleanup(func() { testNFSLoopback, testNFSUnreservedPorts = false, false })
	x.fresh(0xa1, func(_ int, c *Config) {
		withLabMount(c, "127.0.0.1:"+itoa(testport.Reserve(t)))
		c.AllOriginNFSLabTakeover, c.AllOriginPromiseGeneration = true, uuidN(0xa1).String() // withLabMount has that of before
	})
	x.made()
	for m := range x.configs {
		x.installs(m, nil)
	}
	x.commits()
	x.forms()
	x.floors()
	generation := x.before.RecoveryGeneration
	old := func(c *mountClient, fh []byte) {
		t.Helper()
		c.isStale("before the rollback", inGeneration(fh, generation[:]))
		c.isStale("a build without generations", inGeneration(fh, nil))
		if got := c.rpc.read(t, c.rpc.lookup(t, c.root, "file 0"), 0, 4096); len(got) != 0 {
			t.Errorf("an old handle wrote %q", got)
		}
	}
	atA, atC := x.mountAt(0, "a"), x.mountAt(2, "c")
	file := atC.rpc.lookup(t, atC.root, "file 0")
	if volume := x.before.Volumes[0].Volume; !bytes.Equal(file[4:20], volume[:]) {
		t.Fatalf("the volume has another ID: %x", file)
	}
	old(atA, file)
	old(atC, file)
	x.takenOver()
	old(atC, file)
	if body := atC.ask("GETATTR", 1, opaque(nil, file)); body == nil {
		t.Error("a handle of behind the rollback ended with the takeover")
	}
}

// Each thing that is wrong beside the authority file, or on the disk, holds that node alone, and it writes nothing into its journals. Once it is
// right the same daemons form.
func TestNoVolumeBeginsWithoutItsFiles(t *testing.T) {
	x := newRolling(t)
	old := filepath.Join(x.configs[2].ControlDir, "normal-journal", "replica-v3")
	x.ordered = true
	x.fresh(0x71, nil)
	x.made()
	x.commits()
	name := func(m int, kind string) string { return x.configs[m].AllOriginAuthority + kind + hexHash(x.hash) }
	flip := func(raw []byte) []byte {
		raw = bytes.Clone(raw)
		raw[len(raw)/2] ^= 1
		return raw
	}
	journals := func(m int) string { return filepath.Join(x.configs[m].ControlDir, "normal-journal") }
	holds := func(why [3]error, damage [3]func(files map[string][]byte)) {
		t.Helper()
		for m := range x.configs {
			for _, kind := range []string{".base-", ".rollback-"} {
				if err := os.Remove(name(m, kind)); err != nil && !errors.Is(err, fs.ErrNotExist) {
					t.Fatal(err)
				}
			}
			x.installs(m, damage[m])
		}
		for m, err := range why {
			x.waits(err, m)
			if present(filepath.Join(journals(m), "origin-v3")) {
				t.Fatalf("daemon %d wrote to its journal", m)
			}
		}
	}
	holds([3]error{normalnode.ErrNoBase, fs.ErrNotExist, nextview.ErrBase}, [3]func(map[string][]byte){
		func(files map[string][]byte) { delete(files, name(0, ".base-")) },
		func(files map[string][]byte) { delete(files, name(1, ".rollback-")) },
		func(files map[string][]byte) { files[name(2, ".base-")] = flip(files[name(2, ".base-")]) },
	})
	other := x.frames
	other.Predecessors = nil
	empty, err := other.Encode()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.CopyFS(filepath.Join(journals(2), "replica-v3"), os.DirFS(old)); err != nil {
		t.Fatal(err)
	}
	holds([3]error{rollback.ErrStart, rollback.ErrStart, normalnode.ErrEarlierData}, [3]func(map[string][]byte){
		func(files map[string][]byte) { files[name(0, ".rollback-")] = flip(files[name(0, ".rollback-")]) },
		func(files map[string][]byte) { files[name(1, ".rollback-")] = empty },
		nil,
	})
	if err := os.RemoveAll(filepath.Join(journals(2), "replica-v3")); err != nil {
		t.Fatal(err)
	}
	for m := range x.configs {
		x.installs(m, nil)
	}
	x.forms()
	x.makes(1, 2)
	x.has(1, 2)
	for m := range x.configs {
		found := false
		for name := range readTree(t, x.configs[m].ControlDir) {
			found = found || filepath.Base(name) == "committed.json"
		}
		if !found {
			t.Fatalf("daemon %d has no committed.json", m)
		}
	}
}

// Without the key no daemon takes an authority that begins with files.
func TestARollbackNeedsTheKey(t *testing.T) {
	x := newRolling(t)
	x.fresh(0x75, func(_ int, c *Config) { c.AllOriginRestored = false })
	x.made()
	x.commits()
	for m := range x.configs {
		x.installs(m, nil)
	}
	x.waits(normalnode.ErrRestoredOff, 0, 1, 2)
}

// A is lost before anybody wrote after the rollback.
func TestATakeoverRightBehindARollback(t *testing.T) {
	x := newRolling(t)
	x.ready(0x81)
	x.takenOver()
	x.makes(3, 2)
	x.has(2)
}

// All three end, with and without a write after the rollback, and B and C start again.
func TestAColdStartBehindARollback(t *testing.T) {
	for _, writes := range []int{9, 0} {
		t.Run(itoa(writes)+" writes", func(t *testing.T) {
			x := newRolling(t)
			x.ready(0x91)
			x.makes(writes, 1, 2)
			l := &coldLab{wholeLab: x.wholeLab, root: x.p.root(2)}
			for _, m := range []int{0, 1, 2} {
				l.goesDown(m)
			}
			l.rises(1, 41)
			l.rises(2, 42)
			for _, m := range []int{1, 2} {
				l.p.await("daemon "+itoa(m)+" under the old authority", func() bool { return l.serves[m].node.Replication().Installed() })
			}
			attempt := l.cold(2)
			l.theRun(attempt)
			if c := l.isOver(); c.State != "FINISHED" || c.Attempt != attempt {
				t.Fatalf("%+v", c)
			}
			x.p.await("the first write", func() bool { return x.serves[1].node.Replication().FirstWriteWait() == nil })
			x.makes(3, 2)
			x.has(2)
		})
	}
}
