//go:build linux

package daemoncli

// Attacks of the review of slice 4 (docs/design/Fourth-node.md): the lab mount at a fourth node. RV_SEED repeats a run.

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/recovery/exclusion"
	"git.buetow.org/homelabfs/internal/recovery/exclusion/exclusiontest"
	"git.buetow.org/homelabfs/internal/testport"
	"git.buetow.org/homelabfs/internal/transport"
)

// mountCuts is reviewCuts with an export at each node.
type mountCuts struct {
	*reviewCuts
	*partnerLab
}

func newMountCuts(t *testing.T) *mountCuts { t.Helper(); return newMountCutsWith(t, true) }

func newMountCutsWith(t *testing.T, partner bool) *mountCuts {
	t.Helper()
	ofFour(t)
	c := &reviewCuts{dir: t.TempDir()}
	c.wholeLab = newMountLabWith(t, true, &atomic.Bool{}, &atomic.Bool{}, labSteps{
		set: func(_ int, k *Config) { k.AllOriginNFSLabPartner = partner },
		first: func(m int, below transport.Network) transport.Network {
			for p := range 4 {
				if p != m {
					below = cutTo{cutNet{below, c.mark(m, p)}, netip.MustParseAddr(serveAddress(p))}
				}
			}
			return below
		},
	})
	return &mountCuts{c, &partnerLab{wholeLab: c.wholeLab}}
}

// goes cuts node m off and stops it. stopOne waits for its calls.
func (x *mountCuts) goes(nodes ...int) {
	for _, m := range nodes {
		x.isolates(m)
	}
	for _, m := range nodes {
		x.reviewCuts.stopOne(m)
	}
}

func (x *mountCuts) heals() {
	for a := range 4 {
		for b := range a {
			x.cut(a, b, false)
		}
	}
}

// losesOne runs the takeover without A at C, or without B at an A that stays, and says under which pair the others are then.
func (x *mountCuts) losesOne(lost int) (lead, pair int) {
	t := x.reviewCuts.t
	t.Helper()
	l := x.reviewCuts.wholeLab
	attempt := ""
	if lost == 1 {
		l.losesB()
		attempt = l.ownerStays()
	} else {
		attempt = l.begins(2)
	}
	l.approvesEach(attempt)
	if c := l.isOver(); c.State != "FINISHED" {
		t.Fatalf("%+v", c)
	}
	return 1 - lost, 2
}

// inside runs one command at the mount of node m, as its NFS server does, but for the sync behind each change.
func (x *mountCuts) inside(m int, q fsapi.Command) fsapi.Result {
	t := x.reviewCuts.t
	t.Helper()
	lab := x.reviewCuts.serves[m].lab
	lab.mu.Lock()
	mount := lab.mounted
	lab.mu.Unlock()
	return askMount(t, mount, q)
}

func askMount(t *testing.T, mount *normalnode.LabMount, q fsapi.Command) fsapi.Result {
	r := fsapi.NewRequest(clientRoot)
	if err := mount.Dispatch(t.Context(), r, q); err != nil {
		t.Errorf("%+v: %v", q.Operation, err)
		return fsapi.Result{Code: fsapi.IO}
	}
	ctx, end := context.WithTimeout(context.Background(), 20*time.Second)
	defer end()
	out, err := r.Completion().Wait(ctx)
	if err != nil {
		t.Errorf("%v has no answer: %v", q.Operation, err)
	}
	return out
}

func (x *mountCuts) root() fsapi.ObjectID { return x.reviewCuts.p.root(0) }

// writesAtD has the client of D write data to a new file, without a sync.
func (x *mountCuts) writesAtD(name, data string) fsapi.ObjectID {
	t := x.reviewCuts.t
	t.Helper()
	q := createCommand(x.root(), name)
	q.Mount = q.Parent.Home
	made := x.inside(3, q)
	if made.Code != fsapi.OK {
		t.Fatalf("a CREATE at D: %v", made.Code)
	}
	o := made.Attr.Object
	if r := x.inside(3, fsapi.Command{Operation: fsapi.Write, Mount: o.Home, Object: o, Data: []byte(data)}); r.Code != fsapi.OK {
		t.Fatalf("a WRITE at D: %v", r.Code)
	}
	return o
}

func syncOf(o fsapi.ObjectID) fsapi.Command {
	return fsapi.Command{Operation: fsapi.Sync, Mount: o.Home, Object: o, Durability: fsapi.FileDurability}
}

// The frame of a sync of D is on D's disk and in A's memory only, as D has lost B and C. C writes on behind it. Then nodes are lost.
func TestRv4Sync(t *testing.T) {
	for name, lost := range map[string][]int{"A": {0}, "AD": {0, 3}, "B": {1}, "BD": {1, 3}} {
		t.Run(name, func(t *testing.T) {
			x := newMountCuts(t)
			l := x.reviewCuts.wholeLab
			atC, atD := l.mountAt(2, "c"), l.mountAt(3, "d")
			x.writes("changes of both", more(2, atC, atD), atC, atD)
			for i := range 3 {
				o := x.writesAtD("file"+itoa(i), "data"+itoa(i))
				x.cut(3, 1, true)
				x.cut(3, 2, true)
				if r := x.inside(3, syncOf(o)); r.Code != fsapi.OK {
					t.Fatalf("a sync with A alone: %v", r.Code)
				}
				x.writes("changes at C behind the sync", more(2, atC), atC)
				if i < 2 { // the last frame stays where it is
					x.cut(3, 1, false)
					x.cut(3, 2, false)
					l.secondDisk()
				}
			}
			x.goes(lost...)
			lead, pair := x.losesOne(lost[0])
			x.writes("changes at C behind the takeover", more(14, atC), atC)
			want := map[string]string{"file0": "data0", "file1": "data1", "file2": "data2"}
			atC.has(want)
			atC.has(atD.files)
			x.goes(3)
			x.heals()
			l.comesBackFrom(pair, 3, l.authorityIs(lead, pair))
			back := x.again(3, "back")
			x.writes("changes at D behind the takeover", more(14, back), back)
			back.has(want)
			back.has(atC.files)
		})
	}
}

// again mounts at a node whose daemon started again.
func (x *mountCuts) again(m int, name string) *mountClient {
	l := x.reviewCuts.wholeLab
	l.p.await("the export at "+nameOf(m)+" again", func() bool { s, _ := x.saysOr(m); return s == "SERVING" })
	return l.mountAt(m, name)
}

func (x *mountCuts) saysOr(m int) (string, string) {
	lab := x.reviewCuts.serves[m].lab
	v, ok := lab.volume(x.reviewCuts.serves[m].node.Client())
	if !ok {
		return "", ""
	}
	return v.State, v.WaitReason
}

// holdsSync cuts node D off from the nodes of cuts, in the middle of a sync of its client, which the sequencer then holds open. It gives the last
// write that the client was told of.
func (x *mountCuts) holdsSync(r *rand.Rand, lead int, cuts ...int) (told int) {
	t := x.reviewCuts.t
	t.Helper()
	l := x.reviewCuts.wholeLab
	o := x.writesAtD("much", "000000")
	lab := l.serves[3].lab
	for try := range 30 {
		stop, over, wrote := make(chan struct{}), make(chan struct{}), make(chan struct{})
		var last atomic.Int64
		last.Store(int64(told))
		go func() {
			defer close(over)
			for n := told + 1; ; {
				select {
				case <-stop:
					return
				default:
				}
				q := fsapi.NewRequest(clientRoot)
				if lab.mounted.Dispatch(context.Background(), q, fsapi.Command{Operation: fsapi.Write, Mount: o.Home, Object: o, Data: fmt.Appendf(nil, "%06d", n)}) != nil {
					return
				}
				res, _ := q.Completion().Wait(context.Background())
				if res.Code == fsapi.Unavailable {
					time.Sleep(20 * time.Millisecond)
					continue
				}
				if res.Code != fsapi.OK {
					return
				}
				last.Store(int64(n))
				select {
				case wrote <- struct{}{}:
				default:
				}
				q = fsapi.NewRequest(clientRoot)
				if lab.mounted.Dispatch(context.Background(), q, syncOf(o)) != nil {
					return
				}
				if res, _ = q.Completion().Wait(context.Background()); res.Code != fsapi.OK {
					return
				}
				n++
			}
		}()
		for range 5 {
			<-wrote
		}
		time.Sleep(time.Duration(r.IntN(3000)) * time.Microsecond)
		for _, p := range cuts {
			x.cut(3, p, true)
		}
		close(stop)
		var w error
		for end := time.Now().Add(8 * time.Second); w == nil && time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
			go func() { // somebody has to wait for A to see it
				_, _ = l.p.call(2, clientRoot, createCommand(x.root(), fmt.Sprint("x", time.Now().UnixNano())))
			}()
			w = l.serves[lead].node.Replication().SlotWait()
		}
		told = int(last.Load())
		t.Logf("try %d: %v, %d told", try, w, told)
		if w != nil && strings.Contains(w.Error(), "sync") {
			return told
		}
		x.heals()
		select {
		case <-over:
		case <-time.After(30 * time.Second):
			t.Fatal("the change of D has no end")
		}
		told = int(last.Load())
	}
	t.Skip("no sync was hit")
	return 0
}

func (x *mountCuts) hasTold(c *mountClient, told int) {
	t := x.reviewCuts.t
	t.Helper()
	got := string(c.rpc.read(t, c.rpc.lookup(t, c.root, "much"), 0, 4096))
	var n int
	if _, err := fmt.Sscanf(got, "%06d", &n); err != nil || n != told {
		t.Errorf("the file has %q, and the client was told of %d", got, told)
	}
}

// D is cut off in the middle of a sync, which A holds open: from all, or from A alone, so that B and C may have its frame. Then A, or B with an A that
// stays, is lost, and D with it.
func TestRv4Open(t *testing.T) {
	for name, lost := range map[string]int{"A": 0, "B": 1} {
		for way, cuts := range map[string][]int{"all": {0, 1, 2}, "one": {0}} {
			t.Run(name+way, func(t *testing.T) {
				x := newMountCuts(t)
				l := x.reviewCuts.wholeLab
				atC, atD := l.mountAt(2, "c"), l.mountAt(3, "d")
				x.writes("changes of both", more(2, atC, atD), atC, atD)
				told := x.holdsSync(rand.New(rand.NewPCG(reviewSeed(t), 5)), 0, cuts...)
				x.goes(lost, 3)
				lead, pair := x.losesOne(lost)
				x.writes("changes at C behind the takeover", more(3, atC), atC)
				x.hasTold(atC, told)
				x.heals()
				l.comesBackFrom(pair, 3, l.authorityIs(lead, pair))
				back := x.again(3, "back")
				x.writes("changes at D behind the takeover", more(3, back), back)
				x.hasTold(back, told)
			})
		}
	}
}

// Behind a takeover the one launch of D that serves is lost in the middle of a sync. The next one serves nobody and says so. The changes of all wait, and
// the next takeover ends that.
func TestRv4Later(t *testing.T) {
	x := newMountCuts(t)
	l := x.reviewCuts.wholeLab
	atC, atD := l.mountAt(2, "c"), l.mountAt(3, "d")
	x.writes("changes of both", more(2, atC, atD), atC, atD)
	x.reviewCuts.stopOne(3)
	x.reviewCuts.stopOne(0)
	lead, pair := x.losesOne(0)
	second := l.authorityIs(lead, pair)
	for _, m := range []int{0, 3} {
		l.comesBackFrom(2, m, second)
	}
	back := x.again(3, "back")
	x.writes("changes of both behind the takeover", more(3, atC, back), atC, back)
	told := x.holdsSync(rand.New(rand.NewPCG(reviewSeed(t), 7)), 1, 0, 1, 2)
	x.reviewCuts.stopOne(3)
	x.heals()
	l.startsUnder(3, second)
	x.awaitSays(3, labDLater)
	time.Sleep(8 * time.Second)
	t.Logf("B says %v", l.serves[1].node.Replication().SlotWait())
	if s, why := x.saysOr(3); why != labWaits[labDLater] {
		t.Errorf("D says %s %s", s, why)
	}
	x.goes(1)
	x.next(0, 1, second, "--stops-recorded")
	at := x.again(0, "a")
	x.writes("changes at A", more(3, at), at)
	x.hasTold(at, told)
	at.has(back.files)
	x.goes(3)
	x.heals()
	l.comesBackFrom(2, 3, l.authorityIs(2, 0))
	back = x.again(3, "third")
	x.writes("changes at D behind the second takeover", more(14, back), back)
	x.hasTold(back, told)
}

// The links of D break and heal at random under the writes of clients at C and D, more than A has room for without its checkpoints. No client gets an
// error. Then nodes are lost, and the clients go on behind the takeover with all that they were told of.
func TestRv4Flap(t *testing.T) {
	for name, lost := range map[string][]int{"A": {0}, "AD": {0, 3}, "B": {1}, "BD": {1, 3}} {
		t.Run(name, func(t *testing.T) {
			r := rand.New(rand.NewPCG(reviewSeed(t), 6))
			x := newMountCutsWith(t, r.IntN(2) == 0)
			l := x.reviewCuts.wholeLab
			atC, atD, two := l.mountAt(2, "c"), l.mountAt(3, "d"), l.mountAt(3, "two")
			stop, stopD := make(chan struct{}), make(chan struct{})
			var all, ofD sync.WaitGroup
			goOn(&all, stop, atC)
			goOn(&ofD, stopD, atD, two)
			l.p.await("changes", more(14, atC, atD, two)) // 5 changes each
			x.flaps(r, time.Duration(4000+r.IntN(6000))*time.Millisecond)
			if r.IntN(2) == 0 { // one other disk has the last ones
				x.heals()
				x.cut(3, 2-r.IntN(2), true)
			}
			l.p.await("more changes", more(2, atC, atD, two))
			x.inDoubt(0, atC, atD, two)
			x.goes(lost...)
			lead, pair := x.losesOne(lost[0])
			l.p.await("changes at C behind the takeover", more(14, atC))
			x.goes(3)
			x.heals()
			l.comesBackFrom(pair, 3, l.authorityIs(lead, pair))
			l.p.await("changes of all behind the takeover", more(14, atC, atD, two))
			close(stop)
			close(stopD)
			all.Wait()
			ofD.Wait()
			x.inDoubt(3, atC, atD, two)
			for _, c := range []*mountClient{atC, atD, two} {
				atC.has(c.files)
				atD.has(c.files)
			}
		})
	}
}

// D reaches A and only one of B and C, or A alone: then its clients wait, without an error, and those at C go on.
func TestRv4One(t *testing.T) {
	x := newMountCuts(t)
	l := x.reviewCuts.wholeLab
	atC, atD := l.mountAt(2, "c"), l.mountAt(3, "d")
	stop := make(chan struct{})
	var all sync.WaitGroup
	goOn(&all, stop, atC, atD)
	l.p.await("changes", more(2, atC, atD))
	for _, away := range []int{2, 1} {
		x.cut(3, away, true)
		from := time.Now()
		l.p.await("changes of both with one other disk", more(4, atC, atD))
		t.Logf("without %s: 4 rounds in %v", nameOf(away), time.Since(from))
		x.cut(3, away, false)
		l.p.await("changes of both", more(2, atC, atD))
	}
	x.cut(3, 1, true)
	x.cut(3, 2, true)
	time.Sleep(8 * time.Second)
	c, d := atC.count(), atD.count()
	time.Sleep(4 * time.Second)
	t.Logf("D has A alone: in 4 s C %d rounds, D %d", atC.count()-c, atD.count()-d)
	if s, why := x.saysOr(3); s != "" {
		t.Logf("D says %s %s; A: %v", s, why, l.serves[0].node.Replication().SlotWait())
	}
	x.heals()
	x.cut(3, 0, true)
	l.p.await("D says that nobody leads", func() bool { s, why := x.saysOr(3); return s == "BLOCKED" && why == labWaits[labAlone] })
	x.heals()
	l.p.await("changes of both again", more(4, atC, atD))
	if s, why := x.saysOr(3); s != "SERVING" {
		t.Errorf("D says %s %s", s, why)
	}
	close(stop)
	all.Wait()
	x.inDoubt(0, atC, atD)
	atC.has(atD.files)
	atD.has(atC.files)
}

// A later launch of D under a successor asks for a sync. The sequencer takes none of it: nobody would end it, and the changes of all would wait.
func TestRv4Stale(t *testing.T) {
	x := newMountCuts(t)
	l := x.reviewCuts.wholeLab
	atC := l.mountAt(2, "c")
	x.reviewCuts.stopOne(3)
	x.reviewCuts.stopOne(0)
	lead, pair := x.losesOne(0)
	second := l.authorityIs(lead, pair)
	l.comesBackFrom(2, 3, second)
	back := x.again(3, "back")
	x.writes("changes of both behind the takeover", more(2, atC, back), atC, back)
	x.reviewCuts.stopOne(3)
	l.startsUnder(3, second)
	x.awaitSays(3, labDLater)
	a := l.p.factsOf(1, 1).Authority
	self, b, v := launchOf(l.serves[3]), launchOf(l.serves[1]), a.Volumes[0]
	r := l.serves[3].node.Replication()
	for i := range 5 {
		l.p.await("a session of the later launch with B", func() bool { return r.SessionReady(l.session(3, 1)) })
		h := record.ControlHeader{Authority: second, Closure: a.Closure, Sender: self, Receiver: b, Session: l.session(3, 1)}
		q := record.BarrierRequest{Operation: uuidN(byte(200 + i)), Scope: 1, Origin: record.OriginStream{Cluster: a.Cluster, Volume: v.Volume, Generation: v.Generation,
			Configuration: v.Configuration, Epoch: v.Epoch, Origin: self.Node, Journal: l.serves[3].roles.Journal}}
		t.Logf("sent: %v", l.serves[3].node.Carrier().Control(t.Context(), b, record.NormalControl{Header: h, Payload: q}))
		time.Sleep(300 * time.Millisecond)
		t.Logf("B: %v", l.serves[1].node.Carrier().LastError())
	}
	x.writes("changes at C behind it", more(6, atC), atC)
	if err := l.serves[1].node.Replication().SlotWait(); err != nil {
		t.Error(err)
	}
}

// Four nodes with the keys of the mount form by the operator's commands, and a client mounts at C and at D.
func TestRv4Form(t *testing.T) {
	ofFour(t)
	testNFSLoopback, testNFSUnreservedPorts = true, true
	t.Cleanup(func() { testNFSLoopback, testNFSUnreservedPorts = false, false })
	x := &takeoverFirst{orderedFirst: unstartedFirstOf(t, labNodes)}
	x.etcd.withRoles(t)
	var nodes []record.UUID
	for _, c := range x.configs {
		id, err := fsapi.ParseUUID(c.NodeID)
		if err != nil {
			t.Fatal(err)
		}
		nodes = append(nodes, id)
	}
	rig := exclusiontest.New(t, uuidN(1), nodes...)
	x.startAll(func(m int, c *Config, o *serveOptions) {
		noLab(c)
		takeoverKeys(t, x.etcd.pki, x.etcd.endpoints...)(c)
		c.AllOriginEtcdCert, c.AllOriginEtcdKey = x.etcd.pki.identity(t, "daemon", false)
		c.AllOriginTakeoverEtcdCert, c.AllOriginTakeoverEtcdKey = x.etcd.pki.identity(t, "controller", false)
		c.AllOriginEtcdGate = true
		formation := o.formationDir
		*o = released()
		o.formationDir = formation
		dir, guest := filepath.Join(t.TempDir(), "fence"), filepath.Join(t.TempDir(), "guest")
		raw, err := exclusion.EncodeGuest(rig.Guest(nodes[m]).Target)
		if err = errors.Join(err, os.Mkdir(dir, 0o700), os.WriteFile(filepath.Join(dir, "allowlist"), rig.Allowlist, 0o600), os.WriteFile(guest, raw, 0o600)); err != nil {
			t.Fatal(err)
		}
		c.AllOriginTakeoverFenceDir, c.AllOriginTakeoverGuestLaunch = dir, guest
		c.AllOriginNamelessEnd, c.AllOriginRetirement, c.AllOriginCheckpoints, c.AllOriginClientIO = true, true, true, true
		withLabMount(c, "127.0.0.1:"+itoa(testport.Reserve(t)))
		c.AllOriginNFSLabTakeover, c.AllOriginNFSLabPartner = true, true
	})
	x.build()
	x.registers()
	installFirst(t, x.serveCluster, x.dst)
	carryOrderedRecords(t, x.serveCluster, "attestation")
	carryOrderedRecords(t, x.serveCluster, "receipt")
	x.await("the ordered formation", func() bool { return x.allReady() && len(x.serving()) == 4 })
	l := &wholeLab{commandLab: &commandLab{&planLab{catchUpCluster: &catchUpCluster{serveCluster: x.serveCluster, auth: x.auth()}, e: x.etcd}}}
	l.p = &proof{catchUpCluster: l.catchUpCluster, e: l.e, stop: make(chan struct{})}
	both := []*mountClient{l.mountAt(2, "c"), l.mountAt(3, "d")}
	(&partnerLab{wholeLab: l}).writes("changes of both", more(4, both...), both...)
	both[0].has(both[1].files)
	both[1].has(both[0].files)
}

// D has A alone and holds a slot, whose choice waits for a second disk. Its daemon is stopped, which has an end. The others go on once D is there again
// on its disk, or behind a takeover.
func TestRv4Stop(t *testing.T) {
	x := newMountCuts(t)
	l := x.reviewCuts.wholeLab
	atC, atD := l.mountAt(2, "c"), l.mountAt(3, "d")
	stop, stopD := make(chan struct{}), make(chan struct{})
	var all, ofD sync.WaitGroup
	t.Cleanup(ofD.Wait)
	goOn(&all, stop, atC)
	goOn(&ofD, stopD, atD)
	l.p.await("changes", more(3, atC, atD))
	var w error
	for range 10 {
		x.cut(3, 1, true)
		x.cut(3, 2, true)
		time.Sleep(7 * time.Second)
		if w = l.serves[0].node.Replication().SlotWait(); w != nil {
			break
		}
		x.heals()
		l.p.await("changes", more(2, atC, atD))
	}
	t.Logf("A: %v", w)
	if w == nil {
		t.Skip("no slot of D was open")
	}
	told, from := atD.count()-1, time.Now()
	close(stopD)
	x.reviewCuts.stopOne(3)
	t.Logf("D stopped in %v", time.Since(from))
	n := atC.count()
	time.Sleep(8 * time.Second)
	t.Logf("C did %d rounds since; A: %v", atC.count()-n, l.serves[0].node.Replication().SlotWait())
	x.goes(0)
	x.losesOne(0)
	l.p.await("changes at C behind the takeover", more(3, atC))
	close(stop)
	all.Wait()
	got := string(atC.rpc.read(t, atC.rpc.lookup(t, atC.root, "f-d"), 0, 4096))
	var is int
	if _, err := fmt.Sscanf(got, "round %d of d", &is); err != nil || is < told {
		t.Errorf("the file of D has %q, and its client was told of round %d", got, told)
	}
}

// Each takeover stops the guest of D, which then starts on its disk as it was. Its log has to name the files of takeover-base, as that of A, B and C does:
// another takeover would stop one more guest for nothing.
func TestRv4Words(t *testing.T) {
	for _, state := range []labState{labAgain, labAAgain, labBAgain, labDAgain} {
		var out bytes.Buffer
		(&labNFS{waits: state}).saysWhy(slog.New(slog.NewTextHandler(&out, nil)))
		if !strings.Contains(out.String(), "bring the files of takeover-base") {
			t.Errorf("%q: %s", labWaits[state], out.String())
		}
	}
}
