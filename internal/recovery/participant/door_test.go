package participant

import (
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/transition"
	"git.buetow.org/homelabfs/internal/vfs"
)

func noEmergency() error { return nil }

// behindDoor is a daemon whose steps are behind a door that asks barred.
func behindDoor(t *testing.T, barred func() error) (*faultFS, daemon, *Door) {
	t.Helper()
	root := newDisk(t, 1, vfs.Lose)
	d := start(t, root, launch(nodeA, life1))
	door, err := NewDoor(barred, &reservedAll{attempt: id(9), counter: 2}, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := askDoor(t, door, requestTo(t, StepGate, launch(nodeA, life1))); !errors.Is(err, ErrNoSteps) {
		t.Fatalf("a door without steps: %v", err)
	}
	door.node = d.node
	return root, d, door
}

func TestDoorNeedsAnEmergencyCheck(t *testing.T) {
	if d, err := NewDoor(nil, &reservedAll{}, time.Minute); d != nil || !errors.Is(err, ErrInvalid) {
		t.Fatalf("%v, %v", d, err)
	}
	d, err := NewDoor(noEmergency, &reservedAll{attempt: id(9), counter: 2}, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if err := d.Open(Config{Closures: []Closure{{}}}, noEmergency); !errors.Is(err, ErrInvalid) {
		t.Fatalf("steps of nothing: %v", err)
	}
	if done, err := d.Shut(record.Hash{}); err != nil {
		t.Fatalf("a failed Open keeps the door: %v", err)
	} else {
		done(false)
	}
}

// While it is shut the door answers nothing, also nothing that is stored. After an install the
// steps are gone, after a failed one they are there again.
func TestDoorShut(t *testing.T) {
	_, d, door := behindDoor(t, noEmergency)
	ask := requestTo(t, StepGate, launch(nodeA, life1))
	first, err := askDoor(t, door, ask)
	if err != nil {
		t.Fatal(err)
	}
	for _, installed := range []bool{false, true} {
		done, err := door.Shut(record.Hash{})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := askDoor(t, door, ask); !errors.Is(err, ErrInstalling) {
			t.Fatalf("through a shut door: %v", err)
		}
		if _, err := door.Shut(record.Hash{}); !errors.Is(err, ErrOtherInstall) || errors.Is(err, ErrAsked) {
			t.Fatalf("shut twice: %v", err)
		}
		if err := door.Open(Config{}, noEmergency); !errors.Is(err, ErrOtherInstall) || door.node != d.node {
			t.Fatalf("new steps behind a shut door: %v", err)
		}
		done(installed)
		again, err := askDoor(t, door, ask)
		if installed != errors.Is(err, ErrNoSteps) || !installed && (err != nil || string(again.Answer) != string(first.Answer)) {
			t.Fatalf("installed %v: %v", installed, err)
		}
	}
}

// Only the sequencer that stays may ask in an attempt that replaces the partner alone, and nothing is stopped for anybody else.
func TestDoorOfANewPartner(t *testing.T) {
	for _, owner := range []bool{false, true} {
		_, d, door := behindDoor(t, noEmergency)
		ask := requestTo(t, StepGate, launch(nodeA, life1))
		ask.Trigger = transition.TriggerReplace
		if owner {
			c := d.node.closures[ask.Closes[0].Predecessor]
			c.Authority.Sequencer = controller
			d.node.closures[ask.Closes[0].Predecessor] = c
		}
		if _, err := askDoor(t, door, ask); owner == errors.Is(err, ErrInvalid) { // the etcd of this test has another attempt, so more than that is not answered here
			t.Errorf("asked by the sequencer %v: %v", owner, err)
		}
	}
}

// A running ask keeps the door from being shut and from other steps, and neither waits.
func TestDoorWhileAsked(t *testing.T) {
	calls := 0
	var door *Door
	var shut, open error
	_, d, door := behindDoor(t, func() error {
		if calls++; calls == 3 { // after the step, before its answer goes out
			_, shut = door.Shut(record.Hash{})
			open = door.Open(Config{}, noEmergency)
		}
		return nil
	})
	if _, err := askDoor(t, door, requestTo(t, StepGate, launch(nodeA, life1))); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(shut, ErrAsked) || !errors.Is(open, ErrAsked) || door.node != d.node {
		t.Fatalf("under a running ask: %v, %v", shut, open)
	}
}

// In an emergency no step begins and nothing stored is given; one that is overtaken by it keeps
// its answer, which goes out after the emergency.
func TestDoorInAnEmergency(t *testing.T) {
	why := errors.New("the gate denies all")
	var barred error
	calls, turns := 0, 0
	root, d, door := behindDoor(t, func() error {
		if calls++; calls == turns {
			barred = why
		}
		return barred
	})
	self := launch(nodeA, life1)
	refused := func(r Request) {
		t.Helper()
		if resp, err := askDoor(t, door, r); !errors.Is(err, ErrEmergency) || !errors.Is(err, why) || resp.Answer != nil {
			t.Fatalf("step %d: %+v, %v", r.Key.Code, resp, err)
		}
	}
	root.set(func(int, string, string) error { return nil }) // it counts the writes
	barred = why
	for _, step := range []uint16{StepGate, StepPreserve, StepPromise, StepRights} {
		refused(requestTo(t, step, self))
	}
	if root.n != 0 || len(d.node.store.gates.stopped) != 0 {
		t.Fatal("a refused ask did something")
	}
	barred, turns = nil, calls+3 // before the look, before the effect, before the answer goes out
	ask := requestTo(t, StepGate, self)
	refused(ask)
	if root.n == 0 || len(d.node.store.gates.stopped) == 0 {
		t.Fatal("the step that was overtaken left no answer")
	}
	refused(ask) // stored now
	barred = nil
	if resp, err := askDoor(t, door, ask); err != nil || len(resp.Answer) == 0 {
		t.Fatalf("after the emergency: %v", err)
	}
}

// The one door stays the one: this is the list of everybody who makes a door, opens or looks at
// an answer store, uses the door of a node, puts an authority in place, or makes a refusal, where
// only the check of who asks may say that the right is shown. Whoever adds one has
// to change it, and says in the review why it does not go round the emergency check, the look
// for a stopped gate, or the shut door.
func TestNobodyGoesRoundTheDoor(t *testing.T) {
	const node, sim = "internal/normalnode/", "internal/replication/simtest/fence_steps.go askNode: "
	want := []string{
		"internal/emergency/admit/controller.go Install: Install of Authorizer",
		"internal/emergency/hostreg/boot.go Install: Install of auth",
		node + "node.go installAtStart: install of repl",
		node + "node.go startReplication: before of r",
		node + "replication.go Install: install of r",
		node + "replication.go install: installChanging",
		node + "replication.go installChanging: before of r",
		node + "replication.go installChanging: replaceLocked",
		node + "replication.go installOwn: install of r",
		node + "replication.go replaceLocked: Install of auth",
		node + "serve.go InstallAuthorityWithin: install of repl",
		node + "stopped_gates.go beforeInstall: door.GiveUp",
		node + "stopped_gates.go beforeInstall: door.GiveUpOwn",
		node + "stopped_gates.go beforeInstall: door.Shut",
		node + "stopped_gates.go beforeInstall: door.ShutOwn",
		node + "stopped_gates.go bringSteps: door.Next",
		node + "stopped_gates.go held: participant.Look",
		node + "successor_replica.go follows: installOwn of repl", // T14: behind the emergency check, the activation in etcd and the floor, at a node that the successor gives no role
		node + "successor_serve.go enters: install of repl",       // V1: behind the emergency check, the activation in etcd and the floor; the install itself shuts the door
		node + "successor_serve.go inherits: reportFor",           // reads this disk only; the ask that led here came through the door, and enters looks for an emergency again
		node + "successor_serve.go untilFree: door.GiveUp",        // takes back only the mark of its own install, which failed
		node + "takeover_report_pair.go throughDoor: door.Report", // for a caller in this process: the door asks who it is, and looks for an emergency
		node + "takeover_report_pair.go throughDoor: reportFor",   // what the door calls
		node + "takeover_report_serve.go AskReport: door.Report",  // as AskSelf, for the asks of S1 to M4: the door asks who it is, and looks for an emergency
		node + "takeover_report_serve.go answerReport: reportFor", // what the door calls
		node + "takeover_self.go AskSelf: door.Ask",               // the controller at its own node, without a session
		node + "takeover_serve.go ServeTakeovers: door",
		node + "takeover_serve.go ServeTakeovers: participant.NewSessions", // for the sessions of its own transport only
		node + "takeover_start.go EndSteps: door.End",
		node + "takeover_start.go installOrHold: door.GiveUpOwn", // its own mark only
		node + "takeover_start.go installOrHold: door.ShutOwn",   // to leave a mark; it opens again at once
		node + "takeover_start.go installOrHold: installOwn of repl",
		node + "takeover_start.go knowClosure: door.Open",
		node + "takeover_start.go startTakeover: door",
		node + "takeover_start.go startTakeover: door.KeepMarks",
		node + "takeover_start.go startTakeover: participant.NewDoor",
		node + "takeover_start.go startTakeover: participant.OpenStore",
		node + "takeover_status.go shownAttempts: door.Asked", // for a person only
		node + "transition_participant.go Install: installChanging",
		"internal/recovery/participant/door_report.go Report: reported", // for AskReport
		"internal/recovery/participant/door_report.go report: reported", // for a session, as the next one
		"internal/recovery/participant/session.go reply: Ask",           // for a session, which only ServeTakeovers serves; AskSelf asks the door of its node
		"internal/recovery/transition/install_local.go InstallLocal: Install of Authz",
		"internal/replication/simtest/fence.go ReplayAuthority: Install of auth",
		sim + "participant.NewDoor",
		sim + "participant.OpenStore",
		"internal/replication/simtest/world.go authorize: Install of auth",
	}
	root := filepath.Join("..", "..", "..")
	var got []string
	for _, top := range []string{"cmd", "internal", "tools"} {
		err := filepath.WalkDir(filepath.Join(root, top), func(path string, e fs.DirEntry, err error) error {
			if err != nil || e.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return err
			}
			name, err := filepath.Rel(root, path)
			if err != nil {
				return err
			}
			users, err := doorUsers(filepath.ToSlash(name), path)
			got = append(got, users...)
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	slices.Sort(got)
	if got = slices.Compact(got); !slices.Equal(got, want) {
		t.Fatalf("these are at the door\n%s\nand the list says\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// doorUsers finds, by name, what TestNobodyGoesRoundTheDoor lists.
func doorUsers(name, path string) ([]string, error) {
	const self = "git.buetow.org/homelabfs/internal/recovery/participant"
	f, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.SkipObjectResolution)
	if err != nil {
		return nil, err
	}
	own, inNode := strings.HasPrefix(name, "internal/recovery/participant/"), strings.HasPrefix(name, "internal/normalnode/")
	pkg := ""
	for _, i := range f.Imports {
		if p, _ := strconv.Unquote(i.Path.Value); p == self {
			if pkg = "participant"; i.Name != nil {
				pkg = i.Name.Name
			}
		}
	}
	if pkg == "." || pkg == "" && !own && !inNode {
		if pkg == "." {
			return nil, fmt.Errorf("%s imports the steps without a name", name)
		}
		pkg = ""
	}
	var users []string
	for _, d := range f.Decls {
		in := "a declaration"
		if fn, ok := d.(*ast.FuncDecl); ok {
			in = fn.Name.Name
			if own && fn.Name.IsExported() && mentionsNode(fn) {
				users = append(users, name+" "+in+": gives a Node away")
			}
		}
		if own {
			ast.Inspect(d, func(x ast.Node) bool { // who asks, and who makes what asks
				if c, ok := x.(*ast.CallExpr); ok {
					switch f := c.Fun.(type) {
					case *ast.SelectorExpr:
						if f.Sel.Name == "Ask" || f.Sel.Name == "Report" || f.Sel.Name == "reported" || f.Sel.Name == "Serve" {
							users = append(users, name+" "+in+": "+f.Sel.Name)
						}
					case *ast.Ident:
						if f.Name == "NewSessions" {
							users = append(users, name+" "+in+": "+f.Name)
						}
					}
				}
				return true
			})
			continue
		}
		add := func(what string) { users = append(users, name+" "+in+": "+what) }
		ast.Inspect(d, func(x ast.Node) bool {
			s, ok := x.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			from := ""
			switch x := s.X.(type) {
			case *ast.Ident:
				from = x.Name
			case *ast.SelectorExpr:
				from = x.Sel.Name
			case *ast.CallExpr: // such as repl.Authorizer().Install
				if f, ok := x.Fun.(*ast.SelectorExpr); ok {
					from = f.Sel.Name
				}
			}
			switch what := s.Sel.Name; {
			case from == pkg && pkg != "" && slices.Contains([]string{"NewDoor", "Door", "OpenStore", "Look", "Refused", "NewSessions", "Sessions"}, what):
				if what != "Door" || in != "a declaration" { // the field of a node
					add("participant." + what)
				}
			case what == "SurveyedPair": // of any package
				add(what)
			case what == "Install" && strings.Contains(strings.ToLower(from), "auth"):
				add("Install of " + from)
			case !inNode:
			case from == "door":
				add("door." + what)
				return false
			case what == "door", what == "installChanging", what == "replaceLocked", what == "reportFor":
				add(what)
			case what == "before" && (from == "r" || from == "repl") && !strings.HasSuffix(name, "/client_checkpoint_streams.go"): // where r is a reader
				add("before of " + from)
			case (what == "Install" || what == "install" || what == "installOwn") && (from == "repl" || from == "r"):
				add(what + " of " + from)
			}
			return true
		})
	}
	return users, nil
}

func mentionsNode(fn *ast.FuncDecl) (found bool) {
	look := func(l *ast.FieldList) {
		if l != nil {
			ast.Inspect(l, func(x ast.Node) bool {
				if i, ok := x.(*ast.Ident); ok && i.Name == "Node" {
					found = true
				}
				_, selected := x.(*ast.SelectorExpr) // the Node of another package
				return !selected
			})
		}
	}
	look(fn.Recv)
	look(fn.Type.Results)
	return found
}

// C38. The word that lets steps in is asked under the lock of the door, and without it the door keeps those that
// it had: they can be the ones of an install that came in meanwhile.
func TestDoorAsksBeforeItGetsSteps(t *testing.T) {
	_, d, door := behindDoor(t, noEmergency)
	ask, why := requestTo(t, StepGate, launch(nodeA, life1)), errors.New("an authority is installed")
	if err := door.Open(Config{}, nil); !errors.Is(err, ErrInvalid) || door.node != d.node {
		t.Fatalf("steps that nobody allowed: %v", err)
	}
	err := door.Open(Config{}, func() error {
		if _, err := door.Shut(record.Hash{}); !errors.Is(err, ErrOtherInstall) {
			t.Errorf("an install may begin meanwhile: %v", err)
		}
		return why
	})
	if !errors.Is(err, why) || door.node != d.node {
		t.Fatalf("%v", err)
	}
	if _, err := askDoor(t, door, ask); err != nil {
		t.Fatalf("asked: %v", err)
	}
}
