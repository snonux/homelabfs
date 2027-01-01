package powercycle

import (
	"context"
	"errors"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/admin"
)

// at runs do once the harness says text.
func (c *cluster) saying(text string, do func()) *Runner {
	r := c.runner()
	done := false
	r.Say = func(s string) {
		c.t.Log(s)
		if s == text && !done {
			done = true
			do()
		}
	}
	return r
}

// Behind the drain and before the first stop nobody can say how the partner is, and it lacks a new write. No daemon may be stopped.
func TestReviewMV3FirstStopBesideAnUnknownPartner(t *testing.T) {
	for name, seen := range map[string]string{"unknown": "?", "another launch": "up db-9", "down": "down"} {
		for _, write := range []bool{false, true} {
			c := newCluster(t)
			c.lossy = true // the rules of the fake are looked at below
			r := c.saying(string(StorageStopping), func() {
				c.seeing = func(x Target) (string, error) {
					if x.Name == "db" {
						return seen, nil
					}
					return "", nil
				}
				if write { // confirmed to a client that the manifest does not name; the partner has no copy of it
					c.written[nodeC]++
					c.lag = 0
				}
			})
			rep, err := r.Off(t.Context())
			if !c.up["da"] {
				t.Errorf("%s, new write %t: the sequencer was stopped; drained %t, unclean %v, %v", name, write, rep.Drained, rep.Unclean, err)
			}
		}
	}
}

// The call ends for want of time behind the drain, a client mounts again, and the next call goes on at STORAGE_STOPPING.
func TestReviewMV3AClientIsBackBehindTheDrain(t *testing.T) {
	c := newCluster(t)
	r := c.saying(string(StorageStopping), func() { c.now = c.now.Add(3 * 60 * 60 * 1e9) })
	if rep, err := r.Off(t.Context()); !errors.Is(err, ErrDeadline) || rep.Phase != StorageStopping {
		t.Fatalf("%+v, %v", rep, err)
	}
	c.up["user"] = true
	rep, err := c.runner().Off(t.Context()) // the rules of the fake fail the test: a daemon stops with an open client
	if !errors.Is(err, ErrWaiting) || rep.Phase != Draining || len(rep.Up) == 0 {
		t.Errorf("complete and drained %t, with a mounted client: %+v", rep.Drained, rep)
	}
	if rep := c.off(c.runner()); !rep.Drained {
		t.Fatalf("%+v", rep)
	}
}

func TestReviewMV3StatusIsNotComplete(t *testing.T) {
	c := newCluster(t)
	c.status = func(_ string, l *admin.ReplicationLag) { l.LastPassCut = true }
	if _, err := c.runner().Off(t.Context()); !errors.Is(err, ErrWaiting) {
		t.Fatal(err)
	}
	rep, err := c.runner().Look(t.Context())
	if err != nil || rep.Complete {
		t.Fatalf("power-status in the middle of a power-off says complete: %+v, %v", rep, err)
	}
}

// The harness ends right behind the save of the cut. Then somebody writes, and the next drain does not end: that is not drained.
func TestReviewMV3AnOldCutIsNoDrain(t *testing.T) {
	c := newCluster(t)
	ctx, cancel := context.WithCancel(t.Context())
	r := c.runner()
	r.Say = func(s string) {
		if strings.HasPrefix(s, "every write is on all three") {
			cancel()
		}
	}
	if rep, err := r.Off(ctx); err == nil || rep.Phase != Draining {
		t.Fatalf("%+v, %v", rep, err)
	}
	c.written[nodeC] += 1e6
	rep, err := c.runner().Off(t.Context())
	if !errors.Is(err, ErrWaiting) || rep.Drained {
		t.Fatalf("drained %t beside: %v", rep.Drained, err)
	}
}

// The log of the controller cannot be read at the first look, and then shows the attempt of an earlier run. That is no takeover of this start.
func TestReviewMV3AnOldAttemptIsNotOurs(t *testing.T) {
	c := newCluster(t)
	c.off(c.runner())
	c.did = nil
	looks := 0
	c.status = func(_ string, l *admin.ReplicationLag) {
		x := l.Takeover.Controller
		if x == nil || c.attempt != "" {
			return
		}
		if looks++; looks <= 3 { // hasItsPart, recovers, and the first look of begins
			*x = admin.TakeoverController{State: "LOG_UNREADABLE"}
			return
		}
		*x = admin.TakeoverController{Attempt: "of-an-earlier-run", State: "FINISHED", Over: true}
	}
	rep, err := c.runner().On(t.Context())
	if !strings.Contains(c.order(), "takeover dc") {
		t.Fatalf("no takeover was begun: %s; %+v, %v", c.order(), rep, err)
	}
}

// The page says that an attempt of a person since the power-off counts as well.
func TestReviewMV3AnAttemptOfAPerson(t *testing.T) {
	c := newCluster(t)
	c.off(c.runner())
	c.did = nil
	c.after = func(x Target, op string) error {
		if x.Name == "dc" && op == Start {
			c.attempt = "of-a-person"
		}
		return nil
	}
	rep, err := c.runner().On(t.Context())
	if strings.Contains(c.order(), "takeover dc") {
		t.Fatalf("a second takeover beside that of a person: %s; %+v, %v", c.order(), rep, err)
	}
}

// A power cut before the drain, with a client on another machine whose hard mount cannot end without a server: no way on leads to a start.
func TestReviewMV3APowerCutUnderAMountedClient(t *testing.T) {
	c := newCluster(t)
	c.lossy = true
	c.before = func(x Target, op string) (bool, error) {
		if x.Kind == Client && op == Stop {
			for _, n := range []string{"ga", "gb", "gc", "da", "db", "dc", "e0", "e1"} {
				c.up[n] = false
			}
			return false, errors.New("umount: device is busy")
		}
		return true, nil
	}
	var rep Report
	var err error
	for range 5 {
		if rep, err = c.runner().Off(t.Context()); err == nil {
			return
		}
	}
	_, onErr := c.runner().On(t.Context())
	t.Fatalf("no way on: power-off %v (%+v); power-on %v", err, rep.Phase, onErr)
}

// The leader goes down while the takeover runs. WAITING says that the same call goes on by itself; it never does.
func TestReviewMV3TheLeaderEndsInTheTakeover(t *testing.T) {
	c := newCluster(t)
	c.off(c.runner())
	c.after = func(_ Target, op string) error {
		if op == Takeover {
			c.up["dc"] = false
		}
		return nil
	}
	var err error
	for range 3 {
		_, err = c.runner().On(t.Context())
	}
	if errors.Is(err, ErrWaiting) {
		t.Fatalf("the leader is down for good, and three calls say: %v", err)
	}
}

func TestReviewMV3WhatTheStatusSaysOfEarlierJournals(t *testing.T) {
	l := admin.ReplicationLag{Enabled: true, Passes: 9, Converged: true, EtcdGate: &admin.EtcdGate{State: "OPEN"}, Takeover: &admin.Takeover{},
		EarlierUnknown: "a journal cannot be opened",
		Entries: []admin.LagEntry{{ReplicaNode: nodeB, StreamOrigin: nodeA, StreamJournal: "j", OwedTail: 5, Through: 5, State: "CURRENT"},
			{ReplicaNode: nodeC, StreamOrigin: nodeA, StreamJournal: "j", OwedTail: 5, Through: 5, State: "CURRENT"}}}
	if got := lookAt(l, nodeA, []string{nodeB, nodeC}); len(got.holds) == 0 {
		t.Fatal("a node that does not know all of its own journals counts as drained")
	}
}

func TestReviewMV3SlipsThatPass(t *testing.T) {
	for _, argv := range [][]string{{"/usr/bin/ssh", "a", "pkill -9 homelabfs"}, {"/usr/bin/killall", "-9", "homelabfs"}, {"/bin/umount", "--force", "/x"}, {"/bin/umount", "--lazy", "/x"}} {
		if CheckCommand(argv) == nil {
			t.Errorf("%q passes", argv)
		}
	}
}
