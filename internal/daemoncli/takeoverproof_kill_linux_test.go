//go:build linux

package daemoncli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/recovery"
	"git.buetow.org/homelabfs/internal/recovery/participant"
)

const untilStdin = "until-stdin" // the last argument of a helper that ends with its standard input

// TestProofVictimHelper is a daemon of the proof in a process of its own, with a client that writes all the time. It
// says its launch, and each write that is done, on its standard output.
func TestProofVictimHelper(t *testing.T) {
	config := os.Getenv(liveDaemon)
	if config == "" {
		t.Skip("only a helper")
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM)
	defer stop()
	if os.Args[len(os.Args)-1] == untilStdin {
		go func() { _, _ = io.Copy(io.Discard, os.Stdin); stop() }()
	}
	c, err := loadConfig(ctx, config)
	if err != nil {
		t.Fatal(err)
	}
	serve, err := startReplicationServe(ctx, c, slog.New(slog.NewJSONHandler(os.Stderr, nil)), proofOptions())
	if err != nil {
		t.Fatal(err)
	}
	fmt.Println("launch", serve.node.Identity().Incarnation)
	go victimClient(ctx, serve, func(int) bool { return false })
	if err := serve.run(ctx); err != nil {
		t.Fatal(err)
	}
}

// victimClient reports SERVING once an authority is installed, as no daemon does yet, and writes. It makes no new write while
// holds says so of the number that are done.
func victimClient(ctx context.Context, serve *replicationServe, holds func(done int) bool) {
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
	var file fsapi.ObjectID
	for n, done := 0, 0; ctx.Err() == nil; time.Sleep(2 * proofPause) {
		if holds(done) {
			continue
		}
		data := fmt.Sprintf("write %6d of a client at %s.", n, serve.node.Identity().Incarnation)
		command := fsapi.Command{Operation: fsapi.Write, Mount: uuidN(7), Object: file, Data: []byte(data)}
		if file == (fsapi.ObjectID{}) {
			root, err := serve.node.Client().Root()
			if err != nil {
				continue
			}
			command = createCommand(root, "of-the-victim"+itoa(n))
			command.Mount = uuidN(7)
		}
		n++
		request := fsapi.NewRequest(clientRoot)
		if err := serve.node.Client().Dispatch(ctx, request, command); err != nil {
			continue
		}
		switch result, err := request.Completion().Wait(ctx); {
		case err != nil || result.Code != fsapi.OK:
		case command.Operation == fsapi.Create:
			file = result.Attr.Object
		default:
			done++
			fmt.Println("done", data)
		}
	}
}

// victimProcess is one launch of the daemon that is no part of this process.
type victimProcess struct {
	*process
	m int
}

// said are the rests of the lines that begin with word.
func (v *victimProcess) said(word string) (out []string) {
	lines := bufio.NewScanner(strings.NewReader(v.log.String()))
	for lines.Scan() {
		if rest, ok := strings.CutPrefix(lines.Text(), word+" "); ok {
			out = append(out, rest)
		}
	}
	return out
}

// starts starts daemon m in a process of its own, by command if that is not nil.
func (p *proof) startsVictim(m int, command *exec.Cmd) {
	p.t.Helper()
	if command == nil {
		command = exec.CommandContext(p.t.Context(), os.Args[0], "-test.run=^TestProofVictimHelper$")
	}
	v := &victimProcess{run(p.t, p.configs[m], command), m}
	p.mu.Lock()
	p.victims = append(p.victims, v)
	p.mu.Unlock()
	p.await("the launch of the victim", func() bool { return len(v.said("launch")) == 1 })
	incarnation, err := fsapi.ParseUUID(v.said("launch")[0])
	if err != nil {
		p.t.Fatal(err)
	}
	p.lives[m] = append(p.lives[m], record.Launch{Node: nodeOf(p.t, p.configs[m]), Incarnation: incarnation})
}

func (p *proof) victim() *victimProcess { return p.victims[len(p.victims)-1] }

// serveBeside is serve with daemon victim in a process of its own.
func (p *proof) serveBeside(victim int, command *exec.Cmd) *proof {
	p.t.Helper()
	p.t.Cleanup(p.serveCluster.stop)
	for m := range p.configs {
		if m == victim {
			p.startsVictim(m, command)
			continue
		}
		p.starts(m)
	}
	p.auth = p.authorityOver()
	p.installOver()
	for m, serve := range p.serves {
		if m != victim {
			p.await("daemon "+itoa(m)+" READY", func() bool { return serve.node.Replication().Ready() == nil })
		}
	}
	p.await("the first write", func() bool { return p.serves[0].node.Replication().FirstWriteWait() == nil })
	p.write(3 - victim)
	p.moves(victim)
	return p
}

// authorityOver is what install writes, over the launches that run.
func (p *proof) authorityOver() record.NormalAuthority {
	ids := sortedIDs(p.launch(0).Node, p.launch(1).Node, p.launch(2).Node)
	return record.NormalAuthority{Cluster: uuidN(1), Registry: uuidN(10), RegistryRevision: 1, RecoveryGeneration: uuidN(11), Closure: uuidN(12), ManifestVersion: 1, Admitted: ids,
		Volumes:   []record.NormalVolume{{Volume: uuidN(7), Generation: uuidN(14), Configuration: uuidN(15), Epoch: 1, Replicas: ids}},
		Sequencer: p.launch(0), OwnerPartner: p.launch(1), FenceLineage: []record.Hash{{1}}}
}

// installOver puts p.auth at each node, and reports SERVING in the daemons of this process.
func (p *proof) installOver() {
	p.t.Helper()
	hash, err := record.NormalAuthorityHash(p.auth)
	if err != nil {
		p.t.Fatal(err)
	}
	for m, c := range p.configs {
		if err := normalnode.InstallAuthorityFile(c.AllOriginAuthority, p.auth); err != nil {
			p.t.Fatal(err)
		}
		serve := p.serves[m]
		if serve == nil {
			continue
		}
		p.await("installed", serve.node.Replication().Installed)
		if err := serve.node.Readiness().Report(hash, recovery.Status{Closure: p.auth.Closure, Phase: recovery.Serving}); err != nil {
			p.t.Fatal(err)
		}
	}
}

// when the victim is killed, at one ask
const (
	killNow      = iota // the ask is sent
	killStored          // the answer is on the disk, and nobody gets it
	killAnswered        // the controller has the answer
	killTimes
)

// killingSession kills the victim at its one ask, and starts its next launch.
type killingSession struct {
	*proofSession
	when int
	kill func()
}

func (s *killingSession) Send(ctx context.Context, authority record.Hash, closure record.UUID, ask any) error {
	if err := s.proofSession.Send(ctx, authority, closure, ask); err != nil || s.when == killAnswered {
		return err
	}
	if q, c := ask.(record.StepAsk), s.l.p.configs[s.peer]; s.when == killStored {
		s.l.p.await("the answer on the disk", func() bool {
			_, err := os.Stat(answerFile(c, q.Attempt, q.Step))
			return err == nil
		})
	}
	s.kill()
	return nil
}

// answerFile is where a node keeps its answer.
func answerFile(c Config, attempt record.UUID, step uint16) string {
	return filepath.Join(c.ControlDir, participant.Directory, uuidN(1).String(), attempt.String(), fmt.Sprintf("s%05d.hfsntpa", step))
}

func (s *killingSession) Receive(ctx context.Context) (record.NormalControl, error) {
	if s.when != killAnswered {
		return record.NormalControl{}, errMessageLost // the kernel may still have it
	}
	r, err := s.proofSession.Receive(ctx)
	s.kill()
	return r, err
}

// A daemon of the serving volume, B or C, is killed with kill -9 at each step, while its client writes, and starts
// again. What it had stored it hands on, and it is held beside it; else its new launch answers for itself. D3 and D4
// of the old one count for nothing then, and another attempt goes on. What its clients were told is done is in the
// cut of the successor. (The pages of a killed process stay in the kernel: what an unsynced file loses is for
// TestProofPowerCut.)
func TestProofKilled(t *testing.T) {
	for k, step := range liveSteps {
		for when := range killTimes {
			victim := 1 + (k+when)%2
			t.Run(fmt.Sprintf("step %d, %d, daemon %d", step, when, victim), func(t *testing.T) {
				t.Parallel()
				p := newProof(t, startEtcdMembers(t, 1), "", nil).serveBeside(victim, nil)
				l := p.leadAt(3-victim, nil)
				if err := l.reserves(60); err != nil {
					t.Fatal(err)
				}
				l.killsAt(victim, step, when)
				l.goesThrough(victim)
				if len(p.lives[victim]) != 2 {
					t.Fatalf("the launches are %v", p.lives[victim])
				}
				l.stopped(victim)
				l.again(victim)
				p.victim().ends(t)
				l.judge()
			})
		}
	}
}

// killsAt has the victim killed at the first ask for step, and started again.
func (l *lead) killsAt(victim int, step uint16, when int) {
	p, killed := l.p, false
	kill := func() {
		killed = true
		p.victim().kill9(l.t, p.configs[victim])
		p.startsVictim(victim, nil)
		p.held(victim)
	}
	l.wrap = func(s *proofSession) participant.Carrier {
		if killed || l.now.Code != step {
			return s
		}
		return &killingSession{s, when, kill}
	}
}

// held: the launch of the victim that runs has no authority if there is a stored answer.
func (p *proof) held(victim int) {
	p.t.Helper()
	if !strings.Contains(stepsOnDisk(p.t, p.configs[victim]), ".hfsntpa\n") {
		return // nothing holds it: it was killed before
	}
	awaitHeld(p.t, p.configs[victim], "beside an answer", func(h *admin.NotInstalled) bool {
		return h != nil && slices.Contains([]string{normalnode.HeldClosed, normalnode.HeldGates}, h.Reason)
	})
}

// goesThrough has all steps done although the victim starts again in the middle: by the same attempt, or by the
// next one if the key of a step is spent for a launch that is over.
func (l *lead) goesThrough(victim int) {
	l.t.Helper()
	for attempt := byte(61); l.spent(victim); attempt++ {
		if err := l.reserves(attempt, l.attempt.Attempt); err != nil || attempt > 62 {
			l.t.Fatal(attempt, err)
		}
	}
}

func (l *lead) spent(victim int) bool {
	l.t.Helper()
	for _, step := range liveSteps {
		for _, m := range []int{l.m, victim} {
			n, err := l.asks(step, m)
			if m == victim && err == nil && n.Action == participant.AskExclude {
				l.intendsAt(m) // the old launch is for C3; the new one is asked too
				n, err = l.asks(step, m)
			}
			switch {
			case m == victim && errors.Is(err, participant.ErrHandedOn):
				l.t.Logf("step %d: the gate or the RAM of a launch that is over", step)
				return true
			case err != nil || n.Action != participant.AskAnswered:
				l.t.Fatalf("step %d at daemon %d: %+v, %v", step, m, n, err)
			}
		}
	}
	return false
}
