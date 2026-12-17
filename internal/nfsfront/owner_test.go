package nfsfront

import (
	"go/ast"
	"go/build"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"path/filepath"
	"strings"
	"testing"
)

// TestOnlyOwnerClosesConnections: only the goroutine that serves a
// connection closes it, in served.close (conn.go), the owner's single close
// (NFS4 review round 4, observer; hardened in task 7z4, see ownerRules).
// Every other path only signals. Listener closes are not connections and
// stay allowed.
func TestOnlyOwnerClosesConnections(t *testing.T) {
	o := newOwnerCheck(t)
	v, found := o.violations(t, nil)
	for _, s := range v {
		t.Error(s)
	}
	if found == 0 {
		t.Fatal("no connection close found at all: the check does not work")
	}
}

// ownerCheck type-checks the package's non-test files, plus planted
// sources, with one importer shared by every check.
type ownerCheck struct {
	fset  *token.FileSet
	imp   types.Importer
	files []*ast.File
}

func newOwnerCheck(t *testing.T) *ownerCheck {
	t.Helper()
	o := &ownerCheck{fset: token.NewFileSet()}
	o.imp = importer.ForCompiler(o.fset, "source", nil)
	names, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range names {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		if ok, err := build.Default.MatchFile(".", name); err != nil {
			t.Fatal(err)
		} else if !ok {
			continue
		}
		f, err := parser.ParseFile(o.fset, name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		o.files = append(o.files, f)
	}
	return o
}

// violations checks the package plus the planted file (name to source,
// nil for none). found counts the connection closes seen.
func (o *ownerCheck) violations(t *testing.T, planted map[string]string) (v []string, found int) {
	t.Helper()
	files := append([]*ast.File(nil), o.files...)
	for name, src := range planted {
		f, err := parser.ParseFile(o.fset, name, src, 0)
		if err != nil {
			t.Fatal(err)
		}
		files = append(files, f)
	}
	info := &types.Info{Types: map[ast.Expr]types.TypeAndValue{}, Uses: map[*ast.Ident]types.Object{}}
	conf := types.Config{Importer: o.imp}
	pkg, err := conf.Check("git.buetow.org/homelabfs/internal/nfsfront", o.fset, files, info)
	if err != nil {
		t.Fatal(err)
	}
	r := newOwnerRules(t, o.fset, info, pkg)
	for _, f := range files {
		for _, d := range f.Decls {
			if fd, ok := d.(*ast.FuncDecl); ok && fd.Body != nil {
				r.walk(fd.Body, fd.Name.Name, false)
			} else {
				r.walk(d, "", true)
			}
		}
	}
	if r.spawned == 0 {
		r.v = append(r.v, "no go s.serveConn in Serve found: the check does not work")
	}
	return r.v, r.found
}

// ownerRules are the owner rules (conn.go), checked on the typed syntax:
//   - Close, CloseWrite and SetLinger on any value that may hold a
//     connection (a net.Conn, or an interface a *net.TCPConn satisfies,
//     such as io.Closer) appear only in served.close and served.drain in
//     conn.go. A net.Listener or an *os.File is not a connection.
//   - (*served).close is called only by endConn, or by Serve for a refused
//     connection (closeRefused); never as a method value.
//   - endConn is called only by serveConn, on its goroutine (directly or in
//     a deferred function literal), and serveConn runs only as go
//     s.serveConn in Serve: so only the goroutine that serves a connection
//     closes it.
//   - No Close or Shutdown from syscall or x/sys/unix anywhere: a raw fd is
//     never closed or shut down behind the owner's back.
type ownerRules struct {
	fset                        *token.FileSet
	info                        *types.Info
	conn                        *types.Interface
	tcp                         types.Type
	closeFn, endConn, serveConn types.Object
	seen                        map[*ast.SelectorExpr]bool // checked as a call
	v                           []string
	found, spawned              int
}

func newOwnerRules(t *testing.T, fset *token.FileSet, info *types.Info, pkg *types.Package) *ownerRules {
	t.Helper()
	netPkg := importedPkg(t, pkg, "net")
	r := &ownerRules{fset: fset, info: info, seen: map[*ast.SelectorExpr]bool{},
		conn: netPkg.Scope().Lookup("Conn").Type().Underlying().(*types.Interface),
		tcp:  types.NewPointer(netPkg.Scope().Lookup("TCPConn").Type())}
	method := func(typ, name string) types.Object {
		obj, _, _ := types.LookupFieldOrMethod(types.NewPointer(pkg.Scope().Lookup(typ).Type()), true, pkg, name)
		if obj == nil {
			t.Fatalf("%s.%s not found: the check does not work", typ, name)
		}
		return obj
	}
	r.closeFn, r.endConn, r.serveConn = method("served", "close"), method("Server", "endConn"), method("Server", "serveConn")
	return r
}

// walk checks n inside function fn; nested is true where the code may run
// on another goroutine (a go statement, a function literal not deferred).
func (r *ownerRules) walk(n ast.Node, fn string, nested bool) {
	ast.Inspect(n, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.GoStmt:
			if sel, ok := n.Call.Fun.(*ast.SelectorExpr); ok && r.info.Uses[sel.Sel] == r.serveConn && fn == "Serve" && !nested {
				r.seen[sel] = true
				r.spawned++
			}
			r.walk(n.Call, fn, true)
			return false
		case *ast.DeferStmt:
			if lit, ok := n.Call.Fun.(*ast.FuncLit); ok {
				r.walk(lit.Body, fn, nested)
				for _, a := range n.Call.Args {
					r.walk(a, fn, nested)
				}
				return false
			}
		case *ast.FuncLit:
			r.walk(n.Body, fn, true)
			return false
		case *ast.CallExpr:
			r.call(n, fn, nested)
		case *ast.SelectorExpr:
			r.selector(n, fn, nested)
		}
		return true
	})
}

// call checks a direct call of (*served).close.
func (r *ownerRules) call(c *ast.CallExpr, fn string, nested bool) {
	sel, ok := c.Fun.(*ast.SelectorExpr)
	if !ok || r.info.Uses[sel.Sel] != r.closeFn {
		return
	}
	r.seen[sel] = true
	refused := len(c.Args) == 1 && isIdent(c.Args[0], "closeRefused")
	if nested || (fn != "endConn" && (fn != "Serve" || !refused)) {
		r.report(sel, "served.close outside endConn and Serve's refusals")
	}
}

func (r *ownerRules) selector(sel *ast.SelectorExpr, fn string, nested bool) {
	obj := r.info.Uses[sel.Sel]
	switch {
	case r.seen[sel]:
	case obj == r.closeFn:
		r.report(sel, "served.close used as a value")
	case obj == r.serveConn:
		r.report(sel, "serveConn not started as go s.serveConn in Serve")
	case obj == r.endConn && (nested || fn != "serveConn"):
		r.report(sel, "endConn outside serveConn's goroutine")
	case isRawClose(obj):
		r.report(sel, "raw fd closed or shut down")
	case sel.Sel.Name == "Close" || sel.Sel.Name == "CloseWrite" || sel.Sel.Name == "SetLinger":
		tv, ok := r.info.Types[sel.X]
		if !ok || !r.mayHoldConn(tv.Type) {
			return
		}
		r.found++
		if pos := r.fset.Position(sel.Pos()); filepath.Base(pos.Filename) != "conn.go" || (fn != "close" && fn != "drain") {
			r.report(sel, sel.Sel.Name+" on a connection outside the owner's close (conn.go)")
		}
	}
}

func (r *ownerRules) report(sel *ast.SelectorExpr, what string) {
	r.v = append(r.v, r.fset.Position(sel.Pos()).String()+": "+what)
}

// mayHoldConn reports a value that is or may hold a connection.
func (r *ownerRules) mayHoldConn(typ types.Type) bool {
	if types.Implements(typ, r.conn) || types.Implements(types.NewPointer(typ), r.conn) {
		return true
	}
	iface, ok := typ.Underlying().(*types.Interface)
	return ok && types.Implements(r.tcp, iface)
}

// isRawClose reports Close or Shutdown from syscall or x/sys/unix.
func isRawClose(obj types.Object) bool {
	f, ok := obj.(*types.Func)
	if !ok || f.Pkg() == nil || (f.Name() != "Close" && f.Name() != "Shutdown") {
		return false
	}
	return f.Pkg().Path() == "syscall" || f.Pkg().Path() == "golang.org/x/sys/unix"
}

func isIdent(e ast.Expr, name string) bool {
	id, ok := e.(*ast.Ident)
	return ok && id.Name == name
}

func importedPkg(t *testing.T, pkg *types.Package, path string) *types.Package {
	t.Helper()
	for _, imp := range pkg.Imports() {
		if imp.Path() == path {
			return imp
		}
	}
	t.Fatalf("package does not import %s", path)
	return nil
}
