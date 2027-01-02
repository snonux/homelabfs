package origin

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// These two lists are the table "Every path of the origin" of
// docs/spec/Takeover/14-the-rights-of-a-serving-node.md. Whoever adds a path changes list and
// table in the same change, and says in the review what stops it at a takeover.

// Every exported method of the origin, and why it may do what it does.
func TestEveryMethodOfTheOrigin(t *testing.T) {
	const right, decline, told, hands = "enters", "writes only a DECLINE", "tells what others noted, or forgets", "is one of the others with an argument fixed"
	want := map[string]string{
		"HandleAcceptance": right, "HandleBarrier": right, "HandleBarrierDone": right, "HandleGrant": right, "HandlePublished": right,
		"HandleSelection": right, "Resume": right, "SecondDisk": right, "SubmitOn": right, "SubmitBarrier": right,
		"Submit": hands, // SubmitOn
		"Cancel": decline, "Drain": decline,
		"AnsweredBelow": told, "Away": told, "BarrierStatus": told, "Blocked": told, "Forget": told, "ForgetAnswered": told, "ForgetBarriers": told, "HandleCancelReply": told, "Newest": told, "Outcome": told, "Own": told, "OwnResult": told,
		"Refused": told, "Return": told, "Revoke": told, "Status": told, "Stop": told, "Unanswered": told, "Unresolved": told, "Wait": told, "WaitBarrier": told,
	}
	entered := map[string]bool{}
	for _, f := range parsed(t, ".") {
		for _, d := range f.file.Decls {
			if fn, ok := d.(*ast.FuncDecl); ok && fn.Recv != nil {
				ast.Inspect(fn, func(n ast.Node) bool {
					if s, ok := n.(*ast.SelectorExpr); ok && s.Sel.Name == "enter" {
						entered[fn.Name.Name] = true
					}
					return true
				})
			}
		}
	}
	typ := reflect.TypeFor[*Origin]()
	for i := range typ.NumMethod() {
		name := typ.Method(i).Name
		if want[name] == "" {
			t.Errorf("%s is on no list", name)
		}
		if entered[name] != (want[name] == right) {
			t.Errorf("%s: enters %v, and the list says it %s", name, entered[name], want[name])
		}
		delete(want, name)
		delete(entered, name)
	}
	if len(want) != 0 || len(entered) != 0 {
		t.Errorf("on the list and no method: %v; enters and is on no list: %v", want, entered)
	}
}

// Everybody in the product code who makes a fragment, a choice, a result or a barrier frame, who
// makes an origin, or who gets from one what became of a write, in its Outcome or its Status. The codec (journal/record) is not on
// it: it makes each payload from bytes.
func TestWhoChoosesAndWhoTells(t *testing.T) {
	const (
		own    = "internal/replication/origin/"
		txn    = "internal/origintxn/origin.go "
		sim    = "internal/replication/simtest/"
		verify = "internal/replication/verify/"
	)
	want := []string{
		"internal/checkpoint/closure/capture.go newIndex: OriginChoice",                // a map of those that it reads
		"internal/fsservice/transaction_service.go buildTransactionService: NewOrigin", // not joined, and refused beside the rights (C36)
		"internal/normalnode/client_calls.go sendOnce: SubmitOn",                       // the answer is made in settle
		"internal/normalnode/client_calls.go settle: Outcome",
		"internal/normalnode/client_calls.go settle: Status", // whether it was admitted, and is in doubt
		"internal/normalnode/client_sync.go syncBarrier: SubmitBarrier",
		"internal/normalnode/client_sync.go syncBarrier: WaitBarrier",
		"internal/normalnode/closure.go buildOrigin: New",               // the one origin of a daemon, with its right
		"internal/normalnode/lab_mount_takeover.go becameOf: Outcome",   // only under the authority that the call was sent under; behind a takeover the successor's answer counts
		"internal/normalnode/lab_mount_takeover.go becameOf: Status",    // the same: settle makes the answer, and one without an outcome waits on or says IO
		"internal/normalnode/lab_mount_takeover.go itself: OwnResult",   // behind a takeover only, whose history has each result of this node that began below it
		"internal/normalnode/readiness.go Submit: Submit",               // LocalGate: hands the Status on; nobody calls it for a write
		"internal/normalnode/readiness_admin.go AdminReadiness: Status", // of the readiness gate, no origin
		"internal/normalnode/slot_holder.go resumeOrigin: Resume",       // gives an error only
		txn + "choose: OriginChoice",
		txn + "choose: OriginFragment",
		txn + "selected: NormalResult",
		"internal/recovery/machine_install.go declineFrame: OriginChoice", // under the successor
		"internal/recovery/machine_install.go stageFrame: OriginFragment", // of a grant that the launch before it never saved, before its DECLINE
		"internal/replication/allorigin/adapter.go Submit: Submit",        // hands the Status on; the daemon uses the adapter for reads
		own + "barrier.go barrierRoom: NormalBarrier",                     // for its size; HandleBarrier writes the one that A made
		own + "handlers.go HandleSelection: NormalResult",
		own + "operation.go choose: OriginChoice",
		own + "operation.go stage: OriginFragment",
		"internal/replication/sequencer/barrier.go issueBarrier: NormalBarrier", // A's, 6f
		sim + "barrier.go Barrier: SubmitBarrier",
		sim + "fullrestart.go NewRestart: Status",
		sim + "history.go poll: Status",
		sim + "origin.go Conflicting: Submit",
		sim + "origin.go Retry: Submit",
		sim + "origin.go Status: Status",
		sim + "origin.go grant: Status",
		sim + "origin.go grant: Submit",
		sim + "origin.go open: New",
		sim + "owner.go OwnerStage: OriginFragment",
		sim + "owner.go ownerCommit: OriginChoice",
		sim + "owner.go ownerSelected: NormalResult",
		sim + "transition.go Drive: Status",
		sim + "transition.go HistoryCheck: Status",
		sim + "transition.go requireSeeded: Status",
		sim + "transition.go slot: Submit",
		sim + "txn.go NewTxnWorldOn: NewOrigin",
		verify + "selection.go publication: NormalResult", // these three read one into a variable
		verify + "slot.go checkFragment: OriginFragment",
		verify + "slot.go checkResult: NormalResult",
	}
	var got []string
	for _, f := range parsed(t, filepath.Join("..", "..", "..")) {
		got = append(got, f.paths()...)
	}
	slices.Sort(got)
	if got = slices.Compact(got); !slices.Equal(got, want) {
		t.Fatalf("these choose or tell\n%s\nand the list says\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

type sourceFile struct {
	name string
	file *ast.File
}

// parsed is the product code under root: no tests, and of the repository cmd, internal and tools.
func parsed(t *testing.T, root string) (out []sourceFile) {
	t.Helper()
	tops := []string{root}
	if root != "." {
		tops = []string{filepath.Join(root, "cmd"), filepath.Join(root, "internal"), filepath.Join(root, "tools")}
	}
	for _, top := range tops {
		err := filepath.WalkDir(top, func(path string, e fs.DirEntry, err error) error {
			if err != nil || e.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return err
			}
			name, err := filepath.Rel(root, path)
			if err != nil {
				return err
			}
			f, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.SkipObjectResolution)
			out = append(out, sourceFile{filepath.ToSlash(name), f})
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	return out
}

const module = "git.buetow.org/homelabfs/internal/"

// watched are the names that count, by package: a payload where one is made (a literal, new, or a
// variable to fill), and not where one is read, by an assertion, a type switch or a parameter.
var watched = map[string][]string{
	module + "journal/record":     {"OriginFragment", "OriginChoice", "NormalResult", "NormalBarrier"},
	module + "replication/origin": {"New"},
	module + "origintxn":          {"NewOrigin"},
}

// telling are the calls of an origin that give the result of a write once it is done (C48). Outcome
// gives it to be told; the others have it in their Status.
var telling = []string{"Outcome", "OwnResult", "Status", "Submit", "SubmitOn", "Resume", "SubmitBarrier", "WaitBarrier"}

// another tells that x is no origin, by the name that the thing has everywhere in normalnode: the
// copies' receiver, the source of a transition, and A's Machine. Any other name is listed.
func another(x ast.Expr) bool {
	name := ""
	switch x := x.(type) {
	case *ast.Ident:
		name = x.Name
	case *ast.SelectorExpr:
		name = x.Sel.Name
	}
	return slices.Contains([]string{"receiver", "rcv", "source", "machine"}, name)
}

// paths finds, by name, what TestWhoChoosesAndWhoTells lists.
func (f sourceFile) paths() (out []string) {
	if strings.HasPrefix(f.name, "internal/journal/record/") {
		return nil
	}
	names := map[string][]string{} // the watched names by what the file calls the package
	for _, i := range f.file.Imports {
		path, _ := strconv.Unquote(i.Path.Value)
		if w := watched[path]; w != nil {
			as := path[strings.LastIndex(path, "/")+1:]
			if i.Name != nil {
				as = i.Name.Name
			}
			if as == "." {
				out = append(out, f.name+" imports "+path+" without a name")
			}
			names[as] = w
		}
	}
	for _, d := range f.file.Decls {
		in := "a declaration"
		if fn, ok := d.(*ast.FuncDecl); ok {
			in = fn.Name.Name
		}
		note := func(e ast.Expr) {
			s, ok := e.(*ast.SelectorExpr)
			if !ok {
				return
			}
			if x, ok := s.X.(*ast.Ident); ok && slices.Contains(names[x.Name], s.Sel.Name) {
				out = append(out, f.name+" "+in+": "+s.Sel.Name)
			}
		}
		ast.Inspect(d, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.CompositeLit: // record.OriginChoice{...}
				note(n.Type)
				switch of := n.Type.(type) { // []record.OriginChoice{{...}}
				case *ast.ArrayType:
					note(of.Elt)
				case *ast.MapType:
					note(of.Value)
				}
			case *ast.ValueSpec: // var c record.OriginChoice, and n := origin.New as a value
				note(n.Type)
				for _, v := range n.Values {
					note(v)
				}
			case *ast.AssignStmt:
				for _, v := range n.Rhs {
					note(v)
				}
			case *ast.CallExpr: // origin.New(...), record.OriginChoice(x), new(record.OriginChoice), f(origin.New)
				note(n.Fun)
				for _, a := range n.Args {
					note(a)
				}
				if s, ok := n.Fun.(*ast.SelectorExpr); ok && slices.Contains(telling, s.Sel.Name) && f.usesOrigin() && !another(s.X) {
					out = append(out, f.name+" "+in+": "+s.Sel.Name)
				}
			}
			return true
		})
	}
	return out
}

// usesOrigin tells whether an origin can be at hand under that name.
func (f sourceFile) usesOrigin() bool {
	return slices.ContainsFunc(f.file.Imports, func(i *ast.ImportSpec) bool {
		path, _ := strconv.Unquote(i.Path.Value)
		return path == module+"replication/origin"
	}) || strings.HasPrefix(f.name, "internal/normalnode/")
}
