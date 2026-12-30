//go:build linux

package daemoncli

// Attacks of the independent review of T13 at real daemons with a real etcd (docs/reviews/REVIEW-ad5-t13.md).

import (
	"testing"
	"time"

	"go.etcd.io/etcd/api/v3/authpb"
	pb "go.etcd.io/etcd/api/v3/etcdserverpb"

	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/recovery/etcdgate"
)

// newGateLab3 is newGateLab over an etcd of three members; each daemon reaches each of them over a proxy of its own.
func newGateLab3(t *testing.T) (*gateLab, [3][3]*icyProxy) {
	t.Helper()
	e := startEtcdMembers(t, 3)
	var ways [3][3]*icyProxy
	l := &gateLab{}
	for m := range ways {
		for k := range ways[m] {
			ways[m][k] = newIcyProxy(t, e.endpoints[k])
		}
		l.proxies[m] = ways[m][0]
	}
	l.proof = newProof(t, e, "", func(s *catchUpCluster) {
		daemon, daemonKey := e.pki.identity(t, "daemon", false)
		control, controlKey := e.pki.identity(t, "controller", false)
		for m := range s.configs {
			s.set(m, func(c *Config) {
				c.AllOriginEtcdEndpoints = []string{ways[m][0].endpoint, ways[m][1].endpoint, ways[m][2].endpoint}
				c.AllOriginEtcdCert, c.AllOriginEtcdKey = daemon, daemonKey
				c.AllOriginTakeoverEtcdCert, c.AllOriginTakeoverEtcdKey = control, controlKey
				c.AllOriginEtcdGate = true
			})
		}
	})
	l.open()
	for k := 1; k < 3; k++ { // withRoles gives the rights at member 0 alone, past the log of etcd
		for name, capability := range map[string]coord.Capability{"daemon": coord.Daemon, "controller": coord.Controller} {
			permissions, err := coord.Permissions(uuidN(1), capability)
			if err != nil {
				t.Fatal(err)
			}
			for _, p := range permissions {
				kind := authpb.READ
				if p.Write {
					kind = authpb.READWRITE
				}
				if _, err := e.servers[k].Server.AuthStore().RoleGrantPermission(&pb.AuthRoleGrantPermissionRequest{Name: name, Perm: &authpb.Permission{PermType: kind, Key: []byte(p.Start), RangeEnd: []byte(p.End)}}); err != nil {
					t.Fatal(err)
				}
			}
		}
	}
	return l, ways
}

// An etcd is updated member by member, then loses one for good, then the way of every daemon to another one hangs without a word. Two of
// three are a quorum all the time: whatever closes opens again, and stays open while nothing changes.
func TestReviewT13RollingRestartOfEtcd(t *testing.T) {
	l, ways := newGateLab3(t)
	settle := func(what string) {
		t.Helper()
		for m := range l.serves {
			from := time.Now()
			waits := map[string]int{}
			for l.gate(m).State != etcdgate.Open {
				if w := l.gate(m).Waits; time.Since(from) < 25*time.Second {
					waits[w]++
					time.Sleep(20 * time.Millisecond)
					continue
				}
				t.Fatalf("%s: daemon %d stays closed: %v", what, m, waits)
			}
			t.Logf("%s: daemon %d is open after %v", what, m, time.Since(from))
		}
		l.moves(1)
		l.moves(2)
		before := [3]uint64{}
		for m := range before {
			before[m] = l.gate(m).Closings
		}
		time.Sleep(2 * time.Second)
		for m := range before {
			if s := l.gate(m); s.State != etcdgate.Open || s.Closings != before[m] {
				t.Errorf("%s: daemon %d does not stay open: %d closings before, now %+v", what, m, before[m], s)
			}
		}
	}
	for k := range 3 {
		l.e.stop(k)
		settle("member " + itoa(k) + " is away")
		l.e.start(k)
		settle("member " + itoa(k) + " is back")
	}
	for m := range ways {
		ways[m][1].freeze()
	}
	settle("the way to member 1 hangs")
	for m := range ways {
		ways[m][1].melt()
	}
	settle("all is well")
	l.kept()
}

// The way to etcd hangs under an open gate: no refusal and no end of the connection. The gate closes within the time of one read, one
// pause and what the daemon needs beside it.
func TestReviewT13HangingWayClosesInTime(t *testing.T) {
	l := newGateLab(t).open()
	for range 3 {
		l.comes(2, etcdgate.Open)
		from := time.Now()
		l.proxies[2].freeze()
		for l.gate(2).State == etcdgate.Open {
			time.Sleep(time.Millisecond)
		}
		took := time.Since(from)
		l.proxies[2].melt()
		if most := proofOptions().etcdTimeout + proofOptions().tick + time.Second; took > most {
			t.Errorf("the gate closed after %v, at most %v", took, most)
		} else {
			t.Logf("closed after %v", took)
		}
	}
	l.comes(2, etcdgate.Open)
	l.kept()
}

// C restarts, once while etcd is there and once in an outage. The gates of A and B open again. C does not serve after it, for a
// reason of its own that is older than the gate: it is the same without the key.
func TestReviewT13RestartOfC(t *testing.T) {
	refusal := func(s *catchUpCluster) string {
		time.Sleep(3 * time.Second)
		_, err := s.call(2, clientRoot, createCommand(s.root(1), "later"))
		if err == nil {
			t.Error("C serves after a restart: look at its gate here")
			return ""
		}
		return err.Error()
	}
	e := startEtcdMembers(t, 1)
	p := newProof(t, e, "", nil).serve(proofOptions())
	p.stopOne(2)
	p.starts(2)
	want := refusal(p.catchUpCluster)
	for name, away := range map[string]bool{"etcd is there": false, "in an outage": true} {
		t.Run(name, func(t *testing.T) {
			l := newGateLab(t).open()
			if away {
				l.e.stop(0)
				l.all(etcdgate.Closed)
			}
			l.stopOne(2)
			l.starts(2)
			if away {
				time.Sleep(time.Second)
				l.e.start(0)
			}
			l.comes(0, etcdgate.Open)
			l.comes(1, etcdgate.Open)
			l.moves(1)
			if got := refusal(l.catchUpCluster); got != want {
				t.Errorf("with the gate %q, without it %q", got, want)
			}
			if s := l.gate(2); s.State != etcdgate.Unconfirmed || s.Waits == "" {
				t.Errorf("%+v", s)
			}
			l.kept()
		})
	}
}
