//go:build linux

package daemoncli

// The etcd gate at three real daemons with a real etcd that has its access control on (ad5, T13; F04).
// Clients of B and C write all the time.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/recovery/etcdgate"
)

// gateLab is three daemons with the gate. Each has its own way to etcd.
type gateLab struct {
	*proof
	proxies [3]*icyProxy
}

func newGateLab(t *testing.T) *gateLab {
	t.Helper()
	e := startEtcdMembers(t, 1)
	l := &gateLab{}
	for m := range l.proxies {
		l.proxies[m] = newIcyProxy(t, e.endpoints[0])
	}
	l.proof = newProof(t, e, "", func(s *catchUpCluster) {
		daemon, daemonKey := e.pki.identity(t, "daemon", false)
		control, controlKey := e.pki.identity(t, "controller", false)
		for m := range s.configs {
			s.set(m, func(c *Config) {
				c.AllOriginEtcdEndpoints = []string{l.proxies[m].endpoint}
				c.AllOriginEtcdCert, c.AllOriginEtcdKey = daemon, daemonKey
				c.AllOriginTakeoverEtcdCert, c.AllOriginTakeoverEtcdKey = control, controlKey
				c.AllOriginEtcdGate = true
			})
		}
	})
	return l
}

// open brings the daemons to where all gates are open and the clients write.
func (l *gateLab) open() *gateLab {
	l.t.Helper()
	l.runGated(proofOptions())
	for m := range l.serves {
		l.lives[m] = append(l.lives[m], launchOf(l.serves[m]))
	}
	if s := l.gate(0); s.State != etcdgate.Unconfirmed {
		l.t.Fatalf("before the authority is registered: %+v", s)
	}
	if _, err := l.call(1, clientRoot, createCommand(l.root(1), "early")); err == nil {
		l.t.Fatal("a gate that never was open took a write")
	}
	l.register()
	l.await("the reason of an etcd that lets everybody write", func() bool { return strings.Contains(l.gate(2).Waits, "all_origin_etcd_cert") })
	l.e.withRoles(l.t)
	l.ctl = l.attemptsAt("controller", l.e.endpoints[0])
	l.all(etcdgate.Open)
	l.write(1, 2)
	return l
}

func (l *gateLab) register() {
	l.t.Helper()
	s, err := l.ctl.GetPolicy(l.t.Context())
	if err != nil {
		l.t.Fatal(err)
	}
	hash, err := record.NormalAuthorityHash(l.auth)
	if err != nil {
		l.t.Fatal(err)
	}
	if _, err := coord.RegisterFirst(l.t.Context(), l.e.client(coord.Operator), l.ctl, s.Policy, coord.First{Volume: uuidN(7), History: s.Policy.Registry.Volumes[0].History, Authority: hexHash(hash),
		Lineage: []string{strings.Repeat("0f", 32)}, Sequencer: coord.Launch(l.auth.Sequencer), Partner: coord.Launch(l.auth.OwnerPartner)}); err != nil {
		l.t.Fatal(err)
	}
}

func (l *gateLab) gate(m int) etcdgate.Status { return l.serves[m].etcdGate.keeper.Status() }

func (l *gateLab) comes(m int, state string) {
	l.t.Helper()
	l.await("the gate of daemon "+itoa(m)+" to be "+state, func() bool { return l.gate(m).State == state })
}

func (l *gateLab) all(state string) {
	l.t.Helper()
	for m := range l.serves {
		l.comes(m, state)
	}
}

// succeeded are the writes at the nodes that were acknowledged by now, whoever has looked at them.
func (l *gateLab) succeeded(nodes ...int) (n int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, c := range l.calls {
		select {
		case <-c.request.Completion().Done():
			r, _ := c.request.Completion().Wait(context.Background())
			for _, m := range nodes {
				if c.node == m && r.Code == fsapi.OK {
					n++
				}
			}
		default:
		}
	}
	return n
}

// silent wants no write of the nodes to be acknowledged for a while. Their gates are closed all the time.
func (l *gateLab) silent(during time.Duration, nodes ...int) {
	l.t.Helper()
	before := l.succeeded(nodes...)
	time.Sleep(during)
	if after := l.succeeded(nodes...); after != before {
		l.t.Fatalf("%d writes were acknowledged behind a closed gate", after-before)
	}
}

// refusedByA is for a closed gate of A while those of B and C are open: a write that A had taken before may still end, so
// only the writes that a client began after the closing count. A few of each node are made, and none is acknowledged.
func (l *gateLab) refusedByA() {
	l.t.Helper()
	l.mu.Lock()
	first := len(l.calls)
	l.mu.Unlock()
	ended := func(m int) (n int) {
		l.mu.Lock()
		defer l.mu.Unlock()
		for _, c := range l.calls[first:] {
			if c.node != m {
				continue
			}
			select {
			case <-c.request.Completion().Done():
				n++
				if r, _ := c.request.Completion().Wait(context.Background()); r.Code == fsapi.OK {
					l.t.Fatalf("%q began behind the closed gate of A and was acknowledged", c.data)
				}
			default:
			}
		}
		return n
	}
	for _, m := range []int{1, 2} {
		l.await("writes that A refuses to daemon "+itoa(m), func() bool { return ended(m) >= 5 })
	}
}

// kept stops the daemons and wants each acknowledged write in the journals of its node and of A, chosen and with its result.
func (l *gateLab) kept() {
	l.t.Helper()
	l.quiet.Do(func() { close(l.stop) })
	for m := range l.serves { // first: a write that waits at a closed gate ends with its daemon
		l.stopOne(m)
	}
	l.ends()
	for _, m := range []int{1, 2} {
		found := map[string]bool{}
		for _, j := range l.journalsOf(m) {
			for _, raw := range j.Frames {
				for _, line := range writesIn(raw) {
					found[line] = true
				}
			}
		}
		acknowledged := 0
		for _, c := range l.calls {
			if c.node == m && c.done {
				acknowledged++
				if !found[c.data] {
					l.t.Errorf("%q was acknowledged and is in no journal of daemon %d", c.data, m)
				}
			}
		}
		l.t.Logf("daemon %d: %d acknowledged writes, all kept", m, acknowledged)
	}
}

// writesIn are the data of the clients' writes in a frame.
func writesIn(raw []byte) (out []string) {
	const begin, end = "write ", "."
	for text := string(raw); ; {
		_, rest, ok := strings.Cut(text, begin)
		if !ok {
			return out
		}
		if line, after, ok := strings.Cut(rest, end); ok && len(line) < 40 {
			out, text = append(out, begin+line+end), after
			continue
		}
		text = rest
	}
}

// F04: etcd is killed and comes back over its data, for a moment and for longer. Every gate closes, no write is
// acknowledged meanwhile, and all open again. A second outage does the same.
func TestEtcdGateKilledEtcd(t *testing.T) {
	t.Parallel()
	l := newGateLab(t).open()
	for i, away := range []time.Duration{0, 5 * time.Second} {
		l.e.stop(0)
		l.all(etcdgate.Closed)
		l.silent(away, 1, 2)
		l.e.start(0)
		l.all(etcdgate.Open)
		l.moves(1)
		l.moves(2)
		for m := range l.serves {
			if s := l.gate(m); s.Closings != uint64(i+1) {
				t.Fatalf("daemon %d: %+v", m, s)
			}
			if r, err := l.lagOf(m); err != nil || r.ReplicationLag.EtcdGate == nil || r.ReplicationLag.EtcdGate.State != etcdgate.Open {
				t.Fatalf("daemon %d: %+v, %v", m, r.ReplicationLag, err)
			}
		}
	}
	l.kept()
}

// One node loses its way to etcd: C alone, then A alone. The gate of a node closes for itself, and that of A stops everybody.
func TestEtcdGatePartition(t *testing.T) {
	t.Parallel()
	l := newGateLab(t).open()
	l.proxies[2].freeze()
	l.comes(2, etcdgate.Closed)
	l.silent(300*time.Millisecond, 2)
	l.moves(1)
	l.proxies[2].melt()
	l.comes(2, etcdgate.Open)
	l.moves(2)

	l.proxies[0].freeze()
	l.comes(0, etcdgate.Closed)
	l.refusedByA()
	if s := l.gate(1); s.State != etcdgate.Open {
		t.Fatalf("%+v", s)
	}
	l.proxies[0].melt()
	l.comes(0, etcdgate.Open)
	l.moves(1)
	l.moves(2)
	l.kept()
}

// While C cannot ask etcd, a controller at B reserves an attempt. A and B close at that, and C when etcd is back: none opens
// again, and no withdrawal is recorded.
func TestEtcdGateReservationMeanwhile(t *testing.T) {
	t.Parallel()
	l := newGateLab(t).open()
	l.proxies[2].freeze()
	l.comes(2, etcdgate.Closed)
	look, err := l.ctl.GateLook(t.Context(), uuidN(7), nodeOf(t, l.configs[2]))
	if err != nil {
		t.Fatal(err)
	}
	s, err := l.ctl.GetPolicy(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	request := coord.ReserveRequest{Attempt: uuidN(60), Controller: coord.Launch(l.launch(1)), Trigger: coord.TriggerSequencer,
		Members: []coord.MemberRevision{{Volume: uuidN(7), Revision: look.Grant.Revision}}, Predecessors: []string{hexHash(l.hash)}, PolicyRevision: s.Revision}
	_, err = l.ctl.Reserve(t.Context(), request)
	for range 10 { // without an answer, which took more than 5 s on a loaded machine, etcd knows what became of it
		if !errors.Is(err, coord.ErrUnavailable) {
			break
		}
		if _, err = l.ctl.GetAttempt(t.Context(), request.Attempt); errors.Is(err, coord.ErrNotFound) {
			_, err = l.ctl.Reserve(t.Context(), request)
		}
	}
	if err != nil {
		t.Fatal(err)
	}
	l.comes(0, etcdgate.Superseded)
	l.comes(1, etcdgate.Superseded)
	l.proxies[2].melt()
	l.comes(2, etcdgate.Superseded)
	l.silent(500*time.Millisecond, 1, 2)
	for m := range l.configs {
		if look, err := l.ctl.GateLook(t.Context(), uuidN(7), nodeOf(t, l.configs[m])); err != nil || look.Withdrawal != nil {
			t.Fatalf("%+v, %v", look.Withdrawal, err)
		}
	}
	l.kept()
}

// oldCopy has etcd come back from a copy of its data that is older than what every node saw.
func (l *gateLab) oldCopy() {
	l.t.Helper()
	dir := l.e.configs[0].Dir
	l.e.stop(0)
	l.all(etcdgate.Closed)
	old := l.t.TempDir()
	if err := os.CopyFS(old, os.DirFS(dir)); err != nil {
		l.t.Fatal(err)
	}
	l.e.start(0)
	l.all(etcdgate.Open) // each has a withdrawal in etcd now
	l.e.stop(0)
	l.all(etcdgate.Closed)
	l.e.configs[0].Dir = old
	l.e.start(0)
}

// Etcd comes back from a copy of its data that is older than what the nodes saw. No gate opens, however long it runs.
func TestEtcdGateOldCopy(t *testing.T) {
	t.Parallel()
	l := newGateLab(t).open()
	l.oldCopy()
	l.silent(time.Second, 1, 2)
	for m := range l.serves {
		l.await("why daemon "+itoa(m)+" stays closed", func() bool {
			s := l.gate(m)
			return s.State == etcdgate.Closed && strings.Contains(s.Waits, "old copy")
		})
	}
	l.kept()
}

// Without the key a daemon with all_origin_takeover serves on without etcd, as before, and has nothing of the gate.
func TestEtcdGateIsOffWithoutItsKey(t *testing.T) {
	t.Parallel()
	e := startEtcdMembers(t, 1)
	p := newProof(t, e, "", nil).serve(proofOptions())
	e.stop(0)
	p.moves(1)
	p.moves(2)
	for m := range p.serves {
		if p.serves[m].etcdGate != nil || p.serves[m].node.EtcdGate() != nil {
			t.Fatal("a gate without its key")
		}
		if _, err := os.Stat(p.configs[m].ControlDir + "/gate-v1"); err == nil {
			t.Fatal("a log without the key")
		}
	}
}

// A record that hangs at the disk does not keep the daemon from its end, and nothing is closed under it.
func TestEtcdGateEndsBesideAHangingDisk(t *testing.T) {
	g := &etcdGate{patience: 10 * time.Millisecond, end: func() {}, ended: make(chan struct{})}
	if err := g.stop(); !errors.Is(err, normalnode.ErrOwnWork) {
		t.Fatal(err)
	}
	if err := g.close(); err != nil {
		t.Fatal(err)
	}
}

// One of three members stops. The look at it fails, which closes the gate; the next one goes to another member.
func TestEtcdGateReaderTakesTheNextMember(t *testing.T) {
	e := startEtcdMembers(t, 3)
	config := etcdConfig(Config{AllOriginEtcdEndpoints: e.endpoints}, uuidN(1), time.Second)
	config.Quiet = true
	config.CAFile, config.CertFile, config.KeyFile = e.pki.client(t)
	r := &gateReader{open: func() ([]*coord.Client, error) { return coord.NewEtcdMembers(t.Context(), config) }}
	defer func() { _ = r.close() }()
	look := func() error { _, err := r.GateLook(t.Context(), uuidN(7), uuidN(3)); return err }
	eventually(t, "a first look", look)
	at := r.at % 3
	if e.stop(at); look() == nil {
		t.Fatal("a member that is gone answers")
	}
	eventually(t, "a look at another member", look) // the two may choose a leader first
	if r.at%3 == at {
		t.Fatal("the same member answers")
	}
}

// accepts gives etcd-accept at daemon m, and says by which names it was refused.
func (l *gateLab) accepts(m int, etcd string, revision int64) (admin.TakeoverReply, []string) {
	l.t.Helper()
	var out, warned bytes.Buffer
	err := Run(l.t.Context(), []string{"etcd-accept", "--config", configName(l.configs[m]), "--volume", l.configs[m].VolumeID, "--etcd", etcd, "--revision", strconv.FormatInt(revision, 10)}, &out, &warned)
	var r admin.TakeoverReply
	if e := json.Unmarshal(out.Bytes(), &r); e != nil || (err != nil) != errors.Is(err, errTakeoverRefused) || !strings.Contains(warned.String(), "stopped") {
		l.t.Fatalf("%v, %v: %s%s", err, e, out.String(), warned.String())
	}
	return r, planNamesOf(r.Refused)
}

// shows is what the status of daemon m says of its gate.
func (l *gateLab) shows(m int) admin.EtcdGate {
	l.t.Helper()
	r, err := l.lagOf(m)
	if err != nil || r.ReplicationLag == nil || r.ReplicationLag.EtcdGate == nil {
		l.t.Fatalf("%+v, %v", r, err)
	}
	return *r.ReplicationLag.EtcdGate
}

// The way back from an old copy of etcd: a person names it at each node, by what the status shows. A wrong name, and a node
// that does not say what it has, refuse it, and nothing changes. Then all gates open and the clients go on.
func TestEtcdGateAcceptsARestoredEtcd(t *testing.T) {
	t.Parallel()
	l := newGateLab(t).open()
	if _, names := l.accepts(1, l.shows(1).Etcd, 1); !slices.Equal(names, []string{etcdgate.NotWaiting}) {
		t.Fatalf("an open gate: %v", names)
	}
	l.oldCopy()
	for m := range l.serves {
		l.await("why daemon "+itoa(m)+" stays closed", func() bool { return strings.Contains(l.gate(m).Waits, "etcd-accept") })
	}
	at := l.shows(2)
	if _, names := l.accepts(2, strings.Repeat("0", 15)+"1", 1); !slices.Equal(names, []string{etcdgate.OtherEtcd}) {
		t.Fatalf("another ID: %v", names)
	}
	if _, names := l.accepts(2, at.Etcd, at.Revision+1000); !slices.Equal(names, []string{etcdgate.OtherEtcd}) {
		t.Fatalf("a higher revision: %v", names)
	}
	l.proxies[0].freeze() // A does not see this etcd
	l.await("A sees no etcd", func() bool {
		return strings.Contains(l.gate(0).Waits, "not read")
	})
	l.await("a refusal for A", func() bool {
		_, names := l.accepts(2, at.Etcd, at.Revision)
		return slices.Equal(names, []string{etcdgate.OtherEtcd})
	})
	l.proxies[0].melt()
	l.silent(300*time.Millisecond, 1, 2)
	for m := range l.serves {
		l.await("daemon "+itoa(m)+" accepts", func() bool { _, names := l.accepts(m, at.Etcd, at.Revision); return len(names) == 0 })
		raw, err := os.ReadFile(filepath.Join(l.configs[m].ControlDir, serveAdminAudit))
		if err != nil || !bytes.Contains(raw, []byte(`"operation":"etcd-accept","enabled":false,"outcome":"applied"`)) || !bytes.Contains(raw, []byte(`"etcd":"`+at.Etcd+`","revision":`)) {
			t.Fatalf("%v: %s", err, raw)
		}
	}
	l.all(etcdgate.Open)
	l.moves(1)
	l.moves(2)
	l.kept()
}

// A node that is away cannot say whether a takeover that this etcd forgot came to its end there, so no gate goes on.
func TestEtcdGateAcceptsNothingWithoutEachNode(t *testing.T) {
	t.Parallel()
	l := newGateLab(t).open()
	l.e.stop(0)
	l.all(etcdgate.Closed)
	old := t.TempDir()
	if err := os.CopyFS(old, os.DirFS(l.e.configs[0].Dir)); err != nil {
		t.Fatal(err)
	}
	l.e.start(0)
	l.all(etcdgate.Open)
	l.e.stop(0)
	l.all(etcdgate.Closed)
	l.stopOne(2)
	l.e.configs[0].Dir = old
	l.e.start(0)
	for m := range 2 {
		l.await("why daemon "+itoa(m)+" stays closed", func() bool { return strings.Contains(l.gate(m).Waits, "etcd-accept") })
	}
	at := l.shows(0)
	r, names := l.accepts(0, at.Etcd, at.Revision)
	if !slices.Contains(names, blockNodeSilent) || !strings.Contains(r.Refused[slices.Index(names, blockNodeSilent)].Reason, l.configs[2].NodeID) {
		t.Fatalf("%+v", r.Refused)
	}
	l.comes(0, etcdgate.Closed)
}
