package daemoncli

import (
	"context"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/recovery/takeover"
	"git.buetow.org/homelabfs/internal/recovery/transition"
)

// aloneWithRights is one daemon that has the certificate of a controller, and an etcd that nobody answers for.
func aloneWithRights(t *testing.T) *serveCluster {
	t.Helper()
	s, pki := newServeCluster(t), newEtcdPKI(t)
	takeoverKeys(t, pki, closedEndpoint(t))(&s.configs[0])
	s.configs[0].AllOriginTakeoverEtcdCert, s.configs[0].AllOriginTakeoverEtcdKey = pki.identity(t, "controller", false)
	writeAllOrigin(t, configName(s.configs[0]), s.configs[0])
	return s
}

func controllerOf(t *testing.T, c Config) *admin.TakeoverController {
	t.Helper()
	r, err := admin.Call(t.Context(), filepath.Join(c.ControlDir, serveAdminSocket), admin.Request{Version: 1, Operation: "replication-lag"})
	if err != nil {
		t.Fatal(err)
	}
	return r.ReplicationLag.Takeover.Controller
}

func endOf(c Config) admin.TakeoverRequest {
	return admin.TakeoverRequest{Operation: admin.OpTakeoverEnd, ExpectedNode: c.NodeID, Volume: c.VolumeID, Attempt: uuidN(77).String()}
}

// A damaged log of the asks does not keep a daemon from its start. The status names the one directory, each command says the
// same, and once it is moved away the next command opens the log. The log of a newer version is not for this one.
func TestTheDaemonStartsWithADamagedTakeoverLog(t *testing.T) {
	s := aloneWithRights(t)
	c := s.configs[0]
	bad := "asks-v1/" + uuidN(1).String() + "/" + uuidN(60).String()
	name := filepath.Join(c.ControlDir, bad, "a00000000000000000001.hfsnask")
	if err := errors.Join(os.MkdirAll(filepath.Dir(name), 0o700), os.WriteFile(name, []byte("no record"), 0o600)); err != nil {
		t.Fatal(err)
	}
	s.startOne(0, takeoverOptions())
	defer func() { s.stopOne(0) }()
	at := controllerOf(t, c)
	if at.State != "LOG_UNREADABLE" || at.Directory != bad || at.Runs || !strings.Contains(at.Needs, "move "+bad+", and nothing else") || at.LastError == "" {
		t.Fatalf("%+v", at)
	}
	socket := filepath.Join(c.ControlDir, serveAdminSocket)
	if _, err := admin.CallTakeoverCommand(t.Context(), socket, endOf(c)); err == nil || !strings.Contains(err.Error(), bad) {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(c.ControlDir, bad), filepath.Join(t.TempDir(), "kept")); err != nil {
		t.Fatal(err)
	}
	if _, err := admin.CallTakeoverCommand(t.Context(), socket, endOf(c)); err == nil || !strings.Contains(err.Error(), takeover.ErrNoAttempt.Error()) {
		t.Fatal(err)
	}
	if at := controllerOf(t, c); at.State != "NO_ATTEMPT" || at.Directory != "" {
		t.Fatalf("%+v", at)
	}
	s.stopOne(0)
	if err := os.Mkdir(filepath.Join(c.ControlDir, "asks-v2"), 0o700); err != nil {
		t.Fatal(err)
	}
	s.startOne(0, takeoverOptions())
	if at := controllerOf(t, c); at.State != "LOG_UNREADABLE" || at.Directory != "" || !strings.Contains(at.Needs, "newer version") {
		t.Fatalf("%+v", at)
	}
}

// Something of the controller hangs at the end of the daemon. The daemon ends as it is and closes nothing, and the status
// answers until then. Its steps are not even asked to end: that is a wait of its own.
func TestTheDaemonEndsBesideAControllerThatHangs(t *testing.T) {
	s := aloneWithRights(t)
	c, err := loadConfig(t.Context(), configName(s.configs[0]))
	if err != nil {
		t.Fatal(err)
	}
	opts := takeoverOptions()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	serve, err := startReplicationServe(ctx, c, slog.New(slog.DiscardHandler), opts)
	if err != nil {
		t.Fatal(err)
	}
	s.serves[0] = serve
	done, in, let := make(chan error, 1), make(chan struct{}), make(chan struct{})
	go func() { done <- serve.run(ctx) }()
	go func() {
		_, _ = takeover.Do(t.Context(), serve.takeover.runner, "a command", func(context.Context, takeover.Turn) (int, error) { close(in); <-let; return 0, nil })
	}()
	<-in
	if at := controllerOf(t, c); at.Command != "a command" || at.CommandSince == "" {
		t.Fatalf("%+v", at)
	}
	if _, err := admin.CallTakeoverCommand(t.Context(), filepath.Join(c.ControlDir, serveAdminSocket), endOf(c)); err == nil || !strings.Contains(err.Error(), "a command, since ") {
		t.Fatal(err)
	}
	serve.takeover.patience = 50 * time.Millisecond
	cancel()
	if err := <-done; !errors.Is(err, takeover.ErrHangs) {
		t.Fatal(err)
	}
	nothingClosed(t, s, serve)
	if err := serve.takeover.close(); !errors.Is(err, takeover.ErrHangs) {
		t.Fatalf("its log is closed: %v", err)
	}
	close(let)
	serve.takeover.patience = time.Minute
	if err := serve.closeJournal(errors.Join(serve.takeover.stop(), serve.admin.close(), serve.node.Close())); err != nil {
		t.Fatal(err)
	}
}

// Without all_origin_takeover nothing of all this is there, not even the directory of a log.
func TestNoTakeoverControlWithoutTheKey(t *testing.T) {
	s := newServeCluster(t)
	got, err := (&replicationServe{}).openTakeoverControl(t.Context(), s.configs[0])
	if got != nil || err != nil || got.hook() != nil || got.status() != nil || got.stop() != nil || got.close() != nil {
		t.Fatal(got, err)
	}
	s.startOne(0, takeoverOptions())
	defer s.stopOne(0)
	if s.serves[0].takeover != nil {
		t.Fatal("a controller")
	}
	for _, name := range []string{"asks-v1", "transition-v1"} {
		if _, err := os.Stat(filepath.Join(s.configs[0].ControlDir, name)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("%s: %v", name, err)
		}
	}
}

// Only a test can let an attempt begin, or stand between a controller and its disk or the nodes that it asks: no line of the
// daemon sets either field, but for those that hand it on.
func TestNothingButATestBeginsATakeover(t *testing.T) {
	if o := defaultServeOptions; o.unfinishedTakeover || o.takeoverSeams.disk != nil || o.takeoverSeams.asks != nil || o.takeoverSeams.fence != nil {
		t.Fatal("the released daemon begins one, or has a seam")
	}
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	uses := map[string][]string{}
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(token.NewFileSet(), name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(f, func(n ast.Node) bool {
			if x, ok := n.(*ast.Ident); ok && (x.Name == "unfinishedTakeover" || x.Name == "takeoverSeams") {
				uses[x.Name] = append(uses[x.Name], name)
			}
			return true
		})
	}
	want := map[string][]string{
		"unfinishedTakeover": {"replserve.go", "takeovercontrol.go"}, // its declaration, and the one read
		// The field and its type, the declaration of that type, and the read of each of the three seams.
		"takeoverSeams": {"replserve.go", "replserve.go", "takeovercontrol.go", "takeovercontrol.go", "takeovercontrol.go", "takeoverfence.go"},
	}
	if !reflect.DeepEqual(uses, want) {
		t.Fatalf("%v, want %v", uses, want)
	}
}

// What the status says of each state, and what a person does.
func TestTheStatusOfAController(t *testing.T) {
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	attempt := takeover.Stand{Attempt: uuidN(60), Step: "D3", Stopped: []record.UUID{uuidN(4)}}
	over, damaged := attempt, takeover.Stand{Hold: transition.NeedsOperator, Reason: "attempt-log-damaged", Dir: "transition-v1/x", Over: true}
	over.Hold, over.Reason, over.Over, over.Person = transition.NeedsOperator, "ended-by-a-command", true, true
	_, damage := participant.OpenAskStore(t.Context(), nil, record.UUID{}, record.Launch{})
	for what, x := range map[string]struct {
		at    takeover.At
		want  admin.TakeoverController
		needs string
	}{
		"nothing":        {takeover.At{}, admin.TakeoverController{State: "NO_ATTEMPT"}, ""},
		"it runs":        {takeover.At{Stand: attempt, Since: now, Runs: true}, admin.TakeoverController{State: "RUNNING(D3)", Attempt: uuidN(60).String(), Step: "D3", Since: "2026-01-02T03:04:05Z", Runs: true, Stopped: []string{uuidN(4).String()}}, "takeover-end"},
		"nobody runs it": {takeover.At{Stand: attempt, Since: now}, admin.TakeoverController{State: "RUNNING(D3)", Attempt: uuidN(60).String(), Step: "D3", Since: "2026-01-02T03:04:05Z", Stopped: []string{uuidN(4).String()}}, "nobody goes on with it"},
		"an error": {takeover.At{Stand: attempt, Runs: true, LastErr: errors.New(strings.Repeat("x", 1000)), ErrAt: now},
			admin.TakeoverController{State: "RUNNING(D3)", Attempt: uuidN(60).String(), Step: "D3", Runs: true, Stopped: []string{uuidN(4).String()}, LastError: strings.Repeat("x", 300) + "...", LastErrorAt: "2026-01-02T03:04:05Z"}, "takeover-end"},
		"it is over":    {takeover.At{Stand: over, Since: now}, admin.TakeoverController{State: "NEEDS_OPERATOR(ended-by-a-command)", Attempt: uuidN(60).String(), Step: "D3", Since: "2026-01-02T03:04:05Z", Over: true, Stopped: []string{uuidN(4).String()}}, "--supersede"},
		"a damaged log": {takeover.At{Stand: damaged}, admin.TakeoverController{State: "NEEDS_OPERATOR(attempt-log-damaged)", Over: true, Directory: "transition-v1/x"}, "move the directory transition-v1/x"},
		"another error": {takeover.At{Open: damage, Command: "takeover-end", Begun: now}, admin.TakeoverController{State: "LOG_UNREADABLE", LastError: cutError(damage), Command: "takeover-end", CommandSince: "2026-01-02T03:04:05Z"}, "opens the log again"},
	} {
		got := *shownController(x.at)
		if !strings.Contains(got.Needs, x.needs) || x.needs == "" && got.Needs != "" {
			t.Errorf("%s: %s", what, got.Needs)
		}
		if got.Needs = ""; !reflect.DeepEqual(got, x.want) {
			t.Errorf("%s:\n%+v, want\n%+v", what, got, x.want)
		}
	}
}

// A finished attempt is shown as one that waits until both nodes were READY for each other, and only if this launch brought it to its end.
func TestAFinishedAttemptWaitsForThePair(t *testing.T) {
	var ready []record.Hash
	control := &takeoverControl{log: slog.New(slog.DiscardHandler), fence: nil,
		installed: func() (record.UUID, record.Hash, bool) { return uuidN(1), record.Hash{2}, true },
		paired:    func(h record.Hash) bool { return slices.Contains(ready, h) }}
	at := takeover.At{Since: time.Now(), Stand: takeover.Stand{Attempt: uuidN(60), Step: "V1", Finished: true, Over: true}}
	says := func(what, state string, over bool) {
		t.Helper()
		out := shownController(at)
		if control.waitsForThePair(out, at); out.State != state || out.Over != over {
			t.Errorf("%s: %+v", what, out)
		}
	}
	says("of an earlier launch", "FINISHED", true)
	control.tell(at.Stand)
	says("before the session", waitsForPair, false)
	ready = append(ready, record.Hash{1})
	says("another authority", waitsForPair, false)
	at.Since = time.Now().Add(-pairPatience - time.Second)
	says("the other node never comes", waitsForPair, true)
	ready = append(ready, record.Hash{2})
	says("both are ready", "FINISHED", true)
	at.Stand.Attempt, ready = uuidN(61), nil
	says("another attempt", "FINISHED", true)
}
