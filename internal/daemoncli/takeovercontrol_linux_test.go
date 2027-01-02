//go:build linux

package daemoncli

// takeover-start and takeover-end at real daemons with a real etcd that has its access control on (T9 of task ad5,
// slice 9e). The whole proof, with kills and lost power, is slice 9f.

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/recovery/etcdgate"
	"git.buetow.org/homelabfs/internal/recovery/takeover"
	"git.buetow.org/homelabfs/internal/recovery/tornwitness"
	"git.buetow.org/homelabfs/internal/recovery/transition"
)

const throughD5 = "WAITING(close-not-built)"

// commandLab is three daemons that serve, with the certificate of a controller at B and C.
type commandLab struct{ *planLab }

func newCommandLab(t *testing.T) *commandLab {
	t.Helper()
	l := &commandLab{newPlanLab(t, nil)}
	for _, m := range []int{1, 2} {
		l.set(m, func(c *Config) {
			c.AllOriginTakeoverEtcdCert, c.AllOriginTakeoverEtcdKey = l.e.pki.identity(t, "controller", false)
		})
	}
	return l
}

// gated gives every daemon the etcd gate, but not one that has no certificate of a controller.
func (l *commandLab) gated() {
	l.t.Helper()
	for m := range l.configs {
		if m == 0 || m == 3 {
			l.set(m, func(c *Config) {
				c.AllOriginTakeoverEtcdCert, c.AllOriginTakeoverEtcdKey = l.e.pki.identity(l.t, "controller", false)
			})
		}
	}
	for m := range l.configs {
		l.set(m, func(c *Config) { c.AllOriginEtcdGate = c.AllOriginTakeoverEtcdCert != "" })
	}
}

// opens gives etcd its access control, and waits for the gates. The authority is registered.
func (l *commandLab) opens() {
	l.t.Helper()
	l.e.withRoles(l.t)
	l.areOpen()
}

func (l *commandLab) areOpen() {
	l.t.Helper()
	for m, c := range l.admitted() {
		if !c.AllOriginEtcdGate {
			continue
		}
		eventually(l.t, "the gate of "+nameOf(m)+" opens", func() error {
			r, err := admin.Call(l.t.Context(), filepath.Join(c.ControlDir, serveAdminSocket), admin.Request{Version: 1, Operation: "replication-lag"})
			if err != nil {
				return err
			}
			if g := r.ReplicationLag.EtcdGate; g == nil || g.State != etcdgate.Open {
				return fmt.Errorf("%+v", g)
			}
			return nil
		})
	}
}

// upTo brings the daemons to where only the loss of A is missing: a registered authority, open gates, and a checkpoint of A at
// B and C.
func (l *commandLab) upTo(opts serveOptions) {
	l.t.Helper()
	l.gated()
	policy := livePolicy(l.t, l.e.client(coord.Operator), l.serveCluster)
	l.up(opts)
	l.register(policy)
	l.opens()
	l.writesUntil(1, 0)
	for _, m := range []int{1, 2} {
		l.copyCheckpoint(m)
	}
	l.writes(2)
	for _, m := range []int{1, 2} {
		l.becomes("no block", m)
	}
}

// give runs one of the two commands at daemon m.
func (l *commandLab) give(m int, name string, args ...string) (admin.TakeoverReply, string, error) {
	l.t.Helper()
	var out, warned bytes.Buffer
	err := Run(l.t.Context(), append([]string{name, "--config", configName(l.configs[m])}, args...), &out, &warned)
	var r admin.TakeoverReply
	if out.Len() > 0 {
		if e := json.Unmarshal(out.Bytes(), &r); e != nil {
			l.t.Fatalf("%v: %s", e, out.String())
		}
	}
	return r, warned.String(), err
}

func (l *commandLab) begins(m int, more ...string) string {
	l.t.Helper()
	r, warned, err := l.give(m, "takeover-start", append(l.named(), more...)...)
	if err != nil || r.Attempt == "" || r.Node != l.configs[m].NodeID || r.Controller == nil || r.Controller.Attempt != r.Attempt {
		l.t.Fatalf("%+v, %v", r, err)
	}
	if !strings.Contains(warned, "Do not stop or restart the daemons of B and of C") {
		l.t.Fatal(warned)
	}
	return r.Attempt
}

func (l *commandLab) ends(m int, attempt string) (admin.TakeoverReply, error) {
	l.t.Helper()
	r, _, err := l.give(m, "takeover-end", "--volume", l.configs[m].VolumeID, "--attempt", attempt)
	return r, err
}

// controller is what the status of daemon m says of its controller.
func (l *commandLab) controller(m int) *admin.TakeoverController {
	l.t.Helper()
	name := filepath.Join(l.configs[m].ControlDir, serveAdminSocket)
	ask := func() (admin.Response, error) {
		return admin.Call(l.t.Context(), name, admin.Request{Version: 1, Operation: "replication-lag"})
	}
	r, err := ask()
	for n := 0; proofRace && n < 10 && errors.Is(err, os.ErrDeadlineExceeded); n++ { // over a full view each step takes minutes then, and an answer more than its 5 s
		r, err = ask()
	}
	if err != nil || r.ReplicationLag == nil || r.ReplicationLag.Takeover == nil {
		l.t.Fatalf("%+v, %v", r, err)
	}
	return r.ReplicationLag.Takeover.Controller
}

func (l *commandLab) comesTo(m int, what string, is func(*admin.TakeoverController) bool) *admin.TakeoverController {
	l.t.Helper()
	var c *admin.TakeoverController
	said := ""
	for end := time.Now().Add(5 * time.Minute); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if c = l.controller(m); is(c) {
			return c
		}
		if now := c.Step + " " + c.State; now != said { // the time is for each step: how many there are says nothing about one that hangs
			said, end = now, time.Now().Add(5*time.Minute)
		}
	}
	raw, _ := json.Marshal(c)
	l.t.Fatalf("%s: %s", what, raw)
	return nil
}

func refusedWith(r admin.TakeoverReply, err error, names ...string) bool {
	return errors.Is(err, errTakeoverRefused) && r.Attempt == "" && slices.Equal(planNamesOf(r.Refused), names)
}

func released() serveOptions {
	opts := everyFourSlots()
	opts.grants, opts.etcdTimeout = nil, 5*time.Second
	return opts
}

func anyTakeover() serveOptions {
	opts := released()
	opts.unfinishedTakeover = true
	return opts
}

// reserved is the attempt that etcd has for the volume, read with the rights of a controller.
func (l *commandLab) reserved(m int) string {
	l.t.Helper()
	c, err := openController(l.t.Context(), l.configs[m], uuidN(1), 5*time.Second)
	if err != nil {
		l.t.Fatal(err)
	}
	defer func() { _ = c.Close() }()
	r, err := c.GetReservation(l.t.Context(), uuidN(7))
	if errors.Is(err, coord.ErrNotFound) {
		return ""
	} else if err != nil {
		l.t.Fatal(err)
	}
	return r.Reservation.Attempt.String()
}

// A is lost. A command at C brings an attempt to D5 without the command that began it: B and C are stopped. The next one has
// to name it, and gets there too. After a restart of C the attempt is there, and nobody goes on with it.
func TestTheCommandBringsATakeoverToD5(t *testing.T) {
	l := newCommandLab(t)
	l.upTo(anyTakeover())
	l.stopOne(0)
	if r, _, err := l.give(1, "takeover-start", l.named()...); !refusedWith(r, err, takeover.BlockOnB) {
		t.Fatalf("at B: %+v, %v", r, err)
	}
	if c := l.controller(2); c == nil || c.State != "NO_ATTEMPT" || c.Runs || l.reserved(2) != "" {
		t.Fatalf("%+v", c)
	}
	first := l.begins(2)
	over := func(c *admin.TakeoverController) bool { return c.Over && !c.Runs }
	c := l.comesTo(2, "the end behind D5", over)
	both := []string{l.configs[1].NodeID, l.configs[2].NodeID}
	slices.Sort(both)
	if c.State != throughD5 || c.Attempt != first || !slices.Equal(c.Stopped, both) || c.Since == "" || c.LastError != "" || l.reserved(2) != first {
		t.Fatalf("%+v", c)
	}
	for _, m := range []int{1, 2} {
		if at := l.serves[m].node.AdminTakeover(); at.Stopped == nil {
			t.Fatalf("daemon %d is not stopped: %+v", m, at)
		}
	}
	if _, err := l.serves[2].takeover.attempts.Create(t.Context(), uuidN(88), record.Launch{Node: uuidN(1), Incarnation: uuidN(2)}, transition.AttemptHeader{Trigger: transition.TriggerPlacement,
		Members: []record.UUID{uuidN(7)}, Predecessors: []record.Hash{l.hash}}); !errors.Is(err, transition.ErrOwned) {
		t.Fatalf("a placement of this process does not see the takeover: %v", err)
	}
	if r, _, err := l.give(2, "takeover-start", l.named()...); !refusedWith(r, err, takeover.BlockAttempt) {
		t.Fatalf("%+v, %v", r, err)
	}
	second := l.begins(2, "--supersede", first)
	if c := l.comesTo(2, "the end behind D5 again", func(c *admin.TakeoverController) bool { return over(c) && c.Attempt == second }); c.State != throughD5 || l.reserved(2) != second {
		t.Fatalf("%+v", c)
	}
	l.stopOne(2)
	l.startOne(2, anyTakeover())
	if c := l.controller(2); c.State != "NEEDS_OPERATOR(controller-restarted)" || c.Attempt != second || c.Runs || !c.Over || !slices.Equal(c.Stopped, both) || !strings.Contains(c.Needs, "--supersede") {
		t.Fatalf("%+v", c)
	}
	l.stopOne(2)
	l.repairReadsTheLogs(2)
}

// repairReadsTheLogs: a repair of a journal at a node that took part in a takeover reads what it answered, asked and decided.
func (l *commandLab) repairReadsTheLogs(m int) {
	l.t.Helper()
	extra, err := (&stoppedJournal{c: l.configs[m], configFile: configName(l.configs[m])}).controlRecords(l.t.Context())
	if err != nil {
		l.t.Fatal(err)
	}
	for _, dir := range []string{"participant-v1/", "asks-v1/", "transition-v1/"} {
		if !slices.ContainsFunc(extra, func(e tornwitness.Extra) bool { return strings.HasPrefix(e.Name, dir) && len(e.Data) > 0 }) {
			l.t.Fatalf("nothing of %s was read", dir)
		}
	}
}

// atStep does what as the log of a daemon says that an attempt begins a step: before anybody is asked for it.
type atStep struct {
	step string
	what func()
	once sync.Once
}

func (a *atStep) Write(p []byte) (int, error) {
	if bytes.Contains(p, []byte("an attempt goes on")) && bytes.Contains(p, []byte(`"step":"`+a.step+`"`)) {
		a.once.Do(a.what)
	}
	return len(p), nil
}

// B goes away as the attempt comes to D3, so it waits for B. The status says that; a second command has to name the attempt.
// Then takeover-end gives it up, or the daemon of C ends in the middle of it, cleanly, and the next launch asks nobody.
func TestAWaitingTakeoverIsEnded(t *testing.T) {
	for _, by := range []string{"the command", "the end of the daemon"} {
		t.Run(by, func(t *testing.T) {
			l := newCommandLab(t)
			l.upTo(anyTakeover())
			l.stopOne(0)
			l.serves[2].takeover.log = slog.New(slog.NewJSONHandler(&atStep{step: "D3", what: func() { l.stopOne(1) }}, nil))
			first := l.begins(2)
			c := l.comesTo(2, "a wait for B", func(c *admin.TakeoverController) bool { return strings.HasPrefix(c.State, "WAITING(no-answer:") })
			if c.Step != "D3" || !c.Runs || c.Over || !strings.Contains(c.State, l.configs[1].NodeID) || c.Detail == "" || c.Since == "" || !strings.Contains(c.Needs, "takeover-end") {
				t.Fatalf("%+v", c)
			}
			if r, _, err := l.give(2, "takeover-start", l.named()...); !refusedWith(r, err, takeover.BlockAttempt) || !r.Controller.Runs {
				t.Fatalf("%+v, %v", r, err)
			}
			if by == "the command" {
				if r, err := l.ends(2, uuidN(77).String()); err == nil || r.Attempt != "" || !l.controller(2).Runs {
					t.Fatalf("another attempt: %+v, %v", r, err)
				}
				if r, err := l.ends(2, first); err != nil || r.Controller.State != "NEEDS_OPERATOR(ended-by-a-command)" || r.Controller.Runs || !r.Controller.Over {
					t.Fatalf("%+v, %v", r.Controller, err)
				}
				return
			}
			l.stopOne(2) // it fails the test unless the end is clean
			l.startOne(2, anyTakeover())
			if c := l.controller(2); c.State != "NEEDS_OPERATOR(controller-restarted)" || c.Attempt != first || c.Runs || len(c.Stopped) == 0 {
				t.Fatalf("%+v", c)
			}
			if r, err := l.ends(2, first); err != nil || !r.Controller.Over {
				t.Fatalf("%+v, %v", r, err)
			}
		})
	}
}

// As the daemon is released: with the certificate every start is refused by one name, without it both commands are by another.
// Nothing is reserved, no node is stopped, and the audit has each command.
func TestTheReleasedDaemonBeginsNoTakeover(t *testing.T) {
	l := newCommandLab(t)
	l.set(1, func(c *Config) { c.AllOriginTakeoverEtcdCert, c.AllOriginTakeoverEtcdKey = "", "" })
	l.upTo(released())
	l.stopOne(0)
	if r, _, err := l.give(2, "takeover-start", l.named()...); !refusedWith(r, err, takeoverNotBuilt) || !strings.Contains(r.Refused[0].Needs, takeover.RestartCost) {
		t.Fatalf("%+v, %v", r, err)
	}
	if _, err := l.ends(2, uuidN(77).String()); err == nil || !strings.Contains(err.Error(), takeover.ErrNoAttempt.Error()) {
		t.Fatal(err)
	}
	if r, _, err := l.give(1, "takeover-start", append(l.named(), "--on-b")...); !refusedWith(r, err, takeover.BlockNoClient) || r.Controller != nil {
		t.Fatalf("%+v, %v", r, err)
	}
	if r, err := l.ends(1, uuidN(77).String()); !errors.Is(err, errTakeoverRefused) || r.Refused[0].Name != takeover.BlockNoClient {
		t.Fatalf("%+v, %v", r, err)
	}
	if _, err := os.Stat(filepath.Join(l.configs[1].ControlDir, "asks-v1")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a daemon without the certificate has a log: %v", err)
	}
	if c := l.controller(1); c != nil {
		t.Fatalf("%+v", c)
	}
	if got := l.reserved(2); got != "" {
		t.Fatal(got)
	}
	for _, m := range []int{1, 2} {
		if at := l.serves[m].node.AdminTakeover(); at.Stopped != nil || len(at.Attempts) != 0 {
			t.Fatalf("daemon %d: %+v", m, at)
		}
		raw, err := os.ReadFile(filepath.Join(l.configs[m].ControlDir, serveAdminAudit))
		if err != nil || bytes.Count(raw, []byte(`"outcome":"requested"`)) != 2 || bytes.Count(raw, []byte(`"outcome":"rejected"`)) != 2 {
			t.Fatalf("daemon %d: %v\n%s", m, err, raw)
		}
	}
}

// The look of the controller, through the socket: each thing that stands against a takeover has its name, and nothing is written.
// No node has the etcd gate here, and each of the two that are asked says so.
func TestARefusedTakeoverCommandAtADaemon(t *testing.T) {
	l := newCommandLab(t)
	opts := planOptions()
	opts.unfinishedTakeover = true
	policy := livePolicy(t, l.e.client(coord.Operator), l.serveCluster)
	l.up(opts)
	l.writes(6)
	l.register(policy)
	l.becomes("registered", 2, nameless)
	l.becomes("registered", 1, nameless)
	l.e.withRoles(t)
	with := func(i int, v string) []string { a := l.named(); a[i] = v; return a }
	for what, x := range map[string]struct {
		args []string
		want []string
	}{
		"no checkpoint":     {l.named(), []string{normalnode.BlockNamelessEnd, takeover.BlockNoGate}},
		"another lost node": {with(3, l.configs[1].NodeID), []string{normalnode.BlockLostNode}},
		"another authority": {with(5, strings.Repeat("0", 64)), []string{normalnode.BlockAuthority}},
	} {
		r, _, err := l.give(2, "takeover-start", x.args...)
		if !errors.Is(err, errTakeoverRefused) || r.Attempt != "" {
			t.Errorf("%s: %+v, %v", what, r, err)
		}
		for _, name := range x.want {
			if !slices.Contains(planNamesOf(r.Refused), name) {
				t.Errorf("%s: %v", what, planNamesOf(r.Refused))
			}
		}
	}
	r, _, _ := l.give(2, "takeover-start", l.named()...)
	if n := len(slices.DeleteFunc(planNamesOf(r.Refused), func(name string) bool { return name != takeover.BlockNoGate })); n != 2 {
		t.Errorf("%d of the two nodes say that they have no etcd gate: %+v", n, r.Refused)
	}
	for what, args := range map[string][]string{"another volume": with(1, uuidN(8).String()), "no hash": with(5, "zz"), "no node": with(3, "b"), "no attempt": append(l.named(), "--supersede", "x")} {
		if r, _, err := l.give(2, "takeover-start", args...); err == nil || errors.Is(err, errTakeoverRefused) || r.Attempt != "" {
			t.Errorf("%s: %+v, %v", what, r, err)
		}
	}
	if c := l.controller(2); c.State != "NO_ATTEMPT" || l.reserved(2) != "" {
		t.Fatalf("%+v", c)
	}
}
