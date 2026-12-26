//go:build linux

package daemoncli

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/testport"
	"go.etcd.io/etcd/client/pkg/v3/transport"
	"go.etcd.io/etcd/server/v3/embed"
)

// etcdMembers is a real etcd of a few members in this process; each can be
// stopped and started again over its data.
type etcdMembers struct {
	t         *testing.T
	pki       *etcdPKI
	configs   []*embed.Config
	servers   []*embed.Etcd
	endpoints []string
}

func startEtcdMembers(t *testing.T, n int) *etcdMembers {
	t.Helper()
	e := &etcdMembers{t: t, pki: newEtcdPKI(t), servers: make([]*embed.Etcd, n)}
	cert, key := e.pki.identity(t, "server", true)
	var peers []string
	for i := range n {
		cfg := embed.NewConfig()
		cfg.Name, cfg.Dir = "m"+itoa(i), t.TempDir()
		cfg.LogLevel, cfg.Logger, cfg.LogOutputs = "fatal", "zap", []string{"stderr"}
		cfg.ListenClientUrls = []url.URL{{Scheme: "https", Host: "127.0.0.1:" + itoa(testport.Reserve(t))}}
		cfg.ListenPeerUrls = []url.URL{{Scheme: "http", Host: "127.0.0.1:" + itoa(testport.Reserve(t))}}
		cfg.AdvertiseClientUrls, cfg.AdvertisePeerUrls = cfg.ListenClientUrls, cfg.ListenPeerUrls
		cfg.ClientTLSInfo = transport.TLSInfo{CertFile: cert, KeyFile: key, TrustedCAFile: e.pki.ca, ClientCertAuth: true, MinVersion: tls.VersionTLS13}
		e.configs, e.endpoints = append(e.configs, cfg), append(e.endpoints, cfg.ListenClientUrls[0].String())
		peers = append(peers, cfg.Name+"="+cfg.ListenPeerUrls[0].String())
	}
	for _, cfg := range e.configs {
		cfg.InitialCluster = strings.Join(peers, ",")
	}
	t.Cleanup(func() {
		for i := range e.servers {
			e.stop(i)
		}
	})
	all := make([]int, n)
	for i := range all {
		all[i] = i
	}
	e.start(all...)
	return e
}

// start starts members together: none is ready before a majority runs.
func (e *etcdMembers) start(members ...int) {
	e.t.Helper()
	for _, i := range members {
		server, err := embed.StartEtcd(e.configs[i])
		if err != nil {
			e.t.Fatal(err)
		}
		e.servers[i] = server
	}
	for _, i := range members {
		select {
		case <-e.servers[i].Server.ReadyNotify():
		case <-time.After(30 * time.Second):
			e.t.Fatalf("etcd member %d is not ready", i)
		}
	}
}

func (e *etcdMembers) stop(i int) {
	if e.servers[i] != nil {
		e.servers[i].Close()
		e.servers[i] = nil
	}
}

func (e *etcdMembers) client(capability coord.Capability) *coord.Client {
	e.t.Helper()
	ca, cert, key := e.pki.client(e.t)
	c, err := coord.NewEtcd(e.t.Context(), coord.EtcdConfig{Cluster: uuidN(1), Capability: capability, Endpoints: e.endpoints, CAFile: ca, CertFile: cert, KeyFile: key,
		DialTimeout: 5 * time.Second, RequestTimeout: 5 * time.Second})
	if err != nil {
		e.t.Fatal(err)
	}
	e.t.Cleanup(func() { _ = c.Close() })
	return c
}

// icyProxy forwards to one endpoint. Frozen, it keeps its connections and takes
// new ones, but no byte passes: what a stopped process or a lost packet path
// looks like.
type icyProxy struct {
	endpoint string
	mu       sync.Mutex
	thaw     chan struct{} // closed while bytes pass
}

func newIcyProxy(t *testing.T, to string) *icyProxy {
	t.Helper()
	u, err := url.Parse(to)
	if err != nil {
		t.Fatal(err)
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	p := &icyProxy{endpoint: "https://" + l.Addr().String(), thaw: make(chan struct{})}
	close(p.thaw)
	var wg sync.WaitGroup
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(func() { cancel(); _ = l.Close(); wg.Wait() })
	wg.Go(func() {
		for {
			in, err := l.Accept()
			if err != nil {
				return
			}
			out, err := net.Dial("tcp", u.Host)
			if err != nil {
				_ = in.Close()
				continue
			}
			stop := context.AfterFunc(ctx, func() { _ = in.Close(); _ = out.Close() })
			for _, way := range [][2]net.Conn{{in, out}, {out, in}} {
				wg.Go(func() {
					defer stop()
					p.copy(ctx, way[1], way[0])
					_ = in.Close()
					_ = out.Close()
				})
			}
		}
	})
	return p
}

func (p *icyProxy) copy(ctx context.Context, to io.Writer, from io.Reader) {
	b := make([]byte, 16<<10)
	for {
		n, err := from.Read(b)
		p.mu.Lock()
		thaw := p.thaw
		p.mu.Unlock()
		select {
		case <-thaw:
		case <-ctx.Done():
			return
		}
		if _, werr := to.Write(b[:n]); err != nil || werr != nil {
			return
		}
	}
}

func (p *icyProxy) freeze() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.thaw = make(chan struct{})
}

func (p *icyProxy) melt() {
	p.mu.Lock()
	defer p.mu.Unlock()
	close(p.thaw)
}

// watchedOptions keep noGrants for the promise floor, so that an authority is
// installed whatever etcd does.
func watchedOptions() serveOptions {
	opts := retentionServeOptions
	opts.etcdTimeout, opts.etcdWatch = 500*time.Millisecond, 20*time.Millisecond
	return opts
}

func watched(e *etcdMembers, endpoints ...string) func(*Config) {
	ca, cert, key := e.pki.client(e.t)
	return func(c *Config) {
		c.AllOriginEtcdEndpoints, c.AllOriginEtcdCA, c.AllOriginEtcdCert, c.AllOriginEtcdKey = endpoints, ca, cert, key
		c.AllOriginEtcdWatch = true
	}
}

func (s *catchUpCluster) set(m int, set func(*Config)) {
	s.t.Helper()
	set(&s.configs[m])
	writeAllOrigin(s.t, configName(s.configs[m]), s.configs[m])
}

// watchedDaemon runs daemon 0 alone with the watch on endpoints.
func watchedDaemon(t *testing.T, e *etcdMembers, opts serveOptions, endpoints ...string) *catchUpCluster {
	t.Helper()
	s := newCatchUpCluster(t)
	s.set(0, watched(e, endpoints...))
	s.startOne(0, opts)
	t.Cleanup(func() { s.stopOne(0) })
	return s
}

func (s *catchUpCluster) etcd(m int) admin.EtcdWatch {
	s.t.Helper()
	r, err := s.lagOf(m)
	if err != nil || r.ReplicationLag == nil || r.ReplicationLag.Etcd == nil {
		s.t.Fatalf("daemon %d: %+v %v", m, r, err)
	}
	return *r.ReplicationLag.Etcd
}

func (s *catchUpCluster) awaitEtcd(m int, state string) admin.EtcdWatch {
	s.t.Helper()
	s.await("etcd "+state, func() bool { return s.etcd(m).State == state })
	return s.etcd(m)
}

// watchLines are the messages that daemon m's watch logged.
func (s *catchUpCluster) watchLines(m int) (out []string) {
	s.t.Helper()
	for line := range strings.Lines(s.logs[m].String()) {
		var l struct{ Msg, State, Authority string }
		if err := json.Unmarshal([]byte(line), &l); err != nil {
			s.t.Fatal(err)
		}
		if strings.HasPrefix(l.Msg, "etcd watch") {
			out = append(out, l.State+l.Authority)
		}
	}
	return out
}

// saidOnly requires that daemon m's watch logged want, in this order, and nothing else.
//
// The watch sets its state under its lock and logs the line after it (etcdWatch.setState and
// setAuthority), so a test that has just seen a state over the admin socket may be a moment
// ahead of the line. So the lines that are there must be the first of want at any time, a
// line too many or another one fails at once, and the rest is waited for.
func (s *catchUpCluster) saidOnly(m int, want ...string) {
	s.t.Helper()
	s.await(fmt.Sprintf("the lines %v of daemon %d's watch", want, m), func() bool {
		got := s.watchLines(m)
		if len(got) > len(want) || !slices.Equal(got, want[:len(got)]) {
			s.t.Fatalf("daemon %d logged %v, want %v:\n%s", m, got, want, s.logs[m].String())
		}
		return len(got) == len(want)
	})
}

// awaitLastLine waits until the last line of daemon m's watch is the one of state, which the
// test has seen over the admin socket: the line comes after the state. The test then looks at
// all the lines as before.
func (s *catchUpCluster) awaitLastLine(m int, state string) {
	s.t.Helper()
	s.await("the line "+state+" of the watch", func() bool {
		got := s.watchLines(m)
		return len(got) > 0 && got[len(got)-1] == state
	})
}

// A real etcd that is stopped and started again over its data.
func TestEtcdWatchStoppedAndBack(t *testing.T) {
	e := startEtcdMembers(t, 1)
	s := watchedDaemon(t, e, watchedOptions(), e.endpoints...)
	s.awaitEtcd(0, etcdAnswers)
	s.saidOnly(0)
	e.stop(0)
	gone := s.awaitEtcd(0, etcdNoAnswer)
	time.Sleep(1500 * time.Millisecond) // several rounds
	if now := s.etcd(0); now.Since != gone.Since || now.State != etcdNoAnswer {
		t.Fatalf("since moved: %+v, then %+v", gone, now)
	}
	s.saidOnly(0, etcdNoAnswer)
	e.start(0)
	s.awaitEtcd(0, etcdAnswers)
	s.awaitLastLine(0, etcdAnswers)
	// A member that starts may answer for itself before there is a leader.
	if got := strings.Join(s.watchLines(0), " "); got != "NO_ANSWER ANSWERS" && got != "NO_ANSWER NO_QUORUM ANSWERS" {
		t.Fatalf("logged %s", got)
	}
}

// An etcd that keeps its connections and says nothing, and then goes on.
func TestEtcdWatchFrozenAndBack(t *testing.T) {
	e := startEtcdMembers(t, 1)
	p := newIcyProxy(t, e.endpoints[0])
	s := watchedDaemon(t, e, watchedOptions(), p.endpoint)
	s.awaitEtcd(0, etcdAnswers)
	p.freeze()
	s.awaitEtcd(0, etcdNoAnswer)
	p.melt()
	s.awaitEtcd(0, etcdAnswers)
	s.saidOnly(0, etcdNoAnswer, etcdAnswers)
}

// Three members: one that hangs is no loss, two that are gone are the quorum.
func TestEtcdWatchQuorumLost(t *testing.T) {
	e := startEtcdMembers(t, 3)
	p := newIcyProxy(t, e.endpoints[0])
	s := watchedDaemon(t, e, watchedOptions(), p.endpoint, e.endpoints[1], e.endpoints[2])
	s.awaitEtcd(0, etcdAnswers)
	slow := e.witness(watchedOptions().etcdTimeout, e.endpoints[1], e.endpoints[2])
	p.freeze()
	time.Sleep(3 * time.Second)
	if late := slow(); late == 0 {
		s.saidOnly(0)
	} else {
		// The two members that nothing holds did not answer a read with a quorum in the
		// watch's time either: the machine, not the frozen one.
		t.Logf("%d reads of the members that are not frozen ended without an answer", late)
		s.awaitLastLine(0, etcdAnswers)
		if err := onlyTrueLosses(s.watchLines(0), late); err != nil {
			t.Fatalf("daemon 0: %v:\n%s", err, s.logs[0].String())
		}
	}
	p.melt()
	e.stop(1)
	e.stop(2)
	s.awaitEtcd(0, etcdNoQuorum)
	e.start(1)
	s.awaitEtcd(0, etcdAnswers)
	s.awaitLastLine(0, etcdAnswers)
	if got := s.watchLines(0); got[len(got)-1] != etcdAnswers {
		t.Fatalf("logged %v", got)
	}
}

// witness reads with a quorum from endpoints, with the watch's time for a call and one read
// after another, until the returned function is called; that returns how many reads ended
// without an answer. With members that nothing holds it is the test's own proof that etcd
// could not be read in that time on this machine.
func (e *etcdMembers) witness(timeout time.Duration, endpoints ...string) (late func() int) {
	e.t.Helper()
	ca, cert, key := e.pki.client(e.t)
	c, err := coord.NewEtcd(e.t.Context(), coord.EtcdConfig{Cluster: uuidN(1), Capability: coord.Daemon, Endpoints: endpoints, CAFile: ca, CertFile: cert, KeyFile: key,
		DialTimeout: timeout, RequestTimeout: timeout})
	if err != nil {
		e.t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(e.t.Context())
	done, lost := make(chan struct{}), 0
	go func() {
		defer close(done)
		for ctx.Err() == nil {
			if _, err := c.Observe(ctx, uuidN(7)); err != nil && ctx.Err() == nil {
				lost++
			}
			select {
			case <-ctx.Done():
			case <-time.After(20 * time.Millisecond):
			}
		}
	}()
	stop := sync.OnceFunc(func() { cancel(); <-done; _ = c.Close() })
	e.t.Cleanup(stop)
	return func() int { stop(); return lost }
}

// onlyTrueLosses requires of the lines of a watch whose etcd lost one member of three that
// they are whole pairs of NO_QUORUM and ANSWERS and not more pairs than late, the reads of
// the test's witness that had no answer. No NO_ANSWER and no other line passes, and without
// a late read no line at all.
func onlyTrueLosses(lines []string, late int) error {
	if len(lines)%2 != 0 || len(lines)/2 > late {
		return fmt.Errorf("logged %v with %d late reads of the witness", lines, late)
	}
	for i, l := range lines {
		if want := []string{etcdNoQuorum, etcdAnswers}[i%2]; l != want {
			return fmt.Errorf("logged %v, line %d is not %s", lines, i, want)
		}
	}
	return nil
}

// What onlyTrueLosses lets pass and what not.
func TestOnlyTrueLosses(t *testing.T) {
	pair := []string{etcdNoQuorum, etcdAnswers}
	for _, c := range []struct {
		lines []string
		late  int
		ok    bool
	}{
		{nil, 0, true}, {nil, 3, true}, {pair, 1, true}, {slices.Concat(pair, pair), 2, true},
		{pair, 0, false}, {slices.Concat(pair, pair), 1, false}, {[]string{etcdNoQuorum}, 1, false},
		{[]string{etcdNoAnswer, etcdAnswers}, 5, false}, {[]string{etcdAnswers, etcdNoQuorum}, 5, false},
		{[]string{etcdNoQuorum, etcdNoAnswer}, 5, false}, {slices.Concat(pair, []string{authorityOther, etcdAnswers}), 5, false},
	} {
		if err := onlyTrueLosses(c.lines, c.late); (err == nil) != c.ok {
			t.Errorf("%v with %d late reads: %v", c.lines, c.late, err)
		}
	}
}

// activate makes etcd name authority for the volume, as a controller would.
func activate(t *testing.T, ctl *coord.Client, attempt byte, revision int64, authority record.Hash) {
	t.Helper()
	ctx := t.Context()
	v := uuidN(7)
	req := coord.ReserveRequest{Attempt: uuidN(attempt), Controller: coord.Launch{Node: uuidN(90), Incarnation: uuidN(91)}, Trigger: coord.TriggerSequencer,
		Predecessors: []string{strings.Repeat("a1", 32)}, PolicyRevision: revision}
	act := coord.ActivateRequest{Attempt: uuidN(attempt), Authority: hexHash(authority), Manifest: strings.Repeat("c3", 32),
		Sequencer: coord.Launch{Node: uuidN(90), Incarnation: uuidN(92)}, Partner: coord.Launch{Node: uuidN(93), Incarnation: uuidN(94)}}
	member, activation := coord.MemberRevision{Volume: v}, coord.MemberRevision{Volume: v}
	if o, err := ctl.Observe(ctx, v); err != nil {
		t.Fatal(err)
	} else if o.Grant != nil {
		member.Revision, activation.Revision = o.Grant.Revision, o.Activation.Revision
	}
	if r, err := ctl.GetReservation(ctx, v); err == nil {
		req.Supersedes = []fsapi.UUID{r.Reservation.Attempt}
	}
	req.Members, act.Activations = []coord.MemberRevision{member}, []coord.MemberRevision{activation}
	if _, err := ctl.Reserve(ctx, req); err != nil {
		t.Fatal(err)
	}
	if _, err := ctl.Activate(ctx, act); err != nil {
		t.Fatal(err)
	}
}

func watchPolicy(t *testing.T, e *etcdMembers) int64 {
	t.Helper()
	address := []netip.Addr{netip.MustParseAddr("192.0.2.2")}
	p := coord.Policy{Format: 1, Mode: coord.Normal, Registry: cluster.Config{Cluster: uuidN(1), Revision: 1, Nodes: []cluster.Node{
		{ID: uuidN(90), Admission: cluster.Admitted, Addresses: address},
		{ID: uuidN(93), Admission: cluster.Admitted, Addresses: []netip.Addr{netip.MustParseAddr("192.0.2.3")}},
		{ID: uuidN(95), Admission: cluster.Admitted, Addresses: []netip.Addr{netip.MustParseAddr("192.0.2.4")}},
	}, Volumes: []cluster.Volume{{ID: uuidN(7), History: cluster.History{Generation: uuidN(11), Configuration: uuidN(15), Epoch: 1, CoordinatorTerm: 1},
		Members: []cluster.Member{{Node: uuidN(90), Role: cluster.Primary}, {Node: uuidN(93), Role: cluster.Sync}, {Node: uuidN(95), Role: cluster.Async}}}}}}
	snapshot, err := e.client(coord.Operator).PutPolicy(t.Context(), 0, p)
	if err != nil {
		t.Fatal(err)
	}
	return snapshot.Revision
}

// Three daemons write and read. Etcd names another authority, then hangs: each
// daemon says so once, and every write goes on as before.
func TestEtcdWatchChangesNoWrite(t *testing.T) {
	e := startEtcdMembers(t, 1)
	revision := watchPolicy(t, e)
	p := newIcyProxy(t, e.endpoints[0])
	s := newClientCluster(t)
	for m := range s.configs {
		s.set(m, watched(e, p.endpoint))
	}
	s.run(watchedOptions())
	root, n := s.root(1), 0
	write := func() {
		t.Helper()
		for _, m := range []int{1, 2} { // A takes no client calls yet
			n++
			s.must(m, createCommand(root, "f"+itoa(n)))
		}
	}
	awaitAll := func(what string, is func(admin.EtcdWatch) bool) {
		t.Helper()
		for m := range s.configs {
			s.await(what, func() bool { return is(s.etcd(m)) })
		}
	}
	awaitAll("no authority in etcd", func(w admin.EtcdWatch) bool { return w.Authority == authorityNone })
	write()
	other := record.Hash{0xb2}
	activate(t, e.client(coord.Controller), 40, revision, other)
	awaitAll("another authority", func(w admin.EtcdWatch) bool {
		return w.Authority == authorityOther && w.Named == hexHash(other) && w.Epoch == 2
	})
	write()
	p.freeze()
	awaitAll("no answer", func(w admin.EtcdWatch) bool { return w.State == etcdNoAnswer && w.Authority == authorityOther })
	for range 3 {
		write()
	}
	for m := range s.configs {
		s.saidOnly(m, authorityOther, etcdNoAnswer)
		if err := s.serves[m].node.Replication().Ready(); err != nil {
			t.Errorf("daemon %d: %v", m, err)
		}
	}
	p.melt()
	awaitAll("an answer", func(w admin.EtcdWatch) bool { return w.State == etcdAnswers })
	_, hash, _ := s.serves[0].node.Replication().InstalledAuthority()
	activate(t, e.client(coord.Controller), 41, revision, hash)
	awaitAll("a grant beyond its own authority", func(w admin.EtcdWatch) bool { return w.Authority == authorityAllocation && w.Epoch == 3 })
	write()
}

// The daemon ends while a call of the watch hangs that would last a minute, and
// until then the admin socket answers.
func TestEtcdWatchEndDuringACall(t *testing.T) {
	e := startEtcdMembers(t, 1)
	p := newIcyProxy(t, e.endpoints[0])
	opts := watchedOptions()
	opts.etcdTimeout = time.Minute
	s := watchedDaemon(t, e, opts, p.endpoint)
	s.awaitEtcd(0, etcdAnswers)
	p.freeze()
	// A call hangs once Checked stands still. An answer from before the freeze can be noted late.
	checked, since := s.etcd(0).Checked, time.Now()
	for end := since.Add(30 * time.Second); time.Since(since) < 1400*time.Millisecond; time.Sleep(20 * time.Millisecond) {
		now := s.etcd(0)
		if now.State != etcdAnswers || time.Now().After(end) {
			t.Fatalf("no call hangs: checked %s, then %+v", checked, now)
		}
		if now.Checked != checked {
			checked, since = now.Checked, time.Now()
		}
	}
	began := time.Now()
	s.stopOne(0)
	if took := time.Since(began); took > 10*time.Second {
		t.Fatalf("the end took %v", took)
	}
	s.saidOnly(0)
}

// With the etcd keys but without the watch's own there is no watch, nothing in
// replication-lag, and an etcd that is gone is not mentioned.
func TestEtcdWatchKeyAbsent(t *testing.T) {
	e := startEtcdMembers(t, 1)
	s := newCatchUpCluster(t)
	s.set(0, func(c *Config) { watched(e, e.endpoints...)(c); c.AllOriginEtcdWatch = false })
	s.startOne(0, watchedOptions())
	t.Cleanup(func() { s.stopOne(0) })
	if s.serves[0].watch != nil {
		t.Fatal("a watch without its key")
	}
	if r, err := s.lagOf(0); err == nil || r.ReplicationLag != nil {
		t.Fatalf("without an authority: %+v %v", r, err)
	}
	soloAuthority(t, s.serveCluster, 0)
	s.await("an authority", func() bool { return s.serves[0].node.Replication().Installed() })
	e.stop(0)
	time.Sleep(1500 * time.Millisecond)
	r, err := s.lagOf(0)
	if err != nil || r.ReplicationLag == nil || r.ReplicationLag.Etcd != nil {
		t.Fatalf("%+v %v", r, err)
	}
	if strings.Contains(s.logs[0].String(), "etcd") {
		t.Fatal(s.logs[0].String())
	}
}
