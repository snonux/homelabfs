package daemoncli

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// A set is held on real ZFS as A loses its power (cb5, S01 step 7). B, the next sequencer, ends it, and no client is told anything wrong. A set
// needs the acks of all three hosts, so the next one comes once A is back: the hold tool of each host holds its three datasets, and
// the set brings back all that a client was told of before it.
func TestLabTakeoverSetThreeVMs(t *testing.T) {
	s := &vmSnapshots{}
	x := newTakeoverVMsWith(t, func(c *Config, listen string) {
		withVMTakeover(c, listen)
		c.AllOriginSnapshotHolder = "lab-hold-tool"
	}, true, func(x *takeoverVMs) {
		s.labVMs = x.labVMs
		x.prepared = s.datasets
	})
	s.e = &evidenceCluster{snapshotCluster: &snapshotCluster{serveCluster: x.serveCluster, auth: x.auth}}
	s.allowlist()
	x.ready()

	held := s.set(0x51)
	s.started(held.id, vmDeadlines)
	acks := s.hold(held, s.phase(held.id, "HELD"), 0, 1, 2)
	if err := s.acknowledge(held, acks[0]...); err != nil {
		t.Fatal(err)
	}
	before := len(x.writes(2, "done"))
	t.Log("A loses its power under HELD")
	x.gone[0] = true
	x.host("cut", 0)
	if n := len(x.writes(2, "done")); n != before {
		t.Errorf("%d writes confirmed under HELD", n-before)
	}
	x.takesOver(nil)
	s.leads = 1
	if st := s.phase(held.id, "ABORTED"); *st.Outcome != "INCOMPLETE" || *st.AbortReason != "restart" || !st.Pinned {
		t.Fatalf("%+v: %s, %s", st, *st.Outcome, *st.AbortReason)
	}
	t.Log("B ended the set of A")

	x.comesBack(0)
	s.e.auth = x.successor()
	x.goesOn(2, 2*vmFiles)
	set, last := s.set(0x52), x.last()
	begin := time.Now()
	s.started(set.id, vmDeadlines)
	acks = s.hold(set, s.phase(set.id, "HELD"), 0, 1, 2)
	if err := s.acknowledge(set, slices.Concat(acks[0], acks[1], acks[2])...); err != nil {
		t.Fatal(err)
	}
	if st := s.phase(set.id, "RELEASED"); *st.Outcome != "CAPTURED" || !st.Pinned {
		t.Fatalf("%+v", st)
	}
	t.Logf("B released a set of its own, %v after the request", time.Since(begin).Round(time.Second/10))
	x.goesOn(2, 2*vmFiles)
	x.holdsAll()

	s.receive(set)
	set.streams = slices.DeleteFunc(s.streams(), func(o record.OriginStream) bool { // those of the pair; A, which is back, only keeps copies
		return o.Epoch != s.e.auth.Volumes[0].Epoch || o.Origin != s.e.auth.Sequencer.Node && o.Origin != s.e.auth.OwnerPartner.Node
	})
	if len(set.streams) != 2 {
		t.Fatalf("the nodes keep the streams %v of their own", set.streams)
	}
	_, got := s.restores(set)
	for name, n := range last {
		if !x.wrote(name, n, got[name]) {
			t.Errorf("%s: write %d was confirmed before the set, which has %q", name, n, got[name])
		}
	}
	t.Logf("the set brings back %d files", len(got))
}

// successor is the authority that x.hash names, from the file that a takeover writes.
func (x *takeoverVMs) successor() record.NormalAuthority {
	x.t.Helper()
	name := filepath.Join(x.t.TempDir(), "authority")
	if err := os.WriteFile(name, x.on(x.at, nil, "cat "+x.dir+"/control/*.successor-"+hexHash(x.hash)), 0o600); err != nil {
		x.t.Fatal(err)
	}
	a, err := readAuthority(name)
	if err != nil {
		x.t.Fatal(err)
	}
	return a
}
