package takeover

// Attacks of the review of T12, first part (docs/reviews/REVIEW-ad5-t12.md).

import (
	"context"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/vfs"
)

// A takeover is done, and the log of its controller has the COMPLETE of I4. Then etcd is set back to a copy from between D2 and
// I4. The next command against the old authority must not make a second successor of it: once part 2 serves, what was
// acknowledged under the first one is in no survey of the old authority.
func TestReviewT12AnOldCopyOfEtcdBehindADoneTakeover(t *testing.T) {
	for _, restarted := range []bool{false, true} {
		d := surveyed3(t)
		disk := newDisk(t, 3, vfs.Lose, vfs.Lose)
		s := d.sit(launch(nodeC, lifeC), disk)
		var old coord.MemoryRevision
		s.client.before = func(call string) {
			if call == "activate" {
				old = d.etcd.SaveRevision()
			}
		}
		a := s.start(d.command())
		if got := s.run(a); got != atI4 {
			t.Fatal(got, a.detail)
		}
		s.client.before = nil
		_, first := d.activated()
		if err := d.etcd.RestoreRevision(old); err != nil {
			t.Fatal(err)
		}
		if restarted {
			_ = s.asks.Close()
			d.again(nodeC, 90)
			s = d.sit(launch(nodeC, 90), disk)
			if at, _, err := s.Last(t.Context(), id(volume)); err != nil || at.Name() != atI4 {
				t.Fatal(at, err)
			}
		}
		cmd := d.command()
		cmd.Supersedes = []record.UUID{a.ID()}
		b, err := s.Start(t.Context(), cmd)
		if slices.Contains(names(err), BlockRestored) {
			continue
		}
		if err != nil {
			t.Errorf("restarted %t: refused, but not for etcd: %v", restarted, names(err))
			continue
		}
		got := s.run(b)
		if by, second := d.activated(); by != a.ID() && second != first {
			t.Errorf("restarted %t: the log here has I4 of attempt %v done with authority %x, and attempt %v came to %s with authority %x: two successors of one authority",
				restarted, a.ID(), first[:4], by, got, second[:4])
		}
	}
}

// The first try of I4 lands late, at each single call that the second try makes to etcd. It is the commit of this attempt, so the attempt has
// to say so and not that something else stands against it.
func TestReviewT12ALateFirstTryAtEachCallOfTheSecond(t *testing.T) {
	for at := 1; ; at++ {
		d := surveyed3(t)
		s := d.atC()
		var late *coord.ActivateRequest
		calls, landed := 0, false
		s.client.activate = func(ctx context.Context, q coord.ActivateRequest) (coord.ActivatedClosure, error) {
			if late == nil {
				late = &q
				return coord.ActivatedClosure{}, coord.ErrUnavailable
			}
			return s.client.MemoryClient.Activate(ctx, q)
		}
		s.client.before = func(string) {
			if late == nil || landed {
				return
			}
			if calls++; calls == at {
				landed = true
				if _, err := s.client.MemoryClient.Activate(t.Context(), *late); err != nil && !errors.Is(err, coord.ErrConflict) { // behind the second one
					t.Error(at, err)
				}
			}
		}
		a := s.start(d.command())
		got := s.run(a)
		if !landed {
			if at < 6 {
				t.Fatalf("only %d calls", at)
			}
			return
		}
		if by, _ := d.activated(); by != a.ID() {
			t.Fatalf("call %d: etcd has %v", at, by)
		}
		if got != atI4 {
			t.Errorf("call %d: etcd has the activation of this attempt, and it ended with %s (%s)", at, got, a.detail)
		}
	}
}

// C is started again, and the attempt of its next launch runs to its end, at each call of the first controller to etcd behind M4. The old
// process lives on all the time. However they fall, one transaction is made, and etcd has that one.
func TestReviewT12TheNextAttemptAtEachCall(t *testing.T) {
	for at := 1; ; at++ {
		d := surveyed3(t)
		old := d.atC()
		var made []record.UUID
		counts := func(s *seat) {
			s.client.activate = func(ctx context.Context, q coord.ActivateRequest) (coord.ActivatedClosure, error) {
				out, err := s.client.MemoryClient.Activate(ctx, q)
				if err == nil {
					made = append(made, q.Attempt)
				}
				return out, err
			}
		}
		counts(old)
		first := old.start(d.command())
		calls, came := 0, false
		old.client.before = func(string) {
			if came || first.last(codeM4, nil) == nil {
				return
			}
			if calls++; calls != at {
				return
			}
			came = true
			d.again(nodeC, 90)
			next := d.sit(launch(nodeC, 90), newDisk(t, 4, vfs.Lose, vfs.Lose))
			counts(next)
			cmd := d.command()
			cmd.Supersedes = []record.UUID{first.ID()}
			b, err := next.Start(t.Context(), cmd)
			if err != nil {
				if len(made) != 1 || !slices.Contains(names(err), BlockSucceeded) {
					t.Errorf("call %d: %v", at, err)
				}
				return
			}
			next.run(b)
		}
		got := old.stops(first)
		by, _ := d.activated()
		// Behind its own commit the first one meets the new launch of C at I5: the activation is of a launch that is over.
		mine := got == atI4 || got == "NEEDS_OPERATOR("+launchOver+id(nodeC).String()+")"
		if len(made) != 1 || by != made[0] || mine != (by == first.ID()) {
			t.Fatalf("call %d: made %v, etcd has %v, the first says %s", at, made, by, got)
		}
		if !came {
			if at < 15 {
				t.Fatalf("only %d calls", at)
			}
			return
		}
	}
}

// B, or C, is started again behind the last look, before the transaction. The activation names a launch that is gone. I5
// says so (it was WAITING(serve-not-built), as if a server were all that is missing), and the status of the next command names it too.
func TestReviewT12ADeadLaunchInTheActivation(t *testing.T) {
	for _, node := range []byte{nodeB, nodeC} {
		d := surveyed3(t)
		s := d.atC()
		done := false
		s.client.before = func(call string) {
			if call == "activate" && !done {
				done = true
				d.again(node, 91)
			}
		}
		a := s.start(d.command())
		if got := s.run(a); got != "NEEDS_OPERATOR("+launchOver+id(node).String()+")" {
			t.Fatal(got, a.detail)
		}
		if node == nodeC {
			s = d.sit(launch(nodeC, 91), newDisk(t, 4, vfs.Lose, vfs.Lose))
		}
		_, active := d.activated()
		cmd := d.command()
		cmd.Supersedes = []record.UUID{a.ID()}
		b, err := s.Start(t.Context(), cmd)
		if node == nodeB { // the controller lives: the same attempt goes on, and says the same as long as B is another launch
			if err != nil || b != a || s.run(b) != "NEEDS_OPERATOR("+launchOver+id(node).String()+")" {
				t.Errorf("node %d: %v, %+v", node, err, b)
			}
		} else if !slices.Contains(names(err), BlockSucceeded) || !slices.Contains(names(err), BlockSuccessorOver) {
			t.Errorf("node %d: against the old authority: %v", node, names(err))
		}
		t.Logf("node %d, against the old authority: %v", node, names(err))
		cmd.Authority, cmd.LostNode = active, id(nodeB)
		if _, err = s.Start(t.Context(), cmd); err == nil {
			t.Errorf("node %d: a takeover of the successor began", node)
		}
		t.Logf("node %d, against the successor: %v", node, names(err))
	}
}

// An attempt that a person ends, or an emergency, while the answer of the transaction is open: what does a person read of it?
func TestReviewT12TheWordOfAnEndInTheOpenTransaction(t *testing.T) {
	d := surveyed3(t)
	s := d.atC()
	ctx, leave := context.WithCancel(t.Context())
	s.client.activate = func(_ context.Context, q coord.ActivateRequest) (coord.ActivatedClosure, error) {
		out, err := s.client.MemoryClient.Activate(t.Context(), q)
		leave()
		return out, errors.Join(err, coord.ErrUnavailable)
	}
	a := s.start(d.command())
	if _, err := a.Run(ctx); err == nil {
		t.Fatal("it went on")
	}
	at, err := s.End(t.Context(), id(volume), a.ID())
	if err != nil {
		t.Fatal(err)
	}
	if by, _ := d.activated(); by != a.ID() {
		t.Fatal("not made")
	}
	if at.Step != "I4" || !strings.Contains(at.Needs(), BlockSucceeded) {
		t.Errorf("etcd has the successor, and the end says %s at step %q: %s", at.Name(), at.Step, at.Needs())
	}
}

// Beside the tests one place names the option, and that one runs behind the keys of the fence broker alone
// (daemoncli/takeoverfence.go): neither a literal of the two configurations nor a write of a field with their names is elsewhere.
func TestReviewT12NoProductCodeSetsTheOption(t *testing.T) {
	seen, inFence := 0, []string(nil)
	err := filepath.WalkDir("../../..", func(path string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if e.IsDir() && (e.Name() == ".git" || e.Name() == "node_modules") {
			return filepath.SkipDir
		}
		if e.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		f, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.SkipObjectResolution)
		if err != nil {
			return err
		}
		seen++
		if path == "../../../internal/daemoncli/takeoverfence.go" {
			inFence = optionIn(f)
			return nil
		}
		for _, bad := range optionIn(f) {
			t.Errorf("%s: %s", path, bad)
		}
		return nil
	})
	if err != nil || seen < 500 {
		t.Fatal(seen, err)
	}
	if want := []string{"a write of Close", "a literal of CloseConfig", "a literal of SurveyConfig"}; !slices.Equal(inFence, want) {
		t.Errorf("behind the keys: %q, want %q", inFence, want)
	}
}

func optionIn(f *ast.File) (out []string) {
	configs := []string{"CloseConfig", "SurveyConfig"}
	uses := f.Name.Name == "takeover"
	for _, i := range f.Imports {
		uses = uses || strings.HasSuffix(strings.Trim(i.Path.Value, `"`), "recovery/takeover")
	}
	if !uses {
		return nil
	}
	name := func(x ast.Expr) string {
		switch x := x.(type) {
		case *ast.Ident:
			return x.Name
		case *ast.SelectorExpr:
			return x.Sel.Name
		}
		return ""
	}
	ast.Inspect(f, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.CompositeLit:
			if slices.Contains(configs, name(n.Type)) {
				out = append(out, "a literal of "+name(n.Type))
			}
			if name(n.Type) == "Config" {
				for _, x := range n.Elts {
					if kv, ok := x.(*ast.KeyValueExpr); ok && name(kv.Key) == "Close" {
						out = append(out, "Config.Close is set")
					}
				}
			}
		case *ast.CallExpr:
			if name(n.Fun) == "new" && len(n.Args) == 1 && slices.Contains(configs, name(n.Args[0])) {
				out = append(out, "new of "+name(n.Args[0]))
			}
		case *ast.AssignStmt:
			for i, x := range n.Lhs {
				if c, ok := n.Rhs[min(i, len(n.Rhs)-1)].(*ast.CallExpr); ok && name(c.Fun) == "bounded" {
					continue // New wraps what it got (one_look.go), and nil stays nil
				}
				if s, ok := x.(*ast.SelectorExpr); ok && (s.Sel.Name == "Survey" && name(s.X) == "Close" || s.Sel.Name == "Close") {
					out = append(out, "a write of "+s.Sel.Name)
				}
			}
		}
		return true
	})
	return out
}
