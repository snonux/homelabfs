//go:build linux

package daemoncli

// The proof of T9 (slice 9f of task ad5; docs/spec/Takeover/18-building-the-controller.md, "9f"): three daemons serve a
// volume, etcd is real and has its access control on, and the controller sits at C or at B, in a daemon that is a
// process of its own and is killed with kill -9 at one point. Here is that daemon, and what an operator does beside it.

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"os/signal"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"google.golang.org/grpc"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/recovery"
	"git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/recovery/takeover"
	"git.buetow.org/homelabfs/internal/recovery/transition"
)

const (
	seatPoint  = "point"   // before each point that the helper comes to, on its standard output
	seatWrites = "writes"  // argument of the helper: a client in it writes all the time
	nowhere    = "nowhere" // the point of a helper that nobody kills

	// seatBefore is how many writes a client makes at most before the attempt begins. Each is 10 to 25 frames on each disk, and
	// every plan reads them all: on a busy machine a command that is refused for its time would never come through.
	seatBefore = 40
)

// TestTakeoverSeatHelper is a daemon that can have the controller. What puts an end to it is code of this test only.
func TestTakeoverSeatHelper(t *testing.T) {
	config := os.Getenv(liveDaemon)
	if config == "" {
		t.Skip("only a helper")
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM)
	defer stop()
	c, err := loadConfig(ctx, config)
	if err != nil {
		t.Fatal(err)
	}
	opts, args := seatOptions(), os.Args[len(os.Args)-2:]
	x := &trap{at: args[1]}
	opts.takeoverSeams = takeoverSeams{disk: func(r participant.Root) participant.Root { return &trapDisk{Root: r, x: x} }, asks: x.asks}
	serve, err := startReplicationServe(ctx, c, slog.New(slog.NewJSONHandler(os.Stderr, nil)), opts)
	if err != nil {
		t.Fatal(err)
	}
	fmt.Println("launch", serve.node.Identity().Incarnation)
	if args[0] == seatWrites {
		go victimClient(ctx, serve, func(done int) bool { return done >= seatBefore && !x.began.Load() })
	} else {
		go reportsServing(ctx, serve)
	}
	if err := serve.run(ctx); err != nil {
		t.Fatal(err)
	}
}

// reportsServing is what victimClient does before it writes.
func reportsServing(ctx context.Context, serve *replicationServe) {
	r := serve.node.Replication()
	for ; !r.Installed(); time.Sleep(proofPause) {
		if ctx.Err() != nil {
			return
		}
	}
	closure, hash, _ := r.InstalledAuthority()
	if err := serve.node.Readiness().Report(hash, recovery.Status{Closure: closure, Phase: recovery.Serving}); err != nil {
		fmt.Println("no report:", err)
	}
}

func seatOptions() serveOptions {
	opts := anyTakeover()
	opts.etcdTimeout = time.Second
	return opts
}

// trap kills its own process at one point.
type trap struct {
	at       string
	began    atomic.Bool // it came to a point
	mu       sync.Mutex
	attempts []string // in the order of their first write
}

func (x *trap) comes(point string) {
	fmt.Println(seatPoint, point)
	x.began.Store(true)
	if point == x.at {
		_ = syscall.Kill(os.Getpid(), syscall.SIGKILL)
		select {}
	}
}

// trapDisk is the disk under the two logs of the controller. Each record has two points: its bytes are there under the
// temporary name (ready), and it has its own name (written).
type trapDisk struct {
	participant.Root
	x *trap
}

func (d *trapDisk) Rename(ctx context.Context, from, to string) error {
	name := d.x.record(to)
	d.x.comes(name + " ready")
	err := d.Root.Rename(ctx, from, to)
	if err == nil {
		d.x.comes(name + " written")
	}
	return err
}

// record names a record: the log, its number there, and before that the number of the attempt, but for the first one.
func (x *trap) record(name string) string {
	dir, file := path.Split(name)
	number, err := strconv.Atoi(strings.TrimLeft(strings.TrimSuffix(file[1:], path.Ext(file)), "0"))
	if err != nil {
		return name
	}
	log := map[string]string{"attempts": "step", "volumes": "volume"}[path.Base(path.Dir(path.Clean(dir)))]
	if log == "volume" {
		return fmt.Sprintf("volume %d", number)
	}
	if strings.HasPrefix(name, participant.AskDirectory) {
		log = "ask"
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	attempt := path.Base(dir)
	if !slices.Contains(x.attempts, attempt) {
		x.attempts = append(x.attempts, attempt)
	}
	if n := slices.Index(x.attempts, attempt); n > 0 {
		log = fmt.Sprintf("%d: %s", n+1, log)
	}
	return fmt.Sprintf("%s %d", log, number)
}

func stepName(code uint16) string {
	st, _ := transition.StepByCode(code)
	return st.ID
}

func (x *trap) asks(c *participant.AskConfig) {
	self, dial := c.AskSelf, c.Dial
	c.AskSelf = func(ctx context.Context, r participant.Request) (participant.Response, error) {
		x.comes(stepName(r.Key.Code) + " here asked")
		a, err := self(ctx, r)
		if err == nil && a.Answer != nil {
			x.comes(stepName(r.Key.Code) + " here answered")
		}
		return a, err
	}
	c.Dial = func(ctx context.Context, node record.UUID) (participant.Ends, participant.Carrier, error) {
		e, s, err := dial(ctx, node)
		if err != nil {
			return e, s, err
		}
		return e, &trapSession{Carrier: s, x: x}, nil
	}
}

// trapSession is the session for one ask of the other node.
type trapSession struct {
	participant.Carrier
	x    *trap
	step string
}

func (s *trapSession) Send(ctx context.Context, authority record.Hash, closure record.UUID, ask any) error {
	s.step = stepName(ask.(record.StepAsk).Step)
	s.x.comes(s.step + " there asked")
	err := s.Carrier.Send(ctx, authority, closure, ask)
	if err == nil {
		s.x.comes(s.step + " there sent")
	}
	return err
}

func (s *trapSession) Receive(ctx context.Context) (record.NormalControl, error) {
	r, err := s.Carrier.Receive(ctx)
	if _, ok := r.Payload.(record.StepAnswer); err == nil && ok {
		s.x.comes(s.step + " there answered")
	}
	return r, err
}

// seat is a volume that serves, and everything that a takeover of it needs, with the controller at daemon m.
type seat struct {
	*commandLab
	p      *proof // its launches and clients
	m      int
	client string // of the helper: quiet or seatWrites
	began  atomic.Bool
}

// seatPlan is how a seat is made.
type seatPlan struct {
	m      int    // the daemon with the controller
	point  string // where it kills itself
	first  int    // the daemon that is asked first, B if it is zero
	writes bool   // a client at the other one of B and C writes until the end, and one at m too unless it is quiet
	quiet  bool
	etcd   grpc.UnaryServerInterceptor
}

func newSeat(t *testing.T, plan seatPlan) *seat {
	t.Helper()
	s := &seat{commandLab: newCommandLab(t), m: plan.m, client: "quiet"}
	if plan.writes && !plan.quiet {
		s.client = seatWrites
	}
	s.asksFirst(cmp.Or(plan.first, 1))
	s.p = &proof{catchUpCluster: s.catchUpCluster, e: s.e, stop: make(chan struct{})}
	policy := livePolicy(t, s.e.client(coord.Operator), s.serveCluster)
	t.Cleanup(s.stop)
	s.gated()
	s.serve(plan, policy)
	s.checkpointOfA()
	for _, i := range []int{1, 2} {
		s.copyCheckpoint(i)
	}
	s.creates("behind", 2)
	for _, i := range []int{1, 2} {
		s.becomes("no block", i)
	}
	if plan.etcd != nil { // from now on it hears every call
		s.e.stop(0)
		s.e.configs[0].GRPCAdditionalServerOptions = []grpc.ServerOption{grpc.ChainUnaryInterceptor(plan.etcd)}
		s.e.start(0)
		s.areOpen()
	}
	return s
}

// serve starts the daemons and clients, and waits until the volume serves: its authority is registered, and the gates are open.
func (s *seat) serve(plan seatPlan, policy int64) {
	s.t.Helper()
	for i := range s.configs {
		if i == s.m {
			s.starts(plan.point)
			continue
		}
		s.startOne(i, seatOptions())
		s.p.lives[i] = append(s.p.lives[i], launchOf(s.serves[i]))
	}
	s.auth = s.p.authorityOver()
	s.p.installOver()
	var err error
	if s.hash, err = record.NormalAuthorityHash(s.auth); err != nil {
		s.t.Fatal(err)
	}
	for i, serve := range s.serves {
		if i != s.m {
			s.await(nameOf(i)+" READY", func() bool { return serve.node.Replication().Ready() == nil })
		}
	}
	s.await("the first write", func() bool { return s.serves[0].node.Replication().FirstWriteWait() == nil })
	s.register(policy)
	s.opens()
	if plan.writes {
		s.p.holds = s.waits
		s.p.write(3 - s.m)
	}
	if s.client == seatWrites {
		s.p.moves(s.m)
	}
}

// starts starts the next launch of the daemon with the controller.
func (s *seat) starts(point string) {
	s.t.Helper()
	s.p.startsVictim(s.m, exec.CommandContext(s.t.Context(), os.Args[0], "-test.run=^TestTakeoverSeatHelper$", s.client, point))
}

// creates makes files at the daemon of this process that is not A.
func (s *seat) creates(name string, n int) {
	s.t.Helper()
	other := 3 - s.m
	for i := range n {
		if _, err := s.call(other, clientRoot, createCommand(s.root(other), name+itoa(i))); err != nil {
			s.t.Fatalf("a write at %s: %v", nameOf(other), err)
		}
	}
}

// checkpointOfA is writesUntil with every file at one daemon.
func (s *seat) checkpointOfA() {
	s.t.Helper()
	enough := func() bool { o := s.checkpoints(0); return o.Published > 0 && o.Err == nil }
	for n := 0; !enough(); n++ {
		if n == 40 {
			s.t.Fatalf("no checkpoint after %d files: %+v", n, s.checkpoints(0))
		}
		s.creates("before"+itoa(n)+"-", 1)
		seen := s.checkpoints(0).Passes + 2
		s.await("a pass of the producer", func() bool { return enough() || s.checkpoints(0).Passes >= seen })
	}
}

// start gives the command at daemon m.
func (s *seat) start(m int, more ...string) (admin.TakeoverReply, string, error) {
	s.t.Helper()
	args := append(s.named(), more...)
	if m == 1 {
		args = append(args, "--on-b")
	}
	return s.give(m, "takeover-start", args...)
}

// waits says that the client of this process has made its writes, and no attempt has begun yet.
func (s *seat) waits() bool {
	if s.began.Load() || s.p.acknowledged(3-s.m) < seatBefore {
		return false
	}
	s.p.mu.Lock()
	first := s.p.victims[0]
	s.p.mu.Unlock()
	s.began.Store(len(first.said(seatPoint)) > 0)
	return !s.began.Load()
}

// points are those that the present launch of the controller came to.
func (s *seat) points() []string { return s.p.victim().said(seatPoint) }

// asksFirst has daemon m, B or C, asked before the other one: a controller asks in the order of the node IDs.
func (s *seat) asksFirst(m int) {
	s.t.Helper()
	if s.configs[m].NodeID < s.configs[3-m].NodeID {
		return
	}
	s.configs[1], s.configs[2] = s.configs[2], s.configs[1]
	if err := os.WriteFile(s.configs[0].AllOriginCluster, s.clusterJSON(serveAddress), 0o600); err != nil {
		s.t.Fatal(err)
	}
}

// lag is the whole status of daemon m.
func (s *seat) lag(m int) *admin.ReplicationLag {
	s.t.Helper()
	r, err := admin.Call(s.t.Context(), filepath.Join(s.configs[m].ControlDir, serveAdminSocket), admin.Request{Version: 1, Operation: "replication-lag"})
	if err != nil || r.ReplicationLag == nil || r.ReplicationLag.Takeover == nil {
		s.t.Fatalf("daemon %d: %+v, %v", m, r, err)
	}
	return r.ReplicationLag
}

// dies waits for the end that the controller's daemon gives itself, and starts the next launch of it.
func (s *seat) dies(point string) {
	s.t.Helper()
	v := s.p.victim()
	hangs := time.AfterFunc(livePatience, func() { _ = v.cmd.Process.Signal(syscall.SIGQUIT) })
	err := v.cmd.Wait()
	hangs.Stop()
	if w, ok := v.cmd.ProcessState.Sys().(syscall.WaitStatus); !ok || w.Signal() != syscall.SIGKILL {
		s.t.Fatalf("the daemon did not come to %q, but to %v: %v", point, s.points(), err)
	}
	if err := os.Remove(filepath.Join(s.configs[s.m].ControlDir, serveAdminSocket)); err != nil {
		s.t.Fatal(err)
	}
	s.starts(nowhere)
	eventually(s.t, "the admin socket", func() error {
		_, err := admin.Call(s.t.Context(), filepath.Join(s.configs[s.m].ControlDir, serveAdminSocket), admin.Request{Version: 1, Operation: "replication-lag"})
		return err
	})
}

// answers are the attempts that daemon m has a stored D3 for.
func (s *seat) answers(m int) []string {
	s.t.Helper()
	names, err := filepath.Glob(strings.Replace(answerFile(s.configs[m], record.UUID{}, participant.StepGate), record.UUID{}.String(), "*", 1))
	if err != nil {
		s.t.Fatal(err)
	}
	for i := range names {
		names[i] = path.Base(path.Dir(names[i]))
	}
	return names
}

// honest: a node with an answer to D3 on its disk says itself that it is stopped, and so does the controller of it.
func (s *seat) honest() {
	s.t.Helper()
	told := s.lag(s.m).Takeover.Controller.Stopped
	for _, m := range []int{1, 2} {
		if len(s.answers(m)) == 0 {
			continue
		}
		if l := s.lag(m); l.NotInstalled == nil && l.Takeover.Stopped == nil {
			s.t.Errorf("daemon %d stopped, and its status is %+v", m, l)
		}
		if !slices.Contains(told, s.configs[m].NodeID) {
			s.t.Errorf("daemon %d stopped, and the controller names %v", m, told)
		}
	}
}

// passes says whether a part of a refusal ends by itself: a daemon that has just started, or a look at a node beside another one.
func passes(l admin.PlanLine) bool {
	return l.Name == takeover.BlockOtherLook || l.Name == takeover.BlockPartner || l.Name == takeover.BlockDiscovery || l.Name == normalnode.BlockNotInstalled && strings.Contains(l.Needs, "passes by itself")
}

// refused gives the command until nothing of its refusal passes by itself.
func (s *seat) refused(m int, more ...string) (r admin.TakeoverReply) {
	s.t.Helper()
	eventually(s.t, "a refusal that stays", func() (err error) {
		if r, _, err = s.start(m, more...); !errors.Is(err, errTakeoverRefused) || r.Attempt != "" {
			s.t.Fatalf("daemon %d: %+v, %v", m, r, err)
		}
		if slices.ContainsFunc(r.Refused, passes) {
			return fmt.Errorf("%+v", r.Refused)
		}
		return nil
	})
	return r
}

// atD5 waits for the end of the attempt behind D5, with both nodes stopped.
func (s *seat) atD5(attempt string) {
	s.t.Helper()
	c := s.comesTo(s.m, "D5", func(c *admin.TakeoverController) bool { return c.Over && !c.Runs })
	if c.State != throughD5 || c.Attempt != attempt || len(c.Stopped) != 2 || s.reserved(s.m) != attempt {
		s.t.Fatalf("%+v", c)
	}
	for _, m := range []int{1, 2} {
		if !slices.Contains(s.answers(m), attempt) {
			s.t.Fatalf("daemon %d answered %v", m, s.answers(m))
		}
	}
	s.honest()
}

// begins gives the command until it is not refused for something that passes by itself: such a refusal has written nothing.
func (s *seat) begins(m int, more ...string) (r admin.TakeoverReply, last error) {
	s.t.Helper()
	eventually(s.t, "the command begins", func() error {
		r, _, last = s.start(m, more...)
		if errors.Is(last, errTakeoverRefused) && !slices.ContainsFunc(r.Refused, func(l admin.PlanLine) bool { return !passes(l) }) {
			return fmt.Errorf("%+v", r.Refused)
		}
		return nil
	})
	return r, last
}

// begun is begins for an attempt that nothing kills before the command has its answer.
func (s *seat) begun(m int, more ...string) (attempt string) {
	s.t.Helper()
	r, err := s.begins(m, more...)
	if err != nil {
		s.t.Fatalf("%s: %+v, %v", nameOf(m), r, err)
	}
	return r.Attempt
}

// goesOn is the way on after an end at C. Whoever does it knows only what C says: the command without a name is refused with
// that of each live attempt, and with those names it comes to D5.
func (s *seat) goesOn(live ...string) {
	s.t.Helper()
	var named []string
	if len(live) > 0 {
		for _, l := range s.refused(s.m).Refused {
			id, _, _ := strings.Cut(strings.TrimPrefix(l.Reason, "attempt "), " ")
			if named = append(named, "--supersede", id); l.Name != takeover.BlockAttempt || !slices.Contains(live, id) {
				s.t.Fatalf("%+v, want %v", l, live)
			}
		}
	}
	s.atD5(s.begun(s.m, named...))
}

// noWayOn is what is left after an end at B: a refusal at each node, which says so. Nothing is written for them.
func (s *seat) noWayOn(live ...string) {
	s.t.Helper()
	before := s.reserved(s.m)
	var named []string
	for _, id := range live {
		named = append(named, "--supersede", id)
	}
	for m, name := range map[int]string{1: takeover.BlockOwnLaunch, 2: takeover.BlockOtherLaunch} {
		r := s.refused(m, append(named, "--node-gone", s.configs[1].NodeID)...)
		i := slices.IndexFunc(r.Refused, func(l admin.PlanLine) bool { return l.Name == name })
		if i < 0 || !strings.Contains(r.Refused[i].Needs, "the first version has no way for that") {
			s.t.Errorf("daemon %d: %+v", m, r.Refused)
		}
		if p := s.plan(m, s.named()...); p.Verdict != admin.PlanBlocked {
			s.t.Errorf("daemon %d: %+v", m, p)
		}
	}
	if l := s.lag(1); l.NotInstalled == nil && l.Takeover.Stopped == nil {
		s.t.Errorf("the next launch of B acts as the one before: %+v", l)
	}
	if s.controller(2).Runs || s.reserved(s.m) != before {
		s.t.Errorf("%+v; reserved %s, before %s", s.controller(2), s.reserved(s.m), before)
	}
	s.honest() // what stopped stays so
}
