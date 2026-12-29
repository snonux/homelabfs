//go:build linux

package daemoncli

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"go.etcd.io/etcd/api/v3/authpb"
	pb "go.etcd.io/etcd/api/v3/etcdserverpb"

	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/participant"
)

// attemptsAt is a controller's client of the etcd at endpoint, by the certificate of user.
func (p *proof) attemptsAt(user, endpoint string) *coord.Client {
	p.t.Helper()
	cert, key := p.e.pki.identity(p.t, user, false)
	c, err := coord.NewEtcd(p.t.Context(), coord.EtcdConfig{Cluster: uuidN(1), Capability: coord.Controller, Endpoints: []string{endpoint}, CAFile: p.e.pki.ca, CertFile: cert, KeyFile: key,
		DialTimeout: time.Second, RequestTimeout: 300 * time.Millisecond})
	if err != nil {
		p.t.Fatal(err)
	}
	p.t.Cleanup(func() { _ = c.Close() })
	return c
}

// untouched: nobody has stopped anything, and the clients go on.
func (p *proof) untouched(disk [3]string) {
	p.t.Helper()
	for _, m := range []int{1, 2} {
		p.moves(m)
		if now := stepsOnDisk(p.t, p.configs[m]); now != disk[m] {
			p.t.Fatalf("daemon %d wrote %s", m, now)
		}
	}
}

func (p *proof) stepsOnDisks() (out [3]string) {
	for m := range out {
		out[m] = stepsOnDisk(p.t, p.configs[m])
	}
	return out
}

// noWord asks node m for a step for a while, and gets no word that ends the asking.
func (l *lead) noWord(step uint16, m int) {
	l.t.Helper()
	ctx, cancel := context.WithTimeout(l.t.Context(), 1500*time.Millisecond) // the first ask, and one more
	defer cancel()
	if n, err := l.asksIn(ctx, step, m); !errors.Is(err, context.DeadlineExceeded) || l.answer(step, m) != nil {
		l.t.Fatalf("step %d at daemon %d: %+v, %v", step, m, n, err)
	}
}

// Etcd hangs, for the nodes and for the controller. Before the first answer everybody waits, nothing is stopped and
// the clients write on. Behind it the steps go on without etcd.
func TestProofEtcdAway(t *testing.T) {
	t.Parallel()
	e := startEtcdMembers(t, 1)
	proxy := newIcyProxy(t, e.endpoints[0])
	p := newProof(t, e, proxy.endpoint, nil).serve(proofOptions())
	l := p.leadAt(1, p.attemptsAt("daemon", proxy.endpoint))
	if err := l.reserves(60); err != nil {
		t.Fatal(err)
	}
	disk := p.stepsOnDisks()
	proxy.freeze()
	for _, m := range []int{1, 2} {
		l.noWord(participant.StepGate, m)
	}
	p.untouched(disk)
	proxy.melt()
	l.answeredBoth(participant.StepGate)
	proxy.freeze()
	for _, step := range liveSteps[1:] {
		l.answeredBoth(step)
	}
	l.again(2)
	l.judge()
}

// rights turns the access control of etcd on: the user node may read all that a daemon may, but for the attempts.
// It gives what lets node read them too.
func (p *proof) rights() (grant func()) {
	p.t.Helper()
	server, ctx := p.e.servers[0].Server, p.t.Context()
	must := func(_ any, err error) {
		p.t.Helper()
		if err != nil {
			p.t.Fatal(err)
		}
	}
	for _, user := range []string{"root", "node"} {
		must(server.UserAdd(ctx, &pb.AuthUserAddRequest{Name: user, Options: &authpb.UserAddOptions{NoPassword: true}}))
		must(server.RoleAdd(ctx, &pb.AuthRoleAddRequest{Name: user}))
		must(server.UserGrantRole(ctx, &pb.AuthUserGrantRoleRequest{User: user, Role: user}))
	}
	permissions, err := coord.Permissions(uuidN(1), coord.Daemon)
	must(nil, err)
	var late []func()
	for _, r := range permissions {
		give := func() {
			must(server.AuthStore().RoleGrantPermission(&pb.AuthRoleGrantPermissionRequest{Name: "node", Perm: &authpb.Permission{PermType: authpb.READ, Key: []byte(r.Start), RangeEnd: []byte(r.End)}}))
		}
		if strings.HasSuffix(r.Start, "transitions/") {
			late = append(late, give)
			continue
		}
		give()
	}
	if len(late) != 1 {
		p.t.Fatalf("%+v", permissions)
	}
	must(server.AuthEnable(ctx, &pb.AuthEnableRequest{}))
	return late[0]
}

// Etcd denies the nodes the read of the attempt. Nobody says why to the controller, the attempt is held for a
// person, and nothing is stopped. Once they may read, the next attempt goes through.
func TestProofEtcdDenied(t *testing.T) {
	t.Parallel()
	e := startEtcdMembers(t, 1)
	p := newProof(t, e, "", func(s *catchUpCluster) {
		cert, key := e.pki.identity(t, "node", false)
		for m := range s.configs {
			s.set(m, func(c *Config) { c.AllOriginEtcdCert, c.AllOriginEtcdKey = cert, key })
		}
	})
	p.ctl = p.attemptsAt("root", e.endpoints[0])
	grant := p.rights()
	p.serve(proofOptions())
	leads := [3]*lead{}
	disk := p.stepsOnDisks()
	var holder []record.UUID
	for m := 1; m <= 2; m++ { // the first asks its own node first, the other one the other node
		l := p.leadAt(m, nil)
		if err := l.reserves(byte(60+m), holder...); err != nil {
			t.Fatal(err)
		}
		if n, err := l.asks(participant.StepGate, 1); err != nil || n.Action != participant.AskNeedsOperator || n.Problem != "PERSON(refused)" {
			t.Fatalf("%+v, %v", n, err)
		}
		leads[m], holder = l, []record.UUID{l.attempt.Attempt}
	}
	p.untouched(disk)
	grant()
	l := leads[2]
	if err := l.reserves(63, holder...); err != nil {
		t.Fatal(err)
	}
	l.everyStep()
	l.judge()
}

// A controller at C asks for the attempt of B, at every node and for every step, before and behind the answers of
// the real one. It leaves the attempt alone: it is told nothing, stops nothing and closes nothing.
func TestProofAnAskerThatIsNotTheController(t *testing.T) {
	t.Parallel()
	p := newProof(t, startEtcdMembers(t, 1), "", nil).serve(proofOptions())
	l := p.leadAt(1, nil)
	if err := l.reserves(60); err != nil {
		t.Fatal(err)
	}
	wrong := func() {
		t.Helper()
		for _, step := range liveSteps {
			for _, m := range []int{1, 2} {
				other := p.leadAt(2, nil) // its log ends the attempt with the first word
				other.intends(l.attempt)
				if n, err := other.asks(step, m); err != nil || n.Action != participant.AskLeave || n.Refusal.Name() != "PERSON(refused)" || n.Refusal.Detail != "" {
					t.Fatalf("step %d at daemon %d: %+v, %v", step, m, n, err)
				}
			}
		}
	}
	disk := p.stepsOnDisks()
	wrong()
	p.untouched(disk)
	l.everyStep()
	disk = p.stepsOnDisks()
	wrong()
	if disk != p.stepsOnDisks() {
		t.Fatal("the wrong one did something")
	}
	l.again(2)
	l.judge()
}

// C has not got the key. The volume serves, and the steps of B are answered. C offers no session: the asker waits and
// takes that for no answer. C has stopped nothing (its writes may wait all the same, for a slot that B held as it was
// stopped: a stopped origin takes no grant to decline it, part 14). Then C gets the key and starts again. Its new
// launch answers for itself; that the old one ended is for C3 to prove.
func TestProofANodeWithoutTheKey(t *testing.T) {
	t.Parallel()
	p := newProof(t, startEtcdMembers(t, 1), "", func(s *catchUpCluster) {
		s.set(2, func(c *Config) { c.AllOriginTakeover = false })
	}).serve(proofOptions())
	l := p.leadAt(1, nil)
	if err := l.reserves(60); err != nil {
		t.Fatal(err)
	}
	l.noWord(participant.StepGate, 2)
	p.moves(2)
	if n, err := l.asks(participant.StepGate, 1); err != nil || n.Action != participant.AskAnswered {
		t.Fatalf("%+v, %v", n, err)
	}
	l.noWord(participant.StepPromise, 2)
	if r := p.serves[2].node.Replication(); r.Ready() != nil || r.OriginGate() != nil || p.stepsOnDisks()[2] != "" {
		t.Fatalf("C stopped something: %v, %v, %s", r.Ready(), r.OriginGate(), p.stepsOnDisks()[2])
	}

	p.ends()
	p.stopOne(2)
	p.set(2, func(c *Config) { c.AllOriginTakeover = true })
	p.starts(2)
	if n, err := l.asks(participant.StepGate, 2); err != nil || n.Action != participant.AskExclude || n.Refusal.Name() != "OTHER_LAUNCH" {
		t.Fatalf("the launch that is over: %+v, %v", n, err)
	}
	l.intendsAt(2)
	l.everyStep()
	l.judge()
}
