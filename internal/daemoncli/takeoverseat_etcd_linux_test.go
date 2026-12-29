//go:build linux

package daemoncli

// The proof of T9 around D2 (slice 9f of task ad5): the one transaction of an attempt, with etcd's answer lost or late, with
// etcd killed around it, with the controller killed around it, and with two controllers at it at once.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"

	pb "go.etcd.io/etcd/api/v3/etcdserverpb"
	clientv3 "go.etcd.io/etcd/client/v3"
	"go.etcd.io/etcd/server/v3/embed"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/recovery/takeover"
)

// reservation is the attempt that a call would reserve, nil if the call is not the transaction of D2. The one that only asks
// for the rights writes to the same keys, and no attempt.
func reservation(request any) *coord.Attempt {
	txn, ok := request.(*pb.TxnRequest)
	if !ok {
		return nil
	}
	for _, op := range txn.Success {
		var a coord.Attempt
		if put := op.GetRequestPut(); put != nil && strings.Contains(string(put.Key), "/transitions/") && json.Unmarshal(put.Value, &a) == nil && a.Attempt.Valid() {
			return &a
		}
	}
	return nil
}

// around calls before and after for the first transaction of D2 that comes to etcd, and for no other call. An error of before
// keeps it from etcd, one of after is what the controller hears in place of the answer.
func around(before, after func(ctx context.Context) error) grpc.UnaryServerInterceptor {
	var first sync.Once
	return func(ctx context.Context, request any, _ *grpc.UnaryServerInfo, handle grpc.UnaryHandler) (response any, err error) {
		is := false
		if reservation(request) != nil {
			first.Do(func() { is = true })
		}
		if is && before != nil {
			if err := before(ctx); err != nil {
				return nil, err
			}
		}
		if response, err = handle(ctx, request); is && after != nil {
			if err := after(ctx); err != nil {
				return nil, err
			}
		}
		return response, err
	}
}

// reservedOnce: etcd has exactly one attempt, and its reservation was written once.
func (s *seat) reservedOnce() {
	s.t.Helper()
	prefix := "/homelabfs/v1/clusters/" + uuidN(1).String() + "/"
	attempts, err := s.kv.Get(s.t.Context(), prefix+"transitions/", clientv3.WithPrefix())
	if err != nil {
		s.t.Fatal(err)
	}
	volume, err := s.kv.Get(s.t.Context(), coord.ReservationKey(uuidN(1), uuidN(7)))
	if err != nil {
		s.t.Fatal(err)
	}
	if len(attempts.Kvs) != 1 || attempts.Kvs[0].Version != 1 || len(volume.Kvs) != 1 || volume.Kvs[0].Version != 1 {
		s.t.Fatalf("etcd has %d attempts, and the reservation %+v", len(attempts.Kvs), volume.Kvs)
	}
}

// The controller is killed while its transaction is on the way to etcd, and while the answer is on the way back. Its log is the
// same both times. Etcd has the attempt or not, and the next command says so.
func TestTakeoverControllerKilledAtEtcd(t *testing.T) {
	for _, m := range []int{2, 1} {
		for _, done := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, reserved %t", nameOf(m), done), func(t *testing.T) {
				t.Parallel()
				var s *seat
				kill := func(ctx context.Context) error {
					_ = s.p.victim().cmd.Process.Kill()
					<-ctx.Done() // its connection is gone
					return ctx.Err()
				}
				hears := around(kill, nil)
				if done {
					hears = around(nil, kill)
				}
				s = newSeat(t, seatPlan{m: m, point: nowhere, etcd: hears})
				s.stopOne(0)
				if r, _, err := s.start(m); err != nil && !errors.Is(err, admin.ErrTakeoverUnknown) {
					t.Fatal(r, err)
				}
				s.dies("D2")
				c := s.controller(m)
				if c.State != "NEEDS_OPERATOR(controller-restarted)" || len(c.Stopped) != 0 || (s.reserved(m) == c.Attempt) != done || (s.reserved(m) != "") != done {
					t.Fatalf("%+v; reserved %q", c, s.reserved(m))
				}
				if m == 1 {
					s.noWayOn(c.Attempt)
					return
				}
				s.goesOn(c.Attempt)
			})
		}
	}
}

// The answer to the transaction is lost, or comes too late, or the transaction itself is lost. The controller lives, reads what
// became of it, and goes on with the same attempt. Etcd has it once.
func TestTakeoverEtcdAnswerLost(t *testing.T) {
	lost := func(context.Context) error { return status.Error(codes.Unavailable, "lost by the test") }
	late := func(ctx context.Context) error { <-ctx.Done(); return nil }
	for what, hears := range map[string]func() grpc.UnaryServerInterceptor{
		"the answer is lost": func() grpc.UnaryServerInterceptor { return around(nil, lost) },
		"the answer is late": func() grpc.UnaryServerInterceptor { return around(nil, late) },
		"the ask is lost":    func() grpc.UnaryServerInterceptor { return around(lost, nil) },
		"the ask hangs": func() grpc.UnaryServerInterceptor {
			return around(func(ctx context.Context) error { <-ctx.Done(); return ctx.Err() }, nil)
		},
	} {
		t.Run(what, func(t *testing.T) {
			t.Parallel()
			s := newSeat(t, seatPlan{m: 2, point: nowhere, etcd: hears()})
			s.stopOne(0)
			r, _, err := s.start(2)
			if err != nil {
				t.Fatal(r, err)
			}
			s.atD5(r.Attempt)
			s.reservedOnce()
		})
	}
}

// The controller is killed around the one record that takeover-end writes, for an attempt that waits as etcd takes no
// transaction. The status then has that end or only that of the launch, and the next command gets there either way.
func TestTakeoverEndKilled(t *testing.T) {
	for point, state := range map[string]string{"ask 2 ready": "NEEDS_OPERATOR(controller-restarted)", "ask 2 written": "NEEDS_OPERATOR(ended-by-a-command)"} {
		t.Run(point, func(t *testing.T) {
			t.Parallel()
			var takes atomic.Bool
			s := newSeat(t, seatPlan{m: 2, point: point, etcd: func(ctx context.Context, request any, _ *grpc.UnaryServerInfo, handle grpc.UnaryHandler) (any, error) {
				if reservation(request) != nil && !takes.Load() {
					return nil, status.Error(codes.Unavailable, "not taken by the test")
				}
				return handle(ctx, request)
			}})
			s.stopOne(0)
			attempt := s.begun(2)
			s.comesTo(2, "a wait at D2", func(c *admin.TakeoverController) bool { return c.State == "WAITING("+takeover.BlockEtcdAnswer+")" })
			if r, err := s.ends(2, attempt); !errors.Is(err, admin.ErrTakeoverUnknown) {
				t.Fatal(r, err)
			}
			s.dies(point)
			if c := s.controller(2); c.State != state || c.Attempt != attempt || c.Runs || !c.Over || len(c.Stopped) != 0 {
				t.Fatalf("%+v", c)
			}
			takes.Store(true)
			s.goesOn(attempt)
		})
	}
}

// etcdProcess is what the helper needs to be the member of a test.
type etcdProcess struct{ Name, Dir, Client, Peer, Cert, Key, CA string }

// When an etcd that is a process of its own kills itself, at the transaction of D2.
const (
	etcdBefore = "before" // it has read the request
	etcdBehind = "behind" // it has the transaction on its disk, and nobody has the answer
)

// TestTakeoverEtcdHelper is an etcd over the data of a member of the test.
func TestTakeoverEtcdHelper(t *testing.T) {
	raw := os.Getenv("HOMELABFS_TAKEOVER_ETCD")
	if raw == "" {
		t.Skip("only a helper")
	}
	var p etcdProcess
	if err := json.Unmarshal([]byte(raw), &p); err != nil {
		t.Fatal(err)
	}
	kill := func(context.Context) error { _ = syscall.Kill(os.Getpid(), syscall.SIGKILL); select {} }
	hears := around(kill, nil)
	if os.Args[len(os.Args)-1] == etcdBehind {
		hears = around(nil, kill)
	}
	cfg, err := p.config()
	if err != nil {
		t.Fatal(err)
	}
	cfg.GRPCAdditionalServerOptions = []grpc.ServerOption{grpc.ChainUnaryInterceptor(hears)}
	server, err := embed.StartEtcd(cfg)
	if err != nil {
		t.Fatal(err)
	}
	<-server.Server.ReadyNotify()
	fmt.Println("ready")
	t.Fatal(<-server.Err())
}

func (p etcdProcess) config() (*embed.Config, error) {
	cfg := embed.NewConfig()
	cfg.Name, cfg.Dir, cfg.LogLevel, cfg.Logger, cfg.LogOutputs = p.Name, p.Dir, "fatal", "zap", []string{"stderr"}
	client, err1 := url.Parse(p.Client)
	peer, err2 := url.Parse(p.Peer)
	if err := errors.Join(err1, err2); err != nil {
		return nil, err
	}
	cfg.ListenClientUrls, cfg.ListenPeerUrls = []url.URL{*client}, []url.URL{*peer}
	cfg.AdvertiseClientUrls, cfg.AdvertisePeerUrls = cfg.ListenClientUrls, cfg.ListenPeerUrls
	cfg.InitialCluster = p.Name + "=" + p.Peer
	cfg.ClientTLSInfo.CertFile, cfg.ClientTLSInfo.KeyFile, cfg.ClientTLSInfo.TrustedCAFile, cfg.ClientTLSInfo.ClientCertAuth = p.Cert, p.Key, p.CA, true
	return cfg, nil
}

// etcdAlone lets a process of its own go on with etcd, which ends at the transaction.
func (s *seat) etcdAlone(when string) *exec.Cmd {
	s.t.Helper()
	c := s.e.configs[0]
	raw, err := json.Marshal(etcdProcess{Name: c.Name, Dir: c.Dir, Client: c.ListenClientUrls[0].String(), Peer: c.ListenPeerUrls[0].String(),
		Cert: c.ClientTLSInfo.CertFile, Key: c.ClientTLSInfo.KeyFile, CA: c.ClientTLSInfo.TrustedCAFile})
	if err != nil {
		s.t.Fatal(err)
	}
	s.e.stop(0)
	cmd, said := exec.CommandContext(s.t.Context(), os.Args[0], "-test.run=^TestTakeoverEtcdHelper$", when), &syncBuffer{}
	cmd.Env, cmd.Stdout, cmd.Stderr = append(os.Environ(), "HOMELABFS_TAKEOVER_ETCD="+string(raw)), said, said
	if err := cmd.Start(); err != nil {
		s.t.Fatal(err)
	}
	s.t.Cleanup(func() {
		if cmd.ProcessState == nil {
			_, _ = cmd.Process.Kill(), cmd.Wait()
		}
	})
	eventually(s.t, "etcd in its own process", func() error {
		if !strings.Contains(said.String(), "ready\n") {
			return errors.New(said.String())
		}
		return nil
	})
	return cmd
}

// Etcd is killed with kill -9 right before and right behind the transaction. The attempt waits for it, by that name, and has
// stopped nobody. Once etcd is back the same attempt comes to D5, with one transaction. If the controller at C is killed too
// meanwhile, the next command there gets there.
func TestTakeoverEtcdKilled(t *testing.T) {
	for _, when := range []string{etcdBefore, etcdBehind} {
		for _, both := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, the controller too %t", when, both), func(t *testing.T) {
				t.Parallel()
				s := newSeat(t, seatPlan{m: 2, point: nowhere})
				s.stopOne(0)
				etcd := s.etcdAlone(when)
				r, _, err := s.start(2)
				if err != nil {
					t.Fatal(r, err)
				}
				if _ = etcd.Wait(); etcd.ProcessState.Sys().(syscall.WaitStatus).Signal() != syscall.SIGKILL {
					t.Fatal(etcd.ProcessState)
				}
				c := s.comesTo(2, "a wait for etcd", func(c *admin.TakeoverController) bool { return c.State == "WAITING("+takeover.BlockEtcdAnswer+")" })
				if c.Attempt != r.Attempt || c.Step != "D2" || !c.Runs || c.Over || len(c.Stopped) != 0 || c.Since == "" {
					t.Fatalf("%+v", c)
				}
				if both {
					_ = s.p.victim().cmd.Process.Kill()
					s.dies("etcd is away")
				}
				for _, m := range []int{1, 2} {
					if len(s.answers(m)) != 0 {
						t.Fatalf("daemon %d answered without a reservation that anybody read", m)
					}
				}
				s.e.start(0)
				if !both {
					s.atD5(r.Attempt)
					s.reservedOnce()
					return
				}
				if c := s.controller(2); c.State != "NEEDS_OPERATOR(controller-restarted)" || c.Attempt != r.Attempt || (s.reserved(2) == r.Attempt) != (when == etcdBehind) {
					t.Fatalf("%+v; reserved %q", c, s.reserved(2))
				}
				s.goesOn(r.Attempt)
			})
		}
	}
}

// turns holds the transactions of two controllers until both are at etcd, and lets that of the node first in first.
type turns struct {
	mu         sync.Mutex
	first      string
	here       map[string]bool
	both, done chan struct{}
	once       [2]sync.Once
}

func (x *turns) comes(node string, is bool) (first bool) {
	x.mu.Lock()
	defer x.mu.Unlock()
	if x.here[node] = is; len(x.here) == 2 && !slices.Contains(slices.Collect(maps.Values(x.here)), false) {
		x.once[0].Do(func() { close(x.both) })
	}
	return node == x.first
}

func (x *turns) hears(ctx context.Context, request any, _ *grpc.UnaryServerInfo, handle grpc.UnaryHandler) (any, error) {
	a := reservation(request)
	if a == nil {
		return handle(ctx, request)
	}
	node := a.Controller.Node.String()
	first, wait := x.comes(node, true), []chan struct{}{x.both}
	if !first {
		wait = append(wait, x.done)
	}
	for _, c := range wait {
		select {
		case <-c:
		case <-ctx.Done(): // it asks again
			x.comes(node, false)
			return nil, ctx.Err()
		}
	}
	response, err := handle(ctx, request)
	if first {
		x.once[1].Do(func() { close(x.done) })
	}
	return response, err
}

// Two commands at once, at B and at C, are at the transaction together. One of the two attempts gets the volume and comes to
// D5, and the other one ends and has asked nobody. While the launch lives that has the attempt, nobody replaces it from the
// other node, also not by saying that it is gone.
func TestTakeoverTwoCommandsAtOnce(t *testing.T) {
	for _, wins := range []int{1, 2} {
		t.Run(nameOf(wins)+" wins", func(t *testing.T) {
			t.Parallel()
			x := &turns{here: map[string]bool{}, both: make(chan struct{}), done: make(chan struct{})}
			s := newSeat(t, seatPlan{m: wins, point: nowhere, etcd: x.hears})
			x.mu.Lock()
			x.first = s.configs[wins].NodeID
			x.mu.Unlock()
			s.stopOne(0)
			loses := 3 - wins
			attempts := s.bothStart()
			c := s.comesTo(loses, "the end of the other attempt", func(c *admin.TakeoverController) bool { return c.Over && !c.Runs })
			if c.State != "SUPERSEDED(race-lost)" || c.Attempt != attempts[loses] || len(c.Stopped) != 0 || !strings.Contains(c.Needs, "nobody needs to look") {
				t.Fatalf("%+v", c)
			}
			s.atD5(attempts[wins])
			for _, m := range []int{1, 2} {
				if got := s.answers(m); !slices.Equal(got, []string{attempts[wins]}) {
					t.Fatalf("daemon %d answered %v", m, got)
				}
			}
			s.reservedOnce()
			s.notGone(wins, attempts)
		})
	}
}

// bothStart gives both commands at the same time. One can be refused while the other one looks at the same node, and is given
// again.
func (s *seat) bothStart() (attempts [3]string) {
	s.t.Helper()
	s.t.Run("the commands", func(t *testing.T) {
		for _, m := range []int{1, 2} {
			t.Run(nameOf(m), func(t *testing.T) {
				t.Parallel()
				attempts[m] = s.begun(m)
			})
		}
	})
	return attempts
}

// notGone has the operator say at the other node that the controller at m is gone, while it answers and after its end.
func (s *seat) notGone(m int, attempts [3]string) {
	s.t.Helper()
	other, gone := 3-m, []string{"--supersede", attempts[m], "--node-gone", s.configs[m].NodeID}
	r := s.refused(other, gone...)
	if !slices.Equal(planNamesOf(r.Refused), []string{takeover.BlockControllerUp}) || !strings.HasPrefix(r.Refused[0].Needs, "give the command on that node") {
		s.t.Fatalf("%+v", r)
	}
	if s.reserved(m) != attempts[m] {
		s.t.Fatal("the refused command replaced the attempt")
	}
	_ = s.p.victim().cmd.Process.Kill()
	s.dies("the end of the controller")
	if m == 1 { // also C can do nothing then
		s.noWayOn(attempts[1])
		return
	}
	if r := s.refused(1, gone[:2]...); !slices.Equal(planNamesOf(r.Refused), []string{takeover.BlockOtherNode}) {
		s.t.Fatalf("B, and nobody said that C is gone: %+v", r)
	}
	r, _, err := s.start(1, gone...)
	if err != nil {
		s.t.Fatalf("B, and C is gone: %+v, %v", r, err)
	}
	s.comesTo(1, "D5 at B", func(c *admin.TakeoverController) bool {
		return c.Over && c.State == throughD5 && c.Attempt == r.Attempt
	})
}
