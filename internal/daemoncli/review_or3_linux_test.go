//go:build linux

package daemoncli

// The independent review of or3, R1 and R2.

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"errors"
	"maps"
	"math/rand/v2"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/recovery/etcdgate"
	"git.buetow.org/homelabfs/internal/recovery/nextview"
	"git.buetow.org/homelabfs/internal/recovery/rollback"
	"git.buetow.org/homelabfs/internal/transport"
	etcdtransport "go.etcd.io/etcd/client/pkg/v3/transport"
	clientv3 "go.etcd.io/etcd/client/v3"
)

// rv3Rolls takes a set of l, makes files that it does not have, and gives the lab that goes back to it.
func rv3Rolls(l *snapshotLab, id byte, in ...int) *rolling {
	t := l.t
	t.Helper()
	kept := maps.Clone(l.want)
	set := l.s.set(id)
	if e := l.s.auth.Volumes[0].Epoch; e != 1 && !record.RestoredAuthority(l.s.auth) {
		var own []record.OriginStream
		for _, s := range set.streams {
			if s.Origin == l.s.auth.Sequencer.Node || s.Origin == l.s.auth.OwnerPartner.Node {
				own = append(own, s)
			}
		}
		set.streams = own
	}
	set.captured()
	_, input := set.toCheck()
	l.makes(5, in...)
	before := l.s.auth
	l.stop()
	limits := serveViewLimits
	limits.Ledger = ledgerLimit
	v, out, err := rollback.Check(t.Context(), input, set.controls(input), limits)
	if err != nil {
		t.Fatal("check: ", err)
	}
	if got := restoredRoot(v); len(got) != len(kept) {
		t.Fatalf("the view has %d names of %d", len(got), len(kept))
	}
	_, cut := v.Through()
	if out.Cuts[0].Selected != *cut {
		t.Fatalf("the set was cut at %+v, the view ends at %+v", out.Cuts[0], cut)
	}
	l.limit = 30 * time.Second
	x := &rolling{snapshotLab: l, view: v, before: before}
	x.want = kept
	return x
}

func (x *rolling) rv3Reserves() {
	v := x.next.Volumes[0]
	_, a := x.first(1)
	h := coord.Reservation{Format: 1, Cluster: a.Cluster, Volume: v.Volume, Attempt: a.Attempt, Members: []fsapi.UUID{v.Volume}}
	cert, key := x.e.pki.identity(x.t, "root", false)
	secure, err := (etcdtransport.TLSInfo{TrustedCAFile: x.e.pki.ca, CertFile: cert, KeyFile: key, MinVersion: tls.VersionTLS13}).ClientConfig()
	if err != nil {
		x.t.Fatal(err)
	}
	kv, err := clientv3.New(clientv3.Config{Endpoints: x.e.endpoints, TLS: secure, DialTimeout: 5 * time.Second})
	if err != nil {
		x.t.Fatal(err)
	}
	defer func() { _ = kv.Close() }()
	x.kv = kv
	h.History.Generation, h.History.Configuration, h.History.Epoch, h.History.CoordinatorTerm = v.Generation, v.Configuration, v.Epoch, 1
	x.put(map[string]any{"reservations/" + v.Volume.String(): h})
}

// A rolled back volume is rolled back once more, to a set of its own, and then taken over.
func TestReviewOr3ARollbackOfARollback(t *testing.T) {
	x := newRolling(t)
	x.ready(0x61)
	x.makes(6, 1, 2)
	y := rv3Rolls(x.snapshotLab, 0xc4, 1, 2)
	y.ready(0x65)
	y.makes(3, 2)
	y.has(1, 2)
	y.takes(0xc5)
	y.takenOver()
	y.makes(3, 2)
	y.has(2)
}

// A volume that was rolled back and taken over is rolled back to a set of the successor.
func TestReviewOr3ARollbackBehindATakeover(t *testing.T) {
	x := newRolling(t)
	x.ready(0x61)
	x.makes(4, 1, 2)
	x.takenOver()
	x.makes(6, 2)
	y := rv3Rolls(x.snapshotLab, 0xc4, 2)
	y.fresh(0x65, nil)
	y.made()
	for m := range y.configs {
		y.installs(m, nil)
	}
	y.commits()
	y.rv3Reserves()
	y.forms()
	y.makes(3, 2)
	y.has(1, 2)
}

// rv3Cut is the way of the bulk of one daemon: none to or from A.
type rv3Cut struct {
	self bool // this is A
	a    string
}

func (c rv3Cut) dial(ctx context.Context, peer fsapi.UUID, dial normalnode.BulkDialer) (*transport.Conn, error) {
	if !c.self && peer.String() != c.a {
		return dial(ctx, peer)
	}
	return nil, errors.New("cut off by the test")
}

// The volume has formed (committed.json everywhere), and A is lost before its first two frames came to B and C.
func TestReviewOr3AIsLostBeforeItsFramesCame(t *testing.T) { rv3Lost(t, 0) }

// The same, and C told clients of writes before.
func TestReviewOr3AIsLostBeforeItsFramesCameBehindWrites(t *testing.T) { rv3Lost(t, 4) }

func rv3Lost(t *testing.T, writes int) {
	x := newRolling(t)
	x.ordered = true
	for m := range x.configs {
		dir := filepath.Join(shortBase(t), "control")
		if err := errors.Join(createPrivate(dir), writeNewJSON(t.Context(), filepath.Join(dir, "node.json"), nodeIdentity{FormatVersion: formatVersion, NodeID: x.configs[m].NodeID})); err != nil {
			t.Fatal(err)
		}
		x.set(m, func(c *Config) {
			c.ControlDir, c.VolumeDir, c.AllOriginAuthority = dir, filepath.Join(filepath.Dir(dir), "volume"), filepath.Join(dir, "authority")
			c.AllOriginPromiseGeneration, c.AllOriginRestored = uuidN(0x81).String(), true
		})
	}
	t.Cleanup(x.stop)
	for m := range x.configs {
		opts := x.opts()
		opts.formationDir = freshFormationDir(t)
		opts.bulk = rv3Cut{m == 0, x.configs[0].NodeID}.dial
		x.startOne(m, opts)
	}
	for m, s := range x.serves {
		id := s.node.Identity()
		x.terms.Launches[m] = record.Launch{Node: id.Node, Incarnation: id.Incarnation}
		x.p.lives[m] = []record.Launch{launchOf(s)}
	}
	x.terms.Transition, x.terms.Generation, x.terms.RegistryRevision = uuidN(0x82), uuidN(0x81), 1
	x.terms.Epoch, x.terms.View = x.view.Old().Volumes[0].Epoch+1, x.view.Digest()
	x.made()
	for m := range x.configs {
		x.installs(m, nil)
	}
	x.commits()
	x.forms()
	x.floors()
	if writes > 0 {
		x.makes(writes, 2)
		x.has(2)
	}
	x.stopOne(0)
	time.Sleep(time.Second)
	for _, m := range []int{1, 2} {
		p := x.plan(m, x.named()...)
		for _, b := range p.Blocks {
			t.Logf("daemon %d: %s: %s", m, b.Name, b.Reason)
		}
		if len(p.Blocks) > 0 {
			t.Errorf("daemon %d: the takeover is blocked", m)
		}
	}
	r, _, err := x.give(2, "takeover-start", x.named()...)
	t.Logf("%+v %v", r, err)
}

// Behind a takeover the A of the rollback comes back as a copy, and leads the next takeover when B is lost.
func TestReviewOr3TheOldANodeComesBackAndLeads(t *testing.T) {
	x := newRolling(t)
	x.ready(0x91)
	x.makes(3, 1, 2)
	l := x.wholeLab
	l.p.stop = make(chan struct{})
	second, copied := l.comesBack()
	x.want["of the second authority"] = true
	for _, name := range copied {
		l.brings(name)
	}
	l.p.startsOnCopy(0)
	l.p.await("A under the successor", func() bool { return l.follows(second) })
	l.p.must(2, createCommand(l.p.root(2), "with A back"))
	for _, m := range []int{1, 2} {
		l.p.await("the copy of daemon "+itoa(m)+" at A", func() bool { return l.p.behind(m, 0) == 0 })
	}
	l.mu.Lock()
	l.at, l.lost = 0, l.node(1)
	l.mu.Unlock()
	named := []string{"--volume", l.configs[0].VolumeID, "--lost-node", l.configs[1].NodeID, "--authority", hexHash(second)}
	l.stopOne(1)
	r, _, err := l.give(0, "takeover-start", named...)
	if err != nil || r.Attempt == "" {
		t.Fatalf("%+v, %v", r, err)
	}
	l.approves(l.waitsForAPerson(), r.Attempt)
	if c := l.isOver(); c.State != "FINISHED" {
		t.Fatalf("%+v", c)
	}
	l.p.await("the gate of A", func() bool { return l.serves[0].etcdGate.keeper.Status().State == etcdgate.Open })
	l.p.await("a write at A", func() bool {
		_, err := l.p.call(0, clientRoot, createCommand(l.p.root(0), "of the third authority"))
		return err == nil || errors.Is(err, fsapi.Exists)
	})
	for name := range x.want {
		if _, err := l.p.call(0, clientRoot, fsapi.Command{Operation: fsapi.Lookup, Parent: l.p.root(0), Name: name, Unreferenced: true}); err != nil {
			t.Errorf("%s at A: %v", name, err)
		}
	}
}

// takeover-base at a node that serves since a rollback.
func TestReviewOr3TheBaseIsWrittenAgain(t *testing.T) {
	x := newRolling(t)
	x.ready(0x91)
	r, _, err := x.give(2, "takeover-base", "--volume", x.configs[2].VolumeID)
	t.Logf("%+v %v", r, err)
	if err != nil {
		t.Error(err)
	}
}

// The control of rv3Lost: the same loss under a first authority. No bulk goes anywhere here.
func TestReviewOr3AIsLostUnderAFirstAuthority(t *testing.T) {
	for _, writes := range []int{0, 4} {
		besideTheBarrier(t)
		l := newWholeLabWith(t, nil, func(o *serveOptions) { o.bulk = rv3Cut{self: true}.dial }).sets()
		if writes > 0 {
			l.makes(writes, 2)
		}
		l.stopOne(0)
		time.Sleep(time.Second)
		for _, m := range []int{1, 2} {
			for _, b := range l.plan(m, l.named()...).Blocks {
				t.Logf("%d writes, daemon %d: %s: %s", writes, m, b.Name, b.Reason)
			}
		}
		l.stop()
	}
}

// Damage below a right checksum in the two files of a rollback gives an error, never a panic and never another volume.
func TestReviewOr3DamageBelowTheChecksum(t *testing.T) {
	x := newRolling(t)
	x.fresh(0x75, nil)
	x.made()
	x.stop()
	start, err := x.frames.Encode()
	if err != nil {
		t.Fatal(err)
	}
	var base bytes.Buffer
	if err := x.view.WriteBase(&base, x.hash); err != nil {
		t.Fatal(err)
	}
	random := rand.New(rand.NewPCG(1, 2)) //nolint:gosec // a test
	damage := func(raw []byte) []byte {
		body := bytes.Clone(raw[:len(raw)-sha256.Size])
		for range 1 + random.IntN(3) {
			body[27+random.IntN(len(body)-27)] = byte(random.UintN(256))
		}
		sum := sha256.Sum256(body)
		return append(body, sum[:]...)
	}
	same, passed, until := 0, 0, time.Now().Add(40*time.Second)
	for i := 0; i < 20000 && time.Now().Before(until); i++ {
		passed++
		if s, err := rollback.DecodeStart(damage(start)); err == nil {
			if _, err := s.Verify(x.next, x.view); err == nil {
				same++
			}
		}
		if v, err := nextview.ReadBase(damage(base.Bytes()), x.hash); err == nil {
			if v.Digest() != x.view.Digest() {
				if _, err := x.frames.Verify(x.next, v); err == nil {
					t.Fatal("another view passed")
				}
			}
		}
	}
	t.Logf("%d rounds, %d starts with a change that says nothing", passed, same)
}

// Behind a rollback, a takeover and the return of A all three nodes go down. Their authority file is still that of the rollback, and etcd names the one after it.
func TestReviewOr3AColdStartOfTheSuccessor(t *testing.T) {
	x := newRolling(t)
	x.ready(0x91)
	x.makes(3, 1, 2)
	x.p.stop = make(chan struct{})
	l := &coldAgain{from: 1, to: 2, coldLab: &coldLab{wholeLab: x.wholeLab, root: x.p.root(2)}}
	second, copied := l.comesBack()
	for _, name := range copied {
		l.brings(name)
	}
	l.second = second
	l.names = append(slices.Collect(maps.Keys(x.want)), "of the second authority", "with A back")
	l.p.startsOnCopy(0)
	l.p.await("A under the successor", func() bool { return l.follows(second) })
	l.p.must(2, createCommand(l.root, "with A back"))
	l.lost = l.node(1)
	l.copied()
	for _, m := range []int{0, 1, 2} {
		l.endsHere(m)
	}
	for m := range 3 {
		l.rises(m, byte(50+m))
	}
	l.settled2(0, 1, 2)
	l.goesOver(2, "--cold")
	l.has(0)
}
