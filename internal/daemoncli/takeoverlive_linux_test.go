//go:build linux

package daemoncli

// The takeover steps at real daemons (T6 slice 6j-4, task ad5): a process of its own for each, by the code of the
// command and with its own times, real files, a real etcd that names the controller, and real sessions.

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/recovery"
	"git.buetow.org/homelabfs/internal/recovery/fence"
	"git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/recovery/transition"
	"git.buetow.org/homelabfs/internal/transport"
)

const liveDaemon, livePatience = "HOMELABFS_TAKEOVER_LIVE", 5 * time.Minute // the latter for what has to come

// TestTakeoverLiveHelper is the daemon of these tests: what the command does with its arguments.
func TestTakeoverLiveHelper(t *testing.T) {
	config := os.Getenv(liveDaemon)
	if config == "" {
		t.Skip("only a helper")
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM)
	defer stop()
	if err := Run(ctx, []string{"replication-serve", "--config", config}, os.Stdout, os.Stderr); err != nil {
		t.Fatal(err)
	}
}

// process is a daemon that runs.
type process struct {
	cmd *exec.Cmd
	log *syncBuffer
}

// up starts daemon m of s as a process.
func up(t *testing.T, s *serveCluster, m int) *process {
	t.Helper()
	bin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return run(t, s.configs[m], exec.CommandContext(t.Context(), bin, "-test.run=^TestTakeoverLiveHelper$"))
}

func run(t *testing.T, c Config, cmd *exec.Cmd) *process {
	t.Helper()
	p := &process{cmd: cmd, log: &syncBuffer{}}
	p.cmd.Env = append(os.Environ(), liveDaemon+"="+configName(c))
	p.cmd.Stdout, p.cmd.Stderr = p.log, p.log
	if err := p.cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if p.cmd.ProcessState == nil {
			_, _ = p.cmd.Process.Kill(), p.cmd.Wait()
		}
		if t.Failed() {
			t.Logf("daemon %s:\n%s", c.NodeID, p.log.String())
		}
	})
	return p
}

// kill9 is a crash. The next start removes the socket that it leaves (docs/spec/Administration.md).
func (p *process) kill9(t *testing.T, c Config) {
	t.Helper()
	if err := p.cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = p.cmd.Wait()
	if _, err := os.Lstat(filepath.Join(c.ControlDir, serveAdminSocket)); err != nil {
		t.Fatal(err)
	}
}

// ends is a clean end.
func (p *process) ends(t *testing.T) {
	t.Helper()
	if err := p.cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	if err := p.cmd.Wait(); err != nil {
		t.Fatal(err)
	}
}

func eventually(t *testing.T, what string, is func() error) {
	t.Helper()
	var err error
	for end := time.Now().Add(livePatience); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if err = is(); err == nil {
			return
		}
	}
	t.Fatalf("%s: %v", what, err)
}

// controller is the asker of one attempt.
type controller struct {
	t        *testing.T
	s        *serveCluster
	me       record.Launch
	peer     *transport.Endpoint
	auth     record.NormalAuthority
	hash     record.Hash
	attempt  coord.Attempt
	asks     byte
	selected *record.NormalRef // the certificate that a promise lists, nil for one that nobody has
}

func nodeOf(t *testing.T, c Config) fsapi.UUID {
	t.Helper()
	id, err := fsapi.ParseUUID(c.NodeID)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func newController(t *testing.T, s *serveCluster, m int) *controller {
	t.Helper()
	c := &controller{t: t, s: s, me: record.Launch{Node: nodeOf(t, s.configs[m]), Incarnation: uuidN(77)}}
	c.peer = newAsker(t, s, m, c.me.Incarnation)
	return c
}

// session opens one with daemon m, as soon as that takes it, and waits for the admin socket, which comes a moment
// after the transport.
func (c *controller) session(m int) (s *transport.TakeoverSession, launch record.Launch) {
	c.t.Helper()
	at := netip.AddrPortFrom(netip.MustParseAddr(serveAddress(m)), uint16(c.s.configs[m].AllOriginPort))
	eventually(c.t, "a session", func() (err error) {
		s, err = c.peer.DialTakeover(c.t.Context(), nodeOf(c.t, c.s.configs[m]), at)
		return err
	})
	eventually(c.t, "the admin socket", func() error {
		_, err := admin.Call(c.t.Context(), filepath.Join(c.s.configs[m].ControlDir, serveAdminSocket), admin.Request{Version: 1, Operation: "replication-lag"})
		return err
	})
	i := s.Info()
	return s, record.Launch{Node: i.Peer, Incarnation: i.Incarnation}
}

// authorize gives daemon 0, which runs as launch, an authority in which it is A beside two nodes that are not
// there, and waits until it is installed.
func (c *controller) authorize(launch record.Launch) {
	c.t.Helper()
	other := []record.Launch{{Node: nodeOf(c.t, c.s.configs[1]), Incarnation: uuidN(41)}, {Node: nodeOf(c.t, c.s.configs[2]), Incarnation: uuidN(42)}}
	ids := sortedIDs(launch.Node, other[0].Node, other[1].Node)
	c.over(record.NormalAuthority{Cluster: uuidN(1), Registry: uuidN(10), RegistryRevision: 1, RecoveryGeneration: uuidN(11), Closure: uuidN(12), ManifestVersion: 1, Admitted: ids,
		Volumes:   []record.NormalVolume{{Volume: uuidN(7), Generation: uuidN(14), Configuration: uuidN(15), Epoch: 1, Replicas: ids}},
		Sequencer: launch, OwnerPartner: other[0], FenceLineage: []record.Hash{{1}}})
	if err := normalnode.InstallAuthorityFile(c.s.configs[0].AllOriginAuthority, c.auth); err != nil {
		c.t.Fatal(err)
	}
	eventually(c.t, "installed", func() error {
		if h := notInstalled(c.t, c.s.configs[0]); h != nil {
			return fmt.Errorf("%+v", h)
		}
		return nil
	})
}

func (c *controller) over(auth record.NormalAuthority) {
	c.t.Helper()
	hash, err := record.NormalAuthorityHash(auth)
	if err != nil {
		c.t.Fatal(err)
	}
	c.auth, c.hash = auth, hash
}

// livePolicy is watchPolicy for the nodes of s.
func livePolicy(t *testing.T, ctl *coord.Client, s *serveCluster) int64 {
	t.Helper()
	return livePolicyAt(t, ctl, s, serveAddress)
}

// livePolicyAt is livePolicy for nodes at other addresses.
func livePolicyAt(t *testing.T, ctl *coord.Client, s *serveCluster, address func(int) string) int64 {
	t.Helper()
	p := coord.Policy{Format: 1, Mode: coord.Normal, Registry: cluster.Config{Cluster: uuidN(1), Revision: 1,
		Volumes: []cluster.Volume{{ID: uuidN(7), History: cluster.History{Generation: uuidN(11), Configuration: uuidN(15), Epoch: 1, CoordinatorTerm: 1}}}}}
	for m, role := range []cluster.Role{cluster.Primary, cluster.Sync, cluster.Async} {
		id := nodeOf(t, s.configs[m])
		p.Registry.Nodes = append(p.Registry.Nodes, cluster.Node{ID: id, Admission: cluster.Admitted, Addresses: []netip.Addr{netip.MustParseAddr(address(m))}})
		p.Registry.Volumes[0].Members = append(p.Registry.Volumes[0].Members, cluster.Member{Node: id, Role: role})
	}
	for m := 3; m < len(s.configs); m++ { // admitted, without a copy
		p.Registry.Nodes = append(p.Registry.Nodes, cluster.Node{ID: nodeOf(t, s.configs[m]), Admission: cluster.Admitted, Addresses: []netip.Addr{netip.MustParseAddr(address(m))}})
	}
	snapshot, err := ctl.PutPolicy(t.Context(), 0, p)
	if err != nil {
		t.Fatal(err)
	}
	return snapshot.Revision
}

// reserve makes c the controller of an attempt over its authority in etcd.
func (c *controller) reserve(e *etcdMembers, revision int64, attempt byte) {
	c.t.Helper()
	r, err := e.client(coord.Controller).Reserve(c.t.Context(), coord.ReserveRequest{Attempt: uuidN(attempt), Controller: coord.Launch{Node: c.me.Node, Incarnation: c.me.Incarnation},
		Trigger: coord.TriggerSequencer, Members: []coord.MemberRevision{{Volume: uuidN(7)}}, Predecessors: []string{hexHash(c.hash)}, PolicyRevision: revision})
	if err != nil {
		c.t.Fatal(err)
	}
	c.attempt = r.Attempt
}

// request is step to the launch to, with the promise of the attempt where the step has one.
func (c *controller) request(step uint16, to record.Launch) participant.Request {
	c.t.Helper()
	closes := participant.Close{Predecessor: c.hash}
	if step == participant.StepPromise || step == participant.StepRights {
		h, v := c.attempt.Reserved[0].History, c.auth.Volumes[0]
		p := record.TransitionPromise{Transition: c.attempt.Attempt, PredecessorAuthority: c.hash, RegistryRevision: c.auth.RegistryRevision, Epoch: h.Epoch, Term: h.CoordinatorTerm,
			Exclusions: []record.NormalRef{{Stream: record.OriginStream{Cluster: c.auth.Cluster, Volume: v.Volume, Generation: v.Generation, Configuration: v.Configuration, Epoch: v.Epoch, Origin: c.auth.Sequencer.Node, Journal: uuidN(6)},
				Sequence: 1, Creator: record.Launch{Node: c.auth.Sequencer.Node, Incarnation: uuidN(30)}, Kind: record.NormalCloseKind, SHA256: record.Hash{2}}}}
		if c.selected != nil {
			p.Exclusions = []record.NormalRef{*c.selected}
		}
		raw, err := record.EncodeTransitionPromise(p)
		if err != nil {
			c.t.Fatal(err)
		}
		closes.Promise = raw
	}
	return participant.Request{Cluster: uuidN(1), Key: transition.Key{Attempt: c.attempt.Attempt, Code: step, Instance: to.Node}, To: to, Trigger: transition.Trigger(c.attempt.Trigger), Closes: []participant.Close{closes}}
}

func (c *controller) ask(r participant.Request) record.StepAsk {
	c.asks++
	out := record.StepAsk{Ask: uuidN(c.asks), Attempt: r.Key.Attempt, Step: r.Key.Code, To: r.To, Trigger: uint8(r.Trigger)}
	for _, x := range r.Closes {
		out.Closes = append(out.Closes, record.StepClose{Predecessor: x.Predecessor, Promise: x.Promise})
	}
	return out
}

// says sends r until it has a reply that is not to wait: an answer, which it checks as a controller does, or
// the name of a refusal.
func (c *controller) says(s *transport.TakeoverSession, r participant.Request) (answer []byte, refusal string) {
	c.t.Helper()
	i := s.Info()
	eventually(c.t, fmt.Sprintf("a reply to step %d", r.Key.Code), func() error {
		reply, err := askOn(c.t.Context(), s, c.me, c.auth.Closure, c.ask(r))
		if err != nil {
			c.t.Fatal(err)
		}
		if a, ok := reply.(record.StepAnswer); ok {
			answer = a.Answer
			return nil
		}
		no := reply.(record.StepRefusal)
		if no.Verdict == record.StepBusy || no.Verdict == record.StepNotYet {
			return fmt.Errorf("%s: %s", no.Name(), no.Detail)
		}
		refusal = no.Name()
		return nil
	})
	if refusal != "" {
		return nil, refusal
	}
	a, _, err := participant.ReadResponse(r, participant.Response{Answer: answer, By: record.Launch{Node: i.Peer, Incarnation: i.Incarnation}})
	if errors.Is(err, participant.ErrHandedOn) { // a stored D3 or D4 of the launch before
		return answer, ""
	}
	if err != nil || len(a.Results) != 1 || a.Results[0].Outcome != participant.Done {
		c.t.Fatalf("step %d: %+v, %v", r.Key.Code, a, err)
	}
	return answer, ""
}

var liveSteps = []uint16{participant.StepGate, participant.StepPreserve, participant.StepPromise, participant.StepRights}

// where a daemon is killed
const (
	killedSent     = "sent"     // the ask is on its way
	killedDisk     = "disk"     // the first thing of the step is on the disk
	killedAnswered = "answered" // the controller has the answer
)

// steps is what the steps have on the disk of c, by name and size.
func stepsOnDisk(t *testing.T, c Config) string {
	t.Helper()
	var out strings.Builder
	for _, name := range listing(t, c.ControlDir) {
		if strings.HasPrefix(name, participant.Directory) || strings.Contains(name, "promise") {
			out.WriteString(name + "\n")
		}
	}
	return out.String()
}

// A daemon is killed with kill -9 at each step. The next launch of it gives the very bytes that the controller
// had, or says that it is another launch, and that only if there was no answer. It does not serve beside an
// answer, and it does all that is left of the attempt; the end of the daemon and one more start change nothing.
func TestKilledAtEachStep(t *testing.T) {
	for k, step := range liveSteps {
		t.Run(fmt.Sprint(step), func(t *testing.T) {
			t.Parallel()
			for _, point := range []string{killedSent, killedDisk, killedAnswered} {
				killedAt(t, k, point)
			}
		})
	}
}

func killedAt(t *testing.T, k int, point string) {
	t.Helper()
	e, s := startEtcdMembers(t, 1), newServeCluster(t)
	takeoverKeys(t, e.pki, e.endpoints...)(&s.configs[0])
	writeAllOrigin(t, configName(s.configs[0]), s.configs[0])
	revision := livePolicy(t, e.client(coord.Operator), s)
	daemon, c := up(t, s, 0), newController(t, s, 1)
	session, first := c.session(0)
	c.authorize(first)
	c.reserve(e, revision, 60)
	had := map[uint16][]byte{}
	for _, step := range liveSteps[:k] {
		had[step] = c.answered(session, c.request(step, first))
	}

	last := c.request(liveSteps[k], first)
	if before := stepsOnDisk(t, s.configs[0]); point == killedAnswered {
		had[liveSteps[k]] = c.answered(session, last)
	} else {
		if err := session.Send(t.Context(), c.hash, c.auth.Closure, c.ask(last)); err != nil {
			t.Fatal(err)
		}
		if point == killedDisk {
			eventually(t, "the step is on the disk", func() error {
				if stepsOnDisk(t, s.configs[0]) == before {
					return errors.New("nothing new")
				}
				return nil
			})
		}
	}
	daemon.kill9(t, s.configs[0])
	c.goesOn(k, point, first, had)
}

// goesOn is the next launch after a kill at step k. had are the answers of first that the controller has.
func (c *controller) goesOn(k int, point string, first record.Launch, had map[uint16][]byte) {
	t := c.t
	t.Helper()
	daemon := up(t, c.s, 0)
	session, second := c.session(0)
	if second == first {
		t.Fatal("the same launch again")
	}
	for i, step := range liveSteps {
		answer, refusal := c.says(session, c.request(step, first))
		switch {
		case had[step] != nil && !bytes.Equal(answer, had[step]):
			t.Fatalf("%s: step %d is now %x, %s", point, step, answer, refusal)
		case answer != nil:
			had[step] = answer // it was stored, and its reply went lost
		case i < k || refusal != "OTHER_LAUNCH":
			t.Fatalf("%s: step %d: %s", point, step, refusal)
		default:
			had[step] = c.answered(session, c.request(step, second))
			if i == k {
				t.Logf("step %d, killed at %q: there was no answer", step, point)
			}
		}
		c.stopped(0)
	}
	daemon.ends(t)
	c.lastLaunch(had, first, second)
}

func (c *controller) answered(s *transport.TakeoverSession, r participant.Request) []byte {
	c.t.Helper()
	answer, refusal := c.says(s, r)
	if refusal != "" {
		c.t.Fatalf("step %d: %s", r.Key.Code, refusal)
	}
	return answer
}

// stopped: daemon m has no authority, or says that it may not act under it.
func (c *controller) stopped(m int) {
	c.t.Helper()
	r, err := admin.Call(c.t.Context(), filepath.Join(c.s.configs[m].ControlDir, serveAdminSocket), admin.Request{Version: 1, Operation: "replication-lag"})
	if err != nil {
		c.t.Fatal(err)
	}
	if l := r.ReplicationLag; l.NotInstalled == nil && (l.Takeover == nil || l.Takeover.Stopped == nil) {
		c.t.Fatalf("it serves: %+v", l)
	}
}

// lastLaunch is one more start after all four steps: it is held, and gives each answer to the request that made it.
func (c *controller) lastLaunch(had map[uint16][]byte, launches ...record.Launch) {
	c.t.Helper()
	daemon := up(c.t, c.s, 0)
	session, _ := c.session(0)
	awaitHeld(c.t, c.s.configs[0], "after all steps", func(h *admin.NotInstalled) bool { return h != nil && h.Reason == normalnode.HeldClosed })
	for _, step := range liveSteps {
		var found bool
		for _, to := range launches {
			answer, _ := c.says(session, c.request(step, to))
			found = found || bytes.Equal(answer, had[step])
		}
		if !found {
			c.t.Fatalf("step %d has another answer", step)
		}
	}
	daemon.ends(c.t)
}

// live is a daemon of its own process that serves, with etcd behind a proxy, and the controller of attempt 60.
func live(t *testing.T, set func(*serveCluster)) (*serveCluster, *etcdMembers, *icyProxy, *process, *controller, *transport.TakeoverSession, record.Launch) {
	t.Helper()
	e, s := startEtcdMembers(t, 1), newServeCluster(t)
	p := newIcyProxy(t, e.endpoints[0])
	takeoverKeys(t, e.pki, p.endpoint)(&s.configs[0])
	if set != nil {
		set(s)
	}
	writeAllOrigin(t, configName(s.configs[0]), s.configs[0])
	revision := livePolicy(t, e.client(coord.Operator), s)
	daemon, c := up(t, s, 0), newController(t, s, 1)
	session, launch := c.session(0)
	c.authorize(launch)
	c.reserve(e, revision, 60)
	return s, e, p, daemon, c, session, launch
}

// Only the launch that etcd names is answered. While etcd says nothing a controller that is not known yet has to
// wait, and one that is known goes on. A daemon with an ask that waits for etcd ends at once and cleanly.
func TestALiveDaemonAsksEtcd(t *testing.T) {
	s, _, p, daemon, c, session, launch := live(t, nil)
	other := newController(t, s, 2)
	other.auth, other.hash = c.auth, c.hash
	wrong, _ := other.session(0)
	before := stepsOnDisk(t, s.configs[0])
	p.freeze()
	reply, err := askOn(t.Context(), wrong, other.me, c.auth.Closure, other.ask(c.request(participant.StepGate, launch)))
	if no, ok := reply.(record.StepRefusal); err != nil || !ok || no.Name() != "NOT_YET(not-shown)" || no.Detail != "" {
		t.Fatalf("%+v, %v", reply, err)
	}
	p.melt()
	for _, step := range liveSteps {
		if answer, refusal := other.says(wrong, c.request(step, launch)); answer != nil || refusal != "PERSON(refused)" {
			t.Fatalf("the wrong one is told %x, %s", answer, refusal)
		}
	}
	if stepsOnDisk(t, s.configs[0]) != before || notInstalled(t, s.configs[0]) != nil {
		t.Fatal("the wrong one did something")
	}
	first := c.answered(session, c.request(participant.StepGate, launch))
	p.freeze()
	if again := c.answered(session, c.request(participant.StepGate, launch)); !bytes.Equal(again, first) {
		t.Fatal("another answer")
	}
	if err := wrong.Send(t.Context(), c.hash, c.auth.Closure, other.ask(c.request(participant.StepGate, launch))); err != nil {
		t.Fatal(err)
	}
	daemon.ends(t)
}

// C40 at a real daemon: another process declares an emergency while an ask waits for etcd. The ask is refused, and
// nothing is stopped; the same for each step after it, and what was answered before is not given again.
func TestALiveDaemonInAnEmergency(t *testing.T) {
	for _, answered := range []bool{false, true} {
		var intent func()
		s, _, p, daemon, c, session, launch := live(t, func(s *serveCluster) {
			f := gateFixture(t, s, 1)
			f.Enroll()
			emergencyControlKeys(writePolicy(t, ew1Policy(), 0o600), f.BindingFile)(&s.configs[0])
			intent = f.Intent
		})
		if answered { // from then on etcd is not asked again
			c.answered(session, c.request(participant.StepGate, launch))
			intent()
		}
		before := stepsOnDisk(t, s.configs[0])
		p.freeze()
		if err := session.Send(t.Context(), c.hash, c.auth.Closure, c.ask(c.request(participant.StepGate, launch))); err != nil {
			t.Fatal(err)
		}
		if !answered {
			intent()
		}
		p.melt()
		reply, err := session.Receive(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if no, ok := reply.Payload.(record.StepRefusal); !ok || no.Name() != "PERSON(emergency)" {
			t.Fatalf("%+v", reply.Payload)
		}
		for _, step := range liveSteps {
			if answer, refusal := c.says(session, c.request(step, launch)); answer != nil || refusal != "PERSON(emergency)" {
				t.Fatalf("step %d: %x, %s", step, answer, refusal)
			}
		}
		if now := stepsOnDisk(t, s.configs[0]); now != before {
			t.Fatalf("a refused ask wrote something: %s, before %s", now, before)
		}
		if !answered {
			if h := notInstalled(t, s.configs[0]); h != nil {
				t.Fatalf("it stopped: %+v", h)
			}
		}
		daemon.ends(t)
	}
}

// runGated is run with all_origin_readiness. No daemon has a recovery that says that the volume may serve.
func (s *catchUpCluster) runGated(opts serveOptions) {
	s.t.Helper()
	s.start(opts)
	s.auth = s.install(0, 1)
	hash, err := record.NormalAuthorityHash(s.auth)
	if err != nil {
		s.t.Fatal(err)
	}
	if s.behindInstall != nil {
		s.behindInstall()
	}
	for m := range s.admitted() {
		s.await("installed", func() bool { return s.serves[m].node.Replication().Installed() })
		if err := s.serves[m].node.Readiness().Report(hash, recovery.Status{Closure: s.auth.Closure, Phase: recovery.Serving}); err != nil {
			s.t.Fatal(err)
		}
	}
	s.await("three daemons READY", s.allReady)
	s.await("the first write", func() bool { return s.serves[0].node.Replication().FirstWriteWait() == nil })
}

// Three daemons serve a volume, and the clients of two write. Then a controller at B has A and C do the four
// steps: the frontier of A counts what it granted, no write gets through any more, and each says that it is
// stopped. All that over the sessions of the transport beside those of the volume.
func TestATakeoverOfAVolumeThatServes(t *testing.T) {
	e, s := startEtcdMembers(t, 1), newClientCluster(t)
	for m := range s.configs {
		s.set(m, takeoverKeys(t, e.pki, e.endpoints...))
	}
	revision := livePolicy(t, e.client(coord.Operator), s.serveCluster)
	opts := retentionServeOptions
	opts.grants, opts.etcdTimeout = nil, 5*time.Second
	s.runGated(opts)
	const writes = 5
	root := s.root(2)
	for i := range writes {
		s.must(1+i%2, createCommand(root, "f"+itoa(i)))
	}
	c := newController(t, s.serveCluster, 1)
	c.over(s.auth)
	c.reserve(e, revision, 60)
	asked := []int{0, 2} // a controller asks its own node without a session, which no daemon does yet
	var sessions [3]*transport.TakeoverSession
	var launches [3]record.Launch
	for _, m := range asked {
		sessions[m], launches[m] = c.session(m)
	}
	for _, step := range liveSteps {
		for _, m := range asked {
			raw := c.answered(sessions[m], c.request(step, launches[m]))
			a, err := participant.DecodeAnswer(raw)
			if err != nil {
				t.Fatal(err)
			}
			for _, right := range a.Results[0].Rights {
				if step == participant.StepRights && right.Kind == fence.SequencerGate && right.Frontier < writes {
					t.Fatalf("daemon %d issued up to %d", m, right.Frontier)
				}
			}
		}
	}
	for _, m := range asked {
		c.stopped(m)
	}
	if _, err := s.call(2, clientRoot, createCommand(root, "late")); err == nil {
		t.Fatal("a write behind C2")
	}
}
