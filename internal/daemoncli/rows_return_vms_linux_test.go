package daemoncli

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

// R07 and R05: the wire of A is cut while its own clients write, so the end of its journal is nowhere else, and then A loses its power. C
// takes over with B. A comes back as a node that keeps copies, and gets all that C wrote meanwhile. The end of its old journal stays on its
// disk, and nothing of it shows, neither at C nor at A itself, which takes over with C once B has lost its power.
func TestLabRowOldOwnerReturnsThreeVMs(t *testing.T) {
	x := newRowVMs(t, func(x *takeoverVMs) { x.owner = true })
	x.on(0, nil, "touch "+x.client(0)+"/rows")
	x.goesOn(0, vmFiles)
	x.rowsGoOn(0, 5)

	x.cuts(0, wireOff)
	x.quiet("the wire of A is cut", 0)
	open := x.rowsOpen(0)
	b, c := x.behind(0, 1).FramesBehind, x.behind(0, 2).FramesBehind
	if b == 0 || c == 0 || len(open) == 0 {
		t.Fatalf("B lacks %d frames of A, C %d, and %v have no answer", b, c, open)
	}
	journal, own := x.journals(0, ""), 0
	for line := range strings.Lines(journal) {
		var size int
		if _, err := fmt.Sscan(line, &size); err != nil {
			t.Fatal(err)
		}
		own += size
	}
	atB, atC := x.copied(0, 1), x.copied(0, 2)
	t.Logf("A has %d bytes in its own journal, B %d of them and C %d", own, atB, atC)
	if own <= atB || own <= atC {
		t.Fatal("A has nothing for itself")
	}
	x.gone[0] = true
	x.host("cut", 0)
	t.Logf("A has lost its power. B lacks the last %d frames of its journal and C the last %d. Without an answer: %v", b, c, open)

	x.takesOver(nil)
	x.rowsGoOn(2, 5)
	was := x.rowsShow(2, "abc")

	x.comesBack(0)
	x.goesOn(2, 2*vmFiles)
	x.rowsGoOn(2, 5)
	x.holdsAll()
	x.sameOf("a", was, x.rowsShow(2, "abc"))
	if is := x.journals(0, journal); is != journal {
		t.Errorf("A came back with another old journal:\n%s\nbefore:\n%s", is, journal)
	}

	x.at, x.lost, x.next = 0, 1, 2
	x.until("a plan of A without a block", x.unblocked)
	x.gone[1] = true
	x.host("cut", 1)
	t.Log("B has lost its power")
	x.on(0, nil, "touch "+x.client(0)+"/rows")
	x.takesOver(nil)
	x.rowsGoOn(0, 5)
	x.sameOf("a", was, x.rowsShow(0, "abcd"))
	if is := x.journals(0, journal); is != journal {
		t.Errorf("A leads with another old journal:\n%s\nbefore:\n%s", is, journal)
	}
}

// journals are the files of the first epoch in the own journal of node m, each with a size and the hash of so many bytes. With an earlier
// answer it asks for the same files and sizes.
func (x *takeoverVMs) journals(m int, before string) string {
	x.t.Helper()
	sizes := "find " + x.dir + "/control -path '*/origin-v3/*/e00000000000000000001/*' -type f | sort | while read f; do echo $(wc -c <$f) $f; done"
	if before != "" {
		var asked []string
		for line := range strings.Lines(before) {
			size, rest, _ := strings.Cut(line, " ")
			_, file, _ := strings.Cut(strings.TrimSpace(rest), " ")
			asked = append(asked, "echo "+size+" "+file)
		}
		sizes = "(" + strings.Join(asked, "; ") + ")"
	}
	is := string(x.on(m, nil, sizes+" | while read n f; do echo $n $(head -c $n $f | sha256 -q) $f; done"))
	if is == "" {
		x.t.Fatalf("%s has no journal of its own", x.names[m])
	}
	return is
}

// sameOf holds that two looks show the same of a client that is gone.
func (x *takeoverVMs) sameOf(client string, was, is rowsShown) {
	x.t.Helper()
	of := func(s rowsShown) string {
		names := slices.DeleteFunc(slices.Clone(s.Names), func(name string) bool { return !strings.HasPrefix(name, client+"r") })
		return fmt.Sprintf("%v %q", names, s.Logs[client])
	}
	if of(was) != of(is) {
		x.t.Errorf("the client %s is gone and shows %s, before %s", client, of(is), of(was))
	}
}
