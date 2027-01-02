package daemoncli

import (
	"fmt"
	"maps"
	"strings"
	"testing"
	"time"
)

const (
	rowCutsOfA = 10 // until A's journal has an end that no other node has

	oldEpoch = "e00000000000000000001"
)

// A part of R07, and of R05 what is about the node that was away: the wire of A is cut while clients write through B and C, so that the
// end of its journal is nowhere else, and A loses its power. That end is what A itself writes, such as grants, and no data of a client. C
// takes over with B. A comes back as a node that keeps copies, and gets what C wrote meanwhile. Its old journal stays on its disk, the end
// of it is in no copy at B or C, and what the clients of B left does not change by it: neither at C, nor at A, which serves behind a second
// takeover with C, once B has lost its power.
func TestLabRowOldOwnerReturnsThreeVMs(t *testing.T) {
	x := newRowVMs(t)
	for n := 1; ; n++ {
		x.cuts(0, wireOff)
		time.Sleep(rowLives) // for what was on its way
		own, atB, atC := x.oldBytes(0, "origin-v3"), x.oldBytes(1, "replica-v3"), x.oldBytes(2, "replica-v3")
		b, c := x.behind(0, 1).FramesBehind, x.behind(0, 2).FramesBehind
		t.Logf("cut %d: A has %d bytes in its journal, B %d of them and C %d. A heard nothing of the last %d frames from B, and of %d from C", n, own, atB, atC, b, c)
		if own > max(atB, atC) && b != 0 && c != 0 {
			break
		}
		if n == rowCutsOfA {
			t.Fatal("A has no frame for itself")
		}
		x.heals(0, wireOff)
		x.goesOn(1, vmFiles)
		x.goesOn(2, vmFiles)
	}
	own, journal := x.oldBytes(0, "origin-v3"), x.oldFrames(0)
	open := append(x.rowsOpen(1), x.rowsOpen(2)...)
	x.gone[0] = true
	x.host("cut", 0)
	atB, atC := x.oldBytes(1, "replica-v3"), x.oldBytes(2, "replica-v3")
	t.Logf("A has lost its power with %d bytes in its journal. B has %d of them and C %d. The clients have no answer to %v", own, atB, atC, open)
	if own <= max(atB, atC) {
		t.Fatal("A has no frame for itself")
	}
	short := func(when string) { // B and C may have filled up each other
		t.Helper()
		for m, before := range map[int]int{1: atB, 2: atC} {
			if x.gone[m] {
				continue
			}
			if n := x.oldBytes(m, "replica-v3"); n < before || n > max(atB, atC) {
				t.Errorf("%s: %s has %d bytes of the old journal of A. As A died it had %d, and B and C at most %d", when, x.names[m], n, before, max(atB, atC))
			}
		}
	}
	kept := func(when string) {
		t.Helper()
		is := x.oldFrames(0)
		for file, sum := range journal {
			if is[file] != sum {
				t.Errorf("%s: A has lost or changed %s of its old journal: %q, before %q", when, file, is[file], sum)
			}
		}
		t.Logf("%s: A has the %d files of its old journal, and %d in all", when, len(journal), len(is))
	}
	x.takesOver(nil)
	x.rowsGoOn(2, 5)
	short("behind the takeover")
	was, files := x.rowsShow(2, "bc"), x.reads(namesOf("b"))

	x.comesBack(0)
	x.goesOn(2, 2*vmFiles)
	x.rowsGoOn(2, 5)
	x.holdsAll()
	same := func(at int, clients string) {
		t.Helper()
		if is := x.rowsShow(at, clients).of("b"); is != was.of("b") {
			t.Errorf("%s shows of the client of B %s, before %s", x.names[at], is, was.of("b"))
		}
		if is := x.reads(namesOf("b")); !maps.Equal(is, files) {
			t.Errorf("%s shows of the first client of B %v, before %v", x.names[at], is, files)
		}
	}
	same(2, "bc")
	kept("A is back")

	x.at, x.lost, x.next = 0, 1, 2
	x.until("a plan of A without a block", x.unblocked)
	short("A is back")
	x.gone[1] = true
	x.host("cut", 1)
	t.Log("B has lost its power")
	x.on(0, nil, "touch "+x.client(0)+"/rows")
	x.takesOver(nil)
	x.rowsGoOn(0, 5)
	same(0, "bcd")
	short("A serves")
	kept("A serves")
}

func namesOf(client string) (names []string) {
	for n := range vmFiles {
		names = append(names, vmFile(client, n))
	}
	return names
}

// oldBytes is the size of the journal that A wrote in the first epoch, in one tree of node m: its own one, or its copies.
func (x *takeoverVMs) oldBytes(m int, tree string) (bytes int) {
	x.t.Helper()
	if _, err := fmt.Sscan(string(x.on(m, nil, x.oldFind(tree)+" -exec cat {} + | wc -c")), &bytes); err != nil {
		x.t.Fatal(err)
	}
	return bytes
}

// oldFrames are the files of that journal at m, which wrote it, with their hashes. A frame is a file, and never changes.
func (x *takeoverVMs) oldFrames(m int) map[string]string {
	x.t.Helper()
	files := map[string]string{}
	for line := range strings.Lines(string(x.on(m, nil, x.oldFind("origin-v3")+" -exec openssl dgst -sha256 -r {} +"))) { // not sha256(1), see endsWhole
		if sum, file, ok := strings.Cut(strings.TrimSpace(line), " "); ok {
			files[file] = sum
		}
	}
	if len(files) == 0 {
		x.t.Fatalf("%s has no journal of its own", x.names[m])
	}
	return files
}

func (x *takeoverVMs) oldFind(tree string) string {
	return "find " + x.dir + "/control -path '*/" + tree + "/*/" + oldEpoch + "/" + x.configs[0].NodeID + "/*' -type f"
}

// of is what is shown of one client.
func (s rowsShown) of(client string) string {
	var names []string
	for _, name := range s.Names {
		if strings.HasPrefix(name, client+"r") {
			names = append(names, name)
		}
	}
	return fmt.Sprintf("%v %q", names, s.Logs[client])
}
