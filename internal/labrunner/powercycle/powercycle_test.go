package powercycle

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/labrunner"
)

func TestOffAndOnInOrder(t *testing.T) {
	c := newCluster(t)
	if rep := c.off(c.runner()); !rep.Drained || c.order() != offOrder {
		t.Fatalf("%+v\n%s", rep, c.order())
	}
	c.did = nil
	c.off(c.runner()) // once more changes nothing
	if len(c.did) != 0 {
		t.Fatal(c.order())
	}
	rep := c.on(c.runner())
	if c.order() != onOrder || !rep.Drained || !slices.Equal(rep.Verified, []string{"user"}) || len(rep.Notes) != 1 {
		t.Fatalf("%+v\n%s", rep, c.order())
	}
	c.did = nil
	c.on(c.runner())
	if rep, err := c.runner().Off(t.Context()); !errors.Is(err, errPhase) || rep.Complete || len(c.did) != 0 {
		t.Fatalf("a run that ended begins again: %+v, %v, %s", rep, err, c.order())
	}
}

// The harness is ended right before and right behind each effect, with and without its answer, and is started again each time. The order holds,
// nothing is left out, and nobody gets a second takeover.
func TestAnInterruptionAnywhere(t *testing.T) {
	total := len(strings.Split(offOrder+", "+onOrder, ", "))
	for _, happens := range []bool{false, true} {
		for at := range total {
			c := newCluster(t)
			n := 0
			var cancel context.CancelFunc
			cut := func(Target, string) (bool, error) {
				n++
				if n-1 != at {
					return true, nil
				}
				if !happens {
					cancel()
					return false, context.Canceled
				}
				return true, nil
			}
			c.before = cut
			c.after = func(Target, string) error {
				if happens && n-1 == at {
					n++ // once
					cancel()
					return context.Canceled
				}
				return nil
			}
			calls := 0
			for off := true; ; calls++ {
				ctx, stop := context.WithCancel(t.Context())
				cancel = stop
				r := c.runner()
				do := r.On
				if off {
					do = r.Off
				}
				rep, err := do(ctx)
				stop()
				if calls > 4 {
					t.Fatalf("effect %d, happened %t: it does not end: %+v, %v", at, happens, rep, err)
				}
				if err == nil {
					if !rep.Drained {
						t.Errorf("effect %d: %+v", at, rep)
					}
					if !off {
						break
					}
					off = false
				}
			}
			if calls != 2 {
				t.Errorf("effect %d, happened %t: %d calls", at, happens, calls)
			}
			seen := map[string]bool{}
			for _, d := range c.did {
				if seen[d] && d != "verify user" && d != "join da" && d != "start ga" {
					t.Errorf("effect %d, happened %t: %s twice", at, happens, d)
				}
				seen[d] = true
			}
			if len(seen) != total-1 { // the guest of the sequencer starts twice
				t.Errorf("effect %d, happened %t: %s", at, happens, c.order())
			}
		}
	}
}

func fails(t *testing.T, rep Report, err, want error, text string) {
	t.Helper()
	if !errors.Is(err, want) || rep.Complete || !strings.Contains(rep.Why, text) {
		t.Fatalf("not %v with %q: %+v, %v", want, text, rep, err)
	}
}

func TestNoDaemonStopsBeforeTheDrain(t *testing.T) {
	for name, status := range map[string]func(string, *admin.ReplicationLag){
		"disconnected": func(n string, l *admin.ReplicationLag) {
			if n == nodeB {
				l.Disconnected = []string{nodeA}
			}
		},
		"omitted":      func(_ string, l *admin.ReplicationLag) { l.Omitted = 1 },
		"refused copy": func(_ string, l *admin.ReplicationLag) { l.Copies = make([]admin.RefusedCopy, 1) },
		"mark":         func(_ string, l *admin.ReplicationLag) { l.Marked = make([]admin.MarkedJournal, 1) },
		"partner waits": func(_ string, l *admin.ReplicationLag) {
			l.Transactions = &admin.Transactions{PartnerWait: &admin.PartnerWait{}}
		},
		"stopped":          func(_ string, l *admin.ReplicationLag) { l.Takeover.Stopped = &admin.HeldAlso{} },
		"no takeover":      func(_ string, l *admin.ReplicationLag) { l.Takeover.Restart = "x" },
		"one replica":      func(_ string, l *admin.ReplicationLag) { l.Entries = l.Entries[:1] },
		"never two passes": func(_ string, l *admin.ReplicationLag) { l.Passes = 7 },
		"cut pass":         func(_ string, l *admin.ReplicationLag) { l.LastPassCut = true },
	} {
		t.Run(name, func(t *testing.T) {
			c := newCluster(t)
			c.status = status
			rep, err := c.runner().Off(t.Context())
			fails(t, rep, err, ErrWaiting, "every daemon is left running")
			if c.order() != "stop user, stop user2" || rep.Drained || rep.Phase != Draining {
				t.Fatalf("%+v\n%s", rep, c.order())
			}
			c.status = nil
			if rep := c.off(c.runner()); !rep.Drained {
				t.Fatalf("%+v", rep)
			}
		})
	}
}

// A write behind the drain, by somebody whom the manifest does not name, sends the run back to it.
func TestAWriteBehindTheDrain(t *testing.T) {
	c := newCluster(t)
	r := c.runner()
	r.Say = func(s string) {
		if s == string(StorageStopping) {
			c.written[nodeC], c.copied[nodeC] = 55, 55
		}
	}
	rep, err := r.Off(t.Context())
	fails(t, rep, err, ErrWaiting, "the drain begins again: [the journals went on]")
	if rep.Phase != Draining || rep.Drained || c.any(Client) || !c.up["da"] {
		t.Fatalf("%+v", rep)
	}
	if rep := c.off(c.runner()); !rep.Drained {
		t.Fatalf("%+v", rep)
	}
}

// With the sequencer gone there is no way back to a drain. The other daemons stop too, and the report never calls that clean.
func TestAFrameBehindTheFirstStop(t *testing.T) {
	c := newCluster(t)
	c.after = func(x Target, op string) error {
		if x.Name == "da" && op == Stop {
			c.written[nodeB]++
			c.lossy = true
		}
		return nil
	}
	if rep := c.off(c.runner()); rep.Drained || len(rep.Unclean) == 0 {
		t.Fatalf("%+v", rep)
	}
	c.after = nil
	if rep := c.on(c.runner()); rep.Drained {
		t.Fatalf("%+v", rep)
	}
}

func TestADaemonThatWentDownBeforeTheDrain(t *testing.T) {
	c := newCluster(t)
	c.after = func(x Target, _ string) error {
		if x.Name == "user2" {
			c.up["db"] = false
		}
		return nil
	}
	rep, err := c.runner().Off(t.Context())
	fails(t, rep, err, ErrOperator, "db went down before the first stop")
	if !c.up["da"] || !c.up["dc"] {
		t.Fatal("a daemon was stopped")
	}
	// It comes back by itself, in a launch that the authority does not name.
	c.up["db"], c.starts["db"] = true, 2
	rep, err = c.runner().Off(t.Context())
	fails(t, rep, err, ErrOperator, "db: not the launch of the beginning")
	// And then the power goes.
	c.lossy = true
	for _, g := range []string{"ga", "gb", "gc", "da", "db", "dc"} {
		c.up[g] = false
	}
	if rep := c.off(c.runner()); rep.Drained || len(rep.Unclean) != 1 || c.order() != "stop user, stop user2, stop e0, stop e1" {
		t.Fatalf("%+v\n%s", rep, c.order())
	}
	rep, err = c.runner().On(t.Context()) // the partner goes down once more, behind the start of the last client
	fails(t, rep, err, ErrOperator, "db is down")
	c.up["db"] = true
	if rep := c.on(c.runner()); rep.Drained {
		t.Fatalf("%+v", rep)
	}
}

func TestAGuestThatDoesNotEnd(t *testing.T) {
	c := newCluster(t)
	asked := 0
	c.before = func(x Target, op string) (bool, error) {
		if x.Name == "gb" && op == Stop {
			asked++
			return false, nil
		}
		return true, nil
	}
	for range maxTries {
		began := c.now
		rep, err := c.runner().Off(t.Context())
		fails(t, rep, err, ErrWaiting, "nothing is forced")
		if took := c.now.Sub(began); took < 120*time.Second || took > 200*time.Second || !slices.Equal(rep.Up, []string{"gb", "gc"}) {
			t.Fatalf("%v, %+v", took, rep)
		}
	}
	rep, err := c.runner().Off(t.Context())
	fails(t, rep, err, ErrOperator, "3 times")
	if rep, err := c.runner().On(t.Context()); !errors.Is(err, errPhase) || rep.Complete {
		t.Fatalf("a start beside a guest that lives: %+v, %v", rep, err)
	}
	if asked != maxTries {
		t.Fatal(asked)
	}
	c.before = nil
	r := c.runner()
	r.Again = []string{"gb"}
	if rep := c.off(r); !rep.Drained {
		t.Fatalf("%+v", rep)
	}
}

// Whatever time is left: no step begins that does not fit, the order holds, and later calls end what is left.
func TestABatteryOfAnySize(t *testing.T) {
	short := 0
	for left := 1 * time.Second; left < 700*time.Second; left += 7 * time.Second {
		c := newCluster(t)
		r := c.runner()
		r.Say = nil
		r.Remaining = left
		began := c.now
		rep, err := r.Off(t.Context())
		if err != nil {
			short++
			if !errors.Is(err, ErrDeadline) || rep.Complete || c.now.Sub(began) > left {
				t.Fatalf("%v: %+v, %v, after %v", left, rep, err, c.now.Sub(began))
			}
			if rep.Phase == Draining && (!c.up["da"] || !c.up["db"] || !c.up["dc"]) {
				t.Fatalf("%v: a daemon ended in the drain", left)
			}
		}
		if rep := c.off(c.runner()); !rep.Drained {
			t.Fatalf("%v: %+v", left, rep)
		}
	}
	if short < 5 || short > 90 {
		t.Fatalf("%d of 100 were too short", short)
	}
}

// An observation that fails, or says something else, is never a stop.
func TestUnknownIsNotDown(t *testing.T) {
	for _, word := range []string{"", "Down", "down down", "up", "up a b", "up \x01"} {
		c := newCluster(t)
		c.before = func(x Target, _ string) (bool, error) {
			if x.Name == "gb" {
				c.seeing = func(x Target) (string, error) {
					if x.Name == "gb" {
						if word == "" {
							return "", errors.New("no answer")
						}
						return word, nil
					}
					return "", nil
				}
			}
			return true, nil
		}
		rep, err := c.runner().Off(t.Context())
		fails(t, rep, err, ErrWaiting, "it is unknown")
		if !slices.Contains(rep.Unknown, "gb") {
			t.Fatalf("%q: %+v", word, rep)
		}
	}
}

func TestStartsThatAreRefused(t *testing.T) {
	stopped := func(t *testing.T) *cluster {
		c := newCluster(t)
		c.off(c.runner())
		c.did = nil
		return c
	}
	t.Run("a guest runs", func(t *testing.T) {
		c := stopped(t)
		c.up["gb"] = true
		rep, err := c.runner().On(t.Context())
		fails(t, rep, err, ErrOperator, "gb is up")
	})
	t.Run("the launch of before", func(t *testing.T) {
		c := stopped(t)
		c.after = func(x Target, op string) error {
			if op == Start {
				c.starts[x.Name] = 1
			}
			return nil
		}
		rep, err := c.runner().On(t.Context())
		fails(t, rep, err, ErrOperator, "which is the one before the power-off")
	})
	t.Run("an older disk", func(t *testing.T) {
		c := stopped(t)
		c.written[nodeC] = 30
		rep, err := c.runner().On(t.Context())
		fails(t, rep, err, ErrOperator, "journal j-"+nodeC+" ends at 30, and had 50")
		if strings.Contains(c.order(), "takeover") {
			t.Fatal(c.order())
		}
	})
	t.Run("another volume", func(t *testing.T) {
		c := stopped(t)
		c.status = func(_ string, l *admin.ReplicationLag) { l.Takeover.Loaded.Volume = nodeA }
		rep, err := c.runner().On(t.Context())
		fails(t, rep, err, ErrOperator, "has volume")
	})
	t.Run("the sequencer comes up by itself", func(t *testing.T) {
		c := stopped(t)
		c.after = func(x Target, op string) error {
			if x.Name == "dc" && op == Start {
				c.up["da"] = true
			}
			return nil
		}
		rep, err := c.runner().On(t.Context())
		fails(t, rep, err, ErrOperator, "da is up")
	})
	t.Run("the takeover asks for the stop of another launch", func(t *testing.T) {
		for _, a := range []admin.TakeoverApproval{{Stop: true, Node: nodeA, Launch: guestID("ga-1")}, {Stop: true, Node: nodeB, Launch: guestID("ga-2")}} {
			c := stopped(t)
			c.status = func(_ string, l *admin.ReplicationLag) {
				if x := l.Takeover.Controller; x != nil && x.Attempt != "" {
					x.Over, x.State, x.Approval = false, "WAITING", &a
				}
			}
			rep, err := c.runner().On(t.Context())
			fails(t, rep, err, ErrOperator, "the only stop here is that of launch "+guestID("ga-2")+" of ga")
		}
	})
	t.Run("the takeover fails", func(t *testing.T) {
		c := stopped(t)
		c.status = func(_ string, l *admin.ReplicationLag) {
			if x := l.Takeover.Controller; x != nil && x.Over {
				x.State = "ENDED"
			}
		}
		rep, err := c.runner().On(t.Context())
		fails(t, rep, err, ErrOperator, "ended as ENDED")
		// A person ends it with an attempt of their own, and the harness goes on behind that one.
		c.status, c.attempt = nil, "another"
		if c.starts["gb"] != 2 {
			t.Fatal("the pair was started again")
		}
		c.did = nil
		if rep := c.on(c.runner()); strings.Contains(c.order(), "takeover") || rep.Phase != Serving {
			t.Fatal(c.order())
		}
	})
	t.Run("a write is missing", func(t *testing.T) {
		c := stopped(t)
		c.before = func(_ Target, op string) (bool, error) { return op != Verify, errors.New("file 7 is older") }
		rep, err := c.runner().On(t.Context())
		fails(t, rep, err, ErrOperator, "file 7 is older")
	})
}

// The first starts of the takeover are refused, as something passes by itself; and it waits for a person longer than one call has time.
func TestATakeoverThatTakesItsTime(t *testing.T) {
	c := newCluster(t)
	c.off(c.runner())
	refused := 0
	c.before = func(_ Target, op string) (bool, error) {
		if op == Takeover && refused < 3 {
			refused++
			return false, errors.New("exit status 1")
		}
		return true, nil
	}
	waits := true
	c.status = func(_ string, l *admin.ReplicationLag) {
		if x := l.Takeover.Controller; waits && x != nil && x.Attempt != "" {
			x.Over, x.State, x.Approval = false, "WAITING(approval)", &admin.TakeoverApproval{File: "approval/x-1", Node: nodeA}
		}
	}
	r := c.runner()
	r.Remaining = 1500 * time.Second
	rep, err := r.On(t.Context())
	fails(t, rep, err, ErrWaiting, "a person has to write approval/x-1 for node "+nodeA)
	waits = false
	c.on(c.runner())
	if n := strings.Count(c.order(), "takeover dc"); n != 1 || refused != 3 {
		t.Fatalf("%d starts, %d refused", n, refused)
	}
}

// The machine of the harness dies: the state has the beginning of a step and no end.
func TestACrashOfTheHarness(t *testing.T) {
	for _, happened := range []bool{false, true} {
		for _, at := range strings.Split(offOrder, ", ") {
			c := newCluster(t)
			dies := true
			crash := func(x Target, op string) {
				if dies && op+" "+x.Name == at {
					dies = false
					panic("crash")
				}
			}
			c.before = func(x Target, op string) (bool, error) {
				if !happened {
					crash(x, op)
				}
				return true, nil
			}
			c.after = func(x Target, op string) error { crash(x, op); return nil }
			r := c.runner()
			func() {
				defer func() {
					if recover() == nil {
						t.Fatal("no crash at " + at)
					}
					_ = r.close()
				}()
				_, _ = r.Off(t.Context())
			}()
			last := r.Steps[len(r.Steps)-1]
			if last.Op+" "+last.Target != at || !last.Ended.IsZero() {
				t.Fatalf("%+v at %s", last, at)
			}
			if rep := c.off(c.runner()); !rep.Drained || c.order() != offOrder {
				t.Fatalf("%s, happened %t: %+v\n%s", at, happened, rep, c.order())
			}
		}
	}
}

func TestOneHarnessAndOneManifest(t *testing.T) {
	c := newCluster(t)
	first := c.runner()
	if err := first.begin(true); err != nil {
		t.Fatal(err)
	}
	if _, err := c.runner().Off(t.Context()); err == nil || !strings.Contains(err.Error(), "another harness") {
		t.Fatal(err)
	}
	if err := first.close(); err != nil {
		t.Fatal(err)
	}
	other := c.runner()
	other.Manifest.Seconds++
	if _, err := other.Off(t.Context()); !errors.Is(err, ErrOther) || len(c.did) != 0 {
		t.Fatal(err)
	}
	unknown := c.runner()
	unknown.Again = []string{"nobody"}
	if _, err := unknown.Off(t.Context()); err == nil {
		t.Fatal("a name that nobody has")
	}
	if rep, err := c.runner().Look(t.Context()); err != nil || rep.Phase != Planned || len(rep.Up) != len(c.m.Targets) || len(c.did) != 0 {
		t.Fatalf("%+v, %v", rep, err)
	}
}

func TestEveryDaemonIsNamedByTheManifestOnly(t *testing.T) {
	m := manifest(t.TempDir())
	x := Commands{m}
	if out, err := x.Run(t.Context(), m.Targets[0], Observe); err != nil || string(out) != "observe user\n" {
		t.Fatalf("%q, %v", out, err)
	}
	other := m.Targets[0]
	other.Commands = map[string][]string{Observe: {"/bin/echo", "another"}}
	if out, err := x.Run(t.Context(), other, Observe); err != nil || string(out) != "observe user\n" {
		t.Fatalf("a command from outside runs: %q, %v", out, err)
	}
	other.Name = "r9"
	if _, err := x.Run(t.Context(), other, Observe); !errors.Is(err, ErrTarget) {
		t.Fatal(err)
	}
	if _, err := x.Run(t.Context(), m.Targets[0], Takeover); !errors.Is(err, ErrTarget) {
		t.Fatal(err)
	}
}

func TestCommandsEndInTime(t *testing.T) {
	m := manifest(t.TempDir())
	m.Targets[0].Commands[Stop] = []string{"/bin/sh", "-c", "echo said >&2; sleep 60 & wait"}
	ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancel()
	began := time.Now()
	_, err := Commands{m}.Run(ctx, m.Targets[0], Stop)
	if !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "said") || time.Since(began) > 4*time.Second {
		t.Fatalf("%v after %v", err, time.Since(began))
	}
}

// Each word of the status that stands against a clean stop, alone.
func TestEachWordHoldsTheDrain(t *testing.T) {
	good := func() admin.ReplicationLag {
		e := admin.LagEntry{ReplicaNode: nodeB, StreamOrigin: nodeA, StreamJournal: "j", OwedTail: 5, Through: 5, State: "CURRENT"}
		f := e
		f.ReplicaNode = nodeC
		return admin.ReplicationLag{Enabled: true, Converged: true, EtcdGate: &admin.EtcdGate{State: "OPEN"}, Takeover: &admin.Takeover{}, Entries: []admin.LagEntry{e, f}}
	}
	others := []string{nodeB, nodeC}
	if l := lookAt(good(), nodeA, others); len(l.holds) != 0 || len(l.tails) != 2 {
		t.Fatalf("%+v", l)
	}
	for name, change := range map[string]func(*admin.ReplicationLag){
		"enabled":       func(l *admin.ReplicationLag) { l.Enabled = false },
		"stopped":       func(l *admin.ReplicationLag) { l.Stopped = "x" },
		"converged":     func(l *admin.ReplicationLag) { l.Converged = false },
		"cut":           func(l *admin.ReplicationLag) { l.LastPassCut = true },
		"disconnected":  func(l *admin.ReplicationLag) { l.Disconnected = []string{nodeB} },
		"more of them":  func(l *admin.ReplicationLag) { l.DisconnectedOmitted = 1 },
		"omitted":       func(l *admin.ReplicationLag) { l.Omitted = 1 },
		"copies":        func(l *admin.ReplicationLag) { l.Copies = make([]admin.RefusedCopy, 1) },
		"more copies":   func(l *admin.ReplicationLag) { l.CopiesOmitted = 1 },
		"marked":        func(l *admin.ReplicationLag) { l.Marked = make([]admin.MarkedJournal, 1) },
		"more marked":   func(l *admin.ReplicationLag) { l.MarkedOmitted = 1 },
		"marks unread":  func(l *admin.ReplicationLag) { l.MarkedUnread = "x" },
		"earlier":       func(l *admin.ReplicationLag) { l.EarlierUnknown = "x" },
		"not installed": func(l *admin.ReplicationLag) { l.NotInstalled = &admin.NotInstalled{} },
		"no gate":       func(l *admin.ReplicationLag) { l.EtcdGate = nil },
		"closed gate":   func(l *admin.ReplicationLag) { l.EtcdGate.State = "CLOSED" },
		"partner wait":  func(l *admin.ReplicationLag) { l.Transactions = &admin.Transactions{PartnerWait: &admin.PartnerWait{}} },
		"restart":       func(l *admin.ReplicationLag) { l.Transactions = &admin.Transactions{Restart: "x"} },
		"no takeover":   func(l *admin.ReplicationLag) { l.Takeover = nil },
		"stopped by it": func(l *admin.ReplicationLag) { l.Takeover.Stopped = &admin.HeldAlso{} },
		"never again":   func(l *admin.ReplicationLag) { l.Takeover.Restart = "x" },
		"an attempt":    func(l *admin.ReplicationLag) { l.Takeover.Controller = &admin.TakeoverController{Attempt: "x"} },
		"state":         func(l *admin.ReplicationLag) { l.Entries[1].State = "UNKNOWN" },
		"behind":        func(l *admin.ReplicationLag) { l.Entries[1].FramesBehind = 1 },
		"through":       func(l *admin.ReplicationLag) { l.Entries[1].Through = 4 },
		"hole":          func(l *admin.ReplicationLag) { l.Entries[1].FirstHole = 3 },
		"one replica":   func(l *admin.ReplicationLag) { l.Entries = l.Entries[:1] },
		"not its own":   func(l *admin.ReplicationLag) { l.Entries[1].StreamOrigin = nodeB },
	} {
		l := good()
		change(&l)
		if got := lookAt(l, nodeA, others); len(got.holds) == 0 {
			t.Errorf("%s holds nothing", name)
		}
	}
}

func TestTwoPassesLieBetweenTheLooks(t *testing.T) {
	at := func(passes uint64) map[string]look {
		return map[string]look{nodeA: {passes: passes, tails: []Tail{{Origin: nodeA, Journal: "j", At: nodeB, Through: 5}}}}
	}
	for passes, want := range map[uint64]bool{6: false, 7: false, 8: false, 9: true} {
		if _, ok := settled(at(7), at(passes)); ok != want {
			t.Errorf("7 and %d: %t", passes, ok)
		}
	}
}

// What is wrong before the first effect stops nothing at all.
func TestNothingStopsWithAWrongPlan(t *testing.T) {
	for text, change := range map[string]func(*cluster){
		"has volume": func(c *cluster) {
			c.status = func(_ string, l *admin.ReplicationLag) { l.Takeover.Loaded.Volume = nodeA }
		},
		"does not serve": func(c *cluster) {
			c.status = func(n string, l *admin.ReplicationLag) {
				if n == nodeB {
					l.EtcdGate.State = "CLOSED"
				}
			}
		},
		"no takeover is at work": func(c *cluster) {
			c.status = func(n string, l *admin.ReplicationLag) {
				if n == nodeC {
					l.Takeover.Controller.State = "LOG_UNREADABLE"
				}
			}
		},
		"no takeover is at work: RUNNING x": func(c *cluster) {
			c.status = func(n string, l *admin.ReplicationLag) {
				if n == nodeC {
					l.Takeover.Controller = &admin.TakeoverController{Attempt: "x", State: "RUNNING"}
				}
			}
		},
		"no takeover could follow": func(c *cluster) {
			c.plan = func(p *admin.TakeoverPlan) error {
				p.Blocks = []admin.PlanLine{{Name: "NO_ROOM_FOR_SUCCESSOR"}}
				return errors.New("exit status 1")
			}
		},
		"the roles are not those": func(c *cluster) {
			c.plan = func(p *admin.TakeoverPlan) error { p.Found.A, p.Found.B = p.Found.B, p.Found.A; return nil }
		},
		"begins with a cluster that runs": func(c *cluster) { c.up["gb"] = false },
	} {
		c := newCluster(t)
		change(c)
		rep, err := c.runner().Off(t.Context())
		if err == nil || !strings.Contains(err.Error(), text) || rep.Phase != Planned || len(c.did) != 0 {
			t.Errorf("%s: %+v, %v, %s", text, rep, err, c.order())
		}
	}
}

// A guest that somebody started again between the calls is not stopped.
func TestAGuestInAnotherLaunch(t *testing.T) {
	c := newCluster(t)
	r := c.runner()
	r.Say = func(s string) {
		if s == string(GuestStopping) {
			c.starts["ga"]++
		}
	}
	rep, err := r.Off(t.Context())
	fails(t, rep, err, ErrOperator, "somebody started it")
	if strings.Contains(c.order(), "stop ga") {
		t.Fatal(c.order())
	}
}

// The clients are let in only once the node that came back has all copies, and what nobody can say is not started.
func TestWaitsOfTheStart(t *testing.T) {
	c := newCluster(t)
	c.off(c.runner())
	c.after = func(x Target, op string) error {
		if x.Name == "da" && op == Start {
			c.written[nodeB] += 1e6
		}
		return nil
	}
	rep, err := c.runner().On(t.Context())
	fails(t, rep, err, ErrWaiting, "not every copy is there yet")
	if strings.Contains(c.order(), "start user") || rep.Phase != Returning {
		t.Fatal(c.order())
	}
	c = newCluster(t)
	c.off(c.runner())
	c.after = func(x Target, op string) error {
		if x.Name == "gb" {
			c.seeing = func(x Target) (string, error) {
				if x.Name == "gc" {
					return "?", nil
				}
				return "", nil
			}
		}
		return nil
	}
	rep, err = c.runner().On(t.Context())
	fails(t, rep, err, ErrOperator, "nobody can say whether gc runs")
	if strings.Contains(c.order(), "start gc") {
		t.Fatal(c.order())
	}
}

// The partner goes down in the takeover. A person starts it again and says so, and the harness goes on.
func TestThePairGoesDownInTheTakeover(t *testing.T) {
	c := newCluster(t)
	c.off(c.runner())
	waits := true
	c.status = func(_ string, l *admin.ReplicationLag) {
		if x := l.Takeover.Controller; waits && x != nil && x.Attempt != "" {
			x.Over, x.State, x.Approval = false, "WAITING(survey)", nil
		}
	}
	c.after = func(_ Target, op string) error {
		if op == Takeover {
			c.up["gb"], c.up["db"] = false, false
		}
		return nil
	}
	rep, err := c.runner().On(t.Context())
	fails(t, rep, err, ErrOperator, "gb went down in the takeover")
	c.up["gb"], c.up["db"], c.starts["gb"], waits = true, true, 3, false
	rep, err = c.runner().On(t.Context())
	if err != nil { // it may have finished by then, and else it asks
		fails(t, rep, err, ErrOperator, "gb runs in launch "+guestID("gb-3")+", and was started in "+guestID("gb-2"))
	}
	r := c.runner()
	r.Again = []string{"gb"}
	c.on(r)
}

// A person started all three guests again while the takeover waited, and says so. The stop is that of the launch that A has now.
func TestAPersonStartedAllGuestsAgain(t *testing.T) {
	c := newCluster(t)
	c.off(c.runner())
	c.after = func(_ Target, op string) error {
		if op == Takeover {
			for _, g := range []string{"ga", "gb", "gc"} {
				c.up[g], c.starts[g] = true, 3
			}
		}
		return nil
	}
	c.status = func(_ string, l *admin.ReplicationLag) {
		if x := l.Takeover.Controller; c.starts["ga"] == 3 && x != nil && x.Attempt != "" {
			x.Over, x.State, x.Approval = false, "WAITING", &admin.TakeoverApproval{Stop: true, Node: nodeA, Launch: guestID("ga-3")}
		}
	}
	rep, err := c.runner().On(t.Context())
	fails(t, rep, err, ErrOperator, guestID("ga-2"))
	r := c.runner()
	r.Again = []string{"ga", "gb", "gc"}
	rep, err = r.On(t.Context())
	fails(t, rep, err, ErrWaiting, "launch "+guestID("ga-3")+", stop true")
}

func TestFilesAreTheReviewedOnes(t *testing.T) {
	file := filepath.Join(t.TempDir(), "observe")
	write := func(text string) {
		if err := os.WriteFile(file, []byte("#!/bin/sh\n"+text+"\n"), 0o700); err != nil { //nolint:gosec // it has to run
			t.Fatal(err)
		}
	}
	write("echo down")
	m := manifest("/x")
	m.Targets[0].Commands[Observe] = []string{file}
	if err := m.Validate(); err == nil || !strings.Contains(err.Error(), "files does not name") {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(file) //nolint:gosec // written above
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(raw)
	m.Files = []File{{file, hex.EncodeToString(sum[:])}}
	if err := m.Validate(); err != nil {
		t.Fatal(err)
	}
	if out, err := (Commands{m}).Run(t.Context(), m.Targets[0], Observe); err != nil || string(out) != "down\n" {
		t.Fatalf("%q, %v", out, err)
	}
	write("echo up x")
	if out, err := (Commands{m}).Run(t.Context(), m.Targets[0], Observe); !errors.Is(err, ErrChanged) || len(out) != 0 {
		t.Fatalf("%q, %v", out, err)
	}
}

func TestProgramsThatHideAnother(t *testing.T) {
	for _, argv := range [][]string{{"/bin/sh", "-c", "x"}, {"/usr/bin/env", "/home/x/stop"}, {"/usr/bin/python3.14", "/x"}, {"/usr/bin/timeout", "9", "/x"}, {"/usr/bin/sudo", "/x"}} {
		m := manifest("/x")
		m.Targets[0].Commands[Stop] = argv
		if err := m.Validate(); err == nil || !strings.Contains(err.Error(), "runs what it is handed") {
			t.Errorf("%v: %v", argv, err)
		}
	}
}

func TestManifestsThatAreRefused(t *testing.T) {
	if err := manifest("/x").Validate(); err != nil {
		t.Fatal(err)
	}
	for text, change := range map[string]func(*Manifest){
		"disposable":                       func(m *Manifest) { m.Disposable = false },
		"version":                          func(m *Manifest) { m.Version = 2 },
		"run":                              func(m *Manifest) { m.Run = "x" },
		"state_dir":                        func(m *Manifest) { m.StateDir = "x" },
		"seconds":                          func(m *Manifest) { m.Seconds = 0 },
		"never more than 120":              func(m *Manifest) { m.Limits.Guest = 121 },
		"limits: drain":                    func(m *Manifest) { m.Limits.Drain = 0 },
		"two targets":                      func(m *Manifest) { m.Targets[1].Name = "user" },
		"one sequencer":                    func(m *Manifest) { m.Targets[7].Role = Partner },
		"the guests":                       func(m *Manifest) { m.Targets[4].Node = vol },
		"no client":                        func(m *Manifest) { m.Targets = m.Targets[2:] },
		"no command for takeover":          func(m *Manifest) { delete(m.Targets[9].Commands, Takeover) },
		"no command for join":              func(m *Manifest) { delete(m.Targets[7].Commands, Join) },
		"no operation \"takeover\"":        func(m *Manifest) { m.Targets[8].Commands[Takeover] = []string{"/x"} },
		"no operation \"reboot\"":          func(m *Manifest) { m.Targets[4].Commands["reboot"] = []string{"/x"} },
		"absolute path":                    func(m *Manifest) { m.Targets[0].Commands[Stop] = []string{"umount", "/x"} },
		"umount -f":                        func(m *Manifest) { m.Targets[0].Commands[Stop] = []string{"/sbin/umount", "-f", "/x"} },
		"umount -N -l":                     func(m *Manifest) { m.Targets[0].Commands[Stop] = []string{"/usr/bin/ssh", "x", "umount -N -l /x"} },
		"kill -9":                          func(m *Manifest) { m.Targets[7].Commands[Stop] = []string{"/usr/bin/ssh", "x", "kill -9 1"} },
		"kill -s KILL":                     func(m *Manifest) { m.Targets[7].Commands[Stop] = []string{"/bin/kill", "-s", "KILL", "1"} },
		"vm poweroff":                      func(m *Manifest) { m.Targets[4].Commands[Stop] = []string{"/usr/local/sbin/vm", "poweroff"} },
		"f3sctl":                           func(m *Manifest) { m.Targets[4].Commands[Stop] = []string{"/usr/local/bin/f3sctl"} },
		"names a machine of production":    func(m *Manifest) { m.Targets[4].Commands[Stop] = []string{"/usr/local/sbin/vm", "stop", "r2"} },
		"this name is not allowed":         func(m *Manifest) { m.Targets[4].Name = "r2" },
		"only a daemon and a guest have a": func(m *Manifest) { m.Targets[0].Node = nodeA },
	} {
		m := manifest("/x")
		change(&m)
		if err := m.Validate(); err == nil || !strings.Contains(err.Error(), text) {
			t.Errorf("%s: %v", text, err)
		}
	}
	m := manifest("/x")
	m.Files = []File{{"/usr/local/sbin/vm", "00"}}
	if err := m.Validate(); err == nil || !strings.Contains(err.Error(), "files:") {
		t.Fatal(err)
	}
	m = manifest("/x")
	m.Targets[4].Commands[Stop] = []string{"/usr/bin/ssh", "ga", "shutdown -p now"}
	if err := m.Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestTheCommandLine(t *testing.T) {
	dir := t.TempDir()
	m := manifest(filepath.Join(dir, "state"))
	m.Limits.Observe = 1
	for _, x := range m.Targets {
		x.Commands[Observe] = []string{"/bin/echo", "down"}
	}
	file := filepath.Join(dir, "manifest.json")
	if err := labrunner.WriteJSON(file, m); err != nil {
		t.Fatal(err)
	}
	var out, said strings.Builder
	if err := CLI(t.Context(), []string{"power-check", "-manifest", file}, &out, &said); err != nil || len(strings.TrimSpace(out.String())) != 64 {
		t.Fatalf("%q, %v", out.String(), err)
	}
	hash := strings.TrimSpace(out.String())
	for _, args := range [][]string{{}, {"power-off"}, {"power-off", "-manifest", file}, {"power-on", "-manifest", file, "-sha256", hash[1:] + "0"}, {"power-x", "-manifest", file}, {"power-status", "-manifest", file}} {
		if err := CLI(t.Context(), args, &out, &said); err == nil {
			t.Errorf("%q goes on", args)
		}
	}
	out.Reset()
	err := CLI(t.Context(), []string{"power-off", "-manifest", file, "-sha256", hash}, &out, &said)
	if !errors.Is(err, ErrOperator) || !strings.Contains(out.String(), `"complete": false`) {
		t.Fatalf("%s, %v", out.String(), err)
	}
	out.Reset()
	if err := CLI(t.Context(), []string{"power-status", "-manifest", file}, &out, &said); err != nil || !strings.Contains(out.String(), `"complete": false`) {
		t.Fatal(err)
	}
}

// A was asked to end by an earlier call. It gives no status any more, or ends only in the next drain: the power-off goes on, and is no clean one.
func TestTheSequencerEndsLate(t *testing.T) {
	asked := func(t *testing.T) *cluster {
		c := newCluster(t)
		c.before = func(x Target, op string) (bool, error) { return x.Name != "da" || op != Stop, nil }
		rep, err := c.runner().Off(t.Context())
		fails(t, rep, err, ErrWaiting, "stop of da had no effect")
		c.before = nil
		return c
	}
	t.Run("no status", func(t *testing.T) {
		c := asked(t)
		c.mute = nodeA
		if rep := c.off(c.runner()); rep.Drained || !strings.Contains(strings.Join(rep.Unclean, " "), "gives no status") {
			t.Fatalf("%+v", rep)
		}
	})
	t.Run("in the drain", func(t *testing.T) {
		c := asked(t)
		c.up["user"] = true
		rep, err := c.runner().Off(t.Context())
		fails(t, rep, err, ErrWaiting, "user is up")
		c.up["da"] = false
		if rep := c.off(c.runner()); rep.Drained || !strings.Contains(strings.Join(rep.Unclean, " "), "da ended late") {
			t.Fatalf("%+v", rep)
		}
	})
}

// What nobody can say, or ends by itself, around the first stop.
func TestAroundTheFirstStop(t *testing.T) {
	unknown := func(c *cluster, name string) {
		c.seeing = func(x Target) (string, error) {
			if x.Name == name {
				return "?", nil
			}
			return "", nil
		}
	}
	t.Run("the partner is unknown before it", func(t *testing.T) {
		c := newCluster(t)
		rep, err := c.saying(string(StorageStopping), func() { unknown(c, "db") }).Off(t.Context())
		fails(t, rep, err, ErrWaiting, "nobody can say whether db runs")
		if !c.up["da"] {
			t.Fatal(c.order())
		}
	})
	t.Run("the partner is unknown in the drain", func(t *testing.T) {
		c := newCluster(t)
		rep, err := c.saying(string(Draining), func() { unknown(c, "db") }).Off(t.Context())
		fails(t, rep, err, ErrWaiting, "nobody can say whether db runs")
	})
	t.Run("the sequencer ends by itself before it", func(t *testing.T) {
		c := newCluster(t)
		rep, err := c.saying(string(StorageStopping), func() { c.up["da"] = false }).Off(t.Context())
		fails(t, rep, err, ErrOperator, "da went down before the first stop")
		if !c.up["db"] || !c.up["dc"] {
			t.Fatal(c.order())
		}
	})
	t.Run("no time for the last look", func(t *testing.T) {
		c := newCluster(t)
		c.lag = 0
		c.copied = map[string]uint64{nodeA: 90, nodeB: 40, nodeC: 50}
		r := c.runner()
		r.Say = func(s string) {
			if s == string(StorageStopping) {
				r.end = c.now.Add(100 * time.Second) // enough for the stop, and not for the look
			}
		}
		rep, err := r.Off(t.Context())
		fails(t, rep, err, ErrDeadline, "the last look")
		if !c.up["da"] {
			t.Fatal(c.order())
		}
	})
	t.Run("the leader is unknown behind it", func(t *testing.T) {
		c := newCluster(t)
		c.after = func(x Target, op string) error {
			if x.Name == "da" && op == Stop {
				unknown(c, "dc")
			}
			return nil
		}
		rep, err := c.runner().Off(t.Context())
		fails(t, rep, err, ErrWaiting, "nobody can say whether dc runs")
		c.seeing = nil
		if rep := c.off(c.runner()); rep.Drained {
			t.Fatalf("%+v", rep)
		}
	})
	t.Run("both of the pair end behind it", func(t *testing.T) {
		c := newCluster(t)
		c.after = func(x Target, op string) error {
			if x.Name == "da" && op == Stop {
				c.up["db"], c.up["dc"] = false, false
			}
			return nil
		}
		if rep := c.off(c.runner()); rep.Drained {
			t.Fatalf("%+v", rep)
		}
	})
}

// The attempt that the leader ended before the power-off is none of this start.
func TestAnAttemptFromBeforeThePowerOff(t *testing.T) {
	c := newCluster(t)
	c.status = func(_ string, l *admin.ReplicationLag) {
		if x := l.Takeover.Controller; x != nil && x.Attempt == "" {
			x.Attempt, x.State, x.Over = "of-last-year", "FINISHED", true
		}
	}
	c.off(c.runner())
	c.on(c.runner())
	if !strings.Contains(c.order(), "takeover dc") {
		t.Fatal(c.order())
	}
}

func TestAPlanThatFails(t *testing.T) {
	c := newCluster(t)
	c.plan = func(*admin.TakeoverPlan) error { return errors.New("exit status 2") }
	rep, err := c.runner().Off(t.Context())
	fails(t, rep, err, ErrWaiting, "exit status 2")
	if len(c.did) != 0 {
		t.Fatal(c.order())
	}
}

// The partner is not what this start gave it, or ends while the node that came back takes its copies.
func TestThePairIsLookedAtToTheEnd(t *testing.T) {
	c := newCluster(t)
	c.off(c.runner())
	c.status = func(_ string, l *admin.ReplicationLag) {
		if x := l.Takeover.Controller; x != nil && x.Attempt != "" {
			x.Over, x.State, x.Approval = false, "WAITING(survey)", nil
		}
	}
	c.after = func(_ Target, op string) error {
		if op == Takeover {
			c.starts["gb"]++
		}
		return nil
	}
	rep, err := c.runner().On(t.Context())
	fails(t, rep, err, ErrOperator, "gb runs in launch "+guestID("gb-3"))

	c = newCluster(t)
	c.off(c.runner())
	c.after = func(x Target, op string) error {
		if x.Name == "da" && op == Start {
			c.up["db"] = false
		}
		return nil
	}
	rep, err = c.runner().On(t.Context())
	fails(t, rep, err, ErrOperator, "db went down in the takeover")
}

// A start that is refused, as without a grant, says so at once and does not wait for the whole limit.
func TestARefusedStartIsSaidSoon(t *testing.T) {
	c := newCluster(t)
	c.off(c.runner())
	c.before = func(x Target, op string) (bool, error) {
		if x.Name == "gb" && op == Start {
			return false, errors.New("the guard has no grant")
		}
		return true, nil
	}
	began := c.now
	rep, err := c.runner().On(t.Context())
	fails(t, rep, err, ErrWaiting, "the guard has no grant")
	if d := c.now.Sub(began); d > time.Minute {
		t.Fatalf("it took %s", d)
	}
}

type hangs struct{ Executor }

func (h hangs) Run(ctx context.Context, _ Target, _ string) ([]byte, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

func TestTheReportEnds(t *testing.T) {
	c := newCluster(t)
	c.m.Limits.Observe = 1
	c.off(c.runner())
	r := c.runner()
	r.Executor = hangs{c}
	began := time.Now()
	rep, err := r.Look(t.Context())
	if d := time.Since(began); err != nil || len(rep.Unknown) != len(c.m.Targets) || d > 5*time.Second {
		t.Fatalf("%s, %+v, %v", d, rep, err)
	}
}
