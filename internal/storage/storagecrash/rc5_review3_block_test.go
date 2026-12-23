package storagecrash

import (
	"os"
	"testing"
)

// TestRC5Review3PartOfBlockInRedo: no kill at all. The commit of the first trim is
// lost, and one acknowledged write behind the kept record had changed part of a block
// that the record has a checksum of: a line appended to a file. The start may refuse;
// it must not serve anything wrong. The control has the same journal with a floor.
func TestRC5Review3PartOfBlockInRedo(t *testing.T) {
	v := format(t, t.TempDir())
	v.Reuse, v.Trim = true, true
	var m *moment
	for _, a := range grow(t, "a", v, 8, 90, map[string][]byte{}) {
		if m == nil && a.firstTrimLost() {
			m = &a
		}
	}
	if m == nil {
		t.Fatal("fixture: no moment before the first trim")
	}
	session := func(ops ...op) {
		t.Helper()
		n, err := reopenReuse(t, m.v, false)
		if err != nil {
			t.Fatal(err)
		}
		defer n.close()
		for _, o := range ops {
			if err := n.run(o, func(string) {}, func() {}); err != nil {
				t.Fatal(err)
			}
			o.applyTo(m.want)
		}
		if err := n.stop(); err != nil {
			t.Fatal(err)
		}
	}
	m.v.Trim = false // carries the marks and drops nothing
	session(op{Kind: "create", Name: "log"}, op{Kind: "write", Name: "log", Data: []byte("line\n")})
	kept := copyVolume(t, m.v)
	session(op{Kind: "write", Name: "log", Off: 5, Data: []byte("line\n")})
	copyFile(t, workspaceDir(kept.Base, 1)+"/data/index.db", workspaceDir(m.v.Base, 1)+"/data/index.db")
	if _, floor, next := keptMarks(t, m.v); floor != 0 || next != m.next {
		t.Fatalf("fixture: floor %d, next_floor %d", floor, next)
	}
	startsAndServes(t, copyVolume(t, m.v), true, m.want, "the control with its whole journal")
	for _, name := range journalFiles(t, m.v) {
		if last := lastOf(name); last != 0 && last <= m.next {
			if err := os.Remove(journalPath(m.v, name)); err != nil {
				t.Fatal(err)
			}
		}
	}
	if first := firstOf(t, journalFiles(t, m.v)[0]); first != m.next+1 {
		t.Fatalf("fixture: the journal starts at %d", first)
	}
	for _, on := range []bool{false, true} {
		c := copyVolume(t, m.v)
		c.Trim = on
		n, err := reopenReuse(t, c, false)
		if err != nil {
			t.Logf("trim=%v, one appended line and no kill: %v", on, err)
			continue
		}
		got, err := n.snapshot()
		n.close()
		if err != nil || diff(got, m.want) != "" {
			t.Errorf("trim=%v: %v %s", on, err, diff(got, m.want))
		}
		t.Logf("trim=%v: serves", on)
	}
}
