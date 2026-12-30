package daemoncli

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// The places of the product that learn of a loss or of damage (REVIEW-cl5-6.md: the last three
// reviews found them one by one). docs/spec/Checkpoints-W3-noted-disks.md has ONE table of
// them, with who notes what and before what. This test finds a place that the table lacks: it
// reads the program text of the packages that hold journals, and every function that uses one
// of the words below must be a row of the table. A row that names no such function fails too,
// so the table does not keep what the program lost.

// cl5LossWords are the names by which the program says "lost", "damaged" or "in doubt". A new
// error of that kind belongs here, and TestCl5ThePlacesKnowTheirWords fails until it is.
var cl5LossWords = []string{
	"StateFailed",                      // receiver: a copy is closed for this launch
	"ErrCorrupt",                       // segment: the bytes of a journal are not what was written
	"ErrCutConfirmed", "ErrOtherFrame", // receiver: a confirmed frame is cut off or missing; a cut frame of other bytes
	"ErrCopyUnusable", "ErrCopyKept", // receiver: a copy that is not what its origin had
	"ErrNotCutOff", "ErrCutNotDurable", // segment: an end that is more than a cut write
	"ErrTailChanged", "ErrPrefixChanged", // segment: a journal that is not what was verified
	"errOwnUnknown", "errOwnWasUnknown", "normalnode:unknown", // normalnode: an earlier own journal does not open
	"errUnknownJournal", "ErrCopyUnknown", // normalnode: the same, of a journal or a copy
	"ErrEarlierData", "errContradiction", // normalnode: the disk holds what the authority does not allow
	"ErrUnread",                         // tornwitness: a disk that cannot be read as a whole
	"NoteLost", "NoteDoubt", "MarkLost", // receiver: the three ways to a trace
	"noteLoss", "noteAll", "noteOpened", // receiver, within
	"noteDamaged", "noteReadAgain", "copiesUnlisted", "spared", "NotTheDisk", // receiver: a copy that does not open, a frame that does not read again, a directory that does not list (REVIEW-cl5-7.md, S7)
	"LostCopy", "RefusedCopy", // what normalnode and the receiver tell each other
	"Damaged", "FindOwnCutEnd", "OpenCutOwn", // an own journal that does not open: a cut end, or damage within
	"giveBirth", "noteLaunch", "checkBirth", "FitBirth", "EncodeBirth", "DecodeBirth", // the birth record (daemoncli, tornwitness)
	"MarkDoubt", "checkEnds", "shorterThanNoted", "errShorter", // the note of the ends (daemoncli, receiver; S1)
}

// cl5LossPackages are the packages below internal/ whose program text is read.
var cl5LossPackages = []string{"replication/receiver", "normalnode", "daemoncli", "recovery/tornwitness", "recovery/rejoin", "recovery/survey", "recovery", "retention", "replication/origin"}

// cl5PlacesInCode gives "package.Function" (methods as "package.Type.Function") of every
// function in the packages that uses a loss word, with the words it uses.
func cl5PlacesInCode(t *testing.T) map[string][]string {
	t.Helper()
	out := map[string][]string{}
	for _, pkg := range cl5LossPackages {
		dir := filepath.Join("..", filepath.FromSlash(pkg))
		names, err := filepath.Glob(filepath.Join(dir, "*.go")) // every file, whatever its build tags
		if err != nil || len(names) == 0 {
			t.Fatalf("%s: %d files, %v", dir, len(names), err)
		}
		for _, name := range names {
			if strings.HasSuffix(name, "_test.go") {
				continue
			}
			f, err := parser.ParseFile(token.NewFileSet(), name, nil, 0)
			if err != nil {
				t.Fatal(err)
			}
			for _, d := range f.Decls {
				if fn, ok := d.(*ast.FuncDecl); ok && fn.Body != nil {
					if words := cl5WordsIn(filepath.Base(pkg), fn.Body); len(words) > 0 {
						out[filepath.Base(pkg)+"."+cl5FuncName(fn)] = words
					}
				}
			}
		}
	}
	return out
}

// The finder itself: a function that uses a word is found, and a word of another package is not
// taken for one of this.
func TestCl5ThePlacesFinderFinds(t *testing.T) {
	code := cl5PlacesInCode(t)
	for _, want := range []string{"receiver.Receiver.NoteDoubt", "normalnode.CatchUp.openEarlier", "daemoncli.giveBirth", "tornwitness.scan.birth", "normalnode.SharedJournals.Damaged"} {
		if _, ok := code[want]; !ok {
			t.Errorf("%s is not found", want)
		}
	}
	if _, ok := code["retention.GrantFor"]; ok {
		t.Error("the word unknown counts outside of normalnode")
	}
	if len(code) < 50 {
		t.Errorf("only %d places", len(code))
	}
}

func cl5FuncName(fn *ast.FuncDecl) string {
	if fn.Recv == nil || len(fn.Recv.List) == 0 {
		return fn.Name.Name
	}
	typ := fn.Recv.List[0].Type
	if star, ok := typ.(*ast.StarExpr); ok {
		typ = star.X
	}
	if idx, ok := typ.(*ast.IndexExpr); ok {
		typ = idx.X
	}
	if id, ok := typ.(*ast.Ident); ok {
		return id.Name + "." + fn.Name.Name
	}
	return fn.Name.Name
}

// cl5WordsIn gives the loss words in body. A word "package:name" counts in that package alone.
func cl5WordsIn(pkg string, body ast.Node) []string {
	var words []string
	ast.Inspect(body, func(n ast.Node) bool {
		id, ok := n.(*ast.Ident)
		if ok && (slices.Contains(cl5LossWords, id.Name) || slices.Contains(cl5LossWords, pkg+":"+id.Name)) && !slices.Contains(words, id.Name) {
			words = append(words, id.Name)
		}
		return true
	})
	slices.Sort(words)
	return words
}

var cl5PlaceRow = regexp.MustCompile("(?m)^\\| `([A-Za-z0-9_.]+)`((?:, `[A-Za-z0-9_.]+`)*) \\|")

// cl5PlacesInTable gives the functions that the table's rows name.
func cl5PlacesInTable(t *testing.T) []string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "docs", "spec", "Checkpoints-W3-noted-disks.md"))
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, m := range cl5PlaceRow.FindAllStringSubmatch(string(raw), -1) {
		out = append(out, m[1])
		for _, more := range strings.Split(m[2], ", ") {
			if more = strings.Trim(more, "`"); more != "" {
				out = append(out, more)
			}
		}
	}
	return out
}

func TestCl5EveryPlaceThatLearnsOfALossIsInTheTable(t *testing.T) {
	code, table := cl5PlacesInCode(t), cl5PlacesInTable(t)
	var lacking, stale []string
	for place, words := range code {
		if !slices.Contains(table, place) {
			lacking = append(lacking, place+" ("+strings.Join(words, ", ")+")")
		}
	}
	for _, place := range table {
		if _, ok := code[place]; !ok {
			stale = append(stale, place)
		}
	}
	slices.Sort(lacking)
	slices.Sort(stale)
	if len(lacking) > 0 {
		t.Errorf("%d places learn of a loss or of damage and are no row of the table in docs/spec/Checkpoints-W3-noted-disks.md:\n%s", len(lacking), strings.Join(lacking, "\n"))
	}
	if len(stale) > 0 {
		t.Errorf("%d rows of the table name a function that uses no loss word any more:\n%s", len(stale), strings.Join(stale, "\n"))
	}
	if d := len(table) - len(slices.Compact(slices.Sorted(slices.Values(table)))); d != 0 {
		t.Errorf("%d functions are in two rows", d)
	}
}
