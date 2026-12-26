//go:build linux

package daemoncli

// Independent review of ad5 T6 slice 6j, part 23: a daemon as a process of its own.

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"syscall"
	"testing"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/transport"
)

// told is what the controller hears on s until the session ends: the answer, if one came.
func told(ctx context.Context, s *transport.TakeoverSession) <-chan []byte {
	out := make(chan []byte, 1)
	go func() {
		defer close(out)
		for {
			reply, err := s.Receive(ctx)
			if err != nil {
				return
			}
			if a, ok := reply.Payload.(record.StepAnswer); ok {
				out <- a.Answer
				return
			}
		}
	}()
	return out
}

// Attack 1 and 4: SIGTERM, a second one, and kill -9 behind a SIGTERM, each while a step is half done and a wrong
// asker asks beside it. What the controller got is what every later launch gives; what it did not get may be there or
// not, and the node never serves beside it.
func TestReviewT66jTheEndInTheMiddleOfAStep(t *testing.T) {
	for k, step := range liveSteps {
		t.Run(fmt.Sprint(step), func(t *testing.T) {
			t.Parallel()
			endedAt(t, k, "term", false)
			endedAt(t, k, "term twice", true)
			endedAt(t, k, "term and kill", true)
		})
	}
}

func endedAt(t *testing.T, k int, how string, onDisk bool) {
	t.Helper()
	s, _, _, daemon, c, session, first := live(t, nil)
	other := newController(t, s, 2)
	other.auth, other.hash = c.auth, c.hash
	wrong, _ := other.session(0)
	had := map[uint16][]byte{}
	for _, step := range liveSteps[:k] {
		had[step] = c.answered(session, c.request(step, first))
	}
	before := stepsOnDisk(t, s.configs[0])
	answer := told(t.Context(), session)
	for _, one := range []struct {
		by *controller
		on *transport.TakeoverSession
	}{{other, wrong}, {c, session}} {
		if err := one.on.Send(t.Context(), c.hash, c.auth.Closure, one.by.ask(c.request(liveSteps[k], first))); err != nil {
			t.Fatal(err)
		}
	}
	if onDisk {
		eventually(t, "the step is on the disk", func() error {
			if stepsOnDisk(t, s.configs[0]) == before {
				return errors.New("nothing new")
			}
			return nil
		})
	}
	daemon.endsHow(t, s.configs[0], how)
	if a := <-answer; a != nil {
		had[liveSteps[k]] = a
	}
	t.Logf("step %d, %s, on disk %v: answered %v", liveSteps[k], how, onDisk, had[liveSteps[k]] != nil)
	c.goesOn(k, how, first, had)
}

func (p *process) endsHow(t *testing.T, c Config, how string) {
	t.Helper()
	signal := func(s syscall.Signal) {
		if err := p.cmd.Process.Signal(s); err != nil && !errors.Is(err, os.ErrProcessDone) {
			t.Fatal(err)
		}
	}
	signal(syscall.SIGTERM)
	switch how {
	case "term twice":
		signal(syscall.SIGTERM)
	case "term and kill":
		signal(syscall.SIGKILL)
	}
	ended := p.cmd.Wait()
	gone := errors.Is(os.Remove(filepath.Join(c.ControlDir, serveAdminSocket)), fs.ErrNotExist)
	// A second signal may come when the daemon has closed all and catches none any more.
	late := how == "term twice" && gone && p.cmd.ProcessState.Sys().(syscall.WaitStatus).Signal() == syscall.SIGTERM
	if ended != nil && how != "term and kill" && !late {
		t.Fatalf("%s: %v, the socket is gone %v", how, ended, gone)
	}
}

// Attack 3: two controllers, each with an attempt of its own over the same volume, ask for all steps at once. Only
// one can be in etcd, and the other one is refused at each step and leaves nothing.
func TestReviewT66jTwoCandidatesAtOnce(t *testing.T) {
	s, e, _, daemon, c, session, launch := live(t, nil)
	second := newController(t, s, 2)
	second.auth, second.hash = c.auth, c.hash
	on, _ := second.session(0)
	r, err := e.client(coord.Controller).Reserve(t.Context(), coord.ReserveRequest{Attempt: uuidN(61), Controller: coord.Launch{Node: second.me.Node, Incarnation: second.me.Incarnation},
		Trigger: coord.TriggerSequencer, Members: []coord.MemberRevision{{Volume: uuidN(7)}}, Predecessors: []string{hexHash(c.hash)}, PolicyRevision: 1})
	if err == nil {
		t.Fatalf("two attempts over one volume: %+v", r.Attempt)
	}
	second.attempt = c.attempt
	second.attempt.Attempt = uuidN(61)
	for _, step := range liveSteps {
		var both sync.WaitGroup
		both.Go(func() {
			for range 5 {
				if a, refusal := second.says(on, second.request(step, launch)); a != nil || refusal != "PERSON(refused)" {
					t.Errorf("step %d: the second candidate is told %x, %s", step, a, refusal)
				}
			}
		})
		first := c.answered(session, c.request(step, launch))
		for range 5 {
			if again := c.answered(session, c.request(step, launch)); !bytes.Equal(first, again) {
				t.Errorf("step %d: a repeated ask has another answer", step)
			}
		}
		both.Wait()
	}
	c.stopped(0)
	if said := daemon.log.String(); bytes.Contains([]byte(said), []byte("panic")) {
		t.Fatal(said)
	}
	daemon.ends(t)
}

// Attack 5: is there a mark that a build from before 6a obeys? That build refuses a volume in whose promise directory
// it finds a name that it does not know. So a file there holds it behind a D3, where today it installs.
func TestReviewT66jAMarkThatTheOlderBuildObeys(t *testing.T) {
	older := olderBuild(t, before6a)
	s, _, _, daemon, c, session, launch := live(t, nil)
	c.answered(session, c.request(participant.StepGate, launch))
	daemon.ends(t)
	config := s.configs[0]
	dir := filepath.Join(config.ControlDir, "promise-v1", uuidN(1).String(), uuidN(11).String(), uuidN(7).String())
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "answered-v1"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	old := run(t, config, exec.CommandContext(t.Context(), older, "replication-serve", "--config", configName(config)))
	var why *admin.NotInstalled
	eventually(t, "the older build says why it holds", func() error {
		r, err := admin.Call(t.Context(), filepath.Join(config.ControlDir, serveAdminSocket), admin.Request{Version: 1, Operation: "replication-lag"})
		if err != nil {
			return err
		}
		if why = r.ReplicationLag.NotInstalled; why == nil {
			t.Fatal("it serves")
		}
		if why.Reason != normalnode.HeldQuarantined {
			return fmt.Errorf("%+v", why)
		}
		return nil
	})
	t.Logf("%+v", why)
	old.ends(t)
}
