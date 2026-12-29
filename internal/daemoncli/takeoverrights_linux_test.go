//go:build linux

package daemoncli

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"go.etcd.io/etcd/api/v3/authpb"
	pb "go.etcd.io/etcd/api/v3/etcdserverpb"

	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/recovery/takeover"
)

// etcdWithRoles is a real etcd with a policy and with its access control on: the users daemon and
// controller have what coord.Permissions says, and nobody else but root has anything.
func etcdWithRoles(t *testing.T) (e *etcdMembers, policy int64) {
	t.Helper()
	e = startEtcdMembers(t, 1)
	policy = watchPolicy(t, e)
	e.withRoles(t)
	return e, policy
}

// withRoles turns the access control on. Until then every certificate may do everything.
func (e *etcdMembers) withRoles(t *testing.T) {
	t.Helper()
	server, ctx := e.servers[0].Server, t.Context()
	must := func(_ any, err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	for user, capability := range map[string]coord.Capability{"root": 0, "daemon": coord.Daemon, "controller": coord.Controller} {
		must(server.UserAdd(ctx, &pb.AuthUserAddRequest{Name: user, Options: &authpb.UserAddOptions{NoPassword: true}}))
		must(server.RoleAdd(ctx, &pb.AuthRoleAddRequest{Name: user}))
		must(server.UserGrantRole(ctx, &pb.AuthUserGrantRoleRequest{User: user, Role: user}))
		if user == "root" {
			continue
		}
		permissions, err := coord.Permissions(uuidN(1), capability)
		must(nil, err)
		for _, p := range permissions {
			kind := authpb.READ
			if p.Write {
				kind = authpb.READWRITE
			}
			must(server.AuthStore().RoleGrantPermission(&pb.AuthRoleGrantPermissionRequest{Name: user, Perm: &authpb.Permission{PermType: kind, Key: []byte(p.Start), RangeEnd: []byte(p.End)}}))
		}
	}
	must(server.AuthEnable(ctx, &pb.AuthEnableRequest{}))
}

// rightsConfig is a configuration with the certificates of both users.
func rightsConfig(t *testing.T, e *etcdMembers, endpoint string) Config {
	t.Helper()
	c := Config{AllOriginEtcdEndpoints: []string{endpoint}, AllOriginEtcdCA: e.pki.ca, AllOriginPromises: true, AllOriginTakeover: true, ControlDir: t.TempDir()}
	c.AllOriginEtcdCert, c.AllOriginEtcdKey = e.pki.identity(t, "daemon", false)
	c.AllOriginTakeoverEtcdCert, c.AllOriginTakeoverEtcdKey = e.pki.identity(t, "controller", false)
	return c
}

func firstReserve(policy int64) coord.ReserveRequest {
	return coord.ReserveRequest{Attempt: uuidN(40), Controller: coord.Launch{Node: uuidN(93), Incarnation: uuidN(94)}, Trigger: coord.TriggerSequencer,
		Predecessors: []string{strings.Repeat("a1", 32)}, PolicyRevision: policy, Members: []coord.MemberRevision{{Volume: uuidN(7)}}}
}

// While a command has the controller's rights, the certificate of the daemon can still write nothing, whatever the
// client over it calls itself. The rights outlive the command that brought them, and end with end.
func TestTheControllersRightsAreNotTheDaemons(t *testing.T) {
	e, policy := etcdWithRoles(t)
	c := rightsConfig(t, e, e.endpoints[0])
	opts := defaultServeOptions
	daemon, err := openTakeoverGrants(t.Context(), c, uuidN(1), opts)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = daemon.Close() }()
	rights := takeoverRights(c, uuidN(1), opts.etcdTimeout)
	command, leave := context.WithCancel(t.Context())
	before := e.servers[0].Server.KV().Rev()
	end, err := rights.Begin(command, uuidN(7))
	if err != nil {
		t.Fatal(err)
	}
	leave()

	forged := etcdConfig(c, uuidN(1), opts.etcdTimeout)
	forged.Capability = coord.Controller
	liar, err := coord.NewEtcd(t.Context(), forged)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = liar.Close() }()
	if err := liar.CheckController(t.Context(), uuidN(7)); !errors.Is(err, coord.ErrDenied) {
		t.Errorf("etcd gives the daemon the rights: %v", err)
	}
	if _, err := liar.Reserve(t.Context(), firstReserve(policy)); !errors.Is(err, coord.ErrDenied) {
		t.Errorf("the daemon's certificate reserves: %v", err)
	}
	writesNothing(t, forged)
	if now := e.servers[0].Server.KV().Rev(); now != before {
		t.Fatalf("revision %d, before %d", now, before)
	}

	made, err := rights.Reserve(t.Context(), firstReserve(policy))
	if err != nil {
		t.Fatal(err)
	}
	if a, err := daemon.GetAttempt(t.Context(), uuidN(40)); err != nil || a.Revision != made.Revision {
		t.Fatalf("the daemon reads the attempt: %+v, %v", a, err)
	}
	if err := end(); err != nil {
		t.Fatal(err)
	}
	if _, err := rights.GetAttempt(t.Context(), uuidN(40)); !errors.Is(err, takeover.ErrNoRights) {
		t.Fatal(err)
	}
	if _, err := daemon.GetReservation(t.Context(), uuidN(7)); err != nil {
		t.Fatalf("the daemon's client went with it: %v", err)
	}
}

// writesNothing tries each range of etcd that anybody writes, without the guard of coord.
func writesNothing(t *testing.T, as coord.EtcdConfig) {
	t.Helper()
	bare, err := coord.DialEtcd(t.Context(), as)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = bare.Close() }()
	tried := 0
	for _, capability := range []coord.Capability{coord.Controller, coord.Operator} {
		permissions, err := coord.Permissions(uuidN(1), capability)
		if err != nil {
			t.Fatal(err)
		}
		for _, p := range permissions {
			if !p.Write {
				continue
			}
			key := p.Start
			if p.End != "" {
				key += uuidN(7).String()
			}
			tried++
			if _, err := bare.Put(t.Context(), key, "x"); err == nil || !strings.Contains(err.Error(), "permission denied") {
				t.Errorf("a write of %s: %v", key, err)
			}
		}
	}
	if tried != 6 {
		t.Errorf("%d ranges", tried)
	}
}

// replace puts the pair where the configuration of the controller points.
func replace(t *testing.T, c Config, cert, key string) {
	t.Helper()
	for to, from := range map[string]string{c.AllOriginTakeoverEtcdCert: cert, c.AllOriginTakeoverEtcdKey: key} {
		raw, err := os.ReadFile(from)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(to, raw, 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// A certificate that etcd refuses is a refusal by name, with nothing written. The files are read for each command:
// once the right pair is there, the next one goes on in the same launch.
func TestACertificateThatEtcdRefuses(t *testing.T) {
	e, _ := etcdWithRoles(t)
	proxy := newIcyProxy(t, e.endpoints[0])
	c := rightsConfig(t, e, proxy.endpoint)
	good := rightsFiles{pki: newEtcdPKI(t)}
	goodCert, goodKey := good.copy(t, c.AllOriginTakeoverEtcdCert), good.copy(t, c.AllOriginTakeoverEtcdKey)
	_, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	ours, alien := rightsFiles{pki: e.pki}, rightsFiles{pki: newEtcdPKI(t)}
	rights := takeoverRights(c, uuidN(1), 2*time.Second)
	before := e.servers[0].Server.KV().Rev()
	refused := func(what, name, reason string) {
		t.Helper()
		end, err := rights.Begin(t.Context(), uuidN(7))
		var r *takeover.Refused
		if end != nil || !errors.As(err, &r) || len(r.Lines) != 1 || r.Lines[0].Name != name || !strings.Contains(r.Lines[0].Reason, reason) {
			t.Errorf("%s: %v", what, err)
		}
	}
	for _, x := range []struct {
		what, user   string
		from         rightsFiles
		until        time.Duration
		name, reason string
	}{
		{"a user that etcd does not know", "stranger", ours, time.Hour, takeover.BlockEtcdDenied, "permission denied"},
		{"one that expired", "controller", ours, -time.Hour, takeover.BlockNoClient, "etcd refuses this node's certificate"},
		{"one of another CA", "controller", alien, time.Hour, takeover.BlockNoClient, "etcd refuses this node's certificate"},
		{"one of the daemon's user", "daemon", ours, time.Hour, takeover.BlockNoClient, "another etcd user"},
	} {
		cert, key := x.from.issue(t, "bad", x.user, private, time.Now().Add(x.until))
		replace(t, c, cert, key)
		refused(x.what, x.name, x.reason)
	}
	replace(t, c, goodCert, goodKey)
	proxy.freeze()
	refused("an etcd that does not answer", takeover.BlockEtcdAnswer, "")
	proxy.melt()
	if now := e.servers[0].Server.KV().Rev(); now != before {
		t.Fatalf("revision %d, before %d", now, before)
	}
	end, err := rights.Begin(t.Context(), uuidN(7))
	if err != nil {
		t.Fatal(err)
	}

	// Etcd hangs under an attempt, and is back: the next call has a new connection.
	proxy.freeze()
	if _, err := rights.GetPolicy(t.Context()); !errors.Is(err, coord.ErrUnavailable) {
		t.Fatal(err)
	}
	proxy.melt()
	if _, err := rights.Observe(t.Context(), uuidN(7)); err != nil {
		t.Fatal(err)
	}
	if err := end(); err != nil {
		t.Fatal(err)
	}
}

// Two users can have the same role in etcd, and an etcd without access control refuses nobody. Then the daemon itself could write
// what only a controller may, and every command is refused; once it is put right, the next one goes on.
func TestTheDaemonsUserHasNoRightToWrite(t *testing.T) {
	e, _ := etcdWithRoles(t)
	c := rightsConfig(t, e, e.endpoints[0])
	rights := takeoverRights(c, uuidN(1), 5*time.Second)
	auth := e.servers[0].Server.AuthStore()
	begins := func(what string, may bool) {
		t.Helper()
		end, err := rights.Begin(t.Context(), uuidN(7))
		if may {
			if err != nil {
				t.Fatalf("%s: %v", what, err)
			}
			if err := end(); err != nil {
				t.Fatal(err)
			}
			return
		}
		var r *takeover.Refused
		if !errors.As(err, &r) || len(r.Lines) != 1 || r.Lines[0].Name != takeover.BlockDaemonWrites {
			t.Fatalf("%s: %v", what, err)
		}
	}
	begins("as it should be", true)
	if _, err := auth.UserGrantRole(&pb.AuthUserGrantRoleRequest{User: "daemon", Role: "controller"}); err != nil {
		t.Fatal(err)
	}
	begins("the role of a controller", false)
	if _, err := auth.UserRevokeRole(&pb.AuthUserRevokeRoleRequest{Name: "daemon", Role: "controller"}); err != nil {
		t.Fatal(err)
	}
	begins("without it again", true)
	auth.AuthDisable()
	begins("no access control", false)
}

// Without the keys a command is refused, and nothing is opened.
func TestNoControllersCertificate(t *testing.T) {
	_, err := takeoverRights(Config{}, uuidN(1), time.Second).Begin(t.Context(), uuidN(7))
	var r *takeover.Refused
	if !errors.As(err, &r) || !slices.ContainsFunc(r.Lines, func(l takeover.Line) bool {
		return l.Name == takeover.BlockNoClient && strings.Contains(l.Reason, "has no all_origin_takeover_etcd_cert")
	}) {
		t.Fatal(err)
	}
}
