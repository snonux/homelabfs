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

// TestOnlyOwnerClosesConnections: Close, CloseWrite and SetLinger on an NFS
// connection (any value whose type is a net.Conn) appear only in conn.go,
// the owner's single close (NFS4 review round 4, observer). Every other
// path only signals. Listener closes are not connections and stay allowed.
func TestOnlyOwnerClosesConnections(t *testing.T) {
	fset := token.NewFileSet()
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	var parsed []*ast.File
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		if ok, err := build.Default.MatchFile(".", name); err != nil {
			t.Fatal(err)
		} else if ok {
			parsed = append(parsed, f)
		}
	}
	info := &types.Info{Types: map[ast.Expr]types.TypeAndValue{}}
	conf := types.Config{Importer: importer.ForCompiler(fset, "source", nil)}
	pkg, err := conf.Check("git.buetow.org/homelabfs/internal/nfsfront", fset, parsed, info)
	if err != nil {
		t.Fatal(err)
	}
	conn := netConn(t, pkg)
	found := 0
	for _, f := range parsed {
		ast.Inspect(f, func(n ast.Node) bool {
			sel, ok := n.(*ast.SelectorExpr)
			if !ok || (sel.Sel.Name != "Close" && sel.Sel.Name != "CloseWrite" && sel.Sel.Name != "SetLinger") {
				return true
			}
			tv, ok := info.Types[sel.X]
			if !ok || !isConn(tv.Type, conn) {
				return true
			}
			found++
			if pos := fset.Position(sel.Pos()); filepath.Base(pos.Filename) != "conn.go" {
				t.Errorf("%s: %s on a connection outside the owner's close (conn.go)", pos, sel.Sel.Name)
			}
			return true
		})
	}
	if found == 0 {
		t.Fatal("no connection close found at all: the check does not work")
	}
}

func netConn(t *testing.T, pkg *types.Package) *types.Interface {
	t.Helper()
	for _, imp := range pkg.Imports() {
		if imp.Path() == "net" {
			return imp.Scope().Lookup("Conn").Type().Underlying().(*types.Interface)
		}
	}
	t.Fatal("package does not import net")
	return nil
}

// isConn reports a value that is a connection: it implements net.Conn, or
// it is one of the interfaces asserted on a connection (SetLinger,
// CloseWrite). A net.Listener is neither.
func isConn(typ types.Type, conn *types.Interface) bool {
	if types.Implements(typ, conn) || types.Implements(types.NewPointer(typ), conn) {
		return true
	}
	iface, ok := typ.Underlying().(*types.Interface)
	if !ok {
		return false
	}
	for i := range iface.NumMethods() {
		if name := iface.Method(i).Name(); name == "SetLinger" || name == "CloseWrite" {
			return true
		}
	}
	return false
}
