//go:build linux

package daemoncli

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/journal/record"
	"go.etcd.io/etcd/api/v3/authpb"
	pb "go.etcd.io/etcd/api/v3/etcdserverpb"
)

// Review of ad5 T1 (REVIEW-ad5-t1.md on ad5-review-t1): attacks with a real etcd. A test whose
// name ends in Limit states how it is; it is red once its finding is cured.

// reviewWatch is a watch with real clients of e, whose rounds the test runs itself.
func reviewWatch(e *etcdMembers, timeout time.Duration, endpoints ...string) (*etcdWatch, *syncBuffer) {
	e.t.Helper()
	ca, cert, key := e.pki.client(e.t)
	config := coord.EtcdConfig{Cluster: uuidN(1), Capability: coord.Daemon, Endpoints: endpoints, CAFile: ca, CertFile: cert, KeyFile: key, DialTimeout: timeout, RequestTimeout: timeout, Quiet: true}
	w, log := watchOf(&scriptedEtcd{}, len(endpoints))
	w.open = func(ctx context.Context) (etcdReader, error) { return coord.NewEtcd(ctx, config) }
	var err error
	if w.client, err = w.open(e.t.Context()); err != nil {
		e.t.Fatal(err)
	}
	e.t.Cleanup(func() { _ = w.close() })
	return w, log
}

// until runs rounds until the watch is in state.
func until(t *testing.T, w *etcdWatch, state string) {
	t.Helper()
	for end := time.Now().Add(20 * time.Second); ; {
		w.round(t.Context())
		if s := w.observed(); s.State == state {
			return
		} else if time.Now().After(end) {
			t.Fatalf("want %s: %+v", state, s)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// Etcd with its access control on and a user that may only read: the watch works, and etcd's
// revision does not move. Without the right to the activations it says UNREADABLE, not ANSWERS.
func TestReviewAd5T1OnlyReads(t *testing.T) {
	e := startEtcdMembers(t, 1)
	server := e.servers[0].Server
	ctx := t.Context()
	must := func(_ any, err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	for _, user := range []string{"root", "daemon"} {
		must(server.UserAdd(ctx, &pb.AuthUserAddRequest{Name: user, Options: &authpb.UserAddOptions{NoPassword: true}}))
		must(server.RoleAdd(ctx, &pb.AuthRoleAddRequest{Name: user}))
		must(server.UserGrantRole(ctx, &pb.AuthUserGrantRoleRequest{User: user, Role: user}))
	}
	permissions, err := coord.Permissions(uuidN(1), coord.Daemon)
	if err != nil {
		t.Fatal(err)
	}
	grant := func(p coord.Permission) {
		t.Helper()
		if p.Write {
			t.Fatalf("a daemon may write %s", p.Start)
		}
		must(server.AuthStore().RoleGrantPermission(&pb.AuthRoleGrantPermissionRequest{Name: "daemon", Perm: &authpb.Permission{PermType: authpb.READ, Key: []byte(p.Start), RangeEnd: []byte(p.End)}}))
	}
	var late []coord.Permission
	for _, p := range permissions {
		if strings.HasSuffix(p.Start, "activations/") {
			late = append(late, p)
			continue
		}
		grant(p)
	}
	must(server.AuthEnable(ctx, &pb.AuthEnableRequest{}))
	w, log := reviewWatch(e, 2*time.Second, e.endpoints...)
	w.round(ctx)
	if s := w.observed(); s.State != etcdUnreadable || s.Authority != etcdUnknown || len(late) != 1 {
		t.Fatalf("without the right to read the activations: %+v", s)
	}
	grant(late[0])
	w.round(ctx)
	before := server.KV().Rev()
	index := server.AppliedIndex()
	for range 50 {
		w.round(ctx)
	}
	if s := w.observed(); s.State != etcdAnswers || s.Authority != authorityNone {
		t.Fatalf("with the rights of a daemon: %+v", s)
	}
	if after := server.KV().Rev(); after != before || server.AppliedIndex() != index {
		t.Fatalf("the watch wrote: revision %d, then %d; index %d, then %d", before, after, index, server.AppliedIndex())
	}
	if lines(log) != 2 {
		t.Fatalf("logged\n%s", log.String())
	}
}

// Another, empty etcd behind the same endpoint, with a certificate of the same CA. Before, etcd
// named the installed authority. The log tells both: another cluster, and the authority gone.
func TestReviewAd5T1AnotherEtcd(t *testing.T) {
	e := startEtcdMembers(t, 1)
	revision := watchPolicy(t, e)
	activate(t, e.client(coord.Controller), 40, revision, record.Hash{0xa})
	w, log := reviewWatch(e, 500*time.Millisecond, e.endpoints...)
	w.installed = func() (record.NormalVolume, record.Hash, bool) { // what etcd has allocated
		o, err := e.client(coord.Daemon).Observe(t.Context(), uuidN(7))
		if err != nil || o.Grant == nil {
			t.Fatal(err)
		}
		h := o.Grant.Grant.History
		w.installed = func() (record.NormalVolume, record.Hash, bool) {
			return record.NormalVolume{Volume: uuidN(7), Configuration: h.Configuration, Epoch: h.Epoch}, record.Hash{0xa}, true
		}
		return w.installed()
	}
	w.round(t.Context())
	if s := w.observed(); s.Authority != authoritySame {
		t.Fatalf("%+v", s)
	}
	id := e.servers[0].Server.Cluster().ID()
	e.stop(0)
	e.configs[0].Dir, e.configs[0].InitialClusterToken = t.TempDir(), "another"
	e.start(0)
	if e.servers[0].Server.Cluster().ID() == id {
		t.Fatal("the same cluster")
	}
	until(t, w, etcdAnswers)
	w.round(t.Context())
	s := w.observed()
	t.Logf("%+v\n%s", s, log.String())
	if s.State != etcdAnswers || s.Authority != authorityNone ||
		strings.Count(log.String(), "another etcd cluster") != 1 || strings.Count(log.String(), "lost data") != 1 {
		t.Fatal("the change is not told once")
	}
}

// Two endpoints that lead to two etcds, as after a member was set up anew on its own. Each
// answers with its own quorum. One names another authority, the other none.
func TestReviewAd5T1TwoEtcdsLimit(t *testing.T) {
	one, two := startEtcdMembers(t, 1), startEtcdMembers(t, 1)
	two.stop(0) // with the certificates of the first
	two.configs[0].ClientTLSInfo, two.configs[0].InitialClusterToken, two.configs[0].Dir = one.configs[0].ClientTLSInfo, "another", t.TempDir()
	two.start(0)
	revision := watchPolicy(t, one)
	activate(t, one.client(coord.Controller), 40, revision, record.Hash{0xb})
	w, log := reviewWatch(one, 2*time.Second, one.endpoints[0], two.endpoints[0])
	time.Sleep(200 * time.Millisecond)
	const rounds = 40
	seen := map[string]int{}
	for range rounds {
		w.round(t.Context())
		s := w.observed()
		seen[s.State+" "+s.Authority]++
	}
	t.Logf("%v, %d lines in %d rounds", seen, lines(log), rounds)
	if seen["ANSWERS OTHER"] == 0 || seen["ANSWERS NONE"] == 0 || lines(log) < rounds/2 || strings.Count(log.String(), "another etcd cluster") != 1 {
		t.Fatal("two etcds are told apart, or the log is quieter; correct the review")
	}
}

// One of three members hangs again and again. That is no loss: every round must answer.
func TestReviewAd5T1HangingMinority(t *testing.T) {
	e := startEtcdMembers(t, 3)
	var proxies []*icyProxy
	var endpoints []string
	for _, to := range e.endpoints {
		p := newIcyProxy(t, to)
		proxies, endpoints = append(proxies, p), append(endpoints, p.endpoint)
	}
	w, log := reviewWatch(e, 300*time.Millisecond, endpoints...)
	until(t, w, etcdAnswers)
	time.Sleep(300 * time.Millisecond) // the others are connected too
	bad := 0
	for n := range 30 {
		p := proxies[n%3]
		p.freeze()
		for range 3 {
			w.round(t.Context())
			if s := w.observed(); s.State != etcdAnswers {
				bad++
			}
		}
		p.melt()
		time.Sleep(20 * time.Millisecond)
	}
	if bad != 0 {
		t.Errorf("%d of 90 rounds did not answer, and two of three members were there:\n%s", bad, log.String())
	}
}

// The member that is left of three never makes the watch say ANSWERS, however often it asks.
func TestReviewAd5T1LoneMember(t *testing.T) {
	e := startEtcdMembers(t, 3)
	w, _ := reviewWatch(e, 200*time.Millisecond, e.endpoints...)
	until(t, w, etcdAnswers)
	read := w.observed().AuthorityRead
	time.Sleep(1100 * time.Millisecond)
	e.stop(1)
	e.stop(2)
	until(t, w, etcdNoQuorum)
	for range 25 {
		w.round(t.Context())
		if s := w.observed(); s.State == etcdAnswers || s.AuthorityRead != read && s.AuthorityRead > s.Since {
			t.Fatalf("%+v", s)
		}
	}
}

// Etcd's own alarms: with NOSPACE it takes no write, with CORRUPT its data is in doubt.
func TestReviewAd5T1AlarmsLimit(t *testing.T) {
	for _, alarm := range []pb.AlarmType{pb.AlarmType_NOSPACE, pb.AlarmType_CORRUPT} {
		t.Run(alarm.String(), func(t *testing.T) {
			e := startEtcdMembers(t, 1)
			w, log := reviewWatch(e, 500*time.Millisecond, e.endpoints...)
			w.round(t.Context())
			server := e.servers[0].Server
			if _, err := server.Alarm(t.Context(), &pb.AlarmRequest{Action: pb.AlarmRequest_ACTIVATE, Alarm: alarm, MemberID: uint64(server.MemberID())}); err != nil {
				t.Fatal(err)
			}
			_, put := server.Put(t.Context(), &pb.PutRequest{Key: []byte("a"), Value: []byte("b")})
			w.round(t.Context())
			t.Logf("%s %s; a write: %v; %d lines", w.observed().State, w.observed().Authority, put, lines(log))
			if put == nil {
				t.Fatal("etcd takes writes")
			}
			if s := w.observed(); s.State != etcdAnswers {
				t.Fatal("an alarm is told now; correct the review")
			}
		})
	}
}

// What an etcd that is gone, has another CA, or refuses the certificate puts into the log.
func TestReviewAd5T1WhatTheLogShows(t *testing.T) {
	e := startEtcdMembers(t, 1)
	stranger := newEtcdPKI(t)
	ca, cert, key := stranger.client(t)
	_, mine, mineKey := e.pki.client(t)
	// Etcd does answer where it listens; a busy machine needs longer than 500 ms for it, and
	// the timeout would then be a second reason, with a line of its own. Each round takes all of
	// its time, so the cases run side by side.
	for name, c := range map[string]struct {
		endpoint, ca, cert, key string
		wait                    time.Duration
	}{
		"nobody listens":       {closedEndpoint(t), e.pki.ca, mine, mineKey, 500 * time.Millisecond},
		"another CA":           {e.endpoints[0], ca, cert, key, 3 * time.Second},
		"a foreign client":     {e.endpoints[0], e.pki.ca, cert, key, 3 * time.Second},
		"a name in the config": {"https://etcd.invalid:2379", e.pki.ca, mine, mineKey, 500 * time.Millisecond},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			config := coord.EtcdConfig{Cluster: uuidN(1), Capability: coord.Daemon, Endpoints: []string{c.endpoint}, CAFile: c.ca, CertFile: c.cert, KeyFile: c.key,
				DialTimeout: c.wait, RequestTimeout: c.wait, Quiet: true}
			w, log := watchOf(&scriptedEtcd{}, 1)
			w.open = func(ctx context.Context) (etcdReader, error) { return coord.NewEtcd(ctx, config) }
			var err error
			if w.client, err = w.open(t.Context()); err != nil {
				t.Fatal(err)
			}
			for range 3 {
				w.round(t.Context())
			}
			if err := w.close(); err != nil {
				t.Error(err)
			}
			text := log.String()
			t.Logf("%s\n%s", w.observed().State, text)
			raw, err := os.ReadFile(c.key)
			if err != nil {
				t.Fatal(err)
			}
			for _, secret := range append(strings.Split(strings.TrimSpace(string(raw)), "\n")[1:2], "BEGIN", "PRIVATE", c.key, c.cert, c.ca) {
				if strings.Contains(text, secret) {
					t.Errorf("the log has %q", secret)
				}
			}
			t.Logf("the endpoint is in the log: %v", strings.Contains(text, strings.TrimPrefix(c.endpoint, "https://")))
			if lines(log) != 1 {
				t.Errorf("%d lines in 3 rounds", lines(log))
			}
		})
	}
}

// A record of another volume, of another cluster and one with a foreign field lie under this
// volume's key. None may count as an answer.
func TestReviewAd5T1ForeignRecords(t *testing.T) {
	e := startEtcdMembers(t, 1)
	revision := watchPolicy(t, e)
	activate(t, e.client(coord.Controller), 40, revision, record.Hash{0xa})
	server := e.servers[0].Server
	prefix := "/homelabfs/v1/clusters/" + uuidN(1).String() + "/"
	for _, tree := range []string{"activations/", "grants/"} {
		key := []byte(prefix + tree + uuidN(7).String())
		r, err := server.Range(t.Context(), &pb.RangeRequest{Key: key})
		if err != nil || len(r.Kvs) != 1 {
			t.Fatalf("%v %v", r, err)
		}
		good := r.Kvs[0].Value
		put := func(value []byte) {
			t.Helper()
			if _, err := server.Put(t.Context(), &pb.PutRequest{Key: key, Value: value}); err != nil {
				t.Fatal(err)
			}
		}
		for name, change := range map[string]func(map[string]any){
			"another volume":  func(m map[string]any) { m["Volume"] = uuidN(8) },
			"another cluster": func(m map[string]any) { m["Cluster"] = uuidN(9) },
			"a later format":  func(m map[string]any) { m["Format"] = 2 },
			"a foreign field": func(m map[string]any) { m["More"] = strings.Repeat("secret", 200) },
		} {
			t.Run(tree+name, func(t *testing.T) {
				var m map[string]any
				if err := json.Unmarshal(good, &m); err != nil {
					t.Fatal(err)
				}
				size := len(m)
				change(m)
				if name != "a foreign field" && len(m) != size {
					t.Fatalf("no such field: %s", good)
				}
				bad, err := json.Marshal(m)
				if err != nil {
					t.Fatal(err)
				}
				put(bad)
				w, log := reviewWatch(e, 2*time.Second, e.endpoints...)
				w.round(t.Context())
				if s := w.observed(); s.State != etcdUnreadable || s.Authority != etcdUnknown || s.Named != "" {
					t.Errorf("%+v", s)
				}
				if text := log.String(); len(text) > 700 {
					t.Errorf("a line of %d bytes: %s", len(text), text)
				}
				put(good)
			})
		}
	}
}

// The daemon ends while the watch waits in a handshake that nobody answers, after rounds that
// opened its client anew, and its close reports no error (stopOne checks it).
func TestReviewAd5T1EndDuringAHandshake(t *testing.T) {
	e := startEtcdMembers(t, 1)
	p := newIcyProxy(t, e.endpoints[0])
	opts := watchedOptions()
	opts.etcdTimeout = time.Second // with 100 ms a slow answer from before the freeze was an outage in the log
	before := goroutines()
	s := watchedDaemon(t, e, opts, p.endpoint)
	s.awaitEtcd(0, etcdAnswers)
	p.freeze()
	s.awaitEtcd(0, etcdNoAnswer)
	time.Sleep(5 * time.Second) // two more rounds of two calls each
	began := time.Now()
	s.stopOne(0)
	if took := time.Since(began); took > 5*time.Second {
		t.Errorf("the end took %v", took)
	}
	s.saidOnly(0, etcdNoAnswer)
	p.melt()
	time.Sleep(200 * time.Millisecond)
	for _, g := range newGoroutines(before, 0) {
		if strings.Contains(g, "etcdWatch") || strings.Contains(g, "clientv3") {
			t.Errorf("left behind:\n%s", g)
		}
	}
}

// The spec says of a refused certificate: "looks like NO_ANSWER; the log has the error". With the
// daemon's own times (5 s), does the one line tell it from an etcd that is down?
func TestReviewAd5T1RefusedCertificateIsTold(t *testing.T) {
	e := startEtcdMembers(t, 1)
	_, cert, key := newEtcdPKI(t).client(t)
	config := coord.EtcdConfig{Cluster: uuidN(1), Capability: coord.Daemon, Endpoints: e.endpoints, CAFile: e.pki.ca, CertFile: cert, KeyFile: key,
		DialTimeout: defaultServeOptions.etcdTimeout, RequestTimeout: defaultServeOptions.etcdTimeout, Quiet: true}
	w, log := watchOf(&scriptedEtcd{}, 1)
	w.open = func(ctx context.Context) (etcdReader, error) { return coord.NewEtcd(ctx, config) }
	var err error
	if w.client, err = w.open(t.Context()); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = w.close() }()
	w.round(t.Context())
	t.Logf("%s\n%s", w.observed().State, log.String())
	if text := log.String(); !strings.Contains(text, "certificate") && !strings.Contains(text, "tls") && !strings.Contains(text, "handshake") {
		t.Error("the log does not have the error")
	}
}
