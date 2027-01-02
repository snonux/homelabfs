package powercycle

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

// The status names the launch of the broker. A guest's observe that prints something else, as a process number, is found before anything is stopped.
func TestReview2IDsOfTheRunbook(t *testing.T) {
	c := newCluster(t)
	c.seeing = func(x Target) (string, error) {
		if x.Kind == Guest && c.up[x.Name] {
			return fmt.Sprintf("up 47%d-Thu_Dec_31", c.starts[x.Name]), nil
		}
		return "", nil
	}
	rep, err := c.runner().Off(t.Context())
	fails(t, rep, err, ErrOperator, "the launch that the fence broker gave the guest")
	if len(c.did) != 0 || rep.Phase != Planned {
		t.Fatal(c.order())
	}
}

// A guest that was just started has no ssh yet: its daemon is unknown for a minute.
func TestReview2AGuestThatBoots(t *testing.T) {
	c := newCluster(t)
	c.off(c.runner())
	var ready time.Time
	c.after = func(x Target, op string) error {
		if x.Kind == Guest && op == Start {
			ready = c.now.Add(time.Minute)
		}
		return nil
	}
	c.seeing = func(x Target) (string, error) {
		if x.Kind == Daemon && c.now.Before(ready) {
			return "", errors.New("ssh: connect: connection refused")
		}
		return "", nil
	}
	if rep, err := c.runner().On(t.Context()); err != nil {
		t.Fatalf("%s: %v", rep.Phase, err)
	}
}

// The harness dies between the intent of the first stop and its effect. Before the next call a client mounts and C confirms a write that B lacks.
func TestReview2AnIntentIsNoLook(t *testing.T) {
	c := newCluster(t)
	dies := true
	c.before = func(x Target, op string) (bool, error) {
		if dies && x.Name == "da" && op == Stop {
			dies = false
			panic("crash")
		}
		return true, nil
	}
	r := c.runner()
	func() {
		defer func() { _ = recover(); _ = r.close() }()
		_, _ = r.Off(t.Context())
	}()
	c.up["user"], c.lossy, c.lag = true, true, 0
	c.written[nodeC] += 5
	rep, err := c.runner().Off(t.Context())
	if !c.up["da"] {
		t.Fatalf("the sequencer was stopped without a look: %+v, %v", rep, err)
	}
	c.lossy, c.lag = false, 3
	if rep := c.off(c.runner()); !rep.Drained {
		t.Fatalf("%+v", rep)
	}
}

// The sequencer ends late, behind three tries. The person says -again, as the message asks for.
func TestReview2AgainForADaemonThatEndedLate(t *testing.T) {
	c := newCluster(t)
	c.before = func(x Target, op string) (bool, error) { return x.Name != "da" || op != Stop, nil }
	var err error
	for range maxTries + 1 {
		_, err = c.runner().Off(t.Context())
	}
	if !errors.Is(err, ErrOperator) {
		t.Fatal(err)
	}
	c.up["da"], c.before = false, nil
	r := c.runner()
	r.Again = []string{"da"}
	_, first := r.Off(t.Context())
	if _, err = c.runner().Off(t.Context()); err != nil {
		t.Fatalf("no way on: %v; and then %v", first, err)
	}
}

func TestReview2StatusBehindALastLookThatFailed(t *testing.T) {
	c := newCluster(t)
	r := c.saying(string(Stopped), func() { c.up["gb"], c.starts["gb"] = true, 2 })
	if rep, err := r.Off(t.Context()); err == nil || rep.Complete {
		t.Fatalf("%+v", rep)
	}
	if rep, _ := c.runner().Look(t.Context()); rep.Complete {
		t.Errorf("STOPPED, a guest runs: %+v", rep)
	}
	c = newCluster(t)
	c.off(c.runner())
	r = c.saying(string(Serving), func() { c.up["db"] = false })
	if rep, err := r.On(t.Context()); err == nil || rep.Complete {
		t.Fatalf("%+v", rep)
	}
	if rep, _ := c.runner().Look(t.Context()); rep.Complete {
		t.Errorf("SERVING, the partner is down: %+v", rep)
	}
}

func TestReview2TheLeaderEndsBeforeTheClients(t *testing.T) {
	c := newCluster(t)
	c.off(c.runner())
	r := c.saying(string(Opening), func() { c.up["dc"] = false })
	_, err := r.On(t.Context())
	for range 3 {
		_, err = c.runner().On(t.Context())
	}
	if errors.Is(err, ErrWaiting) {
		t.Fatalf("the leader is down for good: %v", err)
	}
}

func TestReview2AScriptBehindAShell(t *testing.T) {
	m := manifest("/x")
	m.Targets[0].Commands[Stop] = []string{"/bin/sh", "/home/x/stop-client"}
	if err := m.Validate(); err == nil {
		t.Fatal("a script that files does not name passes")
	}
}

// One false "down" of all three at the first client, and the next call sees them as they are.
func TestReview2AFalsePowerCut(t *testing.T) {
	c := newCluster(t)
	r := c.saying(string(Quiescing), func() {
		c.seeing = func(x Target) (string, error) {
			if x.Kind == Daemon {
				return "down", nil
			}
			return "", nil
		}
	})
	inner := r.Say
	r.Say = func(s string) {
		inner(s)
		if s == string(StorageStopping) {
			c.seeing = nil
		}
	}
	defer func() {
		if p := recover(); p != nil {
			t.Fatalf("panic: %v", p)
		}
	}()
	rep, err := r.Off(t.Context())
	fails(t, rep, err, ErrWaiting, "the drain begins again")
	if rep := c.off(c.runner()); !rep.Drained {
		t.Fatalf("%+v", rep)
	}
}

// Behind the stop of the sequencer the leader ends by itself. Nobody looks at what it had last.
func TestReview2TheLeaderEndsBehindTheFirstStop(t *testing.T) {
	c := newCluster(t)
	c.after = func(x Target, op string) error {
		if x.Name == "da" && op == Stop {
			c.lossy = true
			c.written[nodeC]++
			c.up["dc"] = false
		}
		return nil
	}
	if rep, err := c.runner().Off(t.Context()); err == nil && rep.Drained {
		t.Fatalf("drained, with a leader that ended unseen: %+v", rep)
	}
}

// The broker stops A's guest while the next call looks: ssh is gone, and the machine is still there.
func TestReview2AsGuestGoesDownAtTheLook(t *testing.T) {
	c := newCluster(t)
	c.off(c.runner())
	ctx, cancel := context.WithCancel(t.Context())
	c.after = func(_ Target, op string) error {
		if op == Takeover {
			cancel()
		}
		return nil
	}
	_, _ = c.runner().On(ctx)
	launch := c.starts["ga"]
	c.seeing = func(x Target) (string, error) {
		if x.Name == "da" && c.starts["ga"] == launch {
			return "", errors.New("ssh: closed")
		}
		return "", nil
	}
	if rep, err := c.runner().On(t.Context()); err != nil || !rep.Complete || c.starts["ga"] == launch { // it asks again until the machine is gone
		t.Fatal(rep, err)
	}
}

func TestReview2AChangedScriptIsNamed(t *testing.T) {
	c := newCluster(t)
	c.seeing = func(x Target) (string, error) {
		if x.Name == "gb" {
			return "", fmt.Errorf("%w: /x/observe-gb", ErrChanged)
		}
		return "", nil
	}
	if _, err := c.runner().Off(t.Context()); err == nil || !strings.Contains(err.Error(), "reviewed") {
		t.Fatalf("nobody learns why: %v", err)
	}
}
